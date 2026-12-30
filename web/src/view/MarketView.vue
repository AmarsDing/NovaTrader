<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue'
import { listAlertRules, type AlertRule } from '@/api/alert-rules'
import { request } from '@/api/http'
import { timeline, type IntelItem } from '@/api/intel'
import { getBars, getFactors, getIndicators, type Bar, type MarketIndicator } from '@/api/market'
import { can } from '@/utils/product'
import { listFills, type Fill } from '@/api/trade'
import NtButton from '@/ui/NtButton.vue'
import NtErrorGuide from '@/ui/NtErrorGuide.vue'
import NtFreshness from '@/ui/NtFreshness.vue'
import NtHint from '@/ui/NtHint.vue'
import NtInput from '@/ui/NtInput.vue'
import NtSelect from '@/ui/NtSelect.vue'
import { useToast } from '@/ui/useToast'
import NtKline, {
  type AdjustPriceLinePayload,
  type ChangePointMarker,
  type DivergenceBand,
  type EventMarker,
  type FactorSeriesPoint,
  type InteractivePriceLine,
  type KlineDrawing,
  type KlineLevel,
  type KlineMarker,
  type KronosForecast,
  type PlotConfig,
} from '@/viz/NtKline.vue'
import { DEFAULT_PLOT_CONFIG } from '@/viz/kline/plot-config'
import { parseKronosCloseForecast } from '@/viz/kline/kronos-fan'
import NtIndexStrip from '@/display/NtIndexStrip.vue'
import IntelRow from '@/display/IntelRow.vue'
import SymbolName from '@/display/SymbolName.vue'
import { PALETTE } from '@/theme/tokens'
import {
  asList,
  canCancelOrder,
  clock,
  compactAmount,
  messageOf,
  num,
  pick,
  pnlClass,
  price,
  type RawRecord,
} from '@/utils/format'
import { normalizeCode } from '@/utils/symbol'
import { chartTime, parseTime } from '@/utils/time'
import { compareMinuteVolume } from '@/utils/volume-check'
import { router } from '@/router'
import { usePanelLinkGroup, useSymbolStore } from '@/stores/symbol'
import { useTradeStore } from '@/stores/trade'
import { consumePanelParams, onPanelParams } from '@/workspace/panel-bus'
import { getWorkbench } from '@/workspace/inject'
import { isLive, onPush, onResync, subscribe, type MarketSnapshotMeta, type WsPushMessage } from '@/ws/hub'
import { dataFrame } from '@/ws/data-frame'
import { quoteFlash, type FlashSample } from '@/utils/quote-flash'
import { loadPanelPrefs, savePanelPrefs } from '@/utils/panel-prefs'
import {
  apiFreqOf,
  barFetchLimit,
  CHART_FREQ_OPTIONS,
  createBarAggregator,
  type BarAggregator,
  type ChartFreq,
  type VwapPoint,
} from '@/utils/bar-resample'
import type { LevelLike } from '@/utils/kline-transform'
import { createPageRefresh } from './page-refresh'
import { mergeGapRows } from './market-backfill'
import { computeKeyLevels } from './market-levels'
import { aggregateKlineMarkers, fillSideTone, withFillsCostLine } from './market-markers'

type PlotPresetKey = 'standard' | 'swing' | 'micro'

// W3-2 面板偏好持久化：键版勿改，旧档自然失效。
const PREFS_KEY = 'nt.prefs.view.market.v1'
const PREFS_ALLOW = {
  freq: ['ts', '1m', '5m', '15m', '30m', '60m', '1d', '1w'],
  account: ['SIM', 'LIVE'],
  lvHL: ['0', '1'],
  lvPivot: ['0', '1'],
  lvGap: ['0', '1'],
  lvRound: ['0', '1'],
  plotPreset: ['standard', 'swing', 'micro'],
  kronos: ['0', '1'],
} as const
const WORKSPACE_PREFS_LOCAL_KEY = 'nt.workspace.prefs.v1'

const savedPrefs = loadPanelPrefs(PREFS_KEY, PREFS_ALLOW)

const pageEl = ref<HTMLElement | null>(null)
const panelId = ref('market')

const symbolStore = useSymbolStore()
const tradeStore = useTradeStore()
const toast = useToast()

const panelLink = usePanelLinkGroup(panelId)
const linkGroup = panelLink.group
const linkedSymbol = panelLink.symbol

/** 面板参数与路由 query 延后至 onMounted() 识别真实 panelId 后再消费，避免多实例 market#2 误吞 market 参数。 */
const symbol = ref('')
const freq = ref<ChartFreq>((savedPrefs.freq as ChartFreq | undefined) ?? '1d')
const baseFreq = computed(() => apiFreqOf(freq.value))
const chartMode = computed<'kline' | 'timeshare'>(() => (freq.value === 'ts' ? 'timeshare' : 'kline'))
const account = ref(savedPrefs.account ?? 'SIM')

/** 增量聚合器：所有周期（ts/1m/5m/15m/30m/60m/1d/1w）均原地维护数组，推送帧直接 updateLast() 零全量克隆。 */
let aggregator: BarAggregator = createBarAggregator(freq.value)
const rawBars = shallowRef<Bar[]>([])
let lastRawBarTime = ''
const viewBars = shallowRef<Bar[]>([])
const vwapSeries = shallowRef<VwapPoint[]>([])
const quoteTail = ref<Bar | null>(null)
const dailyReference = shallowRef<Bar[]>([])
const volumeCheck = computed(() => {
  if (freq.value !== '1m' || !quoteTail.value) return null
  return compareMinuteVolume(rawBars.value.slice(-240), dailyReference.value)
})
const quotePrevClose = ref<number | null>(null)

const indicators = ref<MarketIndicator[]>([])
const factorSeries = ref<FactorSeriesPoint[]>([])
const news = ref<IntelItem[]>([])
const fills = ref<Fill[]>([])
const alertRules = ref<AlertRule[]>([])
const changePoints = ref<ChangePointMarker[]>([])
const kronosForecast = ref<KronosForecast | null>(null)
const kronosEnabled = ref<boolean>(savedPrefs.kronos === '1')
const kronosState = ref('暂无预测')
let kronosSeq = 0
const drawings = ref<KlineDrawing[]>([])
const newsReady = ref(false)
const fillsReady = ref(false)
const indicatorsReady = ref(false)
const error = ref('')
const loading = ref(false)
const loaded = ref(false)
/** 框选测量开关：换 symbol/周期/账户一律复位，避免框住旧数据。 */
const measuring = ref(false)
/** 左侧「消息」边栏默认收起，让 K 线图占满 100% 宽度，支持顶栏按钮一键展开。 */
const newsOpen = ref(false)
const symbolInputHost = ref<HTMLElement | null>(null)

/** B2 关键价位开关：默认开 前高前低/枢轴/缺口，整数关口默认关（日线口径）。 */
const lvHL = ref(savedPrefs.lvHL !== '0')
const lvPivot = ref(savedPrefs.lvPivot !== '0')
const lvGap = ref(savedPrefs.lvGap !== '0')
const lvRound = ref(savedPrefs.lvRound === '1')
const levelsEnabled = computed(() => freq.value === '1d')

/** 动态 plotConfig 预设（FreqUI 声明式指标配置）。 */
const plotPreset = ref<PlotPresetKey>((savedPrefs.plotPreset as PlotPresetKey | undefined) ?? 'standard')
const plotPresetOptions = [
  { value: 'standard', label: '标准 MA/MACD' },
  { value: 'swing', label: '波段 EMA/BOLL/KDJ' },
  { value: 'micro', label: '微结构 VWAP/OFI/VPIN' },
]

