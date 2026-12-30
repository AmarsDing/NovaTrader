/**
 * FreqUI-style declarative plotConfig & incremental indicator engine for NtKline Pro.
 *
 * Design principles:
 * - Zero raw colors: every series references a semantic PaletteToken resolved via useChartPalette().
 * - Data discipline ("没取到 != 0"): missing values or insufficient warmup bars yield null (omitted),
 *   never fabricated 0.
 * - Full incremental parity: updateLast() incrementally updates both main-pane indicators
 *   (MA/EMA/BOLL/VWAP/custom factors) and active subplots (MACD/RSI/KDJ/volume-ratio/OFI/VPIN/custom).
 */
import type { Bar, MarketIndicator } from '@/api/market'
import type { Palette } from '@/theme/tokens'

export type PaletteToken = keyof Palette

export type PlotLineStyle = 'solid' | 'dashed' | 'dotted'

export type MainPlotKind = 'line' | 'band'

export type BuiltinMainCompute = 'ma' | 'ema' | 'boll' | 'vwap'

export type BuiltinSubplotCompute = 'macd' | 'rsi' | 'kdj' | 'vol_ratio'

export interface MainPlotSpec {
  /** Unique identifier (matches key in PlotConfig.mainPlot). */
  id: string
  /** Compact display label for the header toggle chip. */
  label: string
  /** 'line' renders 1 LineSeries; 'band' renders 3 LineSeries (upper / mid / lower). */
  kind: MainPlotKind
  /** Column key in MarketIndicator or custom factor map (for line plots). */
  column?: string
  /** Built-in client computation when backend column is absent or during live updateLast(). */
  compute?: BuiltinMainCompute
  /** Parameters for built-in computation (e.g. { period: 5 } or { period: 20, stdDev: 2 }). */
  params?: {
    period?: number
    stdDev?: number
  }
  /** Primary semantic color token. */
  color: PaletteToken
  /** Optional secondary color token for band upper/lower edges. */
  bandEdgeColor?: PaletteToken
  lineStyle?: PlotLineStyle
  lineWidth?: 1 | 2
  /** Initial visibility; defaults to true. */
  visible?: boolean
  /** Whether to show in the compact header chip strip; defaults to true. */
  inToolbar?: boolean
}

export interface SubplotSeriesSpec {
  id: string
  /** Column key in MarketIndicator, custom factors, or built-in computed outputs. */
  column: string
  type: 'line' | 'histogram'
  color: PaletteToken
  /** Dual-tone histogram tokens (positive -> upColor, negative -> downColor). */
  upColor?: PaletteToken
  downColor?: PaletteToken
  /** Fill alpha for histograms (defaults to 0.55). */
  alpha?: number
  lineStyle?: PlotLineStyle
  lineWidth?: 1 | 2
}

export interface SubplotGuideLine {
  price: number
  color?: PaletteToken
  lineStyle?: PlotLineStyle
  title?: string
}

export interface SubplotSpec {
  id: string
  label: string
  stretchFactor?: number
  visible?: boolean
  /** If true, compute client-side even when backend indicators array is empty. */
  compute?: BuiltinSubplotCompute
  params?: Record<string, number>
  /** Always render when visible & bars exist (even if backend indicators didn't include columns). */
  forceCompute?: boolean
  series: SubplotSeriesSpec[]
  guides?: SubplotGuideLine[]
  inToolbar?: boolean
}

/** FreqUI-style declarative plot configuration. */
export interface PlotConfig {
  mainPlot?: Record<string, Omit<MainPlotSpec, 'id'> & { id?: string }>
  subplots?: Record<string, Omit<SubplotSpec, 'id'> & { id?: string }>
}

export interface NormalizedPlotConfig {
  mainPlot: MainPlotSpec[]
  subplots: SubplotSpec[]
}

/** Arbitrary factor point aligned to bar time (e.g. OFI, VPIN, Kronos, custom strategy factors). */
export interface FactorSeriesPoint {
  time: string | number
  values: Record<string, number | null | undefined>
}

export interface NormalizedBarRow extends Omit<Bar, 'time'> {
  time: string | number
}

export interface SeriesValuePoint {
  time: string | number
  value: number
}

