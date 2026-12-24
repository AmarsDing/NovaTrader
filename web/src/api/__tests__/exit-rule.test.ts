import { describe, expect, it, vi } from 'vitest'
import { createExitRule, normalizeExitRule } from '@/api/trade'
import { request } from '@/api/http'

vi.mock('@/api/http', () => ({ request: vi.fn() }))

describe('卖出条件（E-08）', () => {
  it('读出参数和状态；没有最高价时为缺失', () => {
    const r = normalizeExitRule({ id: 3, symbol: '600000.SH', kind: 'trailing_stop', trail_pct: 0.05, status: 'active', valid_until: '2026-12-30T15:00:00+08:00' })
    expect(r).toMatchObject({ id: '3', kind: 'trailing_stop', trailPct: 0.05, highWater: null, sealedSeen: false, status: 'active' })
    expect(normalizeExitRule({ kind: 'time_exit', trail_pct: 0, at_time: '14:50' })).toMatchObject({ trailPct: null, atTime: '14:50' })
  })

  it('新建只发模拟盘，按条件类型带参数', async () => {
    vi.mocked(request).mockResolvedValueOnce({ id: 1, kind: 'time_exit' })
    await createExitRule({ symbol: '600000.SH', kind: 'time_exit', atTime: '14:50', operator: 'me' })
    expect(request).toHaveBeenLastCalledWith('/api/trade/exit-rules', {
      method: 'POST',
      json: { account: 'SIM', symbol: '600000.SH', kind: 'time_exit', trail_pct: 0, at_time: '14:50', price: 0, sell_ratio: 0, open_min_pct: 0, operator: 'me' },
    })
  })

  it('分批止盈读出价格和比例；开盘不及预期读出阈值', () => {
    expect(normalizeExitRule({ kind: 'take_profit', price: 11, sell_ratio: 0.5 })).toMatchObject({ price: 11, sellRatio: 0.5, openMinPct: null })
    expect(normalizeExitRule({ kind: 'stop_loss', price: 0 })).toMatchObject({ price: null, sellRatio: 1 })
    expect(normalizeExitRule({ kind: 'open_weak', open_min_pct: -1 })).toMatchObject({ openMinPct: -1 })
  })
})
