/**
 * 叙事冲击雷达、半衰期衰减曲线与人工一键校准纯函数工具（曜石 Obsidian）。
 * 严守「没取到 ≠ 0」数据纪律：任何缺失统计值一律保持 null，绝不伪造 0。
 */
import type {
  CredibilityTier,
  EventCalibrationRequest,
  EventImpactProfile,
  NarrativeThread,
} from '@/api/causal'
import type { BadgeTone } from '@/ui/NtBadge.vue'

export type RadarSortMode = 'impact' | 'time'

export type RadarFilterMode = 'all' | 'gpra' | 'leakage' | 'no_t4'

export type NarrativeStageFilter = 'all' | 'budding' | 'accelerating' | 'consensus' | 'crowded' | 'fading'

export const NARRATIVE_STAGE_FILTERS: ReadonlyArray<{ value: NarrativeStageFilter; label: string }> = [
  { value: 'all', label: '全阶段' },
  { value: 'budding', label: '萌芽' },
  { value: 'accelerating', label: '加速' },
  { value: 'consensus', label: '共识' },
  { value: 'crowded', label: '拥挤' },
  { value: 'fading', label: '退潮' },
] as const

export type CalibrationPresetKey = 'priced_in' | 'rumor' | 'red_alert'

export interface CalibrationPreset {
  key: CalibrationPresetKey
  label: string
  shortLabel: string
  danger?: boolean
  buildRequest: (actor?: string) => EventCalibrationRequest
}

export const CALIBRATION_PRESETS: Record<CalibrationPresetKey, CalibrationPreset> = {
  priced_in: {
    key: 'priced_in',
    label: '标为已定价 (Priced-in 95%)',
    shortLabel: '标为已定价',
    buildRequest: (actor) => ({
      priced_in_ratio: 0.95,
      actor: actor || undefined,
      reason_code: 'human_mark_priced_in',
    }),
  },
  rumor: {
    key: 'rumor',
    label: '标为小作文 (降级 T4 · 禁自动买)',
    shortLabel: '小作文',
    danger: true,
    buildRequest: (actor) => ({
      credibility_tier: 'T4',
      act_or_threat: 'THREAT',
      actor: actor || undefined,
      reason_code: 'human_mark_rumor_t4',
    }),
  },
  red_alert: {
    key: 'red_alert',
    label: '升级红警 (GPRA 实锤 · 强度 90)',
    shortLabel: '升级红警',
    danger: true,
    buildRequest: (actor) => ({
      act_or_threat: 'ACT',
      initial_magnitude: 90,
      actor: actor || undefined,
      reason_code: 'human_escalate_red_alert',
    }),
  },
}

export const NARRATIVE_STAGE_LABEL: Record<string, string> = {
  budding: '萌芽',
  accelerating: '加速',
  consensus: '共识',
  crowded: '拥挤',
  fading: '退潮',
}

export function narrativeStageLabel(stage: string | undefined): string {
  if (!stage) return '—'
  return NARRATIVE_STAGE_LABEL[stage.toLowerCase()] || stage
}

export function narrativeStageTone(stage: string | undefined): BadgeTone {
  switch ((stage || '').toLowerCase()) {
    case 'accelerating':
      return 'up'
    case 'crowded':
      return 'warn'
    case 'fading':
      return 'down'
    case 'consensus':
      return 'accent'
    default:
      return 'neutral'
  }
}

export interface SeverityMeta {
  level: 'red' | 'high' | 'medium' | 'low' | 'unknown'
  label: string
  tone: BadgeTone
}

/** 严重度分级：红警 >=80，高优 >=60，中度 >=35，低噪 <35；缺失返回 unknown。 */
export function severityOf(impactScore: number | null, importance?: number | null): SeverityMeta {
  if (impactScore !== null && Number.isFinite(impactScore)) {
    const abs = Math.abs(impactScore)
    if (abs >= 80) return { level: 'red', label: '红警', tone: 'danger' }
    if (abs >= 60) return { level: 'high', label: '高优', tone: 'warn' }
    if (abs >= 35) return { level: 'medium', label: '中度', tone: 'accent' }
    return { level: 'low', label: '低噪', tone: 'neutral' }
  }
  if (importance !== null && importance !== undefined && Number.isFinite(importance)) {
    if (importance >= 5) return { level: 'red', label: '红警', tone: 'danger' }
    if (importance >= 4) return { level: 'high', label: '高优', tone: 'warn' }
    if (importance >= 3) return { level: 'medium', label: '中度', tone: 'accent' }
    return { level: 'low', label: '低噪', tone: 'neutral' }
  }
  return { level: 'unknown', label: '—', tone: 'neutral' }
}

