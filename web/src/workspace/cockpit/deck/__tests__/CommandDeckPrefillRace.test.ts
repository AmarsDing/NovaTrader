import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { QuoteView } from '@/api/market'
import { useSignalsStore } from '@/stores/signals'
import { useSymbolStore } from '@/stores/symbol'
import { resetReachabilityState } from '@/utils/offline-guard'
import CommandDeckView from '../../CommandDeckView.vue'

const mocks = vi.hoisted(() => ({
  getQuote: vi.fn(),
  getIntradayAlerts: vi.fn(),
  getLadder: vi.fn(),
  getLimitPremium: vi.fn(),
  fetchAuctionBoard: vi.fn(),
  fetchMicrostructure: vi.fn(),
  fetchSectorRoles: vi.fn(),
  getBriefing: vi.fn(),
  getConfigValues: vi.fn(),
  listSources: vi.fn(),
  getRiskReport: vi.fn(),
  previewOrder: vi.fn(),
  listCandidates: vi.fn(),
  getDayPnl: vi.fn(),
  subscribe: vi.fn(),
  onPush: vi.fn(),
  probe: vi.fn(),
  prefillSpy: vi.fn(),
  chartRefreshSpy: vi.fn(),
  wsPushHandler: null as ((msg: unknown) => void) | null,
}))

vi.mock('@/api/market', () => ({
  getQuote: mocks.getQuote,
  getIntradayAlerts: mocks.getIntradayAlerts,
  getLadder: mocks.getLadder,
  getLimitPremium: mocks.getLimitPremium,
}))

vi.mock('@/api/deep', () => ({
  fetchAuctionBoard: mocks.fetchAuctionBoard,
  fetchMicrostructure: mocks.fetchMicrostructure,
  fetchSectorRoles: mocks.fetchSectorRoles,
}))

vi.mock('@/api/brain', () => ({ getBriefing: mocks.getBriefing }))
vi.mock('@/api/config', () => ({ getConfigValues: mocks.getConfigValues }))
vi.mock('@/api/datahub', () => ({ listSources: mocks.listSources }))
vi.mock('@/api/risk', () => ({ getRiskReport: mocks.getRiskReport, previewOrder: mocks.previewOrder }))
vi.mock('@/api/strategy', () => ({ listCandidates: mocks.listCandidates }))
vi.mock('@/api/trade', () => ({ cancelOrder: vi.fn(), getDayPnl: mocks.getDayPnl }))
vi.mock('@/api/automation', () => ({ createPlan: vi.fn() }))
vi.mock('@/ws/hub', () => ({
  isLive: () => true,
  link: { health: 'ok', ws: 'open', sync: 'ready', error: '' },
  subscribe: mocks.subscribe,
  onPush: mocks.onPush,
}))

vi.mock('@/utils/offline-guard', async () => {
  const actual = await vi.importActual<typeof import('@/utils/offline-guard')>('@/utils/offline-guard')
  return {
    ...actual,
    useBackendReachability: () => ({
      ...actual.useBackendReachability(),
      probe: mocks.probe,
    }),
  }
})

const ExecDockStub = {
  name: 'DeckExecutionDock',
  setup(_: unknown, { expose }: { expose: (exposed: Record<string, unknown>) => void }) {
    expose({ prefill: mocks.prefillSpy })
    return {}
  },
  template: '<div class="exec-dock-stub" />',
}

const ChartWsStub = {
  name: 'DeckChartWorkspace',
  setup(_: unknown, { expose }: { expose: (exposed: Record<string, unknown>) => void }) {
    expose({ refresh: mocks.chartRefreshSpy })
    return {}
  },
  template: '<div class="chart-ws-stub" />',
}

const OpsDrawerStub = {
  name: 'DeckOpsDrawer',
  emits: ['pick-holding', 'prefill-sell', 'update:activeTab'],
  template: '<div class="ops-drawer-stub" />',
}

const TelemetryStub = {
  name: 'DeckTelemetryStrip',
  emits: ['refresh', 'update:override', 'focus-session', 'select-node', 'select-symbol', 'open-intel'],
  template: '<div class="telemetry-stub" />',
}

