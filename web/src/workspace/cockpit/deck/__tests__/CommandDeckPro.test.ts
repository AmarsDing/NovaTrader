import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { Briefing } from '@/api/brain'
import type {
  CallAuctionBoardReport,
  DropDiagnoseResponse,
  SectorRolesReport,
  SymbolMicrostructureReport,
} from '@/api/deep'
import type { LadderSummary, PremiumSummary } from '@/api/market'
import type { ChainNode } from '@/display/NtChainSpine.vue'
import { registerShellBridge, resetShellBridge } from '@/ui/shell-bridge'
import { resetReachabilityState } from '@/utils/offline-guard'
import type { DeskTicket } from '@/view/decision-desk'
import type { HoldingRow } from '@/view/deck-pulse'
import DeckBriefingCard from '../DeckBriefingCard.vue'
import DeckChartWorkspace from '../DeckChartWorkspace.vue'
import DeckOpsDrawer from '../DeckOpsDrawer.vue'
import DeckScannerColumn from '../DeckScannerColumn.vue'
import DeckTelemetryStrip from '../DeckTelemetryStrip.vue'

const mocks = vi.hoisted(() => ({
  getBars: vi.fn(),
  getIndicators: vi.fn(),
  getFactors: vi.fn(),
  getChipDistribution: vi.fn(),
  getRegRisk: vi.fn(),
  diagnoseIntradayDrop: vi.fn(),
  fetchMicrostructure: vi.fn(),
  fetchPlaybooks: vi.fn(),
  listAlgoOrders: vi.fn(),
  cancelAlgoOrder: vi.fn(),
  fetchIntradayT0: vi.fn(),
  getDayPlan: vi.fn(),
  saveDayPlan: vi.fn(),
}))

vi.mock('@/api/market', () => ({
  getBars: mocks.getBars,
  getIndicators: mocks.getIndicators,
  getFactors: mocks.getFactors,
  getChipDistribution: mocks.getChipDistribution,
  getRegRisk: mocks.getRegRisk,
}))

vi.mock('@/api/deep', () => ({
  diagnoseIntradayDrop: mocks.diagnoseIntradayDrop,
  fetchMicrostructure: mocks.fetchMicrostructure,
  fetchPlaybooks: mocks.fetchPlaybooks,
  listAlgoOrders: mocks.listAlgoOrders,
  cancelAlgoOrder: mocks.cancelAlgoOrder,
  fetchIntradayT0: mocks.fetchIntradayT0,
}))

vi.mock('@/api/journal', () => ({
  getDayPlan: mocks.getDayPlan,
  saveDayPlan: mocks.saveDayPlan,
}))

// Stub NtKline in unit tests (lightweight-charts canvas is covered by viz tests)
const NtKlineStub = {
  name: 'NtKline',
  props: ['bars', 'mode', 'freq', 'symbol', 'kronos', 'kronosEnabled', 'showToolbar', 'changePoints', 'divergenceBands'],
  emits: ['toggle-kronos'],
  template:
    '<div class="nt-kline-stub" :data-mode="mode" :data-freq="freq" :data-symbol="symbol" :data-kronos="String(kronosEnabled)" :data-toolbar="String(showToolbar)" :data-has-kronos="String(Boolean(kronos))" />',
}

function makeSpineNodes(): ChainNode[] {
  return [
    { id: 'data', en: 'Data', cn: '数据', metric: '5', unit: '/ 5 源', note: '全部在线', status: 'ok' },
    { id: 'brain', en: 'Brain', cn: '研判', metric: '就绪', note: '晨报已生成', status: 'ok' },
    { id: 'signal', en: 'Signal', cn: '信号', metric: '2', unit: '待执行', note: '漏选 0', status: 'ok' },
    { id: 'risk', en: 'Risk', cn: '风控', metric: '0', unit: '次拦截', note: '正常', status: 'ok' },
    { id: 'exec', en: 'Exec', cn: '执行', metric: 'L1', unit: '人工确认', note: '持仓 1', status: 'ok' },
    { id: 'review', en: 'Review', cn: '复盘', metric: '—', note: '15:30 后定稿', status: 'idle' },
  ]
}

function makeTicket(overrides: Partial<DeskTicket> = {}): DeskTicket {
  return {
    id: 'sig-101',
    book: 'SIM',
    strategyVersionId: 'v2',
    traceId: 'tr-1',
    lane: 'pending',
    symbol: '600519.SH',
    name: '贵州茅台',
    side: 'buy',
    strategy: 'firstboard',
    score: 86,
    ruleScore: 82,
    aiScore: 90,
    degraded: false,
    highValue: true,
    status: 'approved',
    tradeDate: '2026-12-24',
    time: '2026-12-24T09:35:00+08:00',
    entry: 1500,
    entryLow: 1495,
    entryHigh: 1505,
    stop: 1450,
    take: 1650,
    atr: 25,
    exitPrice: null,
    closedAt: '',
    exitKind: '',
    hasPnl: false,
    pnlPct: null,
    holdingDays: null,
    validUntil: '2026-12-24T10:30:00+08:00',
    holdDaysMax: 3,
    votes: [],
    objections: [],
    reasons: ['首板强势'],
    reason: '首板强势',
    evidence: [],
    risk: { requestedPct: 0.1, allowedPct: 0.1, rule: '', note: '' },
    closedNote: '',
    ...overrides,
  }
}

function makeMicrostructure(overrides: Partial<SymbolMicrostructureReport> = {}): SymbolMicrostructureReport {
  return {
    symbol: '600519.SH',
    name: '贵州茅台',
    found: true,
    asOf: '2026-12-24T10:15:00+08:00',
    stale: false,
    barFreq: '1m',
    barCount: 45,
    snapshotCount: 90,
    degraded: false,
    degradeReasons: [],
    window: { code: 'W2', name: '主升确认', timeRange: '09:45-10:30', semantics: '', riskBias: 'high_alpha', windowIndex: 2 },
    ofiWobi: { ofi: -0.48, rawOfi: -120, level1Ofi: -0.4, wobi: -0.35, top5Obi: -0.52, levelsUsed: 5, degraded: false, source: 'l1', degradeReason: '', available: true },
    vpin: { vpin: 0.72, percentileRank: 94, bucketVolume: 5000, bucketCount: 50, windowBuckets: 50, series: [], available: true },
    fakeBreakout: {
      detected: true,
      confidence: 0.87,
      reasons: ['刺穿新高但 Top5 OBI 翻负', 'VPIN 超 90% 分位'],
      newHigh: true,
      degraded: false,
      top5Obi: -0.52,
      cancelToTradeRatio: 2.4,
      vpinPercentile: 94,
    },
    ewmaCusum: { posCusum: 0.2, negCusum: 3.1, maxCusum: 3.1, zScore: -2.85, threshold: 2.5, driftDetected: true, direction: 'down', samples: 40, available: true },
    bocpd: { changePointProb: 0.82, instantCpProb: 0.76, mapRunLength: 3, expectedRunLength: 4.5, probSeries: [], samples: 40, available: true },
    ...overrides,
  }
}

