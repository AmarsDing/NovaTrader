/**
 * A 股板块涨跌幅档、涨跌停价、连续竞价价格笼子与集合竞价不可撤单窗口计算。
 * 与 Go 后端 backend/pkg/ashare/ashare.go 及 backend/pkg/ashare/cage.go 保持逐分完全同口径。
 *
 * 规则要点（严格对齐后端）：
 * - 涨跌幅比例：北交所 30%（含 ST）；科创板（688/689）与创业板（30x）20%（含 ST）；
 *   主板 10%；主板 ST 自 2026-07-06 起为 10%，严格早于 2026-07-06 的历史日期为 5%；
 *   新股上市前 5 个交易日（listedDays != null && listedDays <= 5）无涨跌幅限制（null）。
 * - 价格笼子（连续竞价阶段）：
 *   基准价顺序：买 = ask1 -> bid1 -> last -> prevClose；卖 = bid1 -> ask1 -> last -> prevClose；
 *   主板（60x/00x）：max(±2%, ±10 ticks/¥0.10)，超笼 REJECTED；
 *   创业板（300/301/302）：严格 ±2%（无 10 价位兜底），超笼 STAGED_INACTIVE；
 *   科创板（688/689）：严格 ±2%（无 10 价位兜底），超笼 REJECTED；
 *   北交所（920/8/4）：max(±5%, ±10 ticks)，超笼 REJECTED；
 *   买入上限向下取整到分，卖出下限向上取整到分；
 *   开盘集合竞价（09:15–09:25）与收盘集合竞价（14:57–15:00）无价格笼子限制（active: false）。
 */

import { pricePrecision } from './format'

/** 新股上市后不设涨跌幅限制的交易日数（全面注册制各板块统一）。 */
export const NO_LIMIT_DAYS = 5

/** 2026-07-06 00:00:00 CST（UTC+8）：沪深主板风险警示股票涨跌幅由 5% 调为 10%。 */
export const MAIN_BOARD_ST_10_FROM_MS = Date.parse('2026-07-06T00:00:00+08:00')

export interface LimitRatioOptions {
  /** 是否 ST / *ST 风险警示股 */
  st?: boolean
  /** 交易日期（Date / ISO 字符串 / YYYY-MM-DD / epoch ms），缺省取当前时刻 */
  date?: Date | string | number
  /** 上市交易日数（含上市首日）；<= 5 表示新股无涨跌幅限制，返回 null */
  listedDays?: number | null
}

function parseSymbolCodeAndMarket(symbol: string): { code: string; market: string } {
  const s = symbol.trim().toUpperCase()
  const dot = s.indexOf('.')
  if (dot > 0) {
    return { code: s.slice(0, dot), market: s.slice(dot + 1) }
  }
  const prefixed = /^(SH|SZ|BJ)(\d+)$/.exec(s)
  if (prefixed) {
    return { code: prefixed[2] ?? '', market: prefixed[1] ?? '' }
  }
  const digits = /^\d+/.exec(s)?.[0] ?? ''
  return { code: digits, market: '' }
}

function isBse(code: string, market: string): boolean {
  return market === 'BJ' || /^92|^[48]/.test(code)
}

function isStar(code: string): boolean {
  return code.startsWith('688') || code.startsWith('689') || code.startsWith('68')
}

function isStrictStar(code: string): boolean {
  return code.startsWith('688') || code.startsWith('689')
}

function isChiNext(code: string, market: string): boolean {
  if (market && market !== 'SZ') return false
  return /^30/.test(code)
}

function parseDateMs(date?: Date | string | number): number {
  if (date == null) return Date.now()
  if (date instanceof Date) {
    const ms = date.getTime()
    return Number.isFinite(ms) ? ms : Date.now()
  }
  if (typeof date === 'number') {
    return Number.isFinite(date) ? date : Date.now()
  }
  const trimmed = date.trim()
  if (/^\d{4}-\d{2}-\d{2}$/.test(trimmed)) {
    const ms = Date.parse(`${trimmed}T00:00:00+08:00`)
    return Number.isFinite(ms) ? ms : Date.now()
  }
  const ms = Date.parse(trimmed)
  return Number.isFinite(ms) ? ms : Date.now()
}

