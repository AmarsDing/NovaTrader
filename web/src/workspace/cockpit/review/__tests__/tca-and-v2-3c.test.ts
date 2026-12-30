import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { resetReachabilityState } from '@/utils/offline-guard'
import type { TcaCalibrationReport } from '@/api/deep'

const mocks = vi.hoisted(() => ({
  fetchTcaCalibration: vi.fn(),
  fetchLiveTca: vi.fn(),
  runTcaCalibration: vi.fn(),
  computeMetrics28: vi.fn(),
  getArenaLeaderboard: vi.fn(),
  getArenaEntryDetail: vi.fn(),
  runWhatIf: vi.fn(),
  getOverrideAlpha: vi.fn(),
  listPositions: vi.fn(),
  getAccount: vi.fn(),
}))

vi.mock('@/api/deep', () => ({
  fetchTcaCalibration: mocks.fetchTcaCalibration,
  fetchLiveTca: mocks.fetchLiveTca,
  runTcaCalibration: mocks.runTcaCalibration,
  computeMetrics28: mocks.computeMetrics28,
}))
vi.mock('@/api/arena', () => ({
  getArenaLeaderboard: mocks.getArenaLeaderboard,
  getArenaEntryDetail: mocks.getArenaEntryDetail,
  runWhatIf: mocks.runWhatIf,
}))
vi.mock('@/api/hitl', () => ({
  getOverrideAlpha: mocks.getOverrideAlpha,
}))
vi.mock('@/api/trade', () => ({
  listPositions: mocks.listPositions,
  getAccount: mocks.getAccount,
}))

import InstitutionalMetricsStrip from '../InstitutionalMetricsStrip.vue'
import LiveArenaBoard from '../LiveArenaBoard.vue'
import RegimeMatrixCard from '../RegimeMatrixCard.vue'
import TcaCalibratorCard from '../TcaCalibratorCard.vue'
import WhatIfSandbox from '../WhatIfSandbox.vue'
import { buildInstitutionalSnapshot } from '../review-metrics'

function makeTcaFixture(exitEff: number): TcaCalibrationReport {
  return {
    asOf: '2026-12-24T15:30:00+08:00',
    strategy: 'firstboard',
    taskId: 101,
    source: 'all',
    degraded: false,
    note: '',
    delayBps: 4.2,
    slippageBps: 8.6,
    opportunityBps: 5.1,
    feesBps: 6.5,
    totalIsBps: 24.4,
    fillRate: 0.862,
    excursion: {
      basis: '1m_bars',
      sampleCount: 42,
      skippedCount: 0,
      avgMfe: 0.068,
      medianMfe: 0.055,
      avgMae: -0.024,
      medianMae: -0.019,
      avgExitEfficiency: exitEff,
      medianExitEfficiency: exitEff,
      avgGiveback: 0.032,
      edgeRatio: 2.83,
      diagnosticTags: [],
    },
    diagnosticTags: [],
    buckets: [
      {
        bucket: 'small_adv',
        label: 'ADV <2亿',
        fillCount: 15,
        skippedFills: 0,
        totalPaperNotional: 1200000,
        fillRate: 0.78,
        delayBps: 6.0,
        slippageBps: 14.5,
        opportunityBps: 9.2,
        feesBps: 6.5,
        totalIsBps: 36.2,
        excursion: null,
        recommendation: {
          calibrated: true,
          confidence: 'high',
          recommendedSlippageTicks: 2.5,
          recommendedVolumeCap: 0.03,
          recommendedLimitFill: 'partial',
          deltaSlippageTicks: 0.5,
          deltaVolumeCap: -0.01,
          empiricalMeanTicks: 2.3,
          empiricalP75Ticks: 3.1,
          empiricalParticipation: 0.028,
          rationale: '低流动性小盘滑点偏高，上调至 2.5 ticks',
        },
      },
      {
        bucket: 'mid_adv',
        label: '2-10亿',
        fillCount: 18,
        skippedFills: 0,
        totalPaperNotional: 2400000,
        fillRate: 0.89,
        delayBps: 3.8,
        slippageBps: 7.4,
        opportunityBps: 4.0,
        feesBps: 6.5,
        totalIsBps: 21.7,
        excursion: null,
        recommendation: {
          calibrated: true,
          confidence: 'high',
          recommendedSlippageTicks: 1.5,
          recommendedVolumeCap: 0.05,
          recommendedLimitFill: 'full',
          deltaSlippageTicks: 0.2,
          deltaVolumeCap: 0,
          empiricalMeanTicks: 1.4,
          empiricalP75Ticks: 2.0,
          empiricalParticipation: 0.045,
          rationale: '中流动性匹配良好',
        },
      },
      {
        bucket: 'large_adv',
        label: '>10亿',
        fillCount: 9,
        skippedFills: 0,
        totalPaperNotional: 1800000,
        fillRate: 0.95,
        delayBps: 2.1,
        slippageBps: 3.2,
        opportunityBps: 1.5,
        feesBps: 6.5,
        totalIsBps: 13.3,
        excursion: null,
        recommendation: {
          calibrated: true,
          confidence: 'medium',
          recommendedSlippageTicks: 1.0,
          recommendedVolumeCap: 0.08,
          recommendedLimitFill: 'full',
          deltaSlippageTicks: -0.2,
          deltaVolumeCap: 0.01,
          empiricalMeanTicks: 0.9,
          empiricalP75Ticks: 1.2,
          empiricalParticipation: 0.062,
          rationale: '大盘高流动性冲击低',
        },
      },
    ],
    matchRuleByBucket: {},
  }
}

