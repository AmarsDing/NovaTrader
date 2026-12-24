import { describe, expect, it, vi } from 'vitest'
import { listSourceAvailability } from '@/api/datahub'
import { request } from '@/api/http'

vi.mock('@/api/http', () => ({ request: vi.fn() }))

describe('数据源历史可用率（N-08）', () => {
  it('可用率缺省为 null，未恢复的中断 backAt 为空', async () => {
    vi.mocked(request).mockResolvedValueOnce({
      from: '2026-12-01T00:00:00+08:00',
      items: [
        { domain: 'daily_bar', source: 'tushare', priority: 0, state: 'closed', availability: 0.98, outages: 2, since: '2026-12-01T00:00:00+08:00' },
        { domain: 'news', source: 'cls', priority: 1, state: 'disabled', outages: 0 },
      ],
      interruptions: [{ domain: 'daily_bar', source: 'tushare', state: 'open', at: '2026-12-07T10:00:00+08:00' }],
    })
    const r = await listSourceAvailability(7)
    expect(request).toHaveBeenLastCalledWith('/api/datahub/source-availability', { query: { days: 7 } })
    expect(r.items[0]).toMatchObject({ availability: 0.98, outages: 2 })
    expect(r.items[1]).toMatchObject({ availability: null })
    expect(r.interruptions[0]).toMatchObject({ backAt: '', state: 'open' })
  })
})
