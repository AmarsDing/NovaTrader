/**
 * NovaTrader V2 深度量化引擎 HTTP API 客户端。
 *
 * 严格遵循以下工程红线：
 * 1. 所有请求统一走 @/api/http（严禁裸 fetch），路由与 admin gateway（gate_v2_routes_test.go）100% 对齐；
 * 2. 严守「没取到 ≠ 0」数据纪律：所有数值指标与可空派生字段均归一化为 `number | null`（永不使用 `?? 0` 掩盖缺失），
 *    缺失布尔判断保留 `boolean | null`；
 * 3. 所有调用支持 `{ signal, timeoutMs }` 透传，便于与 @/utils/offline-guard 的 `withOfflineSettlement` 无缝配合。
 */
import { request } from '@/api/http'
import { asList, num, pick, type RawRecord } from '@/utils/format'

export interface DeepRequestOptions {
  signal?: AbortSignal
  timeoutMs?: number
}

/* ── 通用归一化辅助（零 0 回退） ──────────────────────────────────────────── */

function asRecord(value: unknown): RawRecord {
  return value && typeof value === 'object' && !Array.isArray(value) ? (value as RawRecord) : {}
}

function str(value: unknown): string {
  return typeof value === 'string' ? value : ''
}

function nullableBool(value: unknown): boolean | null {
  return typeof value === 'boolean' ? value : null
}

function strList(value: unknown): string[] {
  return Array.isArray(value) ? value.map((item) => String(item ?? '')).filter(Boolean) : []
}

function numList(value: unknown): number[] {
  if (!Array.isArray(value)) return []
  const out: number[] = []
  for (const item of value) {
    const n = num(item)
    if (n !== null) out.push(n)
  }
  return out
}

function numMap(value: unknown): Record<string, number | null> {
  const out: Record<string, number | null> = {}
  for (const [k, v] of Object.entries(asRecord(value))) {
    out[k] = num(v)
  }
  return out
}

/* ==========================================================================
   1. 市场微结构与集合竞价（/api/market/auction/board, /microstructure/:sym, /sector-roles）
   ========================================================================== */

export interface IntradayWindowTag {
  code: string
  name: string
  timeRange: string
  semantics: string
  riskBias: 'high_alpha' | 'trap_watch' | 'divergence' | 'defensive' | 'off_hours' | string
  windowIndex: number | null
}

export type CallAuctionClassification =
  | 'SuperExpectedWeakToStrong'
  | 'UnderperformingTrap'
  | 'FakeSpoofTrap'
  | 'Normal'
  | string

export interface CallAuctionItem {
  symbol: string
  name: string
  classification: CallAuctionClassification
  todayGap: number | null
  expectedGap: number | null
  gapSurprise: number | null
  withdrawTrapRatio: number | null
  bidDepthWithdrawRatio?: number | null
  askWithdrawRatio?: number | null
  gapDropPct?: number | null
  rampSlope: number | null
  explosionRatio: number | null
  weakToStrongScore?: number | null
  limitRatio?: number | null
  auctionAmount: number | null
  auctionTurnover: number | null
  auctionVolRatio: number | null
  auctionUnmatched: number | null
  prevSealType: string
  prevConsecutive: number | null
  prevTurnover: number | null
  limitUp: boolean
  trapFlags: string[]
  reasons: string[]
  degraded: boolean
  asOf: string
}

export interface CallAuctionBoardReport {
  tradeDate: string
  asOf: string
  found: boolean
  stale: boolean
  degraded: boolean
  window: IntradayWindowTag
  totalCount: number | null
  superExpectedCount: number | null
  underperformingTrapCount: number | null
  fakeSpoofTrapCount: number | null
  items: CallAuctionItem[]
}

export interface AuctionBoardQuery {
  date?: string
  top?: number
  asOf?: string
}

export interface OfiWobiMetrics {
  ofi: number | null
  rawOfi: number | null
  level1Ofi: number | null
  wobi: number | null
  top5Obi: number | null
  levelsUsed: number | null
  degraded: boolean
  source: string
  degradeReason: string
  available: boolean
}

export interface VpinMetrics {
  vpin: number | null
  percentileRank: number | null
  bucketVolume: number | null
  bucketCount: number | null
  windowBuckets: number | null
  series: number[]
  available: boolean
}

export interface FakeBreakoutSignal {
  detected: boolean
  confidence: number | null
  reasons: string[]
  newHigh: boolean
  degraded: boolean
  top5Obi: number | null
  cancelToTradeRatio: number | null
  vpinPercentile: number | null
}

export interface EwmaCusumMetrics {
  posCusum: number | null
  negCusum: number | null
  maxCusum: number | null
  zScore: number | null
  threshold: number | null
  driftDetected: boolean
  direction: 'up' | 'down' | 'none' | string
  samples: number | null
  available: boolean
}

export interface BocpdMetrics {
  changePointProb: number | null
  instantCpProb: number | null
  mapRunLength: number | null
  expectedRunLength: number | null
  probSeries: number[]
  samples: number | null
  available: boolean
}

export interface IntradayCapitalDivergence {
  available: boolean
  priceReturnPct: number | null
  vwap: number | null
  vwapSpreadPct: number | null
  cumOfiNorm: number | null
  divergenceScore: number | null
  bearishDivergence: boolean
  bullishDivergence: boolean
  blockImpulseFlow: number | null
  retailBaselineFlow: number | null
  blockRetailSpread: number | null
  atLimitUp: boolean
  sealDecayRate: number | null
  imminentBreakWarn: boolean
  reasons: string[]
}

export interface SymbolMicrostructureReport {
  symbol: string
  name: string
  found: boolean
  asOf: string
  stale: boolean
  barFreq: string
  barCount: number | null
  snapshotCount: number | null
  degraded: boolean
  degradeReasons: string[]
  window: IntradayWindowTag
  ofiWobi: OfiWobiMetrics
  vpin: VpinMetrics
  fakeBreakout: FakeBreakoutSignal
  capitalDivergence?: IntradayCapitalDivergence | null
  sealDecayRate?: number | null
  ewmaCusum: EwmaCusumMetrics
  bocpd: BocpdMetrics
}

export interface MicrostructureQuery {
  asOf?: string
  window?: string
}

export type SectorRoleKind = 'SpaceLeader' | 'TurnoverLeader' | 'CapacityCore' | 'Follower' | string

export interface SectorRoleMember {
  symbol: string
  name: string
  role: SectorRoleKind
  roleCn: string
  score: number | null
  pctChg: number | null
  amount: number | null
  floatMv: number | null
  turnoverRate: number | null
  consecutive: number | null
  upStatus: string
  oneWord: boolean
  contagionTe: number | null
  netContagionTe: number | null
  normalizedTe: number | null
  reasons: string[]
  warnings: string[]
}

export interface SectorRoleGroup {
  sectorCode: string
  sectorName: string
  spaceLeaderSymbol: string
  avgContagionTe: number | null
  memberCount: number | null
  upLimitRatio?: number | null
  amountShare?: number | null
  heatDelta?: number | null
  rankDelta?: number | null
  amountShareDelta?: number | null
  upLimitRatioDelta?: number | null
  rotationAccel?: number | null
  jaccardChurnRate?: number | null
  spaceLeaders: SectorRoleMember[]
  turnoverLeaders: SectorRoleMember[]
  capacityCores: SectorRoleMember[]
  followers: SectorRoleMember[]
  members: SectorRoleMember[]
}

export interface SectorRolesReport {
  tradeDate: string
  asOf: string
  found: boolean
  stale: boolean
  count: number | null
  jaccardChurnRate?: number | null
  avgJaccardChurn5d?: number | null
  rotationRegime?: string
  sectors: SectorRoleGroup[]
}

export interface SectorRolesQuery {
  view?: 'screener'
  date?: string
  sector?: string
  top?: number
  asOf?: string
}

function normalizeWindow(raw: unknown): IntradayWindowTag {
  const rec = asRecord(raw)
  return {
    code: str(pick(rec, 'code')),
    name: str(pick(rec, 'name')),
    timeRange: str(pick(rec, 'time_range', 'timeRange')),
    semantics: str(pick(rec, 'semantics')),
    riskBias: str(pick(rec, 'risk_bias', 'riskBias')),
    windowIndex: num(pick(rec, 'window_index', 'windowIndex')),
  }
}

function normalizeAuctionItem(raw: RawRecord): CallAuctionItem {
  return {
    symbol: str(pick(raw, 'symbol')),
    name: str(pick(raw, 'name')),
    classification: str(pick(raw, 'classification')),
    todayGap: num(pick(raw, 'today_gap', 'todayGap')),
    expectedGap: num(pick(raw, 'expected_gap', 'expectedGap')),
    gapSurprise: num(pick(raw, 'gap_surprise', 'gapSurprise')),
    withdrawTrapRatio: num(pick(raw, 'withdraw_trap_ratio', 'withdrawTrapRatio')),
    bidDepthWithdrawRatio: num(pick(raw, 'bid_depth_withdraw_ratio', 'bidDepthWithdrawRatio')),
    askWithdrawRatio: num(pick(raw, 'ask_withdraw_ratio', 'askWithdrawRatio')),
    gapDropPct: num(pick(raw, 'indicative_gap_drop', 'indicativeGapDrop', 'gap_drop_pct', 'gapDropPct')),
    rampSlope: num(pick(raw, 'ramp_slope', 'rampSlope')),
    explosionRatio: num(pick(raw, 'explosion_ratio', 'explosionRatio')),
    weakToStrongScore: num(pick(raw, 'weak_to_strong_score', 'weakToStrongScore')),
    limitRatio: num(pick(raw, 'limit_ratio', 'limitRatio')),
    auctionAmount: num(pick(raw, 'auction_amount', 'auctionAmount')),
    auctionTurnover: num(pick(raw, 'auction_turnover', 'auctionTurnover')),
    auctionVolRatio: num(pick(raw, 'auction_vol_ratio', 'auctionVolRatio')),
    auctionUnmatched: num(pick(raw, 'auction_unmatched', 'auctionUnmatched')),
    prevSealType: str(pick(raw, 'prev_seal_type', 'prevSealType')),
    prevConsecutive: num(pick(raw, 'prev_consecutive', 'prevConsecutive')),
    prevTurnover: num(pick(raw, 'prev_turnover', 'prevTurnover')),
    limitUp: Boolean(raw.limit_up ?? raw.limitUp),
    trapFlags: strList(raw.trap_flags ?? raw.trapFlags),
    reasons: strList(raw.reasons),
    degraded: Boolean(raw.degraded),
    asOf: str(pick(raw, 'as_of', 'asOf')),
  }
}

