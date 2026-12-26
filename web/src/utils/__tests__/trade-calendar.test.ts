import { describe, expect, it } from 'vitest'
import { inSession, sessionOf } from '../time'
import { isTradingDay, nextTradingDay } from '../trade-calendar'

describe('交易日历与时段', () => {
  it('周末、法定休市日、调休上班的周末都不是交易日', () => {
    expect(isTradingDay('2026-12-25')).toBe(true)
    expect(isTradingDay('2026-12-26')).toBe(false)
    expect(isTradingDay('2026-10-01')).toBe(false)
    expect(isTradingDay('2026-10-10')).toBe(false)
    expect(isTradingDay('2027-06-09')).toBe(false)
  })

  it('休市日上午不显示「上午盘」', () => {
    expect(sessionOf('2026-10-01T10:00:00+08:00')).toBe('closed')
    expect(inSession('2026-12-26T10:00:00+08:00')).toBe(false)
    expect(sessionOf('2026-12-25T10:00:00+08:00')).toBe('morning')
  })

  it('下一交易日跨过长假', () => {
    expect(nextTradingDay('2026-09-30T16:00:00+08:00')).toBe('2026-10-08')
    expect(nextTradingDay('2026-12-31T16:00:00+08:00')).toBe('2027-01-04')
  })
})
