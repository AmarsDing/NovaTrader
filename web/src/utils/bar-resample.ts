/**
 * A 股多周期重采样与分时均价线（VWAP）纯函数计算。
 * 无需新增后端接口：由 1m 聚合生成分时 / 5m / 15m / 30m / 60m，由 1d 聚合生成周线（1w）。
 */
import type { Bar } from '@/api/market'
import { parseTime } from '@/utils/time'

export type ChartFreq = 'ts' | '1m' | '5m' | '15m' | '30m' | '60m' | '1d' | '1w'

export interface FreqOption {
  value: ChartFreq
  label: string
}

export const CHART_FREQ_OPTIONS: FreqOption[] = [
  { value: 'ts', label: '分时' },
  { value: '1m', label: '1 分' },
  { value: '5m', label: '5 分' },
  { value: '15m', label: '15 分' },
  { value: '30m', label: '30 分' },
  { value: '60m', label: '60 分' },
  { value: '1d', label: '日线' },
  { value: '1w', label: '周线' },
]

/** 前端图表周期映射到后端 getBars API 周期（1m 或 1d）。 */
export function apiFreqOf(freq: ChartFreq): '1m' | '1d' {
  return freq === '1d' || freq === '1w' ? '1d' : '1m'
}

/** 根据前端重采样周期给出合理的后端原始 K 线拉取条数，避免 60m 只剩 4 根。 */
export function barFetchLimit(freq: ChartFreq): number {
  switch (freq) {
    case 'ts':
    case '1m':
      return 240
    case '5m':
      return 600
    case '15m':
      return 1200
    case '30m':
      return 1800
    case '60m':
      return 2400
    default:
      return 300
  }
}

export interface VwapPoint {
  time: string
  value: number
}

export interface ResampledChartData {
  bars: Bar[]
  vwap: VwapPoint[]
}

/** 提取上海日期 YYYY-MM-DD（优先用统一 parseTime + UTC+8 偏移，兼容无时区串与时间戳，不随浏览器时区漂移）。 */
function shanghaiDayKey(raw: string): string {
  const s = String(raw || '').trim()
  if (/^\d{4}-\d{2}-\d{2}(?:$|[T ]\d{2}:\d{2}(?::\d{2}(?:\.\d+)?)?\+08:?00$)/.test(s)) {
    return s.slice(0, 10)
  }
  const dt = parseTime(s)
  if (!dt) return /^\d{4}-\d{2}-\d{2}/.test(s) ? s.slice(0, 10) : ''
  const sh = new Date(dt.getTime() + 8 * 3600_000)
  return sh.toISOString().slice(0, 10)
}

/** A 股 60 分钟标准时段桶键：上午 09:30-10:30 / 10:30-11:30，下午 13:00-14:00 / 14:00-15:00。 */
function ashare60mBucketKey(ms: number): string {
  const sh = new Date(ms + 8 * 3600_000)
  const day = sh.toISOString().slice(0, 10)
  const mins = sh.getUTCHours() * 60 + sh.getUTCMinutes()
  let slot: number
  if (mins < 10 * 60 + 30) slot = 0 // 09:30..10:29
  else if (mins < 12 * 60) slot = 1 // 10:30..11:30
  else if (mins < 14 * 60) slot = 2 // 13:00..13:59
  else slot = 3 // 14:00..15:00
  return `${day}#${slot}`
}

/** ISO 周键（YYYY-Www）：将同一交易周的日线合并为周 K。 */
function isoWeekKey(dayStr: string): string {
  const m = /^(\d{4})-(\d{2})-(\d{2})/.exec(dayStr)
  if (!m) return dayStr
  const dt = new Date(Date.UTC(Number(m[1]), Number(m[2]) - 1, Number(m[3])))
  const dayNum = dt.getUTCDay() || 7
  dt.setUTCDate(dt.getUTCDate() + 4 - dayNum)
  const yearStart = new Date(Date.UTC(dt.getUTCFullYear(), 0, 1))
  const weekNo = Math.ceil((((dt.getTime() - yearStart.getTime()) / 86400_000) + 1) / 7)
  return `${dt.getUTCFullYear()}-W${String(weekNo).padStart(2, '0')}`
}

