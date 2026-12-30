/**
 * 独立 SSE (`text/event-stream`) 流式客户端与 Brain Checkpoint 控制模块。
 *
 * 工程纪律（综合升级总方案 §4.1）：
 * - 基于 fetch POST 流读取，与 2003 高频行情 WebSocket 物理隔离；
 * - token_delta 默认 50ms 按 channel 批刷合并（防止 122B/7B 高速吐字压垮主线程），
 *   遇到非 delta 事件或终态帧前自动同步 flush，保证严格因果序；
 * - AbortController 秒停：调用 handle.abort() 立即中断 fetch 释放 DGX Spark GPU 算力，
 *   并清理全部批刷定时器与流阅读器；
 * - 支持 thread_id 断点续连（自动或手动调 POST /api/brain/checkpoints/:thread_id/resume）；
 * - 严格遵守「没取到 ≠ 0」：所有可选数值字段为 number | null。
 */
import { ApiError, request } from '@/api/http'
import { getHttpPort, httpBase } from '@/utils/endpoint'
import { asList, num, pick, type RawRecord } from '@/utils/format'
import { getToken } from '@/utils/token'

export type ComputeMode = 'fast' | 'standard' | 'deep'

export type CheckpointStatus = 'running' | 'paused' | 'done' | 'aborted' | 'failed'

export type SseTerminalEventName = 'done' | 'paused' | 'aborted' | 'failed'

export type SseLifecycleEventName =
  | 'run_started'
  | 'step_update'
  | 'token_delta'
  | 'missing_tasks'
  | 'validation_result'
  | 'inline_cards'
  | SseTerminalEventName

export interface SseCompletedStage {
  stage: string
  agent: string
  tool: string
  status: string
  elapsedMs: number | null
  output?: RawRecord
  at: string
}

export interface SseMissingTask {
  id: string
  stage: string
  tool: string
  params?: RawRecord
  reason: string
  retryCount: number | null
  recovered: boolean
  lastError: string
}

export interface SseValidationCheck {
  id: string
  kind: string
  field: string
  claim: string
  expected: string
  passed: boolean
  severity: 'error' | 'warn' | string
  message: string
}

export interface SseValidationReport {
  passed: boolean
  degraded: boolean
  repairAttempted: boolean
  repairSucceeded: boolean
  checks: SseValidationCheck[]
  failedCount: number | null
  summary: string
}

export interface SseInlineCard {
  id: string
  type: 'prefill_order_trial' | 'set_alert_rule' | 'evidence_jump' | string
  title: string
  subtitle: string
  symbol: string
  readOnlyPrefill: boolean
  /** 安全红线：恒为 false，大模型与内联卡片永不自动下单。 */
  autoExecute: false
  payload: RawRecord
}

export interface SseTokenTelemetry {
  promptTokens: number | null
  completionTokens: number | null
  totalTokens: number | null
  toolCalls: number | null
  llmCalls: number | null
  elapsedMs: number | null
  stageLatencyMs: Record<string, number | null>
}

export interface RunCheckpoint {
  threadId: string
  kind: string
  symbol: string
  mode: ComputeMode | string
  status: CheckpointStatus | string
  completedStages: SseCompletedStage[]
  missingTasks: SseMissingTask[]
  validatorChecks: SseValidationCheck[]
  tokenUsage: SseTokenTelemetry
  requestMeta?: RawRecord
  createdAt: string
  updatedAt: string
}

export interface RunStartedEvent {
  event: 'run_started'
  id: string
  threadId: string
  kind: string
  symbol: string
  mode: string
  resumed: boolean
  startedAt: string
  raw: RawRecord
}

export interface StepUpdateEvent {
  event: 'step_update'
  id: string
  threadId: string
  stage: string
  agent: string
  tool: string
  status: string
  elapsedMs: number | null
  detail: string
  raw: RawRecord
}

export interface TokenDeltaEvent {
  event: 'token_delta'
  id: string
  threadId: string
  channel: string
  delta: string
  /** 本次 50ms 批刷合并的原始分片数。 */
  batchCount: number
}

export interface MissingTasksEvent {
  event: 'missing_tasks'
  id: string
  threadId: string
  items: SseMissingTask[]
  raw: RawRecord
}

export interface ValidationResultEvent {
  event: 'validation_result'
  id: string
  threadId: string
  report: SseValidationReport
  raw: RawRecord
}

