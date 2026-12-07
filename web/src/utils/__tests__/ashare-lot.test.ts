import { describe, expect, it } from 'vitest'
import { boardOf, calcLimitPrices, isValidOrderVolume, roundBuyShares } from '../ashare-lot'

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

  it('整数分涨跌停计算避免 1.15*1.1 浮点少一分', () => {
    expect(calcLimitPrices(1.15, '600519.SH')).toEqual({ up: 1.27, down: 1.04 })
    expect(calcLimitPrices(10, '300750.SZ')).toEqual({ up: 12, down: 8 })
    expect(calcLimitPrices(10, '830799.BJ')).toEqual({ up: 13, down: 7 })
  })
})
