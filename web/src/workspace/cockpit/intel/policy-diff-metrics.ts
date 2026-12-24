/**
 * 政策语义 Diff Path Factor 量化标尺纯函数。
 * 严格对齐后端 Go 词典口径（backend/app/intel/internal/biz/policy_diff.go）：
 * - 原始鹰鸽分差通常落在 [-10, +10]（单短语 ±1.0..±3.0，强转向 |delta| >= 1.5..6.0）；
 * - 中性区间 |delta| < 0.4；边际转向 [0.4, 1.5)；显著转向 >= 1.5；
 * - 严守「没取到 ≠ 0」：缺失值一律返回 null / 0 宽度，绝不伪造立场。
 */
import type { BadgeTone } from '@/ui/NtBadge.vue'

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