const PLOT_PRESETS: Record<PlotPresetKey, PlotConfig> = {
  standard: DEFAULT_PLOT_CONFIG,
  swing: {
    mainPlot: {
      ma5: { label: 'MA5', kind: 'line', column: 'ma5', compute: 'ma', params: { period: 5 }, color: 'accent', visible: false },
      ma10: { label: 'MA10', kind: 'line', column: 'ma10', compute: 'ma', params: { period: 10 }, color: 'accent2', visible: false },
      ma20: { label: 'MA20', kind: 'line', column: 'ma20', compute: 'ma', params: { period: 20 }, color: 'warn', visible: false },
      ema12: { label: 'EMA12', kind: 'line', column: 'ema12', compute: 'ema', params: { period: 12 }, color: 'info', visible: true },
      boll: {
        label: 'BOLL',
        kind: 'band',
        compute: 'boll',
        params: { period: 20, stdDev: 2 },
        color: 'accent2',
        bandEdgeColor: 'info',
        lineStyle: 'dashed',
        visible: true,
      },
      vwap: { label: 'VWAP', kind: 'line', column: 'vwap', compute: 'vwap', color: 'warn', lineStyle: 'dashed', visible: false },
    },
    subplots: {
      macd: { ...DEFAULT_PLOT_CONFIG.subplots!.macd!, visible: true, forceCompute: true },
      rsi: { ...DEFAULT_PLOT_CONFIG.subplots!.rsi!, visible: false },
      kdj: { ...DEFAULT_PLOT_CONFIG.subplots!.kdj!, visible: true, forceCompute: true },
      vol_ratio: { ...DEFAULT_PLOT_CONFIG.subplots!.vol_ratio!, visible: false },
      ofi: { ...DEFAULT_PLOT_CONFIG.subplots!.ofi!, visible: false },
      vpin: { ...DEFAULT_PLOT_CONFIG.subplots!.vpin!, visible: false },
    },
  },
  micro: {
    mainPlot: {
      ma5: { label: 'MA5', kind: 'line', column: 'ma5', compute: 'ma', params: { period: 5 }, color: 'accent', visible: true },
      ma10: { label: 'MA10', kind: 'line', column: 'ma10', compute: 'ma', params: { period: 10 }, color: 'accent2', visible: false },
      ma20: { label: 'MA20', kind: 'line', column: 'ma20', compute: 'ma', params: { period: 20 }, color: 'warn', visible: false },
      ema12: { label: 'EMA12', kind: 'line', column: 'ema12', compute: 'ema', params: { period: 12 }, color: 'info', visible: false },
      boll: { ...DEFAULT_PLOT_CONFIG.mainPlot!.boll!, visible: false },
      vwap: { label: 'VWAP', kind: 'line', column: 'vwap', compute: 'vwap', color: 'warn', lineStyle: 'dashed', visible: true },
    },
    subplots: {
      macd: { ...DEFAULT_PLOT_CONFIG.subplots!.macd!, visible: false },
      rsi: { ...DEFAULT_PLOT_CONFIG.subplots!.rsi!, visible: false },
      kdj: { ...DEFAULT_PLOT_CONFIG.subplots!.kdj!, visible: false },
      vol_ratio: { ...DEFAULT_PLOT_CONFIG.subplots!.vol_ratio!, visible: true, forceCompute: true },
      ofi: { ...DEFAULT_PLOT_CONFIG.subplots!.ofi!, visible: true },
      vpin: { ...DEFAULT_PLOT_CONFIG.subplots!.vpin!, visible: true },
    },
  },
}

const activePlotConfig = computed<PlotConfig>(() => PLOT_PRESETS[plotPreset.value] ?? DEFAULT_PLOT_CONFIG)

const freqOptions = CHART_FREQ_OPTIONS
const accountOptions = [
  { value: 'SIM', label: 'SIM' },
  { value: 'LIVE', label: 'LIVE' },
]

/** 最近一根 K 线实时读数（由 quoteTail 驱动，不触发整数组重算）。 */
const quote = computed(() => {
  const last = quoteTail.value
  if (!last) return null
  const lastClose = last.close
  const preClose = quotePrevClose.value
  const change = lastClose != null && preClose ? lastClose - preClose : null
  const changePct = change != null && preClose ? (change / preClose) * 100 : null
  const amplitude = last.high != null && last.low != null && preClose ? ((last.high - last.low) / preClose) * 100 : null
  return {
    time: last.time,
    last: lastClose,
    change,
    changePct,
    open: last.open,
    high: last.high,
    low: last.low,
    amplitude,
    volume: last.volume,
    amount: last.amount ?? null,
  }
})

function syncQuoteTail(list: readonly Bar[]) {
  if (!list.length) {
    quoteTail.value = null
    quotePrevClose.value = null
    return
  }
  quoteTail.value = { ...list[list.length - 1] }
  quotePrevClose.value = list.length > 1 ? (list[list.length - 2]?.close ?? null) : null
}

/** 现价跳变闪烁样本：quote-flash 单例推送，闪动窗口结束自动回落（300ms 闪 + 300ms 冷静）。 */
const flashSample = ref<FlashSample | null>(null)
const offFlash = quoteFlash.onChange((map) => {
  flashSample.value = map.get(symbol.value.trim()) ?? null
})
const qFlashClass = computed(() => {
  const sample = flashSample.value
  if (!sample || !sample.flashing) return ''
  if (sample.direction === 'up') return 'q-flash--up'
  if (sample.direction === 'down') return 'q-flash--down'
  return ''
})

/** 当前票成交标记（消息改走 NtKline eventMarkers，消除重复并启用事件旗标开关）。 */
const symbolFills = computed(() => fills.value.filter((item) => item.symbol === symbol.value.trim()))

const fillMarkers = computed<KlineMarker[]>(() => {
  const fromFills: KlineMarker[] = symbolFills.value.map((item) => ({
    time: item.time,
    position: item.side === 'sell' ? 'aboveBar' : 'belowBar',
    color: PALETTE[fillSideTone(item.side)],
    shape: item.side === 'sell' ? 'arrowDown' : item.side === 'buy' ? 'arrowUp' : 'circle',
    text: item.side === 'sell' ? '卖' : item.side === 'buy' ? '买' : '·',
  }))
  return aggregateKlineMarkers(fromFills)
})

function mapEventKind(item: IntelItem): EventMarker['kind'] {
  const raw = `${item.eventType || ''} ${item.kind || ''}`.toLowerCase()
  if (raw.includes('policy') || raw.includes('政策')) return 'policy'
  if (raw.includes('risk') || raw.includes('alert') || raw.includes('风险') || raw.includes('立案')) return 'risk'
  if (raw.includes('earn') || raw.includes('业绩') || raw.includes('财报')) return 'earnings'
  if (raw.includes('narrative') || raw.includes('题材') || raw.includes('叙事')) return 'narrative'
  return 'news'
}

const eventMarkers = computed<EventMarker[]>(() =>
  news.value
    .filter((item) => Boolean(item.time))
    .map((item) => ({
      id: item.id || undefined,
      time: item.time,
      title: item.title || '消息',
      kind: mapEventKind(item),
      sentiment: item.sentiment == null ? 'neutral' : item.sentiment > 0 ? 'positive' : item.sentiment < 0 ? 'negative' : 'neutral',
      importance: item.importance ?? undefined,
    })),
)

/** OFI<0 新高 / VPIN>90% 背离高亮带：严格由真实因子序列推导，无数据时为空数组（绝不伪造）。 */
const divergenceBands = computed<DivergenceBand[]>(() => {
  if (!factorSeries.value.length) return []
  const out: DivergenceBand[] = []
  for (const pt of factorSeries.value) {
    const ofi = pt.values.ofi
    const vpin = pt.values.vpin
    const ofiNeg = typeof ofi === 'number' && Number.isFinite(ofi) && ofi < 0
    const vpinExt = typeof vpin === 'number' && Number.isFinite(vpin) && vpin >= 0.9
    if (!ofiNeg && !vpinExt) continue
    out.push({
      fromTime: pt.time,
      reason: ofiNeg && vpinExt ? 'both' : vpinExt ? 'vpin_extreme' : 'ofi_negative',
    })
  }
  return out
})

/** 交互式可拖拽价格线：合并活动挂单 + 当前标的有效价格预警线。 */
const interactiveLines = computed<InteractivePriceLine[]>(() => {
  const code = symbol.value.trim().toUpperCase()
  if (!code) return []
  const out: InteractivePriceLine[] = []
  for (const ord of tradeStore.orders) {
    if (ord.symbol.toUpperCase() !== code || !canCancelOrder(ord.status)) continue
    if (ord.price == null || !Number.isFinite(ord.price) || ord.price <= 0) continue
    out.push({
      id: `order-${ord.id}`,
      refId: ord.id,
      kind: 'order',
      price: ord.price,
      title: `${ord.side === 'sell' ? '卖挂' : '买挂'} ${ord.volume ?? ''}`.trim(),
      draggable: true,
      symbol: code,
    })
  }
  for (const rule of alertRules.value) {
    if (rule.symbol.toUpperCase() !== code || rule.status !== 'active') continue
    if (rule.targetPrice == null || !Number.isFinite(rule.targetPrice) || rule.targetPrice <= 0) continue
    out.push({
      id: `alert-${rule.id}`,
      refId: rule.id,
      kind: 'alert',
      price: rule.targetPrice,
      title: rule.note || '预警价',
      draggable: true,
      symbol: code,
    })
  }
  return out
})

