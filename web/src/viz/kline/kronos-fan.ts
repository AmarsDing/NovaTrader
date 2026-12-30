/**
 * Kronos Probability Fan Chart Primitive (ISeriesPrimitive<Time>).
 *
 * Renders right-extended probabilistic forecast bands isolated from real OHLC candles:
 * - Outer P10–P90 soft AI purple band
 * - Inner P25–P75 deeper AI purple band
 * - Median P50 dashed trajectory
 * - Vertical subtle dotted separator at anchor boundary
 *
 * Strictly consumes semantic `--nt-ai` color from palette getter (zero raw colors).
 * Obeys "没取到 != 0": null/NaN upsideProb or volatilityAmp stay null in HUD data so UI renders NtMissing.
 */
import {
  type AutoscaleInfo,
  type IChartApiBase,
  type IPrimitivePaneRenderer,
  type IPrimitivePaneView,
  type ISeriesApi,
  type ISeriesPrimitive,
  type Logical,
  type SeriesAttachedParameter,
  type Time,
} from 'lightweight-charts'
import { colorWithAlpha } from '@/theme/tokens'

export interface KronosFanPoint {
  /** Optional timestamp; fan primarily projects from anchorLogical + step for clean future spacing. */
  time?: string | number
  /** Forward step offset from last real bar (1, 2, ...). Defaults to 1-based index. */
  step?: number
  p10: number
  p25: number
  p50: number
  p75: number
  p90: number
}

export interface KronosForecast {
  points: KronosFanPoint[]
  /** Upside probability in [0, 1] (or null when unavailable). */
  upsideProb: number | null
  /** Volatility amplification ratio (e.g. 1.35 => 1.35x, or null when unavailable). */
  volatilityAmp: number | null
  /** Monte Carlo path count (defaults to 30). */
  samples?: number | null
  model?: string
  /** Optional anchor price; defaults to last real bar close. */
  anchorPrice?: number | null
}

export interface KronosFanStyle {
  /** Base AI semantic color (`palette.ai`). */
  ai: string
  /** Subtle border/separator token (`palette.border2`). */
  separator: string
}

export interface KronosHudSummary {
  upsidePctText: string | null
  volAmpText: string | null
  samples: number
  model: string
  horizonSteps: number
  hintText: string
}

export interface KronosFanRenderPayload {
  anchorLogical: number
  anchorPrice: number
  points: KronosFanPoint[]
}

export interface KronosFanPrimitive extends ISeriesPrimitive<Time> {
  setForecast(payload: KronosFanRenderPayload | null): void
  forecast(): KronosFanRenderPayload | null
}

/** Validate and normalize a KronosFanPoint; drops non-finite entries. */
export function sanitizeFanPoints(points: readonly KronosFanPoint[] | undefined | null): KronosFanPoint[] {
  if (!points?.length) return []
  const out: KronosFanPoint[] = []
  for (let i = 0; i < points.length; i += 1) {
    const pt = points[i]
    if (
      !Number.isFinite(pt.p10) ||
      !Number.isFinite(pt.p25) ||
      !Number.isFinite(pt.p50) ||
      !Number.isFinite(pt.p75) ||
      !Number.isFinite(pt.p90)
    ) {
      continue
    }
    const step = pt.step != null && Number.isFinite(pt.step) && pt.step > 0 ? Math.round(pt.step) : i + 1
    // Normalize ordering defensively in case upstream quantiles are unsorted
    const sorted = [pt.p10, pt.p25, pt.p50, pt.p75, pt.p90].sort((a, b) => a - b)
    out.push({
      time: pt.time,
      step,
      p10: sorted[0],
      p25: sorted[1],
      p50: sorted[2],
      p75: sorted[3],
      p90: sorted[4],
    })
  }
  return out.sort((a, b) => (a.step ?? 0) - (b.step ?? 0))
}

/**
 * Parse flat key-value Kronos factor entries into horizon fan points.
 * Supports multi-step naming (kronos_h1_p10..p90 / h1_p10 / p10_1 / p10_h1 / t1_p10 / step1_p10)
 * as well as single-step flat quantiles (kronos_p10..p90 / p10..p90).
 */
