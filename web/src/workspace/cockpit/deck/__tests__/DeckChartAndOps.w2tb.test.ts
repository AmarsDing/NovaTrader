import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { AlgoParentOrder, DropDiagnoseResponse, PlaybookPosture, SymbolMicrostructureReport } from '@/api/deep'
import { useTradeStore } from '@/stores/trade'
import { resetReachabilityState } from '@/utils/offline-guard'
import type { DeskTicket } from '@/view/decision-desk'
import type { HoldingRow } from '@/view/deck-pulse'
import type { WsPushMessage } from '@/ws/hub'
import DeckChartWorkspace, {
  BOCPD_DANGER_THRESHOLD,
  BOCPD_WARN_THRESHOLD,
  defaultDeckChartFreq,
} from '../DeckChartWorkspace.vue'
import { highVpin, vpinLabel, vpinPercentile } from '../vpin'
import DeckOpsDrawer from '../DeckOpsDrawer.vue'

const mocks = vi.hoisted(() => ({
  getBars: vi.fn(),
  getIndicators: vi.fn(),
  getFactors: vi.fn(),
  getChipDistribution: vi.fn(),
  getRegRisk: vi.fn(),
  timeline: vi.fn(),
  diagnoseIntradayDrop: vi.fn(),
  fetchMicrostructure: vi.fn(),
  fetchPlaybooks: vi.fn(),
  listAlgoOrders: vi.fn(),
  cancelAlgoOrder: vi.fn(),
  fetchIntradayT0: vi.fn(),
  getDayPlan: vi.fn(),
  saveDayPlan: vi.fn(),
  updateLastSpy: vi.fn(),
  refitSpy: vi.fn(),
  subscribeSpy: vi.fn(),
  pushListeners: new Set<(msg: WsPushMessage) => void>(),
  live: true,
}))

vi.mock('@/api/market', () => ({
  getBars: mocks.getBars,
  getIndicators: mocks.getIndicators,
  getFactors: mocks.getFactors,
  getChipDistribution: mocks.getChipDistribution,
  getRegRisk: mocks.getRegRisk,
}))