function normalizeSectorMember(raw: RawRecord): SectorRoleMember {
  return {
    symbol: str(pick(raw, 'symbol')),
    name: str(pick(raw, 'name')),
    role: str(pick(raw, 'role')),
    roleCn: str(pick(raw, 'role_cn', 'roleCn')),
    score: num(pick(raw, 'score')),
    pctChg: num(pick(raw, 'pct_chg', 'pctChg')),
    amount: num(pick(raw, 'amount')),
    floatMv: num(pick(raw, 'float_mv', 'floatMv')),
    turnoverRate: num(pick(raw, 'turnover_rate', 'turnoverRate')),
    consecutive: num(pick(raw, 'consecutive')),
    upStatus: str(pick(raw, 'up_status', 'upStatus')),
    oneWord: Boolean(raw.one_word ?? raw.oneWord),
    contagionTe: num(pick(raw, 'contagion_te', 'contagionTe')),
    netContagionTe: num(pick(raw, 'net_contagion_te', 'netContagionTe')),
    normalizedTe: num(pick(raw, 'normalized_te', 'normalizedTe')),
    reasons: strList(raw.reasons),
    warnings: strList(raw.warnings),
  }
}

/** 获取 09:15–09:29 集合竞价博弈看板（按 GapSurprise 降序，带撤单诱多与不及预期陷阱标记）。 */
export async function fetchAuctionBoard(
  query: AuctionBoardQuery = {},
  opts: DeepRequestOptions = {},
): Promise<CallAuctionBoardReport> {
  const data = asRecord(
    await request('/api/market/auction/board', {
      query: {
        date: query.date || undefined,
        top: query.top,
        as_of: query.asOf || undefined,
      },
      signal: opts.signal,
      timeoutMs: opts.timeoutMs,
    }),
  )
  return {
    tradeDate: str(pick(data, 'trade_date', 'tradeDate')),
    asOf: str(pick(data, 'as_of', 'asOf')),
    found: Boolean(data.found),
    stale: Boolean(data.stale),
    degraded: Boolean(data.degraded),
    window: normalizeWindow(data.window),
    totalCount: num(pick(data, 'total_count', 'totalCount')),
    superExpectedCount: num(pick(data, 'super_expected_count', 'superExpectedCount')),
    underperformingTrapCount: num(pick(data, 'underperforming_trap_count', 'underperformingTrapCount')),
    fakeSpoofTrapCount: num(pick(data, 'fake_spoof_trap_count', 'fakeSpoofTrapCount')),
    items: asList<RawRecord>(data, 'items').map(normalizeAuctionItem),
  }
}

/** 获取单只标的的高频微结构套件（OFI/WOBI、VPIN、假突破指纹、EWMA-CUSUM、BOCPD、日内 7 窗）。 */
export async function fetchMicrostructure(
  symbol: string,
  query: MicrostructureQuery = {},
  opts: DeepRequestOptions = {},
): Promise<SymbolMicrostructureReport> {
  const cleanSymbol = symbol.trim()
  const data = asRecord(
    await request(`/api/market/microstructure/${encodeURIComponent(cleanSymbol)}`, {
      query: {
        as_of: query.asOf || undefined,
        window: query.window || undefined,
      },
      signal: opts.signal,
      timeoutMs: opts.timeoutMs,
    }),
  )
  const ofiRaw = asRecord(data.ofi_wobi ?? data.ofiWobi)
  const vpinRaw = asRecord(data.vpin)
  const fakeRaw = asRecord(data.fake_breakout ?? data.fakeBreakout)
  const capDivSrc = data.capital_divergence ?? data.capitalDivergence
  const capDivRaw = capDivSrc && typeof capDivSrc === 'object' && !Array.isArray(capDivSrc) ? (capDivSrc as RawRecord) : null
  const capitalDivergence: IntradayCapitalDivergence | null = capDivRaw
    ? {
        available: Boolean(capDivRaw.available),
        priceReturnPct: num(pick(capDivRaw, 'price_return_pct', 'priceReturnPct')),
        vwap: num(pick(capDivRaw, 'vwap')),
        vwapSpreadPct: num(pick(capDivRaw, 'vwap_spread_pct', 'vwapSpreadPct')),
        cumOfiNorm: num(pick(capDivRaw, 'cum_ofi_norm', 'cumOfiNorm')),
        divergenceScore: num(pick(capDivRaw, 'divergence_score', 'divergenceScore')),
        bearishDivergence: Boolean(capDivRaw.bearish_divergence ?? capDivRaw.bearishDivergence),
        bullishDivergence: Boolean(capDivRaw.bullish_divergence ?? capDivRaw.bullishDivergence),
        blockImpulseFlow: num(pick(capDivRaw, 'block_impulse_flow', 'blockImpulseFlow')),
        retailBaselineFlow: num(pick(capDivRaw, 'retail_baseline_flow', 'retailBaselineFlow')),
        blockRetailSpread: num(pick(capDivRaw, 'block_retail_spread', 'blockRetailSpread')),
        atLimitUp: Boolean(capDivRaw.at_limit_up ?? capDivRaw.atLimitUp),
        sealDecayRate: num(pick(capDivRaw, 'seal_decay_rate', 'sealDecayRate')),
        imminentBreakWarn: Boolean(capDivRaw.imminent_break_warn ?? capDivRaw.imminentBreakWarn),
        reasons: strList(capDivRaw.reasons),
      }
    : null
  const sealDecayRate = num(pick(data, 'seal_decay_rate', 'sealDecayRate')) ?? capitalDivergence?.sealDecayRate ?? null
  const cusumRaw = asRecord(data.ewma_cusum ?? data.ewmaCusum)
  const bocpdRaw = asRecord(data.bocpd)

  return {
    symbol: str(pick(data, 'symbol')) || cleanSymbol,
    name: str(pick(data, 'name')),
    found: Boolean(data.found),
    asOf: str(pick(data, 'as_of', 'asOf')),
    stale: Boolean(data.stale),
    barFreq: str(pick(data, 'bar_freq', 'barFreq')),
    barCount: num(pick(data, 'bar_count', 'barCount')),
    snapshotCount: num(pick(data, 'snapshot_count', 'snapshotCount')),
    degraded: Boolean(data.degraded),
    degradeReasons: strList(data.degrade_reasons ?? data.degradeReasons),
    window: normalizeWindow(data.window),
    ofiWobi: {
      ofi: num(pick(ofiRaw, 'ofi')),
      rawOfi: num(pick(ofiRaw, 'raw_ofi', 'rawOfi')),
      level1Ofi: num(pick(ofiRaw, 'level1_ofi', 'level1Ofi')),
      wobi: num(pick(ofiRaw, 'wobi')),
      top5Obi: num(pick(ofiRaw, 'top5_obi', 'top5Obi')),
      levelsUsed: num(pick(ofiRaw, 'levels_used', 'levelsUsed')),
      degraded: Boolean(ofiRaw.degraded),
      source: str(pick(ofiRaw, 'source')),
      degradeReason: str(pick(ofiRaw, 'degrade_reason', 'degradeReason')),
      available: Boolean(ofiRaw.available),
    },
    vpin: {
      vpin: num(pick(vpinRaw, 'vpin')),
      percentileRank: num(pick(vpinRaw, 'percentile_rank', 'percentileRank')),
      bucketVolume: num(pick(vpinRaw, 'bucket_volume', 'bucketVolume')),
      bucketCount: num(pick(vpinRaw, 'bucket_count', 'bucketCount')),
      windowBuckets: num(pick(vpinRaw, 'window_buckets', 'windowBuckets')),
      series: numList(vpinRaw.series),
      available: Boolean(vpinRaw.available),
    },
    fakeBreakout: {
      detected: Boolean(fakeRaw.detected),
      confidence: num(pick(fakeRaw, 'confidence')),
      reasons: strList(fakeRaw.reasons),
      newHigh: Boolean(fakeRaw.new_high ?? fakeRaw.newHigh),
      degraded: Boolean(fakeRaw.degraded),
      top5Obi: num(pick(fakeRaw, 'top5_obi', 'top5Obi')),
      cancelToTradeRatio: num(pick(fakeRaw, 'cancel_to_trade_ratio', 'cancelToTradeRatio')),
      vpinPercentile: num(pick(fakeRaw, 'vpin_percentile', 'vpinPercentile')),
    },
    capitalDivergence,
    sealDecayRate,
    ewmaCusum: {
      posCusum: num(pick(cusumRaw, 'pos_cusum', 'posCusum')),
      negCusum: num(pick(cusumRaw, 'neg_cusum', 'negCusum')),
      maxCusum: num(pick(cusumRaw, 'max_cusum', 'maxCusum')),
      zScore: num(pick(cusumRaw, 'z_score', 'zScore')),
      threshold: num(pick(cusumRaw, 'threshold')),
      driftDetected: Boolean(cusumRaw.drift_detected ?? cusumRaw.driftDetected),
      direction: str(pick(cusumRaw, 'direction')) || 'none',
      samples: num(pick(cusumRaw, 'samples')),
      available: Boolean(cusumRaw.available),
    },
    bocpd: {
      changePointProb: num(pick(bocpdRaw, 'change_point_prob', 'changePointProb')),
      instantCpProb: num(pick(bocpdRaw, 'instant_cp_prob', 'instantCpProb')),
      mapRunLength: num(pick(bocpdRaw, 'map_run_length', 'mapRunLength')),
      expectedRunLength: num(pick(bocpdRaw, 'expected_run_length', 'expectedRunLength')),
      probSeries: numList(bocpdRaw.prob_series ?? bocpdRaw.probSeries),
      samples: num(pick(bocpdRaw, 'samples')),
      available: Boolean(bocpdRaw.available),
    },
  }
}

