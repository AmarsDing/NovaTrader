import { describe, expect, it } from 'vitest'
import {
  buildInstitutionalSnapshot,
  buildReviewMarkdown,
  computeLocalWhatIf,
  DEMO_STRESS_POSITIONS,
  formatMetricValue,
} from '../review-metrics'

describe('review-metrics · 28 项机构级指标与 Regime 矩阵', () => {
  it('严格遵守「没取到 ≠ 0」：空输入下 28 项指标全部为 null 且格式化为 —', () => {
    const snap = buildInstitutionalSnapshot({})
    expect(snap.totalCount).toBe(28)
    expect(snap.availableCount).toBe(0)
    for (const m of snap.metrics) {
      expect(m.value).toBeNull()
      expect(formatMetricValue(m)).toBe('—')
    }
    expect(snap.regimeMatrix).toHaveLength(5)
    for (const cell of snap.regimeMatrix) {
      expect(cell.sample).toBeNull()
      expect(cell.totalReturn).toBeNull()
    }
  })

  it('严格遵守「没取到 ≠ 0」：pboVerified=true 但未返回数值时 PBO 保持 null，绝不伪造 25%', () => {
    const snap = buildInstitutionalSnapshot({
      trustBar: {
        barsTotal: 100,
        tradingDays: 80,
        tradeCount: 20,
        windowStart: '2026-01-01',
        windowEnd: '2026-06-01',
        costModel: 'fee+slippage',
        feeBps: 2.5,
        slippageBps: 10,
        blindVerified: true,
        pboVerified: true,
        datasetManifestId: 'm1',
        datasetHash: 'h1',
      },
    })
    const pbo = snap.metrics.find((m) => m.key === 'pbo')!
    expect(pbo.value).toBeNull()
    expect(formatMetricValue(pbo)).toBe('—')
    expect(pbo.missingReason).toBe('CSCV 已过闸（未返回数值）')
  })

  it('精确编排 28 项机构指标无截断：人机校准 hitl 组完整包含 3 项（override_alpha / veto_hit_rate / ece）', () => {
    const snap = buildInstitutionalSnapshot({})
    expect(snap.metrics).toHaveLength(28)
    const hitlKeys = snap.metrics.filter((m) => m.category === 'hitl').map((m) => m.key)
    expect(hitlKeys).toEqual(['override_alpha', 'veto_hit_rate', 'ece'])
    const keys = new Set(snap.metrics.map((m) => m.key))
    expect(keys.has('event_car')).toBe(true)
    expect(keys.has('expectancy')).toBe(true)
  })

  it('从后端机构级回测报告与 Override Alpha 完整提取核心指标与 5 态热力矩阵', () => {
    const snap = buildInstitutionalSnapshot({
      rawReport: {
        report: {
          metrics: {
            total_return: 0.28,
            annual_return: 0.42,
            max_drawdown: 0.08,
            sharpe: 2.15,
            calmar: 5.25,
            sortino: 3.1,
            cvar_5: -0.021,
            cvar_1: -0.039,
            tuw: { max_days: 14, underwater_ratio: 0.32 },
          },
          dsr: { dsr: 0.972, skewness: 0.35, excess_kurtosis: 1.8 },
          pbo: 0.18,
          rank_ic: { mean_ic: 0.056, icir: 0.72, half_life_days: 4.5 },
          tca: { total_is_bps: 11.4, slippage_bps: 6.2, explicit_fee_bps: 5.2 },
          excursion: { exit_efficiency: 0.64, mfe_mae_ratio: 1.85 },
          regime_matrix: {
            by_stage: [
              { stage: 'recover', days: 18, total_return: 0.11, avg_return: 0.006, win_rate: 0.67, sharpe: 2.4 },
              { stage: 'fade', days: 12, total_return: -0.04, avg_return: -0.003, win_rate: 0.33, sharpe: -0.8 },
            ],
          },
        },
      },
      overrideAlpha: {
        totalOverrides: 10,
        evaluatedSamples: 8,
        pendingSamples: 2,
        meanOverrideAlphaT5: 0.0185,
        cumulativeAlphaT5: 0.148,
        winRateT5: 0.75,
        quadrants: { goodVeto: 4, missedWinner: 1, goodApprove: 2, badApprove: 1 },
        byReasonCode: [],
        entries: [],
      },
    })

    const byKey = new Map(snap.metrics.map((m) => [m.key, m]))
    expect(formatMetricValue(byKey.get('dsr')!)).toBe('97.2%')
    expect(formatMetricValue(byKey.get('pbo')!)).toBe('18.0%')
    expect(formatMetricValue(byKey.get('rank_ic')!)).toBe('0.056')
    expect(formatMetricValue(byKey.get('icir')!)).toBe('0.72')
    expect(formatMetricValue(byKey.get('calmar')!)).toBe('5.25')
    expect(formatMetricValue(byKey.get('tuw_max')!)).toBe('14.0 日')
    expect(formatMetricValue(byKey.get('cvar5')!)).toBe('-2.10%')
    expect(formatMetricValue(byKey.get('tca_is')!)).toBe('11.4 bps')
    expect(formatMetricValue(byKey.get('exit_eff')!)).toBe('64.0%')
    expect(formatMetricValue(byKey.get('override_alpha')!)).toBe('+1.85%')

    const recover = snap.regimeMatrix.find((c) => c.stage === 'recover')!
    const ice = snap.regimeMatrix.find((c) => c.stage === 'ice')!
    expect(recover.sample).toBe(18)
    expect(recover.totalReturn).toBeCloseTo(0.11)
    expect(ice.sample).toBeNull()
    expect(ice.totalReturn).toBeNull()
  })

  it('无后端 regime_matrix 时可由 regimeHistory 与 navDays 精确对齐计算 5 态矩阵', () => {
    const snap = buildInstitutionalSnapshot({
      regimeHistory: [
        {
          asOf: '2026-12-01T15:00:00Z',
          stage: 'hot',
          hmmProbs: {},
          limitUpCnt: 90,
          brokenRate: 0.2,
          prevLimitPremium: 0.03,
          maxStreak: 6,
          turnoverCrowdP90: null,
          overlayState: 'normal',
          graiZscore: 0.4,
          cnOffshoreZscore: null,
          styleScissors: null,
          structuralScissors: { csi300VsCsi2000: null, dividendVsStar: null, top3SectorHhi: null, broadEtfVolSupport: null },
          graiBuckets: {},
          crossAssetAlerts: [],
          suggestedMaxPos: 0.8,
        },
        {
          asOf: '2026-12-02T15:00:00Z',
          stage: 'hot',
          hmmProbs: {},
          limitUpCnt: 85,
          brokenRate: 0.22,
          prevLimitPremium: 0.02,
          maxStreak: 7,
          turnoverCrowdP90: null,
          overlayState: 'normal',
          graiZscore: 0.2,
          cnOffshoreZscore: null,
          styleScissors: null,
          structuralScissors: { csi300VsCsi2000: null, dividendVsStar: null, top3SectorHhi: null, broadEtfVolSupport: null },
          graiBuckets: {},
          crossAssetAlerts: [],
          suggestedMaxPos: 0.8,
        },
      ],
      navDays: [
        { date: '2026-12-01', ret: 0.02 },
        { date: '2026-12-02', ret: 0.01 },
      ],
    })
    const hot = snap.regimeMatrix.find((c) => c.stage === 'hot')!
    expect(hot.sample).toBe(2)
    expect(hot.winRate).toBe(1)
    expect(hot.totalReturn).toBeCloseTo(1.02 * 1.01 - 1, 5)
  })
})

