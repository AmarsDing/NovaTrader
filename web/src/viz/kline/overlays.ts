/**
 * Market Intelligence Overlays for NtKline Pro:
 * 1. Event Flags (news / policy / narrative milestones -> lightweight-charts series markers)
 * 2. BOCPD Change-Point Vertical Lines (vertical dashed markers + compact probability badge)
 * 3. OFI/VPIN Divergence Bands (amber/rose subtle translucent vertical tint when price makes high
 *    while OFI < 0 or VPIN > 90%)
 *
 * Zero raw color literals: all colors derive strictly from semantic Palette tokens.
 */
import {
  type IChartApiBase,
  type IPrimitivePaneRenderer,
  type IPrimitivePaneView,
  type ISeriesPrimitive,
  type Logical,
  type SeriesAttachedParameter,
  type SeriesMarker,
  type Time,
} from 'lightweight-charts'
import { colorWithAlpha, type Palette } from '@/theme/tokens'
import { chartTime } from '@/utils/format'

export type EventFlagKind = 'news' | 'policy' | 'narrative' | 'earnings' | 'risk'

export interface EventMarker {
  id?: string
  time: string | number
  title: string
  kind?: EventFlagKind
  sentiment?: 'positive' | 'negative' | 'neutral'
  importance?: number
}

export interface ChangePointMarker {
  id?: string
  time: string | number
  /** Posterior change-point probability in [0, 1]; null when unavailable. */
  probability?: number | null
  label?: string
  severity?: 'warn' | 'danger' | 'info'
}

export interface DivergenceBand {
  id?: string
  fromTime: string | number
  /** Optional end time (inclusive); defaults to single-bar width around fromTime. */
  toTime?: string | number
  reason: 'ofi_negative' | 'vpin_extreme' | 'both'
  /** 'warn' (amber) or 'danger' (rose); defaults to 'danger' for vpin_extreme/both, 'warn' for ofi_negative. */
  tone?: 'warn' | 'danger'
  label?: string
}

export interface ResolvedChangePoint {
  logical: number
  label: string
  severity: 'warn' | 'danger' | 'info'
}

export interface ResolvedDivergenceBand {
  fromLogical: number
  toLogical: number
  tone: 'warn' | 'danger'
  label: string
}

export interface SignalOverlayState {
  changePoints: ResolvedChangePoint[]
  divergenceBands: ResolvedDivergenceBand[]
}

export interface SignalOverlayPrimitive extends ISeriesPrimitive<Time> {
  setOverlays(state: SignalOverlayState): void
  overlays(): SignalOverlayState
}

const EVENT_PREFIX: Record<EventFlagKind, string> = {
  news: '讯',
  policy: '政',
  narrative: '叙',
  earnings: '绩',
  risk: '警',
}

/** Convert EventMarker[] into lightweight-charts v5 SeriesMarker<Time>[] using semantic tokens. */
export function buildEventSeriesMarkers(
  events: readonly EventMarker[],
  freq: string,
  palette: Palette,
  barIndex?: ReadonlyMap<string | number, number>,
): SeriesMarker<Time>[] {
  const out: SeriesMarker<Time>[] = []
  const groups = new Map<string | number, EventMarker[]>()
  const times = barIndex && events.length ? [...barIndex.keys()].reverse() : []
  for (const ev of events) {
    let time = chartTime(ev.time, freq)
    if (time == null) continue
    if (barIndex && !barIndex.has(time)) {
      // 分钟事件对齐本日最近一根已开盘的 K 线。避免把停牌日、范围外消息堆在首尾。
      if (typeof time !== 'number') continue
      const at = time
      const bar = times.find((t) => typeof t === 'number' && t <= at)
      if (typeof bar !== 'number' || Math.floor(bar / 86400) !== Math.floor(at / 86400)) continue
      time = bar
    }
    const group = groups.get(time) ?? []
    group.push(ev)
    groups.set(time, group)
  }
  for (const [time, group] of groups) {
    const ev = group.find((e) => e.kind === 'risk') ?? group.find((e) => e.sentiment === 'negative') ?? group[0]
    const kind: EventFlagKind = ev.kind ?? 'news'
    const color =
      kind === 'risk' || ev.sentiment === 'negative'
        ? palette.danger
        : kind === 'policy'
          ? palette.accent
          : kind === 'narrative'
            ? palette.ai
            : ev.sentiment === 'positive'
              ? palette.up
              : palette.info
    const shape =
      kind === 'risk'
        ? 'square'
        : ev.sentiment === 'positive'
          ? 'arrowUp'
          : ev.sentiment === 'negative'
            ? 'arrowDown'
            : 'circle'
    const position = ev.sentiment === 'positive' ? 'belowBar' : 'aboveBar'
    const shortTitle = ev.title.length > 10 ? `${ev.title.slice(0, 10)}…` : ev.title
    out.push({
      time: time as Time,
      position,
      color,
      shape,
      size: 0.5,
      text: group.length > 1 ? `${EVENT_PREFIX[kind]}×${group.length}` : barIndex ? EVENT_PREFIX[kind] : `${EVENT_PREFIX[kind]}·${shortTitle}`,
    })
  }
  return out
}

