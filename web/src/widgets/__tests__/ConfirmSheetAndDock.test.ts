import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { QuoteView } from '@/api/market'
import { confirmState } from '@/stores/confirm'
import { pushOverlayEntry } from '@/ui/useOverlay'
import ConfirmSheet from '@/widgets/ConfirmSheet.vue'
import KillSwitchBar from '@/widgets/KillSwitchBar.vue'
import DeckExecutionDock from '@/workspace/cockpit/deck/DeckExecutionDock.vue'
import type { WsPushMessage } from '@/ws/hub'

const mocks = vi.hoisted(() => ({
  subscribeSpy: vi.fn(),
  pushListeners: new Set<(msg: WsPushMessage) => void>(),
  live: true,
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

vi.mock('@/api/market', () => ({ getQuote: vi.fn() }))
vi.mock('@/api/risk', () => ({ previewOrder: vi.fn() }))
vi.mock('@/api/trade', () => ({ placeOrder: vi.fn(), getOrder: vi.fn() }))
vi.mock('@/api/deep', () => ({ planAlgoOrder: vi.fn(), submitAlgoOrder: vi.fn() }))

function makeQuote(overrides: Partial<QuoteView> = {}): QuoteView {
  return {
    symbol: '600519.SH',
    name: '贵州茅台',
    market: 'SH',
    tradeStatus: 'NORMAL',
    last: 100.0,
    chg: 1.0,
    pctChg: 1.0,
    open: 99.5,
    high: 101.0,
    low: 99.0,
    prevClose: 100.0,
    volume: 10000,
    amount: 5e8,
    turnoverRate: 1.2,
    amplitude: 2.0,
    bid: [{ price: 99.98, volume: 120 }],
    ask: [{ price: 100.02, volume: 80 }],
    peTtm: 25,
    pb: 8,
    circMv: 1e10,
    totalMv: 1e10,
    limitUp: 110.0,
    limitDown: 90.0,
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
  vi.resetAllMocks()
  mocks.pushListeners.clear()
  mocks.live = true
  confirmState.open = false
  confirmState.seconds = 30
  confirmState.order = null
  confirmState.error = ''
  confirmState.busy = false
})

afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
  confirmState.open = false
})

describe('ConfirmSheet Esc isolation & LIVE chrome', () => {
  it('consumes Escape cleanly via useOverlay() when closable=false without leaking to underlying overlays', async () => {
    const underlyingEsc = vi.fn()
    const baseOverlay = pushOverlayEntry({ onEsc: underlyingEsc })

    confirmState.order = {
      symbol: '600519.SH',
      side: 'buy',
      price: 100,
      volume: 100,
      clientOrderId: 'live-ord-1234567890',
      algo: 'TWAP',
      sliceCount: 5,
    }
    confirmState.open = true

    wrapper = mount(ConfirmSheet, { attachTo: document.body })
    await flushPromises()

    const escEvent = new KeyboardEvent('keydown', { key: 'Escape', cancelable: true })
    window.dispatchEvent(escEvent)
    await flushPromises()

    // ConfirmSheet stays open, consumes Esc, and underlying overlay NEVER receives Esc!
    expect(escEvent.defaultPrevented).toBe(true)
    expect(confirmState.open).toBe(true)
    expect(underlyingEsc).not.toHaveBeenCalled()

    baseOverlay.remove()
  })
})

describe('DeckExecutionDock live WS compactDepth & Seal Intelligence / Price-Cage lines', () => {
  it('streams narrowed WS compactDepth into NtDepthBoard and surfaces contextual Seal Intelligence Banner & price-cage lines', async () => {
    wrapper = mount(DeckExecutionDock, {
      props: {
        selected: null,
        selectedPosition: null,
        book: 'LIVE',
        manualCodeInput: '600519.SH',
        manualSymbol: '600519.SH',
        manualSide: 'buy',
        manualQuote: makeQuote(),
        manualQuoteBusy: false,
        activeOrders: [],
        riskGates: [],
        nowTick: new Date('2026-12-24T10:15:00+08:00').getTime(),
        planBusy: false,
      },
    })
    await flushPromises()

    // Ambient .is-live chrome applied
    expect(wrapper.find('.cabin-shell').classes()).toContain('is-live')
    // Narrowed WS subscription registered for 600519.SH
    expect(mocks.subscribeSpy).toHaveBeenCalledWith('market', { symbol: '600519.SH' })
    // Normal trading -> Seal Intelligence Banner 0px (not rendered)
    expect(wrapper.find('[data-testid="depth-seal-banner"]').exists()).toBe(false)

    // Push WS compactDepth with ask above buy cage (100.00 * 1.02 = 102.00) -> cage divider line appears
    for (const fn of mocks.pushListeners) {
      fn({
        topic: 'market',
        data: {
          symbol: '600519.SH',
          depth: {
            asks: [
              [100.0, 20],
              [103.5, 45],
            ],
            bids: [
              [99.9, 30],
              [96.5, 50],
            ],
          },
        },
      })
    }
    await flushPromises()
    expect(wrapper.find('[data-testid="depth-cage-up"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="depth-cage-down"]').exists()).toBe(true)

    // Push WS compactDepth at exact limit-up seal (bid1=110.00, asks empty) -> Seal Intelligence Banner renders with circMv & dayTurnover!
    for (const fn of mocks.pushListeners) {
      fn({
        topic: 'market',
        data: {
          symbol: '600519.SH',
          depth: {
            asks: [],
            bids: [[110.0, 5000]],
          },
        },
      })
    }
    await flushPromises()
    const sealBanner = wrapper.find('[data-testid="depth-seal-banner"]')
    expect(sealBanner.exists()).toBe(true)
    expect(sealBanner.text()).toContain('涨停封单')
    expect(sealBanner.text()).toContain('封流')
    expect(sealBanner.text()).toContain('封成')
  })
})

describe('KillSwitchBar', () => {
  it('renders ambient book chrome and offline advisory inside modal when WS disconnected', async () => {
    mocks.live = false
    wrapper = mount(KillSwitchBar, { attachTo: document.body })
    await wrapper.find('button').trigger('click')
    await flushPromises()
    expect(document.body.textContent).toContain('实时推送离线')
  })
})
