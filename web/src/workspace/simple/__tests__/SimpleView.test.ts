import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { useAccountStore } from '@/stores/account'
import { useRiskStore } from '@/stores/risk'
import { useSignalsStore } from '@/stores/signals'
import SimpleView from '../SimpleView.vue'

const m = vi.hoisted(() => ({ online: { value: true }, getRiskLimits: vi.fn(), getBriefing: vi.fn() }))

vi.mock('@/api/risk', async (orig) => ({ ...(await orig<object>()), getRiskLimits: m.getRiskLimits }))
vi.mock('@/api/brain', async (orig) => ({ ...(await orig<object>()), getBriefing: m.getBriefing }))
vi.mock('@/utils/offline-guard', () => ({
  useBackendReachability: () => ({ isOffline: { get value() { return !m.online.value } }, probe: async () => m.online.value }),
  withOfflineSettlement: async (fn: () => Promise<unknown>) => {
    try {
      return { ok: true, data: await fn() }
    } catch {
      return { ok: false, data: null }
    }
  },
}))

let wrapper: VueWrapper | undefined
const limit = { key: 'risk.max_total_pct', name: '总仓', unit: '元', limit: 100000, used: 20000, ratio: 0.2, note: '' }
const signal = {
  id: '1', symbol: '002230.SZ', name: '科大讯飞', side: 'buy', strategy: 'pullback_dip', status: 'pending', finalScore: 88.6, score: 88.6,
  entry: 58, entryLow: 57.5, entryHigh: 58.5, stop: 55, take: 63, reason: '回踩五日线企稳；板块热度第一', dims: { technical: 82, news: 30 },
  validUntil: '2026-12-24T14:50:00+08:00', time: '', book: 'SIM', evidence: [],
}

function stores(over: { positions?: unknown[]; positionsOk?: boolean; signals?: unknown[]; signalsReady?: boolean } = {}) {
  const account = useAccountStore()
  Object.assign(account, { positions: over.positions ?? [], positionsOk: over.positionsOk ?? true, accountOk: over.positionsOk ?? true, checkedAt: Date.now() })
  Object.assign(useSignalsStore(), { items: over.signals ?? [], ready: over.signalsReady ?? true })
  Object.assign(useRiskStore(), { ready: true, killActive: false })
  for (const s of [account, useSignalsStore(), useRiskStore()]) s.refresh = vi.fn(async () => undefined) as never
}

beforeEach(() => {
  vi.useFakeTimers({ toFake: ['Date'], now: new Date('2026-12-24T10:30:00+08:00') })
  setActivePinia(createPinia())
  m.online.value = true
  m.getRiskLimits.mockResolvedValue([limit])
  m.getBriefing.mockResolvedValue({ headline: '', stale: false })
})
afterEach(() => {
  wrapper?.unmount()
  vi.useRealTimers()
})

async function open() {
  wrapper = mount(SimpleView, { attachTo: document.body })
  await flushPromises()
  return wrapper
}

it('四块内容都在；空仓、无信号给的是解释，不是「暂无数据」', async () => {
  stores()
  const w = await open()
  expect(w.findAll('section').map((s) => s.attributes('aria-label'))).toEqual(['今天该看什么', '我的持仓', '信号与理由', '风险'])
  expect(w.text()).toContain('现在空仓')
  expect(w.text()).toContain('今天还没有信号')
  expect(w.text()).not.toContain('暂无数据')
})

it('没取到时不说空仓、不说额度够用', async () => {
  stores({ positionsOk: false, signalsReady: false })
  m.getRiskLimits.mockResolvedValue([])
  const w = await open()
  expect(w.text()).toContain('持仓没取到')
  expect(w.text()).toContain('风险额度没取到')
  expect(w.text()).not.toContain('现在空仓')
  expect(w.text()).not.toContain('额度够用')
})

it('信号卡给理由、反对意见和三个价；按钮只发意图，绝不自动下单', async () => {
  stores({ signals: [signal] })
  const w = await open()
  const card = w.find('.sig')
  expect(card.text()).toContain('回踩五日线企稳')
  expect(card.text()).toContain('反对：')
  expect(card.text()).toContain('愿亏 1 元，目标赚 1.7 元')
  await card.findAll('button').find((b) => b.text() === '看走势和下单')!.trigger('click')
  expect(w.emitted('intent')![0]).toEqual([{ kind: 'symbol', code: '002230.SZ', source: 'simple-view' }])
})

it('跌破止损的持仓置顶，按钮带去卖出预填且标明不自动执行', async () => {
  stores({
    positions: [{ symbol: '002230.SZ', quantity: 100, available: 100, avgCost: 60, lastPrice: 54 }],
    signals: [signal],
  })
  const w = await open()
  const first = w.find('.focus__item')
  expect(first.text()).toContain('已跌破止损价 55.00')
  await first.find('button').trigger('click')
  expect(w.emitted('intent')![0]).toEqual([{ kind: 'order', side: 'sell', symbol: '002230.SZ', autoExecute: false }])
})
