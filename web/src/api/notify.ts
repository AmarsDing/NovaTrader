import { request } from '@/api/http'
import { asList, num, pick, type RawRecord } from '@/utils/format'
import { briefOf, causeKey } from '@/ui/alert-levels'
import type { NotifyMessage } from './types/notify'

export type { NotifyMessage } from './types/notify'

/**
 * 通知 symbol 唯一归一入口（REST 列表 / REST 单条 / WS 推送共用）：
 * 只接受字符串，trim 后为空归一为 undefined；不从标题或正文推断，也不补交易所后缀。
 */
export function normalizeNotifySymbol(raw: unknown): string | undefined {
  if (typeof raw !== 'string') return undefined
  const value = raw.trim()
  return value || undefined
}

/** 方向字段归一：只接受字符串，trim 并小写；空值归一为 undefined。 */
export function normalizeNotifyDirection(raw: unknown): string | undefined {
  if (typeof raw !== 'string') return undefined
  const value = raw.trim().toLowerCase()
  return value || undefined
}

export async function listMessages(query: Record<string, unknown> = {}): Promise<NotifyMessage[]> {
  const data = await request('/api/notify/inbox', { query }).catch((error: unknown) => {
    // 旧网关只有原始消息列表。鉴权、权限和网络错误原样向上传递。
    if (error && typeof error === 'object' && 'status' in error && error.status === 404) {
      return request('/api/notify/messages', { query })
    }
    throw error
  })
  return asList(data, 'items', 'messages').map((row) => normalizeMessage(row))
}

export async function getMessage(id: string): Promise<NotifyMessage> {
  const data = await request(`/api/notify/messages/${encodeURIComponent(id)}`)
  const raw = data && typeof data === 'object' ? (data as RawRecord) : {}
  return normalizeMessage(raw)
}

export interface TierHint {
  kind: string
  label: string
  from: string
  to: string
  ignored: number
}

export interface TierStatus {
  dailyCap: number | null
  pushedToday: number | null
  queued: number | null
  /** 用户改过级别的类别；没改过的不在里面，按系统默认。 */
  overrides: { kind: string; tier: string }[]
  hints: TierHint[]
}

function toTierStatus(data: unknown): TierStatus {
  const d = data && typeof data === 'object' ? (data as RawRecord) : {}
  return {
    dailyCap: num(d.daily_cap),
    pushedToday: num(d.pushed_today),
    queued: num(d.queued),
    overrides: asList<RawRecord>(d, 'overrides').map((o) => ({ kind: String(o.kind ?? ''), tier: String(o.tier ?? '') })),
    hints: asList<RawRecord>(d, 'hints').map((h) => ({
      kind: String(h.kind ?? ''),
      label: String(h.label ?? h.kind ?? ''),
      from: String(h.from ?? ''),
      to: String(h.to ?? ''),
      ignored: num(h.ignored) ?? 0,
    })),
  }
}

export async function getTierStatus(): Promise<TierStatus> {
  return toTierStatus(await request('/api/notify/tiering'))
}

/** 改每日上限、确认降级（tier）或拒绝建议（dismiss）。资金安全与急停类后端会拒绝降级。 */
export async function updateTier(req: {
  daily_cap?: number
  kind?: string
  tier?: string
  dismiss?: boolean
  actor?: string
}): Promise<TierStatus> {
  return toTierStatus(await request('/api/notify/tiering', { method: 'POST', json: req }))
}

/**
 * 服务端已读（批次 A5）：POST /notify/v1/messages/read {ids}——proto HTTP 绑定早已就绪，
 * 此前只落 localStorage（换机丢）。调用方过滤本地合成 id（ws-/feed- 前缀不在服务端收件箱），
 * 空数组不要调用（空 ids 的服务端语义未在契约钉死）。
 */
export function markRead(ids: string[]): Promise<unknown> {
  return request('/api/notify/messages/read', { method: 'POST', json: { ids } })
}

/**
 * REST/WS 条归一（M10 错配修复 W2-a）：proto MessageReply 只有 priority/category/dedup_key——
 * level：原 level/severity 优先，缺省回落 priority（critical 命中 funnel L4；high/medium 落 L1，与册现状一致，留账）；
 * kind：原 kind/type 缺省回落 category（signal/risk/intel/market/fill/briefing/review），供类别过滤与分级；
 * causeKey：由 dedup_key 推导，与 WS 推送条同口径，通知中心 feed/api 合并去重靠它。
 * symbol：经 normalizeNotifySymbol 统一归一，WS 与 REST 同一条消息必须得到相同值。
 * side/direction：只透传明确方向字段（大小写归一），用于 ▲/▼ 情绪；不解析标题正文。
 * overrides 供 WS 推送补本地合成 id/接收时刻/未读态，仍走同一套字段归一。
 */
export function normalizeMessage(raw: RawRecord, overrides: Partial<NotifyMessage> = {}): NotifyMessage {
  const priority = pick<string>(raw, 'priority') || ''
  const category = pick<string>(raw, 'category') || ''
  const dedupKey = pick<string>(raw, 'dedupKey', 'dedup_key') || ''
  const base: NotifyMessage = {
    id: pick<string>(raw, 'id') || '',
    kind: pick<string>(raw, 'kind', 'type') || category,
    level: pick<string>(raw, 'level', 'severity') || priority,
    title: pick<string>(raw, 'title') || '',
    body: pick<string>(raw, 'body', 'content') || '',
    time: pick<string>(raw, 'time', 'createdAt', 'created_at') || '',
    read: !!(raw.read || raw.readAt || raw.read_at),
    priority,
    category,
    dedupKey,
    symbol: normalizeNotifySymbol(raw.symbol),
    side: normalizeNotifyDirection(raw.side),
    direction: normalizeNotifyDirection(raw.direction),
    causeKey: causeKey({ dedupKey }),
    tier: pick<string>(raw, 'tier') || undefined,
    fold: pick<string>(raw, 'fold') || undefined,
    brief: briefOf(raw.brief),
  }
  const merged = { ...base, ...overrides }
  return {
    ...merged,
    symbol: normalizeNotifySymbol(merged.symbol),
    side: normalizeNotifyDirection(merged.side),
    direction: normalizeNotifyDirection(merged.direction),
  }
}