describe('V2-3C · InstitutionalMetricsStrip 5×2 机构矩阵与分组筛选', () => {
  beforeEach(() => {
    resetReachabilityState()
  })

  it('默认核心 10 项渲染 10 张指标卡，6 组筛选标签精准切换且缺席项严守 —（绝不填 0）', async () => {
    const snap = buildInstitutionalSnapshot({ tca: makeTcaFixture(0.62) })
    const w = mount(InstitutionalMetricsStrip, {
      props: { snapshot: snap, showRegimeMatrix: false },
    })

    expect(w.findAll('[data-testid="metrics-5x2-grid"] .bento-card')).toHaveLength(10)
    expect(w.text()).toContain('核心 10 项')
    expect(w.text()).toContain('风险与尾部')
    expect(w.text()).toContain('因子 Alpha')
    expect(w.text()).toContain('TCA 与出场')
    expect(w.text()).toContain('人机协同')
    expect(w.text()).toContain('全部 28')
    expect(w.text()).toContain('24.4 bps')
    expect(w.text()).toContain('62.0%')
    expect(w.findComponent(RegimeMatrixCard).exists()).toBe(false)

    // 切换「全部 28」展示全部 28 项
    const allBtn = w.findAll('button.nd-seg__btn').find((b) => b.text().includes('全部 28'))!
    await allBtn.trigger('click')
    expect(w.findAll('[data-testid="metrics-5x2-grid"] .bento-card')).toHaveLength(28)

    // 切换「人机协同」展示 3 项，且缺失全显 —
    const hitlBtn = w.findAll('button.nd-seg__btn').find((b) => b.text() === '人机协同')!
    await hitlBtn.trigger('click')
    expect(w.findAll('[data-testid="metrics-5x2-grid"] .bento-card')).toHaveLength(3)
    expect(w.text()).toContain('—')
    w.unmount()
  })
})

describe('V2-3C · WhatIfSandbox 曜石定制滑块 (.nt-slider) 与右对齐等宽徽标', () => {
  beforeEach(() => {
    resetReachabilityState()
    setActivePinia(createPinia())
    vi.resetAllMocks()
    mocks.listPositions.mockResolvedValue([])
    mocks.getAccount.mockRejectedValue(new TypeError('Failed to fetch'))
    mocks.runWhatIf.mockRejectedValue(new TypeError('Failed to fetch'))
  })

  it('全部 5 个压力滑块均采用 .nt-slider 样式与对齐数值徽标（-3.0% / +8.0% / +1.5% / +25% / 1.0%）', async () => {
    const w = mount(WhatIfSandbox)
    await flushPromises()

    const sliders = w.findAll('input[type="range"]')
    expect(sliders).toHaveLength(5)
    for (const s of sliders) {
      expect(s.classes()).toContain('nt-slider')
      expect(s.attributes('style')).toContain('--nt-slider-pct')
    }

    const badges = w.findAll('.slider-badge').map((b) => b.text())
    expect(badges).toEqual(['-3.0%', '+8.0%', '+1.5%', '+25%', '1.0%'])
    // 离线且无持仓时严守「没取到 ≠ 0」：跌停锁死与 R17 档位均显 —，绝不伪造 "0 只" 或 "常规护栏"
    expect(w.text()).not.toContain('0 只')
    expect(w.text()).not.toContain('常规护栏')
    w.unmount()
  })
})