/** 获取板块四角色分类（空间龙 / 换手人气龙 / 趋势中军 / 跟风杂毛）与传递熵传染看板。 */
export async function fetchSectorRoles(
  query: SectorRolesQuery = {},
  opts: DeepRequestOptions = {},
): Promise<SectorRolesReport> {
  const data = asRecord(
    await request('/api/market/sector-roles', {
      query: {
        date: query.date || undefined,
        sector: query.sector || undefined,
        top: query.top,
        view: query.view,
        as_of: query.asOf || undefined,
      },
      signal: opts.signal,
      timeoutMs: opts.timeoutMs,
    }),
  )
  const reportChurn = num(pick(data, 'jaccard_churn_rate', 'jaccardChurnRate'))
  return {
    tradeDate: str(pick(data, 'trade_date', 'tradeDate')),
    asOf: str(pick(data, 'as_of', 'asOf')),
    found: Boolean(data.found),
    stale: Boolean(data.stale),
    count: num(pick(data, 'count')),
    jaccardChurnRate: reportChurn,
    avgJaccardChurn5d: num(pick(data, 'avg_jaccard_churn_5d', 'avgJaccardChurn5d')),
    rotationRegime: str(pick(data, 'rotation_regime', 'rotationRegime')),
    sectors: asList<RawRecord>(data, 'sectors').map((s) => ({
      sectorCode: str(pick(s, 'sector_code', 'sectorCode')),
      sectorName: str(pick(s, 'sector_name', 'sectorName')),
      spaceLeaderSymbol: str(pick(s, 'space_leader_symbol', 'spaceLeaderSymbol')),
      avgContagionTe: num(pick(s, 'avg_contagion_te', 'avgContagionTe')),
      memberCount: num(pick(s, 'member_count', 'memberCount')),
      upLimitRatio: num(pick(s, 'up_limit_ratio', 'upLimitRatio')),
      amountShare: num(pick(s, 'amount_share', 'amountShare')),
      heatDelta: num(pick(s, 'heat_delta', 'heatDelta')),
      rankDelta: num(pick(s, 'rank_delta', 'rankDelta')),
      amountShareDelta: num(pick(s, 'amount_share_delta', 'amountShareDelta')),
      upLimitRatioDelta: num(pick(s, 'up_limit_ratio_delta', 'upLimitRatioDelta')),
      rotationAccel: num(pick(s, 'rotation_accel', 'rotationAccel')),
      jaccardChurnRate: num(pick(s, 'jaccard_churn_rate', 'jaccardChurnRate')) ?? reportChurn,
      spaceLeaders: asList<RawRecord>(s, 'space_leaders', 'spaceLeaders').map(normalizeSectorMember),
      turnoverLeaders: asList<RawRecord>(s, 'turnover_leaders', 'turnoverLeaders').map(normalizeSectorMember),
      capacityCores: asList<RawRecord>(s, 'capacity_cores', 'capacityCores').map(normalizeSectorMember),
      followers: asList<RawRecord>(s, 'followers').map(normalizeSectorMember),
      members: asList<RawRecord>(s, 'members').map(normalizeSectorMember),
    })),
  }
}

/* ==========================================================================
   2. 策略层：盘中 30 秒急跌三路定性诊断（POST /api/strategy/diagnose-drop）
   ========================================================================== */

export type IntradayDropClass = 'MarketMispricing' | 'LeaderBrokenContagion' | 'IdiosyncraticDump' | 'none' | string

export type IntradayDropAction = 'hold_no_panic' | 'reduce_contagion' | 'immediate_stop_loss' | 'monitor' | string

export interface DropDiagnosePayload {
  symbol: string
  book?: string
  drop_30s_pct?: number | null
  index_drop_30s_pct?: number | null
  leader_sealed?: boolean | null
  leader_broken?: boolean | null
  contagion_entropy?: number | null
  ofi_z?: number | null
  vpin_pct?: number | null
  bocpd_prob?: number | null
  as_of?: string
}

export interface DropDiagnoseResponse {
  symbol: string
  asOf: string
  held: boolean
  quantity: number | null
  availableShares: number | null
  avgCost: number | null
  dropClass: IntradayDropClass
  action: IntradayDropAction
  sellRatio: number | null
  recommendedShares: number | null
  orderStyle: string
  confidence: number | null
  reason: string
  missingInputs: string[]
  triggeredExitTier: string
  triggeredExitKind: string
}

/** 执行盘中 30 秒急跌三路定性诊断（确定性规则，永不直接下单）。 */
export async function diagnoseIntradayDrop(
  payload: DropDiagnosePayload,
  opts: DeepRequestOptions = {},
): Promise<DropDiagnoseResponse> {
  const data = asRecord(
    await request('/api/strategy/diagnose-drop', {
      method: 'POST',
      json: payload,
      signal: opts.signal,
      timeoutMs: opts.timeoutMs,
    }),
  )
  return {
    symbol: str(pick(data, 'symbol')) || payload.symbol,
    asOf: str(pick(data, 'as_of', 'asOf')),
    held: Boolean(data.held),
    quantity: num(pick(data, 'quantity')),
    availableShares: num(pick(data, 'available_shares', 'availableShares')),
    avgCost: num(pick(data, 'avg_cost', 'avgCost')),
    dropClass: str(pick(data, 'class', 'dropClass')) || 'none',
    action: str(pick(data, 'action')) || 'monitor',
    sellRatio: num(pick(data, 'sell_ratio', 'sellRatio')),
    recommendedShares: num(pick(data, 'recommended_shares', 'recommendedShares')),
    orderStyle: str(pick(data, 'order_style', 'orderStyle')),
    confidence: num(pick(data, 'confidence')),
    reason: str(pick(data, 'reason')),
    missingInputs: strList(data.missing_inputs ?? data.missingInputs),
    triggeredExitTier: str(pick(data, 'triggered_exit_tier', 'triggeredExitTier')),
    triggeredExitKind: str(pick(data, 'triggered_exit_kind', 'triggeredExitKind')),
  }
}

/* ==========================================================================
   3. 交易层：四层资金矩阵 / 周度配权 / ETF 轮动 / 底仓 T+0 / 六大极端剧本
   ========================================================================== */

export interface AccountScopedQuery {
  account?: 'SIM' | 'LIVE' | string
}

export interface PortfolioMatrixQuery extends AccountScopedQuery {
  regime?: string
  crisisTier?: number
}

export interface LayerBudgetRow {
  id: string
  name: string
  bandMin: number | null
  bandMax: number | null
  policyWeight: number | null
  effectiveWeight: number | null
  effectiveCny: number | null
  addsOvernightBeta: boolean
  addedOvernightBeta: number | null
  notes: string[]
}

export interface LayerBudgetSummary {
  asOf: string
  dataComplete: boolean
  regimeStage: string
  crisisTier: number | null
  effectiveRiskCap: number | null
  totalEquity: number | null
  cashReserveWeight: number | null
  cashReserveCny: number | null
  t0OverlayCapCny: number | null
  cashRepoDeployableCny: number | null
  layerDOvernightBeta: number | null
  layers: LayerBudgetRow[]
  warnings: string[]
}

export interface StrategyWeightItem {
  strategyId: string
  name: string
  layer: string
  eligible: boolean
  excludedReason: string
  annualizedVol: number | null
  invVol: number | null
  calmar60d: number | null
  calmarMultiplier: number | null
  meanCorr: number | null
  corrMultiplier: number | null
  crowdingDiscount: number | null
  rawScore: number | null
  uncappedWeight: number | null
  finalWeight: number | null
  capped: boolean
}

export interface RebalanceMatrixResult {
  asOf: string
  formula: string
  maxSingleWeight: number | null
  meanCalmar60d: number | null
  eligibleCount: number | null
  totalAllocatedWeight: number | null
  unallocatedCashWeight: number | null
  weights: StrategyWeightItem[]
  layerTotals: Record<string, number | null>
}

export interface PlaybookSummaryBrief {
  triggeredCount: number | null
  armedCount: number | null
  highestSeverity: string
  haltNewOpens: boolean
  activeCrisisTier: number | null
  effectivePosCap: number | null
}

export interface PortfolioMatrixSnapshot {
  account: string
  asOf: string
  dataStatus: 'verified' | 'partial_unverified' | string
  budget: LayerBudgetSummary
  activeAllocation: RebalanceMatrixResult | null
  etfRotationMode: string
  t0ForceFlatActive: boolean
  playbookPosture: PlaybookSummaryBrief
}

export interface RebalanceStrategyInput {
  strategy_id: string
  name?: string
  layer?: string
  active: boolean
  annualized_vol?: number | null
  calmar_60d?: number | null
  mean_pairwise_corr?: number | null
  crowding_percentile?: number | null
  crowding_discount?: number | null
}

export interface RebalanceMatrixPayload {
  strategies: RebalanceStrategyInput[]
  corr_matrix?: Record<string, Record<string, number>>
  max_single_weight?: number
  as_of?: string
}

export interface EtfSpecItem {
  symbol: string
  name: string
  assetClass: string
  isEquity: boolean
  isCrossBorder: boolean
  isDefensive: boolean
  isT0: boolean
  stampDutyFree: boolean
}

export interface EtfEvalRow extends EtfSpecItem {
  dataReady: boolean
  lastClose: number | null
  ma20: number | null
  aboveMa20: boolean | null
  dailyLogSlope: number | null
  annualizedSlope: number | null
  rSquared: number | null
  trendScore: number | null
  annualizedVol: number | null
  premiumPct: number | null
  crowdingPercentile: number | null
  filtered: boolean
  filterReasons: string[]
  selected: boolean
  targetWeight: number | null
}

export interface EtfRotationConfig {
  slopeWindow: number | null
  maWindow: number | null
  topN: number | null
  minHoldings: number | null
  maxCrossBorderPremiumPct: number | null
  maxCrowdingPercentile: number | null
  annualizationDays: number | null
  minVolFloor: number | null
  moneyEtfSymbol: string
}

export interface EtfRotationResult {
  asOf: string
  config: EtfRotationConfig
  mode: string
  defenseMode: boolean
  defenseReason: string
  equityTotalCount: number | null
  equityReadyCount: number | null
  equityAboveMa20Count: number | null
  selectedSymbols: string[]
  targetWeights: Record<string, number | null>
  moneyEtfWeight: number | null
  rows: EtfEvalRow[]
}

export interface EtfRotationStatus {
  asOf: string
  dataStatus: 'verified' | 'awaiting_market_data' | string
  evaluated: boolean
  config: EtfRotationConfig
  universe: EtfSpecItem[]
  result: EtfRotationResult | null
}

export interface T0Eligibility {
  symbol: string
  eligible: boolean
  availableShares: number | null
  distToLimitUp: number | null
  distToLimitDown: number | null
  reasons: string[]
}

export interface T0OpenLeg {
  direction: string
  shares: number | null
  entryPrice: number | null
  targetExitPrice: number | null
  openedAt: string
}

export interface T0SignalItem {
  symbol: string
  at: string
  action: string
  mandatory: boolean
  shares: number | null
  referencePrice: number | null
  targetPrice: number | null
  vwapZScore: number | null
  wobi: number | null
  grossExpectedBps: number | null
  estimatedCostBps: number | null
  netExpectedSpreadBps: number | null
  spreadGatePassed: boolean
  forceFlatActive: boolean
  completedRoundTrips: number | null
  remainingRoundTrips: number | null
  eligibility: T0Eligibility
  reason: string
}

export interface T0PositionStatus {
  symbol: string
  totalShares: number | null
  availableShares: number | null
  t1LockedShares: number | null
  eligible: boolean
  eligibility: T0Eligibility
  completedRoundTrips: number | null
  remainingRoundTrips: number | null
  netIntradayDelta: number | null
  openLeg: T0OpenLeg | null
  realizedSpreadCny: number | null
  lastSignal: string
}

export interface IntradayT0Status {
  account: string
  asOf: string
  shanghaiTime: string
  forceFlatCutoff: string
  forceFlatActive: boolean
  overnightBetaAdded: number | null
  eligibleCount: number | null
  openLegsCount: number | null
  totalRoundTripsToday: number | null
  mandatoryFlatSignals: T0SignalItem[]
  positions: T0PositionStatus[]
}

export interface PlaybookActionItem {
  code: string
  targetSymbol: string
  direction: string
  suggestedShares: number | null
  orderType: string
  scheduleWindow: string
  mandatory: boolean
  description: string
}

