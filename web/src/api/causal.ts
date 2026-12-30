/**
 * 叙事线程、9 维事件画像、双时态 1–3 跳因果图谱、政策语义 Diff 与持仓冲击透视 API。
 *
 * 严格遵循「没取到 ≠ 0」数据纪律：所有可能缺失的统计值（CAR 分位、胜率、衰减、冲击分、市值等）
 * 一律保留为 number | null，样本不足（n < 3）时绝不伪造 0。
 * 上游路由：backend/app/intel/internal/server/intel_http.go（经 admin gateway 原样透传）。
 */
import { request, type RequestOptions } from '@/api/http'
import {
  bookParam,
  normalizeAssessment,
  normalizeHoldingImpact,
  type HoldingImpact,
  type ImpactAssessment,
} from '@/api/impact'
import { asList, num, pick, type RawRecord } from '@/utils/format'

export interface CausalRequestOptions {
  signal?: AbortSignal
  timeoutMs?: number
}

function mergeOpts(base?: RequestOptions, opts?: CausalRequestOptions): RequestOptions | undefined {
  const hasSignal = opts?.signal !== undefined
  const hasTimeout = opts?.timeoutMs !== undefined
  if (!hasSignal && !hasTimeout) return base
  return {
    ...(base ?? {}),
    ...(hasSignal ? { signal: opts!.signal } : {}),
    ...(hasTimeout ? { timeoutMs: opts!.timeoutMs } : {}),
  }
}

function callReq<T = unknown>(path: string, base?: RequestOptions, opts?: CausalRequestOptions): Promise<T> {
  const merged = mergeOpts(base, opts)
  return merged ? request<T>(path, merged) : request<T>(path)
}

export type NarrativeStage = 'budding' | 'accelerating' | 'consensus' | 'crowded' | 'fading'

export type CredibilityTier = 'T1' | 'T2' | 'T3' | 'T4'

export type HorizonType = 'PULSE' | 'SWING' | 'CYCLE' | 'STRUCTURAL'

export interface NarrativeThread {
  id: number | null
  threadKey: string
  title: string
  taxonomyCode: string
  lifecycleStage: NarrativeStage | string
  viralVelocity: number | null
  posteriorProb: number | null
  activeUntil: string
  eventCount: number | null
  profileId?: string
  effectiveImpact?: number | null
  clusterId?: string
  createdAt: string
  updatedAt: string
}

export interface DecayOutput {
  rawDecayed: number | null
  effectiveImpact: number | null
  decayFactor: number | null
  pricedInFactor: number | null
  effectiveHalfLifeHours: number | null
  decayModel: 'exponential' | 'power_law' | string
  pricedInMissing: boolean
  elapsedHours: number | null
  expired: boolean
}

export interface LeakageAssessment {
  preEventCar: number | null
  expectedCar: number | null
  pricedInRatio: number | null
  leakageDetected: boolean
  status: 'insufficient_data' | 'clean' | 'partial_priced_in' | 'high_leakage_warning' | string
  warning: string
}

export interface HorizonCarStats {
  sampleN: number | null
  insufficientSample: boolean
  median: number | null
  p25: number | null
  p75: number | null
  winRate: number | null
}

export interface EventStudyStats {
  sampleN: number | null
  insufficientSample: boolean
  note: string
  t1: HorizonCarStats
  t5: HorizonCarStats
  t20: HorizonCarStats
}

export interface CausalNode {
  id: number | null
  nodeKey: string
  nodeType: string
  name: string
  aliases: string[]
  validFrom: string
  validTo: string | null
}

export interface CausalEdge {
  id: number | null
  srcNodeId: number | null
  dstNodeId: number | null
  srcKey: string
  dstKey: string
  srcName: string
  dstName: string
  relationType: string
  polarity: number | null
  weight: number | null
  lagDays: number | null
  source: 'seed' | 'llm' | 'human' | string
  confidence: number | null
  validFrom: string
  validTo: string | null
  recordedAt: string
}

export interface CausalPathStep {
  edgeId: number | null
  srcNodeId: number | null
  srcKey: string
  srcName: string
  dstNodeId: number | null
  dstKey: string
  dstName: string
  relationType: string
  polarity: number | null
  weight: number | null
  lagDays: number | null
}

