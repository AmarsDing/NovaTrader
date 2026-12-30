/**
 * 盘中回放（业务深度方案第三期）：任选一个交易日，按时间轴重放情绪、涨停、异动和自己的成交。
 * 只用已落库的数据：情绪分时（每 5 分钟一个截面）、涨停池（首次封板时刻）、异动流水（触发时刻）、交易日志（开平时刻）。
 * 某一时刻的状态 = 该时刻及以前发生的事；无开板时间的记录仅在收盘后显示最终状态。
 */
import type { EmotionPathPoint, IntradayAlert } from '@/api/market'
import type { JournalTrip } from '@/api/journal'
import type { LimitBoard } from '@/api/types/market'

export interface ReplayState {
  time: string
  point: EmotionPathPoint | null
  /** 到这一刻已首封的涨停股（按首封时刻倒序） */
  sealed: { symbol: string; at: string; height: number | null; brokenNow: boolean }[]
  /** 到这一刻最近的异动（倒序，最多 limit 条） */
  alerts: IntradayAlert[]
  /** 到这一刻发生的自己的开仓 / 平仓 */
  trades: { symbol: string; at: string; kind: 'open' | 'close'; pnlPct: number | null }[]
}

/** 情绪截面的 time 是「HH:MM」，配上交易日变成完整时刻；已经是完整时刻的原样返回。 */
export function pointTime(time: string, day: string): string {
  return /^\d{2}:\d{2}$/.test(time) && day ? `${day}T${time}:00+08:00` : time
}

const ms = (s: string) => {
  const t = Date.parse(s)
  return Number.isFinite(t) ? t : NaN
}

function onDay(stamp: string, day: string) {
  const time = ms(stamp)
  return Number.isFinite(time) && (!day || new Date(time + 8 * 3600_000).toISOString().slice(0, 10) === day)
}

export function replayTimes(points: EmotionPathPoint[], day: string): string[] {
  return points.map((p) => pointTime(p.time, day)).filter((t) => Number.isFinite(ms(t)))
}

export function replayAt(
  t: string,
  points: EmotionPathPoint[],
  boards: LimitBoard[],
  alerts: IntradayAlert[],
  trips: JournalTrip[],
  day = '',
  limit = 12,
): ReplayState {
  const now = ms(t)
  let point: EmotionPathPoint | null = null
  for (const p of points) if (ms(pointTime(p.time, day)) <= now) point = p
  const sealed = boards
    .filter((b) => (b.direction || 'UP').toUpperCase() === 'UP' && onDay(b.firstSealAt, day) && ms(b.firstSealAt) <= now)
    .map((b) => {
      const breakAt = b.lastBreakAt ? ms(b.lastBreakAt) : NaN
      const resealAt = ms(b.lastSealAt)
      const brokenNow = Number.isFinite(breakAt)
        ? breakAt <= now && !(resealAt > breakAt && resealAt <= now)
        : b.status.toUpperCase() === 'BROKEN' && now >= ms(pointTime('15:00', day || b.tradeDate))
      return { symbol: b.symbol, at: b.firstSealAt, height: b.consecutive, brokenNow }
    })
    .sort((a, b) => ms(b.at) - ms(a.at))
  const past = alerts.filter((a) => onDay(a.time, day) && ms(a.time) <= now).sort((a, b) => ms(b.time) - ms(a.time)).slice(0, limit)
  const trades: ReplayState['trades'] = []
  for (const tr of trips) {
    if (onDay(tr.openAt, day) && ms(tr.openAt) <= now) trades.push({ symbol: tr.symbol, at: tr.openAt, kind: 'open', pnlPct: null })
    if (onDay(tr.closeAt, day) && ms(tr.closeAt) <= now) trades.push({ symbol: tr.symbol, at: tr.closeAt, kind: 'close', pnlPct: tr.pnlPct })
  }
  trades.sort((a, b) => ms(b.at) - ms(a.at))
  return { time: t, point, sealed, alerts: past, trades }
}

/** 只留在这个交易日（上海）内开仓或平仓的交易。 */
export function tripsOnDay(trips: JournalTrip[], day: string): JournalTrip[] {
  return trips.filter((t) => onDay(t.openAt, day) || onDay(t.closeAt, day))
}