let wrapper: VueWrapper | undefined

beforeEach(() => {
  setActivePinia(createPinia())
  resetReachabilityState()
  vi.resetAllMocks()
  mocks.getBars.mockResolvedValue([
    { time: '2026-12-24T09:30:00+08:00', open: 1500, high: 1510, low: 1495, close: 1508, volume: 1200, amount: 1809600 },
  ])
  mocks.getIndicators.mockResolvedValue([])
  mocks.getFactors.mockResolvedValue([])
  mocks.getChipDistribution.mockResolvedValue({ symbol: '600519.SH', status: 'missing', reason: '', profit: null, avgCost: null, cost90Lo: null, cost90Hi: null, cost70Lo: null, cost70Hi: null, concentration90: null, concentration70: null, peakPrice: null, price: null, daysUsed: 0, cumTurnoverPct: 0, windowStart: '', windowEnd: '' })
  mocks.getRegRisk.mockResolvedValue({ symbol: '600519.SH', board: 'MAIN', st: false, threshold: 20, dev3: 1, dev10: 5, nextUp: 15, nextDown: -15, status: 'normal', benchmark: 'index', benchmarkCode: '000001.SH', days: [] })
  mocks.fetchPlaybooks.mockResolvedValue({ account: 'SIM', evaluatedAt: '', haltNewOpens: false, haltSatelliteBuys: false, activeCrisisTier: null, crisisRecovering: false, effectivePosCap: null, blockedBuySymbols: [], severeAnomalyHoldings: [], triggeredCount: 0, armedCount: 0, highestSeverity: 'info', playbooks: [], auditLogs: [] })
  mocks.listAlgoOrders.mockResolvedValue([])
  mocks.fetchIntradayT0.mockResolvedValue({ account: 'SIM', asOf: '', shanghaiTime: '', forceFlatCutoff: '14:40', forceFlatActive: false, overnightBetaAdded: 0, eligibleCount: 0, openLegsCount: 0, totalRoundTripsToday: 0, mandatoryFlatSignals: [], positions: [] })
  mocks.getDayPlan.mockResolvedValue({
    date: '2026-12-24',
    found: false,
    outlook: '',
    positionCap: 0,
    items: [],
    operator: '',
    updatedAt: '',
    check: { planned: 0, tradedPlanned: 0, items: [], offPlan: [] },
  })
})

afterEach(() => {
  vi.useRealTimers()
  wrapper?.unmount()
  wrapper = undefined
  resetShellBridge()
})

