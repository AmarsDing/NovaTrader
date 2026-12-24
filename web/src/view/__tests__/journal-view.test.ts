import { describe, expect, it } from 'vitest'
import type { JournalTrip } from '@/api/journal'
import { attributePnl, filterJournalTrips, groupKeyLabel, journalKpis } from '@/view/journal-view'

function trip(o: Partial<JournalTrip>): JournalTrip {
  return {
    symbol: 'A', strategy: '', signalId: '', status: 'closed', openAt: '', closeAt: '', qty: 100, avgEntry: 10, avgExit: 11,
    fees: 2, pnl: 98, pnlPct: 0.098, holdDays: 1, mfe: null, mae: null, approx: false, r: null, exitEff: null,
    slippage: null, delaySec: null, session: 'morning', holdBand: '1d', board: 'main', tags: [], key: '', labels: [], ...o,
  }
}

describe('journalKpis', () => {
  it('胜率、期望值、拿不住与过山车计数', () => {
    const k = journalKpis([
      trip({ pnl: 100, pnlPct: 0.02, mfe: 0.08, r: 1, exitEff: 0.25 }),
      trip({ pnl: -50, pnlPct: -0.01, mfe: 0.05, r: -0.5 }),
      trip({ status: 'open', pnl: null, pnlPct: null }),
    ])
    expect(k).toMatchObject({ closed: 2, open: 1, winRate: 0.5, totalPnl: 50, gaveBack: 1, roundTrip: 1, rCount: 2 })
    expect(k.expectancy).toBeCloseTo(0.5 * 0.02 + 0.5 * -0.01)
    expect(k.avgR).toBeCloseTo(0.25)
  })

  it('没有已平仓交易时比率为缺失', () => {
    expect(journalKpis([]).winRate).toBeNull()
  })
})

describe('attributePnl', () => {
  it('按信号价拆出选股、滑点与费用，三者之和等于净盈亏', () => {
    // 信号价 10，实际买 10.1（滑点 1%），卖 11，100 股，费 2
    const t = trip({ avgEntry: 10.1, avgExit: 11, slippage: 0.01, fees: 2, pnl: (11 - 10.1) * 100 - 2 })
    const a = attributePnl([t, trip({ pnl: 50 })])
    expect(a.trades).toBe(2)
    expect(a.signal).toBeCloseTo(100)
    expect(a.slippage).toBeCloseTo(-10)
    expect(a.fees).toBe(-2)
    expect(a.manual).toBe(50)
    expect(a.signal + a.slippage + a.fees + a.manual).toBeCloseTo(a.net)
  })

  it('slippage <= -1 异常值按手动交易处理，不除零也不翻转符号', () => {
    const bad = trip({ avgEntry: 10, avgExit: 11, slippage: -1, fees: 2, pnl: 98 })
    const bad2 = trip({ avgEntry: 10, avgExit: 11, slippage: -1.5, fees: 2, pnl: 50 })
    const a = attributePnl([bad, bad2])
    expect(a.trades).toBe(2)
    expect(a.signal).toBe(0)
    expect(a.slippage).toBe(0)
    expect(a.manual).toBe(148)
    expect(a.net).toBe(148)
  })
})

describe('filterJournalTrips', () => {
  it('支持代码、已平仓、策略、盈亏方向与标签组合过滤', () => {
    const list = [
      trip({ symbol: '600519.SH', strategy: 'firstboard', pnl: 100, status: 'closed', labels: ['按计划'] }),
      trip({ symbol: '000001.SZ', strategy: 'firstboard', pnl: -40, status: 'closed', labels: ['追高'] }),
      trip({ symbol: '600519.SH', strategy: '', pnl: null, status: 'open', labels: [] }),
    ]
    expect(filterJournalTrips(list, { onlyClosed: true, symbolQuery: '600519' })).toHaveLength(1)
    expect(filterJournalTrips(list, { pnlSign: 'loss' })).toHaveLength(1)
    expect(filterJournalTrips(list, { label: '追高' })).toHaveLength(1)
    expect(filterJournalTrips(list, { strategy: 'manual' })).toHaveLength(1)
  })
})

describe('groupKeyLabel', () => {
  it('维度值翻成中文', () => {
    expect(groupKeyLabel('session', 'auction')).toBe('竞价')
    expect(groupKeyLabel('strategy', 'manual')).toBe('手动交易')
    expect(groupKeyLabel('board', 'star')).toBe('科创板')
  })
})