export interface PropagationHit {
  id: number | null
  profileId: number | null
  targetNodeId: number | null
  targetKey: string
  targetName: string
  targetType: string
  hopCount: number | null
  direction: number | null
  propagatedScore: number | null
  causalPath: CausalPathStep[]
  histCarT1: number | null
  histCarT5: number | null
  histCarT20: number | null
  histWinRate: number | null
  histSampleN: number | null
  insufficientSample: boolean
}

export interface EventImpactProfile {
  id: number | null
  clusterId: number | null
  threadId: number | null
  title: string
  taxonomyCode: string
  taxonomyCategory: string
  taxonomyName: string
  actOrThreat: 'ACT' | 'THREAT' | string
  credibilityTier: CredibilityTier | string
  credibilityWeight: number | null
  autoBuyAllowed: boolean
  noveltyScore: number | null
  surpriseScore: number | null
  mechanisms: string[]
  scope: string
  horizonType: HorizonType | string
  decayModel: 'exponential' | 'power_law' | string
  halfLifeHours: number | null
  initialMagnitude: number | null
  preEventCar: number | null
  pricedInRatio: number | null
  regimeAtEvent: string
  humanVerified: boolean
  createdAt: string
  updatedAt: string
  currentDecay: DecayOutput | null
  leakage: LeakageAssessment | null
  narrative: NarrativeThread | null
  propagations: PropagationHit[]
  eventStudy: EventStudyStats | null
  /** 收益率口径的影响结论；没有实测样本时其中的幅度为 null、证据等级 D。 */
  impact?: ImpactAssessment | null
}

export interface CausalGraphQuery extends CausalRequestOptions {
  asOf?: string
  root?: string
  nodeType?: string
  q?: string
  maxHops?: number
  magnitude?: number
  polarity?: 1 | -1
  limit?: number
  seed?: boolean
}

export interface CausalGraphResponse {
  asOf: string
  rootKey: string
  nodes: CausalNode[]
  edges: CausalEdge[]
  propagations: PropagationHit[]
}

export interface EdgeOverrideRequest {
  weight?: number
  polarity?: 1 | -1
  confidence?: number
  lag_days?: number
  disable?: boolean
  valid_to?: string
  actor?: string
  reason_code?: string
}

export interface EventAnalyzeRequest {
  cluster_id?: number
  title: string
  content?: string
  kind?: string
  source?: string
  sentiment?: number
  importance?: number
  publish_time?: string
  regime?: string
  pre_event_car?: number | null
  expected_total_car?: number | null
  priced_in_ratio?: number | null
  surprise_score?: number | null
  thread_key?: string
  mention_rank?: number
}

export interface EventCalibrationRequest {
  taxonomy_code?: string
  act_or_threat?: 'ACT' | 'THREAT'
  credibility_tier?: CredibilityTier
  horizon_type?: HorizonType
  decay_model?: 'exponential' | 'power_law'
  half_life_hours?: number
  initial_magnitude?: number
  pre_event_car?: number | null
  priced_in_ratio?: number | null
  surprise_score?: number | null
  mechanisms?: string[]
  scope?: string
  actor?: string
  reason_code?: string
}

export interface PolicySentencePair {
  removed: string
  added: string
  similarity: number | null
}

export interface PolicyDiffRecord {
  id: number | null
  sourceDocId: number | null
  prevDocId: number | null
  hawkishDovishDelta: number | null
  currStanceScore: number | null
  prevStanceScore: number | null
  addedPhrases: string[]
  removedPhrases: string[]
  changedPairs: PolicySentencePair[]
  pathSurpriseNote: string
  createdAt: string
}

export interface PolicyDiffRequest {
  source_doc_id?: number
  prev_doc_id?: number | null
  curr_text: string
  prev_text: string
  persist?: boolean
}

export interface HoldingShockDriver {
  profileId: number | null
  clusterId: number | null
  eventTitle: string
  taxonomyCode: string
  actOrThreat: string
  credibilityTier: string
  autoBuyAllowed: boolean
  matchType: string
  hopCount: number | null
  direction: number | null
  decayedShock: number | null
  targetNodeName: string
  leakageWarning: boolean
  /** 计入合并的比例：1 全额，0 为同一件事的转载。 */
  countedWeight?: number | null
}

export interface HoldingShockItem {
  symbol: string
  name: string
  book: string
  quantity: number | null
  marketValue: number | null
  netShockScore: number | null
  shockLabel: 'bullish' | 'bearish' | 'neutral' | 'unexposed' | string
  riskFlags: string[]
  drivers: HoldingShockDriver[]
  impact?: HoldingImpact | null
}