/** Map time values to their logical index in the sorted bar array. */
export function buildTimeToLogicalMap(barTimes: readonly (string | number)[]): Map<string | number, number> {
  const map = new Map<string | number, number>()
  for (let i = 0; i < barTimes.length; i += 1) {
    map.set(barTimes[i], i)
  }
  return map
}

/** Resolve raw BOCPD change-point markers to logical bar coordinates. */
export function resolveChangePoints(
  markers: readonly ChangePointMarker[],
  freq: string,
  timeToLogical: ReadonlyMap<string | number, number>,
): ResolvedChangePoint[] {
  const out: ResolvedChangePoint[] = []
  for (const item of markers) {
    const t = chartTime(item.time, freq)
    if (t == null) continue
    const logical = timeToLogical.get(t)
    if (logical == null) continue
    const probText =
      item.probability != null && Number.isFinite(item.probability)
        ? ` ${(Math.max(0, Math.min(1, item.probability)) * 100).toFixed(0)}%`
        : ''
    const base = item.label?.trim() || 'BOCPD'
    const severity =
      item.severity ?? (item.probability != null && item.probability >= 0.8 ? 'danger' : 'warn')
    out.push({ logical, label: `${base}${probText}`, severity })
  }
  return out
}

const DIVERGENCE_LABEL: Record<DivergenceBand['reason'], string> = {
  ofi_negative: 'OFI背离',
  vpin_extreme: 'VPIN>90%',
  both: 'OFI/VPIN警',
}

/** Resolve OFI/VPIN divergence bands to logical bar spans. */
export function resolveDivergenceBands(
  bands: readonly DivergenceBand[],
  freq: string,
  timeToLogical: ReadonlyMap<string | number, number>,
): ResolvedDivergenceBand[] {
  const out: ResolvedDivergenceBand[] = []
  for (const band of bands) {
    const fromT = chartTime(band.fromTime, freq)
    if (fromT == null) continue
    const fromLogical = timeToLogical.get(fromT)
    if (fromLogical == null) continue
    const toT = band.toTime != null ? chartTime(band.toTime, freq) : fromT
    const toLogical = (toT != null ? timeToLogical.get(toT) : undefined) ?? fromLogical
    const lo = Math.min(fromLogical, toLogical)
    const hi = Math.max(fromLogical, toLogical)
    const tone = band.tone ?? (band.reason === 'ofi_negative' ? 'warn' : 'danger')
    const label = band.label?.trim() || DIVERGENCE_LABEL[band.reason]
    out.push({ fromLogical: lo, toLogical: hi, tone, label })
  }
  return out
}

/**
 * Create the BOCPD Change-Point + OFI/VPIN Divergence Band primitive.
 * Renders cleanly underneath candles (divergence tint) and vertical dashed lines with compact top tags.
 */
