/**
 * 作战中枢「盘面温度」与「风险预算」的纯计算（业务深度方案第一期 D1，2026-12-07）。
 *
 * 口径见 docs/NovaTrader/plan/2026-12-07-业务深度优化完善方案.md 第 10 节：
 * - 晋级率直接用后端 GetLadder 的分档（1→2、2→3、3 板及以上→再进一板），这里只做「今日 / 上一日 / 近 N 日」对比；
 * - 梯队断层：最高板与首板之间某一层 0 只封板；
 * - 亏钱效应：昨日涨停股今日收盘跌超 5% 的只数与占比，只在收盘口径（hasClose）下算，盘中显示缺失；
 * - 所有数没取到一律 null，界面显示「—」，不拿 0 冒充。
 *
 * 当日晋级率、炸板数这类是「全市场普查」，不是抽样估计，不套用「样本少于 30 标样本不足」的规则；
 * 样本数照样显示。胜率、评分后验这类估计值才标样本不足。
 */
import type { EmotionPathPoint, LadderStep, LadderSummary, PremiumSummary } from '@/api/market'
import type { RiskLimitItem } from '@/api/risk'
import type { LimitBoard } from '@/api/types/market'
import type { Position } from '@/api/types/trade'

/** 昨板今日「大跌」阈值：收盘溢价 ≤ -5%。 */
export const BIG_DROP = -0.05
/** 晋级率相对上一日变化超过 5 个百分点才算升 / 降，避免小样本日抖动。 */
export const PROMOTE_DELTA = 0.05

/* ── 梯队 ─────────────────────────────────────────────────────────────── */

export interface TierRow {
  height: number
  /** 收盘（或当前）仍封住的只数 */
  sealed: number
  /** 炸板只数 */
  broken: number
  symbols: string[]
}

export interface TierBoard {
  rows: TierRow[]
  /** 最高封板高度；今天一只都没封住为 null */
  maxHeight: number | null
  /** 断层：1 < h < maxHeight 且该层 0 只封板 */
  gaps: number[]
  sealedTotal: number
  brokenTotal: number
  /** 连板数没取到的涨停板，不猜高度 */
  unknown: number
}

export function buildTierBoard(boards: LimitBoard[]): TierBoard {
  const byHeight = new Map<number, TierRow>()
  let unknown = 0
  let sealedTotal = 0
  let brokenTotal = 0
  for (const b of boards) {
    if (b.direction && b.direction.toUpperCase() !== 'UP') continue
    const broken = (b.status || '').toUpperCase() === 'BROKEN'
    if (broken) brokenTotal++
    else sealedTotal++
    const h = b.consecutive
    if (h == null || !Number.isFinite(h) || h < 1) {
      unknown++
      continue
    }
    const height = Math.floor(h)
    const row = byHeight.get(height) ?? { height, sealed: 0, broken: 0, symbols: [] }
    if (broken) row.broken++
    else {
      row.sealed++
      row.symbols.push(b.symbol)
    }
    byHeight.set(height, row)
  }
  const sealedHeights = [...byHeight.values()].filter((r) => r.sealed > 0).map((r) => r.height)
  const maxHeight = sealedHeights.length ? Math.max(...sealedHeights) : null
  const top = Math.max(maxHeight ?? 0, ...[...byHeight.keys()])
  const rows: TierRow[] = []
  for (let h = top; h >= 1; h--) rows.push(byHeight.get(h) ?? { height: h, sealed: 0, broken: 0, symbols: [] })
  const gaps = maxHeight == null ? [] : rows.filter((r) => r.height > 1 && r.height < maxHeight && r.sealed === 0).map((r) => r.height)
  return { rows, maxHeight, gaps, sealedTotal, brokenTotal, unknown }
}

/* ── 晋级率 ───────────────────────────────────────────────────────────── */

export type Trend = 'up' | 'down' | 'flat'

export interface PromoteRow {
  from: number
  label: string
  /** 最近考察日 */
  latest: LadderStep | null
  /** 上一考察日 */
  prev: LadderStep | null
  /** 窗口合计 */
  total: LadderStep | null
  /** 最近考察日相对上一考察日；任一方无样本为 null */
  trend: Trend | null
}

const PROMOTE_LABEL: Record<number, string> = { 1: '1 进 2', 2: '2 进 3', 3: '3 板以上再进' }

function stepOf(steps: LadderStep[] | undefined, from: number): LadderStep | null {
  const s = steps?.find((x) => x.fromHeight === from)
  return s && s.sample > 0 ? s : null
}

export function trendOf(cur: number | null | undefined, prev: number | null | undefined, delta = PROMOTE_DELTA): Trend | null {
  if (cur == null || prev == null || !Number.isFinite(cur) || !Number.isFinite(prev)) return null
  if (cur - prev >= delta) return 'up'
  if (prev - cur >= delta) return 'down'
  return 'flat'
}

