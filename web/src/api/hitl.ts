/**
 * 人机协同（HITL）L0–L3 自主等级、宏观总仓位旋钮、L2 5-Gate 异常裁决队列与 Override Alpha API。
 *
 * 严格遵循「没取到 ≠ 0」数据纪律：所有未评估的 PnL/Alpha/胜率与可选读数均保持 number | null。
 * 上游路由：backend/app/trade/internal/server/desk.go（经 admin gateway `/api/trade/hitl/*` 透传）。
 */
import { request } from '@/api/http'
import { asList, num, pick, type RawRecord } from '@/utils/format'

export type AutonomyLevel = 'L0' | 'L1' | 'L2' | 'L3'

export type HitlDecisionAction = 'approve' | 'halve' | 'adjust' | 'veto'

export type HitlTicketStatus = 'pending' | 'approved' | 'halved' | 'adjusted' | 'vetoed' | 'expired_cancelled'

export interface HitlGateHit {
  code: string
  name: string
  detail: string
  value: number | null
  threshold: number | null
}

/** 审批时可小幅修改的范围；null 表示这张单只能批准或否决。后端下单前会按同一范围再校验。 */
export interface HitlAdjustBounds {
  minVolume: number
  maxVolume: number
  minPrice: number
  maxPrice: number
}

export interface HitlTicket {
  bounds?: HitlAdjustBounds | null
  id: string
  signalId: string
  shadowDecisionId: number | null
  clientOrderId: string
  account: string
  symbol: string
  side: string
  price: number | null
  originalVolume: number | null
  decidedVolume: number | null
  strategy: string
  autonomyLevel: AutonomyLevel | string
  status: HitlTicketStatus | string
  triggers: HitlGateHit[]
  createdAt: string
  expiresAt: string
  remainingSeconds: number | null
  decidedBy: string
  decisionAction: string
  reasonCode: string
  note: string
  decidedAt: string | null
}

export interface HitlDecideRequest {
  action: HitlDecisionAction
  /** adjust 必填：改后限价与数量 */
  price?: number
  volume?: number
  actor?: string
  reason_code: string
  note?: string
}

export interface AutonomyConfig {
  level: AutonomyLevel | ''
  macroMaxPos: number | null
  bannedSectors: string[]
  geoPolicyShockThreshold: number | null
  disagreementThreshold: number | null
  greyZoneLow: number | null
  greyZoneHigh: number | null
  largeOrderNotional: number | null
  concentratedPosPct: number | null
  timeoutSeconds: number | null
  adjustVolumePct?: number | null
  adjustPricePct?: number | null
  adjustEffectiveAt?: string
  updatedBy: string
  updatedAt: string
}

export interface UpdateAutonomyRequest {
  level?: AutonomyLevel
  macro_max_pos?: number
  banned_sectors?: string[]
  geo_policy_shock_threshold?: number
  disagreement_threshold?: number
  grey_zone_low?: number
  grey_zone_high?: number
  large_order_notional?: number
  concentrated_pos_pct?: number
  timeout_seconds?: number
  adjust_volume_pct?: number
  adjust_price_pct?: number
  actor?: string
  reason_code?: string
}

export interface OverrideQuadrants {
  goodVeto: number | null
  missedWinner: number | null
  goodApprove: number | null
  badApprove: number | null
}

export interface OverrideReasonSummary {
  reasonCode: string
  count: number | null
  evaluatedCount: number | null
  meanAlphaT5: number | null
  positiveAlphaCount: number | null
}

export interface OverrideLogEntry {
  id: number | null
  targetType: string
  targetId: string
  actor: string
  action: string
  reasonCode: string
  beforeJson: RawRecord | null
  afterJson: RawRecord | null
  shadowPnlT1: number | null
  shadowPnlT5: number | null
  shadowPnlT20: number | null
  actualPnlT1: number | null
  actualPnlT5: number | null
  actualPnlT20: number | null
  overrideAlphaT5: number | null
  createdAt: string
}

export interface OverrideAlphaReport {
  totalOverrides: number | null
  evaluatedSamples: number | null
  pendingSamples: number | null
  meanOverrideAlphaT5: number | null
  cumulativeAlphaT5: number | null
  winRateT5: number | null
  quadrants: OverrideQuadrants
  byReasonCode: OverrideReasonSummary[]
  entries: OverrideLogEntry[]
}

export interface OverrideAlphaQuery {
  targetType?: string
  actor?: string
  reasonCode?: string
  limit?: number
}

export interface CashRepoPlanRequest {
  account?: string
  quotes?: Record<string, number>
}

const VALID_LEVELS = new Set<string>(['L0', 'L1', 'L2', 'L3'])

function asRecord(v: unknown): RawRecord {
  return v && typeof v === 'object' && !Array.isArray(v) ? (v as RawRecord) : {}
}

