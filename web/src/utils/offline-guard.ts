/**
 * 后端离线守卫（Offline Guard）：杜绝 admin(:2001) 离线时面板陷入无限骨架屏或旋转加载态。
 *
 * 设计要点：
 * 1. isBackendOfflineError(err)：精准区分「后端不可达 / 超时 / 网关 502-504」与「业务 4xx/500 / 主动取消」，
 *    绝不把 401 鉴权失败或 400 参数错误误判为离线。
 * 2. withOfflineSettlement(fn, timeoutMs=3500)：给任意异步拉数绑定有界超时与熔断快败；
 *    一旦探测或前序请求已确认 admin 离线（或 ws/hub link.health === 'down'），后续同屏组件在 <10ms 内
 *    立即收敛到干净的 'offline' 态（显示 — 与离线提示），零悬挂骨架屏。
 * 3. useBackendReachability()：与 @/ws/hub 共享健康状态并支持 <1.5s 有界 /healthz 主动探活，
 *    挂载/重试均自动清理定时器与监听，无内存泄漏。
 */
import { computed, getCurrentScope, onScopeDispose, ref, watch, type ComputedRef, type Ref } from 'vue'
import { ApiError } from '@/api/http'
import { getHttpPort, httpBase } from '@/utils/endpoint'
import { link } from '@/ws/hub'

export type SettlementStatus = 'idle' | 'loading' | 'ready' | 'offline' | 'error'
export type ReachabilityState = 'unknown' | 'online' | 'offline'

/** 单次拉数默认收敛上限（ms）。 */
export const DEFAULT_SETTLEMENT_TIMEOUT_MS = 3500
/** 主动 /healthz 快速探活上限（ms），确保冷启动无后端时 <1.5s 立即落入 offline 态。 */
export const FAST_PROBE_TIMEOUT_MS = 1200
/** 后端确认活着时，单次读取至少等这么久（与 http 默认超时一致）。 */
export const ALIVE_MIN_TIMEOUT_MS = 8000
/** 写操作的超时上限：后端要过风控、落库，比读接口慢。 */
export const WRITE_SETTLEMENT_TIMEOUT_MS = 10_000
/** 确认离线后的快速熔断窗口（ms），避免同屏 N 个面板重复排队等超时。 */
export const OFFLINE_FAST_FAIL_WINDOW_MS = 8000

export class OfflineTimeoutError extends Error {
  readonly timedOut = true
  readonly timeoutMs: number

  constructor(timeoutMs: number, message?: string) {
    super(message || `后端响应超时（>${timeoutMs}ms）`)
    this.name = 'OfflineTimeoutError'
    this.timeoutMs = timeoutMs
  }
}

export interface OfflineSettlementOptions {
  /** 单次调用超时上限，默认 3500ms。 */
  timeoutMs?: number
  /** 当已知后端离线时立即快败（0ms 收敛到 offline），默认 true。强制重试时传 false。 */
  fastFailIfOffline?: boolean
  /** 调用方取消信号（与超时信号区分：主动取消不标记离线）。 */
  signal?: AbortSignal
  /** 收敛为 offline 时的可选回调。 */
  onOffline?: (reason: string) => void
}

export type OfflineSettlementResult<T> =
  | {
      ok: true
      status: 'ready'
      data: T
      offline: false
      timedOut: false
      error: null
      reason: ''
    }
  | {
      ok: false
      status: 'offline' | 'error'
      data: null
      offline: boolean
      timedOut: boolean
      error: unknown
      reason: string
    }

export interface BackendProbeOptions {
  timeoutMs?: number
  /** 忽略共享离线缓存，强制发起一次真实 /healthz 探测。 */
  force?: boolean
  /** 测试或自定义探针注入。 */
  probeFn?: (signal: AbortSignal) => Promise<boolean>
}