export function buildPromoteRows(ladder: LadderSummary | null): PromoteRow[] {
  if (!ladder) return []
  const latest = ladder.days[0]
  const prev = ladder.days[1]
  return [1, 2, 3].map((from) => {
    const l = stepOf(latest?.steps, from)
    const p = stepOf(prev?.steps, from)
    return {
      from,
      label: PROMOTE_LABEL[from]!,
      latest: l,
      prev: p,
      total: stepOf(ladder.total, from),
      trend: trendOf(l?.rate, p?.rate),
    }
  })
}

/* ── 亏钱效应 ─────────────────────────────────────────────────────────── */

export interface LossEffect {
  /** 溢价考察日（昨板今日的「今日」） */
  tradeDate: string
  /** 昨板今日收盘跌超 5%：只在收盘口径下有值 */
  bigDrop: { count: number; sample: number; ratio: number } | null
  /** 昨板今日收盘红盘率：最近与上一考察日 */
  closeWin: number | null
  closeWinPrev: number | null
  closeWinTrend: Trend | null
  /** 跌停只数（最新情绪截面优先，没有就用情绪快照） */
  down: number | null
  /** 炸板只数与炸板率（最新情绪截面） */
  broken: number | null
  brokenRate: number | null
  /** 当前最高板（最新情绪截面） */
  maxHeight: number | null
}

/** 最后一个有效截面：跳过竞价占位点，也跳过涨停、跌停都为 0 的空截面（采集缺失，A 股交易日不会两者都是 0）。 */
export function latestPoint(points: EmotionPathPoint[]): EmotionPathPoint | null {
  for (let i = points.length - 1; i >= 0; i--) {
    const p = points[i]!
    if (!p.auction && (p.up > 0 || p.down > 0)) return p
  }
  return null
}

export function buildLossEffect(
  premium: PremiumSummary | null,
  points: EmotionPathPoint[],
  fallbackDown: number | null,
  fallbackBrokenRate: number | null,
): LossEffect {
  const closed = (premium?.rows ?? []).filter((r) => r.hasClose)
  const bigDropCount = closed.filter((r) => r.closePremium <= BIG_DROP).length
  const day = premium?.summary ?? premium?.days[0] ?? null
  const prevDay = premium?.days.find((d) => day && d.tradeDate !== day.tradeDate) ?? null
  const closeWin = day?.hasClose ? day.closeWin : null
  const closeWinPrev = prevDay?.hasClose ? prevDay.closeWin : null
  const pt = latestPoint(points)
  return {
    tradeDate: premium?.tradeDate || day?.tradeDate || '',
    bigDrop: closed.length ? { count: bigDropCount, sample: closed.length, ratio: bigDropCount / closed.length } : null,
    closeWin,
    closeWinPrev,
    closeWinTrend: trendOf(closeWin, closeWinPrev),
    down: pt ? pt.down : fallbackDown,
    broken: pt ? pt.broken : null,
    brokenRate: pt ? pt.brokenRate : fallbackBrokenRate,
    maxHeight: pt && pt.maxHeight > 0 ? pt.maxHeight : null,
  }
}

/* ── 情绪阶段切换 ─────────────────────────────────────────────────────── */

export interface PhaseShift {
  index: number
  time: string
  from: string
  to: string
}

/** 情绪截面里阶段发生变化的时刻（竞价占位点不算）。 */
export function phaseShifts(points: EmotionPathPoint[]): PhaseShift[] {
  const out: PhaseShift[] = []
  let last = ''
  points.forEach((p, index) => {
    if (p.auction || !p.phase) return
    if (last && p.phase !== last) out.push({ index, time: p.time, from: last, to: p.phase })
    last = p.phase
  })
  return out
}

/* ── 风险预算 ─────────────────────────────────────────────────────────── */

export type BudgetTone = 'ok' | 'warn' | 'danger' | 'unknown'

export interface BudgetRow {
  key: string
  name: string
  note: string
  /** 0–1+；未知为 null */
  ratio: number | null
  tone: BudgetTone
  usedText: string
  limitText: string
  /** 剩余额度文字（例如「还可开 2 笔」「还可用 3.2 万」）；未知为空串 */
  leftText: string
}

/** 首屏关心的五项：亏损熔断、总仓、开仓笔数、单票与板块集中度。速度类限额放到风控页。 */
export const BUDGET_KEYS = ['risk.daily_loss_pct', 'risk.max_total_pct', 'risk.max_daily_buys', 'risk.max_single_pct', 'risk.max_sector_pct']

function wan(n: number): string {
  if (Math.abs(n) >= 10_000) return `${(n / 10_000).toFixed(Math.abs(n) >= 1_000_000 ? 0 : 1)} 万`
  return `${Math.round(n)} 元`
}

/** 风控限额的数值文字：% 为小数换百分比，元换成万，其它带单位取整。 */
export function limitValueText(v: number, unit: string): string {
  if (unit === '%') return `${(v * 100).toFixed(2)}%`
  if (unit === '元') return wan(v)
  return `${Math.round(v)} ${unit}`
}

export function budgetTone(ratio: number | null): BudgetTone {
  if (ratio == null) return 'unknown'
  if (ratio >= 0.9) return 'danger'
  if (ratio >= 0.7) return 'warn'
  return 'ok'
}

