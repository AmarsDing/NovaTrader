import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, expect, it, vi } from 'vitest'
import { listFills, listOrders } from '@/api/trade'
import { useTradeStore } from '../trade'

vi.mock('@/api/trade', () => ({ listOrders: vi.fn(), listFills: vi.fn(), placeOrder: vi.fn(), cancelOrder: vi.fn(), confirmOrder: vi.fn() }))
beforeEach(() => setActivePinia(createPinia()))

it('今日委托与成交按上海日期从最近列表里挑出来', async () => {
  const now = new Date().toISOString()
  const old = '2026-01-05T10:00:00+08:00'
  vi.mocked(listOrders).mockResolvedValue([{ id: 'a', createdAt: now }, { id: 'b', createdAt: old }] as never)
  vi.mocked(listFills).mockResolvedValue([{ id: 'a', time: now }, { id: 'b', time: old }, { id: 'c', time: '' }] as never)
  const trade = useTradeStore()
  await trade.refresh('SIM')
  expect(trade.fills).toHaveLength(3)
  expect(trade.todayFills.map((f) => f.id)).toEqual(['a'])
  expect(trade.todayOrders.map((o) => o.id)).toEqual(['a'])
})
