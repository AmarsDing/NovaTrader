/**
 * W2-TH 面板专项契约单测：
 * 1. screener 与 limit-ladder 绝不发起裸 subscribe('market')，保持 WS market_filters 收窄；
 * 2. risk-chain 覆盖全量 R01–R19、getRiskLimits / getRejectRecords、自动填 symbol 与 consumePanelParams；
 * 3. alert-rules 消费 consumePanelParams 与 nt:prefill-alert（autoExecute: false）；
 * 4. kb-search 消费 consumePanelParams 触发检索；
 * 5. pool-manager 渲染活跃黑名单表并支持快捷移出；
 * 6. brain-monitor 固定行并行流式看板原地更新（零行数增长/零回流）。
 */
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, describe, expect, it, vi } from 'vitest'

const mock = vi.hoisted(() => ({
  subscribe: vi.fn((_topic: string, _filter?: Record<string, unknown>) => vi.fn()),
  onPush: vi.fn((cb: (msg: { topic: string; data?: unknown }) => void) => {
    mock.pushHandlers.push(cb)
    return vi.fn()
  }),
  pushHandlers: [] as Array<(msg: { topic: string; data?: unknown }) => void>,
  listLimits: vi.fn(),
  getQuote: vi.fn(),
  getBars: vi.fn(),
  getFactors: vi.fn(),
  fetchSecurityBasics: vi.fn(),
  getSentimentDetail: vi.fn(),
  getLadder: vi.fn(),
  getLimitPremium: vi.fn(),
  getEmotionPath: vi.fn(),
  listSignals: vi.fn(),
  fetchAuctionBoard: vi.fn(),
  fetchSectorRoles: vi.fn(),
  fetchEtfRotation: vi.fn(),
  getRiskLimits: vi.fn(),
  getRejectRecords: vi.fn(),
  getRejectTrend: vi.fn(),
  getRiskState: vi.fn(),
  checkOrder: vi.fn(),
  listAlertRules: vi.fn(),
  createAlertRule: vi.fn(),
  searchKb: vi.fn(),
  listDocuments: vi.fn(),
  listCandidates: vi.fn(),
  addBlacklist: vi.fn(),
  removeBlacklist: vi.fn(),
  getOpsReadiness: vi.fn(),
  brainUsage: vi.fn(),
  analyzeBrain: vi.fn(),
  openPanel: vi.fn(),
}))

vi.mock('@/ws/hub', () => ({
  subscribe: mock.subscribe,
  onPush: mock.onPush,
  onResync: () => vi.fn(),
  isLive: () => true,
  link: { health: 'ok', ws: 'open', sync: 'ready', error: '' },
}))

vi.mock('@/api/market', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/market')>()
  return {
    ...actual,
    listLimits: mock.listLimits,
    getQuote: mock.getQuote,
    getBars: mock.getBars,
    getFactors: mock.getFactors,
    fetchSecurityBasics: mock.fetchSecurityBasics,
    getSentimentDetail: mock.getSentimentDetail,
    getLadder: mock.getLadder,
    getLimitPremium: mock.getLimitPremium,
    getEmotionPath: mock.getEmotionPath,
  }
})

vi.mock('@/api/signals', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/signals')>()
  return {
    ...actual,
    listSignals: mock.listSignals,
  }
})

vi.mock('@/api/deep', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/deep')>()
  return {
    ...actual,
    fetchAuctionBoard: mock.fetchAuctionBoard,
    fetchSectorRoles: mock.fetchSectorRoles,
    fetchEtfRotation: mock.fetchEtfRotation,
  }
})

vi.mock('@/api/risk', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/risk')>()
  return {
    ...actual,
    getRiskLimits: mock.getRiskLimits,
    getRejectRecords: mock.getRejectRecords,
    getRejectTrend: mock.getRejectTrend,
    getRiskState: mock.getRiskState,
    checkOrder: mock.checkOrder,
  }
})

vi.mock('@/api/alert-rules', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/alert-rules')>()
  return {
    ...actual,
    listAlertRules: mock.listAlertRules,
    createAlertRule: mock.createAlertRule,
  }
})

