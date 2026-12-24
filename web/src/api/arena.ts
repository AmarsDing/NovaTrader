/**
 * Live Arena 多策略/多模型赛马榜（两级钻取）与 What-If 压力沙盘 API。
 *
 * 严格遵循「没取到 ≠ 0」数据纪律：所有可能缺失的收益/夏普/卡玛/回撤/胜率/净值字段
 * 保持 number | null，绝不用 0 掩盖缺席。
 * 上游路由：backend/app/backtest/internal/service/arena_http.go（经 admin gateway `/api/backtest/*` 转发）。
 */
import { request } from '@/api/http'
import { asList, num, pick, type RawRecord } from '@/utils/format'

export type ArenaKind = 'strategy' | 'model'

export interface SimAdmissionProgress {
  completedDays: number | null
  requiredDays: number | null
  progressPct: number | null
  ready: boolean
  stage: 'S1_BACKTEST_ONLY' | 'S3_SIM_IN_PROGRESS' | 'S3_SIM_READY' | string
  blockers: string[]
}

export interface ArenaEntry {
  id: string
  kind: ArenaKind | string
  name: string
  title: string
  rank: number | null
  totalReturn: number | null
  annualReturn: number | null
  sharpe: number | null
  calmar: number | null
  maxDrawdown: number | null
  winRate: number | null
  avgReturnT1: number | null
  avgReturnT5: number | null
  tradeCount: number | null
  simAdmission: SimAdmissionProgress
  latestDecisionId: number | null
  updatedAt: string
}

export interface ArenaCurvePoint {
  date: string
  equity: number | null
  cumReturn: number | null
}

export interface ArenaDrillRecord {
  decisionId: number | null
  signalId: number | null
  symbol: string
  side: string
  decidedAt: string
  score: number | null
  refPrice: number | null
  retT1: number | null
  retT3: number | null
  retT5: number | null
  pnl: number | null
  reason: string
  status: string
}

export type AdmissionStatus = 'pass' | 'fail' | 'unknown'

export interface ArenaAdmissionItem {
  code: string
  label: string
  status: AdmissionStatus | string
  passed: boolean
  actual: string
  required: string
  detail: string
}

export interface ArenaHorizonStat {
  horizon: string
  horizonDays: number | null
  sample: number | null
  winRate: number | null
  avgReturn: number | null
  medianReturn: number | null
}

export interface ArenaLeaderboard {
  asOf: string
  requiredDays: number | null
  paperDays: number | null
  entries: ArenaEntry[]
}

export interface ArenaEntryDetail {
  entry: ArenaEntry
  admissionItems: ArenaAdmissionItem[]
  curve: ArenaCurvePoint[]
  horizonStats: ArenaHorizonStat[]
  records: ArenaDrillRecord[]
}

export interface WhatIfShocks {
  index_pct?: number
  crude_oil_pct?: number
  usdcnh_pct?: number
  vix_delta?: number
  rate_bps?: number
  sector_shocks?: Record<string, number>
  liquidity_haircut?: number
}

export interface WhatIfPositionInput {
  symbol: string
  name?: string
  sector?: string
  quantity: number
  price: number
  beta?: number | null
}

export interface WhatIfRequest {
  scenario_name?: string
  book?: 'paper' | 'live' | string
  positions?: WhatIfPositionInput[]
  total_equity?: number | null
  shocks: WhatIfShocks
}

export interface WhatIfPositionImpact {
  symbol: string
  name: string
  sector: string
  marketValue: number | null
  stressedPrice: number | null
  estimatedReturnPct: number | null
  estimatedPnl: number | null
  limitDownLocked: boolean
  limitPct: number | null
  factorBreakdown: Record<string, number | null>
}

export interface WhatIfResult {
  scenarioName: string
  asOf: string
  book: string
  positionsCount: number | null
  degraded: boolean
  note: string
  baseEquity: number | null
  stressedEquity: number | null
  totalMarketValue: number | null
  estimatedPnl: number | null
  portfolioDrawdownPct: number | null
  limitDownLockedCount: number | null
  suggestedR17Tier: 'normal' | 'lv1_60pct' | 'lv2_40pct' | 'lv3_20pct_defensive' | string
  recommendations: string[]
  positions: WhatIfPositionImpact[]
}

