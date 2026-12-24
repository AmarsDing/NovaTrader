/**
 * A 股板块涨跌幅档推断（用于 K 线「封板」高亮）。
 *
 * 已知启发式缺口：ST/*ST（±5%）、退市整理期等特别处理从代码看不出，
 * 一律按普通档算——结论只会「漏亮」不会「误亮」：真实封板日的收盘价
 * 必然精确落在普通档限制价上，放大档只会把判定门槛抬高。
 */

import { pricePrecision } from './format'

/** 默认涨跌幅档：创业板 300/301/302 与科创板 68x 为 20%，北交所（含 920 段与老 4/8 段）30%，其余主板 10%。 */
export function limitRatio(symbol: string): number {
  const digits = /^\d+/.exec(symbol.trim())?.[0] ?? ''
  if (/^920|^[48]/.test(digits)) return 0.3
  if (/^30[012]|^68/.test(digits)) return 0.2
  return 0.1
}

/** 板块角标册键（status-map board.* 三键）：与 limitRatio 同一份代码前缀口径（单源共存）。
 * 主板返回 null——主板是默认态，不打角标防视觉噪声。 */
export type BoardKey = 'board.cyb' | 'board.kcb' | 'board.bj'

export function boardTag(symbol: string): BoardKey | null {
  const digits = /^\d+/.exec(symbol.trim())?.[0] ?? ''
  if (/^920|^[48]/.test(digits)) return 'board.bj'
  if (/^30[012]/.test(digits)) return 'board.cyb'
  if (/^68/.test(digits)) return 'board.kcb'
  return null
}

export type LimitState = 'up' | 'down'

export interface LimitPrices {
  up: number
  down: number
}

function roundToPrecision(value: number, symbol: string): number {
  const digits = pricePrecision(symbol)
  const factor = 10 ** digits
  return Math.round(Number((value * factor).toFixed(8))) / factor
}

/**
 * 理论涨跌停价：按标的最小变动价位精度（ETF/LOF/可转债/REITs 3 位，普通 A 股 2 位）四舍五入。
 * preClose 缺失或非正 → null（严守「没取到 ≠ 0」）。
 */
export function limitPrices(preClose: number | null, symbol: string): LimitPrices | null {
  if (preClose == null || !Number.isFinite(preClose) || preClose <= 0) return null
  const ratio = limitRatio(symbol)
  return {
    up: roundToPrecision(preClose * (1 + ratio), symbol),
    down: roundToPrecision(preClose * (1 - ratio), symbol),
  }
}

/**
 * 涨/跌停封板判定：收盘价精确等于按标的精度取整的理论限制价，
 * 且当日最高/最低=收盘（尾盘封死未开板）。prevClose 缺失 → null（不猜）。
 */
export function limitState(
  close: number | null,
  high: number | null,
  low: number | null,
  prevClose: number | null,
  symbol: string,
): LimitState | null {
  if (!Number.isFinite(close) || !Number.isFinite(high) || !Number.isFinite(low)) return null
  const bounds = limitPrices(prevClose, symbol)
  if (!bounds) return null
  const c = roundToPrecision(close!, symbol)
  const h = roundToPrecision(high!, symbol)
  const l = roundToPrecision(low!, symbol)
  if (h === c && c === bounds.up) return 'up'
  if (l === c && c === bounds.down) return 'down'
  return null
}

/**
 * 炸板（开板回落）判定：最高价触及理论涨停价但收盘低于理论涨停价。
 * prevClose 缺失 → false（不猜）。
 */
export function isBrokenLimitUp(
  close: number | null,
  high: number | null,
  prevClose: number | null,
  symbol: string,
): boolean {
  if (!Number.isFinite(close) || !Number.isFinite(high)) return false
  const bounds = limitPrices(prevClose, symbol)
  if (!bounds) return false
  const c = roundToPrecision(close!, symbol)
  const h = roundToPrecision(high!, symbol)
  return h >= bounds.up && c < bounds.up
}
