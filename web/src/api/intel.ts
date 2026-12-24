import { request, type RequestOptions } from '@/api/http'
import { asList, num, pick, type RawRecord } from '@/utils/format'
import type { HorizonCarStats as BaseHorizonCarStats } from './causal'
import type { HotWord, IntelItem, IntelTimeline } from './types/intel'

export type { HotWord, IntelItem, IntelTimeline } from './types/intel'

export interface IntelRequestOptions {
  signal?: AbortSignal
  timeoutMs?: number
}

function mergeOpts(base?: RequestOptions, opts?: IntelRequestOptions): RequestOptions | undefined {
  const hasSignal = opts?.signal !== undefined
  const hasTimeout = opts?.timeoutMs !== undefined
  if (!hasSignal && !hasTimeout) return base
  return {
    ...(base ?? {}),
    ...(hasSignal ? { signal: opts!.signal } : {}),
    ...(hasTimeout ? { timeoutMs: opts!.timeoutMs } : {}),
  }
}

function callReq<T = unknown>(path: string, base?: RequestOptions, opts?: IntelRequestOptions): Promise<T> {
  const merged = mergeOpts(base, opts)
  return merged ? request<T>(path, merged) : request<T>(path)
}

/* ── 事件研究参数统计扩展（Wave 2A：均值/标准差/极值/t 统计量/p 值/95% 置信区间） ── */

export interface HorizonCarStats extends BaseHorizonCarStats {
  mean?: number | null
  std?: number | null
  min?: number | null
  max?: number | null
  tStat?: number | null
  pValue?: number | null
  ci95Low?: number | null
  ci95High?: number | null
  significant?: boolean
}

export interface EventStudyStats {
  sampleN: number | null
  insufficientSample: boolean
  note: string
  t1: HorizonCarStats
  t5: HorizonCarStats
  t20: HorizonCarStats
}

/** 严守「没取到 ≠ 0」：当 insufficient_sample=true 时，所有分位与参数统计量一律强制置 null。 */
export function normalizeHorizonCarStats(raw: unknown): HorizonCarStats {
  const rec = (raw && typeof raw === 'object' && !Array.isArray(raw) ? raw : {}) as RawRecord
  const insufficient = Boolean(rec.insufficientSample ?? rec.insufficient_sample)
  return {
    sampleN: num(pick(rec, 'sampleN', 'sample_n')),
    insufficientSample: insufficient,
    median: insufficient ? null : num(pick(rec, 'median')),
    p25: insufficient ? null : num(pick(rec, 'p25')),
    p75: insufficient ? null : num(pick(rec, 'p75')),
    winRate: insufficient ? null : num(pick(rec, 'winRate', 'win_rate')),
    mean: insufficient ? null : num(pick(rec, 'mean')),
    std: insufficient ? null : num(pick(rec, 'std')),
    min: insufficient ? null : num(pick(rec, 'min')),
    max: insufficient ? null : num(pick(rec, 'max')),
    tStat: insufficient ? null : num(pick(rec, 'tStat', 't_stat')),
    pValue: insufficient ? null : num(pick(rec, 'pValue', 'p_value')),
    ci95Low: insufficient ? null : num(pick(rec, 'ci95Low', 'ci95_low')),
    ci95High: insufficient ? null : num(pick(rec, 'ci95High', 'ci95_high')),
    significant: insufficient ? false : Boolean(rec.significant),
  }
}

export function normalizeEventStudyStats(raw: unknown): EventStudyStats | null {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return null
  const rec = raw as RawRecord
  return {
    sampleN: num(pick(rec, 'sampleN', 'sample_n')),
    insufficientSample: Boolean(rec.insufficientSample ?? rec.insufficient_sample),
    note: pick<string>(rec, 'note') || '',
    t1: normalizeHorizonCarStats(rec.t1),
    t5: normalizeHorizonCarStats(rec.t5),
    t20: normalizeHorizonCarStats(rec.t20),
  }
}

