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
  planAlgoOrder: vi.fn(),
  submitAlgoOrder: vi.fn(),
  listAlgoOrders: vi.fn(),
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
vi.mock('@/api/deep', () => ({
  planAlgoOrder: mock.planAlgoOrder,
  submitAlgoOrder: mock.submitAlgoOrder,
  listAlgoOrders: mock.listAlgoOrders,
}))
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
  mock.tradeStore = reactive({ orders: [] as unknown[], refresh: vi.fn() })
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

  it('does NOT attach a duplicate window Alt+B/Alt+S listener (owned exclusively by globalShortcutRegistry) and fails closed on unknown LIVE channel', async () => {
    wrapper = mount(OrderTicketCore, {
      props: {
        mode: 'compact',
        book: 'LIVE',
        channel: 'unknown',
        symbol: '600519.SH',
        enableHotkeys: true,
        externalQuote: makeQuote(),
      },
    })
    await flushPromises()
    const radios = wrapper.findAll('[role="radio"]')
    expect((radios[0]!.element as HTMLButtonElement).disabled).toBe(false)
    expect((radios[1]!.element as HTMLButtonElement).disabled).toBe(true)

    // Switch to SIM and verify window Alt+B / Alt+S never bypasses globalShortcutRegistry or fires placeOrder
    await wrapper.setProps({ book: 'SIM', channel: 'sim', enableHotkeys: true })
    await wrapper.find('input[aria-label="委托价格"]').setValue('100.00')
    await wrapper.find('input[aria-label="委托数量"]').setValue('100')
    await vi.advanceTimersByTimeAsync(300)
    await flushPromises()

    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'b', altKey: true }))
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 's', altKey: true }))
    await flushPromises()
    expect(mock.place).not.toHaveBeenCalled()
  })

  it('enforces A-share price cage (ChiNext STAGED_INACTIVE vs STAR REJECTED + 1-click clamp), 09:19:50 no-cancel lock, call-auction limit-only, maxOrderVolume, ¥5 friction, T+1 split & dock 跌停卖', async () => {
    // 1. ChiNext (300750.SZ) out-of-cage -> STAGED_INACTIVE warning + 1-click [贴笼价] clamp
    wrapper = mount(OrderTicketCore, {
      props: {
        mode: 'dock',
        book: 'SIM',
        channel: 'qmt',
        symbol: '300750.SZ',
        side: 'buy',
        externalQuote: makeQuote({ symbol: '300750.SZ', last: 100, prevClose: 100, ask: [{ price: 100, volume: 50 }], bid: [{ price: 99.9, volume: 50 }], limitUp: 120, limitDown: 80 }),
      },
    })
    await flushPromises()
    await wrapper.find('input[aria-label="委托价格"]').setValue('105.00')
    await wrapper.find('input[aria-label="委托数量"]').setValue('100')
    await flushPromises()

    expect(wrapper.find('[data-testid="price-cage-warn"]').text()).toContain('STAGED_INACTIVE')
    await wrapper.find('[data-testid="cage-clamp-btn"]').trigger('click')
    expect((wrapper.find('input[aria-label="委托价格"]').element as HTMLInputElement).value).toBe('102.00')

    // ¥5 min-commission friction hint on notional 10,200 (< 20,000)
    expect(wrapper.find('[data-testid="min-commission-hint"]').exists()).toBe(true)

    // 2. STAR (688001.SH) out-of-cage -> REJECTED + maxOrderVolume(100,000) block
    await wrapper.setProps({
      symbol: '688001.SH',
      externalQuote: makeQuote({ symbol: '688001.SH', last: 50, prevClose: 50, ask: [{ price: 50, volume: 50 }], bid: [{ price: 49.9, volume: 50 }], limitUp: 60, limitDown: 40 }),
    })
    await wrapper.find('input[aria-label="委托价格"]').setValue('52.50')
    await wrapper.find('input[aria-label="委托数量"]').setValue('100001')
    await flushPromises()
    expect(wrapper.find('[data-testid="price-cage-warn"]').text()).toContain('REJECTED')

    // 3. T+1 4-way split & dock 跌停卖 panic flush preset
    mock.accountStore.positions = [{ symbol: '600519.SH', quantity: 500, available: 200, avgCost: 98, lastPrice: 100 }]
    mock.tradeStore.orders = [{ id: 'ord-sell-1', symbol: '600519.SH', side: 'sell', status: 'submitted', price: 101, volume: 100, filled: 0 }]
    await wrapper.setProps({ symbol: '600519.SH', side: 'sell', externalQuote: makeQuote() })
    await flushPromises()
    const t1Text = wrapper.find('[data-testid="t1-split"]').text()
    expect(t1Text).toContain('总持 500')
    expect(t1Text).toContain('可卖 200')
    expect(t1Text).toContain('今冻 200')
    expect(t1Text).toContain('在途卖冻 100')
    await wrapper.find('[data-testid="panic-limit-down-btn"]').trigger('click')
    expect((wrapper.find('input[aria-label="委托价格"]').element as HTMLInputElement).value).toBe('89.10')

    // 4. 09:19:55 CST -> no-cancel lock warning + call-auction limit-only guard + cage lifted
    vi.setSystemTime(new Date('2026-12-24T09:19:55+08:00'))
    await vi.advanceTimersByTimeAsync(1100)
    await flushPromises()
    expect(wrapper.find('[data-testid="no-cancel-warning"]').text()).toContain('不可撤单')
    const radios = wrapper.findAll('[role="radio"]')
    expect((radios[1]!.element as HTMLButtonElement).disabled).toBe(true)
    expect(wrapper.find('[data-testid="price-cage-warn"]').exists()).toBe(false)
  })

  it('wires all 5 Wave 2A EMS algos (TWAP/UVWAP/POV/ICEBERG/LIMIT_SWEEP), validates child-slice >= minBuyLot, shows cageClamped badge, enforces Viewer RBAC, and handles 403/503 Fail-Closed cleanly', async () => {
    mock.planAlgoOrder.mockResolvedValue({
      algo: 'TWAP',
      symbol: '600519.SH',
      side: 'buy',
      totalVolume: 2000,
      sliceCount: 15,
      slices: [
        { sliceIndex: 0, scheduledAt: '2026-12-24T10:01:00+08:00', symbol: '600519.SH', side: 'buy', volume: 100, price: 102.02, priceType: 'limit', algo: 'TWAP', reason: '', cageClamped: true },
      ],
    })
    mock.submitAlgoOrder.mockResolvedValue({
      parentId: 'algo-p-1',
      account: 'SIM',
      symbol: '600519.SH',
      side: 'buy',
      algo: 'TWAP',
      status: 'active',
      totalVolume: 2000,
      filledVolume: 0,
      limitPrice: 100,
      childOrderIds: ['c1'],
      reason: '',
    })

    wrapper = mount(OrderTicketCore, {
      props: { mode: 'dock', book: 'SIM', channel: 'qmt', symbol: '600519.SH', side: 'buy', externalQuote: makeQuote() },
    })
    await flushPromises()

    const select = wrapper.find('[data-testid="ems-algo-select"]')
    const optionValues = select.findAll('option').map((o) => (o.element as HTMLOptionElement).value)
    expect(optionValues).toEqual(['direct', 'TWAP', 'UVWAP', 'POV', 'ICEBERG', 'LIMIT_SWEEP'])
    // Params panel collapsed when direct
    expect(wrapper.find('[data-testid="ems-params-panel"]').exists()).toBe(false)

    // Select TWAP -> params expand; volume 200 across 15 slices -> child-slice < minBuyLot(100) validation error
    await select.setValue('TWAP')
    await wrapper.find('input[aria-label="委托价格"]').setValue('100.00')
    await wrapper.find('input[aria-label="委托数量"]').setValue('200')
    await flushPromises()
    expect(wrapper.find('[data-testid="ems-params-panel"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="ems-slice-error"]').exists()).toBe(true)

    // Increase volume to 2000 -> passes slice check -> Stage 1 trial invokes planAlgoOrder & shows cageClamped badge
    await wrapper.find('input[aria-label="委托数量"]').setValue('2000')
    await flushPromises()
    expect(wrapper.find('[data-testid="ems-slice-error"]').exists()).toBe(false)

    await wrapper.find('.otc__btn-trial').trigger('click')
    await flushPromises()
    expect(mock.planAlgoOrder).toHaveBeenCalledTimes(1)
    expect(wrapper.find('[data-testid="algo-cage-clamped"]').exists()).toBe(true)

    // Stage 2 submit invokes submitAlgoOrder + emits actionable toast receipt
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(mock.submitAlgoOrder).toHaveBeenCalledTimes(1)
    expect(mock.toast.success).toHaveBeenCalledWith(
      '算法母单已受理',
      expect.any(String),
      expect.objectContaining({ actionLabel: '查看委托 ›' }),
    )

    // 503 Fail-Closed error displays clean EMS message
    mock.planAlgoOrder.mockRejectedValueOnce(Object.assign(new Error('audit unavailable'), { status: 503 }))
    await wrapper.find('.otc__btn-trial').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="ems-plan-preview"]').text()).toContain('503 Fail-Closed')

    // Viewer RBAC disables EMS selector
    mock.viewer = true
    wrapper.unmount()
    wrapper = mount(OrderTicketCore, {
      props: { mode: 'dock', book: 'SIM', channel: 'qmt', symbol: '600519.SH', side: 'buy', externalQuote: makeQuote() },
    })
    await flushPromises()
    expect((wrapper.find('[data-testid="ems-algo-select"]').element as HTMLSelectElement).disabled).toBe(true)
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

  async function mountFilled(price = '100.00', volume = '100', props: Record<string, unknown> = {}) {
    wrapper = mount(OrderTicketCore, {
      props: { mode: 'full', book: 'SIM', symbol: '600519.SH', externalQuote: makeQuote(), ...props },
    })
    await flushPromises()
    await wrapper.find('input[aria-label="委托价格"]').setValue(price)
    await wrapper.find('input[aria-label="委托数量"]').setValue(volume)
    await vi.advanceTimersByTimeAsync(300)
    await flushPromises()
    return wrapper
  }
  const priceOf = (w: VueWrapper) => (w.find('input[aria-label="委托价格"]').element as HTMLInputElement).value

  it('快查清空证券即撤销旧价、数量、止损建议和在途放行', async () => {
    const w = await mountFilled('100', '300', { mode: 'dock' })
    const stop = w.get('input[aria-label="止损价（元）"]')
    await stop.setValue('97.50')
    let resolve!: (value: unknown) => void
    mock.preview.mockReturnValueOnce(new Promise((done) => { resolve = done }))
    await w.get('.otc__btn-trial').trigger('click')
    await w.setProps({ symbol: '', externalQuote: null })
    resolve({ approved: true })
    await flushPromises()
    expect(priceOf(w)).toBe('')
    expect((stop.element as HTMLInputElement).value).toBe('')
    expect((w.get('input[aria-label="委托数量"]').element as HTMLInputElement).value).toBe('')
    expect(w.find('.otc__preview').exists()).toBe(false)
    expect(w.get('.otc__btn-confirm').attributes('disabled')).toBeDefined()
  })

  it('空仓卖出区分可卖零股和未读取，改正股数立即清掉错误', async () => {
    const w = await mountFilled('100', '99', { mode: 'dock', side: 'sell' })
    expect(w.get('.otc__bp-strip').text()).toContain('可卖 0股')
    await w.setProps({ positionsOk: false })
    expect(w.get('.otc__bp-strip').text()).toContain('可卖 —')
    await w.get('.otc__btn-trial').trigger('click')
    expect(w.text()).toContain('委托数量须为正整数')
    await w.get('input[aria-label="委托数量"]').setValue('100')
    expect(w.text()).not.toContain('委托数量须为正整数')
  })

  it('收盘拒绝只显示一次，改价立即清除', async () => {
    const w = await mountFilled('100', '100', { mode: 'dock' })
    mock.preview.mockResolvedValueOnce({
      approved: false, blockRule: 'R03', reason: '可交易：时段 CLOSED 不接受委托',
      hits: [{ pass: false, code: 'R03', name: '可交易', detail: '时段 CLOSED 不接受委托' }],
    })
    await w.get('.otc__btn-trial').trigger('click')
    await flushPromises()
    expect(w.text().match(/R03/g)).toHaveLength(1)
    expect(w.get('.otc__dock-result').text()).toContain('当前休市')
    await w.get('input[aria-label="委托价格"]').setValue('99.50')
    expect(w.text()).not.toContain('R03')
  })

  it('换标的清掉旧价旧量；预填自带的新价不受影响', async () => {
    const w = await mountFilled('10.00', '500')
    await w.setProps({ symbol: '000001.SZ' })
    await flushPromises()
    expect(priceOf(w)).toBe('')
    ;(w.vm as unknown as { prefill: (p: unknown) => void }).prefill({ symbol: '300750.SZ', side: 'buy', price: 205.5, volume: 200 })
    await flushPromises()
    expect(priceOf(w)).toBe('205.50')
    expect((w.find('input[aria-label="委托数量"]').element as HTMLInputElement).value).toBe('200')
  })

  it('后端 200 + rejected 不报「已受理」，也不冒泡 submitted', async () => {
    mock.place.mockImplementation(async (d: { clientOrderId: string }) => ({
      id: d.clientOrderId,
      status: 'rejected',
      reason: '可用资金不足',
    }))
    const w = await mountFilled()
    await w.find('form').trigger('submit')
    await flushPromises()
    expect(mock.place).toHaveBeenCalledTimes(1)
    expect(mock.toast.success).not.toHaveBeenCalled()
    expect(mock.toast.error).toHaveBeenCalled()
    expect(w.text()).toContain('可用资金不足')
    expect(w.emitted('submitted')).toBeUndefined()
    expect(w.find('.otc__reconcile').exists()).toBe(false)
  })

  it('原请求没送达（核对返回 404）：15 秒内继续锁，之后解锁可重新下单', async () => {
    const w = await mountFilled()
    mock.place.mockRejectedValueOnce(Object.assign(new Error('无法连接'), { status: 0 }))
    await w.find('form').trigger('submit')
    await flushPromises()
    mock.getOrder.mockRejectedValue(Object.assign(new Error('委托不存在'), { status: 404 }))
    await w.find('.otc__reconcile button').trigger('click')
    await flushPromises()
    expect(w.find('.otc__reconcile').exists()).toBe(true)
    await vi.advanceTimersByTimeAsync(16_000)
    mock.accountStore.checkedAt = mock.riskStore.checkedAt = Date.now()
    await w.find('.otc__reconcile button').trigger('click')
    await flushPromises()
    expect(w.find('.otc__reconcile').exists()).toBe(false)
    await w.find('form').trigger('submit')
    await flushPromises()
    expect(mock.place).toHaveBeenCalledTimes(2)
  })

  it('价格不在最小变动价位上不提交', async () => {
    const w = await mountFilled('100.0123')
    await w.find('form').trigger('submit')
    await flushPromises()
    expect(mock.place).not.toHaveBeenCalled()
    expect(w.text()).toContain('整数倍')
  })

  it('过期行情的买一卖一不能用来填价', async () => {
    const w = await mountFilled('100.00', '100', { mode: 'compact', externalQuote: makeQuote({ stale: true }) })
    expect(w.find('.otc__l1-btn--ask').attributes('disabled')).toBeDefined()
    expect(w.find('.otc__l1-btn--ask').text()).toContain('—')
  })

  it('算法母单超时后锁住重复提交，按母单编号核对', async () => {
    const w = await mountFilled('100.00', '2000')
    await w.find('[data-testid="ems-algo-select"]').setValue('TWAP')
    mock.planAlgoOrder.mockResolvedValue({ approved: true, slices: [], reason: '' })
    await vi.advanceTimersByTimeAsync(400)
    await flushPromises()
    mock.submitAlgoOrder.mockRejectedValueOnce(Object.assign(new Error('请求超时'), { status: 0 }))
    await w.find('form').trigger('submit')
    await flushPromises()
    expect(mock.submitAlgoOrder).toHaveBeenCalledTimes(1)
    await w.find('form').trigger('submit')
    await flushPromises()
    expect(mock.submitAlgoOrder).toHaveBeenCalledTimes(1)
    const id = JSON.parse(localStorage.getItem(Object.keys(localStorage)[0]!)!).clientOrderId as string
    mock.listAlgoOrders.mockResolvedValue([{ parentId: id, account: 'SIM', symbol: '600519.SH', side: 'buy', status: 'running' }])
    await w.find('.otc__reconcile button').trigger('click')
    await flushPromises()
    expect(w.find('.otc__reconcile').exists()).toBe(false)
    expect(mock.getOrder).not.toHaveBeenCalled()
  })
})
