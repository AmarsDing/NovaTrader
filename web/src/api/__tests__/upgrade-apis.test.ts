/**
 * 新增业务 API 模块（regime / causal / arena / hitl）的「没取到 ≠ 0」契约测试：
 * 验证所有缺失字段严格映射为 null 而非 0，且路径与参数与后端完全对齐。
 */
import { afterEach, describe, expect, it, vi } from 'vitest'
import { getArenaEntryDetail, getArenaLeaderboard, runWhatIf } from '../arena'
import { getEventImpact, getHoldingShock, queryCausalGraph } from '../causal'
import { decideHitlTicket, getAutonomyConfig, getOverrideAlpha, listHitlPending, updateAutonomyConfig } from '../hitl'
import { getLatestRegime, listLhbSeatProfiles } from '../regime'

function mockFetchJson(body: unknown, status = 200) {
  const spy = vi.spyOn(globalThis, 'fetch').mockResolvedValue(
    new Response(JSON.stringify(body), {
      status,
      headers: { 'Content-Type': 'application/json' },
    }),
  )
  return spy
}

describe('upgrade APIs missing-not-zero contract', () => {
  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('regime API: 缺失读数保留 null，不伪造 0', async () => {
    mockFetchJson({
      found: true,
      snapshot: {
        as_of: '2026-12-24T10:00:00Z',
        stage: 'warm',
        overlay_state: 'risk_off',
        grai_zscore: -1.72,
        limit_up_cnt: 52,
        broken_rate: null,
        suggested_max_pos: 0.6,
        structural_scissors: { csi300_vs_csi2000: 0.015 },
        cross_asset_alerts: [{ code: 'GOLD_RATE_UP', title: '金债同涨', severity: 'critical', implication: '滞胀', evidence: { gold: 2.1 } }],
      },
    })

    const res = await getLatestRegime()
    expect(res.found).toBe(true)
    expect(res.snapshot?.stage).toBe('warm')
    expect(res.snapshot?.overlayState).toBe('risk_off')
    expect(res.snapshot?.graiZscore).toBe(-1.72)
    expect(res.snapshot?.brokenRate).toBeNull()
    expect(res.snapshot?.cnOffshoreZscore).toBeNull()
    expect(res.snapshot?.structuralScissors.csi300VsCsi2000).toBe(0.015)
    expect(res.snapshot?.structuralScissors.dividendVsStar).toBeNull()
    expect(res.snapshot?.crossAssetAlerts).toHaveLength(1)

    mockFetchJson({ count: 1, items: [{ seat_name: '拉萨东环', seat_tag: 'lasa', sample_cnt: 12 }] })
    const seats = await listLhbSeatProfiles({ tag: 'lasa' })
    expect(seats.items[0]?.winRateT1).toBeNull()
    expect(seats.items[0]?.sampleCnt).toBe(12)
  })

  it('causal API: 严格对齐 Go DecayOutput / LeakageAssessment JSON 键；样本不足时 EventStudy 分位/胜率强制 null，持仓市值缺失保持 null', async () => {
    mockFetchJson({
      id: 10,
      cluster_id: 99,
      taxonomy_code: 'GEO_CHOKEPOINT_SHIPPING',
      act_or_threat: 'ACT',
      credibility_tier: 'T1',
      auto_buy_allowed: true,
      current_decay: {
        raw_decayed: 62.5,
        effective_impact: 28.4,
        decay_factor: 0.72,
        priced_in_factor: 0.4544,
        effective_half_life_hours: 96,
        decay_model: 'exponential',
        priced_in_missing: false,
      },
      leakage: {
        pre_event_car: 0.048,
        expected_car: 0.06,
        priced_in_ratio: 0.8,
        leakage_detected: true,
        leakage_status: 'high_leakage_warning',
        leakage_warning: '事件前 [-3d,0) 已兑现 80% 预期涨幅，见光死风险高',
      },
      event_study: {
        sample_n: 2,
        insufficient_sample: true,
        t1: { sample_n: 2, insufficient_sample: true, median: 0, win_rate: 0 },
        t5: { sample_n: 2, insufficient_sample: true },
        t20: { sample_n: 0, insufficient_sample: true },
      },
    })

    const impact = await getEventImpact(99)
    expect(impact.currentDecay).toEqual({
      rawDecayed: 62.5,
      effectiveImpact: 28.4,
      decayFactor: 0.72,
      pricedInFactor: 0.4544,
      effectiveHalfLifeHours: 96,
      decayModel: 'exponential',
      pricedInMissing: false,
      elapsedHours: null,
      expired: false,
    })
    expect(impact.leakage).toEqual({
      preEventCar: 0.048,
      expectedCar: 0.06,
      pricedInRatio: 0.8,
      leakageDetected: true,
      status: 'high_leakage_warning',
      warning: '事件前 [-3d,0) 已兑现 80% 预期涨幅，见光死风险高',
    })
    expect(impact.eventStudy?.insufficientSample).toBe(true)
    expect(impact.eventStudy?.t1.median).toBeNull()
    expect(impact.eventStudy?.t1.winRate).toBeNull()
    expect(impact.halfLifeHours).toBeNull()

    mockFetchJson({
      as_of: '2026-12-24T10:00:00Z',
      nodes: [{ id: 1, node_key: 'geo:hormuz_strait', node_type: 'chokepoint', name: '霍尔木兹海峡' }],
      edges: [{ id: 2, src_node_id: 1, dst_node_id: 3, relation_type: 'disrupts', polarity: 1, weight: 0.85, source: 'seed' }],
      propagations: [{ target_node_id: 3, target_key: 'sector:oil', target_name: '油气', hop_count: 1, direction: 1, propagated_score: 0.85, hist_sample_n: 1, insufficient_sample: true }],
    })
    const graph = await queryCausalGraph({ root: 'geo:hormuz_strait', maxHops: 3 })
    expect(graph.nodes).toHaveLength(1)
    expect(graph.propagations[0]?.histCarT5).toBeNull()

    mockFetchJson({
      as_of: '2026-12-24T10:00:00Z',
      book: 'paper',
      holding_count: 1,
      exposed_holding_count: 1,
      portfolio_net_shock: null,
      items: [{ symbol: '600519.SH', quantity: 100, market_value: null, net_shock_score: -0.4, shock_label: 'bearish', drivers: [] }],
    })
    const shock = await getHoldingShock({ book: 'paper' })
    expect(shock.portfolioNetShock).toBeNull()
    expect(shock.items[0]?.marketValue).toBeNull()
  })

  it('arena API: 缺失绩效字段保留 null，What-If 返回完整结构', async () => {
    mockFetchJson({
      as_of: '2026-12-24T10:00:00Z',
      required_days: 20,
      paper_days: 5,
      entries: [
        {
          id: 'strategy:first_board_weak2strong',
          kind: 'strategy',
          name: 'first_board_weak2strong',
          title: '首板弱转强',
          rank: 1,
          total_return: 0.18,
          sharpe: null,
          calmar: null,
          sim_admission: { completed_days: 5, required_days: 20, progress_pct: 25, ready: false, stage: 'S3_SIM_IN_PROGRESS' },
        },
      ],
    })
    const board = await getArenaLeaderboard('strategy')
    expect(board.entries[0]?.totalReturn).toBe(0.18)
    expect(board.entries[0]?.sharpe).toBeNull()
    expect(board.entries[0]?.calmar).toBeNull()

    mockFetchJson({
      entry: { id: 'model:qwen', kind: 'model', name: 'qwen', title: 'Qwen', sim_admission: {} },
      admission_items: [
        { Key: 'sim_20d', Title: '连续 20 交易日模拟盘', Status: 'pass', Detail: '已连续运行 22 日' },
        { Key: 'pbo', Title: 'CSCV PBO < 0.30', Status: 'fail', Detail: '当前 PBO 0.38' },
        { Key: 'live_decay', Title: '实盘衰减比 < 35%', Status: 'unknown', Detail: '尚无实盘样本' },
      ],
      horizon_stats: [
        { Horizon: 1, Count: 12, AvgReturn: 0.021, WinRate: 0.625 },
        { Horizon: 5, Count: 10, AvgReturn: 0.048, WinRate: 0.7 },
      ],
      curve: [{ date: '2026-12-24', equity: 105000, cum_return: 0.05 }],
      records: [{ decision_id: 77, symbol: '600519.SH', ret_t1: 0.03, ret_t5: null }],
    })
    const detail = await getArenaEntryDetail('model:qwen')
    expect(detail.admissionItems).toEqual([
      { code: 'sim_20d', label: '连续 20 交易日模拟盘', status: 'pass', passed: true, actual: '', required: '', detail: '已连续运行 22 日' },
      { code: 'pbo', label: 'CSCV PBO < 0.30', status: 'fail', passed: false, actual: '', required: '', detail: '当前 PBO 0.38' },
      { code: 'live_decay', label: '实盘衰减比 < 35%', status: 'unknown', passed: false, actual: '', required: '', detail: '尚无实盘样本' },
    ])
    expect(detail.horizonStats).toEqual([
      { horizon: '1', horizonDays: 1, sample: 12, winRate: 0.625, avgReturn: 0.021, medianReturn: null },
      { horizon: '5', horizonDays: 5, sample: 10, winRate: 0.7, avgReturn: 0.048, medianReturn: null },
    ])
    expect(detail.records[0]?.decisionId).toBe(77)
    expect(detail.records[0]?.retT5).toBeNull()

    mockFetchJson({
      scenario_name: 'oil_spike',
      book: 'paper',
      degraded: false,
      base_equity: 200000,
      stressed_equity: 192000,
      portfolio_drawdown_pct: -0.04,
      suggested_r17_tier: 'lv1_60pct',
      positions: [],
    })
    const whatif = await runWhatIf({ scenario_name: 'oil_spike', shocks: { crude_oil_pct: 0.08 } })
    expect(whatif.portfolioDrawdownPct).toBe(-0.04)
    expect(whatif.suggestedR17Tier).toBe('lv1_60pct')
  })

  it('hitl API: 自主等级、待裁决队列与 Override Alpha 严格保持未评估 PnL 为 null', async () => {
    mockFetchJson({ level: 'L2', macro_max_pos: 0.75, banned_sectors: ['地产'], timeout_seconds: 180 })
    const cfg = await getAutonomyConfig()
    expect(cfg.level).toBe('L2')
    expect(cfg.macroMaxPos).toBe(0.75)
    expect(cfg.bannedSectors).toEqual(['地产'])

    mockFetchJson({ level: 'L1', macro_max_pos: 0.5 })
    const updated = await updateAutonomyConfig({ level: 'L1', macro_max_pos: 0.5 })
    expect(updated.level).toBe('L1')
    expect(updated.macroMaxPos).toBe(0.5)

    mockFetchJson({
      pending: [{ id: 'tk-1', symbol: '600519.SH', side: 'buy', price: 1500, original_volume: 100, status: 'pending', triggers: [{ code: 'G1_GEO_POLICY_SHOCK', name: '红警', detail: '85>=80', value: 85, threshold: 80 }] }],
    })
    const pending = await listHitlPending()
    expect(pending).toHaveLength(1)
    expect(pending[0]?.triggers[0]?.value).toBe(85)

    mockFetchJson({ id: 'tk-1', status: 'vetoed', decision_action: 'veto', reason_code: 'macro_risk' })
    const decided = await decideHitlTicket('tk-1', { action: 'veto', reason_code: 'macro_risk' })
    expect(decided.status).toBe('vetoed')

    mockFetchJson({
      total_overrides: 2,
      evaluated_samples: 0,
      pending_samples: 2,
      quadrants: { good_veto: 0, missed_winner: 0, good_approve: 0, bad_approve: 0 },
      by_reason_code: [],
      entries: [{ id: 1, target_type: 'signal', target_id: 'tk-1', action: 'veto', reason_code: 'macro_risk' }],
    })
    const alpha = await getOverrideAlpha()
    expect(alpha.meanOverrideAlphaT5).toBeNull()
    expect(alpha.winRateT5).toBeNull()
    expect(alpha.entries[0]?.overrideAlphaT5).toBeNull()
  })
})