/** 同色联动组十字线时间戳（来自同组其他图表；自身发起的不回声，unlinked 不同步）。 */
const externalCrosshairTime = computed<number | null>(() => {
  const g = linkGroup.value
  if (g === 'unlinked') return null
  if (symbolStore.groupCrosshairSource[g] === panelId.value) return null
  return symbolStore.getGroupCrosshair(g)
})

function onKlineCrosshair(t: number | string | null) {
  const g = linkGroup.value
  if (g === 'unlinked') return
  if (t == null) {
    panelLink.setCrosshair(null)
    return
  }
  let utcSec: number | null = null
  if (typeof t === 'number' && Number.isFinite(t)) {
    // lightweight-charts 分钟轴已经过 +8h 偏移（utils/time.ts chartTime），反解为真实 UTC 秒供任意周期对齐。
    utcSec = baseFreq.value === '1m' ? t - 8 * 3600 : t
  } else if (typeof t === 'string') {
    const dt = parseTime(t)
    if (dt) utcSec = Math.floor(dt.getTime() / 1000)
  }
  panelLink.setCrosshair(utcSec)
}

/* ---------- 画线与 plotConfig 本地/云端持久化 ---------- */

function readWorkspacePrefsCache(): Record<string, unknown> {
  try {
    const raw = localStorage.getItem(WORKSPACE_PREFS_LOCAL_KEY)
    if (!raw) return {}
    const parsed = JSON.parse(raw) as unknown
    return parsed && typeof parsed === 'object' ? (parsed as Record<string, unknown>) : {}
  } catch {
    return {}
  }
}

function patchWorkspacePrefsCache(patch: {
  klineDrawingsSymbol?: string
  klineDrawings?: KlineDrawing[]
  plotPreset?: PlotPresetKey
}) {
  try {
    const cur = readWorkspacePrefsCache()
    const next: Record<string, unknown> = {
      dock_layouts: cur.dock_layouts && typeof cur.dock_layouts === 'object' ? cur.dock_layouts : {},
      kline_drawings: cur.kline_drawings && typeof cur.kline_drawings === 'object' ? { ...(cur.kline_drawings as Record<string, unknown>) } : {},
      table_columns: cur.table_columns && typeof cur.table_columns === 'object' ? cur.table_columns : {},
      plot_configs: cur.plot_configs && typeof cur.plot_configs === 'object' ? { ...(cur.plot_configs as Record<string, unknown>) } : {},
    }
    if (patch.klineDrawingsSymbol && patch.klineDrawings) {
      ;(next.kline_drawings as Record<string, unknown>)[patch.klineDrawingsSymbol] = patch.klineDrawings
    }
    if (patch.plotPreset) {
      ;(next.plot_configs as Record<string, unknown>).marketPreset = patch.plotPreset
    }
    localStorage.setItem(WORKSPACE_PREFS_LOCAL_KEY, JSON.stringify(next))
    window.dispatchEvent(new CustomEvent('nt:workspace-prefs-dirty', { detail: { source: 'market-view' } }))
  } catch {
    /* localStorage 不可用时忽略 */
  }
}

function loadDrawingsFor(code: string): KlineDrawing[] {
  if (!code) return []
  const cache = readWorkspacePrefsCache()
  const map = cache.kline_drawings
  if (!map || typeof map !== 'object') return []
  const list = (map as Record<string, unknown>)[code]
  return Array.isArray(list) ? (list as KlineDrawing[]) : []
}

function onUpdateDrawings(next: KlineDrawing[]) {
  drawings.value = next
  const code = symbol.value.trim()
  if (code) {
    patchWorkspacePrefsCache({ klineDrawingsSymbol: code, klineDrawings: next })
  }
}

function onToggleKronos(visible: boolean) {
  kronosEnabled.value = visible
  kronosSeq += 1
  if (visible && symbol.value.trim()) {
    void loadKronosFor(symbol.value.trim())
  }
}

/** 拖拽止损/止盈/挂单/预警线松手后：严禁自动提交（autoExecute: false）！仅派发事件预填下单条或告警编辑表单。 */
function onAdjustPriceLine(payload: AdjustPriceLinePayload) {
  const code = (payload.symbol || symbol.value.trim()).toUpperCase()
  if (!code) return
  if (payload.kind === 'alert') {
    window.dispatchEvent(
      new CustomEvent('nt:prefill-alert', {
        detail: {
          id: payload.refId || payload.id,
          symbol: code,
          targetPrice: payload.newPrice,
          oldPrice: payload.oldPrice,
          title: payload.title,
          autoExecute: false,
        },
      }),
    )
    getWorkbench()?.openPanel('alert-rules', {
      symbol: code,
      targetPrice: payload.newPrice,
      alertId: payload.refId,
      autoExecute: false,
    })
    void toast.info('预警价已预填', `${code} 调整至 ${price(payload.newPrice, code)}，请确认保存`)
    return
  }

  const side: 'buy' | 'sell' | undefined =
    payload.kind === 'stop_loss' || payload.kind === 'take_profit' ? 'sell' : undefined
  window.dispatchEvent(
    new CustomEvent('nt:quick-price', {
      detail: { symbol: code, price: payload.newPrice, side, autoExecute: false },
    }),
  )
  window.dispatchEvent(
    new CustomEvent('nt:adjust-price-line', { detail: { ...payload, symbol: code, autoExecute: false } }),
  )
  getWorkbench()?.openPanel('trade-bar', {
    symbol: code,
    price: payload.newPrice,
    autoExecute: false,
    ...(side ? { side } : {}),
  })
  void toast.info('改价已预填试算', `${code} ${payload.title || '价格线'} → ${price(payload.newPrice, code)}（需人工确认）`)
}

function onWorkspacePrefsHydrated(ev: Event) {
  const detail = (ev as CustomEvent<Record<string, unknown>>).detail
  if (!detail || typeof detail !== 'object') return
  const code = symbol.value.trim()
  if (code) {
    drawings.value = loadDrawingsFor(code)
  }
  const plotCfg = detail.plot_configs
  if (plotCfg && typeof plotCfg === 'object') {
    const preset = (plotCfg as Record<string, unknown>).marketPreset
    if (preset === 'standard' || preset === 'swing' || preset === 'micro') {
      plotPreset.value = preset
    }
  }
}

/** 副图已迁入 NtKline 的 v5 pane；这里只保留"有没有有效指标"的判定（全空行不算有）。 */
const hasSubIndicators = computed(() =>
  indicators.value.some((point) => point.macd != null || point.dif != null || point.dea != null || point.rsi6 != null),
)

/** B2 关键价位（日线口径）。 */
const keyLevelGroups = computed(() => (levelsEnabled.value ? computeKeyLevels(rawBars.value) : null))
const keyLevelCounts = computed(() => ({
  hl: keyLevelGroups.value?.prevHL.length ?? 0,
  pivot: keyLevelGroups.value?.pivots.length ?? 0,
  gap: keyLevelGroups.value?.gaps.length ?? 0,
  round: keyLevelGroups.value?.round.length ?? 0,
}))
const keyLevels = computed<LevelLike[]>(() => {
  const g = keyLevelGroups.value
  if (!g) return []
  const out: LevelLike[] = []
  if (lvHL.value) out.push(...g.prevHL.map((l) => ({ ...l, color: PALETTE.warn })))
  if (lvPivot.value) out.push(...g.pivots.map((l) => ({ ...l, color: l.title === '枢轴P' ? PALETTE.accent : PALETTE.accent2 })))
  if (lvGap.value) out.push(...g.gaps.map((l) => ({ ...l, color: PALETTE.info })))
  if (lvRound.value) out.push(...g.round.map((l) => ({ ...l, color: PALETTE.text3 })))
  return out
})

const fillsCostOf = computed(() => withFillsCostLine(keyLevels.value, fills.value, symbol.value.trim()))
const klineLevels = computed<KlineLevel[]>(() => fillsCostOf.value.levels)
const klineCost = computed(() => fillsCostOf.value.cost)

const klineHintText = computed(() => {
  const parts = [
    chartMode.value === 'timeshare'
      ? '分时走势 + VWAP 均价线 + 集合竞价底色'
      : '支持动态主副图指标组合（MA/EMA/BOLL/VWAP/MACD/RSI/KDJ/量比/OFI/VPIN）与 Kronos 紫色概率扇形锥',
    '拖拽图上挂单/预警线松手仅预填试算，绝不自动下单',
    '多开行情面板可经页签左上角 4 色圆点同步标的与十字线',
  ]
  return parts.join('；')
})

