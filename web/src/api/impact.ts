/**
 * 影响因子引擎：今日影响五格、影响系数、预测成绩单、单条事件的传导链与反应曲线。
 * 上游：backend/app/intel/internal/server/impact_http.go（经 admin gateway 原样透传）。
 *
 * 数据纪律：没有历史样本时幅度为 null，界面写「只有经验判断」，不得用 0 或展示分顶替。
 */
import { request } from '@/api/http'
import { asList, num, pick, type RawRecord } from '@/utils/format'

export type EvidenceGrade = 'A' | 'B' | 'C' | 'D'
export type ImpactAction = 'notify' | 'block_open' | 'reduce' | 'boost'

export interface ImpactEstimate {
  meanBp: number
  /** 平均影响的 80% 区间。 */
  lo80: number | null
  hi80: number | null
  /** 单次实际走势的 80% 区间，含标的自身波动；判断看没看错用它。 */
  predLo80: number | null
  predHi80: number | null
  probPositive: number | null
}

export interface ImpactDecision {
  action: ImpactAction | string
  label: string
  reasons: string[]
  positionScale: number | null
  needConfirm: boolean
}

export interface ImpactTarget {
  kind: string
  code: string
  name: string
  direction: number
  path: string
  /** 传导方向有本地历史数据支持；false 为专家假设。 */
  verified: boolean
  remaining: ImpactEstimate | null
}

export interface ImpactAssessment {
  typeName: string
  scope: string
  scopeLabel: string
  targets: ImpactTarget[]
  mechanism: string
  affects: string
  direction: number | null
  directionSource: string
  magnitudeBp: number | null
  magnitude80: [number, number] | null
  remaining: ImpactEstimate | null
  horizonDays: number | null
  halfLifeDays: number | null
  halfLifeLo: number | null
  halfLifeHi: number | null
  halfLifeSource: 'measured' | 'prior' | 'uncertain' | string
  realizedShare: number | null
  grade: EvidenceGrade
  gradeLabel: string
  borrowed: boolean
  nEvents: number | null
  nDates: number | null
  upRatio: number | null
  literature: string
  decision: ImpactDecision | null
  missing: string[]
  note: string
}

export interface HoldingImpact {
  estimate: ImpactEstimate | null
  decision: ImpactDecision | null
  measured: number
  priorOnly: number
  note: string
}

export interface ImpactCellDriver {
  name: string
  value: number | null
  unit: string
  note: string
}

export interface ImpactEventRef {
  profileId: number | null
  title: string
  taxonomy: string
  direction: number
  path: string
}

export type ImpactCellKey = 'overseas' | 'policy' | 'geo' | 'funds' | 'mood'

export interface ImpactCell {
  key: ImpactCellKey | string
  label: string
  /** forecast 对后续的预计；state 只描述当前状态。 */
  kind: 'forecast' | 'state' | string
  direction: number | null
  headline: string
  meanBp: number | null
  lo80: number | null
  hi80: number | null
  target: string
  grade: EvidenceGrade
  gradeLabel: string
  validLabel: string
  dataDate: string
  stale: boolean
  drivers: ImpactCellDriver[]
  events: ImpactEventRef[]
  eventCount: number
  missing: string[]
}

export interface ImpactSector {
  key: string
  name: string
  direction: number
  strength: number
  estimate: ImpactEstimate | null
  grade: EvidenceGrade
  verified: boolean
  events: ImpactEventRef[]
}

export interface ImpactHolding {
  symbol: string
  name: string
  direction: number
  events: ImpactEventRef[]
  impact: HoldingImpact | null
  exposures: { type: string; value: number; source: string }[]
}

export interface ImpactToday {
  asOf: string
  session: string
  cells: ImpactCell[]
  sectors: ImpactSector[]
  holdings: ImpactHolding[]
  pending: boolean
  note: string
}

export interface CalibrationGroup {
  key: string
  label: string
  n: number
  nDates: number
  coverage80: number | null
  coverageLo: number | null
  coverageHi: number | null
  hitRate: number | null
  brier: number | null
  ready: boolean
  passed: boolean
  demote: boolean
  reasons: string[]
  pending: number
  voided: number
}

export interface ForecastRecord {
  id: string
  symbol: string
  name: string
  title: string
  issuedAt: string
  dueAt: string
  horizonDays: number | null
  pointBp: number | null
  lo80: number | null
  hi80: number | null
  status: string
  realizedBp: number | null
}

export interface CalibrationReport {
  overall: CalibrationGroup | null
  groups: CalibrationGroup[]
  recent: ForecastRecord[]
  tampered: number
  note: string
}