export interface BackendReachabilityOptions {
  /** 可选自动轮询间隔（ms）；默认 0（复用 ws/hub 心跳与按需探活，不额外起定时器）。 */
  probeIntervalMs?: number
  /** 主动探活超时上限（ms），默认 1200ms（<1.5s）。 */
  probeTimeoutMs?: number
  /** 挂载时立即执行一次快速探活，默认 false。 */
  immediate?: boolean
  /** 自定义探针（主要用于单测注入）。 */
  probeFn?: (signal: AbortSignal) => Promise<boolean>
}

export interface BackendReachability {
  state: ComputedRef<ReachabilityState>
  isOnline: ComputedRef<boolean>
  isOffline: ComputedRef<boolean>
  isUnknown: ComputedRef<boolean>
  wsLive: ComputedRef<boolean>
  reason: ComputedRef<string>
  lastCheckedAt: Ref<number | null>
  lastOnlineAt: Ref<number | null>
  consecutiveFailures: Ref<number>
  probe: (force?: boolean) => Promise<boolean>
  settle: <T>(
    fn: (signal: AbortSignal) => Promise<T>,
    timeoutMsOrOptions?: number | OfflineSettlementOptions,
  ) => Promise<OfflineSettlementResult<T>>
  stop: () => void
}

const OFFLINE_CODES = new Set([
  'ECONNREFUSED',
  'ECONNRESET',
  'ENOTFOUND',
  'EHOSTUNREACH',
  'ENETUNREACH',
  'ETIMEDOUT',
  'EAI_AGAIN',
  'ERR_NETWORK',
  'ERR_CONNECTION_REFUSED',
  'ERR_CONNECTION_RESET',
  'ERR_CONNECTION_TIMED_OUT',
  'ERR_NAME_NOT_RESOLVED',
  'UND_ERR_CONNECT_TIMEOUT',
  'UND_ERR_SOCKET',
])

const OFFLINE_MESSAGE_RE =
  /无法连接|连接失败|连接被拒|请求超时|响应超时|服务不可用|离线|network\s?error|failed to fetch|load failed|fetch failed|econnrefused|econnreset|etimedout|enotfound|ehostunreach|timed?\s?out|bad gateway|service unavailable|gateway timeout|socket hang up/i

const CANCEL_MESSAGE_RE = /^请求已取消$|^aborted$|^the user aborted a request/i

const GATEWAY_UNAVAILABLE_STATUSES = new Set([502, 503, 504])

/**
 * 判定错误是否为 admin 级传输/网络/超时断连（可触发全局离线熔断）。
 * 与 `isBackendOfflineError` 的区别：单路由上游 HTTP 502/503/504 仅表明某下游服务或单次计算不可用，
 * 不应触发全局 8 秒熔断连坐其他健康服务面板。
 */
export function isAdminTransportOfflineError(err: unknown): boolean {
  if (!err) return false
  if (err instanceof OfflineTimeoutError) return true

  if (err instanceof ApiError) {
    if (err.status === 0) {
      if (CANCEL_MESSAGE_RE.test(err.message.trim())) return false
      return true
    }
    return false
  }

  if (typeof err === 'object') {
    const rec = err as {
      name?: unknown
      code?: unknown
      status?: unknown
      message?: unknown
      timedOut?: unknown
      cause?: unknown
    }
    if (rec.timedOut === true) return true
    if (typeof rec.status === 'number' && rec.status > 0) return false
    if (typeof rec.code === 'string' && OFFLINE_CODES.has(rec.code.toUpperCase())) return true
    if (rec.name === 'TimeoutError') return true
    if (rec.name === 'TypeError' && typeof rec.message === 'string' && /fetch|network|load failed/i.test(rec.message)) {
      return true
    }
    if (typeof rec.message === 'string') {
      const trimmed = rec.message.trim()
      if (CANCEL_MESSAGE_RE.test(trimmed)) return false
      if (/\b(?:502|503|504)\b|bad gateway|service unavailable|gateway timeout/i.test(trimmed)) return false
      if (OFFLINE_MESSAGE_RE.test(trimmed)) return true
    }
    if (rec.cause && rec.cause !== err) {
      return isAdminTransportOfflineError(rec.cause)
    }
    return false
  }

  if (typeof err === 'string') {
    const trimmed = err.trim()
    if (CANCEL_MESSAGE_RE.test(trimmed)) return false
    if (/\b(?:502|503|504)\b|bad gateway|service unavailable|gateway timeout/i.test(trimmed)) return false
    return OFFLINE_MESSAGE_RE.test(trimmed)
  }

  return false
}