/** 请求代际：旧的 load 结果不得覆盖新的。 */
let loadSeq = 0
let disposed = false
let contextVersion = 0
const refreshKey = () => JSON.stringify([symbol.value.trim(), freq.value, account.value, contextVersion])
const refreshes = createPageRefresh({ key: refreshKey, read: readPage, pushIntervalMs: 5000 })

/** 数据帧代际：全量重载即失效窗口内待合并的旧帧（REST 快照权威性高于增量帧）。 */
let frameEpoch = 0
function load() {
  frameEpoch += 1
  return refreshes.refresh()
}

interface KlineExposed {
  updateLast: (bar: Bar, factorPatch?: Record<string, number | null | undefined>) => boolean
  refit: () => void
}
const klineRef = ref<KlineExposed | null>(null)
const LIVE_CAP = 800
const RECONCILE_MS = 60_000
let reconcileTimer: ReturnType<typeof setInterval> | undefined

/** P2-9 重连缺口回填：全周期走 BarAggregator 增量更新 + updateLast，零全量克隆。 */
async function backfillGap(): Promise<boolean> {
  const code = symbol.value.trim()
  const rawList = rawBars.value
  const tail = rawList.length ? rawList[rawList.length - 1] : null
  const tailTimeRaw = lastRawBarTime || (tail?.time ? String(tail.time) : '')
  if (!code || !tailTimeRaw) return false
  const epoch = frameEpoch
  const freqAt = baseFreq.value
  const tailDay = chartTime(tailTimeRaw, '1d')
  const startAt = freqAt === '1d' && typeof tailDay === 'string' && tailDay ? tailDay : tailTimeRaw
  let fetched: Bar[]
  try {
    fetched = await getBars(code, freqAt, { start: startAt, limit: LIVE_CAP })
  } catch (err) {
    console.warn('[market] 缺口回填窗口请求失败，转整载兜底', err)
    return false
  }
  if (disposed) return true
  if (epoch !== frameEpoch) return load()
  if (code !== symbol.value.trim() || freqAt !== baseFreq.value) return false
  const merged = mergeGapRows(rawList, fetched, LIVE_CAP, freqAt === '1d' ? 'day' : 'ms')
  if (!merged.covered || merged.overflow) return false
  if (rawList.length && rawList[rawList.length - 1]?.time) {
    lastRawBarTime = String(rawList[rawList.length - 1]!.time)
  }
  for (const bar of merged.applied) {
    const res = aggregator.push(bar)
    if (res.action === 'reset') {
      viewBars.value = [...res.bars]
      vwapSeries.value = [...res.vwap]
      syncQuoteTail(res.bars)
    } else if ((res.action === 'append' || res.action === 'update') && res.bar) {
      klineRef.value?.updateLast(res.bar, res.vwapPoint ? { vwap: res.vwapPoint.value } : undefined)
      syncQuoteTail(res.bars)
    }
  }
  return true
}

type LiveBarRow = Bar & { symbol?: string; freq?: string }

function readPushBar(raw: unknown): LiveBarRow | null {
  if (!raw || typeof raw !== 'object') return null
  const record = raw as Record<string, unknown>
  const time = pick<string>(record, 'time', 'barTime', 'bar_time', 'timestamp', 'startTime', 'start_time')
  if (!time) return null
  return {
    time,
    open: num(pick(record, 'open')),
    high: num(pick(record, 'high')),
    low: num(pick(record, 'low')),
    close: num(pick(record, 'close')),
    volume: num(pick(record, 'volume')),
    amount: num(pick(record, 'amount')),
    symbol: pick<string>(record, 'symbol', 'stockCode', 'stock_code', 'code'),
    freq: pick<string>(record, 'freq'),
  }
}

function pushBarRows(data: Record<string, unknown>): LiveBarRow[] {
  const out: LiveBarRow[] = []
  const single = readPushBar(data.bar)
  if (single) out.push(single)
  if (Array.isArray(data.bars)) {
    data.bars.forEach((raw) => {
      const row = readPushBar(raw)
      if (row) out.push(row)
    })
  }
  if (!out.length && (data.open !== undefined || data.close !== undefined)) {
    const flat = readPushBar(data)
    if (flat) out.push(flat)
  }
  return out
}

/** 增量推送帧：全周期（ts/1m/5m/15m/30m/60m/1d/1w）原地聚合 + NtKline.updateLast()，零全量数组克隆。 */
function applyLiveBar(bar: Bar) {
  const rawList = rawBars.value
  if (!rawList.length) {
    void load()
    return
  }
  // 原地 O(1) 同步 rawBars 尾行（同时间/同日替换、新时间追加，不克隆数组），保证断线重连 backfillGap 的 mergeGapRows 衔接一致。
  const tail = rawList[rawList.length - 1]!
  if (baseFreq.value === '1d') {
    const curDay = chartTime(bar.time, '1d')
    const prevDay = chartTime(tail.time, '1d')
    if (typeof curDay === 'string' && typeof prevDay === 'string' && curDay && prevDay) {
      if (curDay < prevDay) return
      if (curDay === prevDay) rawList[rawList.length - 1] = bar
      else rawList.push(bar)
    } else if (String(bar.time) === String(tail.time)) {
      rawList[rawList.length - 1] = bar
    } else {
      rawList.push(bar)
    }
  } else {
    const curMs = Date.parse(String(bar.time))
    const prevMs = Date.parse(String(tail.time))
    if (Number.isFinite(curMs) && Number.isFinite(prevMs)) {
      if (curMs < prevMs) return
      if (curMs === prevMs) rawList[rawList.length - 1] = bar
      else rawList.push(bar)
    } else if (String(bar.time) === String(tail.time)) {
      rawList[rawList.length - 1] = bar
    } else {
      rawList.push(bar)
    }
  }
  if (rawList.length > LIVE_CAP) {
    void load()
    return
  }
  if (bar.time) lastRawBarTime = String(bar.time)
  const prevClose = quoteTail.value?.close ?? null
  const res = aggregator.push(bar)
  if (res.action === 'ignore' || !res.bar) return

  if (res.action === 'reset') {
    viewBars.value = [...res.bars]
    vwapSeries.value = [...res.vwap]
    syncQuoteTail(res.bars)
    void nextTick(() => klineRef.value?.refit())
  } else {
    if (res.bars.length > LIVE_CAP) {
      void load()
      return
    }
    klineRef.value?.updateLast(res.bar, res.vwapPoint ? { vwap: res.vwapPoint.value } : undefined)
    syncQuoteTail(res.bars)
  }

  if (prevClose != null && res.bar.close != null && res.bar.close !== prevClose) {
    quoteFlash.mark(symbol.value.trim(), res.bar.close > prevClose ? 'up' : 'down')
  }
}

function queueLiveBar(row: LiveBarRow, rowSymbol: string | undefined, rowFreq: string | undefined) {
  const epoch = frameEpoch
  const key = `market:kline:${panelId.value}:${rowSymbol ?? symbol.value.trim()}:${rowFreq ?? freq.value}:${String(row.time)}`
  dataFrame.schedule(key, () => {
    if (disposed || epoch !== frameEpoch) return
    applyLiveBar(row)
  })
}

async function reloadWithRefit(): Promise<boolean> {
  const ok = await load()
  if (ok) {
    await nextTick()
    klineRef.value?.refit()
  }
  return ok
}

function normalizeKronosPayload(raw: unknown): KronosForecast | null {
  if (!raw || typeof raw !== 'object') return null
  const rec = raw as RawRecord
  const pointsRaw = asList<RawRecord>(rec, 'points', 'fan', 'quantiles')
  const points = pointsRaw
    .map((pt, idx) => {
      const p10 = num(pick(pt, 'p10'))
      const p25 = num(pick(pt, 'p25'))
      const p50 = num(pick(pt, 'p50'))
      const p75 = num(pick(pt, 'p75'))
      const p90 = num(pick(pt, 'p90'))
      if (p10 == null || p25 == null || p50 == null || p75 == null || p90 == null) return null
      return {
        step: num(pick(pt, 'step')) ?? idx + 1,
        p10,
        p25,
        p50,
        p75,
        p90,
      }
    })
    .filter((pt): pt is NonNullable<typeof pt> => pt !== null)
  const upsideProb = num(pick(rec, 'upsideProb', 'upside_prob', 'kronos_up_prob'))
  const volatilityAmp = num(pick(rec, 'volatilityAmp', 'volatility_amp', 'kronos_vol_amp'))
  if (!points.length && upsideProb == null && volatilityAmp == null) return null
  return {
    points,
    upsideProb,
    volatilityAmp,
    samples: num(pick(rec, 'samples')) ?? 30,
    model: pick<string>(rec, 'model') || 'Kronos',
    anchorPrice: num(pick(rec, 'anchorPrice', 'anchor_price')),
  }
}

