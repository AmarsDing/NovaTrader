import { onPush, subscribe, type MarketInterest, type WsPushMessage, type WsTopic } from '@/ws/hub'
import { serverNow } from '@/utils/server-clock'
import type { Identifier, Pulse } from './types'

export interface BindPulsesOptions {
  /**
   * 可选的定向行情兴趣（仅 symbol / symbols / freq 生效；绝不转发 wildcard:true）。
   * 未提供具体标的时，严禁发起无过滤 subscribe('market')，避免劫持全局 market_filters 收窄！
   */
  marketInterest?: MarketInterest
}

/** 清洗并提取有效标的集合，强制剥离 wildcard 防止劫持全局行情过滤。 */
function normalizeScopedInterest(interest?: MarketInterest): MarketInterest | null {
  if (!interest) return null
  const raw: string[] = []
  if (typeof interest.symbol === 'string') raw.push(interest.symbol)
  if (Array.isArray(interest.symbols)) {
    for (const s of interest.symbols) {
      if (typeof s === 'string') raw.push(s)
    }
  }
  const symbols = [...new Set(raw.map((s) => s.trim()).filter(Boolean))]
  if (!symbols.length) return null
  const freq = interest.freq?.trim() || undefined
  return freq ? { symbols, freq } : { symbols }
}

/** 把一帧推送收成脉冲。没有标识符的帧返回 null，不进场景。 */
export function pulseFromPush(msg: { topic: string; data: unknown; metadata?: unknown }, at: number): Pulse | null {
  if (msg.topic === 'resume' || msg.topic === 'position') return null
  const data = msg.data && typeof msg.data === 'object' ? (msg.data as Record<string, unknown>) : {}
  const metadata = msg.metadata && typeof msg.metadata === 'object' ? (msg.metadata as Record<string, unknown>) : {}
  const event = {
    eventId: text(metadata, 'event_id'),
    traceId: text(metadata, 'trace_id'),
    subject: text(metadata, 'subject'),
    sourceTime: text(metadata, 'source_time'),
    receivedAt: text(metadata, 'received_at'),
  }
  const pulse = (from: string, to: string, identifier: Identifier) => ({
    ...makePulse(from, to, identifier, at, event.eventId),
    ...event,
  })
  if (msg.topic === 'brain') {
    const trace = event.traceId || text(data, 'traceId', 'trace_id')
    if (trace) return pulse('service:brain', 'post:model', { kind: 'trace', value: trace })
    const symbol = text(data, 'symbol')
    if (symbol) return pulse('service:brain', 'post:model', { kind: 'symbol', value: symbol })
    return null
  }
  if (msg.topic === 'signal') {
    const id = text(data, 'signal_id', 'signalId', 'id') || text(data, 'stock_code', 'stockCode', 'symbol')
    if (!id) return null
    return pulse('post:model', 'post:desk', { kind: 'signal', value: id })
  }
  if (msg.topic === 'market') {
    const symbol = text(data, 'symbol')
    if (symbol) return pulse('service:market', 'post:scan', { kind: 'symbol', value: symbol })
    // SnapshotMeta 是数据批次；只在真实批次身份存在时呈现，不能造出证券代码。
    const source = text(data, 'source')
    const seq = text(data, 'seq')
    const asOf = text(data, 'as_of', 'asOf')
    if (source && seq && asOf) {
      return pulse('service:market', 'post:scan', { kind: 'source', value: `${source} · 批次 ${seq}` })
    }
    return null
  }
  if (msg.topic === 'alert') {
    const kind = text(data, 'kind', 'type')
    if (!kind) return null
    return pulse('post:risk', 'book:center', { kind: 'rule', value: kind })
  }
  return null
}

/**
 * 订阅智脑脉冲并监听全链路推送。
 * CRITICAL WS FIX：绝不发起无过滤 subscribe('market')，仅当显式传入具体标的时才定向订阅 market_filters，
 * 彻底杜绝监控页打开后劫持主交易台/图表区的全局 market_filters 收窄。
 */
export function bindPulses(
  onPulse: (pulse: Pulse) => void,
  onDomain: (topic: WsTopic) => void | Promise<void>,
  options?: BindPulsesOptions,
): () => void {
  const scoped = normalizeScopedInterest(options?.marketInterest)
  const offMarket = scoped ? subscribe('market', scoped) : () => {}
  const offBrain = subscribe('brain')
  const offPush = onPush((msg: WsPushMessage) => {
    if (!['position', 'signal', 'alert', 'market', 'brain'].includes(msg.topic)) return
    /* P2-10：脉冲戳与 MonitorView 的 nowMs 同走服务端钟——过期与新鲜度比较的是「nowMs − at」，两钟混算会吃整机漂移。 */
    const next = pulseFromPush(msg, serverNow())
    if (next) onPulse(next)
    return onDomain(msg.topic as WsTopic)
  })
  return () => {
    offMarket()
    offBrain()
    offPush()
  }
}

/** 动态定向订阅监控页当前关注标的集合；标的为空时返回空退订（永不触发全量订阅）。 */
export function subscribeScopedMarket(symbols: readonly string[], freq?: string): () => void {
  const scoped = normalizeScopedInterest({ symbols, freq })
  if (!scoped) return () => {}
  return subscribe('market', scoped)
}

function makePulse(from: string, to: string, identifier: Identifier, at: number, eventId = ''): Pulse {
  return {
    id: eventId ? `event:${eventId}` : `${from}>${to}:${identifier.kind}:${identifier.value}:${at}`,
    from,
    to,
    identifier,
    at,
  }
}

function text(data: Record<string, unknown>, ...keys: string[]): string {
  for (const key of keys) {
    const value = data[key]
    if (typeof value === 'string' && value.trim()) return value.trim()
    if (typeof value === 'number' && Number.isFinite(value)) return String(value)
  }
  return ''
}