export interface HoldingShockReport {
  asOf: string
  book: string
  holdingCount: number | null
  exposedHoldingCount: number | null
  portfolioNetShock: number | null
  items: HoldingShockItem[]
}

function asRecord(v: unknown): RawRecord {
  return v && typeof v === 'object' && !Array.isArray(v) ? (v as RawRecord) : {}
}

function stringList(v: unknown): string[] {
  return Array.isArray(v) ? v.map((x) => String(x ?? '')).filter(Boolean) : []
}

function normalizeNarrative(raw: RawRecord): NarrativeThread {
  const profileRaw = pick<string | number>(raw, 'profileId', 'profile_id')
  const clusterRaw = pick<string | number>(raw, 'clusterId', 'cluster_id')
  const profileId = profileRaw != null && String(profileRaw).trim() !== '' ? String(profileRaw).trim() : undefined
  const clusterId = clusterRaw != null && String(clusterRaw).trim() !== '' ? String(clusterRaw).trim() : undefined
  return {
    id: num(pick(raw, 'id')),
    threadKey: pick<string>(raw, 'threadKey', 'thread_key') || '',
    title: pick<string>(raw, 'title') || '',
    taxonomyCode: pick<string>(raw, 'taxonomyCode', 'taxonomy_code') || '',
    lifecycleStage: pick<string>(raw, 'lifecycleStage', 'lifecycle_stage') || '',
    viralVelocity: num(pick(raw, 'viralVelocity', 'viral_velocity')),
    posteriorProb: num(pick(raw, 'posteriorProb', 'posterior_prob')),
    activeUntil: pick<string>(raw, 'activeUntil', 'active_until') || '',
    eventCount: num(pick(raw, 'eventCount', 'event_count')),
    effectiveImpact: num(pick(raw, 'effectiveImpact', 'effective_impact')),
    ...(profileId !== undefined ? { profileId } : {}),
    ...(clusterId !== undefined ? { clusterId } : {}),
    createdAt: pick<string>(raw, 'createdAt', 'created_at') || '',
    updatedAt: pick<string>(raw, 'updatedAt', 'updated_at') || '',
  }
}

function normalizeHorizonCar(raw: unknown): HorizonCarStats {
  const rec = asRecord(raw)
  const insufficient = Boolean(rec.insufficientSample ?? rec.insufficient_sample)
  return {
    sampleN: num(pick(rec, 'sampleN', 'sample_n')),
    insufficientSample: insufficient,
    median: insufficient ? null : num(pick(rec, 'median')),
    p25: insufficient ? null : num(pick(rec, 'p25')),
    p75: insufficient ? null : num(pick(rec, 'p75')),
    winRate: insufficient ? null : num(pick(rec, 'winRate', 'win_rate')),
  }
}

function normalizeEventStudy(raw: unknown): EventStudyStats | null {
  if (!raw || typeof raw !== 'object') return null
  const rec = raw as RawRecord
  return {
    sampleN: num(pick(rec, 'sampleN', 'sample_n')),
    insufficientSample: Boolean(rec.insufficientSample ?? rec.insufficient_sample),
    note: pick<string>(rec, 'note') || '',
    t1: normalizeHorizonCar(rec.t1),
    t5: normalizeHorizonCar(rec.t5),
    t20: normalizeHorizonCar(rec.t20),
  }
}

function normalizeNode(raw: RawRecord): CausalNode {
  const validTo = pick<string>(raw, 'validTo', 'valid_to')
  return {
    id: num(pick(raw, 'id')),
    nodeKey: pick<string>(raw, 'nodeKey', 'node_key') || '',
    nodeType: pick<string>(raw, 'nodeType', 'node_type') || '',
    name: pick<string>(raw, 'name') || '',
    aliases: stringList(raw.aliases),
    validFrom: pick<string>(raw, 'validFrom', 'valid_from') || '',
    validTo: validTo ? validTo : null,
  }
}

