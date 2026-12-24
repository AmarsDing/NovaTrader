import { describe, expect, it } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import WalkForwardCockpitCard from '../WalkForwardCockpitCard.vue'
import BrinsonAttributionCard from '../BrinsonAttributionCard.vue'
import {
  buildInstitutionalSnapshot,
  buildPostTradeWaterfall,
  buildReviewMarkdown,
  computeBenchmarkRelative,
  computeBrinsonAttribution,
  parseWalkForwardReport,
} from '../review-metrics'

describe('2C-Hub-Review · Metrics28 水合、基准相对归因、Walk-Forward 与 Brinson 纯计算', () => {
  it('buildInstitutionalSnapshot 完整水合 Metrics28Report 且不丢弃偏度/超额峰度/换手/未来函数门禁', () => {
    const snap = buildInstitutionalSnapshot({
      metrics28: {
        asOf: '2026-12-24T15:30:00Z',
        strategy: 'firstboard',
        taskId: 42,
        totalCount: 28,
        availableCount: 6,
        missingCount: 22,
        passCount: 5,
        warnCount: 1,
        failCount: 0,
        pillars: [{ pillar: 'risk_adjusted', total: 6, available: 3, missing: 3, ok: 3, warn: 0, fail: 0 }],
        metrics: [
          { index: 4, key: 'rank_ic', pillar: 'alpha_return', label: 'RankIC', value: 0.052, unit: 'ratio', status: 'ok', threshold: '>0.03', note: '' },
          { index: 10, key: 'dsr', pillar: 'risk_adjusted', label: 'DSR', value: 0.968, unit: 'prob', status: 'ok', threshold: '>0.95', note: '' },
          { index: 12, key: 'lookahead_pass', pillar: 'risk_adjusted', label: 'Lookahead', value: 1, unit: 'bool', status: 'ok', threshold: '1', note: '' },
          { index: 17, key: 'skewness', pillar: 'tail_risk', label: 'Skew', value: 0.31, unit: 'ratio', status: 'ok', threshold: '>=-0.5', note: '' },
          { index: 18, key: 'excess_kurtosis', pillar: 'tail_risk', label: 'Kurt', value: 1.45, unit: 'ratio', status: 'ok', threshold: '<=6', note: '' },
          { index: 22, key: 'turnover', pillar: 'trade_efficiency', label: 'Turnover', value: 18.5, unit: 'ratio', status: 'ok', threshold: '<=40', note: '' },
        ],
      },
    })

    expect(snap.metrics.find((m) => m.key === 'dsr')?.value).toBeCloseTo(0.968)
    expect(snap.metrics.find((m) => m.key === 'rank_ic')?.value).toBeCloseTo(0.052)
    expect(snap.extra.skewness).toBeCloseTo(0.31)
    expect(snap.extra.excessKurtosis).toBeCloseTo(1.45)
    expect(snap.extra.turnover).toBeCloseTo(18.5)
    expect(snap.extra.lookaheadPass).toBe(true)
    expect(snap.extra.passCount).toBe(5)
  })

  it('computeBenchmarkRelative 正确计算 Excess Alpha、TE、IR、Beta、Up/Down Capture 并输出对齐曲线', () => {
    const navDays = [
      { date: '2026-12-01', equity: 100, ret: null, drawdown: 0 },
      { date: '2026-12-02', equity: 102, ret: 0.02, drawdown: 0 },
      { date: '2026-12-03', equity: 101, ret: -0.0098039, drawdown: -0.0098039 },
      { date: '2026-12-04', equity: 104, ret: 0.029703, drawdown: 0 },
      { date: '2026-12-05', equity: 103, ret: -0.0096154, drawdown: -0.0096154 },
      { date: '2026-12-08', equity: 106, ret: 0.0291262, drawdown: 0 },
      { date: '2026-12-09', equity: 108, ret: 0.0188679, drawdown: 0 },
    ]
    const benchBars = [
      { time: '2026-12-01', close: 4000 },
      { time: '2026-12-02', close: 4040 },
      { time: '2026-12-03', close: 3980 },
      { time: '2026-12-04', close: 4060 },
      { time: '2026-12-05', close: 4000 },
      { time: '2026-12-08', close: 4060 },
      { time: '2026-12-09', close: 4080 },
    ]

    const bm = computeBenchmarkRelative(navDays, benchBars, '000300.SH')
    expect(bm.alignedDays).toBe(7)
    expect(bm.portfolioReturn).toBeCloseTo(0.08, 4)
    expect(bm.benchmarkReturn).toBeCloseTo(0.02, 4)
    expect(bm.excessAlpha).toBeCloseTo(0.06, 4)
    expect(bm.trackingError).toBeGreaterThan(0)
    expect(bm.informationRatio).toBeGreaterThan(0)
    expect(bm.beta).toBeGreaterThan(0)
    expect(bm.upCapture).toBeGreaterThan(1)
    expect(bm.downCapture).toBeLessThan(1)
    expect(bm.alignedCurve).toHaveLength(7)
    expect(bm.alignedCurve[0]!.benchmark).toBeCloseTo(100)
    expect(bm.alignedCurve[6]!.benchmark).toBeCloseTo(102)
  })

  it('parseWalkForwardReport 解析折间 IS/OOS、效率比、样本外衰减与参数变异系数', () => {
    const wf = parseWalkForwardReport(
      {
        report: {
          walk_forward: {
            purge_days: 3,
            embargo_days: 2,
            flags: ['样本外衰减'],
            combined: { total_return: 0.04, sharpe: 0.6, max_drawdown: 0.09, rounds: 18 },
            windows: [
              {
                train_start: '2026-01-01',
                train_end: '2026-04-30',
                test_start: '2026-05-06',
                test_end: '2026-07-31',
                best: { stop_loss: 0.05, min_score: 80 },
                train: { total_return: 0.2, sharpe: 2.0 },
                test: { total_return: 0.02, sharpe: 0.5 },
                robustness: 0.72,
              },
              {
                train_start: '2026-05-01',
                train_end: '2026-08-31',
                test_start: '2026-09-06',
                test_end: '2026-11-30',
                best: { stop_loss: 0.05, min_score: 90 },
                train: { total_return: 0.18, sharpe: 1.8 },
                test: { total_return: 0.02, sharpe: 0.7 },
                robustness: 0.65,
              },
            ],
          },
        },
      },
      { taskId: '99', taskName: 'WF-Test', strategy: 'firstboard' },
    )!

    expect(wf).not.toBeNull()
    expect(wf.windows).toHaveLength(2)
    expect(wf.hasOosDecay).toBe(true)
    expect(wf.sharpeEfficiencyRatio).toBeCloseTo(0.6 / 1.9, 3)
    const sl = wf.paramStability.find((p) => p.name === 'stop_loss')!
    expect(sl.cv).toBe(0)
    expect(sl.stable).toBe(true)
  })

  it('computeBrinsonAttribution 严格满足 Brinson-Fachler 恒等式，且缺基准权重时不伪造 0', () => {
    const res = computeBrinsonAttribution([
      { sector: '半导体', portfolioWeight: 0.6, benchmarkWeight: 0.3, portfolioReturn: 0.12, benchmarkReturn: 0.08 },
      { sector: '银行', portfolioWeight: 0.4, benchmarkWeight: 0.7, portfolioReturn: 0.03, benchmarkReturn: 0.02 },
    ])
    expect(res.hasBenchmarkWeights).toBe(true)
    // R_p = 0.6*0.12 + 0.4*0.03 = 0.084; R_b = 0.3*0.08 + 0.7*0.02 = 0.038; Active = 0.046
    expect(res.portfolioReturn).toBeCloseTo(0.084, 6)
    expect(res.benchmarkReturn).toBeCloseTo(0.038, 6)
    expect(res.activeReturn).toBeCloseTo(0.046, 6)
    expect(res.totalAllocation! + res.totalSelection! + res.totalInteraction!).toBeCloseTo(res.activeReturn!, 6)

    // 缺少基准行业权重时严格返回 null（没取到 ≠ 0）
    const partial = computeBrinsonAttribution([
      { sector: '半导体', portfolioWeight: 0.6, benchmarkWeight: null, portfolioReturn: 0.12, benchmarkReturn: null },
    ])
    expect(partial.hasBenchmarkWeights).toBe(false)
    expect(partial.totalAllocation).toBeNull()
    expect(partial.totalSelection).toBeNull()
    expect(partial.totalInteraction).toBeNull()

    const wfSteps = buildPostTradeWaterfall({ brinson: res })
    expect(wfSteps.find((s) => s.key === 'allocation')?.value).toBeCloseTo(res.totalAllocation!, 6)
    expect(wfSteps.find((s) => s.key === 'tca_slippage')?.value).toBeNull()

    const md = buildReviewMarkdown({ date: '2026-12-24', brinson: res })
    expect(md).toContain('Brinson-Fachler 行业归因')
    expect(md).toContain('半导体')
  })
})

