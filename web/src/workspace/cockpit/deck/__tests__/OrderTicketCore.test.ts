import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { reactive } from 'vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { QuoteView } from '@/api/market'
import OrderTicketCore from '@/widgets/OrderTicketCore.vue'

const mock = vi.hoisted(() => ({
  preview: vi.fn(),
  place: vi.fn(),
  getOrder: vi.fn(),
  getQuote: vi.fn(),
  getSignal: vi.fn(),
  createAlertRule: vi.fn(),
  confirm: vi.fn(),
  toast: { success: vi.fn(), warn: vi.fn(), info: vi.fn(), error: vi.fn() },
  notify: vi.fn(),
  live: true,
  viewer: false,
  accountStore: {
    book: 'SIM',
    cash: 100_000,
    equity: 100_000,
    openHalted: false,
    haltReason: '',
    accountOk: true,
    positionsOk: true,
    checkedAt: 0,
    snapshot: null as { account: string } | null,
    positions: [] as { symbol: string; quantity: number | null; available: number | null; avgCost: number | null; lastPrice: number | null }[],
    refresh: vi.fn(),
  },
  riskStore: { ready: true, mode: 'L1', killActive: false, checkedAt: 0, refresh: vi.fn() },
  admissionStore: { liveEnabled: false, brokerConnected: false },
  tradeStore: { orders: [] as unknown[], refresh: vi.fn() },
}))

vi.mock('@/api/risk', () => ({ previewOrder: mock.preview }))
vi.mock('@/api/trade', () => ({ placeOrder: mock.place, getOrder: mock.getOrder }))
vi.mock('@/api/market', () => ({ getQuote: mock.getQuote }))
vi.mock('@/api/signals', () => ({ getSignal: mock.getSignal }))
vi.mock('@/api/alert-rules', () => ({ createAlertRule: mock.createAlertRule }))
vi.mock('@/stores/confirm', () => ({ askConfirm: mock.confirm }))
vi.mock('@/ui/useToast', () => ({ useToast: () => mock.toast }))
vi.mock('@/utils/notify', () => ({ deskNotify: mock.notify }))
vi.mock('@/ws/hub', () => ({ isLive: () => mock.live }))
vi.mock('@/stores/account', () => ({ useAccountStore: () => mock.accountStore }))
vi.mock('@/stores/risk', () => ({ useRiskStore: () => mock.riskStore }))
vi.mock('@/stores/admission', () => ({ useAdmissionStore: () => mock.admissionStore }))
vi.mock('@/stores/auth', () => ({ useAuthStore: () => ({ isViewer: () => mock.viewer, operatorName: 'tester' }) }))
vi.mock('@/stores/trade', () => ({ useTradeStore: () => mock.tradeStore }))

function makeQuote(overrides: Partial<QuoteView> = {}): QuoteView {
  return {
    symbol: '600519.SH',
    name: '贵州茅台',
    market: 'SH',
    tradeStatus: 'NORMAL',
    last: 100.0,
    chg: 1.0,
    pctChg: 1.01,
    open: 99.5,
    high: 101.0,
    low: 99.0,
    prevClose: 99.0,
    volume: 10000,
    amount: 1000000,
    turnoverRate: 1.2,
    amplitude: 2.0,
    bid: [{ price: 99.98, volume: 120 }],
    ask: [{ price: 100.02, volume: 80 }],
    peTtm: 25,
    pb: 8,
    circMv: 1e12,
    totalMv: 1e12,
    limitUp: 108.9,
    limitDown: 89.1,
    noLimit: false,
    high52w: null,
    low52w: null,
    volumeRatio: 1.5,
    source: 'snap',
    asOf: '2026-12-24T10:00:00+08:00',
    stale: false,
    found: true,
    ...overrides,
  }
}

let wrapper: VueWrapper | undefined

