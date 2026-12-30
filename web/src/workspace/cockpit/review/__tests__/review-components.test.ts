import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import type { MonteCarloSummary } from '@/api/backtest'
import type { DataSource, SourceCatalog } from '@/api/datahub'
import type { JournalTrip } from '@/api/journal'
import type { OpsReadiness } from '@/api/ops'

const mocks = vi.hoisted(() => ({
  getArenaLeaderboard: vi.fn(),
  getArenaEntryDetail: vi.fn(),
  runWhatIf: vi.fn(),
  getOverrideAlpha: vi.fn(),
  listPositions: vi.fn(),
  getAccount: vi.fn(),
  brainReasoning: vi.fn(),
  getSignal: vi.fn(),
  request: vi.fn(),
  getJournal: vi.fn(),
  saveTradeTags: vi.fn(),
  getLadder: vi.fn(),
  getEmotionPath: vi.fn(),
  listLimits: vi.fn(),
  getIntradayAlerts: vi.fn(),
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
vi.mock('@/api/brain', () => ({
  brainReasoning: mocks.brainReasoning,
}))
vi.mock('@/api/strategy', () => ({
  getSignal: mocks.getSignal,
}))
vi.mock('@/api/journal', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/journal')>()
  return {
    ...actual,
    getJournal: mocks.getJournal,
    saveTradeTags: mocks.saveTradeTags,
  }
})
vi.mock('@/api/market', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/market')>()
  return {
    ...actual,
    getLadder: mocks.getLadder,
    getEmotionPath: mocks.getEmotionPath,
    listLimits: mocks.listLimits,
    getIntradayAlerts: mocks.getIntradayAlerts,
  }
})
vi.mock('@/api/http', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/http')>()
  return {
    ...actual,
    request: mocks.request,
  }
})

import { ApiError } from '@/api/http'
import { attributePnl } from '@/view/journal-view'
import ReviewJournal from '../../ReviewJournal.vue'
import ReviewReplay from '../../ReviewReplay.vue'
import BrinsonAttributionCard from '../BrinsonAttributionCard.vue'
import LiveArenaBoard from '../LiveArenaBoard.vue'
import OverrideAlphaCard from '../OverrideAlphaCard.vue'
import WalkForwardCockpitCard from '../WalkForwardCockpitCard.vue'
import WhatIfSandbox from '../WhatIfSandbox.vue'
import {
  buildPostTradeWaterfall,
  computeBenchmarkRelative,
  computeBrinsonAttribution,
  type WalkForwardSummary,
} from '../review-metrics'
import NtPipelineTopology from '@/viz/NtPipelineTopology.vue'
import { resetReachabilityState } from '@/utils/offline-guard'

