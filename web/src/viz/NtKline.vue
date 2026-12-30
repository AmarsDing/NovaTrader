<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch, type PropType } from 'vue'
import {
  CandlestickSeries,
  ColorType,
  createChart,
  createSeriesMarkers,
  createTextWatermark,
  CrosshairMode,
  HistogramSeries,
  LineSeries,
  LineStyle,
  type IChartApi,
  type IPaneApi,
  type IPriceLine,
  type ISeriesApi,
  type ISeriesMarkersPluginApi,
  type ITextWatermarkPluginApi,
  type Logical,
  type SeriesMarker,
  type Time,
} from 'lightweight-charts'
import NtContextMenu, { type NtContextMenuItem } from '@/ui/NtContextMenu.vue'
import NtHint from '@/ui/NtHint.vue'
import NtMissing from '@/ui/NtMissing.vue'
import { CHART_TEXT_STYLE, colorWithAlpha, useChartPalette, type Palette } from '@/theme/tokens'
import { chartTime, compactAmount, price } from '@/utils/format'
import { withCostLine } from '@/utils/kline-transform'
import { isBrokenLimitUp, limitPrices, limitState } from '@/utils/limit'
import { createMeasurePrimitive, measureStats, type MeasurePrimitive, type MeasureStats } from './measure-box'
import { createSessionBandPaneView, sessionBandData, type BandSeriesApi } from './session-bands'
import {
  computeVWAP,
  evaluateMainPlot,
  evaluateMainPlotLast,
  evaluateSubplot,
  evaluateSubplotLast,
  normalizePlotConfig,
  seriesPointsToMap,
  tradingDayKey,
  type FactorSeriesPoint,
  type MainPlotKind,
  type MainPlotSpec,
  type NormalizedBarRow,
  type PaletteToken,
  type PlotConfig,
  type PlotLineStyle,
  type SubplotSpec,
} from './kline/plot-config'
import {
  createKronosFanPrimitive,
  formatKronosHud,
  sanitizeFanPoints,
  type KronosFanPrimitive,
  type KronosForecast,
} from './kline/kronos-fan'
import {
  buildEventSeriesMarkers,
  buildTimeToLogicalMap,
  createSignalOverlayPrimitive,
  resolveChangePoints,
  resolveDivergenceBands,
  type ChangePointMarker,
  type DivergenceBand,
  type EventMarker,
  type SignalOverlayPrimitive,
} from './kline/overlays'
import {
  buildPriceFormat,
  createDrawingsPrimitive,
  distanceToSegment,
  DRAWING_RAIL_TOOLS,
  hitTestDraggablePriceLine,
  hitTestDrawing,
  isPriceLineDraggable,
  nextDrawingId,
  priceLineColor,
  priceLineTitle,
  roundToTick,
  type AdjustPriceLinePayload,
  type DragPreviewState,
  type DrawingTool,
  type DrawingsPrimitive,
  type HorizontalDrawing,
  type InteractivePriceLine,
  type KlineDrawing,
  type TrendlineDrawing,
} from './kline/drawings'
import type { Bar, MarketIndicator } from '@/api/market'

export type {
  AdjustPriceLinePayload,
  ChangePointMarker,
  DivergenceBand,
  DrawingTool,
  EventMarker,
  FactorSeriesPoint,
  InteractivePriceLine,
  KlineDrawing,
  KronosForecast,
  MainPlotSpec,
  PlotConfig,
  SubplotSpec,
}

export interface KlineMarker {
  time: string | number
  position?: 'aboveBar' | 'belowBar' | 'inBar'
  color?: string
  shape?: 'arrowUp' | 'arrowDown' | 'circle' | 'square'
  text?: string
}

/** 图上水平参考线（成本/止损止盈/关键价）；price 非法或 ≤0 的条目不画。 */
export interface KlineLevel {
  price: number
  color?: string
  title?: string
  lineStyle?: 'solid' | 'dashed' | 'dotted'
}

export type KlineScaleMode = 'normal' | 'log' | 'pct'

export interface KlineChipBands {
  peakPrice?: number | null
  cost70Lo?: number | null
  cost70Hi?: number | null
  cost90Lo?: number | null
  cost90Hi?: number | null
}

export interface KlineQuickOrderPayload {
  side: 'buy' | 'sell'
  price: number
  symbol: string
}

export interface KlineAddAlertPayload {
  price: number
  symbol: string
}

const props = defineProps({
  bars: { type: Array as PropType<Bar[]>, default: () => [] },
  indicators: { type: Array as PropType<MarketIndicator[]>, default: () => [] },
  /** 任意策略自定义因子时序（如 OFI / VPIN / 策略因子列）。 */
  factors: { type: Array as PropType<FactorSeriesPoint[]>, default: () => [] },
  /** FreqUI 风格声明式主/副图配置；缺省使用 DEFAULT_PLOT_CONFIG。 */
  plotConfig: { type: Object as PropType<PlotConfig | null>, default: null },
  markers: { type: Array as PropType<KlineMarker[]>, default: () => [] },
  /** 新闻 / 政策 / 叙事里程碑事件旗标。 */
  eventMarkers: { type: Array as PropType<EventMarker[]>, default: () => [] },
  /** BOCPD 变点竖线标记。 */
  changePoints: { type: Array as PropType<ChangePointMarker[]>, default: () => [] },
  /** OFI<0 新高 / VPIN>90% 背离高亮带。 */
  divergenceBands: { type: Array as PropType<DivergenceBand[]>, default: () => [] },
  levels: { type: Array as PropType<KlineLevel[]>, default: () => [] },
  /** 可拖拽/交互式价格线（活动挂单 / 成本 / 止损 / 止盈 / 预警）。 */
  interactiveLines: { type: Array as PropType<InteractivePriceLine[]>, default: () => [] },
  /** 视觉画线列表（水平支撑阻力 / 趋势线 / 预警线）。 */
  drawings: { type: Array as PropType<KlineDrawing[]>, default: () => [] },
  /** W6a 持仓成本线：null/价非正不画（未持仓不显线，不伪造 0 成本）；与 levels 同价时成本语义优先。 */
  cost: { type: Object as PropType<{ price: number; title?: string } | null>, default: null },
  /** Kronos 蒙特卡洛概率扇形锥预测数据。 */
  kronos: { type: Object as PropType<KronosForecast | null>, default: null },
  /** Kronos 概率扇形锥初始开关状态（仅在提供 kronos 数据时默认开启）。 */
  kronosEnabled: { type: Boolean, default: true },
  kronosState: { type: String, default: '' },
  /** 同色联动组十字线时间戳（来自外部同组 K 线）。 */
  crosshairTime: { type: [Number, String] as PropType<number | string | null>, default: null },
  /** 是否显示 32px 紧凑指标与画线工具栏。 */
  showToolbar: { type: Boolean, default: true },
  /** 图表中央的法式水印文本（通常传证券代码）；空串不画。 */
  watermark: { type: String, default: '' },
  /** 证券代码：推断涨跌幅档做「封板」高亮 + ETF/可转债 3 位价格精度；空串不推断。 */
  symbol: { type: String, default: '' },
  /** 昨收价：分时模式绘 0% 虚线基准线，且供分钟图（1m/5m）精确判涨跌停/炸板与涨跌幅。 */
  preClose: { type: Number as PropType<number | null>, default: null },
  /** 可选显式涨停/跌停参考价（ST/新股等特例优先于 preClose 推断）。 */
  limitUp: { type: Number as PropType<number | null>, default: null },
  limitDown: { type: Number as PropType<number | null>, default: null },
  /** 诚实标量筹码分布带（峰价 / 70% / 90% 成本区间；缺失字段显 '—'，绝不合成假筹码柱）。 */
  chipBands: { type: Object as PropType<KlineChipBands | null>, default: null },
  freq: { type: String, default: '1d' },
  /** 图表模式：kline（默认 K 线）或 timeshare（A 股分时走势 + VWAP 均价线）。 */
  mode: { type: String as PropType<'kline' | 'timeshare'>, default: 'kline' },
  /** 分时均价线（VWAP）点列，仅 mode='timeshare' 时渲染。 */
  vwap: { type: Array as PropType<{ time: string | number; value: number }[]>, default: () => [] },
  /** 框选测量开关：true 时图上拖拽画框（measure-box primitive）。 */
  measure: { type: Boolean, default: false },
  height: { type: String, default: '420px' },
})

const emit = defineEmits<{
  (e: 'crosshair', time: number | string | null, priceVal: number | null): void
  (e: 'update:crosshairTime', time: number | string | null): void
  (e: 'adjust-price-line', payload: AdjustPriceLinePayload): void
  (e: 'update:drawings', drawings: KlineDrawing[]): void
  (e: 'toggle-kronos', visible: boolean): void
  (e: 'quick-order', payload: KlineQuickOrderPayload): void
  (e: 'add-alert', payload: KlineAddAlertPayload): void
  (e: 'scale-mode-change', mode: KlineScaleMode): void
}>()

const el = ref<HTMLDivElement | null>(null)
const palette = useChartPalette()

/* ---------- 声明式 plotConfig 状态 ---------- */
const normalizedConfig = computed(() => normalizePlotConfig(props.plotConfig))
const mainVisibility = reactive<Record<string, boolean>>({})
const subVisibility = reactive<Record<string, boolean>>({})
/** 用户手动点击激活过的副图/主图，允许无后端指标时客户端实时计算。 */
const userActivatedMain = reactive<Record<string, boolean>>({})
const userActivatedSub = reactive<Record<string, boolean>>({})
/** 响应式副图挂载状态表：驱动工具条副图芯片的激活样式与 aria-pressed。 */
const activeSubPanes = reactive<Record<string, boolean>>({})

function syncConfigVisibility() {
  for (const spec of normalizedConfig.value.mainPlot) {
    if (mainVisibility[spec.id] === undefined) {
      mainVisibility[spec.id] = spec.visible !== false
    }
  }
  for (const spec of normalizedConfig.value.subplots) {
    if (subVisibility[spec.id] === undefined) {
      subVisibility[spec.id] = spec.visible !== false
    }
  }
}
syncConfigVisibility()

const toolbarMainSpecs = computed(() => normalizedConfig.value.mainPlot.filter((s) => s.inToolbar !== false))
const toolbarSubSpecs = computed(() => normalizedConfig.value.subplots.filter((s) => s.inToolbar !== false))

/* ---------- Kronos & Overlay 开关状态 ---------- */
const kronosVisible = ref<boolean>(Boolean(props.kronos || props.kronosState) && props.kronosEnabled)
let userToggledKronos = false
let kronosRightOffsetApplied = false
let labelOffset = 0
const showEvents = ref<boolean>(true)
const showChangePoints = ref<boolean>(true)
const showDivergence = ref<boolean>(true)

const kronosHud = computed(() => formatKronosHud(props.kronos))

/* ---------- 坐标尺度 / 磁吸 / 副图图例 / 量分布 / 右键菜单状态 ---------- */
const SCALE_MODE_VALUE: Record<KlineScaleMode, number> = { normal: 0, log: 1, pct: 2 }
const SCALE_MODE_LABEL: Record<KlineScaleMode, string> = { normal: '常规', log: '对数', pct: '百分' }
const scaleMode = ref<KlineScaleMode>('normal')
const magnetEnabled = ref<boolean>(true)
const subLegendCollapsed = ref<boolean>(false)
// 作战页隐藏图表工具栏，由外层按钮控制。独立 K 线未绑定时保留本地开关。
const showVolumeProfile = defineModel<boolean>('volumeProfileEnabled', { default: false })

const ctxMenuOpen = ref<boolean>(false)
const ctxMenuX = ref<number>(0)
const ctxMenuY = ref<number>(0)
const ctxMenuPrice = ref<number | null>(null)

/* ---------- 视觉画线 & 交互拖拽状态 ---------- */
const activeTool = ref<DrawingTool>('none')
const localDrawings = ref<KlineDrawing[]>([...props.drawings])
const selectedDrawingId = ref<string | null>(null)
const hoverDraggable = ref<boolean>(false)
let draftTrendAnchor: { logical: number; price: number; time?: string | number } | null = null
let draftTrendline: TrendlineDrawing | null = null
let draggingLine: InteractivePriceLine | null = null
let dragPreview: DragPreviewState | null = null
let activePointerId: number | null = null
let stageResizeObserver: ResizeObserver | null = null
let wasStageHidden = false

/* ---------- lightweight-charts 实例与序列句柄 ---------- */
type PrimarySeries = ISeriesApi<'Candlestick'> | ISeriesApi<'Line'>
let chart: IChartApi | null = null
let candle: ISeriesApi<'Candlestick'> | null = null
let volume: ISeriesApi<'Histogram'> | null = null
let tsLine: ISeriesApi<'Line'> | null = null
let vwapLine: ISeriesApi<'Line'> | null = null
let markersApi: ISeriesMarkersPluginApi<Time> | null = null
let markersHost: PrimarySeries | null = null
let watermarkApi: ITextWatermarkPluginApi<Time> | null = null
let priceLines: IPriceLine[] = []
let priceLineHost: PrimarySeries | null = null
let bandSeries: BandSeriesApi | null = null

function activePrimarySeries(): PrimarySeries | null {
  return props.mode === 'timeshare' && tsLine ? tsLine : candle
}

/** 主图动态序列：spec.id -> { kind, series }。 */
interface ManagedMainSeries {
  kind: MainPlotKind
  series: Record<string, ISeriesApi<'Line'>>
}
const mainSeriesMap = new Map<string, ManagedMainSeries>()

/** 副图动态窗格：spec.id -> { spec, signature, pane, series }。 */
interface ManagedSubPane {
  spec: SubplotSpec
  signature: string
  pane: IPaneApi<Time>
  series: Map<string, ISeriesApi<'Line'> | ISeriesApi<'Histogram'>>
}
const subPanesMap = new Map<string, ManagedSubPane>()

function subPaneSignature(spec: SubplotSpec): string {
  return JSON.stringify({
    stretchFactor: spec.stretchFactor ?? 0.25,
    series: spec.series,
    guides: spec.guides ?? [],
    compute: spec.compute ?? null,
    params: spec.params ?? null,
  })
}

/** 惰性挂载的 primitives（仅在有数据/激活时附着，避免闲置开销；支持 K 线/分时切换跟随主序列）。 */
let measurePrim: MeasurePrimitive | null = null
let measureHost: PrimarySeries | null = null
let kronosPrim: KronosFanPrimitive | null = null
let kronosHost: PrimarySeries | null = null
let overlayPrim: SignalOverlayPrimitive | null = null
let overlayHost: PrimarySeries | null = null
let drawingsPrim: DrawingsPrimitive | null = null
let drawingsHost: PrimarySeries | null = null

/** 测量读数、十字线 HUD 状态与本地滚动账本。 */
const measureReadout = ref<MeasureStats | null>(null)
const hoveredTime = ref<string | number | null>(null)
const hudVersion = ref(0)
let lastRows: NormalizedBarRow[] = []
let lastPrevCloses: (number | null)[] = []
const barIndexByTime = new Map<string | number, number>()
const vwapByTime = new Map<string | number, number>()
const mainEvalCache = new Map<string, Record<string, Map<string | number, number>>>()
const subEvalCache = new Map<string, Record<string, Map<string | number, number>>>()
let lastTimeNum: number | null = null
let fittedKey: string | null = null
let lastIsTs = false
let lastPricePrecision: 2 | 3 | null = null
let syncingCrosshair = false

function currentFitKey(): string {
  return `${props.symbol}|${props.freq}|${props.mode}`
}

function resolveChartGridColor(p: Palette): string {
  if (typeof document !== 'undefined') {
    const cs = getComputedStyle(document.documentElement)
    const chartGrid = cs.getPropertyValue('--nt-chart-grid').trim()
    if (chartGrid) return chartGrid
    const border0 = cs.getPropertyValue('--nt-border-0').trim()
    if (border0) return border0
  }
  return p.border1
}