describe('DeckTelemetryStrip', () => {
  it('renders sleek 36px toolbar with 4-session pills, 6-node chain popover (Esc-closable), no duplicate regime/offline pills, and — when offline', async () => {
    wrapper = mount(DeckTelemetryStrip, {
      props: {
        nowMs: new Date('2026-12-24T10:15:00+08:00').getTime(),
        override: '',
        asOf: '10:15:00',
        book: 'SIM',
        accountOk: false,
        heroLabel: '今日盈亏',
        heroPnl: null,
        realized: null,
        unrealized: null,
        equity: null,
        cash: null,
        daySplitOk: false,
        daySplit: null,
        spineNodes: makeSpineNodes(),
        verdict: { tone: 'ok', label: '可以交易' },
        gapWarnings: [],
        gapBlockers: [],
        phase: 'WARM',
        positionScale: null,
        up: null,
        down: null,
        brokenRate: null,
        marketReady: false,
        briefing: null,
        offline: true,
        offlineReason: '后端服务 admin（2001）离线或不可达',
      },
    })

    // 4-session focus pills
    const pills = wrapper.findAll('.tstrip__pill')
    expect(pills).toHaveLength(4)
    expect(wrapper.find('.tstrip__pill.is-active').text()).toContain('盘中')

    // 6-node dot strip renders 6 dots + offline verdict inside chain trigger
    expect(wrapper.findAll('.tstrip__dot')).toHaveLength(6)
    expect(wrapper.find('.tstrip__verdict').text()).toContain('离线')

    // No duplicate 5-stage regime widget or duplicate offline pill (owned by NtRegimeRibbon / CommandBar)
    expect(wrapper.find('.tstrip__regime').exists()).toBe(false)
    expect(wrapper.find('.tstrip__offline-pill').exists()).toBe(false)

    // Offline KPI honesty: renders —, never 0%
    expect(wrapper.findAll('.tstrip__kpi-v').every((el) => el.text().trim() === '—')).toBe(true)

    // Click chain button toggles popover; useOverlay() Esc on window closes it
    await wrapper.find('.tstrip__chain-btn').trigger('click')
    expect(wrapper.find('.tstrip__popover').exists()).toBe(true)
    expect(wrapper.find('.tstrip__popover').text()).toContain('今日链路')

    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await flushPromises()
    expect(wrapper.find('.tstrip__popover').exists()).toBe(false)
  })

  it('surfaces degraded chain node name in aria-label/chip, contextual 09:20 lock countdown only in 09:15-09:25, and ladder promotion + loss effect in popover', async () => {
    const nodes = makeSpineNodes()
    nodes[1] = { id: 'brain', en: 'Brain', cn: '研判', metric: '降级', note: '走规则分', status: 'warn' }
    const ladder: LadderSummary = {
      days: [
        { tradeDate: '2026-12-24', steps: [{ fromHeight: 1, sample: 20, succeeded: 6, rate: 0.3 }] },
        { tradeDate: '2026-12-23', steps: [{ fromHeight: 1, sample: 20, succeeded: 4, rate: 0.2 }] },
      ],
      total: [{ fromHeight: 1, sample: 40, succeeded: 10, rate: 0.25 }],
    }
    const premium: PremiumSummary = {
      tradeDate: '2026-12-24',
      found: true,
      live: false,
      summary: { tradeDate: '2026-12-24', baseDate: '2026-12-23', sample: 4, limitAgain: 1, openAvg: 0.02, closeAvg: -0.01, closeWin: 0.5, highAvg: 0.04, hasClose: true },
      days: [],
      rows: [
        { symbol: '600519.SH', name: 'A', tradeDate: '2026-12-24', baseDate: '2026-12-23', consecutive: 1, baseClose: 10, open: 10, close: 9.2, openPremium: 0, closePremium: -0.08, highPremium: 0, limitAgain: false, hasClose: true, source: '' },
        { symbol: '000001.SZ', name: 'B', tradeDate: '2026-12-24', baseDate: '2026-12-23', consecutive: 1, baseClose: 10, open: 10, close: 10.3, openPremium: 0, closePremium: 0.03, highPremium: 0, limitAgain: false, hasClose: true, source: '' },
      ],
      asOf: '2026-12-24T15:00:00+08:00',
    }

    wrapper = mount(DeckTelemetryStrip, {
      props: {
        nowMs: new Date('2026-12-24T09:19:55+08:00').getTime(),
        override: 'post',
        asOf: '09:19:55',
        book: 'SIM',
        accountOk: true,
        heroLabel: '今日盈亏',
        heroPnl: 12500,
        realized: 5000,
        unrealized: 7500,
        equity: 1_000_000,
        cash: 400_000,
        daySplitOk: false,
        daySplit: null,
        spineNodes: nodes,
        verdict: { tone: 'ok', label: '可以交易' },
        gapWarnings: ['模型降级'],
        gapBlockers: [],
        phase: 'WARM',
        positionScale: 0.8,
        up: 3100,
        down: 1200,
        brokenRate: 0.22,
        marketReady: true,
        briefing: null,
        ladder,
        premium,
        offline: false,
      },
    })

    // Degraded chain node name in aria-label and chip
    expect(wrapper.find('.tstrip__chain-btn').attributes('aria-label')).toContain('研判(降级)')
    expect(wrapper.find('[data-testid="chain-issue-chip"]').text()).toContain('研判·降级')

    // Contextual 09:20 lock countdown present during 09:15–09:25
    expect(wrapper.find('[data-testid="auction-lock-countdown"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="auction-lock-countdown"]').text()).toContain('09:20 锁单')

    // Auto reset emits BOTH update:override '' and focus-session 'auction'
    await wrapper.find('.tstrip__reset').trigger('click')
    expect(wrapper.emitted('update:override')?.[0]).toEqual([''])
    expect(wrapper.emitted('focus-session')?.[0]).toEqual(['auction'])

    // Open popover -> shows 连板天梯晋级率 & 亏钱效应
    await wrapper.find('.tstrip__chain-btn').trigger('click')
    const popText = wrapper.find('.tstrip__popover').text()
    expect(popText).toContain('连板天梯晋级率')
    expect(popText).toContain('1 进 2')
    expect(popText).toContain('30%')
    expect(popText).toContain('亏钱效应')
    expect(popText).toContain('1/2 (50%)')

    // Outside 09:15–09:25 -> 09:20 lock countdown hidden
    await wrapper.setProps({ nowMs: new Date('2026-12-24T10:15:00+08:00').getTime() })
    expect(wrapper.find('[data-testid="auction-lock-countdown"]').exists()).toBe(false)
  })
})

describe('DeckBriefingCard', () => {
  it('renders up to 3 P1/P2 catalysts alongside marketView and routes SymbolName clicks via Cockpit handler without Dock ejection', async () => {
    const openSymbolSpy = vi.fn()
    registerShellBridge({ openSymbol: openSymbolSpy })

    const briefing: Briefing = {
      date: '2026-12-24',
      degraded: false,
      headline: '主线聚焦AI算力与机器人',
      marketView: '指数缩量震荡，主线轮动加速，控制追高节奏。',
      risks: [],
      watchlist: [],
      positions: [],
      news: [
        { id: 'n1', title: 'P1 政策催化落地', importance: 1, symbol: '300750.SZ' },
        { id: 'n2', title: 'P2 业绩预增翻倍', importance: 2, symbol: '600519.SH' },
        { id: 'n3', title: 'P2 重大订单中标', importance: 2, symbol: '002475.SZ' },
        { id: 'n4', title: 'P2 第四条应截断至3条', importance: 2, symbol: '000001.SZ' },
        { id: 'n5', title: 'P3 普通快讯', importance: 3, symbol: '600000.SH' },
      ],
      reason: '',
      evidence: [],
      omittedCount: 0,
      schemaVersion: 1,
      createdAt: '2026-12-24T08:30:00+08:00',
      summary: '',
      items: [],
      generatedAt: '',
      stale: false,
    }

    wrapper = mount(DeckBriefingCard, { props: { briefing } })
    expect(wrapper.text()).toContain('指数缩量震荡')
    const items = wrapper.findAll('.brief-news li')
    expect(items).toHaveLength(3)
    expect(wrapper.text()).toContain('P1 政策催化落地')
    expect(wrapper.text()).not.toContain('P2 第四条应截断至3条')

    // Click symbol inside catalyst -> emits select-symbol for Cockpit and NEVER calls shellBridge.openSymbol (Dock ejection!)
    await wrapper.find('.brief-sym-btn').trigger('click')
    expect(wrapper.emitted('select-symbol')?.[0]).toEqual(['300750.SZ'])
    expect(openSymbolSpy).not.toHaveBeenCalled()
  })
})