/** 判定错误是否由后端 admin(:2001) 离线、断连、超时或上游 502/503/504 引起。 */
export function isBackendOfflineError(err: unknown): boolean {
  if (!err) return false
  if (isAdminTransportOfflineError(err)) return true

  if (err instanceof ApiError) {
    return GATEWAY_UNAVAILABLE_STATUSES.has(err.status)
  }

  if (typeof err === 'object') {
    const rec = err as { status?: unknown; message?: unknown; cause?: unknown }
    if (typeof rec.status === 'number' && GATEWAY_UNAVAILABLE_STATUSES.has(rec.status)) return true
    if (typeof rec.status === 'number' && rec.status > 0) return false
    if (typeof rec.message === 'string') {
      const trimmed = rec.message.trim()
      if (CANCEL_MESSAGE_RE.test(trimmed)) return false
      if (OFFLINE_MESSAGE_RE.test(trimmed)) return true
    }
    if (rec.cause && rec.cause !== err) {
      return isBackendOfflineError(rec.cause)
    }
    return false
  }

  if (typeof err === 'string') {
    const trimmed = err.trim()
    if (CANCEL_MESSAGE_RE.test(trimmed)) return false
    return OFFLINE_MESSAGE_RE.test(trimmed)
  }

  return false
}

/** 将离线类异常归一为简洁的机构终端中文状态文案。 */
export function formatOfflineReason(err: unknown): string {
  const port = safeHttpPort()
  if (err instanceof OfflineTimeoutError) {
    return `后端 admin（${port}）响应超时（>${err.timeoutMs}ms）`
  }
  if (err instanceof ApiError) {
    if (err.status === 502 || err.status === 503 || err.status === 504) {
      return `后端网关暂不可用（HTTP ${err.status}）`
    }
    if (/超时|timeout/i.test(err.message)) {
      return `后端 admin（${port}）响应超时`
    }
  }
  return `后端服务 admin（${port}）离线或不可达`
}

function safeHttpPort(): string {
  try {
    return String(getHttpPort())
  } catch {
    return '2001'
  }
}

/* ── 跨组件共享后端可达性状态（单例） ────────────────────────────────────────── */

const sharedState = ref<ReachabilityState>('unknown')
const sharedLastCheckedAt = ref<number | null>(null)
const sharedLastOnlineAt = ref<number | null>(null)
const sharedLastOfflineAt = ref<number | null>(null)
const sharedLastError = ref<string>('')
const sharedConsecutiveFailures = ref<number>(0)

let inFlightProbe: Promise<boolean> | null = null

export function markBackendOnline(): void {
  const now = Date.now()
  sharedState.value = 'online'
  sharedLastCheckedAt.value = now
  sharedLastOnlineAt.value = now
  sharedLastOfflineAt.value = null
  sharedLastError.value = ''
  sharedConsecutiveFailures.value = 0
}

export function markBackendOffline(reason?: string): void {
  const now = Date.now()
  sharedState.value = 'offline'
  sharedLastCheckedAt.value = now
  sharedLastOfflineAt.value = now
  sharedLastError.value = reason?.trim() || `后端服务 admin（${safeHttpPort()}）离线或不可达`
  sharedConsecutiveFailures.value += 1
}

/** 重置共享可达性缓存（端点切换或单测隔离时调用）。 */
export function resetReachabilityState(): void {
  sharedState.value = 'unknown'
  sharedLastCheckedAt.value = null
  sharedLastOnlineAt.value = null
  sharedLastOfflineAt.value = null
  sharedLastError.value = ''
  sharedConsecutiveFailures.value = 0
  inFlightProbe = null
}