export interface ImpactCoef {
  label: string
  category: string
  horizon: number | null
  kind: string
  thetaBp: number | null
  seBp: number | null
  nEvents: number | null
  nDates: number | null
  grade: EvidenceGrade
  gradeLabel: string
  halfLife: number | null
}

export interface CurvePoint {
  day: number
  mean: number
  lo50: number
  hi50: number
  lo80: number
  hi80: number
}

export interface ImpactCurve {
  symbol: string
  name: string
  points: CurvePoint[]
  actual: { day: number; date: string; bp: number | null }[]
  nowDay: number | null
  horizon: number
  note: string
}

export interface ChainStock {
  symbol: string
  name: string
  role: 'holding' | 'leader' | 'core' | 'direct' | string
}

export interface ChainSector extends ImpactTarget {
  hops: number | null
  stocks: ChainStock[]
}

export interface ImpactChain {
  profileId: number | null
  title: string
  at: string
  assessment: ImpactAssessment | null
  stocks: ChainStock[]
  sectors: ChainSector[]
  hidden: number
  curve: ImpactCurve | null
}

function rec(v: unknown): RawRecord {
  return v && typeof v === 'object' && !Array.isArray(v) ? (v as RawRecord) : {}
}

function list(v: unknown): RawRecord[] {
  return Array.isArray(v) ? v.map(rec) : []
}

function strings(v: unknown): string[] {
  return Array.isArray(v) ? v.map((x) => String(x ?? '')).filter(Boolean) : []
}

function str(raw: RawRecord, key: string): string {
  const v = raw[key]
  return v == null ? '' : String(v)
}

function gradeOf(v: unknown): EvidenceGrade {
  return v === 'A' || v === 'B' || v === 'C' ? v : 'D'
}

function normalizeEstimate(raw: unknown): ImpactEstimate | null {
  const r = rec(raw)
  const mean = num(pick(r, 'mean_bp'))
  if (mean === null) return null
  return {
    meanBp: mean,
    lo80: num(pick(r, 'lo80_bp')),
    hi80: num(pick(r, 'hi80_bp')),
    predLo80: num(pick(r, 'pred_lo80_bp')),
    predHi80: num(pick(r, 'pred_hi80_bp')),
    probPositive: num(pick(r, 'prob_positive')),
  }
}

function normalizeDecision(raw: unknown): ImpactDecision | null {
  const r = rec(raw)
  if (!r.action) return null
  return {
    action: str(r, 'action'),
    label: str(r, 'action_label'),
    reasons: strings(r.reasons),
    positionScale: num(pick(r, 'position_scale')),
    needConfirm: r.need_confirm === true,
  }
}

function normalizeTarget(r: RawRecord): ImpactTarget {
  return {
    kind: str(r, 'kind'),
    code: str(r, 'code'),
    name: str(r, 'name') || str(r, 'code'),
    direction: num(pick(r, 'direction')) ?? 0,
    path: str(r, 'path'),
    verified: r.verified === true,
    remaining: normalizeEstimate(r.remaining),
  }
}

export function normalizeAssessment(raw: unknown): ImpactAssessment | null {
  const r = rec(raw)
  if (!r.evidence_grade) return null
  const band = Array.isArray(r.magnitude_80) ? r.magnitude_80.map((x) => num(x)) : []
  return {
    typeName: str(r, 'type_name'),
    scope: str(r, 'scope'),
    scopeLabel: str(r, 'scope_label'),
    targets: list(r.targets).map(normalizeTarget),
    mechanism: str(r, 'mechanism'),
    affects: str(r, 'affects'),
    direction: num(pick(r, 'direction')),
    directionSource: str(r, 'direction_source'),
    magnitudeBp: num(pick(r, 'magnitude_bp')),
    magnitude80: band.length === 2 && band[0] != null && band[1] != null ? [band[0], band[1]] : null,
    remaining: normalizeEstimate(r.remaining),
    horizonDays: num(pick(r, 'horizon_days')),
    halfLifeDays: num(pick(r, 'half_life_days')),
    halfLifeLo: num(pick(r, 'half_life_lo')),
    halfLifeHi: num(pick(r, 'half_life_hi')),
    halfLifeSource: str(r, 'half_life_source'),
    realizedShare: num(pick(r, 'realized_share')),
    grade: gradeOf(r.evidence_grade),
    gradeLabel: str(r, 'evidence_label'),
    borrowed: r.borrowed === true,
    nEvents: num(pick(r, 'n_events')),
    nDates: num(pick(r, 'n_dates')),
    upRatio: num(pick(r, 'up_ratio')),
    literature: str(r, 'literature'),
    decision: normalizeDecision(r.decision),
    missing: strings(r.missing),
    note: str(r, 'note'),
  }
}