/** Index a series point array by bar time for O(1) crosshair HUD lookups. */
export function seriesPointsToMap(points: readonly SeriesValuePoint[]): Map<string | number, number> {
  const map = new Map<string | number, number>()
  for (const pt of points) {
    if (Number.isFinite(pt.value)) map.set(pt.time, pt.value)
  }
  return map
}

/** Default FreqUI-style configuration preserving MA5/10/20 + MACD/RSI6 defaults while exposing EMA/BOLL/VWAP/KDJ/量比/OFI/VPIN. */
export const DEFAULT_PLOT_CONFIG: PlotConfig = {
  mainPlot: {
    ma5: { label: 'MA5', kind: 'line', column: 'ma5', compute: 'ma', params: { period: 5 }, color: 'accent', visible: true },
    ma10: { label: 'MA10', kind: 'line', column: 'ma10', compute: 'ma', params: { period: 10 }, color: 'accent2', visible: true },
    ma20: { label: 'MA20', kind: 'line', column: 'ma20', compute: 'ma', params: { period: 20 }, color: 'warn', visible: true },
    ema12: { label: 'EMA12', kind: 'line', column: 'ema12', compute: 'ema', params: { period: 12 }, color: 'info', visible: false },
    boll: {
      label: 'BOLL',
      kind: 'band',
      compute: 'boll',
      params: { period: 20, stdDev: 2 },
      color: 'accent2',
      bandEdgeColor: 'info',
      lineStyle: 'dashed',
      visible: false,
    },
    vwap: { label: 'VWAP', kind: 'line', column: 'vwap', compute: 'vwap', color: 'warn', lineStyle: 'dashed', visible: false },
  },
  subplots: {
    macd: {
      label: 'MACD',
      stretchFactor: 0.35,
      visible: true,
      compute: 'macd',
      params: { fast: 12, slow: 26, signal: 9 },
      series: [
        { id: 'macd', column: 'macd', type: 'histogram', color: 'up', upColor: 'up', downColor: 'down', alpha: 0.55 },
        { id: 'dif', column: 'dif', type: 'line', color: 'accent2', lineWidth: 1 },
        { id: 'dea', column: 'dea', type: 'line', color: 'warn', lineWidth: 1 },
      ],
    },
    rsi: {
      label: 'RSI6',
      stretchFactor: 0.25,
      visible: true,
      compute: 'rsi',
      params: { period: 6 },
      series: [{ id: 'rsi6', column: 'rsi6', type: 'line', color: 'accent', lineWidth: 1 }],
      guides: [
        { price: 80, color: 'text3', lineStyle: 'dotted' },
        { price: 20, color: 'text3', lineStyle: 'dotted' },
      ],
    },
    kdj: {
      label: 'KDJ',
      stretchFactor: 0.25,
      visible: false,
      compute: 'kdj',
      params: { n: 9, m1: 3, m2: 3 },
      series: [
        { id: 'k', column: 'k', type: 'line', color: 'accent', lineWidth: 1 },
        { id: 'd', column: 'd', type: 'line', color: 'warn', lineWidth: 1 },
        { id: 'j', column: 'j', type: 'line', color: 'ai', lineWidth: 1 },
      ],
      guides: [
        { price: 80, color: 'text3', lineStyle: 'dotted' },
        { price: 20, color: 'text3', lineStyle: 'dotted' },
      ],
    },
    vol_ratio: {
      label: '量比',
      stretchFactor: 0.22,
      visible: false,
      compute: 'vol_ratio',
      params: { period: 5 },
      series: [{ id: 'vol_ratio', column: 'vol_ratio', type: 'histogram', color: 'accent2', alpha: 0.55 }],
      guides: [{ price: 1, color: 'text3', lineStyle: 'dotted', title: '1x' }],
    },
    ofi: {
      label: 'OFI',
      stretchFactor: 0.22,
      visible: false,
      series: [{ id: 'ofi', column: 'ofi', type: 'histogram', color: 'up', upColor: 'up', downColor: 'down', alpha: 0.6 }],
      guides: [{ price: 0, color: 'text3', lineStyle: 'dotted' }],
    },
    vpin: {
      label: 'VPIN',
      stretchFactor: 0.22,
      visible: false,
      series: [{ id: 'vpin', column: 'vpin', type: 'line', color: 'warn', lineWidth: 1 }],
      guides: [{ price: 0.9, color: 'danger', lineStyle: 'dashed', title: '90%' }],
    },
  },
}

