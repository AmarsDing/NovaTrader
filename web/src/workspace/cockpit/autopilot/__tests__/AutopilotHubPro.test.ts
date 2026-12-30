import { reactive } from 'vue'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { resetReachabilityState, useBackendReachability } from '@/utils/offline-guard'

const mocks = vi.hoisted(() => ({
  fetchPortfolioMatrix: vi.fn(),
  fetchEtfRotation: vi.fn(),
  fetchIntradayT0: vi.fn(),
  rebalanceMatrixWeights: vi.fn(),
  fetchPlaybooks: vi.fn(),
  fetchStrategyLifecycle: vi.fn(),
  evaluateStrategyLifecycle: vi.fn(),
  getArenaLeaderboard: vi.fn(),
  previewCashRepoPlan: vi.fn(),
  getQuote: vi.fn(),
  getAutonomyConfig: vi.fn(),
  updateAutonomyConfig: vi.fn(),
  listHitlPending: vi.fn(),
  decideHitlTicket: vi.fn(),
  getLatestRegime: vi.fn(),
  listExitRules: vi.fn(),
  createExitRule: vi.fn(),
  cancelExitRule: vi.fn(),
  listPlans: vi.fn(),
  authorizePlan: vi.fn(),
  listIntents: vi.fn(),
  listOrders: vi.fn(),
  getChannelStatus: vi.fn(),
  listCandidates: vi.fn(),
  getMissFunnel: vi.fn(),
  addBlacklist: vi.fn(),
  removeBlacklist: vi.fn(),
  tryRule: vi.fn(),
  getRiskLimits: vi.fn(),
  getRejectTrend: vi.fn(),
  getRejectRecords: vi.fn(),
  getRiskState: vi.fn(),
  setMode: vi.fn(),
  getAdmission: vi.fn(),
  getOpsReadiness: vi.fn(),
  accountRefresh: vi.fn(),
}))

const accountState = reactive({
  book: 'SIM' as 'SIM' | 'LIVE',
  equity: 1_000_000 as number | null,
  cash: 200_000 as number | null,
  paperDays: 14 as number | null,
  openHalted: false,
  haltReason: '',
  positions: [] as unknown[],
  positionsOk: true,
  refresh: () => mocks.accountRefresh(),
})

const authState = reactive({
  user: { id: '1', name: 'trader-ops', displayName: 'trader-ops', role: 'owner', local: true } as {
    id: string
    name: string
    displayName: string
    role: string
    local: boolean
  } | null,
  isViewer: () => String(authState.user?.role || '').toLowerCase() === 'viewer',
  operatorName: 'trader-ops',
})

vi.mock('@/api/deep', () => ({
  fetchPortfolioMatrix: mocks.fetchPortfolioMatrix,
  fetchEtfRotation: mocks.fetchEtfRotation,
  fetchIntradayT0: mocks.fetchIntradayT0,
  rebalanceMatrixWeights: mocks.rebalanceMatrixWeights,
  fetchPlaybooks: mocks.fetchPlaybooks,
  fetchStrategyLifecycle: mocks.fetchStrategyLifecycle,
  evaluateStrategyLifecycle: mocks.evaluateStrategyLifecycle,
}))

vi.mock('@/api/arena', () => ({
  getArenaLeaderboard: mocks.getArenaLeaderboard,
}))

vi.mock('@/api/market', () => ({
  getQuote: mocks.getQuote,
}))

vi.mock('@/api/hitl', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/hitl')>()
  return {
    ...actual,
    previewCashRepoPlan: mocks.previewCashRepoPlan,
    getAutonomyConfig: mocks.getAutonomyConfig,
    updateAutonomyConfig: mocks.updateAutonomyConfig,
    listHitlPending: mocks.listHitlPending,
    decideHitlTicket: mocks.decideHitlTicket,
  }
})

vi.mock('@/api/regime', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/regime')>()
  return {
    ...actual,
    getLatestRegime: mocks.getLatestRegime,
  }
})

vi.mock('@/api/trade', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/trade')>()
  return {
    ...actual,
    listExitRules: mocks.listExitRules,
    listOrders: mocks.listOrders,
    getChannelStatus: mocks.getChannelStatus,
    cancelOrder: vi.fn(),
    createExitRule: mocks.createExitRule,
    cancelExitRule: mocks.cancelExitRule,
  }
})

vi.mock('@/api/automation', () => ({
  listPlans: mocks.listPlans,
  listIntents: mocks.listIntents,
  authorizePlan: mocks.authorizePlan,
}))

vi.mock('@/api/strategy', () => ({
  listCandidates: mocks.listCandidates,
  getMissFunnel: mocks.getMissFunnel,
  addBlacklist: mocks.addBlacklist,
  removeBlacklist: mocks.removeBlacklist,
  tryRule: mocks.tryRule,
}))

vi.mock('@/api/ops', () => ({
  getOpsReadiness: mocks.getOpsReadiness,
}))

vi.mock('@/api/risk', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/risk')>()
  return {
    ...actual,
    getRiskLimits: mocks.getRiskLimits,
    getRejectTrend: mocks.getRejectTrend,
    getRejectRecords: mocks.getRejectRecords,
    getRiskState: mocks.getRiskState,
    setMode: mocks.setMode,
  }
})

vi.mock('@/api/admission', () => ({
  getAdmission: mocks.getAdmission,
}))

vi.mock('@/stores/auth', () => ({
  useAuthStore: () => authState,
}))

vi.mock('@/stores/account', () => ({
  useAccountStore: () => accountState,
}))

vi.mock('@/stores/signals', () => ({
  useSignalsStore: () => ({
    ready: true,
    items: [],
    refresh: vi.fn().mockResolvedValue(true),
  }),
}))

import PortfolioMatrixCard from '../PortfolioMatrixCard.vue'
import ExtremePlaybooksCard from '../ExtremePlaybooksCard.vue'
import StrategyLifecycleCard from '../StrategyLifecycleCard.vue'
import AutoRiskChain from '../../AutoRiskChain.vue'
import AutoExitRules from '../../AutoExitRules.vue'
import AutoStress from '../../AutoStress.vue'
import AutopilotHubView from '../../AutopilotHubView.vue'
import RuleScreen from '../../RuleScreen.vue'
import { buildStress, computePortfolioTailRisk } from '@/view/risk-scenario'
import { useRegimeStore } from '@/stores/regime'
import { useRiskStore } from '@/stores/risk'