vi.mock('@/api/kb', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/kb')>()
  return {
    ...actual,
    searchKb: mock.searchKb,
    listDocuments: mock.listDocuments,
  }
})

vi.mock('@/api/strategy', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/strategy')>()
  return {
    ...actual,
    listCandidates: mock.listCandidates,
    addBlacklist: mock.addBlacklist,
    removeBlacklist: mock.removeBlacklist,
  }
})

vi.mock('@/api/ops', () => ({
  getOpsReadiness: mock.getOpsReadiness,
}))

vi.mock('@/api/brain', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/brain')>()
  return {
    ...actual,
    brainUsage: mock.brainUsage,
    analyzeBrain: mock.analyzeBrain,
  }
})

vi.mock('@/workspace/inject', () => ({
  getWorkbench: () => ({ openPanel: mock.openPanel }),
}))

vi.mock('@/stores/auth', () => ({
  useAuthStore: () => ({ isViewer: () => false, operatorName: 'tester' }),
}))

import ScreenerPanel from '../market/screener.panel.vue'
import LimitLadderPanel from '../market/limit-ladder.panel.vue'
import RiskChainPanel from '../risk/risk-chain.panel.vue'
import AlertRulesPanel from '../risk/alert-rules.panel.vue'
import KbSearchPanel from '../kb/kb-search.panel.vue'
import PoolManagerPanel from '../strategy/pool-manager.panel.vue'
import BrainMonitorPanel from '../brain/brain-monitor.panel.vue'
import { useSymbolStore } from '@/stores/symbol'
import { resetReachabilityState } from '@/utils/offline-guard'
import { stagePanelParams } from '@/workspace/panel-bus'

beforeEach(() => {
  setActivePinia(createPinia())
  resetReachabilityState()
  localStorage.clear()
  vi.clearAllMocks()
  mock.pushHandlers = []

  mock.listLimits.mockResolvedValue([
    {
      symbol: '000001.SZ',
      tradeDate: '2026-12-24',
      direction: 'UP',
      status: 'SEALED',
      limitPrice: 12.1,
      firstSealAt: '09:35:00',
      lastSealAt: '09:35:00',
      openCount: 0,
      sealAmount: 1.2e8,
      consecutive: 2,
      asOf: '2026-12-24T02:00:00Z',
    },
  ])
  mock.listSignals.mockResolvedValue([
    {
      id: 'sig-1',
      symbol: '600519.SH',
      side: 'buy',
      score: 88,
      ruleScore: 84,
      aiScore: 90,
      status: 'approved',
      strategy: 'breakout',
      time: '2026-12-24T02:00:00Z',
      validUntil: '2026-12-24T07:00:00Z',
      highValue: true,
      degraded: false,
      dims: {},
    },
  ])
  mock.getQuote.mockResolvedValue({
    symbol: '600519.SH',
    name: '贵州茅台',
    last: 1580,
    pctChg: 5.5,
    amount: 3e9,
    turnoverRate: 4.2,
    amplitude: 6.1,
    prevClose: 1497.6,
    found: true,
    tradeStatus: 'TRADE',
  })
  mock.getBars.mockResolvedValue([])
  mock.getFactors.mockResolvedValue([])
  mock.fetchSecurityBasics.mockResolvedValue([])
  mock.getSentimentDetail.mockResolvedValue({
    tradeDate: '2026-12-24',
    asOf: '2026-12-24T02:00:00Z',
    upCount: 1,
    downCount: 0,
    brokenCount: 0,
    brokenRate: 0,
    maxHeight: 2,
    profitEffect: 0.5,
    advance: 3000,
    decline: 1500,
    flat: 100,
    amount: 8e11,
    phase: 'WARM',
    riskLevel: 1,
    scoreCoef: 1,
    positionScale: 0.6,
    stale: false,
  })
  mock.getLadder.mockResolvedValue({ days: [], total: [] })
  mock.getLimitPremium.mockResolvedValue({ days: [], avgPremium: null, positiveRate: null })
  mock.getEmotionPath.mockResolvedValue({ points: [], transitions: [] })
  mock.fetchAuctionBoard.mockResolvedValue({ items: [], asOf: '' })
  mock.fetchSectorRoles.mockResolvedValue({ sectors: [], asOf: '' })
  mock.fetchEtfRotation.mockResolvedValue({ items: [], asOf: '' })
  mock.getRiskState.mockResolvedValue({
    mode: 'L1',
    killActive: false,
    killSource: '',
    killReason: '',
    killAt: '',
    params: { max_daily_buys: '5', blacklist: '300059.SZ, 000002.SZ' },
    buysToday: 1,
    marketBreaker: '',
    breakers: {},
    accountAsOf: {},
    lastQuoteAt: '',
  })
  mock.getRiskLimits.mockResolvedValue([
    { key: 'risk.max_stock_hhi', name: '个股集中度 HHI', unit: '', limit: 0.15, used: 0.08, ratio: 0.53, note: 'R18' },
  ])
  mock.getRejectRecords.mockResolvedValue({
    end: '2026-12-24',
    days: 1,
    total: 1,
    offset: 0,
    limit: 20,
    items: [
      {
        clientOrderId: 'rej-1',
        accountType: 'SIM',
        symbol: '600519.SH',
        side: 'buy',
        source: 'manual',
        operator: 'tester',
        price: 1500,
        volumeReq: 100,
        volumeFinal: 0,
        rule: 'R18',
        ruleName: '组合集中度 HHI',
        reason: '个股 HHI 超限',
        latencyUs: 320,
        createdAt: '2026-12-24T02:05:00Z',
      },
    ],
  })
  mock.getRejectTrend.mockResolvedValue({
    end: '2026-12-24',
    days: 1,
    trend: [{ date: '2026-12-24', checks: 10, rejected: 1, rejectRate: 0.1 }],
    topRules: [{ rule: 'R18', name: '组合集中度 HHI', count: 1 }],
  })
  mock.listAlertRules.mockResolvedValue([])
  mock.listDocuments.mockResolvedValue({ documents: [], total: 0 })
  mock.searchKb.mockResolvedValue({ hits: [], degraded: false })
  mock.listCandidates.mockResolvedValue([])
  mock.getOpsReadiness.mockResolvedValue({ asOf: '', ready: true, gates: [], blockers: [] })
  mock.brainUsage.mockResolvedValue({
    since: '',
    tiers: [],
    total: { tier: 'total', model: '', promptTokens: 0, completionTokens: 0, totalTokens: 0, calls: 0, failures: 0 },
  })
})