export interface SevereAnomalyHoldingHeadroom {
  symbol: string
  cumReturn10dPct: number | null
  cumReturn30dPct: number | null
  regNextUpHeadroomPct: number | null
  trimShares: number | null
  status: 'triggered' | 'armed' | 'safe' | 'unverified' | string
}

export interface PlaybookStateItem {
  id: string
  code: string
  name: string
  status: 'standby' | 'armed' | 'triggered' | 'degraded_unverified' | string
  severity: 'info' | 'warning' | 'high' | 'critical' | 'emergency' | string
  triggeredSymbols: string[]
  reasons: string[]
  actions: PlaybookActionItem[]
  severeAnomalyHoldings?: SevereAnomalyHoldingHeadroom[]
  triggerCount: number | null
  armedAt: string
  triggeredAt: string
  lastEvaluatedAt: string
}

export interface PlaybookAuditEntry {
  id: number | null
  at: string
  playbookId: string
  prevStatus: string
  newStatus: string
  severity: string
  symbols: string[]
  summary: string
  actionCodes: string[]
}

export interface PlaybookPosture {
  account: string
  evaluatedAt: string
  haltNewOpens: boolean
  haltSatelliteBuys: boolean
  activeCrisisTier: number | null
  crisisRecovering: boolean
  effectivePosCap: number | null
  blockedBuySymbols: string[]
  severeAnomalyHoldings?: SevereAnomalyHoldingHeadroom[]
  triggeredCount: number | null
  armedCount: number | null
  highestSeverity: string
  playbooks: PlaybookStateItem[]
  auditLogs: PlaybookAuditEntry[]
}

function normalizeRebalanceResult(raw: unknown): RebalanceMatrixResult {
  const rec = asRecord(raw)
  return {
    asOf: str(pick(rec, 'as_of', 'asOf')),
    formula: str(pick(rec, 'formula')),
    maxSingleWeight: num(pick(rec, 'max_single_weight', 'maxSingleWeight')),
    meanCalmar60d: num(pick(rec, 'mean_calmar_60d', 'meanCalmar60d')),
    eligibleCount: num(pick(rec, 'eligible_count', 'eligibleCount')),
    totalAllocatedWeight: num(pick(rec, 'total_allocated_weight', 'totalAllocatedWeight')),
    unallocatedCashWeight: num(pick(rec, 'unallocated_cash_weight', 'unallocatedCashWeight')),
    weights: asList<RawRecord>(rec, 'weights').map((w) => ({
      strategyId: str(pick(w, 'strategy_id', 'strategyId')),
      name: str(pick(w, 'name')),
      layer: str(pick(w, 'layer')),
      eligible: Boolean(w.eligible),
      excludedReason: str(pick(w, 'excluded_reason', 'excludedReason')),
      annualizedVol: num(pick(w, 'annualized_vol', 'annualizedVol')),
      invVol: num(pick(w, 'inv_vol', 'invVol')),
      calmar60d: num(pick(w, 'calmar_60d', 'calmar60d')),
      calmarMultiplier: num(pick(w, 'calmar_multiplier', 'calmarMultiplier')),
      meanCorr: num(pick(w, 'mean_corr', 'meanCorr')),
      corrMultiplier: num(pick(w, 'corr_multiplier', 'corrMultiplier')),
      crowdingDiscount: num(pick(w, 'crowding_discount', 'crowdingDiscount')),
      rawScore: num(pick(w, 'raw_score', 'rawScore')),
      uncappedWeight: num(pick(w, 'uncapped_weight', 'uncappedWeight')),
      finalWeight: num(pick(w, 'final_weight', 'finalWeight')),
      capped: Boolean(w.capped),
    })),
    layerTotals: numMap(rec.layer_totals ?? rec.layerTotals),
  }
}

function normalizeEtfConfig(raw: unknown): EtfRotationConfig {
  const rec = asRecord(raw)
  return {
    slopeWindow: num(pick(rec, 'slope_window', 'slopeWindow')),
    maWindow: num(pick(rec, 'ma_window', 'maWindow')),
    topN: num(pick(rec, 'top_n', 'topN')),
    minHoldings: num(pick(rec, 'min_holdings', 'minHoldings')),
    maxCrossBorderPremiumPct: num(pick(rec, 'max_cross_border_premium_pct', 'maxCrossBorderPremiumPct')),
    maxCrowdingPercentile: num(pick(rec, 'max_crowding_percentile', 'maxCrowdingPercentile')),
    annualizationDays: num(pick(rec, 'annualization_days', 'annualizationDays')),
    minVolFloor: num(pick(rec, 'min_vol_floor', 'minVolFloor')),
    moneyEtfSymbol: str(pick(rec, 'money_etf_symbol', 'moneyEtfSymbol')),
  }
}

function normalizeEtfSpec(raw: RawRecord): EtfSpecItem {
  return {
    symbol: str(pick(raw, 'symbol')),
    name: str(pick(raw, 'name')),
    assetClass: str(pick(raw, 'asset_class', 'assetClass')),
    isEquity: Boolean(raw.is_equity ?? raw.isEquity),
    isCrossBorder: Boolean(raw.is_cross_border ?? raw.isCrossBorder),
    isDefensive: Boolean(raw.is_defensive ?? raw.isDefensive),
    isT0: Boolean(raw.is_t0 ?? raw.isT0),
    stampDutyFree: Boolean(raw.stamp_duty_free ?? raw.stampDutyFree),
  }
}

function normalizeT0Eligibility(raw: unknown): T0Eligibility {
  const rec = asRecord(raw)
  return {
    symbol: str(pick(rec, 'symbol')),
    eligible: Boolean(rec.eligible),
    availableShares: num(pick(rec, 'available_shares', 'availableShares')),
    distToLimitUp: num(pick(rec, 'dist_to_limit_up', 'distToLimitUp')),
    distToLimitDown: num(pick(rec, 'dist_to_limit_down', 'distToLimitDown')),
    reasons: strList(rec.reasons),
  }
}

/** 获取四层全天候资金矩阵总览（含层预算、当前配权与六大极端剧本态势）。 */
export async function fetchPortfolioMatrix(
  query: PortfolioMatrixQuery = {},
  opts: DeepRequestOptions = {},
): Promise<PortfolioMatrixSnapshot> {
  const data = asRecord(
    await request('/api/trade/matrix', {
      query: {
        account: query.account || undefined,
        regime: query.regime || undefined,
        crisis_tier: query.crisisTier,
      },
      signal: opts.signal,
      timeoutMs: opts.timeoutMs,
    }),
  )
  const budgetRaw = asRecord(data.budget)
  const postureRaw = asRecord(data.playbook_posture ?? data.playbookPosture)
  const allocRaw = data.active_allocation ?? data.activeAllocation

  return {
    account: str(pick(data, 'account')),
    asOf: str(pick(data, 'as_of', 'asOf')),
    dataStatus: str(pick(data, 'data_status', 'dataStatus')),
    budget: {
      asOf: str(pick(budgetRaw, 'as_of', 'asOf')),
      dataComplete: Boolean(budgetRaw.data_complete ?? budgetRaw.dataComplete),
      regimeStage: str(pick(budgetRaw, 'regime_stage', 'regimeStage')),
      crisisTier: num(pick(budgetRaw, 'crisis_tier', 'crisisTier')),
      effectiveRiskCap: num(pick(budgetRaw, 'effective_risk_cap', 'effectiveRiskCap')),
      totalEquity: num(pick(budgetRaw, 'total_equity', 'totalEquity')),
      cashReserveWeight: num(pick(budgetRaw, 'cash_reserve_weight', 'cashReserveWeight')),
      cashReserveCny: num(pick(budgetRaw, 'cash_reserve_cny', 'cashReserveCny')),
      t0OverlayCapCny: num(pick(budgetRaw, 't0_overlay_cap_cny', 't0OverlayCapCny')),
      cashRepoDeployableCny: num(pick(budgetRaw, 'cash_repo_deployable_cny', 'cashRepoDeployableCny')),
      layerDOvernightBeta: num(pick(budgetRaw, 'layer_d_overnight_beta', 'layerDOvernightBeta')),
      layers: asList<RawRecord>(budgetRaw, 'layers').map((row) => ({
        id: str(pick(row, 'id')),
        name: str(pick(row, 'name')),
        bandMin: num(pick(row, 'band_min', 'bandMin')),
        bandMax: num(pick(row, 'band_max', 'bandMax')),
        policyWeight: num(pick(row, 'policy_weight', 'policyWeight')),
        effectiveWeight: num(pick(row, 'effective_weight', 'effectiveWeight')),
        effectiveCny: num(pick(row, 'effective_cny', 'effectiveCny')),
        addsOvernightBeta: Boolean(row.adds_overnight_beta ?? row.addsOvernightBeta),
        addedOvernightBeta: num(pick(row, 'added_overnight_beta', 'addedOvernightBeta')),
        notes: strList(row.notes),
      })),
      warnings: strList(budgetRaw.warnings),
    },
    activeAllocation: allocRaw && typeof allocRaw === 'object' ? normalizeRebalanceResult(allocRaw) : null,
    etfRotationMode: str(pick(data, 'etf_rotation_mode', 'etfRotationMode')),
    t0ForceFlatActive: Boolean(data.t0_force_flat_active ?? data.t0ForceFlatActive),
    playbookPosture: {
      triggeredCount: num(pick(postureRaw, 'triggered_count', 'triggeredCount')),
      armedCount: num(pick(postureRaw, 'armed_count', 'armedCount')),
      highestSeverity: str(pick(postureRaw, 'highest_severity', 'highestSeverity')),
      haltNewOpens: Boolean(postureRaw.halt_new_opens ?? postureRaw.haltNewOpens),
      activeCrisisTier: num(pick(postureRaw, 'active_crisis_tier', 'activeCrisisTier')),
      effectivePosCap: num(pick(postureRaw, 'effective_pos_cap', 'effectivePosCap')),
    },
  }
}

/** 触发周度动态资金重配（风险平价 × 60 日卡玛 × 低相关奖励 × 拥挤度折价，单策略硬上限 ≤35%）。 */
export async function rebalanceMatrixWeights(
  payload: RebalanceMatrixPayload = { strategies: [] },
  opts: DeepRequestOptions = {},
): Promise<RebalanceMatrixResult> {
  const data = await request('/api/trade/matrix/rebalance-weights', {
    method: 'POST',
    json: payload,
    signal: opts.signal,
    timeoutMs: opts.timeoutMs,
  })
  return normalizeRebalanceResult(data)
}