export interface GprBadgeMeta {
  code: 'GPRA' | 'GPRT'
  label: string
  tone: BadgeTone
}

export function gprBadgeOf(actOrThreat: string | undefined): GprBadgeMeta | null {
  const norm = (actOrThreat || '').trim().toUpperCase()
  if (norm === 'ACT' || norm === 'GPRA') {
    return { code: 'GPRA', label: '实锤 GPRA', tone: 'accent' }
  }
  if (norm === 'THREAT' || norm === 'GPRT') {
    return { code: 'GPRT', label: '威胁 GPRT', tone: 'warn' }
  }
  return null
}

export interface TierBadgeMeta {
  tier: CredibilityTier | string
  label: string
  tone: BadgeTone
  blockedAutoBuy: boolean
}

export function credibilityTierBadge(tier: string | undefined, autoBuyAllowed?: boolean): TierBadgeMeta | null {
  const norm = (tier || '').trim().toUpperCase()
  if (!norm) return null
  if (norm === 'T1' || norm === 'A') {
    return { tier: 'T1', label: 'T1', tone: 'accent', blockedAutoBuy: autoBuyAllowed === false }
  }
  if (norm === 'T2' || norm === 'B') {
    return { tier: 'T2', label: 'T2', tone: 'success', blockedAutoBuy: autoBuyAllowed === false }
  }
  if (norm === 'T3' || norm === 'C') {
    return { tier: 'T3', label: 'T3', tone: 'neutral', blockedAutoBuy: autoBuyAllowed === false }
  }
  if (norm === 'T4') {
    return { tier: 'T4', label: 'T4 小作文', tone: 'danger', blockedAutoBuy: true }
  }
  return { tier: norm, label: norm, tone: 'neutral', blockedAutoBuy: autoBuyAllowed === false }
}

/** 将 Priced-in 比率规范到 0..100 百分数；缺失返回 null（绝不伪造 0）。 */
export function normalizePricedInPct(raw: number | null | undefined): number | null {
  if (raw === null || raw === undefined || !Number.isFinite(raw)) return null
  const pct = Math.abs(raw) <= 1.5 ? raw * 100 : raw
  return Math.max(0, Math.min(100, Math.round(pct)))
}

/** 将贝叶斯后验概率 P(H|E) 规范到 0..100 百分数；缺失返回 null（绝不伪造 0）。 */
export function normalizePosteriorPct(raw: number | null | undefined): number | null {
  if (raw === null || raw === undefined || !Number.isFinite(raw)) return null
  if (raw < 0) return null
  const pct = raw <= 1 ? raw * 100 : raw
  return Math.max(0, Math.min(100, Math.round(pct)))
}

/** Pre-Event Leakage 判定：后端显式告警或 Priced-in > 60%。 */
export function isPreEventLeakageHigh(profile: EventImpactProfile | null | undefined): boolean {
  if (!profile) return false
  if (profile.leakage?.leakageDetected) return true
  if (profile.leakage?.status === 'high_leakage_warning') return true
  const pct = normalizePricedInPct(profile.leakage?.pricedInRatio ?? profile.pricedInRatio)
  return pct !== null && pct > 60
}

/**
 * 计算半衰期衰减曲线点列（用于 NtSparkline）。
 * - 指数衰减（PULSE/SWING）：I(t) = M0 * exp(-ln(2)/tau * t) * pricedInFactor
 * - 幂律衰减（CYCLE/STRUCTURAL）：I(t) = M0 / (1 + alpha*t)^beta * pricedInFactor
 * 若缺少初始强度或半衰期参数，返回空数组（NtSparkline 显式占位，不伪造曲线）。
 */
