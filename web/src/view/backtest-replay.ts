/**
 * 回测交易回放纯函数（TSP TradeKlineModal / useListNav 移植，研究报告 §3.1）。
 *
 * 数据纪律（CLAUDE.md §8-6）：
 * - NT 的 BacktestTrade 是**逐笔成交**（side/price/time/pnl per row），不是 TSP 的回合制，
 *   所以回放只做「被点成交 + 同标的同窗全部成交」的现场还原，**不伪造回合配对**；
 * - 时间不可解析的成交不放上 K 线（宁缺不摆错位）；色值由调用方注入主题色，纯函数不依赖主题。
 */
import type { BacktestTrade } from '@/api/types/backtest'
import type { JournalTrip } from '@/api/journal'
import type { KlineLevel, KlineMarker } from '@/viz/NtKline.vue'
import { formatDate } from '@/utils/time'
import { fillSideTone, type FillSideTone } from './market-markers'

/** K 线回放支持频率（日线 / 5 分钟 / 1 分钟）。 */
export type ReplayFreq = '1m' | '5m' | '1d'

/** 纯函数配色注入（避免本模块反向依赖主题单例，便于单测）。 */
export interface ReplayColors {
  up: string
  down: string
  neutral: string
  warn?: string
  accent?: string
}

/** 回合级交易回放可选参考位（止损/止盈仅当真实记录存在时传入，严禁编造）。 */
export interface JournalReplayRefs {
  stopLoss?: number | null
  takeProfit?: number | null
}

function toneColor(tone: FillSideTone, colors: ReplayColors): string {
  return tone === 'up' ? colors.up : tone === 'down' ? colors.down : colors.neutral
}

/** 成交方向单字；除权入账与摘牌结清不是场内买卖，单独标出。未知返回「·」。 */
export function tradeSideShort(side: string): string {
  return { buy: '买', sell: '卖', dividend: '息', delist: '退' }[side] ?? '·'
}

/** 图表窗口：被点交易日 ±before/after 个自然日 → {start,end}（'YYYY-MM-DD'，含两端）；日期非法 → null。 */
export function tradeWindow(date: string, before = 45, after = 20): { start: string; end: string } | null {
  // 形如之外还要语义合法：'2026-02-30' 这类伪日期会被 Date.parse 归一化成 3/2，必须回读拦截（评审 P2-2）。
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(date)
  if (!m) return null
  const y = Number(m[1])
  const mo = Number(m[2])
  const d = Number(m[3])
  const t = Date.UTC(y, mo - 1, d)
  const dt = new Date(t)
  if (dt.getUTCFullYear() !== y || dt.getUTCMonth() !== mo - 1 || dt.getUTCDate() !== d) return null
  const day = 86_400_000
  return {
    start: new Date(t - before * day).toISOString().slice(0, 10),
    end: new Date(t + after * day).toISOString().slice(0, 10),
  }
}

/** 导航链条目：表格同序（索引即链位），不重排。 */
export interface TradeNavItem extends BacktestTrade {
  index: number
}

/** 导航链构建：保持传入顺序（与交易明细表默认序一致），索引即链位。 */
export function buildTradeNavItems(trades: readonly BacktestTrade[]): TradeNavItem[] {
  return trades.map((trade, index) => ({ ...trade, index }))
}

/** 链内步进：越界返回 null（由调用方决定是否提示「已是第一笔/最后一笔」）。 */
export function navStep(current: number, delta: number, total: number): number | null {
  if (total <= 0) return null
  const next = current + delta
  return next < 0 || next >= total ? null : next
}

/**
 * 同窗同标的成交 → K 线标记：买 arrowUp/belowBar、卖 arrowDown/aboveBar、方向未知 circle/inBar（中性色）。
 * 同日同向聚合为一条并缀「×N」（密集成交不糊图）；按（交易日, 方向）升序输出。
 * 时间不可解析的成交被排除（不摆错位）。
 */
export function tradeMarkers(
  trades: readonly BacktestTrade[],
  opts: { symbol: string; start: string; end: string; colors: ReplayColors },
): KlineMarker[] {
  const code = opts.symbol
  if (!code) return []
  const groups = new Map<string, { time: string; side: string; count: number }>()
  for (const trade of trades) {
    if (trade.symbol !== code) continue
    // 与 K 线落轴同口径（chartTime 日线=上海历 'YYYY-MM-DD'）；不可解析的成交排除，不摆错位。
    const date = formatDate(trade.time)
    if (!date) continue
    if (opts.start && date < opts.start) continue
    if (opts.end && date > opts.end) continue
    const key = `${date}|${trade.side}`
    const hit = groups.get(key)
    if (hit) hit.count += 1
    else groups.set(key, { time: date, side: trade.side, count: 1 })
  }
  return [...groups.values()]
    .sort((a, b) => (a.time === b.time ? a.side.localeCompare(b.side) : a.time.localeCompare(b.time)))
    .map((g) => {
      const tone = fillSideTone(g.side)
      const isBuy = g.side === 'buy'
      const isSell = g.side === 'sell'
      return {
        time: g.time,
        position: isSell ? 'aboveBar' : isBuy ? 'belowBar' : 'inBar',
        color: toneColor(tone, opts.colors),
        shape: isSell ? 'arrowDown' : isBuy ? 'arrowUp' : 'circle',
        text: g.count > 1 ? `${tradeSideShort(g.side)} ×${g.count}` : tradeSideShort(g.side),
      }
    })
}

