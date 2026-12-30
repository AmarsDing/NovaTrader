import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { useAccountStore } from '@/stores/account'
import { useAiRequestStore } from '@/stores/ai-request'
import { useF10Store } from '@/stores/f10'
import { useSecurityStore } from '@/stores/security'
import { useSignalsStore } from '@/stores/signals'
import { useSymbolStore } from '@/stores/symbol'
import { useTradeStore } from '@/stores/trade'
import { registerShellBridge, resetShellBridge } from '@/ui/shell-bridge'
import { signedPp, signedRatioPct } from '@/view/panorama'
import { registerWorkbench, unregisterWorkbench, type WorkbenchApi } from '@/workspace/inject'
import F10HoverCard from '@/display/F10HoverCard.vue'
import F10Drawer from '@/workspace/F10Drawer.vue'
import PanoFundamentals from '@/workspace/panorama/PanoFundamentals.vue'
import PanoMine from '@/workspace/panorama/PanoMine.vue'
import PanoMoney from '@/workspace/panorama/PanoMoney.vue'
import PanoQuote from '@/workspace/panorama/PanoQuote.vue'
import PanoRegRisk from '@/workspace/panorama/PanoRegRisk.vue'
import PanoSignals from '@/workspace/panorama/PanoSignals.vue'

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
  getWatchlist: vi.fn(),
  setWatchlist: vi.fn(),
}))

const intelMocks = vi.hoisted(() => ({
  timeline: vi.fn(),
  listCalendar: vi.fn(),
}))

const deepMocks = vi.hoisted(() => ({
  fetchMicrostructure: vi.fn(),
  fetchPlaybooks: vi.fn(),
}))

const journalMocks = vi.hoisted(() => ({
  getJournal: vi.fn(),
}))

const signalMocks = vi.hoisted(() => ({
  listSignalHistory: vi.fn(),
}))

const kbMocks = vi.hoisted(() => ({
  similarCases: vi.fn(),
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
    getWatchlist: marketMocks.getWatchlist,
    setWatchlist: marketMocks.setWatchlist,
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
    fetchPlaybooks: deepMocks.fetchPlaybooks,
  }
})

vi.mock('@/api/journal', async () => {
  const actual = await vi.importActual<typeof import('@/api/journal')>('@/api/journal')
  return { ...actual, getJournal: journalMocks.getJournal }
})

vi.mock('@/api/signals', async () => {
  const actual = await vi.importActual<typeof import('@/api/signals')>('@/api/signals')
  return { ...actual, listSignalHistory: signalMocks.listSignalHistory }
})

