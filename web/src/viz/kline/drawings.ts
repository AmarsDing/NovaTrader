/**
 * Lightweight Visual Drawings & Interactive Draggable Order/Stop-Loss/Alert Price Lines.
 *
 * Capabilities:
 * - Horizontal support/resistance lines, alert price lines, two-point trendlines
 * - Active order / cost / stop-loss / take-profit / alert price lines
 * - Dragging a stop-loss, take-profit, or alert line previews the new price in real time and
 *   emits `adjust-price-line` on pointerup (parent opens prefilled M08 trial — NEVER auto-submits!).
 * - Supports 2-decimal A-share and 3-decimal ETF/CB tick precision via pricePrecision(symbol).
 */
import {
  type IChartApiBase,
  type IPrimitivePaneRenderer,
  type IPrimitivePaneView,
  type ISeriesApi,
  type ISeriesPrimitive,
  type Logical,
  type SeriesAttachedParameter,
  type Time,
} from 'lightweight-charts'
import { colorWithAlpha, type Palette } from '@/theme/tokens'
import { pricePrecision } from '@/utils/format'

export type DrawingTool = 'none' | 'hline' | 'trendline' | 'alert'

export interface DrawingRailToolDef {
  tool: Exclude<DrawingTool, 'none'>
  label: string
  title: string
  tone?: 'warn'
}

/** 左侧 28px 竖向画线工具栏定义（TradingView Pro 风格）。 */
export const DRAWING_RAIL_TOOLS: readonly DrawingRailToolDef[] = [
  { tool: 'hline', label: '水平线', title: '水平线（支撑/阻力，点击图面落点）' },
  { tool: 'trendline', label: '趋势线', title: '趋势线（两点连线，右键或 Esc 取消）' },
  { tool: 'alert', label: '预警线', title: '预警线（落点后支持拖拽改价试算）', tone: 'warn' },
] as const

export type InteractivePriceLineKind =
  | 'order'
  | 'cost'
  | 'stop_loss'
  | 'take_profit'
  | 'alert'
  | 'support'
  | 'resistance'

export interface InteractivePriceLine {
  id: string
  kind: InteractivePriceLineKind
  price: number
  title?: string
  /** Defaults to true for stop_loss / take_profit / alert, false for order / cost. */
  draggable?: boolean
  lineStyle?: 'solid' | 'dashed' | 'dotted'
  /** Optional external reference ID (order/position/alert ID) echoed in adjust-price-line. */
  refId?: string
  symbol?: string
}

export interface AdjustPriceLinePayload {
  id: string
  kind: InteractivePriceLineKind
  refId?: string
  symbol?: string
  oldPrice: number
  newPrice: number
  title?: string
}

export interface HorizontalDrawing {
  id: string
  type: 'hline' | 'alert'
  price: number
  label?: string
  tone?: 'accent' | 'warn' | 'danger' | 'success'
}

export interface TrendlineDrawing {
  id: string
  type: 'trendline'
  fromLogical: number
  fromPrice: number
  toLogical: number
  toPrice: number
  /** Optional timestamp anchors so trendlines stay locked across bar prepends/refetches. */
  fromTime?: string | number
  toTime?: string | number
  label?: string
  tone?: 'accent' | 'warn'
}

export type KlineDrawing = HorizontalDrawing | TrendlineDrawing

export interface DragPreviewState {
  lineId: string
  kind: InteractivePriceLineKind
  price: number
  oldPrice?: number
  entryPrice?: number | null
  stopPrice?: number | null
  takePrice?: number | null
  label: string
}

export interface DrawingsRenderState {
  drawings: readonly KlineDrawing[]
  draftTrendline: TrendlineDrawing | null
  dragPreview: DragPreviewState | null
  symbol: string
  selectedDrawingId?: string | null
}

export interface DrawingsPrimitive extends ISeriesPrimitive<Time> {
  setState(next: DrawingsRenderState): void
  state(): DrawingsRenderState
}

/** Round a numeric price to the instrument's tick precision (2 for A-shares, 3 for ETF/CB/LOF/REITs). */
export function roundToTick(value: number, symbol?: string | null): number {
  const digits = pricePrecision(symbol)
  const factor = 10 ** digits
  return Math.round(value * factor) / factor
}

/** Build lightweight-charts priceFormat config aligned with pricePrecision(symbol). */
export function buildPriceFormat(symbol?: string | null): { type: 'price'; precision: 2 | 3; minMove: number } {
  const precision = pricePrecision(symbol)
  return {
    type: 'price',
    precision,
    minMove: precision === 3 ? 0.001 : 0.01,
  }
}