/** 获取免印花税多资产 ETF 轮动状态、9 只核心池与最新轮动配权。 */
export async function fetchEtfRotation(opts: DeepRequestOptions = {}): Promise<EtfRotationStatus> {
  const data = asRecord(
    await request('/api/trade/etf-rotation', {
      signal: opts.signal,
      timeoutMs: opts.timeoutMs,
    }),
  )
  const resRaw = data.result
  let result: EtfRotationResult | null = null
  if (resRaw && typeof resRaw === 'object' && !Array.isArray(resRaw)) {
    const rr = resRaw as RawRecord
    result = {
      asOf: str(pick(rr, 'as_of', 'asOf')),
      config: normalizeEtfConfig(rr.config),
      mode: str(pick(rr, 'mode')),
      defenseMode: Boolean(rr.defense_mode ?? rr.defenseMode),
      defenseReason: str(pick(rr, 'defense_reason', 'defenseReason')),
      equityTotalCount: num(pick(rr, 'equity_total_count', 'equityTotalCount')),
      equityReadyCount: num(pick(rr, 'equity_ready_count', 'equityReadyCount')),
      equityAboveMa20Count: num(pick(rr, 'equity_above_ma20_count', 'equityAboveMa20Count')),
      selectedSymbols: strList(rr.selected_symbols ?? rr.selectedSymbols),
      targetWeights: numMap(rr.target_weights ?? rr.targetWeights),
      moneyEtfWeight: num(pick(rr, 'money_etf_weight', 'moneyEtfWeight')),
      rows: asList<RawRecord>(rr, 'rows').map((row) => ({
        ...normalizeEtfSpec(row),
        dataReady: Boolean(row.data_ready ?? row.dataReady),
        lastClose: num(pick(row, 'last_close', 'lastClose')),
        ma20: num(pick(row, 'ma20')),
        aboveMa20: nullableBool(pick(row, 'above_ma20', 'aboveMa20')),
        dailyLogSlope: num(pick(row, 'daily_log_slope', 'dailyLogSlope')),
        annualizedSlope: num(pick(row, 'annualized_slope', 'annualizedSlope')),
        rSquared: num(pick(row, 'r_squared', 'rSquared')),
        trendScore: num(pick(row, 'trend_score', 'trendScore')),
        annualizedVol: num(pick(row, 'annualized_vol', 'annualizedVol')),
        premiumPct: num(pick(row, 'premium_pct', 'premiumPct')),
        crowdingPercentile: num(pick(row, 'crowding_percentile', 'crowdingPercentile')),
        filtered: Boolean(row.filtered),
        filterReasons: strList(row.filter_reasons ?? row.filterReasons),
        selected: Boolean(row.selected),
        targetWeight: num(pick(row, 'target_weight', 'targetWeight')),
      })),
    }
  }
  return {
    asOf: str(pick(data, 'as_of', 'asOf')),
    dataStatus: str(pick(data, 'data_status', 'dataStatus')),
    evaluated: Boolean(data.evaluated),
    config: normalizeEtfConfig(data.config),
    universe: asList<RawRecord>(data, 'universe').map(normalizeEtfSpec),
    result,
  }
}

/** 获取底仓日内回转 T+0 引擎状态（14:40 强平窗口、持仓资格核查与未平敞口）。 */
export async function fetchIntradayT0(
  query: AccountScopedQuery = {},
  opts: DeepRequestOptions = {},
): Promise<IntradayT0Status> {
  const data = asRecord(
    await request('/api/trade/t0/status', {
      query: { account: query.account || undefined },
      signal: opts.signal,
      timeoutMs: opts.timeoutMs,
    }),
  )
  return {
    account: str(pick(data, 'account')),
    asOf: str(pick(data, 'as_of', 'asOf')),
    shanghaiTime: str(pick(data, 'shanghai_time', 'shanghaiTime')),
    forceFlatCutoff: str(pick(data, 'force_flat_cutoff', 'forceFlatCutoff')),
    forceFlatActive: Boolean(data.force_flat_active ?? data.forceFlatActive),
    overnightBetaAdded: num(pick(data, 'overnight_beta_added', 'overnightBetaAdded')),
    eligibleCount: num(pick(data, 'eligible_count', 'eligibleCount')),
    openLegsCount: num(pick(data, 'open_legs_count', 'openLegsCount')),
    totalRoundTripsToday: num(pick(data, 'total_round_trips_today', 'totalRoundTripsToday')),
    mandatoryFlatSignals: asList<RawRecord>(data, 'mandatory_flat_signals', 'mandatoryFlatSignals').map((sig) => ({
      symbol: str(pick(sig, 'symbol')),
      at: str(pick(sig, 'at')),
      action: str(pick(sig, 'action')),
      mandatory: Boolean(sig.mandatory),
      shares: num(pick(sig, 'shares')),
      referencePrice: num(pick(sig, 'reference_price', 'referencePrice')),
      targetPrice: num(pick(sig, 'target_price', 'targetPrice')),
      vwapZScore: num(pick(sig, 'vwap_z_score', 'vwapZScore')),
      wobi: num(pick(sig, 'wobi')),
      grossExpectedBps: num(pick(sig, 'gross_expected_bps', 'grossExpectedBps')),
      estimatedCostBps: num(pick(sig, 'estimated_cost_bps', 'estimatedCostBps')),
      netExpectedSpreadBps: num(pick(sig, 'net_expected_spread_bps', 'netExpectedSpreadBps')),
      spreadGatePassed: Boolean(sig.spread_gate_passed ?? sig.spreadGatePassed),
      forceFlatActive: Boolean(sig.force_flat_active ?? sig.forceFlatActive),
      completedRoundTrips: num(pick(sig, 'completed_round_trips', 'completedRoundTrips')),
      remainingRoundTrips: num(pick(sig, 'remaining_round_trips', 'remainingRoundTrips')),
      eligibility: normalizeT0Eligibility(sig.eligibility),
      reason: str(pick(sig, 'reason')),
    })),
    positions: asList<RawRecord>(data, 'positions').map((pos) => {
      const legRaw = pos.open_leg ?? pos.openLeg
      const legRec = legRaw && typeof legRaw === 'object' ? (legRaw as RawRecord) : null
      return {
        symbol: str(pick(pos, 'symbol')),
        totalShares: num(pick(pos, 'total_shares', 'totalShares')),
        availableShares: num(pick(pos, 'available_shares', 'availableShares')),
        t1LockedShares: num(pick(pos, 't1_locked_shares', 't1LockedShares')),
        eligible: Boolean(pos.eligible),
        eligibility: normalizeT0Eligibility(pos.eligibility),
        completedRoundTrips: num(pick(pos, 'completed_round_trips', 'completedRoundTrips')),
        remainingRoundTrips: num(pick(pos, 'remaining_round_trips', 'remainingRoundTrips')),
        netIntradayDelta: num(pick(pos, 'net_intraday_delta', 'netIntradayDelta')),
        openLeg: legRec
          ? {
              direction: str(pick(legRec, 'direction')),
              shares: num(pick(legRec, 'shares')),
              entryPrice: num(pick(legRec, 'entry_price', 'entryPrice')),
              targetExitPrice: num(pick(legRec, 'target_exit_price', 'targetExitPrice')),
              openedAt: str(pick(legRec, 'opened_at', 'openedAt')),
            }
          : null,
        realizedSpreadCny: num(pick(pos, 'realized_spread_cny', 'realizedSpreadCny')),
        lastSignal: str(pick(pos, 'last_signal', 'lastSignal')),
      }
    }),
  }
}

function normalizeSevereAnomalyHoldings(raw: RawRecord): SevereAnomalyHoldingHeadroom[] | undefined {
  const src =
    raw.severe_anomaly_headroom ??
    raw.severeAnomalyHeadroom ??
    raw.severe_anomaly_holdings ??
    raw.severeAnomalyHoldings
  if (!Array.isArray(src)) return undefined
  return (src as RawRecord[]).map((h) => ({
    symbol: str(pick(h, 'symbol')),
    cumReturn10dPct: num(pick(h, 'cum_return_10d_pct', 'cumReturn10dPct')),
    cumReturn30dPct: num(pick(h, 'cum_return_30d_pct', 'cumReturn30dPct')),
    regNextUpHeadroomPct: num(pick(h, 'reg_next_up_headroom_pct', 'regNextUpHeadroomPct')),
    trimShares: num(pick(h, 'trim_shares', 'trimShares')),
    status: str(pick(h, 'status')),
  }))
}

/** 获取六大极端实盘处置剧本状态机与保护态势（PB1–PB6 + R17 危机档位 + 审计留痕）。 */
export async function fetchPlaybooks(
  query: AccountScopedQuery = {},
  opts: DeepRequestOptions = {},
): Promise<PlaybookPosture> {
  const data = asRecord(
    await request('/api/trade/playbooks', {
      query: { account: query.account || undefined },
      signal: opts.signal,
      timeoutMs: opts.timeoutMs,
    }),
  )
  const postureHeadroom = normalizeSevereAnomalyHoldings(data)
  return {
    account: str(pick(data, 'account')),
    evaluatedAt: str(pick(data, 'evaluated_at', 'evaluatedAt')),
    haltNewOpens: Boolean(data.halt_new_opens ?? data.haltNewOpens),
    haltSatelliteBuys: Boolean(data.halt_satellite_buys ?? data.haltSatelliteBuys),
    activeCrisisTier: num(pick(data, 'active_crisis_tier', 'activeCrisisTier')),
    crisisRecovering: Boolean(data.crisis_recovering ?? data.crisisRecovering),
    effectivePosCap: num(pick(data, 'effective_pos_cap', 'effectivePosCap')),
    blockedBuySymbols: strList(data.blocked_buy_symbols ?? data.blockedBuySymbols),
    ...(postureHeadroom !== undefined ? { severeAnomalyHoldings: postureHeadroom } : {}),
    triggeredCount: num(pick(data, 'triggered_count', 'triggeredCount')),
    armedCount: num(pick(data, 'armed_count', 'armedCount')),
    highestSeverity: str(pick(data, 'highest_severity', 'highestSeverity')),
    playbooks: asList<RawRecord>(data, 'playbooks').map((pb) => {
      const pbHeadroom = normalizeSevereAnomalyHoldings(pb)
      return {
        id: str(pick(pb, 'id')),
        code: str(pick(pb, 'code')),
        name: str(pick(pb, 'name')),
        status: str(pick(pb, 'status')),
        severity: str(pick(pb, 'severity')),
        triggeredSymbols: strList(pb.triggered_symbols ?? pb.triggeredSymbols),
        reasons: strList(pb.reasons),
        actions: asList<RawRecord>(pb, 'actions').map((act) => ({
          code: str(pick(act, 'code')),
          targetSymbol: str(pick(act, 'target_symbol', 'targetSymbol')),
          direction: str(pick(act, 'direction')),
          suggestedShares: num(pick(act, 'suggested_shares', 'suggestedShares')),
          orderType: str(pick(act, 'order_type', 'orderType')),
          scheduleWindow: str(pick(act, 'schedule_window', 'scheduleWindow')),
          mandatory: Boolean(act.mandatory),
          description: str(pick(act, 'description')),
        })),
        ...(pbHeadroom !== undefined ? { severeAnomalyHoldings: pbHeadroom } : {}),
        triggerCount: num(pick(pb, 'trigger_count', 'triggerCount')),
        armedAt: str(pick(pb, 'armed_at', 'armedAt')),
        triggeredAt: str(pick(pb, 'triggered_at', 'triggeredAt')),
        lastEvaluatedAt: str(pick(pb, 'last_evaluated_at', 'lastEvaluatedAt')),
      }
    }),
    auditLogs: asList<RawRecord>(data, 'audit_logs', 'auditLogs').map((log) => ({
      id: num(pick(log, 'id')),
      at: str(pick(log, 'at')),
      playbookId: str(pick(log, 'playbook_id', 'playbookId')),
      prevStatus: str(pick(log, 'prev_status', 'prevStatus')),
      newStatus: str(pick(log, 'new_status', 'newStatus')),
      severity: str(pick(log, 'severity')),
      symbols: strList(log.symbols),
      summary: str(pick(log, 'summary')),
      actionCodes: strList(log.action_codes ?? log.actionCodes),
    })),
  }
}