/** Merge caller plotConfig with defaults cleanly (preserving order & allowing overrides or brand-new strategy columns). */
export function normalizePlotConfig(config?: PlotConfig | null): NormalizedPlotConfig {
  const mainSource = config?.mainPlot ? { ...DEFAULT_PLOT_CONFIG.mainPlot, ...config.mainPlot } : (DEFAULT_PLOT_CONFIG.mainPlot ?? {})
  const subSource = config?.subplots ? { ...DEFAULT_PLOT_CONFIG.subplots, ...config.subplots } : (DEFAULT_PLOT_CONFIG.subplots ?? {})

  const mainPlot: MainPlotSpec[] = Object.entries(mainSource).map(([key, spec]) => ({
    ...spec,
    id: spec.id || key,
    column: spec.column ?? key,
    visible: spec.visible ?? true,
    inToolbar: spec.inToolbar ?? true,
  }))

  const subplots: SubplotSpec[] = Object.entries(subSource).map(([key, spec]) => ({
    ...spec,
    id: spec.id || key,
    visible: spec.visible ?? true,
    stretchFactor: spec.stretchFactor ?? 0.25,
    inToolbar: spec.inToolbar ?? true,
  }))

  return { mainPlot, subplots }
}

/** Read a numeric column from indicator point or factor map; non-finite/missing returns null. */
export function readColumnValue(
  column: string,
  indicator?: MarketIndicator,
  factors?: Record<string, number | null | undefined>,
): number | null {
  if (factors && Object.prototype.hasOwnProperty.call(factors, column)) {
    const v = factors[column]
    if (typeof v === 'number' && Number.isFinite(v)) return v
  }
  if (indicator && Object.prototype.hasOwnProperty.call(indicator, column)) {
    const v = (indicator as unknown as Record<string, unknown>)[column]
    if (typeof v === 'number' && Number.isFinite(v)) return v
  }
  return null
}

/* ---------- Pure Technical Computations (Full & Incremental) ---------- */

function isFiniteNum(v: number | null | undefined): v is number {
  return typeof v === 'number' && Number.isFinite(v)
}

export function computeSMA(closes: readonly (number | null | undefined)[], period: number): (number | null)[] {
  const out: (number | null)[] = new Array(closes.length).fill(null)
  if (period <= 0 || closes.length < period) return out
  let sum = 0
  let missing = 0
  for (let i = 0; i < closes.length; i += 1) {
    const cur = closes[i]
    if (isFiniteNum(cur)) sum += cur
    else missing += 1
    if (i >= period) {
      const old = closes[i - period]
      if (isFiniteNum(old)) sum -= old
      else missing -= 1
    }
    if (i >= period - 1 && missing === 0) out[i] = sum / period
  }
  return out
}

export function computeEMA(closes: readonly (number | null | undefined)[], period: number): (number | null)[] {
  const out: (number | null)[] = new Array(closes.length).fill(null)
  if (period <= 0 || closes.length === 0) return out
  const k = 2 / (period + 1)
  let ema: number | null = null
  for (let i = 0; i < closes.length; i += 1) {
    const cur = closes[i]
    if (!isFiniteNum(cur)) {
      out[i] = null
      continue
    }
    ema = ema === null ? cur : cur * k + ema * (1 - k)
    out[i] = ema
  }
  return out
}

export interface BollPoints {
  upper: (number | null)[]
  mid: (number | null)[]
  lower: (number | null)[]
}

export function computeBoll(closes: readonly (number | null | undefined)[], period = 20, stdDev = 2, sample = false): BollPoints {
  const n = closes.length
  const upper: (number | null)[] = new Array(n).fill(null)
  const mid: (number | null)[] = new Array(n).fill(null)
  const lower: (number | null)[] = new Array(n).fill(null)
  if (period <= 1 || n < period) return { upper, mid, lower }
  for (let i = period - 1; i < n; i += 1) {
    let sum = 0
    let valid = true
    for (let j = i - period + 1; j <= i; j += 1) {
      const v = closes[j]
      if (!isFiniteNum(v)) {
        valid = false
        break
      }
      sum += v
    }
    if (!valid) continue
    const mean = sum / period
    let variance = 0
    for (let j = i - period + 1; j <= i; j += 1) {
      const diff = (closes[j] as number) - mean
      variance += diff * diff
    }
    const sd = Math.sqrt(variance / (sample ? period - 1 : period))
    mid[i] = mean
    upper[i] = mean + stdDev * sd
    lower[i] = mean - stdDev * sd
  }
  return { upper, mid, lower }
}

