/**
 * 个股全景（业务深度方案第一期 D3 + 2 秒排雷全景升级）的纯计算：
 * - 研报预期汇总、筹码区间刻度与防重叠标尺分道、封板质量、信号汇总；
 * - A 股板块/涨跌幅档位标签、2 秒买入前排雷胶囊提取、无量级猜测的显式比率/百分点格式化。
 */
import type { CalendarEvent, IntelItem } from '@/api/intel'
import type { ChipDistribution, FinanceBrief, RegRisk, ReportEstimateRow } from '@/api/market'
import type { LimitBoard } from '@/api/types/market'
import type { SignalItem } from '@/api/types/strategy'
import { boardTag, limitRatio, type LimitRatioOptions } from '@/utils/limit'
import { normalizeCode } from '@/utils/symbol'

/* ── 代码归一比对 ──────────────────────────────────────────────────────── */

export function sameSymbol(a: string | null | undefined, b: string | null | undefined): boolean {
  if (!a || !b) return false
  return normalizeCode(a) === normalizeCode(b)
}

/* ── 显式单位格式化（零 <= 1 量级猜测） ─────────────────────────────────── */

/** 无量纲比率（如 0.085 = +8.50%，1.05 = +105.00%），绝不做 <= 1 量级猜测。 */
export function signedRatioPct(val: number | null | undefined, digits = 2): string {
  if (val == null || !Number.isFinite(val)) return '—'
  const pct = val * 100
  return `${pct > 0 ? '+' : ''}${pct.toFixed(digits)}%`
}

/** 百分点输入（如 3.2 = +3.20%），绝不做 <= 1 乘 100 猜测。 */
export function signedPp(val: number | null | undefined, digits = 2): string {
  if (val == null || !Number.isFinite(val)) return '—'
  return `${val > 0 ? '+' : ''}${val.toFixed(digits)}%`
}

/* ── 板块与涨跌幅档位（2 秒头栏识别） ───────────────────────────────────── */

export function boardLimitLabel(symbol: string, opts?: LimitRatioOptions): string {
  const ratio = limitRatio(symbol, opts ?? {})
  if (ratio === null) return '新股无限制'
  const pct = `${Math.round(ratio * 100)}%`
  const tag = boardTag(symbol)
  const prefix =
    tag === 'board.bj'
      ? '北交'
      : tag === 'board.kcb'
        ? '科创'
        : tag === 'board.cyb'
          ? '创业'
          : opts?.st
            ? 'ST'
            : '主板'
  return `${prefix} ${pct}`
}

/* ── 2 秒买入前排雷胶囊提取（仅消耗真实接口数据，零虚构） ───────────────── */

export interface MinefieldPill {
  id: string
  label: string
  tone: 'danger' | 'warn' | 'accent' | 'neutral'
  targetTab: 'quote' | 'announce' | 'overview'
  detail: string
}

const RISKY_FORECAST_RE = /预减|首亏|续亏|增亏|略减/
const REG_MINE_TYPES = new Set([
  'holding_decrease',
  'unlock',
  'penalty',
  'delist_risk',
  'inquiry',
  'litigation',
  'pledge',
])