describe('DeckScannerColumn', () => {
  it('renders Signal Queue with Veto badge + sorting, Auction Board metrics, and Sector 4-Roles + TE', async () => {
    const auctionReport: CallAuctionBoardReport = {
      tradeDate: '2026-12-24',
      asOf: '2026-12-24T09:24:00+08:00',
      found: true,
      stale: false,
      degraded: false,
      window: { code: 'W0', name: '集合竞价', timeRange: '09:15-09:25', semantics: '', riskBias: 'high_alpha', windowIndex: 0 },
      totalCount: 2,
      superExpectedCount: 1,
      underperformingTrapCount: 0,
      fakeSpoofTrapCount: 1,
      items: [
        {
          symbol: '300750.SZ',
          name: '宁德时代',
          classification: 'SuperExpectedWeakToStrong',
          todayGap: 4.5,
          expectedGap: 1.2,
          gapSurprise: 3.3,
          withdrawTrapRatio: 0.08,
          rampSlope: 0.4,
          explosionRatio: 0.085,
          auctionAmount: 2e8,
          auctionTurnover: 1.5,
          auctionVolRatio: 4.1,
          auctionUnmatched: 10000,
          prevSealType: '烂板',
          prevConsecutive: 2,
          prevTurnover: 12,
          limitUp: false,
          trapFlags: [],
          reasons: ['烂板超预期弱转强'],
          degraded: false,
          asOf: '2026-12-24T09:24:00+08:00',
        },
        {
          symbol: '000001.SZ',
          name: '平安银行',
          classification: 'FakeSpoofTrap',
          todayGap: 3.1,
          expectedGap: 2.0,
          gapSurprise: 1.1,
          withdrawTrapRatio: 0.52,
          rampSlope: -0.3,
          explosionRatio: 0.024,
          auctionAmount: 5e7,
          auctionTurnover: 0.8,
          auctionVolRatio: 1.2,
          auctionUnmatched: 0,
          prevSealType: '一字',
          prevConsecutive: 1,
          prevTurnover: 3,
          limitUp: false,
          trapFlags: ['9:19大幅撤单'],
          reasons: ['诱多陷阱'],
          degraded: false,
          asOf: '2026-12-24T09:24:00+08:00',
        },
      ],
    }

    const sectorRoles: SectorRolesReport = {
      tradeDate: '2026-12-24',
      asOf: '2026-12-24T10:15:00+08:00',
      found: true,
      stale: false,
      count: 1,
      sectors: [
        {
          sectorCode: 'BK01',
          sectorName: '人形机器人',
          spaceLeaderSymbol: '300750.SZ',
          avgContagionTe: 0.412,
          memberCount: 4,
          spaceLeaders: [],
          turnoverLeaders: [],
          capacityCores: [],
          followers: [],
          members: [
            { symbol: '300750.SZ', name: '龙一', role: 'SpaceLeader', roleCn: '空间龙', score: 92, pctChg: 10.0, amount: 1e9, floatMv: 1e10, turnoverRate: 8, consecutive: 4, upStatus: 'SEALED', oneWord: false, contagionTe: 0.512, netContagionTe: 0.4, normalizedTe: 0.512, reasons: [], warnings: [] },
            { symbol: '002475.SZ', name: '龙二', role: 'TurnoverLeader', roleCn: '换手龙', score: 85, pctChg: 9.9, amount: 2e9, floatMv: 2e10, turnoverRate: 14, consecutive: 2, upStatus: 'SEALED', oneWord: false, contagionTe: 0.388, netContagionTe: 0.3, normalizedTe: 0.388, reasons: [], warnings: [] },
            { symbol: '600519.SH', name: '中军', role: 'CapacityCore', roleCn: '趋势中军', score: 80, pctChg: 5.2, amount: 5e9, floatMv: 1e11, turnoverRate: 3, consecutive: 0, upStatus: '', oneWord: false, contagionTe: 0.295, netContagionTe: 0.2, normalizedTe: 0.295, reasons: [], warnings: [] },
            { symbol: '000001.SZ', name: '杂毛', role: 'Follower', roleCn: '跟风杂毛', score: 45, pctChg: 1.1, amount: 2e8, floatMv: 1e10, turnoverRate: 5, consecutive: 0, upStatus: '', oneWord: false, contagionTe: 0.081, netContagionTe: 0.01, normalizedTe: 0.081, reasons: [], warnings: [] },
          ],
        },
      ],
    }

    const tickets = [
      makeTicket({ id: 'sig-1', symbol: '600519.SH', score: 78, status: 'rejected', risk: { requestedPct: 0.2, allowedPct: 0.1, rule: 'R04', note: '超单票上限' } }),
      makeTicket({ id: 'sig-2', symbol: '300750.SZ', score: 91, status: 'approved' }),
    ]

    wrapper = mount(DeckScannerColumn, {
      props: {
        activeTab: 'signals',
        deckTab: 'pending',
        radarFilter: 'all',
        signalReady: true,
        pendingCount: 2,
        executedCount: 0,
        tabTickets: tickets,
        missed: [],
        selectedId: 'sig-2',
        activeSymbol: '300750.SZ',
        nowTick: Date.now(),
        auctionReport,
        auctionLoading: false,
        auctionOffline: false,
        sectorRoles,
        sectorRolesLoading: false,
        sectorRolesOffline: false,
      },
    })

    // Tab 1: sorted by score desc -> sig-2 (91, 300750) first, sig-1 (VETO 否决) second; sticky header present
    expect(wrapper.find('.sig-head').exists()).toBe(true)
    const sigRows = wrapper.findAll('.sig-row')
    expect(sigRows).toHaveLength(2)
    expect(sigRows[0]!.text()).toContain('300750')
    expect(sigRows[0]!.text()).toContain('91')
    expect(sigRows[1]!.text()).toContain('VETO 否决')
    await sigRows[1]!.trigger('click')
    expect(wrapper.emitted('select-ticket')?.[0]).toEqual(['sig-1'])

    // Keyboard ArrowDown traversal moves from selected sig-2 (idx 0) to sig-1 (idx 1)
    await wrapper.find('.sig-list').trigger('keydown', { key: 'ArrowDown' })
    expect(wrapper.emitted('select-ticket')?.[1]).toEqual(['sig-1'])

    // Tab 2: 竞价博弈 (6-metric grid + trapFlags chips; explosionRatio >=0.08 highlighted)
    await wrapper.setProps({ activeTab: 'auction' })
    expect(wrapper.text()).toContain('真弱转强')
    expect(wrapper.text()).toContain('诱多陷阱')
    expect(wrapper.text()).toContain('+3.30%')
    expect(wrapper.text()).toContain('52.0%')
    expect(wrapper.text()).toContain('8.5%')
    expect(wrapper.text()).toContain('2.4%')
    expect(wrapper.text()).toContain('+1.0万')
    expect(wrapper.text()).toContain('+0.40')
    expect(wrapper.text()).toContain('烂板')
    expect(wrapper.text()).toContain('9:19大幅撤单')
    const hotAccents = wrapper.findAll('.auc-m strong.is-accent')
    expect(hotAccents).toHaveLength(1)
    expect(hotAccents[0]!.text()).toBe('8.5%')

    // Tab 3: 主线与位阶 (4 roles + Transfer Entropy)
    await wrapper.setProps({ activeTab: 'sectors' })
    expect(wrapper.text()).toContain('空间龙')
    expect(wrapper.text()).toContain('换手龙')
    expect(wrapper.text()).toContain('趋势中军')
    expect(wrapper.text()).toContain('跟风杂毛')
    expect(wrapper.text()).toContain('TE 0.412')
    expect(wrapper.text()).toContain('TE 0.512')
  })

  it('pins protective sell exits ahead of buys until explicitly re-sorted, sorts sector roles deterministically, and preserves cached fallbackSectors when offline', async () => {
    const tickets = [
      makeTicket({ id: 'buy-hi', symbol: '300750.SZ', side: 'buy', score: 95, entry: 100, entryLow: 98, entryHigh: 102, stop: 95, take: 120 }),
      makeTicket({ id: 'sell-exit', symbol: '600519.SH', side: 'sell', score: 60, entry: 1500, entryLow: 1495, entryHigh: 1505, stop: 1450, take: 1510 }),
      makeTicket({ id: 'buy-rr', symbol: '002475.SZ', side: 'buy', score: 80, entry: 20, entryLow: 20, entryHigh: 20, stop: 19, take: 26 }),
    ]
    const shuffledRoles: SectorRolesReport = {
      tradeDate: '2026-12-24',
      asOf: '2026-12-24T10:15:00+08:00',
      found: true,
      stale: false,
      count: 1,
      sectors: [
        {
          sectorCode: 'BK02',
          sectorName: '低空经济',
          spaceLeaderSymbol: '300750.SZ',
          avgContagionTe: 0.3,
          memberCount: 4,
          spaceLeaders: [],
          turnoverLeaders: [],
          capacityCores: [],
          followers: [],
          members: [
            { symbol: '000001.SZ', name: '跟风', role: 'Follower', roleCn: '跟风杂毛', score: 40, pctChg: 1.0, amount: 1e8, floatMv: 1e9, turnoverRate: 3, consecutive: 0, upStatus: '', oneWord: false, contagionTe: 0.2, netContagionTe: 0.1, normalizedTe: 0.2, reasons: [], warnings: [] },
            { symbol: '600519.SH', name: '中军', role: 'CapacityCore', roleCn: '趋势中军', score: 75, pctChg: 4.0, amount: 2e9, floatMv: 1e11, turnoverRate: 2, consecutive: 0, upStatus: '', oneWord: false, contagionTe: 0.31, netContagionTe: 0.2, normalizedTe: 0.31, reasons: [], warnings: [] },
            { symbol: '002475.SZ', name: '换手龙A', role: 'TurnoverLeader', roleCn: '换手龙', score: 82, pctChg: 9.9, amount: 1e9, floatMv: 1e10, turnoverRate: 12, consecutive: 2, upStatus: 'SEALED', oneWord: false, contagionTe: 0.25, netContagionTe: 0.1, normalizedTe: 0.25, reasons: [], warnings: [] },
            { symbol: '002230.SZ', name: '换手龙B', role: 'TurnoverLeader', roleCn: '换手龙', score: 84, pctChg: 10.0, amount: 1e9, floatMv: 1e10, turnoverRate: 14, consecutive: 2, upStatus: 'SEALED', oneWord: false, contagionTe: 0.44, netContagionTe: 0.2, normalizedTe: 0.44, reasons: [], warnings: [] },
            { symbol: '300750.SZ', name: '空间龙', role: 'SpaceLeader', roleCn: '空间龙', score: 92, pctChg: 20.0, amount: 3e9, floatMv: 5e10, turnoverRate: 10, consecutive: 4, upStatus: 'SEALED', oneWord: false, contagionTe: 0.52, netContagionTe: 0.4, normalizedTe: 0.52, reasons: [], warnings: [] },
          ],
        },
      ],
    }

    wrapper = mount(DeckScannerColumn, {
      props: {
        activeTab: 'signals',
        deckTab: 'pending',
        radarFilter: 'all',
        signalReady: true,
        pendingCount: 3,
        executedCount: 0,
        tabTickets: tickets,
        missed: [],
        selectedId: 'sell-exit',
        activeSymbol: '600519.SH',
        nowTick: Date.now(),
        auctionReport: null,
        auctionLoading: false,
        auctionOffline: false,
        sectorRoles: shuffledRoles,
        sectorRolesLoading: false,
        sectorRolesOffline: false,
        fallbackSectors: [
          { code: 'BK99', name: '算力光模块', avgPct: 4.2, heat: 88, upLimitCount: 6, advanceRatio: 0.8, leader: '300308.SZ' } as never,
        ],
      },
    })

    // Default order: protective sell exit pinned FIRST ahead of 95-score buy
    let rows = wrapper.findAll('.sig-row')
    expect(rows[0]!.text()).toContain('600519')
    expect(rows[1]!.text()).toContain('300750')

    // Explicitly re-sorting by R:R uses midpoint formula -> buy-rr (6.0R) first, buy-hi (4.0R) second
    const sortBtns = wrapper.findAll('.sort-chip')
    await sortBtns[2]!.trigger('click')
    rows = wrapper.findAll('.sig-row')
    expect(rows[0]!.text()).toContain('002475')
    expect(rows[1]!.text()).toContain('300750')

    // Tab 3 deterministic sector role order: SpaceLeader -> TurnoverLeader(0.44) -> TurnoverLeader(0.25) -> CapacityCore -> Follower
    await wrapper.setProps({ activeTab: 'sectors' })
    const members = wrapper.findAll('.sec-m')
    expect(members.map((m) => m.text().match(/\d{6}/)?.[0])).toEqual([
      '300750',
      '002230',
      '002475',
      '600519',
      '000001',
    ])

    // When sectorRoles is empty & offline, cached fallbackSectors remain visible!
    await wrapper.setProps({ sectorRoles: null, sectorRolesOffline: true })
    expect(wrapper.text()).toContain('算力光模块')
    expect(wrapper.text()).toContain('四角色服务离线')
  })

  it('fixes explosionRatio=1.8 -> 180% hot highlight, renders live quote distances/chase/unmasked objections/compact evidence, no-cancel pill, sector regime/补涨, ARIA listbox & j/k/virtualization', async () => {
    const tickets = [
      makeTicket({
        id: 'sig-hot',
        symbol: '300750.SZ',
        side: 'buy',
        score: 88,
        ruleScore: 84,
        degraded: true,
        entry: 100,
        entryLow: 99,
        entryHigh: 101,
        stop: 95,
        take: 115,
        votes: [
          { key: 'technical', label: '技术面', score: 85, against: false, comment: '' },
          { key: 'news', label: '消息面', score: 40, against: true, comment: '利空传闻' },
        ],
        objections: ['消息面 40 分，反对', '模型降级，只有规则分'],
        reasons: ['量价齐升突破平台'],
      }),
      makeTicket({
        id: 'sig-2nd',
        symbol: '600519.SH',
        side: 'buy',
        score: 82,
      }),
    ]

    const auctionReport: CallAuctionBoardReport = {
      tradeDate: '2026-12-24',
      asOf: '2026-12-24T09:21:00+08:00',
      found: true,
      stale: false,
      degraded: false,
      window: { code: 'W0', name: '集合竞价', timeRange: '09:15-09:25', semantics: '', riskBias: 'high_alpha', windowIndex: 0 },
      totalCount: 1,
      superExpectedCount: 1,
      underperformingTrapCount: 0,
      fakeSpoofTrapCount: 0,
      items: [
        {
          symbol: '300750.SZ',
          name: '宁德时代',
          classification: 'SuperExpectedWeakToStrong',
          todayGap: 5.1,
          expectedGap: 2.0,
          gapSurprise: 3.1,
          withdrawTrapRatio: 0.06,
          bidDepthWithdrawRatio: 0.04,
          askWithdrawRatio: 0.12,
          rampSlope: 0.55,
          explosionRatio: 1.8,
          weakToStrongScore: 86,
          auctionAmount: 3.6e8,
          auctionTurnover: 2.1,
          auctionVolRatio: 5.0,
          auctionUnmatched: 25000,
          prevSealType: '回封',
          prevConsecutive: 2,
          prevTurnover: 14,
          limitUp: false,
          trapFlags: [],
          reasons: [],
          degraded: false,
          asOf: '2026-12-24T09:21:00+08:00',
        },
      ],
    }

    const sectorRoles: SectorRolesReport = {
      tradeDate: '2026-12-24',
      asOf: '2026-12-24T10:00:00+08:00',
      found: true,
      stale: false,
      count: 1,
      rotationRegime: 'FastRotation',
      jaccardChurnRate: 0.65,
      avgJaccardChurn5d: 0.52,
      sectors: [
        {
          sectorCode: 'BK08',
          sectorName: '商业航天',
          spaceLeaderSymbol: '300750.SZ',
          avgContagionTe: 0.41,
          memberCount: 2,
          heatDelta: 14.5,
          rankDelta: 3,
          rotationAccel: 0.42,
          spaceLeaders: [],
          turnoverLeaders: [],
          capacityCores: [],
          followers: [],
          members: [
            { symbol: '300750.SZ', name: '龙一', role: 'SpaceLeader', roleCn: '空间龙', score: 92, pctChg: 10.0, amount: 1e9, floatMv: 1e10, turnoverRate: 8, consecutive: 4, upStatus: 'SEALED', oneWord: true, contagionTe: 0.51, netContagionTe: 0.4, normalizedTe: 0.51, reasons: [], warnings: [] },
            { symbol: '002475.SZ', name: '补涨一', role: 'CatchUp', roleCn: '补涨', score: 78, pctChg: 6.5, amount: 5e8, floatMv: 8e9, turnoverRate: 6, consecutive: 1, upStatus: 'SEALED', oneWord: false, contagionTe: 0.28, netContagionTe: 0.2, normalizedTe: 0.28, reasons: [], warnings: [] },
          ],
        },
      ],
    }

    wrapper = mount(DeckScannerColumn, {
      props: {
        activeTab: 'signals',
        deckTab: 'pending',
        radarFilter: 'all',
        signalReady: true,
        pendingCount: 2,
        executedCount: 0,
        tabTickets: tickets,
        missed: [],
        selectedId: 'sig-hot',
        activeSymbol: '300750.SZ',
        nowTick: new Date('2026-12-24T09:21:00+08:00').getTime(),
        liveQuotes: { '300750.SZ': { last: 104.5, pctChg: 4.5 } },
        auctionReport,
        auctionLoading: false,
        auctionOffline: false,
        sectorRoles,
        sectorRolesLoading: false,
        sectorRolesOffline: false,
        offline: true,
      },
    })

    // Signal row: live price, chase risk, separate unmasked objection + degraded badges, 1-line thesis & compact evidence
    expect(wrapper.find('[role="listbox"]').exists()).toBe(true)
    expect(wrapper.findAll('[role="option"]').length).toBe(2)
    expect(wrapper.find('[data-testid="sig-live-price"]').text()).toContain('104.50')
    expect(wrapper.find('[data-testid="sig-chase-badge"]').text()).toContain('追高')
    expect(wrapper.find('[data-testid="sig-objection-badge"]').text()).toContain('异议 1')
    expect(wrapper.find('[data-testid="sig-degraded-badge"]').text()).toContain('规则分')
    expect(wrapper.find('.sig-thesis').text()).toContain('量价齐升突破平台')
    expect(wrapper.find('.evi-compact').exists()).toBe(true)

    // 1-click 预填买单 emits stage-buy with autoExecute: false
    await wrapper.find('.scan-stage-btn').trigger('click')
    expect(wrapper.emitted('stage-buy')?.[0]?.[0]).toMatchObject({ symbol: '300750.SZ', ticketId: 'sig-hot', autoExecute: false })

    // Scoped j/k navigation
    await wrapper.find('.scanner').trigger('keydown', { key: 'j' })
    expect(wrapper.emitted('select-ticket')?.[0]).toEqual(['sig-2nd'])

    // Tab 2: Auction -> explosionRatio=1.8 renders 180% with .is-accent, loud 不可撤单 pill, auctionAmount, weakToStrongScore, bid/ask withdraw
    await wrapper.setProps({ activeTab: 'auction' })
    expect(wrapper.find('[data-testid="auction-nocancel-pill"]').text()).toContain('不可撤单')
    expect(wrapper.find('.auc-m strong.is-accent').text()).toBe('180%')
    expect(wrapper.text()).toContain('3.60 亿')
    expect(wrapper.text()).toContain('86')
    expect(wrapper.text()).toContain('4.0%/12.0%')
    expect(wrapper.find('.auc-list').attributes('role')).toBe('listbox')

    // Tab 3: Sectors -> rotationRegime, jaccardChurnRate, heatDelta, rankDelta, rotationAccel, 补涨 role, consecutive board badge
    await wrapper.setProps({ activeTab: 'sectors' })
    expect(wrapper.find('[data-testid="sector-regime-bar"]').text()).toContain('快速轮动')
    expect(wrapper.find('[data-testid="sector-regime-bar"]').text()).toContain('65.0%')
    expect(wrapper.text()).toContain('Δ热 +14.5')
    expect(wrapper.text()).toContain('位 +3')
    expect(wrapper.text()).toContain('速 +0.42')
    expect(wrapper.text()).toContain('补涨')
    expect(wrapper.text()).toContain('4板')
    expect(wrapper.text()).toContain('一字')
    expect(wrapper.find('.sec-groups').attributes('role')).toBe('listbox')

    await wrapper.get('.scanner__search-in').setValue('no-match')
    expect(wrapper.findAll('.sec-card')).toHaveLength(0)
    expect(wrapper.text()).toContain('无匹配，请清空筛选')
    await wrapper.setProps({ activeTab: 'auction' })
    expect(wrapper.text()).toContain('匹配 0')
    expect(wrapper.text()).toContain('无匹配，请清空筛选')
    await wrapper.get('.scanner__search-clr').trigger('click')
    expect(wrapper.find('.auc-list').exists()).toBe(true)

    // Virtualization activates when rows > 80
    const manyTickets = Array.from({ length: 95 }, (_, idx) =>
      makeTicket({ id: `sig-${idx}`, symbol: `${String(600000 + idx)}.SH`, score: 90 - (idx % 10) }),
    )
    await wrapper.setProps({ activeTab: 'signals', tabTickets: manyTickets, selectedId: 'sig-0' })
    await flushPromises()
    expect(wrapper.findAll('.sig-row').length).toBeLessThan(95)
  })
})