function asRecord(v: unknown): RawRecord {
  return v && typeof v === 'object' && !Array.isArray(v) ? (v as RawRecord) : {}
}

function stringList(v: unknown): string[] {
  return Array.isArray(v) ? v.map((x) => String(x ?? '')).filter(Boolean) : []
}

function normalizeNumMap(v: unknown): Record<string, number | null> {
  const out: Record<string, number | null> = {}
  for (const [k, val] of Object.entries(asRecord(v))) {
    out[k] = num(val)
  }
  return out
}

function normalizeSimAdmission(raw: unknown): SimAdmissionProgress {
  const rec = asRecord(raw)
  return {
    completedDays: num(pick(rec, 'completedDays', 'completed_days')),
    requiredDays: num(pick(rec, 'requiredDays', 'required_days')),
    progressPct: num(pick(rec, 'progressPct', 'progress_pct')),
    ready: Boolean(rec.ready),
    stage: pick<string>(rec, 'stage') || '',
    blockers: stringList(rec.blockers),
  }
}

function normalizeArenaEntry(raw: RawRecord): ArenaEntry {
  return {
    id: pick<string>(raw, 'id') || '',
    kind: pick<string>(raw, 'kind') || '',
    name: pick<string>(raw, 'name') || '',
    title: pick<string>(raw, 'title') || '',
    rank: num(pick(raw, 'rank')),
    totalReturn: num(pick(raw, 'totalReturn', 'total_return')),
    annualReturn: num(pick(raw, 'annualReturn', 'annual_return')),
    sharpe: num(pick(raw, 'sharpe')),
    calmar: num(pick(raw, 'calmar')),
    maxDrawdown: num(pick(raw, 'maxDrawdown', 'max_drawdown')),
    winRate: num(pick(raw, 'winRate', 'win_rate')),
    avgReturnT1: num(pick(raw, 'avgReturnT1', 'avg_return_t1')),
    avgReturnT5: num(pick(raw, 'avgReturnT5', 'avg_return_t5')),
    tradeCount: num(pick(raw, 'tradeCount', 'trade_count')),
    simAdmission: normalizeSimAdmission(raw.simAdmission ?? raw.sim_admission),
    latestDecisionId: num(pick(raw, 'latestDecisionId', 'latest_decision_id')),
    updatedAt: pick<string>(raw, 'updatedAt', 'updated_at') || '',
  }
}

/** 获取 Live Arena 多策略/多模型赛马榜。 */
export async function getArenaLeaderboard(kind: ArenaKind | '' = ''): Promise<ArenaLeaderboard> {
  const data = asRecord(
    await request('/api/backtest/arena/leaderboard', {
      query: { kind: kind || undefined },
    }),
  )
  return {
    asOf: pick<string>(data, 'asOf', 'as_of') || '',
    requiredDays: num(pick(data, 'requiredDays', 'required_days')),
    paperDays: num(pick(data, 'paperDays', 'paper_days')),
    entries: asList<RawRecord>(data, 'entries').map(normalizeArenaEntry),
  }
}

