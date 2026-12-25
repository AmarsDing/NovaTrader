import { flushPromises } from '@vue/test-utils'
import { beforeEach, expect, it, vi } from 'vitest'

const api = vi.hoisted(() => ({ getMissFunnel: vi.fn() }))
vi.mock('@/api/strategy', () => api)
vi.mock('@/utils/offline-guard', () => ({
  withOfflineSettlement: async (fn: () => Promise<unknown>) => {
    try {
      return { ok: true, data: await fn() }
    } catch (e) {
      return { ok: false, reason: (e as Error).message }
    }
  },
}))
import { useMissFunnel } from '../use-miss-funnel'

beforeEach(() => vi.clearAllMocks())

it('按天数取漏斗历史；失败给原因，不留一张写着「没有数据」的空图', async () => {
  const day = { tradeDate: '2026-12-24', total: 11, missed: 9, reasons: [] }
  api.getMissFunnel.mockResolvedValueOnce([day])
  const a = useMissFunnel(7)
  await flushPromises()
  expect(api.getMissFunnel).toHaveBeenCalledWith(7)
  expect(a.items.value).toEqual([day])

  api.getMissFunnel.mockRejectedValueOnce(new Error('服务内部错误'))
  const b = useMissFunnel(10)
  await flushPromises()
  expect(b.error.value).toBe('服务内部错误')
})