/** chartTime 已把分钟时间戳偏移至上海时间，日线则为交易日期。 */
export function tradingDayKey(time: string | number): string | number {
  if (typeof time === 'string') return time.slice(0, 10)
  return Math.floor(time / 86400)
}

export function computeVWAP(rows: readonly NormalizedBarRow[], freq?: string): (number | null)[] {
  // M02 §4.1 日线逐日计算，缺额或无成交时不沿用上一交易日的价格。
  if (freq === '1d') {
    return rows.map(({ amount, volume }) =>
      isFiniteNum(amount) && amount > 0 && isFiniteNum(volume) && volume > 0 ? amount / volume : null,
    )
  }
  const intraday = freq === 'ts' || freq?.endsWith('m')
  const out: (number | null)[] = new Array(rows.length).fill(null)
  let cumPV = 0
  let cumVol = 0
  for (let i = 0; i < rows.length; i += 1) {
    const row = rows[i]
    if (intraday && i > 0 && tradingDayKey(row.time) !== tradingDayKey(rows[i - 1].time)) {
      cumPV = 0
      cumVol = 0
    }
    const vol = row.volume
    if (vol == null || !Number.isFinite(vol) || vol <= 0) {
      out[i] = cumVol > 0 ? cumPV / cumVol : null
      continue
    }
    const amount = row.amount
    if (amount != null && Number.isFinite(amount) && amount > 0) {
      cumPV += amount
      cumVol += vol
    } else if (row.high != null && row.low != null && row.close != null) {
      const typical = (row.high + row.low + row.close) / 3
      cumPV += typical * vol
      cumVol += vol
    }
    out[i] = cumVol > 0 ? cumPV / cumVol : null
  }
  return out
}

export interface MacdComputed {
  dif: (number | null)[]
  dea: (number | null)[]
  macd: (number | null)[]
}

export function computeMACD(
  closes: readonly (number | null | undefined)[],
  fast = 12,
  slow = 26,
  signal = 9,
): MacdComputed {
  const n = closes.length
  const dif: (number | null)[] = new Array(n).fill(null)
  const dea: (number | null)[] = new Array(n).fill(null)
  const macd: (number | null)[] = new Array(n).fill(null)
  if (n < 2) return { dif, dea, macd }
  const emaFast = computeEMA(closes, fast)
  const emaSlow = computeEMA(closes, slow)
  for (let i = 0; i < n; i += 1) {
    const f = emaFast[i]
    const s = emaSlow[i]
    dif[i] = f != null && s != null ? f - s : null
  }
  const deaNums = computeEMA(dif, signal)
  for (let i = 0; i < n; i += 1) {
    const de = deaNums[i]
    dea[i] = de
    macd[i] = de != null && dif[i] != null ? (dif[i]! - de) * 2 : null
  }
  return { dif, dea, macd }
}

export function computeRSI(closes: readonly (number | null | undefined)[], period = 6): (number | null)[] {
  const n = closes.length
  const out: (number | null)[] = new Array(n).fill(null)
  if (period <= 0 || n <= period) return out
  let prevClose: number | null = null
  let diffCount = 0
  let gainSum = 0
  let lossSum = 0
  let avgGain: number | null = null
  let avgLoss: number | null = null

  for (let i = 0; i < n; i += 1) {
    const cur = closes[i]
    if (!isFiniteNum(cur)) {
      prevClose = null
      out[i] = null
      continue
    }
    if (prevClose === null) {
      prevClose = cur
      continue
    }
    const diff = cur - prevClose
    prevClose = cur
    const gain = diff > 0 ? diff : 0
    const loss = diff < 0 ? -diff : 0
    if (avgGain === null || avgLoss === null) {
      gainSum += gain
      lossSum += loss
      diffCount += 1
      if (diffCount === period) {
        avgGain = gainSum / period
        avgLoss = lossSum / period
        out[i] = avgLoss === 0 ? (avgGain === 0 ? 50 : 100) : 100 - 100 / (1 + avgGain / avgLoss)
      }
    } else {
      avgGain = (avgGain * (period - 1) + gain) / period
      avgLoss = (avgLoss * (period - 1) + loss) / period
      out[i] = avgLoss === 0 ? (avgGain === 0 ? 50 : 100) : 100 - 100 / (1 + avgGain / avgLoss)
    }
  }
  return out
}

