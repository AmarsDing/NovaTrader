/**
 * 个股全景（业务深度方案第一期 D3，2026-12-07）的纯计算：研报预期汇总、筹码区间刻度、封板质量。
 * 展示在 workspace/F10Drawer.vue 的各页签（组件在 workspace/panorama/）。
 */
import type { ChipDistribution, ReportEstimateRow } from '@/api/market'
import type { LimitBoard } from '@/api/types/market'
import type { SignalItem } from '@/api/types/strategy'

/* ── 研报预期 ─────────────────────────────────────────────────────────── */

export interface EstimateYear {
  year: number
  /** 给出该年度 EPS 的机构数 */
  orgs: number
  epsMedian: number | null
  epsMin: number | null
  epsMax: number | null
  /** 分歧度：(最高 − 最低) ÷ 中位数；机构少于 2 家为 null */
  dispersion: number | null
}

export interface EstimateSummary {
  years: EstimateYear[]
  /** 覆盖机构数（去重） */
  orgCount: number
  /** 目标价区间（所有给了目标价的研报） */
  aimLow: number | null
  aimHigh: number | null
  aimCount: number
  /** 每家机构最新一份研报的评级分布 */
  ratings: { rating: string; count: number }[]
  /** 评级较前次有变化的研报（最近 5 条） */
  changes: { org: string; date: string; from: string; to: string }[]
  latestDate: string
}

function median(xs: number[]): number | null {
  if (!xs.length) return null
  const s = [...xs].sort((a, b) => a - b)
  const mid = Math.floor(s.length / 2)
  return s.length % 2 ? s[mid]! : (s[mid - 1]! + s[mid]!) / 2
}

export function summarizeEstimates(rows: ReportEstimateRow[]): EstimateSummary {
  const byYear = new Map<number, Map<string, number>>()
  for (const r of rows) {
    if (r.eps == null || !r.estYear) continue
    const m = byYear.get(r.estYear) ?? new Map<string, number>()
    // 同一机构同一年度取最新一份（rows 已按发布日倒序）
    if (!m.has(r.org)) m.set(r.org, r.eps)
    byYear.set(r.estYear, m)
  }
  const years = [...byYear.entries()]
    .sort((a, b) => a[0] - b[0])
    .map(([year, m]) => {
      const eps = [...m.values()]
      const med = median(eps)
      const min = eps.length ? Math.min(...eps) : null
      const max = eps.length ? Math.max(...eps) : null
      return {
        year,
        orgs: eps.length,
        epsMedian: med,
        epsMin: min,
        epsMax: max,
        dispersion: eps.length >= 2 && med != null && med !== 0 && min != null && max != null ? (max - min) / Math.abs(med) : null,
      }
    })
  const aims = rows.flatMap((r) => [r.aimLow, r.aimHigh]).filter((x): x is number => x != null && x > 0)
  const latestByOrg = new Map<string, ReportEstimateRow>()
  for (const r of rows) if (!latestByOrg.has(r.org)) latestByOrg.set(r.org, r)
  const ratingCount = new Map<string, number>()
  for (const r of latestByOrg.values()) if (r.rating) ratingCount.set(r.rating, (ratingCount.get(r.rating) ?? 0) + 1)
  const seen = new Set<string>()
  const changes: EstimateSummary['changes'] = []
  for (const r of rows) {
    const key = `${r.org}|${r.publishDate}`
    if (seen.has(key)) continue
    seen.add(key)
    if (r.rating && r.lastRating && r.rating !== r.lastRating) changes.push({ org: r.org, date: r.publishDate, from: r.lastRating, to: r.rating })
    if (changes.length >= 5) break
  }
  return {
    years,
    orgCount: latestByOrg.size,
    aimLow: aims.length ? Math.min(...aims) : null,
    aimHigh: aims.length ? Math.max(...aims) : null,
    aimCount: rows.filter((r) => r.aimLow != null || r.aimHigh != null).length,
    ratings: [...ratingCount.entries()].map(([rating, count]) => ({ rating, count })).sort((a, b) => b.count - a.count),
    changes,
    latestDate: rows[0]?.publishDate ?? '',
  }
}

/* ── 筹码区间刻度 ─────────────────────────────────────────────────────── */

export interface ChipScale {
  min: number
  max: number
  /** 0–100 的位置百分比 */
  pos: (v: number | null) => number | null
}

/** 把 70% / 90% 成本区、均价、现价放到同一把尺子上；缺价格返回 null。 */
export function chipScale(c: ChipDistribution | null): ChipScale | null {
  if (!c || c.status !== 'ok') return null
  const vals = [c.cost90Lo, c.cost90Hi, c.cost70Lo, c.cost70Hi, c.avgCost, c.price, c.peakPrice].filter(
    (x): x is number => x != null && Number.isFinite(x) && x > 0,
  )
  if (vals.length < 2) return null
  const lo = Math.min(...vals)
  const hi = Math.max(...vals)
  const pad = (hi - lo) * 0.06 || hi * 0.02
  const min = lo - pad
  const max = hi + pad
  return {
    min,
    max,
    pos: (v) => (v == null || !Number.isFinite(v) ? null : ((v - min) / (max - min)) * 100),
  }
}

/* ── 封板质量 ─────────────────────────────────────────────────────────── */

export interface SealView {
  status: 'sealed' | 'broken'
  consecutive: number | null
  firstSealAt: string
  lastSealAt: string
  lastBreakAt: string
  openCount: number | null
  sealAmount: number | null
  limitPrice: number | null
  tradeDate: string
}

export function sealOf(boards: LimitBoard[], symbol: string): SealView | null {
  const b = boards.find((x) => x.symbol === symbol && (x.direction || 'UP').toUpperCase() === 'UP')
  if (!b) return null
  return {
    status: (b.status || '').toUpperCase() === 'BROKEN' ? 'broken' : 'sealed',
    consecutive: b.consecutive,
    firstSealAt: b.firstSealAt,
    lastSealAt: b.lastSealAt,
    lastBreakAt: b.lastBreakAt ?? '',
    openCount: b.openCount,
    sealAmount: b.sealAmount,
    limitPrice: b.limitPrice,
    tradeDate: b.tradeDate,
  }
}

export const FINANCE_KIND: Record<string, string> = {
  forecast: '业绩预告',
  express: '业绩快报',
  indicator: '财务指标',
}

/** 这只票一段时间内的信号汇总。只统计已平仓且带收益的信号；样本少于 5 笔时不报胜率。 */
export interface SignalHistorySummary {
  total: number
  buys: number
  closed: number
  wins: number
  winRate: number | null
  avgPnl: number | null
}

export function summarizeSignalHistory(items: SignalItem[]): SignalHistorySummary {
  const closed = items.filter((s) => s.hasPnl && s.pnlPct != null)
  const wins = closed.filter((s) => (s.pnlPct ?? 0) > 0).length
  const sum = closed.reduce((a, s) => a + (s.pnlPct ?? 0), 0)
  return {
    total: items.length,
    buys: items.filter((s) => s.side === 'buy').length,
    closed: closed.length,
    wins,
    winRate: closed.length >= 5 ? wins / closed.length : null,
    avgPnl: closed.length ? sum / closed.length : null,
  }
}

/** 以 end 为止往前 days 天的起始日（YYYY-MM-DD，按日历日）。 */
export function rangeStart(end: string, days: number): string {
  const [y, m, d] = end.split('-').map(Number)
  if (!y || !m || !d) return ''
  const t = new Date(Date.UTC(y, m - 1, d - days))
  return t.toISOString().slice(0, 10)
}
