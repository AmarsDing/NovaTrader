import { request, type RequestOptions } from '@/api/http'
import { asList, num, pick, type RawRecord } from '@/utils/format'
import { useSecurityStore } from '@/stores/security'
import type { Candidate, ScanReply } from './types/strategy'

export type { Candidate, ScanReply } from './types/strategy'

export interface StrategyRequestOptions {
  signal?: AbortSignal
  timeoutMs?: number
}

function mergeOpts(base?: RequestOptions, opts?: StrategyRequestOptions): RequestOptions | undefined {
  const hasSignal = opts?.signal !== undefined
  const hasTimeout = opts?.timeoutMs !== undefined
  if (!hasSignal && !hasTimeout) return base
  return {
    ...(base ?? {}),
    ...(hasSignal ? { signal: opts!.signal } : {}),
    ...(hasTimeout ? { timeoutMs: opts!.timeoutMs } : {}),
  }
}

function callReq<T = unknown>(path: string, base?: RequestOptions, opts?: StrategyRequestOptions): Promise<T> {
  const merged = mergeOpts(base, opts)
  return merged ? request<T>(path, merged) : request<T>(path)
}

export interface ScanBody {
  symbols?: string[]
  strategies?: string[]
  [key: string]: unknown
}

export interface BlacklistBody {
  symbol: string
  reason?: string
  operator?: string
  [key: string]: unknown
}

export async function getSignal(id: string, opts?: StrategyRequestOptions): Promise<RawRecord> {
  return (await callReq(`/api/strategy/signals/${encodeURIComponent(id)}`, undefined, opts)) as RawRecord
}

export async function scan(body: ScanBody, opts?: StrategyRequestOptions): Promise<ScanReply> {
  const raw = (await callReq('/api/strategy/scan', { method: 'POST', json: body }, opts)) as RawRecord
  return {
    traceId: pick<string>(raw, 'traceId', 'trace_id') || '',
    universe: num(pick(raw, 'universe')),
    matched: num(pick(raw, 'matched')),
    ranked: num(pick(raw, 'ranked')),
    aiCalls: num(pick(raw, 'aiCalls', 'ai_calls')),
    degraded: !!raw.degraded,
    signalIds: asList<string>(raw, 'signalIds', 'signal_ids'),
    sellSignalIds: asList<string>(raw, 'sellSignalIds', 'sell_signal_ids'),
    dropped: (raw.dropped && typeof raw.dropped === 'object' ? raw.dropped : {}) as Record<string, number>,
    misses: (raw.misses && typeof raw.misses === 'object' ? raw.misses : {}) as Record<string, number>,
    killSwitch: !!(raw.killSwitch || raw.kill_switch),
    elapsedMs: num(pick(raw, 'elapsedMs', 'elapsed_ms')),
  }
}

export async function listCandidates(
  query: Record<string, unknown> = {},
  opts?: StrategyRequestOptions,
): Promise<Candidate[]> {
  const data = await callReq('/api/strategy/candidates', { query }, opts)
  return asList(data, 'items', 'candidates').map(normalizeCandidate)
}

export function addBlacklist(body: BlacklistBody, opts?: StrategyRequestOptions): Promise<unknown> {
  return callReq('/api/strategy/blacklist', { method: 'POST', json: body }, opts)
}

export function removeBlacklist(symbol: string, opts?: StrategyRequestOptions): Promise<unknown> {
  return callReq(`/api/strategy/blacklist/${encodeURIComponent(symbol)}`, { method: 'DELETE' }, opts)
}