export interface KdjComputed {
  k: (number | null)[]
  d: (number | null)[]
  j: (number | null)[]
}

export function computeKDJ(rows: readonly NormalizedBarRow[], nPeriod = 9, m1 = 3, m2 = 3): KdjComputed {
  const n = rows.length
  const kArr: (number | null)[] = new Array(n).fill(null)
  const dArr: (number | null)[] = new Array(n).fill(null)
  const jArr: (number | null)[] = new Array(n).fill(null)
  if (n < nPeriod) return { k: kArr, d: dArr, j: jArr }
  let prevK = 50
  let prevD = 50
  for (let i = nPeriod - 1; i < n; i += 1) {
    let highest = -Infinity
    let lowest = Infinity
    for (let j = i - nPeriod + 1; j <= i; j += 1) {
      const h = rows[j].high
      const l = rows[j].low
      if (h != null && h > highest) highest = h
      if (l != null && l < lowest) lowest = l
    }
    const close = rows[i].close
    if (close == null || !Number.isFinite(highest) || !Number.isFinite(lowest)) continue
    const rsv = highest === lowest ? 50 : ((close - lowest) / (highest - lowest)) * 100
    const k = ((m1 - 1) * prevK + rsv) / m1
    const d = ((m2 - 1) * prevD + k) / m2
    const jVal = 3 * k - 2 * d
    kArr[i] = k
    dArr[i] = d
    jArr[i] = jVal
    prevK = k
    prevD = d
  }
  return { k: kArr, d: dArr, j: jArr }
}

export function computeVolumeRatio(rows: readonly NormalizedBarRow[], period = 5): (number | null)[] {
  const n = rows.length
  const out: (number | null)[] = new Array(n).fill(null)
  if (period <= 0 || n <= period) return out
  for (let i = period; i < n; i += 1) {
    const curVol = rows[i].volume
    if (curVol == null || !Number.isFinite(curVol)) continue
    let sum = 0
    let count = 0
    for (let j = i - period; j < i; j += 1) {
      const v = rows[j].volume
      if (v != null && Number.isFinite(v) && v > 0) {
        sum += v
        count += 1
      }
    }
    if (count > 0 && sum > 0) {
      out[i] = curVol / (sum / count)
    }
  }
  return out
}

/**
 * Evaluate a MainPlotSpec across the full bar array.
 * Prefers backend indicator/factor columns when present; falls back to client-side compute when enabled.
 */
export function evaluateMainPlot(
  spec: MainPlotSpec,
  rows: readonly NormalizedBarRow[],
  indicatorByTime: ReadonlyMap<string | number, MarketIndicator>,
  factorByTime: ReadonlyMap<string | number, Record<string, number | null | undefined>>,
  allowClientFallback: boolean,
  freq?: string,
): Record<string, SeriesValuePoint[]> {
  const closes = rows.map((r) => r.close)

  if (spec.kind === 'band') {
    const period = spec.params?.period ?? 20
    const stdDev = spec.params?.stdDev ?? 2
    const upperCol = `${spec.id}_upper`
    const midCol = `${spec.id}_mid`
    const lowerCol = `${spec.id}_lower`

    const fromBackend = (col: string) =>
      rows
        .map((row) => {
          const val = readColumnValue(col, indicatorByTime.get(row.time), factorByTime.get(row.time))
          return val == null ? null : { time: row.time, value: val }
        })
        .filter((pt): pt is SeriesValuePoint => pt !== null)

    const u = fromBackend(upperCol)
    const m = fromBackend(midCol)
    const l = fromBackend(lowerCol)
    if (u.length || m.length || l.length) {
      return { upper: u, mid: m, lower: l }
    }
    if (spec.compute === 'boll') {
      const boll = computeBoll(closes, period, stdDev, freq === '1d')
      const toPts = (arr: (number | null)[]) =>
        rows
          .map((row, idx) => (arr[idx] == null ? null : { time: row.time, value: arr[idx]! }))
          .filter((pt): pt is SeriesValuePoint => pt !== null)
      return { upper: toPts(boll.upper), mid: toPts(boll.mid), lower: toPts(boll.lower) }
    }
    return { upper: [], mid: [], lower: [] }
  }

  const col = spec.column ?? spec.id
  const backendPoints = rows
    .map((row) => {
      const val = readColumnValue(col, indicatorByTime.get(row.time), factorByTime.get(row.time))
      return val == null ? null : { time: row.time, value: val }
    })
    .filter((pt): pt is SeriesValuePoint => pt !== null)

  if (backendPoints.length > 0 || !allowClientFallback || !spec.compute) {
    return { main: backendPoints }
  }

  let computed: (number | null)[] = []
  if (spec.compute === 'ma') computed = computeSMA(closes, spec.params?.period ?? 5)
  else if (spec.compute === 'ema') computed = computeEMA(closes, spec.params?.period ?? 12)
  else if (spec.compute === 'vwap') computed = computeVWAP(rows, freq)

  return {
    main: rows
      .map((row, idx) => (computed[idx] == null ? null : { time: row.time, value: computed[idx]! }))
      .filter((pt): pt is SeriesValuePoint => pt !== null),
  }
}

