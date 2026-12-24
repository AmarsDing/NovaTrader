import { describe, expect, it } from 'vitest'
import { price, pricePrecision } from '../format'

describe('pricePrecision 与 price 精度格式化', () => {
  it('A 股 ETF / LOF / 可转债 / REITs 返回 3 位小数', () => {
    const threeDecimalSymbols = [
      '510300',
      '510300.SH',
      'SH510300',
      'sh560010',
      '588000.SH',
      '159915',
      '159915.SZ',
      'sz161725',
      '113050.SH',
      '123107.SZ',
      '508001.SH',
      '180101.SZ',
      '501050.SH',
    ]
    for (const sym of threeDecimalSymbols) {
      expect(pricePrecision(sym), `symbol=${sym}`).toBe(3)
    }
  })

  it('普通 A 股股票与缺省/空代码返回 2 位小数', () => {
    const twoDecimalSymbols = [
      undefined,
      null,
      '',
      '   ',
      '600519',
      '600519.SH',
      '000001.SZ',
      '300750.SZ',
      '688981.SH',
      '920001.BJ',
      '430047.BJ',
      'HSI',
    ]
    for (const sym of twoDecimalSymbols) {
      expect(pricePrecision(sym), `symbol=${String(sym)}`).toBe(2)
    }
  })

  it('price() 保持 100% 向后兼容，并在传入 symbol 时应用 3 位精度，缺失显 —', () => {
    expect(price(12.345)).toBe('12.35')
    expect(price(12.345, '600519.SH')).toBe('12.35')
    expect(price(3.842, '510300.SH')).toBe('3.842')
    expect(price(1.2, '159915.SZ')).toBe('1.200')
    expect(price(125.678, '113050.SH')).toBe('125.678')
    expect(price(null, '510300.SH')).toBe('—')
    expect(price(undefined)).toBe('—')
    expect(price(Number.NaN, '510300.SH')).toBe('—')
  })
})