async function loadKronosFor(code: string) {
  const current = ++kronosSeq
  const version = contextVersion
  const isCurrent = () =>
    !disposed && version === contextVersion && current === kronosSeq && kronosEnabled.value && code === symbol.value.trim()
  kronosState.value = '读取中'
  try {
    const rows = await getFactors(code, 'close')
    if (!isCurrent()) return
    const first = rows.find((r) => r.symbol.toUpperCase() === code.toUpperCase())
    kronosForecast.value = first && !first.stale ? parseKronosCloseForecast(first.values) : null
    kronosState.value = first?.stale ? '预测已过期' : '暂无预测'
  } catch {
    if (!isCurrent()) return
    kronosForecast.value = null
    kronosState.value = '读取失败'
  }
}

async function loadBocpdIncidents(code: string): Promise<ChangePointMarker[]> {
  try {
    const data = await request('/api/notify/incidents', { query: { limit: 50 } })
    const items = asList<RawRecord>(data, 'items', 'incidents')
    const upper = code.toUpperCase()
    const out: ChangePointMarker[] = []
    for (const row of items) {
      const syms = asList<string>(row, 'affected_symbols', 'affectedSymbols').map((s) => String(s).toUpperCase())
      if (syms.length && !syms.includes(upper)) continue
      const prob = num(pick(row, 'bocpd_prob', 'bocpdProb'))
      const createdAt = pick<string>(row, 'created_at', 'createdAt')
      if (prob == null || !createdAt) continue
      out.push({
        id: pick<string>(row, 'incident_id', 'incidentId') || undefined,
        time: createdAt,
        probability: prob,
        label: 'BOCPD',
        severity: prob >= 0.8 ? 'danger' : 'warn',
      })
    }
    return out
  } catch {
    return []
  }
}

async function readPage(key: string): Promise<boolean> {
  const code = symbol.value.trim()
  if (!code) {
    error.value = '请输入证券代码，例如 600519.SH'
    return false
  }
  const seq = ++loadSeq
  const freqAt = freq.value
  const accountAt = account.value
  loading.value = true
  loaded.value = true
  error.value = ''
  const [barRes, indRes, newsRes, fillRes, alertRes, incidentRes, dailyRes] = await Promise.allSettled([
    getBars(code, apiFreqOf(freqAt), { limit: barFetchLimit(freqAt) }),
    freqAt === '1d' ? getIndicators(code) : Promise.resolve([]),
    timeline(code),
    listFills(accountAt),
    listAlertRules(),
    loadBocpdIncidents(code),
    freqAt === '1m' ? getBars(code, '1d', { limit: 5 }) : Promise.resolve([]),
  ])
  if (
    disposed ||
    key !== refreshKey() ||
    seq !== loadSeq ||
    code !== symbol.value.trim() ||
    freqAt !== freq.value ||
    accountAt !== account.value
  ) {
    return false
  }
  const fetchedBars = barRes.status === 'fulfilled' ? barRes.value : []
  dailyReference.value = dailyRes.status === 'fulfilled' ? dailyRes.value : []
  rawBars.value = fetchedBars
  lastRawBarTime = fetchedBars.length ? String(fetchedBars[fetchedBars.length - 1]!.time) : ''
  aggregator = createBarAggregator(freqAt)
  const seeded = aggregator.seed(fetchedBars)
  viewBars.value = seeded.bars
  vwapSeries.value = seeded.vwap
  syncQuoteTail(seeded.bars)

  indicators.value = indRes.status === 'fulfilled' ? indRes.value : []
  news.value = newsRes.status === 'fulfilled' ? newsRes.value.items : []
  fills.value = fillRes.status === 'fulfilled' ? fillRes.value : []
  alertRules.value = alertRes.status === 'fulfilled' ? alertRes.value : []
  changePoints.value = incidentRes.status === 'fulfilled' ? incidentRes.value : []
  drawings.value = loadDrawingsFor(code)

  newsReady.value = newsRes.status === 'fulfilled'
  fillsReady.value = fillRes.status === 'fulfilled'
  indicatorsReady.value = indRes.status === 'fulfilled'
  if (barRes.status === 'rejected') error.value = messageOf(barRes.reason)
  else if (!fetchedBars.length) error.value = ''
  loading.value = false

  if (kronosEnabled.value) {
    void loadKronosFor(code)
  }
  return barRes.status === 'fulfilled' && indRes.status === 'fulfilled'
}

function openIntel(item: IntelItem) {
  getWorkbench()?.openPanel('intel', { symbol: symbol.value.trim() || undefined, highlight: item.id || undefined })
}

watch(
  () => router.currentRoute.value.query.symbol,
  (value) => {
    if (panelId.value !== 'market' || typeof value !== 'string' || !value) return
    const code = normalizeCode(value)
    if (!code || code === symbol.value) return
    panelLink.broadcast(code)
    symbol.value = code
    void reloadWithRefit()
  },
)

watch(
  [symbol, freq, account],
  (next, before) => {
    contextVersion += 1
    rawBars.value = []
    dailyReference.value = []
    lastRawBarTime = ''
    aggregator = createBarAggregator(freq.value)
    viewBars.value = []
    vwapSeries.value = []
    quoteTail.value = null
    quotePrevClose.value = null
    indicators.value = []
    factorSeries.value = []
    news.value = []
    fills.value = []
    changePoints.value = []
    kronosForecast.value = null
    kronosState.value = '暂无预测'
    newsReady.value = false
    fillsReady.value = false
    indicatorsReady.value = false
    loading.value = false
    loaded.value = false
    flashSample.value = null
    measuring.value = false
    if (next[0] !== before[0] || next[1] !== before[1]) resubMarket()
    if (next[0] === before[0] && symbol.value.trim()) void reloadWithRefit()
  },
  { flush: 'sync' },
)

watch([freq, account, lvHL, lvPivot, lvGap, lvRound, plotPreset, kronosEnabled], () => {
  savePanelPrefs(PREFS_KEY, PREFS_ALLOW, {
    freq: freq.value,
    account: account.value,
    lvHL: lvHL.value ? '1' : '0',
    lvPivot: lvPivot.value ? '1' : '0',
    lvGap: lvGap.value ? '1' : '0',
    lvRound: lvRound.value ? '1' : '0',
    plotPreset: plotPreset.value,
    kronos: kronosEnabled.value ? '1' : '0',
  })
})

watch(plotPreset, (next) => {
  patchWorkspacePrefsCache({ plotPreset: next })
})

let offPush: (() => void) | undefined
let unsubscribe: (() => void) | undefined
let offResync: (() => void) | undefined
let offPanelParams: (() => void) | undefined

function resubMarket() {
  unsubscribe?.()
  const code = symbol.value.trim()
  unsubscribe = code ? subscribe('market', { symbol: code, freq: baseFreq.value }) : subscribe('market')
}

function bindPanelParams(id: string) {
  offPanelParams?.()
  offPanelParams = onPanelParams(id, (params) => {
    const code = typeof params.symbol === 'string' ? normalizeCode(params.symbol) : ''
    if (!code) return
    panelLink.broadcast(code)
    symbol.value = code
    void reloadWithRefit()
  })
}

function syncPanelIdFromDom(isInitial = false) {
  const host = pageEl.value?.closest<HTMLElement>('[data-nt-panel-id]')
  const detected = host?.dataset.ntPanelId?.trim()
  if (!detected || detected === panelId.value) return
  panelId.value = detected
  if (isInitial) return
  const staged = consumePanelParams(detected)
  if (staged && typeof staged.symbol === 'string') {
    const code = normalizeCode(staged.symbol)
    if (code) {
      panelLink.broadcast(code)
      symbol.value = code
      void reloadWithRefit()
    }
  }
  bindPanelParams(detected)
}

function onPanelIdAssigned() {
  syncPanelIdFromDom(false)
}

function applyManualSymbol() {
  const next = normalizeCode(symbol.value)
  if (next && next !== symbol.value.trim()) symbol.value = next
  if (next) panelLink.broadcast(next)
  void reloadWithRefit()
}

function focusSymbolInput() {
  const input = symbolInputHost.value?.querySelector('input')
  if (input) {
    input.focus()
    input.select()
  }
}

function retryLoadBars() {
  if (!symbol.value.trim()) {
    focusSymbolInput()
    return
  }
  applyManualSymbol()
}

const currentFreqLabel = computed(() => freqOptions.find((o) => o.value === freq.value)?.label ?? freq.value)