/**
 * Evaluate all series inside a SubplotSpec.
 * Returns { hasData, seriesData } where seriesData maps series.id -> SeriesValuePoint[].
 */
export function evaluateSubplot(
  spec: SubplotSpec,
  rows: readonly NormalizedBarRow[],
  indicatorByTime: ReadonlyMap<string | number, MarketIndicator>,
  factorByTime: ReadonlyMap<string | number, Record<string, number | null | undefined>>,
  allowClientFallback: boolean,
): { hasData: boolean; seriesData: Record<string, SeriesValuePoint[]> } {
  const seriesData: Record<string, SeriesValuePoint[]> = {}
  let hasBackend = false

  for (const s of spec.series) {
    const pts = rows
      .map((row) => {
        const val = readColumnValue(s.column, indicatorByTime.get(row.time), factorByTime.get(row.time))
        return val == null ? null : { time: row.time, value: val }
      })
      .filter((pt): pt is SeriesValuePoint => pt !== null)
    if (pts.length > 0) hasBackend = true
    seriesData[s.id] = pts
  }

  if (hasBackend) {
    return { hasData: true, seriesData }
  }

  if (!allowClientFallback || !spec.compute || rows.length === 0) {
    return { hasData: false, seriesData }
  }

  const closes = rows.map((r) => r.close)
  const mapToPts = (arr: (number | null)[]): SeriesValuePoint[] =>
    rows
      .map((row, idx) => (arr[idx] == null ? null : { time: row.time, value: arr[idx]! }))
      .filter((pt): pt is SeriesValuePoint => pt !== null)

  let computedCols: Record<string, (number | null)[]> = {}
  if (spec.compute === 'macd') {
    const m = computeMACD(closes, spec.params?.fast ?? 12, spec.params?.slow ?? 26, spec.params?.signal ?? 9)
    computedCols = { dif: m.dif, dea: m.dea, macd: m.macd }
  } else if (spec.compute === 'rsi') {
    const r = computeRSI(closes, spec.params?.period ?? 6)
    const targetCol = spec.series[0]?.column ?? 'rsi6'
    computedCols = { [targetCol]: r, rsi: r, rsi6: r }
  } else if (spec.compute === 'kdj') {
    const kdj = computeKDJ(rows, spec.params?.n ?? 9, spec.params?.m1 ?? 3, spec.params?.m2 ?? 3)
    computedCols = { k: kdj.k, d: kdj.d, j: kdj.j }
  } else if (spec.compute === 'vol_ratio') {
    const vr = computeVolumeRatio(rows, spec.params?.period ?? 5)
    computedCols = { vol_ratio: vr }
  }

  let hasComputed = false
  for (const s of spec.series) {
    const arr = computedCols[s.column] ?? computedCols[s.id]
    if (arr) {
      const pts = mapToPts(arr)
      if (pts.length > 0) hasComputed = true
      seriesData[s.id] = pts
    }
  }

  return { hasData: hasComputed, seriesData }
}

/**
 * Evaluate the latest single point for a MainPlotSpec after updateLast() mutates the rolling bar ledger.
 * Returns key -> numeric value (or null if unavailable).
 */