function resolveLastDirectionColor(p: Palette): string {
  if (!lastRows.length) return p.accent
  const idx = lastRows.length - 1
  const row = lastRows[idx]
  const prev = lastPrevCloses[idx]
  if (row.close != null && prev != null && Number.isFinite(prev) && prev > 0) {
    return row.close >= prev ? p.up : p.down
  }
  if (row.close != null && row.open != null) {
    return row.close >= row.open ? p.up : p.down
  }
  return p.up
}

function applyCandleDirectionColor() {
  const p = palette.value
  const dirColor = resolveLastDirectionColor(p)
  candle?.applyOptions({
    upColor: p.up,
    downColor: p.down,
    borderUpColor: p.up,
    borderDownColor: p.down,
    wickUpColor: p.up,
    wickDownColor: p.down,
    priceLineColor: dirColor,
  })
  tsLine?.applyOptions({
    color: p.accent,
    priceLineColor: dirColor,
  })
}

function currentActionPrice(): number | null {
  if (ctxMenuPrice.value != null && Number.isFinite(ctxMenuPrice.value) && ctxMenuPrice.value > 0) {
    return ctxMenuPrice.value
  }
  if (!lastRows.length) return null
  const t = hoveredTime.value
  const idx = t != null && barIndexByTime.has(t) ? barIndexByTime.get(t)! : lastRows.length - 1
  const c = lastRows[idx]?.close
  return c != null && Number.isFinite(c) && c > 0 ? roundToTick(c, props.symbol) : null
}

function setScaleMode(next: KlineScaleMode) {
  scaleMode.value = next
  chart?.priceScale('right')?.applyOptions({ mode: SCALE_MODE_VALUE[next] })
  emit('scale-mode-change', next)
}

function cycleScaleMode() {
  const order: KlineScaleMode[] = ['normal', 'log', 'pct']
  const idx = order.indexOf(scaleMode.value)
  setScaleMode(order[(idx + 1) % order.length])
}

function toggleMagnet() {
  magnetEnabled.value = !magnetEnabled.value
  chart?.applyOptions({
    crosshair: {
      mode: magnetEnabled.value ? CrosshairMode.MagnetOHLC : CrosshairMode.Normal,
    },
  })
}

function addAlertAtPrice(targetPrice: number) {
  if (!Number.isFinite(targetPrice) || targetPrice <= 0) return
  const snapped = roundToTick(targetPrice, props.symbol)
  const next: KlineDrawing = {
    id: nextDrawingId('al'),
    type: 'alert',
    price: snapped,
    label: '预警价',
    tone: 'warn',
  }
  localDrawings.value = [...localDrawings.value, next]
  emit('update:drawings', localDrawings.value)
  emit('add-alert', { price: snapped, symbol: props.symbol })
  syncDrawingsPrimitive()
}

function triggerQuickOrder(side: 'buy' | 'sell', targetPrice: number | null) {
  if (targetPrice == null || !Number.isFinite(targetPrice) || targetPrice <= 0) return
  emit('quick-order', { side, price: roundToTick(targetPrice, props.symbol), symbol: props.symbol })
}

function resolveLogicalTime(logical: number): string | number | undefined {
  const idx = Math.round(logical)
  if (idx >= 0 && idx < lastRows.length) return lastRows[idx]?.time
  return undefined
}

interface VolumeProfileBin {
  price: number
  ratio: number
  isPeak: boolean
}

const visibleVolumeProfile = computed<{ bins: VolumeProfileBin[]; peakPrice: number | null }>(() => {
  void hudVersion.value
  if (!showVolumeProfile.value || !lastRows.length) return { bins: [], peakPrice: null }
  const rows = lastRows
  let minP = Infinity
  let maxP = -Infinity
  for (const r of rows) {
    if (r.low != null && r.low < minP) minP = r.low
    if (r.high != null && r.high > maxP) maxP = r.high
  }
  if (!Number.isFinite(minP) || !Number.isFinite(maxP) || maxP <= minP) {
    return { bins: [], peakPrice: null }
  }
  const BIN_COUNT = 14
  const step = (maxP - minP) / BIN_COUNT
  const buckets = new Array<number>(BIN_COUNT).fill(0)
  for (const r of rows) {
    const vol = r.volume != null && Number.isFinite(r.volume) && r.volume > 0 ? r.volume : 0
    if (vol <= 0 || r.close == null) continue
    const typical = r.high != null && r.low != null ? (r.high + r.low + r.close) / 3 : r.close
    const bIdx = Math.max(0, Math.min(BIN_COUNT - 1, Math.floor((typical - minP) / step)))
    buckets[bIdx] += vol
  }
  const maxVol = Math.max(...buckets, 0)
  if (maxVol <= 0) return { bins: [], peakPrice: null }
  let peakIdx = 0
  for (let i = 1; i < BIN_COUNT; i += 1) {
    if (buckets[i] > buckets[peakIdx]) peakIdx = i
  }
  const bins: VolumeProfileBin[] = []
  for (let i = BIN_COUNT - 1; i >= 0; i -= 1) {
    bins.push({
      price: roundToTick(minP + (i + 0.5) * step, props.symbol),
      ratio: buckets[i] / maxVol,
      isPeak: i === peakIdx,
    })
  }
  return {
    bins,
    peakPrice: roundToTick(minP + (peakIdx + 0.5) * step, props.symbol),
  }
})

const hasScalarChipBands = computed(() => {
  const c = props.chipBands
  if (!c) return false
  return (
    (c.peakPrice != null && Number.isFinite(c.peakPrice) && c.peakPrice > 0) ||
    (c.cost70Lo != null && Number.isFinite(c.cost70Lo) && c.cost70Hi != null && Number.isFinite(c.cost70Hi)) ||
    (c.cost90Lo != null && Number.isFinite(c.cost90Lo) && c.cost90Hi != null && Number.isFinite(c.cost90Hi))
  )
})

const contextMenuItems = computed<NtContextMenuItem[]>(() => {
  const pVal = ctxMenuPrice.value
  const hasP = pVal != null && Number.isFinite(pVal) && pVal > 0
  const pLabel = hasP ? price(pVal, props.symbol) : '—'
  return [
    {
      id: 'kline-price-head',
      label: `价位 @ ${pLabel}`,
      shortcut: props.symbol || undefined,
      disabled: true,
    },
    { id: 'div-order', divider: true },
    {
      id: 'kline-buy',
      label: `限价买入 @ ${pLabel}`,
      disabled: !hasP,
      action: () => triggerQuickOrder('buy', pVal),
    },
    {
      id: 'kline-sell',
      label: `限价卖出 @ ${pLabel}`,
      disabled: !hasP,
      action: () => triggerQuickOrder('sell', pVal),
    },
    {
      id: 'kline-alert',
      label: `添加价格预警 @ ${pLabel}`,
      disabled: !hasP,
      action: () => {
        if (hasP) addAlertAtPrice(pVal!)
      },
    },
    { id: 'div-scale', divider: true },
    {
      id: 'scale-normal',
      label: '常规坐标 (Normal)',
      checked: scaleMode.value === 'normal',
      action: () => setScaleMode('normal'),
    },
    {
      id: 'scale-log',
      label: '对数坐标 (Log)',
      checked: scaleMode.value === 'log',
      action: () => setScaleMode('log'),
    },
    {
      id: 'scale-pct',
      label: '百分比坐标 (%)',
      checked: scaleMode.value === 'pct',
      action: () => setScaleMode('pct'),
    },
    { id: 'div-view', divider: true },
    {
      id: 'toggle-magnet',
      label: '磁吸 OHLC 与指标线',
      checked: magnetEnabled.value,
      action: () => toggleMagnet(),
    },
    {
      id: 'reset-view',
      label: '重置视图',
      action: () => refit(),
    },
  ]
})

const LINE_STYLE_MAP: Record<PlotLineStyle, LineStyle> = {
  solid: LineStyle.Solid,
  dashed: LineStyle.Dashed,
  dotted: LineStyle.Dotted,
}

function tokenColor(token: PaletteToken | undefined): string {
  const p = palette.value
  return token && token in p ? p[token] : p.accent
}

function bandColors() {
  const p = palette.value
  return {
    morning: colorWithAlpha(p.accent, 0.07),
    quiet: colorWithAlpha(p.text3, 0.06),
    closing: colorWithAlpha(p.accent2, 0.07),
  }
}

function isDailyLikeFreq(freq: string): boolean {
  return freq === '1d' || freq === '1w'
}

/** 计算每根 K 线的昨收基准：日/周线取前一根收盘；分钟/分时优先用今日 preClose，跨日旧段取前一日末根收盘。 */
function buildPrevCloses(data: readonly NormalizedBarRow[]): (number | null)[] {
  const out: (number | null)[] = new Array(data.length).fill(null)
  if (!data.length) return out
  if (isDailyLikeFreq(props.freq)) {
    for (let i = 1; i < data.length; i += 1) {
      out[i] = data[i - 1].close
    }
    return out
  }
  const hasPreClose = props.preClose != null && Number.isFinite(props.preClose) && props.preClose > 0
  const lastDay = tradingDayKey(data[data.length - 1].time)
  let curDay: string | number | null = null
  let priorDayClose: number | null = null
  for (let i = 0; i < data.length; i += 1) {
    const day = tradingDayKey(data[i].time)
    if (curDay !== null && day !== curDay) {
      priorDayClose = data[i - 1].close ?? priorDayClose
    }
    curDay = day
    out[i] = day === lastDay && hasPreClose ? props.preClose! : priorDayClose
  }
  return out
}

/** 封板行的单项着色：涨停琥珀金描边+影线、跌停冷青描边+影线，直观区分涨跌停封死。 */
function limitFrame(close: number | null, high: number | null, low: number | null, prevClose: number | null) {
  const state = limitState(close, high, low, prevClose, props.symbol)
  if (state === 'up') return { borderColor: palette.value.warn, wickColor: palette.value.warn }
  if (state === 'down') return { borderColor: palette.value.info, wickColor: palette.value.info }
  return {}
}

function compactVol(v: number | null | undefined): string {
  if (v == null || !Number.isFinite(v)) return '—'
  const abs = Math.abs(v)
  if (abs >= 1e8) return `${(v / 1e8).toFixed(2)}亿`
  if (abs >= 1e4) return `${(v / 1e4).toFixed(2)}万`
  return String(Math.round(v))
}

function formatHudTime(time: string | number): string {
  if (typeof time === 'string') return time
  if (!Number.isFinite(time)) return ''
  const d = new Date(time * 1000)
  const mm = String(d.getUTCMonth() + 1).padStart(2, '0')
  const dd = String(d.getUTCDate()).padStart(2, '0')
  const hh = String(d.getUTCHours()).padStart(2, '0')
  const mi = String(d.getUTCMinutes()).padStart(2, '0')
  return `${mm}-${dd} ${hh}:${mi}`
}

function formatSubValue(specId: string, val: number | null | undefined): string {
  if (val == null || !Number.isFinite(val)) return '—'
  if (specId === 'macd' || specId === 'vpin') return val.toFixed(3)
  if (Math.abs(val) >= 100) return val.toFixed(1)
  return val.toFixed(2)
}

interface HudBarSummary {
  timeText: string
  openText: string
  highText: string
  lowText: string
  closeText: string
  chgText: string | null
  chgPctText: string | null
  ampText: string | null
  volText: string
  amtText: string | null
  vwapText: string | null
  toneClass: 'is-up' | 'is-down' | ''
  limitBadge: { text: string; toneClass: 'is-up' | 'is-down' | 'is-warn' } | null
  rowTime: string | number
}

const hudBar = computed<HudBarSummary | null>(() => {
  void hudVersion.value
  if (!lastRows.length) return null
  const t = hoveredTime.value
  const idx = t != null && barIndexByTime.has(t) ? barIndexByTime.get(t)! : lastRows.length - 1
  const row = lastRows[idx]
  if (!row) return null
  const refPrev = lastPrevCloses[idx] ?? null
  const chg = row.close != null && refPrev != null && refPrev > 0 ? row.close - refPrev : null
  const chgPct = chg != null && refPrev != null && refPrev > 0 ? (chg / refPrev) * 100 : null
  const amp =
    row.high != null && row.low != null && refPrev != null && refPrev > 0
      ? ((row.high - row.low) / refPrev) * 100
      : null
  const toneClass: 'is-up' | 'is-down' | '' =
    chg != null
      ? chg > 0
        ? 'is-up'
        : chg < 0
          ? 'is-down'
          : ''
      : row.close != null && row.open != null
        ? row.close > row.open
          ? 'is-up'
          : row.close < row.open
            ? 'is-down'
            : ''
        : ''

  const sym = props.symbol
  const lState = sym ? limitState(row.close, row.high, row.low, refPrev, sym) : null
  const broken = !lState && sym ? isBrokenLimitUp(row.close, row.high, refPrev, sym) : false
  const limitBadge: HudBarSummary['limitBadge'] =
    lState === 'up'
      ? { text: '涨停', toneClass: 'is-up' }
      : lState === 'down'
        ? { text: '跌停', toneClass: 'is-down' }
        : broken
          ? { text: '炸', toneClass: 'is-warn' }
          : null

  const vwapVal = vwapByTime.get(row.time) ?? mainEvalCache.get('vwap')?.main?.get(row.time) ?? null
  const sign = chg != null && chg > 0 ? '+' : ''
  return {
    timeText: formatHudTime(row.time),
    openText: row.open != null ? price(row.open, sym) : '—',
    highText: row.high != null ? price(row.high, sym) : '—',
    lowText: row.low != null ? price(row.low, sym) : '—',
    closeText: row.close != null ? price(row.close, sym) : '—',
    chgText: chg != null ? `${sign}${price(chg, sym)}` : null,
    chgPctText: chgPct != null ? `${sign}${chgPct.toFixed(2)}%` : null,
    ampText: amp != null ? `${amp.toFixed(2)}%` : null,
    volText: compactVol(row.volume),
    amtText: row.amount != null && Number.isFinite(row.amount) && row.amount > 0 ? compactAmount(row.amount) : null,
    vwapText: vwapVal != null && Number.isFinite(vwapVal) ? price(vwapVal, sym) : null,
    toneClass,
    limitBadge,
    rowTime: row.time,
  }
})

interface HudMainIndicatorItem {
  id: string
  label: string
  colorToken: PaletteToken
  valueText: string
}

const hudMainIndicators = computed<HudMainIndicatorItem[]>(() => {
  void hudVersion.value
  const bar = hudBar.value
  if (!bar || props.mode === 'timeshare') return []
  const items: HudMainIndicatorItem[] = []
  for (const spec of normalizedConfig.value.mainPlot) {
    if (mainVisibility[spec.id] === false) continue
    const cache = mainEvalCache.get(spec.id)
    if (!cache) continue
    if (spec.kind === 'band') {
      const hasAny = (cache.upper?.size ?? 0) > 0 || (cache.mid?.size ?? 0) > 0 || (cache.lower?.size ?? 0) > 0
      if (!hasAny) continue
      const u = cache.upper?.get(bar.rowTime)
      const m = cache.mid?.get(bar.rowTime)
      const l = cache.lower?.get(bar.rowTime)
      items.push({
        id: spec.id,
        label: spec.label,
        colorToken: spec.color,
        valueText: `${u != null ? price(u, props.symbol) : '—'}/${m != null ? price(m, props.symbol) : '—'}/${l != null ? price(l, props.symbol) : '—'}`,
      })
    } else {
      if ((cache.main?.size ?? 0) === 0) continue
      const v = cache.main?.get(bar.rowTime)
      items.push({
        id: spec.id,
        label: spec.label,
        colorToken: spec.color,
        valueText: v != null ? price(v, props.symbol) : '—',
      })
    }
  }
  return items
})