describe('V2-3C · TcaCalibratorCard 4 维 IS 拆分、ExitEff 诊断与离线收敛', () => {
  beforeEach(() => {
    resetReachabilityState()
    vi.resetAllMocks()
    mocks.fetchLiveTca.mockResolvedValue({
      account: 'SIM',
      asOf: '2026-12-24T15:00:00Z',
      totalOrders: 12,
      validOrders: 10,
      skippedOrders: 2,
      totalPaperNotional: 1000000,
      fillRate: 0.91,
      delayCost: 300,
      arrivalSlippageCost: 520,
      opportunityCost: 180,
      explicitFees: 650,
      totalIsCost: 1650,
      delayBps: 3.0,
      arrivalSlippageBps: 5.2,
      opportunityBps: 1.8,
      explicitFeeBps: 6.5,
      totalIsBps: 16.5,
      avgVwapSlippageBps: 4.1,
      avgParticipationRate: 0.032,
      orders: [],
    })
  })

  it('渲染 4 维 IS 拆分、三档流动性分桶校准表、Live Perold 遥测与 sim/match.go Diff 预览，并在 ExitEff < 40% 时亮起诊断徽标', async () => {
    mocks.fetchTcaCalibration.mockResolvedValue(makeTcaFixture(0.34))
    mocks.runTcaCalibration.mockResolvedValue(makeTcaFixture(0.52))
    mocks.computeMetrics28.mockResolvedValue({
      asOf: '2026-12-24T15:30:00Z',
      strategy: 'firstboard',
      taskId: 101,
      totalCount: 28,
      availableCount: 2,
      missingCount: 26,
      passCount: 2,
      warnCount: 0,
      failCount: 0,
      pillars: [],
      metrics: [],
    })
    const w = mount(TcaCalibratorCard)
    await flushPromises()

    expect(mocks.fetchTcaCalibration).toHaveBeenCalled()
    expect(mocks.fetchLiveTca).toHaveBeenCalled()
    expect(w.text()).toContain('延迟成本')
    expect(w.text()).toContain('盘口滑点')
    expect(w.text()).toContain('漏单机会成本')
    expect(w.text()).toContain('双边税费')
    expect(w.text()).toContain('24.4 bps')
    expect(w.text()).toContain('34.0%')
    expect(w.get('.tca__head [role="status"]').text()).toBe('已校准')
    expect(w.find('[data-testid="live-tca-strip"]').text()).toContain('10/12单')
    expect(w.find('[data-testid="tca-diag-badge"]').text()).toContain('退出过早/回吐过重')
    expect(w.text()).toContain('ADV <2亿')
    expect(w.text()).toContain('2-10亿')
    expect(w.text()).toContain('>10亿')
    expect(w.text()).toContain('高置信')
    expect(w.text()).toContain('2.3t')
    expect(w.text()).toContain('2.5t')

    // 展开 sim/match.go 只读 Diff 预览
    await w.find('[data-testid="tca-diff-toggle"]').trigger('click')
    expect(w.find('[data-testid="tca-diff-preview"]').text()).toContain('SlippageTicks')

    // 点击「重算校准」调用 runTcaCalibration + computeMetrics28
    const calBtn = w.findAll('button').find((b) => b.text().includes('重算校准'))!
    await calBtn.trigger('click')
    await flushPromises()
    expect(mocks.runTcaCalibration).toHaveBeenCalled()
    expect(mocks.computeMetrics28).toHaveBeenCalled()
    expect(w.emitted('metrics28-updated')).toHaveLength(1)
    w.unmount()
  })

  it('模拟成交有 IS 但没有独立证据时，全部和模拟均不显示已校准', async () => {
    const report = makeTcaFixture(0.5)
    report.buckets.forEach((row, index) => {
      row.fillCount = [7, 1, 0][index]
      row.recommendation.calibrated = false
      row.recommendation.confidence = row.fillCount ? 'sim_only_not_evidence' : 'insufficient_samples'
    })
    mocks.fetchTcaCalibration.mockImplementation(async ({ source }) => ({ ...report, source }))
    const w = mount(TcaCalibratorCard)
    await flushPromises()
    expect(w.get('.is-box__total-v').text()).toContain('bps')
    expect(w.get('.tca__head [role="status"]').text()).toBe('待实盘样本')
    expect(w.find('.tca__head .nt-badge--success').exists()).toBe(false)
    await w.findAll('.nd-seg__btn').find((b) => b.text() === '模拟')!.trigger('click')
    await flushPromises()
    expect(w.get('.tca__head [role="status"]').text()).toBe('仅模拟')
    expect(w.text()).not.toContain('已校准')
    w.unmount()
  })

  it('显式数据源决定实时账本，全部恢复工作区账本，切换时清除上一来源的值', async () => {
    mocks.fetchTcaCalibration.mockImplementation(async ({ source }) => ({ ...makeTcaFixture(0.5), source }))
    mocks.fetchLiveTca.mockImplementation(async ({ account }) => ({
      account, totalOrders: 12, validOrders: 10, totalIsBps: account === 'LIVE' ? 17 : 6,
    }))
    const w = mount(TcaCalibratorCard)
    await flushPromises()
    const select = async (label: string, book: string, total: string) => {
      await w.findAll('.nd-seg__btn').find((b) => b.text() === label)!.trigger('click')
      expect(w.find('[data-testid="live-tca-strip"]').exists()).toBe(false)
      await flushPromises()
      expect(mocks.fetchLiveTca).toHaveBeenLastCalledWith({ account: book }, expect.anything())
      expect(w.get('[data-testid="live-tca-strip"]').text()).toContain(book)
      expect(w.get('.is-box__total-v').text()).toBe(total)
    }
    await select('实盘', 'LIVE', '17.0 bps')
    await w.get('[data-testid="tca-diff-toggle"]').trigger('click')
    expect(w.get('.diff-box__pre').text()).toContain('source=live book=LIVE')
    await w.setProps({ book: 'LIVE' })
    await flushPromises()
    await select('模拟', 'SIM', '24.4 bps')
    await select('全部', 'LIVE', '24.4 bps')
    w.unmount()
  })

  it('拒绝错误账本和错误来源回包，不能用 SIM 统计或旧报告填充实盘卡片', async () => {
    mocks.fetchTcaCalibration.mockResolvedValue(makeTcaFixture(0.5))
    const w = mount(TcaCalibratorCard)
    await flushPromises()
    await w.findAll('.nd-seg__btn').find((b) => b.text() === '实盘')!.trigger('click')
    await flushPromises()
    expect(w.find('[data-testid="live-tca-strip"]').exists()).toBe(false)
    expect(w.get('.is-box__total-v').text()).not.toContain('bps')
    expect(w.get('[role="alert"]').text()).toContain('来源不匹配')
    expect(w.find('[data-testid="tca-diff-toggle"]').exists()).toBe(false)
    w.unmount()
  })

  it('ExitEff >= 40% 时不误报「退出过早/回吐过重」诊断徽标', async () => {
    mocks.fetchTcaCalibration.mockResolvedValue(makeTcaFixture(0.62))
    const w = mount(TcaCalibratorCard)
    await flushPromises()

    expect(w.text()).toContain('62.0%')
    expect(w.text()).not.toContain('退出过早/回吐过重')
    w.unmount()
  })

  it('后端 2001 离线时立即收敛至结构化离线空态（离线待同步 + 手动重试 + —），零旋转加载', async () => {
    mocks.fetchTcaCalibration.mockRejectedValue(new TypeError('Failed to fetch'))
    const w = mount(TcaCalibratorCard)
    await flushPromises()

    expect(w.text()).toContain('离线待同步')
    expect(w.text()).toContain('手动重试')
    expect(w.text()).toContain('—')
    expect(w.find('.nt-empty-box__spin').exists()).toBe(false)
    w.unmount()
  })

  it('精准匹配 Go 后端真实分桶键 (adv_lt_2e8 / adv_2e8_10e8 / adv_gt_10e8 / adv_unknown) 与空格标签，零幽灵空行与重复行', async () => {
    const fx = makeTcaFixture(0.58)
    fx.buckets = [
      { ...fx.buckets[0], bucket: 'adv_lt_2e8', label: 'ADV < 2亿' },
      { ...fx.buckets[1], bucket: 'adv_2e8_10e8', label: '2-10亿' },
      { ...fx.buckets[2], bucket: 'adv_gt_10e8', label: '> 10亿' },
      {
        ...fx.buckets[0],
        bucket: 'adv_unknown',
        label: 'ADV 缺失',
        fillCount: 4,
        totalIsBps: 18.0,
        recommendation: { ...fx.buckets[0].recommendation, calibrated: false },
      },
    ]
    mocks.fetchTcaCalibration.mockResolvedValue(fx)
    const w = mount(TcaCalibratorCard)
    await flushPromises()

    const rows = w.findAll('.bucket-tbl tbody tr')
    expect(rows).toHaveLength(4)
    expect(w.get('.tca__head [role="status"]').text()).toBe('部分校准')
    expect(rows.map((r) => r.find('.bucket-name').text())).toEqual(['ADV < 2亿', '2-10亿', '> 10亿', 'ADV 缺失'])
    expect(rows[0].text()).toContain('36.2 bps')
    expect(rows[2].text()).toContain('13.3 bps')
    w.unmount()
  })

  it('excursion.basis === "pnl" 时以人民币金额格式化 MFE / MAE / 回吐，绝不乘 100 拼成百分比', async () => {
    const fx = makeTcaFixture(0.35)
    fx.excursion = {
      ...fx.excursion,
      basis: 'pnl',
      avgMfe: 6800,
      avgMae: -2400,
      avgGiveback: 3200,
      edgeRatio: 2.83,
    }
    mocks.fetchTcaCalibration.mockResolvedValue(fx)
    const w = mount(TcaCalibratorCard)
    await flushPromises()

    expect(w.text()).toContain('+¥6,800.00')
    expect(w.text()).toContain('-¥2,400.00')
    expect(w.text()).toContain('¥3,200.00')
    expect(w.text()).not.toContain('680000')
    expect(w.text()).toContain('退出过早/回吐过重')
    w.unmount()
  })
})