function normalizeEdge(raw: RawRecord): CausalEdge {
  const validTo = pick<string>(raw, 'validTo', 'valid_to')
  return {
    id: num(pick(raw, 'id')),
    srcNodeId: num(pick(raw, 'srcNodeId', 'src_node_id')),
    dstNodeId: num(pick(raw, 'dstNodeId', 'dst_node_id')),
    srcKey: pick<string>(raw, 'srcKey', 'src_key') || '',
    dstKey: pick<string>(raw, 'dstKey', 'dst_key') || '',
    srcName: pick<string>(raw, 'srcName', 'src_name') || '',
    dstName: pick<string>(raw, 'dstName', 'dst_name') || '',
    relationType: pick<string>(raw, 'relationType', 'relation_type') || '',
    polarity: num(pick(raw, 'polarity')),
    weight: num(pick(raw, 'weight')),
    lagDays: num(pick(raw, 'lagDays', 'lag_days')),
    source: pick<string>(raw, 'source') || '',
    confidence: num(pick(raw, 'confidence')),
    validFrom: pick<string>(raw, 'validFrom', 'valid_from') || '',
    validTo: validTo ? validTo : null,
    recordedAt: pick<string>(raw, 'recordedAt', 'recorded_at') || '',
  }
}

function normalizePathStep(raw: RawRecord): CausalPathStep {
  return {
    edgeId: num(pick(raw, 'edgeId', 'edge_id')),
    srcNodeId: num(pick(raw, 'srcNodeId', 'src_node_id')),
    srcKey: pick<string>(raw, 'srcKey', 'src_key') || '',
    srcName: pick<string>(raw, 'srcName', 'src_name') || '',
    dstNodeId: num(pick(raw, 'dstNodeId', 'dst_node_id')),
    dstKey: pick<string>(raw, 'dstKey', 'dst_key') || '',
    dstName: pick<string>(raw, 'dstName', 'dst_name') || '',
    relationType: pick<string>(raw, 'relationType', 'relation_type') || '',
    polarity: num(pick(raw, 'polarity')),
    weight: num(pick(raw, 'weight')),
    lagDays: num(pick(raw, 'lagDays', 'lag_days')),
  }
}

function normalizePropagationHit(raw: RawRecord): PropagationHit {
  return {
    id: num(pick(raw, 'id')),
    profileId: num(pick(raw, 'profileId', 'profile_id')),
    targetNodeId: num(pick(raw, 'targetNodeId', 'target_node_id')),
    targetKey: pick<string>(raw, 'targetKey', 'target_key') || '',
    targetName: pick<string>(raw, 'targetName', 'target_name') || '',
    targetType: pick<string>(raw, 'targetType', 'target_type') || '',
    hopCount: num(pick(raw, 'hopCount', 'hop_count')),
    direction: num(pick(raw, 'direction')),
    propagatedScore: num(pick(raw, 'propagatedScore', 'propagated_score')),
    causalPath: asList<RawRecord>(raw, 'causalPath', 'causal_path').map(normalizePathStep),
    histCarT1: num(pick(raw, 'histCarT1', 'hist_car_t1')),
    histCarT5: num(pick(raw, 'histCarT5', 'hist_car_t5')),
    histCarT20: num(pick(raw, 'histCarT20', 'hist_car_t20')),
    histWinRate: num(pick(raw, 'histWinRate', 'hist_win_rate')),
    histSampleN: num(pick(raw, 'histSampleN', 'hist_sample_n')),
    insufficientSample: Boolean(raw.insufficientSample ?? raw.insufficient_sample),
  }
}

function normalizeDecay(raw: unknown): DecayOutput | null {
  if (!raw || typeof raw !== 'object') return null
  const rec = raw as RawRecord
  return {
    rawDecayed: num(pick(rec, 'rawDecayed', 'raw_decayed')),
    effectiveImpact: num(
      pick(rec, 'effectiveImpact', 'effective_impact', 'currentImpact', 'current_impact', 'decayedImpact', 'decayed_impact'),
    ),
    decayFactor: num(pick(rec, 'decayFactor', 'decay_factor', 'rawFactor', 'raw_factor')),
    pricedInFactor: num(pick(rec, 'pricedInFactor', 'priced_in_factor', 'pricedInDiscount', 'priced_in_discount')),
    effectiveHalfLifeHours: num(pick(rec, 'effectiveHalfLifeHours', 'effective_half_life_hours')),
    decayModel: pick<string>(rec, 'decayModel', 'decay_model') || '',
    pricedInMissing: Boolean(rec.pricedInMissing ?? rec.priced_in_missing),
    elapsedHours: num(pick(rec, 'elapsedHours', 'elapsed_hours')),
    expired: Boolean(rec.expired),
  }
}