describe('W4-E · LiveArenaBoard 两级钻取与 20 日 SIM 准入进度', () => {
  beforeEach(() => {
    resetReachabilityState()
    setActivePinia(createPinia())
    vi.resetAllMocks()
    mocks.getArenaLeaderboard.mockResolvedValue({
      asOf: '2026-12-24T07:00:00Z',
      requiredDays: 20,
      paperDays: 14,
      entries: [
        {
          id: 'strategy:firstboard',
          kind: 'strategy',
          name: 'firstboard',
          title: '首板弱转强',
          rank: 1,
          totalReturn: 0.245,
          annualReturn: 0.62,
          sharpe: 2.31,
          calmar: 4.1,
          maxDrawdown: 0.062,
          winRate: 0.64,
          avgReturnT1: null,
          avgReturnT5: null,
          tradeCount: 38,
          simAdmission: {
            completedDays: 14,
            requiredDays: 20,
            progressPct: 70,
            ready: false,
            stage: 'S3_SIM_IN_PROGRESS',
            blockers: ['模拟盘进度 14/20 交易日'],
          },
          latestDecisionId: 901,
          updatedAt: '2026-12-24T07:00:00Z',
        },
      ],
    })
    mocks.getArenaEntryDetail.mockResolvedValue({
      entry: {
        id: 'strategy:firstboard',
        kind: 'strategy',
        name: 'firstboard',
        title: '首板弱转强',
        rank: 1,
        totalReturn: 0.245,
        annualReturn: 0.62,
        sharpe: 2.31,
        calmar: 4.1,
        maxDrawdown: 0.062,
        winRate: 0.64,
        avgReturnT1: null,
        avgReturnT5: null,
        tradeCount: 38,
        simAdmission: {
          completedDays: 14,
          requiredDays: 20,
          progressPct: 70,
          ready: false,
          stage: 'S3_SIM_IN_PROGRESS',
          blockers: ['模拟盘进度 14/20 交易日'],
        },
        latestDecisionId: 901,
        updatedAt: '2026-12-24T07:00:00Z',
      },
      admissionItems: [
        { code: 'paper_days', label: '连续 20 交易日', status: 'fail', passed: false, actual: '14', required: '20', detail: '' },
      ],
      curve: [
        { date: '2026-12-22', equity: 100000, cumReturn: 0 },
        { date: '2026-12-23', equity: 103200, cumReturn: 0.032 },
      ],
      horizonStats: [],
      records: [
        {
          decisionId: 901,
          signalId: 42,
          symbol: '300308.SZ',
          side: 'buy',
          decidedAt: '2026-12-23T09:35:00+08:00',
          score: 88.5,
          refPrice: 148.2,
          retT1: 0.042,
          retT3: null,
          retT5: 0.095,
          pnl: 0.065,
          reason: '弱转强封板共振',
          status: 'closed',
        },
      ],
    })
    mocks.request.mockResolvedValue({
      found: true,
      decision_id: 901,
      trace_id: 'trace-abc123456',
      excerpt: '多头逻辑官：1.6T 订单催化；空头证伪官：注意高位换手风险',
      latency_ms: 320,
      tier: 'deep',
      model: 'qwen-122b',
      task: 'analyze',
      created_at: '2026-12-23T09:34:00+08:00',
    })
    mocks.brainReasoning.mockResolvedValue({
      found: true,
      decisionId: 901,
      traceId: 'trace-abc123456',
      excerpt: '多头逻辑官：1.6T 订单催化；空头证伪官：注意高位换手风险',
      latencyMs: 320,
      tier: 'deep',
      model: 'qwen-122b',
      task: 'analyze',
      createdAt: '2026-12-23T09:34:00+08:00',
    })
    mocks.getSignal.mockResolvedValue({ id: 42, symbol: '300308.SZ' })
  })

  it('渲染排行榜、20 日 SIM 进度条，点击 decision_id 按 decision_id 参数查询 AI 决策快照弹窗', async () => {
    const w = mount(LiveArenaBoard, {
      global: { stubs: { NtEChart: true, Teleport: true } },
    })
    await flushPromises()
    expect(w.text()).toContain('首板弱转强')
    expect(w.text()).toContain('14/20d')
    expect(w.text()).toContain('D#901')
    const scope = w.get('.arena__scope-meta')
    expect(scope.text()).toContain('策略独立曲线')
    expect(scope.text()).toContain('策略指标 · 回测')
    expect(scope.text()).toContain('模型曲线与指标 · 影子信号')

    const decBtn = w.findAll('button.dec-link').find((b) => b.text() === 'D#901')
    expect(decBtn).toBeTruthy()
    await decBtn!.trigger('click')
    await flushPromises()
    expect(mocks.request).toHaveBeenCalledWith('/api/brain/reasoning', { query: { decision_id: 901 } })
    expect(mocks.brainReasoning).not.toHaveBeenCalledWith(901)
    expect(w.text()).toContain('AI 决策快照 #901')
    expect(w.text()).toContain('1.6T 订单催化')
    // 结构化 4D AI 评分矩阵与 M08 R01–R19 / HITL / Regime 决策上下文均已渲染（缺席显 —）
    expect(w.find('[data-testid="snapshot-4d-grid"]').exists()).toBe(true)
    expect(w.find('[data-testid="snapshot-context-grid"]').exists()).toBe(true)
    // 未绑定 inspect-symbol 监听器时隐藏「查看盘口与风控」按钮，防止死按钮
    expect(w.text()).not.toContain('查看盘口与风控')
    w.unmount()
  })

  it('openLatestDecision 复用已加载真实钻取记录（不将 entry.kind 冒充 side），并对齐预加载 6 条曲线', async () => {
    const sixEntries = Array.from({ length: 6 }, (_, i) => ({
      id: `strategy:s${i + 1}`,
      kind: 'strategy',
      name: `s${i + 1}`,
      title: `策略 ${i + 1}`,
      rank: i + 1,
      totalReturn: 0.1 + i * 0.01,
      annualReturn: 0.2,
      sharpe: 1.5,
      calmar: 2.0,
      maxDrawdown: 0.05,
      winRate: 0.58,
      avgReturnT1: null,
      avgReturnT5: null,
      tradeCount: 20,
      simAdmission: { completedDays: 10, requiredDays: 20, progressPct: 50, ready: false, stage: 'S3', blockers: [] },
      latestDecisionId: 901 + i,
      updatedAt: '2026-12-24T07:00:00Z',
    }))
    mocks.getArenaLeaderboard.mockResolvedValue({ asOf: '', requiredDays: 20, paperDays: 10, entries: sixEntries })
    mocks.getArenaEntryDetail.mockImplementation(async (id: string) => ({
      entry: sixEntries.find((e) => e.id === id) || sixEntries[0],
      admissionItems: [],
      curve: [{ date: '2026-12-23', equity: 101000, cumReturn: 0.01 }],
      horizonStats: [],
      records: [
        {
          decisionId: 901,
          signalId: 42,
          symbol: '300308.SZ',
          side: 'buy',
          decidedAt: '2026-12-23T09:35:00+08:00',
          score: 88.5,
          refPrice: 148.2,
          retT1: 0.042,
          retT3: null,
          retT5: 0.095,
          pnl: 0.065,
          reason: '弱转强封板共振 R05',
          status: 'closed',
        },
      ],
    }))
    const w = mount(LiveArenaBoard, { global: { stubs: { NtEChart: true, Teleport: true } } })
    await flushPromises()
    // 严格预加载前 6 条曲线（与 chartOption.slice(0, 6) 对齐）
    expect(mocks.getArenaEntryDetail).toHaveBeenCalledTimes(6)

    const latestBtn = w.findAll('button.dec-link').find((b) => b.text() === '#901')!
    await latestBtn.trigger('click')
    await flushPromises()
    // 命中真实记录：显示「买入」而非 'strategy'，并解析出 M08 规则 R05
    expect(w.text()).toContain('买入')
    expect(w.text()).toContain('R05')
    w.unmount()
  })
})

