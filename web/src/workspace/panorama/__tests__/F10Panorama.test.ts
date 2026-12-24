import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { useAiRequestStore } from '@/stores/ai-request'
import { useF10Store } from '@/stores/f10'
import { useSecurityStore } from '@/stores/security'
import { useSymbolStore } from '@/stores/symbol'
import { useTradeStore } from '@/stores/trade'
import { registerWorkbench, unregisterWorkbench, type WorkbenchApi } from '@/workspace/inject'
import F10Drawer from '@/workspace/F10Drawer.vue'
import PanoFundamentals from '@/workspace/panorama/PanoFundamentals.vue'
import PanoMoney from '@/workspace/panorama/PanoMoney.vue'
import PanoQuote from '@/workspace/panorama/PanoQuote.vue'

const marketMocks = vi.hoisted(() => ({
  getQuote: vi.fn(),
  getBars: vi.fn(),
  getIndicators: vi.fn(),
  listLimits: vi.fn(),
  getRegRisk: vi.fn(),
  getFinanceBrief: vi.fn(),
  getReportEstimates: vi.fn(),
  getAHPremium: vi.fn(),
  getFactors: vi.fn(),
  getChipDistribution: vi.fn(),
}))

const intelMocks = vi.hoisted(() => ({
  timeline: vi.fn(),
  listCalendar: vi.fn(),
}))

const deepMocks = vi.hoisted(() => ({
  fetchMicrostructure: vi.fn(),
}))

vi.mock('@/api/market', async () => {
  const actual = await vi.importActual<typeof import('@/api/market')>('@/api/market')
  return {
    ...actual,
    getQuote: marketMocks.getQuote,
    getBars: marketMocks.getBars,
    getIndicators: marketMocks.getIndicators,
    listLimits: marketMocks.listLimits,
    getRegRisk: marketMocks.getRegRisk,
    getFinanceBrief: marketMocks.getFinanceBrief,
    getReportEstimates: marketMocks.getReportEstimates,
    getAHPremium: marketMocks.getAHPremium,
    getFactors: marketMocks.getFactors,
    getChipDistribution: marketMocks.getChipDistribution,
  }
})

vi.mock('@/api/intel', async () => {
  const actual = await vi.importActual<typeof import('@/api/intel')>('@/api/intel')
  return {
    ...actual,
    timeline: intelMocks.timeline,
    listCalendar: intelMocks.listCalendar,
  }
})

vi.mock('@/api/deep', async () => {
  const actual = await vi.importActual<typeof import('@/api/deep')>('@/api/deep')
  return {
    ...actual,
    fetchMicrostructure: deepMocks.fetchMicrostructure,
  }
})

