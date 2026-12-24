import { describe, expect, it } from 'vitest'
import type { AdmissionDay } from '@/api/admission'
import type { ConditionalPlan } from '@/api/automation'
import type { PlaybookPosture } from '@/api/deep'
import type { RejectRecordItem, RiskLimitItem } from '@/api/risk'
import {
  admissionDots,
  buildSectorExposure,
  buildStress,
  computePortfolioTailRisk,
  extractPb3Headroom,
  groupRejects,
  pendingExposure,
  planDistance,
  simulateDiscreteRebalance,
} from '@/view/risk-scenario'

describe('buildStress', () => {
  it('按板块跌停幅度算全部跌停的亏损，并判断是否顶到当日亏损熔断', () => {
    const s = buildStress(
      [
        { symbol: '600000.SH', quantity: 1000, available: 1000, avgCost: 10, lastPrice: 10 },
        { symbol: '300750.SZ', quantity: 100, available: 0, avgCost: 200, lastPrice: 200 },
      ],
      100_000,
      0.02,
    )
    expect(s.marketValue).toBe(30_000)
    expect(s.rows[0]).toMatchObject({ key: 'd3', loss: 900, breach: false })
    expect(s.rows[2]!.loss).toBeCloseTo(10_000 * 0.1 + 20_000 * 0.2)
    expect(s.rows[2]!.breach).toBe(true)
    expect(s.exposures[0]).toMatchObject({ symbol: '300750.SZ', frozen: 100, limitPct: 0.2 })
    expect(s.partial).toBe(false)
  })

  it('缺价格的持仓标记为部分统计，且全部缺价时严格返回 loss: null（没取到 ≠ 0）', () => {
    const s = buildStress([{ symbol: 'A', quantity: 100, available: 100, avgCost: 1, lastPrice: null }], 1000, 0.02)
    expect(s.partial).toBe(true)
    expect(s.exposures[0]!.value).toBeNull()
    expect(s.rows[0]!.loss).toBeNull()
    expect(s.rows[1]!.loss).toBeNull()
    expect(s.rows[2]!.loss).toBeNull()
    expect(s.t1TailRow.loss).toBeNull()
    expect(s.activeRow.loss).toBeNull()
    expect(s.hhi).toBeNull()
  })

  it('支持交互式多机制压力测试：自定义跌幅、T+1 锁仓连跌停尾部 ((1-lim)^2-1)、R17 踩踏与在途买单纳入', () => {
    const positions = [
      { symbol: '600000.SH', quantity: 1000, available: 1000, avgCost: 10, lastPrice: 10 }, // 10k, 10% lim, avail
      { symbol: '300750.SZ', quantity: 100, available: 0, avgCost: 200, lastPrice: 200 }, // 20k, 20% lim, T+1 frozen
    ]

    const custom = buildStress(positions, 100_000, 0.02, {
      regime: 'custom',
      shockPct: 0.08,
      includePending: true,
      pendingNotional: 10_000,
      pendingCount: 1,
    })
    expect(custom.stressedExposure).toBe(40_000)
    expect(custom.activeRow.loss).toBeCloseTo(40_000 * 0.08)
    expect(custom.activeRow.breach).toBe(true)

    const t1 = buildStress(positions, 100_000, 0.05, { regime: 't1_double_limit' })
    const catl = t1.exposures.find((e) => e.symbol === '300750.SZ')!
    expect(catl.t1TailRate).toBeCloseTo(1 - 0.8 * 0.8) // 0.36
    expect(catl.frozenTailLoss).toBeCloseTo(20_000 * 0.36)
    expect(t1.t1TailRow.loss).toBeCloseTo(10_000 * 0.1 + 20_000 * 0.36)
    expect(t1.activeRow.key).toBe('t1_tail')
    expect(t1.hhi).toBeCloseTo((10 / 30) ** 2 + (20 / 30) ** 2)

    const stampede = buildStress(positions, 100_000, 0.05, { regime: 'r17_stampede' })
    expect(stampede.r17StampedeRow.loss!).toBeGreaterThan(t1.rows[2]!.loss!)
  })

  it('空仓时亏损为 0，权益未知时占比为缺失', () => {
    const s = buildStress([], null, 0.02)
    expect(s.rows[0]).toMatchObject({ loss: 0, lossPct: null, breach: false })
  })
})