const ScannerStub = {
  name: 'DeckScannerColumn',
  props: ['activeTab', 'activeSymbol', 'selectedId', 'liveQuotes'],
  emits: ['update:activeTab', 'select-ticket', 'select-symbol', 'stage-buy', 'refresh-scanner'],
  template: '<div class="scanner-stub" :data-tab="activeTab" :data-sym="activeSymbol" />',
}

const EvidenceDockStub = {
  name: 'DeckEvidenceDock',
  props: { activeTab: String, hideHeader: Boolean },
  emits: ['hitl-status', 'update:activeTab', 'open-ai', 'hitl-decided'],
  template: '<div class="evidence-dock-stub" :data-tab="activeTab" :data-hide-header="String(hideHeader)" />',
}

let wrapper: VueWrapper | undefined

function makeQuote(symbol: string, last: number): QuoteView {
  return {
    symbol,
    name: '测试标的',
    market: 'SZ',
    tradeStatus: 'NORMAL',
    last,
    chg: 1,
    pctChg: 0.5,
    open: last - 1,
    high: last + 1,
    low: last - 2,
    prevClose: last - 1,
    volume: 10000,
    amount: 1000000,
    turnoverRate: 1,
    amplitude: 2,
    bid: [{ price: last - 0.01, volume: 100 }],
    ask: [{ price: last + 0.01, volume: 100 }],
    peTtm: 20,
    pb: 3,
    circMv: 1e10,
    totalMv: 1e10,
    limitUp: last * 1.1,
    limitDown: last * 0.9,
    noLimit: false,
    high52w: null,
    low52w: null,
    volumeRatio: 1.2,
    source: 'snap',
    asOf: '2026-12-24T10:15:00+08:00',
    stale: false,
    found: true,
  }
}

beforeEach(() => {
  setActivePinia(createPinia())
  resetReachabilityState()
  vi.resetAllMocks()
  mocks.probe.mockResolvedValue(true)
  mocks.getQuote.mockImplementation(async (sym: string) => makeQuote(sym, 212.5))
  mocks.getIntradayAlerts.mockResolvedValue([])
  mocks.getLadder.mockResolvedValue({ days: [], total: [] })
  mocks.getLimitPremium.mockResolvedValue({ tradeDate: '2026-12-24', found: false, live: false, summary: null, days: [], rows: [], asOf: '' })
  mocks.fetchAuctionBoard.mockResolvedValue({ found: false, items: [] })
  mocks.fetchMicrostructure.mockResolvedValue({ found: false })
  mocks.fetchSectorRoles.mockResolvedValue({ found: false, sectors: [] })
  mocks.getBriefing.mockResolvedValue(null)
  mocks.getConfigValues.mockResolvedValue({})
  mocks.listSources.mockResolvedValue([])
  mocks.getRiskReport.mockResolvedValue({ rejected: 0 })
  mocks.previewOrder.mockResolvedValue({ approved: true, adjusted: false, volume: 100, reason: '', blockRule: '' })
  mocks.listCandidates.mockResolvedValue([])
  mocks.getDayPnl.mockResolvedValue(null)
  mocks.subscribe.mockImplementation(() => () => {})
  mocks.wsPushHandler = null
  mocks.onPush.mockImplementation((fn: (msg: unknown) => void) => {
    mocks.wsPushHandler = fn
    return () => {
      mocks.wsPushHandler = null
    }
  })
})

afterEach(() => {
  vi.useRealTimers()
  wrapper?.unmount()
  wrapper = undefined
})