describe('DeckOpsDrawer', () => {
  it('enforces Closeout data honesty: renders — / — and 买 — · 卖 — when offline or unverified (NEVER 0 / 0 or 0.00)', async () => {
    wrapper = mount(DeckOpsDrawer, {
      props: {
        activeTab: 'closeout',
        book: 'SIM',
        activeSymbol: '600519.SH',
        accountOk: false,
        positionsOk: false,
        tradeReady: false,
        signalReady: false,
        realized: null,
        unrealized: null,
        cash: null,
        holdingRows: [],
        todayQtyOf: new Map(),
        orders: [],
        fills: [],
        signalsTotal: 0,
        signalsExecuted: 0,
        signalsExpired: 0,
        missedCount: 0,
        isViewer: false,
        cancelBusyId: '',
        microstructure: null,
        alerts: [],
        alertsReady: false,
        offline: true,
      },
    })

    expect(wrapper.find('[data-testid="closeout-fills"]').text()).toBe('— / —')
    expect(wrapper.find('[data-testid="closeout-amounts"]').text()).toBe('买 — · 卖 —')
    expect(wrapper.find('[data-testid="closeout-orders"]').text()).toBe('—')
    expect(wrapper.find('[data-testid="closeout-signals"]').text()).toBe('— / —')
    expect(wrapper.find('[data-testid="closeout-pnl"]').text()).toBe('—')
    expect(wrapper.text()).not.toContain('0 / 0')
    expect(wrapper.text()).not.toContain('0.00')

    // When online & verified with real fills, renders actual counts/amounts;
    // candidatesReady=false still renders 漏选 — (never 0) even when signalReady=true
    await wrapper.setProps({
      offline: false,
      tradeReady: true,
      signalReady: true,
      candidatesReady: false,
      accountOk: true,
      realized: 1250.5,
      unrealized: -320,
      fills: [
        { id: 'f1', symbol: '600519.SH', side: 'buy', price: 1500, qty: 100, amount: 150000, time: new Date().toISOString() } as never,
        // 接口返回最近几百笔，往日的不能算进「今日成交」。
        { id: 'f0', symbol: '600519.SH', side: 'sell', price: 1490, qty: 100, amount: 149000, time: '2026-01-05T09:35:00+08:00' } as never,
      ],
      orders: [{ id: 'o1', symbol: '600519.SH', side: 'buy', status: 'filled', price: 1500, volume: 100, filled: 100, createdAt: new Date().toISOString() } as never],
      signalsTotal: 4,
      signalsExecuted: 2,
      missedCount: 0,
    })
    expect(wrapper.find('[data-testid="closeout-fills"]').text()).toBe('1 / 0')
    expect(wrapper.find('[data-testid="closeout-signals"]').text()).toBe('2 / 4')
    expect(wrapper.find('[data-testid="closeout-missed"]').text()).toContain('漏选 —')

    await wrapper.setProps({ candidatesReady: true, missedCount: 3 })
    expect(wrapper.find('[data-testid="closeout-missed"]').text()).toContain('漏选 3')
  })

  it('runs 30s intraday drop 3-way diagnosis and displays BOCPD P_cp + Fake-Breakout alerts', async () => {
    const dropResp: DropDiagnoseResponse = {
      symbol: '600519.SH',
      asOf: '2026-12-24T10:16:00+08:00',
      held: true,
      quantity: 200,
      availableShares: 200,
      avgCost: 1500,
      dropClass: 'IdiosyncraticDump',
      action: 'immediate_stop_loss',
      sellRatio: 1,
      recommendedShares: 200,
      orderStyle: 'best5_cancel',
      confidence: 0.91,
      reason: 'OFI 翻负 + VPIN 94% 分位 + BOCPD 变点确认',
      missingInputs: [],
      triggeredExitTier: 'P4',
      triggeredExitKind: 'drop_stop',
    }
    mocks.diagnoseIntradayDrop.mockResolvedValueOnce(dropResp)

    const holding: HoldingRow = {
      symbol: '600519.SH',
      quantity: 200,
      available: 200,
      avgCost: 1500,
      lastPrice: 1470,
      pnl: -6000,
      pnlPct: -0.02,
      stop: 1450,
      take: 1620,
      toStop: -0.0136,
      toTake: 0.102,
      stopHit: false,
    }

    wrapper = mount(DeckOpsDrawer, {
      props: {
        activeTab: 'holdings',
        book: 'SIM',
        activeSymbol: '600519.SH',
        accountOk: true,
        positionsOk: true,
        tradeReady: true,
        signalReady: true,
        realized: 0,
        unrealized: -6000,
        cash: 100000,
        holdingRows: [holding],
        todayQtyOf: new Map(),
        orders: [],
        fills: [],
        signalsTotal: 1,
        signalsExecuted: 1,
        signalsExpired: 0,
        missedCount: 0,
        isViewer: false,
        cancelBusyId: '',
        microstructure: makeMicrostructure(),
        alerts: [],
        alertsReady: true,
        offline: false,
      },
    })

    // Click 30s diagnosis button on holding row
    const diagBtn = wrapper.findAll('.ops-tbl button').find((b) => b.text().includes('30s 诊断'))!
    await diagBtn.trigger('click')
    await flushPromises()

    expect(mocks.diagnoseIntradayDrop).toHaveBeenCalledTimes(1)
    expect(wrapper.text()).toContain('个股独立派发')
    expect(wrapper.text()).toContain('91.0%')

    // Click deterministic prefill sell button (includes holding lastPrice 1470)
    const prefillBtn = wrapper.findAll('.diag-card button').find((b) => b.text().includes('预填卖单试算'))!
    await prefillBtn.trigger('click')
    expect(wrapper.emitted('prefill-sell')?.[0]).toEqual([{ symbol: '600519.SH', shares: 200, price: 1470 }])

    // Switch to Tab 3: Plan & BOCPD / Fake-Breakout alerts
    await wrapper.setProps({ activeTab: 'plan' })
    await flushPromises()
    expect(wrapper.find('[data-testid="bocpd-prob"]').text()).toBe('82.0%')
    expect(wrapper.find('[data-testid="fake-breakout-alert"]').exists()).toBe(true)
  })
})

