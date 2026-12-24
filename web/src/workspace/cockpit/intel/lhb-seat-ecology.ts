/**
 * 龙虎榜四维席位生态画像纯函数（机构专用 / 顶级游资 / 高频量化席位 / 拉萨散户天团）。
 * 严守「没取到 ≠ 0」数据纪律：任何缺失统计值均返回 null，由 UI 渲染为 `—`。
 */
import type { LhbSeatProfile, LhbSeatTag } from '@/api/regime'
import type { BadgeTone } from '@/ui/NtBadge.vue'

export interface LhbDimensionMeta {
  tag: LhbSeatTag
  label: string
  shortLabel: string
  tone: BadgeTone
  isTrapDimension: boolean
}

export const LHB_SEAT_DIMENSIONS: readonly LhbDimensionMeta[] = [
  { tag: 'institution', label: '机构专用', shortLabel: '机构', tone: 'accent', isTrapDimension: false },
  { tag: 'hot_money', label: '顶级游资', shortLabel: '游资', tone: 'up', isTrapDimension: false },
  { tag: 'quant', label: '高频量化席位', shortLabel: '量化', tone: 'warn', isTrapDimension: true },
  { tag: 'lasa', label: '拉萨散户天团', shortLabel: '拉萨', tone: 'danger', isTrapDimension: true },
] as const

const DIMENSION_MAP: Record<string, LhbDimensionMeta> = Object.fromEntries(
  LHB_SEAT_DIMENSIONS.map((d) => [d.tag, d]),
)

export function normalizeSeatTag(raw: string | undefined): LhbSeatTag | '' {
  const norm = (raw || '').trim().toLowerCase()
  if (norm === 'institution' || norm === 'hot_money' || norm === 'quant' || norm === 'lasa') {
    return norm
  }
  return ''
}

export function seatDimensionOf(raw: string | undefined): LhbDimensionMeta {
  const tag = normalizeSeatTag(raw)
  if (tag && DIMENSION_MAP[tag]) return DIMENSION_MAP[tag]!
  return {
    tag: 'hot_money',
    label: raw?.trim() || '未分类席位',
    shortLabel: raw?.trim() || '其他',
    tone: 'neutral',
    isTrapDimension: false,
  }
}

/**
 * 统一规范比率标尺：将 [0,100]（或百分比编码如 41、-1.8）与 [0,1]（如 0.41、-0.018）
 * 收敛到统一小数比率，避免 [0,1] 与 [0,100] 混算；缺失或非有限值严格返回 null（没取到 ≠ 0）。
 */
export function normalizeRatio(val: number | null | undefined): number | null {
  if (val === null || val === undefined || !Number.isFinite(val)) return null
  return Math.abs(val) > 1 ? val / 100 : val
}

export interface SeatEcologySignal {
  label: string
  tone: BadgeTone
  isTrap: boolean
  reason: string
}

/** 评估单个席位的次日博弈信号与量化/拉萨陷阱预警。 */
export function evaluateSeatWarning(seat: LhbSeatProfile): SeatEcologySignal | null {
  const tag = normalizeSeatTag(seat.seatTag)
  const win = normalizeRatio(seat.winRateT1)
  const prem = normalizeRatio(seat.avgPremiumT1)

  if (tag === 'lasa') {
    return {
      label: '拉萨接盘',
      tone: 'danger',
      isTrap: true,
      reason: '拉萨散户席位扎堆接力，次日分歧踩踏与冲高回落风险偏高',
    }
  }

  if (tag === 'quant') {
    const severe = (prem !== null && prem <= 0) || (win !== null && win < 0.5)
    return {
      label: severe ? '量化核按钮' : '高频一日游',
      tone: severe ? 'danger' : 'warn',
      isTrap: true,
      reason: severe
        ? '高频量化席位主导且历史 T+1 溢价偏弱，警惕次日开盘兑现砸盘'
        : '高频量化席位参与，次日早盘脉冲后易快速兑现，谨慎追高接力',
    }
  }

  if (tag === 'institution') {
    if (win !== null && win >= 0.55) {
      return {
        label: '机构锁仓',
        tone: 'accent',
        isTrap: false,
        reason: '机构专用席位历史 T+1 胜率占优，承接结构相对稳健',
      }
    }
    if (win !== null || prem !== null) {
      return {
        label: '机构博弈',
        tone: 'neutral',
        isTrap: false,
        reason: '机构席位分歧博弈，关注次日量能承接',
      }
    }
    return null
  }

  if (tag === 'hot_money') {
    if ((win !== null && win >= 0.55) || (prem !== null && prem >= 0.02)) {
      return {
        label: '游资溢价',
        tone: 'up',
        isTrap: false,
        reason: '一线游资席位次日溢价表现突出，具备情绪号召力',
      }
    }
    if (win !== null || prem !== null) {
      return {
        label: '游资分歧',
        tone: 'neutral',
        isTrap: false,
        reason: '游资席位次日溢价中性，关注板块核心梯队',
      }
    }
    return null
  }

  return null
}

