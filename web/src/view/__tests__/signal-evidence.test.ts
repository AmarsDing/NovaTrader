import { describe, expect, it } from 'vitest'
import type { KbCaseHit } from '@/api/types/kb'
import { caseSummary, planOf, scoreBand, sizeByRisk, trustOf } from '@/view/signal-evidence'

describe('trustOf', () => {
  it('样本少于 30 标样本不足，数字照样给', () => {
    const t = trustOf({ sample: 12, winRate: 0.5, plRatio: 1.8, maxDrawdown: 0.06, avgReturn: 0.012, attributions: [] })
    expect(t).toMatchObject({ sample: 12, thin: true, winRate: 0.5, plRatio: 1.8 })
  })

  it('没有后验样本时全部为缺失，不显示 0%', () => {
    const t = trustOf({ sample: 0, winRate: 0, plRatio: 0, maxDrawdown: 0, avgReturn: 0, attributions: [] })
    expect(t).toMatchObject({ winRate: null, plRatio: null, avgReturn: null })
  })
})

describe('scoreBand', () => {
  const pts = [70, 80, 84, 86, 95].map((score, i) => ({ signalId: String(i), symbol: 'A', score, actualReturn: i % 2 ? 0.02 : -0.01, tradeDate: '', strategy: '' }))

  it('只取 ±5 分内的后验', () => {
    const b = scoreBand(pts, 82)!
    expect(b.sample).toBe(3)
    expect(b.low).toBe(77)
    expect(b.avgReturn).toBeCloseTo((0.02 - 0.01 + 0.02) / 3)
    expect(b.winRate).toBeCloseTo(2 / 3)
  })

  it('没有评分时返回空', () => {
    expect(scoreBand(pts, null)).toBeNull()
  })
})

describe('planOf', () => {
  it('入场取区间中值，算止损目标幅度与盈亏比', () => {
    const p = planOf({ entry: 10, entryLow: 9.9, entryHigh: 10.1, stop: 9.5, take: 11 })
    expect(p.entry).toBeCloseTo(10)
    expect(p.stopPct).toBeCloseTo(-0.05)
    expect(p.takePct).toBeCloseTo(0.1)
    expect(p.riskPerShare).toBeCloseTo(0.5)
    expect(p.rr).toBeCloseTo(2)
  })

  it('缺价格时对应项为缺失', () => {
    const p = planOf({ entry: null, entryLow: null, entryHigh: null, stop: 9, take: null })
    expect(p.stopPct).toBeNull()
    expect(p.rr).toBeNull()
  })
})

describe('sizeByRisk', () => {
  it('主板按 100 股向下取整', () => {
    const r = sizeByRisk('600000.SH', 2000, 10, 9.5, 1_000_000)!
    expect(r.shares).toBe(4000)
    expect(r.risk).toBeCloseTo(2000)
    expect(r.cappedByCash).toBe(false)
  })

  it('科创板不足 200 股记为不够一手', () => {
    const r = sizeByRisk('688001.SH', 50, 100, 99, null)!
    expect(r.shares).toBe(0)
    expect(r.belowLot).toBe(true)
  })

  it('超过可用资金时按资金封顶', () => {
    const r = sizeByRisk('000001.SZ', 100_000, 10, 9.9, 50_000)!
    expect(r.cappedByCash).toBe(true)
    expect(r.shares).toBe(5000)
  })

  it('止损不在入场下方或金额非正时返回空', () => {
    expect(sizeByRisk('600000.SH', 1000, 10, 10.5, null)).toBeNull()
    expect(sizeByRisk('600000.SH', 0, 10, 9, null)).toBeNull()
  })
})

describe('caseSummary', () => {
  const hit = (id: string, outcome: string, pnlPct: number | null): KbCaseHit => ({
    chunkId: id,
    score: 0.9,
    kbCase: {
      id,
      book: 'SIM',
      signalId: id,
      stockCode: '600000.SH',
      stockName: '',
      strategy: 'first_board',
      pattern: '',
      emotionPhase: 'warm',
      signalType: 'buy',
      finalStatus: 'closed',
      signalTime: '2026-11-20T10:00:00+08:00',
      closedAt: '',
      entryPrice: 10,
      exitPrice: 11,
      pnlPct,
      holdingDays: 2,
      outcome,
    } as KbCaseHit['kbCase'],
  })

  it('百分点换成小数并统计胜负', () => {
    const s = caseSummary([hit('1', 'win', 5), hit('2', 'loss', -3), hit('3', 'unfilled', null)])
    expect(s.wins).toBe(1)
    expect(s.losses).toBe(1)
    expect(s.decided).toBe(2)
    expect(s.rows[0]!.ret).toBeCloseTo(0.05)
    expect(s.avgReturn).toBeCloseTo(0.01)
  })
})