/** Default draggability rule: stop_loss, take_profit, and alert lines are draggable; orders & cost are locked unless explicitly enabled. */
export function isPriceLineDraggable(line: InteractivePriceLine): boolean {
  if (typeof line.draggable === 'boolean') return line.draggable
  return line.kind === 'stop_loss' || line.kind === 'take_profit' || line.kind === 'alert'
}

/** Map InteractivePriceLineKind strictly to semantic Obsidian Palette token. */
export function priceLineColor(kind: InteractivePriceLineKind, palette: Palette): string {
  switch (kind) {
    case 'cost':
      return palette.accent
    case 'stop_loss':
      return palette.danger
    case 'take_profit':
      return palette.up
    case 'alert':
      return palette.warn
    case 'order':
      return palette.info
    case 'support':
      return palette.success
    case 'resistance':
      return palette.danger
  }
}

const DEFAULT_LINE_TITLES: Record<InteractivePriceLineKind, string> = {
  cost: '持仓成本',
  stop_loss: '止损线',
  take_profit: '止盈线',
  alert: '预警价',
  order: '挂单',
  support: '支撑位',
  resistance: '阻力位',
}

export function priceLineTitle(line: InteractivePriceLine): string {
  return line.title?.trim() || DEFAULT_LINE_TITLES[line.kind]
}

/** Hit-test draggable price lines within ±tolerancePx vertically. Returns closest match or null. */
export function hitTestDraggablePriceLine(
  pointerY: number,
  lines: readonly InteractivePriceLine[],
  priceToCoord: (price: number) => number | null,
  tolerancePx = 7,
): InteractivePriceLine | null {
  let best: InteractivePriceLine | null = null
  let bestDist = tolerancePx + 0.001
  for (const line of lines) {
    if (!isPriceLineDraggable(line) || !Number.isFinite(line.price) || line.price <= 0) continue
    const y = priceToCoord(line.price)
    if (y == null) continue
    const dist = Math.abs(pointerY - y)
    if (dist <= bestDist) {
      bestDist = dist
      best = line
    }
  }
  return best
}

/** Point-to-segment distance helper for trendline hit testing. */
export function distanceToSegment(px: number, py: number, x1: number, y1: number, x2: number, y2: number): number {
  const dx = x2 - x1
  const dy = y2 - y1
  const lenSq = dx * dx + dy * dy
  if (lenSq === 0) return Math.hypot(px - x1, py - y1)
  const t = Math.max(0, Math.min(1, ((px - x1) * dx + (py - y1) * dy) / lenSq))
  return Math.hypot(px - (x1 + t * dx), py - (y1 + t * dy))
}

/**
 * Hit-test user drawings (horizontal lines, alerts, and trendlines) within ±tolerancePx.
 * Uses vertical distance for hline/alert and distanceToSegment for trendlines.
 */
export function hitTestDrawing(
  pointerX: number,
  pointerY: number,
  drawings: readonly KlineDrawing[],
  logicalToCoord: (logical: number) => number | null,
  priceToCoord: (price: number) => number | null,
  tolerancePx = 7,
  timeToCoord?: (time: string | number) => number | null,
): KlineDrawing | null {
  let best: KlineDrawing | null = null
  let bestDist = tolerancePx + 0.001
  for (const item of drawings) {
    let dist: number | null = null
    if (item.type === 'trendline') {
      const x1 =
        (item.fromTime != null && timeToCoord ? timeToCoord(item.fromTime) : null) ??
        logicalToCoord(item.fromLogical)
      const x2 =
        (item.toTime != null && timeToCoord ? timeToCoord(item.toTime) : null) ??
        logicalToCoord(item.toLogical)
      const y1 = priceToCoord(item.fromPrice)
      const y2 = priceToCoord(item.toPrice)
      if (x1 != null && x2 != null && y1 != null && y2 != null) {
        dist = distanceToSegment(pointerX, pointerY, x1, y1, x2, y2)
      }
    } else {
      const y = priceToCoord(item.price)
      if (y != null) dist = Math.abs(pointerY - y)
    }
    if (dist != null && dist <= bestDist) {
      bestDist = dist
      best = item
    }
  }
  return best
}

