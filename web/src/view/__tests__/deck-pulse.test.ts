import { describe, expect, it } from 'vitest'
import type { EmotionPathPoint, LadderSummary, PremiumSummary } from '@/api/market'
import type { RiskLimitItem } from '@/api/risk'
import type { LimitBoard } from '@/api/types/market'
import {
  buildBudgetRows,
  buildHoldingRows,
  buildLossEffect,
  buildPromoteRows,
  buildTierBoard,
  phaseShifts,
  trendOf,
} from '@/view/deck-pulse'

function board(symbol: string, consecutive: number | null, status = 'SEALED'): LimitBoard {
  return {
    symbol,
    tradeDate: '2026-12-07',
    direction: 'UP',
    status,
    limitPrice: 10,
    firstSealAt: '',
    lastSealAt: '',
    openCount: null,
    sealAmount: null,
    consecutive,
    asOf: '',
  }
}

function point(time: string, over: Partial<EmotionPathPoint> = {}): EmotionPathPoint {
  return {
    time,
    auction: false,
    up: 40,
    down: 3,
    broken: 8,
    brokenRate: 0.2,
    maxHeight: 5,
    profitEffect: 0.6,
    advance: 3000,
    decline: 2000,
    amount: 0,
    phase: 'warm',
    scoreCoef: 1,
    stale: false,
    ...over,
  }
}

describe('buildTierBoard', () => {
  it('按高度分层，最高板在前，标出中间断层', () => {
    const t = buildTierBoard([
      board('A', 5),
      board('B', 1),
      board('C', 1),
      board('D', 2),
      board('E', 2, 'BROKEN'),
      board('F', null),
    ])
    expect(t.maxHeight).toBe(5)
    expect(t.rows.map((r) => r.height)).toEqual([5, 4, 3, 2, 1])
    expect(t.rows.find((r) => r.height === 2)).toMatchObject({ sealed: 1, broken: 1 })
    expect(t.gaps).toEqual([4, 3])
    expect(t.sealedTotal).toBe(5)
    expect(t.brokenTotal).toBe(1)
    expect(t.unknown).toBe(1)
  })

  it('没有封板时最高板为空，不报断层', () => {
    const t = buildTierBoard([board('A', 2, 'BROKEN')])
    expect(t.maxHeight).toBeNull()
    expect(t.gaps).toEqual([])
  })

  it('跌停方向的记录不计入', () => {
    const down = { ...board('X', 1), direction: 'DOWN' }
    expect(buildTierBoard([down]).sealedTotal).toBe(0)
  })
})

describe('buildPromoteRows', () => {
  const ladder: LadderSummary = {
    days: [
      { tradeDate: '2026-12-07', steps: [{ fromHeight: 1, sample: 40, succeeded: 12, rate: 0.3 }, { fromHeight: 2, sample: 0, succeeded: 0, rate: 0 }] },
      { tradeDate: '2026-12-04', steps: [{ fromHeight: 1, sample: 30, succeeded: 6, rate: 0.2 }, { fromHeight: 2, sample: 5, succeeded: 2, rate: 0.4 }] },
    ],
    total: [{ fromHeight: 1, sample: 70, succeeded: 18, rate: 18 / 70 }],
  }

  it('最近一日对比上一日，变化超过 5 个百分点才算升降', () => {
    const rows = buildPromoteRows(ladder)
    expect(rows).toHaveLength(3)
    expect(rows[0]!.trend).toBe('up')
    expect(rows[0]!.total?.sample).toBe(70)
  })

  it('样本为 0 的档按缺失处理，不显示 0%', () => {
    const rows = buildPromoteRows(ladder)
    expect(rows[1]!.latest).toBeNull()
    expect(rows[1]!.trend).toBeNull()
  })

  it('没有梯队数据时返回空', () => {
    expect(buildPromoteRows(null)).toEqual([])
  })
})

describe('trendOf', () => {
  it('任一侧缺失返回 null', () => {
    expect(trendOf(null, 0.3)).toBeNull()
    expect(trendOf(0.3, 0.29)).toBe('flat')
    expect(trendOf(0.2, 0.3)).toBe('down')
  })
})

describe('buildLossEffect', () => {
  const premium: PremiumSummary = {
    tradeDate: '2026-12-07',
    found: true,
    live: false,
    summary: { tradeDate: '2026-12-07', baseDate: '2026-12-04', sample: 4, limitAgain: 1, openAvg: 0.01, closeAvg: -0.01, closeWin: 0.5, highAvg: 0.03, hasClose: true },
    days: [
      { tradeDate: '2026-12-07', baseDate: '2026-12-04', sample: 4, limitAgain: 1, openAvg: 0.01, closeAvg: -0.01, closeWin: 0.5, highAvg: 0.03, hasClose: true },
      { tradeDate: '2026-12-04', baseDate: '2026-12-03', sample: 5, limitAgain: 2, openAvg: 0.02, closeAvg: 0.02, closeWin: 0.7, highAvg: 0.05, hasClose: true },
    ],
    rows: [-0.08, -0.05, 0.02, 0.1].map((closePremium, i) => ({
      symbol: `S${i}`,
      name: '',
      tradeDate: '2026-12-07',
      baseDate: '2026-12-04',
      consecutive: 1,
      baseClose: 10,
      open: 10,
      close: 10,
      openPremium: 0,
      closePremium,
      highPremium: 0,
      limitAgain: false,
      hasClose: true,
      source: '',
    })),
    asOf: '',
  }

  it('收盘口径下统计大跌只数，并对比上一日红盘率', () => {
    const e = buildLossEffect(premium, [point('2026-12-07T14:55:00+08:00', { down: 6, broken: 12, brokenRate: 0.25 })], null, null)
    expect(e.bigDrop).toEqual({ count: 2, sample: 4, ratio: 0.5 })
    expect(e.closeWin).toBe(0.5)
    expect(e.closeWinPrev).toBe(0.7)
    expect(e.closeWinTrend).toBe('down')
    expect(e.down).toBe(6)
    expect(e.broken).toBe(12)
  })

  it('盘中没有收盘价时大跌为缺失，跌停回落到情绪快照', () => {
    const live = { ...premium, rows: premium.rows.map((r) => ({ ...r, hasClose: false })) }
    const e = buildLossEffect(live, [], 4, 0.3)
    expect(e.bigDrop).toBeNull()
    expect(e.down).toBe(4)
    expect(e.broken).toBeNull()
    expect(e.brokenRate).toBe(0.3)
  })
})