export interface InlineCardsEvent {
  event: 'inline_cards'
  id: string
  threadId: string
  cards: SseInlineCard[]
  raw: RawRecord
}

export interface DoneEvent {
  event: 'done'
  id: string
  threadId: string
  status: 'done'
  mode: string
  symbol: string
  decisionId: number | null
  analysis: RawRecord | null
  debate: RawRecord | null
  answer: RawRecord | null
  validation: SseValidationReport | null
  inlineCards: SseInlineCard[]
  missingTasks: SseMissingTask[]
  tokenUsage: SseTokenTelemetry | null
  raw: RawRecord
}

export interface PausedEvent {
  event: 'paused'
  id: string
  threadId: string
  status: 'paused'
  completedStages: SseCompletedStage[]
  missingTasks: SseMissingTask[]
  reason: string
  raw: RawRecord
}

export interface AbortedEvent {
  event: 'aborted'
  id: string
  threadId: string
  status: 'aborted'
  completedStages: SseCompletedStage[]
  reason: string
  raw: RawRecord
}

export interface FailedEvent {
  event: 'failed'
  id: string
  threadId: string
  status: 'failed'
  error: string
  raw: RawRecord
}

export type SseTerminalEvent = DoneEvent | PausedEvent | AbortedEvent | FailedEvent

export type SseEvent =
  | RunStartedEvent
  | StepUpdateEvent
  | TokenDeltaEvent
  | MissingTasksEvent
  | ValidationResultEvent
  | InlineCardsEvent
  | SseTerminalEvent

export interface SseEventCallbacks {
  onRunStarted?: (ev: RunStartedEvent) => void
  onStepUpdate?: (ev: StepUpdateEvent) => void
  onTokenDelta?: (ev: TokenDeltaEvent) => void
  onMissingTasks?: (ev: MissingTasksEvent) => void
  onValidationResult?: (ev: ValidationResultEvent) => void
  onInlineCards?: (ev: InlineCardsEvent) => void
  onDone?: (ev: DoneEvent) => void
  onPaused?: (ev: PausedEvent) => void
  onAborted?: (ev: AbortedEvent) => void
  onFailed?: (ev: FailedEvent) => void
  onEvent?: (ev: SseEvent) => void
  onReconnect?: (info: { threadId: string; attempt: number; error: string }) => void
}

export interface SseRequestOptions extends SseEventCallbacks {
  method?: 'POST' | 'GET'
  body?: unknown
  headers?: Record<string, string>
  signal?: AbortSignal
  /** token_delta UI 批刷间隔（毫秒），默认 50ms。设为 0 则立即派发。 */
  throttleMs?: number
  /** 已知 thread_id（断点续传场景）。 */
  threadId?: string
  /** 非终态网络中断后是否自动按 thread_id 断点续连，默认 true。 */
  autoReconnect?: boolean
  /** 自动断点续连最大重试次数，默认 2。 */
  maxReconnects?: number
  /** 断线重连基础退避（毫秒），默认 600ms。 */
  reconnectDelayMs?: number
  /** 覆盖默认重连路径构造器（默认 `/api/brain/checkpoints/${threadId}/resume`）。 */
  reconnectPath?: (threadId: string) => string
  /** 可注入自定义 fetch（便于单测 mock）。 */
  fetchImpl?: typeof fetch
}

export interface SseStreamHandle {
  /** 当前捕获或指定的 thread_id（未收到 run_started 前可能为空串）。 */
  readonly threadId: string
  /** 流是否仍处于活跃状态。 */
  isActive: () => boolean
  /** 立即冲刷待合并的 token_delta 缓冲。 */
  flush: () => void
  /** 立即中止底层 HTTP 流并清理定时器（秒停）。 */
  abort: () => void
  /** 流结束（收到终态帧或中止/错误）时兑现的 Promise。 */
  readonly done: Promise<SseTerminalEvent | null>
}

export interface RawSseFrame {
  id: string
  event: string
  data: string
  retry: number | null
}

/**
 * 纯函数流式 SSE 帧解析器：
 * - 兼容 `\r\n` 与 `\n`；
 * - 兼容多行 `data:` 拼接、注释行（`: ...`）、跨 chunk 拆分的 UTF-8 与行尾；
 * - 遇空行派发一帧。
 */
