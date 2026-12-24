/**
 * 信号证据（业务深度方案第一期 D2，2026-12-07）：一条信号旁边要回答「凭什么信、值不值得、卡在哪、为什么这个分、以前怎样」。
 * 这里放纯计算，展示在 workspace/cockpit/DeckSignalEvidence.vue。
 *
 * 口径：
 * - 模板可信度取后端 Performance（按 strategy 过滤，近 20 笔后验）；样本少于 30 标「样本不足」，数字照样显示；
 * - 同分档：ScoreVsPnl 里评分与本信号相差不超过 5 分的后验，算平均收益与胜率；
 * - 三价：入场取区间中值（没有区间取 entry），止损、目标相对入场的百分比，每股风险 = 入场 − 止损；
 * - 按风险算仓位：股数 = 愿亏金额 ÷ 每股风险，按板块手数规则向下取整（科创板 200 股起、北交所逐股等，
 *   与 utils/ashare-lot.ts 同口径）；超过可用资金时按资金封顶。
 */
import type { ScorePnlPoint, StrategyPerformance } from '@/api/strategy'
import type { KbCaseHit } from '@/api/types/kb'
import { minBuyLot, roundBuyShares } from '@/utils/ashare-lot'

export const MIN_SAMPLE = 30
export const SCORE_BAND = 5

export interface TrustView {
  sample: number
  thin: boolean
  winRate: number | null
  plRatio: number | null
  avgReturn: number | null
  maxDrawdown: number | null
}

export function trustOf(p: StrategyPerformance | null): TrustView | null {
  if (!p) return null
  const has = p.sample > 0
  return {
    sample: p.sample,
    thin: p.sample < MIN_SAMPLE,
    winRate: has ? p.winRate : null,
    plRatio: has && p.plRatio > 0 ? p.plRatio : null,
    avgReturn: has ? p.avgReturn : null,
    maxDrawdown: has ? p.maxDrawdown : null,
  }
}

export interface BandView {
  low: number
  high: number
  sample: number
  thin: boolean
  avgReturn: number | null
  winRate: number | null
}

/** 评分相近（±SCORE_BAND）的历史信号后验。actualReturn 为小数。 */
export function scoreBand(points: ScorePnlPoint[], score: number | null): BandView | null {
  if (score == null || !Number.isFinite(score)) return null
  const low = score - SCORE_BAND
  const high = score + SCORE_BAND
  const near = points.filter((p) => p.score >= low && p.score <= high)
  const sample = near.length
  return {
    low,
    high,
    sample,
    thin: sample < MIN_SAMPLE,
    avgReturn: sample ? near.reduce((s, p) => s + p.actualReturn, 0) / sample : null,
    winRate: sample ? near.filter((p) => p.actualReturn > 0).length / sample : null,
  }
}

export interface PlanView {
  entry: number | null
  stop: number | null
  take: number | null
  stopPct: number | null
  takePct: number | null
  /** 每股风险（元） */
  riskPerShare: number | null
  /** 盈亏比：目标距离 ÷ 止损距离 */
  rr: number | null
}

export function planOf(t: { entry: number | null; entryLow: number | null; entryHigh: number | null; stop: number | null; take: number | null }): PlanView {
  const entry = t.entryLow != null && t.entryHigh != null ? (t.entryLow + t.entryHigh) / 2 : t.entry
  const stop = t.stop
  const take = t.take
  const valid = entry != null && entry > 0
  const riskPerShare = valid && stop != null ? Math.abs(entry - stop) : null
  const reward = valid && take != null ? Math.abs(take - entry) : null
  return {
    entry,
    stop,
    take,
    stopPct: valid && stop != null ? stop / entry - 1 : null,
    takePct: valid && take != null ? take / entry - 1 : null,
    riskPerShare: riskPerShare && riskPerShare > 0 ? riskPerShare : null,
    rr: riskPerShare && riskPerShare > 0 && reward != null ? reward / riskPerShare : null,
  }
}

export interface RiskSize {
  shares: number
  /** 按这个股数实际承担的风险金额 */
  risk: number
  /** 需要的资金 */
  cost: number
  /** 被可用资金封顶 */
  cappedByCash: boolean
  /** 风险金额连一手都不够 */
  belowLot: boolean
}

/**
 * 按单笔愿亏金额算买入股数。
 * entry / stop 缺失、止损不在入场下方、愿亏金额非正时返回 null（界面提示先补价格）。
 */
export function sizeByRisk(symbol: string, riskAmount: number, entry: number | null, stop: number | null, cash: number | null): RiskSize | null {
  if (!Number.isFinite(riskAmount) || riskAmount <= 0) return null
  if (entry == null || stop == null || !(entry > 0) || !(stop > 0) || stop >= entry) return null
  const perShare = entry - stop
  let shares = roundBuyShares(symbol, riskAmount / perShare)
  const belowLot = shares < minBuyLot(symbol)
  let cappedByCash = false
  if (cash != null && Number.isFinite(cash) && shares * entry > cash) {
    shares = roundBuyShares(symbol, cash / entry)
    cappedByCash = true
  }
  return { shares, risk: shares * perShare, cost: shares * entry, cappedByCash, belowLot }
}

export interface CaseRow {
  id: string
  symbol: string
  date: string
  outcome: string
  /** 小数口径（KbCase.pnlPct 是百分点，这里 ÷100） */
  ret: number | null
  holdingDays: number | null
  emotionPhase: string
}

export interface CaseSummary {
  rows: CaseRow[]
  wins: number
  losses: number
  decided: number
  avgReturn: number | null
}

export function caseSummary(hits: KbCaseHit[], limit = 5): CaseSummary {
  const rows = hits.slice(0, limit).map((h) => ({
    id: h.kbCase.id,
    symbol: h.kbCase.stockCode,
    date: (h.kbCase.signalTime || '').slice(0, 10),
    outcome: h.kbCase.outcome,
    ret: h.kbCase.pnlPct != null ? h.kbCase.pnlPct / 100 : null,
    holdingDays: h.kbCase.holdingDays,
    emotionPhase: h.kbCase.emotionPhase,
  }))
  const decidedRows = rows.filter((r) => r.outcome === 'win' || r.outcome === 'loss' || r.outcome === 'flat')
  const rets = rows.map((r) => r.ret).filter((x): x is number => x != null)
  return {
    rows,
    wins: rows.filter((r) => r.outcome === 'win').length,
    losses: rows.filter((r) => r.outcome === 'loss').length,
    decided: decidedRows.length,
    avgReturn: rets.length ? rets.reduce((a, b) => a + b, 0) / rets.length : null,
  }
}

export const OUTCOME_LABEL: Record<string, string> = {
  win: '盈利',
  loss: '亏损',
  flat: '持平',
  unfilled: '未成交',
  cancelled: '已撤',
}