function stringList(v: unknown): string[] {
  return Array.isArray(v) ? v.map((x) => String(x ?? '')).filter(Boolean) : []
}

function normalizeLevel(raw: unknown): AutonomyLevel | '' {
  const s = String(raw ?? '').trim().toUpperCase()
  return VALID_LEVELS.has(s) ? (s as AutonomyLevel) : ''
}

function normalizeGateHit(raw: RawRecord): HitlGateHit {
  return {
    code: pick<string>(raw, 'code') || '',
    name: pick<string>(raw, 'name') || '',
    detail: pick<string>(raw, 'detail') || '',
    value: num(pick(raw, 'value')),
    threshold: num(pick(raw, 'threshold')),
  }
}

function normalizeBounds(v: unknown): HitlAdjustBounds | null {
  const raw = asRecord(v)
  const minVolume = num(raw.min_volume)
  const maxVolume = num(raw.max_volume)
  const minPrice = num(raw.min_price)
  const maxPrice = num(raw.max_price)
  if (minVolume == null || maxVolume == null || minPrice == null || maxPrice == null) return null
  return { minVolume, maxVolume, minPrice, maxPrice }
}

export function normalizeHitlTicket(raw: RawRecord): HitlTicket {
  const decidedAt = pick<string>(raw, 'decidedAt', 'decided_at')
  return {
    id: pick<string>(raw, 'id') || '',
    bounds: normalizeBounds(raw.bounds),
    signalId: pick<string>(raw, 'signalId', 'signal_id') || '',
    shadowDecisionId: num(pick(raw, 'shadowDecisionId', 'shadow_decision_id')),
    clientOrderId: pick<string>(raw, 'clientOrderId', 'client_order_id') || '',
    account: pick<string>(raw, 'account') || '',
    symbol: pick<string>(raw, 'symbol') || '',
    side: pick<string>(raw, 'side') || '',
    price: num(pick(raw, 'price')),
    originalVolume: num(pick(raw, 'originalVolume', 'original_volume')),
    decidedVolume: num(pick(raw, 'decidedVolume', 'decided_volume')),
    strategy: pick<string>(raw, 'strategy') || '',
    autonomyLevel: normalizeLevel(pick(raw, 'autonomyLevel', 'autonomy_level')) || (pick<string>(raw, 'autonomyLevel', 'autonomy_level') ?? ''),
    status: pick<string>(raw, 'status') || '',
    triggers: asList<RawRecord>(raw, 'triggers').map(normalizeGateHit),
    createdAt: pick<string>(raw, 'createdAt', 'created_at') || '',
    expiresAt: pick<string>(raw, 'expiresAt', 'expires_at') || '',
    remainingSeconds: num(pick(raw, 'remainingSeconds', 'remaining_seconds')),
    decidedBy: pick<string>(raw, 'decidedBy', 'decided_by') || '',
    decisionAction: pick<string>(raw, 'decisionAction', 'decision_action') || '',
    reasonCode: pick<string>(raw, 'reasonCode', 'reason_code') || '',
    note: pick<string>(raw, 'note') || '',
    decidedAt: decidedAt ? decidedAt : null,
  }
}

export function normalizeAutonomyConfig(raw: RawRecord): AutonomyConfig {
  return {
    level: normalizeLevel(pick(raw, 'level')),
    macroMaxPos: num(pick(raw, 'macroMaxPos', 'macro_max_pos')),
    bannedSectors: stringList(raw.bannedSectors ?? raw.banned_sectors),
    geoPolicyShockThreshold: num(pick(raw, 'geoPolicyShockThreshold', 'geo_policy_shock_threshold')),
    disagreementThreshold: num(pick(raw, 'disagreementThreshold', 'disagreement_threshold')),
    greyZoneLow: num(pick(raw, 'greyZoneLow', 'grey_zone_low')),
    greyZoneHigh: num(pick(raw, 'greyZoneHigh', 'grey_zone_high')),
    largeOrderNotional: num(pick(raw, 'largeOrderNotional', 'large_order_notional')),
    concentratedPosPct: num(pick(raw, 'concentratedPosPct', 'concentrated_pos_pct')),
    timeoutSeconds: num(pick(raw, 'timeoutSeconds', 'timeout_seconds')),
    adjustVolumePct: num(raw.adjust_volume_pct),
    adjustPricePct: num(raw.adjust_price_pct),
    adjustEffectiveAt: pick<string>(raw, 'adjust_effective_at') || '',
    updatedBy: pick<string>(raw, 'updatedBy', 'updated_by') || '',
    updatedAt: pick<string>(raw, 'updatedAt', 'updated_at') || '',
  }
}