/* ==========================================================================
   4. 回测与治理层：7 阶段生命周期 / TCA 校准 / 28 项机构指标
   ========================================================================== */

export interface LifecycleStageMeta {
  stage: string
  order: number | null
  title: string
  automationTier: string
  maxWeightCap: number | null
  terminal: boolean
}

export interface LifecycleGateCheck {
  key: string
  label: string
  status: 'pass' | 'fail' | 'missing' | string
  observed: number | null
  observedText: string
  threshold: string
  passed: boolean
  detail: string
}

export interface DdgdaRetrainTrigger {
  triggered: boolean
  severity: string
  reasons: string[]
  recommendedHalfLifeDays: number | null
  psi: number | null
  rolling60dIc: number | null
  drawdownRatio: number | null
}

export interface LifecycleDecisionItem {
  strategy: string
  asOf: string
  currentStage: string
  nextStage: string
  transition: 'promote' | 'demote' | 'retire' | 'recover' | 'hold' | string
  changed: boolean
  stageMeta: LifecycleStageMeta
  checks: LifecycleGateCheck[]
  blockers: string[]
  degradeTriggers: string[]
  recommendedWeightMult: number | null
  targetWeightCap: number | null
  recommendedWeight: number | null
  retrainTrigger: DdgdaRetrainTrigger | null
  actions: string[]
}

export interface LifecycleOverview {
  asOf: string
  stages: LifecycleStageMeta[]
  strategies: LifecycleDecisionItem[]
}

export interface StrategyLifecycleQuery {
  strategy?: string
}

export interface ExitEfficiencySummary {
  basis: string
  sampleCount: number | null
  skippedCount: number | null
  avgMfe: number | null
  medianMfe: number | null
  avgMae: number | null
  medianMae: number | null
  avgExitEfficiency: number | null
  medianExitEfficiency: number | null
  avgGiveback: number | null
  edgeRatio: number | null
  diagnosticTags: string[]
}

export interface SimMatchRecommendation {
  calibrated: boolean
  confidence: string
  recommendedSlippageTicks: number | null
  recommendedVolumeCap: number | null
  recommendedLimitFill: string
  deltaSlippageTicks: number | null
  deltaVolumeCap: number | null
  empiricalMeanTicks: number | null
  empiricalP75Ticks: number | null
  empiricalParticipation: number | null
  rationale: string
}

export interface LiquidityBucketTca {
  bucket: string
  label: string
  fillCount: number | null
  skippedFills: number | null
  totalPaperNotional: number | null
  fillRate: number | null
  delayBps: number | null
  slippageBps: number | null
  opportunityBps: number | null
  feesBps: number | null
  totalIsBps: number | null
  excursion: ExitEfficiencySummary | null
  recommendation: SimMatchRecommendation
}

export interface TcaCalibrationReport {
  asOf: string
  strategy: string
  taskId: number | null
  source: string
  degraded: boolean
  note: string
  delayBps: number | null
  slippageBps: number | null
  opportunityBps: number | null
  feesBps: number | null
  totalIsBps: number | null
  fillRate: number | null
  excursion: ExitEfficiencySummary
  diagnosticTags: string[]
  buckets: LiquidityBucketTca[]
  matchRuleByBucket: Record<string, SimMatchRecommendation>
}

export interface TcaCalibrationQuery {
  strategy?: string
  taskId?: number
  source?: 'live' | 'sim' | 'all' | string
}

export interface Metric28Item {
  index: number | null
  key: string
  pillar: string
  label: string
  value: number | null
  unit: string
  status: 'ok' | 'warn' | 'fail' | 'missing' | string
  threshold: string
  note: string
}

export interface Metrics28PillarSummary {
  pillar: string
  total: number | null
  available: number | null
  missing: number | null
  ok: number | null
  warn: number | null
  fail: number | null
}

export interface Metrics28Report {
  asOf: string
  strategy: string
  taskId: number | null
  totalCount: number | null
  availableCount: number | null
  missingCount: number | null
  passCount: number | null
  warnCount: number | null
  failCount: number | null
  pillars: Metrics28PillarSummary[]
  metrics: Metric28Item[]
}

export interface Metrics28Query {
  strategy?: string
  taskId?: number
}

function normalizeStageMeta(raw: unknown): LifecycleStageMeta {
  const rec = asRecord(raw)
  return {
    stage: str(pick(rec, 'stage')),
    order: num(pick(rec, 'order')),
    title: str(pick(rec, 'title')),
    automationTier: str(pick(rec, 'automation_tier', 'automationTier')),
    maxWeightCap: num(pick(rec, 'max_weight_cap', 'maxWeightCap')),
    terminal: Boolean(rec.terminal),
  }
}

function normalizeLifecycleDecision(raw: RawRecord): LifecycleDecisionItem {
  const rtRaw = raw.retrain_trigger ?? raw.retrainTrigger
  const rtRec = rtRaw && typeof rtRaw === 'object' ? (rtRaw as RawRecord) : null
  return {
    strategy: str(pick(raw, 'strategy')),
    asOf: str(pick(raw, 'as_of', 'asOf')),
    currentStage: str(pick(raw, 'current_stage', 'currentStage')),
    nextStage: str(pick(raw, 'next_stage', 'nextStage')),
    transition: str(pick(raw, 'transition')),
    changed: Boolean(raw.changed),
    stageMeta: normalizeStageMeta(raw.stage_meta ?? raw.stageMeta),
    checks: asList<RawRecord>(raw, 'checks').map((chk) => ({
      key: str(pick(chk, 'key')),
      label: str(pick(chk, 'label')),
      status: str(pick(chk, 'status')) || 'missing',
      observed: num(pick(chk, 'observed')),
      observedText: str(pick(chk, 'observed_text', 'observedText')),
      threshold: str(pick(chk, 'threshold')),
      passed: Boolean(chk.passed),
      detail: str(pick(chk, 'detail')),
    })),
    blockers: strList(raw.blockers),
    degradeTriggers: strList(raw.degrade_triggers ?? raw.degradeTriggers),
    recommendedWeightMult: num(pick(raw, 'recommended_weight_mult', 'recommendedWeightMult')),
    targetWeightCap: num(pick(raw, 'target_weight_cap', 'targetWeightCap')),
    recommendedWeight: num(pick(raw, 'recommended_weight', 'recommendedWeight')),
    retrainTrigger: rtRec
      ? {
          triggered: Boolean(rtRec.triggered),
          severity: str(pick(rtRec, 'severity')),
          reasons: strList(rtRec.reasons),
          recommendedHalfLifeDays: num(pick(rtRec, 'recommended_half_life_days', 'recommendedHalfLifeDays')),
          psi: num(pick(rtRec, 'psi')),
          rolling60dIc: num(pick(rtRec, 'rolling_60d_ic', 'rolling60dIc')),
          drawdownRatio: num(pick(rtRec, 'drawdown_ratio', 'drawdownRatio')),
        }
      : null,
    actions: strList(raw.actions),
  }
}

function normalizeExitEfficiency(raw: unknown): ExitEfficiencySummary {
  const rec = asRecord(raw)
  return {
    basis: str(pick(rec, 'basis')),
    sampleCount: num(pick(rec, 'sample_count', 'sampleCount')),
    skippedCount: num(pick(rec, 'skipped_count', 'skippedCount')),
    avgMfe: num(pick(rec, 'avg_mfe', 'avgMfe')),
    medianMfe: num(pick(rec, 'median_mfe', 'medianMfe')),
    avgMae: num(pick(rec, 'avg_mae', 'avgMae')),
    medianMae: num(pick(rec, 'median_mae', 'medianMae')),
    avgExitEfficiency: num(pick(rec, 'avg_exit_efficiency', 'avgExitEfficiency')),
    medianExitEfficiency: num(pick(rec, 'median_exit_efficiency', 'medianExitEfficiency')),
    avgGiveback: num(pick(rec, 'avg_giveback', 'avgGiveback')),
    edgeRatio: num(pick(rec, 'edge_ratio', 'edgeRatio')),
    diagnosticTags: strList(rec.diagnostic_tags ?? rec.diagnosticTags),
  }
}

function normalizeSimMatchRec(raw: unknown): SimMatchRecommendation {
  const rec = asRecord(raw)
  return {
    calibrated: Boolean(rec.calibrated),
    confidence: str(pick(rec, 'confidence')),
    recommendedSlippageTicks: num(pick(rec, 'recommended_slippage_ticks', 'recommendedSlippageTicks')),
    recommendedVolumeCap: num(pick(rec, 'recommended_volume_cap', 'recommendedVolumeCap')),
    recommendedLimitFill: str(pick(rec, 'recommended_limit_fill', 'recommendedLimitFill')),
    deltaSlippageTicks: num(pick(rec, 'delta_slippage_ticks', 'deltaSlippageTicks')),
    deltaVolumeCap: num(pick(rec, 'delta_volume_cap', 'deltaVolumeCap')),
    empiricalMeanTicks: num(pick(rec, 'empirical_mean_ticks', 'empiricalMeanTicks')),
    empiricalP75Ticks: num(pick(rec, 'empirical_p75_ticks', 'empiricalP75Ticks')),
    empiricalParticipation: num(pick(rec, 'empirical_participation', 'empiricalParticipation')),
    rationale: str(pick(rec, 'rationale')),
  }
}