export function createSseParser(onFrame: (frame: RawSseFrame) => void): {
  feed: (chunk: string) => void
  end: () => void
} {
  let buffer = ''
  let eventName = ''
  let eventId = ''
  let retry: number | null = null
  let dataLines: string[] = []

  function dispatch() {
    if (!dataLines.length && !eventName && !eventId) return
    const frame: RawSseFrame = {
      id: eventId,
      event: eventName || 'message',
      data: dataLines.join('\n'),
      retry,
    }
    eventName = ''
    eventId = ''
    retry = null
    dataLines = []
    onFrame(frame)
  }

  function processLine(line: string) {
    if (line === '') {
      dispatch()
      return
    }
    if (line.startsWith(':')) return
    const colon = line.indexOf(':')
    const field = colon === -1 ? line : line.slice(0, colon)
    let value = colon === -1 ? '' : line.slice(colon + 1)
    if (value.startsWith(' ')) value = value.slice(1)
    switch (field) {
      case 'event':
        eventName = value.trim()
        break
      case 'id':
        if (!value.includes('\0')) eventId = value
        break
      case 'data':
        dataLines.push(value)
        break
      case 'retry': {
        const parsed = /^\d+$/.test(value.trim()) ? Number(value.trim()) : null
        if (parsed !== null && Number.isFinite(parsed)) retry = parsed
        break
      }
      default:
        break
    }
  }

  function feed(chunk: string) {
    if (!chunk) return
    buffer += chunk
    let start = 0
    for (let i = 0; i < buffer.length; i++) {
      const ch = buffer[i]
      if (ch === '\n') {
        const line = buffer.slice(start, i)
        processLine(line.endsWith('\r') ? line.slice(0, -1) : line)
        start = i + 1
      } else if (ch === '\r') {
        // 如果 '\r' 在缓冲最末尾，留给下一 chunk 判断是否为 '\r\n'
        if (i + 1 === buffer.length) break
        if (buffer[i + 1] === '\n') {
          processLine(buffer.slice(start, i))
          i += 1
          start = i + 1
        } else {
          processLine(buffer.slice(start, i))
          start = i + 1
        }
      }
    }
    buffer = buffer.slice(start)
  }

  function end() {
    if (buffer.length > 0) {
      const trailing = buffer.endsWith('\r') ? buffer.slice(0, -1) : buffer
      buffer = ''
      if (trailing.length > 0) processLine(trailing)
    }
    dispatch()
  }

  return { feed, end }
}

/* ---------- 载荷归一（严守「没取到 ≠ 0」） ---------- */

function asRecord(v: unknown): RawRecord {
  return v && typeof v === 'object' && !Array.isArray(v) ? (v as RawRecord) : {}
}

function normalizeCompletedStage(raw: RawRecord): SseCompletedStage {
  return {
    stage: pick<string>(raw, 'stage') || '',
    agent: pick<string>(raw, 'agent') || '',
    tool: pick<string>(raw, 'tool') || '',
    status: pick<string>(raw, 'status') || '',
    elapsedMs: num(pick(raw, 'elapsedMs', 'elapsed_ms')),
    output: raw.output && typeof raw.output === 'object' ? (raw.output as RawRecord) : undefined,
    at: pick<string>(raw, 'at') || '',
  }
}

function normalizeMissingTask(raw: RawRecord): SseMissingTask {
  return {
    id: pick<string>(raw, 'id') || '',
    stage: pick<string>(raw, 'stage') || '',
    tool: pick<string>(raw, 'tool') || '',
    params: raw.params && typeof raw.params === 'object' ? (raw.params as RawRecord) : undefined,
    reason: pick<string>(raw, 'reason') || '',
    retryCount: num(pick(raw, 'retryCount', 'retry_count')),
    recovered: Boolean(raw.recovered),
    lastError: pick<string>(raw, 'lastError', 'last_error') || '',
  }
}

function normalizeValidationCheck(raw: RawRecord): SseValidationCheck {
  return {
    id: pick<string>(raw, 'id') || '',
    kind: pick<string>(raw, 'kind') || '',
    field: pick<string>(raw, 'field') || '',
    claim: pick<string>(raw, 'claim') || '',
    expected: pick<string>(raw, 'expected') || '',
    passed: Boolean(raw.passed),
    severity: pick<string>(raw, 'severity') || 'warn',
    message: pick<string>(raw, 'message') || '',
  }
}

