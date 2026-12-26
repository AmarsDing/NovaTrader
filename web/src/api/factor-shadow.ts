/**
 * 日线多因子影子评分：只记录、到期对答案，不参与选股和下单。
 * 上游：backend/app/backtest/internal/service/factor_shadow_http.go。
 * 公开研究模式下网关对这两个接口回 403，界面用 can('stock_signals') 判断后根本不请求。
 */
import { request } from '@/api/http'
import { asList, num, type RawRecord } from '@/utils/format'

export interface ShadowPoint {
  day: string
  ic: number | null
  lowExcess: number | null
}

export interface ShadowVariant {
  variant: string
  label: string
  desc: string
  collecting: boolean
  conclusion: string
  settledDays: number | null
  pendingDays: number | null
  icMean: number | null
  icT: number | null
  icPositive: number | null
  lowExcess: number | null
  lowT: number | null
  avgSamples: number | null
  lastScored: string
  lastSettled: string
  notes: string[]
  points: ShadowPoint[]
}

export interface FactorShadow {
  what: string
  /** 历史样本外结论的一句话 */
  headline: string
  verdict: string
  weightId: string
  sampleFrom: string
  sampleTo: string
  requiredDays: number | null
  settleDays: number | null
  variants: ShadowVariant[]
}

export interface StockShadow {
  /** ok 有分；unscored 当日打过分但它不在范围内；none 还没有打过分 */
  status: string
  day: string
  pct: number | null
  bucket: number | null
  buckets: number | null
  lowest: boolean
  text: string
  headline: string
  contrib: { key: string; label: string; value: number | null }[]
}

const rec = (v: unknown): RawRecord => (v && typeof v === 'object' ? (v as RawRecord) : {})
const str = (v: unknown): string => (typeof v === 'string' ? v : '')

export async function getFactorShadow(opts?: { signal?: AbortSignal }): Promise<FactorShadow> {
  const d = rec(await request('/api/backtest/factor-shadow', { signal: opts?.signal }))
  return {
    what: str(d.what),
    headline: str(d.headline),
    verdict: str(d.verdict),
    weightId: str(d.weight_id),
    sampleFrom: str(d.sample_from),
    sampleTo: str(d.sample_to),
    requiredDays: num(d.required_days),
    settleDays: num(d.settle_days),
    variants: asList<RawRecord>(d, 'variants').map((v) => ({
      variant: str(v.variant),
      label: str(v.label),
      desc: str(v.desc),
      // 状态不认识时按“还在收集”处理，不能把没把握的数字当成结论
      collecting: v.status !== 'tracked',
      conclusion: str(v.conclusion),
      settledDays: num(v.settled_days),
      pendingDays: num(v.pending_days),
      icMean: num(v.ic_mean),
      icT: num(v.ic_t),
      icPositive: num(v.ic_positive),
      lowExcess: num(v.low_excess),
      lowT: num(v.low_t),
      avgSamples: num(v.avg_samples),
      lastScored: str(v.last_scored),
      lastSettled: str(v.last_settled),
      notes: asList<unknown>(v, 'notes').map(String),
      points: asList<RawRecord>(v, 'points').map((p) => ({ day: str(p.day), ic: num(p.ic), lowExcess: num(p.low_excess) })),
    })),
  }
}

export async function getStockShadow(symbol: string, opts?: { signal?: AbortSignal }): Promise<StockShadow> {
  const d = rec(await request('/api/backtest/factor-shadow/stock', { query: { symbol }, signal: opts?.signal }))
  return {
    status: str(d.status),
    day: str(d.day),
    pct: num(d.pct),
    bucket: num(d.bucket) || null,
    buckets: num(d.buckets),
    lowest: d.lowest === true,
    text: str(d.text),
    headline: str(d.headline),
    contrib: asList<RawRecord>(d, 'contrib').map((c) => ({ key: str(c.key), label: str(c.label), value: num(c.value) })),
  }
}
