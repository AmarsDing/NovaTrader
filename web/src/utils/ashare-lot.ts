/**
 * A 股板块手数、余股卖出与涨跌停价计算（与后端 backend/pkg/ashare/ashare.go 保持同口径）。
 * 价格单位：元；数量单位：股。
 */

export type AShareBoard = 'MAIN' | 'CHINEXT' | 'STAR' | 'BSE'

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

/** 板块买入递增步长：科创板/北交所 1 股（起买线以上逐股），主板/创业板 100 股。 */
export function buyLotStep(symbol: string): number {
  const b = boardOf(symbol)
  return b === 'STAR' || b === 'BSE' ? 1 : 100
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
  if (b === 'STAR') return side === 'buy' ? '科创板 ≥200 股（可逐股）' : '科创板 ≥200 股或一次全清'
  if (b === 'BSE') return side === 'buy' ? '北交所 ≥100 股（可逐股）' : '北交所 ≥100 股或一次全清'
  return side === 'buy' ? '100 股整数倍' : '100 股整倍（余股可一次全清）'
}

/** 涨跌停比例：主板 10%、创业板/科创板 20%、北交所 30%。 */
export function limitRatio(symbol: string): number {
  const b = boardOf(symbol)
  if (b === 'BSE') return 0.3
  if (b === 'STAR' || b === 'CHINEXT') return 0.2
  return 0.1
}

/** 整数分口径计算当日涨停价/跌停价（防浮点舍入差 1 分）。 */
export function calcLimitPrices(preClose: number | null | undefined, symbol: string): { up: number; down: number } | null {
  if (preClose == null || !Number.isFinite(preClose) || preClose <= 0) return null
  const cents = Math.round(preClose * 100)
  const bp = Math.round(limitRatio(symbol) * 10000)
  const up = Math.floor((cents * (10000 + bp) + 5000) / 10000) / 100
  const down = Math.floor((cents * (10000 - bp) + 5000) / 10000) / 100
  return { up, down }
}
