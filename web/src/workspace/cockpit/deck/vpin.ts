import type { SymbolMicrostructureReport } from '@/api/deep'

// backend/pkg/market/microstructure.go: percentile_rank 已是 0–100，vpin 原值才是 0–1。
export function vpinPercentile(report?: SymbolMicrostructureReport | null): number | null {
  if (!report?.found || !report.vpin.available) return null
  const rank = report.vpin.percentileRank
  return rank != null && Number.isFinite(rank) && rank >= 0 && rank <= 100 ? rank : null
}

export function vpinLabel(rank: number | null): string {
  return rank === null ? '—' : 'P' + Number(rank.toFixed(2))
}

export function highVpin(rank: number | null): boolean {
  return rank !== null && rank >= 90
}