function mergeGroup(group: Bar[], time: string): Bar {
  let open: number | null = null
  let high: number | null = null
  let low: number | null = null
  let close: number | null = null
  let volume = 0
  let amount = 0
  let hasVol = false
  let hasAmt = false
  for (const b of group) {
    if (open == null && b.open != null) open = b.open
    if (b.high != null) high = high == null ? b.high : Math.max(high, b.high)
    if (b.low != null) low = low == null ? b.low : Math.min(low, b.low)
    if (b.close != null) close = b.close
    if (b.volume != null) {
      volume += b.volume
      hasVol = true
    }
    if (b.amount != null) {
      amount += b.amount
      hasAmt = true
    }
  }
  return {
    time,
    open,
    high,
    low,
    close,
    volume: hasVol ? volume : null,
    amount: hasAmt ? amount : null,
  }
}

/** 计算单日分时均价线（VWAP）：优先累计成交额/累计成交量，缺额时用收盘价×量加权。 */
export function computeIntradayVwap(dayBars: Bar[]): VwapPoint[] {
  const out: VwapPoint[] = []
  let cumAmt = 0
  let cumVol = 0
  let cumWeighted = 0
  for (const b of dayBars) {
    if (b.close == null || b.close <= 0) continue
    const vol = b.volume != null && b.volume > 0 ? b.volume : 0
    const amt = b.amount != null && b.amount > 0 ? b.amount : 0
    cumVol += vol
    cumAmt += amt
    cumWeighted += b.close * vol
    let vwap: number
    if (cumAmt > 0 && cumVol > 0) {
      vwap = cumAmt / cumVol
      // 若数据源成交额单位为万元或成交量单位为手导致量纲偏离现价 >20 倍，自动回落为价×量加权均价
      if (vwap > b.close * 20 || vwap < b.close / 20) {
        vwap = cumWeighted / cumVol
      }
    } else if (cumVol > 0) {
      vwap = cumWeighted / cumVol
    } else {
      vwap = b.close
    }
    out.push({ time: String(b.time), value: Math.round(vwap * 1000) / 1000 })
  }
  return out
}

/** 将基础 1m/1d K 线按目标图表周期重采样。 */
export function resampleBars(raw: Bar[], freq: ChartFreq): ResampledChartData {
  if (!raw.length) return { bars: [], vwap: [] }
  if (freq === '1d' || freq === '1m') {
    return { bars: raw, vwap: [] }
  }
  if (freq === 'ts') {
    const lastDay = shanghaiDayKey(String(raw[raw.length - 1]!.time))
    const todayBars = lastDay ? raw.filter((b) => shanghaiDayKey(String(b.time)) === lastDay) : raw
    return { bars: todayBars, vwap: computeIntradayVwap(todayBars) }
  }
  if (freq === '1w') {
    const buckets = new Map<string, Bar[]>()
    for (const b of raw) {
      const k = isoWeekKey(shanghaiDayKey(String(b.time)))
      const arr = buckets.get(k)
      if (arr) arr.push(b)
      else buckets.set(k, [b])
    }
    const weekly = [...buckets.values()].map((g) => mergeGroup(g, String(g[g.length - 1]!.time)))
    return { bars: weekly, vwap: [] }
  }
  if (freq === '60m') {
    const buckets = new Map<string, Bar[]>()
    const order: string[] = []
    for (const b of raw) {
      const dt = parseTime(b.time)
      if (!dt) continue
      const k = ashare60mBucketKey(dt.getTime())
      const arr = buckets.get(k)
      if (arr) arr.push(b)
      else {
        buckets.set(k, [b])
        order.push(k)
      }
    }
    return {
      bars: order.map((k) => {
        const g = buckets.get(k)!
        return mergeGroup(g, String(g[0]!.time))
      }),
      vwap: [],
    }
  }
  const minutes = freq === '5m' ? 5 : freq === '15m' ? 15 : 30
  const spanMs = minutes * 60_000
  const buckets = new Map<number, Bar[]>()
  const order: number[] = []
  for (const b of raw) {
    const dt = parseTime(b.time)
    if (!dt) continue
    const ms = dt.getTime()
    const bucket = Math.floor(ms / spanMs) * spanMs
    const arr = buckets.get(bucket)
    if (arr) arr.push(b)
    else {
      buckets.set(bucket, [b])
      order.push(bucket)
    }
  }
  const resampled = order.map((k) => {
    const g = buckets.get(k)!
    return mergeGroup(g, String(g[0]!.time))
  })
  return { bars: resampled, vwap: [] }
}
