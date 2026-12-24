import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, describe, expect, it, vi } from 'vitest'

vi.mock('@/api/http', () => ({
  request: vi.fn(),
}))

import { request } from '@/api/http'
import { getEventStudy, normalizeEventStudyStats, normalizeHorizonCarStats } from '@/api/intel'
import { listSectors } from '@/api/market'
import { listOrders, normalizeDayPnl } from '@/api/trade'

const mockRequest = vi.mocked(request)

describe('Wave 2A 前后端 API 契约对齐（intel / trade / market）', () => {
  beforeEach(() => {
    mockRequest.mockReset()
    setActivePinia(createPinia())
  })

  it('intel: HorizonCarStats 完整支持 min/max/mean/std/tStat/pValue/CI95 并在样本不足时强制置 null', async () => {
    const full = normalizeHorizonCarStats({
      sample_n: 12,
      insufficient_sample: false,
      median: 0.031,
      p25: 0.012,
      p75: 0.054,
      win_rate: 0.75,
      mean: 0.033,
      std: 0.021,
      min: -0.015,
      max: 0.088,
      t_stat: 5.44,
      p_value: 0.0002,
      ci95_low: 0.019,
      ci95_high: 0.047,
      significant: true,
    })
    expect(full).toEqual({
      sampleN: 12,
      insufficientSample: false,
      median: 0.031,
      p25: 0.012,
      p75: 0.054,
      winRate: 0.75,
      mean: 0.033,
      std: 0.021,
      min: -0.015,
      max: 0.088,
      tStat: 5.44,
      pValue: 0.0002,
      ci95Low: 0.019,
      ci95High: 0.047,
      significant: true,
    })

    // 样本不足时，即使上游带 0 也一律置 null，严守「没取到 ≠ 0」
    const insuff = normalizeHorizonCarStats({
      sample_n: 2,
      insufficient_sample: true,
      median: 0,
      mean: 0,
      std: 0,
      min: 0,
      max: 0,
      t_stat: 0,
      significant: true,
    })
    expect(insuff.median).toBeNull()
    expect(insuff.mean).toBeNull()
    expect(insuff.std).toBeNull()
    expect(insuff.min).toBeNull()
    expect(insuff.max).toBeNull()
    expect(insuff.tStat).toBeNull()
    expect(insuff.significant).toBe(false)

    mockRequest.mockResolvedValueOnce({
      id: 42,
      event_study: {
        sample_n: 6,
        insufficient_sample: false,
        t1: { sample_n: 6, insufficient_sample: false, mean: 0.018, std: 0.012, min: -0.005, max: 0.04, t_stat: 3.67, significant: true },
        t5: { sample_n: 6, insufficient_sample: false, mean: 0.042, std: 0.03, min: -0.01, max: 0.09, t_stat: 3.43, significant: true },
        t20: { sample_n: 2, insufficient_sample: true },
      },
    })
    const study = await getEventStudy(42)
    expect(mockRequest).toHaveBeenCalledWith('/api/intel/events/42/impact', { query: { as_of: undefined } })
    expect(study?.t1.tStat).toBe(3.67)
    expect(study?.t5.max).toBe(0.09)
    expect(study?.t20.mean).toBeNull()
    expect(normalizeEventStudyStats(null)).toBeNull()
  })

  it('trade: listOrders 透传 priceType/algo/parentOrderId；DayPnl 分离底仓与日内 T+0 价差', async () => {
    mockRequest.mockResolvedValueOnce({
      orders: [
        {
          client_order_id: 'algo-twap-1-s0',
          account: 'SIM',
          symbol: '600519.SH',
          side: 'buy',
          status: 'filled',
          price: 1500.0,
          volume: 200,
          filled: 200,
          price_type: 'best5_cancel',
          algo: 'LIMIT_SWEEP',
          parent_order_id: 'algo-twap-1',
          reference_price: 1499.5,
          intent_id: 'int-9',
        },
      ],
    })
    const orders = await listOrders('SIM')
    expect(orders[0]).toMatchObject({
      id: 'algo-twap-1-s0',
      priceType: 'best5_cancel',
      algo: 'LIMIT_SWEEP',
      parentOrderId: 'algo-twap-1',
      referencePrice: 1499.5,
      intentId: 'int-9',
    })

    const pnl = normalizeDayPnl({
      trade_date: '2026-12-24',
      day_start_known: true,
      total: 1800,
      realized: 1000,
      base_realized: 600,
      intraday_t0_spread: 400,
      intraday_t0_qty: 200,
      floating: 850,
      fees: 50,
      positions: [
        {
          symbol: '600519.SH',
          quantity: 1000,
          today_qty: 200,
          yesterday_qty: 800,
          sold_today: 200,
          realized: 1000,
          base_realized: 600,
          intraday_t0_spread: 400,
          intraday_t0_qty: 200,
          fees: 50,
        },
      ],
    })
    expect(pnl.baseRealized).toBe(600)
    expect(pnl.intradayT0Spread).toBe(400)
    expect(pnl.intradayT0Qty).toBe(200)
    expect(pnl.positions[0].intradayT0Spread).toBe(400)
  })

  it('market: listSectors 兼容并归一板块轮动加速度字段', async () => {
    mockRequest.mockResolvedValueOnce({
      sectors: [
        {
          sector_code: 'BK0493',
          name: '人工智能',
          rank: 1,
          heat: 92.5,
          up_limit_ratio: 0.16,
          amount_share: 0.11,
          heat_delta: 8.4,
          rank_delta: 4,
          amount_share_delta: 0.02,
          up_limit_ratio_delta: 0.05,
          rotation_accel: 3.2,
        },
      ],
    })
    const rows = await listSectors(8)
    expect(rows[0]).toMatchObject({
      code: 'BK0493',
      upLimitRatio: 0.16,
      amountShare: 0.11,
      heatDelta: 8.4,
      rankDelta: 4,
      amountShareDelta: 0.02,
      upLimitRatioDelta: 0.05,
      rotationAccel: 3.2,
    })
  })
})