describe('W4-E · OverrideAlphaCard 四象限归因', () => {
  beforeEach(() => {
    resetReachabilityState()
    vi.resetAllMocks()
    mocks.getOverrideAlpha.mockResolvedValue({
      totalOverrides: 12,
      evaluatedSamples: 10,
      pendingSamples: 2,
      meanOverrideAlphaT5: 0.015,
      cumulativeAlphaT5: 0.15,
      winRateT5: 0.7,
      quadrants: { goodVeto: 4, missedWinner: 1, goodApprove: 3, badApprove: 2 },
      byReasonCode: [{ reasonCode: 'crowd_risk', count: 5, evaluatedCount: 4, meanAlphaT5: 0.022, positiveAlphaCount: 3 }],
      entries: [],
    })
  })

  it('完整渲染四象限计数与归因码汇总', async () => {
    const w = mount(OverrideAlphaCard)
    await flushPromises()
    expect(mocks.getOverrideAlpha).toHaveBeenCalledWith({ targetType: undefined, limit: 50 })
    expect(w.get('.oa__scope-meta').text()).toBe('全账本 · 最近 50 条')
    await w.setProps({ book: 'LIVE', windowDays: 20 })
    await flushPromises()
    expect(w.get('.oa__scope-meta').text()).toBe('全账本 · 最近 50 条')
    expect(w.text()).toContain('有效否决 · Veto Alpha')
    expect(w.text()).toContain('错失牛股 · Missed Gain')
    expect(w.text()).toContain('人机双赢 · Dual-Win')
    expect(w.text()).toContain('放行失误 · Unblocked Loss')
    expect(w.text()).toContain('+1.50%')
    expect(w.text()).toContain('crowd_risk')
    w.unmount()
  })
})

describe('W4-E · WhatIfSandbox 交互压力推演与离线降级', () => {
  beforeEach(() => {
    resetReachabilityState()
    setActivePinia(createPinia())
    vi.resetAllMocks()
    mocks.listPositions.mockResolvedValue([
      { symbol: '688981.SH', quantity: 500, available: 500, avgCost: 85, lastPrice: 90 },
    ])
    mocks.getAccount.mockResolvedValue({
      account: 'SIM',
      cash: 100000,
      equity: 145000,
      realized: 0,
      unrealized: 2500,
      dayPnl: 0,
      paperDays: 10,
      openHalted: false,
      haltReason: '',
    })
  })

  it('后端 /api/backtest/what-if 离线时自动降级本地确定性预演并显式标注「本地预演」', async () => {
    mocks.runWhatIf.mockRejectedValue(new Error('network offline'))
    const w = mount(WhatIfSandbox)
    await flushPromises()
    expect(mocks.runWhatIf).toHaveBeenCalled()
    expect(w.text()).toContain('本地预演')
    expect(w.text()).toContain('688981')

    // 点击「科技出口管制」预设按钮触发重新演算
    const techBtn = w.findAll('button.preset-btn').find((b) => b.text() === '科技出口管制')
    expect(techBtn).toBeTruthy()
    await techBtn!.trigger('click')
    await flushPromises()
    expect(techBtn!.attributes('aria-pressed')).toBe('true')
    w.unmount()
  })

  it('403 回执在空仓和演练组合中均可见，重试成功后解除提示', async () => {
    const reason = '当前账号仍是公开的默认口令，请先在「访问与安全」修改口令再操作'
    mocks.listPositions.mockResolvedValue([])
    mocks.runWhatIf.mockRejectedValue(new ApiError(reason, 403))
    const w = mount(WhatIfSandbox)
    await flushPromises()
    expect(w.get('[role="alert"]').text()).toContain(reason)
    expect(w.text()).toContain('无持仓样本')
    await w.get('[role="switch"]').trigger('click')
    await flushPromises()
    expect(w.get('[role="alert"]').text()).toContain('HTTP 403')
    expect(w.get('[role="alert"]').text()).toContain(reason)
    expect(w.text()).toContain('本地预演')
    expect(w.text()).toContain('688981')
    expect(w.text()).not.toContain('离线降级')
    mocks.runWhatIf.mockResolvedValue({ positions: [], recommendations: [], note: '服务端演算完成' })
    await w.findAll('button').find((b) => b.text() === '演算压力')!.trigger('click')
    await flushPromises()
    expect(w.text()).toContain('服务端演算完成')
    expect(w.text()).not.toContain(reason)
    expect(w.find('[role="alert"]').exists()).toBe(false)
    w.unmount()
  })

  it('后端在线返回 degraded=true（如空持仓）时标注「样本缺省/降级」而非「本地预演」', async () => {
    mocks.listPositions.mockResolvedValue([])
    mocks.runWhatIf.mockResolvedValue({
      scenarioName: '空仓情景',
      asOf: '2026-12-24T07:00:00Z',
      book: 'paper',
      positionsCount: 0,
      degraded: true,
      note: '无持仓样本',
      baseEquity: null,
      stressedEquity: null,
      totalMarketValue: null,
      estimatedPnl: null,
      portfolioDrawdownPct: null,
      limitDownLockedCount: 0,
      suggestedR17Tier: 'normal',
      recommendations: [],
      positions: [],
    })
    const w = mount(WhatIfSandbox)
    await flushPromises()
    expect(w.text()).toContain('样本缺省/降级')
    expect(w.text()).not.toContain('本地预演')
    w.unmount()
  })
})