interface HudSubplotSeriesItem {
  id: string
  label: string
  colorToken: PaletteToken
  valueText: string
}

interface HudSubplotGroup {
  id: string
  label: string
  items: HudSubplotSeriesItem[]
}

const hudSubplots = computed<HudSubplotGroup[]>(() => {
  void hudVersion.value
  const bar = hudBar.value
  if (!bar) return []
  const groups: HudSubplotGroup[] = []
  for (const spec of normalizedConfig.value.subplots) {
    if (!activeSubPanes[spec.id]) continue
    const cache = subEvalCache.get(spec.id)
    if (!cache) continue
    const items: HudSubplotSeriesItem[] = spec.series.map((sSpec) => {
      const val = cache[sSpec.id]?.get(bar.rowTime)
      const colorToken: PaletteToken =
        sSpec.upColor && sSpec.downColor && val != null
          ? val >= 0
            ? sSpec.upColor
            : sSpec.downColor
          : sSpec.color
      return {
        id: sSpec.id,
        label: spec.series.length === 1 ? spec.label : sSpec.id.toUpperCase(),
        colorToken,
        valueText: formatSubValue(spec.id, val),
      }
    })
    groups.push({ id: spec.id, label: spec.label, items })
  }
  return groups
})

function timeNum(time: string | number): number {
  if (typeof time === 'number') return time
  const parsed = Date.parse(time)
  return Number.isFinite(parsed) ? parsed : NaN
}

function seriesRows(): NormalizedBarRow[] {
  const list = props.bars
    .map((bar) => {
      const time = chartTime(bar.time, props.freq)
      if (time == null || bar.open == null || bar.high == null || bar.low == null || bar.close == null) return null
      return { ...bar, time }
    })
    .filter((row): row is NormalizedBarRow => row !== null)
    .sort((a, b) => (a.time > b.time ? 1 : a.time < b.time ? -1 : 0))
  const unique: NormalizedBarRow[] = []
  list.forEach((row) => {
    if (unique.length && unique[unique.length - 1].time === row.time) unique[unique.length - 1] = row
    else unique.push(row)
  })
  return unique
}

function watermarkOptions(text: string) {
  const label = text.trim()
  return {
    visible: label.length > 0,
    horzAlign: 'center' as const,
    vertAlign: 'center' as const,
    lines: label
      ? [{ text: label, color: colorWithAlpha(palette.value.text3, 0.28), fontSize: 44, fontFamily: CHART_TEXT_STYLE.fontFamily, fontStyle: 'bold' }]
      : [],
  }
}

/* ---------- 框选测量 ---------- */
let measureAnchor: { logical: number; price: number } | null = null

function measureStyle() {
  const p = palette.value
  return { fill: colorWithAlpha(p.accent, 0.08), stroke: colorWithAlpha(p.accent, 0.55) }
}

function clearMeasure() {
  measureAnchor = null
  measureReadout.value = null
  if (measurePrim && measureHost) measureHost.detachPrimitive(measurePrim)
  measurePrim = null
  measureHost = null
}

function pointerToChartPoint(event: PointerEvent): { logical: number; price: number; x: number; y: number } | null {
  const host = activePrimarySeries()
  if (!chart || !host || !el.value) return null
  const frame = el.value.getBoundingClientRect()
  const x = event.clientX - frame.left
  const y = event.clientY - frame.top
  const logical = chart.timeScale().coordinateToLogical(x)
  const rawPrice = host.coordinateToPrice(y)
  const point = rawPrice == null ? NaN : Number(rawPrice)
  if (logical == null || !Number.isFinite(point)) return null
  return { logical: logical as number, price: point, x, y }
}

function pushMeasure(point: { logical: number; price: number }) {
  if (!measureAnchor) return
  const host = activePrimarySeries()
  if (!host) return
  if (measurePrim && measureHost && measureHost !== host) {
    measureHost.detachPrimitive(measurePrim)
    measurePrim = null
    measureHost = null
  }
  if (!measurePrim) {
    measurePrim = createMeasurePrimitive(measureStyle)
    host.attachPrimitive(measurePrim)
    measureHost = host
  }
  measurePrim?.setBox({
    fromLogical: measureAnchor.logical,
    toLogical: point.logical,
    fromPrice: measureAnchor.price,
    toPrice: point.price,
  })
  measureReadout.value = measureStats(lastRows, measureAnchor.logical, point.logical)
}

/* ---------- 交互价格线 + 视觉画线管理 ---------- */
function allDraggableLines(): InteractivePriceLine[] {
  const fromProps = props.interactiveLines.filter((line) => isPriceLineDraggable(line) && Number.isFinite(line.price) && line.price > 0)
  const fromAlertDrawings: InteractivePriceLine[] = localDrawings.value
    .filter((d): d is HorizontalDrawing => d.type === 'alert' && Number.isFinite(d.price) && d.price > 0)
    .map((d) => ({
      id: d.id,
      kind: 'alert' as const,
      price: d.price,
      title: d.label || '预警价',
      draggable: true,
      symbol: props.symbol || undefined,
    }))
  return [...fromProps, ...fromAlertDrawings]
}

function syncDrawingsPrimitive() {
  const host = activePrimarySeries()
  if (!host) return
  const needsPrimitive = localDrawings.value.length > 0 || draftTrendline != null || dragPreview != null
  if (!needsPrimitive) {
    if (drawingsPrim && drawingsHost) {
      drawingsHost.detachPrimitive(drawingsPrim)
      drawingsPrim = null
      drawingsHost = null
    }
    return
  }
  if (drawingsPrim && drawingsHost && drawingsHost !== host) {
    drawingsHost.detachPrimitive(drawingsPrim)
    drawingsPrim = null
    drawingsHost = null
  }
  if (!drawingsPrim) {
    drawingsPrim = createDrawingsPrimitive(() => palette.value)
    host.attachPrimitive(drawingsPrim)
    drawingsHost = host
  }
  drawingsPrim.setState({
    drawings: localDrawings.value,
    draftTrendline,
    dragPreview,
    symbol: props.symbol,
    selectedDrawingId: selectedDrawingId.value,
  })
}

function clearDrawings() {
  localDrawings.value = []
  selectedDrawingId.value = null
  draftTrendAnchor = null
  draftTrendline = null
  emit('update:drawings', [])
  syncDrawingsPrimitive()
}

function deleteSelectedDrawing(): boolean {
  const id = selectedDrawingId.value
  if (!id) return false
  const next = localDrawings.value.filter((d) => d.id !== id)
  selectedDrawingId.value = null
  if (next.length === localDrawings.value.length) {
    syncDrawingsPrimitive()
    return false
  }
  localDrawings.value = next
  emit('update:drawings', next)
  syncDrawingsPrimitive()
  return true
}

function setDrawingTool(tool: DrawingTool) {
  activeTool.value = activeTool.value === tool ? 'none' : tool
  if (activeTool.value !== 'none') selectedDrawingId.value = null
  draftTrendAnchor = null
  draftTrendline = null
  syncDrawingsPrimitive()
}

function releaseActiveCapture() {
  if (activePointerId != null && el.value) {
    try {
      el.value.releasePointerCapture?.(activePointerId)
    } catch {
      // ignore if capture was already released
    }
  }
  activePointerId = null
}

function buildDragPreviewContext(line: InteractivePriceLine, nextPrice: number): DragPreviewState {
  const entryLine =
    props.cost?.price != null && props.cost.price > 0
      ? props.cost.price
      : props.interactiveLines.find((l) => l.kind === 'cost' || l.kind === 'order')?.price ??
        lastRows[lastRows.length - 1]?.close ??
        null
  const stopLine = props.interactiveLines.find((l) => l.kind === 'stop_loss')?.price ?? null
  const takeLine = props.interactiveLines.find((l) => l.kind === 'take_profit')?.price ?? null
  return {
    lineId: line.id,
    kind: line.kind,
    price: nextPrice,
    oldPrice: line.price,
    entryPrice: entryLine,
    stopPrice: stopLine,
    takePrice: takeLine,
    label: priceLineTitle(line),
  }
}

/* ---------- 指针事件路由（测量 > 价格线拖拽 > 画线工具） ---------- */
function onPointerDown(event: PointerEvent) {
  ctxMenuOpen.value = false
  // contextmenu 在 pointerdown 之后到达，次键不能先提交画线。
  if (event.button !== 0 || event.isPrimary === false) return
  // 1. 框选测量模式优先
  if (props.measure) {
    const point = pointerToChartPoint(event)
    if (!point) return
    event.stopPropagation()
    event.preventDefault()
    if (typeof event.pointerId === 'number') {
      try {
        el.value?.setPointerCapture?.(event.pointerId)
        activePointerId = event.pointerId
      } catch {
        // ignore synthetic events without active pointer
      }
    }
    measureAnchor = { logical: point.logical, price: point.price }
    pushMeasure(measureAnchor)
    return
  }

  // 2. 激活画线工具时：点击落点（水平线/预警线单点完成，趋势线两点完成）
  if (activeTool.value !== 'none') {
    const point = pointerToChartPoint(event)
    if (!point) return
    event.stopPropagation()
    event.preventDefault()
    const snappedPrice = roundToTick(point.price, props.symbol)
    if (activeTool.value === 'hline' || activeTool.value === 'alert') {
      const next: KlineDrawing = {
        id: nextDrawingId(activeTool.value === 'alert' ? 'al' : 'hl'),
        type: activeTool.value,
        price: snappedPrice,
        label: activeTool.value === 'alert' ? '预警价' : '支撑/阻力',
        tone: activeTool.value === 'alert' ? 'warn' : 'accent',
      }
      localDrawings.value = [...localDrawings.value, next]
      emit('update:drawings', localDrawings.value)
      activeTool.value = 'none'
      syncDrawingsPrimitive()
      return
    }
    if (activeTool.value === 'trendline') {
      const anchorTime = resolveLogicalTime(point.logical)
      if (!draftTrendAnchor) {
        draftTrendAnchor = { logical: point.logical, price: snappedPrice, time: anchorTime }
        draftTrendline = {
          id: nextDrawingId('tl'),
          type: 'trendline',
          fromLogical: point.logical,
          fromPrice: snappedPrice,
          toLogical: point.logical,
          toPrice: snappedPrice,
          fromTime: anchorTime,
          toTime: anchorTime,
          tone: 'accent',
        }
        syncDrawingsPrimitive()
      } else {
        const finalized: TrendlineDrawing = {
          id: draftTrendline?.id || nextDrawingId('tl'),
          type: 'trendline',
          fromLogical: draftTrendAnchor.logical,
          fromPrice: draftTrendAnchor.price,
          toLogical: point.logical,
          toPrice: snappedPrice,
          fromTime: draftTrendAnchor.time,
          toTime: anchorTime,
          tone: 'accent',
        }
        localDrawings.value = [...localDrawings.value, finalized]
        emit('update:drawings', localDrawings.value)
        draftTrendAnchor = null
        draftTrendline = null
        activeTool.value = 'none'
        syncDrawingsPrimitive()
      }
      return
    }
  }

  // 3. 检测可拖拽的止损 / 止盈 / 预警价格线
  const host = activePrimarySeries()
  if (host && el.value) {
    const frame = el.value.getBoundingClientRect()
    const x = event.clientX - frame.left
    const y = event.clientY - frame.top
    const draggable = allDraggableLines()
    if (draggable.length) {
      const hit = hitTestDraggablePriceLine(y, draggable, (p) => host.priceToCoordinate(p))
      if (hit) {
        event.stopPropagation()
        event.preventDefault()
        if (typeof event.pointerId === 'number') {
          try {
            el.value.setPointerCapture?.(event.pointerId)
            activePointerId = event.pointerId
          } catch {
            // ignore synthetic events without active pointer
          }
        }
        draggingLine = hit
        dragPreview = buildDragPreviewContext(hit, hit.price)
        syncDrawingsPrimitive()
        return
      }
    }

    // 4. 点选单条视觉画线（水平线 / 趋势线 distanceToSegment），支持按 Delete 删除单条
    if (chart && localDrawings.value.length) {
      const ts = chart.timeScale()
      const timeToCoord =
        typeof ts.timeToCoordinate === 'function' ? (t: string | number) => ts.timeToCoordinate(t as Time) : undefined
      const hitDraw = hitTestDrawing(
        x,
        y,
        localDrawings.value,
        (l) => ts.logicalToCoordinate(l as Logical),
        (p) => host.priceToCoordinate(p),
        7,
        timeToCoord,
      )
      if (hitDraw) {
        if (hitDraw.type === 'trendline') {
          const x1 =
            (hitDraw.fromTime != null && timeToCoord ? timeToCoord(hitDraw.fromTime) : null) ??
            ts.logicalToCoordinate(hitDraw.fromLogical as Logical)
          const x2 =
            (hitDraw.toTime != null && timeToCoord ? timeToCoord(hitDraw.toTime) : null) ??
            ts.logicalToCoordinate(hitDraw.toLogical as Logical)
          const y1 = host.priceToCoordinate(hitDraw.fromPrice)
          const y2 = host.priceToCoordinate(hitDraw.toPrice)
          if (x1 != null && x2 != null && y1 != null && y2 != null && distanceToSegment(x, y, x1, y1, x2, y2) <= 7) {
            event.stopPropagation()
          }
        } else {
          event.stopPropagation()
        }
        selectedDrawingId.value = hitDraw.id
        syncDrawingsPrimitive()
        return
      }
      if (selectedDrawingId.value != null) {
        selectedDrawingId.value = null
        syncDrawingsPrimitive()
      }
    }
  }
}

function onPointerMove(event: PointerEvent) {
  if (measureAnchor) {
    const point = pointerToChartPoint(event)
    if (!point) return
    event.stopPropagation()
    pushMeasure({ logical: point.logical, price: point.price })
    return
  }

  const host = activePrimarySeries()
  if (draggingLine && host && el.value) {
    const frame = el.value.getBoundingClientRect()
    const rawPrice = host.coordinateToPrice(event.clientY - frame.top)
    const numeric = rawPrice == null ? NaN : Number(rawPrice)
    if (Number.isFinite(numeric) && numeric > 0) {
      event.stopPropagation()
      dragPreview = buildDragPreviewContext(draggingLine, roundToTick(numeric, props.symbol))
      syncDrawingsPrimitive()
    }
    return
  }

  if (draftTrendAnchor && draftTrendline) {
    const point = pointerToChartPoint(event)
    if (!point) return
    event.stopPropagation()
    draftTrendline = {
      ...draftTrendline,
      toLogical: point.logical,
      toPrice: roundToTick(point.price, props.symbol),
      toTime: resolveLogicalTime(point.logical),
    }
    syncDrawingsPrimitive()
    return
  }

  // 悬停提示：经过可拖拽止损/预警线时切 ns-resize 光标
  if (host && el.value && activeTool.value === 'none' && !props.measure) {
    const draggable = allDraggableLines()
    if (draggable.length) {
      const frame = el.value.getBoundingClientRect()
      const hit = hitTestDraggablePriceLine(event.clientY - frame.top, draggable, (p) => host.priceToCoordinate(p))
      hoverDraggable.value = hit != null
    } else if (hoverDraggable.value) {
      hoverDraggable.value = false
    }
  }
}