function seedHappyMocks() {
  accountState.book = 'SIM'
  accountState.equity = 1_000_000
  accountState.cash = 200_000
  accountState.paperDays = 14
  accountState.openHalted = false
  accountState.haltReason = ''
  accountState.positions = []
  accountState.positionsOk = true
  authState.user = { id: '1', name: 'trader-ops', displayName: 'trader-ops', role: 'owner', local: true }
  authState.operatorName = 'trader-ops'
  mocks.accountRefresh.mockResolvedValue(true)
  mocks.getOpsReadiness.mockResolvedValue({
    asOf: '2026-12-24T14:52:00+08:00',
    ready: true,
    gates: [
      { gate: 'risk_engine', state: 'ok' },
      { gate: 'risk_config', state: 'ok' },
      { gate: 'risk_killswitch', state: 'ok' },
      { gate: 'datahub_sources', state: 'ok' },
      { gate: 'llm_config', state: 'ok' },
    ],
    blockers: [],
  })
  mocks.authorizePlan.mockResolvedValue({})
  mocks.decideHitlTicket.mockResolvedValue({})
  mocks.addBlacklist.mockResolvedValue({})
  mocks.removeBlacklist.mockResolvedValue({})
  mocks.createExitRule.mockResolvedValue({
    id: 'er-1',
    symbol: '600000.SH',
    kind: 'trailing_stop',
    status: 'active',
    trailPct: 0.05,
    highWater: null,
    sealedSeen: false,
    atTime: '',
    price: 0,
    sellRatio: 1,
    openMinPct: null,
    validUntil: '2026-12-25T15:00:00+08:00',
    reason: '',
  })
  mocks.cancelExitRule.mockResolvedValue({
    id: 'er-1',
    symbol: '600000.SH',
    kind: 'trailing_stop',
    status: 'cancelled',
    trailPct: 0.05,
    highWater: null,
    sealedSeen: false,
    atTime: '',
    price: 0,
    sellRatio: 1,
    openMinPct: null,
    validUntil: '2026-12-25T15:00:00+08:00',
    reason: '',
  })
  mocks.evaluateStrategyLifecycle.mockResolvedValue({
    strategy: 'leader_relay_short',
    asOf: '2026-12-24T15:10:00+08:00',
    currentStage: 'S3',
    nextStage: 'S4',
    transition: 'promote',
    changed: true,
    stageMeta: { stage: 'S3', order: 3, title: '20日SIM', automationTier: 'L1', maxWeightCap: 0.15, terminal: false },
    checks: [],
    blockers: [],
    degradeTriggers: [],
    recommendedWeightMult: 1,
    targetWeightCap: 0.15,
    recommendedWeight: 0.15,
    retrainTrigger: null,
    actions: [],
  })
  mocks.tryRule.mockResolvedValue({
    name: 'dsl_local_screen',
    title: '本地规则',
    universe: 120,
    matched: 1,
    hits: [{ symbol: '600519.SH', name: '贵州茅台', score: 88, entry: 1500 }],
  })

  mocks.fetchPortfolioMatrix.mockResolvedValue({
    account: 'SIM',
    asOf: '2026-12-24T14:52:00+08:00',
    dataStatus: 'verified',
    budget: {
      asOf: '2026-12-24T14:52:00+08:00',
      dataComplete: true,
      regimeStage: 'warm',
      crisisTier: 0,
      effectiveRiskCap: 0.95,
      totalEquity: 1_000_000,
      cashReserveWeight: 0.08,
      cashReserveCny: 80_000,
      t0OverlayCapCny: 150_000,
      cashRepoDeployableCny: 120_000,
      layerDOvernightBeta: 0,
      layers: [
        {
          id: 'core_multi_factor',
          name: '核心基石仓',
          bandMin: 0.45,
          bandMax: 0.55,
          policyWeight: 0.5,
          effectiveWeight: 0.48,
          effectiveCny: 480_000,
          addsOvernightBeta: true,
          addedOvernightBeta: 0.48,
          notes: [],
        },
        {
          id: 'satellite_short',
          name: '卫星进攻仓',
          bandMin: 0.2,
          bandMax: 0.3,
          policyWeight: 0.25,
          effectiveWeight: 0.24,
          effectiveCny: 240_000,
          addsOvernightBeta: true,
          addedOvernightBeta: 0.24,
          notes: [],
        },
        {
          id: 'etf_rotation',
          name: '防御轮动仓',
          bandMin: 0.15,
          bandMax: 0.25,
          policyWeight: 0.2,
          effectiveWeight: 0.2,
          effectiveCny: 200_000,
          addsOvernightBeta: true,
          addedOvernightBeta: 0.2,
          notes: [],
        },
        {
          id: 'intraday_t0_cash_repo',
          name: '零 Beta 增厚层',
          bandMin: 0,
          bandMax: 1,
          policyWeight: 0.05,
          effectiveWeight: 0.08,
          effectiveCny: 80_000,
          addsOvernightBeta: false,
          addedOvernightBeta: 0,
          notes: [],
        },
      ],
      warnings: [],
    },
    activeAllocation: null,
    etfRotationMode: 'momentum',
    t0ForceFlatActive: false,
    playbookPosture: {
      triggeredCount: 0,
      armedCount: 1,
      highestSeverity: 'warning',
      haltNewOpens: false,
      activeCrisisTier: 0,
      effectivePosCap: 1.0,
    },
  })

  mocks.getArenaLeaderboard.mockResolvedValue({
    asOf: '2026-12-24T14:52:00+08:00',
    requiredDays: 20,
    paperDays: 14,
    entries: [
      {
        id: 'mf_core',
        kind: 'strategy',
        name: 'mf_core',
        title: '核心多因子',
        rank: 1,
        totalReturn: 0.18,
        annualReturn: 0.24,
        sharpe: 2.0,
        calmar: 1.6,
        maxDrawdown: 0.15,
        winRate: 0.58,
        avgReturnT1: 0.004,
        avgReturnT5: 0.015,
        tradeCount: 42,
        simAdmission: { completedDays: 14, requiredDays: 20, progressPct: 70, ready: false, stage: 'S3_SIM_IN_PROGRESS', blockers: [] },
        latestDecisionId: 101,
        updatedAt: '2026-12-24T14:50:00+08:00',
      },
    ],
  })

  mocks.getQuote.mockImplementation(async (symbol: string) => {
    if (symbol === '204001.SH') return { symbol, last: 2.65 }
    if (symbol === '131810.SZ') return { symbol, last: 2.55 }
    return { symbol, last: 10 }
  })

  mocks.fetchEtfRotation.mockResolvedValue({
    asOf: '2026-12-24T14:52:00+08:00',
    dataStatus: 'verified',
    evaluated: true,
    config: {
      slopeWindow: 20,
      maWindow: 20,
      topN: 3,
      minHoldings: 2,
      maxCrossBorderPremiumPct: 3,
      maxCrowdingPercentile: 90,
      annualizationDays: 252,
      minVolFloor: 0.05,
      moneyEtfSymbol: '511880.SH',
    },
    universe: [],
    result: {
      asOf: '2026-12-24T14:52:00+08:00',
      config: {
        slopeWindow: 20,
        maWindow: 20,
        topN: 3,
        minHoldings: 2,
        maxCrossBorderPremiumPct: 3,
        maxCrowdingPercentile: 90,
        annualizationDays: 252,
        minVolFloor: 0.05,
        moneyEtfSymbol: '511880.SH',
      },
      mode: 'momentum',
      defenseMode: false,
      defenseReason: '',
      equityTotalCount: 6,
      equityReadyCount: 6,
      equityAboveMa20Count: 4,
      selectedSymbols: ['518880.SH'],
      targetWeights: { '518880.SH': 0.4 },
      moneyEtfWeight: 0,
      rows: [
        {
          symbol: '518880.SH',
          name: '黄金ETF',
          assetClass: 'gold',
          isEquity: false,
          isCrossBorder: false,
          isDefensive: true,
          isT0: true,
          stampDutyFree: true,
          dataReady: true,
          lastClose: 5.82,
          ma20: 5.65,
          aboveMa20: true,
          dailyLogSlope: 0.004,
          annualizedSlope: 0.28,
          rSquared: 0.86,
          trendScore: 0.24,
          annualizedVol: 0.14,
          premiumPct: 0.1,
          crowdingPercentile: 45,
          filtered: false,
          filterReasons: [],
          selected: true,
          targetWeight: 0.4,
        },
      ],
    },
  })

  mocks.fetchIntradayT0.mockResolvedValue({
    account: 'SIM',
    asOf: '2026-12-24T14:52:00+08:00',
    shanghaiTime: '14:52:00',
    forceFlatCutoff: '14:40',
    forceFlatActive: true,
    overnightBetaAdded: 0,
    eligibleCount: 3,
    openLegsCount: 0,
    totalRoundTripsToday: 2,
    mandatoryFlatSignals: [],
    positions: [],
  })

  mocks.rebalanceMatrixWeights.mockResolvedValue({
    asOf: '2026-12-24T14:52:00+08:00',
    formula: 'inv_vol * calmar60d * corr * crowding',
    maxSingleWeight: 0.35,
    meanCalmar60d: 1.4,
    eligibleCount: 1,
    totalAllocatedWeight: 0.35,
    unallocatedCashWeight: 0.65,
    weights: [
      {
        strategyId: 'mf_core',
        name: '核心多因子',
        layer: 'core_multi_factor',
        eligible: true,
        excludedReason: '',
        annualizedVol: 0.12,
        invVol: 8.33,
        calmar60d: 1.6,
        calmarMultiplier: 1.14,
        meanCorr: 0.2,
        corrMultiplier: 1.1,
        crowdingDiscount: 1,
        rawScore: 10.4,
        uncappedWeight: 0.42,
        finalWeight: 0.35,
        capped: true,
      },
      {
        strategyId: 'sat_vol_missing',
        name: '缺波卫星',
        layer: 'satellite_short',
        eligible: false,
        excludedReason: 'missing_vol',
        annualizedVol: null,
        invVol: null,
        calmar60d: 1.1,
        calmarMultiplier: null,
        meanCorr: null,
        crowdingDiscount: null,
        rawScore: null,
        uncappedWeight: null,
        finalWeight: null,
        capped: false,
      },
    ],
    layerTotals: { core_multi_factor: 0.35 },
  })

  mocks.previewCashRepoPlan.mockResolvedValue({
    trade_date: '2026-12-24',
    dry_run: true,
    available_cash: 125_000,
    reserve_buffer: 5_000,
    deployable_cash: 120_000,
    interest_days: 3,
    total_notional: 120_000,
    total_net_profit: 24.6,
    legs: [
      {
        symbol: '204001.SH',
        gross_rate_pct: 2.65,
        net_annualized_pct: 2.53,
        interest_days: 3,
        notional_cny: 100_000,
        estimated_net_cny: 20.8,
      },
    ],
  })

  mocks.fetchPlaybooks.mockResolvedValue({
    account: 'SIM',
    evaluatedAt: '2026-12-24T14:50:00+08:00',
    haltNewOpens: false,
    haltSatelliteBuys: false,
    activeCrisisTier: 1,
    crisisRecovering: false,
    effectivePosCap: 0.6,
    blockedBuySymbols: ['600519.SH'],
    triggeredCount: 1,
    armedCount: 1,
    highestSeverity: 'critical',
    playbooks: [
      {
        id: 'Playbook1_LimitDownFreeze',
        code: 'PB1',
        name: '一字跌停流动性枯竭',
        status: 'standby',
        severity: 'info',
        triggeredSymbols: [],
        reasons: [],
        actions: [],
        triggerCount: 0,
        armedAt: '',
        triggeredAt: '',
        lastEvaluatedAt: '2026-12-24T14:50:00+08:00',
      },
      {
        id: 'Playbook4_CorpActionMinefield',
        code: 'PB4',
        name: '公司行动避雷器',
        status: 'triggered',
        severity: 'critical',
        triggeredSymbols: ['600519.SH'],
        reasons: ['未来 2 日配股股权登记，强制 14:30 前清仓'],
        actions: [
          {
            code: 'FORCE_EXIT_RIGHTS',
            targetSymbol: '600519.SH',
            direction: 'sell',
            suggestedShares: 200,
            orderType: 'best5_cancel',
            scheduleWindow: '14:00-14:30',
            mandatory: true,
            description: '配股股权登记日前强制清仓',
          },
        ],
        triggerCount: 1,
        armedAt: '2026-12-24T08:30:00+08:00',
        triggeredAt: '2026-12-24T08:30:05+08:00',
        lastEvaluatedAt: '2026-12-24T14:50:00+08:00',
      },
      {
        id: 'Playbook5_MicrocapLiquidityCrash',
        code: 'PB5',
        name: 'R17 流动性踩踏四级降仓',
        status: 'armed',
        severity: 'warning',
        triggeredSymbols: [],
        reasons: ['微盘 3 日超额回撤接近 -6% 警戒线'],
        actions: [],
        triggerCount: 0,
        armedAt: '2026-12-24T14:20:00+08:00',
        triggeredAt: '',
        lastEvaluatedAt: '2026-12-24T14:50:00+08:00',
      },
    ],
    auditLogs: [
      {
        id: 1,
        at: '2026-12-24T08:30:05+08:00',
        playbookId: 'Playbook4_CorpActionMinefield',
        prevStatus: 'standby',
        newStatus: 'triggered',
        severity: 'critical',
        symbols: ['600519.SH'],
        summary: '命中配股股权登记日暗礁',
        actionCodes: ['FORCE_EXIT_RIGHTS'],
      },
    ],
  })

  mocks.fetchStrategyLifecycle.mockResolvedValue({
    asOf: '2026-12-24T15:05:00+08:00',
    stages: [
      { stage: 'S0', order: 0, title: '孵化', automationTier: 'L0', maxWeightCap: 0, terminal: false },
      { stage: 'S3', order: 3, title: '20日SIM', automationTier: 'L1', maxWeightCap: 0.15, terminal: false },
      { stage: 'S5', order: 5, title: '全额生产', automationTier: 'L2/L3', maxWeightCap: 0.35, terminal: false },
    ],
    strategies: [
      {
        strategy: 'core_multifactor_v2',
        asOf: '2026-12-24T15:05:00+08:00',
        currentStage: 'S5',
        nextStage: 'S5',
        transition: 'hold',
        changed: false,
        stageMeta: { stage: 'S5', order: 5, title: '全额生产', automationTier: 'L2/L3', maxWeightCap: 0.35, terminal: false },
        checks: [
          {
            key: 'dsr',
            label: 'Deflated Sharpe Ratio',
            status: 'pass',
            observed: 0.97,
            observedText: '0.97',
            threshold: '>0.95',
            passed: true,
            detail: '',
          },
        ],
        blockers: [],
        degradeTriggers: [],
        recommendedWeightMult: 1,
        targetWeightCap: 0.35,
        recommendedWeight: 0.32,
        retrainTrigger: null,
        actions: [],
      },
      {
        strategy: 'leader_relay_short',
        asOf: '2026-12-24T15:05:00+08:00',
        currentStage: 'S3',
        nextStage: 'S4',
        transition: 'promote',
        changed: true,
        stageMeta: { stage: 'S3', order: 3, title: '20日SIM', automationTier: 'L1', maxWeightCap: 0.15, terminal: false },
        checks: [
          {
            key: 'sim_days',
            label: '连续 SIM 交易日',
            status: 'pass',
            observed: 22,
            observedText: '22d',
            threshold: '≥20d',
            passed: true,
            detail: '',
          },
        ],
        blockers: [],
        degradeTriggers: [],
        recommendedWeightMult: 1,
        targetWeightCap: 0.15,
        recommendedWeight: 0.12,
        retrainTrigger: {
          triggered: true,
          severity: 'warn',
          reasons: ['PSI >= 0.25'],
          recommendedHalfLifeDays: 20,
          psi: 0.28,
          rolling60dIc: 0.02,
          drawdownRatio: 0.08,
        },
        actions: [],
      },
    ],
  })

  mocks.getAutonomyConfig.mockResolvedValue({
    level: 'L2',
    macroMaxPos: 0.75,
    bannedSectors: [],
    geoPolicyShockThreshold: 80,
    disagreementThreshold: 0.4,
    greyZoneLow: 0.45,
    greyZoneHigh: 0.65,
    largeOrderNotional: 100_000,
    concentratedPosPct: 0.25,
    timeoutSeconds: 180,
    updatedBy: 'trader-ops',
    updatedAt: '2026-12-24T09:15:00+08:00',
  })
  mocks.updateAutonomyConfig.mockImplementation(async (req: { level?: string }) => ({
    level: req.level || 'L2',
    macroMaxPos: 0.75,
    bannedSectors: [],
    geoPolicyShockThreshold: 80,
    disagreementThreshold: 0.4,
    greyZoneLow: 0.45,
    greyZoneHigh: 0.65,
    largeOrderNotional: 100_000,
    concentratedPosPct: 0.25,
    timeoutSeconds: 180,
    updatedBy: 'trader-ops',
    updatedAt: '2026-12-24T09:16:00+08:00',
  }))
  mocks.listHitlPending.mockResolvedValue([])
  mocks.getLatestRegime.mockResolvedValue({ found: false, snapshot: null })
  mocks.listExitRules.mockResolvedValue([])
  mocks.listPlans.mockResolvedValue([])
  mocks.listIntents.mockResolvedValue([])
  mocks.listOrders.mockResolvedValue([])
  mocks.getChannelStatus.mockResolvedValue([{ channel: 'MiniQMT (xtquant)', status: 'online' }])
  mocks.listCandidates.mockResolvedValue([])
  mocks.getMissFunnel.mockResolvedValue([])
  mocks.getRiskLimits.mockResolvedValue([
    { key: 'risk.cancel_ratio', name: '撤单率上限', unit: '%', limit: 0.4, used: 0.12, ratio: 0.3, note: 'R14 撤单率≤40%' },
    { key: 'risk.max_total_pct', name: '总仓上限', unit: '%', limit: 0.8, used: 0.4, ratio: 0.5, note: 'R08 总仓上限' },
  ])
  mocks.getRejectTrend.mockResolvedValue({ end: '2026-12-24', days: 7, trend: [], topRules: [] })
  mocks.getRejectRecords.mockResolvedValue({ end: '2026-12-24', days: 1, total: 0, offset: 0, limit: 200, items: [] })
  mocks.getRiskState.mockResolvedValue({
    engineReady: true,
    configReady: true,
    mode: 'L2',
    killActive: false,
    killSource: '',
    killReason: '',
    killAt: '',
    params: {
      max_cancel_ratio: '0.4',
      min_order_rest_sec: '3',
      max_minute_participation: '0.05',
    },
    buysToday: 2,
    marketBreaker: '',
    breakers: {},
    accountAsOf: {},
    lastQuoteAt: '',
  })
  mocks.setMode.mockResolvedValue({})
  mocks.getAdmission.mockResolvedValue({
    liveEnabled: false,
    brokerConnected: true,
    report: { consecutive_days: 14, days: [] },
  })
}