describe('W4-E · NtPipelineTopology 全量渲染与真实 /api/ops/readiness 探针', () => {
  function makeLargeFixture(): { catalog: SourceCatalog; sources: DataSource[] } {
    const srcIds = Array.from({ length: 10 }, (_, i) => `src_${i + 1}`)
    const domNames = [
      'security', 'snapshot', 'quote', 'daily_bar', 'adj_factor', 'minute_bar',
      'limit_pool', 'sector', 'money_flow', 'lhb', 'news', 'announcement',
    ]
    return {
      catalog: {
        version: 1,
        generatedAt: '',
        servicesNote: '',
        sources: srcIds.map((id) => ({
          id,
          registered: true,
          domains: [domNames[0]],
          feeTier: 'free',
          feeNote: '',
          official: false,
          requires: 'none',
          via: 'go_direct',
          notes: '',
          riskNote: '',
        })),
        domains: domNames.map((name, i) => ({
          name,
          defaultChain: [srcIds[i % srcIds.length]],
          candidates: [srcIds[i % srcIds.length]],
        })),
      },
      sources: srcIds.map((id) => ({
        id: `${id}:quote`,
        name: id,
        kind: 'quote',
        domain: 'quote',
        enabled: true,
        status: 'closed',
        detail: '',
        successRate: 1,
        latencyMs: 42,
        lastAt: '2026-12-24T09:30:00+08:00',
      })),
    }
  }

  it('彻底移除 slice(0,6) / slice(0,5) 截断：全部 10 个源与 12 个数据域均完整渲染', () => {
    const { catalog, sources } = makeLargeFixture()
    const w = mount(NtPipelineTopology, { props: { catalog, sources } })
    expect(w.text()).toContain('src_1')
    expect(w.text()).toContain('src_10')
    expect(w.text()).toContain('源 10/10 · 域 12/12')
    w.unmount()
  })

  it('未接入 readiness 探针时消费层引擎诚实显示 unknown（绝不硬编码 ok）', () => {
    const { catalog, sources } = makeLargeFixture()
    const w = mount(NtPipelineTopology, { props: { catalog, sources, readiness: null } })
    const engines = w.findAll('[data-engine-status]')
    expect(engines).toHaveLength(3)
    for (const node of engines) {
      expect(node.attributes('data-engine-status')).toBe('unknown')
    }
    w.unmount()
  })

  it('接入真实 /api/ops/readiness 后消费层引擎准确映射 ok / warn / down 态', async () => {
    const { catalog, sources } = makeLargeFixture()
    const readiness: OpsReadiness = {
      asOf: '2026-12-24T07:00:00Z',
      ready: false,
      gates: [
        { gate: 'datahub_sources', state: 'ok' },
        { gate: 'llm_config', state: 'warn', severity: 'warn', why: '部分模型档熔断' },
        { gate: 'risk_engine', state: 'down', severity: 'danger', why: 'risk 服务无响应' },
        { gate: 'risk_killswitch', state: 'unknown', severity: 'warn', why: '状态未知' },
      ],
      blockers: [],
    }
    const w = mount(NtPipelineTopology, { props: { catalog, sources, readiness } })
    const statuses = w.findAll('[data-engine-status]').map((n) => n.attributes('data-engine-status'))
    expect(statuses).toEqual(['ok', 'warn', 'down'])
    // 键盘无障碍：交互节点具备 tabindex=0、role=button，且响应 Enter 聚焦
    const firstNode = w.find('g.node--interactive')
    expect(firstNode.attributes('tabindex')).toBe('0')
    expect(firstNode.attributes('role')).toBe('button')
    await firstNode.trigger('keydown', { key: 'Enter' })
    expect(firstNode.attributes('aria-pressed')).toBe('true')
    w.unmount()
  })
})