function isFastFailOfflineActive(): boolean {
  // 新近 HTTP 探活或请求成功（sharedState === 'online'）优先于尚未刷新（5s 周期）的陈旧 ws/hub link.health === 'down'
  if (sharedState.value === 'online') return false
  if (sharedState.value === 'offline') {
    if (sharedLastOfflineAt.value === null) return false
    return Date.now() - sharedLastOfflineAt.value < OFFLINE_FAST_FAIL_WINDOW_MS
  }
  return link.health === 'down'
}

/** 后端近期确实可达：健康心跳正常，或刚有请求成功。 */
function isBackendRecentlyAlive(): boolean {
  if (link.health === 'ok') return true
  return (
    sharedState.value === 'online' &&
    sharedLastOnlineAt.value !== null &&
    Date.now() - sharedLastOnlineAt.value < OFFLINE_FAST_FAIL_WINDOW_MS
  )
}

/** 写操作失败的说明：超时或断连时请求可能已经生效，不能说成「没有成功」，否则用户会重复操作。 */
export function writeFailureText(res: { offline: boolean; timedOut: boolean; reason: string }): string {
  return res.timedOut || res.offline ? `${res.reason}；请求可能已经生效，请刷新核对后再决定是否重做` : res.reason
}

async function defaultHealthProbe(signal: AbortSignal): Promise<boolean> {
  const res = await fetch(`${httpBase()}/healthz`, {
    method: 'GET',
    cache: 'no-store',
    signal,
  })
  return res.ok
}

/**
 * 发起一次有界（默认 1200ms < 1.5s）后端 /healthz 快速探活。
 * 并发调用共享同一在途探测；不抛出异常，始终返回 boolean。
 */
export async function probeBackendReachability(options: BackendProbeOptions = {}): Promise<boolean> {
  const timeoutMs =
    typeof options.timeoutMs === 'number' && options.timeoutMs > 0 ? options.timeoutMs : FAST_PROBE_TIMEOUT_MS
  const probeFn = options.probeFn ?? defaultHealthProbe

  if (options.force) {
    sharedLastOfflineAt.value = null
  }

  if (inFlightProbe && !options.probeFn) {
    return inFlightProbe
  }

  const run = async (): Promise<boolean> => {
    const ctrl = new AbortController()
    let timer: ReturnType<typeof setTimeout> | null = null
    try {
      const ok = await new Promise<boolean>((resolve) => {
        let settled = false
        const finish = (val: boolean) => {
          if (settled) return
          settled = true
          resolve(val)
        }
        timer = setTimeout(() => {
          ctrl.abort()
          finish(false)
        }, timeoutMs)

        Promise.resolve()
          .then(() => probeFn(ctrl.signal))
          .then((res) => finish(Boolean(res)))
          .catch(() => finish(false))
      })

      if (ok) {
        markBackendOnline()
      } else {
        markBackendOffline(`后端服务 admin（${safeHttpPort()}）未响应健康探测`)
      }
      return ok
    } finally {
      if (timer !== null) clearTimeout(timer)
    }
  }

  const promise = run()
  if (!options.probeFn) {
    inFlightProbe = promise.finally(() => {
      if (inFlightProbe === promise) inFlightProbe = null
    })
    return inFlightProbe
  }
  return promise
}

function normalizeSettlementOptions(
  timeoutMsOrOptions?: number | OfflineSettlementOptions,
): Required<Pick<OfflineSettlementOptions, 'timeoutMs' | 'fastFailIfOffline'>> &
  Pick<OfflineSettlementOptions, 'signal' | 'onOffline'> {
  if (typeof timeoutMsOrOptions === 'number') {
    return {
      timeoutMs: timeoutMsOrOptions > 0 ? timeoutMsOrOptions : DEFAULT_SETTLEMENT_TIMEOUT_MS,
      fastFailIfOffline: true,
    }
  }
  const opts = timeoutMsOrOptions ?? {}
  return {
    timeoutMs:
      typeof opts.timeoutMs === 'number' && opts.timeoutMs > 0 ? opts.timeoutMs : DEFAULT_SETTLEMENT_TIMEOUT_MS,
    fastFailIfOffline: opts.fastFailIfOffline ?? true,
    signal: opts.signal,
    onOffline: opts.onOffline,
  }
}