export interface SeatDimensionSummary {
  meta: LhbDimensionMeta
  seatCount: number | null
  avgWinRateT1: number | null
  avgPremiumT1: number | null
  totalSamples: number | null
  trapCount: number
}

/** 汇总四维席位生态指标；离线或无样本维度返回 null（UI 严格渲染 —，绝不伪造 0）。 */
export function summarizeSeatEcology(items: LhbSeatProfile[], offline = false): SeatDimensionSummary[] {
  return LHB_SEAT_DIMENSIONS.map((meta) => {
    if (offline) {
      return {
        meta,
        seatCount: null,
        avgWinRateT1: null,
        avgPremiumT1: null,
        totalSamples: null,
        trapCount: 0,
      }
    }

    const group = items.filter((it) => normalizeSeatTag(it.seatTag) === meta.tag)
    if (!group.length) {
      return {
        meta,
        seatCount: null,
        avgWinRateT1: null,
        avgPremiumT1: null,
        totalSamples: null,
        trapCount: 0,
      }
    }

    let winWeightedSum = 0
    let winWeightTotal = 0
    let premWeightedSum = 0
    let premWeightTotal = 0
    let sampleSum = 0
    let hasSample = false
    let trapCount = 0

    for (const row of group) {
      const w = row.sampleCnt !== null && Number.isFinite(row.sampleCnt) && row.sampleCnt > 0 ? row.sampleCnt : 1
      if (row.sampleCnt !== null && Number.isFinite(row.sampleCnt)) {
        sampleSum += row.sampleCnt
        hasSample = true
      }
      const normWin = normalizeRatio(row.winRateT1)
      if (normWin !== null) {
        winWeightedSum += normWin * w
        winWeightTotal += w
      }
      const normPrem = normalizeRatio(row.avgPremiumT1)
      if (normPrem !== null) {
        premWeightedSum += normPrem * w
        premWeightTotal += w
      }
      if (evaluateSeatWarning(row)?.isTrap) {
        trapCount += 1
      }
    }

    return {
      meta,
      seatCount: group.length,
      avgWinRateT1: winWeightTotal > 0 ? winWeightedSum / winWeightTotal : null,
      avgPremiumT1: premWeightTotal > 0 ? premWeightedSum / premWeightTotal : null,
      totalSamples: hasSample ? sampleSum : null,
      trapCount,
    }
  })
}

export interface EcologyTrapAlert {
  id: string
  tag: 'quant' | 'lasa'
  label: string
  detail: string
  tone: 'warn' | 'danger'
}

/** 识别席位生态中的量化/拉萨主导陷阱，用于卡片预警条与顶栏诊断聚合。 */
export function detectEcologyTrapAlerts(items: LhbSeatProfile[]): EcologyTrapAlert[] {
  if (!items.length) return []
  const alerts: EcologyTrapAlert[] = []
  const quantRows = items.filter((r) => normalizeSeatTag(r.seatTag) === 'quant')
  const lasaRows = items.filter((r) => normalizeSeatTag(r.seatTag) === 'lasa')

  if (quantRows.length > 0) {
    const negPremCnt = quantRows.filter((r) => {
      const prem = normalizeRatio(r.avgPremiumT1)
      return prem !== null && prem <= 0
    }).length
    const severe = negPremCnt > 0 || quantRows.length / items.length >= 0.35
    alerts.push({
      id: 'lhb-trap-quant',
      tag: 'quant',
      label: severe ? '量化主导陷阱' : '量化席位活跃',
      tone: severe ? 'danger' : 'warn',
      detail: `高频量化席位 ${quantRows.length} 家${negPremCnt > 0 ? `（${negPremCnt} 家次日负溢价）` : ''}，警惕早盘兑现砸盘`,
    })
  }

  if (lasaRows.length > 0) {
    alerts.push({
      id: 'lhb-trap-lasa',
      tag: 'lasa',
      label: '拉萨天团预警',
      tone: 'danger',
      detail: `拉萨散户席位 ${lasaRows.length} 家上榜，警惕筹码分散与接盘回落`,
    })
  }

  return alerts
}

/** 精简冗长营业部名称，完整名称通过 tooltip 保留。 */
export function shortSeatName(name: string): string {
  const clean = (name || '').trim()
  if (!clean) return '—'
  return clean
    .replace(/证券股份有限公司|证券有限责任公司|证券有限公司/g, '证券')
    .replace(/股份有限公司|有限责任公司|有限公司/g, '')
    .replace(/证券营业部$/, '营业部')
}