export function extractMinefieldPills(input: {
  regRisk?: RegRisk | null
  announcements?: IntelItem[]
  calendar?: CalendarEvent[]
  finance?: FinanceBrief | null
  st?: boolean
  suspended?: boolean
}): MinefieldPill[] {
  const pills: MinefieldPill[] = []

  if (input.suspended) {
    pills.push({
      id: 'mine-suspended',
      label: '停牌',
      tone: 'danger',
      targetTab: 'quote',
      detail: '证券字典或盘口标记停牌',
    })
  }
  if (input.st || input.regRisk?.st) {
    pills.push({
      id: 'mine-st',
      label: 'ST 风险警示',
      tone: 'danger',
      targetTab: 'quote',
      detail: '风险警示标的，须警惕退市/核查风险',
    })
  }

  const r = input.regRisk
  if (r && r.status === 'severe') {
    pills.push({
      id: 'mine-reg-severe',
      label: '严重异动',
      tone: 'danger',
      targetTab: 'quote',
      detail: `10日偏离 ${r.dev10 != null ? `${r.dev10.toFixed(1)}%` : '—'}，已触及严重异常波动`,
    })
  } else if (r && r.status === 'abnormal') {
    pills.push({
      id: 'mine-reg-abnormal',
      label: '已达异动',
      tone: 'danger',
      targetTab: 'quote',
      detail: `3日偏离 ${r.dev3 != null ? `${r.dev3.toFixed(1)}%` : '—'} / ±${r.threshold ?? '—'}%`,
    })
  } else if (r && r.status === 'near') {
    pills.push({
      id: 'mine-reg-near',
      label: '接近异动',
      tone: 'warn',
      targetTab: 'quote',
      detail: `次日向上再偏离 ${r.nextUp != null ? `${r.nextUp.toFixed(1)}%` : '—'} 将触及异动`,
    })
  }

  const cal = input.calendar ?? []
  const unlocks = cal.filter((e) => e.kind === 'unlock')
  if (unlocks.length) {
    pills.push({
      id: 'mine-cal-unlock',
      label: `解禁 ${unlocks.length}`,
      tone: 'danger',
      targetTab: 'overview',
      detail: `${unlocks[0]!.date} ${unlocks[0]!.title}`,
    })
  }
  const reduces = cal.filter((e) => e.kind === 'holding_decrease')
  if (reduces.length) {
    pills.push({
      id: 'mine-cal-reduce',
      label: `减持 ${reduces.length}`,
      tone: 'warn',
      targetTab: 'overview',
      detail: `${reduces[0]!.date} ${reduces[0]!.title}`,
    })
  }
  const earnings = cal.filter((e) => e.kind === 'earnings')
  if (earnings.length) {
    pills.push({
      id: 'mine-cal-earnings',
      label: `业绩窗 ${earnings[0]!.date.slice(5)}`,
      tone: 'accent',
      targetTab: 'overview',
      detail: `${earnings[0]!.date} ${earnings[0]!.title}`,
    })
  }

  const anns = input.announcements ?? []
  const regAnns = anns.filter((it) => it.eventType && REG_MINE_TYPES.has(it.eventType))
  if (regAnns.length) {
    pills.push({
      id: 'mine-ann-reg',
      label: `雷区公告 ${regAnns.length}`,
      tone: 'warn',
      targetTab: 'announce',
      detail: regAnns[0]!.title,
    })
  }

  const finRows = input.finance?.rows ?? []
  const riskyFin = finRows.find((row) => row.forecastType && RISKY_FORECAST_RE.test(row.forecastType))
  if (riskyFin) {
    pills.push({
      id: 'mine-fin-forecast',
      label: `业绩${riskyFin.forecastType}`,
      tone: 'danger',
      targetTab: 'overview',
      detail: `${riskyFin.endDate} ${riskyFin.summary || riskyFin.forecastType}`,
    })
  }

  return pills
}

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

/* ── 筹码区间刻度与防重叠标尺分道 ─────────────────────────────────────── */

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

export interface StaggeredRulerMark {
  key: string
  label: string
  pct: number
  lane: 0 | 1 | 2
}

/**
 * 为筹码标尺上的 均 / 峰 / 现 标记分配无重叠垂直泳道（0 / 1 / 2）：
 * 水平间距小于 minGapPct（默认 10%）时自动错层，防止文字叠字。
 */
export function staggerRulerMarks(
  marks: ReadonlyArray<{ key: string; label: string; pct: number | null }>,
  minGapPct = 10,
): StaggeredRulerMark[] {
  const valid = marks
    .filter((m): m is { key: string; label: string; pct: number } => m.pct != null && Number.isFinite(m.pct))
    .map((m) => ({ ...m, pct: Math.max(0, Math.min(100, m.pct)) }))
    .sort((a, b) => a.pct - b.pct)

  const lastPctByLane: [number, number, number] = [-999, -999, -999]
  const out: StaggeredRulerMark[] = []

  for (const item of valid) {
    let chosen: 0 | 1 | 2 = 0
    for (const lane of [0, 1, 2] as const) {
      if (item.pct - lastPctByLane[lane] >= minGapPct) {
        chosen = lane
        break
      }
      chosen = lane
    }
    lastPctByLane[chosen] = item.pct
    out.push({ ...item, lane: chosen })
  }
  return out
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
  const b = boards.find((x) => sameSymbol(x.symbol, symbol) && (x.direction || 'UP').toUpperCase() === 'UP')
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
