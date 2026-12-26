import { serverNow } from './server-clock'
import { formatDate } from './time'

/**
 * A 股休市日（周末之外）。与 backend/pkg/tradecal/calendar.go 同一份依据，逐年按国办放假通知追加；
 * 调休上班的周末交易所同样休市。超出已知年份时只能按周末判断。
 */
const CLOSED_RANGES: ReadonlyArray<readonly [from: string, to: string]> = [
  ['2026-01-01', '2026-01-03'],
  ['2026-02-15', '2026-02-23'],
  ['2026-04-04', '2026-04-06'],
  ['2026-05-01', '2026-05-05'],
  ['2026-06-19', '2026-06-21'],
  ['2026-09-25', '2026-09-27'],
  ['2026-10-01', '2026-10-07'],
  ['2027-01-01', '2027-01-03'],
  ['2027-02-05', '2027-02-13'],
  ['2027-04-03', '2027-04-05'],
  ['2027-05-01', '2027-05-05'],
  ['2027-06-09', '2027-06-09'],
  ['2027-09-15', '2027-09-15'],
  ['2027-10-01', '2027-10-07'],
]

/** 是不是 A 股交易日（上海日历）。无法解析返回 false。 */
export function isTradingDay(value: unknown): boolean {
  const day = formatDate(value)
  if (!day) return false
  const weekday = new Date(`${day}T00:00:00Z`).getUTCDay()
  if (weekday === 0 || weekday === 6) return false
  return !CLOSED_RANGES.some(([from, to]) => day >= from && day <= to)
}

/** 给定时刻是否落在服务端钟的上海当天。委托和成交接口返回的是最近几百笔、不分日期，凡写「今日」都要先过这道。 */
export function isToday(value: unknown): boolean {
  const day = formatDate(value)
  return day !== '' && day === formatDate(serverNow())
}

/** 严格晚于给定时刻所在日的下一个交易日（'YYYY-MM-DD'）。 */
export function nextTradingDay(value: unknown): string {
  const day = formatDate(value)
  if (!day) return ''
  let ms = Date.parse(`${day}T00:00:00+08:00`)
  for (let i = 0; i < 30; i++) {
    ms += 86_400_000
    if (isTradingDay(ms)) break
  }
  return formatDate(ms)
}