describe('V2-3D AutopilotHub Pro', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    resetReachabilityState()
    vi.resetAllMocks()
    seedHappyMocks()
  })

  it('PortfolioMatrixCard hydrates arena strategy metrics, guards empty rebalance, preserves missing_vol active flag, and passes live repo quotes with Chinese skip labels', async () => {
    const wrapper = mount(PortfolioMatrixCard, { props: { book: 'SIM' } })
    await flushPromises()

    expect(wrapper.text()).toContain('层A · 核心多因子')
    expect(wrapper.text()).toContain('黄金ETF')

    // First rebalance uses real arena hydrated strategy metrics
    const rebalanceBtn = wrapper.findAll('button').find((b) => b.text().includes('周度重配'))
    expect(rebalanceBtn?.attributes('disabled')).toBeUndefined()
    await rebalanceBtn!.trigger('click')
    await flushPromises()

    expect(mocks.rebalanceMatrixWeights).toHaveBeenCalledTimes(1)
    expect(mocks.rebalanceMatrixWeights.mock.calls[0]?.[0].strategies).toEqual([
      expect.objectContaining({
        strategy_id: 'mf_core',
        active: true,
        annualized_vol: 0.12,
        calmar_60d: 1.6,
      }),
    ])
    expect(wrapper.text()).toContain('封顶35%')

    // Second rebalance preserves active: true for temporarily vol-missing strategy (excludedReason !== 'inactive')
    await rebalanceBtn!.trigger('click')
    await flushPromises()
    expect(mocks.rebalanceMatrixWeights).toHaveBeenCalledTimes(2)
    expect(mocks.rebalanceMatrixWeights.mock.calls[1]?.[0].strategies).toEqual(
      expect.arrayContaining([
        expect.objectContaining({ strategy_id: 'sat_vol_missing', active: true }),
      ]),
    )

    // Cash repo dry-run fetches live 204001.SH & 131810.SZ quotes and passes gc001_rate_pct / r001_rate_pct
    const t0Tab = wrapper.findAll('[role="tab"]').find((b) => b.text().includes('底仓 T+0'))
    await t0Tab!.trigger('click')
    const repoBtn = wrapper.findAll('button').find((b) => b.text().includes('逆回购干跑'))
    await repoBtn!.trigger('click')
    await flushPromises()
    expect(mocks.getQuote).toHaveBeenCalledWith('204001.SH')
    expect(mocks.getQuote).toHaveBeenCalledWith('131810.SZ')
    expect(mocks.previewCashRepoPlan).toHaveBeenCalledWith({
      account: 'SIM',
      quotes: { gc001_rate_pct: 2.65, r001_rate_pct: 2.55 },
    })
    expect(wrapper.text()).toContain('204001.SH')

    // Localized Chinese skipped_reason instead of raw snake_case English
    mocks.previewCashRepoPlan.mockResolvedValueOnce({
      trade_date: '2026-12-24',
      dry_run: true,
      skipped_reason: 'outside_repo_window',
      deployable_cash: 120_000,
      interest_days: 3,
      legs: [],
    })
    await repoBtn!.trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('当前不在 14:52–15:25 尾盘国债逆回购窗口内')
    expect(wrapper.text()).not.toContain('outside_repo_window')
  })

  it('PortfolioMatrixCard disables weekly rebalance and never POSTs empty strategies when no metrics exist', async () => {
    mocks.getArenaLeaderboard.mockResolvedValue({ asOf: '', requiredDays: 20, paperDays: 0, entries: [] })
    const wrapper = mount(PortfolioMatrixCard, { props: { book: 'SIM' } })
    await flushPromises()

    const rebalanceBtn = wrapper.findAll('button').find((b) => b.text().includes('周度重配'))
    expect(rebalanceBtn?.attributes('disabled')).toBeDefined()
    expect(mocks.rebalanceMatrixWeights).not.toHaveBeenCalled()
  })

  it('ExtremePlaybooksCard renders all 6 playbooks with armed/triggered badges and settles offline cleanly', async () => {
    const wrapper = mount(ExtremePlaybooksCard, { props: { book: 'SIM' } })
    await flushPromises()

    expect(wrapper.text()).toContain('PB1')
    expect(wrapper.text()).toContain('PB4')
    expect(wrapper.text()).toContain('PB6')
    expect(wrapper.text()).toContain('已触发')
    expect(wrapper.text()).toContain('警戒布防')
    expect(wrapper.text()).toContain('600519.SH')

    resetReachabilityState()
    mocks.fetchPlaybooks.mockRejectedValue(new TypeError('Failed to fetch'))
    const offWrapper = mount(ExtremePlaybooksCard, { props: { book: 'SIM' } })
    await flushPromises()
    expect(offWrapper.find('.nt-offline-state').exists()).toBe(true)
    expect(offWrapper.text()).toContain('离线')
  })

  it('counts and filters full lifecycle enums across both views without changing the API values', async () => {
    const seed = await mocks.fetchStrategyLifecycle()
    const strategies = Array.from({ length: 6 }, (_, i) => {
      const stage = i < 4 ? 'S0_Incubate' : 'S2_ShadowArchive'
      return { ...seed.strategies[0], strategy: 'strategy' + i, currentStage: stage, nextStage: stage }
    })
    mocks.fetchStrategyLifecycle.mockResolvedValue({ ...seed, strategies })
    const wrapper = mount(StrategyLifecycleCard)
    await flushPromises()
    const nodes = wrapper.findAll('.lc__node')
    expect(nodes.map((n) => n.get('.lc__count').text())).toEqual(['4', '0', '2', '0', '0', '0', '0'])
    expect(wrapper.text()).not.toContain('_Incubate')
    expect(wrapper.text()).not.toContain('_ShadowArchive')
    await nodes[0]!.trigger('click')
    expect(wrapper.findAll('.lc__row')).toHaveLength(4)
    await nodes[2]!.trigger('click')
    expect(wrapper.findAll('.lc__row')).toHaveLength(2)
    await wrapper.findAll('[role="tab"]').find((b) => b.text().includes('并行对比表'))!.trigger('click')
    expect(wrapper.findAll('tbody tr')).toHaveLength(2)
    await nodes[2]!.trigger('click')
    expect(wrapper.findAll('tbody tr')).toHaveLength(6)
    wrapper.unmount()
  })

  it('uses the selected status in empty plans and exit rules, and dates historical order reasons', async () => {
    mocks.listOrders.mockResolvedValue([{ id: 'h1', symbol: '600519.SH', side: 'buy', status: 'rejected',
      reason: '当前模式 L0 不允许下单', createdAt: '2026-12-25T10:12:13+08:00' }])
    const wrapper = mount(AutopilotHubView)
    await flushPromises()
    await wrapper.findAll('.ap-tabs [role="tab"]').find((b) => b.text().includes('条件单与退出'))!.trigger('click')
    await flushPromises()
    const plans = wrapper.get('section[aria-label="条件单"]')
    for (const label of ['已撤权', '待触发']) {
      await plans.findAll('[role="tab"]').find((b) => b.text().includes(label))!.trigger('click')
      expect(plans.get('.card-blank').text()).toContain(label)
    }
    for (const label of ['生效', '已触发', '已撤销']) {
      await wrapper.get('[aria-label="卖出条件状态过滤"]').findAll('button').find((b) => b.text().includes(label))!.trigger('click')
      expect(wrapper.get('.exit-card__blank').text()).toContain(label)
    }
    expect(wrapper.get('.reason').text()).toContain('当时模式 L0')
    expect(wrapper.get('.reason').text()).toContain('2026-12-25 10:12:13')
    wrapper.unmount()
  })

  it('StrategyLifecycleCard displays S0->S6 pipeline, filters by stage, and expands gate details', async () => {
    const wrapper = mount(StrategyLifecycleCard)
    await flushPromises()

    for (const s of ['S0', 'S1', 'S2', 'S3', 'S4', 'S5', 'S6']) {
      expect(wrapper.text()).toContain(s)
    }
    expect(wrapper.text()).toContain('core_multifactor_v2')
    expect(wrapper.text()).toContain('DDG-DA重训')

    const s3Btn = wrapper.findAll('.lc__node').find((b) => b.text().includes('S3'))
    await s3Btn!.trigger('click')
    expect(wrapper.text()).toContain('leader_relay_short')
    expect(wrapper.text()).not.toContain('core_multifactor_v2')
  })

  it('AutoRiskChain reads R14 riskParams thresholds, uses neutral badge when hits missing, and shows R14 speed counters + R01-R17 catalog', async () => {
    const wrapper = mount(AutoRiskChain, {
      props: {
        limits: [
          { key: 'risk.cancel_ratio', name: '撤单率', unit: '%', limit: 0.35, used: 0.32, ratio: 0.91, note: 'R14 撤单率' },
          { key: 'risk.max_orders_per_sec', name: '每秒下单', unit: '笔每秒', limit: 10, used: 2, ratio: 0.2, note: 'R14 秒速' },
          { key: 'risk.max_orders_per_day', name: '当日下单', unit: '笔', limit: 2000, used: 18, ratio: 0.009, note: 'R14 日单' },
        ],
        limitsReady: true,
        rejects: [],
        rejectsReady: false,
        trend: null,
        pending: { count: 0, addValue: 0, used: null, limit: null, after: null, ratioAfter: null, partial: false },
        crisisTier: 2,
        riskParams: {
          max_cancel_ratio: '0.35',
          min_order_rest_sec: '5',
          max_minute_participation: '0.04',
          max_orders_per_sec: '10',
          max_orders_per_day: '2000',
        },
      },
    })

    // Missing hits -> neutral badge (NEVER success green!)
    const r14Card = wrapper.findAll('.guard')[0]
    expect(r14Card.find('.nt-badge--neutral').exists()).toBe(true)
    expect(r14Card.find('.nt-badge--success').exists()).toBe(false)

    // Configured thresholds & speed counters from riskParams + limits
    expect(wrapper.text()).toContain('撤单≤35%')
    expect(wrapper.text()).toContain('留存≥5s')
    expect(wrapper.text()).toContain('量比≤4%')
    expect(wrapper.text()).toContain('秒速 2/10')
    expect(wrapper.text()).toContain('日单 18/2000')
    expect(wrapper.text()).toContain('Lv2 收缩')

    const catalogTab = wrapper.findAll('[role="tab"]').find((b) => b.text().includes('R01–R19'))
    await catalogTab!.trigger('click')
    expect(wrapper.findAll('.cat-row').length).toBe(19)
    await wrapper.findAll('.cat-row')[13]!.trigger('click')
    expect(wrapper.get('.rc-drawer').text()).toContain('规则说明（参考）')
    expect(wrapper.get('.rc-drawer').text()).toContain('账户限额')
    await wrapper.get('.rc-drawer').trigger('keydown', { key: 'Escape' })
    expect(wrapper.find('.rc-drawer').exists()).toBe(false)
    const onConfig = vi.fn()
    window.addEventListener('nt:open-config', onConfig, { once: true })
    const links = wrapper.findAll('.nt-card-head__actions .nd-link')
    await links[0]!.trigger('click')
    expect(onConfig.mock.calls[0]?.[0].detail.category).toBe('risk')
    await links[1]!.trigger('click')
    expect(wrapper.emitted('open-panel')).toEqual([['risk-report']])
    wrapper.unmount()
  })

  it('AutoExitRules immediately settles offline without hanging on loading or showing 0', async () => {
    mocks.listExitRules.mockRejectedValue(new TypeError('Failed to fetch'))
    const wrapper = mount(AutoExitRules)
    await flushPromises()

    expect(wrapper.find('.nt-offline-state').exists()).toBe(true)
    expect(wrapper.text()).not.toContain('读取中')
    expect(wrapper.text()).toContain('生效 —')
  })

  it('AutopilotHubView preserves offline reachability without poisoning, reloads on book switch, and enforces KillSwitch / LIVE L2+L3 gates without split-brain', async () => {
    // 1. Offline reachability must NOT be poisoned back to online by store refreshers
    const netErr = new TypeError('Failed to fetch')
    mocks.listPlans.mockRejectedValue(netErr)
    mocks.listCandidates.mockRejectedValue(netErr)
    mocks.getChannelStatus.mockRejectedValue(netErr)
    mocks.getMissFunnel.mockRejectedValue(netErr)
    mocks.listIntents.mockRejectedValue(netErr)
    mocks.listOrders.mockRejectedValue(netErr)
    mocks.getRiskLimits.mockRejectedValue(netErr)
    mocks.getRejectTrend.mockRejectedValue(netErr)
    mocks.getRejectRecords.mockRejectedValue(netErr)
    mocks.fetchPortfolioMatrix.mockRejectedValue(netErr)
    mocks.fetchEtfRotation.mockRejectedValue(netErr)
    mocks.fetchIntradayT0.mockRejectedValue(netErr)
    mocks.getArenaLeaderboard.mockRejectedValue(netErr)
    mocks.fetchPlaybooks.mockRejectedValue(netErr)
    mocks.fetchStrategyLifecycle.mockRejectedValue(netErr)
    mocks.listExitRules.mockRejectedValue(netErr)

    const offWrapper = mount(AutopilotHubView)
    await flushPromises()
    const reach = useBackendReachability()
    expect(reach.isOffline.value).toBe(true)
    expect(mocks.accountRefresh).not.toHaveBeenCalled()
    offWrapper.unmount()

    // 2. Happy mount + L3 maturity lock + modal confirm on L3 upgrade + split-brain prevention + KillSwitch / LIVE L2&L3 gates
    resetReachabilityState()
    vi.resetAllMocks()
    seedHappyMocks()

    const wrapper = mount(AutopilotHubView)
    await flushPromises()
    const regime = useRegimeStore()
    const risk = useRiskStore()
    expect(regime.autonomyLevel).toBe('L2')

    // With paperDays = 14 (<20) and liveEnabled = false, L3 is locked even on SIM
    const l3LockedBtn = wrapper.findAll('.modes .mode').find((b) => b.text().includes('L3'))
    expect(l3LockedBtn?.attributes('disabled')).toBeDefined()

    // Unlock L3 once 20-day SIM admission gate is met
    accountState.paperDays = 20
    await flushPromises()
    const l3Btn = wrapper.findAll('.modes .mode').find((b) => b.text().includes('L3'))
    expect(l3Btn?.attributes('disabled')).toBeUndefined()

    // Clicking L3 opens explicit NtModal confirmation (does NOT switch immediately)
    mocks.setMode.mockRejectedValueOnce(new Error('live_admitted required'))
    await l3Btn!.trigger('click')
    await flushPromises()
    expect(mocks.setMode).not.toHaveBeenCalled()
    const confirmL3Btn = Array.from(document.body.querySelectorAll<HTMLButtonElement>('.nt-modal button')).find((b) =>
      b.textContent?.includes('确认切换至 L3'),
    )
    expect(confirmL3Btn).toBeTruthy()
    confirmL3Btn!.click()
    await flushPromises()
    // Risk rejection must NOT call regime.setAutonomyLevel (prevents split-brain)
    expect(mocks.updateAutonomyConfig).not.toHaveBeenCalled()
    expect(wrapper.text()).toContain('live_admitted required')

    // Happy L3 switch after confirmation calls risk.switchMode then regime.setAutonomyLevel
    mocks.setMode.mockResolvedValueOnce({})
    await l3Btn!.trigger('click')
    await flushPromises()
    const confirmL3Btn2 = Array.from(document.body.querySelectorAll<HTMLButtonElement>('.nt-modal button')).find((b) =>
      b.textContent?.includes('确认切换至 L3'),
    )
    confirmL3Btn2!.click()
    await flushPromises()
    expect(mocks.setMode).toHaveBeenCalledWith(expect.objectContaining({ mode: 'L3' }))
    expect(mocks.updateAutonomyConfig).toHaveBeenCalledWith(
      expect.objectContaining({ level: 'L3', actor: 'trader-ops' }),
    )

    // Book switch SIM -> LIVE with unmet gate triggers reload with LIVE book and locks BOTH L2 & L3
    accountState.paperDays = 14
    accountState.book = 'LIVE'
    await flushPromises()
    expect(mocks.listPlans).toHaveBeenLastCalledWith('LIVE')
    expect(mocks.getRiskLimits).toHaveBeenLastCalledWith('LIVE')
    const l2BtnLive = wrapper.findAll('.modes .mode').find((b) => b.text().includes('L2'))
    const l3BtnLive = wrapper.findAll('.modes .mode').find((b) => b.text().includes('L3'))
    expect(l2BtnLive?.attributes('disabled')).toBeDefined()
    expect(l3BtnLive?.attributes('disabled')).toBeDefined()

    // KillSwitch active locks L1, L2, and L3 (only L0 remains unlocked)
    risk.killActive = true
    await flushPromises()
    expect(wrapper.text()).toContain('急停锁 L0')
    const l0Btn = wrapper.findAll('.modes .mode').find((b) => b.text().includes('L0'))
    const l1Btn = wrapper.findAll('.modes .mode').find((b) => b.text().includes('L1'))
    expect(l0Btn?.attributes('disabled')).toBeUndefined()
    expect(l1Btn?.attributes('disabled')).toBeDefined()
    expect(l1Btn?.classes()).toContain('is-l3-locked')
    expect(l1Btn?.classes()).toContain('is-kill-locked')
    wrapper.unmount()
  })

  it('Wave 2: AutopilotHubView collapses offline child cards with zero dashed .nt-offline-state walls and zero ghost grids', async () => {
    const netErr = new TypeError('Failed to fetch')
    mocks.listPlans.mockRejectedValue(netErr)
    mocks.listCandidates.mockRejectedValue(netErr)
    mocks.getChannelStatus.mockRejectedValue(netErr)
    mocks.getMissFunnel.mockRejectedValue(netErr)
    mocks.listIntents.mockRejectedValue(netErr)
    mocks.listOrders.mockRejectedValue(netErr)
    mocks.getRiskLimits.mockRejectedValue(netErr)
    mocks.getRejectTrend.mockRejectedValue(netErr)
    mocks.getRejectRecords.mockRejectedValue(netErr)
    mocks.fetchPortfolioMatrix.mockRejectedValue(netErr)
    mocks.fetchEtfRotation.mockRejectedValue(netErr)
    mocks.fetchIntradayT0.mockRejectedValue(netErr)
    mocks.getArenaLeaderboard.mockRejectedValue(netErr)
    mocks.fetchPlaybooks.mockRejectedValue(netErr)
    mocks.fetchStrategyLifecycle.mockRejectedValue(netErr)
    mocks.listExitRules.mockRejectedValue(netErr)

    const wrapper = mount(AutopilotHubView)
    await flushPromises()

    // Single unified slim offline bar at top, ZERO redundant .nt-offline-state dashed walls inside hub
    expect(wrapper.findAll('.ap-offline-bar').length).toBe(1)
    expect(wrapper.findAll('.nt-offline-state').length).toBe(0)
    // Ghost grids inside PortfolioMatrix, ExtremePlaybooks, StrategyLifecycle are gated out when offline
    expect(wrapper.find('.pm__kpis').exists()).toBe(false)
    expect(wrapper.find('.pb__grid').exists()).toBe(false)
    expect(wrapper.find('.lc__pipe').exists()).toBe(false)
    wrapper.unmount()
  })

  it('Wave 2: AutoRiskChain suppresses hardcoded offline fallbacks and renders VaR/HHI + PB3 severe-anomaly micro-gauge', () => {
    // Offline / unverified: must NOT show hardcoded 40%/3s/5% or 60/40/20%
    const unverified = mount(AutoRiskChain, {
      props: {
        limits: [],
        limitsReady: false,
        rejects: [],
        rejectsReady: false,
        trend: null,
        pending: { count: 0, addValue: 0, used: null, limit: null, after: null, ratioAfter: null, partial: false },
        offline: false,
        riskParams: {},
      },
    })
    expect(unverified.text()).toContain('撤单≤—')
    expect(unverified.text()).toContain('留存≥—')
    expect(unverified.text()).toContain('量比≤—')
    expect(unverified.text()).not.toContain('60/40/20%')

    // Online with VaR/CVaR + HHI + PB3 severe anomaly headroom (<4% danger trim)
    const positions = [
      { symbol: '600000.SH', quantity: 1000, available: 1000, avgCost: 10, lastPrice: 10 },
      { symbol: '300750.SZ', quantity: 100, available: 0, avgCost: 200, lastPrice: 200 },
    ]
    const tailRisk = computePortfolioTailRisk(positions, 100_000, 0.03, { annualVol: 0.2 })
    const posture = {
      account: 'SIM',
      evaluatedAt: '2026-12-24T14:50:00+08:00',
      haltNewOpens: false,
      haltSatelliteBuys: false,
      activeCrisisTier: 1,
      crisisRecovering: false,
      effectivePosCap: 0.6,
      blockedBuySymbols: [],
      triggeredCount: 1,
      armedCount: 0,
      highestSeverity: 'critical',
      severe_anomaly_headroom: [
        { symbol: '300750.SZ', cum_return_10d_pct: 96.8, cum_return_30d_pct: 192.1, reg_next_up_headroom_pct: 3.2, trim_shares: 100 },
      ],
      playbooks: [],
      auditLogs: [],
    }
    const verified = mount(AutoRiskChain, {
      props: {
        limits: [],
        limitsReady: true,
        rejects: [],
        rejectsReady: true,
        trend: null,
        pending: { count: 0, addValue: 0, used: null, limit: null, after: null, ratioAfter: null, partial: false },
        playbookPosture: posture as never,
        tailRisk,
        dailyLossLimit: 0.03,
      },
    })
    expect(verified.text()).toContain('VaR/CVaR')
    expect(verified.text()).toContain('50% 减半触发')
    expect(verified.text()).toContain('300750.SZ')
    expect(verified.text()).toContain('余 3.2%')
  })

  it('Wave 2: ExtremePlaybooksCard surfaces per-holding PB3 severe-anomaly headroom bars', async () => {
    mocks.fetchPlaybooks.mockResolvedValueOnce({
      account: 'SIM',
      evaluatedAt: '2026-12-24T14:50:00+08:00',
      haltNewOpens: false,
      haltSatelliteBuys: false,
      activeCrisisTier: 0,
      crisisRecovering: false,
      effectivePosCap: 1,
      blockedBuySymbols: [],
      triggeredCount: 1,
      armedCount: 0,
      highestSeverity: 'critical',
      severe_anomaly_headroom: [
        { symbol: '300750.SZ', cum_return_10d_pct: 97.1, cum_return_30d_pct: 196.4, reg_next_up_headroom_pct: 2.9, trim_shares: 200 },
        { symbol: '600519.SH', cum_return_10d_pct: 93.0, cum_return_30d_pct: 150.0, reg_next_up_headroom_pct: 7.0, trim_shares: 0 },
      ],
      playbooks: [],
      auditLogs: [],
    })
    const wrapper = mount(ExtremePlaybooksCard, { props: { book: 'SIM' } })
    await flushPromises()
    expect(wrapper.find('.pb__headroom').exists()).toBe(true)
    expect(wrapper.text()).toContain('尾盘减半 200股')
    expect(wrapper.text()).toContain('余 2.9%')
    expect(wrapper.text()).toContain('余 7.0%')
  })

  it('Wave 2: AutoStress provides interactive slider, regime presets, pending toggle, T+1 tail loss, and VaR comparison', async () => {
    const positions = [
      { symbol: '600000.SH', quantity: 1000, available: 1000, avgCost: 10, lastPrice: 10 },
      { symbol: '300750.SZ', quantity: 100, available: 0, avgCost: 200, lastPrice: 200 },
    ]
    const stress = buildStress(positions, 100_000, 0.05)
    const wrapper = mount(AutoStress, {
      props: {
        stress,
        positions,
        equity: 100_000,
        dailyLossLimit: 0.05,
        positionsOk: true,
        pendingBuyNotional: 20_000,
        pendingBuyCount: 2,
        tailRisk: null,
      },
    })

    // Slider & presets render
    expect(wrapper.find('input.nt-slider').exists()).toBe(true)
    expect(wrapper.text()).toContain('含在途买单与L2条件单')
    // Unavailable VaR must display —
    expect(wrapper.find('.st__var-strip').text()).toContain('—')

    // Click T+1 preset -> triggers 36% frozen tail on 300750.SZ and breaches 5% R15
    const t1Preset = wrapper.findAll('.st__preset').find((b) => b.text().includes('T+1锁仓连跌停'))
    await t1Preset!.trigger('click')
    expect(wrapper.text()).toContain('触及 R15')
    expect(wrapper.text()).toContain('36%')

    // Toggle includePending checkbox
    const cb = wrapper.find('.st__toggle input[type="checkbox"]')
    await cb.setValue(true)
    expect((cb.element as HTMLInputElement).checked).toBe(true)
  })

  it('Wave 2: AutopilotHubView supports conditional plan status filters and order list expand toggle', async () => {
    const mkPlan = (id: string, symbol: string, state: string, mode: string) => ({
      plan: {
        version: 1,
        plan_id: id,
        revision: 1,
        snapshot_id: 's1',
        signal_id: 1,
        account_type: 'SIM',
        account_id: 'default',
        symbol,
        side: 'buy',
        price_origin: 'rules',
        entry_low: 9.8,
        entry_high: 10.2,
        limit_price: 10.2,
        stop_loss: 9.2,
        take_profit: 11.5,
        max_notional: 50_000,
        valid_from: '2026-12-24T09:30:00+08:00',
        valid_until: '2026-12-25T15:00:00+08:00',
        execution_day: '2026-12-24',
        summary: 'rule plan',
        invalidation: [],
      },
      snapshot: {
        version: 1,
        snapshot_id: 's1',
        config_revision: 1,
        strategy_revision: 1,
        account_generation: 1,
        formed_at: '',
        source_time: '',
        evidence: [],
        counter_evidence: [],
        unknowns: [],
        reason: '',
      },
      state,
      mode,
      operator: 'trader-ops',
      reason: '',
    })

    mocks.listPlans.mockResolvedValue([
      mkPlan('P-ACT-1', '600000.SH', 'armed', 'sim_auto'),
      mkPlan('P-REV-1', '000001.SZ', 'revoked', 'revoke'),
    ])
    mocks.listOrders.mockResolvedValue(
      Array.from({ length: 12 }, (_, i) => ({
        id: `ORD-${i + 1}`,
        account: 'SIM',
        symbol: '600000.SH',
        side: 'buy',
        status: 'filled',
        price: 10,
        volume: 100,
        filled: 100,
        reason: 'ok',
      })),
    )

    const wrapper = mount(AutopilotHubView)
    await flushPromises()

    // Switch to the progressive sub-tab '条件单与退出'
    const plansTab = wrapper.findAll('.ap-tabs [role="tab"]').find((b) => b.text().includes('条件单与退出'))
    expect(plansTab).toBeTruthy()
    await plansTab!.trigger('click')
    await flushPromises()

    // Recent orders shows 10 rows initially and expands to 12 on click
    const orderCard = wrapper.find('section[aria-label="委托与执行意图"]')
    expect(orderCard.findAll('tbody tr').length).toBe(10)
    const expandOrdersBtn = orderCard.findAll('button').find((b) => b.text().includes('展开全部 12 条'))
    await expandOrdersBtn!.trigger('click')
    expect(orderCard.findAll('tbody tr').length).toBe(12)

    // Conditional plans filter: 全部 (2) -> 待触发 (1) -> 已撤权 (1), with Chinese status labels (no raw English enums)
    const planCard = wrapper.find('section[aria-label="条件单"]')
    expect(planCard.findAll('tbody tr').length).toBe(2)
    expect(planCard.text()).toContain('已布防 · SIM 自动')
    expect(planCard.text()).not.toContain('armed · sim_auto')
    const activeTab = planCard.findAll('[role="tab"]').find((b) => b.text().includes('待触发'))
    await activeTab!.trigger('click')
    expect(planCard.findAll('tbody tr').length).toBe(1)
    expect(planCard.text()).toContain('P-ACT-1')
    expect(planCard.text()).not.toContain('P-REV-1')

    const revokedTab = planCard.findAll('[role="tab"]').find((b) => b.text().includes('已撤权'))
    await revokedTab!.trigger('click')
    expect(planCard.findAll('tbody tr').length).toBe(1)
    expect(planCard.text()).toContain('P-REV-1')
    wrapper.unmount()
  })

  it('Wave 2 Track D: AutopilotHubView routes plan authorization through fail-closed W3c NtPreflightChecklist + Owner RBAC + HITL modal + HaltNewOpens telemetry + 20-day neutral grid', async () => {
    accountState.paperDays = null
    accountState.openHalted = true
    mocks.getAdmission.mockResolvedValue({
      liveEnabled: false,
      brokerConnected: true,
      report: null,
    })
    mocks.listHitlPending.mockResolvedValue([
      {
        id: 'HITL-1',
        signalId: '101',
        shadowDecisionId: null,
        clientOrderId: 'co-1',
        account: 'SIM',
        symbol: '600519.SH',
        side: 'buy',
        price: 1500,
        originalVolume: 100,
        decidedVolume: null,
        strategy: 'core',
        autonomyLevel: 'L2',
        status: 'pending',
        triggers: [{ code: 'G1', name: '大额单', detail: '>10万', value: 150000, threshold: 100000 }],
        createdAt: '2026-12-24T10:00:00+08:00',
        expiresAt: '2026-12-24T10:03:00+08:00',
        remainingSeconds: 120,
        decidedBy: '',
        decisionAction: '',
        reasonCode: '',
        note: '',
        decidedAt: null,
      },
    ])
    const draftPlan = {
      plan: {
        version: 1,
        plan_id: 'P-DRAFT-1',
        revision: 1,
        snapshot_id: 's1',
        signal_id: 1,
        account_type: 'SIM',
        account_id: 'default',
        symbol: '600000.SH',
        side: 'buy',
        price_origin: 'rules',
        entry_low: 9.8,
        entry_high: 10.2,
        limit_price: 10.2,
        stop_loss: 9.2,
        take_profit: 11.5,
        max_notional: 50_000,
        valid_from: '2026-12-24T09:30:00+08:00',
        valid_until: '2026-12-25T15:00:00+08:00',
        execution_day: '2026-12-24',
        summary: 'rule plan',
        invalidation: [],
      },
      snapshot: {
        version: 1,
        snapshot_id: 's1',
        config_revision: 1,
        strategy_revision: 1,
        account_generation: 1,
        formed_at: '',
        source_time: '',
        evidence: [],
        counter_evidence: [],
        unknowns: [],
        reason: '',
      },
      state: 'draft',
      mode: 'sim_confirm',
      operator: '',
      reason: '',
    }
    mocks.listPlans.mockResolvedValue([draftPlan])

    const wrapper = mount(AutopilotHubView)
    await flushPromises()

    // 1. paperDays === null -> 20 neutral dots and — percentage (没取到 ≠ 0)
    expect(wrapper.findAll('.admit__dot').length).toBe(20)
    expect(wrapper.findAll('.admit__dot.is-neutral').length).toBe(20)
    expect(wrapper.text()).toContain('暂停新开 · 持仓续管')

    // 2. Top-band '待裁决 1' opens inline HITL modal & decides ticket without Dock ejection
    const hitlBtn = wrapper.find('.ap-hitl-pill')
    expect(hitlBtn.text()).toContain('待裁决 1')
    await hitlBtn.trigger('click')
    await flushPromises()
    const approveBtn = Array.from(document.body.querySelectorAll<HTMLButtonElement>('.nt-modal button')).find((b) =>
      b.textContent?.trim() === '放行',
    )
    expect(approveBtn).toBeTruthy()
    approveBtn!.click()
    await flushPromises()
    expect(mocks.decideHitlTicket).toHaveBeenCalledWith(
      'HITL-1',
      expect.objectContaining({ action: 'approve', actor: 'trader-ops' }),
    )
    // Close HITL modal
    const closeHitl = Array.from(document.body.querySelectorAll<HTMLButtonElement>('.nt-modal button')).find((b) =>
      b.textContent?.trim() === '关闭',
    )
    closeHitl?.click()
    await flushPromises()

    // 3. Switch to '条件单与退出' tab & verify W3c fail-closed preflight blocks when risk_engine is down
    const plansTab = wrapper.findAll('.ap-tabs [role="tab"]').find((b) => b.text().includes('条件单与退出'))
    await plansTab!.trigger('click')
    await flushPromises()

    mocks.getOpsReadiness.mockResolvedValueOnce({
      asOf: '',
      ready: false,
      gates: [
        { gate: 'risk_engine', state: 'down', why: '风控引擎离线' },
        { gate: 'risk_config', state: 'ok' },
        { gate: 'risk_killswitch', state: 'ok' },
      ],
      blockers: [],
    })
    const authBtn = wrapper.find('section[aria-label="条件单"]').findAll('button').find((b) => b.text().trim() === '授权')
    await authBtn!.trigger('click')
    await flushPromises()
    const confirmAuth = Array.from(document.body.querySelectorAll<HTMLButtonElement>('.nt-modal button')).find((b) =>
      b.textContent?.includes('确认授权'),
    )
    expect(confirmAuth?.disabled).toBe(true)
    expect(mocks.authorizePlan).not.toHaveBeenCalled()

    // Re-open with all blocking gates ok -> confirm unlocks and calls authorizePlan
    mocks.getOpsReadiness.mockResolvedValueOnce({
      asOf: '',
      ready: true,
      gates: [
        { gate: 'risk_engine', state: 'ok' },
        { gate: 'risk_config', state: 'ok' },
        { gate: 'risk_killswitch', state: 'ok' },
      ],
      blockers: [],
    })
    await authBtn!.trigger('click')
    await flushPromises()
    const confirmAuth2 = Array.from(document.body.querySelectorAll<HTMLButtonElement>('.nt-modal button')).find((b) =>
      b.textContent?.includes('确认授权'),
    )
    expect(confirmAuth2?.disabled).toBe(false)
    confirmAuth2!.click()
    await flushPromises()
    expect(mocks.authorizePlan).toHaveBeenCalledWith(draftPlan, 'sim_auto', 'trader-ops')

    // 4. Blacklist add/remove uses real /api/strategy/blacklist
    const blInput = wrapper.find('section[aria-label="标的黑名单与禁买遥测"] input')
    await blInput.setValue('ABC')
    expect(blInput.attributes('aria-invalid')).toBe('true')
    expect(wrapper.get('.ap-bl__form [role="alert"]').text()).toContain('六位代码')
    expect(wrapper.get('.ap-bl__form button').attributes('disabled')).toBeDefined()
    await wrapper.get('.ap-bl__form').trigger('submit')
    expect(mocks.addBlacklist).not.toHaveBeenCalled()
    await blInput.setValue('600519.SH')
    await wrapper.find('section[aria-label="标的黑名单与禁买遥测"] form').trigger('submit')
    await flushPromises()
    expect(mocks.addBlacklist).toHaveBeenCalledWith(expect.objectContaining({ symbol: '600519.SH' }))
    wrapper.unmount()
  })

  it('Wave 2 Track D: AutoRiskChain renders real R18 HHI (0.15/0.25) + R19 CVaR bars, ALL PB3 rows, R04/R09 tab, and inline drilldown drawer', async () => {
    const posture = {
      account: 'SIM',
      evaluatedAt: '2026-12-24T14:50:00+08:00',
      haltNewOpens: false,
      haltSatelliteBuys: false,
      activeCrisisTier: 0,
      crisisRecovering: false,
      effectivePosCap: 1,
      blockedBuySymbols: [],
      triggeredCount: 1,
      armedCount: 1,
      highestSeverity: 'critical',
      severeAnomalyHoldings: [
        { symbol: '300750.SZ', cumReturn10dPct: 97.1, cumReturn30dPct: 196.4, regNextUpHeadroomPct: 2.9, trimShares: 200, status: 'triggered' },
        { symbol: '600519.SH', cumReturn10dPct: 92.5, cumReturn30dPct: 155.0, regNextUpHeadroomPct: 7.5, trimShares: 0, status: 'armed' },
      ],
      playbooks: [],
      auditLogs: [],
    }
    const wrapper = mount(AutoRiskChain, {
      props: {
        limits: [
          { key: 'risk.max_stock_hhi', name: '个股集中度 HHI', unit: 'HHI', limit: 0.15, used: 0.12, ratio: 0.8, note: 'R18 个股 HHI' },
          { key: 'risk.max_sector_hhi', name: '板块集中度 HHI', unit: 'HHI', limit: 0.25, used: 0.22, ratio: 0.88, note: 'R18 板块 HHI' },
          { key: 'risk.max_portfolio_cvar', name: '组合日度 CVaR(95%)', unit: '%', limit: 0.025, used: 0.018, ratio: 0.72, note: 'R19 CVaR' },
        ],
        limitsReady: true,
        rejects: [
          {
            clientOrderId: 'c1',
            accountType: 'SIM',
            symbol: '300750.SZ',
            side: 'buy',
            source: 'auto',
            operator: 'sys',
            price: 200,
            volumeReq: 200,
            volumeFinal: 0,
            rule: 'R18',
            ruleName: '组合集中度 HHI',
            reason: '个股 HHI 超 0.15',
            latencyUs: 120,
            createdAt: '2026-12-24T10:15:00+08:00',
          },
        ],
        rejectsReady: true,
        trend: null,
        pending: { count: 0, addValue: 0, used: null, limit: null, after: null, ratioAfter: null, partial: false },
        playbookPosture: posture,
        positions: [{ symbol: '300750.SZ', quantity: 100, available: 100, avgCost: 190, lastPrice: 200 }],
        equity: 100_000,
        sectorMap: { '300750.SZ': '新能源' },
      },
    })

    // Real backend limits 0.15 / 0.25 / 2.50%
    expect(wrapper.text()).toContain('0.12 / 0.15')
    expect(wrapper.text()).toContain('0.22 / 0.25')
    expect(wrapper.text()).toContain('1.80% / 2.50%')
    // BOTH PB3 rows rendered (not just list[0])
    expect(wrapper.findAll('.pb3-item').length).toBe(2)
    expect(wrapper.text()).toContain('300750.SZ')
    expect(wrapper.text()).toContain('600519.SH')

    // R04 & R09 tab renders price cage & sector exposure
    const cageTab = wrapper.findAll('[role="tab"]').find((b) => b.text().includes('R04'))
    await cageTab!.trigger('click')
    expect(wrapper.text()).toContain('±2%')
    expect(wrapper.text()).toContain('新能源')

    // Clickable inline rule drilldown drawer (no Dock ejection)
    const r18Meter = wrapper.findAll('.hhi-meter')[0]
    await r18Meter!.trigger('click')
    expect(wrapper.find('.rc-drawer').exists()).toBe(true)
    expect(wrapper.find('.rc-drawer').text()).toContain('个股 HHI 超 0.15')
  })

  it('Wave 2 Track D: AutoExitRules enforces LIVE read-only banner and SIM T+1 / 14:57 confirmation modal', async () => {
    accountState.book = 'LIVE'
    const liveW = mount(AutoExitRules)
    await flushPromises()
    expect(liveW.text()).toContain('M08 R01–R19 风控链')
    expect(liveW.text()).toContain('PB1–PB6 极端处置剧本')
    expect(liveW.find('.exit-form').exists()).toBe(false)
    liveW.unmount()

    accountState.book = 'SIM'
    accountState.positions = [{ symbol: '600000.SH', quantity: 300, available: 100, avgCost: 10, lastPrice: 10.5 }]
    const simW = mount(AutoExitRules)
    await flushPromises()
    const submitBtn = simW.findAll('button').find((b) => b.text().trim() === '挂上')
    await submitBtn!.trigger('click')
    await flushPromises()
    expect(document.body.textContent ?? '').toContain('今买次日可卖')
    expect(document.body.textContent ?? '').toContain('14:57')
    const confirmBtn = Array.from(document.body.querySelectorAll<HTMLButtonElement>('.nt-modal button')).find((b) =>
      b.textContent?.includes('确认挂上'),
    )
    confirmBtn!.click()
    await flushPromises()
    expect(mocks.createExitRule).toHaveBeenCalledTimes(1)
    simW.unmount()
  })

  it('Wave 2 Track D: AutoStress keeps stable 4-card KPI grid, locks slider on structural presets, shows sector breakdown, and links to AutoExitRules', async () => {
    const positions = [
      { symbol: '600000.SH', quantity: 1000, available: 1000, avgCost: 10, lastPrice: 10 },
      { symbol: '300750.SZ', quantity: 100, available: 0, avgCost: 200, lastPrice: 200 },
    ]
    const stress = buildStress(positions, 100_000, 0.05)
    const wrapper = mount(AutoStress, {
      props: {
        stress,
        positions,
        equity: 100_000,
        dailyLossLimit: 0.05,
        positionsOk: true,
        sectorMap: { '600000.SH': '银行', '300750.SZ': '新能源' },
      },
    })
    expect(wrapper.findAll('.st__kpi').length).toBe(4)

    // Click T+1 structural preset -> still 4 KPI cards AND slider is locked
    const t1Preset = wrapper.findAll('.st__preset').find((b) => b.text().includes('T+1锁仓连跌停'))
    await t1Preset!.trigger('click')
    expect(wrapper.findAll('.st__kpi').length).toBe(4)
    expect(wrapper.find('input.nt-slider').attributes('disabled')).toBeDefined()

    // Sector breakdown tab
    const secTab = wrapper.findAll('[role="tab"]').find((b) => b.text().includes('板块拆解'))
    await secTab!.trigger('click')
    expect(wrapper.text()).toContain('银行')
    expect(wrapper.text()).toContain('新能源')

    // Link to AutoExitRules emits open-exit-rules
    const linkBtn = wrapper.findAll('button').find((b) => b.text().includes('卖出条件'))
    await linkBtn!.trigger('click')
    expect(wrapper.emitted('open-exit-rules')).toBeTruthy()
  })

  it('Wave 2 Track D: StrategyLifecycleCard supports parallel comparison table and evaluateStrategyLifecycle() trigger', async () => {
    const wrapper = mount(StrategyLifecycleCard)
    await flushPromises()

    const tableTab = wrapper.findAll('[role="tab"]').find((b) => b.text().includes('并行对比表'))
    await tableTab!.trigger('click')
    expect(wrapper.find('.lc__tbl').exists()).toBe(true)

    const evalBtn = wrapper.findAll('.lc__tbl button').find((b) => b.text().includes('重新裁决'))
    await evalBtn!.trigger('click')
    await flushPromises()
    expect(mocks.evaluateStrategyLifecycle).toHaveBeenCalledTimes(1)
  })

  it('Wave 2 Track D: PortfolioMatrixCard bridges rebalance output to discrete A-share PortfolioPreview modal', async () => {
    accountState.positions = [{ symbol: '518880.SH', quantity: 1000, available: 500, avgCost: 5.5, lastPrice: 5.82 }]
    const wrapper = mount(PortfolioMatrixCard, { props: { book: 'SIM' } })
    await flushPromises()

    const simBtn = wrapper.findAll('button').find((b) => b.text().includes('整手 T+1 模拟'))
    await simBtn!.trigger('click')
    await flushPromises()
    expect(wrapper.emitted('simulate-preview')).toBeTruthy()
    expect(document.body.textContent ?? '').toContain('影子模拟 · 不下单')
    expect(wrapper.text()).toContain('总权益 / 预留比例')
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    await flushPromises()
    expect(document.body.textContent ?? '').not.toContain('影子模拟 · 不下单')
    wrapper.unmount()
  })

  it('改句、翻译失败及无效 JSON 均禁止试扫，手改后须明确采用', async () => {
    const w = mount(RuleScreen)
    await w.findAll('.rs__preset')[1]!.trigger('click')
    const json = w.get<HTMLTextAreaElement>('.rs__code').element.value
    const scan = () => w.findAll('.rs__acts button').find(b => b.text() === '试扫')!
    await w.get('.rs__input').setValue('不匹配测试')
    expect(scan().attributes('disabled')).toBeDefined()
    await w.get('.rs__ask').trigger('submit')
    await w.get('.rs__full input').setValue(true)
    expect(w.get<HTMLTextAreaElement>('.rs__code').element.value).toBe('')
    for (const bad of ['{bad', '{}', JSON.stringify({ ...JSON.parse(json), filter: { op: 'and', args: [null] } })]) {
      await w.get('.rs__code').setValue(bad)
      expect(scan().attributes('disabled')).toBeDefined()
      await scan().trigger('click')
    }
    expect(mocks.tryRule).not.toHaveBeenCalled()
    await w.get('.rs__code').setValue(json)
    expect(scan().attributes('disabled')).toBeDefined()
    await w.get('.rs__acts button').trigger('click')
    await scan().trigger('click')
    await flushPromises()
    expect(mocks.tryRule).toHaveBeenCalledWith(json, [], true)
    await w.get('.rs__full input').setValue(false)
    expect(w.find('.rs__result').exists()).toBe(false)
    w.unmount()
  })

  it('Wave 2 Track D: RuleScreen translates locally without ad-hoc decision anchor and unifies onto .nt-terminal-card', async () => {
    const wrapper = mount(RuleScreen)
    expect(wrapper.find('.nt-terminal-card').exists()).toBe(true)

    await wrapper.find('input.rs__input').setValue('量比大于 3、换手率 5% 到 15% 的首板')
    await wrapper.find('form.rs__ask').trigger('submit')
    await flushPromises()
    expect(wrapper.text()).toContain('连板数 = 1')
    expect(wrapper.text()).toContain('量比 > 3')

    const tryBtn = wrapper.findAll('button').find((b) => b.text().trim() === '试扫')
    await tryBtn!.trigger('click')
    await flushPromises()
    expect(mocks.tryRule).toHaveBeenCalledTimes(1)
    expect(wrapper.text()).toContain('命中 1 只')
    wrapper.unmount()
  })
})