function onPointerUp(event: PointerEvent) {
  if (event.button !== 0 || event.isPrimary === false) return
  releaseActiveCapture()
  if (measureAnchor) {
    event.stopPropagation()
    measureAnchor = null
    return
  }

  if (draggingLine && dragPreview) {
    event.stopPropagation()
    const targetLine = draggingLine
    const nextPrice = dragPreview.price
    draggingLine = null
    dragPreview = null

    // 未移动（单击自画预警线）：选中以便 Delete 删除
    if (nextPrice === targetLine.price) {
      if (localDrawings.value.some((d) => d.id === targetLine.id)) {
        selectedDrawingId.value = targetLine.id
      }
      syncDrawingsPrimitive()
      return
    }

    syncDrawingsPrimitive()

    // 仅当价格有效且确有变化时发出 adjust-price-line，由父级打开预填的 M08 试算单，绝不自动提交。
    if (Number.isFinite(nextPrice) && nextPrice > 0 && nextPrice !== targetLine.price) {
      // 若拖拽的是用户自画预警线，同步更新本地画线位置
      const idx = localDrawings.value.findIndex((d) => d.id === targetLine.id && d.type === 'alert')
      if (idx >= 0) {
        const updated = [...localDrawings.value]
        const prev = updated[idx]
        if (prev.type === 'alert') {
          updated[idx] = { ...prev, price: nextPrice }
          localDrawings.value = updated
          emit('update:drawings', updated)
          syncDrawingsPrimitive()
        }
      }
      emit('adjust-price-line', {
        id: targetLine.id,
        kind: targetLine.kind,
        refId: targetLine.refId,
        symbol: targetLine.symbol || props.symbol || undefined,
        oldPrice: targetLine.price,
        newPrice: nextPrice,
        title: priceLineTitle(targetLine),
      })
    }
  }
}

function onPointerCancel() {
  releaseActiveCapture()
  if (measureAnchor) {
    measureAnchor = null
  }
  if (draggingLine || dragPreview) {
    draggingLine = null
    dragPreview = null
    syncDrawingsPrimitive()
  }
}

function onPointerLeave() {
  hoveredTime.value = null
}

function onContextMenu(event: MouseEvent) {
  // 遵循全局禁原生右键红线：画线/拖拽态下右键优雅取消；常规态弹出按价位锚定的 NtContextMenu。
  event.preventDefault()
  if (draggingLine || draftTrendAnchor || activeTool.value !== 'none' || selectedDrawingId.value != null) {
    event.stopPropagation()
    releaseActiveCapture()
    draggingLine = null
    dragPreview = null
    draftTrendAnchor = null
    draftTrendline = null
    selectedDrawingId.value = null
    activeTool.value = 'none'
    syncDrawingsPrimitive()
    return
  }
  const host = activePrimarySeries()
  let anchored: number | null = null
  if (host && el.value) {
    const frame = el.value.getBoundingClientRect()
    const raw = host.coordinateToPrice(event.clientY - frame.top)
    const num = raw == null ? NaN : Number(raw)
    if (Number.isFinite(num) && num > 0) {
      anchored = roundToTick(num, props.symbol)
    }
  }
  if (anchored == null) {
    const fallback = lastRows[lastRows.length - 1]?.close
    anchored = fallback != null && Number.isFinite(fallback) && fallback > 0 ? roundToTick(fallback, props.symbol) : null
  }
  ctxMenuPrice.value = anchored
  ctxMenuX.value = event.clientX
  ctxMenuY.value = event.clientY
  ctxMenuOpen.value = true
}

function onKeyDown(event: KeyboardEvent) {
  if ((event.key === 'Delete' || event.key === 'Backspace') && selectedDrawingId.value) {
    const target = event.target as HTMLElement | null
    const tag = target?.tagName
    if (tag === 'INPUT' || tag === 'TEXTAREA' || target?.isContentEditable) return
    event.preventDefault()
    deleteSelectedDrawing()
    return
  }
  if (event.key !== 'Escape') return
  // 严守 Esc 栈隔离：浮层/模态框消费的 Esc 绝不向下穿透误清 K 线画线与测量框
  if (event.defaultPrevented || ctxMenuOpen.value || document.querySelector('[aria-modal="true"]')) return
  if (props.measure) clearMeasure()
  if (draggingLine || draftTrendAnchor || activeTool.value !== 'none' || selectedDrawingId.value != null) {
    draggingLine = null
    dragPreview = null
    draftTrendAnchor = null
    draftTrendline = null
    selectedDrawingId.value = null
    activeTool.value = 'none'
    syncDrawingsPrimitive()
  }
}

/* ---------- 动态主图序列管理 ---------- */
function safeRemoveSeries(series: ISeriesApi<'Line'> | ISeriesApi<'Histogram'>) {
  if (!chart) return
  if (typeof chart.removeSeries === 'function') {
    chart.removeSeries(series)
  } else {
    series.setData([])
    series.applyOptions({ visible: false })
  }
}

function ensureMainPlotSeries(spec: MainPlotSpec): Record<string, ISeriesApi<'Line'>> | null {
  if (!chart) return null
  const existing = mainSeriesMap.get(spec.id)
  if (existing) {
    if (existing.kind === spec.kind) return existing.series
    for (const s of Object.values(existing.series)) safeRemoveSeries(s)
    mainSeriesMap.delete(spec.id)
  }

  const fmt = buildPriceFormat(props.symbol)
  const baseOpts = {
    lineWidth: spec.lineWidth ?? 1,
    lineStyle: LINE_STYLE_MAP[spec.lineStyle ?? 'solid'],
    priceLineVisible: false,
    lastValueVisible: false,
    priceFormat: fmt,
  } as const

  if (spec.kind === 'band') {
    const edgeColor = tokenColor(spec.bandEdgeColor ?? spec.color)
    const midColor = tokenColor(spec.color)
    const upper = chart.addSeries(LineSeries, { ...baseOpts, color: edgeColor, lineStyle: LineStyle.Dashed })
    const mid = chart.addSeries(LineSeries, { ...baseOpts, color: midColor, lineStyle: LineStyle.Solid })
    const lower = chart.addSeries(LineSeries, { ...baseOpts, color: edgeColor, lineStyle: LineStyle.Dashed })
    const series = { upper, mid, lower }
    mainSeriesMap.set(spec.id, { kind: spec.kind, series })
    return series
  }

  const line = chart.addSeries(LineSeries, { ...baseOpts, color: tokenColor(spec.color) })
  const series = { main: line }
  mainSeriesMap.set(spec.id, { kind: spec.kind, series })
  return series
}

function ensureTimeshareSeries() {
  if (!chart) return
  const fmt = buildPriceFormat(props.symbol)
  if (!tsLine) {
    tsLine = chart.addSeries(LineSeries, {
      lineWidth: 2,
      color: palette.value.accent,
      priceLineVisible: true,
      lastValueVisible: true,
      visible: false,
      priceFormat: fmt,
    })
  }
  if (!vwapLine) {
    vwapLine = chart.addSeries(LineSeries, {
      lineWidth: 1,
      color: palette.value.warn,
      priceLineVisible: false,
      lastValueVisible: true,
      visible: false,
      priceFormat: fmt,
    })
  }
}

/* ---------- 动态副图窗格管理 ---------- */
function removeSubPane(id: string) {
  const managed = subPanesMap.get(id)
  if (!managed || !chart) return
  chart.removePane(managed.pane.paneIndex())
  subPanesMap.delete(id)
  activeSubPanes[id] = false
}

function destroyAllSubPanes() {
  if (!chart || subPanesMap.size === 0) return
  // 逆序按高索引先拆，防止 paneIndex 位移错位。
  const sorted = [...subPanesMap.entries()].sort((a, b) => b[1].pane.paneIndex() - a[1].pane.paneIndex())
  for (const [id, entry] of sorted) {
    chart.removePane(entry.pane.paneIndex())
    subPanesMap.delete(id)
    activeSubPanes[id] = false
  }
}

function ensureSubPane(spec: SubplotSpec): ManagedSubPane | null {
  if (!chart) return null
  const signature = subPaneSignature(spec)
  const existing = subPanesMap.get(spec.id)
  if (existing) {
    if (existing.signature === signature) {
      existing.spec = spec
      activeSubPanes[spec.id] = true
      return existing
    }
    removeSubPane(spec.id)
  }

  const pane = chart.addPane()
  pane.setStretchFactor(spec.stretchFactor ?? 0.25)
  const series = new Map<string, ISeriesApi<'Line'> | ISeriesApi<'Histogram'>>()

  for (const sSpec of spec.series) {
    if (sSpec.type === 'histogram') {
      const hist = pane.addSeries(HistogramSeries, {
        priceLineVisible: false,
        lastValueVisible: false,
      })
      series.set(sSpec.id, hist)
    } else {
      const line = pane.addSeries(LineSeries, {
        lineWidth: sSpec.lineWidth ?? 1,
        lineStyle: LINE_STYLE_MAP[sSpec.lineStyle ?? 'solid'],
        color: tokenColor(sSpec.color),
        priceLineVisible: false,
        lastValueVisible: spec.series.length === 1,
      })
      series.set(sSpec.id, line)
    }
  }

  // 在该副图首条序列上加水平参考线（如 RSI 80/20、OFI 0、VPIN 90%）
  const anchorSeries = series.values().next().value
  if (anchorSeries && spec.guides?.length) {
    for (const g of spec.guides) {
      anchorSeries.createPriceLine({
        price: g.price,
        color: colorWithAlpha(tokenColor(g.color ?? 'text3'), 0.5),
        lineWidth: 1,
        lineStyle: LINE_STYLE_MAP[g.lineStyle ?? 'dotted'],
        axisLabelVisible: true,
        title: g.title ?? '',
      })
    }
  }

  const managed: ManagedSubPane = { spec, signature, pane, series }
  subPanesMap.set(spec.id, managed)
  activeSubPanes[spec.id] = true
  return managed
}

function feedSubPanes(
  data: NormalizedBarRow[],
  indicatorByTime: Map<string | number, MarketIndicator>,
  factorByTime: Map<string | number, Record<string, number | null | undefined>>,
) {
  const activeIds = new Set<string>()
  subEvalCache.clear()

  for (const spec of normalizedConfig.value.subplots) {
    const visible = subVisibility[spec.id] !== false
    if (!visible) continue
    const allowClientFallback = Boolean(spec.forceCompute || userActivatedSub[spec.id])
    const evaluated = evaluateSubplot(spec, data, indicatorByTime, factorByTime, allowClientFallback)
    if (!evaluated.hasData) continue

    activeIds.add(spec.id)
    const managed = ensureSubPane(spec)
    if (!managed) continue

    const cacheRecord: Record<string, Map<string | number, number>> = {}
    for (const sSpec of spec.series) {
      const target = managed.series.get(sSpec.id)
      const pts = evaluated.seriesData[sSpec.id] ?? []
      cacheRecord[sSpec.id] = seriesPointsToMap(pts)
      if (!target) continue
      if (sSpec.type === 'histogram') {
        const alpha = sSpec.alpha ?? 0.55
        const histSeries = target as ISeriesApi<'Histogram'>
        histSeries.setData(
          pts.map((pt) => {
            const baseColor =
              sSpec.upColor && sSpec.downColor
                ? pt.value >= 0
                  ? tokenColor(sSpec.upColor)
                  : tokenColor(sSpec.downColor)
                : tokenColor(sSpec.color)
            return { time: pt.time as Time, value: pt.value, color: colorWithAlpha(baseColor, alpha) }
          }),
        )
      } else {
        const lineSeries = target as ISeriesApi<'Line'>
        lineSeries.setData(pts.map((pt) => ({ time: pt.time as Time, value: pt.value })))
        lineSeries.applyOptions({ color: tokenColor(sSpec.color) })
      }
    }
    subEvalCache.set(spec.id, cacheRecord)
  }

  // 拆除不再需要显示的副图（高索引先拆防错位）
  const toRemove = [...subPanesMap.entries()]
    .filter(([id]) => !activeIds.has(id))
    .sort((a, b) => b[1].pane.paneIndex() - a[1].pane.paneIndex())
  for (const [id] of toRemove) {
    removeSubPane(id)
  }
}

/* ---------- 价格参考线与交互线重建 ---------- */
function applyLevels() {
  if (priceLineHost) {
    priceLines.forEach((line) => priceLineHost!.removePriceLine(line))
  }
  priceLines = []
  const host = activePrimarySeries()
  priceLineHost = host
  if (!host) return

  // 分时模式：绘制昨收 0% 虚线基准线（preClose 缺失时不画，严守「没取到 ≠ 0」）
  if (props.mode === 'timeshare' && props.preClose != null && Number.isFinite(props.preClose) && props.preClose > 0) {
    priceLines.push(
      host.createPriceLine({
        price: props.preClose,
        color: colorWithAlpha(palette.value.text3, 0.8),
        lineWidth: 1,
        lineStyle: LineStyle.Dashed,
        axisLabelVisible: true,
        title: '昨收 0%',
      }),
    )
  }

  const seen = new Set<number>()

  // 0. 涨跌停参考线（优先用显式 limitUp/limitDown，否则当 preClose + symbol 可计算时在分时或日内模式绘制）
  const derivedBounds =
    props.preClose != null && Number.isFinite(props.preClose) && props.preClose > 0 && props.symbol.trim()
      ? limitPrices(props.preClose, props.symbol)
      : null
  const limUp =
    props.limitUp != null && Number.isFinite(props.limitUp) && props.limitUp > 0
      ? props.limitUp
      : derivedBounds?.up ?? null
  const limDown =
    props.limitDown != null && Number.isFinite(props.limitDown) && props.limitDown > 0
      ? props.limitDown
      : derivedBounds?.down ?? null

  if (limUp != null) {
    const snapped = roundToTick(limUp, props.symbol)
    if (!seen.has(snapped)) {
      seen.add(snapped)
      priceLines.push(
        host.createPriceLine({
          price: snapped,
          color: colorWithAlpha(palette.value.up, 0.55),
          lineWidth: 1,
          lineStyle: LineStyle.Dotted,
          axisLabelVisible: true,
          title: '涨停',
        }),
      )
    }
  }
  if (limDown != null) {
    const snapped = roundToTick(limDown, props.symbol)
    if (!seen.has(snapped)) {
      seen.add(snapped)
      priceLines.push(
        host.createPriceLine({
          price: snapped,
          color: colorWithAlpha(palette.value.down, 0.55),
          lineWidth: 1,
          lineStyle: LineStyle.Dotted,
          axisLabelVisible: true,
          title: '跌停',
        }),
      )
    }
  }

  // 0b. 诚实标量筹码成本带（仅当后端提供真实标量且用户开启展示时绘线，绝不伪造筹码柱）
  if (showVolumeProfile.value && props.chipBands) {
    const cb = props.chipBands
    const scalarLines: Array<{ val: number | null | undefined; title: string; color: string; style: LineStyle }> = [
      { val: cb.peakPrice, title: '筹码峰', color: palette.value.warn, style: LineStyle.Solid },
      { val: cb.cost70Lo, title: '70%下沿', color: colorWithAlpha(palette.value.accent, 0.65), style: LineStyle.Dashed },
      { val: cb.cost70Hi, title: '70%上沿', color: colorWithAlpha(palette.value.accent, 0.65), style: LineStyle.Dashed },
      { val: cb.cost90Lo, title: '90%下沿', color: colorWithAlpha(palette.value.text3, 0.65), style: LineStyle.Dotted },
      { val: cb.cost90Hi, title: '90%上沿', color: colorWithAlpha(palette.value.text3, 0.65), style: LineStyle.Dotted },
    ]
    for (const item of scalarLines) {
      if (item.val == null || !Number.isFinite(item.val) || item.val <= 0) continue
      const snapped = roundToTick(item.val, props.symbol)
      if (seen.has(snapped)) continue
      seen.add(snapped)
      priceLines.push(
        host.createPriceLine({
          price: snapped,
          color: item.color,
          lineWidth: 1,
          lineStyle: item.style,
          axisLabelVisible: true,
          title: item.title,
        }),
      )
    }
  }

  // 1. 活动挂单 / 成本 / 止损 / 止盈 / 预警交互线（优先占位，带语义色与拖拽改价能力）
  for (const line of props.interactiveLines) {
    if (!Number.isFinite(line.price) || line.price <= 0) continue
    const snapped = roundToTick(line.price, props.symbol)
    if (seen.has(snapped)) continue
    seen.add(snapped)
    const defaultStyle: PlotLineStyle =
      line.kind === 'cost' || line.kind === 'order' ? 'solid' : line.kind === 'alert' ? 'dotted' : 'dashed'
    priceLines.push(
      host.createPriceLine({
        price: line.price,
        color: priceLineColor(line.kind, palette.value),
        lineWidth: 1,
        lineStyle: LINE_STYLE_MAP[line.lineStyle ?? defaultStyle],
        axisLabelVisible: true,
        title: priceLineTitle(line),
      }),
    )
  }

  // 2. W6a：成本线与静态水平参考线（与 interactiveLines 同价自动去重，不叠画重影）
  withCostLine(props.levels, props.cost, palette.value.accent).forEach((level) => {
    if (!Number.isFinite(level.price) || level.price <= 0) return
    const snapped = roundToTick(level.price, props.symbol)
    if (seen.has(snapped)) return
    seen.add(snapped)
    priceLines.push(
      host.createPriceLine({
        price: level.price,
        color: level.color || palette.value.accent,
        lineWidth: 1,
        lineStyle: LINE_STYLE_MAP[level.lineStyle ?? 'dashed'],
        axisLabelVisible: true,
        title: level.title?.replace(/^缺口 \d{4}-(\d{2})-(\d{2})$/, '缺口$1/$2') ?? '',
      }),
    )
  })
}