export function buildHalfLifeSparkline(
  profile: EventImpactProfile | null | undefined,
  samples = 8,
): number[] {
  if (!profile) return []
  const halfLife = profile.currentDecay?.effectiveHalfLifeHours ?? profile.halfLifeHours
  const initial = profile.initialMagnitude
  if (halfLife === null || !Number.isFinite(halfLife) || halfLife <= 0) return []
  if (initial === null || !Number.isFinite(initial) || initial === 0) return []

  const pricedInFactor =
    profile.currentDecay?.pricedInFactor !== null &&
    profile.currentDecay?.pricedInFactor !== undefined &&
    Number.isFinite(profile.currentDecay.pricedInFactor)
      ? Math.max(0.05, Math.min(1, profile.currentDecay.pricedInFactor))
      : (() => {
          const pct = normalizePricedInPct(profile.leakage?.pricedInRatio ?? profile.pricedInRatio)
          return pct === null ? 1 : Math.max(0.05, 1 - 0.8 * (pct / 100))
        })()

  const model = (profile.currentDecay?.decayModel || profile.decayModel || '').toLowerCase()
  const isPowerLaw =
    model === 'power_law' || profile.horizonType === 'CYCLE' || profile.horizonType === 'STRUCTURAL'

  const horizonEnd = Math.max(halfLife * 3, (profile.currentDecay?.elapsedHours ?? 0) * 1.25)
  const count = Math.max(4, samples)
  const out: number[] = []
  const m0 = Math.abs(initial) * pricedInFactor
  const beta = 0.7
  const alpha = (Math.pow(2, 1 / beta) - 1) / halfLife

  for (let i = 0; i < count; i++) {
    const t = (horizonEnd * i) / (count - 1)
    const val = isPowerLaw
      ? m0 / Math.pow(1 + alpha * t, beta)
      : m0 * Math.exp((-Math.LN2 / halfLife) * t)
    out.push(Number(val.toFixed(2)))
  }
  return out
}

export function formatHalfLife(hours: number | null | undefined): string | null {
  if (hours === null || hours === undefined || !Number.isFinite(hours) || hours <= 0) return null
  if (hours >= 24) {
    const days = hours / 24
    return `${Number.isInteger(days) ? days : days.toFixed(1)}d`
  }
  return `${Math.round(hours)}h`
}

/** 格式化叙事传播速度（如 2.8x/h）；缺失或非有限返回 null（没取到 ≠ 0）。 */
export function formatViralVelocity(val: number | null | undefined): string | null {
  if (val === null || val === undefined || !Number.isFinite(val)) return null
  return `${val.toFixed(1)}x/h`
}

/** 计算当前已过时间在半衰期曲线横轴上的位置百分比（0..100）；缺参返回 null。 */
export function computeElapsedProgressPct(profile: EventImpactProfile | null | undefined): number | null {
  if (!profile) return null
  const halfLife = profile.currentDecay?.effectiveHalfLifeHours ?? profile.halfLifeHours
  const elapsed = profile.currentDecay?.elapsedHours
  if (halfLife === null || !Number.isFinite(halfLife) || halfLife <= 0) return null
  if (elapsed === null || elapsed === undefined || !Number.isFinite(elapsed) || elapsed < 0) return null
  const horizonEnd = Math.max(halfLife * 3, elapsed * 1.25)
  if (horizonEnd <= 0) return null
  return Math.max(0, Math.min(100, Math.round((elapsed / horizonEnd) * 100)))
}

export interface NarrativeRadarItem {
  key: string
  profileId: number | null
  clusterId: number | null
  threadId: number | null
  threadKey: string
  title: string
  taxonomyCode: string
  lifecycleStage: string
  updatedAt: string
  eventCount: number | null
  posteriorProb: number | null
  posteriorPct: number | null
  viralVelocity: number | null
  effectiveImpact: number | null
  rawDecayed: number | null
  initialMagnitude: number | null
  actOrThreat: string
  credibilityTier: string
  autoBuyAllowed: boolean
  noveltyScore: number | null
  pricedInPct: number | null
  leakageHigh: boolean
  leakageWarning: string
  halfLifeHours: number | null
  elapsedHours: number | null
  elapsedProgressPct: number | null
  decayModel: string
  decaySeries: number[]
  humanVerified: boolean
  profile: EventImpactProfile | null
  thread: NarrativeThread | null
  isLowNoveltyRepeat: boolean
}