function normalizeLeakage(raw: unknown): LeakageAssessment | null {
  if (!raw || typeof raw !== 'object') return null
  const rec = raw as RawRecord
  const status = pick<string>(rec, 'leakageStatus', 'leakage_status', 'status') || ''
  const warningText =
    pick<string>(rec, 'leakageWarning', 'leakage_warning', 'note') ||
    (typeof rec.warning === 'string' ? rec.warning : '')
  const detectedRaw = rec.leakageDetected ?? rec.leakage_detected
  const leakageDetected =
    detectedRaw !== undefined
      ? Boolean(detectedRaw)
      : typeof rec.warning === 'boolean'
        ? rec.warning
        : status === 'high_leakage_warning'
  return {
    preEventCar: num(pick(rec, 'preEventCar', 'pre_event_car')),
    expectedCar: num(pick(rec, 'expectedCar', 'expected_car')),
    pricedInRatio: num(pick(rec, 'pricedInRatio', 'priced_in_ratio', 'ratio')),
    leakageDetected,
    status,
    warning: warningText,
  }
}

function normalizeEventImpact(raw: RawRecord): EventImpactProfile {
  return {
    id: num(pick(raw, 'id')),
    clusterId: num(pick(raw, 'clusterId', 'cluster_id')),
    threadId: num(pick(raw, 'threadId', 'thread_id')),
    title: pick<string>(raw, 'title') || '',
    taxonomyCode: pick<string>(raw, 'taxonomyCode', 'taxonomy_code') || '',
    taxonomyCategory: pick<string>(raw, 'taxonomyCategory', 'taxonomy_category') || '',
    taxonomyName: pick<string>(raw, 'taxonomyName', 'taxonomy_name') || '',
    actOrThreat: pick<string>(raw, 'actOrThreat', 'act_or_threat') || '',
    credibilityTier: pick<string>(raw, 'credibilityTier', 'credibility_tier') || '',
    credibilityWeight: num(pick(raw, 'credibilityWeight', 'credibility_weight')),
    autoBuyAllowed: Boolean(raw.autoBuyAllowed ?? raw.auto_buy_allowed),
    noveltyScore: num(pick(raw, 'noveltyScore', 'novelty_score')),
    surpriseScore: num(pick(raw, 'surpriseScore', 'surprise_score')),
    mechanisms: stringList(raw.mechanisms),
    scope: pick<string>(raw, 'scope') || '',
    horizonType: pick<string>(raw, 'horizonType', 'horizon_type') || '',
    decayModel: pick<string>(raw, 'decayModel', 'decay_model') || '',
    halfLifeHours: num(pick(raw, 'halfLifeHours', 'half_life_hours')),
    initialMagnitude: num(pick(raw, 'initialMagnitude', 'initial_magnitude')),
    preEventCar: num(pick(raw, 'preEventCar', 'pre_event_car')),
    pricedInRatio: num(pick(raw, 'pricedInRatio', 'priced_in_ratio')),
    regimeAtEvent: pick<string>(raw, 'regimeAtEvent', 'regime_at_event') || '',
    humanVerified: Boolean(raw.humanVerified ?? raw.human_verified),
    createdAt: pick<string>(raw, 'createdAt', 'created_at') || '',
    updatedAt: pick<string>(raw, 'updatedAt', 'updated_at') || '',
    currentDecay: normalizeDecay(raw.currentDecay ?? raw.current_decay),
    leakage: normalizeLeakage(raw.leakage),
    narrative: raw.narrative && typeof raw.narrative === 'object' ? normalizeNarrative(raw.narrative as RawRecord) : null,
    propagations: asList<RawRecord>(raw, 'propagations').map(normalizePropagationHit),
    eventStudy: normalizeEventStudy(raw.eventStudy ?? raw.event_study),
    impact: normalizeAssessment(raw.impact),
  }
}