/* ---------- Kronos 扇形锥同步 ---------- */
function syncKronosFan() {
  const host = activePrimarySeries()
  if (!host || !chart) return
  const ts = chart.timeScale() as unknown as { applyOptions?: (opts: Record<string, unknown>) => void }
  const pts = sanitizeFanPoints(props.kronos?.points)
  const shouldRender = kronosVisible.value && pts.length > 0 && lastRows.length > 0
  if (!shouldRender) {
    if (kronosPrim && kronosHost) {
      kronosHost.detachPrimitive(kronosPrim)
      kronosPrim = null
      kronosHost = null
    }
    const gutter = props.levels.length ? 76 : 0
    if (kronosRightOffsetApplied || labelOffset !== gutter) {
      ts.applyOptions?.(gutter || labelOffset ? { rightOffsetPixels: gutter } : { rightOffset: 0 })
      labelOffset = gutter
      kronosRightOffsetApplied = false
    }
    return
  }
  const lastRow = lastRows[lastRows.length - 1]
  const anchorPrice =
    props.kronos?.anchorPrice != null && Number.isFinite(props.kronos.anchorPrice)
      ? props.kronos.anchorPrice
      : lastRow.close
  if (anchorPrice == null || !Number.isFinite(anchorPrice)) return

  if (kronosPrim && kronosHost && kronosHost !== host) {
    kronosHost.detachPrimitive(kronosPrim)
    kronosPrim = null
    kronosHost = null
  }
  if (!kronosPrim) {
    kronosPrim = createKronosFanPrimitive(() => ({
      ai: palette.value.ai,
      separator: palette.value.border2,
    }))
    host.attachPrimitive(kronosPrim)
    kronosHost = host
  }
  kronosPrim.setForecast({
    anchorLogical: lastRows.length - 1,
    anchorPrice,
    points: pts,
  })
  // 留出右侧预测锥显示空间（兼容 mock 中无 applyOptions 的精简 timeScale）
  if (labelOffset) {
    ts.applyOptions?.({ rightOffsetPixels: 0 })
    labelOffset = 0
  }
  ts.applyOptions?.({ rightOffset: Math.max(12, pts.length + 4) })
  kronosRightOffsetApplied = true
}

/* ---------- BOCPD 变点 + OFI/VPIN 背离带同步 ---------- */
function syncSignalOverlays(data: NormalizedBarRow[]) {
  const host = activePrimarySeries()
  if (!host) return
  const timeToLogical = buildTimeToLogicalMap(data.map((r) => r.time))
  const changePoints = showChangePoints.value ? resolveChangePoints(props.changePoints, props.freq, timeToLogical) : []
  const divergenceBands = showDivergence.value ? resolveDivergenceBands(props.divergenceBands, props.freq, timeToLogical) : []

  if (!changePoints.length && !divergenceBands.length) {
    if (overlayPrim && overlayHost) {
      overlayHost.detachPrimitive(overlayPrim)
      overlayPrim = null
      overlayHost = null
    }
    return
  }
  if (overlayPrim && overlayHost && overlayHost !== host) {
    overlayHost.detachPrimitive(overlayPrim)
    overlayPrim = null
    overlayHost = null
  }
  if (!overlayPrim) {
    overlayPrim = createSignalOverlayPrimitive(() => palette.value)
    host.attachPrimitive(overlayPrim)
    overlayHost = host
  }
  overlayPrim.setOverlays({ changePoints, divergenceBands })
}

/* ---------- 外部同色联动组十字线同步 ---------- */
function syncExternalCrosshair(targetTime: number | string | null) {
  if (!chart || !candle) return
  const api = chart as unknown as {
    setCrosshairPosition?: (priceVal: number, horzPos: Time, series: ISeriesApi<'Candlestick'> | ISeriesApi<'Line'>) => void
    clearCrosshairPosition?: () => void
  }
  if (typeof api.setCrosshairPosition !== 'function' || typeof api.clearCrosshairPosition !== 'function') return

  syncingCrosshair = true
  try {
    if (targetTime == null || !lastRows.length) {
      api.clearCrosshairPosition()
      return
    }
    const normalized = chartTime(targetTime, props.freq)
    if (normalized == null) {
      api.clearCrosshairPosition()
      return
    }
    const exact = lastRows.find((r) => r.time === normalized)
    const fallback = exact ?? lastRows[lastRows.length - 1]
    const closeVal = fallback?.close
    if (closeVal == null || !Number.isFinite(closeVal)) {
      api.clearCrosshairPosition()
      return
    }
    const targetSeries = props.mode === 'timeshare' && tsLine ? tsLine : candle
    api.setCrosshairPosition(closeVal, normalized as Time, targetSeries)
  } finally {
    syncingCrosshair = false
  }
}

/* ---------- 全量套用 ---------- */
function apply(fitViewport = true) {
  if (!candle || !volume) return
  syncConfigVisibility()
  const data = seriesRows()
  lastRows = data
  barIndexByTime.clear()
  for (let i = 0; i < data.length; i += 1) {
    barIndexByTime.set(data[i].time, i)
  }
  const prevCloses = buildPrevCloses(data)
  lastPrevCloses = prevCloses

  const fmt = buildPriceFormat(props.symbol)
  if (lastPricePrecision !== fmt.precision) {
    lastPricePrecision = fmt.precision
    candle.applyOptions({ priceFormat: fmt })
  }

  const isTs = props.mode === 'timeshare'
  if (isTs) ensureTimeshareSeries()
  if (isTs !== lastIsTs) {
    lastIsTs = isTs
    candle.applyOptions({ visible: !isTs })
    for (const managed of mainSeriesMap.values()) {
      for (const s of Object.values(managed.series)) s.applyOptions({ visible: !isTs })
    }
    tsLine?.applyOptions({ visible: isTs })
    vwapLine?.applyOptions({ visible: isTs })
  }

  vwapByTime.clear()
  if (isTs) {
    tsLine?.applyOptions({ priceFormat: fmt })
    vwapLine?.applyOptions({ priceFormat: fmt })
    tsLine?.setData(
      data
        .filter((row) => row.close != null)
        .map((row) => ({ time: row.time as Time, value: row.close! })),
    )
    const rawVwap = props.vwap
      .map((pt) => {
        const t = chartTime(pt.time, '1m')
        return t == null || !Number.isFinite(pt.value) ? null : { time: t as Time, value: pt.value }
      })
      .filter((pt): pt is { time: Time; value: number } => pt !== null)
      .sort((a, b) => (a.time > b.time ? 1 : a.time < b.time ? -1 : 0))
    const uniqueVwap: { time: Time; value: number }[] = []
    for (const pt of rawVwap) {
      if (uniqueVwap.length && uniqueVwap[uniqueVwap.length - 1].time === pt.time) {
        uniqueVwap[uniqueVwap.length - 1] = pt
      } else {
        uniqueVwap.push(pt)
      }
      vwapByTime.set(pt.time as string | number, pt.value)
    }
    // 后端未独立返回分时 VWAP 时，基于真实分时成交量/成交额客户端回补计算（严守「没取到 ≠ 0」：零量返回 null 跳过）
    if (!uniqueVwap.length && data.length) {
      const computedVwap = computeVWAP(data, 'ts')
      for (let i = 0; i < data.length; i += 1) {
        const val = computedVwap[i]
        if (val != null && Number.isFinite(val)) {
          uniqueVwap.push({ time: data[i].time as Time, value: val })
          vwapByTime.set(data[i].time, val)
        }
      }
    }
    vwapLine?.setData(uniqueVwap)
  } else {
    tsLine?.setData([])
    vwapLine?.setData([])
  }

  candle.setData(
    data.map((row, index) => ({
      time: row.time as Time,
      open: row.open!,
      high: row.high!,
      low: row.low!,
      close: row.close!,
      ...limitFrame(row.close, row.high, row.low, prevCloses[index]),
    })),
  )

  // 分钟图与分时图铺集合竞价色带；切回日/周线立即清空，不残留。
  bandSeries?.setData(props.freq.endsWith('m') || props.mode === 'timeshare' ? sessionBandData(data.map((row) => row.time)) : [])

  volume.setData(
    data.map((row) => ({
      time: row.time as Time,
      value: row.volume || 0,
      color: colorWithAlpha((row.close ?? 0) >= (row.open ?? 0) ? palette.value.up : palette.value.down, 0.4),
    })),
  )

  // 构建指标与自定义因子查找表
  const indicatorByTime = new Map<string | number, MarketIndicator>()
  props.indicators.forEach((point) => {
    const time = chartTime(point.time, props.freq)
    if (time != null) indicatorByTime.set(time, point)
  })

  const factorByTime = new Map<string | number, Record<string, number | null | undefined>>()
  props.factors.forEach((point) => {
    const time = chartTime(point.time, props.freq)
    if (time != null) factorByTime.set(time, point.values)
  })

  // 动态主图指标渲染（MA5/10/20 与后端指标缺席时允许客户端严格按真实收盘价回补，消除芯片激活与画线脱节）
  mainEvalCache.clear()
  for (const spec of normalizedConfig.value.mainPlot) {
    const visible = mainVisibility[spec.id] !== false
    if (!visible) {
      const existing = mainSeriesMap.get(spec.id)
      if (existing) {
        for (const s of Object.values(existing.series)) s.applyOptions({ visible: false })
      }
      continue
    }
    const group = ensureMainPlotSeries(spec)
    if (!group) continue
    const allowClientFallback = Boolean(spec.compute)
    const evaluated = evaluateMainPlot(spec, data, indicatorByTime, factorByTime, allowClientFallback, props.freq)
    const cacheRecord: Record<string, Map<string | number, number>> = {}
    for (const [key, series] of Object.entries(group)) {
      series.applyOptions({
        visible: !isTs,
        priceFormat: fmt,
        color: key === 'upper' || key === 'lower' ? tokenColor(spec.bandEdgeColor ?? spec.color) : tokenColor(spec.color),
      })
      const pts = evaluated[key] ?? []
      cacheRecord[key] = seriesPointsToMap(pts)
      series.setData(pts.map((pt) => ({ time: pt.time as Time, value: pt.value })))
    }
    mainEvalCache.set(spec.id, cacheRecord)
  }

  // 清理配置中被移除的主图序列
  for (const [id, managed] of [...mainSeriesMap.entries()]) {
    if (!normalizedConfig.value.mainPlot.some((s) => s.id === id)) {
      for (const s of Object.values(managed.series)) safeRemoveSeries(s)
      mainSeriesMap.delete(id)
    }
  }

  // 动态副图窗格渲染
  feedSubPanes(data, indicatorByTime, factorByTime)

  // 合并普通标记 + 涨跌停/炸板紧凑标记 + 事件旗标（按时间升序）
  const baseMarks: SeriesMarker<Time>[] = props.markers
    .map((mark) => {
      const time = chartTime(mark.time, props.freq)
      if (time == null) return null
      return {
        time: time as Time,
        position: mark.position || 'aboveBar',
        color: mark.color || palette.value.accent,
        shape: mark.shape || 'circle',
        text: mark.text || '',
      } as SeriesMarker<Time>
    })
    .filter((mark): mark is SeriesMarker<Time> => mark !== null)

  const limitMarks: SeriesMarker<Time>[] = []
  if (!isTs && props.symbol.trim()) {
    // 同日连续封板只在起点标注，逐根边框和十字线读数仍保留，开板后再封重新标注。
    let lastLimit: 'up' | 'down' | 'broken' | null = null
    let lastDay: string | number | null = null
    for (let i = 0; i < data.length; i += 1) {
      const row = data[i]
      const prev = prevCloses[i]
      if (prev == null) continue
      const day = tradingDayKey(row.time)
      const st = limitState(row.close, row.high, row.low, prev, props.symbol)
        ?? (isBrokenLimitUp(row.close, row.high, prev, props.symbol) ? 'broken' : null)
      if (day === lastDay && st === lastLimit) continue
      lastDay = day
      lastLimit = st
      if (st === 'up') {
        limitMarks.push({
          time: row.time as Time,
          position: 'aboveBar',
          color: palette.value.up,
          shape: 'circle',
          text: '涨停',
        })
      } else if (st === 'down') {
        limitMarks.push({
          time: row.time as Time,
          position: 'belowBar',
          color: palette.value.down,
          shape: 'circle',
          text: '跌停',
        })
      } else if (st === 'broken') {
        limitMarks.push({
          time: row.time as Time,
          position: 'aboveBar',
          color: palette.value.warn,
          shape: 'circle',
          text: '炸',
        })
      }
    }
  }

  const eventMarks = showEvents.value ? buildEventSeriesMarkers(props.eventMarkers, props.freq, palette.value, barIndexByTime) : []
  const mergedMarks = [...baseMarks, ...limitMarks, ...eventMarks].sort((a, b) => (a.time > b.time ? 1 : a.time < b.time ? -1 : 0))
  const primaryHost = activePrimarySeries()
  if (primaryHost && markersHost !== primaryHost) {
    markersApi?.setMarkers([])
    markersApi = createSeriesMarkers(primaryHost, [])
    markersHost = primaryHost
  }
  markersApi?.setMarkers(mergedMarks)

  applyCandleDirectionColor()
  watermarkApi?.applyOptions(watermarkOptions(data.length ? props.watermark : ''))
  applyLevels()
  syncSignalOverlays(data)
  syncKronosFan()
  syncDrawingsPrimitive()

  lastTimeNum = data.length ? timeNum(data[data.length - 1].time) : null
  hudVersion.value += 1
  const fitKey = currentFitKey()
  if (fitViewport && data.length && fittedKey !== fitKey) {
    fittedKey = fitKey
    chart?.timeScale().fitContent()
  }
}

/**
 * 推送帧直接喂末根：同根替换、新根追加、旧帧忽略。
 * 只做 update()，不 setData、不动视口；同步增量更新主图指标（MA/EMA/BOLL/VWAP/自定义因子）
 * 与全部激活的副图序列（MACD/RSI/KDJ/量比/OFI/VPIN/自定义因子）。
 */
