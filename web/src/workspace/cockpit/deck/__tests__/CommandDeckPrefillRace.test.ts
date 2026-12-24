import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { QuoteView } from '@/api/market'
import { resetReachabilityState } from '@/utils/offline-guard'
import CommandDeckView from '../../CommandDeckView.vue'

const mocks = vi.hoisted(() => ({
  getQuote: vi.fn(),
  getIntradayAlerts: vi.fn(),
  fetchAuctionBoard: vi.fn(),
  fetchMicrostructure: vi.fn(),
  fetchSectorRoles: vi.fn(),
  getBriefing: vi.fn(),
  getConfigValues: vi.fn(),
  listSources: vi.fn(),
  getRiskReport: vi.fn(),
  listCandidates: vi.fn(),
  getDayPnl: vi.fn(),
  probe: vi.fn(),
  prefillSpy: vi.fn(),
  chartRefreshSpy: vi.fn(),
}))

vi.mock('@/api/market', () => ({
  getQuote: mocks.getQuote,
  getIntradayAlerts: mocks.getIntradayAlerts,
}))

vi.mock('@/api/deep', () => ({
  fetchAuctionBoard: mocks.fetchAuctionBoard,
  fetchMicrostructure: mocks.fetchMicrostructure,
  fetchSectorRoles: mocks.fetchSectorRoles,
}))

vi.mock('@/api/brain', () => ({ getBriefing: mocks.getBriefing }))
vi.mock('@/api/config', () => ({ getConfigValues: mocks.getConfigValues }))
vi.mock('@/api/datahub', () => ({ listSources: mocks.listSources }))
vi.mock('@/api/risk', () => ({ getRiskReport: mocks.getRiskReport }))
vi.mock('@/api/strategy', () => ({ listCandidates: mocks.listCandidates }))
vi.mock('@/api/trade', () => ({ cancelOrder: vi.fn(), getDayPnl: mocks.getDayPnl }))
vi.mock('@/api/automation', () => ({ createPlan: vi.fn() }))
vi.mock('@/ws/hub', () => ({ isLive: () => true, link: { health: 'ok', ws: 'open', sync: 'ready', error: '' } }))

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
  emits: ['prefill-sell', 'update:activeTab'],
  template: '<div class="ops-drawer-stub" />',
}

const TelemetryStub = {
  name: 'DeckTelemetryStrip',
  emits: ['refresh', 'update:override', 'focus-session', 'select-node', 'open-intel'],
  template: '<div class="telemetry-stub" />',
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
  mocks.fetchAuctionBoard.mockResolvedValue({ found: false, items: [] })
  mocks.fetchMicrostructure.mockResolvedValue({ found: false })
  mocks.fetchSectorRoles.mockResolvedValue({ found: false, sectors: [] })
  mocks.getBriefing.mockResolvedValue(null)
  mocks.getConfigValues.mockResolvedValue({})
  mocks.listSources.mockResolvedValue([])
  mocks.getRiskReport.mockResolvedValue({ rejected: 0 })
  mocks.listCandidates.mockResolvedValue([])
  mocks.getDayPnl.mockResolvedValue(null)
})

afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
})

describe('CommandDeckView prefill & recovery regressions', () => {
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
})