describe('V2-3C · LiveArenaBoard 离线守卫零旋转加载', () => {
  beforeEach(() => {
    resetReachabilityState()
    setActivePinia(createPinia())
    vi.resetAllMocks()
  })

  it('后端离线时渲染结构化 .nt-offline-state 空态，无 .nt-empty-box__spin 旋转圈', async () => {
    mocks.getArenaLeaderboard.mockRejectedValue(new TypeError('Failed to fetch'))
    const w = mount(LiveArenaBoard, {
      global: { stubs: { NtEChart: true, Teleport: true } },
    })
    await flushPromises()

    expect(w.find('.nt-offline-state').exists()).toBe(true)
    expect(w.text()).toContain('离线待同步')
    expect(w.text()).toContain('手动重试')
    expect(w.find('.nt-empty-box__spin').exists()).toBe(false)
    w.unmount()
  })
})

describe('V2-3C · RegimeMatrixCard 独立对称 Bento 卡片与离线态', () => {
  it('正常渲染 5 态 Regime 热力矩阵卡片并计算最优/最弱周期', () => {
    const snap = buildInstitutionalSnapshot({
      rawReport: {
        report: {
          regime_matrix: {
            by_stage: [
              { stage: 'recover', days: 12, total_return: 0.085, avg_return: 0.007, win_rate: 0.67, sharpe: 2.1, max_drawdown: -0.02 },
              { stage: 'fade', days: 8, total_return: -0.032, avg_return: -0.004, win_rate: 0.38, sharpe: -0.9, max_drawdown: -0.045 },
            ],
          },
        },
      },
    })
    const w = mount(RegimeMatrixCard, {
      props: { cells: snap.regimeMatrix, layout: 'card', offline: false },
    })

    expect(w.text()).toContain('5 态 Regime 热力矩阵')
    expect(w.text()).toContain('覆盖 2/5')
    expect(w.text()).toContain('20 日')
    expect(w.text()).toContain('修复 +8.5%')
    expect(w.text()).toContain('退潮 -3.2%')
    w.unmount()
  })

  it('离线且无样本时呈现结构化离线空态与 — 占位（严守 没取到 ≠ 0）', () => {
    const snap = buildInstitutionalSnapshot({})
    const w = mount(RegimeMatrixCard, {
      props: { cells: snap.regimeMatrix, layout: 'card', offline: true },
    })

    expect(w.text()).toContain('离线待同步')
    expect(w.text()).toContain('—')
    w.unmount()
  })
})
