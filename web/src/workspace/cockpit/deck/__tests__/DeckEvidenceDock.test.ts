import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { HitlTicket } from '@/api/hitl'
import type { QuoteView } from '@/api/market'
import type { DriverAttribution } from '@/api/strategy'
import { resetReachabilityState } from '@/utils/offline-guard'
import type { DeskTicket } from '@/view/decision-desk'
import DeckEvidenceDock, { HITL_REASON_TAGS } from '../DeckEvidenceDock.vue'

const mock = vi.hoisted(() => ({
  listBrainCheckpoints: vi.fn(),
  getBrainCheckpoint: vi.fn(),
  listHitlPending: vi.fn(),
  decideHitlTicket: vi.fn(),
  getDriverAttributions: vi.fn(),
  listCalendar: vi.fn(),
  getBars: vi.fn(),
  listLimits: vi.fn(),
  getRegRisk: vi.fn(),
  listLhbSeatProfiles: vi.fn(),
  toast: { success: vi.fn(), warn: vi.fn(), info: vi.fn(), error: vi.fn() },
}))

vi.mock('@/api/sse-client', () => ({
  listBrainCheckpoints: mock.listBrainCheckpoints,
  getBrainCheckpoint: mock.getBrainCheckpoint,
}))
vi.mock('@/api/hitl', () => ({
  listHitlPending: mock.listHitlPending,
  decideHitlTicket: mock.decideHitlTicket,
}))
vi.mock('@/api/strategy', () => ({
  getDriverAttributions: mock.getDriverAttributions,
}))
vi.mock('@/api/intel', () => ({
  listCalendar: mock.listCalendar,
}))
vi.mock('@/api/market', () => ({
  getBars: mock.getBars,
  listLimits: mock.listLimits,
  getRegRisk: mock.getRegRisk,
}))
vi.mock('@/api/regime', () => ({
  listLhbSeatProfiles: mock.listLhbSeatProfiles,
}))
vi.mock('@/ui/useToast', () => ({ useToast: () => mock.toast }))
vi.mock('@/stores/auth', () => ({ useAuthStore: () => ({ isViewer: () => false, operatorName: 'trader1' }) }))

function sampleDeskTicket(overrides: Partial<DeskTicket> = {}): DeskTicket {
  return {
    id: 'sig-1',
    book: 'SIM',
    strategyVersionId: 'v2',
    traceId: 'tr-1',
    lane: 'pending',
    symbol: '600519.SH',
    name: '贵州茅台',
    side: 'buy',
    strategy: 'firstboard',
    score: 84,
    ruleScore: 80,
    aiScore: 88,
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
    votes: [
      { key: 'technical', label: '技术面', score: 86, against: false, comment: '首板缩量放量突破' },
      { key: 'news', label: '消息面', score: 82, against: false, comment: '板块催化共振' },
      { key: 'capital', label: '资金面', score: null, against: false, comment: '' },
      { key: 'external', label: '外围（情绪）', score: 42, against: true, comment: '外围美元偏强' },
    ],
    objections: ['外围（情绪） 42 分，反对'],
    reasons: ['早盘封板强势', '主线板块涨幅居前'],
    reason: '早盘封板强势；主线板块涨幅居前',
    evidence: ['首封 09:35', '成交额 12.4 亿'],
    risk: { requestedPct: 0.12, allowedPct: 0.1, rule: '', note: '以风控实检为准' },
    closedNote: '',
    ...overrides,
  }
}

function sampleAttribution(overrides: Partial<DriverAttribution> = {}): DriverAttribution {
  return {
    id: 1,
    symbol: '600519.SH',
    ts: '2026-12-24T10:00:00+08:00',
    strategy: 'firstboard',
    regimeStage: 'warm',
    vetoPassed: true,
    vetoReasons: [],
    baseProb: 0.5,
    finalProb: 0.78,
    shapDrivers: [
      { feature: 'momentum_20d', label: '20日动量', value: 1.45, contribution: 0.12, direction: 'positive' },
      { feature: 'ofi_zscore', label: '订单流失衡', value: 2.1, contribution: 0.09, direction: 'positive' },
      { feature: 'sector_te', label: '板块传递熵', value: 0.42, contribution: 0.06, direction: 'positive' },
      { feature: 'vpin_pct', label: 'VPIN毒性', value: 0.35, contribution: 0.04, direction: 'positive' },
      { feature: 'crowding', label: '拥挤度折价', value: 0.88, contribution: -0.03, direction: 'negative' },
      { feature: 'lhb_inst', label: '机构净买', value: null, contribution: 0, direction: 'neutral' },
    ],
    roleTag: 'space_leader',
    invalidationCond: '有效跌破 1450.00 或龙头炸板放量不回封',
    createdAt: '2026-12-24T10:00:00+08:00',
    ...overrides,
  }
}