/** 被点成交价水平线：买 up 色虚线 / 卖 down 色虚线 / 方向未知中性；价非法或 ≤0 → 不画（缺省不显线）。 */
export function tradeCostLines(trade: BacktestTrade, colors: ReplayColors): KlineLevel[] {
  const p = trade.price
  if (p == null || !Number.isFinite(p) || p <= 0) return []
  const title = trade.side === 'buy' ? '买价' : trade.side === 'sell' ? '卖价' : trade.side === 'delist' ? '摘牌结清价' : '成交价'
  return [{ price: p, color: toneColor(fillSideTone(trade.side), colors), title, lineStyle: 'dashed' }]
}

/** 回合级交易（JournalTrip）的 K 线回放窗口：支持 1m / 5m / 1d。 */
export function journalTripWindow(
  trip: Pick<JournalTrip, 'openAt' | 'closeAt' | 'status'>,
  freq: ReplayFreq = '1d',
): { start: string; end: string } | null {
  const openDay = formatDate(trip.openAt)
  if (!openDay) return null
  const closeDay = trip.status === 'closed' && trip.closeAt ? formatDate(trip.closeAt) : ''
  const endAnchor = closeDay && closeDay >= openDay ? closeDay : openDay

  if (freq === '1m') {
    const startW = tradeWindow(openDay, 0, 0)
    const endW = tradeWindow(endAnchor, 0, 0)
    if (!startW || !endW) return null
    return { start: startW.start, end: endW.end }
  }
  if (freq === '5m') {
    const startW = tradeWindow(openDay, 1, 0)
    const endW = tradeWindow(endAnchor, 0, 1)
    if (!startW || !endW) return null
    return { start: startW.start, end: endW.end }
  }
  const startW = tradeWindow(openDay, 20, 0)
  const endW = tradeWindow(endAnchor, 0, 15)
  if (!startW || !endW) return null
  return { start: startW.start, end: endW.end }
}

/** 回合级交易的开/平仓 K 线标记（日线用 YYYY-MM-DD，分钟线尽量保留原始时间戳交由 NtKline 对齐）。 */
export function journalTripMarkers(
  trip: Pick<JournalTrip, 'openAt' | 'closeAt' | 'status' | 'pnlPct'>,
  colors: ReplayColors,
  freq: ReplayFreq = '1d',
): KlineMarker[] {
  const out: KlineMarker[] = []
  const openDay = formatDate(trip.openAt)
  if (openDay) {
    out.push({
      time: freq === '1d' ? openDay : trip.openAt || openDay,
      position: 'belowBar',
      color: colors.up,
      shape: 'arrowUp',
      text: '开仓',
    })
  }
  if (trip.status === 'closed' && trip.closeAt) {
    const closeDay = formatDate(trip.closeAt)
    if (closeDay) {
      const pctText =
        trip.pnlPct != null && Number.isFinite(trip.pnlPct)
          ? ` ${trip.pnlPct > 0 ? '+' : ''}${(trip.pnlPct * 100).toFixed(1)}%`
          : ''
      out.push({
        time: freq === '1d' ? closeDay : trip.closeAt || closeDay,
        position: 'aboveBar',
        color: colors.down,
        shape: 'arrowDown',
        text: `平仓${pctText}`,
      })
    }
  }
  return out
}

/** 回合级交易水平参考线：入场/出场均价 + 真实 SL/TP（缺省不画）+ MFE/MAE 极值参考线。 */
export function journalTripLevels(
  trip: Pick<JournalTrip, 'avgEntry' | 'avgExit' | 'status' | 'mfe' | 'mae'>,
  colors: ReplayColors,
  refs: JournalReplayRefs = {},
): KlineLevel[] {
  const out: KlineLevel[] = []
  if (Number.isFinite(trip.avgEntry) && trip.avgEntry > 0) {
    out.push({ price: trip.avgEntry, color: colors.up, title: '入场均价', lineStyle: 'dashed' })
  }
  if (trip.status === 'closed' && trip.avgExit != null && Number.isFinite(trip.avgExit) && trip.avgExit > 0) {
    out.push({ price: trip.avgExit, color: colors.down, title: '出场均价', lineStyle: 'dashed' })
  }
  if (refs.stopLoss != null && Number.isFinite(refs.stopLoss) && refs.stopLoss > 0) {
    out.push({ price: refs.stopLoss, color: colors.warn || colors.down, title: '止损 SL', lineStyle: 'dotted' })
  }
  if (refs.takeProfit != null && Number.isFinite(refs.takeProfit) && refs.takeProfit > 0) {
    out.push({ price: refs.takeProfit, color: colors.accent || colors.up, title: '止盈 TP', lineStyle: 'dotted' })
  }
  if (Number.isFinite(trip.avgEntry) && trip.avgEntry > 0) {
    if (trip.mfe != null && Number.isFinite(trip.mfe) && trip.mfe > 0) {
      out.push({
        price: Number((trip.avgEntry * (1 + trip.mfe)).toFixed(3)),
        color: colors.up,
        title: `MFE +${(trip.mfe * 100).toFixed(1)}%`,
        lineStyle: 'dotted',
      })
    }
    if (trip.mae != null && Number.isFinite(trip.mae) && trip.mae < 0) {
      out.push({
        price: Number((trip.avgEntry * (1 + trip.mae)).toFixed(3)),
        color: colors.down,
        title: `MAE ${(trip.mae * 100).toFixed(1)}%`,
        lineStyle: 'dotted',
      })
    }
  }
  return out
}