describe('review-metrics · What-If 本地确定性预演与 Markdown 导出', () => {
  it('科技出口管制叠加高波动冲击正确命中跌停钳位与 R17 降仓预警', () => {
    const res = computeLocalWhatIf(
      {
        scenario_name: '原油+8% · 科技出口管制',
        book: 'paper',
        positions: [...DEMO_STRESS_POSITIONS],
        total_equity: 250000,
        shocks: {
          index_pct: -0.05,
          crude_oil_pct: 0.08,
          usdcnh_pct: 0.015,
          vix_delta: 8,
          liquidity_haircut: 0.02,
          sector_shocks: { 半导体: -0.08, AI算力: -0.07 },
        },
      },
      [],
      250000,
    )
    expect(res.degraded).toBe(true)
    expect(res.positions).toHaveLength(5)
    expect(res.portfolioDrawdownPct).toBeGreaterThan(0.03)
    expect(['lv1_60pct', 'lv2_40pct', 'lv3_20pct_defensive']).toContain(res.suggestedR17Tier)
    // 能源油气受益于原油 +8%，跌幅应明显小于半导体
    const semi = res.positions.find((p) => p.symbol === '688981.SH')!
    const oil = res.positions.find((p) => p.symbol === '601857.SH')!
    expect(semi.estimatedReturnPct!).toBeLessThan(oil.estimatedReturnPct!)
  })

  it('行业定向冲击精确匹配优先，不对 AI算力 + 算力 重复叠加', () => {
    const res = computeLocalWhatIf(
      {
        book: 'paper',
        positions: [{ symbol: '300308.SZ', name: '中际旭创', sector: 'AI算力', quantity: 100, price: 100 }],
        total_equity: 10000,
        shocks: {
          sector_shocks: { AI算力: -0.07, 算力: -0.07 },
        },
      },
      [],
      10000,
    )
    expect(res.positions[0].factorBreakdown.sector).toBeCloseTo(-0.07, 5)
    expect(res.positions[0].estimatedReturnPct).toBeCloseTo(-0.07, 5)
  })

  it('无持仓时本地 What-If 诚实保持回撤、跌停锁死数与 R17 档位为空（没取到 ≠ 0）', () => {
    const res = computeLocalWhatIf({ book: 'paper', shocks: { index_pct: -0.05 } }, [])
    expect(res.positions).toHaveLength(0)
    expect(res.portfolioDrawdownPct).toBeNull()
    expect(res.estimatedPnl).toBeNull()
    expect(res.limitDownLockedCount).toBeNull()
    expect(res.suggestedR17Tier).toBe('')
  })

  it('导出 Markdown 包含核心段落并保留 — 缺失占位', () => {
    const snap = buildInstitutionalSnapshot({})
    const md = buildReviewMarkdown({
      date: '2026-12-24',
      windowDays: 60,
      benchmarkLabel: '中证500',
      institutional: snap,
    })
    expect(md).toContain('60D')
    expect(md).toContain('中证500')
    for (const item of snap.metrics) expect(md).toContain(`| ${item.label} |`)
    expect(md).toContain('NovaTrader 复盘与绩效快照 (2026-12-24)')
    expect(md).toContain('28 项机构级深水指标')
    expect(md).toContain('5 态 Regime 绩效矩阵')
    expect(md).toContain('—')
  })
})