/** 跟随所属 FDC3 联动组（global / red / blue / green / purple）的标的切换；带 isSelfEcho 回声抑制（forceSelfRefetch: false）。 */
watch(
  [linkGroup, linkedSymbol],
  ([group, next]) => {
    if (group === 'unlinked' || !next || panelLink.isSelfEcho.value) return
    if (next !== symbol.value.trim()) {
      symbol.value = next
      void reloadWithRefit()
    }
  },
  { flush: 'sync' },
)

const snapshot = ref<MarketSnapshotMeta | null>(null)

const freshAt = computed<number | null>(() => {
  const asOf = snapshot.value ? snapshot.value.asOf || snapshot.value.as_of : undefined
  if (asOf) {
    const t = Date.parse(String(asOf))
    if (Number.isFinite(t)) return t
  }
  const tail = quoteTail.value
  if (tail?.time) {
    const t = Date.parse(String(tail.time))
    if (Number.isFinite(t)) return t
  }
  return null
})
const freshCut = computed(() => !isLive())
const freshStaleMs = computed(() => (baseFreq.value === '1d' ? 30 * 3600 * 1000 : 120 * 1000))

const snapshotLine = computed(() => {
  const meta = snapshot.value
  if (!meta) return ''
  const asOf = meta.asOf || meta.as_of
  const parts: string[] = []
  parts.push(`快照 ${asOf ? clock(asOf) : '时间未返回'}`)
  if (meta.stale) parts.push('已过期')
  if (meta.source) parts.push(`源 ${meta.source}`)
  const count = Number(meta.count)
  if (Number.isFinite(count) && count > 0) parts.push(`${count} 只`)
  const latency = Number(meta.latencyMs ?? meta.latency_ms)
  if (Number.isFinite(latency) && latency > 0) parts.push(`采集 ${Math.round(latency)}ms`)
  const seq = Number(meta.seq)
  if (Number.isFinite(seq) && seq > 0) parts.push(`#${seq}`)
  return parts.join(' · ')
})

function onPushMessage(msg: WsPushMessage) {
  if (!msg.data || typeof msg.data !== 'object') return
  const data = msg.data as Record<string, unknown>
  const code = symbol.value.trim()

  // 实时 BOCPD 变点告警透传到 K 线变点竖线
  if (msg.topic === 'alert' && code) {
    const sym = pick<string>(data, 'symbol', 'stock_code')
    const prob = num(pick(data, 'bocpd_prob', 'bocpdProb'))
    if (prob != null && (!sym || sym.toUpperCase() === code.toUpperCase())) {
      const at = pick<string>(data, 'created_at', 'time', 'ts') || new Date().toISOString()
      changePoints.value = [
        ...changePoints.value,
        { time: at, probability: prob, label: 'BOCPD', severity: prob >= 0.8 ? 'danger' : 'warn' },
      ]
    }
    return
  }

  if (msg.topic !== 'market') return

  // 实时 Kronos 概率扇形锥推送支持
  if (code && (data.kronos || data.quantiles || data.p50 !== undefined)) {
    const sym = pick<string>(data, 'symbol', 'stock_code', 'code')
    if (!sym || sym.toUpperCase() === code.toUpperCase()) {
      const parsed = normalizeKronosPayload(data.kronos ?? data)
      if (parsed) {
        kronosSeq += 1
        kronosForecast.value = parsed
      }
    }
  }

  // 实时 OFI / VPIN 微结构因子点透传
  if (code && (data.ofi !== undefined || data.vpin !== undefined)) {
    const sym = pick<string>(data, 'symbol', 'stock_code', 'code')
    const at = pick<string>(data, 'time', 'ts', 'timestamp')
    if ((!sym || sym.toUpperCase() === code.toUpperCase()) && at) {
      const ofi = num(data.ofi)
      const vpin = num(data.vpin)
      if (ofi != null || vpin != null) {
        factorSeries.value = [...factorSeries.value.slice(-400), { time: at, values: { ofi, vpin } }]
      }
    }
  }

  const rows = pushBarRows(data)
  if (!rows.length) {
    snapshot.value = data as unknown as MarketSnapshotMeta
    return
  }
  if (!code) return
  rows.forEach((row) => {
    const rawRowSymbol = row.symbol ?? pick<string>(data, 'symbol', 'stockCode', 'stock_code', 'code')
    const hasRowSymbol = rawRowSymbol != null && rawRowSymbol.trim() !== ''
    const normRowSymbol = hasRowSymbol ? normalizeCode(rawRowSymbol) : null
    const rowFreq = row.freq ?? pick<string>(data, 'freq')
    if (hasRowSymbol && normRowSymbol !== code) return
    if (rowFreq != null && rowFreq !== baseFreq.value) return
    queueLiveBar(row, normRowSymbol ?? undefined, rowFreq)
  })
}

function onVisible() {
  if (!document.hidden && symbol.value.trim()) void load()
}

onMounted(() => {
  syncPanelIdFromDom(true)
  bindPanelParams(panelId.value)
  window.addEventListener('nt:panel-id-assigned', onPanelIdAssigned)
  window.addEventListener('nt:workspace-prefs-hydrated', onWorkspacePrefsHydrated)

  const staged = consumePanelParams(panelId.value)
  const fromStaged = typeof staged?.symbol === 'string' ? normalizeCode(staged.symbol) : ''
  const fromQuery =
    panelId.value === 'market' && typeof router.currentRoute.value.query.symbol === 'string'
      ? normalizeCode(router.currentRoute.value.query.symbol)
      : ''
  const initialCode = fromStaged || fromQuery
  if (initialCode) {
    symbol.value = initialCode
    panelLink.broadcast(initialCode)
  } else if (linkedSymbol.value) {
    symbol.value = linkedSymbol.value
  } else if (symbolStore.code) {
    symbol.value = symbolStore.code
  }

  if (symbol.value) void load()
  offResync = onResync(['market'], async () => {
    if (!symbol.value.trim()) return
    const key = refreshKey()
    const ready = (await backfillGap()) || (await load())
    if (!disposed && key === refreshKey() && !ready) throw new Error('行情图表尚未恢复')
  })
  resubMarket()
  offPush = onPush(onPushMessage)
  document.addEventListener('visibilitychange', onVisible)
  reconcileTimer = setInterval(() => {
    if (disposed || document.hidden || !isLive() || !symbol.value.trim()) return
    void load()
  }, RECONCILE_MS)
})

onBeforeUnmount(() => {
  disposed = true
  contextVersion += 1
  refreshes.dispose()
  if (reconcileTimer !== undefined) clearInterval(reconcileTimer)
  offPush?.()
  unsubscribe?.()
  offPanelParams?.()
  offResync?.()
  offFlash()
  window.removeEventListener('nt:panel-id-assigned', onPanelIdAssigned)
  window.removeEventListener('nt:workspace-prefs-hydrated', onWorkspacePrefsHydrated)
  document.removeEventListener('visibilitychange', onVisible)
})
</script>