describe('computePortfolioTailRisk', () => {
  const positions = [
    { symbol: '600000.SH', quantity: 1000, available: 1000, avgCost: 10, lastPrice: 10 },
    { symbol: '300750.SZ', quantity: 100, available: 100, avgCost: 100, lastPrice: 100 },
  ]

  it('无日收益与年化波时严格返回 null（没取到 ≠ 0），但真实计算 HHI 集中度', () => {
    const tr = computePortfolioTailRisk(positions, 100_000, 0.03)
    expect(tr.method).toBe('unavailable')
    expect(tr.var95).toBeNull()
    expect(tr.cvar95).toBeNull()
    expect(tr.var99).toBeNull()
    expect(tr.hhi).toBeCloseTo(0.5)
    expect(tr.effectiveN).toBeCloseTo(2)
  })

  it('有历史日收益序列时按 Acerbi-Tasche 经验分位计算 95%/99% VaR 与 CVaR', () => {
    const rets = Array.from({ length: 100 }, (_, i) => (i - 50) * 0.001) // -5.0% .. +4.9%
    const tr = computePortfolioTailRisk(positions, 100_000, 0.04, { dailyReturns: rets })
    expect(tr.method).toBe('empirical')
    expect(tr.var95).toBeCloseTo(0.046)
    expect(tr.cvar95).toBeCloseTo(0.048)
    expect(tr.var99).toBeCloseTo(0.05)
    expect(tr.breachR15).toBe(true)
  })

  it('有已核验年化波时按实际敞口估算参数 VaR/CVaR', () => {
    const tr = computePortfolioTailRisk(positions, 100_000, 0.03, { annualVol: 0.25 })
    expect(tr.method).toBe('parametric')
    expect(tr.var95).not.toBeNull()
    expect(tr.cvar95!).toBeGreaterThan(tr.var95!)
    expect(tr.var99!).toBeGreaterThan(tr.var95!)
  })
})

describe('extractPb3Headroom', () => {
  it('兼容 snake_case 与 camelCase 防崩提取 PB3 停牌空间并按紧迫度升序排列', () => {
    const posture = {
      account: 'SIM',
      evaluatedAt: '',
      haltNewOpens: false,
      haltSatelliteBuys: false,
      activeCrisisTier: 0,
      crisisRecovering: false,
      effectivePosCap: 1,
      blockedBuySymbols: [],
      triggeredCount: 1,
      armedCount: 0,
      highestSeverity: 'critical',
      severe_anomaly_headroom: [
        { symbol: '600519.SH', cum_return_10d_pct: 91.2, cum_return_30d_pct: 140.0, reg_next_up_headroom_pct: 6.5, trim_shares: 0 },
        { symbol: '300750.SZ', cum_return_10d_pct: 97.4, cum_return_30d_pct: 196.2, reg_next_up_headroom_pct: 2.6, trim_shares: 300 },
      ],
      playbooks: [],
      auditLogs: [],
    } as unknown as PlaybookPosture

    const items = extractPb3Headroom(posture)
    expect(items).toHaveLength(2)
    expect(items[0]).toMatchObject({ symbol: '300750.SZ', regNextUpHeadroomPct: 2.6, trimShares: 300, status: 'triggered' })
    expect(items[1]).toMatchObject({ symbol: '600519.SH', regNextUpHeadroomPct: 6.5, status: 'armed' })
  })
})

describe('pendingExposure', () => {
  const total: RiskLimitItem = { key: 'risk.max_total_pct', name: '总仓', unit: '元', limit: 500_000, used: 300_000, ratio: 0.6, note: '' }

  it('待执行买单按建议仓位折算后与总仓上限比较', () => {
    const e = pendingExposure(
      [
        { side: 'buy', positionPct: 0.1 },
        { side: 'buy', positionPct: 0.12 },
        { side: 'sell', positionPct: 0.2 },
      ],
      1_000_000,
      total,
    )
    expect(e.count).toBe(2)
    expect(e.addValue).toBeCloseTo(220_000)
    expect(e.ratioAfter).toBeCloseTo(520_000 / 500_000)
    expect(e.partial).toBe(false)
  })

  it('总仓用量未知时不估算之后的比例', () => {
    const e = pendingExposure([{ side: 'buy', positionPct: null }], 1_000_000, { ...total, used: -1 })
    expect(e.after).toBeNull()
    expect(e.partial).toBe(true)
  })

  it('支持合并 L2 条件单名义金额 notional', () => {
    const e = pendingExposure(
      [
        { side: 'buy', positionPct: 0.1 },
        { side: 'buy', notional: 50_000 },
      ],
      1_000_000,
      total,
    )
    expect(e.count).toBe(2)
    expect(e.addValue).toBeCloseTo(150_000)
    expect(e.ratioAfter).toBeCloseTo(450_000 / 500_000)
  })
})