/** 格式化 T+1 胜率（支持 0..1 小数或 0..100 百分数）；缺失返回 null。 */
export function formatSeatWinRate(val: number | null | undefined): string | null {
  const ratio = normalizeRatio(val)
  if (ratio === null) return null
  return `${(ratio * 100).toFixed(0)}%`
}

/** 格式化 T+1 平均溢价（支持小数如 0.032 或百分点如 3.2 → +3.20%）；缺失返回 null。 */
export function formatSeatPremium(val: number | null | undefined): string | null {
  const ratio = normalizeRatio(val)
  if (ratio === null) return null
  const pct = ratio * 100
  const sign = pct > 0 ? '+' : ''
  return `${sign}${pct.toFixed(2)}%`
}

export interface SeatExpectedEdge {
  /** 原始期望边际 E[R_T+1] = winRate * avgPremium（小数比率） */
  rawEdge: number | null
  /** 经验贝叶斯收缩期望边际：w * rawEdge，其中 w = n / (n + priorStrength) */
  shrunkEdge: number | null
  /** 经验贝叶斯样本置信权重 w ∈ [0, 1]；样本缺失时返回 null */
  shrinkageWeight: number | null
  /** 是否触发小样本收缩（sampleCnt < priorStrength） */
  smallSample: boolean
}

/**
 * 计算席位次日期望边际 E[R_T+1] = winRate * avgPremium 与经验贝叶斯（Empirical-Bayes）小样本收缩值。
 * 严守「没取到 ≠ 0」：任一因子缺失时返回 null。
 */
export function computeSeatExpectedEdge(seat: LhbSeatProfile, priorStrength = 10): SeatExpectedEdge {
  const win = normalizeRatio(seat.winRateT1)
  const prem = normalizeRatio(seat.avgPremiumT1)
  const hasSample = seat.sampleCnt !== null && Number.isFinite(seat.sampleCnt)
  const n = hasSample ? Math.max(0, seat.sampleCnt!) : null
  const smallSample = n !== null && n < priorStrength

  if (win === null || prem === null) {
    return {
      rawEdge: null,
      shrunkEdge: null,
      shrinkageWeight: n !== null ? n / (n + priorStrength) : null,
      smallSample,
    }
  }

  const rawEdge = win * prem
  if (n === null) {
    return {
      rawEdge,
      shrunkEdge: rawEdge,
      shrinkageWeight: null,
      smallSample: false,
    }
  }

  const weight = n / (n + priorStrength)
  return {
    rawEdge,
    shrunkEdge: rawEdge * weight,
    shrinkageWeight: weight,
    smallSample,
  }
}

/** 格式化期望边际 E[R_T+1]（小数比率 → +1.88%）；缺失返回 null。 */
export function formatSeatEdge(val: number | null | undefined): string | null {
  if (val === null || val === undefined || !Number.isFinite(val)) return null
  const pct = val * 100
  const sign = pct > 0 ? '+' : ''
  return `${sign}${pct.toFixed(2)}%`
}

export type SeatQuadrantKey = 'alpha' | 'speculative' | 'defensive' | 'trap'

export interface SeatQuadrantPoint {
  rowKey: string
  seatName: string
  shortName: string
  tag: LhbSeatTag | ''
  winRatePct: number
  avgPremiumPct: number
  sampleCnt: number | null
  edge: SeatExpectedEdge
  quadrant: SeatQuadrantKey
  tone: BadgeTone
}

/** 生成 4 象限席位生态散点（x = T+1 胜率 %, y = T+1 溢价 %），缺参席位不伪造 0 坐标。 */
export function buildSeatQuadrantPoints(items: LhbSeatProfile[]): SeatQuadrantPoint[] {
  const out: SeatQuadrantPoint[] = []
  items.forEach((seat, idx) => {
    const win = normalizeRatio(seat.winRateT1)
    const prem = normalizeRatio(seat.avgPremiumT1)
    if (win === null || prem === null) return
    const winRatePct = Math.max(0, Math.min(100, win * 100))
    const avgPremiumPct = prem * 100
    const quadrant: SeatQuadrantKey =
      winRatePct >= 50 && avgPremiumPct >= 0
        ? 'alpha'
        : winRatePct < 50 && avgPremiumPct >= 0
          ? 'speculative'
          : winRatePct >= 50 && avgPremiumPct < 0
            ? 'defensive'
            : 'trap'
    const tag = normalizeSeatTag(seat.seatTag)
    out.push({
      rowKey: `${seat.seatName}-${idx}`,
      seatName: seat.seatName,
      shortName: shortSeatName(seat.seatName),
      tag,
      winRatePct,
      avgPremiumPct,
      sampleCnt: seat.sampleCnt,
      edge: computeSeatExpectedEdge(seat),
      quadrant,
      tone: seatDimensionOf(seat.seatTag).tone,
    })
  })
  return out
}
