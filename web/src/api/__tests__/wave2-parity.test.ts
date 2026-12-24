import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, describe, expect, it, vi } from 'vitest'

vi.mock('@/api/http', () => ({
  request: vi.fn(),
}))

import { request } from '@/api/http'
import { getReport, normalizeBrinsonAttribution, normalizeMonteCarlo, normalizeWalkForward } from '@/api/backtest'
import * as deepApi from '@/api/deep'
import { getEventStudy, normalizeEventStudyStats, normalizeHorizonCarStats } from '@/api/intel'
import { listSectors } from '@/api/market'
import {
  checkOrder,
  getRiskLimits,
  getRiskRuleMeta,
  previewOrder,
  RISK_DEFAULTS,
  RISK_RULE_CATALOG,
  RISK_RULE_MAP,
} from '@/api/risk'
import { getDriverAttributions, normalizeDriverAttribution } from '@/api/strategy'
import {
  cancelAlgoOrder,
  fetchLiveTca,
  listAlgoOrders,
  listOrders,
  normalizeDayPnl,
  planAlgoOrder,
  submitAlgoOrder,
  type AlgoType,
} from '@/api/trade'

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

  it('strategy: getDriverAttributions 与后端 TreeSHAP 契约完全对齐（含 Veto、方向推断与 latest 兜底）', async () => {
    const ctrl = new AbortController()
    mockRequest.mockResolvedValueOnce({
      symbol: '600519.SH',
      items: [
        {
          id: 202,
          symbol: '600519.SH',
          ts: '2026-12-24T10:15:00+08:00',
          strategy: 'leader_relay',
          regime_stage: 'WARM',
          veto_passed: false,
          veto_reasons: ['R03 严重异动余量不足', 'R18 个股 HHI 超限'],
          base_prob: 0.55,
          final_prob: 0.78,
          role_tag: 'space_leader',
          invalidation_cond: '跌破 VWAP 且五档 OFI 连续 3 分钟为负',
          created_at: '2026-12-24T10:15:01+08:00',
          shap_drivers: [
            { feature: 'ofi_z', label: '五档 OFI', value: 2.4, contribution: 0.14 },
            { feature: 'vpin_pct', label: 'VPIN 毒性', value: 0.91, contribution: -0.05 },
            { feature: 'seal_decay', value: null, contribution: 0 },
          ],
        },
      ],
    })

    const res = await getDriverAttributions(' 600519.sh ', 3, { signal: ctrl.signal, timeoutMs: 4000 })
    expect(mockRequest).toHaveBeenCalledWith('/api/strategy/attributions/600519.SH', {
      query: { limit: 3 },
      signal: ctrl.signal,
      timeoutMs: 4000,
    })
    expect(res.symbol).toBe('600519.SH')
    expect(res.items).toHaveLength(1)
    // raw.latest 缺失时自动回落 items[0]
    expect(res.latest).toEqual(res.items[0])
    expect(res.latest).toMatchObject({
      id: 202,
      strategy: 'leader_relay',
      regimeStage: 'WARM',
      vetoPassed: false,
      vetoReasons: ['R03 严重异动余量不足', 'R18 个股 HHI 超限'],
      baseProb: 0.55,
      finalProb: 0.78,
      roleTag: 'space_leader',
      invalidationCond: '跌破 VWAP 且五档 OFI 连续 3 分钟为负',
    })
    // 缺 direction 时按 contribution 符号推断；缺 label 回落 feature；缺 value 保留 null
    expect(res.latest?.shapDrivers).toEqual([
      { feature: 'ofi_z', label: '五档 OFI', value: 2.4, contribution: 0.14, direction: 'positive' },
      { feature: 'vpin_pct', label: 'VPIN 毒性', value: 0.91, contribution: -0.05, direction: 'negative' },
      { feature: 'seal_decay', label: 'seal_decay', value: null, contribution: 0, direction: 'neutral' },
    ])
    expect(normalizeDriverAttribution(null)).toBeNull()
    expect(normalizeDriverAttribution([])).toBeNull()
  })

  it('trade / deep: 5 大机构 EMS 算法（TWAP/UVWAP/POV/ICEBERG/LIMIT_SWEEP）拆单、下单、列表与撤单全对齐', async () => {
    // trade.ts 与 deep.ts 导出同引用，防止双套实现漂移
    expect(planAlgoOrder).toBe(deepApi.planAlgoOrder)
    expect(submitAlgoOrder).toBe(deepApi.submitAlgoOrder)
    expect(listAlgoOrders).toBe(deepApi.listAlgoOrders)
    expect(cancelAlgoOrder).toBe(deepApi.cancelAlgoOrder)
    expect(fetchLiveTca).toBe(deepApi.fetchLiveTca)

    const algos: Array<{
      algo: AlgoType
      extra: Record<string, unknown>
      priceType: string
    }> = [
      { algo: 'TWAP', extra: { slice_interval_sec: 30 }, priceType: 'limit' },
      { algo: 'UVWAP', extra: { urgency: 0.65, slice_interval_sec: 60 }, priceType: 'limit' },
      { algo: 'POV', extra: { participation_cap: 0.045 }, priceType: 'limit' },
      { algo: 'ICEBERG', extra: { display_qty: 200, max_reprices: 3, reprice_interval_sec: 10 }, priceType: 'limit' },
      { algo: 'LIMIT_SWEEP', extra: { sweep_price_type: 'best5_cancel', aggression_ticks: 2, force_exit: true }, priceType: 'best5_cancel' },
    ]

    for (const spec of algos) {
      const req = {
        account: 'SIM',
        symbol: '600519.SH',
        side: 'buy',
        algo: spec.algo,
        total_volume: 1000,
        limit_price: 1500,
        decision_price: 1499.5,
        quote: { bid1: 1499.8, ask1: 1500.0, limit_up: 1649.0, limit_down: 1349.0, minute_vol: 50000 },
        ...spec.extra,
      }
      mockRequest.mockResolvedValueOnce({
        algo: spec.algo,
        symbol: '600519.SH',
        side: 'buy',
        total_volume: 1000,
        slice_count: 5,
        slices: [
          {
            slice_index: 0,
            scheduled_at: '2026-12-24T09:35:00+08:00',
            symbol: '600519.SH',
            side: 'buy',
            volume: 200,
            price: 1500,
            price_type: spec.priceType,
            algo: spec.algo,
            reason: `${spec.algo} slice 0`,
            cage_clamped: true,
          },
        ],
      })
      const preview = await planAlgoOrder(req)
      expect(mockRequest).toHaveBeenLastCalledWith('/api/trade/algo/plan', {
        method: 'POST',
        json: req,
        signal: undefined,
        timeoutMs: undefined,
      })
      expect(preview.algo).toBe(spec.algo)
      expect(preview.totalVolume).toBe(1000)
      expect(preview.sliceCount).toBe(5)
      expect(preview.slices[0]).toMatchObject({
        sliceIndex: 0,
        volume: 200,
        priceType: spec.priceType,
        algo: spec.algo,
        cageClamped: true,
      })

      mockRequest.mockResolvedValueOnce({
        parent_id: `parent-${spec.algo.toLowerCase()}`,
        account: 'SIM',
        symbol: '600519.SH',
        side: 'buy',
        algo: spec.algo,
        status: 'active',
        total_volume: 1000,
        available_volume: 1000,
        filled_volume: 200,
        dispatched_volume: 400,
        remaining_volume: 800,
        decision_price: 1499.5,
        arrival_price: 1500.0,
        child_order_ids: [`parent-${spec.algo.toLowerCase()}-s0`],
        next_slice_index: 1,
        ...spec.extra,
      })
      const parent = await submitAlgoOrder(req)
      expect(mockRequest).toHaveBeenLastCalledWith('/api/trade/algo/orders', {
        method: 'POST',
        json: req,
        signal: undefined,
        timeoutMs: undefined,
      })
      expect(parent).toMatchObject({
        parentId: `parent-${spec.algo.toLowerCase()}`,
        algo: spec.algo,
        status: 'active',
        totalVolume: 1000,
        filledVolume: 200,
        dispatchedVolume: 400,
        remainingVolume: 800,
        decisionPrice: 1499.5,
        arrivalPrice: 1500.0,
        nextSliceIndex: 1,
      })
    }

    mockRequest.mockResolvedValueOnce({
      orders: algos.map((s) => ({ parent_id: `parent-${s.algo.toLowerCase()}`, algo: s.algo, status: 'active', total_volume: 1000 })),
    })
    const activeOrders = await listAlgoOrders({ account: 'SIM' })
    expect(activeOrders.map((o) => o.algo)).toEqual(['TWAP', 'UVWAP', 'POV', 'ICEBERG', 'LIMIT_SWEEP'])

    mockRequest.mockResolvedValueOnce({ parent_id: 'parent-twap', algo: 'TWAP', status: 'cancelled', reason: '人工撤单' })
    const cancelled = await cancelAlgoOrder(' parent-twap ')
    expect(mockRequest).toHaveBeenLastCalledWith('/api/trade/algo/orders/parent-twap/cancel', {
      method: 'POST',
      json: {},
      signal: undefined,
      timeoutMs: undefined,
    })
    expect(cancelled.status).toBe('cancelled')
  })

  it('trade / deep: fetchLiveTca 完整归一化 Perold 四维执行缺口（Delay + Slippage + Opportunity + Fees = Total IS）', async () => {
    const ctrl = new AbortController()
    mockRequest.mockResolvedValueOnce({
      account: 'SIM',
      as_of: '2026-12-24T15:00:00+08:00',
      total_orders: 3,
      valid_orders: 2,
      skipped_orders: 1,
      total_paper_notional: 500_000,
      fill_rate: 0.85,
      delay_cost: 300,
      arrival_slippage_cost: 450,
      opportunity_cost: 200,
      explicit_fees: 150,
      total_is_cost: 1100,
      delay_bps: 6.0,
      arrival_slippage_bps: 9.0,
      opportunity_bps: 4.0,
      explicit_fee_bps: 3.0,
      total_is_bps: 22.0,
      avg_vwap_slippage_bps: 3.8,
      avg_participation_rate: 0.032,
      orders: [
        {
          client_order_id: 'ord-fill-1',
          parent_order_id: 'parent-uvwap',
          algo: 'UVWAP',
          symbol: '600519.SH',
          side: 'buy',
          status: 'partial',
          target_qty: 1000,
          filled_qty: 850,
          fill_rate: 0.85,
          decision_price: 100.0,
          arrival_price: 100.06,
          avg_exec_price: 100.15,
          interval_vwap: 100.11,
          close_price: 100.2,
          paper_notional: 100_000,
          delay_cost: 60,
          delay_bps: 6.0,
          arrival_slippage_cost: 76.5,
          arrival_slippage_bps: 7.65,
          opportunity_cost: 30,
          opportunity_bps: 3.0,
          explicit_fees: 25.5,
          explicit_fee_bps: 2.55,
          total_is_cost: 192.0,
          total_is_bps: 19.2,
          vwap_slippage_bps: 3.99,
          participation_rate: 0.032,
          evaluated_at: '2026-12-24T15:00:00+08:00',
        },
        {
          client_order_id: 'ord-open-2',
          parent_order_id: 'parent-pov',
          algo: 'POV',
          symbol: '300750.SZ',
          side: 'buy',
          status: 'accepted',
          target_qty: 500,
          filled_qty: 0,
          fill_rate: 0,
          decision_price: 200.0,
          arrival_price: 200.1,
          opportunity_cost: null,
          opportunity_bps: null,
          total_is_cost: null,
          total_is_bps: null,
        },
      ],
    })

    const tca = await fetchLiveTca({ account: 'SIM' }, { signal: ctrl.signal, timeoutMs: 3000 })
    expect(mockRequest).toHaveBeenCalledWith('/api/trade/tca/live', {
      query: { account: 'SIM' },
      signal: ctrl.signal,
      timeoutMs: 3000,
    })

    // 4-way Perold 分解求和恒等式校验
    expect(tca.delayCost! + tca.arrivalSlippageCost! + tca.opportunityCost! + tca.explicitFees!).toBe(tca.totalIsCost)
    expect(tca.delayBps! + tca.arrivalSlippageBps! + tca.opportunityBps! + tca.explicitFeeBps!).toBe(tca.totalIsBps)
    expect(tca.avgVwapSlippageBps).toBe(3.8)
    expect(tca.avgParticipationRate).toBe(0.032)

    expect(tca.orders[0]).toMatchObject({
      parentOrderId: 'parent-uvwap',
      algo: 'UVWAP',
      decisionPrice: 100.0,
      arrivalPrice: 100.06,
      avgExecPrice: 100.15,
      intervalVwap: 100.11,
      closePrice: 100.2,
      totalIsBps: 19.2,
      vwapSlippageBps: 3.99,
    })
    // 未收盘缺 close_price 时，机会成本与总 IS 严格为 null，不得伪造 0
    expect(tca.orders[1].opportunityCost).toBeNull()
    expect(tca.orders[1].opportunityBps).toBeNull()
    expect(tca.orders[1].totalIsCost).toBeNull()
    expect(tca.orders[1].totalIsBps).toBeNull()
  })

  it('risk: R00–R19 规则链、R18 HHI (0.15/0.25) 与 R19 CVaR (0.025) 红线及 SIM/LIVE 限额隔离对齐', async () => {
    const expectedCodes = Array.from({ length: 20 }, (_, i) => `R${String(i).padStart(2, '0')}`)
    expect(RISK_RULE_CATALOG.map((r) => r.code)).toEqual(expectedCodes)
    for (const code of expectedCodes) {
      expect(RISK_RULE_MAP[code]).toBeDefined()
      expect(getRiskRuleMeta(` ${code.toLowerCase()} `)?.code).toBe(code)
    }

    // 与 backend/pkg/risk/params.go 权威默认阈值严格对齐
    expect(RISK_DEFAULTS).toEqual({
      maxStockHhi: 0.15,
      maxSectorHhi: 0.25,
      maxPortfolioCvar: 0.025,
      maxCancelRatio: 0.4,
      minOrderRestSec: 3,
      maxMinuteParticipation: 0.05,
      minSevereAnomalyHeadroom: 0.04,
    })
    expect(getRiskRuleMeta('R18')?.defaults).toEqual({ maxStockHhi: 0.15, maxSectorHhi: 0.25 })
    expect(getRiskRuleMeta('R19')?.defaults).toEqual({ maxPortfolioCvar: 0.025 })
    expect(getRiskRuleMeta('R14')?.defaults).toEqual({
      maxCancelRatio: 0.4,
      minOrderRestSec: 3,
      maxMinuteParticipation: 0.05,
    })
    expect(getRiskRuleMeta('R03')?.defaults).toEqual({ minSevereAnomalyHeadroom: 0.04 })

    mockRequest.mockResolvedValueOnce({
      items: [
        { key: 'risk.max_stock_hhi', name: '个股集中度 HHI', unit: 'HHI', limit: 0.15, used: 0.112, ratio: 0.7467, note: 'R18' },
        { key: 'risk.max_sector_hhi', name: '板块集中度 HHI', unit: 'HHI', limit: 0.25, used: 0.19, ratio: 0.76, note: 'R18' },
        { key: 'risk.max_portfolio_cvar', name: '组合 95% CVaR', unit: '%', limit: 0.025, used: 0.014, ratio: 0.56, note: 'R19' },
        { key: 'risk.max_cancel_ratio', name: '撤单率上限', unit: '%', limit: 0.4, used: 0.12, ratio: 0.3, note: 'R14' },
      ],
    })
    const liveLimits = await getRiskLimits('LIVE')
    expect(mockRequest).toHaveBeenCalledWith('/api/risk/limits', { query: { account_type: 'LIVE' } })
    expect(liveLimits).toHaveLength(4)
    expect(liveLimits[0]).toMatchObject({ key: 'risk.max_stock_hhi', limit: 0.15, used: 0.112, ratio: 0.7467 })
    expect(liveLimits[1]).toMatchObject({ key: 'risk.max_sector_hhi', limit: 0.25, used: 0.19, ratio: 0.76 })
    expect(liveLimits[2]).toMatchObject({ key: 'risk.max_portfolio_cvar', limit: 0.025, used: 0.014, ratio: 0.56 })

    mockRequest.mockResolvedValueOnce({
      approved: false,
      blocked_by: 'R18',
      reason: '个股集中度 HHI 0.18 超过上限 0.15',
      trace_id: 'tr-r18',
      results: [
        { rule: 'R01', name: '授权与急停', ok: true, note: '通过' },
        { rule: 'R18', name: '组合集中度 HHI', ok: false, note: 'HHI 0.18 > 0.15' },
        { rule: 'R19', name: '组合 VaR/CVaR 预算', ok: true, note: 'CVaR 1.8% <= 2.5%' },
      ],
    })
    const chk = await checkOrder({ account: 'SIM', symbol: '600519.SH', side: 'buy', price: 1500, qty: 200 })
    expect(chk).toMatchObject({ pass: false, rule: 'R18', traceId: 'tr-r18' })
    expect(chk.hits.map((h) => h.code)).toEqual(['R01', 'R18', 'R19'])

    mockRequest.mockResolvedValueOnce({
      approved: true,
      adjusted: true,
      volume: 100,
      amount: 150_000,
      fee: 45,
      cash_delta: -150_045,
      results: [{ rule: 'R18', name: '组合集中度 HHI', pass: true, detail: '缩量至 100 股后 HHI=0.14' }],
    })
    const prev = await previewOrder({
      account_type: 'SIM',
      symbol: '600519.SH',
      side: 'buy',
      price: 1500,
      volume: 200,
    })
    expect(prev).toMatchObject({ approved: true, adjusted: true, volume: 100, cashDelta: -150_045 })
  })

  it('backtest: getReport 与 normalizeMonteCarlo 完整对齐 Politis-Romano 分位数、Brinson 归因与 Walk-Forward', async () => {
    mockRequest.mockResolvedValueOnce({
      report: {
        metrics: { total_return: 0.32, annual_return: 0.41, max_drawdown: 0.095, sharpe: 2.1, win_rate: 0.58, profit_factor: 1.9, rounds: 64 },
        equity: [{ day: '2026-12-24T00:00:00Z', equity: 1.32, benchmark: 1.1, drawdown: -0.02 }],
        monte_carlo: {
          runs: 2000,
          block: 10,
          method: 'politis_romano_stationary_block',
          return_p2_5: 0.04,
          return_p5: 0.08,
          return_p50: 0.31,
          return_p95: 0.58,
          return_p97_5: 0.65,
          drawdown_p2_5: 0.04,
          drawdown_p5: 0.05,
          drawdown_p50: 0.11,
          drawdown_p95: 0.19,
          drawdown_p97_5: 0.22,
          drawdown_p99: 0.26,
          drawdown_cvar95: 0.23,
          loss_prob: 0.015,
          dd_threshold: 0.2,
          dd_breach: 0.045,
        },
        brinson_attribution: {
          portfolio_return: 0.32,
          benchmark_return: 0.1,
          excess_return: 0.22,
          allocation: 0.06,
          selection: 0.14,
          interaction: 0.02,
          residual: 0,
          sectors: [
            {
              sector: '算力硬件',
              portfolio_weight: 0.28,
              benchmark_weight: 0.08,
              active_weight: 0.2,
              portfolio_return: 0.45,
              benchmark_return: 0.2,
              allocation: 0.02,
              selection: 0.02,
              interaction: 0.05,
              total_effect: 0.09,
            },
          ],
        },
        walk_forward: {
          purge_days: 5,
          embargo_days: 3,
          oos_sharpe_ratio: 1.65,
          mean_is_sharpe: 2.05,
          sharpe_decay: 0.195,
          stitched_dsr: 0.96,
          flags: ['purge_enabled'],
          windows: [
            {
              train_start: '2025-01-01',
              train_end: '2025-09-30',
              test_start: '2025-10-10',
              test_end: '2025-12-31',
              purge_days: 5,
              embargo_days: 3,
              robustness: 0.82,
              pbo: 0.18,
            },
          ],
        },
      },
    })

    const rep = await getReport('bt-wave2a')
    expect(mockRequest).toHaveBeenCalledWith('/api/backtest/tasks/bt-wave2a/report')

    const mc = rep.monteCarlo!
    expect(mc).toEqual({
      runs: 2000,
      block: 10,
      method: 'politis_romano_stationary_block',
      returnP2_5: 0.04,
      returnP5: 0.08,
      returnP50: 0.31,
      returnP95: 0.58,
      returnP97_5: 0.65,
      drawdownP2_5: 0.04,
      drawdownP5: 0.05,
      drawdownP50: 0.11,
      drawdownP95: 0.19,
      drawdownP97_5: 0.22,
      drawdownP99: 0.26,
      drawdownCVaR95: 0.23,
      lossProb: 0.015,
      ddThreshold: 0.2,
      ddBreach: 0.045,
    })
    // 分位数单调性不变量
    expect(mc.returnP2_5!).toBeLessThanOrEqual(mc.returnP5!)
    expect(mc.returnP5!).toBeLessThanOrEqual(mc.returnP50!)
    expect(mc.returnP50!).toBeLessThanOrEqual(mc.returnP95!)
    expect(mc.returnP95!).toBeLessThanOrEqual(mc.returnP97_5!)
    expect(mc.drawdownP2_5!).toBeLessThanOrEqual(mc.drawdownP5!)
    expect(mc.drawdownP5!).toBeLessThanOrEqual(mc.drawdownP50!)
    expect(mc.drawdownP50!).toBeLessThanOrEqual(mc.drawdownP95!)
    expect(mc.drawdownP95!).toBeLessThanOrEqual(mc.drawdownP97_5!)
    expect(mc.drawdownP97_5!).toBeLessThanOrEqual(mc.drawdownP99!)

    // camelCase 兼容（drawdownCvar95）与空入参保护
    expect(normalizeMonteCarlo({ drawdownCvar95: 0.18 })?.drawdownCVaR95).toBe(0.18)
    expect(normalizeMonteCarlo(null)).toBeNull()

    expect(rep.brinsonAttribution?.sectors[0]).toMatchObject({ sector: '算力硬件', totalEffect: 0.09 })
    expect(normalizeBrinsonAttribution(null)).toBeNull()
    expect(rep.walkForward).toMatchObject({ purgeDays: 5, embargoDays: 3, oosSharpeRatio: 1.65, stitchedDsr: 0.96 })
    expect(rep.walkForward?.windows[0]).toMatchObject({ robustness: 0.82, pbo: 0.18 })
    expect(normalizeWalkForward(null)).toBeNull()
  })
})