/** Format live Δ% and optional R:R ratio for interactive price-line drag ghost tag. */
export function formatDragMetrics(preview: DragPreviewState): string {
  const parts: string[] = []
  const refPrice =
    preview.entryPrice != null && Number.isFinite(preview.entryPrice) && preview.entryPrice > 0
      ? preview.entryPrice
      : preview.oldPrice != null && Number.isFinite(preview.oldPrice) && preview.oldPrice > 0
        ? preview.oldPrice
        : null
  if (refPrice != null) {
    const deltaPct = ((preview.price - refPrice) / refPrice) * 100
    if (Number.isFinite(deltaPct)) {
      parts.push(`Δ${deltaPct >= 0 ? '+' : ''}${deltaPct.toFixed(2)}%`)
    }
  }
  const entry = preview.entryPrice
  if (entry != null && Number.isFinite(entry) && entry > 0) {
    const sl = preview.kind === 'stop_loss' ? preview.price : preview.stopPrice
    const tp = preview.kind === 'take_profit' ? preview.price : preview.takePrice
    if (sl != null && Number.isFinite(sl) && tp != null && Number.isFinite(tp)) {
      const risk = Math.abs(entry - sl)
      const reward = Math.abs(tp - entry)
      if (risk > 1e-6 && reward > 1e-6) {
        parts.push(`R:R 1:${(reward / risk).toFixed(2)}`)
      }
    }
  }
  return parts.length ? ` · ${parts.join(' · ')}` : ''
}

/** Generate a deterministic-friendly unique ID for newly created drawings. */
let drawingSeq = 0
export function nextDrawingId(prefix: 'hl' | 'tl' | 'al'): string {
  drawingSeq += 1
  return `${prefix}-${drawingSeq}`
}

/**
 * Create the Visual Drawings ISeriesPrimitive.
 * Draws trendlines, horizontal user drawings, and real-time drag preview ghost line during stop-loss/alert drag.
 */