describe('W2-TH 窄化 WS 订阅（严禁裸 subscribe("market")）', () => {
  it('screener.panel.vue 仅按可见标的收窄订阅 market', async () => {
    const w = mount(ScreenerPanel, { global: { stubs: { Teleport: true } } })
    await flushPromises()

    const marketCalls = mock.subscribe.mock.calls.filter((c) => c[0] === 'market')
    expect(marketCalls.length).toBeGreaterThanOrEqual(1)
    for (const call of marketCalls) {
      expect(call[1]).toBeTruthy()
      expect(Array.isArray((call[1] as { symbols?: string[] }).symbols)).toBe(true)
      expect((call[1] as { symbols: string[] }).symbols).toContain('600519.SH')
    }
    w.unmount()
  })

  it('limit-ladder.panel.vue 订阅 alert 并按梯队标的收窄订阅 market', async () => {
    const w = mount(LimitLadderPanel, { global: { stubs: { Teleport: true } } })
    await flushPromises()

    const marketCalls = mock.subscribe.mock.calls.filter((c) => c[0] === 'market')
    expect(marketCalls.length).toBeGreaterThanOrEqual(1)
    for (const call of marketCalls) {
      expect(call[1]).toBeTruthy()
      expect((call[1] as { symbols: string[] }).symbols).toContain('000001.SZ')
    }
    w.unmount()
  })
})