/**
 * 涨跌幅档位（对齐 backend/pkg/ashare/ashare.go RatioOn）：
 * - 创业板 30x 与科创板 68x 为 20%（含 ST）；
 * - 北交所（.BJ 或 92x/4x/8x）为 30%（含 ST）；
 * - 主板 10%；主板 ST 在严格早于 2026-07-06 的日期为 5%，2026-07-06 起为 10%；
 * - 新股前 5 个交易日（listedDays != null && listedDays <= 5）无涨跌幅限制，返回 null。
 */
export function limitRatio(symbol: string): number
export function limitRatio(
  symbol: string,
  opts: { st?: boolean; date?: Date | string | number; listedDays?: undefined },
): number
export function limitRatio(symbol: string, opts: LimitRatioOptions): number | null
export function limitRatio(symbol: string, opts?: LimitRatioOptions): number | null {
  if (opts?.listedDays != null && Number.isFinite(opts.listedDays) && opts.listedDays <= NO_LIMIT_DAYS) {
    return null
  }
  const { code, market } = parseSymbolCodeAndMarket(symbol)
  if (isBse(code, market)) return 0.3
  if (isStar(code) || isChiNext(code, market)) return 0.2
  if (opts?.st && parseDateMs(opts.date) < MAIN_BOARD_ST_10_FROM_MS) return 0.05
  return 0.1
}

/** 板块角标册键（status-map board.* 三键）：与 limitRatio 同一份代码前缀口径（单源共存）。
 * 主板返回 null——主板是默认态，不打角标防视觉噪声。 */
export type BoardKey = 'board.cyb' | 'board.kcb' | 'board.bj'

