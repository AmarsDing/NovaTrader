import { beforeEach, describe, expect, it, vi } from 'vitest'
import { getAHPremium, getFinanceBrief, getReportEstimates } from '@/api/market'
import { request } from '@/api/http'

vi.mock('@/api/http', () => ({ request: vi.fn() }))
const requestMock = vi.mocked(request)
beforeEach(() => requestMock.mockReset())

describe('研报预期 / 财务排雷 / AH 溢价（业务深度方案 D3）', () => {
  it('研报预期：snake_case 归一，缺披露的数字为 null', async () => {
    requestMock.mockResolvedValue({
      symbol: '600519.SH',
      found: true,
      days: 90,
      window_start: '2026-09-08',
      as_of: '2026-12-04',
      rows: [
        { publish_date: '2026-12-01', org_sname: '中信证券', est_year: 2026, eps: 70.1, pe: 21.5, aim_price_low: 1800, rating: '买入' },
        { publish_date: '2026-11-20', org_sname: '华泰证券', est_year: 2027 },
      ],
    })
    const r = await getReportEstimates('600519.SH')
    expect(requestMock).toHaveBeenCalledWith('/api/market/report-estimates', { query: { symbol: '600519.SH', days: 90 } })
    expect(r.rows[0]).toMatchObject({ org: '中信证券', estYear: 2026, eps: 70.1, aimLow: 1800, aimHigh: null, rating: '买入' })
    expect(r.rows[1]).toMatchObject({ eps: null, pe: null, rating: '' })
    expect(r.windowStart).toBe('2026-09-08')
  })

  it('财务排雷：净利润与同比缺省为 null，不落 0', async () => {
    requestMock.mockResolvedValue({
      found: true,
      rows: [
        { end_date: '2026-09-30', kind: 'forecast', ann_date: '2026-10-12', forecast_type: '预增', net_profit_yoy: 35.2, summary: '预计增长' },
        { end_date: '2026-06-30', kind: 'indicator', ann_date: '2026-08-20' },
      ],
    })
    const r = await getFinanceBrief('600519.SH')
    expect(requestMock).toHaveBeenCalledWith('/api/market/finance-brief', { query: { symbol: '600519.SH', periods: 4 } })
    expect(r.rows[0]).toMatchObject({ kind: 'forecast', forecastType: '预增', netProfitYoy: 35.2, netProfit: null })
    expect(r.rows[1]).toMatchObject({ netProfit: null, netProfitYoy: null })
  })

  it('AH 溢价：无配对时只有状态与原因，溢价为 null', async () => {
    requestMock.mockResolvedValue({ status: 'no_pair', reason: '该股没有 H 股' })
    const r = await getAHPremium('600519.SH')
    expect(r).toMatchObject({ status: 'no_pair', reason: '该股没有 H 股', premiumPct: null, ratio: null })
  })

  it('AH 溢价：负溢价原样保留', async () => {
    requestMock.mockResolvedValue({ status: 'ok', h_code: '00939', a_price: 7.1, h_price: 6.2, hkdcny: 0.92, ah_ratio: 1.245, premium_pct: -3.2 })
    const r = await getAHPremium('601939.SH')
    expect(r).toMatchObject({ hCode: '00939', premiumPct: -3.2, ratio: 1.245 })
  })
})
