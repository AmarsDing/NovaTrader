import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import type { DataSource, SourceCatalog } from '@/api/datahub'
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
vi.mock('@/api/http', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/http')>()
  return {
    ...actual,
    request: mocks.request,
  }
})

import LiveArenaBoard from '../LiveArenaBoard.vue'
import OverrideAlphaCard from '../OverrideAlphaCard.vue'
import WhatIfSandbox from '../WhatIfSandbox.vue'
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

    const decBtn = w.findAll('button.dec-link').find((b) => b.text() === 'D#901')
    expect(decBtn).toBeTruthy()
    await decBtn!.trigger('click')
    await flushPromises()
    expect(mocks.request).toHaveBeenCalledWith('/api/brain/reasoning', { query: { decision_id: 901 } })
    expect(mocks.brainReasoning).not.toHaveBeenCalledWith(901)
    expect(w.text()).toContain('AI 决策快照 #901')
    expect(w.text()).toContain('1.6T 订单催化')
    // 未绑定 inspect-symbol 监听器时隐藏「查看盘口与风控」按钮，防止死按钮
    expect(w.text()).not.toContain('查看盘口与风控')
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