describe('2C-Hub-Review · WalkForwardCockpitCard & BrinsonAttributionCard 组件渲染', () => {
  it('WalkForwardCockpitCard 在无任务时严格显示 —，有衰减任务时亮起样本外衰减红灯', async () => {
    setActivePinia(createPinia())
    const emptyW = mount(WalkForwardCockpitCard, {
      props: { summary: null, offline: false },
      global: { stubs: { NtEChart: true, NtEquityCurve: true } },
    })
    expect(emptyW.text()).toContain('待运行')
    expect(emptyW.text()).toContain('—')
    emptyW.unmount()

    const summary = parseWalkForwardReport({
      report: {
        walk_forward: {
          flags: ['样本外衰减'],
          combined: { total_return: -0.02, sharpe: -0.3 },
          windows: [
            {
              train_start: '2026-01-01',
              train_end: '2026-04-30',
              test_start: '2026-05-06',
              test_end: '2026-07-31',
              best: { threshold: 80 },
              train: { total_return: 0.15, sharpe: 2.0 },
              test: { total_return: -0.02, sharpe: -0.3 },
              robustness: 0.4,
            },
          ],
        },
      },
    })
    const w = mount(WalkForwardCockpitCard, {
      props: { summary, offline: false },
      global: { stubs: { NtEChart: true, NtEquityCurve: true } },
    })
    await flushPromises()
    expect(w.find('[data-testid="wf-gate-badge"]').text()).toBe('样本外衰减')
    expect(w.text()).toContain('threshold')
    w.unmount()
  })

  it('BrinsonAttributionCard 渲染完整 BHB 归因、瀑布条与缺权重 — 占位', () => {
    const brinson = computeBrinsonAttribution([
      { sector: 'AI算力', portfolioWeight: 0.7, benchmarkWeight: 0.2, portfolioReturn: 0.15, benchmarkReturn: 0.05 },
      { sector: '红利', portfolioWeight: 0.3, benchmarkWeight: 0.8, portfolioReturn: 0.01, benchmarkReturn: 0.02 },
    ])
    const waterfall = buildPostTradeWaterfall({ brinson })
    const w = mount(BrinsonAttributionCard, {
      props: { brinson, waterfall, benchmarkLabel: '沪深300' },
    })
    expect(w.text()).toContain('完整 BHB')
    expect(w.text()).toContain('AI算力')
    expect(w.text()).toContain('Brinson 配置效应')
    expect(w.text()).toContain('Brinson 选股效应')
    w.unmount()
  })
})