vi.mock('@/api/kb', async () => {
  const actual = await vi.importActual<typeof import('@/api/kb')>('@/api/kb')
  return { ...actual, similarCases: kbMocks.similarCases }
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
  marketMocks.getWatchlist.mockResolvedValue([])
  marketMocks.setWatchlist.mockResolvedValue('2026-12-24T11:00:00Z')
  journalMocks.getJournal.mockResolvedValue({ trips: [] })
  signalMocks.listSignalHistory.mockResolvedValue({ items: [], hasMore: false })
  kbMocks.similarCases.mockResolvedValue({ hits: [] })
  deepMocks.fetchPlaybooks.mockResolvedValue({
    account: 'SIM',
    evaluatedAt: '',
    haltNewOpens: false,
    haltSatelliteBuys: false,
    activeCrisisTier: null,
    crisisRecovering: false,
    effectivePosCap: null,
    blockedBuySymbols: [],
    severeAnomalyHoldings: [],
    triggeredCount: 0,
    armedCount: 0,
    highestSeverity: 'info',
    playbooks: [],
    auditLogs: [],
  })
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
      vpin: { vpin: 0.612, percentileRank: 94, bucketVolume: 5000, bucketCount: 50, windowBuckets: 50, series: [], available: true },
      fakeBreakout: { detected: true, confidence: 0.86, reasons: ['价格新高但 OFI 翻负'], newHigh: true, degraded: false, top5Obi: -0.31, cancelToTradeRatio: 0.45, vpinPercentile: 94 },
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

  it('W2-TG: F10Drawer 2秒排雷顶栏、自选开关、惰性公告、F10 开关关闭与受保护切签热键', async () => {
    const f10 = useF10Store()
    intelMocks.listCalendar.mockResolvedValue([
      { id: 'ev1', date: '2026-12-30', symbol: '300750.SZ', kind: 'unlock', title: '首发限售解禁', origin: '', newsId: '', operator: '' },
    ])
    marketMocks.getRegRisk.mockResolvedValue({
      symbol: '300750.SZ',
      board: 'chinext',
      st: false,
      threshold: 30,
      dev3: 24,
      dev10: 55,
      nextUp: 6,
      nextDown: -54,
      status: 'near',
      benchmark: 'index',
      benchmarkCode: '399006.SZ',
      days: [],
    })
    f10.openFor('300750.SZ', 'quote')

    const w = mount(F10Drawer, {
      attachTo: document.body,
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

    // 1. 板块/档位 + 接近异动 + 解禁排雷胶囊，且在 quote 页签不提前拉公告 timeline
    expect(w.text()).toContain('创业板')
    expect(w.text()).toContain('创业 20%')
    expect(w.text()).toContain('接近异动')
    expect(w.text()).toContain('解禁 1')
    expect(intelMocks.timeline).not.toHaveBeenCalled()

    // 2. 自选开关写入 setWatchlist
    await w.find('.f10-watch-btn').trigger('click')
    await flushPromises()
    expect(marketMocks.setWatchlist).toHaveBeenCalledWith(expect.any(String), ['300750.SZ'], expect.any(Object))
    expect(w.find('.f10-watch-btn').text()).toContain('已自选')

    // 3. 在 .f10-switcher__input 内按 ']' 不劫持切签
    const inputEl = w.find('.f10-switcher__input').element
    inputEl.dispatchEvent(new KeyboardEvent('keydown', { key: ']', bubbles: true, cancelable: true }))
    await flushPromises()
    expect(f10.tab).toBe('quote')

    // 4. 在非输入区按 Alt+4 切换至公告页签并触发惰性拉取
    window.dispatchEvent(new KeyboardEvent('keydown', { key: '4', altKey: true, cancelable: true }))
    await flushPromises()
    expect(f10.tab).toBe('announce')
    expect(intelMocks.timeline).toHaveBeenCalledTimes(1)

    // 5. 按 F10 干净关闭并 preventDefault
    const f10Ev = new KeyboardEvent('keydown', { key: 'F10', cancelable: true })
    window.dispatchEvent(f10Ev)
    await flushPromises()
    expect(f10Ev.defaultPrevented).toBe(true)
    expect(f10.open).toBe(false)
    w.unmount()
  })

  it('W2-TG: PanoQuote 3位小数 ETF、prevClose<=0 严显 — 与 statusOf(quote.suspended)；PanoFundamentals 修复 null netProfitYoy 误染红', async () => {
    marketMocks.getQuote.mockResolvedValue({
      symbol: '510300.SH',
      name: '沪深300ETF',
      market: 'SH',
      tradeStatus: 'SUSPEND',
      last: 4.125,
      chg: 0,
      pctChg: 0,
      open: 4.12,
      high: 4.13,
      low: 4.11,
      prevClose: 0,
      volume: 10000,
      amount: 4.1e7,
      turnoverRate: 0,
      amplitude: 0,
      bid: [],
      ask: [],
      peTtm: 0,
      pb: 0,
      circMv: 0,
      totalMv: 0,
      limitUp: 0,
      limitDown: 0,
      noLimit: false,
      high52w: 4.5,
      low52w: 3.6,
      volumeRatio: null,
      source: 'snap',
      asOf: '2026-12-24T10:30:00+08:00',
      stale: false,
      found: true,
    })

    const wq = mount(PanoQuote, {
      props: { code: '510300.SH' },
      global: { stubs: { NtKline: true, PanoRegRisk: true } },
    })
    await flushPromises()
    expect(wq.text()).toContain('4.125')
    expect(wq.text()).toContain('停牌')
    expect(wq.text()).not.toContain('0.00%')
    wq.unmount()

    marketMocks.getFinanceBrief.mockResolvedValue({
      symbol: '600519.SH',
      found: true,
      rows: [{ endDate: '2026-09-30', kind: 'forecast', annDate: '2026-10-15', forecastType: '预减', netProfit: 1e8, netProfitYoy: null, summary: '测试', source: '' }],
    })
    const wf = mount(PanoFundamentals, { props: { code: '600519.SH' } })
    await flushPromises()
    const yoyCell = wf.findAll('tbody td')[3]
    expect(yoyCell.text()).toBe('—')
    expect(yoyCell.classes()).not.toContain('up')
    wf.unmount()
  })

  it('W2-TG: PanoMoney 修复 main_net_ratio>1 百倍畸变、渲染 VPIN/BOCPD 曲线、CUSUM 进度条与防重叠筹码标尺', async () => {
    marketMocks.getFactors.mockResolvedValue([
      { symbol: '600519.SH', kind: 'capital', stale: false, values: [{ name: 'main_net', value: 1e8 }, { name: 'main_net_ratio', value: 1.05 }] },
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
      window: { code: 'W2', name: '早盘主攻窗', timeRange: '', semantics: '', riskBias: 'high_alpha', windowIndex: 2 },
      ofiWobi: { ofi: 1.2, rawOfi: 120, level1Ofi: 0.8, wobi: 0.3, top5Obi: 0.2, levelsUsed: 5, degraded: false, source: 'l2', degradeReason: '', available: true },
      vpin: { vpin: 0.42, percentileRank: 80, bucketVolume: 5000, bucketCount: 50, windowBuckets: 50, series: [0.2, 0.3, 0.42], available: true },
      fakeBreakout: { detected: false, confidence: 0.1, reasons: [], newHigh: false, degraded: false, top5Obi: 0.2, cancelToTradeRatio: 0.48, vpinPercentile: 80 },
      capitalDivergence: {
        available: true,
        priceReturnPct: 2.5,
        vwap: 1495.5,
        vwapSpreadPct: 0.45,
        cumOfiNorm: 0.6,
        divergenceScore: -0.7,
        bearishDivergence: true,
        bullishDivergence: false,
        blockImpulseFlow: -1.5,
        retailBaselineFlow: 0.9,
        blockRetailSpread: -2.4,
        atLimitUp: true,
        sealDecayRate: 0.35,
        imminentBreakWarn: true,
        reasons: ['大单派发散户承接'],
      },
      sealDecayRate: 0.35,
      ewmaCusum: { posCusum: 0.5, negCusum: 3.4, maxCusum: 3.4, zScore: -2.8, threshold: 3.0, driftDetected: true, direction: 'down', samples: 40, available: true },
      bocpd: { changePointProb: 0.65, instantCpProb: 0.2, mapRunLength: 5, expectedRunLength: 8, probSeries: [0.1, 0.3, 0.65], samples: 40, available: true },
    })
    marketMocks.getChipDistribution.mockResolvedValue({
      symbol: '600519.SH',
      status: 'ok',
      reason: '',
      profit: 0.62,
      avgCost: 1500,
      cost90Lo: 1400,
      cost90Hi: 1600,
      cost70Lo: 1450,
      cost70Hi: 1550,
      concentration90: 0.13,
      concentration70: 0.07,
      peakPrice: 1502,
      price: 1504,
      daysUsed: 90,
      cumTurnoverPct: 120,
      windowStart: '2026-08-01',
      windowEnd: '2026-12-24',
    })

    const wm = mount(PanoMoney, { props: { code: '600519.SH' } })
    await flushPromises()
    // 1.05 比率绝不被 <=1 逻辑折损为 1.05%，必须诚实显示 +105.00%
    expect(wm.text()).toContain('+105.00%')
    expect(wm.findAll('svg.nt-spark')).toHaveLength(2)
    expect(wm.text()).toContain('EWMA-CUSUM')
    expect(wm.text()).toContain('35.0%')
    expect(wm.text()).toContain('48.0%')
    expect(wm.find('.ruler').attributes('aria-label')).toContain('筹码成本标尺')
    expect(wm.find('.ruler__lane--1').exists()).toBe(true)
    wm.unmount()
  })

  it('W2-TG: PanoRegRisk 展示 PB6 严重异动空间与错误/空态分离；PanoMine & PanoSignals 归一匹配与快捷动作；F10HoverCard 预定位与滚缩即收', async () => {
    deepMocks.fetchPlaybooks.mockResolvedValue({
      account: 'SIM',
      evaluatedAt: '',
      haltNewOpens: false,
      haltSatelliteBuys: false,
      activeCrisisTier: null,
      crisisRecovering: false,
      effectivePosCap: null,
      blockedBuySymbols: [],
      severeAnomalyHoldings: [
        { symbol: '600519', cumReturn10dPct: 82.5, cumReturn30dPct: 140.2, regNextUpHeadroomPct: 17.5, trimShares: 200, status: 'armed' },
      ],
      triggeredCount: 0,
      armedCount: 1,
      highestSeverity: 'warning',
      playbooks: [],
      auditLogs: [],
    })
    intelMocks.timeline.mockRejectedValue(new Error('intel down'))
    const wr = mount(PanoRegRisk, { props: { code: '600519.SH' } })
    await flushPromises()
    expect(wr.text()).toContain('+82.50% / +100%')
    expect(wr.text()).toContain('+140.20% / +200%')
    expect(wr.text()).toContain('建议减仓 200 股')
    expect(wr.text()).toContain('公告接口未返回')
    wr.unmount()

    // PanoMine normalizeCode 匹配裸 6 位持仓/委托
    const account = useAccountStore()
    account.positionsOk = true
    account.positions = [{ symbol: '600519', quantity: 200, available: 100, avgCost: 1480, lastPrice: 1500, pnl: 4000, pnlPct: 0.0135 } as never]
    const trade = useTradeStore()
    trade.orders = [{ id: 'ord-1', account: 'SIM', symbol: '600519', side: 'buy', price: 1490, volume: 100, filled: 0, status: 'submitted', reason: '' }]
    const wmine = mount(PanoMine, { props: { code: '600519.SH' } })
    await flushPromises()
    expect(wmine.text()).toContain('200 / 100')
    expect(wmine.text()).toContain('撤单')
    wmine.unmount()

    // PanoSignals normalizeCode 匹配与 autoExecute: false 预填
    const sigStore = useSignalsStore()
    sigStore.ready = true
    sigStore.items = [{ id: 's1', symbol: '600519', strategy: 'volume_breakout', side: 'buy', score: 85, ruleScore: 80, entry: 1500, stop: 1460, take: 1580, status: 'approved', time: '2026-12-24T09:35:00Z' } as never]
    const sigPrefillSpy = vi.fn()
    window.addEventListener('nt:prefill-order-trial', sigPrefillSpy)
    const wsig = mount(PanoSignals, { props: { code: '600519.SH' } })
    await flushPromises()
    await wsig.findAll('button').find((b) => b.text().trim() === '预填')!.trigger('click')
    expect(sigPrefillSpy).toHaveBeenCalledTimes(1)
    expect((sigPrefillSpy.mock.calls[0][0] as CustomEvent).detail).toMatchObject({ symbol: '600519.SH', autoExecute: false })
    window.removeEventListener('nt:prefill-order-trial', sigPrefillSpy)
    wsig.unmount()

    // F10HoverCard：板/价/异动微上下文 + 捕获滚动关闭
    registerShellBridge({
      resolveSymbol: () => ({ code: '300750.SZ', name: '宁德时代', hasName: true, industry: '电池', isSt: false, peTtm: 21.5, pb: 4.2, circMv: 8e11 }),
    })
    const wh = mount(F10HoverCard, {
      attachTo: document.body,
      props: {
        code: '300750.SZ',
        rect: { x: 20, y: 20, width: 80, height: 20 },
        context: {
          quote: { last: 210.5, pctChg: 3.25 },
          regRisk: { status: 'near', dev10: 25 },
          announcements: [],
        },
      },
      global: { stubs: { Teleport: true } },
    })
    await flushPromises()
    expect(wh.text()).toContain('创业板')
    expect(wh.text()).toContain('210.50')
    expect(wh.text()).toContain('接近异动')
    window.dispatchEvent(new Event('scroll'))
    await flushPromises()
    expect(wh.emitted('close')?.length).toBeGreaterThanOrEqual(1)
    wh.unmount()
    resetShellBridge()
  })
})

describe('W3-T2 回归锁定：F10 <KeepAlive> / F10 开关 / 3位 ETF / 无百倍畸变 / prevClose=0 / RegRisk 错误与空态分离', () => {
  const mountedWrappers: Array<{ unmount: () => void }> = []

  beforeEach(() => {
    localStorage.clear()
    setActivePinia(createPinia())
    vi.clearAllMocks()
    resetMocks()
  })

  afterEach(() => {
    mountedWrappers.splice(0).forEach((w) => w.unmount())
    localStorage.clear()
  })

  it('F10Drawer <KeepAlive :max="7"> 在 quote ↔ chips 切签时保留 PanoQuote 周期状态且不重复拉取报价', async () => {
    const f10 = useF10Store()
    f10.openFor('600519.SH', 'quote')

    const w = mount(F10Drawer, {
      attachTo: document.body,
      global: {
        stubs: {
          NtKline: { props: ['mode', 'freq'], template: '<div class="kline-stub" :data-mode="mode" :data-freq="freq" />' },
          PanoRegRisk: true,
          PanoMoney: { template: '<div class="pano-money-stub">资金页</div>' },
        },
      },
    })
    mountedWrappers.push(w)
    await flushPromises()

    // 初始加载完成后记录 getQuote 次数（F10Drawer 顶栏 + PanoQuote = 2）
    const initialQuoteCalls = marketMocks.getQuote.mock.calls.length
    expect(initialQuoteCalls).toBe(2)

    // 在 PanoQuote 中将图表周期切为「分时」
    const pq = w.findComponent(PanoQuote)
    expect(pq.exists()).toBe(true)
    const tsBtn = pq.findAll('.freq-pill').find((b) => b.text().trim() === '分时')!
    await tsBtn.trigger('click')
    await flushPromises()
    expect(pq.find('.kline-stub').attributes('data-mode')).toBe('timeshare')

    // 切去 chips 页签再切回 quote 页签：<KeepAlive> 保活，分时状态保留且不重拉 getQuote
    f10.tab = 'chips'
    await flushPromises()
    expect(document.body.querySelector('.pano-money-stub')).toBeTruthy()

    f10.tab = 'quote'
    await flushPromises()
    expect(w.findComponent(PanoQuote).find('.kline-stub').attributes('data-mode')).toBe('timeshare')
    expect(marketMocks.getQuote.mock.calls.length).toBe(initialQuoteCalls)
  })

  it('Alt+2 切换资金页后按 Esc 将焦点还给 F10 入口', async () => {
    const trigger = document.createElement('button')
    document.body.appendChild(trigger)
    try {
      trigger.focus()
      const f10 = useF10Store()
      const w = mount(F10Drawer, {
        attachTo: document.body,
        global: { stubs: { PanoQuote: true, PanoMoney: true } },
      })
      mountedWrappers.push(w)
      f10.openFor('600519.SH', 'quote')
      await flushPromises()
      const sheet = document.querySelector<HTMLElement>('.f10-drawer')!
      expect(document.activeElement).toBe(sheet)
      sheet.dispatchEvent(new KeyboardEvent('keydown', { key: '2', altKey: true, bubbles: true, cancelable: true }))
      await flushPromises()
      expect(f10.tab).toBe('chips')
      sheet.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }))
      await flushPromises()
      expect(f10.open).toBe(false)
      await vi.waitFor(() => expect(document.activeElement).toBe(trigger))
    } finally {
      trigger.remove()
    }
  })

  it('F10 热键开关关闭严格 preventDefault()（含输入框聚焦态），修饰键与 IME 组字态不误关', async () => {
    const f10 = useF10Store()
    f10.openFor('600519.SH', 'quote')
    const w = mount(F10Drawer, {
      attachTo: document.body,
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
    mountedWrappers.push(w)
    await flushPromises()

    // Ctrl+F10 与 IME isComposing 不关闭抽屉
    const ctrlEv = new KeyboardEvent('keydown', { key: 'F10', ctrlKey: true, cancelable: true })
    window.dispatchEvent(ctrlEv)
    expect(f10.open).toBe(true)
    expect(ctrlEv.defaultPrevented).toBe(false)

    const imeEv = new KeyboardEvent('keydown', { key: 'F10', isComposing: true, cancelable: true })
    window.dispatchEvent(imeEv)
    expect(f10.open).toBe(true)

    // 在标的代码输入框内按裸 F10 同样干净关闭并 preventDefault（抑制 WebView2 原生菜单栏抢焦点）
    const inputEl = w.find('.f10-switcher__input').element
    const f10Ev = new KeyboardEvent('keydown', { key: 'F10', bubbles: true, cancelable: true })
    inputEl.dispatchEvent(f10Ev)
    await flushPromises()
    expect(f10Ev.defaultPrevented).toBe(true)
    expect(f10.open).toBe(false)
  })

  it('3 位小数 ETF 精度贯穿 F10 顶栏与 PanoQuote（510300.SH），PanoQuote prevClose=0 严格显示 — 且不染红绿', async () => {
    // 1. 正常 3 位小数 ETF 报价
    marketMocks.getQuote.mockResolvedValue({
      symbol: '510300.SH',
      name: '沪深300ETF',
      market: 'SH',
      tradeStatus: 'NORMAL',
      last: 4.125,
      chg: 0.025,
      pctChg: 0.61,
      open: 4.12,
      high: 4.135,
      low: 4.115,
      prevClose: 4.1,
      volume: 50000,
      amount: 2.06e8,
      turnoverRate: 0.85,
      amplitude: 0.49,
      bid: [{ price: 4.124, volume: 200 }],
      ask: [{ price: 4.126, volume: 150 }],
      peTtm: 0,
      pb: 0,
      circMv: 0,
      totalMv: 0,
      limitUp: 4.51,
      limitDown: 3.69,
      noLimit: false,
      high52w: 4.505,
      low52w: 3.605,
      volumeRatio: 1.08,
      source: 'snap',
      asOf: '2026-12-24T10:30:00+08:00',
      stale: false,
      found: true,
    })

    const f10 = useF10Store()
    f10.openFor('510300.SH', 'quote')
    const wd = mount(F10Drawer, {
      global: {
        stubs: {
          Teleport: true,
          NtKline: true,
          PanoRegRisk: true,
        },
      },
    })
    mountedWrappers.push(wd)
    await flushPromises()
    const headText = wd.find('.f10-head-quote').text()
    expect(headText).toContain('4.125')
    expect(headText).toContain('+0.025')
    expect(wd.text()).toContain('4.135')
    expect(wd.text()).toContain('4.115')
    expect(wd.text()).toContain('4.510 / 3.690')

    // 2. prevClose = 0（未知昨收）：涨跌额幅、昨收、振幅、涨跌停全部严格显 —，绝不显 0.00% 或红绿极性
    marketMocks.getQuote.mockResolvedValue({
      symbol: '600519.SH',
      name: '贵州茅台',
      market: 'SH',
      tradeStatus: 'NORMAL',
      last: 1500.25,
      chg: 0,
      pctChg: 0,
      open: 1500,
      high: 1505,
      low: 1495,
      prevClose: 0,
      volume: 10000,
      amount: 1.5e9,
      turnoverRate: 0.3,
      amplitude: 0.67,
      bid: [],
      ask: [],
      peTtm: 22.5,
      pb: 8.1,
      circMv: 1.88e12,
      totalMv: 1.88e12,
      limitUp: 1650,
      limitDown: 1350,
      noLimit: false,
      high52w: 1750,
      low52w: 1320,
      volumeRatio: null,
      source: 'snap',
      asOf: '2026-12-24T10:30:00+08:00',
      stale: false,
      found: true,
    })

    const wq = mount(PanoQuote, {
      props: { code: '600519.SH' },
      global: { stubs: { NtKline: true, PanoRegRisk: true } },
    })
    mountedWrappers.push(wq)
    await flushPromises()
    const pxDelta = wq.find('.px span')
    expect(pxDelta.text()).toBe('—')
    expect(pxDelta.classes()).not.toContain('up')
    expect(pxDelta.classes()).not.toContain('down')
    expect(wq.find('.px__last').classes()).not.toContain('up')
    expect(wq.find('.px__last').classes()).not.toContain('down')
    expect(wq.text()).toContain('— / —')
    expect(wq.text()).not.toContain('0.00%')
  })

  it('PanoMoney 与显式单位函数无 100× 量级猜测畸变：signedPp(0.5) -> +0.50%，signedRatioPct(1.05) -> +105.00%', async () => {
    // 百分点输入（无 <=1 乘 100 畸变）
    expect(signedPp(0.5)).toBe('+0.50%')
    expect(signedPp(-0.5)).toBe('-0.50%')
    expect(signedPp(1.5)).toBe('+1.50%')
    expect(signedPp(null)).toBe('—')

    // 无量纲比率输入（无 >1 折损百倍畸变）
    expect(signedRatioPct(0.005)).toBe('+0.50%')
    expect(signedRatioPct(0.5)).toBe('+50.00%')
    expect(signedRatioPct(1.05)).toBe('+105.00%')
    expect(signedRatioPct(null)).toBe('—')

    marketMocks.getFactors.mockResolvedValue([
      {
        symbol: '600519.SH',
        kind: 'capital',
        stale: false,
        values: [
          { name: 'main_net', value: 5e7 },
          { name: 'main_net_ratio', value: 0.005 },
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
      window: { code: 'W2', name: '早盘主攻窗', timeRange: '', semantics: '', riskBias: 'high_alpha', windowIndex: 2 },
      ofiWobi: { ofi: 0.5, rawOfi: 50, level1Ofi: 0.4, wobi: 0.1, top5Obi: 0.1, levelsUsed: 5, degraded: false, source: 'l2', degradeReason: '', available: true },
      vpin: { vpin: 0.3, percentileRank: 50, bucketVolume: 5000, bucketCount: 50, windowBuckets: 50, series: [], available: true },
      fakeBreakout: { detected: false, confidence: 0, reasons: [], newHigh: false, degraded: false, top5Obi: 0.1, cancelToTradeRatio: null, vpinPercentile: 50 },
      capitalDivergence: {
        available: true,
        priceReturnPct: 1.2,
        vwap: 1492.5,
        vwapSpreadPct: 0.5,
        cumOfiNorm: 0.3,
        divergenceScore: 0.1,
        bearishDivergence: false,
        bullishDivergence: false,
        blockImpulseFlow: 0.8,
        retailBaselineFlow: 0.2,
        blockRetailSpread: 0.6,
        atLimitUp: false,
        sealDecayRate: null,
        imminentBreakWarn: false,
        reasons: [],
      },
      ewmaCusum: { posCusum: 0.2, negCusum: 0.1, maxCusum: 0.2, zScore: 0.5, threshold: 3, driftDetected: false, direction: 'none', samples: 30, available: true },
      bocpd: { changePointProb: 0.1, instantCpProb: 0.05, mapRunLength: 10, expectedRunLength: 12, probSeries: [], samples: 30, available: true },
    })

    const wm = mount(PanoMoney, { props: { code: '600519.SH' } })
    await flushPromises()
    // vwapSpreadPct = 0.5（百分点）必须渲染为（+0.50%），绝非 +50.00%
    expect(wm.text()).toContain('（+0.50%）')
    expect(wm.text()).not.toContain('（+50.00%）')
    // main_net_ratio = 0.005（比率）渲染为 占比 +0.50%
    expect(wm.text()).toContain('占比 +0.50%')
    wm.unmount()
  })

  it('PanoRegRisk 严格分离接口错误态与真实空态，绝不把网络失败伪装成「无记录」', async () => {
    // 1. 全量接口报错 → 4 个区块均渲染显式错误态与重试按钮，绝不出现「没有这类公告 / 没有这只票的事件」
    marketMocks.getRegRisk.mockRejectedValue(new Error('reg api down'))
    deepMocks.fetchPlaybooks.mockRejectedValue(new Error('pb api down'))
    intelMocks.timeline.mockRejectedValue(new Error('timeline down'))
    intelMocks.listCalendar.mockRejectedValue(new Error('calendar down'))

    const wErr = mount(PanoRegRisk, { props: { code: '600519.SH' } })
    await flushPromises()
    expect(wErr.text()).toContain('监管风险接口未返回')
    expect(wErr.text()).toContain('PB6 剧本接口未返回')
    expect(wErr.text()).toContain('公告接口未返回')
    expect(wErr.text()).toContain('事件日历接口未返回')
    expect(wErr.text()).not.toContain('近 30 日没有这类公告')
    expect(wErr.text()).not.toContain('事件日历里没有这只票的事件')
    expect(wErr.text()).not.toContain('当前不在 PB6 持仓严重异动监控清单中')
    wErr.unmount()

    // 2. 全量接口成功但记录为空 → 渲染真实空态，绝不误报接口未返回
    resetMocks()
    const wEmpty = mount(PanoRegRisk, { props: { code: '600519.SH' } })
    await flushPromises()
    expect(wEmpty.text()).toContain('当前不在 PB6 持仓严重异动监控清单中')
    expect(wEmpty.text()).toContain('近 30 日没有这类公告')
    expect(wEmpty.text()).toContain('事件日历里没有这只票的事件')
    expect(wEmpty.text()).not.toContain('接口未返回')
    wEmpty.unmount()
  })
})