function normalizeNoveltyPct(score: number | null | undefined): number | null {
  if (score === null || score === undefined || !Number.isFinite(score)) return null
  return score <= 1 && score >= 0 ? score * 100 : score
}

function titleStem(raw: string): string {
  return raw
    .toLowerCase()
    .replace(/[\s\-_·,:：;；()（）[\]【】""'']/g, '')
    .slice(0, 18)
}

function profileMatchesThread(profile: EventImpactProfile, thread: NarrativeThread): boolean {
  if (thread.id != null && profile.threadId != null) {
    return profile.threadId === thread.id
  }
  if (thread.threadKey && profile.narrative?.threadKey) {
    return profile.narrative.threadKey === thread.threadKey
  }
  return true
}

/**
 * 合并叙事线程与事件 9 维画像，生成雷达卡片列表并自动标记低新颖度重复项。
 * 严禁将 NarrativeThread.id 当作 EventImpactProfile.id 裸键匹配，避免跨叙事画像污染。
 */
export function buildRadarItems(
  threads: NarrativeThread[],
  profilesByKey: Record<string, EventImpactProfile>,
): NarrativeRadarItem[] {
  const rawList: NarrativeRadarItem[] = threads.map((t) => {
    const key = t.threadKey || (t.id != null ? `thread-${t.id}` : t.title)
    const candidate =
      (t.threadKey ? profilesByKey[t.threadKey] : undefined) ||
      (t.id != null ? profilesByKey[`thread-${t.id}`] : undefined) ||
      null
    const profile = candidate && profileMatchesThread(candidate, t) ? candidate : null

    const effectiveImpact =
      t.effectiveImpact ?? profile?.currentDecay?.effectiveImpact ?? profile?.currentDecay?.rawDecayed ?? null
    const pricedInPct = normalizePricedInPct(profile?.leakage?.pricedInRatio ?? profile?.pricedInRatio)
    const halfLifeHours = profile?.currentDecay?.effectiveHalfLifeHours ?? profile?.halfLifeHours ?? null
    const noveltyPct = normalizeNoveltyPct(profile?.noveltyScore)

    return {
      key,
      profileId: profile?.id ?? (Number.isSafeInteger(Number(t.profileId)) && Number(t.profileId) > 0 ? Number(t.profileId) : null),
      clusterId: profile?.clusterId ?? (Number.isSafeInteger(Number(t.clusterId)) && Number(t.clusterId) > 0 ? Number(t.clusterId) : null),
      threadId: t.id,
      threadKey: t.threadKey,
      title: profile?.title || t.title || t.threadKey || '未命名叙事',
      taxonomyCode: profile?.taxonomyCode || t.taxonomyCode || '',
      lifecycleStage: t.lifecycleStage || '',
      updatedAt: profile?.updatedAt || t.updatedAt || t.createdAt || '',
      eventCount: t.eventCount,
      posteriorProb: t.posteriorProb,
      posteriorPct: normalizePosteriorPct(t.posteriorProb),
      viralVelocity: t.viralVelocity,
      effectiveImpact,
      rawDecayed: profile?.currentDecay?.rawDecayed ?? null,
      initialMagnitude: profile?.initialMagnitude ?? null,
      actOrThreat: profile?.actOrThreat || '',
      credibilityTier: profile?.credibilityTier || '',
      autoBuyAllowed: profile ? profile.autoBuyAllowed : true,
      noveltyScore: noveltyPct,
      pricedInPct,
      leakageHigh: isPreEventLeakageHigh(profile),
      leakageWarning: profile?.leakage?.warning || '',
      halfLifeHours,
      elapsedHours: profile?.currentDecay?.elapsedHours ?? null,
      elapsedProgressPct: computeElapsedProgressPct(profile),
      decayModel: profile?.currentDecay?.decayModel || profile?.decayModel || '',
      decaySeries: buildHalfLifeSparkline(profile),
      humanVerified: Boolean(profile?.humanVerified),
      profile,
      thread: t,
      isLowNoveltyRepeat: (noveltyPct !== null && noveltyPct < 45) || Boolean(profile?.currentDecay?.expired),
    }
  })

  // 补充仅有 profile 但不在 narrative_thread 列表里的活跃事件（按 profile.id / threadKey 严格去重）
  const seenKeys = new Set<string>(rawList.map((r) => r.key))
  const seenThreadKeys = new Set<string>(rawList.map((r) => r.threadKey).filter(Boolean))
  const seenProfileIds = new Set<number>(rawList.map((r) => r.profileId).filter((id): id is number => id != null))
  for (const [key, profile] of Object.entries(profilesByKey)) {
    const pThreadKey = profile.narrative?.threadKey || ''
    const canonicalKey =
      pThreadKey ||
      (profile.threadId != null ? `thread-${profile.threadId}` : profile.id != null ? `profile-${profile.id}` : key)
    if (seenKeys.has(key) || seenKeys.has(canonicalKey)) continue
    if (pThreadKey && seenThreadKeys.has(pThreadKey)) continue
    if (profile.id != null && seenProfileIds.has(profile.id)) continue

    seenKeys.add(key)
    seenKeys.add(canonicalKey)
    if (pThreadKey) seenThreadKeys.add(pThreadKey)
    if (profile.id != null) seenProfileIds.add(profile.id)

    const effectiveImpact =
      profile.currentDecay?.effectiveImpact ?? profile.currentDecay?.rawDecayed ?? profile.initialMagnitude ?? null
    const pricedInPct = normalizePricedInPct(profile.leakage?.pricedInRatio ?? profile.pricedInRatio)
    const halfLifeHours = profile.currentDecay?.effectiveHalfLifeHours ?? profile.halfLifeHours ?? null
    const noveltyPct = normalizeNoveltyPct(profile.noveltyScore)
    rawList.push({
      key: canonicalKey,
      profileId: profile.id,
      clusterId: profile.clusterId,
      threadId: profile.threadId,
      threadKey: pThreadKey || canonicalKey,
      title: profile.title || '未命名事件',
      taxonomyCode: profile.taxonomyCode || '',
      lifecycleStage: profile.narrative?.lifecycleStage || '',
      updatedAt: profile.updatedAt || profile.createdAt || '',
      eventCount: profile.narrative?.eventCount ?? null,
      posteriorProb: profile.narrative?.posteriorProb ?? null,
      posteriorPct: normalizePosteriorPct(profile.narrative?.posteriorProb),
      viralVelocity: profile.narrative?.viralVelocity ?? null,
      effectiveImpact,
      rawDecayed: profile.currentDecay?.rawDecayed ?? null,
      initialMagnitude: profile.initialMagnitude,
      actOrThreat: profile.actOrThreat || '',
      credibilityTier: profile.credibilityTier || '',
      autoBuyAllowed: profile.autoBuyAllowed,
      noveltyScore: noveltyPct,
      pricedInPct,
      leakageHigh: isPreEventLeakageHigh(profile),
      leakageWarning: profile.leakage?.warning || '',
      halfLifeHours,
      elapsedHours: profile.currentDecay?.elapsedHours ?? null,
      elapsedProgressPct: computeElapsedProgressPct(profile),
      decayModel: profile.currentDecay?.decayModel || profile.decayModel || '',
      decaySeries: buildHalfLifeSparkline(profile),
      humanVerified: profile.humanVerified,
      profile,
      thread: profile.narrative,
      isLowNoveltyRepeat: (noveltyPct !== null && noveltyPct < 45) || Boolean(profile.currentDecay?.expired),
    })
  }

  // 对高度近似标题（同 taxonomy 或同词干）按影响力保头，次条标记为低新颖度重复以便优雅折叠
  const byImpactDesc = [...rawList].sort((a, b) => compareRadarItems(a, b, 'impact'))
  const seenStems = new Set<string>()
  for (const item of byImpactDesc) {
    const stem = titleStem(item.title)
    if (stem.length >= 6 && seenStems.has(stem)) {
      item.isLowNoveltyRepeat = true
    } else if (stem.length >= 6) {
      seenStems.add(stem)
    }
  }

  return rawList
}