function resetMocks() {
  marketMocks.getQuote.mockResolvedValue({
    symbol: '600519.SH',
    name: '贵州茅台',
    market: 'SH',
    tradeStatus: 'NORMAL',
    last: 1500,
    chg: 20,
    pctChg: 1.35,
    open: 1485,
    high: 1510,
    low: 1480,
    prevClose: 1480,
    volume: 20000,
    amount: 3e9,
    turnoverRate: 0.45,
    amplitude: 2.03,
    bid: [{ price: 1499.5, volume: 120 }],
    ask: [{ price: 1500.5, volume: 80 }],
    peTtm: 22.5,
    pb: 8.1,
    circMv: 1.88e12,
    totalMv: 1.88e12,
    limitUp: 1628,
    limitDown: 1332,
    noLimit: false,
    high52w: 1750,
    low52w: 1320,
    volumeRatio: 1.15,
    source: 'snap',
    asOf: '2026-12-24T10:30:00+08:00',
    stale: false,
    found: true,
  })
  marketMocks.getBars.mockResolvedValue([
    { time: '2026-12-24T09:31:00+08:00', open: 1485, high: 1495, low: 1482, close: 1492, volume: 1000, amount: 1.49e6 },
    { time: '2026-12-24T09:32:00+08:00', open: 1492, high: 1502, low: 1490, close: 1500, volume: 1200, amount: 1.8e6 },
  ])
  marketMocks.getIndicators.mockResolvedValue([])
  marketMocks.listLimits.mockResolvedValue([])
  marketMocks.getRegRisk.mockResolvedValue({
    symbol: '600519.SH',
    board: 'main',
    st: false,
    threshold: 20,
    dev3: 1.5,
    dev10: 3.2,
    nextUp: 18.5,
    nextDown: -21.5,
    status: 'normal',
    benchmark: 'index',
    benchmarkCode: '000001.SH',
    days: [],
  })
  marketMocks.getFinanceBrief.mockResolvedValue({ symbol: '600519.SH', found: false, rows: [] })
  marketMocks.getReportEstimates.mockResolvedValue({ symbol: '600519.SH', found: false, rows: [], days: 120, windowStart: '', asOf: '' })
  marketMocks.getAHPremium.mockResolvedValue({ status: 'no_pair', reason: '', hCode: '', hName: '', aPrice: null, hPrice: null, hkdcny: null, ratio: null, premiumPct: null, aTime: '', hTime: '', asOf: '' })
  marketMocks.getFactors.mockResolvedValue([])
  marketMocks.getChipDistribution.mockResolvedValue({
    symbol: '600519.SH',
    status: 'missing',
    reason: '暂无日线',
    profit: null,
    avgCost: null,
    cost90Lo: null,
    cost90Hi: null,
    cost70Lo: null,
    cost70Hi: null,
    concentration90: null,
    concentration70: null,
    peakPrice: null,
    price: null,
    daysUsed: 0,
    cumTurnoverPct: 0,
    windowStart: '',
    windowEnd: '',
  })
  intelMocks.timeline.mockResolvedValue({ sentiment: null, items: [] })
  intelMocks.listCalendar.mockResolvedValue([])
  deepMocks.fetchMicrostructure.mockResolvedValue({
    symbol: '600519.SH',
    name: '贵州茅台',
    found: false,
    asOf: '',
    stale: false,
    barFreq: '1m',
    barCount: null,
    snapshotCount: null,
    degraded: false,
    degradeReasons: [],
    window: { code: '', name: '', timeRange: '', semantics: '', riskBias: '', windowIndex: null },
    ofiWobi: { ofi: null, rawOfi: null, level1Ofi: null, wobi: null, top5Obi: null, levelsUsed: null, degraded: false, source: '', degradeReason: '', available: false },
    vpin: { vpin: null, percentileRank: null, bucketVolume: null, bucketCount: null, windowBuckets: null, series: [], available: false },
    fakeBreakout: { detected: false, confidence: null, reasons: [], newHigh: false, degraded: false, top5Obi: null, cancelToTradeRatio: null, vpinPercentile: null },
    ewmaCusum: { posCusum: null, negCusum: null, maxCusum: null, zScore: null, threshold: null, driftDetected: false, direction: 'none', samples: null, available: false },
    bocpd: { changePointProb: null, instantCpProb: null, mapRunLength: null, expectedRunLength: null, probSeries: [], samples: null, available: false },
  })
}

describe('F10Drawer 顶栏快切与一键动作', () => {
  const openPanelSpy = vi.fn()

  beforeEach(() => {
    setActivePinia(createPinia())
    vi.clearAllMocks()
    resetMocks()
    openPanelSpy.mockReset()
    registerWorkbench({
      openPanel: openPanelSpy,
      captureLayout: () => ({}),
      applyLayout: () => {},
      resetToDefault: () => {},
      applyDesk: () => false,
      undoLayout: () => false,
      redoLayout: () => false,
      popoutPanel: () => {},
      activePanelId: () => undefined,
      panels: [],
      desks: [],
    } satisfies WorkbenchApi)
  })

  afterEach(() => {
    unregisterWorkbench()
  })

  it('支持内联标的代码切换（回车归一）、去K线、预填下单与智脑诊断快捷动作', async () => {
    const f10 = useF10Store()
    const aiRequest = useAiRequestStore()
    f10.openFor('600519.SH', 'announce')

    const w = mount(F10Drawer, {
      global: {
        stubs: {
          Teleport: true,
          PanoQuote: true,
          PanoMoney: true,
          PanoFundamentals: true,
          PanoSignals: true,
          PanoMine: true,
        },
      },
    })
    await flushPromises()

    // 1. 内联切换输入：输入 300750 + 回车 自动归一为 300750.SZ
    const input = w.find('.f10-switcher__input')
    expect(input.exists()).toBe(true)
    await input.setValue('300750')
    await w.find('.f10-switcher').trigger('submit')
    await flushPromises()
    expect(f10.code).toBe('300750.SZ')

    // 2. 非法代码显示内联报错且不改 code
    await input.setValue('INVALID')
    await w.find('.f10-switcher').trigger('submit')
    expect(w.find('.f10-switch-err').exists()).toBe(true)
    expect(f10.code).toBe('300750.SZ')

    // 3. 去K线
    await w.findAll('button').find((b) => b.text().trim() === '去K线')!.trigger('click')
    expect(openPanelSpy).toHaveBeenCalledWith('market', { symbol: '300750.SZ' })
    expect(useSymbolStore().code).toBe('300750.SZ')
    expect(f10.open).toBe(false)

    // 4. 预填下单（仅预填、严守 autoExecute: false）
    f10.openFor('300750.SZ', 'announce')
    await flushPromises()
    const prefillSpy = vi.fn()
    window.addEventListener('nt:prefill-order-trial', prefillSpy)
    await w.findAll('button').find((b) => b.text().trim() === '预填下单')!.trigger('click')
    expect(prefillSpy).toHaveBeenCalledTimes(1)
    expect((prefillSpy.mock.calls[0][0] as CustomEvent).detail).toMatchObject({
      symbol: '300750.SZ',
      readOnlyPrefill: true,
      autoExecute: false,
    })
    window.removeEventListener('nt:prefill-order-trial', prefillSpy)

    // 5. 智脑诊断
    f10.openFor('600519.SH', 'announce')
    await flushPromises()
    await w.findAll('button').find((b) => b.text().trim() === '智脑诊断')!.trigger('click')
    expect(aiRequest.current?.task).toBe('diagnose')
    expect(aiRequest.current?.symbol).toBe('600519.SH')
    expect(f10.open).toBe(false)

    w.unmount()
  })
})

