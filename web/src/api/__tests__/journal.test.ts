import { beforeEach, describe, expect, it, vi } from 'vitest'
import { getDayPlan, getJournal, listTaskRuns, saveDayPlan } from '@/api/journal'
import { request } from '@/api/http'

vi.mock('@/api/http', () => ({ request: vi.fn() }))
const requestMock = vi.mocked(request)
beforeEach(() => requestMock.mockReset())

describe('交易日志 / 日计划 / 调度记录（业务深度方案第二期）', () => {
  it('交易日志：算不出来的指标为 null，不落 0', async () => {
    requestMock.mockResolvedValue({
      start: '2026-10-08',
      end: '2026-12-07',
      trips: [
        { symbol: 'A', status: 'closed', qty: 200, avg_entry: 10.5, avg_exit: 12, fees: 4, pnl: 296, pnl_pct: 0.14, hold_days: 2, mfe: 0.2, mae: -0.03, approx: true, tags: ['strategy:s1'] },
        { symbol: 'B', status: 'open', qty: 100, avg_entry: 5 },
      ],
      groups: [{ dim: 'strategy', key: 's1', trades: 1, wins: 1, win_rate: 1, total_pnl: 296 }],
      execution: { trades: 1, avg_slippage: 0.01, worse_than_signal: 1 },
    })
    const j = await getJournal('SIM')
    expect(requestMock).toHaveBeenCalledWith('/api/trade/journal', { query: { account: 'SIM', start: undefined, end: undefined } })
    expect(j.trips[0]).toMatchObject({ pnl: 296, approx: true, r: null, exitEff: null, tags: ['strategy:s1'] })
    expect(j.trips[1]).toMatchObject({ status: 'open', pnl: null, mfe: null })
    expect(j.groups[0]).toMatchObject({ winRate: 1, expectancy: null, avgR: null })
    expect(j.execution).toMatchObject({ trades: 1, avgSlippage: 0.01, maxSlippage: null, worseThanSignal: 1 })
  })

  it('日计划：读取对账，保存时按后端字段名发送', async () => {
    requestMock.mockResolvedValue({
      date: '2026-12-08',
      found: true,
      outlook: '修复',
      position_cap: 0.5,
      items: [{ symbol: '600000.SH', trigger: '竞价高开', max_pct: 0.1 }],
      check: { planned: 1, traded_planned: 0, items: [{ symbol: '600000.SH', traded: false }], off_plan: ['000001.SZ'] },
    })
    const p = await getDayPlan('SIM', '2026-12-08')
    expect(p.items[0]).toMatchObject({ maxPct: 0.1, note: '' })
    expect(p.check.items[0]).toMatchObject({ traded: false, buyAvg: null })
    expect(p.check.offPlan).toEqual(['000001.SZ'])
    await saveDayPlan({ account: 'SIM', date: '2026-12-08', outlook: 'x', positionCap: 0.5, items: [{ symbol: 'A', trigger: 't', maxPct: 0.1, note: '' }] })
    expect(requestMock).toHaveBeenLastCalledWith('/api/trade/day-plan', {
      method: 'POST',
      json: { account: 'SIM', date: '2026-12-08', outlook: 'x', position_cap: 0.5, items: [{ symbol: 'A', trigger: 't', max_pct: 0.1, note: '' }], operator: undefined },
    })
  })

  it('调度记录：未结束的任务耗时为 null', async () => {
    requestMock.mockResolvedValue({ date: '2026-12-07', runs: [{ task_name: 'datahub.daily', slot: 's', status: 'running', started_at: 'a' }] })
    const r = await listTaskRuns()
    expect(r.runs[0]).toMatchObject({ taskName: 'datahub.daily', attempt: 1, finishedAt: '', durationMs: null })
  })
})

describe('交易人工标签（N-02）', () => {
  it('保存时带账户、交易标识和标签', async () => {
    const { saveTradeTags } = await import('@/api/journal')
    const { request } = await import('@/api/http')
    vi.mocked(request).mockResolvedValueOnce({ allowed: [] })
    await saveTradeTags('SIM', '600000.SH@2026-12-07T01:31:00Z', ['追高'], 'me')
    expect(request).toHaveBeenLastCalledWith('/api/trade/journal/tags', {
      method: 'POST',
      json: { account: 'SIM', key: '600000.SH@2026-12-07T01:31:00Z', labels: ['追高'], operator: 'me' },
    })
  })
})