function normalizeTcaReport(raw: unknown): TcaCalibrationReport {
  const data = asRecord(raw)
  const rulesRaw = asRecord(data.match_rule_by_bucket ?? data.matchRuleByBucket)
  const matchRuleByBucket: Record<string, SimMatchRecommendation> = {}
  for (const [k, v] of Object.entries(rulesRaw)) {
    matchRuleByBucket[k] = normalizeSimMatchRec(v)
  }
  return {
    asOf: str(pick(data, 'as_of', 'asOf')),
    strategy: str(pick(data, 'strategy')),
    taskId: num(pick(data, 'task_id', 'taskId')),
    source: str(pick(data, 'source')),
    degraded: Boolean(data.degraded),
    note: str(pick(data, 'note')),
    delayBps: num(pick(data, 'delay_bps', 'delayBps')),
    slippageBps: num(pick(data, 'slippage_bps', 'slippageBps')),
    opportunityBps: num(pick(data, 'opportunity_bps', 'opportunityBps')),
    feesBps: num(pick(data, 'fees_bps', 'feesBps')),
    totalIsBps: num(pick(data, 'total_is_bps', 'totalIsBps')),
    fillRate: num(pick(data, 'fill_rate', 'fillRate')),
    excursion: normalizeExitEfficiency(data.excursion),
    diagnosticTags: strList(data.diagnostic_tags ?? data.diagnosticTags),
    buckets: asList<RawRecord>(data, 'buckets').map((b) => ({
      bucket: str(pick(b, 'bucket')),
      label: str(pick(b, 'label')),
      fillCount: num(pick(b, 'fill_count', 'fillCount')),
      skippedFills: num(pick(b, 'skipped_fills', 'skippedFills')),
      totalPaperNotional: num(pick(b, 'total_paper_notional', 'totalPaperNotional')),
      fillRate: num(pick(b, 'fill_rate', 'fillRate')),
      delayBps: num(pick(b, 'delay_bps', 'delayBps')),
      slippageBps: num(pick(b, 'slippage_bps', 'slippageBps')),
      opportunityBps: num(pick(b, 'opportunity_bps', 'opportunityBps')),
      feesBps: num(pick(b, 'fees_bps', 'feesBps')),
      totalIsBps: num(pick(b, 'total_is_bps', 'totalIsBps')),
      excursion: b.excursion && typeof b.excursion === 'object' ? normalizeExitEfficiency(b.excursion) : null,
      recommendation: normalizeSimMatchRec(b.recommendation),
    })),
    matchRuleByBucket,
  }
}

function normalizeMetrics28Report(raw: unknown): Metrics28Report {
  const data = asRecord(raw)
  return {
    asOf: str(pick(data, 'as_of', 'asOf')),
    strategy: str(pick(data, 'strategy')),
    taskId: num(pick(data, 'task_id', 'taskId')),
    totalCount: num(pick(data, 'total_count', 'totalCount')),
    availableCount: num(pick(data, 'available_count', 'availableCount')),
    missingCount: num(pick(data, 'missing_count', 'missingCount')),
    passCount: num(pick(data, 'pass_count', 'passCount')),
    warnCount: num(pick(data, 'warn_count', 'warnCount')),
    failCount: num(pick(data, 'fail_count', 'failCount')),
    pillars: asList<RawRecord>(data, 'pillars').map((p) => ({
      pillar: str(pick(p, 'pillar')),
      total: num(pick(p, 'total')),
      available: num(pick(p, 'available')),
      missing: num(pick(p, 'missing')),
      ok: num(pick(p, 'ok')),
      warn: num(pick(p, 'warn')),
      fail: num(pick(p, 'fail')),
    })),
    metrics: asList<RawRecord>(data, 'metrics').map((m) => ({
      index: num(pick(m, 'index')),
      key: str(pick(m, 'key')),
      pillar: str(pick(m, 'pillar')),
      label: str(pick(m, 'label')),
      value: num(pick(m, 'value')),
      unit: str(pick(m, 'unit')),
      status: str(pick(m, 'status')) || 'missing',
      threshold: str(pick(m, 'threshold')),
      note: str(pick(m, 'note')),
    })),
  }
}

/** 获取策略 7 阶段生命周期总览（S0 孵化 → S5 生产 → S6 衰退 / 退役）。 */
export async function fetchStrategyLifecycle(
  query: StrategyLifecycleQuery = {},
  opts: DeepRequestOptions = {},
): Promise<LifecycleOverview> {
  const data = asRecord(
    await request('/api/backtest/lifecycle', {
      query: { strategy: query.strategy || undefined },
      signal: opts.signal,
      timeoutMs: opts.timeoutMs,
    }),
  )
  return {
    asOf: str(pick(data, 'as_of', 'asOf')),
    stages: asList<RawRecord>(data, 'stages').map(normalizeStageMeta),
    strategies: asList<RawRecord>(data, 'strategies').map(normalizeLifecycleDecision),
  }
}

/** 提交实时客观观测证据，按 Fail-Closed 状态机裁决单策略晋升/降级/DDG-DA 重训。 */
export async function evaluateStrategyLifecycle(
  payload: Record<string, unknown>,
  opts: DeepRequestOptions = {},
): Promise<LifecycleDecisionItem> {
  const data = asRecord(
    await request('/api/backtest/lifecycle', {
      method: 'POST',
      json: payload,
      signal: opts.signal,
      timeoutMs: opts.timeoutMs,
    }),
  )
  return normalizeLifecycleDecision(data)
}

/** 获取 4 维 TCA 实现缺口、MFE/MAE 退出效率与 sim/match.go 撮合校准建议。 */
export async function fetchTcaCalibration(
  query: TcaCalibrationQuery = {},
  opts: DeepRequestOptions = {},
): Promise<TcaCalibrationReport> {
  const data = await request('/api/backtest/tca', {
    query: {
      strategy: query.strategy || undefined,
      task_id: query.taskId,
      source: query.source || undefined,
    },
    signal: opts.signal,
    timeoutMs: opts.timeoutMs,
  })
  return normalizeTcaReport(data)
}

/** 提交成交与游程记录执行即时 TCA 与 MFE/MAE 校准演算。 */
export async function runTcaCalibration(
  payload: Record<string, unknown>,
  opts: DeepRequestOptions = {},
): Promise<TcaCalibrationReport> {
  const data = await request('/api/backtest/tca', {
    method: 'POST',
    json: payload,
    signal: opts.signal,
    timeoutMs: opts.timeoutMs,
  })
  return normalizeTcaReport(data)
}

/** 获取六大支柱 28 项机构级评估指标（缺失项严格保持 value=null, status='missing'）。 */
export async function fetchMetrics28(
  query: Metrics28Query = {},
  opts: DeepRequestOptions = {},
): Promise<Metrics28Report> {
  const data = await request('/api/backtest/metrics28', {
    query: {
      strategy: query.strategy || undefined,
      task_id: query.taskId,
    },
    signal: opts.signal,
    timeoutMs: opts.timeoutMs,
  })
  return normalizeMetrics28Report(data)
}

/** 提交原始收益/回合/TCA 序列实时演算 28 项机构指标。 */
export async function computeMetrics28(
  payload: Record<string, unknown>,
  opts: DeepRequestOptions = {},
): Promise<Metrics28Report> {
  const data = await request('/api/backtest/metrics28', {
    method: 'POST',
    json: payload,
    signal: opts.signal,
    timeoutMs: opts.timeoutMs,
  })
  return normalizeMetrics28Report(data)
}

/* ==========================================================================
   5. 交易执行层（Wave 2A）：实时 Perold 4-Way TCA 与机构算法母单执行
      - GET  /api/trade/tca/live
      - POST /api/trade/algo/plan
      - POST /api/trade/algo/orders
      - GET  /api/trade/algo/orders
      - POST /api/trade/algo/orders/:parentId/cancel
   ========================================================================== */

export interface LiveTcaOrder {
  clientOrderId: string
  parentOrderId: string
  algo: string
  symbol: string
  side: string
  status: string
  targetQty: number | null
  filledQty: number | null
  fillRate: number | null
  decisionPrice: number | null
  arrivalPrice: number | null
  avgExecPrice: number | null
  intervalVwap: number | null
  closePrice: number | null
  paperNotional: number | null
  delayCost: number | null
  delayBps: number | null
  arrivalSlippageCost: number | null
  arrivalSlippageBps: number | null
  opportunityCost: number | null
  opportunityBps: number | null
  explicitFees: number | null
  explicitFeeBps: number | null
  totalIsCost: number | null
  totalIsBps: number | null
  vwapSlippageBps: number | null
  participationRate: number | null
  evaluatedAt: string
}

export interface LiveTcaSummary {
  account: string
  asOf: string
  totalOrders: number | null
  validOrders: number | null
  skippedOrders: number | null
  totalPaperNotional: number | null
  fillRate: number | null
  delayCost: number | null
  arrivalSlippageCost: number | null
  opportunityCost: number | null
  explicitFees: number | null
  totalIsCost: number | null
  delayBps: number | null
  arrivalSlippageBps: number | null
  opportunityBps: number | null
  explicitFeeBps: number | null
  totalIsBps: number | null
  avgVwapSlippageBps: number | null
  avgParticipationRate: number | null
  orders: LiveTcaOrder[]
}

export type AlgoType = 'TWAP' | 'UVWAP' | 'POV' | 'ICEBERG' | 'LIMIT_SWEEP' | string

export type AlgoStatus = 'active' | 'completed' | 'cancelled' | 'failed' | string

export interface AlgoQuoteInput {
  symbol?: string
  bid1?: number
  ask1?: number
  bid1_vol?: number
  ask1_vol?: number
  last?: number
  prev_close?: number
  limit_up?: number
  limit_down?: number
  minute_vol?: number
  cumulative_vol?: number
  tick_size?: number
  at?: string
}

export interface AlgoOrderRequest {
  parent_id?: string
  account: 'SIM' | 'LIVE' | string
  symbol: string
  side: 'buy' | 'sell' | string
  algo: AlgoType
  total_volume: number
  available_volume?: number
  limit_price?: number
  urgency?: number
  slice_interval_sec?: number
  participation_cap?: number
  display_qty?: number
  aggression_ticks?: number
  max_reprices?: number
  reprice_interval_sec?: number
  sweep_price_type?: 'best5_cancel' | 'opponent' | 'limit' | string
  start_time?: string
  end_time?: string
  decision_price?: number
  source?: string
  operator?: string
  signal_id?: string
  strategy_version?: string
  force_exit?: boolean
  quote?: AlgoQuoteInput
}

export interface AlgoChildSlice {
  sliceIndex: number | null
  scheduledAt: string
  symbol: string
  side: string
  volume: number | null
  price: number | null
  priceType: string
  algo: string
  reason: string
  cageClamped: boolean
}

export interface AlgoPlanPreview {
  algo: AlgoType
  symbol: string
  side: string
  totalVolume: number | null
  sliceCount: number | null
  slices: AlgoChildSlice[]
}

export interface AlgoParentOrder {
  parentId: string
  account: string
  symbol: string
  side: string
  algo: AlgoType
  status: AlgoStatus
  totalVolume: number | null
  availableVolume: number | null
  filledVolume: number | null
  dispatchedVolume: number | null
  remainingVolume: number | null
  limitPrice: number | null
  urgency: number | null
  sliceIntervalSec: number | null
  participationCap: number | null
  displayQty: number | null
  aggressionTicks: number | null
  maxReprices: number | null
  repriceIntervalSec: number | null
  sweepPriceType: string
  decisionPrice: number | null
  arrivalPrice: number | null
  startTime: string
  endTime: string
  source: string
  operator: string
  signalId: string
  strategyVersion: string
  forceExit: boolean
  childOrderIds: string[]
  nextSliceIndex: number | null
  reason: string
  createdAt: string
  updatedAt: string
}