function normalizePolicyDiff(raw: RawRecord): PolicyDiffRecord {
  return {
    id: num(pick(raw, 'id')),
    sourceDocId: num(pick(raw, 'sourceDocId', 'source_doc_id')),
    prevDocId: num(pick(raw, 'prevDocId', 'prev_doc_id')),
    hawkishDovishDelta: num(pick(raw, 'hawkishDovishDelta', 'hawkish_dovish_delta')),
    currStanceScore: num(pick(raw, 'currStanceScore', 'curr_stance_score')),
    prevStanceScore: num(pick(raw, 'prevStanceScore', 'prev_stance_score')),
    addedPhrases: stringList(raw.addedPhrases ?? raw.added_phrases),
    removedPhrases: stringList(raw.removedPhrases ?? raw.removed_phrases),
    changedPairs: asList<RawRecord>(raw, 'changedPairs', 'changed_pairs').map((p) => ({
      removed: pick<string>(p, 'removed') || '',
      added: pick<string>(p, 'added') || '',
      similarity: num(pick(p, 'similarity')),
    })),
    pathSurpriseNote: pick<string>(raw, 'pathSurpriseNote', 'path_surprise_note') || '',
    createdAt: pick<string>(raw, 'createdAt', 'created_at') || '',
  }
}

export async function listNarratives(
  opts: {
    stage?: string
    taxonomy?: string
    activeOnly?: boolean
    asOf?: string
    limit?: number
    signal?: AbortSignal
    timeoutMs?: number
  } = {},
): Promise<{ narratives: NarrativeThread[]; total: number }> {
  const data = asRecord(
    await callReq(
      '/api/intel/narratives',
      {
        query: {
          stage: opts.stage || undefined,
          taxonomy: opts.taxonomy || undefined,
          active_only: opts.activeOnly ? 'true' : undefined,
          as_of: opts.asOf || undefined,
          limit: opts.limit,
        },
      },
      opts,
    ),
  )
  const narratives = asList<RawRecord>(data, 'narratives', 'items').map(normalizeNarrative)
  return {
    narratives,
    total: num(pick(data, 'total')) ?? narratives.length,
  }
}

/** 事件编号种类：簇号、画像号、情报条目号三个序列会撞号，必须说清楚是哪一种。 */
export type EventIdType = 'cluster' | 'profile' | 'news'

export async function getEventImpact(
  id: number | string,
  opts: { asOf?: string; idType?: EventIdType; signal?: AbortSignal; timeoutMs?: number } = {},
): Promise<EventImpactProfile> {
  const data = asRecord(
    await callReq(
      `/api/intel/events/${encodeURIComponent(String(id))}/impact`,
      { query: { as_of: opts.asOf || undefined, id_type: opts.idType } },
      opts,
    ),
  )
  return normalizeEventImpact(data)
}

export async function analyzeEventImpact(
  req: EventAnalyzeRequest,
  opts?: CausalRequestOptions,
): Promise<EventImpactProfile> {
  const data = asRecord(await callReq('/api/intel/events/analyze', { method: 'POST', json: req }, opts))
  return normalizeEventImpact(data)
}

export async function calibrateEventImpact(
  id: number | string,
  req: EventCalibrationRequest,
  opts?: CausalRequestOptions & { idType?: EventIdType },
): Promise<EventImpactProfile> {
  const data = asRecord(
    await callReq(
      `/api/intel/events/${encodeURIComponent(String(id))}/calibrate`,
      { method: 'POST', json: opts?.idType ? { ...req, id_type: opts.idType } : req },
      opts,
    ),
  )
  return normalizeEventImpact(data)
}

export async function queryCausalGraph(opts: CausalGraphQuery = {}): Promise<CausalGraphResponse> {
  const data = asRecord(
    await callReq(
      '/api/intel/causal-graph',
      {
        query: {
          as_of: opts.asOf || undefined,
          root: opts.root || undefined,
          node_type: opts.nodeType || undefined,
          q: opts.q || undefined,
          max_hops: opts.maxHops,
          magnitude: opts.magnitude,
          polarity: opts.polarity,
          limit: opts.limit,
          seed: opts.seed ? 'true' : undefined,
        },
      },
      opts,
    ),
  )
  return {
    asOf: pick<string>(data, 'asOf', 'as_of') || '',
    rootKey: pick<string>(data, 'rootKey', 'root_key') || '',
    nodes: asList<RawRecord>(data, 'nodes').map(normalizeNode),
    edges: asList<RawRecord>(data, 'edges').map(normalizeEdge),
    propagations: asList<RawRecord>(data, 'propagations').map(normalizePropagationHit),
  }
}

export async function seedCausalGraph(
  opts?: CausalRequestOptions,
): Promise<{ nodesUpserted: number | null; edgesUpserted: number | null }> {
  const data = asRecord(await callReq('/api/intel/causal-graph/seed', { method: 'POST', json: {} }, opts))
  return {
    nodesUpserted: num(pick(data, 'nodesUpserted', 'nodes_upserted')),
    edgesUpserted: num(pick(data, 'edgesUpserted', 'edges_upserted')),
  }
}