function updateLast(bar: Bar, factorPatch?: Record<string, number | null | undefined>): boolean {
  if (!candle || !volume) return false
  const time = chartTime(bar.time, props.freq)
  if (time == null || bar.open == null || bar.high == null || bar.low == null || bar.close == null) return false
  const keyNum = timeNum(time)
  if (!Number.isFinite(keyNum)) return false
  if (lastTimeNum != null && keyNum < lastTimeNum) return false

  const isReplace = lastTimeNum != null && keyNum === lastTimeNum && lastRows.length > 0
  // 封板判定的昨收：日/周线取前一根收盘；分钟/分时优先用 props.preClose，缺失则不猜。
  const prevClose = isDailyLikeFreq(props.freq)
    ? isReplace
      ? lastRows.length >= 2
        ? lastRows[lastRows.length - 2].close
        : null
      : lastRows.length
        ? lastRows[lastRows.length - 1].close
        : null
    : props.preClose != null && Number.isFinite(props.preClose) && props.preClose > 0
      ? props.preClose
      : null

  candle.update({
    time: time as Time,
    open: bar.open,
    high: bar.high,
    low: bar.low,
    close: bar.close,
    ...limitFrame(bar.close, bar.high, bar.low, prevClose),
  })

  const nextRow: NormalizedBarRow = { ...bar, time }
  if (isReplace) {
    lastRows[lastRows.length - 1] = nextRow
    lastPrevCloses[lastPrevCloses.length - 1] = prevClose
  } else {
    lastRows.push(nextRow)
    lastPrevCloses.push(prevClose)
    barIndexByTime.set(time, lastRows.length - 1)
  }
  lastTimeNum = keyNum
  if (lastRows.length > 2000) {
    const cut = lastRows.length - 2000
    lastRows.splice(0, cut)
    lastPrevCloses.splice(0, cut)
    barIndexByTime.clear()
    for (let i = 0; i < lastRows.length; i += 1) barIndexByTime.set(lastRows[i].time, i)
  }

  if (props.mode === 'timeshare') {
    tsLine?.update({ time: time as Time, value: bar.close })
    let vwapVal = factorPatch?.vwap
    if (vwapVal == null || !Number.isFinite(vwapVal)) {
      const computedArr = computeVWAP(lastRows, 'ts')
      vwapVal = computedArr[computedArr.length - 1]
    }
    if (vwapVal != null && Number.isFinite(vwapVal)) {
      vwapLine?.update({ time: time as Time, value: vwapVal })
      vwapByTime.set(time, vwapVal)
    }
  }

  volume.update({
    time: time as Time,
    value: bar.volume || 0,
    color: colorWithAlpha(bar.close >= bar.open ? palette.value.up : palette.value.down, 0.4),
  })
  applyCandleDirectionColor()

  // 增量更新全部激活的主图叠加指标
  for (const spec of normalizedConfig.value.mainPlot) {
    if (mainVisibility[spec.id] === false) continue
    const managed = mainSeriesMap.get(spec.id)
    if (!managed) continue
    const latest = evaluateMainPlotLast(spec, lastRows, factorPatch, props.freq)
    let cache = mainEvalCache.get(spec.id)
    if (!cache) {
      cache = {}
      mainEvalCache.set(spec.id, cache)
    }
    for (const [key, series] of Object.entries(managed.series)) {
      const val = latest[key]
      if (val != null && Number.isFinite(val)) {
        series.update({ time: time as Time, value: val })
        if (!cache[key]) cache[key] = new Map()
        cache[key].set(time, val)
      }
    }
  }

  // 增量更新全部激活的副图序列
  for (const managed of subPanesMap.values()) {
    const latest = evaluateSubplotLast(managed.spec, lastRows, factorPatch)
    let cache = subEvalCache.get(managed.spec.id)
    if (!cache) {
      cache = {}
      subEvalCache.set(managed.spec.id, cache)
    }
    for (const sSpec of managed.spec.series) {
      const val = latest[sSpec.id]
      if (val == null || !Number.isFinite(val)) continue
      const target = managed.series.get(sSpec.id)
      if (!target) continue
      if (!cache[sSpec.id]) cache[sSpec.id] = new Map()
      cache[sSpec.id].set(time, val)
      if (sSpec.type === 'histogram') {
        const baseColor =
          sSpec.upColor && sSpec.downColor
            ? val >= 0
              ? tokenColor(sSpec.upColor)
              : tokenColor(sSpec.downColor)
            : tokenColor(sSpec.color)
        ;(target as ISeriesApi<'Histogram'>).update({
          time: time as Time,
          value: val,
          color: colorWithAlpha(baseColor, sSpec.alpha ?? 0.55),
        })
      } else {
        ;(target as ISeriesApi<'Line'>).update({ time: time as Time, value: val })
      }
    }
  }

  // 若 Kronos 概率锥开启，实时重锚定到最新收盘价与逻辑索引
  if (kronosVisible.value && kronosPrim) {
    syncKronosFan()
  }

  hudVersion.value += 1
  return true
}

/** 显式复位视口（切 symbol / 手动读取调用）；数据回流不再隐式重置。 */
function refit() {
  fittedKey = currentFitKey()
  chart?.timeScale().fitContent()
}

/* ---------- 顶栏工具条切换处理 ---------- */
function toggleMainSpec(id: string) {
  const next = !(mainVisibility[id] !== false)
  mainVisibility[id] = next
  if (next) userActivatedMain[id] = true
  apply(false)
}

function toggleSubSpec(id: string) {
  const isActive = Boolean(activeSubPanes[id] || (subVisibility[id] && userActivatedSub[id]))
  subVisibility[id] = !isActive
  userActivatedSub[id] = !isActive
  apply(false)
}

function toggleKronos() {
  userToggledKronos = true
  kronosVisible.value = !kronosVisible.value
  emit('toggle-kronos', kronosVisible.value)
  syncKronosFan()
}

function toggleEvents() {
  showEvents.value = !showEvents.value
  apply(false)
}

function toggleChangePoints() {
  showChangePoints.value = !showChangePoints.value
  syncSignalOverlays(lastRows)
}

function toggleDivergence() {
  showDivergence.value = !showDivergence.value
  syncSignalOverlays(lastRows)
}

function toggleVolumeProfile() {
  showVolumeProfile.value = !showVolumeProfile.value
}

defineExpose({ updateLast, refit, clearDrawings, deleteSelectedDrawing, setDrawingTool, setScaleMode, toggleMagnet })

function applyTheme() {
  const p = palette.value
  const gridColor = resolveChartGridColor(p)
  chart?.applyOptions({
    layout: {
      textColor: p.text2,
      fontFamily: CHART_TEXT_STYLE.fontFamily,
      panes: { separatorColor: p.border1, separatorHoverColor: colorWithAlpha(p.accent, 0.25) },
    },
    grid: { vertLines: { color: gridColor }, horzLines: { color: gridColor } },
    crosshair: {
      mode: magnetEnabled.value ? CrosshairMode.MagnetOHLC : CrosshairMode.Normal,
      vertLine: { color: p.accent2, labelBackgroundColor: p.bg3 },
      horzLine: { color: p.accent2, labelBackgroundColor: p.bg3 },
    },
    rightPriceScale: { borderColor: p.border1 },
    timeScale: { borderColor: p.border1 },
  })
  applyCandleDirectionColor()
  for (const spec of normalizedConfig.value.mainPlot) {
    const managed = mainSeriesMap.get(spec.id)
    if (!managed) continue
    for (const [key, series] of Object.entries(managed.series)) {
      series.applyOptions({
        color: key === 'upper' || key === 'lower' ? tokenColor(spec.bandEdgeColor ?? spec.color) : tokenColor(spec.color),
      })
    }
  }
  vwapLine?.applyOptions({ color: p.warn })
}

onMounted(() => {
  if (!el.value) return
  const fmt = buildPriceFormat(props.symbol)
  lastPricePrecision = fmt.precision
  const gridColor = resolveChartGridColor(palette.value)
  chart = createChart(el.value, {
    autoSize: true,
    layout: {
      background: { type: ColorType.Solid, color: 'transparent' },
      textColor: palette.value.text2,
      fontFamily: CHART_TEXT_STYLE.fontFamily,
      fontSize: 11,
      panes: { separatorColor: palette.value.border1, separatorHoverColor: colorWithAlpha(palette.value.accent, 0.25) },
    },
    grid: {
      vertLines: { color: gridColor },
      horzLines: { color: gridColor },
    },
    // 图表库会同时比较当根开高低收与可见指标线。
    crosshair: {
      mode: magnetEnabled.value ? CrosshairMode.MagnetOHLC : CrosshairMode.Normal,
      vertLine: { color: palette.value.accent2, labelBackgroundColor: palette.value.bg3 },
      horzLine: { color: palette.value.accent2, labelBackgroundColor: palette.value.bg3 },
    },
    rightPriceScale: { borderColor: palette.value.border1 },
    timeScale: { borderColor: palette.value.border1 },
  })
  watermarkApi = createTextWatermark(chart.panes()[0], watermarkOptions(props.bars.length ? props.watermark : ''))
  // v5 用价格轴首个序列的末价作为标签避让中心。无价格的竞价色带会让中心变成 NaN，
  // 切回日线时仍会沿用，故先注册蜡烛，再单独调整色带的绘制层级。
  candle = chart.addSeries(CandlestickSeries, {
    upColor: palette.value.up,
    downColor: palette.value.down,
    borderUpColor: palette.value.up,
    borderDownColor: palette.value.down,
    wickUpColor: palette.value.up,
    wickDownColor: palette.value.down,
    priceFormat: fmt,
  })
  bandSeries = chart.addCustomSeries(createSessionBandPaneView(bandColors))
  bandSeries.setSeriesOrder(0)
  markersApi = createSeriesMarkers(candle, [])
  markersHost = candle
  volume = chart.addSeries(HistogramSeries, {
    priceFormat: { type: 'volume' },
    priceScaleId: 'vol',
  })
  chart.priceScale('vol').applyOptions({ scaleMargins: { top: 0.8, bottom: 0 } })
  chart.priceScale('right').applyOptions({ scaleMargins: { top: 0.08, bottom: 0.22 } })

  // 按默认可见顺序初始化主图均线（MA5/10/20 居前）
  for (const spec of normalizedConfig.value.mainPlot) {
    if (mainVisibility[spec.id] !== false) {
      ensureMainPlotSeries(spec)
    }
  }

  chart.subscribeCrosshairMove((param) => {
    if (syncingCrosshair) return
    const candleData = candle ? (param.seriesData.get(candle) as { close?: number } | undefined) : undefined
    const tsData = tsLine ? (param.seriesData.get(tsLine) as { value?: number } | undefined) : undefined
    const val = props.mode === 'timeshare' ? (tsData?.value ?? candleData?.close ?? null) : (candleData?.close ?? null)
    const t = (param.time as number | string | undefined) ?? null
    hoveredTime.value = t
    emit('crosshair', t, val)
    emit('update:crosshairTime', t)
  })

  applyTheme()
  apply()

  // 隐藏页签恢复可见时自动 fitContent（仅在 0x0 -> >0x>0 迁移触发，不干扰常规缩放）
  wasStageHidden = el.value.clientWidth === 0 || el.value.clientHeight === 0
  if (typeof ResizeObserver !== 'undefined') {
    stageResizeObserver = new ResizeObserver(() => {
      if (!el.value || !chart) return
      const hidden = el.value.clientWidth === 0 || el.value.clientHeight === 0
      if (wasStageHidden && !hidden && lastRows.length > 0) {
        fittedKey = currentFitKey()
        chart.timeScale().fitContent()
      }
      wasStageHidden = hidden
    })
    stageResizeObserver.observe(el.value)
  }

  // 测量 / 画线 / 拖拽止损手势统一用捕获相绑定（同时挂 el 与 window 的 pointerup，防拖出画布卡死且兼容离屏容器）。
  el.value.addEventListener('pointerdown', onPointerDown, true)
  el.value.addEventListener('pointermove', onPointerMove, true)
  el.value.addEventListener('pointerup', onPointerUp, true)
  el.value.addEventListener('pointerleave', onPointerLeave)
  window.addEventListener('pointerup', onPointerUp, true)
  window.addEventListener('pointercancel', onPointerCancel, true)
  el.value.addEventListener('contextmenu', onContextMenu)
  window.addEventListener('keydown', onKeyDown)
})

watch(
  () =>
    [
      props.bars,
      props.indicators,
      props.factors,
      props.markers,
      props.eventMarkers,
      props.changePoints,
      props.divergenceBands,
      props.levels,
      props.interactiveLines,
      props.cost,
      props.watermark,
      props.symbol,
      props.preClose,
      props.limitUp,
      props.limitDown,
      props.freq,
      props.mode,
      props.vwap,
    ] as const,
  () => apply(),
)

// 只刷新参考线，切换筹码时不重置视口或覆盖推送更新的末根 K 线。
watch([showVolumeProfile, () => props.chipBands], applyLevels)

watch(
  () => props.plotConfig,
  (next) => {
    const norm = normalizePlotConfig(next)
    for (const spec of norm.mainPlot) {
      const explicit = Boolean(next?.mainPlot && Object.prototype.hasOwnProperty.call(next.mainPlot, spec.id))
      mainVisibility[spec.id] = spec.visible !== false
      if (explicit && spec.visible !== false) userActivatedMain[spec.id] = true
    }
    for (const spec of norm.subplots) {
      const explicit = Boolean(next?.subplots && Object.prototype.hasOwnProperty.call(next.subplots, spec.id))
      subVisibility[spec.id] = spec.visible !== false
      if (explicit && spec.visible !== false && spec.compute) userActivatedSub[spec.id] = true
    }
    // 清除已被新 plotConfig 替换或改结构的副图，由 apply(false) 按新配置重建
    destroyAllSubPanes()
    apply(false)
  },
  { deep: true },
)

watch(
  () => props.kronos,
  (next) => {
    if (next != null && props.kronosEnabled && !userToggledKronos) {
      kronosVisible.value = true
    }
    syncKronosFan()
  },
)

watch(
  () => props.kronosEnabled,
  (enabled) => {
    userToggledKronos = false
    kronosVisible.value = enabled
    syncKronosFan()
  },
)

watch(
  () => props.drawings,
  (next) => {
    localDrawings.value = [...next]
    syncDrawingsPrimitive()
  },
)

watch(
  () => props.crosshairTime,
  (next) => {
    syncExternalCrosshair(next)
  },
)

watch(palette, () => {
  applyTheme()
  // 副图序列颜色与参考线在建图时固化，换主题先拆掉，下面的 apply(false) 按新色重建。
  destroyAllSubPanes()
  apply(false)
})

watch(
  () => props.measure,
  (on) => {
    if (!on) clearMeasure()
  },
)

onBeforeUnmount(() => {
  releaseActiveCapture()
  stageResizeObserver?.disconnect()
  stageResizeObserver = null
  el.value?.removeEventListener('pointerdown', onPointerDown, true)
  el.value?.removeEventListener('pointermove', onPointerMove, true)
  el.value?.removeEventListener('pointerup', onPointerUp, true)
  el.value?.removeEventListener('pointerleave', onPointerLeave)
  window.removeEventListener('pointerup', onPointerUp, true)
  window.removeEventListener('pointercancel', onPointerCancel, true)
  el.value?.removeEventListener('contextmenu', onContextMenu)
  window.removeEventListener('keydown', onKeyDown)
  clearMeasure()
  if (kronosPrim && kronosHost) kronosHost.detachPrimitive(kronosPrim)
  if (overlayPrim && overlayHost) overlayHost.detachPrimitive(overlayPrim)
  if (drawingsPrim && drawingsHost) drawingsHost.detachPrimitive(drawingsPrim)
  kronosPrim = null
  kronosHost = null
  overlayPrim = null
  overlayHost = null
  drawingsPrim = null
  drawingsHost = null
  priceLineHost = null
  markersApi = null
  markersHost = null
  watermarkApi = null
  priceLines = []
  mainSeriesMap.clear()
  destroyAllSubPanes()
  bandSeries = null
  tsLine = null
  vwapLine = null
  chart?.remove()
  chart = null
})
</script>

