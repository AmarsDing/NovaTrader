/**
 * A 股板块手数、单笔限额、费用缓冲最大可买、¥5 最低佣金摩擦与涨跌停价计算
 * （与后端 backend/pkg/ashare/ashare.go 及 cage.go 保持同口径）。
 * 价格单位：元；数量单位：股。
 */
import { limitPrices, limitRatio as limitRatioCore, type LimitRatioOptions } from './limit'

export type { LimitRatioOptions } from './limit'

export type AShareBoard = 'MAIN' | 'CHINEXT' | 'STAR' | 'BSE'

/** 默认费用参数（对齐 backend/pkg/ashare/ashare.go DefaultFee）。 */
export const DEFAULT_COMMISSION_RATE = 0.00025
export const DEFAULT_MIN_COMMISSION = 5
export const DEFAULT_STAMP_TAX_RATE = 0.0005
export const DEFAULT_TRANSFER_RATE = 0.00001

/** 从 600519.SH / 688001.SH / 300750.SZ / 830799.BJ 推断所属板块。 */
export function boardOf(raw: string): AShareBoard {
  const s = raw.trim().toUpperCase()
  const [code = '', mkt = ''] = s.includes('.') ? s.split('.', 2) : [s, '']
  if (mkt === 'BJ' || /^[48]/.test(code) || code.startsWith('92')) return 'BSE'
  if (code.startsWith('688') || code.startsWith('689')) return 'STAR'
  if (code.startsWith('30')) return 'CHINEXT'
  return 'MAIN'
}

/** 板块起买股数：科创板 200 股，其余（主板/创业板/北交所）100 股。 */
export function minBuyLot(symbol: string): number {
  return boardOf(symbol) === 'STAR' ? 200 : 100
}

/** 板块买入递增步长：科创板（≥200）/北交所（≥100）1 股（起买线以上逐股），主板/创业板 100 股。 */
export function buyLotStep(symbol: string): number {
  const b = boardOf(symbol)
  return b === 'STAR' || b === 'BSE' ? 1 : 100
}

/** 单笔限价申报股数上限（镜像 backend/pkg/ashare/cage.go MaxOrderVolume）：
 * 主板 / 北交所 1,000,000 股，创业板 300,000 股，科创板 100,000 股。 */
export function maxOrderVolume(symbol: string): number {
  const b = boardOf(symbol)
  if (b === 'STAR') return 100_000
  if (b === 'CHINEXT') return 300_000
  return 1_000_000
}

/** 将期望买入股数向下规整为合法手数；不足起买返回 0。 */
export function roundBuyShares(symbol: string, rawShares: number): number {
  if (!Number.isFinite(rawShares) || rawShares <= 0) return 0
  const floor = Math.floor(rawShares)
  const min = minBuyLot(symbol)
  if (floor < min) return 0
  const step = buyLotStep(symbol)
  return step === 1 ? floor : Math.floor(floor / step) * step
}

/**
 * 校验买卖股数是否合法（对齐后端 ashare.RoundBuy / ashare.CanSell）：
 * - 买入：科创板 ≥200 逐股，北交所 ≥100 逐股，主板/创业板 100 股整数倍；
 * - 卖出：
 *   * 主板/创业板：100 股整数倍，或连同不足 100 股的余股一次卖完（want % 100 === available % 100）；
 *   * 科创板/北交所：≥起买股数（200/100）逐股，或持仓不足起买时一次全清（want === available）。
 */
export function isValidOrderVolume(
  symbol: string,
  side: 'buy' | 'sell',
  volume: number,
  available?: number | null,
): boolean {
  if (!Number.isInteger(volume) || volume <= 0) return false
  const b = boardOf(symbol)
  const min = minBuyLot(symbol)
  if (side === 'buy') {
    if (volume < min) return false
    return b === 'STAR' || b === 'BSE' ? true : volume % 100 === 0
  }
  // 卖出侧：若已知可卖数，不能超卖；一次全清（含余股）永远合法
  if (available != null && available >= 0) {
    if (volume > available) return false
    if (volume === available) return true
  }
  if (b === 'STAR' || b === 'BSE') {
    return volume >= min
  }
  if (volume % 100 === 0) return true
  if (available != null && available > 0 && volume % 100 === available % 100) return true
  return false
}