export function parseKronosFactorPoints(
  values: readonly { name: string; value: number | null }[] | undefined | null,
): KronosFanPoint[] {
  if (!values?.length) return []
  type QuantileKey = 'p10' | 'p25' | 'p50' | 'p75' | 'p90'
  const byStep = new Map<number, Partial<Record<QuantileKey, number>>>()
  const flat: Record<string, number> = {}

  const stepFirstRe = /^(?:kronos_)?(?:h|t|s|step_?|d)(\d+)_(p10|p25|p50|p75|p90)$/i
  const quantFirstRe = /^(?:kronos_)?(p10|p25|p50|p75|p90)_(?:h|t|s|step_?|d)?(\d+)$/i

  for (const item of values) {
    if (item.value == null || !Number.isFinite(item.value)) continue
    const name = item.name.trim()
    flat[name.toLowerCase()] = item.value

    let step: number | null = null
    let q: QuantileKey | null = null
    const m1 = stepFirstRe.exec(name)
    if (m1) {
      step = Number(m1[1])
      q = m1[2].toLowerCase() as QuantileKey
    } else {
      const m2 = quantFirstRe.exec(name)
      if (m2) {
        q = m2[1].toLowerCase() as QuantileKey
        step = Number(m2[2])
      }
    }
    if (step != null && Number.isFinite(step) && step > 0 && q) {
      const bucket = byStep.get(step) ?? {}
      bucket[q] = item.value
      byStep.set(step, bucket)
    }
  }

  const rawPoints: KronosFanPoint[] = []
  for (const [step, b] of byStep.entries()) {
    if (b.p10 != null && b.p25 != null && b.p50 != null && b.p75 != null && b.p90 != null) {
      rawPoints.push({ step, p10: b.p10, p25: b.p25, p50: b.p50, p75: b.p75, p90: b.p90 })
    }
  }

  if (!rawPoints.length) {
    const p10 = flat.kronos_p10 ?? flat.p10
    const p25 = flat.kronos_p25 ?? flat.p25
    const p50 = flat.kronos_p50 ?? flat.p50
    const p75 = flat.kronos_p75 ?? flat.p75
    const p90 = flat.kronos_p90 ?? flat.p90
    if (
      Number.isFinite(p10) &&
      Number.isFinite(p25) &&
      Number.isFinite(p50) &&
      Number.isFinite(p75) &&
      Number.isFinite(p90)
    ) {
      const rawStep = flat.kronos_horizon ?? flat.horizon ?? flat.step ?? 1
      const step = Number.isFinite(rawStep) && rawStep > 0 ? Math.round(rawStep) : 1
      rawPoints.push({ step, p10, p25, p50, p75, p90 })
    }
  }

  return sanitizeFanPoints(rawPoints)
}

export function parseKronosCloseForecast(values: readonly { name: string; value: number | null }[]): KronosForecast | null {
  // 日终截面也含其他模型的分位和概率，只接受明确标注来源的字段。
  const entries = values.filter((item) => item.name.startsWith('kronos_') && Number.isFinite(item.value))
  const kv = new Map(entries.map(({ name, value }) => [name, value]))
  const prob = kv.get('kronos_up_prob')
  const upsideProb = prob != null && prob >= 0 && prob <= 1 ? prob : null
  const volatilityAmp = kv.get('kronos_vol_amp') ?? null
  const points = parseKronosFactorPoints(entries)
  if (!points.length && upsideProb == null && volatilityAmp == null) return null
  const samples = kv.get('kronos_samples')
  const anchor = kv.get('kronos_anchor_price')
  return {
    points, upsideProb, volatilityAmp, model: 'Kronos',
    samples: samples != null && samples > 0 ? Math.round(samples) : null,
    anchorPrice: anchor != null && anchor > 0 ? anchor : null,
  }
}

/** Build HUD summary strictly respecting "没取到 != 0" (missing metrics stay null). */
export function formatKronosHud(forecast: KronosForecast | null | undefined): KronosHudSummary | null {
  if (!forecast) return null
  const pts = sanitizeFanPoints(forecast.points)
  const samples = forecast.samples != null && Number.isFinite(forecast.samples) && forecast.samples > 0 ? Math.round(forecast.samples) : 30
  const model = forecast.model?.trim() || 'Kronos'
  const upsidePctText =
    forecast.upsideProb != null && Number.isFinite(forecast.upsideProb)
      ? `${(Math.max(0, Math.min(1, forecast.upsideProb)) * 100).toFixed(0)}%`
      : null
  const volAmpText =
    forecast.volatilityAmp != null && Number.isFinite(forecast.volatilityAmp) && forecast.volatilityAmp > 0
      ? `${forecast.volatilityAmp.toFixed(2)}x`
      : null

  return {
    upsidePctText,
    volAmpText,
    samples,
    model,
    horizonSteps: pts.length,
    hintText: `${model} 时序先验：基于蒙特卡洛 N=${samples} 条采样路径生成未来 ${pts.length || '—'} 步概率扇形锥（外层 P10–P90、内层 P25–P75、虚线 P50 中位数），与历史真实 K 线物理隔离，仅供辅助参考，绝不直接触发下单。`,
  }
}