function normalizeOverrideEntry(raw: RawRecord): OverrideLogEntry {
  const before = raw.beforeJson ?? raw.before_json
  const after = raw.afterJson ?? raw.after_json
  return {
    id: num(pick(raw, 'id')),
    targetType: pick<string>(raw, 'targetType', 'target_type') || '',
    targetId: pick<string>(raw, 'targetId', 'target_id') || '',
    actor: pick<string>(raw, 'actor') || '',
    action: pick<string>(raw, 'action') || '',
    reasonCode: pick<string>(raw, 'reasonCode', 'reason_code') || '',
    beforeJson: before && typeof before === 'object' ? (before as RawRecord) : null,
    afterJson: after && typeof after === 'object' ? (after as RawRecord) : null,
    shadowPnlT1: num(pick(raw, 'shadowPnlT1', 'shadow_pnl_t1')),
    shadowPnlT5: num(pick(raw, 'shadowPnlT5', 'shadow_pnl_t5')),
    shadowPnlT20: num(pick(raw, 'shadowPnlT20', 'shadow_pnl_t20')),
    actualPnlT1: num(pick(raw, 'actualPnlT1', 'actual_pnl_t1')),
    actualPnlT5: num(pick(raw, 'actualPnlT5', 'actual_pnl_t5')),
    actualPnlT20: num(pick(raw, 'actualPnlT20', 'actual_pnl_t20')),
    overrideAlphaT5: num(pick(raw, 'overrideAlphaT5', 'override_alpha_t5')),
    createdAt: pick<string>(raw, 'createdAt', 'created_at') || '',
  }
}

/** 获取当前挂起等待人工裁决的 L2 异常工单列表。 */
export async function listHitlPending(): Promise<HitlTicket[]> {
  const data = await request('/api/trade/hitl/pending')
  return asList<RawRecord>(data, 'pending', 'items').map(normalizeHitlTicket)
}

/** 对挂起工单提交人工裁决（approve / halve / veto + 归因码）。 */
export async function decideHitlTicket(id: string, req: HitlDecideRequest): Promise<HitlTicket> {
  const data = asRecord(
    await request(`/api/trade/hitl/${encodeURIComponent(id)}/decide`, {
      method: 'POST',
      json: req,
    }),
  )
  return normalizeHitlTicket(data)
}

/** 获取 Override Alpha 人机干预归因四象限报表。 */
export async function getOverrideAlpha(opts: OverrideAlphaQuery = {}): Promise<OverrideAlphaReport> {
  const data = asRecord(
    await request('/api/trade/hitl/override-alpha', {
      query: {
        target_type: opts.targetType || undefined,
        actor: opts.actor || undefined,
        reason_code: opts.reasonCode || undefined,
        limit: opts.limit,
      },
    }),
  )
  const q = asRecord(data.quadrants)
  return {
    totalOverrides: num(pick(data, 'totalOverrides', 'total_overrides')),
    evaluatedSamples: num(pick(data, 'evaluatedSamples', 'evaluated_samples')),
    pendingSamples: num(pick(data, 'pendingSamples', 'pending_samples')),
    meanOverrideAlphaT5: num(pick(data, 'meanOverrideAlphaT5', 'mean_override_alpha_t5')),
    cumulativeAlphaT5: num(pick(data, 'cumulativeAlphaT5', 'cumulative_alpha_t5')),
    winRateT5: num(pick(data, 'winRateT5', 'win_rate_t5')),
    quadrants: {
      goodVeto: num(pick(q, 'goodVeto', 'good_veto')),
      missedWinner: num(pick(q, 'missedWinner', 'missed_winner')),
      goodApprove: num(pick(q, 'goodApprove', 'good_approve')),
      badApprove: num(pick(q, 'badApprove', 'bad_approve')),
    },
    byReasonCode: asList<RawRecord>(data, 'byReasonCode', 'by_reason_code').map((row) => ({
      reasonCode: pick<string>(row, 'reasonCode', 'reason_code') || '',
      count: num(pick(row, 'count')),
      evaluatedCount: num(pick(row, 'evaluatedCount', 'evaluated_count')),
      meanAlphaT5: num(pick(row, 'meanAlphaT5', 'mean_alpha_t5')),
      positiveAlphaCount: num(pick(row, 'positiveAlphaCount', 'positive_alpha_count')),
    })),
    entries: asList<RawRecord>(data, 'entries').map(normalizeOverrideEntry),
  }
}

/** 读取当前 L0–L3 自主协同等级与宏观仓位旋钮配置。 */
export async function getAutonomyConfig(): Promise<AutonomyConfig> {
  const data = asRecord(await request('/api/trade/hitl/autonomy'))
  return normalizeAutonomyConfig(data)
}

/** 更新 L0–L3 自主协同等级 / 宏观总仓位旋钮 / 行业软禁买（写 human_override_log 审计）。 */
export async function updateAutonomyConfig(req: UpdateAutonomyRequest): Promise<AutonomyConfig> {
  const data = asRecord(await request('/api/trade/hitl/autonomy', { method: 'POST', json: req }))
  return normalizeAutonomyConfig(data)
}

