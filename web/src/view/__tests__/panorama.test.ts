import { describe, expect, it } from 'vitest'
import type { ChipDistribution, ReportEstimateRow } from '@/api/market'
import type { SignalItem } from '@/api/types/strategy'
import {
  boardLimitLabel,
  chipScale,
  extractMinefieldPills,
  rangeStart,
  sameSymbol,
  sealOf,
  signedPp,
  signedRatioPct,
  staggerRulerMarks,
  summarizeEstimates,
  summarizeSignalHistory,
} from '@/view/panorama'

function row(o: Partial<ReportEstimateRow>): ReportEstimateRow {
  return { publishDate: '2026-12-01', org: 'A', estYear: 2026, eps: null, pe: null, aimLow: null, aimHigh: null, rating: '', lastRating: '', researcher: '', ...o }
}

describe('summarizeEstimates', () => {
  it('按年度取各机构最新一份，算中位数与分歧度', () => {
    const s = summarizeEstimates([
      row({ org: 'A', estYear: 2026, eps: 2.0, rating: '买入', lastRating: '增持', aimLow: 30, aimHigh: 36 }),
      row({ org: 'B', estYear: 2026, eps: 1.6, rating: '增持' }),
      row({ org: 'A', estYear: 2026, eps: 1.0, publishDate: '2026-10-01' }),
      row({ org: 'C', estYear: 2026, eps: 1.8, rating: '买入' }),
      row({ org: 'A', estYear: 2027, eps: 2.5 }),
    ])
    expect(s.orgCount).toBe(3)
    const y = s.years.find((x) => x.year === 2026)!
    expect(y.orgs).toBe(3)
    expect(y.epsMedian).toBeCloseTo(1.8)
    expect(y.dispersion).toBeCloseTo((2.0 - 1.6) / 1.8)
    expect(s.years.find((x) => x.year === 2027)!.dispersion).toBeNull()
    expect(s.aimLow).toBe(30)
    expect(s.aimHigh).toBe(36)
    expect(s.ratings[0]).toEqual({ rating: '买入', count: 2 })
    expect(s.changes).toEqual([{ org: 'A', date: '2026-12-01', from: '增持', to: '买入' }])
  })

  it('没有披露时全部为空', () => {
    const s = summarizeEstimates([])
    expect(s.years).toEqual([])
    expect(s.aimLow).toBeNull()
    expect(s.latestDate).toBe('')
  })
})

describe('chipScale', () => {
  const chip = (o: Partial<ChipDistribution>): ChipDistribution => ({
    symbol: 'A',
    status: 'ok',
    reason: '',
    profit: 0.6,
    avgCost: 10,
    cost90Lo: 8,
    cost90Hi: 12,
    cost70Lo: 9,
    cost70Hi: 11,
    concentration90: 0.2,
    concentration70: 0.1,
    peakPrice: 10.2,
    price: 11.5,
    daysUsed: 120,
    cumTurnoverPct: 300,
    windowStart: '',
    windowEnd: '',
    ...o,
  })

  it('所有价位落在 0–100 之间且有序', () => {
    const s = chipScale(chip({}))!
    expect(s.pos(8)!).toBeGreaterThan(0)
    expect(s.pos(12)!).toBeLessThan(100)
    expect(s.pos(9)!).toBeLessThan(s.pos(11)!)
  })

  it('状态不是 ok 时不画', () => {
    expect(chipScale(chip({ status: 'missing' }))).toBeNull()
  })
})

describe('sealOf', () => {
  it('找到当日涨停记录并区分炸板', () => {
    const s = sealOf(
      [
        { symbol: 'A', tradeDate: '2026-12-04', direction: 'UP', status: 'BROKEN', limitPrice: 11, firstSealAt: '09:40', lastSealAt: '10:00', openCount: 3, sealAmount: null, consecutive: 2, asOf: '' },
      ],
      'A',
    )
    expect(s).toMatchObject({ status: 'broken', openCount: 3, consecutive: 2 })
    expect(sealOf([], 'A')).toBeNull()
  })
})