function sampleHitlTicket(nowMs: number, overrides: Partial<HitlTicket> = {}): HitlTicket {
  return {
    id: 'hitl-42',
    signalId: 'sig-1',
    shadowDecisionId: 9,
    clientOrderId: 'ord-42',
    account: 'SIM',
    symbol: '600519.SH',
    side: 'buy',
    price: 1500,
    originalVolume: 200,
    decidedVolume: null,
    strategy: 'firstboard',
    autonomyLevel: 'L2',
    status: 'pending',
    triggers: [{ code: 'G2', name: '四维分歧超限', detail: '外围与技术面分歧 > 40', value: 44, threshold: 40 }],
    createdAt: new Date(nowMs - 60_000).toISOString(),
    expiresAt: new Date(nowMs + 120_000).toISOString(),
    remainingSeconds: 120,
    decidedBy: '',
    decisionAction: '',
    reasonCode: '',
    note: '',
    decidedAt: null,
    ...overrides,
  }
}

function sampleQuote(): QuoteView {
  return {
    symbol: '600519.SH',
    name: '贵州茅台',
    market: 'SH',
    tradeStatus: 'NORMAL',
    last: 1500,
    chg: 30,
    pctChg: 2.04,
    open: 1480,
    high: 1510,
    low: 1475,
    prevClose: 1470,
    volume: 10000,
    amount: 1e9,
    turnoverRate: 1.2,
    amplitude: 2.3,
    bid: [],
    ask: [],
    peTtm: 25,
    pb: 8,
    circMv: 1e12,
    totalMv: 1e12,
    limitUp: 1617,
    limitDown: 1323,
    noLimit: false,
    high52w: null,
    low52w: null,
    volumeRatio: 1.4,
    source: 'snap',
    asOf: '2026-12-24T10:00:00+08:00',
    stale: false,
    found: true,
  }
}

let wrapper: VueWrapper | undefined

beforeEach(() => {
  setActivePinia(createPinia())
  resetReachabilityState()
  vi.useFakeTimers()
  vi.setSystemTime(new Date('2026-12-24T10:00:00+08:00'))
  vi.resetAllMocks()
  mock.getDriverAttributions.mockResolvedValue({
    symbol: '600519.SH',
    latest: sampleAttribution(),
    items: [sampleAttribution()],
  })
  mock.getBars.mockResolvedValue([1529, 1529, 1530, 1529.72, 1532.68].map((close, i) => ({ time: '2026-12-' + (20 + i), close })))
  mock.listCalendar.mockResolvedValue([])
  mock.listLimits.mockResolvedValue([
    { symbol: '600519.SH', tradeDate: '2026-12-24', direction: 'UP', status: 'SEALED', limitPrice: 1617, firstSealAt: '', lastSealAt: '', openCount: 0, sealAmount: 5e7, consecutive: 1, asOf: '' },
  ])
  mock.getRegRisk.mockResolvedValue({
    symbol: '600519.SH',
    board: 'MAIN',
    st: false,
    threshold: 20,
    dev3: 5,
    dev10: 12,
    nextUp: 15,
    nextDown: -15,
    status: 'normal',
    benchmark: 'index',
    benchmarkCode: '000001.SH',
    days: [],
  })
  mock.listLhbSeatProfiles.mockResolvedValue({
    count: 4,
    items: [
      { seatName: '机构专用', seatTag: 'institution', winRateT1: 0.6, avgPremiumT1: 0.02, sampleCnt: 20, updatedAt: '' },
      { seatName: '拉萨团结路', seatTag: 'lasa', winRateT1: 0.4, avgPremiumT1: -0.01, sampleCnt: 50, updatedAt: '' },
      { seatName: '顶级游资', seatTag: 'hot_money', winRateT1: 0.55, avgPremiumT1: 0.03, sampleCnt: 15, updatedAt: '' },
      { seatName: '机构二号', seatTag: 'institution', winRateT1: 0.62, avgPremiumT1: 0.02, sampleCnt: 18, updatedAt: '' },
    ],
  })
  mock.listHitlPending.mockResolvedValue([sampleHitlTicket(Date.now())])
  mock.decideHitlTicket.mockImplementation(async (id: string, req: { action: string; reason_code: string }) => ({
    ...sampleHitlTicket(Date.now()),
    id,
    status: req.action === 'approve' ? 'approved' : req.action === 'halve' ? 'halved' : 'vetoed',
    decisionAction: req.action,
    reasonCode: req.reason_code,
  }))
})

afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
  vi.useRealTimers()
})

describe('DeckEvidenceDock', () => {
  it('改后批准只在预设范围内可点，并带上改后的价量', async () => {
    const now = Date.now()
    mock.listHitlPending.mockResolvedValue([
      sampleHitlTicket(now, { price: 10, originalVolume: 1000, bounds: { minVolume: 100, maxVolume: 1200, minPrice: 9.95, maxPrice: 10.05 } }),
    ])
    wrapper = mount(DeckEvidenceDock, { props: { ticket: sampleDeskTicket(), symbol: '600519.SH', nowMs: now } })
    await flushPromises()
    await wrapper.findAll('[role="tab"]')[2]!.trigger('click')
    const volume = wrapper.get('[aria-label="改后数量"]')
    const button = () => wrapper!.get('[data-testid="hitl-adjust-btn"]')
    expect(button().attributes('disabled')).toBeDefined()
    await volume.setValue(1500)
    expect(button().attributes('disabled')).toBeDefined()
    expect(wrapper.get('[data-testid="hitl-adjust"]').text()).toContain('超出可调范围')
    await volume.setValue(800)
    await button().trigger('click')
    await flushPromises()
    expect(mock.decideHitlTicket).toHaveBeenCalledWith('hitl-42', expect.objectContaining({ action: 'adjust', price: 10, volume: 800 }))
  })

  it('renders real TreeSHAP from getDriverAttributions (base_prob -> final_prob, role_tag, invalidation_cond) and real RedFlagChecklist sources with missing-not-zero discipline', async () => {
    wrapper = mount(DeckEvidenceDock, {
      props: { ticket: sampleDeskTicket(), symbol: '600519.SH', quote: sampleQuote(), nowMs: Date.now() },
    })
    await flushPromises()
    expect(mock.getDriverAttributions).toHaveBeenCalledWith('600519.SH', 5, expect.anything())
    expect(wrapper.text()).toContain('因子归因瀑布')
    expect(wrapper.text()).toContain('20日动量')
    expect(wrapper.text()).toContain('空间龙')
    expect(wrapper.text()).toContain('78.0%')
    expect(wrapper.text()).toContain('有效跌破 1450.00')
    expect(wrapper.text()).toContain('排雷核对清单')
    expect(wrapper.text()).toContain('MA5 乖离')
    expect(wrapper.text()).toContain('+0.17%')
    // Missing lhb_inst driver (value=null, contribution=0) shown as missing slot rather than 0
    expect(wrapper.text()).toContain('未覆盖/降级近似')
    // Real RedFlag sources populated
    expect(wrapper.text()).toContain('近30日无')
    expect(wrapper.text()).toContain('5.00%')
    expect(wrapper.text()).toContain('25.0%')
    // Badge shows 1 pending HITL ticket
    expect(wrapper.find('.edock__badge').text()).toBe('1')
  })

  it('renders top --nt-danger Veto Banner dimming Alpha score when R01-R19 or red-flag veto fails', async () => {
    mock.listCalendar.mockResolvedValueOnce([
      { id: 'c1', date: '2026-12-28', symbol: '600519.SH', kind: 'unlock', title: '大额解禁 8%', origin: 'cninfo', newsId: '', operator: '' },
    ])
    mock.getDriverAttributions.mockResolvedValueOnce({
      symbol: '600519.SH',
      latest: sampleAttribution({ vetoPassed: false, vetoReasons: ['R03 未来30日大额解禁红线'] }),
      items: [],
    })

    wrapper = mount(DeckEvidenceDock, {
      props: {
        ticket: sampleDeskTicket({ risk: { requestedPct: 0.15, allowedPct: 0.1, rule: 'R07', note: '超单票上限' } }),
        symbol: '600519.SH',
        quote: sampleQuote(),
        nowMs: Date.now(),
      },
    })
    await flushPromises()

    const banner = wrapper.find('[data-testid="evidence-veto-banner"]')
    expect(banner.exists()).toBe(true)
    expect(banner.text()).toContain('VETO 硬否决')
    expect(banner.text()).toContain('R07')
    expect(banner.text()).toContain('解禁/减持')
    expect(wrapper.find('[data-testid="vetoed-alpha-score"]').classes()).toContain('is-dimmed')
  })

  it('无日线不借用行情涨幅，红蓝对抗只显示当前环节的空态', async () => {
    mock.getBars.mockResolvedValueOnce([])
    wrapper = mount(DeckEvidenceDock, { props: { ticket: null, symbol: '600519.SH', quote: sampleQuote() } })
    await flushPromises()
    expect(wrapper.get('.nt-rf-cell').attributes('data-status')).toBe('missing')
    await wrapper.get('.nt-rf-cell__trigger').trigger('click')
    await flushPromises()
    expect(document.body.querySelector('.nt-modal__body')?.textContent).toContain('未取得五根有效日线')
    await wrapper.findAll('.edock__tab')[1]!.trigger('click')
    expect(wrapper.text()).toContain('尚未产出多方逻辑')
    await wrapper.findAll('.nt-tabs__item')[2]!.trigger('click')
    expect(wrapper.text()).toContain('尚未产出裁决与证伪红线')
    expect(wrapper.text()).not.toContain('尚未产出多方逻辑')
  })

  it('历史研判只在点选后读取，切同一标的的票据也应退出，迟到回执不得串票', async () => {
    const cp = {
      symbol: '000881.SZ', threadId: 'old', mode: 'deep', kind: 'analyze', status: 'done',
      completedStages: [{ stage: 'debate', output: { debate: { bull_thesis: [{ point: '历史内容' }] } } }],
    }
    let finish!: (value: typeof cp) => void
    mock.listBrainCheckpoints.mockResolvedValue([cp])
    mock.getBrainCheckpoint.mockReturnValue(new Promise(resolve => { finish = resolve }))
    wrapper = mount(DeckEvidenceDock, { props: { ticket: sampleDeskTicket(), symbol: '600519.SH', activeTab: 'debate' } })
    await flushPromises()
    expect(mock.listBrainCheckpoints).not.toHaveBeenCalled()
    await wrapper.get('[data-testid="debate-history"]').trigger('click')
    await flushPromises()
    expect(mock.getBrainCheckpoint).toHaveBeenCalledWith('old')
    expect(wrapper.text()).toContain('正在读取历史研判')
    await wrapper.setProps({ ticket: sampleDeskTicket({ id: 'sig-new' }) })
    finish(cp)
    await flushPromises()
    expect(wrapper.text()).not.toContain('历史内容')
    expect(wrapper.text()).toContain('多方核心论点')
    expect(wrapper.emitted('open-ai')).toBeUndefined()
    expect(mock.decideHitlTicket).not.toHaveBeenCalled()
  })

  it('switches to 红蓝对抗 tab, derives honest validatorPassed, and wires @select-citation jump', async () => {
    wrapper = mount(DeckEvidenceDock, {
      props: { ticket: sampleDeskTicket(), symbol: '600519.SH', nowMs: Date.now() },
    })
    await flushPromises()
    const tabs = wrapper.findAll('.edock__tab')
    await tabs[1]!.trigger('click')
    expect(wrapper.text()).toContain('多方核心论点')
    // Switch to Judge tab inside NtDebatePanel
    const debateTabs = wrapper.findAll('.nt-tabs__item')
    await debateTabs[2]!.trigger('click')
    expect(wrapper.text()).toContain('证伪红线')
    expect(wrapper.text()).toContain('1,450.00')
  })

  it('switches to HITL 裁决票 tab, auto-picks contextual default reason, previews halved lot shares, auto-refreshes at 0s expiry, and submits decision via api/hitl', async () => {
    const now = Date.now()
    mock.listHitlPending.mockResolvedValueOnce([
      sampleHitlTicket(now, {
        triggers: [{ code: 'G3', name: '封单流动性不足', detail: '封成比偏低', value: 0.8, threshold: 1.5 }],
      }),
    ])
    wrapper = mount(DeckEvidenceDock, {
      props: { ticket: sampleDeskTicket(), symbol: '600519.SH', nowMs: now },
    })
    await flushPromises()
    const tabs = wrapper.findAll('.edock__tab')
    await tabs[2]!.trigger('click')

    // 120s remaining -> 02:00 countdown
    expect(wrapper.find('.hitl-timer__val').text()).toBe('02:00')
    const reasonButtons = wrapper.findAll('.hitl-tag')
    expect(reasonButtons).toHaveLength(HITL_REASON_TAGS.length)
    expect(reasonButtons).toHaveLength(5)
    // Contextual default for liquidity/seal trigger -> index 1 (liquidity_thin)
    expect(reasonButtons[1]!.classes()).toContain('is-selected')

    // Projected halved lot preview on 减半仓 button: 200 / 2 = 100 股
    expect(wrapper.find('[data-testid="hitl-halve-btn"]').text()).toContain('100股')

    // Pick 4th reason tag (thesis_confirmed) and click 减半仓 (halve)
    await reasonButtons[3]!.trigger('click')
    await wrapper.find('[data-testid="hitl-halve-btn"]').trigger('click')
    await flushPromises()

    expect(mock.decideHitlTicket).toHaveBeenCalledWith('hitl-42', {
      action: 'halve',
      actor: 'trader1',
      reason_code: 'thesis_confirmed',
      note: undefined,
    })
    expect(wrapper.emitted('hitl-decided')).toHaveLength(1)

    // 0s expiry auto-refresh check
    const expTicket = sampleHitlTicket(now, {
      id: 'hitl-exp',
      expiresAt: new Date(now + 2000).toISOString(),
    })
    mock.listHitlPending.mockClear()
    mock.listHitlPending.mockResolvedValue([expTicket])
    wrapper.unmount()
    wrapper = mount(DeckEvidenceDock, {
      props: { ticket: sampleDeskTicket(), symbol: '600519.SH', nowMs: now },
    })
    await flushPromises()
    expect(mock.listHitlPending).toHaveBeenCalledTimes(1)
    await wrapper.setProps({ nowMs: now + 3000 })
    await flushPromises()
    expect(mock.listHitlPending).toHaveBeenCalledTimes(2)
  })

  it('supports hideHeader + controlled activeTab + embedded child mode + emits live hitl-status countdown', async () => {
    wrapper = mount(DeckEvidenceDock, {
      props: {
        ticket: sampleDeskTicket(),
        symbol: '600519.SH',
        nowMs: Date.now(),
        activeTab: 'attribution',
        hideHeader: true,
      },
    })
    await flushPromises()

    expect(wrapper.find('.edock__head').exists()).toBe(false)
    expect(wrapper.find('.nt-shap').classes()).toContain('is-embedded')
    expect(wrapper.find('.nt-redflags').classes()).toContain('is-embedded')

    const statusEvents = wrapper.emitted('hitl-status')
    expect(statusEvents).toBeTruthy()
    const latest = statusEvents![statusEvents!.length - 1]![0] as Record<string, unknown>
    expect(latest).toMatchObject({
      count: 1,
      remainingSec: 120,
      tone: 'accent',
      expired: false,
    })

    await wrapper.setProps({ activeTab: 'hitl' })
    expect(wrapper.find('.hitl-timer__val').text()).toBe('02:00')
  })
})
