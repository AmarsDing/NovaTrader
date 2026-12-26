import { effectScope } from 'vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError } from '@/api/http'
import { link } from '@/ws/hub'
import {
  DEFAULT_SETTLEMENT_TIMEOUT_MS,
  FAST_PROBE_TIMEOUT_MS,
  OfflineTimeoutError,
  formatOfflineReason,
  isAdminTransportOfflineError,
  isBackendOfflineError,
  markBackendOffline,
  markBackendOnline,
  probeBackendReachability,
  resetReachabilityState,
  useBackendReachability,
  withOfflineSettlement,
  writeFailureText,
} from '../offline-guard'

describe('offline-guard', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    resetReachabilityState()
    link.health = 'unknown'
    link.ws = 'idle'
    link.sync = 'idle'
    link.error = ''
  })

  afterEach(() => {
    vi.useRealTimers()
    vi.restoreAllMocks()
    resetReachabilityState()
    link.health = 'unknown'
    link.ws = 'idle'
    link.sync = 'idle'
    link.error = ''
  })

  describe('isBackendOfflineError', () => {
    it('准确识别离线/断连/超时/网关不可用异常', () => {
      expect(isBackendOfflineError(new OfflineTimeoutError(3500))).toBe(true)
      expect(isBackendOfflineError(new ApiError('无法连接 admin（2001）', 0))).toBe(true)
      expect(isBackendOfflineError(new ApiError('请求超时', 0))).toBe(true)
      expect(isBackendOfflineError(new ApiError('Bad Gateway', 502))).toBe(true)
      expect(isBackendOfflineError(new ApiError('Service Unavailable', 503))).toBe(true)
      expect(isBackendOfflineError(new ApiError('Gateway Timeout', 504))).toBe(true)
      expect(isBackendOfflineError(new TypeError('Failed to fetch'))).toBe(true)
      expect(isBackendOfflineError(Object.assign(new Error('connect failed'), { code: 'ECONNREFUSED' }))).toBe(true)
      expect(isBackendOfflineError({ cause: { code: 'ETIMEDOUT' } })).toBe(true)
    })

    it('不将业务 4xx/500 或用户主动取消误判为后端离线', () => {
      expect(isBackendOfflineError(new ApiError('请求已取消', 0))).toBe(false)
      expect(isBackendOfflineError(new ApiError('bad request', 400))).toBe(false)
      expect(isBackendOfflineError(new ApiError('unauthorized', 401))).toBe(false)
      expect(isBackendOfflineError(new ApiError('forbidden', 403))).toBe(false)
      expect(isBackendOfflineError(new ApiError('not found', 404))).toBe(false)
      expect(isBackendOfflineError(new ApiError('internal error', 500))).toBe(false)
      expect(isBackendOfflineError(new Error('invalid symbol format'))).toBe(false)
      expect(isBackendOfflineError(null)).toBe(false)
    })

    it('formatOfflineReason 返回规范中文离线说明', () => {
      expect(formatOfflineReason(new OfflineTimeoutError(1500))).toContain('1500ms')
      expect(formatOfflineReason(new ApiError('Bad Gateway', 503))).toContain('503')
      expect(formatOfflineReason(new TypeError('Failed to fetch'))).toContain('离线或不可达')
    })
  })

  describe('withOfflineSettlement', () => {
    it('请求成功时收敛为 ready 并标记后端在线', async () => {
      const res = await withOfflineSettlement(async () => ({ items: [1, 2] }))
      expect(res).toEqual({
        ok: true,
        status: 'ready',
        data: { items: [1, 2] },
        offline: false,
        timedOut: false,
        error: null,
        reason: '',
      })
    })

    it('挂起请求在 timeoutMs（默认 3500ms）后立即中止并收敛为 offline', async () => {
      let aborted = false
      const pending = withOfflineSettlement(
        (signal) =>
          new Promise<string>((_resolve, reject) => {
            signal.addEventListener('abort', () => {
              aborted = true
              reject(new ApiError('请求已取消', 0))
            })
          }),
      )

      await vi.advanceTimersByTimeAsync(DEFAULT_SETTLEMENT_TIMEOUT_MS + 10)
      const res = await pending
      expect(aborted).toBe(true)
      expect(res.ok).toBe(false)
      expect(res.status).toBe('offline')
      expect(res.offline).toBe(true)
      expect(res.timedOut).toBe(true)
      expect(res.data).toBeNull()
    })

    it('确认离线后后续并发面板在 0ms 快败为 offline，不再重复挂起；支持 fastFailIfOffline=false 强制重试', async () => {
      const first = await withOfflineSettlement(async () => {
        throw new ApiError('无法连接 admin（2001）', 0)
      })
      expect(first.status).toBe('offline')

      const spy = vi.fn(async () => 'should-not-run')
      const second = await withOfflineSettlement(spy, 3500)
      expect(second.status).toBe('offline')
      expect(second.offline).toBe(true)
      expect(spy).not.toHaveBeenCalled()

      const forced = await withOfflineSettlement(async () => 'recovered', {
        timeoutMs: 1200,
        fastFailIfOffline: false,
      })
      expect(forced.ok).toBe(true)
      expect(forced.status).toBe('ready')
      expect(forced.data).toBe('recovered')
    })

    it('业务 4xx/500 返回 error 而非 offline，且不触发离线熔断', async () => {
      const res = await withOfflineSettlement(async () => {
        throw new ApiError('参数非法', 400)
      })
      expect(res.ok).toBe(false)
      expect(res.status).toBe('error')
      expect(res.offline).toBe(false)
      expect(res.reason).toBe('参数非法')

      const next = await withOfflineSettlement(async () => 'ok')
      expect(next.ok).toBe(true)
      expect(next.data).toBe('ok')
    })

    it('调用方主动取消不标记离线', async () => {
      const ctrl = new AbortController()
      const promise = withOfflineSettlement(
        (signal) =>
          new Promise<string>((_resolve, reject) => {
            signal.addEventListener('abort', () => reject(new ApiError('请求已取消', 0)))
          }),
        { signal: ctrl.signal, timeoutMs: 3500 },
      )
      ctrl.abort()
      const res = await promise
      expect(res.ok).toBe(false)
      expect(res.status).toBe('error')
      expect(res.offline).toBe(false)
    })

    it('单路由 HTTP 503 仅就地收敛为 offline，不触发全局熔断连坐其他健康调用', async () => {
      const err503 = new ApiError('failed to compute microstructure', 503)
      expect(isBackendOfflineError(err503)).toBe(true)
      expect(isAdminTransportOfflineError(err503)).toBe(false)

      const first = await withOfflineSettlement(async () => {
        throw err503
      })
      expect(first.ok).toBe(false)
      expect(first.status).toBe('offline')
      expect(first.offline).toBe(true)
      expect(first.timedOut).toBe(false)

      // 紧随其后的其他健康接口必须正常执行并返回 ready，不得被 503 连坐快败
      const healthySpy = vi.fn(async () => ({ portfolio: 'ok' }))
      const second = await withOfflineSettlement(healthySpy)
      expect(healthySpy).toHaveBeenCalledTimes(1)
      expect(second.ok).toBe(true)
      expect(second.status).toBe('ready')
      expect(second.data).toEqual({ portfolio: 'ok' })
    })

    it('后端刚通过时，一个慢接口只影响自己：给足时间，超时也不连坐其他面板', async () => {
      const probe = vi.spyOn(globalThis, 'fetch').mockResolvedValue(new Response('ok', { status: 200 }))
      await withOfflineSettlement(async () => 1)
      const slow = withOfflineSettlement(() => new Promise((r) => setTimeout(() => r('报表'), 1500)), { timeoutMs: 1200 })
      await vi.advanceTimersByTimeAsync(1600)
      expect((await slow).ok).toBe(true)

      const hung = withOfflineSettlement(() => new Promise(() => {}), { timeoutMs: 1200 })
      await vi.advanceTimersByTimeAsync(8100)
      const res = await hung
      expect(res.timedOut).toBe(true)
      const other = vi.fn(async () => '账户')
      expect((await withOfflineSettlement(other)).ok).toBe(true)
      expect(other).toHaveBeenCalledTimes(1)
      expect(probe).toHaveBeenCalled()
    })

    it('写操作超时说成「结果未知」，业务拒绝保留原因', () => {
      expect(writeFailureText({ offline: true, timedOut: true, reason: '响应超时' })).toContain('可能已经生效')
      expect(writeFailureText({ offline: false, timedOut: false, reason: '无权限' })).toBe('无权限')
    })
  })

  describe('probeBackendReachability & useBackendReachability', () => {
    it('快速探活在 <1.5s（1200ms）内收敛悬挂请求为 offline', async () => {
      expect(FAST_PROBE_TIMEOUT_MS).toBeLessThan(1500)
      const p = probeBackendReachability({
        probeFn: () => new Promise<boolean>(() => {}),
      })
      await vi.advanceTimersByTimeAsync(FAST_PROBE_TIMEOUT_MS + 10)
      const ok = await p
      expect(ok).toBe(false)
    })

    it('响应式联动 ws/hub link.health 并在恢复探测后切回 online，作用域销毁时清理定时器', async () => {
      const scope = effectScope()
      let reach!: ReturnType<typeof useBackendReachability>
      const probeFn = vi.fn(async () => false)

      scope.run(() => {
        reach = useBackendReachability({
          probeIntervalMs: 2000,
          probeFn,
        })
      })

      expect(reach.state.value).toBe('unknown')

      link.health = 'down'
      await Promise.resolve()
      expect(reach.isOffline.value).toBe(true)
      expect(reach.reason.value).toContain('2001')

      // 后端恢复
      link.health = 'ok'
      link.ws = 'open'
      link.sync = 'ready'
      await Promise.resolve()
      expect(reach.isOnline.value).toBe(true)
      expect(reach.wsLive.value).toBe(true)
      expect(reach.reason.value).toBe('')

      // 显式离线与恢复探测
      markBackendOffline('自定义离线')
      expect(reach.isOffline.value).toBe(true)
      probeFn.mockResolvedValueOnce(true)
      const recovered = await reach.probe(true)
      expect(recovered).toBe(true)
      expect(reach.isOnline.value).toBe(true)

      markBackendOnline()
      const callsBeforeDispose = probeFn.mock.calls.length
      scope.stop()
      await vi.advanceTimersByTimeAsync(6000)
      expect(probeFn.mock.calls.length).toBe(callsBeforeDispose)
    })

    it('陈旧 link.health=down 下，probe(true) 成功立即切回 online 并放行后续默认 withOfflineSettlement', async () => {
      link.health = 'down'
      const scope = effectScope()
      let reach!: ReturnType<typeof useBackendReachability>
      const probeFn = vi.fn(async () => true)

      scope.run(() => {
        reach = useBackendReachability({ probeFn })
      })

      expect(reach.isOffline.value).toBe(true)

      // 此时 ws/hub 5s 轮询尚未刷新（link.health 仍为 'down'），但主动 /healthz 探活已恢复
      const recovered = await reach.probe(true)
      expect(recovered).toBe(true)
      expect(link.health).toBe('down')
      expect(reach.isOnline.value).toBe(true)
      expect(reach.isOffline.value).toBe(false)

      // 随后的默认 withOfflineSettlement 必须真正执行并收敛为 ready（而非被陈旧 link.health 快败）
      const fn = vi.fn(async () => ({ ok: 1 }))
      const settled = await withOfflineSettlement(fn)
      expect(fn).toHaveBeenCalledTimes(1)
      expect(settled.ok).toBe(true)
      expect(settled.status).toBe('ready')
      expect(settled.data).toEqual({ ok: 1 })

      scope.stop()
    })
  })
})