export interface LedgerLine {
  volume: number | null
  fillPrice: number | null
  exitPrice: number | null
  cost: number | null
  pnl: number | null
  basis: string
  note: string
}

export interface LedgerRow {
  id: string
  at: string
  symbol: string
  side: string
  action: string
  reasonCode: string
  machinePrice: number | null
  machineVolume: number | null
  decidedPrice: number | null
  decidedVolume: number | null
  statusText: string
  status: string
  machine: LedgerLine | null
  actual: LedgerLine | null
  nothing: LedgerLine | null
  net: number | null
}

/** 干预账本：三条线与净贡献全部由后端结算，前端只展示，不再自己算。 */
export interface InterventionLedger {
  horizonDays: number | null
  minSamples: number | null
  interventions: number | null
  settled: number | null
  pending: number | null
  unresolved: number | null
  approvals: number | null
  timeouts: number | null
  timeoutNet: number | null
  machine: number | null
  actual: number | null
  nothing: number | null
  net: number | null
  netLow: number | null
  netHigh: number | null
  verdict: string
  verdictText: string
  rows: LedgerRow[]
}

function ledgerLine(v: unknown): LedgerLine | null {
  if (!v || typeof v !== 'object') return null
  const r = asRecord(v)
  return {
    volume: num(r.volume),
    fillPrice: num(r.fill_price),
    exitPrice: num(r.exit_price),
    cost: num(r.cost),
    pnl: num(r.pnl),
    basis: String(r.basis ?? ''),
    note: String(r.note ?? ''),
  }
}

export async function getInterventionLedger(account: 'SIM' | 'LIVE'): Promise<InterventionLedger> {
  const d = asRecord(await request('/api/trade/hitl/ledger', { query: { account } }))
  return {
    horizonDays: num(d.horizon_days),
    minSamples: num(d.min_samples),
    interventions: num(d.interventions),
    settled: num(d.settled),
    pending: num(d.pending),
    unresolved: num(d.unresolved),
    approvals: num(d.approvals),
    timeouts: num(d.timeouts),
    timeoutNet: num(d.timeout_net),
    machine: num(d.machine),
    actual: num(d.actual),
    nothing: num(d.nothing),
    net: num(d.net),
    netLow: num(d.net_low),
    netHigh: num(d.net_high),
    verdict: String(d.verdict ?? ''),
    verdictText: String(d.verdict_text ?? ''),
    rows: asList<RawRecord>(d, 'rows').map((r) => {
      const res = asRecord(r.result)
      return {
        id: String(r.id ?? ''),
        at: String(r.at ?? ''),
        symbol: String(r.symbol ?? ''),
        side: String(r.side ?? ''),
        action: String(r.action ?? ''),
        reasonCode: String(r.reason_code ?? ''),
        machinePrice: num(r.machine_price),
        machineVolume: num(r.machine_volume),
        decidedPrice: num(r.decided_price),
        decidedVolume: num(r.decided_volume),
        status: String(r.status ?? ''),
        statusText: String(r.status_text ?? ''),
        machine: ledgerLine(res.machine),
        actual: ledgerLine(res.actual),
        nothing: ledgerLine(res.nothing),
        net: num(res.net),
      }
    }),
  }
}

export interface SignalCaseItem {
  text: string
  source: string
}

export interface SignalCase {
  support: SignalCaseItem[]
  oppose: SignalCaseItem[]
  supportNote: string
  opposeNote: string
  wrongIf: string[]
  winRateText: string
  missing: string[]
}

/** 信号的正反证据。内容由后端按已落库事实给出，前端不补写、不改写。 */
export async function getSignalCase(signalId: string): Promise<SignalCase> {
  const d = asRecord(await request('/api/trade/hitl/case', { query: { signal_id: signalId } }))
  const items = (key: string) =>
    asList<RawRecord>(d, key).map((r) => ({ text: String(r.text ?? ''), source: String(r.source ?? '') }))
  return {
    support: items('support').slice(0, 3),
    oppose: items('oppose').slice(0, 3),
    supportNote: String(d.support_note ?? ''),
    opposeNote: String(d.oppose_note ?? ''),
    wrongIf: stringList(d.wrong_if),
    winRateText: String(asRecord(d.win_rate).text ?? ''),
    missing: stringList(d.missing),
  }
}

/** 预览 14:52–15:25 尾盘国债逆回购出借计划（只读干跑）。 */
export async function previewCashRepoPlan(req: CashRepoPlanRequest = {}): Promise<RawRecord> {
  const data = await request('/api/trade/cash-repo/plan', { method: 'POST', json: req })
  return asRecord(data)
}
