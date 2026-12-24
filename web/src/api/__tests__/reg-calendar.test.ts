import { describe, expect, it, vi } from 'vitest'
import { normalizeRegRisk } from '@/api/market'
import { createCalendar, listCalendar } from '@/api/intel'
import { request } from '@/api/http'

vi.mock('@/api/http', () => ({ request: vi.fn() }))

describe('监管风险（N-06）', () => {
  it('不足 3 日时偏离值为缺失，近似基准照读', () => {
    const r = normalizeRegRisk({ symbol: '600000.SH', board: 'main', threshold: 20, status: 'unknown', benchmark: 'board_equal_weight', days: [{ trade_date: '2026-12-04', pct: 3, bench_pct: 0.5, dev: 2.5, proxy: true }] })
    expect(r).toMatchObject({ dev3: null, dev10: null, nextUp: null, st: false, benchmark: 'board_equal_weight' })
    expect(r.days[0]).toMatchObject({ dev: 2.5, proxy: true })
  })

  it('空响应按未知处理', () => {
    expect(normalizeRegRisk(null)).toMatchObject({ status: 'unknown', threshold: null, days: [] })
  })
})

describe('事件日历（N-07）', () => {
  it('查询只带给了的条件；情报编号 0 视为人工登记', async () => {
    vi.mocked(request).mockResolvedValueOnce({ events: [{ id: 1, event_date: '2026-12-15', symbol: '', kind: 'policy', title: '发布会', news_id: 0 }] })
    const rows = await listCalendar({ start: '2026-12-07' })
    expect(request).toHaveBeenLastCalledWith('/api/intel/calendar', { query: { start: '2026-12-07', end: undefined, symbol: undefined } })
    expect(rows[0]).toMatchObject({ date: '2026-12-15', symbol: '', newsId: '' })
  })

  it('新建时把日期和代码按后端字段名发出', async () => {
    vi.mocked(request).mockResolvedValueOnce({ id: 2 })
    await createCalendar({ date: '2026-12-15', symbol: '600519.SH', kind: 'unlock', title: '解禁', operator: 'me' })
    expect(request).toHaveBeenLastCalledWith('/api/intel/calendar', {
      method: 'POST',
      json: { event_date: '2026-12-15', symbol: '600519.SH', kind: 'unlock', title: '解禁', news_id: 0, operator: 'me' },
    })
  })
})