describe('CommandDeckView prefill & recovery regressions', () => {
  it('快查先核对代码与行情，未找到时不联动主图或预填', async () => {
    wrapper = mount(CommandDeckView, {
      global: { stubs: {
        DeckExecutionDock: ExecDockStub, DeckChartWorkspace: ChartWsStub, DeckOpsDrawer: OpsDrawerStub,
        DeckTelemetryStrip: TelemetryStub, DeckScannerColumn: ScannerStub, DeckEvidenceDock: true,
      } },
    })
    await flushPromises()
    const dock = wrapper.findComponent(ExecDockStub)
    const lookup = async (code: string) => {
      dock.vm.$emit('update:manualCodeInput', code)
      dock.vm.$emit('lookup')
      await flushPromises()
    }
    mocks.getQuote.mockClear()
    mocks.prefillSpy.mockClear()
    await lookup('ABC')
    await lookup('999999')
    expect(mocks.getQuote).not.toHaveBeenCalled()
    mocks.getQuote.mockResolvedValueOnce({ ...makeQuote('600000.SH', 0), found: false })
    await lookup('600000')
    expect(wrapper.get('.scanner-stub').attributes('data-sym')).toBe('')
    expect(mocks.prefillSpy).not.toHaveBeenCalled()
    await lookup('000001')
    expect(wrapper.get('.scanner-stub').attributes('data-sym')).toBe('000001.SZ')
    expect(mocks.prefillSpy).toHaveBeenCalledWith(expect.objectContaining({ symbol: '000001.SZ', volume: 100 }))
  })

  it('preserves explicit sell volume on emergency 30s prefill-sell even after async getQuote resolves', async () => {
    let resolveDelayedQuote!: (q: QuoteView) => void
    const delayedQuote = new Promise<QuoteView>((resolve) => {
      resolveDelayedQuote = resolve
    })

    wrapper = mount(CommandDeckView, {
      global: {
        stubs: {
          DeckExecutionDock: ExecDockStub,
          DeckChartWorkspace: ChartWsStub,
          DeckOpsDrawer: OpsDrawerStub,
          DeckTelemetryStrip: TelemetryStub,
          DeckScannerColumn: true,
          DeckEvidenceDock: true,
        },
      },
    })
    await flushPromises()
    mocks.prefillSpy.mockClear()

    // Next quote call for 300750.SZ is delayed to simulate race condition
    mocks.getQuote.mockImplementationOnce(() => delayedQuote)

    // Trader clicks 预填卖单试算 for 500 shares of 300750.SZ
    wrapper.findComponent(OpsDrawerStub).vm.$emit('prefill-sell', { symbol: '300750.SZ', shares: 500 })
    await flushPromises()

    expect(mocks.prefillSpy).toHaveBeenCalledWith({
      symbol: '300750.SZ',
      side: 'sell',
      volume: 500,
    })

    // Delayed getQuote resolves -> must update price ONLY and MUST NOT overwrite volume with minBuyLot(100)
    resolveDelayedQuote(makeQuote('300750.SZ', 218.8))
    await flushPromises()

    const lastCall = mocks.prefillSpy.mock.calls[mocks.prefillSpy.mock.calls.length - 1]![0] as Record<string, unknown>
    expect(lastCall).toEqual({
      symbol: '300750.SZ',
      side: 'sell',
      price: 218.8,
    })
    expect('volume' in lastCall).toBe(false)
  })

  it('triggers DeckChartWorkspace.refresh() on top telemetry strip manual refresh', async () => {
    wrapper = mount(CommandDeckView, {
      global: {
        stubs: {
          DeckExecutionDock: ExecDockStub,
          DeckChartWorkspace: ChartWsStub,
          DeckOpsDrawer: OpsDrawerStub,
          DeckTelemetryStrip: TelemetryStub,
          DeckScannerColumn: true,
          DeckEvidenceDock: true,
        },
      },
    })
    await flushPromises()
    mocks.chartRefreshSpy.mockClear()

    wrapper.findComponent(TelemetryStub).vm.$emit('refresh')
    await flushPromises()

    expect(mocks.chartRefreshSpy).toHaveBeenCalledTimes(1)
  })

  it('surfaces live HITL countdown badge in unified right-column tab header and auto-switches back to exec on prefill-sell', async () => {
    wrapper = mount(CommandDeckView, {
      global: {
        stubs: {
          DeckExecutionDock: ExecDockStub,
          DeckChartWorkspace: ChartWsStub,
          DeckOpsDrawer: OpsDrawerStub,
          DeckTelemetryStrip: TelemetryStub,
          DeckScannerColumn: true,
          DeckEvidenceDock: EvidenceDockStub,
        },
      },
    })
    await flushPromises()

    // Right column unified tabs: 下单执行 | 归因排雷 | 红蓝对抗 | HITL
    const rightTabs = wrapper.findAll('.right-tab')
    expect(rightTabs).toHaveLength(4)
    expect(rightTabs[0]!.classes()).toContain('is-active')

    // Evidence dock emits live HITL status -> count + MM:SS countdown badge surfaces in header immediately
    wrapper.findComponent(EvidenceDockStub).vm.$emit('hitl-status', {
      count: 2,
      remainingSec: 115,
      tone: 'accent',
      expired: false,
    })
    await flushPromises()
    expect(wrapper.find('.right-hitl-cnt').text()).toBe('(2)')
    expect(wrapper.find('.right-hitl-ttl').text()).toBe('01:55')

    // Click HITL tab -> switches right column to hitl evidence tab
    await rightTabs[3]!.trigger('click')
    expect(rightTabs[3]!.classes()).toContain('is-active')
    expect(wrapper.findComponent(EvidenceDockStub).props('activeTab')).toBe('hitl')
    expect(wrapper.findComponent(EvidenceDockStub).props('hideHeader')).toBe(true)

    // Emergency prefill-sell auto-switches right column back to 下单执行
    wrapper.findComponent(OpsDrawerStub).vm.$emit('prefill-sell', { symbol: '300750.SZ', shares: 300 })
    await flushPromises()
    expect(rightTabs[0]!.classes()).toContain('is-active')
  })

  it('resets manualSide to buy on selectSymbol after inspecting a holding and supports 1-click stage-buy (autoExecute=false)', async () => {
    wrapper = mount(CommandDeckView, {
      global: {
        stubs: {
          DeckExecutionDock: ExecDockStub,
          DeckChartWorkspace: ChartWsStub,
          DeckOpsDrawer: OpsDrawerStub,
          DeckTelemetryStrip: TelemetryStub,
          DeckScannerColumn: ScannerStub,
          DeckEvidenceDock: true,
        },
      },
    })
    await flushPromises()
    mocks.prefillSpy.mockClear()

    // Inspect holding -> manualSide becomes 'sell'
    wrapper.findComponent(OpsDrawerStub).vm.$emit('pick-holding', '600519.SH')
    await flushPromises()
    expect(mocks.prefillSpy).toHaveBeenLastCalledWith(expect.objectContaining({ symbol: '600519.SH', side: 'sell' }))

    // Click bullish auction / sector leader -> selectSymbol MUST reset manualSide back to 'buy'
    mocks.prefillSpy.mockClear()
    wrapper.findComponent(ScannerStub).vm.$emit('select-symbol', '300750.SZ')
    await flushPromises()
    expect(mocks.prefillSpy).toHaveBeenLastCalledWith(
      expect.objectContaining({ symbol: '300750.SZ', side: 'buy', price: 212.5, volume: 100 }),
    )

    // 1-click stage-buy on scanner row -> switches to exec & prefills buy without auto-executing
    mocks.prefillSpy.mockClear()
    wrapper.findComponent(ScannerStub).vm.$emit('stage-buy', { symbol: '002475.SZ', price: 32.5, autoExecute: false })
    await flushPromises()
    expect(mocks.prefillSpy).toHaveBeenCalledWith(
      expect.objectContaining({ symbol: '002475.SZ', side: 'buy', price: 32.5, volume: 100 }),
    )
  })

  it('switches cleanly into manualMode on external symbolStore jump even when a signal is selected, while suppressing self-echo', async () => {
    const sigStore = useSignalsStore()
    vi.spyOn(sigStore, 'refresh').mockResolvedValue(true)
    sigStore.ready = true
    sigStore.items = [
      {
        id: 'sig-900',
        book: 'paper',
        strategyVersionId: 'v1',
        symbol: '600519.SH',
        name: '贵州茅台',
        side: 'buy',
        strategy: 'first_board_weak2strong',
        entry: 1500,
        entryLow: 1495,
        entryHigh: 1505,
        stop: 1450,
        take: 1620,
        score: 88,
        ruleScore: 84,
        aiScore: 90,
        degraded: false,
        highValue: true,
        evidence: [],
        reason: '突破',
        status: 'approved',
        dims: {},
        time: '2026-12-24T09:35:00+08:00',
        tradeDate: '2026-12-24',
        atr: 20,
        positionPct: 0.1,
        validUntil: '2026-12-24T14:30:00+08:00',
        holdDaysMax: 3,
        exitKind: '',
        exitPrice: null,
        pnlPct: null,
        hasPnl: false,
        holdingDays: null,
        traceId: 't-900',
        closedAt: '',
      },
    ]

    wrapper = mount(CommandDeckView, {
      global: {
        stubs: {
          DeckExecutionDock: ExecDockStub,
          DeckChartWorkspace: ChartWsStub,
          DeckOpsDrawer: OpsDrawerStub,
          DeckTelemetryStrip: TelemetryStub,
          DeckScannerColumn: ScannerStub,
          DeckEvidenceDock: true,
        },
      },
    })
    await flushPromises()
    expect(wrapper.findComponent(ScannerStub).props('selectedId')).toBe('sig-900')

    // External jump from CommandPalette / F10 / Lane 2 while sig-900 is selected
    const symStore = useSymbolStore()
    symStore.setSymbol('300750.SZ', 'command-palette')
    await flushPromises()

    expect(wrapper.findComponent(ScannerStub).props('selectedId')).toBe('')
    expect(wrapper.findComponent(ScannerStub).props('activeSymbol')).toBe('300750.SZ')

    // Self-echo from command-deck with forceSelfRefetch: false does not refetch
    mocks.getQuote.mockClear()
    symStore.setSymbol('300750.SZ', 'command-deck', undefined, false)
    await flushPromises()
    expect(mocks.getQuote).not.toHaveBeenCalled()
  })

  it('handles nt:prefill-order-trial with entry/stop/take + M08 dry-run preview (never auto-executes) and subscribes narrowed WS symbols', async () => {
    const sigStore = useSignalsStore()
    vi.spyOn(sigStore, 'refresh').mockResolvedValue(true)
    sigStore.ready = true
    sigStore.items = [
      {
        id: 'sig-1',
        book: 'paper',
        strategyVersionId: 'v1',
        symbol: '002475.SZ',
        name: '立讯精密',
        side: 'buy',
        strategy: 'pullback_dip',
        entry: 30,
        entryLow: 29.8,
        entryHigh: 30.2,
        stop: 28.5,
        take: 34,
        score: 85,
        ruleScore: 82,
        aiScore: 88,
        degraded: false,
        highValue: true,
        evidence: [],
        reason: '回踩确认',
        status: 'approved',
        dims: {},
        time: '2026-12-24T09:40:00+08:00',
        tradeDate: '2026-12-24',
        atr: 1.2,
        positionPct: 0.1,
        validUntil: '2026-12-24T14:30:00+08:00',
        holdDaysMax: 3,
        exitKind: '',
        exitPrice: null,
        pnlPct: null,
        hasPnl: false,
        holdingDays: null,
        traceId: 't-1',
        closedAt: '',
      },
    ]

    wrapper = mount(CommandDeckView, {
      global: {
        stubs: {
          DeckExecutionDock: ExecDockStub,
          DeckChartWorkspace: ChartWsStub,
          DeckOpsDrawer: OpsDrawerStub,
          DeckTelemetryStrip: TelemetryStub,
          DeckScannerColumn: ScannerStub,
          DeckEvidenceDock: true,
        },
      },
    })
    await flushPromises()

    // Narrowed WS subscription contains active + queued symbols + signal topic
    expect(mocks.subscribe).toHaveBeenCalledWith(
      'market',
      expect.objectContaining({ symbols: expect.arrayContaining(['002475.SZ']) }),
    )
    expect(mocks.subscribe).toHaveBeenCalledWith('signal')

    // Dispatch nt:prefill-order-trial (AI / F10 prefill)
    mocks.prefillSpy.mockClear()
    mocks.previewOrder.mockClear()
    window.dispatchEvent(
      new CustomEvent('nt:prefill-order-trial', {
        detail: {
          symbol: '300750.SZ',
          side: 'buy',
          entryPrice: 215.5,
          stopLoss: 205.0,
          takeProfit: 240.0,
          triggerTrial: true,
          readOnlyPrefill: true,
          autoExecute: false,
        },
      }),
    )
    await flushPromises()

    expect(mocks.prefillSpy).toHaveBeenCalledWith(
      expect.objectContaining({
        symbol: '300750.SZ',
        side: 'buy',
        price: 215.5,
        stopLoss: 205.0,
        takeProfit: 240.0,
        volume: 100,
      }),
    )
    expect(mocks.previewOrder).toHaveBeenCalledWith(
      expect.objectContaining({
        symbol: '300750.SZ',
        side: 'buy',
        price: 215.5,
        volume: 100,
      }),
    )
  })

  it('refreshes BOTH active quote and active chart on 30s fallback timer and routes brain spine node to Intel (mode-aware)', async () => {
    vi.useFakeTimers()
    mocks.getBriefing.mockResolvedValue({
      date: '2026-12-24',
      degraded: true,
      headline: '降级晨报',
      marketView: '谨慎观察',
      risks: [],
      watchlist: [],
      positions: [],
      news: [],
      reason: '',
      evidence: [],
      omittedCount: null,
      schemaVersion: 1,
      createdAt: '2026-12-24T08:30:00+08:00',
      summary: '',
      items: [],
      generatedAt: '',
      stale: false,
    })

    wrapper = mount(CommandDeckView, {
      props: { workspaceMode: 'cockpit' },
      global: {
        stubs: {
          DeckExecutionDock: ExecDockStub,
          DeckChartWorkspace: ChartWsStub,
          DeckOpsDrawer: OpsDrawerStub,
          DeckTelemetryStrip: TelemetryStub,
          DeckScannerColumn: ScannerStub,
          DeckEvidenceDock: true,
        },
      },
    })
    await flushPromises()

    // Even when briefing is degraded, clicking 'brain' spine node routes to Intel lane (mode-aware!)
    wrapper.findComponent(TelemetryStub).vm.$emit('select-node', 'brain')
    expect(wrapper.emitted('navigate')?.[0]).toEqual(['intel'])

    await wrapper.setProps({ workspaceMode: 'dock' })
    wrapper.findComponent(TelemetryStub).vm.$emit('select-node', 'brain')
    expect(wrapper.emitted('open-panel')?.[0]).toEqual(['intel'])

    // 30s fallback timer refreshes BOTH active quote AND active chart
    mocks.getQuote.mockClear()
    mocks.chartRefreshSpy.mockClear()
    await vi.advanceTimersByTimeAsync(30_000)
    await flushPromises()
    expect(mocks.getQuote).toHaveBeenCalled()
    expect(mocks.chartRefreshSpy).toHaveBeenCalledTimes(1)
  })

  it('propagates cross-track price/volume/preserveSignal across DeckOpsDrawer, DeckChartWorkspace, and IntelHubView', async () => {
    const sigStore = useSignalsStore()
    vi.spyOn(sigStore, 'refresh').mockResolvedValue(true)
    sigStore.ready = true
    sigStore.items = [
      {
        id: 'sig-cross-1',
        book: 'paper',
        strategyVersionId: 'v1',
        symbol: '600519.SH',
        name: '贵州茅台',
        side: 'buy',
        strategy: 'first_board_weak2strong',
        entry: 1500,
        entryLow: 1495,
        entryHigh: 1505,
        stop: 1450,
        take: 1620,
        score: 88,
        ruleScore: 84,
        aiScore: 90,
        degraded: false,
        highValue: true,
        evidence: [],
        reason: '突破',
        status: 'approved',
        dims: {},
        time: '2026-12-24T09:35:00+08:00',
        tradeDate: '2026-12-24',
        atr: 20,
        positionPct: 0.1,
        validUntil: '2026-12-24T14:30:00+08:00',
        holdDaysMax: 3,
        exitKind: '',
        exitPrice: null,
        pnlPct: null,
        hasPnl: false,
        holdingDays: null,
        traceId: 't-cross-1',
        closedAt: '',
      },
    ]

    wrapper = mount(CommandDeckView, {
      global: {
        stubs: {
          DeckExecutionDock: ExecDockStub,
          DeckChartWorkspace: ChartWsStub,
          DeckOpsDrawer: OpsDrawerStub,
          DeckTelemetryStrip: TelemetryStub,
          DeckScannerColumn: ScannerStub,
          DeckEvidenceDock: true,
        },
      },
    })
    await flushPromises()
    expect(wrapper.findComponent(ScannerStub).props('selectedId')).toBe('sig-cross-1')

    // 1. DeckChartWorkspace entry-line drag (preserveSignal: true) keeps selected signal intact
    mocks.prefillSpy.mockClear()
    window.dispatchEvent(
      new CustomEvent('nt:quick-price', {
        detail: {
          symbol: '600519.SH',
          price: 1502.5,
          side: 'buy',
          preserveSignal: true,
          autoExecute: false,
        },
      }),
    )
    await flushPromises()
    expect(wrapper.findComponent(ScannerStub).props('selectedId')).toBe('sig-cross-1')
    expect(mocks.prefillSpy).toHaveBeenCalledWith(
      expect.objectContaining({
        symbol: '600519.SH',
        side: 'buy',
        price: 1502.5,
        preserveSignal: true,
      }),
    )

    // 2. DeckChartWorkspace SL/TP drag forwards explicit sellable volume without clobbering to minBuyLot
    mocks.prefillSpy.mockClear()
    window.dispatchEvent(
      new CustomEvent('nt:quick-price', {
        detail: {
          symbol: '300750.SZ',
          price: 208.5,
          side: 'sell',
          volume: 500,
          autoExecute: false,
        },
      }),
    )
    await flushPromises()
    expect(mocks.prefillSpy).toHaveBeenCalledWith(
      expect.objectContaining({
        symbol: '300750.SZ',
        side: 'sell',
        price: 208.5,
        volume: 500,
      }),
    )

    // 3. DeckOpsDrawer prefill-sell propagates optional price alongside shares
    mocks.prefillSpy.mockClear()
    wrapper
      .findComponent(OpsDrawerStub)
      .vm.$emit('prefill-sell', { symbol: '300750.SZ', shares: 400, price: 211.2 })
    await flushPromises()
    expect(mocks.prefillSpy).toHaveBeenCalledWith(
      expect.objectContaining({
        symbol: '300750.SZ',
        side: 'sell',
        price: 211.2,
        volume: 400,
      }),
    )

    // 4. IntelHubView stageToCommand nt:cockpit-order propagates price
    mocks.prefillSpy.mockClear()
    window.dispatchEvent(
      new CustomEvent('nt:cockpit-order', {
        detail: {
          symbol: '002475.SZ',
          side: 'buy',
          price: 33.4,
          autoExecute: false,
        },
      }),
    )
    await flushPromises()
    expect(mocks.prefillSpy).toHaveBeenCalledWith(
      expect.objectContaining({
        symbol: '002475.SZ',
        side: 'buy',
        price: 33.4,
      }),
    )
  })

  it('30 秒定时刷新不改写用户已填的价和量；明确给出的卖价不被现价覆盖', async () => {
    vi.useFakeTimers()
    wrapper = mount(CommandDeckView, {
      global: {
        stubs: {
          DeckExecutionDock: ExecDockStub,
          DeckChartWorkspace: ChartWsStub,
          DeckOpsDrawer: OpsDrawerStub,
          DeckTelemetryStrip: TelemetryStub,
          DeckScannerColumn: true,
          DeckEvidenceDock: true,
        },
      },
    })
    await flushPromises()
    wrapper.findComponent(OpsDrawerStub).vm.$emit('prefill-sell', { symbol: '300750.SZ', shares: 500, price: 220 })
    await flushPromises()
    expect(mocks.prefillSpy.mock.calls.at(-1)![0]).toMatchObject({ symbol: '300750.SZ', side: 'sell', price: 220, volume: 500 })

    wrapper.findComponent(OpsDrawerStub).vm.$emit('pick-holding', '300750.SZ')
    await flushPromises()
    mocks.prefillSpy.mockClear()
    const quotesBefore = mocks.getQuote.mock.calls.length
    await vi.advanceTimersByTimeAsync(31_000)
    await flushPromises()
    expect(mocks.getQuote.mock.calls.length).toBeGreaterThan(quotesBefore)
    expect(mocks.prefillSpy).not.toHaveBeenCalled()
  })
})