export function evaluateMainPlotLast(
  spec: MainPlotSpec,
  rows: readonly NormalizedBarRow[],
  factorPatch?: Record<string, number | null | undefined>,
  freq?: string,
): Record<string, number | null> {
  if (!rows.length) return {}
  const closes = rows.map((r) => r.close)
  const lastIdx = rows.length - 1

  if (spec.kind === 'band') {
    const period = spec.params?.period ?? 20
    const stdDev = spec.params?.stdDev ?? 2
    const uPatch = readColumnValue(`${spec.id}_upper`, undefined, factorPatch)
    const mPatch = readColumnValue(`${spec.id}_mid`, undefined, factorPatch)
    const lPatch = readColumnValue(`${spec.id}_lower`, undefined, factorPatch)
    if (uPatch != null || mPatch != null || lPatch != null) {
      return { upper: uPatch, mid: mPatch, lower: lPatch }
    }
    if (spec.compute === 'boll' && closes.length >= period) {
      const slice = closes.slice(closes.length - period)
      const boll = computeBoll(slice, period, stdDev, freq === '1d')
      const idx = slice.length - 1
      return { upper: boll.upper[idx], mid: boll.mid[idx], lower: boll.lower[idx] }
    }
    return { upper: null, mid: null, lower: null }
  }

  const col = spec.column ?? spec.id
  const patched = readColumnValue(col, undefined, factorPatch)
  if (patched != null) return { main: patched }

  if (spec.compute === 'ma') {
    const period = spec.params?.period ?? 5
    if (closes.length < period) return { main: null }
    let sum = 0
    for (let i = closes.length - period; i < closes.length; i += 1) {
      const v = closes[i]
      if (!isFiniteNum(v)) return { main: null }
      sum += v
    }
    return { main: sum / period }
  }
  if (spec.compute === 'ema') {
    const ema = computeEMA(closes, spec.params?.period ?? 12)
    return { main: ema[lastIdx] }
  }
  if (spec.compute === 'vwap') {
    const vwap = computeVWAP(rows, freq)
    return { main: vwap[lastIdx] }
  }
  return { main: null }
}

/**
 * Evaluate the latest single point for each series inside an active SubplotSpec during updateLast().
 * Prioritizes explicit factorPatch/indicatorPatch values, then falls back to deterministic computation on rolling rows.
 */
export function evaluateSubplotLast(
  spec: SubplotSpec,
  rows: readonly NormalizedBarRow[],
  factorPatch?: Record<string, number | null | undefined>,
): Record<string, number | null> {
  const out: Record<string, number | null> = {}
  if (!rows.length) return out

  let allPatched = true
  for (const s of spec.series) {
    const patched = readColumnValue(s.column, undefined, factorPatch)
    if (patched != null) {
      out[s.id] = patched
    } else {
      allPatched = false
    }
  }
  if (allPatched || !spec.compute) return out

  const lastIdx = rows.length - 1
  const closes = rows.map((r) => r.close)
  let computedCols: Record<string, number | null> = {}

  if (spec.compute === 'macd') {
    const m = computeMACD(closes, spec.params?.fast ?? 12, spec.params?.slow ?? 26, spec.params?.signal ?? 9)
    computedCols = { dif: m.dif[lastIdx], dea: m.dea[lastIdx], macd: m.macd[lastIdx] }
  } else if (spec.compute === 'rsi') {
    const r = computeRSI(closes, spec.params?.period ?? 6)
    const targetCol = spec.series[0]?.column ?? 'rsi6'
    computedCols = { [targetCol]: r[lastIdx], rsi: r[lastIdx], rsi6: r[lastIdx] }
  } else if (spec.compute === 'kdj') {
    const kdj = computeKDJ(rows, spec.params?.n ?? 9, spec.params?.m1 ?? 3, spec.params?.m2 ?? 3)
    computedCols = { k: kdj.k[lastIdx], d: kdj.d[lastIdx], j: kdj.j[lastIdx] }
  } else if (spec.compute === 'vol_ratio') {
    const vr = computeVolumeRatio(rows, spec.params?.period ?? 5)
    computedCols = { vol_ratio: vr[lastIdx] }
  }

  for (const s of spec.series) {
    if (out[s.id] != null) continue
    out[s.id] = computedCols[s.column] ?? computedCols[s.id] ?? null
  }
  return out
}