<template>
  <div ref="pageEl" class="nt-page market-page">
    <header class="market-head">
      <div class="market-head__left">
        <h1 class="market-head__title">行情</h1>
        <NtHint :text="klineHintText" placement="bottom" />
        <span v-if="snapshotLine" class="snap-line">{{ snapshotLine }}</span>
      </div>
      <div class="market-head__right">
        <button
          type="button"
          class="news-toggle-btn"
          :class="{ 'is-active': newsOpen }"
          :aria-expanded="newsOpen"
          aria-controls="market-news-sidebar"
          @click="newsOpen = !newsOpen"
        >
          <span>{{ newsOpen ? '收起消息' : '消息' }}</span>
          <span class="news-toggle-btn__cnt mono">{{ newsReady ? news.length : '—' }}</span>
        </button>
        <NtFreshness label="行情" :at="freshAt" :cut="freshCut" :stale-after-ms="freshStaleMs" />
      </div>
    </header>

    <NtIndexStrip />

    <form class="market-toolbar" @submit.prevent="applyManualSymbol">
      <label ref="symbolInputHost" class="market-toolbar__sym">
        <span class="market-toolbar__label">代码</span>
        <NtInput v-model="symbol" placeholder="600519.SH" mono />
      </label>
      <NtSelect v-model="freq" label="周期" :options="freqOptions" />
      <NtSelect v-model="plotPreset" label="指标" :options="plotPresetOptions" />
      <NtSelect v-model="account" label="账户" :options="accountOptions" />

      <div v-if="levelsEnabled && rawBars.length" class="lv-chips" role="group" aria-label="关键价位叠加">
        <button type="button" class="lv-chip" :class="{ on: lvHL }" :aria-pressed="lvHL" @click="lvHL = !lvHL">
          <i class="lv-dot lv-dot--hl" aria-hidden="true" />前高低({{ keyLevelCounts.hl }})
        </button>
        <button type="button" class="lv-chip" :class="{ on: lvPivot }" :aria-pressed="lvPivot" @click="lvPivot = !lvPivot">
          <i class="lv-dot lv-dot--pivot" aria-hidden="true" />枢轴({{ keyLevelCounts.pivot }})
        </button>
        <button type="button" class="lv-chip" :class="{ on: lvGap }" :aria-pressed="lvGap" @click="lvGap = !lvGap">
          <i class="lv-dot lv-dot--gap" aria-hidden="true" />缺口({{ keyLevelCounts.gap }})
        </button>
        <button type="button" class="lv-chip" :class="{ on: lvRound }" :aria-pressed="lvRound" @click="lvRound = !lvRound">
          <i class="lv-dot lv-dot--round" aria-hidden="true" />关口({{ keyLevelCounts.round }})
        </button>
      </div>

      <div class="market-toolbar__actions">
        <NtButton variant="primary" size="sm" :loading="loading" @click="applyManualSymbol">读取</NtButton>
        <NtButton
          v-if="can('trading')"
          size="sm"
          :disabled="!symbol.trim()"
          @click="getWorkbench()?.openPanel('trade-bar', { symbol: symbol.trim() })"
        >
          去下单
        </NtButton>
        <NtButton
          size="sm"
          :variant="measuring ? 'primary' : 'ghost'"
          :disabled="!rawBars.length"
          title="在图上按住拖动框选区间，统计涨跌与振幅；Esc 退出"
          @click="measuring = !measuring"
        >
          测量
        </NtButton>
      </div>
    </form>

    <NtErrorGuide v-if="error && rawBars.length" :error="error" />

    <div v-if="quote" class="quote-strip">
      <SymbolName :code="symbol.trim()" mode="stacked" />
      <span class="q-item">最近{{ currentFreqLabel }}</span>
      <span class="q-last" :class="[pnlClass(quote.change), qFlashClass]">{{ price(quote.last, symbol.trim()) }}</span>
      <span class="q-chg" :class="pnlClass(quote.change)" title="涨跌与振幅均以上一根 K 线收盘价为基准">
        较上根收盘
        {{ quote.change != null ? (quote.change >= 0 ? '+' : '') + quote.change.toFixed(2) : '—' }}
        {{ quote.changePct != null ? (quote.changePct >= 0 ? '+' : '') + quote.changePct.toFixed(2) + '%' : '' }}
      </span>
      <span class="q-item">开 {{ price(quote.open, symbol.trim()) }}</span>
      <span class="q-item">高 {{ price(quote.high, symbol.trim()) }}</span>
      <span class="q-item">低 {{ price(quote.low, symbol.trim()) }}</span>
      <span class="q-item">振幅 {{ quote.amplitude != null ? quote.amplitude.toFixed(2) + '%' : '—' }}</span>
      <span class="q-item">量 {{ compactAmount(quote.volume) }}</span>
      <span class="q-item">额 {{ compactAmount(quote.amount) }}</span>
      <span class="q-item q-time">{{ clock(quote.time) }}</span>
    </div>

    <div v-if="volumeCheck" class="volume-check" data-testid="volume-check">
      <span>{{ volumeCheck.day }} · {{ volumeCheck.count }}/240 根</span>
      <span>分钟合计 {{ volumeCheck.volumeText }}</span>
      <span>日线 {{ volumeCheck.dailyText }}</span>
      <strong :class="{ 'volume-check__warn': volumeCheck.warning }">{{ volumeCheck.message }}</strong>
    </div>

    <div class="market-body" :class="{ 'has-news': newsOpen }">
      <aside v-if="newsOpen" id="market-news-sidebar" class="nt-panel news">
        <div class="panel-bar">
          <div class="panel-bar__left">
            <h2 class="panel-bar__title">消息</h2>
            <span class="panel-bar__count">{{ newsReady ? news.length : '—' }}</span>
          </div>
          <button
            type="button"
            class="panel-bar__close"
            aria-label="收起消息侧栏"
            title="收起消息侧栏"
            @click="newsOpen = false"
          >
            ×
          </button>
        </div>
        <p v-if="!news.length" class="nt-empty">
          {{ newsReady ? '本次查询没有相关消息。' : loaded ? '消息未返回，不能判断有无相关消息。' : '读取证券后查看相关消息。' }}
        </p>
        <ul v-else>
          <IntelRow v-for="item in news" :key="item.id || item.time + item.title" :item="item" clickable @open="openIntel" />
        </ul>
      </aside>

      <section class="nt-panel kline-panel">
        <div class="kline-frame">
          <NtKline
            ref="klineRef"
            :bars="viewBars"
            :indicators="indicators"
            :factors="factorSeries"
            :plot-config="activePlotConfig"
            :markers="fillMarkers"
            :event-markers="eventMarkers"
            :change-points="changePoints"
            :divergence-bands="divergenceBands"
            :levels="klineLevels"
            :interactive-lines="interactiveLines"
            :drawings="drawings"
            :cost="klineCost"
            :kronos="kronosForecast"
            :kronos-enabled="kronosEnabled"
            :kronos-state="kronosState"
            :crosshair-time="externalCrosshairTime"
            :watermark="viewBars.length ? symbol.trim() : ''"
            :symbol="symbol.trim()"
            :freq="freq"
            :mode="chartMode"
            :vwap="vwapSeries"
            :measure="measuring"
            height="100%"
            @crosshair="onKlineCrosshair"
            @adjust-price-line="onAdjustPriceLine"
            @update:drawings="onUpdateDrawings"
            @toggle-kronos="onToggleKronos"
          >
            <template #empty>
              <div class="kline-empty-card" role="status" aria-live="polite">
                <div class="kline-empty-card__head">
                  <span class="kline-empty-card__sym mono">{{ symbol.trim() || '未选标的' }} · {{ currentFreqLabel }}</span>
                  <span class="kline-empty-card__pill" :class="{ 'is-error': Boolean(error) }">
                    {{ loading ? '读取中' : error ? '离线 / 无行情' : '暂无行情' }}
                  </span>
                </div>
                <p class="kline-empty-card__title">暂无 K 线数据 · 点击重试或切换标的</p>
                <p v-if="error" class="kline-empty-card__err" role="alert">{{ error }}</p>
                <div class="kline-empty-card__actions">
                  <NtButton variant="primary" size="sm" :loading="loading" @click="retryLoadBars">重试读取</NtButton>
                  <NtButton size="sm" @click="focusSymbolInput">切换标的</NtButton>
                  <NtButton size="sm" variant="ghost" @click="getWorkbench()?.openPanel('datasource-health')">数据源</NtButton>
                </div>
              </div>
            </template>
          </NtKline>
        </div>
        <p v-if="loaded && !loading && rawBars.length && !fillsReady" class="nt-note">成交明细未返回，图上的买卖标记尚不完整。</p>
        <p v-if="freq === '1d' && loaded && !loading && rawBars.length && !indicatorsReady" class="nt-empty">指标未返回。</p>
        <p
          v-else-if="freq === '1d' && loaded && !loading && rawBars.length && !hasSubIndicators && plotPreset === 'standard'"
          class="nt-empty"
        >
          副图指标（MACD/RSI）未返回。
        </p>
      </section>
    </div>
  </div>
</template>

<style scoped>
.market-page {
  container-type: inline-size;
  min-width: 0;
  gap: var(--nt-sp-2);
}

.market-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--nt-sp-2);
  height: 36px;
  min-height: 32px;
  max-height: 40px;
}

.market-head__left {
  display: inline-flex;
  align-items: center;
  gap: var(--nt-sp-2);
  min-width: 0;
}

.market-head__right {
  display: inline-flex;
  align-items: center;
  gap: var(--nt-sp-2);
  flex-shrink: 0;
}

.news-toggle-btn {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  height: 26px;
  padding: 0 10px;
  border-radius: var(--nt-radius-pill);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-bg-2);
  color: var(--nt-text-2);
  font-size: var(--nt-fs-caption);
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

.news-toggle-btn:hover {
  background: var(--nt-bg-3);
  border-color: var(--nt-border-2);
  color: var(--nt-text-1);
}

.news-toggle-btn.is-active {
  background: var(--nt-accent-soft);
  border-color: var(--nt-accent-border);
  color: var(--nt-text-0);
}