beforeEach(() => {
  setActivePinia(createPinia())
  vi.useFakeTimers()
  vi.setSystemTime(new Date('2026-12-24T10:00:00+08:00'))
  vi.resetAllMocks()
  localStorage.clear()
  mock.live = true
  mock.viewer = false
  mock.accountStore = reactive({
    book: 'SIM',
    cash: 100_000,
    equity: 100_000,
    openHalted: false,
    haltReason: '',
    accountOk: true,
    positionsOk: true,
    checkedAt: Date.now(),
    snapshot: { account: 'SIM' },
    positions: [],
    refresh: vi.fn(),
  })
  mock.riskStore = reactive({
    ready: true,
    mode: 'L1',
    killActive: false,
    checkedAt: Date.now(),
    refresh: vi.fn(),
  })
  mock.admissionStore = reactive({ liveEnabled: false, brokerConnected: false })
  mock.getQuote.mockResolvedValue(makeQuote())
  mock.preview.mockResolvedValue({
    approved: true,
    blockRule: '',
    reason: '',
    volume: 100,
    adjusted: false,
    amount: 10_000,
    fee: 5.5,
    cashDelta: -10_005.5,
    hits: [],
  })
  mock.place.mockImplementation(async (draft: { clientOrderId: string }) => ({
    id: draft.clientOrderId,
    status: 'submitted',
    reason: '',
  }))
  mock.confirm.mockResolvedValue('ok')
})

afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
  vi.useRealTimers()
})