/** 获取赛马榜单个条目的二级钻取详情（净值曲线 + 20 日 SIM 准入项 + 可点击 decision_id 记录）。 */
export async function getArenaEntryDetail(id: string, limit?: number): Promise<ArenaEntryDetail> {
  const data = asRecord(
    await request(`/api/backtest/arena/entry/${encodeURIComponent(id)}`, {
      query: { limit },
    }),
  )
  return {
    entry: normalizeArenaEntry(asRecord(data.entry)),
    admissionItems: asList<RawRecord>(data, 'admissionItems', 'admission_items').map((item) => {
      const rawStatus = String(pick(item, 'Status', 'status') ?? '').trim().toLowerCase()
      const passed = rawStatus ? rawStatus === 'pass' : Boolean(item.passed ?? item.ok)
      const status = rawStatus || (passed ? 'pass' : 'unknown')
      return {
        code: pick<string>(item, 'Key', 'key', 'code', 'id') || '',
        label: pick<string>(item, 'Title', 'title', 'label', 'name') || '',
        status,
        passed,
        actual: pick<string>(item, 'Actual', 'actual', 'value') || '',
        required: pick<string>(item, 'Required', 'required', 'threshold') || '',
        detail: pick<string>(item, 'Detail', 'detail', 'reason') || '',
      }
    }),
    curve: asList<RawRecord>(data, 'curve').map((pt) => ({
      date: pick<string>(pt, 'date') || '',
      equity: num(pick(pt, 'equity')),
      cumReturn: num(pick(pt, 'cumReturn', 'cum_return')),
    })),
    horizonStats: asList<RawRecord>(data, 'horizonStats', 'horizon_stats').map((h) => {
      const rawHorizon = pick(h, 'Horizon', 'horizon', 'label')
      const horizonDays = num(rawHorizon)
      return {
        horizon: rawHorizon !== undefined && rawHorizon !== null ? String(rawHorizon) : '',
        horizonDays,
        sample: num(pick(h, 'Count', 'count', 'sample')),
        winRate: num(pick(h, 'WinRate', 'winRate', 'win_rate')),
        avgReturn: num(pick(h, 'AvgReturn', 'avgReturn', 'avg_return')),
        medianReturn: num(pick(h, 'MedianReturn', 'medianReturn', 'median_return')),
      }
    }),
    records: asList<RawRecord>(data, 'records').map((r) => ({
      decisionId: num(pick(r, 'decisionId', 'decision_id')),
      signalId: num(pick(r, 'signalId', 'signal_id')),
      symbol: pick<string>(r, 'symbol') || '',
      side: pick<string>(r, 'side') || '',
      decidedAt: pick<string>(r, 'decidedAt', 'decided_at') || '',
      score: num(pick(r, 'score')),
      refPrice: num(pick(r, 'refPrice', 'ref_price')),
      retT1: num(pick(r, 'retT1', 'ret_t1')),
      retT3: num(pick(r, 'retT3', 'ret_t3')),
      retT5: num(pick(r, 'retT5', 'ret_t5')),
      pnl: num(pick(r, 'pnl')),
      reason: pick<string>(r, 'reason') || '',
      status: pick<string>(r, 'status') || '',
    })),
  }
}

/** 运行确定性组合 What-If 压力沙盘推演。 */
export async function runWhatIf(req: WhatIfRequest): Promise<WhatIfResult> {
  const data = asRecord(await request('/api/backtest/what-if', { method: 'POST', json: req }))
  return {
    scenarioName: pick<string>(data, 'scenarioName', 'scenario_name') || '',
    asOf: pick<string>(data, 'asOf', 'as_of') || '',
    book: pick<string>(data, 'book') || '',
    positionsCount: num(pick(data, 'positionsCount', 'positions_count')),
    degraded: Boolean(data.degraded),
    note: pick<string>(data, 'note') || '',
    baseEquity: num(pick(data, 'baseEquity', 'base_equity')),
    stressedEquity: num(pick(data, 'stressedEquity', 'stressed_equity')),
    totalMarketValue: num(pick(data, 'totalMarketValue', 'total_market_value')),
    estimatedPnl: num(pick(data, 'estimatedPnl', 'estimated_pnl')),
    portfolioDrawdownPct: num(pick(data, 'portfolioDrawdownPct', 'portfolio_drawdown_pct')),
    limitDownLockedCount: num(pick(data, 'limitDownLockedCount', 'limit_down_locked_count')),
    suggestedR17Tier: pick<string>(data, 'suggestedR17Tier', 'suggested_r17_tier') || '',
    recommendations: stringList(data.recommendations),
    positions: asList<RawRecord>(data, 'positions').map((p) => ({
      symbol: pick<string>(p, 'symbol') || '',
      name: pick<string>(p, 'name') || '',
      sector: pick<string>(p, 'sector') || '',
      marketValue: num(pick(p, 'marketValue', 'market_value')),
      stressedPrice: num(pick(p, 'stressedPrice', 'stressed_price')),
      estimatedReturnPct: num(pick(p, 'estimatedReturnPct', 'estimated_return_pct')),
      estimatedPnl: num(pick(p, 'estimatedPnl', 'estimated_pnl')),
      limitDownLocked: Boolean(p.limitDownLocked ?? p.limit_down_locked),
      limitPct: num(pick(p, 'limitPct', 'limit_pct')),
      factorBreakdown: normalizeNumMap(p.factorBreakdown ?? p.factor_breakdown),
    })),
  }
}