/** Compute vertical price bounds of the fan cone for autoscale inclusion. */
export function kronosPriceBounds(payload: KronosFanRenderPayload | null): { min: number; max: number } | null {
  if (!payload || !payload.points.length || !Number.isFinite(payload.anchorPrice)) return null
  let min = payload.anchorPrice
  let max = payload.anchorPrice
  for (const pt of payload.points) {
    if (pt.p10 < min) min = pt.p10
    if (pt.p90 > max) max = pt.p90
  }
  return { min, max }
}

/**
 * Create the Kronos Fan Chart ISeriesPrimitive.
 * Colors are read lazily from `style()` so theme/skin switches apply automatically without rebuilding.
 */
export function createKronosFanPrimitive(style: () => KronosFanStyle): KronosFanPrimitive {
  let chart: IChartApiBase<Time> | null = null
  let series: ISeriesApi<'Candlestick' | 'Line', Time> | null = null
  let requestUpdate: () => void = () => {}
  let current: KronosFanRenderPayload | null = null

  function drawBand(
    ctx: CanvasRenderingContext2D,
    upperCoords: { x: number; y: number }[],
    lowerCoords: { x: number; y: number }[],
    fillColor: string,
    edgeStroke?: string,
  ) {
    if (upperCoords.length < 2 || lowerCoords.length < 2) return
    ctx.beginPath()
    ctx.moveTo(upperCoords[0].x, upperCoords[0].y)
    for (let i = 1; i < upperCoords.length; i += 1) {
      ctx.lineTo(upperCoords[i].x, upperCoords[i].y)
    }
    for (let i = lowerCoords.length - 1; i >= 0; i -= 1) {
      ctx.lineTo(lowerCoords[i].x, lowerCoords[i].y)
    }
    ctx.closePath()
    ctx.fillStyle = fillColor
    ctx.fill()

    if (edgeStroke) {
      ctx.strokeStyle = edgeStroke
      ctx.lineWidth = 1
      ctx.beginPath()
      ctx.moveTo(upperCoords[0].x, upperCoords[0].y)
      for (let i = 1; i < upperCoords.length; i += 1) ctx.lineTo(upperCoords[i].x, upperCoords[i].y)
      ctx.stroke()

      ctx.beginPath()
      ctx.moveTo(lowerCoords[0].x, lowerCoords[0].y)
      for (let i = 1; i < lowerCoords.length; i += 1) ctx.lineTo(lowerCoords[i].x, lowerCoords[i].y)
      ctx.stroke()
    }
  }

  const renderer: IPrimitivePaneRenderer = {
    draw(target) {
      if (!chart || !series || !current || !current.points.length) return
      const timeScale = chart.timeScale()
      const anchorX = timeScale.logicalToCoordinate(current.anchorLogical as Logical)
      const anchorY = series.priceToCoordinate(current.anchorPrice)
      if (anchorX == null || anchorY == null) return

      const p90Pts: { x: number; y: number }[] = [{ x: anchorX, y: anchorY }]
      const p75Pts: { x: number; y: number }[] = [{ x: anchorX, y: anchorY }]
      const p50Pts: { x: number; y: number }[] = [{ x: anchorX, y: anchorY }]
      const p25Pts: { x: number; y: number }[] = [{ x: anchorX, y: anchorY }]
      const p10Pts: { x: number; y: number }[] = [{ x: anchorX, y: anchorY }]

      for (const pt of current.points) {
        const step = pt.step ?? 1
        const x = timeScale.logicalToCoordinate((current.anchorLogical + step) as Logical)
        const y90 = series.priceToCoordinate(pt.p90)
        const y75 = series.priceToCoordinate(pt.p75)
        const y50 = series.priceToCoordinate(pt.p50)
        const y25 = series.priceToCoordinate(pt.p25)
        const y10 = series.priceToCoordinate(pt.p10)
        if (x == null || y90 == null || y75 == null || y50 == null || y25 == null || y10 == null) continue
        p90Pts.push({ x, y: y90 })
        p75Pts.push({ x, y: y75 })
        p50Pts.push({ x, y: y50 })
        p25Pts.push({ x, y: y25 })
        p10Pts.push({ x, y: y10 })
      }

      if (p50Pts.length < 2) return
      const { ai, separator } = style()

      target.useMediaCoordinateSpace(({ context: ctx, mediaSize }) => {
        ctx.save()

        // 1. Forecast boundary separator (isolates real OHLC candles from probabilistic future zone)
        const boundaryX = Math.round(anchorX) + 0.5
        ctx.beginPath()
        ctx.setLineDash([3, 3])
        ctx.strokeStyle = colorWithAlpha(separator, 0.55)
        ctx.lineWidth = 1
        ctx.moveTo(boundaryX, 0)
        ctx.lineTo(boundaryX, mediaSize.height)
        ctx.stroke()
        ctx.setLineDash([])

        // 2. Outer P10–P90 soft AI purple band
        drawBand(ctx, p90Pts, p10Pts, colorWithAlpha(ai, 0.12), colorWithAlpha(ai, 0.28))

        // 3. Inner P25–P75 deeper AI purple band
        drawBand(ctx, p75Pts, p25Pts, colorWithAlpha(ai, 0.24))

        // 4. P50 median dashed trajectory
        ctx.beginPath()
        ctx.setLineDash([5, 4])
        ctx.strokeStyle = colorWithAlpha(ai, 0.94)
        ctx.lineWidth = 1.75
        ctx.moveTo(p50Pts[0].x, p50Pts[0].y)
        for (let i = 1; i < p50Pts.length; i += 1) {
          ctx.lineTo(p50Pts[i].x, p50Pts[i].y)
        }
        ctx.stroke()
        ctx.setLineDash([])

        // 5. Anchor dot marking transition from real close to forecast
        ctx.beginPath()
        ctx.arc(anchorX, anchorY, 3, 0, Math.PI * 2)
        ctx.fillStyle = ai
        ctx.fill()

        // 6. Right-edge quantile labels (P90 / P50 / P10) with anti-collision clamp
        if (typeof ctx.fillText === 'function') {
          const last90 = p90Pts[p90Pts.length - 1]
          const last50 = p50Pts[p50Pts.length - 1]
          const last10 = p10Pts[p10Pts.length - 1]
          const edgeLabels: Array<{ text: string; x: number; y: number; alpha: number }> = [
            { text: 'P90', x: last90.x + 4, y: last90.y, alpha: 0.78 },
            { text: 'P50', x: last50.x + 4, y: last50.y, alpha: 0.96 },
            { text: 'P10', x: last10.x + 4, y: last10.y, alpha: 0.78 },
          ]
          ctx.font = '600 11px "IBM Plex Mono", Consolas, monospace'
          ctx.textBaseline = 'middle'
          let prevY = -Infinity
          for (const lbl of edgeLabels) {
            if (lbl.x > mediaSize.width - 26) continue
            const drawY = Math.max(8, Math.min(mediaSize.height - 8, Math.max(lbl.y, prevY + 12)))
            prevY = drawY
            ctx.fillStyle = colorWithAlpha(ai, lbl.alpha)
            ctx.fillText(lbl.text, lbl.x, drawY)
          }
        }

        ctx.restore()
      })
    },
  }

  const paneView: IPrimitivePaneView = {
    zOrder: () => 'normal',
    renderer: () => renderer,
  }

  return {
    attached(param: SeriesAttachedParameter<Time>) {
      chart = param.chart as IChartApiBase<Time>
      series = param.series as unknown as ISeriesApi<'Candlestick' | 'Line', Time>
      requestUpdate = param.requestUpdate
    },
    detached() {
      chart = null
      series = null
      current = null
      requestUpdate = () => {}
    },
    paneViews: () => [paneView],
    autoscaleInfo(_startTimePoint: Logical, endTimePoint: Logical): AutoscaleInfo | null {
      if (!current) return null
      // Viewport-gated autoscale: when scrolled far into historical bars away from forecast anchor,
      // do not distort historical Y-axis scale with future fan bounds.
      if (typeof endTimePoint === 'number' && Number.isFinite(endTimePoint) && current.anchorLogical > endTimePoint + 2) {
        return null
      }
      const bounds = kronosPriceBounds(current)
      if (!bounds) return null
      return { priceRange: { minValue: bounds.min, maxValue: bounds.max } }
    },
    setForecast(payload: KronosFanRenderPayload | null) {
      current = payload
      requestUpdate()
    },
    forecast: () => current,
  }
}