describe('summarizeSignalHistory', () => {
  const sig = (o: Partial<SignalItem>): SignalItem => ({ id: '1', symbol: 'A', side: 'buy', hasPnl: false, pnlPct: null, ...o }) as SignalItem

  it('只统计已平仓且带收益的信号，样本不足 5 笔时不报胜率', () => {
    const s = summarizeSignalHistory([
      sig({ hasPnl: true, pnlPct: 3 }),
      sig({ hasPnl: true, pnlPct: -1 }),
      sig({ hasPnl: false, pnlPct: null, side: 'sell' }),
    ])
    expect(s).toMatchObject({ total: 3, buys: 2, closed: 2, wins: 1, winRate: null })
    expect(s.avgPnl).toBeCloseTo(1)
  })

  it('平仓够 5 笔才给胜率；没有平仓时均值为缺失', () => {
    const five = [3, -1, 2, 4, -2].map((pnlPct) => sig({ hasPnl: true, pnlPct }))
    expect(summarizeSignalHistory(five).winRate).toBeCloseTo(0.6)
    expect(summarizeSignalHistory([sig({})]).avgPnl).toBeNull()
  })
})

describe('rangeStart', () => {
  it('按日历日往前推，跨月跨年', () => {
    expect(rangeStart('2026-12-07', 60)).toBe('2026-10-08')
    expect(rangeStart('2026-01-10', 20)).toBe('2025-12-21')
    expect(rangeStart('bad', 5)).toBe('')
  })
})

describe('W2-TG 2 秒排雷与格式化纯函数', () => {
  it('boardLimitLabel 覆盖主板/创业/科创/北交/ST/新股', () => {
    expect(boardLimitLabel('600519.SH')).toBe('主板 10%')
    expect(boardLimitLabel('300750.SZ')).toBe('创业 20%')
    expect(boardLimitLabel('688981.SH')).toBe('科创 20%')
    expect(boardLimitLabel('920001.BJ')).toBe('北交 30%')
    expect(boardLimitLabel('600001.SH', { st: true, date: '2026-05-01' })).toBe('ST 5%')
    expect(boardLimitLabel('600001.SH', { st: true, date: '2026-08-01' })).toBe('ST 10%')
    expect(boardLimitLabel('600519.SH', { listedDays: 3 })).toBe('新股无限制')
  })

  it('signedRatioPct / signedPp 严格按显式单位格式化，杜绝 <= 1 百倍畸变', () => {
    expect(signedRatioPct(0.085)).toBe('+8.50%')
    expect(signedRatioPct(1.05)).toBe('+105.00%')
    expect(signedRatioPct(-0.1234)).toBe('-12.34%')
    expect(signedRatioPct(null)).toBe('—')
    expect(signedPp(0.45)).toBe('+0.45%')
    expect(signedPp(-3.2)).toBe('-3.20%')
    expect(signedPp(null)).toBe('—')
  })

  it('staggerRulerMarks 在 均/峰/现 距离过近时自动分道防重叠', () => {
    const marks = staggerRulerMarks([
      { key: 'avg', label: '均', pct: 50 },
      { key: 'peak', label: '峰', pct: 51 },
      { key: 'px', label: '现', pct: 52 },
    ])
    expect(marks.map((m) => m.lane)).toEqual([0, 1, 2])
    const spread = staggerRulerMarks([
      { key: 'avg', label: '均', pct: 20 },
      { key: 'peak', label: '峰', pct: 50 },
      { key: 'px', label: '现', pct: 80 },
    ])
    expect(spread.map((m) => m.lane)).toEqual([0, 0, 0])
  })

  it('extractMinefieldPills 从真实异动/解禁/减持/业绩预告提取排雷胶囊', () => {
    const pills = extractMinefieldPills({
      st: true,
      regRisk: {
        symbol: '300750.SZ',
        board: 'chinext',
        st: false,
        threshold: 30,
        dev3: 28,
        dev10: 105,
        nextUp: 2,
        nextDown: -32,
        status: 'severe',
        benchmark: 'index',
        benchmarkCode: '399006.SZ',
        days: [],
      },
      calendar: [
        { id: 'c1', date: '2026-12-30', symbol: '300750.SZ', kind: 'unlock', title: '首发限售股解禁', origin: '', newsId: '', operator: '' },
        { id: 'c2', date: '2026-12-31', symbol: '300750.SZ', kind: 'holding_decrease', title: '股东减持计划', origin: '', newsId: '', operator: '' },
      ],
    })
    expect(pills.map((p) => p.label)).toContain('ST 风险警示')
    expect(pills.map((p) => p.label)).toContain('严重异动')
    expect(pills.map((p) => p.label)).toContain('解禁 1')
    expect(pills.map((p) => p.label)).toContain('减持 1')
    expect(sameSymbol('600519', '600519.SH')).toBe(true)
  })
})