export function normalizeHoldingImpact(raw: unknown): HoldingImpact | null {
  const r = rec(raw)
  if (!r.decision) return null
  return {
    estimate: normalizeEstimate(r.estimate),
    decision: normalizeDecision(r.decision),
    measured: num(pick(r, 'measured')) ?? 0,
    priorOnly: num(pick(r, 'prior_only')) ?? 0,
    note: str(r, 'note'),
  }
}

function normalizeEventRef(r: RawRecord): ImpactEventRef {
  return {
    profileId: num(pick(r, 'profile_id')),
    title: str(r, 'title'),
    taxonomy: str(r, 'taxonomy'),
    direction: num(pick(r, 'direction')) ?? 0,
    path: str(r, 'path'),
  }
}

function normalizeCell(r: RawRecord): ImpactCell {
  return {
    key: str(r, 'key'),
    label: str(r, 'label'),
    kind: str(r, 'kind'),
    direction: num(pick(r, 'direction')),
    headline: str(r, 'headline'),
    meanBp: num(pick(r, 'mean_bp')),
    lo80: num(pick(r, 'lo80_bp')),
    hi80: num(pick(r, 'hi80_bp')),
    target: str(r, 'target'),
    grade: gradeOf(r.grade),
    gradeLabel: str(r, 'grade_label'),
    validLabel: str(r, 'valid_label'),
    dataDate: str(r, 'data_date'),
    stale: r.stale === true,
    drivers: list(r.drivers).map((d) => ({ name: str(d, 'name'), value: num(pick(d, 'value')), unit: str(d, 'unit'), note: str(d, 'note') })),
    events: list(r.events).map(normalizeEventRef),
    eventCount: num(pick(r, 'event_count')) ?? 0,
    missing: strings(r.missing),
  }
}

function normalizeCalibration(raw: unknown): CalibrationGroup | null {
  const r = rec(raw)
  if (!r.key) return null
  const n = num(pick(r, 'n')) ?? 0
  // 一条都没对账时后端各项为 0，这里还原成「没有」，不能显示成覆盖率 0%。
  const scored = (key: string) => (n > 0 ? num(pick(r, key)) : null)
  return {
    key: str(r, 'key'),
    label: str(r, 'label'),
    n,
    nDates: num(pick(r, 'n_dates')) ?? 0,
    coverage80: scored('coverage80'),
    coverageLo: scored('coverage_lo'),
    coverageHi: scored('coverage_hi'),
    hitRate: scored('hit_rate'),
    brier: scored('brier'),
    ready: r.ready === true,
    passed: r.passed === true,
    demote: r.demote === true,
    reasons: strings(r.reasons),
    pending: num(pick(r, 'pending')) ?? 0,
    voided: num(pick(r, 'voided')) ?? 0,
  }
}

function normalizeStock(r: RawRecord): ChainStock {
  return { symbol: str(r, 'symbol'), name: str(r, 'name') || str(r, 'symbol'), role: str(r, 'role') }
}

function normalizeCurve(raw: unknown): ImpactCurve | null {
  const r = rec(raw)
  if (!r.symbol) return null
  const points: CurvePoint[] = []
  for (const p of list(r.points)) {
    const [day, mean, lo50, hi50, lo80, hi80] = ['day', 'mean_bp', 'lo50_bp', 'hi50_bp', 'lo80_bp', 'hi80_bp'].map((k) => num(p[k]))
    if (day != null && mean != null && lo50 != null && hi50 != null && lo80 != null && hi80 != null) {
      points.push({ day, mean, lo50, hi50, lo80, hi80 })
    }
  }
  return {
    symbol: str(r, 'symbol'),
    name: str(r, 'name') || str(r, 'symbol'),
    points,
    actual: list(r.actual).map((a) => ({ day: num(pick(a, 'day')) ?? 0, date: str(a, 'date'), bp: num(pick(a, 'car_bp')) })),
    nowDay: num(pick(r, 'now_day')),
    horizon: num(pick(r, 'horizon')) ?? 20,
    note: str(r, 'note'),
  }
}

/** 界面用 sim / 空串，后端账本名是 paper / all。 */
export function bookParam(book?: string): string {
  if (!book) return 'all'
  return book === 'sim' ? 'paper' : book
}

export interface ImpactRequestOptions {
  signal?: AbortSignal
  timeoutMs?: number
}