/** 拉取单个事件画像并提取完整参数化事件研究统计（T+1 / T+5 / T+20 CAR 含 min/max/mean/std/tStat）。 */
export async function getEventStudy(
  eventId: number | string,
  opts: { asOf?: string; signal?: AbortSignal; timeoutMs?: number } = {},
): Promise<EventStudyStats | null> {
  const data = await callReq(
    `/api/intel/events/${encodeURIComponent(String(eventId))}/impact`,
    { query: { as_of: opts.asOf || undefined } },
    opts,
  )
  const rec = (data && typeof data === 'object' && !Array.isArray(data) ? data : {}) as RawRecord
  return normalizeEventStudyStats(rec.eventStudy ?? rec.event_study)
}

/** since 为 RFC3339，默认后端近 72 小时；limit 默认 50。 */
export async function timeline(
  code: string,
  opts: { since?: string; limit?: number; signal?: AbortSignal; timeoutMs?: number } = {},
): Promise<IntelTimeline> {
  const data = await callReq(
    `/api/intel/stocks/${encodeURIComponent(code)}/timeline`,
    { query: { limit: opts.limit ?? 50, since: opts.since || undefined } },
    opts,
  )
  return {
    sentiment: num(pick(data, 'compositeSentiment', 'composite_sentiment')),
    items: asList(data, 'items').map((raw) => ({
      id: pick<string>(raw, 'id') || '',
      title: pick<string>(raw, 'title') || '',
      time: pick<string>(raw, 'publishTime', 'publish_time') || '',
      sentiment: num(pick(raw, 'effectiveSentiment', 'effective_sentiment', 'sentiment')),
      importance: num(pick(raw, 'importance')),
      source: pick<string>(raw, 'source') || '',
      kind: pick<string>(raw, 'kind') || '',
      // 公告/研报外链透传（后端 proto 已下发，缺省 undefined → 前端走内链通道）。
      url: pick<string>(raw, 'url') || undefined,
      tier: pick<string>(raw, 'sourceTier', 'source_tier') || '',
      eventType: pick<string>(raw, 'eventType', 'event_type') || '',
      firstTime: pick<string>(raw, 'firstPublishTime', 'first_publish_time') || '',
      firstSource: pick<string>(raw, 'firstSource', 'first_source') || '',
    })),
  }
}

/** buckets > 0 时后端把窗口等分给出时序（E-07），用来画热词的升温曲线。 */
export async function hotWords(buckets = 0, opts?: IntelRequestOptions): Promise<HotWord[]> {
  const data = await callReq(
    '/api/intel/hotwords',
    { query: { limit: 20, buckets: buckets || undefined } },
    opts,
  )
  return asList(data, 'words', 'items').map((raw) => ({
    type: pick<string>(raw, 'type') || '',
    target: pick<string>(raw, 'target') || '',
    count: num(pick(raw, 'count')),
    prevCount: num(pick(raw, 'prevCount', 'prev_count')),
    score: num(pick(raw, 'score')),
    series: asList<unknown>(raw, 'series').map((v) => num(v) ?? 0),
  }))
}

export const SOURCE_TIER_LABEL: Record<string, string> = { A: '法定披露', B: '媒体研报', C: '快讯社交' }

/** 这条比同事件首发晚了几分钟；它本身就是首发或没有首发信息时为 null。 */
export function lagMinutes(item: Pick<IntelItem, 'time' | 'firstTime'>): number | null {
  if (!item.firstTime || !item.time) return null
  const lag = (Date.parse(item.time) - Date.parse(item.firstTime)) / 60000
  return Number.isFinite(lag) && lag >= 1 ? Math.round(lag) : null
}

/**
 * 按编号取一条情报（GET /v1/intel/items/{id}）。
 * 监控详情窗的证据链只有 `N:123` 这样的编号，标题/来源/时间要靠这一条补齐（§5.2）。
 * 取不到返回 null，调用方写「未返回」，不猜标题。
 */
export async function getIntelItem(
  id: string | number,
  opts?: IntelRequestOptions,
): Promise<IntelItem | null> {
  const key = String(id).trim()
  if (!key) return null
  const raw = await callReq(`/api/intel/items/${encodeURIComponent(key)}`, undefined, opts)
  if (!raw || typeof raw !== 'object') return null
  const item = raw as Record<string, unknown>
  const title = pick<string>(item, 'title') || ''
  if (!title) return null
  return {
    id: String(pick(item, 'id') ?? key),
    title,
    time: pick<string>(item, 'publishTime', 'publish_time') || '',
    sentiment: num(pick(item, 'effectiveSentiment', 'effective_sentiment', 'sentiment')),
    importance: num(pick(item, 'importance')),
    source: pick<string>(item, 'source') || '',
    kind: pick<string>(item, 'kind') || '',
  }
}

