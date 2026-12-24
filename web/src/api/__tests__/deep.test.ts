import { beforeEach, describe, expect, it, vi } from 'vitest'

vi.mock('@/api/http', () => ({
  request: vi.fn(),
}))

import { request } from '@/api/http'
import {
  cancelAlgoOrder,
  computeMetrics28,
  diagnoseIntradayDrop,
  evaluateStrategyLifecycle,
  fetchAuctionBoard,
  fetchEtfRotation,
  fetchIntradayT0,
  fetchLiveTca,
  fetchMetrics28,
  fetchMicrostructure,
  fetchPlaybooks,
  fetchPortfolioMatrix,
  fetchSectorRoles,
  fetchStrategyLifecycle,
  fetchTcaCalibration,
  listAlgoOrders,
  planAlgoOrder,
  rebalanceMatrixWeights,
  runTcaCalibration,
  submitAlgoOrder,
} from '../deep'

const mockRequest = vi.mocked(request)

describe('api/deep (V2 深度量化引擎 API 客户端)', () => {
  beforeEach(() => {
    mockRequest.mockReset()
  })

  it('fetchAuctionBoard 路由、参数与严格没取到!=0归一化', async () => {
    mockRequest.mockResolvedValueOnce({
      trade_date: '2026-12-24',
      as_of: '2026-12-24T09:25:00+08:00',
      found: true,
      stale: false,
      degraded: false,
      window: { code: 'call_auction', name: '集合竞价博弈窗', time_range: '09:15-09:25', window_index: 1 },
      total_count: 1,
      super_expected_count: 1,
      underperforming_trap_count: 0,
      fake_spoof_trap_count: 0,
      items: [
        {
          symbol: '300750.SZ',
          name: '宁德时代',
          classification: 'SuperExpectedWeakToStrong',
          today_gap: 4.5,
          expected_gap: 1.8,
          gap_surprise: 2.7,
          withdraw_trap_ratio: null,
          ramp_slope: 0.42,
          explosion_ratio: null,
          prev_consecutive: 2,
          limit_up: false,
          trap_flags: [],
          reasons: ['弱转强超预期'],
          degraded: true,
        },
      ],
    })

    const res = await fetchAuctionBoard({ date: '2026-12-24', top: 30 })
    expect(mockRequest).toHaveBeenCalledWith('/api/market/auction/board', {
      query: { date: '2026-12-24', top: 30, as_of: undefined },
      signal: undefined,
      timeoutMs: undefined,
    })
    expect(res.found).toBe(true)
    expect(res.underperformingTrapCount).toBe(0) // 真 0 保留为 0
    expect(res.items[0].gapSurprise).toBe(2.7)
    expect(res.items[0].withdrawTrapRatio).toBeNull() // 没取到 != 0
    expect(res.items[0].explosionRatio).toBeNull()
    expect(res.items[0].auctionAmount).toBeNull()
  })

  it('fetchMicrostructure 对 symbol 编码并保留缺失指标为 null', async () => {
    mockRequest.mockResolvedValueOnce({
      symbol: '600519.SH',
      name: '贵州茅台',
      found: true,
      bar_freq: '1m',
      bar_count: 120,
      snapshot_count: 0,
      degraded: true,
      degrade_reasons: ['l2_unavailable'],
      ofi_wobi: { ofi: 0.35, wobi: null, top5_obi: null, levels_used: 0, degraded: true, source: '1m_bar_approx', available: true },
      vpin: { vpin: 0.62, percentile_rank: 91.5, bucket_count: 18, series: [0.4, 0.62], available: true },
      fake_breakout: { detected: true, confidence: 0.82, new_high: true, degraded: false, cancel_to_trade_ratio: null },
      ewma_cusum: { pos_cusum: 4.5, neg_cusum: 0, z_score: 2.3, drift_detected: true, direction: 'up', available: true },
      bocpd: { change_point_prob: 0.74, instant_cp_prob: 0.31, map_run_length: 2, available: true },
    })

    const res = await fetchMicrostructure('600519.SH', { window: '5m' })
    expect(mockRequest).toHaveBeenCalledWith('/api/market/microstructure/600519.SH', {
      query: { as_of: undefined, window: '5m' },
      signal: undefined,
      timeoutMs: undefined,
    })
    expect(res.ofiWobi.ofi).toBe(0.35)
    expect(res.ofiWobi.wobi).toBeNull()
    expect(res.vpin.percentileRank).toBe(91.5)
    expect(res.fakeBreakout.detected).toBe(true)
    expect(res.fakeBreakout.cancelToTradeRatio).toBeNull()
    expect(res.bocpd.changePointProb).toBe(0.74)
  })

  it('fetchSectorRoles 解析四角色分类与传递熵', async () => {
    mockRequest.mockResolvedValueOnce({
      trade_date: '2026-12-24',
      found: true,
      count: 1,
      sectors: [
        {
          sector_code: 'BK0493',
          sector_name: '人工智能',
          space_leader_symbol: '002230.SZ',
          avg_contagion_te: 0.41,
          member_count: 12,
          space_leaders: [{ symbol: '002230.SZ', name: '科大讯飞', role: 'SpaceLeader', role_cn: '空间龙', score: 92, pct_chg: 10.0, contagion_te: null }],
          turnover_leaders: [],
          capacity_cores: [],
          followers: [],
          members: [],
        },
      ],
    })

    const res = await fetchSectorRoles({ top: 15, sector: 'BK0493' })
    expect(mockRequest).toHaveBeenCalledWith('/api/market/sector-roles', {
      query: { date: undefined, sector: 'BK0493', top: 15, as_of: undefined },
      signal: undefined,
      timeoutMs: undefined,
    })
    expect(res.sectors[0].spaceLeaderSymbol).toBe('002230.SZ')
    expect(res.sectors[0].spaceLeaders[0].contagionTe).toBeNull()
  })

  it('diagnoseIntradayDrop POST 提交可空观测并解析三路定性', async () => {
    mockRequest.mockResolvedValueOnce({
      symbol: '300750.SZ',
      held: true,
      quantity: 2000,
      available_shares: 1000,
      avg_cost: 198.5,
      class: 'IdiosyncraticDump',
      action: 'immediate_stop_loss',
      sell_ratio: 1.0,
      recommended_shares: 1000,
      order_style: 'best5_cancel',
      confidence: 0.91,
      reason: 'OFI翻负 + VPIN>92% + BOCPD变点确认',
      missing_inputs: ['contagion_entropy'],
      triggered_exit_tier: 'P4',
    })

    const payload = { symbol: '300750.SZ', drop_30s_pct: -0.042, ofi_z: -2.6, vpin_pct: 94.0, bocpd_prob: 0.85 }
    const res = await diagnoseIntradayDrop(payload)
    expect(mockRequest).toHaveBeenCalledWith('/api/strategy/diagnose-drop', {
      method: 'POST',
      json: payload,
      signal: undefined,
      timeoutMs: undefined,
    })
    expect(res.dropClass).toBe('IdiosyncraticDump')
    expect(res.action).toBe('immediate_stop_loss')
    expect(res.recommendedShares).toBe(1000)
    expect(res.missingInputs).toEqual(['contagion_entropy'])
  })

  it('fetchPortfolioMatrix 与 rebalanceMatrixWeights 严格遵守缺数不为0', async () => {
    mockRequest.mockResolvedValueOnce({
      account: 'SIM',
      data_status: 'partial_unverified',
      budget: {
        data_complete: false,
        regime_stage: 'warm',
        crisis_tier: 0,
        effective_risk_cap: 1.0,
        total_equity: null,
        layers: [{ id: 'core', name: '核心基石', policy_weight: 0.5, effective_weight: 0.5, effective_cny: null }],
      },
      etf_rotation_mode: 'offense_risk_parity',
      t0_force_flat_active: false,
      playbook_posture: { triggered_count: 0, armed_count: 1, highest_severity: 'warning', halt_new_opens: false, active_crisis_tier: 0, effective_pos_cap: 1.0 },
    })

    const mat = await fetchPortfolioMatrix({ account: 'SIM', regime: 'warm' })
    expect(mockRequest).toHaveBeenCalledWith('/api/trade/matrix', {
      query: { account: 'SIM', regime: 'warm', crisis_tier: undefined },
      signal: undefined,
      timeoutMs: undefined,
    })
    expect(mat.budget.totalEquity).toBeNull()
    expect(mat.budget.layers[0].effectiveCny).toBeNull()
    expect(mat.playbookPosture.triggeredCount).toBe(0)

    mockRequest.mockResolvedValueOnce({
      formula: 'risk_parity_calmar',
      max_single_weight: 0.35,
      eligible_count: 2,
      total_allocated_weight: 0.7,
      unallocated_cash_weight: 0.3,
      weights: [{ strategy_id: 's1', eligible: true, final_weight: 0.35, capped: true, calmar_60d: 1.8 }],
      layer_totals: { core: 0.35, satellite: 0.35 },
    })

    const reb = await rebalanceMatrixWeights({ strategies: [{ strategy_id: 's1', active: true, annualized_vol: 0.18, calmar_60d: 1.8 }] })
    expect(mockRequest).toHaveBeenLastCalledWith('/api/trade/matrix/rebalance-weights', {
      method: 'POST',
      json: { strategies: [{ strategy_id: 's1', active: true, annualized_vol: 0.18, calmar_60d: 1.8 }] },
      signal: undefined,
      timeoutMs: undefined,
    })
    expect(reb.maxSingleWeight).toBe(0.35)
    expect(reb.weights[0].capped).toBe(true)
  })

  it('fetchEtfRotation / fetchIntradayT0 / fetchPlaybooks 正确映射全部交易层端点', async () => {
    mockRequest.mockResolvedValueOnce({
      data_status: 'verified',
      evaluated: true,
      config: { slope_window: 20, ma_window: 20, top_n: 4, money_etf_symbol: '511880.SH' },
      universe: [{ symbol: '510300.SH', name: '沪深300ETF', asset_class: 'equity_cn', is_equity: true, stamp_duty_free: true }],
      result: {
        mode: 'offense_risk_parity',
        defense_mode: false,
        selected_symbols: ['510300.SH'],
        target_weights: { '510300.SH': 0.5 },
        rows: [{ symbol: '510300.SH', data_ready: true, above_ma20: true, trend_score: 0.42, premium_pct: null, selected: true, target_weight: 0.5 }],
      },
    })
    const etf = await fetchEtfRotation()
    expect(etf.evaluated).toBe(true)
    expect(etf.result?.rows[0].aboveMa20).toBe(true)
    expect(etf.result?.rows[0].premiumPct).toBeNull()

    mockRequest.mockResolvedValueOnce({
      account: 'SIM',
      force_flat_cutoff: '14:40',
      force_flat_active: true,
      overnight_beta_added: 0,
      eligible_count: 1,
      open_legs_count: 1,
      positions: [
        {
          symbol: '600519.SH',
          total_shares: 2000,
          available_shares: 1500,
          t1_locked_shares: 500,
          eligible: true,
          open_leg: { direction: 'reverse_t', shares: 300, entry_price: 1520.5, target_exit_price: 1508.0 },
        },
      ],
    })
    const t0 = await fetchIntradayT0({ account: 'SIM' })
    expect(t0.forceFlatActive).toBe(true)
    expect(t0.overnightBetaAdded).toBe(0)
    expect(t0.positions[0].openLeg?.direction).toBe('reverse_t')

    mockRequest.mockResolvedValueOnce({
      account: 'LIVE',
      halt_new_opens: true,
      active_crisis_tier: 2,
      effective_pos_cap: 0.4,
      triggered_count: 1,
      playbooks: [{ id: 'Playbook5_MicrocapLiquidityCrash', code: 'PB5', status: 'triggered', severity: 'critical', trigger_count: 1 }],
      audit_logs: [{ id: 10, playbook_id: 'Playbook5_MicrocapLiquidityCrash', new_status: 'triggered' }],
    })
    const pb = await fetchPlaybooks({ account: 'LIVE' })
    expect(pb.haltNewOpens).toBe(true)
    expect(pb.activeCrisisTier).toBe(2)
    expect(pb.playbooks[0].code).toBe('PB5')
  })

  it('fetchStrategyLifecycle / fetchTcaCalibration / fetchMetrics28 及其 POST 变体严守缺失不为0', async () => {
    mockRequest.mockResolvedValueOnce({
      stages: [{ stage: 'S3_SimRace', order: 3, title: '模拟盘赛马', automation_tier: 'L1', max_weight_cap: 0 }],
      strategies: [
        {
          strategy: 'firstboard',
          current_stage: 'S3_SimRace',
          next_stage: 'S3_SimRace',
          transition: 'hold',
          changed: false,
          checks: [{ key: 'sim_days', label: '模拟天数', status: 'missing', observed: null, passed: false }],
          retrain_trigger: { triggered: true, severity: 'moderate', psi: 0.28, rolling_60d_ic: null },
        },
      ],
    })
    const lc = await fetchStrategyLifecycle({ strategy: 'firstboard' })
    expect(lc.strategies[0].checks[0].observed).toBeNull()
    expect(lc.strategies[0].retrainTrigger?.psi).toBe(0.28)
    expect(lc.strategies[0].retrainTrigger?.rolling60dIc).toBeNull()

    mockRequest.mockResolvedValueOnce({ strategy: 'firstboard', current_stage: 'S1_OfflineGate', next_stage: 'S2_ShadowArchive', transition: 'promote', changed: true })
    const evalRes = await evaluateStrategyLifecycle({ strategy: 'firstboard', current_stage: 'S1_OfflineGate' })
    expect(evalRes.changed).toBe(true)

    mockRequest.mockResolvedValueOnce({
      source: 'all',
      degraded: false,
      delay_bps: 4.2,
      slippage_bps: 8.5,
      opportunity_bps: null,
      fees_bps: 3.1,
      total_is_bps: 15.8,
      fill_rate: 0.94,
      excursion: { sample_count: 12, avg_mfe: 0.045, avg_mae: null, diagnostic_tags: ['exit_too_early'] },
      buckets: [{ bucket: 'medium', label: '2-10亿', fill_count: 12, slippage_bps: 8.5, recommendation: { calibrated: true, recommended_slippage_ticks: 2 } }],
      match_rule_by_bucket: { medium: { calibrated: true, recommended_slippage_ticks: 2, recommended_volume_cap: 0.05 } },
    })
    const tca = await fetchTcaCalibration({ strategy: 'firstboard', source: 'all' })
    expect(tca.opportunityBps).toBeNull()
    expect(tca.excursion.avgMae).toBeNull()
    expect(tca.matchRuleByBucket.medium.recommendedSlippageTicks).toBe(2)

    mockRequest.mockResolvedValueOnce({ source: 'sim', total_is_bps: 12.1 })
    const tcaPost = await runTcaCalibration({ source: 'sim', fills: [] })
    expect(tcaPost.totalIsBps).toBe(12.1)

    mockRequest.mockResolvedValueOnce({
      strategy: 'firstboard',
      total_count: 28,
      available_count: 10,
      missing_count: 18,
      pillars: [{ pillar: 'alpha', total: 6, available: 2, missing: 4, ok: 2, warn: 0, fail: 0 }],
      metrics: [
        { index: 1, key: 'dsr', pillar: 'robustness', label: 'Deflated Sharpe', value: 0.97, unit: 'prob', status: 'ok' },
        { index: 2, key: 'rank_ic_half_life', pillar: 'alpha', label: 'RankIC 半衰期', value: null, unit: 'days', status: 'missing' },
      ],
    })
    const m28 = await fetchMetrics28({ strategy: 'firstboard' })
    expect(m28.totalCount).toBe(28)
    expect(m28.metrics[0].value).toBe(0.97)
    expect(m28.metrics[1].value).toBeNull()
    expect(m28.metrics[1].status).toBe('missing')

    mockRequest.mockResolvedValueOnce({ total_count: 28, available_count: 0, missing_count: 28 })
    const m28Post = await computeMetrics28({ strategy: 'firstboard' })
    expect(m28Post.missingCount).toBe(28)
  })

  it('当后端返回空对象时，所有数值读数均为 null（零 0 伪造）', async () => {
    mockRequest.mockResolvedValue({})
    const [board, micro, roles, drop, matrix, etf, t0, pb, lc, tca, m28] = await Promise.all([
      fetchAuctionBoard(),
      fetchMicrostructure('000001.SZ'),
      fetchSectorRoles(),
      diagnoseIntradayDrop({ symbol: '000001.SZ' }),
      fetchPortfolioMatrix(),
      fetchEtfRotation(),
      fetchIntradayT0(),
      fetchPlaybooks(),
      fetchStrategyLifecycle(),
      fetchTcaCalibration(),
      fetchMetrics28(),
    ])

    expect(board.totalCount).toBeNull()
    expect(micro.ofiWobi.ofi).toBeNull()
    expect(micro.vpin.vpin).toBeNull()
    expect(micro.bocpd.changePointProb).toBeNull()
    expect(roles.count).toBeNull()
    expect(drop.sellRatio).toBeNull()
    expect(drop.confidence).toBeNull()
    expect(matrix.budget.totalEquity).toBeNull()
    expect(matrix.budget.effectiveRiskCap).toBeNull()
    expect(etf.config.slopeWindow).toBeNull()
    expect(t0.eligibleCount).toBeNull()
    expect(pb.activeCrisisTier).toBeNull()
    expect(pb.effectivePosCap).toBeNull()
    expect(lc.strategies).toEqual([])
    expect(tca.totalIsBps).toBeNull()
    expect(tca.fillRate).toBeNull()
    expect(m28.totalCount).toBeNull()
  })

  it('Wave 2A 扩展字段：竞价弱转强/卖单撤单、资金背离/封单衰减、板块轮动加速度、PB3 持仓异动空间', async () => {
    mockRequest.mockResolvedValueOnce({
      found: true,
      items: [
        {
          symbol: '300750.SZ',
          classification: 'SuperExpectedWeakToStrong',
          today_gap: 5.2,
          withdraw_trap_ratio: 0.12,
          bid_depth_withdraw_ratio: 0.08,
          ask_withdraw_ratio: 0.65,
          indicative_gap_drop: 0.4,
          weak_to_strong_score: 86.5,
          limit_ratio: 0.2,
        },
      ],
    })
    const board = await fetchAuctionBoard()
    expect(board.items[0].weakToStrongScore).toBe(86.5)
    expect(board.items[0].askWithdrawRatio).toBe(0.65)
    expect(board.items[0].bidDepthWithdrawRatio).toBe(0.08)
    expect(board.items[0].gapDropPct).toBe(0.4)
    expect(board.items[0].limitRatio).toBe(0.2)

    mockRequest.mockResolvedValueOnce({
      symbol: '002230.SZ',
      found: true,
      capital_divergence: {
        available: true,
        price_return_pct: 4.1,
        vwap: 51.2,
        vwap_spread_pct: 1.4,
        cum_ofi_norm: -0.32,
        divergence_score: 0.68,
        bearish_divergence: true,
        bullish_divergence: false,
        block_impulse_flow: -0.45,
        retail_baseline_flow: 0.18,
        block_retail_spread: -0.63,
        at_limit_up: true,
        seal_decay_rate: 12.4,
        imminent_break_warn: true,
        reasons: ['封单加速衰减'],
      },
    })
    const micro = await fetchMicrostructure('002230.SZ')
    expect(micro.capitalDivergence?.available).toBe(true)
    expect(micro.capitalDivergence?.bearishDivergence).toBe(true)
    expect(micro.capitalDivergence?.sealDecayRate).toBe(12.4)
    expect(micro.capitalDivergence?.imminentBreakWarn).toBe(true)
    expect(micro.sealDecayRate).toBe(12.4)

    mockRequest.mockResolvedValueOnce({
      found: true,
      count: 1,
      jaccard_churn_rate: 0.35,
      avg_jaccard_churn_5d: 0.28,
      rotation_regime: 'moderate_rotation',
      sectors: [
        {
          sector_code: 'BK0493',
          sector_name: '人工智能',
          up_limit_ratio: 0.14,
          amount_share: 0.095,
          heat_delta: 6.2,
          rank_delta: 3,
          amount_share_delta: 0.015,
          up_limit_ratio_delta: 0.04,
          rotation_accel: 2.1,
        },
      ],
    })
    const roles = await fetchSectorRoles()
    expect(roles.jaccardChurnRate).toBe(0.35)
    expect(roles.avgJaccardChurn5d).toBe(0.28)
    expect(roles.rotationRegime).toBe('moderate_rotation')
    expect(roles.sectors[0]).toMatchObject({
      upLimitRatio: 0.14,
      amountShare: 0.095,
      heatDelta: 6.2,
      rankDelta: 3,
      rotationAccel: 2.1,
      jaccardChurnRate: 0.35,
    })

    mockRequest.mockResolvedValueOnce({
      account: 'SIM',
      severe_anomaly_headroom: [
        {
          symbol: '300750.SZ',
          cum_return_10d_pct: 97.5,
          cum_return_30d_pct: null,
          reg_next_up_headroom_pct: 2.5,
          trim_shares: 500,
          status: 'triggered',
        },
      ],
      playbooks: [
        {
          id: 'Playbook3_SevereAnomalyTrim',
          code: 'PB3',
          status: 'triggered',
          severity: 'high',
          severe_anomaly_headroom: [
            {
              symbol: '300750.SZ',
              cum_return_10d_pct: 97.5,
              reg_next_up_headroom_pct: 2.5,
              trim_shares: 500,
              status: 'triggered',
            },
          ],
        },
      ],
    })
    const pb = await fetchPlaybooks({ account: 'SIM' })
    expect(pb.severeAnomalyHoldings?.[0]).toEqual({
      symbol: '300750.SZ',
      cumReturn10dPct: 97.5,
      cumReturn30dPct: null,
      regNextUpHeadroomPct: 2.5,
      trimShares: 500,
      status: 'triggered',
    })
    expect(pb.playbooks[0].severeAnomalyHoldings?.[0].trimShares).toBe(500)
  })

  it('Wave 2A 实时 TCA 与机构算法母单端点（fetchLiveTca / planAlgoOrder / submitAlgoOrder / listAlgoOrders / cancelAlgoOrder）', async () => {
    mockRequest.mockResolvedValueOnce({
      account: 'SIM',
      as_of: '2026-12-24T14:55:00Z',
      total_orders: 2,
      valid_orders: 1,
      skipped_orders: 1,
      total_paper_notional: 100000,
      fill_rate: 1.0,
      delay_cost: 100,
      arrival_slippage_cost: 50,
      opportunity_cost: null,
      explicit_fees: 25,
      total_is_cost: null,
      delay_bps: 10,
      arrival_slippage_bps: 5,
      explicit_fee_bps: 2.5,
      avg_vwap_slippage_bps: 4.8,
      avg_participation_rate: 0.02,
      orders: [
        {
          client_order_id: 'ord-1',
          parent_order_id: 'algo-twap-1',
          algo: 'TWAP',
          symbol: '600519.SH',
          side: 'buy',
          status: 'filled',
          target_qty: 1000,
          filled_qty: 1000,
          fill_rate: 1.0,
          decision_price: 100.0,
          arrival_price: 100.1,
          avg_exec_price: 100.15,
          vwap_slippage_bps: 4.8,
          opportunity_cost: null,
        },
      ],
    })
    const tca = await fetchLiveTca({ account: 'SIM' })
    expect(mockRequest).toHaveBeenCalledWith('/api/trade/tca/live', {
      query: { account: 'SIM' },
      signal: undefined,
      timeoutMs: undefined,
    })
    expect(tca.validOrders).toBe(1)
    expect(tca.avgVwapSlippageBps).toBe(4.8)
    expect(tca.opportunityCost).toBeNull()
    expect(tca.orders[0].parentOrderId).toBe('algo-twap-1')
    expect(tca.orders[0].opportunityCost).toBeNull()

    const algoReq = {
      account: 'SIM',
      symbol: '600519.SH',
      side: 'buy',
      algo: 'ICEBERG',
      total_volume: 1000,
      display_qty: 300,
    }
    mockRequest.mockResolvedValueOnce({
      algo: 'ICEBERG',
      symbol: '600519.SH',
      side: 'buy',
      total_volume: 1000,
      slice_count: 4,
      slices: [{ slice_index: 0, symbol: '600519.SH', side: 'buy', volume: 300, price: 100.0, price_type: 'limit', algo: 'ICEBERG', cage_clamped: true }],
    })
    const preview = await planAlgoOrder(algoReq)
    expect(mockRequest).toHaveBeenLastCalledWith('/api/trade/algo/plan', {
      method: 'POST',
      json: algoReq,
      signal: undefined,
      timeoutMs: undefined,
    })
    expect(preview.sliceCount).toBe(4)
    expect(preview.slices[0].cageClamped).toBe(true)

    mockRequest.mockResolvedValueOnce({
      parent_id: 'algo-ice-1',
      account: 'SIM',
      symbol: '600519.SH',
      side: 'buy',
      algo: 'ICEBERG',
      status: 'active',
      total_volume: 1000,
      filled_volume: 0,
      remaining_volume: 1000,
      display_qty: 300,
      child_order_ids: [],
    })
    const parent = await submitAlgoOrder(algoReq)
    expect(mockRequest).toHaveBeenLastCalledWith('/api/trade/algo/orders', {
      method: 'POST',
      json: algoReq,
      signal: undefined,
      timeoutMs: undefined,
    })
    expect(parent.parentId).toBe('algo-ice-1')
    expect(parent.remainingVolume).toBe(1000)

    mockRequest.mockResolvedValueOnce({ orders: [{ parent_id: 'algo-ice-1', status: 'active', algo: 'ICEBERG', total_volume: 1000 }] })
    const list = await listAlgoOrders({ account: 'SIM' })
    expect(mockRequest).toHaveBeenLastCalledWith('/api/trade/algo/orders', {
      query: { account: 'SIM' },
      signal: undefined,
      timeoutMs: undefined,
    })
    expect(list).toHaveLength(1)
    expect(list[0].parentId).toBe('algo-ice-1')

    mockRequest.mockResolvedValueOnce({ parent_id: 'algo-ice-1', status: 'cancelled', reason: '母单已撤' })
    const cancelled = await cancelAlgoOrder('algo-ice-1')
    expect(mockRequest).toHaveBeenLastCalledWith('/api/trade/algo/orders/algo-ice-1/cancel', {
      method: 'POST',
      json: {},
      signal: undefined,
      timeoutMs: undefined,
    })
    expect(cancelled.status).toBe('cancelled')
  })
})