function normalizeCandidate(raw: RawRecord): Candidate {
  const symbol = pick<string>(raw, 'symbol') || ''
  const name = pick<string>(raw, 'name') || ''
  // 附录 B-5 回填：候选行的 symbol/name 顺手进名称字典（put 判空码、null 名不覆盖旧名）。
  useSecurityStore().put([{ code: symbol, name: name || null }])
  return {
    id: pick<string>(raw, 'id') || '',
    tradeDate: pick<string>(raw, 'tradeDate', 'trade_date') || '',
    strategy: pick<string>(raw, 'strategy') || '',
    symbol,
    name,
    pool: pick<string>(raw, 'pool') || '',
    stage: pick<string>(raw, 'stage') || '',
    missReason: pick<string>(raw, 'missReason', 'miss_reason') || '',
    ruleScore: num(pick(raw, 'ruleScore', 'rule_score')),
    aiScore: num(pick(raw, 'aiScore', 'ai_score')),
    finalScore: num(pick(raw, 'finalScore', 'final_score')),
    signalId: pick<string>(raw, 'signalId', 'signal_id') || '',
    refPrice: num(pick(raw, 'refPrice', 'ref_price')),
    retT1: num(pick(raw, 'retT1', 'ret_t1')),
    retT3: num(pick(raw, 'retT3', 'ret_t3')),
    retT5: num(pick(raw, 'retT5', 'ret_t5')),
    hasT1: !!(raw.hasT1 || raw.has_t1),
    hasT3: !!(raw.hasT3 || raw.has_t3),
    hasT5: !!(raw.hasT5 || raw.has_t5),
  }
}

/* ---------- 单票 TreeSHAP 驱动归因（镜像 backend/app/strategy/internal/biz/attribution.go） ---------- */

/** 单个因子的 TreeSHAP 正负推力贡献；value 为 null 显式表达该因子缺失（「没取到 ≠ 0」）。 */
export interface ShapDriver {
  feature: string
  label: string
  value: number | null
  contribution: number
  direction: 'positive' | 'negative' | 'neutral' | string
}

/** 单票信号驱动归因快照（对应后端 stock_driver_attributions / DriverAttribution）。 */
export interface DriverAttribution {
  id: number | null
  symbol: string
  ts: string
  strategy: string
  regimeStage: string
  vetoPassed: boolean
  vetoReasons: string[]
  baseProb: number | null
  finalProb: number | null
  shapDrivers: ShapDriver[]
  roleTag: string
  invalidationCond: string
  createdAt: string
}

export interface DriverAttributionsReply {
  symbol: string
  latest: DriverAttribution | null
  items: DriverAttribution[]
}

function normalizeShapDriver(raw: RawRecord): ShapDriver {
  const contribution = num(pick(raw, 'contribution')) ?? 0
  const rawDir = pick<string>(raw, 'direction') || ''
  const direction =
    rawDir || (contribution > 1e-9 ? 'positive' : contribution < -1e-9 ? 'negative' : 'neutral')
  return {
    feature: pick<string>(raw, 'feature') || '',
    label: pick<string>(raw, 'label') || pick<string>(raw, 'feature') || '',
    value: num(pick(raw, 'value')),
    contribution,
    direction,
  }
}

export function normalizeDriverAttribution(raw: unknown): DriverAttribution | null {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return null
  const r = raw as RawRecord
  const vetoRaw = r.vetoReasons ?? r.veto_reasons
  const vetoReasons = Array.isArray(vetoRaw) ? vetoRaw.map((x) => String(x ?? '')).filter(Boolean) : []
  return {
    id: num(pick(r, 'id')),
    symbol: pick<string>(r, 'symbol') || '',
    ts: pick<string>(r, 'ts') || '',
    strategy: pick<string>(r, 'strategy') || '',
    regimeStage: pick<string>(r, 'regimeStage', 'regime_stage') || '',
    vetoPassed: Boolean(r.vetoPassed ?? r.veto_passed),
    vetoReasons,
    baseProb: num(pick(r, 'baseProb', 'base_prob')),
    finalProb: num(pick(r, 'finalProb', 'final_prob')),
    shapDrivers: asList<RawRecord>(r, 'shapDrivers', 'shap_drivers').map(normalizeShapDriver),
    roleTag: pick<string>(r, 'roleTag', 'role_tag') || '',
    invalidationCond: pick<string>(r, 'invalidationCond', 'invalidation_cond') || '',
    createdAt: pick<string>(r, 'createdAt', 'created_at') || '',
  }
}