/* ── 事件日历（业务深度方案 N-07） ─────────────────────────────────────── */

export interface CalendarEvent {
  id: string
  date: string
  /** 空串为全市场事件 */
  symbol: string
  kind: string
  title: string
  origin: string
  newsId: string
  operator: string
}

export const CALENDAR_KIND_LABEL: Record<string, string> = {
  unlock: '解禁',
  earnings: '业绩披露',
  holding_decrease: '减持',
  meeting: '股东大会',
  dividend: '分红',
  policy: '政策',
  other: '其他',
}

function normalizeCalendar(raw: unknown): CalendarEvent {
  const r = (raw && typeof raw === 'object' ? raw : {}) as Record<string, unknown>
  const news = num(pick(r, 'newsId', 'news_id'))
  return {
    id: String(pick(r, 'id') ?? ''),
    date: pick<string>(r, 'eventDate', 'event_date') || '',
    symbol: pick<string>(r, 'symbol') || '',
    kind: pick<string>(r, 'kind') || '',
    title: pick<string>(r, 'title') || '',
    origin: pick<string>(r, 'origin') || '',
    newsId: news && news > 0 ? String(news) : '',
    operator: pick<string>(r, 'operator') || '',
  }
}

export async function listCalendar(
  opts: { start?: string; end?: string; symbol?: string; signal?: AbortSignal; timeoutMs?: number } = {},
): Promise<CalendarEvent[]> {
  const data = await callReq(
    '/api/intel/calendar',
    { query: { start: opts.start || undefined, end: opts.end || undefined, symbol: opts.symbol || undefined } },
    opts,
  )
  return asList(data, 'events').map(normalizeCalendar)
}

export async function createCalendar(
  e: { date: string; symbol?: string; kind: string; title: string; newsId?: string; operator: string },
  opts?: IntelRequestOptions,
): Promise<CalendarEvent> {
  return normalizeCalendar(
    await callReq(
      '/api/intel/calendar',
      {
        method: 'POST',
        json: {
          event_date: e.date,
          symbol: e.symbol || '',
          kind: e.kind,
          title: e.title,
          news_id: Number(e.newsId) || 0,
          operator: e.operator,
        },
      },
      opts,
    ),
  )
}

export async function deleteCalendar(id: string, opts?: IntelRequestOptions): Promise<void> {
  await callReq(`/api/intel/calendar/${encodeURIComponent(id)}/delete`, { method: 'POST', json: {} }, opts)
}

/* ── 涨停原因人工修正（业务深度方案 N-05） ───────────────────────────────── */

export interface LimitReason {
  date: string
  symbol: string
  theme: string
  note: string
  operator: string
}

export async function listLimitReasons(
  start: string,
  end = '',
  opts?: IntelRequestOptions,
): Promise<LimitReason[]> {
  const data = await callReq(
    '/api/intel/limit-reasons',
    { query: { start, end: end || undefined } },
    opts,
  )
  return asList(data, 'reasons').map((raw) => ({
    date: pick<string>(raw, 'tradeDate', 'trade_date') || '',
    symbol: pick<string>(raw, 'symbol') || '',
    theme: pick<string>(raw, 'theme') || '',
    note: pick<string>(raw, 'note') || '',
    operator: pick<string>(raw, 'operator') || '',
  }))
}

/** theme 为空表示撤销修正、回到机器归类。 */
export async function saveLimitReason(
  r: { date: string; symbol: string; theme: string; note?: string; operator: string },
  opts?: IntelRequestOptions,
): Promise<void> {
  await callReq(
    '/api/intel/limit-reasons',
    {
      method: 'POST',
      json: { trade_date: r.date, symbol: r.symbol, theme: r.theme, note: r.note ?? '', operator: r.operator },
    },
    opts,
  )
}
