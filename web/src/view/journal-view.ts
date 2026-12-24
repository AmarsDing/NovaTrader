/**
 * 交易日志的展示口径（业务深度方案第二期 N-01/N-02/N-03）：维度与标签的中文名、总览数字、收益拆分。
 * 收益拆分（第三期）：把已平仓交易的净盈亏拆成「按信号价买卖的部分」「执行滑点」「费用」，
 * 回答「钱是靠选股赚的还是靠执行亏的」。
 */
import type { JournalTrip } from '@/api/journal'
import { strategyLabel } from '@/utils/format'

export const DIM_LABEL: Record<string, string> = { strategy: '模板', session: '入场时段', hold: '持有期', board: '板块', label: '人工标签' }
export const SESSION_LABEL: Record<string, string> = { auction: '竞价', morning: '早盘', afternoon: '午后' }
export const HOLD_LABEL: Record<string, string> = { '1d': '隔日', '2-3d': '2–3 日', '4d+': '4 日以上', open: '持仓中' }
export const BOARD_LABEL: Record<string, string> = { main: '主板', chinext: '创业板', star: '科创板', bse: '北交所' }

/** 结构化错因分类与纪律复盘项（供交易日志复盘弹窗使用）。 */
export const MISTAKE_CATEGORIES = ['追高', '扛单', '止损不坚决', '卖飞', '仓位过重', '情绪化', '计划外'] as const
export const DISCIPLINE_ITEMS = ['按计划入场', '严格执行止损', '分批止盈控回吐', '仓位符合上限'] as const

export interface JournalReflection {
  mistake: string
  disciplines: string[]
  note: string
  updatedAt: string
}

export interface JournalFilter {
  onlyClosed?: boolean
  symbolQuery?: string
  strategy?: string
  pnlSign?: 'all' | 'win' | 'loss'
  label?: string
}

export function filterJournalTrips(trips: readonly JournalTrip[], filter: JournalFilter): JournalTrip[] {
  const q = (filter.symbolQuery || '').trim().toUpperCase()
  const strat = (filter.strategy || '').trim()
  const label = (filter.label || '').trim()
  return trips.filter((t) => {
    if (filter.onlyClosed && t.status !== 'closed') return false
    if (q && !t.symbol.toUpperCase().includes(q)) return false
    if (strat) {
      const s = t.strategy || 'manual'
      if (s !== strat) return false
    }
    if (filter.pnlSign === 'win' && !(t.pnl != null && t.pnl > 0)) return false
    if (filter.pnlSign === 'loss' && !(t.pnl != null && t.pnl < 0)) return false
    if (label && !t.labels.includes(label)) return false
    return true
  })
}

const REFLECTION_PREFIX = 'nt:journal:reflection:v1:'

export function loadJournalReflection(book: string, key: string): JournalReflection | null {
  if (!key || typeof localStorage === 'undefined') return null
  try {
    const raw = localStorage.getItem(`${REFLECTION_PREFIX}${book}:${key}`)
    if (!raw) return null
    const parsed = JSON.parse(raw) as Partial<JournalReflection>
    return {
      mistake: typeof parsed.mistake === 'string' ? parsed.mistake : '',
      disciplines: Array.isArray(parsed.disciplines) ? parsed.disciplines.map(String) : [],
      note: typeof parsed.note === 'string' ? parsed.note : '',
      updatedAt: typeof parsed.updatedAt === 'string' ? parsed.updatedAt : '',
    }
  } catch {
    return null
  }
}

export function saveJournalReflection(book: string, key: string, ref: JournalReflection): void {
  if (!key || typeof localStorage === 'undefined') return
  try {
    localStorage.setItem(`${REFLECTION_PREFIX}${book}:${key}`, JSON.stringify(ref))
  } catch {
    // 忽略隐私模式配额限制
  }
}

export function groupKeyLabel(dim: string, key: string): string {
  if (dim === 'strategy') return key === 'manual' ? '手动交易' : strategyLabel(key)
  if (dim === 'session') return SESSION_LABEL[key] || key
  if (dim === 'hold') return HOLD_LABEL[key] || key
  if (dim === 'board') return BOARD_LABEL[key] || key
  return key
}

export interface JournalKpis {
  closed: number
  open: number
  winRate: number | null
  totalPnl: number
  expectancy: number | null
  avgR: number | null
  rCount: number
  avgExitEff: number | null
  effCount: number
  /** 盈利交易里，最大浮盈超过实际收益 2 倍的笔数（拿不住） */
  gaveBack: number
  /** 亏损交易里，最大浮盈曾超过 3% 的笔数（坐了过山车） */
  roundTrip: number
}

export function journalKpis(trips: JournalTrip[]): JournalKpis {
  const closed = trips.filter((t) => t.status === 'closed' && t.pnl != null && t.pnlPct != null)
  const wins = closed.filter((t) => (t.pnl ?? 0) > 0)
  const losses = closed.filter((t) => (t.pnl ?? 0) <= 0)
  const avg = (xs: number[]) => (xs.length ? xs.reduce((a, b) => a + b, 0) / xs.length : null)
  const winRate = closed.length ? wins.length / closed.length : null
  const avgWin = avg(wins.map((t) => t.pnlPct!))
  const avgLoss = avg(losses.map((t) => t.pnlPct!))
  const rs = closed.map((t) => t.r).filter((x): x is number => x != null)
  const effs = closed.map((t) => t.exitEff).filter((x): x is number => x != null)
  return {
    closed: closed.length,
    open: trips.filter((t) => t.status === 'open').length,
    winRate,
    totalPnl: closed.reduce((s, t) => s + (t.pnl ?? 0), 0),
    expectancy: winRate == null ? null : winRate * (avgWin ?? 0) + (1 - winRate) * (avgLoss ?? 0),
    avgR: avg(rs),
    rCount: rs.length,
    avgExitEff: avg(effs),
    effCount: effs.length,
    gaveBack: wins.filter((t) => t.mfe != null && t.pnlPct != null && t.mfe > t.pnlPct * 2).length,
    roundTrip: losses.filter((t) => t.mfe != null && t.mfe > 0.03).length,
  }
}

export interface PnlAttribution {
  trades: number
  /** 净盈亏合计 */
  net: number
  /** 按信号入场价买入、实际价卖出的盈亏（选股与择时） */
  signal: number
  /** 买入价相对信号价的偏差造成的盈亏（负数表示买贵了） */
  slippage: number
  /** 费用（负数） */
  fees: number
  /** 没有关联信号的交易净盈亏（手动交易） */
  manual: number
}

/** 收益拆分：只用已平仓交易；没有信号入场价或 slippage <= -1（非法分母）的计入「手动交易」。 */
export function attributePnl(trips: JournalTrip[]): PnlAttribution {
  const out: PnlAttribution = { trades: 0, net: 0, signal: 0, slippage: 0, fees: 0, manual: 0 }
  for (const t of trips) {
    if (t.status !== 'closed' || t.pnl == null || t.avgExit == null) continue
    out.trades++
    out.net += t.pnl
    if (t.slippage == null || !Number.isFinite(t.slippage) || t.slippage <= -1) {
      out.manual += t.pnl
      continue
    }
    const sigEntry = t.avgEntry / (1 + t.slippage)
    out.signal += (t.avgExit - sigEntry) * t.qty
    out.slippage += (sigEntry - t.avgEntry) * t.qty
    out.fees -= t.fees
  }
  return out
}