/** 读取指定标的真实 TreeSHAP 驱动归因（GET /api/strategy/attributions/:symbol?limit=...）。 */
export async function getDriverAttributions(
  symbol: string,
  limit = 5,
  opts?: StrategyRequestOptions,
): Promise<DriverAttributionsReply> {
  const cleanSymbol = symbol.trim().toUpperCase()
  const data = await callReq(
    `/api/strategy/attributions/${encodeURIComponent(cleanSymbol)}`,
    { query: { limit } },
    opts,
  )
  const raw = (data && typeof data === 'object' ? data : {}) as RawRecord
  const items = asList<RawRecord>(raw, 'items')
    .map((item) => normalizeDriverAttribution(item))
    .filter((item): item is DriverAttribution => item !== null)
  const latest = normalizeDriverAttribution(raw.latest) ?? items[0] ?? null
  return {
    symbol: pick<string>(raw, 'symbol') || cleanSymbol,
    latest,
    items,
  }
}

/* ---------- S7 P1：绩效与评分-收益（只读） ---------- */

export interface StrategyAttribution {
  attribution: string
  count: number
}

export interface StrategyPerformance {
  sample: number
  winRate: number
  plRatio: number
  maxDrawdown: number
  avgReturn: number
  attributions: StrategyAttribution[]
}

export interface ScorePnlPoint {
  signalId: string
  symbol: string
  score: number
  actualReturn: number
  tradeDate: string
  strategy: string
}

export interface ScoreVsPnl {
  points: ScorePnlPoint[]
  pearson: number
  sample: number
}

/** strategy 非空时只统计这套模板（后端按 strategy_feedback.strategy 精确过滤）。 */
export async function getStrategyPerformance(
  last = 20,
  strategy = '',
  opts?: StrategyRequestOptions,
): Promise<StrategyPerformance> {
  // 哨兵钉死（P3-10c）：sample 真计数，sample=0 的「无样本」由界面写「样本不足」（monitor detail 消费面口径）；
  // winRate/plRatio/maxDrawdown/avgReturn 在 sample=0 时无意义但不外显；attributions.count 真计数恒有值。
  const data = await callReq(
    '/api/strategy/performance',
    { query: { last, strategy: strategy || undefined } },
    opts,
  )
  const raw = (data ?? {}) as RawRecord
  return {
    sample: num(pick(raw, 'sample')) ?? 0,
    winRate: num(pick(raw, 'winRate', 'win_rate')) ?? 0,
    plRatio: num(pick(raw, 'plRatio', 'pl_ratio')) ?? 0,
    maxDrawdown: num(pick(raw, 'maxDrawdown', 'max_drawdown')) ?? 0,
    avgReturn: num(pick(raw, 'avgReturn', 'avg_return')) ?? 0,
    attributions: asList<RawRecord>(raw, 'attributions').map((item) => ({
      attribution: pick<string>(item, 'attribution') || '未归因',
      count: num(pick(item, 'count')) ?? 0,
    })),
  }
}

/* ---------- W3 业务深度：BE-02 信号状态变迁流水 / BE-12 miss_reason 漏斗 ---------- */

export interface SignalEventItem {
  id: number
  signalId: number
  fromStatus: string // 空 = 创建事件
  toStatus: string
  reason: string
  actor: string
  traceId: string
  at: string // RFC3339
}

export async function getSignalEvents(id: string, opts?: StrategyRequestOptions): Promise<SignalEventItem[]> {
  const data = await callReq(`/api/strategy/signals/${encodeURIComponent(id)}/events`, undefined, opts)
  return asList<RawRecord>(data, 'items').map((item) => ({
    id: num(pick(item, 'id')) ?? 0,
    signalId: num(pick(item, 'signalId', 'signal_id')) ?? 0,
    fromStatus: pick<string>(item, 'fromStatus', 'from_status') || '',
    toStatus: pick<string>(item, 'toStatus', 'to_status') || '',
    reason: pick<string>(item, 'reason') || '',
    actor: pick<string>(item, 'actor') || '',
    traceId: pick<string>(item, 'traceId', 'trace_id') || '',
    at: pick<string>(item, 'at') || '',
  }))
}