describe('W3-T2 回归锁定：复盘基准对齐 / 瀑布残差对平 / slippage<=-1 守卫 / 回放与快照触发 / Monte Carlo 渲染', () => {
  beforeEach(() => {
    resetReachabilityState()
    setActivePinia(createPinia())
    vi.resetAllMocks()
  })

  it('computeBenchmarkRelative 严格锚定相同首末对齐交易日，杜绝跨窗收益错配并诚实处理样本不足', () => {
    const navDays = [
      { date: '2026-12-01', equity: 100000, ret: null },
      { date: '2026-12-02', equity: 105000, ret: 0.05 },
      { date: '2026-12-03', equity: 102000, ret: -0.028571 },
      { date: '2026-12-04', equity: 104040, ret: 0.02 },
      { date: '2026-12-05', equity: 105080.4, ret: 0.01 },
      { date: '2026-12-06', equity: 104029.6, ret: -0.01 },
      { date: '2026-12-07', equity: 107150.49, ret: 0.03 },
      { date: '2026-12-08', equity: 109293.5, ret: 0.02 },
      { date: '2026-12-09', equity: 112000, ret: 0.02476 },
      { date: '2026-12-10', equity: 115000, ret: 0.02679 },
    ]
    // 基准 K 线仅覆盖 12-03 ~ 12-08（外加一条非重叠 12-11）
    const benchBars = [
      { time: '2026-12-03T15:00:00+08:00', close: 3800 },
      { time: '2026-12-04T15:00:00+08:00', close: 3838 },
      { time: '2026-12-05T15:00:00+08:00', close: 3818.81 },
      { time: '2026-12-06T15:00:00+08:00', close: 3780.62 },
      { time: '2026-12-07T15:00:00+08:00', close: 3856.23 },
      { time: '2026-12-08T15:00:00+08:00', close: 3894.79 },
      { time: '2026-12-11T15:00:00+08:00', close: 4000 },
    ]

    const res = computeBenchmarkRelative(navDays, benchBars, '000300.SH')
    expect(res.alignedDays).toBe(6)
    expect(res.alignedStartDate).toBe('2026-12-03')
    expect(res.alignedEndDate).toBe('2026-12-08')

    // 组合收益必须锚定对齐首末日（12-03 -> 12-08），绝非全窗 12-01 -> 12-10
    const expectedPort = 109293.5 / 102000 - 1
    const expectedBench = 3894.79 / 3800 - 1
    expect(res.portfolioReturn).toBeCloseTo(expectedPort, 8)
    expect(res.benchmarkReturn).toBeCloseTo(expectedBench, 8)
    expect(res.excessAlpha).toBeCloseTo(expectedPort - expectedBench, 8)
    expect(res.trackingError).not.toBeNull()
    expect(res.informationRatio).not.toBeNull()
    expect(res.beta).not.toBeNull()

    // 非重叠日期基准点为 null，首个对齐日基准精确重锚至组合净值 102000
    expect(res.alignedCurve[0]!.benchmark).toBeNull()
    expect(res.alignedCurve[1]!.benchmark).toBeNull()
    expect(res.alignedCurve[2]!.benchmark).toBeCloseTo(102000, 6)
    expect(res.alignedCurve[8]!.benchmark).toBeNull()

    // 对齐日不足 2 天时不伪造 0
    const thin = computeBenchmarkRelative(navDays.slice(0, 2), benchBars, '000300.SH')
    expect(thin.alignedDays).toBe(0)
    expect(thin.benchmarkReturn).toBeNull()
    expect(thin.excessAlpha).toBeNull()
  })

  it('Brinson 恒等式与盘后 P&L 归因瀑布 Residual 残差严格对平（组件之和 + Residual === 净收益）', () => {
    const brinson = computeBrinsonAttribution([
      { sector: '半导体', portfolioWeight: 0.6, benchmarkWeight: 0.3, portfolioReturn: 0.08, benchmarkReturn: 0.05 },
      { sector: '银行', portfolioWeight: 0.4, benchmarkWeight: 0.7, portfolioReturn: 0.01, benchmarkReturn: 0.02 },
    ])
    expect(brinson.hasBenchmarkWeights).toBe(true)
    expect(
      (brinson.totalAllocation ?? 0) + (brinson.totalSelection ?? 0) + (brinson.totalInteraction ?? 0),
    ).toBeCloseTo(brinson.activeReturn ?? 0, 10)

    const waterfall = buildPostTradeWaterfall({
      brinson,
      tca: {
        asOf: '2026-12-24T07:00:00Z',
        strategy: 'firstboard',
        taskId: 1,
        source: 'all',
        degraded: false,
        note: '',
        fillRate: 0.9,
        delayBps: 4,
        slippageBps: 12,
        opportunityBps: 3,
        feesBps: 8,
        totalIsBps: 27,
        diagnosticTags: [],
        buckets: [],
        matchRuleByBucket: {},
        excursion: {
          sampleCount: 20,
          skippedCount: 0,
          basis: 'return',
          avgMfe: 0.05,
          medianMfe: 0.048,
          avgMae: -0.02,
          medianMae: -0.018,
          avgExitEfficiency: 0.6,
          medianExitEfficiency: 0.58,
          avgGiveback: 0.02,
          edgeRatio: 2.5,
          diagnosticTags: [],
        },
      },
      overrideAlpha: {
        totalOverrides: 5,
        evaluatedSamples: 5,
        pendingSamples: 0,
        meanOverrideAlphaT5: 0.004,
        cumulativeAlphaT5: 0.02,
        winRateT5: 0.6,
        quadrants: { goodVeto: 2, missedWinner: 1, goodApprove: 1, badApprove: 1 },
        byReasonCode: [],
        entries: [],
      },
    })

    const netStep = waterfall.find((s) => s.category === 'net')!
    const residualStep = waterfall.find((s) => s.category === 'residual')!
    expect(netStep.status).toBe('ok')
    expect(residualStep.status).toBe('ok')
    const sumOfParts = waterfall
      .filter((s) => s.category !== 'net' && s.status === 'ok' && !s.memo)
      .reduce((acc, s) => acc + (s.value ?? 0), 0)
    expect(sumOfParts).toBeCloseTo(netStep.value!, 10)
    // 配置+选股+交互已等于主动收益；TCA 与干预 Alpha 分母不同，只列参考，不再挤出一个假残差。
    expect(residualStep.value).toBeCloseTo(0, 10)
    expect(waterfall.filter((s) => s.memo).map((s) => s.key)).toEqual(['tca_slippage', 'tca_fees', 'hitl_override'])

    // 全部组件缺失时残差与净收益均为 missing（null），绝不伪造 0
    const emptyWf = buildPostTradeWaterfall({})
    expect(emptyWf.find((s) => s.category === 'residual')?.value).toBeNull()
    expect(emptyWf.find((s) => s.category === 'net')?.value).toBeNull()

    // BrinsonAttributionCard 完整渲染 Residual 残差行与净收益行
    const w = mount(BrinsonAttributionCard, {
      props: { brinson, waterfall },
    })
    expect(w.find('.wf-row--residual').exists()).toBe(true)
    expect(w.find('.wf-row--net').exists()).toBe(true)
    w.unmount()
  })

  it('attributePnl 严守 slippage <= -1 非法分母守卫：归入 manual，杜绝 Infinity / NaN 污染', () => {
    const baseTrip: JournalTrip = {
      symbol: '300308.SZ',
      strategy: 'firstboard',
      signalId: '42',
      status: 'closed',
      openAt: '2026-12-20T09:35:00+08:00',
      closeAt: '2026-12-21T10:00:00+08:00',
      qty: 100,
      avgEntry: 10.1,
      avgExit: 11.0,
      fees: 5,
      pnl: 85,
      pnlPct: 0.084,
      holdDays: 1,
      mfe: 0.1,
      mae: -0.01,
      approx: false,
      r: 2.0,
      exitEff: 0.8,
      slippage: 0.01,
      delaySec: 12,
      session: 'morning',
      holdBand: '1d',
      board: 'chinext',
      tags: ['光模块'],
      key: '300308.SZ@2026-12-20T09:35:00+08:00',
      labels: [],
    }

    const trips: JournalTrip[] = [
      baseTrip, // 合法：sigEntry = 10.1 / 1.01 = 10.0, signal = 100, slippage = -10, fees = -5
      { ...baseTrip, symbol: '600519.SH', slippage: -1, pnl: -200 }, // 边界 -1：若不守卫将除零产生 Infinity
      { ...baseTrip, symbol: '000001.SZ', slippage: -1.5, pnl: 150 }, // 负分母 < -1：必须归入 manual
      { ...baseTrip, symbol: '688981.SH', slippage: Number.NaN, pnl: 50 }, // NaN：必须归入 manual
      { ...baseTrip, symbol: '300750.SZ', slippage: null, pnl: 100 }, // null：手动交易
      { ...baseTrip, symbol: '601318.SH', status: 'open', pnl: 999 }, // 未平仓：不计入
    ]

    const attr = attributePnl(trips)
    expect(attr.trades).toBe(5)
    expect(Number.isFinite(attr.signal)).toBe(true)
    expect(Number.isFinite(attr.slippage)).toBe(true)
    expect(Number.isFinite(attr.fees)).toBe(true)
    expect(Number.isFinite(attr.manual)).toBe(true)
    expect(attr.signal).toBeCloseTo(100, 6)
    expect(attr.slippage).toBeCloseTo(-10, 6)
    expect(attr.fees).toBe(-5)
    expect(attr.manual).toBe(-200 + 150 + 50 + 100)
    expect(attr.signal + attr.slippage + attr.fees + attr.manual).toBeCloseTo(attr.net, 6)
  })

  it('ReviewJournal 与 ReviewReplay 行级「回放」「决策快照」按钮准确拉起对应弹窗并透传标的与信号 ID', async () => {
    const sampleTrip: JournalTrip = {
      symbol: '300308.SZ',
      strategy: 'firstboard',
      signalId: '42',
      status: 'closed',
      openAt: '2026-12-23T09:35:00+08:00',
      closeAt: '2026-12-23T14:30:00+08:00',
      qty: 200,
      avgEntry: 148.0,
      avgExit: 155.0,
      fees: 10,
      pnl: 1390,
      pnlPct: 0.047,
      holdDays: 1,
      mfe: 0.06,
      mae: -0.01,
      approx: false,
      r: 1.8,
      exitEff: 0.78,
      slippage: 0.002,
      delaySec: 15,
      session: 'morning',
      holdBand: '1d',
      board: 'chinext',
      tags: ['算力'],
      key: '300308.SZ@2026-12-23T09:35:00+08:00',
      labels: ['按计划'],
    }

    mocks.getJournal.mockResolvedValue({
      start: '2026-12-01',
      end: '2026-12-24',
      trips: [sampleTrip],
      groups: [],
      execution: { trades: 1, avgSlippage: 0.002, maxSlippage: 0.002, avgDelaySec: 15, worseThanSignal: 1 },
    })

    const replayModalStub = {
      props: ['open', 'trips', 'trades', 'initialFreq'],
      template:
        '<div data-testid="replay-modal-stub" :data-open="String(open)" :data-freq="initialFreq" :data-trips="trips?.length ?? 0" :data-trades="trades?.length ?? 0" />',
    }
    const snapModalStub = {
      props: ['open', 'seed'],
      template:
        '<div data-testid="snap-modal-stub" :data-open="String(open)" :data-symbol="seed?.symbol ?? \'\'" :data-signal="String(seed?.signalId ?? \'\')" />',
    }

    // 1. ReviewJournal 触发回放 & 决策快照
    const wj = mount(ReviewJournal, {
      props: { book: 'SIM', windowDays: 60 },
      global: {
        stubs: {
          TradeReplayModal: replayModalStub,
          DecisionSnapshotModal: snapModalStub,
          NtContextMenu: true,
          NtModal: true,
        },
      },
    })
    await flushPromises()
    await wj.find('[data-testid="journal-replay-btn"]').trigger('click')
    await flushPromises()
    expect(wj.find('[data-testid="replay-modal-stub"]').attributes('data-open')).toBe('true')
    expect(wj.find('[data-testid="replay-modal-stub"]').attributes('data-trips')).toBe('1')
    expect(wj.find('[data-testid="replay-modal-stub"]').attributes('data-freq')).toBe('1d')

    await wj.find('[data-testid="journal-snapshot-btn"]').trigger('click')
    await flushPromises()
    expect(wj.find('[data-testid="snap-modal-stub"]').attributes('data-open')).toBe('true')
    expect(wj.find('[data-testid="snap-modal-stub"]').attributes('data-symbol')).toBe('300308.SZ')
    expect(wj.find('[data-testid="snap-modal-stub"]').attributes('data-signal')).toBe('42')
    wj.unmount()

    // 2. ReviewReplay 触发 5m 日内回放 & 决策快照
    mocks.getLadder.mockResolvedValue({
      days: [{ tradeDate: '2026-12-23', total: [], maxHeight: 3 }],
      total: [],
    })
    mocks.getEmotionPath.mockResolvedValue({
      tradeDate: '2026-12-23',
      points: [
        { time: '2026-12-23T09:35:00+08:00', phase: 'warm', up: 45, down: 3, broken: 6, brokenRate: 0.12, maxHeight: 4 },
        { time: '2026-12-23T14:55:00+08:00', phase: 'hot', up: 68, down: 2, broken: 8, brokenRate: 0.1, maxHeight: 5 },
      ],
    })
    mocks.listLimits.mockResolvedValue([
      {
        symbol: '300308.SZ',
        direction: 'UP',
        status: 'SEALED',
        consecutive: 2,
        firstSealAt: '2026-12-23T09:40:00+08:00',
        lastSealAt: '2026-12-23T09:40:00+08:00',
        lastBreakAt: '',
        openCount: 0,
        sealAmount: 1.2e8,
        limitPrice: 156,
        tradeDate: '2026-12-23',
      },
    ])
    mocks.getIntradayAlerts.mockResolvedValue([])

    const wr = mount(ReviewReplay, {
      props: { book: 'SIM', targetDate: '2026-12-23' },
      global: {
        stubs: {
          TradeReplayModal: replayModalStub,
          DecisionSnapshotModal: snapModalStub,
          NtContextMenu: true,
        },
      },
    })
    await flushPromises()
    await wr.find('[data-testid="replay-row-kline-btn"]').trigger('click')
    await flushPromises()
    expect(wr.find('[data-testid="replay-modal-stub"]').attributes('data-open')).toBe('true')
    expect(wr.find('[data-testid="replay-modal-stub"]').attributes('data-freq')).toBe('5m')

    await wr.find('[data-testid="replay-row-snapshot-btn"]').trigger('click')
    await flushPromises()
    expect(wr.find('[data-testid="snap-modal-stub"]').attributes('data-open')).toBe('true')
    expect(wr.find('[data-testid="snap-modal-stub"]').attributes('data-symbol')).toBe('300308.SZ')
    wr.unmount()
  })

  it('WalkForwardCockpitCard 渲染真实 Monte Carlo 分位数与尾险、Purge/Embargo 警戒及缺失严显 —', () => {
    const summaryNoPe: WalkForwardSummary = {
      taskId: 'wf-1',
      taskName: '首板滚动前推',
      strategy: 'firstboard',
      purgeDays: 0,
      embargoDays: 0,
      windows: [
        {
          fold: 1,
          label: 'F1 (11-01)',
          trainStart: '2026-08-01',
          trainEnd: '2026-10-31',
          testStart: '2026-11-01',
          testEnd: '2026-11-30',
          purgeDays: 0,
          embargoDays: 0,
          isReturn: 0.18,
          oosReturn: 0.14,
          isSharpe: 2.0,
          oosSharpe: 1.6,
          oosMaxDrawdown: 0.05,
          oosRounds: 15,
          robustness: 0.82,
          pbo: 0.18,
          bestParams: { lookback: 20 },
          returnEfficiency: 0.778,
          sharpeEfficiency: 0.8,
        },
      ],
      combinedReturn: 0.14,
      combinedSharpe: 1.6,
      combinedMaxDrawdown: 0.05,
      combinedRounds: 15,
      meanIsReturn: 0.18,
      meanOosReturn: 0.14,
      meanIsSharpe: 2.0,
      meanOosSharpe: 1.6,
      returnEfficiencyRatio: 0.778,
      sharpeEfficiencyRatio: 0.8,
      stitchedDsr: 0.96,
      flags: [],
      hasOosDecay: false,
      paramStability: [],
      stitchedEquity: [],
    }

    const mc: MonteCarloSummary = {
      runs: 1000,
      block: 5,
      method: 'Politis-Romano',
      returnP2_5: -0.11,
      returnP5: -0.085,
      returnP50: 0.142,
      returnP95: 0.368,
      returnP97_5: 0.41,
      drawdownP2_5: 0.02,
      drawdownP5: 0.03,
      drawdownP50: 0.07,
      drawdownP95: 0.11,
      drawdownP97_5: 0.13,
      drawdownP99: 0.16,
      drawdownCVaR95: 0.124,
      lossProb: 0.185,
      ddThreshold: 0.15,
      ddBreach: 0.092,
    }

    const wMc = mount(WalkForwardCockpitCard, {
      props: { summary: summaryNoPe, monteCarlo: mc },
      global: { stubs: { NtEChart: true, NtEquityCurve: true } },
    })
    // Purge=0 / Embargo=0 必须点亮防泄露警戒徽标
    expect(wMc.find('[data-testid="wf-pe-guard"]').exists()).toBe(true)
    const mcBox = wMc.find('[data-testid="wf-monte-carlo"]')
    expect(mcBox.exists()).toBe(true)
    expect(mcBox.text()).toContain('1000 次')
    expect(mcBox.text()).toContain('块长 5')
    expect(mcBox.text()).toContain('Politis-Romano')
    expect(mcBox.text()).toContain('-8.5%')
    expect(mcBox.text()).toContain('+14.2%')
    expect(mcBox.text()).toContain('+36.8%')
    expect(mcBox.text()).toContain('-12.40%')
    expect(mcBox.text()).toContain('18.5%')
    expect(mcBox.text()).toContain('9.2%')
    expect(mcBox.text()).toContain('>15%')
    wMc.unmount()

    // 启用 Purge/Embargo 且 monteCarlo 为 null 时：无警戒徽标，MC 4 格全部严显 NtMissing（—），绝不伪造 0
    const wMiss = mount(WalkForwardCockpitCard, {
      props: {
        summary: { ...summaryNoPe, purgeDays: 5, embargoDays: 3 },
        monteCarlo: null,
      },
      global: { stubs: { NtEChart: true, NtEquityCurve: true } },
    })
    expect(wMiss.find('[data-testid="wf-pe-guard"]').exists()).toBe(false)
    const mcMissBox = wMiss.find('[data-testid="wf-monte-carlo"]')
    expect(mcMissBox.findAll('.nt-missing-inline')).toHaveLength(4)
    expect(mcMissBox.text()).not.toContain('0.0%')
    wMiss.unmount()
  })
})