/** 面向用户的中文数量提示。 */
export function volumeHint(symbol: string, side: 'buy' | 'sell'): string {
  const b = boardOf(symbol)
  if (b === 'STAR') return side === 'buy' ? '科创板 ≥200 股（可逐股，上限 10 万股）' : '科创板 ≥200 股或一次全清'
  if (b === 'BSE') return side === 'buy' ? '北交所 ≥100 股（可逐股，上限 100 万股）' : '北交所 ≥100 股或一次全清'
  if (b === 'CHINEXT') return side === 'buy' ? '100 股整数倍（上限 30 万股）' : '100 股整倍（余股可一次全清）'
  return side === 'buy' ? '100 股整数倍（上限 100 万股）' : '100 股整倍（余股可一次全清）'
}

function roundTick(v: number): number {
  return Math.round(v * 100) / 100
}

function estimateBuyCost(amount: number, feeRate: number): number {
  const commission = Math.max(DEFAULT_MIN_COMMISSION, amount * feeRate)
  const transfer = amount * DEFAULT_TRANSFER_RATE
  return roundTick(commission + transfer)
}

/**
 * 计算扣减交易费用缓冲（佣金最低 ¥5 + 过户费万 0.1）后的最大合法可买股数，
 * 自动受限于板块起买手数、步长与单笔申报上限（maxOrderVolume）。
 */
export function calcFeeBufferedMaxBuyShares(
  cash: number,
  price: number,
  symbol: string,
  feeRate = DEFAULT_COMMISSION_RATE,
): number {
  if (!Number.isFinite(cash) || !Number.isFinite(price) || cash <= 0 || price <= 0) return 0
  const effRate = Number.isFinite(feeRate) && feeRate >= 0 ? feeRate : DEFAULT_COMMISSION_RATE
  const cap = maxOrderVolume(symbol)
  const min = minBuyLot(symbol)
  const step = buyLotStep(symbol)

  const byRate = Math.floor(cash / (price * (1 + effRate + DEFAULT_TRANSFER_RATE)))
  const byMinComm = Math.floor((cash - DEFAULT_MIN_COMMISSION) / (price * (1 + DEFAULT_TRANSFER_RATE)))
  let candidate = roundBuyShares(symbol, Math.min(cap, Math.max(0, Math.min(byRate, byMinComm))))

  while (candidate >= min) {
    const amount = candidate * price
    if (amount + estimateBuyCost(amount, effRate) <= cash + 1e-9) return candidate
    candidate -= step
  }
  return 0
}

export interface MinCommissionFriction {
  /** 是否触发 ¥5 最低佣金门槛 */
  hitsMinFloor: boolean
  /** 实际佣金（元，不含印花税与过户费） */
  commission: number
  /** 按名义佣金率计算的理论佣金（元） */
  nominalCommission: number
  /** 实际佣金摩擦率（commission / notional）；notional <= 0 为 null */
  effectiveRate: number | null
  /** 因最低 ¥5 门槛多付出的额外成本（元） */
  extraCost: number
  /** 免触 ¥5 门槛的临界成交额（5 / feeRate，默认 ¥20,000） */
  thresholdNotional: number
  /** 触发时的中文摩擦提示，未触发为空串 */
  warning: string
}

/**
 * 评估单笔成交额是否触发 A 股 ¥5 最低佣金门槛，量化小单额外摩擦成本。
 */