describe('W2-TH 风控链 / 告警规则 / 知识库 / 股池黑名单 / 智脑并行看板', () => {
  it('risk-chain.panel.vue 展示 R01–R19 全链路、实时限额水位与当日拒绝明细，并响应 consumePanelParams', async () => {
    useSymbolStore().setSymbol('600519.SH', 'test')
    stagePanelParams('risk-chain', { symbol: '000001', side: 'SELL', price: 12.5, qty: 300 })

    const w = mount(RiskChainPanel, { global: { stubs: { Teleport: true } } })
    await flushPromises()

    const text = w.text()
    expect(text).toContain('R01–R19')
    expect(text).toContain('R17')
    expect(text).toContain('R18')
    expect(text).toContain('R19')
    expect(text).toContain('个股集中度 HHI')
    expect(text).toContain('个股 HHI 超限')
    expect(mock.getRiskLimits).toHaveBeenCalled()
    expect(mock.getRejectRecords).toHaveBeenCalled()
    // consumePanelParams 仅预填不自动执行 checkOrder
    expect(mock.checkOrder).not.toHaveBeenCalled()
    expect((w.find('.form__symbol input').element as HTMLInputElement).value).toBe('000001.SZ')
    w.unmount()
  })

  it('alert-rules.panel.vue 消费 consumePanelParams 与 nt:prefill-alert 且不自动落库', async () => {
    stagePanelParams('alert-rules', { symbol: '600519', targetPrice: 1650, condition: 'above' })
    const w = mount(AlertRulesPanel, { global: { stubs: { Teleport: true } } })
    await flushPromises()

    expect((w.find('.form__symbol input').element as HTMLInputElement).value).toBe('600519.SH')
    expect((w.find('.form__price input').element as HTMLInputElement).value).toBe('1650')
    expect(mock.createAlertRule).not.toHaveBeenCalled()

    window.dispatchEvent(new CustomEvent('nt:prefill-alert', { detail: { symbol: '000001', targetPrice: 13.8, autoExecute: false } }))
    await flushPromises()
    expect((w.find('.form__symbol input').element as HTMLInputElement).value).toBe('000001.SZ')
    expect((w.find('.form__price input').element as HTMLInputElement).value).toBe('13.8')
    expect(mock.createAlertRule).not.toHaveBeenCalled()
    w.unmount()
  })

  it('kb-search.panel.vue 消费 consumePanelParams 自动回填查询词并检索', async () => {
    stagePanelParams('kb-search', { query: '涨停反包', symbol: '600519' })
    const w = mount(KbSearchPanel, { global: { stubs: { Teleport: true } } })
    await flushPromises()

    expect(mock.searchKb).toHaveBeenCalledWith(expect.objectContaining({ query: '涨停反包', stockCode: '600519.SH' }))
    w.unmount()
  })

  it('pool-manager.panel.vue 展示活跃黑名单表格并支持快捷移出', async () => {
    mock.removeBlacklist.mockResolvedValue({})
    const w = mount(PoolManagerPanel, { global: { stubs: { Teleport: true } } })
    await flushPromises()

    expect(w.text()).toContain('活跃黑名单')
    expect(w.text()).toContain('300059')
    expect(w.text()).toContain('000002')

    const removeBtn = w.findAll('table button').find((b) => b.text() === '移出')
    expect(removeBtn).toBeDefined()
    await removeBtn!.trigger('click')
    await flushPromises()
    expect(mock.removeBlacklist).toHaveBeenCalledWith('000002.SZ')
    w.unmount()
  })

  it('brain-monitor.panel.vue 固定行并行流式看板随 WS brain 帧原地更新（零行数变化）', async () => {
    const w = mount(BrainMonitorPanel, { global: { stubs: { Teleport: true } } })
    await flushPromises()

    const lanesBefore = w.findAll('.stream-lane')
    expect(lanesBefore).toHaveLength(5)

    for (const h of mock.pushHandlers) {
      h({ topic: 'brain', data: { stage: 'technical', message: '均线多头排列确认', score: 82, status: 'done' } })
    }
    await flushPromises()

    const lanesAfter = w.findAll('.stream-lane')
    expect(lanesAfter).toHaveLength(5)
    expect(lanesAfter[0]!.text()).toContain('技术面')
    expect(lanesAfter[0]!.text()).toContain('均线多头排列确认')
    expect(lanesAfter[0]!.text()).toContain('82')
    w.unmount()
  })
})