/**
 * 以有界超时与离线熔断包装任意异步拉数调用。
 * 永不无限挂起：超时或网络离线均立即收敛为 `{ ok: false, status: 'offline', offline: true, data: null }`。
 */
export async function withOfflineSettlement<T>(
  fn: (signal: AbortSignal) => Promise<T>,
  timeoutMsOrOptions: number | OfflineSettlementOptions = DEFAULT_SETTLEMENT_TIMEOUT_MS,
): Promise<OfflineSettlementResult<T>> {
  const {
    timeoutMs: requestedTimeoutMs,
    fastFailIfOffline,
    signal: upstream,
    onOffline,
  } = normalizeSettlementOptions(timeoutMsOrOptions)
  // 短超时只为后端不在时尽快收敛；后端活着就给足时间，不然复盘这类 1.2 秒的上限会把慢查询说成离线。
  const aliveAtStart = isBackendRecentlyAlive()
  const timeoutMs = aliveAtStart
    ? Math.max(requestedTimeoutMs, ALIVE_MIN_TIMEOUT_MS)
    : requestedTimeoutMs

  if (upstream?.aborted) {
    return {
      ok: false,
      status: 'error',
      data: null,
      offline: false,
      timedOut: false,
      error: new ApiError('请求已取消', 0),
      reason: '请求已取消',
    }
  }

  if (fastFailIfOffline && isFastFailOfflineActive()) {
    const reason = sharedLastError.value || `后端服务 admin（${safeHttpPort()}）离线或不可达`
    onOffline?.(reason)
    return {
      ok: false,
      status: 'offline',
      data: null,
      offline: true,
      timedOut: false,
      error: new ApiError(reason, 0),
      reason,
    }
  }

  const ctrl = new AbortController()
  let timedOut = false
  let timer: ReturnType<typeof setTimeout> | null = null
  let rejectOnUpstreamAbort: (() => void) | null = null
  const onUpstreamAbort = () => {
    ctrl.abort()
    rejectOnUpstreamAbort?.()
  }
  upstream?.addEventListener('abort', onUpstreamAbort, { once: true })

  try {
    const data = await new Promise<T>((resolve, reject) => {
      let settled = false
      const settleResolve = (value: T) => {
        if (settled) return
        settled = true
        resolve(value)
      }
      const settleReject = (err: unknown) => {
        if (settled) return
        settled = true
        reject(err)
      }

      rejectOnUpstreamAbort = () => settleReject(new ApiError('请求已取消', 0))
      if (upstream?.aborted) {
        onUpstreamAbort()
        return
      }

      timer = setTimeout(() => {
        timedOut = true
        ctrl.abort()
        settleReject(new OfflineTimeoutError(timeoutMs))
      }, timeoutMs)

      Promise.resolve()
        .then(() => fn(ctrl.signal))
        .then(settleResolve, settleReject)
    })

    markBackendOnline()
    return {
      ok: true,
      status: 'ready',
      data,
      offline: false,
      timedOut: false,
      error: null,
      reason: '',
    }
  } catch (err) {
    if (upstream?.aborted && !timedOut) {
      return {
        ok: false,
        status: 'error',
        data: null,
        offline: false,
        timedOut: false,
        error: err,
        reason: '请求已取消',
      }
    }

    if (timedOut || isBackendOfflineError(err)) {
      const reason = formatOfflineReason(err)
      // 仅 admin 级传输/网络/超时故障触发全局熔断；单路由上游 502/503/504 只就地收敛为 offline，不连坐其他健康面板
      if (isAdminTransportOfflineError(err)) {
        // 超时只说明这一个接口慢。后端刚刚还通时先探活再下结论，否则一张慢报表会让账户、持仓等全部面板假离线 8 秒。
        const slow = timedOut || /超时/.test(err instanceof Error ? err.message : '')
        if (slow && (aliveAtStart || isBackendRecentlyAlive())) void probeBackendReachability()
        else markBackendOffline(reason)
      }
      onOffline?.(reason)
      return {
        ok: false,
        status: 'offline',
        data: null,
        offline: true,
        timedOut: timedOut || err instanceof OfflineTimeoutError,
        error: err,
        reason,
      }
    }

    const message = err instanceof Error ? err.message : String(err || '请求失败')
    return {
      ok: false,
      status: 'error',
      data: null,
      offline: false,
      timedOut: false,
      error: err,
      reason: message,
    }
  } finally {
    if (timer !== null) clearTimeout(timer)
    upstream?.removeEventListener('abort', onUpstreamAbort)
  }
}