<template>
  <div class="nt-kline-frame" :style="{ height }">
    <!-- 紧凑自适应曜石指标与 Kronos 叠加条：自动折行至 24px 紧凑芯片，窄窗绝不裁切 Kronos -->
    <div v-if="showToolbar" class="nt-kline-bar" role="toolbar" aria-label="K 线指标与预测叠加工具">
      <div class="nt-kline-bar__group" role="group" aria-label="主图叠加指标">
        <button
          v-for="spec in toolbarMainSpecs"
          :key="spec.id"
          type="button"
          class="nt-kline-pill"
          :class="{ 'is-active': mainVisibility[spec.id] !== false }"
          :aria-pressed="mainVisibility[spec.id] !== false"
          @click="toggleMainSpec(spec.id)"
        >
          <span class="nt-kline-pill__dot" :class="`is-token-${spec.color}`" aria-hidden="true" />
          <span>{{ spec.label }}</span>
        </button>
      </div>

      <span class="nt-kline-bar__sep" aria-hidden="true" />

      <div class="nt-kline-bar__group" role="group" aria-label="副图指标">
        <button
          v-for="spec in toolbarSubSpecs"
          :key="spec.id"
          type="button"
          class="nt-kline-pill"
          :class="{ 'is-active': Boolean(activeSubPanes[spec.id]) }"
          :aria-pressed="Boolean(activeSubPanes[spec.id] || (subVisibility[spec.id] && userActivatedSub[spec.id]))"
          @click="toggleSubSpec(spec.id)"
        >
          <span>{{ spec.label }}</span>
          <span v-if="subVisibility[spec.id] && userActivatedSub[spec.id] && !activeSubPanes[spec.id]" role="status">暂无数据</span>
        </button>
      </div>

      <span class="nt-kline-bar__sep" aria-hidden="true" />

      <!-- Kronos 概率锥 & 情报叠加层开关 -->
      <div class="nt-kline-bar__group" role="group" aria-label="预测与事件叠加层">
        <button
          type="button"
          class="nt-kline-pill nt-kline-pill--ai"
          :class="{ 'is-active': kronosVisible }"
          :aria-pressed="kronosVisible"
          @click="toggleKronos"
        >
          <span class="nt-kline-pill__dot is-token-ai" aria-hidden="true" />
          <span>Kronos</span>
          <span v-if="kronosVisible && !kronosHud?.horizonSteps" role="status">{{ kronos ? '缺少分位' : kronosState || '暂无预测' }}</span>
        </button>
        <button
          v-if="eventMarkers.length"
          type="button"
          class="nt-kline-pill"
          :class="{ 'is-active': showEvents }"
          :aria-pressed="showEvents"
          @click="toggleEvents"
        >
          <span>事件 {{ eventMarkers.length }}</span>
        </button>
        <button
          v-if="changePoints.length"
          type="button"
          class="nt-kline-pill nt-kline-pill--warn"
          :class="{ 'is-active': showChangePoints }"
          :aria-pressed="showChangePoints"
          @click="toggleChangePoints"
        >
          <span>变点 {{ changePoints.length }}</span>
        </button>
        <button
          v-if="divergenceBands.length"
          type="button"
          class="nt-kline-pill nt-kline-pill--danger"
          :class="{ 'is-active': showDivergence }"
          :aria-pressed="showDivergence"
          @click="toggleDivergence"
        >
          <span>背离 {{ divergenceBands.length }}</span>
        </button>
        <button
          type="button"
          class="nt-kline-pill"
          :class="{ 'is-active': showVolumeProfile }"
          :aria-pressed="showVolumeProfile"
          :title="hasScalarChipBands ? '显示真实标量筹码成本带' : '显示客户端可见K线成交量分布'"
          @click="toggleVolumeProfile"
        >
          <span>{{ hasScalarChipBands ? '筹码带' : '量分布' }}</span>
        </button>
      </div>

      <span class="nt-kline-bar__sep" aria-hidden="true" />

      <!-- 镜像右键菜单的全部快捷动作（绝不隐藏任何唯一入口在右键内） -->
      <div class="nt-kline-bar__group nt-kline-bar__group--right" role="group" aria-label="视图与快捷下单控制">
        <button
          type="button"
          class="nt-kline-pill"
          :class="{ 'is-active': scaleMode !== 'normal' }"
          :title="`坐标尺度：${SCALE_MODE_LABEL[scaleMode]}（点击切换 常规/对数/百分比）`"
          data-testid="kline-scale-btn"
          @click="cycleScaleMode"
        >
          <span>{{ SCALE_MODE_LABEL[scaleMode] }}</span>
        </button>
        <button
          type="button"
          class="nt-kline-pill"
          :class="{ 'is-active': magnetEnabled }"
          :aria-pressed="magnetEnabled"
          title="十字线吸附最近的开高低收（OHLC）或可见指标线，含均线"
          data-testid="kline-magnet-btn"
          @click="toggleMagnet"
        >
          <span>磁吸</span>
        </button>
        <button
          type="button"
          class="nt-kline-pill"
          title="重置视口缩放到全量区间"
          data-testid="kline-reset-btn"
          @click="refit"
        >
          <span>重置</span>
        </button>
        <button
          v-if="bars.length"
          type="button"
          class="nt-kline-pill nt-kline-pill--up"
          title="按当前价位预填限价买单"
          data-testid="kline-quick-buy"
          @click="triggerQuickOrder('buy', currentActionPrice())"
        >
          <span>买</span>
        </button>
        <button
          v-if="bars.length"
          type="button"
          class="nt-kline-pill nt-kline-pill--down"
          title="按当前价位预填限价卖单"
          data-testid="kline-quick-sell"
          @click="triggerQuickOrder('sell', currentActionPrice())"
        >
          <span>卖</span>
        </button>
      </div>
    </div>

    <div class="nt-kline-body">
      <!-- TradingView Pro 风格 28px 左侧竖向画线工具栏：常驻可见绝不越界裁切 -->
      <div
        v-if="showToolbar"
        class="nt-kline-rail"
        role="toolbar"
        aria-orientation="vertical"
        aria-label="视觉画线工具"
      >
        <button
          v-for="item in DRAWING_RAIL_TOOLS"
          :key="item.tool"
          type="button"
          class="nt-kline-rail__btn nt-kline-pill"
          :class="{
            'nt-kline-pill--warn': item.tone === 'warn',
            'is-active': activeTool === item.tool,
          }"
          :aria-pressed="activeTool === item.tool"
          :aria-label="item.label"
          :title="item.title"
          @click="setDrawingTool(item.tool)"
        >
          <svg
            v-if="item.tool === 'hline'"
            class="nt-kline-rail__ico"
            viewBox="0 0 16 16"
            fill="none"
            aria-hidden="true"
          >
            <line x1="2" y1="8" x2="14" y2="8" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" />
            <circle cx="8" cy="8" r="2" fill="currentColor" />
          </svg>
          <svg
            v-else-if="item.tool === 'trendline'"
            class="nt-kline-rail__ico"
            viewBox="0 0 16 16"
            fill="none"
            aria-hidden="true"
          >
            <line x1="3" y1="12.5" x2="13" y2="3.5" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" />
            <circle cx="3.2" cy="12.3" r="1.6" fill="currentColor" />
            <circle cx="12.8" cy="3.7" r="1.6" fill="currentColor" />
          </svg>
          <svg
            v-else
            class="nt-kline-rail__ico"
            viewBox="0 0 16 16"
            fill="none"
            aria-hidden="true"
          >
            <line
              x1="2"
              y1="9"
              x2="14"
              y2="9"
              stroke="currentColor"
              stroke-width="1.4"
              stroke-dasharray="2.2 1.8"
              stroke-linecap="round"
            />
            <path d="M8 2.5L10.4 6.5H5.6L8 2.5Z" stroke="currentColor" stroke-width="1.2" stroke-linejoin="round" />
          </svg>
          <span class="sr-only">{{ item.label }}</span>
        </button>

        <span class="nt-kline-rail__sep" aria-hidden="true" />

        <button
          type="button"
          class="nt-kline-rail__btn nt-kline-pill nt-kline-pill--danger"
          :disabled="!localDrawings.length"
          aria-label="清空全部画线"
          title="清除全部画线"
          @click="clearDrawings"
        >
          <svg class="nt-kline-rail__ico" viewBox="0 0 16 16" fill="none" aria-hidden="true">
            <path
              d="M3.5 4.5H12.5M6 4.5V3.2C6 2.8 6.3 2.5 6.7 2.5H9.3C9.7 2.5 10 2.8 10 3.2V4.5M5 6.5V12.2C5 12.7 5.4 13 5.8 13H10.2C10.6 13 11 12.7 11 12.2V6.5"
              stroke="currentColor"
              stroke-width="1.3"
              stroke-linecap="round"
              stroke-linejoin="round"
            />
          </svg>
          <span class="sr-only">清空</span>
        </button>
      </div>

      <div
        class="nt-kline-stage"
        :class="{
          'is-drawing': activeTool !== 'none',
          'is-drag-ready': hoverDraggable,
        }"
      >
        <div ref="el" class="nt-kline" />

        <div v-if="!bars.length && $slots.empty" class="nt-kline__empty-layer">
          <slot name="empty" />
        </div>

        <!-- 左上角紧凑 HUD 栈（OHLCV 十字线图例 + 主/副图实时指标 + Kronos 概率先验 + 测量读数） -->
        <div
          v-if="hudBar || hudSubplots.length || kronosVisible || measureReadout || selectedDrawingId"
          class="nt-kline__hud-stack"
        >
          <!-- OHLCV + 涨跌额(%) + 振幅% + 量/额 + VWAP 实时图例 -->
          <div v-if="hudBar" class="nt-kline__ohlc-hud" data-testid="kline-ohlc-hud">
            <span v-if="hudBar.timeText" class="nt-kline__hud-time">{{ hudBar.timeText }}</span>
            <template v-if="mode === 'timeshare'">
              <span class="nt-kline__hud-kv">
                <em>价</em><strong :class="hudBar.toneClass">{{ hudBar.closeText }}</strong>
              </span>
              <span class="nt-kline__hud-kv">
                <em>较昨收</em>
                <strong :class="hudBar.toneClass">
                  {{ hudBar.chgText != null && hudBar.chgPctText != null ? `${hudBar.chgText} (${hudBar.chgPctText})` : '—' }}
                </strong>
              </span>
              <span class="nt-kline__hud-kv">
                <em>VWAP</em><strong class="is-token-warn">{{ hudBar.vwapText ?? '—' }}</strong>
              </span>
            </template>
            <template v-else>
              <span class="nt-kline__hud-kv"><em>开</em><strong>{{ hudBar.openText }}</strong></span>
              <span class="nt-kline__hud-kv"><em>高</em><strong :class="hudBar.toneClass">{{ hudBar.highText }}</strong></span>
              <span class="nt-kline__hud-kv"><em>低</em><strong :class="hudBar.toneClass">{{ hudBar.lowText }}</strong></span>
              <span class="nt-kline__hud-kv"><em>收</em><strong :class="hudBar.toneClass">{{ hudBar.closeText }}</strong></span>
              <span class="nt-kline__hud-kv">
                <em>{{ isDailyLikeFreq(freq) ? '较上根收盘' : '较昨收' }}</em>
                <strong :class="hudBar.toneClass">
                  {{ hudBar.chgText != null && hudBar.chgPctText != null ? `${hudBar.chgText} (${hudBar.chgPctText})` : '—' }}
                </strong>
              </span>
              <span class="nt-kline__hud-kv"><em>振</em><strong>{{ hudBar.ampText ?? '—' }}</strong></span>
              <span v-if="hudBar.vwapText" class="nt-kline__hud-kv">
                <em>VWAP</em><strong class="is-token-warn">{{ hudBar.vwapText }}</strong>
              </span>
            </template>
            <span class="nt-kline__hud-kv"><em>量</em><strong>{{ hudBar.volText }}</strong></span>
            <span v-if="hudBar.amtText" class="nt-kline__hud-kv"><em>额</em><strong>{{ hudBar.amtText }}</strong></span>
            <span
              v-if="hudBar.limitBadge"
              class="nt-kline__limit-badge"
              :class="hudBar.limitBadge.toneClass"
              data-testid="kline-limit-badge"
            >
              {{ hudBar.limitBadge.text }}
            </span>
          </div>

          <!-- 激活主图叠加指标实时数值（MA5/10/20/EMA/BOLL/VWAP） -->
          <div v-if="hudMainIndicators.length" class="nt-kline__ind-hud" data-testid="kline-main-ind-hud">
            <span
              v-for="item in hudMainIndicators"
              :key="item.id"
              class="nt-kline__ind-item"
              :class="`is-token-text-${item.colorToken}`"
            >
              <em>{{ item.label }}</em><strong>{{ item.valueText }}</strong>
            </span>
          </div>

          <!-- 激活副图实时数值图例（隔离单行，可折叠，避免遮挡主图蜡烛） -->
          <div
            v-if="hudSubplots.length"
            class="nt-kline__sub-hud"
            :class="{ 'is-collapsed': subLegendCollapsed }"
            data-testid="kline-sub-hud"
          >
            <button
              type="button"
              class="nt-kline__sub-toggle"
              :aria-expanded="!subLegendCollapsed"
              :title="subLegendCollapsed ? '展开副图指标读数' : '收起副图指标读数'"
              @click="subLegendCollapsed = !subLegendCollapsed"
            >
              {{ subLegendCollapsed ? '▸ 副图' : '▾' }}
            </button>
            <template v-if="!subLegendCollapsed">
              <span v-for="grp in hudSubplots" :key="grp.id" class="nt-kline__sub-group">
                <em class="nt-kline__sub-name">{{ grp.label }}</em>
                <span
                  v-for="it in grp.items"
                  :key="it.id"
                  class="nt-kline__ind-item"
                  :class="`is-token-text-${it.colorToken}`"
                >
                  <em v-if="grp.items.length > 1">{{ it.label }}</em>
                  <strong>{{ it.valueText }}</strong>
                </span>
              </span>
            </template>
          </div>

          <!-- 诚实标量筹码带读数（缺失字段显 '—'，绝不合成假筹码柱） -->
          <div
            v-if="showVolumeProfile && hasScalarChipBands"
            class="nt-kline__chip-summary"
            data-testid="kline-chip-summary"
          >
            <span class="nt-kline__sub-name">筹码带</span>
            <span class="nt-kline__hud-kv">
              <em>峰</em>
              <strong>{{ chipBands?.peakPrice != null ? price(chipBands.peakPrice, symbol) : '—' }}</strong>
            </span>
            <span class="nt-kline__hud-kv">
              <em>70%</em>
              <strong>
                {{
                  chipBands?.cost70Lo != null && chipBands?.cost70Hi != null
                    ? `${price(chipBands.cost70Lo, symbol)}–${price(chipBands.cost70Hi, symbol)}`
                    : '—'
                }}
              </strong>
            </span>
            <span class="nt-kline__hud-kv">
              <em>90%</em>
              <strong>
                {{
                  chipBands?.cost90Lo != null && chipBands?.cost90Hi != null
                    ? `${price(chipBands.cost90Lo, symbol)}–${price(chipBands.cost90Hi, symbol)}`
                    : '—'
                }}
              </strong>
            </span>
          </div>

          <div v-if="kronosVisible && kronos" class="nt-kline__kronos-hud" role="status" aria-live="polite">
            <span class="nt-kline__kronos-tag">{{ kronosHud?.model || 'Kronos' }}</span>
            <span class="nt-kline__kronos-metric">
              上涨概率
              <strong v-if="kronosHud?.upsidePctText" class="nt-kline__kronos-val">{{ kronosHud.upsidePctText }}</strong>
              <NtMissing v-else label="—" reason="未返回" />
            </span>
            <span class="nt-kline__kronos-sep" aria-hidden="true">·</span>
            <span class="nt-kline__kronos-metric">
              波动放大
              <strong v-if="kronosHud?.volAmpText" class="nt-kline__kronos-val">{{ kronosHud.volAmpText }}</strong>
              <NtMissing v-else label="—" reason="未返回" />
            </span>
            <NtHint
              :text="
                kronosHud?.hintText ||
                'Kronos 时序先验（蒙特卡洛 N=30 采样）：当前标的尚未返回概率扇形锥数据，不虚构 0 值；仅供辅助参考，绝不直接下单。'
              "
              placement="bottom"
            />
          </div>

          <div v-if="measureReadout" class="nt-kline__chip">
            <b>{{ measureReadout.bars }} 根</b>
            <span :class="measureReadout.delta >= 0 ? 'is-up' : 'is-down'">
              {{ measureReadout.delta >= 0 ? '+' : '' }}{{ price(measureReadout.delta, symbol) }}
              ({{ measureReadout.deltaPct >= 0 ? '+' : '' }}{{ measureReadout.deltaPct.toFixed(2) }}%)
            </span>
            <span class="nt-kline__chip-dim">振幅 {{ measureReadout.amplitudePct.toFixed(2) }}%</span>
            <button type="button" class="nt-kline__chip-clear" aria-label="清除测量" @click="clearMeasure">×</button>
          </div>

          <div v-if="selectedDrawingId" class="nt-kline__chip" data-testid="kline-selected-drawing">
            <span>已选画线</span>
            <span class="nt-kline__chip-dim">按 Delete 删除</span>
            <button
              type="button"
              class="nt-kline__chip-clear"
              aria-label="删除选中画线"
              @click="deleteSelectedDrawing"
            >
              删除
            </button>
          </div>
        </div>

        <!-- 显式标注的客户端可见K线成交量分布（仅当未提供真实标量筹码带且用户开启量分布时展示） -->
        <div
          v-if="showVolumeProfile && !hasScalarChipBands && visibleVolumeProfile.bins.length"
          class="nt-kline__vprofile"
          data-testid="kline-volume-profile"
          aria-label="可见K线成交量分布"
        >
          <span class="nt-kline__vprofile-lbl">可见K线成交量分布</span>
          <div class="nt-kline__vprofile-bars">
            <span
              v-for="(bin, bIdx) in visibleVolumeProfile.bins"
              :key="`vp-${bIdx}`"
              class="nt-kline__vprofile-bar"
              :class="{ 'is-peak': bin.isPeak }"
              :style="{ width: `${Math.max(4, Math.round(bin.ratio * 100))}%` }"
            />
          </div>
        </div>
      </div>
    </div>

    <NtContextMenu
      v-model:open="ctxMenuOpen"
      :x="ctxMenuX"
      :y="ctxMenuY"
      :items="contextMenuItems"
      aria-label="K 线图右键菜单"
    />
  </div>
