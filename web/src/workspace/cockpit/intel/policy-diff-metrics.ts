/**
 * 政策语义 Diff Path Factor 量化标尺与文档标题提炼纯函数。
 * 严格对齐后端 Go 词典口径（backend/app/intel/internal/biz/policy_diff.go）：
 * - 原始鹰鸽分差通常落在 [-10, +10]（单短语 ±1.0..±3.0，强转向 |delta| >= 1.5..6.0）；
 * - 中性区间 |delta| < 0.4；边际转向 [0.4, 1.5)；显著转向 >= 1.5；
 * - 严守「没取到 ≠ 0」：缺失值一律返回 null / 0 宽度，绝不伪造立场。
 */
import type { PolicyDiffRecord } from '@/api/causal'
import type { BadgeTone } from '@/ui/NtBadge.vue'
import { formatDate } from '@/utils/time'

export interface PolicyDeltaMeta {
  direction: 'dovish' | 'hawkish' | 'neutral'
  label: string
  text: string
  tone: BadgeTone
}

/** 对齐后端 buildPathSurpriseNote 阈值：|delta| < 0.4 中性，>= 0.4 边际，>= 1.5 显著。 */
export function classifyPolicyDelta(delta: number | null | undefined): PolicyDeltaMeta | null {
  if (delta === null || delta === undefined || !Number.isFinite(delta)) return null
  if (delta <= -1.5) {
    return { direction: 'dovish', label: '显著转鸽', text: `显著转鸽 ${delta.toFixed(2)}`, tone: 'up' }
  }
  if (delta <= -0.4) {
    return { direction: 'dovish', label: '偏鸽', text: `偏鸽 ${delta.toFixed(2)}`, tone: 'up' }
  }
  if (delta >= 1.5) {
    return { direction: 'hawkish', label: '显著转鹰', text: `显著转鹰 +${delta.toFixed(2)}`, tone: 'down' }
  }
  if (delta >= 0.4) {
    return { direction: 'hawkish', label: '偏鹰', text: `偏鹰 +${delta.toFixed(2)}`, tone: 'down' }
  }
  return {
    direction: 'neutral',
    label: '中性',
    text: `中性 ${delta >= 0 ? '+' : ''}${delta.toFixed(2)}`,
    tone: 'neutral',
  }
}

/**
 * 将后端原始词典鹰鸽分差映射为双向刻度条单侧百分比宽度（0..50%）。
 * 使用平滑 tanh(|delta| / 3.5) * 50 标尺，避免 |delta| >= 1.0 即提前饱和，
 * 保留轻微 (±1.0 → ~14%)、中等 (±3.0 → ~34%) 与显著 (±6.0 → ~47%) 转向的清晰视觉区分度。
 */
export function policyDeltaBarPct(delta: number | null | undefined): number {
  if (delta === null || delta === undefined || !Number.isFinite(delta) || delta === 0) return 0
  const scaled = Math.round(Math.tanh(Math.abs(delta) / 3.5) * 50)
  return Math.min(50, Math.max(3, scaled))
}

const POLICY_TOPIC_RULES: Array<{ re: RegExp; label: string; rootHint: string }> = [
  { re: /政治局|中央经济工作|逆周期|超常规/, label: '高层宏观定调', rootHint: 'macro:policy' },
  { re: /FOMC|美联储|联邦基金|Powell|鲍威尔/i, label: 'FOMC 货币声明', rootHint: 'macro:fed' },
  { re: /央行|LPR|降准|降息|流动性|货币政策|适度宽松|稳健中性/i, label: '央行货币政策', rootHint: 'macro:lpr' },
  { re: /财政|赤字|特别国债|专项债|化债/, label: '财政政策通稿', rootHint: 'macro:fiscal' },
  { re: /地产|房地产|楼市|保交楼|城中村/, label: '地产政策定调', rootHint: 'sector:realestate' },
  { re: /科技|算力|芯片|人工智能|新质生产力|自主可控/, label: '科技产业政策', rootHint: 'sector:tech' },
  { re: /资本市场|证监会|IPO|退市|分红|并购重组/, label: '资本市场政策', rootHint: 'sector:broker' },
]

/** 基于真实措辞与批注生成机构级可读通稿标题，替代裸 `#9 · 09:00`。 */
export function derivePolicyDocTitle(diff: PolicyDiffRecord, fallbackIndex = 0): string {
  const corpus = [
    diff.pathSurpriseNote,
    ...diff.addedPhrases,
    ...diff.removedPhrases,
    ...diff.changedPairs.slice(0, 2).flatMap((p) => [p.added, p.removed]),
  ]
    .filter(Boolean)
    .join(' ')

  const matched = POLICY_TOPIC_RULES.find((r) => r.re.test(corpus))
  const leadPhrase = (diff.addedPhrases[0] || diff.removedPhrases[0] || '').trim()
  const clippedLead = leadPhrase.length > 10 ? `${leadPhrase.slice(0, 10)}…` : leadPhrase
  const datePart = diff.createdAt ? formatDate(diff.createdAt).slice(5) : ''
  const docRef =
    diff.sourceDocId != null && diff.prevDocId != null
      ? `D${diff.sourceDocId}/${diff.prevDocId}`
      : `#${diff.id ?? fallbackIndex + 1}`

  if (matched) {
    return clippedLead
      ? `${matched.label} · ${clippedLead}${datePart ? ` (${datePart})` : ''}`
      : `${matched.label} · ${docRef}${datePart ? ` (${datePart})` : ''}`
  }
  if (clippedLead) {
    return `政策通稿「${clippedLead}」· ${docRef}${datePart ? ` (${datePart})` : ''}`
  }
  return `政策通稿比对 ${docRef}${datePart ? ` (${datePart})` : ''}`
}

/** 提取政策 Diff 关联的宏观/因果图谱检索提示词（用于联动 NarrativeRadar 与 CausalGraph）。 */
export function extractPolicyLinkHints(diff: PolicyDiffRecord): {
  rootHint: string
  keywords: string[]
} {
  const corpus = [diff.pathSurpriseNote, ...diff.addedPhrases, ...diff.removedPhrases].filter(Boolean).join(' ')
  const matched = POLICY_TOPIC_RULES.find((r) => r.re.test(corpus))
  const keywords = [...diff.addedPhrases, ...diff.removedPhrases]
    .map((s) => s.trim())
    .filter((s) => s.length >= 2)
    .slice(0, 6)
  return {
    rootHint: matched?.rootHint ?? '',
    keywords,
  }
}