.news-toggle-btn:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.news-toggle-btn__cnt {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.news-toggle-btn.is-active .news-toggle-btn__cnt {
  color: var(--nt-accent);
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

.market-head__title {
  margin: 0;
  font-size: var(--nt-fs-panel);
  line-height: 1.35;
  font-weight: 600;
  color: var(--nt-text-0);
  white-space: nowrap;
}

.snap-line {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

/* 单行内联工具栏（AGENTS §6 #19）：flex-wrap: nowrap，按钮不折行 */
.market-toolbar {
  display: flex;
  align-items: center;
  flex-wrap: nowrap;
  gap: var(--nt-sp-2);
  min-width: 0;
}

.market-toolbar :deep(.nt-select) {
  flex-shrink: 0;
  white-space: nowrap;
  min-width: max-content;
}

@container (max-width: 1080px) {
  .market-toolbar,
  .market-toolbar .lv-chips {
    flex-wrap: wrap;
    max-width: 100%;
  }
  .market-toolbar :deep(.nt-select) {
    flex-grow: 1;
  }
}

@container (max-width: 560px) {
  .market-toolbar__sym {
    flex: 1 0 100%;
  }
  .market-toolbar__sym :deep(.nt-input) {
    flex: 1;
  }
  .market-toolbar .market-toolbar__actions {
    flex-wrap: wrap;
    max-width: 100%;
  }
}

.market-toolbar__sym {
  display: inline-flex;
  align-items: center;
  gap: var(--nt-sp-1);
  width: 148px;
  flex-shrink: 0;
}

.market-toolbar__label {
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
  white-space: nowrap;
}

.market-toolbar__actions {
  display: inline-flex;
  align-items: center;
  gap: var(--nt-sp-2);
  margin-left: auto;
  flex-shrink: 0;
}

.market-toolbar__actions :deep(.nt-btn) {
  white-space: nowrap;
  flex-shrink: 0;
}

.quote-strip {
  display: flex;
  flex-wrap: nowrap;
  gap: var(--nt-sp-3);
  align-items: baseline;
  padding: var(--nt-sp-2) var(--nt-sp-3);
  margin-bottom: var(--nt-sp-3);
  background: var(--nt-data-bg);
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-m);
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  font-size: var(--nt-fs-body);
  overflow-x: auto;
  scrollbar-width: none;
}

.quote-strip::-webkit-scrollbar {
  display: none;
}

.volume-check {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--nt-sp-1) var(--nt-sp-4);
  margin: 0 var(--nt-sp-3) var(--nt-sp-3);
  font-variant-numeric: tabular-nums;
  font-size: var(--nt-fs-body);
  color: var(--nt-text-2);
}

.volume-check__warn {
  color: var(--nt-warn);
}

.q-last {
  padding: 0 4px;
  margin: 0 -4px;
  border-radius: var(--nt-radius-s);
  font-size: var(--nt-fs-num-lg);
  font-weight: 700;
  white-space: nowrap;
}

.q-flash--up {
  animation: q-flash-up 0.3s ease-out;
}

.q-flash--down {
  animation: q-flash-down 0.3s ease-out;
}

@keyframes q-flash-up {
  0% {
    background: color-mix(in srgb, var(--nt-up) 32%, transparent);
  }
  100% {
    background: transparent;
  }
}

@keyframes q-flash-down {
  0% {
    background: color-mix(in srgb, var(--nt-down) 32%, transparent);
  }
  100% {
    background: transparent;
  }
}

.q-chg {
  font-weight: 600;
  white-space: nowrap;
}

.q-item {
  color: var(--nt-text-2);
  white-space: nowrap;
}

.lv-chips {
  display: inline-flex;
  flex-wrap: nowrap;
  gap: var(--nt-sp-1);
  align-items: center;
  flex-shrink: 0;
}

.lv-chip {
  display: inline-flex;
  align-items: center;
  gap: var(--nt-sp-1);
  height: 28px;
  padding: 0 var(--nt-sp-2);
  font-size: var(--nt-fs-micro);
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  font-weight: 500;
  color: var(--nt-text-3);
  background: transparent;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-pill);
  white-space: nowrap;
  flex-shrink: 0;
  cursor: pointer;
  transition:
    color var(--nt-dur-1) var(--nt-ease),
    border-color var(--nt-dur-1) var(--nt-ease),
    background var(--nt-dur-1) var(--nt-ease);
}

.lv-chip:hover {
  color: var(--nt-text-1);
  border-color: var(--nt-border-2);
}

.lv-chip.on {
  color: var(--nt-text-1);
  background: var(--nt-bg-2);
  border-color: var(--nt-border-2);
}

.lv-chip:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.lv-dot {
  width: 6px;
  height: 6px;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-text-3);
  opacity: 0.35;
}

.lv-chip.on .lv-dot {
  opacity: 1;
}

.lv-dot--hl {
  background: var(--nt-warn);
}

.lv-dot--pivot {
  background: var(--nt-accent);
}

.lv-dot--gap {
  background: var(--nt-link-2);
}

.lv-dot--round {
  background: var(--nt-text-3);
}

.q-time {
  margin-left: auto;
  color: var(--nt-text-3);
  font-size: var(--nt-fs-micro);
}

/* 主画布默认 100% 满宽给 K 线；展开左侧「消息」边栏后切换双栏 */
.market-body {
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  gap: 12px;
  min-width: 0;
}

@container (min-width: 760px) {
  .market-body.has-news {
    grid-template-columns: minmax(220px, 280px) minmax(0, 1fr);
  }
}

.panel-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--nt-sp-2);
  height: 32px;
  padding-bottom: var(--nt-sp-2);
  border-bottom: 1px solid var(--nt-border-0);
}

.panel-bar__left {
  display: inline-flex;
  align-items: baseline;
  gap: 6px;
}

.panel-bar__title {
  margin: 0;
  font-size: var(--nt-fs-panel);
  line-height: 1.35;
  font-weight: 600;
  color: var(--nt-text-1);
}

.panel-bar__count {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.panel-bar__close {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 22px;
  height: 22px;
  padding: 0;
  border: 1px solid transparent;
  border-radius: var(--nt-radius-s);
  background: transparent;
  color: var(--nt-text-3);
  font-size: var(--nt-fs-panel);
  line-height: 1;
  cursor: pointer;
}

.panel-bar__close:hover {
  color: var(--nt-text-1);
  background: var(--nt-bg-2);
  border-color: var(--nt-border-1);
}

.panel-bar__close:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.kline-panel {
  display: flex;
  flex-direction: column;
  min-width: 0;
  min-height: 0;
}

.kline-frame {
  height: 520px;
  min-height: 360px;
  width: 100%;
}

.kline-empty-card {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 10px;
  max-width: 380px;
  width: 100%;
  padding: 16px 20px;
  border-radius: var(--nt-radius-l);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-bg-1);
  box-shadow: var(--nt-shadow-depth);
  text-align: center;
}

.kline-empty-card__head {
  display: inline-flex;
  align-items: center;
  gap: 8px;
}

.kline-empty-card__sym {
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  color: var(--nt-text-2);
}

.kline-empty-card__pill {
  display: inline-flex;
  align-items: center;
  height: 18px;
  padding: 0 8px;
  border-radius: var(--nt-radius-pill);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-bg-2);
  color: var(--nt-text-3);
  font-size: var(--nt-fs-micro);
  white-space: nowrap;
}

.kline-empty-card__pill.is-error {
  border-color: color-mix(in srgb, var(--nt-warn) 45%, var(--nt-border-1));
  background: var(--nt-warn-soft);
  color: var(--nt-warn);
}

.kline-empty-card__title {
  margin: 0;
  font-size: var(--nt-fs-body);
  font-weight: 600;
  color: var(--nt-text-1);
  line-height: 1.45;
}

.kline-empty-card__err {
  margin: 0;
  max-width: 100%;
  font-size: var(--nt-fs-micro);
  color: var(--nt-danger);
  line-height: 1.4;
  word-break: break-word;
}

.kline-empty-card__actions {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex-wrap: wrap;
  gap: 8px;
  margin-top: 2px;
}

.news ul {
  list-style: none;
  margin: var(--nt-sp-2) 0 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: var(--nt-sp-2);
  max-height: 180px;
  overflow: auto;
}

@container (min-width: 760px) {
  .news ul {
    max-height: 640px;
  }
}

.link {
  border: none;
  background: transparent;
  color: var(--nt-accent);
  font: inherit;
  cursor: pointer;
  padding: 0 4px;
}

.link:hover {
  text-decoration: underline;
}

.link:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}
</style>