export function minCommissionFriction(
  notional: number,
  feeRate = DEFAULT_COMMISSION_RATE,
): MinCommissionFriction {
  const rate = Number.isFinite(feeRate) && feeRate > 0 ? feeRate : DEFAULT_COMMISSION_RATE
  const thresholdNotional = DEFAULT_MIN_COMMISSION / rate
  if (!Number.isFinite(notional) || notional <= 0) {
    return {
      hitsMinFloor: false,
      commission: 0,
      nominalCommission: 0,
      effectiveRate: null,
      extraCost: 0,
      thresholdNotional,
      warning: '',
    }
  }
  const nominalCommission = notional * rate
  const hitsMinFloor = nominalCommission < DEFAULT_MIN_COMMISSION - 1e-9
  const commission = hitsMinFloor ? DEFAULT_MIN_COMMISSION : roundTick(nominalCommission)
  const effectiveRate = commission / notional
  const extraCost = hitsMinFloor ? roundTick(DEFAULT_MIN_COMMISSION - nominalCommission) : 0
  const warning = hitsMinFloor
    ? `成交额不足 ¥${Math.round(thresholdNotional).toLocaleString('zh-CN')}，触发 ¥5 最低佣金（实际佣金率 ${(effectiveRate * 100).toFixed(2)}%）`
    : ''
  return {
    hitsMinFloor,
    commission,
    nominalCommission: roundTick(nominalCommission),
    effectiveRate,
    extraCost,
    thresholdNotional,
    warning,
  }
}

export interface BoardTierInfo {
  board: AShareBoard
  /** 简短板块标识：'主板' | '创业' | '科创' | '北交' | 'ST' | '创业ST' | '科创ST' | '北交ST' */
  shortLabel: string
  /** 结构化展示文案：如 '主板 10%'、'创业 20%'、'科创 20%'、'北交 30%'、'ST 10%'、'主板 无限制' */
  label: string
  /** 涨跌幅比例；新股前 5 日无限制时为 null */
  limitRatio: number | null
  /** 涨跌幅百分比整数（10 / 20 / 30 / 5）；无限制时为 null */
  limitPct: number | null
  isSt: boolean
  noLimit: boolean
}

/** 返回结构化的板块档位与涨跌幅文案（与 ashare.go 同口径）。 */
export function formatBoardTier(
  symbol: string,
  isSt = false,
  opts?: { date?: Date | string | number; listedDays?: number | null },
): BoardTierInfo {
  const board = boardOf(symbol)
  const ratio = limitRatioCore(symbol, { st: isSt, date: opts?.date, listedDays: opts?.listedDays })
  const noLimit = ratio === null
  const limitPct = ratio === null ? null : Math.round(ratio * 100)
  const baseShort =
    board === 'BSE' ? '北交' : board === 'STAR' ? '科创' : board === 'CHINEXT' ? '创业' : '主板'
  const shortLabel = isSt ? (board === 'MAIN' ? 'ST' : `${baseShort}ST`) : baseShort
  const label = noLimit ? `${shortLabel} 无限制` : `${shortLabel} ${limitPct}%`
  return {
    board,
    shortLabel,
    label,
    limitRatio: ratio,
    limitPct,
    isSt,
    noLimit,
  }
}

/** 涨跌停比例（同步 backend/pkg/ashare/ashare.go）：
 * 主板 10%（主板 ST 自 2026-07-06 起 10%，之前 5%）、创业板/科创板 20%（含 ST）、北交所 30%（含 ST）、新股前 5 日无限制（null）。 */
export function limitRatio(symbol: string): number
export function limitRatio(
  symbol: string,
  opts: { st?: boolean; date?: Date | string | number; listedDays?: undefined },
): number
export function limitRatio(symbol: string, opts: LimitRatioOptions): number | null
export function limitRatio(symbol: string, opts?: LimitRatioOptions): number | null {
  return limitRatioCore(symbol, opts ?? {})
}

/** 整数分/厘口径计算当日涨停价/跌停价（防浮点舍入差 1 分；新股前 5 日无涨跌幅返回 null）。 */
export function calcLimitPrices(
  preClose: number | null | undefined,
  symbol: string,
  opts?: LimitRatioOptions,
): { up: number; down: number } | null {
  return limitPrices(preClose, symbol, opts)
}