describe('OrderTicketCore', () => {
  it('supports dynamic A-share order types by channel (qmt/sim all 4 vs emfile limit-only)', async () => {
    wrapper = mount(OrderTicketCore, {
      props: { mode: 'full', book: 'SIM', channel: 'qmt', symbol: '600519.SH' },
    })
    await flushPromises()
    const radios = wrapper.findAll('[role="radio"]')
    expect(radios).toHaveLength(4)
    expect(radios.every((r) => !(r.element as HTMLButtonElement).disabled)).toBe(true)

    await radios[2]!.trigger('click')
    expect(radios[2]!.attributes('aria-checked')).toBe('true')

    await wrapper.setProps({ channel: 'emfile' })
    await flushPromises()
    const updatedRadios = wrapper.findAll('[role="radio"]')
    expect((updatedRadios[0]!.element as HTMLButtonElement).disabled).toBe(false)
    expect((updatedRadios[1]!.element as HTMLButtonElement).disabled).toBe(true)
    expect((updatedRadios[2]!.element as HTMLButtonElement).disabled).toBe(true)
    expect((updatedRadios[3]!.element as HTMLButtonElement).disabled).toBe(true)
    // Auto-falls back to limit
    expect(updatedRadios[0]!.attributes('aria-checked')).toBe('true')
  })

  it('steps price with ArrowUp/ArrowDown respecting pricePrecision(symbol) (0.01 stock & 0.001 ETF)', async () => {
    wrapper = mount(OrderTicketCore, {
      props: { mode: 'dock', book: 'SIM', symbol: '600519.SH', externalQuote: makeQuote() },
    })
    await flushPromises()
    const priceInput = wrapper.find('input[aria-label="委托价格"]')
    await priceInput.setValue('100.00')
    await priceInput.trigger('keydown', { key: 'ArrowUp' })
    expect((priceInput.element as HTMLInputElement).value).toBe('100.01')
    await priceInput.trigger('keydown', { key: 'ArrowDown' })
    expect((priceInput.element as HTMLInputElement).value).toBe('100.00')

    // Switch to 3-decimal ETF 510300.SH
    await wrapper.setProps({
      symbol: '510300.SH',
      externalQuote: makeQuote({ symbol: '510300.SH', last: 4.123, prevClose: 4.1, limitUp: 4.51, limitDown: 3.69 }),
    })
    await priceInput.setValue('4.123')
    await priceInput.trigger('keydown', { key: 'ArrowUp' })
    expect((priceInput.element as HTMLInputElement).value).toBe('4.124')
  })

  it('populates quick prices (涨停扫板 / 卖一+1跳 / 对手价) and disables when quote missing', async () => {
    wrapper = mount(OrderTicketCore, {
      props: { mode: 'dock', book: 'SIM', symbol: '600519.SH', side: 'buy', externalQuote: makeQuote() },
    })
    await flushPromises()
    const priceInput = wrapper.find('input[aria-label="委托价格"]')
    const qbtns = wrapper.findAll('.otc__qbtn')

    // 涨停扫板 → 108.90
    await qbtns[0]!.trigger('click')
    expect((priceInput.element as HTMLInputElement).value).toBe('108.90')

    // 卖一+1跳 → 100.02 + 0.01 = 100.03
    await qbtns[1]!.trigger('click')
    expect((priceInput.element as HTMLInputElement).value).toBe('100.03')

    // 对手价 (buy -> ask1 = 100.02)
    await qbtns[2]!.trigger('click')
    expect((priceInput.element as HTMLInputElement).value).toBe('100.02')

    // Missing L1 ask/bid disables opponent & ask1+1tick (没取到 != 0)
    await wrapper.setProps({ externalQuote: makeQuote({ ask: [], bid: [] }) })
    expect((wrapper.findAll('.otc__qbtn')[1]!.element as HTMLButtonElement).disabled).toBe(true)
    expect((wrapper.findAll('.otc__qbtn')[2]!.element as HTMLButtonElement).disabled).toBe(true)
  })

  it('enforces 2-stage M08 Fail-Closed trial + ConfirmSheet 30s countdown + idempotency key on LIVE', async () => {
    mock.admissionStore.liveEnabled = true
    mock.accountStore.book = 'LIVE'
    mock.accountStore.snapshot = { account: 'LIVE' }

    wrapper = mount(OrderTicketCore, {
      props: { mode: 'dock', book: 'LIVE', channel: 'qmt', symbol: '600519.SH', side: 'buy', externalQuote: makeQuote() },
    })
    await flushPromises()

    const priceInput = wrapper.find('input[aria-label="委托价格"]')
    const volInput = wrapper.find('input[aria-label="委托数量"]')
    await priceInput.setValue('100.00')
    await volInput.setValue('100')

    // Before Stage 1 trial, Stage 2 confirm button is disabled
    const confirmBtn = () => wrapper!.find('.otc__btn-confirm button, button.otc__btn-confirm')
    expect((confirmBtn().element as HTMLButtonElement).disabled).toBe(true)

    // Stage 1: ① 风控试算
    await wrapper.find('.otc__btn-trial').trigger('click')
    await flushPromises()
    expect(mock.preview).toHaveBeenCalledTimes(1)
    expect((confirmBtn().element as HTMLButtonElement).disabled).toBe(false)

    // Stage 2: submit triggers fresh trial -> ConfirmSheet (30s) -> placeOrder with idempotency key
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(mock.confirm).toHaveBeenCalledTimes(1)
    expect(mock.confirm.mock.calls[0]![0]).toMatchObject({
      account: 'LIVE',
      symbol: '600519.SH',
      previewAmount: 10_000,
      previewFee: 5.5,
      previewCashDelta: -10_005.5,
      intentId: expect.any(String),
    })
    expect(mock.place).toHaveBeenCalledTimes(1)
    expect(mock.place.mock.calls[0]![0]).toMatchObject({
      account: 'LIVE',
      symbol: '600519.SH',
      price: 100,
      volume: 100,
      priceType: 'limit',
      intentId: expect.any(String),
    })
  })

  it('locks duplicate submit on unknown network error and reconciles via getOrder', async () => {
    wrapper = mount(OrderTicketCore, {
      props: { mode: 'full', book: 'SIM', symbol: '600519.SH', externalQuote: makeQuote() },
    })
    await flushPromises()
    await wrapper.find('input[aria-label="委托价格"]').setValue('100.00')
    await wrapper.find('input[aria-label="委托数量"]').setValue('100')
    await vi.advanceTimersByTimeAsync(300)
    await flushPromises()

    mock.place.mockRejectedValueOnce(Object.assign(new Error('network timeout'), { status: 0 }))
    await wrapper.find('form').trigger('submit')
    await flushPromises()

    expect(mock.place).toHaveBeenCalledTimes(1)
    expect(wrapper.find('.otc__reconcile').exists()).toBe(true)
    const sentId = mock.place.mock.calls[0]![0].clientOrderId as string

    // Second submit blocked while journal pending
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(mock.place).toHaveBeenCalledTimes(1)

    // Reconcile queries original clientOrderId
    mock.getOrder.mockResolvedValueOnce({ id: sentId, status: 'filled' })
    await wrapper.find('.otc__reconcile button').trigger('click')
    await flushPromises()
    expect(mock.getOrder).toHaveBeenCalledWith(sentId)
    expect(wrapper.find('.otc__reconcile').exists()).toBe(false)
  })

  it('blocks direct form submit (Enter key) on L0, externalBlock, dock offline, or dock without trial', async () => {
    wrapper = mount(OrderTicketCore, {
      props: { mode: 'dock', book: 'SIM', symbol: '600519.SH', side: 'buy', externalQuote: makeQuote() },
    })
    await flushPromises()
    await wrapper.find('input[aria-label="委托价格"]').setValue('100.00')
    await wrapper.find('input[aria-label="委托数量"]').setValue('100')

    // 1. Dock mode without Stage 1 trial -> blocked
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(mock.place).not.toHaveBeenCalled()

    // Complete Stage 1 trial
    await wrapper.find('.otc__btn-trial').trigger('click')
    await flushPromises()

    // 2. L0 mode blocks buy even after trial
    mock.riskStore.mode = 'L0'
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(mock.place).not.toHaveBeenCalled()
    mock.riskStore.mode = 'L1'

    // 3. Dock offline blocks submit
    mock.live = false
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(mock.place).not.toHaveBeenCalled()
    mock.live = true

    // 4. externalBlock blocks submit
    await wrapper.setProps({ externalBlock: '外部闸门拦截' })
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(mock.place).not.toHaveBeenCalled()
  })

  it('aborts submit if killActive / openHalted flips true during refresh or LIVE askConfirm', async () => {
    mock.admissionStore.liveEnabled = true
    mock.accountStore.book = 'LIVE'
    mock.accountStore.snapshot = { account: 'LIVE' }

    // Case A: killActive flips true during beforeSubmitRefresh
    const flipKillOnRefresh = vi.fn(async () => {
      mock.riskStore.killActive = true
    })
    wrapper = mount(OrderTicketCore, {
      props: {
        mode: 'full',
        book: 'LIVE',
        channel: 'qmt',
        symbol: '600519.SH',
        side: 'buy',
        externalQuote: makeQuote(),
        beforeSubmitRefresh: flipKillOnRefresh,
      },
    })
    await flushPromises()
    await wrapper.find('input[aria-label="委托价格"]').setValue('100.00')
    await wrapper.find('input[aria-label="委托数量"]').setValue('100')
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(mock.place).not.toHaveBeenCalled()

    // Case B: openHalted flips true during LIVE askConfirm
    mock.riskStore.killActive = false
    const noopRefresh = vi.fn(async () => {})
    await wrapper.setProps({ beforeSubmitRefresh: noopRefresh })
    mock.confirm.mockImplementationOnce(async () => {
      mock.accountStore.openHalted = true
      return 'ok'
    })
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(mock.confirm).toHaveBeenCalledTimes(1)
    expect(mock.place).not.toHaveBeenCalled()
  })

  it('reactively attaches/detaches Alt+B hotkeys and fails closed on unknown LIVE channel', async () => {
    wrapper = mount(OrderTicketCore, {
      props: {
        mode: 'compact',
        book: 'LIVE',
        channel: 'unknown',
        symbol: '600519.SH',
        enableHotkeys: false,
        externalQuote: makeQuote(),
      },
    })
    await flushPromises()
    const radios = wrapper.findAll('[role="radio"]')
    expect((radios[0]!.element as HTMLButtonElement).disabled).toBe(false)
    expect((radios[1]!.element as HTMLButtonElement).disabled).toBe(true)

    // Switch to SIM and verify reactive enableHotkeys toggle
    await wrapper.setProps({ book: 'SIM', channel: 'sim' })
    await wrapper.find('input[aria-label="委托价格"]').setValue('100.00')
    await wrapper.find('input[aria-label="委托数量"]').setValue('100')
    await vi.advanceTimersByTimeAsync(300)
    await flushPromises()

    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'b', altKey: true }))
    await flushPromises()
    expect(mock.place).not.toHaveBeenCalled()

    await wrapper.setProps({ enableHotkeys: true })
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'b', altKey: true }))
    await flushPromises()
    expect(mock.place).toHaveBeenCalledTimes(1)
  })

  it('compact mode renders inline 买一/卖一 micro-ticker with click-to-fill and disabled — when quote missing', async () => {
    wrapper = mount(OrderTicketCore, {
      props: {
        mode: 'compact',
        book: 'SIM',
        channel: 'qmt',
        symbol: '600519.SH',
        externalQuote: makeQuote(),
      },
    })
    await flushPromises()

    const ticker = wrapper.find('.otc__l1-ticker')
    expect(ticker.exists()).toBe(true)
    const bidBtn = ticker.find('.otc__l1-btn--bid')
    const askBtn = ticker.find('.otc__l1-btn--ask')
    expect(bidBtn.text()).toContain('买一')
    expect(bidBtn.text()).toContain('99.98')
    expect(askBtn.text()).toContain('卖一')
    expect(askBtn.text()).toContain('100.02')
    expect((bidBtn.element as HTMLButtonElement).disabled).toBe(false)
    expect((askBtn.element as HTMLButtonElement).disabled).toBe(false)

    const priceInput = wrapper.find('input[aria-label="委托价格"]')
    await bidBtn.trigger('click')
    expect((priceInput.element as HTMLInputElement).value).toBe('99.98')
    await askBtn.trigger('click')
    expect((priceInput.element as HTMLInputElement).value).toBe('100.02')

    // Missing/offline L1 quote: disabled and renders — (never 0)
    await wrapper.setProps({ externalQuote: makeQuote({ bid: [], ask: [], found: false }) })
    await flushPromises()
    expect((bidBtn.element as HTMLButtonElement).disabled).toBe(true)
    expect((askBtn.element as HTMLButtonElement).disabled).toBe(true)
    expect(bidBtn.text()).toContain('—')
    expect(askBtn.text()).toContain('—')
    expect(bidBtn.text()).not.toContain('0.00')
  })

  it('dock mode renders signalPositionPct 建议 button with dedicated flex class and fills calculated lot shares', async () => {
    wrapper = mount(OrderTicketCore, {
      props: {
        mode: 'dock',
        book: 'SIM',
        channel: 'qmt',
        symbol: '600519.SH',
        side: 'buy',
        signalPositionPct: 0.2,
        externalQuote: makeQuote(),
      },
    })
    await flushPromises()

    await wrapper.find('input[aria-label="委托价格"]').setValue('100.00')
    await flushPromises()

    // Equity 100,000 * 20% / 100.00 = 200 shares
    const suggestBtn = wrapper.find('.otc__frac-btn--suggest')
    expect(suggestBtn.exists()).toBe(true)
    expect(suggestBtn.text()).toBe('建议 200')
    // Must sit beside the 4 wrapped fraction buttons, not inside .otc__frac-wrap
    expect(wrapper.findAll('.otc__frac-wrap')).toHaveLength(4)
    expect(suggestBtn.element.parentElement?.classList.contains('otc__frac-row')).toBe(true)

    await suggestBtn.trigger('click')
    expect((wrapper.find('input[aria-label="委托数量"]').element as HTMLInputElement).value).toBe('200')
  })
})
