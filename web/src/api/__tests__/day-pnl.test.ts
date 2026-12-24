import { describe, expect, it } from 'vitest'
import { normalizeDayPnl } from '@/api/trade'

describe('normalizeDayPnl', () => {
  it('读出拆分与今昨仓；没给的已实现为缺失', () => {
    const d = normalizeDayPnl({
      trade_date: '2026-12-07',
      day_start_known: true,
      total: 1200,
      floating: 1300,
      fees: 100,
      buy_fills: 2,
      sell_fills: 1,
      positions: [{ symbol: '600000.SH', quantity: 900, today_qty: 500, yesterday_qty: 400, sold_today: 600, realized: 1400, fees: 13 }],
    })
    expect(d).toMatchObject({ tradeDate: '2026-12-07', dayStartKnown: true, total: 1200, realized: null, floating: 1300, fees: 100 })
    expect(d.positions[0]).toMatchObject({ todayQty: 500, yesterdayQty: 400, realized: 1400 })
  })

  it('日初权益未锁定时合计与浮动都是缺失，不算成 0', () => {
    const d = normalizeDayPnl({ day_start_known: false, total: 0, floating: 0, realized: 0, fees: 0 })
    expect(d.total).toBeNull()
    expect(d.floating).toBeNull()
    expect(d.realized).toBe(0)
  })

  it('空响应不报错', () => {
    expect(normalizeDayPnl(null)).toMatchObject({ dayStartKnown: false, positions: [] })
  })
})