export function buildBudgetRows(items: RiskLimitItem[], keys: string[] = BUDGET_KEYS): BudgetRow[] {
  const rows: BudgetRow[] = []
  for (const key of keys) {
    const it = items.find((x) => x.key === key)
    if (!it) continue
    // 后端用 -1 哨兵（适配层已归一为 null）表示「没算出来」；当日亏损的 used 为其它负数表示当日是赚的
    const usedVal = it.used
    const limitVal = it.limit
    const ratioVal = it.ratio
    const usedKnown = usedVal != null && usedVal !== -1 && (it.unit === '%' || usedVal >= 0)
    const limitKnown = limitVal != null && limitVal > 0
    const profitDay = it.unit === '%' && usedKnown && usedVal < 0
    const ratio = profitDay ? 0 : ratioVal != null && ratioVal >= 0 ? ratioVal : null
    let leftText = ''
    if (limitKnown && usedKnown && !profitDay) {
      const left = limitVal - usedVal
      if (it.unit === '笔') leftText = left > 0 ? `还可 ${Math.floor(left)} 笔` : '已用满'
      else if (it.unit === '元') leftText = left > 0 ? `还可用 ${wan(left)}` : '已用满'
      else if (it.unit === '%') leftText = left > 0 ? `距熔断 ${(left * 100).toFixed(2)}%` : '已触及'
    }
    rows.push({
      key,
      name: it.name || key,
      note: it.note,
      ratio,
      tone: budgetTone(ratio),
      usedText: profitDay ? '今日盈利' : usedKnown ? limitValueText(usedVal, it.unit) : '—',
      limitText: limitKnown ? limitValueText(limitVal, it.unit) : '—',
      leftText: profitDay ? '未消耗' : leftText,
    })
  }
  return rows
}

/* ── 持仓条 ───────────────────────────────────────────────────────────── */

export interface HoldingRow {
  symbol: string
  quantity: number | null
  available: number | null
  lastPrice: number | null
  avgCost: number | null
  /** 浮动盈亏金额与比例（相对成本） */
  pnl: number | null
  pnlPct: number | null
  stop: number | null
  take: number | null
  /** 现价距止损 / 止盈（相对现价的比例，止损为负数表示还在止损上方） */
  toStop: number | null
  toTake: number | null
  /** 已跌破止损 */
  stopHit: boolean
}

/** 持仓叠加信号里的止损 / 止盈（同一标的取最近一条买入信号）。 */
export function buildHoldingRows(
  positions: Position[],
  plans: { symbol: string; side: string; stop: number | null; take: number | null; time?: string }[],
): HoldingRow[] {
  return positions.map((p) => {
    const plan = plans
      .filter((x) => x.symbol === p.symbol && x.side === 'buy')
      .sort((a, b) => String(b.time ?? '').localeCompare(String(a.time ?? '')))[0]
    const last = p.lastPrice
    const cost = p.avgCost
    const qty = p.quantity
    const pnl = last != null && cost != null && qty != null ? (last - cost) * qty : null
    const pnlPct = last != null && cost != null && cost > 0 ? last / cost - 1 : null
    const stop = plan?.stop ?? null
    const take = plan?.take ?? null
    return {
      symbol: p.symbol,
      quantity: qty,
      available: p.available,
      lastPrice: last,
      avgCost: cost,
      pnl,
      pnlPct,
      stop,
      take,
      toStop: last != null && last > 0 && stop != null ? stop / last - 1 : null,
      toTake: last != null && last > 0 && take != null ? take / last - 1 : null,
      stopHit: last != null && stop != null && last <= stop,
    }
  })
}

/* ── 近几日对比（业务深度方案 E-01，前端由历史情绪分时取收盘截面） ──────── */

export interface PulseDay {
  date: string
  up: number
  down: number
  broken: number
  brokenRate: number
  maxHeight: number
}

export interface PulseCompare {
  prev: PulseDay | null
  /** 近 N 日均值（不含当前显示日） */
  avg: { up: number; down: number; broken: number; brokenRate: number; maxHeight: number; n: number } | null
}

/** 每个交易日取最后一个非竞价截面作为当日收盘读数；history 按日期倒序给出，排除 currentDate。 */
export function buildPulseCompare(history: { date: string; points: EmotionPathPoint[] }[], currentDate: string): PulseCompare {
  const days: PulseDay[] = []
  for (const h of history) {
    if (h.date === currentDate) continue
    const p = latestPoint(h.points)
    if (!p) continue
    days.push({ date: h.date, up: p.up, down: p.down, broken: p.broken, brokenRate: p.brokenRate, maxHeight: p.maxHeight })
  }
  days.sort((a, b) => b.date.localeCompare(a.date))
  if (!days.length) return { prev: null, avg: null }
  const n = days.length
  const mean = (k: keyof Omit<PulseDay, 'date'>) => days.reduce((s, d) => s + d[k], 0) / n
  return {
    prev: days[0]!,
    avg: { up: mean('up'), down: mean('down'), broken: mean('broken'), brokenRate: mean('brokenRate'), maxHeight: mean('maxHeight'), n },
  }
}