function normalizeLiveTcaOrder(raw: RawRecord): LiveTcaOrder {
  return {
    clientOrderId: str(pick(raw, 'client_order_id', 'clientOrderId')),
    parentOrderId: str(pick(raw, 'parent_order_id', 'parentOrderId')),
    algo: str(pick(raw, 'algo')),
    symbol: str(pick(raw, 'symbol')),
    side: str(pick(raw, 'side')),
    status: str(pick(raw, 'status')),
    targetQty: num(pick(raw, 'target_qty', 'targetQty')),
    filledQty: num(pick(raw, 'filled_qty', 'filledQty')),
    fillRate: num(pick(raw, 'fill_rate', 'fillRate')),
    decisionPrice: num(pick(raw, 'decision_price', 'decisionPrice')),
    arrivalPrice: num(pick(raw, 'arrival_price', 'arrivalPrice')),
    avgExecPrice: num(pick(raw, 'avg_exec_price', 'avgExecPrice')),
    intervalVwap: num(pick(raw, 'interval_vwap', 'intervalVwap')),
    closePrice: num(pick(raw, 'close_price', 'closePrice')),
    paperNotional: num(pick(raw, 'paper_notional', 'paperNotional')),
    delayCost: num(pick(raw, 'delay_cost', 'delayCost')),
    delayBps: num(pick(raw, 'delay_bps', 'delayBps')),
    arrivalSlippageCost: num(pick(raw, 'arrival_slippage_cost', 'arrivalSlippageCost')),
    arrivalSlippageBps: num(pick(raw, 'arrival_slippage_bps', 'arrivalSlippageBps')),
    opportunityCost: num(pick(raw, 'opportunity_cost', 'opportunityCost')),
    opportunityBps: num(pick(raw, 'opportunity_bps', 'opportunityBps')),
    explicitFees: num(pick(raw, 'explicit_fees', 'explicitFees')),
    explicitFeeBps: num(pick(raw, 'explicit_fee_bps', 'explicitFeeBps')),
    totalIsCost: num(pick(raw, 'total_is_cost', 'totalIsCost')),
    totalIsBps: num(pick(raw, 'total_is_bps', 'totalIsBps')),
    vwapSlippageBps: num(pick(raw, 'vwap_slippage_bps', 'vwapSlippageBps')),
    participationRate: num(pick(raw, 'participation_rate', 'participationRate')),
    evaluatedAt: str(pick(raw, 'evaluated_at', 'evaluatedAt')),
  }
}

function normalizeAlgoChildSlice(raw: RawRecord): AlgoChildSlice {
  return {
    sliceIndex: num(pick(raw, 'slice_index', 'sliceIndex')),
    scheduledAt: str(pick(raw, 'scheduled_at', 'scheduledAt')),
    symbol: str(pick(raw, 'symbol')),
    side: str(pick(raw, 'side')),
    volume: num(pick(raw, 'volume')),
    price: num(pick(raw, 'price')),
    priceType: str(pick(raw, 'price_type', 'priceType')),
    algo: str(pick(raw, 'algo')),
    reason: str(pick(raw, 'reason')),
    cageClamped: Boolean(raw.cage_clamped ?? raw.cageClamped),
  }
}

function normalizeAlgoParentOrder(raw: RawRecord): AlgoParentOrder {
  return {
    parentId: str(pick(raw, 'parent_id', 'parentId')),
    account: str(pick(raw, 'account')),
    symbol: str(pick(raw, 'symbol')),
    side: str(pick(raw, 'side')),
    algo: str(pick(raw, 'algo')),
    status: str(pick(raw, 'status')),
    totalVolume: num(pick(raw, 'total_volume', 'totalVolume')),
    availableVolume: num(pick(raw, 'available_volume', 'availableVolume')),
    filledVolume: num(pick(raw, 'filled_volume', 'filledVolume')),
    dispatchedVolume: num(pick(raw, 'dispatched_volume', 'dispatchedVolume')),
    remainingVolume: num(pick(raw, 'remaining_volume', 'remainingVolume')),
    limitPrice: num(pick(raw, 'limit_price', 'limitPrice')),
    urgency: num(pick(raw, 'urgency')),
    sliceIntervalSec: num(pick(raw, 'slice_interval_sec', 'sliceIntervalSec')),
    participationCap: num(pick(raw, 'participation_cap', 'participationCap')),
    displayQty: num(pick(raw, 'display_qty', 'displayQty')),
    aggressionTicks: num(pick(raw, 'aggression_ticks', 'aggressionTicks')),
    maxReprices: num(pick(raw, 'max_reprices', 'maxReprices')),
    repriceIntervalSec: num(pick(raw, 'reprice_interval_sec', 'repriceIntervalSec')),
    sweepPriceType: str(pick(raw, 'sweep_price_type', 'sweepPriceType')),
    decisionPrice: num(pick(raw, 'decision_price', 'decisionPrice')),
    arrivalPrice: num(pick(raw, 'arrival_price', 'arrivalPrice')),
    startTime: str(pick(raw, 'start_time', 'startTime')),
    endTime: str(pick(raw, 'end_time', 'endTime')),
    source: str(pick(raw, 'source')),
    operator: str(pick(raw, 'operator')),
    signalId: str(pick(raw, 'signal_id', 'signalId')),
    strategyVersion: str(pick(raw, 'strategy_version', 'strategyVersion')),
    forceExit: Boolean(raw.force_exit ?? raw.forceExit),
    childOrderIds: strList(raw.child_order_ids ?? raw.childOrderIds),
    nextSliceIndex: num(pick(raw, 'next_slice_index', 'nextSliceIndex')),
    reason: str(pick(raw, 'reason')),
    createdAt: str(pick(raw, 'created_at', 'createdAt')),
    updatedAt: str(pick(raw, 'updated_at', 'updatedAt')),
  }
}

/** 获取指定账本（SIM/LIVE）的实时 Perold 四维执行缺口（IS）与区间 VWAP 滑点遥测汇总。 */
export async function fetchLiveTca(
  query: AccountScopedQuery = {},
  opts: DeepRequestOptions = {},
): Promise<LiveTcaSummary> {
  const data = asRecord(
    await request('/api/trade/tca/live', {
      query: { account: query.account || undefined },
      signal: opts.signal,
      timeoutMs: opts.timeoutMs,
    }),
  )
  return {
    account: str(pick(data, 'account')),
    asOf: str(pick(data, 'as_of', 'asOf')),
    totalOrders: num(pick(data, 'total_orders', 'totalOrders')),
    validOrders: num(pick(data, 'valid_orders', 'validOrders')),
    skippedOrders: num(pick(data, 'skipped_orders', 'skippedOrders')),
    totalPaperNotional: num(pick(data, 'total_paper_notional', 'totalPaperNotional')),
    fillRate: num(pick(data, 'fill_rate', 'fillRate')),
    delayCost: num(pick(data, 'delay_cost', 'delayCost')),
    arrivalSlippageCost: num(pick(data, 'arrival_slippage_cost', 'arrivalSlippageCost')),
    opportunityCost: num(pick(data, 'opportunity_cost', 'opportunityCost')),
    explicitFees: num(pick(data, 'explicit_fees', 'explicitFees')),
    totalIsCost: num(pick(data, 'total_is_cost', 'totalIsCost')),
    delayBps: num(pick(data, 'delay_bps', 'delayBps')),
    arrivalSlippageBps: num(pick(data, 'arrival_slippage_bps', 'arrivalSlippageBps')),
    opportunityBps: num(pick(data, 'opportunity_bps', 'opportunityBps')),
    explicitFeeBps: num(pick(data, 'explicit_fee_bps', 'explicitFeeBps')),
    totalIsBps: num(pick(data, 'total_is_bps', 'totalIsBps')),
    avgVwapSlippageBps: num(pick(data, 'avg_vwap_slippage_bps', 'avgVwapSlippageBps')),
    avgParticipationRate: num(pick(data, 'avg_participation_rate', 'avgParticipationRate')),
    orders: asList<RawRecord>(data, 'orders').map(normalizeLiveTcaOrder),
  }
}

/** 干跑预览机构算法拆单计划（TWAP / UVWAP / POV / ICEBERG / LIMIT_SWEEP），不下单不动账。 */
export async function planAlgoOrder(
  payload: AlgoOrderRequest,
  opts: DeepRequestOptions = {},
): Promise<AlgoPlanPreview> {
  const data = asRecord(
    await request('/api/trade/algo/plan', {
      method: 'POST',
      json: payload,
      signal: opts.signal,
      timeoutMs: opts.timeoutMs,
    }),
  )
  return {
    algo: str(pick(data, 'algo')) || payload.algo,
    symbol: str(pick(data, 'symbol')) || payload.symbol,
    side: str(pick(data, 'side')) || payload.side,
    totalVolume: num(pick(data, 'total_volume', 'totalVolume')),
    sliceCount: num(pick(data, 'slice_count', 'sliceCount')),
    slices: asList<RawRecord>(data, 'slices').map(normalizeAlgoChildSlice),
  }
}

/** 提交机构算法母单（需 Owner 权限与强审计放行）。 */
export async function submitAlgoOrder(
  payload: AlgoOrderRequest,
  opts: DeepRequestOptions = {},
): Promise<AlgoParentOrder> {
  const data = asRecord(
    await request('/api/trade/algo/orders', {
      method: 'POST',
      json: payload,
      signal: opts.signal,
      timeoutMs: opts.timeoutMs,
    }),
  )
  return normalizeAlgoParentOrder(data)
}

/** 查询指定账本（SIM/LIVE，空=全部）的算法母单状态列表。 */
export async function listAlgoOrders(
  query: AccountScopedQuery = {},
  opts: DeepRequestOptions = {},
): Promise<AlgoParentOrder[]> {
  const data = asRecord(
    await request('/api/trade/algo/orders', {
      query: { account: query.account || undefined },
      signal: opts.signal,
      timeoutMs: opts.timeoutMs,
    }),
  )
  return asList<RawRecord>(data, 'orders', 'items').map(normalizeAlgoParentOrder)
}

/** 撤销算法母单及其活跃子单（需 Owner 权限与强审计放行）。 */
export async function cancelAlgoOrder(
  parentId: string,
  opts: DeepRequestOptions = {},
): Promise<AlgoParentOrder> {
  const data = asRecord(
    await request(`/api/trade/algo/orders/${encodeURIComponent(parentId.trim())}/cancel`, {
      method: 'POST',
      json: {},
      signal: opts.signal,
      timeoutMs: opts.timeoutMs,
    }),
  )
  return normalizeAlgoParentOrder(data)
}