vi.mock('@/api/intel', () => ({
  timeline: mocks.timeline,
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

vi.mock('@/ws/hub', () => ({
  isLive: () => mocks.live,
  link: { health: 'ok', ws: 'open', sync: 'ready', lastAt: null, error: '' },
  subscribe: (...args: unknown[]) => {
    mocks.subscribeSpy(...args)
    return () => {}
  },
  onPush: (fn: (msg: WsPushMessage) => void) => {
    mocks.pushListeners.add(fn)
    return () => mocks.pushListeners.delete(fn)
  },
}))

const NtKlineStub = {
  name: 'NtKline',
  props: ['bars', 'mode', 'freq', 'symbol', 'kronos', 'kronosEnabled', 'showToolbar', 'changePoints', 'divergenceBands', 'plotConfig', 'chipBands', 'volumeProfileEnabled', 'interactiveLines'],
  emits: ['toggle-kronos', 'adjust-price-line'],
  setup(_: unknown, { expose }: { expose: (exp: Record<string, unknown>) => void }) {
    expose({ updateLast: mocks.updateLastSpy, refit: mocks.refitSpy })
    return {}
  },
  template: '<div class="nt-kline-stub" :data-mode="mode" :data-freq="freq" />',
}

function makeTicket(overrides: Partial<DeskTicket> = {}): DeskTicket {
  return {
    id: 'sig-201',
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
    take: 1620,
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
    reasons: [],
    reason: '',
    evidence: [],
    risk: { requestedPct: 0.1, allowedPct: 0.1, rule: '', note: '' },
    closedNote: '',
    ...overrides,
  }
}

function makeMicro(symbol: string, bocpdProb = 0.72): SymbolMicrostructureReport {
  return {
    symbol,
    name: symbol,
    found: true,
    asOf: '2026-12-24T10:15:00+08:00',
    stale: false,
    barFreq: '1m',
    barCount: 30,
    snapshotCount: 60,
    degraded: false,
    degradeReasons: [],
    window: { code: 'W2', name: '主升确认', timeRange: '09:45-10:30', semantics: '', riskBias: 'high_alpha', windowIndex: 2 },
    ofiWobi: { ofi: -0.62, rawOfi: -100, level1Ofi: -0.5, wobi: -0.4, top5Obi: -0.5, levelsUsed: 5, degraded: false, source: 'l1', degradeReason: '', available: true },
    vpin: { vpin: 0.81, percentileRank: 93, bucketVolume: 5000, bucketCount: 50, windowBuckets: 50, series: [], available: true },
    fakeBreakout: { detected: false, confidence: null, reasons: [], newHigh: false, degraded: false, top5Obi: -0.5, cancelToTradeRatio: 1.2, vpinPercentile: 93 },
    ewmaCusum: { posCusum: 0.1, negCusum: 2.1, maxCusum: 2.1, zScore: -1.8, threshold: 2.5, driftDetected: false, direction: 'none', samples: 30, available: true },
    bocpd: { changePointProb: bocpdProb, instantCpProb: bocpdProb, mapRunLength: 4, expectedRunLength: 5, probSeries: [], samples: 30, available: true },
  }
}

let wrapper: VueWrapper | undefined

beforeEach(() => {
  setActivePinia(createPinia())
  resetReachabilityState()
  vi.useFakeTimers()
  vi.setSystemTime(new Date('2026-12-24T10:15:00+08:00'))
  vi.resetAllMocks()
  mocks.pushListeners.clear()
  mocks.live = true
  mocks.getBars.mockResolvedValue([
    { time: '2026-12-24T10:00:00+08:00', open: 1500, high: 1505, low: 1498, close: 1502, volume: 1000, amount: 1502000 },
  ])
  mocks.getIndicators.mockResolvedValue([])
  mocks.getFactors.mockResolvedValue([])
  mocks.getChipDistribution.mockResolvedValue({ symbol: '600519.SH', status: 'ok', reason: '', profit: 0.72, avgCost: 1480, cost90Lo: 1420, cost90Hi: 1540, cost70Lo: 1450, cost70Hi: 1510, concentration90: 0.08, concentration70: 0.04, peakPrice: 1492, price: 1502, daysUsed: 60, cumTurnoverPct: 120, windowStart: '', windowEnd: '' })
  mocks.getRegRisk.mockResolvedValue({ symbol: '600519.SH', board: 'MAIN', st: false, threshold: 20, dev3: 15, dev10: 45, nextUp: 3.2, nextDown: -10, status: 'near', benchmark: 'index', benchmarkCode: '000001.SH', days: [] })
  mocks.timeline.mockResolvedValue({ sentiment: null, items: [] })
  mocks.fetchPlaybooks.mockResolvedValue({ account: 'SIM', evaluatedAt: '', haltNewOpens: false, haltSatelliteBuys: false, activeCrisisTier: null, crisisRecovering: false, effectivePosCap: null, blockedBuySymbols: [], severeAnomalyHoldings: [], triggeredCount: 0, armedCount: 0, highestSeverity: 'info', playbooks: [], auditLogs: [] })
  mocks.listAlgoOrders.mockResolvedValue([])
  mocks.fetchIntradayT0.mockResolvedValue({ account: 'SIM', asOf: '', shanghaiTime: '', forceFlatCutoff: '14:40', forceFlatActive: false, overnightBetaAdded: 0, eligibleCount: 0, openLegsCount: 0, totalRoundTripsToday: 2, mandatoryFlatSignals: [], positions: [] })
  mocks.getDayPlan.mockResolvedValue({ date: '2026-12-24', found: true, outlook: '关注主线首板', positionCap: 0.6, items: [], operator: 'trader1', updatedAt: '2026-12-24T08:40:00+08:00', check: { planned: 0, tradedPlanned: 0, items: [], offPlan: [] } })
})

afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
  vi.useRealTimers()
})

describe('DeckChartWorkspace W2-TB', () => {
  it('作战筹码开关同步主图，关闭清空，数据缺失时展示量分布', async () => {
    wrapper = mount(DeckChartWorkspace, {
      props: { symbol: '600519.SH', quote: null, ticket: null, position: null, microstructure: null },
      global: { stubs: { NtKline: NtKlineStub } },
    })
    await flushPromises()
    const chart = wrapper.findComponent(NtKlineStub)
    const button = wrapper.get('[data-testid="chip-overlay-btn"]')
    expect(chart.props()).toMatchObject({ showToolbar: false, volumeProfileEnabled: false, chipBands: null })

    await button.trigger('click')
    await flushPromises()
    expect(button.text()).toContain('1,492.00')
    expect(chart.props()).toMatchObject({
      volumeProfileEnabled: true,
      chipBands: { peakPrice: 1492, cost70Lo: 1450, cost70Hi: 1510, cost90Lo: 1420, cost90Hi: 1540 },
    })
    await button.trigger('click')
    expect(chart.props()).toMatchObject({ volumeProfileEnabled: false, chipBands: null })
    expect(button.attributes('aria-pressed')).toBe('false')

    mocks.getChipDistribution.mockResolvedValueOnce({ status: 'missing' })
    await button.trigger('click')
    await flushPromises()
    expect(chart.props()).toMatchObject({ volumeProfileEnabled: true, chipBands: null })
    expect(button.text()).toContain('可视区量分布')
  })

  it.each([
    [0.94, 'P0.94', false],
    [65.96, 'P65.96', false],
    [89, 'P89', false],
    [90, 'P90', true],
    [100, 'P100', true],
    [101, '—', false],
  ] as const)('uses the 0–100 VPIN percentile %s', (rank, label, high) => {
    const report = makeMicro('600519.SH', 0.72)
    report.vpin.percentileRank = rank
    expect(vpinLabel(vpinPercentile(report))).toBe(label)
    expect(highVpin(vpinPercentile(report))).toBe(high)
  })

  it('auto-defaults to ts during 09:15-10:00 CST and 5m outside, wires WS market ticks via BarAggregator -> NtKline.updateLast(), shows muted Kronos —, unified BOCPD, and 更多▾ 1m/15m/30m/60m', async () => {
    expect(defaultDeckChartFreq(new Date('2026-12-24T09:20:00+08:00').getTime())).toBe('ts')
    expect(defaultDeckChartFreq(new Date('2026-12-24T09:59:00+08:00').getTime())).toBe('ts')
    expect(defaultDeckChartFreq(new Date('2026-12-24T10:00:00+08:00').getTime())).toBe('5m')

    vi.setSystemTime(new Date('2026-12-24T09:30:00+08:00'))
    wrapper = mount(DeckChartWorkspace, {
      props: {
        symbol: '600519.SH',
        quote: null,
        ticket: makeTicket(),
        position: null,
        microstructure: makeMicro('600519.SH', 0.72),
        offline: false,
      },
      global: { stubs: { NtKline: NtKlineStub } },
    })
    await flushPromises()

    // 09:30 CST auto-defaults to timeshare ('ts') and subscribes narrowed market interest
    expect(wrapper.find('.nt-kline-stub').attributes('data-mode')).toBe('timeshare')
    expect(mocks.subscribeSpy).toHaveBeenCalledWith('market', { symbol: '600519.SH', freq: '1m' })

    // Muted 'Kronos —' when null (never fake 0)
    const kronosBtn = wrapper.find('[data-testid="kronos-toggle-btn"]')
    expect(kronosBtn.text()).toContain('Kronos —')
    expect(kronosBtn.classes()).toContain('is-muted')

    // Unified BOCPD threshold (0.72 >= 0.70 -> danger in both marker and subbar pill)
    expect(BOCPD_WARN_THRESHOLD).toBe(0.5)
    expect(BOCPD_DANGER_THRESHOLD).toBe(0.7)
    expect(wrapper.find('[data-testid="chart-bocpd-pill"]').classes()).toContain('is-danger')
    const cpProps = wrapper.findComponent(NtKlineStub).props('changePoints') as { severity: string }[]
    expect(cpProps[0]?.severity).toBe('danger')

    // Incoming narrowed WS market tick feeds component-scoped BarAggregator -> NtKline.updateLast()
    for (const fn of mocks.pushListeners) {
      fn({
        topic: 'market',
        data: {
          symbol: '600519.SH',
          freq: '1m',
          bar: { time: '2026-12-24T10:01:00+08:00', open: 1502, high: 1512, low: 1501, close: 1510, volume: 800, amount: 1208000 },
        },
      })
    }
    await flushPromises()
    expect(mocks.updateLastSpy).toHaveBeenCalledTimes(1)
    expect(mocks.updateLastSpy.mock.calls[0]![0]).toMatchObject({ close: 1510 })

    // Open 更多▾ dropdown and switch to 15m
    await wrapper.find('[data-testid="freq-more-btn"]').trigger('click')
    const items = wrapper.findAll('.freq-dropdown__item')
    expect(items.map((i) => i.text())).toEqual(['1m', '15m', '30m', '60m'])
    await items[1]!.trigger('click')
    await flushPromises()
    expect(wrapper.find('.nt-kline-stub').attributes('data-freq')).toBe('15m')
  })

  it('differentiates entry/order/SL-TP chart-drag semantics with autoExecute: false and T+1 次日生效 badge', async () => {
    const tradeStore = useTradeStore()
    tradeStore.orders = [
      { id: 'ord-99', account: 'SIM', symbol: '600519.SH', side: 'buy', status: 'submitted', price: 1490, volume: 300, filled: 0, reason: '' },
    ]
    const quickEvents: CustomEvent[] = []
    const onQuick = (ev: Event) => quickEvents.push(ev as CustomEvent)
    window.addEventListener('nt:quick-price', onQuick)

    wrapper = mount(DeckChartWorkspace, {
      props: {
        symbol: '600519.SH',
        quote: null,
        ticket: makeTicket(),
        position: { symbol: '600519.SH', quantity: 500, available: 200, avgCost: 1480, lastPrice: 1500 },
        microstructure: null,
        offline: false,
      },
      global: { stubs: { NtKline: NtKlineStub } },
    })
    await flushPromises()

    const klineVm = wrapper.findComponent(NtKlineStub).vm

    // 1. Entry drag out of [1495, 1505] -> preserves signalContext + warns out of range + autoExecute: false
    klineVm.$emit('adjust-price-line', { id: 'ticket-entry-sig-201', refId: 'sig-201', kind: 'order', oldPrice: 1500, newPrice: 1520, symbol: '600519.SH' })
    await flushPromises()
    expect(wrapper.find('[data-testid="drag-preview-bar"]').text()).toContain('超出信号区间')
    expect(quickEvents[quickEvents.length - 1]!.detail).toMatchObject({ preserveSignal: true, autoExecute: false, price: 1520 })

    // 2. Active order drag -> opens cancel-replace preview (does NOT immediately auto-execute)
    const countBeforeOrderDrag = quickEvents.length
    klineVm.$emit('adjust-price-line', { id: 'order-ord-99', refId: 'ord-99', kind: 'order', oldPrice: 1490, newPrice: 1495, symbol: '600519.SH' })
    await flushPromises()
    expect(quickEvents.length).toBe(countBeforeOrderDrag)
    expect(wrapper.find('[data-testid="drag-preview-bar"]').text()).toContain('撤改预览')
    expect(wrapper.find('[data-testid="drag-preview-bar"]').text()).toContain('300 股')

    // 3. SL drag with today-bought T+1 locked shares (500 total - 200 sellable = 300 locked) -> T+1 次日生效 badge + prefills 200 sellable
    klineVm.$emit('adjust-price-line', { id: 'ticket-stop-sig-201', refId: 'sig-201', kind: 'stop_loss', oldPrice: 1450, newPrice: 1440, symbol: '600519.SH' })
    await flushPromises()
    expect(wrapper.find('[data-testid="drag-t1-badge"]').text()).toBe('T+1 次日生效')
    expect(quickEvents[quickEvents.length - 1]!.detail).toMatchObject({ side: 'sell', volume: 200, autoExecute: false })

    window.removeEventListener('nt:quick-price', onQuick)
  })
})

describe('DeckOpsDrawer W2-TB', () => {
  it('renders ALL PB3 severeAnomalyHoldings badges + 尾盘减半试算, fetches non-active holding microstructure on 30s diagnose, mounts DeckHoldingRisk + Algo Parent tracker + DeckDayPlan + activeBook Closeout', async () => {
    const playbooks: PlaybookPosture = {
      account: 'SIM',
      evaluatedAt: '2026-12-24T14:30:00+08:00',
      haltNewOpens: false,
      haltSatelliteBuys: false,
      activeCrisisTier: null,
      crisisRecovering: false,
      effectivePosCap: null,
      blockedBuySymbols: [],
      severeAnomalyHoldings: [
        { symbol: '600519.SH', cumReturn10dPct: 96.5, cumReturn30dPct: 185.0, regNextUpHeadroomPct: 2.8, trimShares: 200, status: 'triggered' },
        { symbol: '300750.SZ', cumReturn10dPct: 91.2, cumReturn30dPct: 160.4, regNextUpHeadroomPct: 5.5, trimShares: 300, status: 'armed' },
      ],
      triggeredCount: 1,
      armedCount: 1,
      highestSeverity: 'high',
      playbooks: [],
      auditLogs: [],
    }

    const activeAlgo: AlgoParentOrder = {
      parentId: 'parent-1',
      account: 'SIM',
      symbol: '300750.SZ',
      side: 'buy',
      algo: 'UVWAP',
      status: 'active',
      totalVolume: 1000,
      availableVolume: null,
      filledVolume: 400,
      dispatchedVolume: 600,
      remainingVolume: 600,
      limitPrice: 220,
      urgency: 0.5,
      sliceIntervalSec: 60,
      participationCap: null,
      displayQty: null,
      aggressionTicks: null,
      maxReprices: null,
      repriceIntervalSec: null,
      sweepPriceType: '',
      decisionPrice: 220,
      arrivalPrice: 220,
      startTime: '',
      endTime: '',
      source: 'manual',
      operator: 'trader1',
      signalId: '',
      strategyVersion: '',
      forceExit: false,
      childOrderIds: ['c1', 'c2', 'c3'],
      nextSliceIndex: 3,
      reason: '',
      createdAt: '',
      updatedAt: '',
    }
    mocks.listAlgoOrders.mockResolvedValue([activeAlgo])
    mocks.cancelAlgoOrder.mockResolvedValue({ ...activeAlgo, status: 'cancelled' })
    mocks.fetchMicrostructure.mockResolvedValueOnce(makeMicro('300750.SZ', 0.85))
    const nonActiveDiag: DropDiagnoseResponse = {
      symbol: '300750.SZ',
      asOf: '2026-12-24T10:16:00+08:00',
      held: true,
      quantity: 600,
      availableShares: 600,
      avgCost: 210,
      dropClass: 'LeaderBrokenContagion',
      action: 'reduce_contagion',
      sellRatio: 0.5,
      recommendedShares: 300,
      orderStyle: 'limit',
      confidence: 0.84,
      reason: '龙头炸板传导',
      missingInputs: [],
      triggeredExitTier: 'P3',
      triggeredExitKind: 'contagion',
    }
    mocks.diagnoseIntradayDrop.mockResolvedValueOnce(nonActiveDiag)

    const holdings: HoldingRow[] = [
      { symbol: '600519.SH', quantity: 400, available: 200, avgCost: 1480, lastPrice: 1500, pnl: 8000, pnlPct: 0.0135, stop: 1450, take: 1620, toStop: -0.033, toTake: 0.08, stopHit: false },
      { symbol: '300750.SZ', quantity: 600, available: 600, avgCost: 210, lastPrice: 222, pnl: 7200, pnlPct: 0.057, stop: 205, take: 250, toStop: -0.076, toTake: 0.126, stopHit: false },
    ]

    wrapper = mount(DeckOpsDrawer, {
      props: {
        activeTab: 'holdings',
        book: 'SIM',
        activeSymbol: '600519.SH',
        accountOk: true,
        positionsOk: true,
        tradeReady: true,
        signalReady: true,
        realized: 500,
        unrealized: 15200,
        cash: 100000,
        holdingRows: holdings,
        todayQtyOf: new Map([['600519.SH', 100]]),
        orders: [
          { id: 'sim-1', account: 'SIM', symbol: '600519.SH', side: 'sell', status: 'submitted', price: 1510, volume: 100, filled: 0, reason: '', createdAt: new Date().toISOString() },
          { id: 'live-9', account: 'LIVE', symbol: '600519.SH', side: 'buy', status: 'submitted', price: 1500, volume: 100, filled: 0, reason: '' },
        ],
        fills: [
          { id: 'f1', symbol: '600519.SH', side: 'buy', price: 1480, qty: 100, amount: 148000, fee: 37.5, time: new Date().toISOString() },
        ],
        signalsTotal: 2,
        signalsExecuted: 1,
        signalsExpired: 0,
        missedCount: 0,
        isViewer: false,
        cancelBusyId: '',
        playbooks,
        microstructure: makeMicro('600519.SH', 0.4),
        alerts: [],
        alertsReady: true,
        offline: false,
      },
    })
    await flushPromises()

    // ALL severeAnomalyHoldings badges rendered (both 600519.SH and 300750.SZ, not just list[0])
    const pb3Badges = wrapper.findAll('[data-testid="pb3-headroom-badge"]')
    expect(pb3Badges).toHaveLength(2)
    expect(pb3Badges[0]!.text()).toContain('2.8%')
    expect(pb3Badges[1]!.text()).toContain('5.5%')

    // Click 尾盘减半试算 on first PB3 badge -> emits prefill-sell with trimShares & holding price
    await wrapper.find('[data-testid="pb3-trim-btn"]').trigger('click')
    expect(wrapper.emitted('prefill-sell')?.[0]).toEqual([{ symbol: '600519.SH', shares: 200, price: 1500 }])

    // T+1 4-way split on 600519.SH: 400 total / 200 avail / 今100 / 途100
    expect(wrapper.find('[data-testid="holding-t1-cell"]').text()).toContain('400 / 200')
    expect(wrapper.find('[data-testid="holding-t1-cell"]').text()).toContain('今100')
    expect(wrapper.find('[data-testid="holding-t1-cell"]').text()).toContain('途100')

    // Non-active holding 300750.SZ 30s diagnose fetches 300750.SZ microstructure FIRST!
    const diagButtons = wrapper.findAll('.ops-tbl button').filter((b) => b.text().includes('30s 诊断'))
    await diagButtons[1]!.trigger('click')
    await flushPromises()
    expect(mocks.fetchMicrostructure).toHaveBeenCalledWith('300750.SZ', {}, expect.anything())
    expect(mocks.diagnoseIntradayDrop).toHaveBeenCalledWith(
      expect.objectContaining({ symbol: '300750.SZ', bocpd_prob: 0.85, ofi_z: -0.62 }),
      expect.anything(),
    )

    // Active Algo Parent tracker tab & live cancel
    await wrapper.find('[data-testid="ops-algos-tab"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="algo-parent-table"]').text()).toContain('UVWAP')
    await wrapper.find('[data-testid="cancel-algo-parent-btn"]').trigger('click')
    await flushPromises()
    expect(mocks.cancelAlgoOrder).toHaveBeenCalledWith('parent-1')

    // Tab 2 Closeout: strict activeBook ('SIM') scoping ignores 'live-9' order -> 1 order, 1 uncancelled, fee 37.50, T+0 2回
    await wrapper.setProps({ activeTab: 'closeout' })
    await flushPromises()
    expect(wrapper.find('[data-testid="closeout-orders"]').text()).toBe('1')
    expect(wrapper.find('[data-testid="closeout-uncancelled"]').text()).toContain('未撤 1')
    expect(wrapper.find('[data-testid="closeout-fees-t0"]').text()).toContain('37.50')
    expect(wrapper.find('[data-testid="closeout-fees-t0"]').text()).toContain('T+0 2回')

    // Tab 3 integrates interactive DeckDayPlan
    await wrapper.setProps({ activeTab: 'plan' })
    await flushPromises()
    expect(wrapper.find('[data-testid="ops-day-plan-box"]').text()).toContain('关注主线首板')
  })
})
