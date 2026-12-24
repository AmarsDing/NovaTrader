/**
 * A 股多周期重采样、分时均价线（VWAP）与全周期增量聚合器（BarAggregator）。
 *
 * - 一次性批处理：`resampleBars(raw, freq)` / `computeIntradayVwap(dayBars)`（100% 兼容存量调用）；
 * - 实时流式增量：`createBarAggregator(freq)` 从实时 incoming 1m/1d bar 原地更新最后一根 K 线与分时 VWAP，
 *   不克隆整条 bars/vwap 数组，并正确处理同一分钟内反复刷新的实时 tick（不重复累加量额）。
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

/** ISO 周键（YYYY-Www）：将同一交易周的日线或分钟线合并为周 K。 */
function isoWeekKey(dayStr: string): string {
  const m = /^(\d{4})-(\d{2})-(\d{2})/.exec(dayStr)
  if (!m) return dayStr
  const dt = new Date(Date.UTC(Number(m[1]), Number(m[2]) - 1, Number(m[3])))
  const dayNum = dt.getUTCDay() || 7
  dt.setUTCDate(dt.getUTCDate() + 4 - dayNum)
  const yearStart = new Date(Date.UTC(dt.getUTCFullYear(), 0, 1))
  const weekNo = Math.ceil(((dt.getTime() - yearStart.getTime()) / 86400_000 + 1) / 7)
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

function computeVwapValue(close: number, cumAmt: number, cumVol: number, cumWeighted: number): number {
  let vwap: number
  if (cumAmt > 0 && cumVol > 0) {
    vwap = cumAmt / cumVol
    // 若数据源成交额单位为万元或成交量单位为手导致量纲偏离现价 >20 倍，自动回落为价×量加权均价
    if (vwap > close * 20 || vwap < close / 20) {
      vwap = cumWeighted / cumVol
    }
  } else if (cumVol > 0) {
    vwap = cumWeighted / cumVol
  } else {
    vwap = close
  }
  return Math.round(vwap * 1000) / 1000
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
    out.push({ time: String(b.time), value: computeVwapValue(b.close, cumAmt, cumVol, cumWeighted) })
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

/* ---------- 增量流式 BarAggregator（原地更新，零全量克隆） ---------- */

export interface BarAggregateUpdate {
  /** append=新开桶；update=原地刷新最后一根；reset=分时跨日重置；ignore=无效或乱序旧 bar。 */
  action: 'append' | 'update' | 'reset' | 'ignore'
  bar: Bar | null
  vwapPoint: VwapPoint | null
  /** 内部维护的数组引用（原地变更，不克隆）。 */
  bars: Bar[]
  vwap: VwapPoint[]
}

export interface BarAggregator {
  readonly freq: ChartFreq
  seed(raw: Bar[]): ResampledChartData
  push(incoming: Bar): BarAggregateUpdate
  snapshot(): ResampledChartData
  reset(): void
}

interface BucketBase {
  open: number | null
  high: number | null
  low: number | null
  close: number | null
  volume: number
  amount: number
  hasVol: boolean
  hasAmt: boolean
}

function emptyBase(): BucketBase {
  return {
    open: null,
    high: null,
    low: null,
    close: null,
    volume: 0,
    amount: 0,
    hasVol: false,
    hasAmt: false,
  }
}

function commitBarToBase(base: BucketBase, b: Bar): void {
  if (base.open == null && b.open != null) base.open = b.open
  if (b.high != null) base.high = base.high == null ? b.high : Math.max(base.high, b.high)
  if (b.low != null) base.low = base.low == null ? b.low : Math.min(base.low, b.low)
  if (b.close != null) base.close = b.close
  if (b.volume != null) {
    base.volume += b.volume
    base.hasVol = true
  }
  if (b.amount != null) {
    base.amount += b.amount
    base.hasAmt = true
  }
}

function writeCombinedBar(target: Bar, base: BucketBase, cur: Bar, time: string): void {
  target.time = time
  target.open = base.open != null ? base.open : cur.open
  target.high =
    base.high == null ? cur.high : cur.high == null ? base.high : Math.max(base.high, cur.high)
  target.low =
    base.low == null ? cur.low : cur.low == null ? base.low : Math.min(base.low, cur.low)
  target.close = cur.close != null ? cur.close : base.close
  if (base.hasVol || cur.volume != null) {
    target.volume = (base.hasVol ? base.volume : 0) + (cur.volume ?? 0)
  } else {
    target.volume = null
  }
  if (base.hasAmt || cur.amount != null) {
    target.amount = (base.hasAmt ? base.amount : 0) + (cur.amount ?? 0)
  } else {
    target.amount = null
  }
}

function cloneBar(b: Bar): Bar {
  return {
    time: String(b.time),
    open: b.open,
    high: b.high,
    low: b.low,
    close: b.close,
    volume: b.volume,
    amount: b.amount,
  }
}

function bucketOf(freq: ChartFreq, bar: Bar): { key: string; ms: number | null } | null {
  const timeStr = String(bar.time ?? '').trim()
  if (!timeStr) return null
  if (freq === '1w') {
    const day = shanghaiDayKey(timeStr)
    if (!day) return null
    const dt = parseTime(timeStr)
    return { key: isoWeekKey(day), ms: dt ? dt.getTime() : null }
  }
  if (freq === '1d') {
    const day = shanghaiDayKey(timeStr)
    if (!day) return null
    const dt = parseTime(timeStr)
    return { key: day, ms: dt ? dt.getTime() : null }
  }
  const dt = parseTime(timeStr)
  if (!dt) return null
  const ms = dt.getTime()
  if (freq === '60m') {
    return { key: ashare60mBucketKey(ms), ms }
  }
  if (freq === '5m' || freq === '15m' || freq === '30m') {
    const spanMs = (freq === '5m' ? 5 : freq === '15m' ? 15 : 30) * 60_000
    const bucketStart = Math.floor(ms / spanMs) * spanMs
    // 固定宽度十进制串保证字符串比较与数值比较同序。
    return { key: String(bucketStart).padStart(16, '0'), ms }
  }
  // 1m / ts：每根原始 1m bar 各自成桶，以毫秒键保证严格时序。
  return { key: String(ms).padStart(16, '0'), ms }
}

/**
 * 创建全周期增量聚合器：
 * - `ts`：只保留最新上海交易日并原地流式更新分时 K 线与 VWAP；
 * - `1m` / `1d`：原地更新最后一根同时间戳 bar 或追加新 bar；
 * - `5m` / `15m` / `30m` / `60m` / `1w`：从实时 incoming 1m（或 1d）bar 原地聚合更新最后一根桶 K 线，
 *   绝不克隆整个数组，且支持同一分钟内多次刷新不重复累加量额。
 */
export function createBarAggregator(freq: ChartFreq): BarAggregator {
  const bars: Bar[] = []
  const vwap: VwapPoint[] = []

  // 分时 VWAP 累计状态（记录除最后一根外的基数 + 最后一根状态）
  let tsDayKey = ''
  let tsBaseAmt = 0
  let tsBaseVol = 0
  let tsBaseWeighted = 0
  let tsLastBar: Bar | null = null
  let tsLastMs: number | null = null
  let tsLastHasVwap = false

  // 多周期桶状态（bucketBase = 桶内已定稿源 bar 汇总；lastSource = 桶内最新一根源 bar）
  let currentBucketKey = ''
  let lastSourceKey = ''
  let lastSourceMs: number | null = null
  let bucketBase: BucketBase = emptyBase()
  let lastSourceBar: Bar | null = null

  function reset(): void {
    bars.length = 0
    vwap.length = 0
    tsDayKey = ''
    tsBaseAmt = 0
    tsBaseVol = 0
    tsBaseWeighted = 0
    tsLastBar = null
    tsLastMs = null
    tsLastHasVwap = false
    currentBucketKey = ''
    lastSourceKey = ''
    lastSourceMs = null
    bucketBase = emptyBase()
    lastSourceBar = null
  }

  function commitTsLastToBase(): void {
    if (!tsLastBar || tsLastBar.close == null || tsLastBar.close <= 0) return
    const vol = tsLastBar.volume != null && tsLastBar.volume > 0 ? tsLastBar.volume : 0
    const amt = tsLastBar.amount != null && tsLastBar.amount > 0 ? tsLastBar.amount : 0
    tsBaseVol += vol
    tsBaseAmt += amt
    tsBaseWeighted += tsLastBar.close * vol
  }

  function pushTs(incoming: Bar): BarAggregateUpdate {
    const timeStr = String(incoming.time ?? '').trim()
    const dayKey = shanghaiDayKey(timeStr)
    if (!dayKey) return { action: 'ignore', bar: null, vwapPoint: null, bars, vwap }
    const dt = parseTime(timeStr)
    const ms = dt ? dt.getTime() : null

    if (tsDayKey && dayKey < tsDayKey) {
      return { action: 'ignore', bar: null, vwapPoint: null, bars, vwap }
    }

    let action: 'append' | 'update' | 'reset' = 'append'
    if (tsDayKey && dayKey > tsDayKey) {
      bars.length = 0
      vwap.length = 0
      tsBaseAmt = 0
      tsBaseVol = 0
      tsBaseWeighted = 0
      tsLastBar = null
      tsLastMs = null
      tsLastHasVwap = false
      action = 'reset'
    }
    tsDayKey = dayKey

    const sameMinute =
      tsLastBar !== null &&
      ((ms !== null && tsLastMs !== null && ms === tsLastMs) || timeStr === String(tsLastBar.time))

    if (!sameMinute && ms !== null && tsLastMs !== null && ms < tsLastMs) {
      return { action: 'ignore', bar: null, vwapPoint: null, bars, vwap }
    }

    const nextBar = cloneBar(incoming)
    let activeBar: Bar
    if (sameMinute && bars.length > 0) {
      action = 'update'
      activeBar = bars[bars.length - 1]!
      activeBar.time = nextBar.time
      activeBar.open = nextBar.open
      activeBar.high = nextBar.high
      activeBar.low = nextBar.low
      activeBar.close = nextBar.close
      activeBar.volume = nextBar.volume
      activeBar.amount = nextBar.amount
    } else {
      commitTsLastToBase()
      activeBar = nextBar
      bars.push(activeBar)
    }

    tsLastBar = cloneBar(incoming)
    tsLastMs = ms

    let vwapPoint: VwapPoint | null = null
    if (incoming.close != null && incoming.close > 0) {
      const vol = incoming.volume != null && incoming.volume > 0 ? incoming.volume : 0
      const amt = incoming.amount != null && incoming.amount > 0 ? incoming.amount : 0
      const value = computeVwapValue(
        incoming.close,
        tsBaseAmt + amt,
        tsBaseVol + vol,
        tsBaseWeighted + incoming.close * vol,
      )
      if (sameMinute && tsLastHasVwap && vwap.length > 0) {
        const pt = vwap[vwap.length - 1]!
        pt.time = timeStr
        pt.value = value
        vwapPoint = pt
      } else {
        vwapPoint = { time: timeStr, value }
        vwap.push(vwapPoint)
        tsLastHasVwap = true
      }
    } else if (sameMinute && tsLastHasVwap && vwap.length > 0) {
      vwap.pop()
      tsLastHasVwap = false
    } else if (!sameMinute) {
      tsLastHasVwap = false
    }

    return { action, bar: activeBar, vwapPoint, bars, vwap }
  }

  function pushBucketed(incoming: Bar): BarAggregateUpdate {
    const info = bucketOf(freq, incoming)
    if (!info) return { action: 'ignore', bar: null, vwapPoint: null, bars, vwap }

    const { key: bucketKey, ms } = info
    const srcKey = ms !== null ? String(ms) : String(incoming.time)

    // 乱序旧桶直接忽略
    if (currentBucketKey && bucketKey < currentBucketKey) {
      return { action: 'ignore', bar: null, vwapPoint: null, bars, vwap }
    }

    // 首次或进入新桶：原地 append 一根新桶 K 线
    if (!currentBucketKey || bucketKey > currentBucketKey) {
      currentBucketKey = bucketKey
      bucketBase = emptyBase()
      lastSourceBar = cloneBar(incoming)
      lastSourceKey = srcKey
      lastSourceMs = ms
      const created = cloneBar(incoming)
      bars.push(created)
      return { action: 'append', bar: created, vwapPoint: null, bars, vwap }
    }

    // 同桶内：判断是否乱序旧源 bar
    if (ms !== null && lastSourceMs !== null && ms < lastSourceMs) {
      return { action: 'ignore', bar: null, vwapPoint: null, bars, vwap }
    }

    const active = bars[bars.length - 1]!
    const nextSource = cloneBar(incoming)
    const sameSource = srcKey === lastSourceKey

    if (!sameSource && lastSourceBar) {
      // 新一根源 bar 进入同一个高周期桶：把上一根源 bar 定稿进 bucketBase
      commitBarToBase(bucketBase, lastSourceBar)
    }

    lastSourceBar = nextSource
    lastSourceKey = srcKey
    lastSourceMs = ms

    // 周线（1w）与日线（1d）展示最新一根时间；5m/15m/30m/60m 保持桶首根时间（与 resampleBars 严格一致）。
    const bucketTime = freq === '1w' || freq === '1d' || freq === '1m' ? nextSource.time : String(active.time)
    writeCombinedBar(active, bucketBase, nextSource, bucketTime)

    return { action: 'update', bar: active, vwapPoint: null, bars, vwap }
  }

  function push(incoming: Bar): BarAggregateUpdate {
    return freq === 'ts' ? pushTs(incoming) : pushBucketed(incoming)
  }

  function seed(raw: Bar[]): ResampledChartData {
    reset()
    if (!raw.length) return { bars, vwap }
    if (freq === 'ts') {
      const lastDay = shanghaiDayKey(String(raw[raw.length - 1]!.time))
      const todayBars = lastDay ? raw.filter((b) => shanghaiDayKey(String(b.time)) === lastDay) : raw
      for (const b of todayBars) pushTs(b)
      return { bars, vwap }
    }
    for (const b of raw) pushBucketed(b)
    return { bars, vwap }
  }

  function snapshot(): ResampledChartData {
    return { bars, vwap }
  }

  return {
    freq,
    seed,
    push,
    snapshot,
    reset,
  }
}