/**
 * 响应式后端可达性组合式函数：
 * - 实时联动 @/ws/hub 的 `link.health` / `link.ws` / `link.sync` 状态；
 * - 暴露 `isOffline` / `isOnline` / `probe(force)` / `settle(fn, timeoutMs)`；
 * - 组件/EffectScope 销毁时自动释放 watch 与定时器。
 */
export function useBackendReachability(options: BackendReachabilityOptions = {}): BackendReachability {
  const probeTimeoutMs = options.probeTimeoutMs ?? FAST_PROBE_TIMEOUT_MS
  const probeIntervalMs = options.probeIntervalMs ?? 0
  let intervalTimer: ReturnType<typeof setInterval> | null = null

  const stopWatch = watch(
    () => link.health,
    (health, prevHealth) => {
      // 初始挂载同步仅在 sharedState 未知时承接 link.health；后续 link.health 真实跳变则同步更新全局态
      if (prevHealth === undefined && sharedState.value !== 'unknown') return
      if (health === 'ok') {
        markBackendOnline()
      } else if (health === 'down') {
        markBackendOffline(`后端服务 admin（${safeHttpPort()}）健康检查失败`)
      }
    },
    { immediate: true },
  )

  const state = computed<ReachabilityState>(() => {
    if (sharedState.value !== 'unknown') return sharedState.value
    if (link.health === 'down') return 'offline'
    if (link.health === 'ok') return 'online'
    return 'unknown'
  })

  const isOnline = computed(() => state.value === 'online')
  const isOffline = computed(() => state.value === 'offline')
  const isUnknown = computed(() => state.value === 'unknown')
  const wsLive = computed(() => link.health === 'ok' && link.ws === 'open' && link.sync === 'ready')
  const reason = computed(() => {
    if (state.value !== 'offline') return ''
    return sharedLastError.value || link.error || `后端服务 admin（${safeHttpPort()}）离线或不可达`
  })

  const probe = (force = false): Promise<boolean> =>
    probeBackendReachability({
      timeoutMs: probeTimeoutMs,
      force,
      probeFn: options.probeFn,
    })

  const settle = <T>(
    fn: (signal: AbortSignal) => Promise<T>,
    timeoutMsOrOptions?: number | OfflineSettlementOptions,
  ): Promise<OfflineSettlementResult<T>> => withOfflineSettlement(fn, timeoutMsOrOptions)

  if (options.immediate) {
    void probe(false)
  }

  if (probeIntervalMs > 0) {
    intervalTimer = setInterval(() => {
      void probe(false)
    }, probeIntervalMs)
  }

  const stop = () => {
    stopWatch()
    if (intervalTimer !== null) {
      clearInterval(intervalTimer)
      intervalTimer = null
    }
  }

  if (getCurrentScope()) {
    onScopeDispose(stop)
  }

  return {
    state,
    isOnline,
    isOffline,
    isUnknown,
    wsLive,
    reason,
    lastCheckedAt: sharedLastCheckedAt,
    lastOnlineAt: sharedLastOnlineAt,
    consecutiveFailures: sharedConsecutiveFailures,
    probe,
    settle,
    stop,
  }
}