export async function overrideCausalEdge(
  id: number | string,
  req: EdgeOverrideRequest,
  opts?: CausalRequestOptions,
): Promise<CausalEdge> {
  const data = asRecord(
    await callReq(
      `/api/intel/causal-graph/edges/${encodeURIComponent(String(id))}`,
      { method: 'PUT', json: req },
      opts,
    ),
  )
  return normalizeEdge(data)
}

export async function listPolicyDiffs(
  limit = 20,
  opts?: CausalRequestOptions,
): Promise<{ diffs: PolicyDiffRecord[]; total: number }> {
  const data = asRecord(await callReq('/api/intel/policy-diff', { query: { limit } }, opts))
  const diffs = asList<RawRecord>(data, 'diffs', 'items').map(normalizePolicyDiff)
  return {
    diffs,
    total: num(pick(data, 'total')) ?? diffs.length,
  }
}

export async function runPolicyDiff(
  req: PolicyDiffRequest,
  opts?: CausalRequestOptions,
): Promise<PolicyDiffRecord> {
  const data = asRecord(await callReq('/api/intel/policy-diff', { method: 'POST', json: req }, opts))
  return normalizePolicyDiff(data)
}

export async function getHoldingShock(
  opts: {
    book?: string
    asOf?: string
    lookbackHours?: number
    signal?: AbortSignal
    timeoutMs?: number
  } = {},
): Promise<HoldingShockReport> {
  const data = asRecord(
    await callReq(
      '/api/intel/holding-shock',
      {
        query: {
          book: bookParam(opts.book),
          as_of: opts.asOf || undefined,
          lookback_hours: opts.lookbackHours,
        },
      },
      opts,
    ),
  )
  const book = pick<string>(data, 'book') || ''
  return {
    asOf: pick<string>(data, 'asOf', 'as_of') || '',
    book: book === 'paper' ? 'sim' : book === 'all' ? '' : book,
    holdingCount: num(pick(data, 'holdingCount', 'holding_count')),
    exposedHoldingCount: num(pick(data, 'exposedHoldingCount', 'exposed_holding_count')),
    portfolioNetShock: num(pick(data, 'portfolioNetShock', 'portfolio_net_shock')),
    items: asList<RawRecord>(data, 'items').map((item) => ({
      symbol: pick<string>(item, 'symbol') || '',
      name: pick<string>(item, 'name') || '',
      book: (pick<string>(item, 'book') || '').replace(/^paper$/, 'sim'),
      quantity: num(pick(item, 'quantity')),
      marketValue: num(pick(item, 'marketValue', 'market_value')),
      netShockScore: num(pick(item, 'netShockScore', 'net_shock_score')),
      shockLabel: pick<string>(item, 'shockLabel', 'shock_label') || '',
      riskFlags: stringList(item.riskFlags ?? item.risk_flags),
      impact: normalizeHoldingImpact(item.impact),
      drivers: asList<RawRecord>(item, 'drivers').map((d) => ({
        profileId: num(pick(d, 'profileId', 'profile_id')),
        clusterId: num(pick(d, 'clusterId', 'cluster_id')),
        eventTitle: pick<string>(d, 'eventTitle', 'event_title') || '',
        taxonomyCode: pick<string>(d, 'taxonomyCode', 'taxonomy_code') || '',
        actOrThreat: pick<string>(d, 'actOrThreat', 'act_or_threat') || '',
        credibilityTier: pick<string>(d, 'credibilityTier', 'credibility_tier') || '',
        autoBuyAllowed: Boolean(d.autoBuyAllowed ?? d.auto_buy_allowed),
        matchType: pick<string>(d, 'matchType', 'match_type') || '',
        hopCount: num(pick(d, 'hopCount', 'hop_count')),
        direction: num(pick(d, 'direction')),
        decayedShock: num(pick(d, 'decayedShock', 'decayed_shock')),
        targetNodeName: pick<string>(d, 'targetNodeName', 'target_node_name') || '',
        leakageWarning: Boolean(d.leakageWarning ?? d.leakage_warning),
        countedWeight: num(pick(d, 'countedWeight', 'counted_weight')),
      })),
    })),
  }
}
