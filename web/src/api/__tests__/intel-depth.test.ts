import { describe, expect, it, vi } from 'vitest'
import { hotWords, lagMinutes, timeline } from '@/api/intel'
import { request } from '@/api/http'

vi.mock('@/api/http', () => ({ request: vi.fn() }))
const requestMock = vi.mocked(request)

describe('情报深度字段（E-07）', () => {
  it('热词带上时序与上一窗口计数；要时序时传分段数', async () => {
    requestMock.mockResolvedValueOnce({ items: [{ type: 'concept', target: '算力', count: 9, prev_count: 3, score: 12, series: [1, 2, 0, 6] }, { type: 'stock', target: '600000.SH' }] })
    const words = await hotWords(4)
    expect(requestMock).toHaveBeenLastCalledWith('/api/intel/hotwords', { query: { limit: 20, buckets: 4 } })
    expect(words[0]).toMatchObject({ prevCount: 3, series: [1, 2, 0, 6] })
    expect(words[1]).toMatchObject({ count: null, prevCount: null, series: [] })
  })

  it('不要时序时不传分段数', async () => {
    requestMock.mockResolvedValueOnce({ items: [] })
    await hotWords()
    expect(requestMock).toHaveBeenLastCalledWith('/api/intel/hotwords', { query: { limit: 20, buckets: undefined } })
  })

  it('时间线读出来源等级与首发；晚于首发 1 分钟以上才算转载', async () => {
    requestMock.mockResolvedValueOnce({
      items: [
        { id: 1, title: 'a', publish_time: '2026-12-07T10:05:00+08:00', source_tier: 'C', first_publish_time: '2026-12-07T09:58:00+08:00', first_source: 'cninfo' },
        { id: 2, title: 'b', publish_time: '2026-12-07T10:00:00+08:00', source_tier: 'A', first_publish_time: '2026-12-07T10:00:00+08:00' },
        { id: 3, title: 'c', publish_time: '2026-12-07T10:00:00+08:00' },
      ],
    })
    const t = await timeline('600000.SH')
    expect(t.items[0]).toMatchObject({ tier: 'C', firstSource: 'cninfo' })
    expect(lagMinutes(t.items[0]!)).toBe(7)
    expect(lagMinutes(t.items[1]!)).toBeNull()
    expect(t.items[2]).toMatchObject({ tier: '', firstTime: '' })
    expect(lagMinutes(t.items[2]!)).toBeNull()
  })
})
