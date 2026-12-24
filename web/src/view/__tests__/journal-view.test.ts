import { describe, expect, it } from 'vitest'
import type { JournalTrip } from '@/api/journal'
import { attributePnl, groupKeyLabel, journalKpis } from '@/view/journal-view'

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
})

describe('groupKeyLabel', () => {
  it('维度值翻成中文', () => {
    expect(groupKeyLabel('session', 'auction')).toBe('竞价')
    expect(groupKeyLabel('strategy', 'manual')).toBe('手动交易')
    expect(groupKeyLabel('board', 'star')).toBe('科创板')
  })
})