export interface MissReasonCountItem {
  reason: string
  count: number
}

export interface MissFunnelDayItem {
  tradeDate: string
  total: number
  missed: number
  reasons: MissReasonCountItem[]
}

export async function getMissFunnel(
  days = 7,
  pool = '',
  opts?: StrategyRequestOptions,
): Promise<MissFunnelDayItem[]> {
  const query: Record<string, string> = {}
  if (days > 0) query.days = String(days)
  if (pool) query.pool = pool
  const data = await callReq('/api/strategy/miss-funnel', { query }, opts)
  return asList<RawRecord>(data, 'days').map((day) => ({
    tradeDate: pick<string>(day, 'tradeDate', 'trade_date') || '',
    total: num(pick(day, 'total')) ?? 0,
    missed: num(pick(day, 'missed')) ?? 0,
    reasons: asList<RawRecord>(day, 'reasons').map((item) => ({
      reason: pick<string>(item, 'reason') || '未归因',
      count: num(pick(item, 'count')) ?? 0,
    })),
  }))
}

export async function getScoreVsPnl(
  last = 50,
  strategy = '',
  opts?: StrategyRequestOptions,
): Promise<ScoreVsPnl> {
  // 哨兵钉死（P3-10c）：入点信号恒有分（阈值 75 才成信号）；actualReturn=0 是「持有到期平收」真值；
  // pearson 在 sample<2 时无统计意义，sample=0 同样由界面「样本不足」口径表达。
  const data = await callReq(
    '/api/strategy/score-vs-pnl',
    { query: { last, strategy: strategy || undefined } },
    opts,
  )
  const raw = (data ?? {}) as RawRecord
  return {
    points: asList<RawRecord>(raw, 'points').map((item) => ({
      signalId: pick<string>(item, 'signalId', 'signal_id') || '',
      symbol: pick<string>(item, 'symbol') || '',
      score: num(pick(item, 'score')) ?? 0,
      actualReturn: num(pick(item, 'actualReturn', 'actual_return')) ?? 0,
      tradeDate: pick<string>(item, 'tradeDate', 'trade_date') || '',
      strategy: pick<string>(item, 'strategy') || '',
    })),
    pearson: num(pick(raw, 'pearson')) ?? 0,
    sample: num(pick(raw, 'sample')) ?? 0,
  }
}

/* ---------- 业务深度方案第三期「一句话选股」：声明式规则试扫（只读，不出信号） ---------- */

export interface TryRuleHit {
  symbol: string
  name: string
  score: number
  entry: number | null
}

export interface TryRuleResult {
  name: string
  title: string
  universe: number
  matched: number
  hits: TryRuleHit[]
}

export async function tryRule(
  code: string,
  symbols: string[] = [],
  full = false,
  opts?: StrategyRequestOptions,
): Promise<TryRuleResult> {
  const data = await callReq(
    '/api/strategy/rules/try',
    { method: 'POST', json: { code, symbols, full } },
    opts,
  )
  const raw = (data ?? {}) as RawRecord
  return {
    name: pick<string>(raw, 'name') || '',
    title: pick<string>(raw, 'title') || '',
    universe: num(pick(raw, 'universe')) ?? 0,
    matched: num(pick(raw, 'matched')) ?? 0,
    hits: asList<RawRecord>(raw, 'hits').map((h) => ({
      symbol: pick<string>(h, 'symbol') || '',
      name: pick<string>(h, 'name') || '',
      score: num(pick(h, 'score')) ?? 0,
      entry: num(pick(h, 'entry')),
    })),
  }
}