function normalizeValidationReport(raw: RawRecord): SseValidationReport {
  return {
    passed: Boolean(raw.passed),
    degraded: Boolean(raw.degraded),
    repairAttempted: Boolean(raw.repairAttempted ?? raw.repair_attempted),
    repairSucceeded: Boolean(raw.repairSucceeded ?? raw.repair_succeeded),
    checks: asList<RawRecord>(raw, 'checks').map(normalizeValidationCheck),
    failedCount: num(pick(raw, 'failedCount', 'failed_count')),
    summary: pick<string>(raw, 'summary') || '',
  }
}

function normalizeInlineCard(raw: RawRecord): SseInlineCard {
  return {
    id: pick<string>(raw, 'id') || '',
    type: pick<string>(raw, 'type') || '',
    title: pick<string>(raw, 'title') || '',
    subtitle: pick<string>(raw, 'subtitle') || '',
    symbol: pick<string>(raw, 'symbol') || '',
    readOnlyPrefill: raw.readOnlyPrefill !== false && raw.read_only_prefill !== false,
    autoExecute: false,
    payload: asRecord(raw.payload),
  }
}

function normalizeTokenTelemetry(raw: RawRecord): SseTokenTelemetry {
  const stageRaw = asRecord(raw.stageLatencyMs ?? raw.stage_latency_ms)
  const stageLatencyMs: Record<string, number | null> = {}
  for (const [k, v] of Object.entries(stageRaw)) {
    stageLatencyMs[k] = num(v)
  }
  return {
    promptTokens: num(pick(raw, 'promptTokens', 'prompt_tokens')),
    completionTokens: num(pick(raw, 'completionTokens', 'completion_tokens')),
    totalTokens: num(pick(raw, 'totalTokens', 'total_tokens')),
    toolCalls: num(pick(raw, 'toolCalls', 'tool_calls')),
    llmCalls: num(pick(raw, 'llmCalls', 'llm_calls')),
    elapsedMs: num(pick(raw, 'elapsedMs', 'elapsed_ms')),
    stageLatencyMs,
  }
}

export function normalizeRunCheckpoint(raw: RawRecord): RunCheckpoint {
  return {
    threadId: pick<string>(raw, 'threadId', 'thread_id') || '',
    kind: pick<string>(raw, 'kind') || '',
    symbol: pick<string>(raw, 'symbol') || '',
    mode: pick<string>(raw, 'mode') || '',
    status: pick<string>(raw, 'status') || '',
    completedStages: asList<RawRecord>(raw, 'completedStages', 'completed_stages').map(normalizeCompletedStage),
    missingTasks: asList<RawRecord>(raw, 'missingTasks', 'missing_tasks').map(normalizeMissingTask),
    validatorChecks: asList<RawRecord>(raw, 'validatorChecks', 'validator_checks').map(normalizeValidationCheck),
    tokenUsage: normalizeTokenTelemetry(asRecord(raw.tokenUsage ?? raw.token_usage)),
    requestMeta: raw.requestMeta && typeof raw.requestMeta === 'object'
      ? (raw.requestMeta as RawRecord)
      : raw.request_meta && typeof raw.request_meta === 'object'
        ? (raw.request_meta as RawRecord)
        : undefined,
    createdAt: pick<string>(raw, 'createdAt', 'created_at') || '',
    updatedAt: pick<string>(raw, 'updatedAt', 'updated_at') || '',
  }
}

function parseFrameJson(rawData: string): RawRecord {
  const text = rawData.trim()
  if (!text) return {}
  try {
    const parsed: unknown = JSON.parse(text)
    return asRecord(parsed)
  } catch {
    return { text }
  }
}