describe('groupRejects', () => {
  const r = (rule: string, symbol: string, createdAt: string): RejectRecordItem => ({
    clientOrderId: '',
    accountType: 'SIM',
    symbol,
    side: 'buy',
    source: 'auto',
    operator: '',
    price: 1,
    volumeReq: 100,
    volumeFinal: 0,
    rule,
    ruleName: rule === 'R07' ? '单票仓位' : '当日开仓笔数',
    reason: '',
    latencyUs: 0,
    createdAt,
  })

  it('按规则计数，同规则标的去重，按次数排序', () => {
    const g = groupRejects([r('R07', 'A', '2026-12-07T10:00:00Z'), r('R10', 'B', '2026-12-07T10:01:00Z'), r('R07', 'A', '2026-12-07T10:05:00Z'), r('R07', 'C', '2026-12-07T09:00:00Z')])
    expect(g[0]).toMatchObject({ rule: 'R07', count: 3, symbols: ['A', 'C'], lastAt: '2026-12-07T10:05:00Z' })
    expect(g[1]!.rule).toBe('R10')
  })
})

describe('admissionDots', () => {
  it('按日期升序取最近 N 日并写出说明', () => {
    const day = (d: string, status: AdmissionDay['status']): AdmissionDay => ({
      trading_day: d,
      status,
      required_slots: 10,
      observed_slots: 10,
      healthy_slots: 9,
      missing_slots: 1,
      unhealthy_slots: 0,
      samples: 100,
      closing_proof: true,
      reasons: { slot_missing: 1 },
    })
    const dots = admissionDots([day('2026-12-04', 'qualified'), day('2026-12-02', 'incomplete'), day('2026-12-03', 'qualified')], 2)
    expect(dots.map((d) => d.day)).toEqual(['2026-12-03', '2026-12-04'])
    expect(dots[0]!.hint).toContain('健康 9/10')
    expect(dots[0]!.hint).toContain('slot_missing×1')
  })
})

describe('planDistance', () => {
  const plan = { entry_low: 9.8, entry_high: 10, stop_loss: 9.3, valid_until: '2026-12-08T15:00:00+08:00' } as ConditionalPlan

  it('现价在区间外时给出到区间的距离', () => {
    const d = planDistance(plan, 10.5, Date.parse('2026-12-08T10:00:00+08:00'))
    expect(d.inZone).toBe(false)
    expect(d.toEntry).toBeCloseTo(10 / 10.5 - 1)
    expect(d.toStop).toBeCloseTo(9.3 / 10.5 - 1)
    expect(d.expired).toBe(false)
  })

  it('现价在区间内、已过期、没有现价', () => {
    expect(planDistance(plan, 9.9, 0).inZone).toBe(true)
    expect(planDistance(plan, 9.9, Date.parse('2026-12-09T00:00:00+08:00')).expired).toBe(true)
    expect(planDistance(plan, null).toEntry).toBeNull()
  })
})

describe('buildSectorExposure & simulateDiscreteRebalance', () => {
  it('按行业聚合敞口与板块 HHI，缺行业标示「未归类板块」', () => {
    const s = buildStress(
      [
        { symbol: '600000.SH', quantity: 1000, available: 1000, avgCost: 10, lastPrice: 10 },
        { symbol: '300750.SZ', quantity: 100, available: 100, avgCost: 200, lastPrice: 200 },
      ],
      100_000,
      0.03,
    )
    const sec = buildSectorExposure(s.exposures, { '600000.SH': '银行' }, 100_000, 30_000)
    expect(sec.rows).toHaveLength(2)
    expect(sec.rows[0]!.sector).toBe('未归类板块')
    expect(sec.rows[1]!.sector).toBe('银行')
    expect(sec.sectorHhi).toBeCloseTo((20 / 30) ** 2 + (10 / 30) ** 2)
  })

  it('矩阵重配桥接离散 A 股整手与 T+1 冻结模拟（autoExecute: false）', () => {
    const sim = simulateDiscreteRebalance(
      {
        asOf: '2026-12-24T15:00:00+08:00',
        book: 'SIM',
        totalEquity: 100_000,
        cashReserveCny: 20_000,
        allocation: null,
        layers: [],
        symbolTargets: [
          { symbol: '600000.SH', targetWeight: 0.1, referencePrice: 10 }, // want 1000, hold 2000 (avail 500, locked 1500)
        ],
      },
      [{ symbol: '600000.SH', quantity: 2000, available: 500, avgCost: 10, lastPrice: 10 }],
      20_000,
      100_000,
    )
    expect(sim.autoExecute).toBe(false)
    expect(sim.t1BlockedCount).toBe(1)
    expect(sim.rows[0]).toMatchObject({ sellQty: 500, blockedByT1: 500, status: 't1_constrained' })
  })
})