export async function getImpactToday(opts: ImpactRequestOptions & { book?: string; asOf?: string } = {}): Promise<ImpactToday> {
  const r = rec(
    await request('/api/intel/impact/today', {
      query: { book: bookParam(opts.book), as_of: opts.asOf || undefined },
      signal: opts.signal,
      timeoutMs: opts.timeoutMs,
    }),
  )
  return {
    asOf: str(r, 'as_of'),
    session: str(r, 'session'),
    cells: asList<RawRecord>(r, 'cells').map(normalizeCell),
    sectors: asList<RawRecord>(r, 'sectors').map((s) => ({
      key: str(s, 'key'),
      name: str(s, 'name'),
      direction: num(pick(s, 'direction')) ?? 0,
      strength: num(pick(s, 'strength')) ?? 0,
      estimate: normalizeEstimate(s.estimate),
      grade: gradeOf(s.grade),
      verified: s.verified === true,
      events: list(s.events).map(normalizeEventRef),
    })),
    holdings: asList<RawRecord>(r, 'holdings').map((h) => ({
      symbol: str(h, 'symbol'),
      name: str(h, 'name') || str(h, 'symbol'),
      direction: num(pick(h, 'direction')) ?? 0,
      events: list(h.events).map(normalizeEventRef),
      impact: normalizeHoldingImpact(h.impact),
      exposures: list(h.exposures).flatMap((e) => {
        const value = num(pick(e, 'value'))
        return value === null ? [] : [{ type: str(e, 'exposure_type'), value, source: str(e, 'source') }]
      }),
    })),
    pending: r.pending === true,
    note: str(r, 'note'),
  }
}

export async function getImpactCalibration(opts: ImpactRequestOptions = {}): Promise<CalibrationReport> {
  const r = rec(await request('/api/intel/impact/calibration', { signal: opts.signal, timeoutMs: opts.timeoutMs }))
  return {
    overall: normalizeCalibration(r.overall),
    groups: list(r.groups).flatMap((g) => normalizeCalibration(g) ?? []),
    recent: list(r.recent).map((f) => ({
      id: str(f, 'id'),
      symbol: str(f, 'symbol'),
      name: str(f, 'name') || str(f, 'symbol'),
      title: str(f, 'title'),
      issuedAt: str(f, 'issued_at'),
      dueAt: str(f, 'due_at'),
      horizonDays: num(pick(f, 'horizon_days')),
      pointBp: num(pick(f, 'point_bp')),
      lo80: num(pick(f, 'pred_lo80_bp')),
      hi80: num(pick(f, 'pred_hi80_bp')),
      status: str(f, 'status'),
      realizedBp: num(pick(f, 'realized_bp')),
    })),
    tampered: num(pick(r, 'tampered')) ?? 0,
    note: str(r, 'note'),
  }
}

export async function getImpactCoefs(
  opts: ImpactRequestOptions & { category?: string; horizon?: number; kind?: 'explain' | 'act'; grade?: EvidenceGrade } = {},
): Promise<{ rows: ImpactCoef[]; note: string }> {
  const r = rec(
    await request('/api/intel/impact/coefs', {
      query: { category: opts.category, horizon: opts.horizon, kind: opts.kind, grade: opts.grade },
      signal: opts.signal,
      timeoutMs: opts.timeoutMs,
    }),
  )
  const bp = (v: number | null) => (v === null ? null : v * 1e4)
  return {
    rows: list(r.rows).map((c) => ({
      label: str(c, 'label'),
      category: str(c, 'category'),
      horizon: num(pick(c, 'horizon')),
      kind: str(c, 'kind'),
      thetaBp: bp(num(pick(c, 'theta_post'))),
      seBp: bp(num(pick(c, 'se_post'))),
      nEvents: num(pick(c, 'n_events')),
      nDates: num(pick(c, 'n_dates')),
      grade: gradeOf(c.grade),
      gradeLabel: str(c, 'grade_label'),
      halfLife: num(pick(c, 'half_life')),
    })),
    note: str(r, 'note'),
  }
}

export async function getImpactChain(
  id: number | string,
  opts: ImpactRequestOptions & { idType?: 'cluster' | 'profile' | 'news'; asOf?: string } = {},
): Promise<ImpactChain> {
  const r = rec(
    await request(`/api/intel/impact/chain/${encodeURIComponent(String(id))}`, {
      query: { id_type: opts.idType ?? 'profile', as_of: opts.asOf || undefined },
      signal: opts.signal,
      timeoutMs: opts.timeoutMs,
    }),
  )
  return {
    profileId: num(pick(r, 'profile_id')),
    title: str(r, 'title'),
    at: str(r, 'at'),
    assessment: normalizeAssessment(r.assessment),
    stocks: list(r.stocks).map(normalizeStock),
    sectors: list(r.sectors).map((s) => ({ ...normalizeTarget(s), hops: num(pick(s, 'hops')), stocks: list(s.stocks).map(normalizeStock) })),
    hidden: num(pick(r, 'hidden')) ?? 0,
    curve: normalizeCurve(r.curve),
  }
}