export function createDrawingsPrimitive(paletteGetter: () => Palette): DrawingsPrimitive {
  let chart: IChartApiBase<Time> | null = null
  let series: ISeriesApi<'Candlestick' | 'Line', Time> | null = null
  let requestUpdate: () => void = () => {}
  let current: DrawingsRenderState = {
    drawings: [],
    draftTrendline: null,
    dragPreview: null,
    symbol: '',
    selectedDrawingId: null,
  }

  function resolveTone(tone: HorizontalDrawing['tone'] | TrendlineDrawing['tone'], p: Palette): string {
    if (tone === 'warn') return p.warn
    if (tone === 'danger') return p.danger
    if (tone === 'success') return p.success
    return p.accent
  }

  const renderer: IPrimitivePaneRenderer = {
    draw(target) {
      if (!chart || !series) return
      const activeSeries = series
      const hasContent = current.drawings.length > 0 || current.draftTrendline != null || current.dragPreview != null
      if (!hasContent) return
      const timeScale = chart.timeScale()
      const p = paletteGetter()
      const digits = pricePrecision(current.symbol)
      const selectedId = current.selectedDrawingId ?? null

      target.useMediaCoordinateSpace(({ context: ctx, mediaSize }) => {
        ctx.save()
        ctx.font = '500 10px "IBM Plex Mono", Consolas, monospace'
        ctx.textBaseline = 'middle'

        const resolveTrendX = (logical: number, t?: string | number): number | null => {
          if (t != null && typeof timeScale.timeToCoordinate === 'function') {
            const byTime = timeScale.timeToCoordinate(t as Time)
            if (byTime != null) return byTime
          }
          return timeScale.logicalToCoordinate(logical as Logical)
        }

        const renderTrend = (tr: TrendlineDrawing, dashed: boolean) => {
          const x1 = resolveTrendX(tr.fromLogical, tr.fromTime)
          const x2 = resolveTrendX(tr.toLogical, tr.toTime)
          const y1 = activeSeries.priceToCoordinate(tr.fromPrice)
          const y2 = activeSeries.priceToCoordinate(tr.toPrice)
          if (x1 == null || x2 == null || y1 == null || y2 == null) return
          const isSelected = !dashed && selectedId === tr.id
          const color = resolveTone(tr.tone, p)
          if (isSelected) {
            ctx.beginPath()
            ctx.strokeStyle = colorWithAlpha(color, 0.25)
            ctx.lineWidth = 6
            ctx.moveTo(x1, y1)
            ctx.lineTo(x2, y2)
            ctx.stroke()
          }
          ctx.beginPath()
          if (dashed) ctx.setLineDash([4, 3])
          ctx.strokeStyle = color
          ctx.lineWidth = isSelected ? 2.2 : 1.5
          ctx.moveTo(x1, y1)
          ctx.lineTo(x2, y2)
          ctx.stroke()
          ctx.setLineDash([])

          // Crisp endpoint anchor dots
          for (const [ax, ay] of [
            [x1, y1],
            [x2, y2],
          ]) {
            ctx.beginPath()
            ctx.arc(ax, ay, isSelected ? 4.5 : 3, 0, Math.PI * 2)
            ctx.fillStyle = isSelected ? color : p.bg1
            ctx.fill()
            ctx.strokeStyle = isSelected ? p.text0 : color
            ctx.lineWidth = 1.5
            ctx.stroke()
          }
        }

        const renderHorizontal = (hl: HorizontalDrawing) => {
          const y = activeSeries.priceToCoordinate(hl.price)
          if (y == null) return
          const lineY = Math.round(y) + 0.5
          const isSelected = selectedId === hl.id
          const color = resolveTone(hl.tone ?? (hl.type === 'alert' ? 'warn' : 'accent'), p)
          if (isSelected) {
            ctx.beginPath()
            ctx.strokeStyle = colorWithAlpha(color, 0.24)
            ctx.lineWidth = 5
            ctx.moveTo(0, lineY)
            ctx.lineTo(mediaSize.width, lineY)
            ctx.stroke()
          }
          ctx.beginPath()
          if (hl.type === 'alert') ctx.setLineDash([5, 3])
          ctx.strokeStyle = color
          ctx.lineWidth = isSelected ? 2 : 1
          ctx.moveTo(0, lineY)
          ctx.lineTo(mediaSize.width, lineY)
          ctx.stroke()
          ctx.setLineDash([])

          const baseTag = `${hl.label || (hl.type === 'alert' ? '预警' : '支撑/阻力')} ${hl.price.toFixed(digits)}`
          const tag = isSelected ? `${baseTag} · Del` : baseTag
          const padX = 5
          const tw = ctx.measureText(tag).width + padX * 2
          const tx = Math.max(4, mediaSize.width - tw - 6)
          ctx.fillStyle = colorWithAlpha(p.bg1, 0.92)
          ctx.fillRect(tx, lineY - 9, tw, 18)
          ctx.strokeStyle = isSelected ? color : colorWithAlpha(color, 0.65)
          ctx.lineWidth = 1
          ctx.strokeRect(tx + 0.5, lineY - 8.5, tw - 1, 17)
          ctx.fillStyle = color
          ctx.fillText(tag, tx + padX, lineY)
        }

        for (const item of current.drawings) {
          if (item.type === 'trendline') renderTrend(item, false)
          else renderHorizontal(item)
        }

        if (current.draftTrendline) {
          renderTrend(current.draftTrendline, true)
        }

        if (current.dragPreview) {
          const y = activeSeries.priceToCoordinate(current.dragPreview.price)
          if (y != null) {
            const lineY = Math.round(y) + 0.5
            const color = priceLineColor(current.dragPreview.kind, p)
            ctx.beginPath()
            ctx.setLineDash([6, 3])
            ctx.strokeStyle = color
            ctx.lineWidth = 1.5
            ctx.moveTo(0, lineY)
            ctx.lineTo(mediaSize.width, lineY)
            ctx.stroke()
            ctx.setLineDash([])

            const metrics = formatDragMetrics(current.dragPreview)
            const tag = `调整 ${current.dragPreview.label} → ${current.dragPreview.price.toFixed(digits)}${metrics} (松手预填试算)`
            const padX = 6
            const tw = ctx.measureText(tag).width + padX * 2
            const tx = Math.max(8, (mediaSize.width - tw) / 2)
            ctx.fillStyle = colorWithAlpha(p.bg1, 0.96)
            ctx.fillRect(tx, lineY - 10, tw, 20)
            ctx.strokeStyle = color
            ctx.lineWidth = 1
            ctx.strokeRect(tx + 0.5, lineY - 9.5, tw - 1, 19)
            ctx.fillStyle = color
            ctx.fillText(tag, tx + padX, lineY)
          }
        }

        ctx.restore()
      })
    },
  }

  const paneView: IPrimitivePaneView = {
    zOrder: () => 'top',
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
      current = { drawings: [], draftTrendline: null, dragPreview: null, symbol: '', selectedDrawingId: null }
      requestUpdate = () => {}
    },
    paneViews: () => [paneView],
    setState(next: DrawingsRenderState) {
      current = next
      requestUpdate()
    },
    state: () => current,
  }
}