describe('phaseShifts', () => {
  it('只在阶段变化处记一次，竞价点忽略', () => {
    const shifts = phaseShifts([
      point('09:25', { auction: true, phase: 'ice' }),
      point('09:35', { phase: 'warm' }),
      point('09:40', { phase: 'warm' }),
      point('10:10', { phase: 'climax' }),
      point('13:30', { phase: 'ebb' }),
    ])
    expect(shifts.map((s) => `${s.from}>${s.to}`)).toEqual(['warm>climax', 'climax>ebb'])
    expect(shifts[0]!.index).toBe(3)
  })
})

describe('buildBudgetRows', () => {
  const item = (key: string, unit: string, limit: number, used: number, ratio: number): RiskLimitItem => ({ key, name: key, unit, limit, used, ratio, note: '' })

  it('按固定顺序取首屏四项，算剩余额度与色调', () => {
    const rows = buildBudgetRows([
      item('risk.max_daily_buys', '笔', 5, 4, 0.8),
      item('risk.max_total_pct', '元', 500_000, 470_000, 0.94),
      item('risk.daily_loss_pct', '%', 0.02, 0.005, 0.25),
    ])
    expect(rows.map((r) => r.key)).toEqual(['risk.daily_loss_pct', 'risk.max_total_pct', 'risk.max_daily_buys'])
    expect(rows[0]).toMatchObject({ tone: 'ok', usedText: '0.50%', limitText: '2.00%', leftText: '距熔断 1.50%' })
    expect(rows[1]).toMatchObject({ tone: 'danger', leftText: '还可用 3.0 万' })
    expect(rows[2]).toMatchObject({ tone: 'warn', leftText: '还可 1 笔' })
  })

  it('当日盈利时亏损用量记为未消耗', () => {
    const [r] = buildBudgetRows([item('risk.daily_loss_pct', '%', 0.02, -0.01, -1)])
    expect(r).toMatchObject({ ratio: 0, usedText: '今日盈利', leftText: '未消耗', tone: 'ok' })
  })

  it('后端返回 -1 时显示缺失，不当成 0', () => {
    const [r] = buildBudgetRows([item('risk.max_total_pct', '元', -1, -1, -1)])
    expect(r).toMatchObject({ ratio: null, tone: 'unknown', usedText: '—', limitText: '—', leftText: '' })
  })
})

describe('buildHoldingRows', () => {
  it('叠加最近一条买入信号的止损止盈并算距离', () => {
    const [h] = buildHoldingRows(
      [{ symbol: 'A', quantity: 1000, available: 0, avgCost: 10, lastPrice: 11 }],
      [
        { symbol: 'A', side: 'buy', stop: 9.5, take: 12, time: '2026-12-06T10:00:00Z' },
        { symbol: 'A', side: 'buy', stop: 10.2, take: 12.5, time: '2026-12-07T10:00:00Z' },
      ],
    )
    expect(h!.pnl).toBeCloseTo(1000)
    expect(h!.pnlPct).toBeCloseTo(0.1)
    expect(h!.stop).toBe(10.2)
    expect(h!.toStop).toBeCloseTo(10.2 / 11 - 1)
    expect(h!.stopHit).toBe(false)
  })

  it('没有成本或现价时盈亏为缺失', () => {
    const [h] = buildHoldingRows([{ symbol: 'B', quantity: 100, available: 100, avgCost: null, lastPrice: 5 }], [])
    expect(h!.pnl).toBeNull()
    expect(h!.stop).toBeNull()
  })
})

describe('buildPulseCompare', () => {
  it('取每天最后一个截面，排除当前日，给出上一日与均值', async () => {
    const { buildPulseCompare } = await import('@/view/deck-pulse')
    const c = buildPulseCompare(
      [
        { date: '2026-12-04', points: [point('t1', { up: 10 }), point('t2', { up: 40, down: 2 })] },
        { date: '2026-12-03', points: [point('t', { up: 20, down: 6 })] },
        { date: '2026-12-02', points: [] },
        { date: '2026-12-05', points: [point('t', { up: 99 })] },
      ],
      '2026-12-05',
    )
    expect(c.prev).toMatchObject({ date: '2026-12-04', up: 40, down: 2 })
    expect(c.avg).toMatchObject({ up: 30, down: 4, n: 2 })
  })

  it('没有历史时为空', async () => {
    const { buildPulseCompare } = await import('@/view/deck-pulse')
    expect(buildPulseCompare([], '2026-12-05')).toEqual({ prev: null, avg: null })
  })
})

describe('latestPoint', () => {
  it('跳过涨停跌停都为 0 的空截面', async () => {
    const { latestPoint } = await import('@/view/deck-pulse')
    expect(latestPoint([point('14:30', { up: 70 }), point('15:00', { up: 0, down: 0, broken: 129, brokenRate: 1 })])?.up).toBe(70)
    expect(latestPoint([point('15:00', { up: 0, down: 0 })])).toBeNull()
  })
})