export function createSignalOverlayPrimitive(paletteGetter: () => Palette): SignalOverlayPrimitive {
  let chart: IChartApiBase<Time> | null = null
  let requestUpdate: () => void = () => {}
  let state: SignalOverlayState = { changePoints: [], divergenceBands: [] }

  const renderer: IPrimitivePaneRenderer = {
    draw(target) {
      if (!chart || (!state.changePoints.length && !state.divergenceBands.length)) return
      const timeScale = chart.timeScale()
      const p = paletteGetter()
      const barSpacing = timeScale.options().barSpacing || 6

      target.useMediaCoordinateSpace(({ context: ctx, mediaSize }) => {
        ctx.save()

        // 1. OFI/VPIN Divergence vertical translucent bands (amber/rose)
        for (const band of state.divergenceBands) {
          const x1 = timeScale.logicalToCoordinate(band.fromLogical as Logical)
          const x2 = timeScale.logicalToCoordinate(band.toLogical as Logical)
          if (x1 == null && x2 == null) continue
          const left = (x1 ?? x2!) - barSpacing / 2
          const right = (x2 ?? x1!) + barSpacing / 2
          const width = Math.max(4, right - left)
          const baseColor = band.tone === 'danger' ? p.danger : p.warn
          ctx.fillStyle = colorWithAlpha(baseColor, band.tone === 'danger' ? 0.11 : 0.1)
          ctx.fillRect(left, 0, width, mediaSize.height)

          // Crisp 2px top semantic edge bar
          ctx.fillStyle = colorWithAlpha(baseColor, 0.55)
          ctx.fillRect(left, 0, width, 2)
        }

        // 2. BOCPD Change-Point vertical dashed lines + collision-free staggered top pill labels
        ctx.font = '600 11px "IBM Plex Mono", Consolas, monospace'
        ctx.textBaseline = 'top'
        const placedTags: Array<{ left: number; right: number; row: number }> = []
        const BASE_TAG_Y = 26
        const TAG_H = 16
        const TAG_ROW_STEP = 18

        for (const cp of state.changePoints) {
          const x = timeScale.logicalToCoordinate(cp.logical as Logical)
          if (x == null) continue
          const lineX = Math.round(x) + 0.5
          const strokeColor = cp.severity === 'danger' ? p.danger : cp.severity === 'info' ? p.info : p.warn

          ctx.beginPath()
          ctx.setLineDash([4, 3])
          ctx.strokeStyle = colorWithAlpha(strokeColor, 0.8)
          ctx.lineWidth = 1
          ctx.moveTo(lineX, 0)
          ctx.lineTo(lineX, mediaSize.height)
          ctx.stroke()
          ctx.setLineDash([])

          // Compact tag badge offset below OHLCV HUD and staggered across rows to avoid collisions
          const padX = 4
          const textW = ctx.measureText(cp.label).width
          const tagW = textW + padX * 2
          const tagX = Math.max(2, Math.min(mediaSize.width - tagW - 2, lineX - tagW / 2))
          let row = 0
          while (
            row < 4 &&
            placedTags.some((prev) => prev.row === row && !(tagX + tagW + 3 < prev.left || tagX > prev.right + 3))
          ) {
            row += 1
          }
          placedTags.push({ left: tagX, right: tagX + tagW, row })
          const tagY = BASE_TAG_Y + row * TAG_ROW_STEP

          ctx.fillStyle = colorWithAlpha(p.bg1, 0.92)
          ctx.fillRect(tagX, tagY, tagW, TAG_H)
          ctx.strokeStyle = colorWithAlpha(strokeColor, 0.6)
          ctx.lineWidth = 1
          ctx.strokeRect(tagX + 0.5, tagY + 0.5, tagW - 1, TAG_H - 1)
          ctx.fillStyle = strokeColor
          ctx.fillText(cp.label, tagX + padX, tagY + 3)
        }

        ctx.restore()
      })
    },
  }

  const paneView: IPrimitivePaneView = {
    zOrder: () => 'bottom',
    renderer: () => renderer,
  }

  return {
    attached(param: SeriesAttachedParameter<Time>) {
      chart = param.chart as IChartApiBase<Time>
      requestUpdate = param.requestUpdate
    },
    detached() {
      chart = null
      state = { changePoints: [], divergenceBands: [] }
      requestUpdate = () => {}
    },
    paneViews: () => [paneView],
    setOverlays(next: SignalOverlayState) {
      state = next
      requestUpdate()
    },
    overlays: () => state,
  }
}