export function compareRadarItems(a: NarrativeRadarItem, b: NarrativeRadarItem, mode: RadarSortMode): number {
  if (mode === 'time') {
    const ta = Date.parse(a.updatedAt)
    const tb = Date.parse(b.updatedAt)
    const va = Number.isFinite(ta) ? ta : -Infinity
    const vb = Number.isFinite(tb) ? tb : -Infinity
    if (vb !== va) return vb - va
  }
  const ia = a.effectiveImpact !== null && Number.isFinite(a.effectiveImpact) ? Math.abs(a.effectiveImpact) : -Infinity
  const ib = b.effectiveImpact !== null && Number.isFinite(b.effectiveImpact) ? Math.abs(b.effectiveImpact) : -Infinity
  if (ib !== ia) return ib - ia
  const pa = a.posteriorProb !== null && Number.isFinite(a.posteriorProb) ? a.posteriorProb : -Infinity
  const pb = b.posteriorProb !== null && Number.isFinite(b.posteriorProb) ? b.posteriorProb : -Infinity
  if (pb !== pa) return pb - pa
  return String(b.updatedAt).localeCompare(String(a.updatedAt))
}

export function filterRadarItems(
  items: NarrativeRadarItem[],
  filter: RadarFilterMode,
  stage: NarrativeStageFilter = 'all',
): NarrativeRadarItem[] {
  let list = items
  if (stage !== 'all') {
    list = list.filter((item) => (item.lifecycleStage || '').trim().toLowerCase() === stage)
  }
  if (filter === 'all') return list
  if (filter === 'gpra') {
    return list.filter((item) => gprBadgeOf(item.actOrThreat)?.code === 'GPRA')
  }
  if (filter === 'leakage') {
    return list.filter((item) => item.leakageHigh || (item.pricedInPct !== null && item.pricedInPct > 60))
  }
  if (filter === 'no_t4') {
    return list.filter((item) => {
      const tier = (item.credibilityTier || '').trim().toUpperCase()
      return tier !== 'T4' && item.autoBuyAllowed !== false
    })
  }
  return list
}

