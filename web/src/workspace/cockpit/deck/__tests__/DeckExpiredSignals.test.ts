import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { listSignalHistory, normalizeSignal } from '@/api/signals'
import { useSignalsStore } from '@/stores/signals'
import DeckExpiredSignals from '../DeckExpiredSignals.vue'

vi.mock('@/api/signals', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/api/signals')>()),
  listSignalHistory: vi.fn(),
}))
vi.mock('@/utils/server-clock', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/utils/server-clock')>()),
  serverNow: () => new Date('2026-12-28T16:05:00Z'),
}))

let wrapper: VueWrapper
const load = vi.mocked(listSignalHistory)
const signal = (id: string, extra = {}) => normalizeSignal({
  id, symbol: id, side: 'buy', status: 'expired', finalScore: 82, signalTime: '2026-12-24T02:12:10Z',
  entryLow: 10, entryHigh: 10, stopLoss: 9, takeProfit: 12, ...extra,
})
const codes = () => wrapper.findAll('tbody tr[data-row-index]').map((tr) => tr.get('td').text())
const click = async (name: string) => {
  const button = wrapper.findAll('button').find((btn) => btn.text() === name)
  expect(button).toBeDefined()
  await button!.trigger('click')
  await flushPromises()
}
beforeEach(() => {
  load.mockReset()
  setActivePinia(createPinia())
  wrapper = mount(DeckExpiredSignals, { global: { stubs: { teleport: true } } })
})
afterEach(() => wrapper.unmount())

describe('只读过期回看', () => {
  it('按上海日期加载并合并分页，排除有效票和重复项，不写信号队列或触发选票', async () => {
    const a = signal('000001.SZ')
    const b = signal('000002.SZ', {
      side: 'sell', aiDegraded: true, ruleScore: 63, finalScore: 99, takeProfit: 15, signalTime: '2026-12-29T01:32:10Z',
    })
    load.mockResolvedValueOnce({ items: [a, signal('live', { status: 'approved' })], hasMore: true })
      .mockResolvedValueOnce({ items: [a, b], hasMore: false })
    expect(load).not.toHaveBeenCalled()
    await click('过期回看')
    expect(load).toHaveBeenNthCalledWith(1, {
      start: '2026-11-30', end: '2026-12-29', status: 'expired', offset: 0, limit: 500,
    })
    expect(load).toHaveBeenNthCalledWith(2, expect.objectContaining({ offset: 2 }))
    expect(codes()).toEqual([b.symbol, a.symbol])
    expect(wrapper.text()).toContain('2026-12-29 09:32:10')
    expect(wrapper.text()).toContain('63.00')
    await click('分↓')
    expect(codes()).toEqual([a.symbol, b.symbol])
    await click('R:R↓')
    expect(codes()).toEqual([b.symbol, a.symbol])
    await click('黄金≥80')
    expect(codes()).toEqual([a.symbol])
    await click('买入')
    expect(codes()).toEqual([a.symbol])
    await click('异议/降级')
    expect(codes()).toEqual([b.symbol])
    await click('全部')
    await click('时↓')
    expect(codes()).toEqual([b.symbol, a.symbol])
    await wrapper.get('tbody tr[data-row-index]').trigger('click')
    expect(wrapper.emitted('select-ticket')).toBeUndefined()
    expect(wrapper.emitted('stage-buy')).toBeUndefined()
    expect(useSignalsStore().items).toEqual([])
  })

  it('关闭后迟到响应不能覆盖重开的记录', async () => {
    let finish!: (page: Awaited<ReturnType<typeof listSignalHistory>>) => void
    load.mockImplementationOnce(() => new Promise((resolve) => { finish = resolve }))
      .mockResolvedValueOnce({ items: [signal('new')], hasMore: false })
    await click('过期回看')
    await wrapper.get('button[aria-label="关闭"]').trigger('click')
    await click('过期回看')
    finish({ items: [signal('old')], hasMore: false })
    await flushPromises()
    expect(codes()).toEqual(['new'])
  })

  it('分页没有推进时提示失败，重试后显示正确空态', async () => {
    load.mockResolvedValueOnce({ items: [], hasMore: true }).mockResolvedValueOnce({ items: [], hasMore: false })
    await click('过期回看')
    expect(wrapper.get('[role="alert"]').text()).toContain('未能读取')
    await click('重试')
    expect(wrapper.text()).toContain('近 30 日没有已过期信号')
  })
})