export function boardTag(symbol: string): BoardKey | null {
  const { code, market } = parseSymbolCodeAndMarket(symbol)
  if (isBse(code, market)) return 'board.bj'
  if (isChiNext(code, market)) return 'board.cyb'
  if (isStar(code)) return 'board.kcb'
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
 * 理论涨跌停价：使用整数基点口径四舍五入到标的最小价位精度
 * （普通 A 股 2 位分，ETF/LOF/可转债/REITs 3 位厘），避免浮点误差（如 1.15×1.1=1.2649…）。
 * preClose 缺失/非正，或新股前 5 日无涨跌幅限制 → null（严守「没取到 ≠ 0」）。
 */
export function limitPrices(
  preClose: number | null | undefined,
  symbol: string,
  opts?: LimitRatioOptions,
): LimitPrices | null {
  if (preClose == null || !Number.isFinite(preClose) || preClose <= 0) return null
  const ratio = limitRatio(symbol, opts ?? {})
  if (ratio == null) return null
  const digits = pricePrecision(symbol)
  const factor = 10 ** digits
  const units = Math.round(preClose * factor)
  const bp = Math.round(ratio * 10000)
  const up = Math.floor((units * (10000 + bp) + 5000) / 10000) / factor
  const down = Math.floor((units * (10000 - bp) + 5000) / 10000) / factor
  return { up, down }
}

/**
 * 涨/跌停封板判定：收盘价精确等于按标的精度取整的理论限制价，
 * 且当日最高/最低=收盘（尾盘封死未开板）。prevClose 缺失或无涨跌幅限制 → null（不猜）。
 */
export function limitState(
  close: number | null,
  high: number | null,
  low: number | null,
  prevClose: number | null,
  symbol: string,
  opts?: LimitRatioOptions,
): LimitState | null {
  if (!Number.isFinite(close) || !Number.isFinite(high) || !Number.isFinite(low)) return null
  const bounds = limitPrices(prevClose, symbol, opts)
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
 * prevClose 缺失或无涨跌幅限制 → false（不猜）。
 */
export function isBrokenLimitUp(
  close: number | null,
  high: number | null,
  prevClose: number | null,
  symbol: string,
  opts?: LimitRatioOptions,
): boolean {
  if (!Number.isFinite(close) || !Number.isFinite(high)) return false
  const bounds = limitPrices(prevClose, symbol, opts)
  if (!bounds) return false
  const c = roundToPrecision(close!, symbol)
  const h = roundToPrecision(high!, symbol)
  return h >= bounds.up && c < bounds.up
}

/* ---------- 集合竞价阶段与不可撤单窗口（上海时间 CST = UTC+8） ---------- */

const OPEN_AUCTION_START = 9 * 3600 + 15 * 60 // 09:15:00
const OPEN_NO_CANCEL_WARN = 9 * 3600 + 19 * 60 + 50 // 09:19:50
const OPEN_NO_CANCEL_LOCK = 9 * 3600 + 20 * 60 // 09:20:00
const OPEN_AUCTION_END = 9 * 3600 + 25 * 60 // 09:25:00

const CLOSE_NO_CANCEL_WARN = 14 * 3600 + 56 * 60 + 50 // 14:56:50
const CLOSE_AUCTION_START = 14 * 3600 + 57 * 60 // 14:57:00
const CLOSE_AUCTION_END = 15 * 3600 // 15:00:00

function toCstSecOfDay(now?: Date | number | string): number {
  const ms = parseDateMs(now)
  const cst = new Date(ms + 8 * 3600 * 1000)
  return cst.getUTCHours() * 3600 + cst.getUTCMinutes() * 60 + cst.getUTCSeconds()
}

export type CallAuctionPhase = 'open' | 'close' | null

/** 返回当前所处集合竞价阶段：'open'（09:15–09:25）、'close'（14:57–15:00）或 null。 */
export function callAuctionPhaseOf(now?: Date | number | string): CallAuctionPhase {
  const sec = toCstSecOfDay(now)
  if (sec >= OPEN_AUCTION_START && sec < OPEN_AUCTION_END) return 'open'
  if (sec >= CLOSE_AUCTION_START && sec < CLOSE_AUCTION_END) return 'close'
  return null
}

/** 是否处于开盘（09:15–09:25）或收盘（14:57–15:00）集合竞价阶段（该阶段价格笼子不生效）。 */
export function isCallAuctionPhase(now?: Date | number | string): boolean {
  return callAuctionPhaseOf(now) !== null
}

/** 是否处于不可撤单窗口（含前 10 秒预警）：09:19:50–09:25:00 或 14:56:50–15:00:00。 */
export function isNoCancelWindow(now?: Date | number | string): boolean {
  const sec = toCstSecOfDay(now)
  return (
    (sec >= OPEN_NO_CANCEL_WARN && sec < OPEN_AUCTION_END) ||
    (sec >= CLOSE_NO_CANCEL_WARN && sec < CLOSE_AUCTION_END)
  )
}

export interface NoCancelWindowInfo {
  /** 是否处于不可撤单窗口（含前 10 秒预警） */
  active: boolean
  /** 'open' = 早盘集合竞价不可撤单；'close' = 尾盘集合竞价不可撤单；null = 非窗口 */
  phase: CallAuctionPhase
  /** 是否已正式进入不可撤单锁定期（09:20:00–09:25:00 或 14:57:00–15:00:00） */
  locked: boolean
  /** 距离当前窗口结束（09:25:00 或 15:00:00）剩余秒数；非窗口时为 0 */
  remainingSeconds: number
  /** 距离进入锁定期剩余秒数（仅 09:19:50–09:20:00 / 14:56:50–14:57:00 为正；其余为 0） */
  secondsToLock: number
  /** 面向交易员的简明警示文案 */
  warning: string
}

/** 不可撤单窗口倒计时辅助（09:19:50–09:25:00 / 14:56:50–15:00:00）。 */
export function noCancelWindowCountdown(now?: Date | number | string): NoCancelWindowInfo {
  const sec = toCstSecOfDay(now)
  if (sec >= OPEN_NO_CANCEL_WARN && sec < OPEN_AUCTION_END) {
    const locked = sec >= OPEN_NO_CANCEL_LOCK
    const remainingSeconds = OPEN_AUCTION_END - sec
    const secondsToLock = locked ? 0 : OPEN_NO_CANCEL_LOCK - sec
    return {
      active: true,
      phase: 'open',
      locked,
      remainingSeconds,
      secondsToLock,
      warning: locked
        ? `早盘不可撤单锁定期（剩 ${remainingSeconds}s 至 09:25）`
        : `即将进入 09:20 不可撤单锁定（${secondsToLock}s 后锁单）`,
    }
  }
  if (sec >= CLOSE_NO_CANCEL_WARN && sec < CLOSE_AUCTION_END) {
    const locked = sec >= CLOSE_AUCTION_START
    const remainingSeconds = CLOSE_AUCTION_END - sec
    const secondsToLock = locked ? 0 : CLOSE_AUCTION_START - sec
    return {
      active: true,
      phase: 'close',
      locked,
      remainingSeconds,
      secondsToLock,
      warning: locked
        ? `尾盘集合竞价不可撤单（剩 ${remainingSeconds}s 至 15:00）`
        : `即将进入 14:57 收盘不可撤单（${secondsToLock}s 后锁单）`,
    }
  }
  return {
    active: false,
    phase: null,
    locked: false,
    remainingSeconds: 0,
    secondsToLock: 0,
    warning: '',
  }
}

/* ---------- 连续竞价价格笼子（逐行镜像 backend/pkg/ashare/cage.go） ---------- */

export type PriceCageOutOfCageAction = 'REJECTED' | 'STAGED_INACTIVE'

export interface PriceCageInput {
  symbol: string
  side: 'buy' | 'sell'
  ask1?: number | null
  bid1?: number | null
  last?: number | null
  prevClose?: number | null
  now?: Date | number | string
}

export interface PriceCageResult {
  /** 是否处于价格笼子生效态（集合竞价或基准价缺失时为 false） */
  active: boolean
  /** 买入价格笼子上限（元）；卖单或未激活时为 null */
  upper: number | null
  /** 卖出价格笼子下限（元）；买单或未激活时为 null */
  lower: number | null
  /** 选用的基准价（元）；全缺时为 null */
  benchmark: number | null
  /** 超出价格笼子时交易所处置行为：创业板暂存未激活，主板/科创/北交废单 */
  outOfCageAction: PriceCageOutOfCageAction
  /** 规则说明文案 */
  reason: string
}

/** 连续竞价价格笼子基准价（镜像 ashare.CageBenchmark）：
 * 买入：ask1 -> bid1 -> last -> prevClose；卖出：bid1 -> ask1 -> last -> prevClose。 */
export function cageBenchmark(
  side: 'buy' | 'sell',
  quotes: { ask1?: number | null; bid1?: number | null; last?: number | null; prevClose?: number | null },
): number | null {
  const order =
    side === 'sell'
      ? [quotes.bid1, quotes.ask1, quotes.last, quotes.prevClose]
      : [quotes.ask1, quotes.bid1, quotes.last, quotes.prevClose]
  for (const p of order) {
    if (p != null && Number.isFinite(p) && p > 0) return p
  }
  return null
}

/** 判断价格是否落在合法最小价位上（默认 0.01 元，ETF/可转债等 0.001 元）。 */
export function onTick(price: number, symbol = ''): boolean {
  if (!Number.isFinite(price) || price <= 0) return false
  const factor = symbol ? 10 ** pricePrecision(symbol) : 100
  const scaled = price * factor
  return Math.abs(scaled - Math.round(scaled)) < 1e-6
}

/**
 * 计算连续竞价价格笼子边界（与 backend/pkg/ashare/cage.go 逐分完全一致）：
 * - 主板（60x/00x）：max(±2%, ±10 ticks / ¥0.10)，超笼 REJECTED；
 * - 创业板（300/301/302）：严格 ±2%（无 10 价位兜底），超笼 STAGED_INACTIVE；
 * - 科创板（688/689）：严格 ±2%（无 10 价位兜底），超笼 REJECTED；
 * - 北交所（920/8/4）：max(±5%, ±10 ticks)，超笼 REJECTED；
 * - 买入上限向下取整到分，卖出下限向上取整到分（且不低于 ¥0.01）；
 * - 开盘（09:15–09:25）与收盘（14:57–15:00）集合竞价返回 active: false。
 */
export function calcPriceCage(input: PriceCageInput): PriceCageResult {
  const { symbol, side, ask1, bid1, last, prevClose, now } = input
  const { code, market } = parseSymbolCodeAndMarket(symbol)
  const bse = isBse(code, market)
  const star = isStrictStar(code)
  const chinext = !bse && !star && isChiNext(code, market)

  const outOfCageAction: PriceCageOutOfCageAction = chinext ? 'STAGED_INACTIVE' : 'REJECTED'
  const benchmark = cageBenchmark(side, { ask1, bid1, last, prevClose })

  const auctionPhase = callAuctionPhaseOf(now)
  if (auctionPhase !== null) {
    return {
      active: false,
      upper: null,
      lower: null,
      benchmark,
      outOfCageAction,
      reason:
        auctionPhase === 'open'
          ? '开盘集合竞价（09:15–09:25）无价格笼子限制'
          : '收盘集合竞价（14:57–15:00）无价格笼子限制',
    }
  }

  if (benchmark == null) {
    return {
      active: false,
      upper: null,
      lower: null,
      benchmark: null,
      outOfCageAction,
      reason: '缺少有效基准价（卖一/买一/现价/昨收均不可用）',
    }
  }

  const bench = Math.round(benchmark * 100)
  if (bench <= 0) {
    return {
      active: false,
      upper: null,
      lower: null,
      benchmark: null,
      outOfCageAction,
      reason: '缺少有效基准价',
    }
  }

  let pct = 2
  let floorTicks = 10
  if (star || chinext) {
    floorTicks = 0
  } else if (bse) {
    pct = 5
  }

  if (side === 'buy') {
    const byPct = Math.floor((bench * (100 + pct)) / 100)
    const byTick = bench + floorTicks
    const upper = Math.max(byPct, byTick) / 100
    const reason = chinext
      ? '创业板买笼上限：严格基准价 +2%（超笼暂存未激活）'
      : star
        ? '科创板买笼上限：严格基准价 +2%（超笼废单）'
        : bse
          ? '北交所买笼上限：基准价 +5% 与 +10 价位取宽（超笼废单）'
          : '主板买笼上限：基准价 +2% 与 +10 价位取宽（超笼废单）'
    return { active: true, upper, lower: null, benchmark, outOfCageAction, reason }
  }

  const byPct = Math.floor((bench * (100 - pct) + 99) / 100)
  const byTick = bench - floorTicks
  const lower = Math.max(1, Math.min(byPct, byTick)) / 100
  const reason = chinext
    ? '创业板卖笼下限：严格基准价 -2%（超笼暂存未激活）'
    : star
      ? '科创板卖笼下限：严格基准价 -2%（超笼废单）'
      : bse
        ? '北交所卖笼下限：基准价 -5% 与 -10 价位取宽（超笼废单）'
        : '主板卖笼下限：基准价 -2% 与 -10 价位取宽（超笼废单）'
  return { active: true, upper: null, lower, benchmark, outOfCageAction, reason }
}