</template>

<style scoped>
.nt-kline-frame {
  display: flex;
  flex-direction: column;
  width: 100%;
  background: var(--nt-data-bg);
  border-radius: var(--nt-radius-m);
  overflow: hidden;
}

/* 自适应紧凑指标芯片条：常规宽单行 32px，窄窗自动折行 24px 芯片，Kronos 永不越界裁切 */
.nt-kline-bar {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 4px 6px;
  min-height: 32px;
  padding: 4px var(--nt-sp-2);
  background: var(--nt-bg-1);
  border-bottom: 1px solid var(--nt-border-1);
}

.nt-kline-bar__group {
  display: inline-flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 4px;
  min-width: 0;
}

.nt-kline-bar__sep {
  width: 1px;
  height: 14px;
  background: var(--nt-border-1);
  flex-shrink: 0;
}

.nt-kline-pill {
  display: inline-flex;
  align-items: center;
  gap: var(--nt-sp-1);
  height: 24px;
  min-height: 0;
  padding: 0 7px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-pill);
  background: var(--nt-bg-2);
  color: var(--nt-text-2);
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  font-size: var(--nt-fs-micro);
  font-weight: 500;
  line-height: 1;
  white-space: nowrap;
  flex-shrink: 0;
  cursor: pointer;
  transition:
    background-color var(--nt-dur-1) var(--nt-ease),
    border-color var(--nt-dur-1) var(--nt-ease),
    color var(--nt-dur-1) var(--nt-ease);
}

.nt-kline-pill:hover {
  background: var(--nt-bg-3);
  border-color: var(--nt-border-2);
  color: var(--nt-text-1);
}

.nt-kline-pill:active {
  background: var(--nt-bg-1);
}

.nt-kline-pill:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.nt-kline-pill.is-active {
  background: var(--nt-accent-soft);
  border-color: var(--nt-accent-border);
  color: var(--nt-text-0);
}

.nt-kline-pill--ai.is-active {
  background: var(--nt-ai-soft);
  border-color: var(--nt-ai-border);
  color: var(--nt-ai);
}

.nt-kline-pill--warn.is-active {
  background: var(--nt-warn-soft);
  border-color: var(--nt-warn);
  color: var(--nt-warn);
}

.nt-kline-pill--danger.is-active,
.nt-kline-pill--danger:not(:disabled):hover {
  background: var(--nt-danger-soft);
  border-color: var(--nt-danger);
  color: var(--nt-danger);
}

.nt-kline-pill--up {
  color: var(--nt-up);
}

.nt-kline-pill--up:hover {
  background: var(--nt-up-soft);
  border-color: var(--nt-up);
  color: var(--nt-up);
}

.nt-kline-pill--down {
  color: var(--nt-down);
}

.nt-kline-pill--down:hover {
  background: var(--nt-down-soft);
  border-color: var(--nt-down);
  color: var(--nt-down);
}

.nt-kline-bar__group--right {
  margin-left: auto;
}

.nt-kline-pill__dot {
  width: 6px;
  height: 6px;
  border-radius: var(--nt-radius-pill);
  flex-shrink: 0;
  background: var(--nt-accent);
}

.nt-kline-pill__dot.is-token-accent {
  background: var(--nt-accent);
}
.nt-kline-pill__dot.is-token-accent2 {
  background: var(--nt-accent-2);
}
.nt-kline-pill__dot.is-token-warn {
  background: var(--nt-warn);
}
.nt-kline-pill__dot.is-token-danger {
  background: var(--nt-danger);
}
.nt-kline-pill__dot.is-token-success {
  background: var(--nt-success);
}
.nt-kline-pill__dot.is-token-info {
  background: var(--nt-info);
}
.nt-kline-pill__dot.is-token-ai {
  background: var(--nt-ai);
}
.nt-kline-pill__dot.is-token-up {
  background: var(--nt-up);
}
.nt-kline-pill__dot.is-token-down {
  background: var(--nt-down);
}

.nt-kline-body {
  display: flex;
  flex: 1;
  min-height: 0;
  width: 100%;
  overflow: hidden;
}

/* TradingView Pro 风格 28px 左侧竖向画线工具栏 */
.nt-kline-rail {
  width: 28px;
  flex: 0 0 28px;
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 4px;
  padding: 6px 0;
  background: var(--nt-bg-1);
  border-right: 1px solid var(--nt-border-1);
}

.nt-kline-rail__btn {
  width: 22px;
  height: 22px;
  padding: 0;
  justify-content: center;
  border-radius: var(--nt-radius-s);
  border-color: transparent;
  background: transparent;
}

.nt-kline-rail__btn:hover:not(:disabled) {
  border-color: var(--nt-border-1);
  background: var(--nt-bg-2);
}

.nt-kline-rail__btn:disabled {
  opacity: 0.35;
  cursor: not-allowed;
}

.nt-kline-rail__ico {
  width: 14px;
  height: 14px;
  flex-shrink: 0;
}

.nt-kline-rail__sep {
  width: 16px;
  height: 1px;
  margin: 2px 0;
  background: var(--nt-border-0);
}

.sr-only {
  position: absolute;
  width: 1px;
  height: 1px;
  padding: 0;
  margin: -1px;
  overflow: hidden;
  clip-path: inset(50%);
  white-space: nowrap;
  border: 0;
}

.nt-kline-stage {
  position: relative;
  flex: 1;
  min-width: 0;
  min-height: 0;
  width: 100%;
}

.nt-kline-stage.is-drawing {
  cursor: crosshair;
}

.nt-kline-stage.is-drag-ready {
  cursor: ns-resize;
}

.nt-kline {
  width: 100%;
  height: 100%;
}

/* 无 K 线数据时叠加微弱网格底纹与居中机构空态插槽 */
.nt-kline__empty-layer {
  position: absolute;
  inset: 0;
  z-index: 4;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: var(--nt-sp-4);
  background-color: var(--nt-data-bg);
  background-image:
    linear-gradient(to right, var(--nt-border-0) 1px, transparent 1px),
    linear-gradient(to bottom, var(--nt-border-0) 1px, transparent 1px);
  background-size: 48px 36px;
}

/* 左上角浮层 HUD 栈：不互挡、高对比数据区背板 */
.nt-kline__hud-stack {
  position: absolute;
  top: var(--nt-sp-1);
  left: var(--nt-sp-2);
  right: 68px;
  z-index: 5;
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 3px;
  pointer-events: none;
}

.nt-kline__ohlc-hud,
.nt-kline__ind-hud,
.nt-kline__sub-hud,
.nt-kline__chip-summary {
  display: inline-flex;
  flex-wrap: nowrap;
  align-items: center;
  gap: 2px 8px;
  max-width: 100%;
  overflow: hidden;
  white-space: nowrap;
  padding: 2px 6px;
  border-radius: var(--nt-radius-s);
  background: color-mix(in srgb, var(--nt-bg-1) 82%, transparent);
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  font-size: var(--nt-fs-micro);
  line-height: 1.35;
  color: var(--nt-text-2);
}

.nt-kline__ohlc-hud,
.nt-kline__chip-summary {
  flex-wrap: wrap;
}

.nt-kline__sub-hud {
  pointer-events: auto;
  border: 1px solid var(--nt-border-0);
}

.nt-kline__sub-toggle {
  padding: 0 2px;
  border: none;
  background: transparent;
  color: var(--nt-text-3);
  font: inherit;
  cursor: pointer;
  flex-shrink: 0;
}

.nt-kline__sub-toggle:hover {
  color: var(--nt-text-1);
}

.nt-kline__sub-toggle:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 1px;
}

.nt-kline__vprofile {
  position: absolute;
  top: 28px;
  right: 58px;
  bottom: 24%;
  width: 96px;
  z-index: 3;
  display: flex;
  flex-direction: column;
  align-items: flex-end;
  gap: 2px;
  pointer-events: none;
}

.nt-kline__vprofile-lbl {
  padding: 1px 4px;
  border-radius: var(--nt-radius-s);
  background: color-mix(in srgb, var(--nt-bg-1) 86%, transparent);
  color: var(--nt-text-3);
  font-size: var(--nt-fs-micro);
  white-space: nowrap;
}

.nt-kline__vprofile-bars {
  flex: 1;
  width: 100%;
  display: flex;
  flex-direction: column;
  justify-content: space-between;
  align-items: flex-end;
  gap: 2px;
}

.nt-kline__vprofile-bar {
  display: block;
  flex: 1;
  min-height: 2px;
  border-radius: 2px 0 0 2px;
  background: color-mix(in srgb, var(--nt-accent) 20%, transparent);
}

.nt-kline__vprofile-bar.is-peak {
  background: color-mix(in srgb, var(--nt-warn) 34%, transparent);
}

.nt-kline__hud-time {
  color: var(--nt-text-3);
  white-space: nowrap;
}

.nt-kline__hud-kv,
.nt-kline__ind-item {
  display: inline-flex;
  align-items: baseline;
  gap: 3px;
  white-space: nowrap;
}

.nt-kline__hud-kv em,
.nt-kline__ind-item em {
  font-style: normal;
  color: var(--nt-text-3);
}

.nt-kline__hud-kv strong,
.nt-kline__ind-item strong {
  font-weight: 600;
  color: var(--nt-text-1);
}

.nt-kline__hud-kv strong.is-up {
  color: var(--nt-up);
}

.nt-kline__hud-kv strong.is-down {
  color: var(--nt-down);
}

.nt-kline__hud-kv strong.is-token-warn {
  color: var(--nt-warn);
}

.nt-kline__limit-badge {
  display: inline-flex;
  align-items: center;
  padding: 0 5px;
  border-radius: var(--nt-radius-s);
  font-size: var(--nt-fs-micro);
  font-weight: 600;
  line-height: 1.4;
}

.nt-kline__limit-badge.is-up {
  color: var(--nt-up);
  background: color-mix(in srgb, var(--nt-up) 16%, transparent);
}

.nt-kline__limit-badge.is-down {
  color: var(--nt-down);
  background: color-mix(in srgb, var(--nt-down) 16%, transparent);
}

.nt-kline__limit-badge.is-warn {
  color: var(--nt-warn);
  background: var(--nt-warn-soft);
}

.nt-kline__sub-group {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  white-space: nowrap;
}

.nt-kline__sub-name {
  font-style: normal;
  color: var(--nt-text-3);
  font-weight: 600;
}

.is-token-text-accent strong {
  color: var(--nt-accent);
}
.is-token-text-accent2 strong {
  color: var(--nt-accent-2);
}
.is-token-text-warn strong {
  color: var(--nt-warn);
}
.is-token-text-danger strong {
  color: var(--nt-danger);
}
.is-token-text-success strong {
  color: var(--nt-success);
}
.is-token-text-info strong {
  color: var(--nt-info);
}
.is-token-text-ai strong {
  color: var(--nt-ai);
}
.is-token-text-up strong {
  color: var(--nt-up);
}
.is-token-text-down strong {
  color: var(--nt-down);
}

.nt-kline__kronos-hud {
  display: inline-flex;
  align-items: center;
  gap: var(--nt-sp-2);
  padding: var(--nt-sp-1) var(--nt-sp-2);
  background: var(--nt-bg-1);
  border: 1px solid var(--nt-ai-border);
  border-radius: var(--nt-radius-m);
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  font-size: var(--nt-fs-caption);
  line-height: 1.35;
  color: var(--nt-text-2);
  pointer-events: auto;
}

.nt-kline__kronos-tag {
  padding: 1px 6px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-ai-soft);
  color: var(--nt-ai);
  font-weight: 600;
  font-size: var(--nt-fs-micro);
}

.nt-kline__kronos-metric {
  display: inline-flex;
  align-items: baseline;
  gap: var(--nt-sp-1);
  white-space: nowrap;
}

.nt-kline__kronos-val {
  color: var(--nt-ai);
  font-weight: 600;
}

.nt-kline__kronos-sep {
  color: var(--nt-border-2);
}

/* 测量读数气泡：bg-1 背板 + mono 数字，数据区可读性合同内 */
.nt-kline__chip {
  display: inline-flex;
  gap: var(--nt-sp-2);
  align-items: baseline;
  padding: var(--nt-sp-1) var(--nt-sp-3);
  background: var(--nt-bg-1);
  border: 1px solid var(--nt-border-2);
  border-radius: var(--nt-radius-m);
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
  pointer-events: auto;
}

.nt-kline__chip b {
  color: var(--nt-text-1);
  font-weight: 600;
}

.nt-kline__chip .is-up {
  color: var(--nt-up);
}

.nt-kline__chip .is-down {
  color: var(--nt-down);
}

.nt-kline__chip-dim {
  color: var(--nt-text-3);
}

.nt-kline__chip-clear {
  margin-left: 2px;
  padding: 0 var(--nt-sp-1);
  color: var(--nt-text-3);
  background: none;
  border: none;
  cursor: pointer;
  font-size: var(--nt-fs-panel);
  line-height: 1;
}

.nt-kline__chip-clear:hover {
  color: var(--nt-text-1);
}

.nt-kline__chip-clear:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

:global(:root[data-motion='reduced']) .nt-kline-pill,
:global(:root[data-visual-quality='eco']) .nt-kline-pill {
  transition: none;
}
</style>