describe('DeckChartWorkspace', () => {
  it('separates compact header from Kronos/OFI subbar, avoids duplicate NtKline toolbar, syncs Kronos reload, and recovers offline -> online', async () => {
    // 默认周期随上海时间变（09:15–10:00 是分时），钉在盘中，否则每天这 45 分钟里跑必红。
    vi.useFakeTimers({ toFake: ['Date'], now: new Date('2026-12-24T10:30:00+08:00') })
    mocks.getFactors.mockResolvedValue([
      {
        symbol: '600519.SH',
        kind: 'close',
        stale: false,
        values: [
          { name: 'kronos_up_prob', value: 0.68 },
          { name: 'kronos_vol_amp', value: 1.25 },
        ],
      },
    ])

    wrapper = mount(DeckChartWorkspace, {
      props: {
        symbol: '600519.SH',
        quote: null,
        ticket: makeTicket(),
        position: null,
        microstructure: makeMicrostructure(),
        offline: false,
      },
      global: { stubs: { NtKline: NtKlineStub } },
    })
    await flushPromises()

    // Compact 34px header does not crowd Kronos or OFI/VPIN pill; they live in .chart-ws__subbar
    expect(wrapper.find('.chart-ws__head .kronos-btn').exists()).toBe(false)
    expect(wrapper.find('.chart-ws__head .micro-pill').exists()).toBe(false)
    expect(wrapper.find('.chart-ws__subbar .kronos-btn').exists()).toBe(true)
    expect(wrapper.find('.chart-ws__subbar .micro-pill').text()).toContain('假突破背离')

    const kline = () => wrapper!.find('.nt-kline-stub')
    expect(kline().exists()).toBe(true)
    expect(kline().attributes('data-toolbar')).toBe('false')
    expect(kline().attributes('data-freq')).toBe('5m')
    expect(kline().attributes('data-has-kronos')).toBe('true')

    // Switch to 分时 -> mode="timeshare"
    const freqBtns = wrapper.findAll('.freq-btn')
    await freqBtns[0]!.trigger('click')
    await flushPromises()
    expect(kline().attributes('data-mode')).toBe('timeshare')

    // Toggle Kronos off clears forecast; re-enabling via NtKline toggle-kronos re-fetches Kronos
    await wrapper.find('.kronos-btn').trigger('click')
    expect(kline().attributes('data-kronos')).toBe('false')
    expect(kline().attributes('data-has-kronos')).toBe('false')

    mocks.getFactors.mockClear()
    wrapper.findComponent(NtKlineStub).vm.$emit('toggle-kronos', true)
    await flushPromises()
    expect(mocks.getFactors).toHaveBeenCalledWith('600519.SH', 'close', expect.objectContaining({ signal: expect.any(AbortSignal) }))
    expect(kline().attributes('data-kronos')).toBe('true')
    expect(kline().attributes('data-has-kronos')).toBe('true')

    // F10 & AI buttons emit cleanly
    const actBtns = wrapper.findAll('.act-btn')
    await actBtns[0]!.trigger('click')
    expect(wrapper.emitted('open-f10')?.[0]).toEqual(['600519.SH'])
    await actBtns[1]!.trigger('click')
    expect(wrapper.emitted('open-ai')).toHaveLength(1)

    // Offline settlement resolves cleanly to .nt-offline-state (zero infinite skeleton)
    mocks.getBars.mockRejectedValueOnce(new TypeError('Failed to fetch'))
    await wrapper.setProps({ symbol: '300750.SZ', offline: true })
    await flushPromises()
    expect(wrapper.find('.nt-offline-state').exists()).toBe(true)
    expect(wrapper.text()).toContain('价格 —')

    // Offline -> Online recovery clears chartOffline and reloads bars automatically
    mocks.getBars.mockResolvedValueOnce([
      { time: '2026-12-24T10:00:00+08:00', open: 210, high: 215, low: 209, close: 214, volume: 3000, amount: 642000 },
    ])
    await wrapper.setProps({ offline: false })
    await flushPromises()
    expect(wrapper.find('.nt-offline-state').exists()).toBe(false)
    expect(kline().exists()).toBe(true)
  })
})