/**
 * 从叙事关联的因果传导目标中提取首个合法 A 股标的（6 位代码.SH/SZ/BJ）；
 * 无个股级传导目标时返回空串，绝不误拿无关默认标的冒充。
 */
export function resolvePrimaryPropagationSymbol(item: NarrativeRadarItem | null | undefined): string {
  if (!item?.profile?.propagations.length) return ''
  const sorted = [...item.profile.propagations].sort((a, b) => {
    const sa = a.propagatedScore !== null && Number.isFinite(a.propagatedScore) ? Math.abs(a.propagatedScore) : -1
    const sb = b.propagatedScore !== null && Number.isFinite(b.propagatedScore) ? Math.abs(b.propagatedScore) : -1
    return sb - sa
  })
  for (const hit of sorted) {
    const raw = (hit.targetKey || '').trim().toUpperCase()
    if (/^\d{6}\.(SH|SZ|BJ)$/.test(raw)) return raw
    const prefixed = /^(?:STOCK:|SYM:)?(\d{6}\.(?:SH|SZ|BJ))$/.exec(raw)
    if (prefixed?.[1]) return prefixed[1]
  }
  return ''
}

export function sortAndPartitionRadar(
  items: NarrativeRadarItem[],
  mode: RadarSortMode,
): { primary: NarrativeRadarItem[]; folded: NarrativeRadarItem[] } {
  const sorted = [...items].sort((a, b) => compareRadarItems(a, b, mode))
  const primary: NarrativeRadarItem[] = []
  const folded: NarrativeRadarItem[] = []
  for (const item of sorted) {
    if (item.isLowNoveltyRepeat) folded.push(item)
    else primary.push(item)
  }
  return { primary, folded }
}