function resolveUrl(path: string): string {
  if (/^https?:\/\//i.test(path)) return path
  const base = httpBase()
  return `${base}${path.startsWith('/') ? path : `/${path}`}`
}

function sleep(ms: number, signal: AbortSignal): Promise<void> {
  return new Promise((resolve, reject) => {
    if (signal.aborted) {
      reject(new ApiError('请求已取消', 0))
      return
    }
    const timer = setTimeout(() => {
      signal.removeEventListener('abort', onAbort)
      resolve()
    }, ms)
    const onAbort = () => {
      clearTimeout(timer)
      reject(new ApiError('请求已取消', 0))
    }
    signal.addEventListener('abort', onAbort, { once: true })
  })
}

const DEFAULT_THROTTLE_MS = 50
const DEFAULT_RECONNECT_DELAY_MS = 600

/**
 * 打开一个支持 POST JSON、50ms 批刷、AbortController 秒停与 thread_id 断点续连的 SSE 流。
 */
export function openSseStream(path: string, options: SseRequestOptions = {}): SseStreamHandle {
  const throttleMs = options.throttleMs ?? DEFAULT_THROTTLE_MS
  const autoReconnect = options.autoReconnect ?? true
  const maxReconnects = options.maxReconnects ?? 2
  const reconnectDelayMs = options.reconnectDelayMs ?? DEFAULT_RECONNECT_DELAY_MS
  const fetchFn = options.fetchImpl ?? fetch
  const reconnectPath = options.reconnectPath ?? ((id: string) => `/api/brain/checkpoints/${encodeURIComponent(id)}/resume`)

  const ctrl = new AbortController()
  let active = true
  let currentThreadId = (options.threadId ?? '').trim()
  let terminal: SseTerminalEvent | null = null
  let flushTimer: ReturnType<typeof setTimeout> | null = null
  let activeReader: ReadableStreamDefaultReader<Uint8Array> | null = null

  // 按 channel 聚合 50ms 内的 token_delta，保持首次到达的 channel 顺序。
  const pendingDeltas = new Map<string, { delta: string; count: number; lastId: string; threadId: string }>()

  const onExternalAbort = () => abort()
  if (options.signal) {
    if (options.signal.aborted) ctrl.abort()
    else options.signal.addEventListener('abort', onExternalAbort, { once: true })
  }

  function clearFlushTimer() {
    if (flushTimer !== null) {
      clearTimeout(flushTimer)
      flushTimer = null
    }
  }

  function flush() {
    clearFlushTimer()
    if (ctrl.signal.aborted) {
      pendingDeltas.clear()
      return
    }
    if (pendingDeltas.size === 0) return
    const batch = [...pendingDeltas.entries()]
    pendingDeltas.clear()
    for (const [channel, item] of batch) {
      if (ctrl.signal.aborted) return
      const ev: TokenDeltaEvent = {
        event: 'token_delta',
        id: item.lastId,
        threadId: item.threadId || currentThreadId,
        channel,
        delta: item.delta,
        batchCount: item.count,
      }
      options.onTokenDelta?.(ev)
      options.onEvent?.(ev)
    }
  }

  function enqueueDelta(channel: string, delta: string, id: string, threadId: string) {
    if (ctrl.signal.aborted) return
    const key = channel || 'default'
    const prev = pendingDeltas.get(key)
    if (prev) {
      prev.delta += delta
      prev.count += 1
      prev.lastId = id || prev.lastId
      if (threadId) prev.threadId = threadId
    } else {
      pendingDeltas.set(key, { delta, count: 1, lastId: id, threadId })
    }
    if (throttleMs <= 0) {
      flush()
      return
    }
    if (flushTimer === null) {
      flushTimer = setTimeout(() => {
        flushTimer = null
        flush()
      }, throttleMs)
    }
  }

  function emitLifecycle(ev: SseEvent) {
    if (ctrl.signal.aborted) return
    // 任何非 delta 事件到来前必须先冲刷待发 token_delta，保证严格事件时序。
    if (ev.event !== 'token_delta') flush()
    if (ctrl.signal.aborted) return
    switch (ev.event) {
      case 'run_started':
        options.onRunStarted?.(ev)
        break
      case 'step_update':
        options.onStepUpdate?.(ev)
        break
      case 'missing_tasks':
        options.onMissingTasks?.(ev)
        break
      case 'validation_result':
        options.onValidationResult?.(ev)
        break
      case 'inline_cards':
        options.onInlineCards?.(ev)
        break
      case 'done':
        terminal = ev
        options.onDone?.(ev)
        break
      case 'paused':
        terminal = ev
        options.onPaused?.(ev)
        break
      case 'aborted':
        terminal = ev
        options.onAborted?.(ev)
        break
      case 'failed':
        terminal = ev
        options.onFailed?.(ev)
        break
      case 'token_delta':
        options.onTokenDelta?.(ev)
        break
    }
    options.onEvent?.(ev)
  }

  function handleFrame(frame: RawSseFrame) {
    if (ctrl.signal.aborted) return
    const raw = parseFrameJson(frame.data)
    const tid = pick<string>(raw, 'threadId', 'thread_id') || currentThreadId
    if (tid) currentThreadId = tid

    const eventName = frame.event as SseLifecycleEventName
    switch (eventName) {
      case 'run_started':
        emitLifecycle({
          event: 'run_started',
          id: frame.id,
          threadId: tid,
          kind: pick<string>(raw, 'kind') || '',
          symbol: pick<string>(raw, 'symbol') || '',
          mode: pick<string>(raw, 'mode') || '',
          resumed: Boolean(raw.resumed),
          startedAt: pick<string>(raw, 'startedAt', 'started_at') || '',
          raw,
        })
        return

      case 'step_update':
        emitLifecycle({
          event: 'step_update',
          id: frame.id,
          threadId: tid,
          stage: pick<string>(raw, 'stage') || '',
          agent: pick<string>(raw, 'agent') || '',
          tool: pick<string>(raw, 'tool') || '',
          status: pick<string>(raw, 'status') || '',
          elapsedMs: num(pick(raw, 'elapsedMs', 'elapsed_ms')),
          detail: pick<string>(raw, 'detail') || '',
          raw,
        })
        return

      case 'token_delta': {
        const channel = pick<string>(raw, 'channel') || 'default'
        const delta = typeof raw.delta === 'string' ? raw.delta : typeof raw.text === 'string' ? raw.text : ''
        if (delta) enqueueDelta(channel, delta, frame.id, tid)
        return
      }

      case 'missing_tasks':
        emitLifecycle({
          event: 'missing_tasks',
          id: frame.id,
          threadId: tid,
          items: asList<RawRecord>(raw, 'items', 'missing_tasks', 'missingTasks').map(normalizeMissingTask),
          raw,
        })
        return

      case 'validation_result':
        emitLifecycle({
          event: 'validation_result',
          id: frame.id,
          threadId: tid,
          report: normalizeValidationReport(raw),
          raw,
        })
        return

      case 'inline_cards':
        emitLifecycle({
          event: 'inline_cards',
          id: frame.id,
          threadId: tid,
          cards: asList<RawRecord>(raw, 'cards', 'inline_cards', 'inlineCards').map(normalizeInlineCard),
          raw,
        })
        return

      case 'done':
        emitLifecycle({
          event: 'done',
          id: frame.id,
          threadId: tid,
          status: 'done',
          mode: pick<string>(raw, 'mode') || '',
          symbol: pick<string>(raw, 'symbol') || '',
          decisionId: num(pick(raw, 'decisionId', 'decision_id')),
          analysis: raw.analysis && typeof raw.analysis === 'object' ? (raw.analysis as RawRecord) : null,
          debate: raw.debate && typeof raw.debate === 'object' ? (raw.debate as RawRecord) : null,
          answer: raw.answer && typeof raw.answer === 'object' ? (raw.answer as RawRecord) : null,
          validation: raw.validation && typeof raw.validation === 'object' ? normalizeValidationReport(raw.validation as RawRecord) : null,
          inlineCards: asList<RawRecord>(raw, 'inlineCards', 'inline_cards').map(normalizeInlineCard),
          missingTasks: asList<RawRecord>(raw, 'missingTasks', 'missing_tasks').map(normalizeMissingTask),
          tokenUsage: raw.tokenUsage || raw.token_usage ? normalizeTokenTelemetry(asRecord(raw.tokenUsage ?? raw.token_usage)) : null,
          raw,
        })
        return

      case 'paused':
        emitLifecycle({
          event: 'paused',
          id: frame.id,
          threadId: tid,
          status: 'paused',
          completedStages: asList<RawRecord>(raw, 'completedStages', 'completed_stages').map(normalizeCompletedStage),
          missingTasks: asList<RawRecord>(raw, 'missingTasks', 'missing_tasks').map(normalizeMissingTask),
          reason: pick<string>(raw, 'reason') || '',
          raw,
        })
        return

      case 'aborted':
        emitLifecycle({
          event: 'aborted',
          id: frame.id,
          threadId: tid,
          status: 'aborted',
          completedStages: asList<RawRecord>(raw, 'completedStages', 'completed_stages').map(normalizeCompletedStage),
          reason: pick<string>(raw, 'reason') || '',
          raw,
        })
        return

      case 'failed':
        emitLifecycle({
          event: 'failed',
          id: frame.id,
          threadId: tid,
          status: 'failed',
          error: pick<string>(raw, 'error', 'message') || '流式研判失败',
          raw,
        })
        return

      default:
        return
    }
  }

  function abort() {
    if (!ctrl.signal.aborted) ctrl.abort()
    clearFlushTimer()
    pendingDeltas.clear()
    active = false
    const reader = activeReader
    activeReader = null
    if (reader) {
      void reader.cancel().catch(() => {
        /* reader already closed/cancelled */
      })
    }
  }

  async function consumeOnce(targetPath: string, method: 'POST' | 'GET', body: unknown) {
    const token = getToken()
    if (token.startsWith('local-')) throw new ApiError('本地预览无法启动在线研判。', 403)
    const headers = new Headers({
      Accept: 'text/event-stream',
      'Cache-Control': 'no-cache',
      ...options.headers,
    })
    if (body !== undefined && method !== 'GET') {
      headers.set('Content-Type', 'application/json')
    }
    if (token) headers.set('Authorization', `Bearer ${token}`)

    const res = await fetchFn(resolveUrl(targetPath), {
      method,
      headers,
      body: body !== undefined && method !== 'GET' ? JSON.stringify(body) : undefined,
      signal: ctrl.signal,
    })

    if (ctrl.signal.aborted) return

    if (!res.ok) {
      let msg = res.statusText || '流式请求失败'
      try {
        const text = await res.text()
        if (text) {
          const parsed = JSON.parse(text) as RawRecord
          msg = String(parsed.message || parsed.msg || parsed.error || msg)
        }
      } catch {
        /* 非 JSON 错误体忽略 */
      }
      throw new ApiError(msg, res.status)
    }

    if (!res.body) {
      const text = await res.text()
      if (ctrl.signal.aborted) return
      const parser = createSseParser(handleFrame)
      parser.feed(text)
      parser.end()
      flush()
      return
    }

    const reader = res.body.getReader()
    activeReader = reader
    const decoder = new TextDecoder('utf-8')
    const parser = createSseParser(handleFrame)
    try {
      while (!ctrl.signal.aborted) {
        const { value, done } = await reader.read()
        if (ctrl.signal.aborted || done) break
        if (value) {
          parser.feed(decoder.decode(value, { stream: true }))
        }
      }
      if (!ctrl.signal.aborted) {
        const tail = decoder.decode()
        if (tail) parser.feed(tail)
        parser.end()
        flush()
      }
    } finally {
      if (activeReader === reader) activeReader = null
      try {
        reader.releaseLock()
      } catch {
        /* already released */
      }
    }
  }

  const done = (async (): Promise<SseTerminalEvent | null> => {
    const initialMethod = options.method ?? 'POST'
    let attempt = 0
    try {
      while (!ctrl.signal.aborted) {
        const target = attempt === 0 ? path : reconnectPath(currentThreadId)
        const method: 'POST' | 'GET' = attempt === 0 ? initialMethod : 'POST'
        const body = attempt === 0 ? options.body : undefined
        try {
          await consumeOnce(target, method, body)
          if (terminal || ctrl.signal.aborted) break
          // 连接正常 EOF 但未收到终态帧：若有 thread_id 且允许断点续连则自动续跑。
          if (autoReconnect && currentThreadId && attempt < maxReconnects) {
            attempt += 1
            options.onReconnect?.({ threadId: currentThreadId, attempt, error: '连接提前结束，尝试断点续连' })
            await sleep(reconnectDelayMs * attempt, ctrl.signal)
            continue
          }
          break
        } catch (err) {
          if (ctrl.signal.aborted || (err as Error | null)?.name === 'AbortError') {
            break
          }
          // 4xx 业务/鉴权错误不可盲目重连
          if (err instanceof ApiError && err.status >= 400 && err.status < 500) {
            emitLifecycle({
              event: 'failed',
              id: '',
              threadId: currentThreadId,
              status: 'failed',
              error: err.message,
              raw: { status: err.status, error: err.message },
            })
            break
          }
          const errMsg = err instanceof Error ? err.message : `无法连接 admin（${getHttpPort()}）`
          if (autoReconnect && currentThreadId && attempt < maxReconnects) {
            attempt += 1
            options.onReconnect?.({ threadId: currentThreadId, attempt, error: errMsg })
            await sleep(reconnectDelayMs * attempt, ctrl.signal)
            continue
          }
          emitLifecycle({
            event: 'failed',
            id: '',
            threadId: currentThreadId,
            status: 'failed',
            error: errMsg,
            raw: { error: errMsg },
          })
          break
        }
      }
      return terminal
    } finally {
      flush()
      active = false
      options.signal?.removeEventListener('abort', onExternalAbort)
    }
  })()

  return {
    get threadId() {
      return currentThreadId
    },
    isActive: () => active,
    flush,
    abort,
    done,
  }
}

/* ---------- Brain SSE 与 Checkpoint 业务便捷方法 ---------- */

export interface AnalyzeStreamRequest {
  symbol: string
  name?: string
  trace_id?: string
  priority?: string
  rule_score?: number
  phase?: string
  mode?: ComputeMode
  thread_id?: string
  as_of?: string
  facts?: unknown[]
  intel?: unknown[]
  levels?: { entry?: number | null; stop_loss?: number | null; take_profit?: number | null }
}

export interface AskStreamRequest {
  decision_id?: number
  symbol?: string
  question: string
  pane?: string
  mode?: ComputeMode
  thread_id?: string
  levels?: { entry?: number | null; stop_loss?: number | null; take_profit?: number | null }
}

export interface RetryMissingRequest {
  task_id?: string
  tool?: string
  rerun?: boolean
}

export function streamBrainAnalyze(
  body: AnalyzeStreamRequest,
  options: Omit<SseRequestOptions, 'method' | 'body'> = {},
): SseStreamHandle {
  return openSseStream('/api/brain/analyze/stream', {
    ...options,
    method: 'POST',
    body,
    threadId: options.threadId ?? body.thread_id,
  })
}

export function streamBrainAsk(
  body: AskStreamRequest,
  options: Omit<SseRequestOptions, 'method' | 'body'> = {},
): SseStreamHandle {
  return openSseStream('/api/brain/ask/stream', {
    ...options,
    method: 'POST',
    body,
    threadId: options.threadId ?? body.thread_id,
  })
}

export function resumeBrainCheckpoint(
  threadId: string,
  options: Omit<SseRequestOptions, 'method' | 'body' | 'threadId'> = {},
): SseStreamHandle {
  return openSseStream(`/api/brain/checkpoints/${encodeURIComponent(threadId)}/resume`, {
    ...options,
    method: 'POST',
    threadId,
  })
}

export function retryBrainMissingStream(
  threadId: string,
  body: RetryMissingRequest = {},
  options: Omit<SseRequestOptions, 'method' | 'body' | 'threadId'> = {},
): SseStreamHandle {
  return openSseStream(`/api/brain/checkpoints/${encodeURIComponent(threadId)}/retry-missing`, {
    ...options,
    method: 'POST',
    body,
    threadId,
  })
}

export async function listBrainCheckpoints(limit = 50, scope?: 'recent'): Promise<RunCheckpoint[]> {
  const data = await request('/api/brain/checkpoints', { query: { limit, scope } })
  return asList<RawRecord>(data, 'items').map(normalizeRunCheckpoint)
}

export async function getBrainCheckpoint(threadId: string): Promise<RunCheckpoint> {
  const data = await request(`/api/brain/checkpoints/${encodeURIComponent(threadId)}`)
  return normalizeRunCheckpoint(asRecord(data))
}

export async function pauseBrainCheckpoint(threadId: string): Promise<RunCheckpoint> {
  const data = await request(`/api/brain/checkpoints/${encodeURIComponent(threadId)}/pause`, {
    method: 'POST',
    json: {},
  })
  return normalizeRunCheckpoint(asRecord(data))
}

export async function abortBrainCheckpoint(threadId: string): Promise<RunCheckpoint> {
  const data = await request(`/api/brain/checkpoints/${encodeURIComponent(threadId)}/abort`, {
    method: 'POST',
    json: {},
  })
  return normalizeRunCheckpoint(asRecord(data))
}