describe('Panorama 深度机构简报页签（PanoQuote / PanoFundamentals / PanoMoney）', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.clearAllMocks()
    resetMocks()
  })

  it('PanoQuote 支持 分时/5m/日K 周期切换，并向 NtDepthBoard 透传当前标的在途挂单', async () => {
    const trade = useTradeStore()
    trade.orders = [
      { id: 'c1', account: 'SIM', symbol: '600519.SH', side: 'buy', price: 1499.5, volume: 100, filled: 0, status: 'submitted', reason: '' },
      { id: 'c2', account: 'SIM', symbol: '600519.SH', side: 'sell', price: 1510, volume: 100, filled: 100, status: 'filled', reason: '' },
      { id: 'c3', account: 'SIM', symbol: '000001.SZ', side: 'buy', price: 12, volume: 100, filled: 0, status: 'submitted', reason: '' },
    ]

    const w = mount(PanoQuote, {
      props: { code: '600519.SH' },
      global: {
        stubs: {
          NtKline: { props: ['mode', 'freq', 'bars'], template: '<div class="kline-stub" :data-mode="mode" :data-freq="freq" />' },
          PanoRegRisk: true,
        },
      },
    })
    await flushPromises()

    // 默认日K，且 NtDepthBoard 收到且仅收到当前标的未终态挂单 c1
    expect(w.find('.kline-stub').attributes('data-mode')).toBe('kline')
    expect(w.find('.kline-stub').attributes('data-freq')).toBe('1d')
    expect(w.text()).toContain('挂单 1')
    expect(w.text()).toContain('己 100')

    // 切换分时 → 请求 1m 并渲染 timeshare 模式
    const tsBtn = w.findAll('.freq-pill').find((b) => b.text().trim() === '分时')!
    await tsBtn.trigger('click')
    await flushPromises()
    expect(marketMocks.getBars).toHaveBeenCalledWith('600519.SH', '1m', expect.objectContaining({ limit: 240 }))
    expect(w.find('.kline-stub').attributes('data-mode')).toBe('timeshare')

    // 切换 5m → 请求 1m 并渲染 5m kline 模式
    const m5Btn = w.findAll('.freq-pill').find((b) => b.text().trim() === '5m')!
    await m5Btn.trigger('click')
    await flushPromises()
    expect(w.find('.kline-stub').attributes('data-mode')).toBe('kline')
    expect(w.find('.kline-stub').attributes('data-freq')).toBe('5m')
    w.unmount()
  })

  it('PanoFundamentals 展示估值质量 KPI（ROE/毛利率/净利率/OCF÷NI/营收同比/目标价空间），缺失严格显 NtMissing（—）', async () => {
    useSecurityStore().put([{ code: '600519.SH', name: '贵州茅台', market: 'SH', industry: '白酒', peTtm: 22.5, pb: 8.1 }])
    marketMocks.getFactors.mockResolvedValue([
      {
        symbol: '600519.SH',
        kind: 'fundamental',
        stale: false,
        values: [
          { name: 'roe', value: 28.4 },
          { name: 'gross_margin', value: 91.5 },
          { name: 'net_margin', value: 52.3 },
          { name: 'ocf_ni', value: 1.18 },
          { name: 'revenue_yoy', value: 15.2 },
        ],
      },
    ])
    marketMocks.getReportEstimates.mockResolvedValue({
      symbol: '600519.SH',
      found: true,
      days: 120,
      windowStart: '2026-08-26',
      asOf: '2026-12-24',
      rows: [
        { publishDate: '2026-12-20', org: '中信证券', estYear: 2026, eps: 72.5, pe: 20.7, aimLow: 1750, aimHigh: 1850, rating: '买入', lastRating: '', researcher: '' },
      ],
    })

    const w = mount(PanoFundamentals, { props: { code: '600519.SH' } })
    await flushPromises()

    expect(w.text()).toContain('28.4%')
    expect(w.text()).toContain('91.5% / 52.3%')
    expect(w.text()).toContain('1.18x')
    expect(w.text()).toContain('+15.2%')
    // targetMid = 1800, spot = 1500 → upside = +20.0%
    expect(w.text()).toContain('+20.0%')
    w.unmount()

    // 缺失数据时严格渲染 NtMissing，绝不伪造 0
    marketMocks.getFactors.mockResolvedValue([])
    marketMocks.getReportEstimates.mockResolvedValue({ symbol: '600519.SH', found: false, rows: [], days: 120, windowStart: '', asOf: '' })
    const wMiss = mount(PanoFundamentals, { props: { code: '600519.SH' } })
    await flushPromises()
    expect(wMiss.findAll('.nt-missing-inline').length).toBeGreaterThanOrEqual(5)
    expect(wMiss.text()).not.toContain('0.0%')
    wMiss.unmount()
  })

  it('PanoMoney 展示主力净流入、个股龙虎榜汇总与 OFI/VPIN/BOCPD 假突破微结构，离线缺失严守 —', async () => {
    marketMocks.getFactors.mockResolvedValue([
      {
        symbol: '600519.SH',
        kind: 'capital',
        stale: false,
        values: [
          { name: 'main_net', value: 2.35e8 },
          { name: 'main_net_5d', value: -1.1e8 },
          { name: 'main_net_ratio', value: 0.085 },
          { name: 'lhb_net', value: 1.5e8 },
          { name: 'lhb_inst_net', value: 9.2e7 },
          { name: 'lhb_hot_buyers', value: 3 },
        ],
      },
    ])
    deepMocks.fetchMicrostructure.mockResolvedValue({
      symbol: '600519.SH',
      name: '贵州茅台',
      found: true,
      asOf: '2026-12-24T10:30:00+08:00',
      stale: false,
      barFreq: '1m',
      barCount: 60,
      snapshotCount: 120,
      degraded: false,
      degradeReasons: [],
      window: { code: 'W2', name: '早盘主攻窗', timeRange: '09:35-10:30', semantics: '', riskBias: 'high_alpha', windowIndex: 2 },
      ofiWobi: { ofi: -1.42, rawOfi: -140, level1Ofi: -0.9, wobi: -0.25, top5Obi: -0.31, levelsUsed: 5, degraded: false, source: 'l2', degradeReason: '', available: true },
      vpin: { vpin: 0.612, percentileRank: 0.94, bucketVolume: 5000, bucketCount: 50, windowBuckets: 50, series: [], available: true },
      fakeBreakout: { detected: true, confidence: 0.86, reasons: ['价格新高但 OFI 翻负'], newHigh: true, degraded: false, top5Obi: -0.31, cancelToTradeRatio: 0.45, vpinPercentile: 0.94 },
      ewmaCusum: { posCusum: 0.4, negCusum: 1.9, maxCusum: 1.9, zScore: -2.1, threshold: 3, driftDetected: false, direction: 'down', samples: 40, available: true },
      bocpd: { changePointProb: 0.72, instantCpProb: 0.25, mapRunLength: 8, expectedRunLength: 10, probSeries: [], samples: 40, available: true },
    })

    const w = mount(PanoMoney, { props: { code: '600519.SH' } })
    await flushPromises()

    expect(w.text()).toContain('+2.35 亿')
    expect(w.text()).toContain('-1.10 亿')
    expect(w.text()).toContain('+8.50%')
    expect(w.text()).toContain('知名游资 3 家')
    expect(w.text()).toContain('-1.42')
    expect(w.text()).toContain('P94')
    expect(w.text()).toContain('假突破背离')
    expect(w.text()).toContain('价格新高但 OFI 翻负')
    w.unmount()

    // 离线失败时全部微结构与资金指标严格呈现 —
    marketMocks.getFactors.mockRejectedValue(new Error('offline'))
    deepMocks.fetchMicrostructure.mockRejectedValue(new Error('offline'))
    const wOff = mount(PanoMoney, { props: { code: '600519.SH' } })
    await flushPromises()
    expect(wOff.findAll('.nt-missing-inline').length).toBeGreaterThanOrEqual(8)
    wOff.unmount()
  })
})
