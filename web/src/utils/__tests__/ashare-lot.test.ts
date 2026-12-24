import { describe, expect, it } from 'vitest'
import {
  boardOf,
  calcFeeBufferedMaxBuyShares,
  calcLimitPrices,
  formatBoardTier,
  isValidOrderVolume,
  limitRatio,
  maxOrderVolume,
  minCommissionFriction,
  roundBuyShares,
} from '../ashare-lot'

describe('ashare-lot A 股板块手数与余股规则', () => {
  it('识别主板 / 创业板 / 科创板 / 北交所', () => {
    expect(boardOf('600519.SH')).toBe('MAIN')
    expect(boardOf('300750.SZ')).toBe('CHINEXT')
    expect(boardOf('688981.SH')).toBe('STAR')
    expect(boardOf('830799.BJ')).toBe('BSE')
    expect(boardOf('920001.BJ')).toBe('BSE')
  })

  it('买入校验：科创板 >=200 逐股、北交所 >=100 逐股、主板 100 整倍', () => {
    expect(isValidOrderVolume('600519.SH', 'buy', 100)).toBe(true)
    expect(isValidOrderVolume('600519.SH', 'buy', 150)).toBe(false)
    expect(isValidOrderVolume('688981.SH', 'buy', 100)).toBe(false)
    expect(isValidOrderVolume('688981.SH', 'buy', 201)).toBe(true)
    expect(isValidOrderVolume('830799.BJ', 'buy', 105)).toBe(true)
    expect(roundBuyShares('688981.SH', 235.8)).toBe(235)
    expect(roundBuyShares('688981.SH', 180)).toBe(0)
  })

  it('卖出校验：余股（50 股 / 150 股）允许一次全清，不再被 100 整倍拦死', () => {
    expect(isValidOrderVolume('600519.SH', 'sell', 50, 50)).toBe(true)
    expect(isValidOrderVolume('600519.SH', 'sell', 150, 150)).toBe(true)
    expect(isValidOrderVolume('600519.SH', 'sell', 50, 150)).toBe(true)
    expect(isValidOrderVolume('600519.SH', 'sell', 60, 150)).toBe(false)
    expect(isValidOrderVolume('688981.SH', 'sell', 120, 120)).toBe(true)
    expect(isValidOrderVolume('688981.SH', 'sell', 120, 300)).toBe(false)
  })

  it('整数分涨跌停计算避免 1.15*1.1 浮点少一分，并同步 ST 规则与 IPO 前 5 日', () => {
    expect(calcLimitPrices(1.15, '600519.SH')).toEqual({ up: 1.27, down: 1.04 })
    expect(calcLimitPrices(10, '300750.SZ')).toEqual({ up: 12, down: 8 })
    expect(calcLimitPrices(10, '830799.BJ')).toEqual({ up: 13, down: 7 })
    expect(calcLimitPrices(10, '600519.SH', { st: true, date: '2026-07-03' })).toEqual({ up: 10.5, down: 9.5 })
    expect(calcLimitPrices(10, '600519.SH', { st: true, date: '2026-07-06' })).toEqual({ up: 11, down: 9 })
    expect(calcLimitPrices(10, '600519.SH', { listedDays: 5 })).toBeNull()
    expect(limitRatio('600519.SH', { listedDays: 2 })).toBeNull()
  })

  it('maxOrderVolume 对齐 Go cage.go：主板/北交 100万、创业 30万、科创 10万', () => {
    expect(maxOrderVolume('600519.SH')).toBe(1_000_000)
    expect(maxOrderVolume('000001.SZ')).toBe(1_000_000)
    expect(maxOrderVolume('830799.BJ')).toBe(1_000_000)
    expect(maxOrderVolume('300750.SZ')).toBe(300_000)
    expect(maxOrderVolume('688981.SH')).toBe(100_000)
  })

  it('calcFeeBufferedMaxBuyShares 扣除最低 ¥5 佣金与过户费，并遵守起买/步长/单笔上限', () => {
    // 1004 元买 10 元股：100 股需 1000 + 5 + 0.01 = 1005.01 > 1004 → 0 股
    expect(calcFeeBufferedMaxBuyShares(1004, 10, '600519.SH')).toBe(0)
    // 1006 元买 10 元股：100 股需 1005.01 <= 1006 → 100 股
    expect(calcFeeBufferedMaxBuyShares(1006, 10, '600519.SH')).toBe(100)
    // 科创板 >=200 逐股：2050 元买 10 元股，204 股需 2040 + 5 + 0.02 = 2045.02 <= 2050
    expect(calcFeeBufferedMaxBuyShares(2050, 10, '688981.SH')).toBe(204)
    // 受 maxOrderVolume 上限约束（科创板封顶 10 万股）
    expect(calcFeeBufferedMaxBuyShares(50_000_000, 10, '688981.SH')).toBe(100_000)
  })

  it('minCommissionFriction 标记 ¥5 最低佣金摩擦门槛', () => {
    const small = minCommissionFriction(2000)
    expect(small.hitsMinFloor).toBe(true)
    expect(small.commission).toBe(5)
    expect(small.effectiveRate).toBeCloseTo(0.0025)
    expect(small.extraCost).toBe(4.5)
    expect(small.warning).toContain('¥5')

    const large = minCommissionFriction(50_000)
    expect(large.hitsMinFloor).toBe(false)
    expect(large.commission).toBe(12.5)
    expect(large.extraCost).toBe(0)
    expect(large.warning).toBe('')
  })

  it('formatBoardTier 返回结构化板块标签与涨跌幅百分比', () => {
    expect(formatBoardTier('600519.SH')).toMatchObject({ board: 'MAIN', shortLabel: '主板', label: '主板 10%', limitPct: 10 })
    expect(formatBoardTier('300750.SZ')).toMatchObject({ board: 'CHINEXT', shortLabel: '创业', label: '创业 20%', limitPct: 20 })
    expect(formatBoardTier('688981.SH')).toMatchObject({ board: 'STAR', shortLabel: '科创', label: '科创 20%', limitPct: 20 })
    expect(formatBoardTier('830799.BJ')).toMatchObject({ board: 'BSE', shortLabel: '北交', label: '北交 30%', limitPct: 30 })
    expect(formatBoardTier('600519.SH', true, { date: '2026-07-06' })).toMatchObject({
      shortLabel: 'ST',
      label: 'ST 10%',
      limitPct: 10,
      isSt: true,
    })
    expect(formatBoardTier('600519.SH', true, { date: '2026-07-03' })).toMatchObject({
      shortLabel: 'ST',
      label: 'ST 5%',
      limitPct: 5,
    })
    expect(formatBoardTier('688981.SH', false, { listedDays: 2 })).toMatchObject({
      label: '科创 无限制',
      limitPct: null,
      noLimit: true,
    })
  })
})
