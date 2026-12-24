<script lang="ts">
export type DeckChartFreq = 'ts' | '1m' | '5m' | '15m' | '30m' | '60m' | '1d'

/** 统一 BOCPD 变点告警阈值（主图竖线标记与子栏遥测胶囊同源，杜绝漂移）。 */
export const BOCPD_WARN_THRESHOLD = 0.5
export const BOCPD_DANGER_THRESHOLD = 0.7

/** 09:15–10:00 开盘竞价与早盘主升窗口默认切分时（ts），其余时段默认 5m。 */
export function defaultDeckChartFreq(nowMs: number): DeckChartFreq {
  const parts = shanghaiParts(nowMs)
  if (!parts) return '5m'
  const mins = parts.hour * 60 + parts.minute
  if (mins >= 9 * 60 + 15 && mins < 10 * 60) return 'ts'
  return '5m'
}
</script>

<script setup lang="ts">
/**
 * 作战中枢 · 中央主图区（DeckChartWorkspace · 嵌入交互式 <NtKline>）：
 * - 34px 单行图头：[分时 | 5m | 日K | 更多▾(1m/15m/30m/60m)] + F10 / 智脑 / 全图快捷入口；
 * - 28px 紧凑遥测子栏（.nt-card-subbar）：Kronos 概率锥（缺失显 muted「Kronos —」，绝不伪造 0）+ OFI/VPIN + 统一阈值 BOCPD + 诚实筹码带/可视区量分布开关；
 * - 组件级持有 BarAggregator 接入定向收窄 WS market 推送 -> NtKline.updateLast() 实时增量刷新 + 盘中 30s 兜底刷新；
 * - 严格区分三类图上拖拽语义（全部 autoExecute: false）：入场线保留 signalContext + 区间外警告；挂单线开撤改预览；止损/止盈线预填可卖股数或标注「T+1 次日生效」ExitRule 预览；
 * - 限制最多 1 个副图，1440×900 下保持 ≥340px 画布净高。
 */
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import type { SymbolMicrostructureReport } from '@/api/deep'
import {
  getBars,
  getChipDistribution,
  getFactors,
  getIndicators,
  type Bar,
  type ChipDistribution,
  type MarketIndicator,
  type QuoteView,
} from '@/api/market'
import type { Position } from '@/api/trade'
import SymbolName from '@/display/SymbolName.vue'
import { useTradeStore } from '@/stores/trade'
import NtBadge from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtHint from '@/ui/NtHint.vue'
import {
  apiFreqOf,
  barFetchLimit,
  createBarAggregator,
  type BarAggregator,
  type VwapPoint,
} from '@/utils/bar-resample'
import { canCancelOrder, num, pick, pnlClass, ppText, price, sideLabel, type RawRecord } from '@/utils/format'
import { withOfflineSettlement } from '@/utils/offline-guard'
import { serverNow } from '@/utils/server-clock'
import { inSession, shanghaiParts } from '@/utils/time'
import type { DeskTicket } from '@/view/decision-desk'
import type { SignalDraftContext } from '@/view/trade-draft'
import { parseKronosFactorPoints } from '@/viz/kline/kronos-fan'
import { DEFAULT_PLOT_CONFIG, type PlotConfig } from '@/viz/kline/plot-config'
import NtKline, {
  type AdjustPriceLinePayload,
  type ChangePointMarker,
  type DivergenceBand,
  type InteractivePriceLine,
  type KlineChipBands,
  type KronosForecast,
} from '@/viz/NtKline.vue'
import { onPush, subscribe, type WsPushMessage } from '@/ws/hub'

const PRIMARY_FREQS: readonly { value: DeckChartFreq; label: string }[] = [
  { value: 'ts', label: '分时' },
  { value: '5m', label: '5m' },
  { value: '1d', label: '日K' },
] as const

const EXTRA_FREQS: readonly { value: DeckChartFreq; label: string }[] = [
  { value: '1m', label: '1m' },
  { value: '15m', label: '15m' },
  { value: '30m', label: '30m' },
  { value: '60m', label: '60m' },
] as const

/** 最多保留 1 个副图（MACD 仅在日 K 有指标时显现），保障主图画布 ≥340px。 */
const DECK_PLOT_CONFIG: PlotConfig = {
  mainPlot: DEFAULT_PLOT_CONFIG.mainPlot,
  subplots: {
    macd: {
      ...DEFAULT_PLOT_CONFIG.subplots!.macd!,
      stretchFactor: 0.22,
      visible: true,
    },
    rsi: {
      ...DEFAULT_PLOT_CONFIG.subplots!.rsi!,
      visible: false,
    },
  },
}

const INTRADAY_FALLBACK_MS = 30_000
const WS_STALE_FALLBACK_MS = 25_000

const props = withDefaults(
  defineProps<{
    symbol: string
    quote: QuoteView | null
    ticket: DeskTicket | null
    position: Position | null
    microstructure: SymbolMicrostructureReport | null
    microstructureOffline?: boolean
    offline?: boolean
  }>(),
  {
    microstructureOffline: false,
    offline: false,
  },
)

const emit = defineEmits<{
  (e: 'open-f10', symbol: string): void
  (e: 'open-ai'): void
  (e: 'open-full-chart', symbol: string): void
}>()

const tradeStore = useTradeStore()

const klineRef = ref<InstanceType<typeof NtKline> | null>(null)
const moreMenuOpen = ref(false)
const moreMenuRef = ref<HTMLElement | null>(null)

const chartFreq = ref<DeckChartFreq>(defaultDeckChartFreq(serverNow()))
const kronosEnabled = ref(true)
const showChipOverlay = ref(false)
const chipDist = ref<ChipDistribution | null>(null)
const chipLoading = ref(false)

const bars = ref<Bar[]>([])
const vwap = ref<VwapPoint[]>([])
const indicators = ref<MarketIndicator[]>([])
const kronosForecast = ref<KronosForecast | null>(null)
const liveTickPrice = ref<number | null>(null)
const chartLoading = ref(false)
const chartOffline = ref(false)
const chartReason = ref('')

/** 组件级持久增量聚合器：WS market 推送帧原地聚合并喂给 NtKline.updateLast()，彻底消除日内冻结。 */
let aggregator: BarAggregator = createBarAggregator(chartFreq.value)
let loadSeq = 0
let chipSeq = 0
let disposed = false
let activeController: AbortController | null = null
let chipController: AbortController | null = null
let unsubMarket: (() => void) | null = null
let unsubPush: (() => void) | null = null
let fallbackTimer: ReturnType<typeof setInterval> | null = null
let lastWsTickAt = 0

const isChartOffline = computed(() => props.offline || chartOffline.value)

const activeExtraFreq = computed(() => EXTRA_FREQS.find((opt) => opt.value === chartFreq.value) ?? null)

const livePrice = computed<number | null>(() => {
  if (liveTickPrice.value != null && Number.isFinite(liveTickPrice.value) && liveTickPrice.value > 0) {
    return liveTickPrice.value
  }
  if (props.quote?.found && props.quote.symbol.toUpperCase() === props.symbol.toUpperCase() && props.quote.last > 0) {
    return props.quote.last
  }
  const lastBar = bars.value[bars.value.length - 1]
  if (lastBar?.close != null && lastBar.close > 0) return lastBar.close
  return null
})

const livePct = computed<number | null>(() => {
  const pre = chartPreClose.value
  if (liveTickPrice.value != null && pre != null && pre > 0) {
    return ((liveTickPrice.value - pre) / pre) * 100
  }
  if (props.quote?.found && props.quote.symbol.toUpperCase() === props.symbol.toUpperCase() && props.quote.prevClose > 0) {
    return props.quote.pctChg
  }
  return null
})

const chartPreClose = computed<number | null>(() => {
  if (
    props.quote?.found &&
    props.quote.symbol.toUpperCase() === props.symbol.toUpperCase() &&
    Number.isFinite(props.quote.prevClose) &&
    props.quote.prevClose > 0
  ) {
    return props.quote.prevClose
  }
  return null
})

const chartChipBands = computed<KlineChipBands | null>(() => {
  if (!showChipOverlay.value || !chipDist.value || chipDist.value.status !== 'ok') return null
  return {
    peakPrice: chipDist.value.peakPrice,
    cost70Lo: chipDist.value.cost70Lo,
    cost70Hi: chipDist.value.cost70Hi,
    cost90Lo: chipDist.value.cost90Lo,
    cost90Hi: chipDist.value.cost90Hi,
  }
})

/* ── 交互式价位线：入场 / 止损 / 止盈 / 持仓成本 / 活动挂单（严格区分拖拽语义） ── */
const interactivePriceLines = computed<InteractivePriceLine[]>(() => {
  const code = props.symbol.trim().toUpperCase()
  if (!code) return []
  const out: InteractivePriceLine[] = []

  const t = props.ticket
  if (t && t.symbol.toUpperCase() === code) {
    if (t.entry != null && Number.isFinite(t.entry) && t.entry > 0) {
      out.push({
        id: `ticket-entry-${t.id}`,
        refId: t.id,
        kind: 'order',
        price: t.entry,
        title: '入场',
        draggable: true,
        lineStyle: 'dashed',
        symbol: code,
      })
    }
    if (t.stop != null && Number.isFinite(t.stop) && t.stop > 0) {
      out.push({
        id: `ticket-stop-${t.id}`,
        refId: t.id,
        kind: 'stop_loss',
        price: t.stop,
        title: '止损',
        draggable: true,
        lineStyle: 'dotted',
        symbol: code,
      })
    }
    if (t.take != null && Number.isFinite(t.take) && t.take > 0) {
      out.push({
        id: `ticket-take-${t.id}`,
        refId: t.id,
        kind: 'take_profit',
        price: t.take,
        title: '止盈',
        draggable: true,
        lineStyle: 'dashed',
        symbol: code,
      })
    }
  }

  const pos = props.position
  if (pos && pos.symbol.toUpperCase() === code && pos.avgCost != null && Number.isFinite(pos.avgCost) && pos.avgCost > 0) {
    out.push({
      id: `pos-cost-${code}`,
      kind: 'cost',
      price: pos.avgCost,
      title: '持仓成本',
      draggable: false,
      lineStyle: 'solid',
      symbol: code,
    })
  }

  for (const ord of tradeStore.orders) {
    if (ord.symbol.toUpperCase() !== code || !canCancelOrder(ord.status)) continue
    if (ord.price == null || !Number.isFinite(ord.price) || ord.price <= 0) continue
    out.push({
      id: `order-${ord.id}`,
      refId: ord.id,
      kind: 'order',
      price: ord.price,
      title: `${ord.side === 'sell' ? '卖挂' : '买挂'}${ord.volume ? ` ${ord.volume}` : ''}`,
      draggable: true,
      lineStyle: 'solid',
      symbol: code,
    })
  }

  return out
})

const costLine = computed<{ price: number; title?: string } | null>(() => {
  const pos = props.position
  if (!pos || pos.symbol.toUpperCase() !== props.symbol.toUpperCase()) return null
  if (pos.avgCost == null || pos.avgCost <= 0) return null
  return { price: pos.avgCost, title: '持仓成本' }
})

/* ── 差异化拖拽安全预览（全部 autoExecute: false，绝不自动提交） ──────── */
interface DragPreviewNotice {
  intent: 'entry_adjust' | 'order_replace' | 'exit_rule'
  symbol: string
  newPrice: number
  oldPrice: number
  side?: 'buy' | 'sell'
  volume?: number | null
  orderId?: string
  outOfRange?: boolean
  t1NextDay?: boolean
  t1LockedShares?: number
  sellableShares?: number
  message: string
  signalContext?: SignalDraftContext | null
}

const dragNotice = ref<DragPreviewNotice | null>(null)

function ticketSignalContext(t: DeskTicket | null): SignalDraftContext | null {
  if (!t) return null
  return {
    signalId: t.id,
    strategyVersionId: t.strategyVersionId,
    book: t.book.toLowerCase() === 'live' ? 'LIVE' : 'SIM',
    symbol: t.symbol.toUpperCase(),
    side: t.side === 'sell' ? 'sell' : 'buy',
    validUntil: t.validUntil,
  }
}

function onAdjustPriceLine(payload: AdjustPriceLinePayload) {
  const code = (payload.symbol || props.symbol.trim()).toUpperCase()
  if (!code || !Number.isFinite(payload.newPrice) || payload.newPrice <= 0) return

  // 1. 信号入场线拖拽：保留 signalContext + 区间外显式警示，绝不自动下单
  if (payload.id.startsWith('ticket-entry-')) {
    const t = props.ticket && props.ticket.symbol.toUpperCase() === code ? props.ticket : null
    const ctx = ticketSignalContext(t)
    const side: 'buy' | 'sell' = t?.side === 'sell' ? 'sell' : 'buy'
    const lo = t?.entryLow ?? null
    const hi = t?.entryHigh ?? null
    const outOfRange =
      (lo != null && Number.isFinite(lo) && payload.newPrice < lo) ||
      (hi != null && Number.isFinite(hi) && payload.newPrice > hi)
    const rangeText =
      lo != null && hi != null ? `[${price(lo, code)}–${price(hi, code)}]` : ''
    dragNotice.value = {
      intent: 'entry_adjust',
      symbol: code,
      newPrice: payload.newPrice,
      oldPrice: payload.oldPrice,
      side,
      outOfRange,
      signalContext: ctx,
      message: outOfRange
        ? `入场价 ${price(payload.newPrice, code)} 超出信号区间 ${rangeText}，已保留信号上下文待试算确认`
        : `入场价已调整至 ${price(payload.newPrice, code)}（保留信号上下文，需人工试算确认）`,
    }
    window.dispatchEvent(
      new CustomEvent('nt:quick-price', {
        detail: {
          symbol: code,
          price: payload.newPrice,
          side,
          preserveSignal: true,
          signalContext: ctx,
          autoExecute: false,
        },
      }),
    )
    window.dispatchEvent(
      new CustomEvent('nt:adjust-price-line', {
        detail: {
          ...payload,
          symbol: code,
          intent: 'entry_adjust',
          outOfRange,
          preserveSignal: true,
          signalContext: ctx,
          autoExecute: false,
        },
      }),
    )
    return
  }

  // 2. 在途活动挂单拖拽：打开撤旧改新预览条（携带 ord.side / ord.volume，绝不直接撤改）
  if (payload.id.startsWith('order-')) {
    const ord = tradeStore.orders.find((o) => o.id === payload.refId || `order-${o.id}` === payload.id)
    const ordSide: 'buy' | 'sell' = ord?.side === 'sell' ? 'sell' : 'buy'
    const ordVol = ord?.volume ?? null
    dragNotice.value = {
      intent: 'order_replace',
      symbol: code,
      newPrice: payload.newPrice,
      oldPrice: payload.oldPrice,
      side: ordSide,
      volume: ordVol,
      orderId: ord?.id ?? payload.refId ?? '',
      message: `撤改预览：原${sideLabel(ordSide)}单 ${ordVol != null ? `${ordVol} 股` : '—'} @ ${price(payload.oldPrice, code)} → 改价 ${price(payload.newPrice, code)}（待人工确认）`,
    }
    window.dispatchEvent(
      new CustomEvent('nt:adjust-price-line', {
        detail: {
          ...payload,
          symbol: code,
          intent: 'order_replace',
          side: ordSide,
          volume: ordVol,
          orderId: ord?.id ?? payload.refId,
          autoExecute: false,
        },
      }),
    )
    return
  }

  // 3. 止损 / 止盈线拖拽：预填可卖股数，存在今买 T+1 冻结股数时显式标注「T+1 次日生效」ExitRule 预览
  if (payload.kind === 'stop_loss' || payload.kind === 'take_profit') {
    const pos = props.position && props.position.symbol.toUpperCase() === code ? props.position : null
    const total = pos?.quantity != null && pos.quantity > 0 ? pos.quantity : 0
    const sellable = pos?.available != null && pos.available > 0 ? pos.available : 0
    const t1Locked = Math.max(0, total - sellable)
    const kindLabel = payload.kind === 'stop_loss' ? '止损' : '止盈'
    dragNotice.value = {
      intent: 'exit_rule',
      symbol: code,
      newPrice: payload.newPrice,
      oldPrice: payload.oldPrice,
      side: 'sell',
      volume: sellable > 0 ? sellable : null,
      sellableShares: sellable,
      t1LockedShares: t1Locked,
      t1NextDay: t1Locked > 0,
      message:
        sellable > 0 && t1Locked > 0
          ? `${kindLabel} ${price(payload.newPrice, code)}：今可卖 ${sellable} 股可预填试算；今买冻结 ${t1Locked} 股按 ExitRule 次日生效`
          : t1Locked > 0
            ? `${kindLabel} ExitRule 预览 @ ${price(payload.newPrice, code)}：今买 ${t1Locked} 股受 T+1 冻结，次日生效`
            : sellable > 0
              ? `${kindLabel} ${price(payload.newPrice, code)}：已就绪预填可卖 ${sellable} 股（待人工试算）`
              : `${kindLabel} ExitRule 预览 @ ${price(payload.newPrice, code)}（当前无可卖持仓）`,
    }
    if (sellable > 0) {
      window.dispatchEvent(
        new CustomEvent('nt:quick-price', {
          detail: {
            symbol: code,
            price: payload.newPrice,
            side: 'sell',
            volume: sellable,
            autoExecute: false,
          },
        }),
      )
    }
    window.dispatchEvent(
      new CustomEvent('nt:adjust-price-line', {
        detail: {
          ...payload,
          symbol: code,
          intent: 'exit_rule',
          sellableShares: sellable,
          t1LockedShares: t1Locked,
          t1NextDay: t1Locked > 0,
          autoExecute: false,
        },
      }),
    )
  }
}

function applyDragPreviewToTicket() {
  const notice = dragNotice.value
  if (!notice) return
  window.dispatchEvent(
    new CustomEvent('nt:quick-price', {
      detail: {
        symbol: notice.symbol,
        price: notice.newPrice,
        side: notice.side,
        volume: notice.volume ?? undefined,
        preserveSignal: notice.intent === 'entry_adjust',
        signalContext: notice.signalContext ?? undefined,
        replaceOrderId: notice.orderId || undefined,
        autoExecute: false,
      },
    }),
  )
  dragNotice.value = null
}

/* ── 微结构 OFI/VPIN 假突破背离指示 + 统一阈值 BOCPD 变点叠加 ──────────── */
const fakeBreakoutDetected = computed(() => Boolean(props.microstructure?.fakeBreakout?.detected))

const microPill = computed<{ tone: 'danger' | 'warn' | 'ok' | 'neutral'; text: string; title: string }>(() => {
  const ms = props.microstructure
  if (props.offline || props.microstructureOffline || !ms || !ms.found) {
    return {
      tone: 'neutral',
      text: 'OFI/VPIN —',
      title: '微结构 OFI/VPIN 数据暂未连接或无样本',
    }
  }
  if (ms.fakeBreakout.detected) {
    const conf = ms.fakeBreakout.confidence != null ? ` ${Math.round(ms.fakeBreakout.confidence * 100)}%` : ''
    return {
      tone: 'danger',
      text: `假突破背离${conf}`,
      title: ms.fakeBreakout.reasons.join('；') || '检测到价格新高与 OFI/VPIN 负背离',
    }
  }
  const ofi = ms.ofiWobi.available && ms.ofiWobi.ofi != null ? ms.ofiWobi.ofi.toFixed(2) : '—'
  const vpinP = ms.vpin.available && ms.vpin.percentileRank != null ? `P${Math.round(ms.vpin.percentileRank * 100)}` : '—'
  const highVpin = ms.vpin.available && ms.vpin.percentileRank != null && ms.vpin.percentileRank >= 0.9
  const negOfi = ms.ofiWobi.available && ms.ofiWobi.ofi != null && ms.ofiWobi.ofi < 0
  return {
    tone: highVpin ? 'warn' : negOfi ? 'warn' : 'ok',
    text: `OFI ${ofi} · VPIN ${vpinP}`,
    title: ms.degraded
      ? `降级微结构近似（${ms.degradeReasons.join('；') || '无 L2 五档'}）`
      : '实时高频订单流失衡 OFI 与毒性流 VPIN 分位',
  }
})

const bocpdProb = computed<number | null>(() => {
  const ms = props.microstructure
  if (!ms || !ms.found || !ms.bocpd.available) return null
  return ms.bocpd.changePointProb
})

const bocpdTone = computed<'danger' | 'warn' | 'neutral'>(() => {
  const p = bocpdProb.value
  if (p == null) return 'neutral'
  if (p >= BOCPD_DANGER_THRESHOLD) return 'danger'
  if (p >= BOCPD_WARN_THRESHOLD) return 'warn'
  return 'neutral'
})

const bocpdMarkers = computed<ChangePointMarker[]>(() => {
  const ms = props.microstructure
  const lastBar = bars.value[bars.value.length - 1]
  const prob = bocpdProb.value
  if (!ms || !lastBar || prob == null || prob < BOCPD_WARN_THRESHOLD) return []
  return [
    {
      id: `bocpd-${ms.symbol}`,
      time: lastBar.time,
      probability: prob,
      label: 'BOCPD',
      severity: prob >= BOCPD_DANGER_THRESHOLD ? 'danger' : 'warn',
    },
  ]
})

const divergenceBands = computed<DivergenceBand[]>(() => {
  const ms = props.microstructure
  const lastBar = bars.value[bars.value.length - 1]
  if (!ms || !ms.found || !lastBar) return []
  const isVpinHigh = ms.vpin.available && ms.vpin.percentileRank != null && ms.vpin.percentileRank >= 0.9
  const isOfiNeg = ms.ofiWobi.available && ms.ofiWobi.ofi != null && ms.ofiWobi.ofi < 0
  if (!ms.fakeBreakout.detected && !isVpinHigh) return []
  const reason: DivergenceBand['reason'] =
    ms.fakeBreakout.detected || (isVpinHigh && isOfiNeg)
      ? 'both'
      : isVpinHigh
        ? 'vpin_extreme'
        : 'ofi_negative'
  const startBar = bars.value[Math.max(0, bars.value.length - 3)] ?? lastBar
  return [
    {
      id: `div-${ms.symbol}`,
      fromTime: startBar.time,
      toTime: lastBar.time,
      reason,
      tone: ms.fakeBreakout.detected ? 'danger' : 'warn',
      label: ms.fakeBreakout.detected ? '假突破背离' : 'VPIN>90%',
    },
  ]
})

const kronosPillLabel = computed<string>(() => {
  if (!kronosEnabled.value) return 'Kronos 概率锥'
  const kf = kronosForecast.value
  if (!kf) return 'Kronos —'
  if (kf.upsideProb != null && Number.isFinite(kf.upsideProb)) {
    return `Kronos ${(kf.upsideProb * 100).toFixed(0)}%`
  }
  return 'Kronos 概率锥'
})

/* ── WS market 实时增量推送解析 -> BarAggregator -> NtKline.updateLast() ─── */
interface IncomingBarRow extends Bar {
  symbol?: string
  freq?: string
}

function parseWsBar(raw: unknown): IncomingBarRow | null {
  if (!raw || typeof raw !== 'object') return null
  const r = raw as RawRecord
  const time = pick<string>(r, 'time', 'barTime', 'bar_time', 'ts', 'as_of', 'asOf')
  const close = num(pick(r, 'close', 'last', 'price'))
  if (!time || close == null || close <= 0) return null
  const open = num(pick(r, 'open')) ?? close
  const high = num(pick(r, 'high')) ?? Math.max(open, close)
  const low = num(pick(r, 'low')) ?? Math.min(open, close)
  return {
    time: String(time),
    open,
    high,
    low,
    close,
    volume: num(pick(r, 'volume', 'vol')),
    amount: num(pick(r, 'amount', 'amt')),
    symbol: pick<string>(r, 'symbol', 'stockCode', 'stock_code', 'code'),
    freq: pick<string>(r, 'freq'),
  }
}

function handleWsPush(msg: WsPushMessage) {
  if (disposed || msg.topic !== 'market' || !msg.data || typeof msg.data !== 'object') return
  const code = props.symbol.trim().toUpperCase()
  if (!code) return
  const data = msg.data as RawRecord
  const topSym = String(pick<string>(data, 'symbol', 'code') ?? '').trim().toUpperCase()
  const topFreq = String(pick<string>(data, 'freq') ?? '').trim().toLowerCase()
  const expectedApiFreq = apiFreqOf(chartFreq.value)

  const rows: IncomingBarRow[] = []
  const single = parseWsBar(data.bar ?? data.tick)
  if (single) rows.push(single)
  if (Array.isArray(data.bars)) {
    for (const item of data.bars) {
      const parsed = parseWsBar(item)
      if (parsed) rows.push(parsed)
    }
  }
  if (!rows.length && (data.open !== undefined || data.close !== undefined || data.last !== undefined)) {
    const flat = parseWsBar(data)
    if (flat) rows.push(flat)
  }
  if (!rows.length) return

  for (const row of rows) {
    const sym = (row.symbol || topSym).trim().toUpperCase()
    if (sym && sym !== code) continue
    const rowFreq = (row.freq || topFreq).trim().toLowerCase()
    if (rowFreq && rowFreq !== expectedApiFreq) continue

    lastWsTickAt = serverNow()
    if (row.close != null && row.close > 0) {
      liveTickPrice.value = row.close
    }
    const res = aggregator.push(row)
    if (res.action === 'ignore' || !res.bar) continue
    if (res.action === 'reset') {
      bars.value = [...res.bars]
      vwap.value = [...res.vwap]
      klineRef.value?.refit?.()
    } else {
      klineRef.value?.updateLast?.(res.bar, res.vwapPoint ? { vwap: res.vwapPoint.value } : undefined)
    }
  }
}

function bindMarketSubscription() {
  unsubMarket?.()
  unsubMarket = null
  const code = props.symbol.trim().toUpperCase()
  if (!code) return
  unsubMarket = subscribe('market', { symbol: code, freq: apiFreqOf(chartFreq.value) })
}

/* ── 离线守卫加载 K 线 / 指标 / Kronos 概率锥 / 标量筹码带 ──────────────── */
async function loadKronos(code: string, signal: AbortSignal) {
  if (!kronosEnabled.value || !code) {
    kronosForecast.value = null
    return
  }
  const res = await withOfflineSettlement(() => getFactors(code, 'kronos'), { timeoutMs: 2500, signal })
  if (disposed || code !== props.symbol.trim()) return
  if (!res.ok) {
    kronosForecast.value = null
    return
  }
  const first = res.data.find((r) => r.symbol.toUpperCase() === code.toUpperCase()) ?? res.data[0]
  if (!first || !first.values.length) {
    kronosForecast.value = null
    return
  }
  const kv: Record<string, number | null> = {}
  for (const item of first.values) kv[item.name] = item.value
  const upsideProb = kv.kronos_up_prob ?? kv.upside_prob ?? null
  const volatilityAmp = kv.kronos_vol_amp ?? kv.volatility_amp ?? null
  const points = parseKronosFactorPoints(first.values)
  const rawSamples = kv.kronos_samples ?? kv.samples
  const samples = rawSamples != null && Number.isFinite(rawSamples) && rawSamples > 0 ? Math.round(rawSamples) : 30
  const rawAnchor = kv.kronos_anchor_price ?? kv.anchor_price ?? null
  const anchorPrice = rawAnchor != null && Number.isFinite(rawAnchor) && rawAnchor > 0 ? rawAnchor : null
  if (!points.length && upsideProb == null && volatilityAmp == null) {
    kronosForecast.value = null
    return
  }
  kronosForecast.value = {
    points,
    upsideProb,
    volatilityAmp,
    samples,
    model: 'Kronos',
    anchorPrice,
  }
}

async function loadChipDistribution(code: string) {
  if (!showChipOverlay.value || !code || typeof getChipDistribution !== 'function') {
    chipDist.value = null
    return
  }
  chipController?.abort()
  const ctrl = new AbortController()
  chipController = ctrl
  const seq = ++chipSeq
  chipLoading.value = true
  const res = await withOfflineSettlement((sig) => getChipDistribution(code, { signal: sig }), {
    timeoutMs: 2800,
    signal: ctrl.signal,
  })
  if (disposed || seq !== chipSeq || ctrl.signal.aborted) return
  chipLoading.value = false
  chipDist.value = res.ok ? res.data : null
}

async function loadChart(forceRetry = false) {
  const code = props.symbol.trim()
  if (!code) {
    bars.value = []
    vwap.value = []
    indicators.value = []
    aggregator.reset()
    return
  }
  activeController?.abort()
  const ctrl = new AbortController()
  activeController = ctrl
  const seq = ++loadSeq
  const freqAt = chartFreq.value

  chartLoading.value = true
  chartReason.value = ''

  const settlementOpts = {
    timeoutMs: 3500,
    fastFailIfOffline: !forceRetry,
    signal: ctrl.signal,
  }

  const [barRes, indRes] = await Promise.all([
    withOfflineSettlement(
      () => getBars(code, apiFreqOf(freqAt), { limit: barFetchLimit(freqAt) }),
      settlementOpts,
    ),
    freqAt === '1d'
      ? withOfflineSettlement(() => getIndicators(code), settlementOpts)
      : Promise.resolve({
          ok: true as const,
          status: 'ready' as const,
          data: [] as MarketIndicator[],
          offline: false as const,
          timedOut: false as const,
          error: null,
          reason: '',
        }),
  ])

  if (disposed || seq !== loadSeq || ctrl.signal.aborted) return

  if (barRes.ok) {
    chartOffline.value = false
    aggregator = createBarAggregator(freqAt)
    const seeded = aggregator.seed(barRes.data)
    bars.value = [...seeded.bars]
    vwap.value = [...seeded.vwap]
    indicators.value = indRes.ok ? indRes.data : []
  } else {
    bars.value = []
    vwap.value = []
    indicators.value = []
    aggregator.reset()
    chartOffline.value = barRes.offline
    chartReason.value = barRes.reason
  }

  chartLoading.value = false

  if (barRes.ok && kronosEnabled.value) {
    void loadKronos(code, ctrl.signal)
  } else if (!barRes.ok) {
    kronosForecast.value = null
  }
  if (barRes.ok && showChipOverlay.value) {
    void loadChipDistribution(code)
  }
}

function selectFreq(next: DeckChartFreq) {
  moreMenuOpen.value = false
  chartFreq.value = next
}

function setKronosEnabled(next: boolean) {
  kronosEnabled.value = next
  if (next && !isChartOffline.value && props.symbol.trim()) {
    const ctrl = activeController ?? new AbortController()
    void loadKronos(props.symbol.trim(), ctrl.signal)
  } else if (!next) {
    kronosForecast.value = null
  }
}

function toggleKronos() {
  setKronosEnabled(!kronosEnabled.value)
}

function toggleChipOverlay() {
  showChipOverlay.value = !showChipOverlay.value
  if (showChipOverlay.value && props.symbol.trim() && !isChartOffline.value) {
    void loadChipDistribution(props.symbol.trim())
  } else if (!showChipOverlay.value) {
    chipDist.value = null
  }
}

function onDocClick(ev: MouseEvent) {
  if (!moreMenuOpen.value) return
  const target = ev.target as Node | null
  if (moreMenuRef.value && target && !moreMenuRef.value.contains(target)) {
    moreMenuOpen.value = false
  }
}

function onDocKeydown(ev: KeyboardEvent) {
  if (ev.key === 'Escape' && moreMenuOpen.value) {
    moreMenuOpen.value = false
  }
}

watch(
  () => [props.symbol, chartFreq.value] as const,
  ([sym]) => {
    liveTickPrice.value = null
    dragNotice.value = null
    lastWsTickAt = 0
    aggregator = createBarAggregator(chartFreq.value)
    bindMarketSubscription()
    void loadChart(false)
    if (showChipOverlay.value && sym.trim()) {
      void loadChipDistribution(sym.trim())
    }
  },
  { immediate: true },
)

watch(
  () => props.offline,
  (isNowOffline, wasOffline) => {
    if (wasOffline && !isNowOffline) {
      void loadChart(true)
    }
  },
)

onMounted(() => {
  unsubPush = onPush(handleWsPush)
  document.addEventListener('click', onDocClick)
  document.addEventListener('keydown', onDocKeydown)
  // 盘中 30s 兜底刷新（若近 25s 无 WS tick 到达，则自动静默补齐，杜绝日内图冻结）
  fallbackTimer = setInterval(() => {
    if (disposed || document.hidden || isChartOffline.value) return
    if (chartFreq.value === '1d') return
    const now = serverNow()
    if (!inSession(now)) return
    if (now - lastWsTickAt >= WS_STALE_FALLBACK_MS) {
      void loadChart(false)
    }
  }, INTRADAY_FALLBACK_MS)
})

defineExpose({
  refresh: () => loadChart(true),
})

onBeforeUnmount(() => {
  disposed = true
  activeController?.abort()
  chipController?.abort()
  unsubMarket?.()
  unsubMarket = null
  unsubPush?.()
  unsubPush = null
  if (fallbackTimer) clearInterval(fallbackTimer)
  fallbackTimer = null
  document.removeEventListener('click', onDocClick)
  document.removeEventListener('keydown', onDocKeydown)
})
</script>

<template>
  <section class="nt-terminal-card chart-ws" aria-label="嵌入式专业行情主图">
    <!-- 34px 精简单行图头（[分时 | 5m | 日K | 更多▾] + F10 / 智脑 / 全图） -->
    <header class="nt-card-head chart-ws__head">
      <div class="chart-ws__left">
        <div class="chart-ws__sym">
          <SymbolName v-if="symbol" :code="symbol" mode="inline" :clickable="false" />
          <span v-else class="chart-ws__empty-sym">—</span>
        </div>

        <div class="chart-ws__price mono">
          <strong :class="livePct != null ? pnlClass(livePct) : ''">
            {{ livePrice != null ? price(livePrice, symbol) : '—' }}
          </strong>
          <span v-if="livePct != null" class="chart-ws__pct" :class="pnlClass(livePct)">
            {{ livePct > 0 ? '+' : '' }}{{ ppText(livePct, 2) }}
          </span>
        </div>

        <div class="chart-ws__freqs" role="tablist" aria-label="图表周期">
          <button
            v-for="opt in PRIMARY_FREQS"
            :key="opt.value"
            type="button"
            role="tab"
            class="freq-btn"
            :class="{ 'is-active': chartFreq === opt.value }"
            :aria-selected="chartFreq === opt.value"
            @click="selectFreq(opt.value)"
          >
            {{ opt.label }}
          </button>

          <div ref="moreMenuRef" class="freq-more">
            <button
              type="button"
              class="freq-btn freq-btn--more"
              :class="{ 'is-active': Boolean(activeExtraFreq) }"
              :aria-expanded="moreMenuOpen"
              aria-haspopup="menu"
              data-testid="freq-more-btn"
              @click.stop="moreMenuOpen = !moreMenuOpen"
            >
              {{ activeExtraFreq ? `${activeExtraFreq.label} ▾` : '更多 ▾' }}
            </button>
            <div v-if="moreMenuOpen" class="freq-dropdown" role="menu" aria-label="更多分钟周期">
              <button
                v-for="opt in EXTRA_FREQS"
                :key="opt.value"
                type="button"
                role="menuitemradio"
                class="freq-dropdown__item mono"
                :class="{ 'is-active': chartFreq === opt.value }"
                :aria-checked="chartFreq === opt.value"
                @click="selectFreq(opt.value)"
              >
                {{ opt.label }}
              </button>
            </div>
          </div>
        </div>
      </div>

      <div class="chart-ws__right">
        <button
          type="button"
          class="act-btn"
          title="打开 A 股个股 F10 基本面与盘口抽屉"
          @click="emit('open-f10', symbol)"
        >
          F10
        </button>
        <button
          type="button"
          class="act-btn act-btn--ai"
          title="唤起随行智脑深度研判当前标的"
          @click="emit('open-ai')"
        >
          ✦智脑
        </button>
        <button
          type="button"
          class="act-btn"
          title="在多屏 Dockview 打开完整行情面板"
          @click="emit('open-full-chart', symbol)"
        >
          全图
        </button>
        <NtHint text="嵌入式 NtKline 主图：实时 WS 增量聚合（分时/1m/5m/15m/30m/60m/日K）、Kronos 概率锥、OFI/VPIN 假突破背离、统一阈值 BOCPD 变点及安全价位线拖拽（全部 autoExecute: false）。" />
      </div>
    </header>

    <!-- 28px 紧凑叠加层遥测子栏（.nt-card-subbar） -->
    <div class="nt-card-subbar chart-ws__subbar" role="toolbar" aria-label="概率锥与微结构叠加状态">
      <button
        type="button"
        class="kronos-btn mono"
        :class="{ 'is-active': kronosEnabled && Boolean(kronosForecast), 'is-muted': kronosEnabled && !kronosForecast }"
        :aria-pressed="kronosEnabled"
        data-testid="kronos-toggle-btn"
        :title="kronosForecast ? '切换 Kronos 蒙特卡洛 P10–P90 概率扇形锥叠加' : '当前标的暂无 Kronos 概率预测（未取到不填 0）'"
        @click="toggleKronos"
      >
        <span aria-hidden="true">✦</span>
        <span>{{ kronosPillLabel }}</span>
      </button>

      <span
        class="micro-pill mono"
        :class="`is-${microPill.tone}`"
        :title="microPill.title"
        :role="fakeBreakoutDetected ? 'alert' : 'status'"
      >
        <i v-if="fakeBreakoutDetected" class="micro-pill__dot" aria-hidden="true" />
        {{ microPill.text }}
      </span>

      <span
        v-if="bocpdProb != null"
        class="micro-pill mono"
        :class="`is-${bocpdTone}`"
        data-testid="chart-bocpd-pill"
        :title="`BOCPD 贝叶斯在线变点后验概率（警戒 ≥${Math.round(BOCPD_WARN_THRESHOLD * 100)}%，高危 ≥${Math.round(BOCPD_DANGER_THRESHOLD * 100)}%）`"
      >
        BOCPD {{ Math.round(bocpdProb * 100) }}%
      </span>

      <button
        type="button"
        class="chip-btn mono"
        :class="{ 'is-active': showChipOverlay }"
        :aria-pressed="showChipOverlay"
        data-testid="chip-overlay-btn"
        title="叠加诚实标量筹码成本带（或可视区量分布参考；缺失时显 —，绝不合成假筹码柱）"
        @click="toggleChipOverlay"
      >
        <template v-if="showChipOverlay && chipDist?.status === 'ok' && chipDist.peakPrice != null">
          筹码峰 {{ price(chipDist.peakPrice, symbol) }}
        </template>
        <template v-else-if="showChipOverlay && chipLoading">筹码读取…</template>
        <template v-else-if="showChipOverlay">可视区量分布 · 筹码 —</template>
        <template v-else>筹码/量分布</template>
      </button>
    </div>

    <!-- 差异化拖拽改价/止损预览条（严格 autoExecute: false，仅在拖拽价位线后上下文显现） -->
    <div
      v-if="dragNotice"
      class="drag-preview"
      :class="{ 'is-warn': dragNotice.outOfRange || dragNotice.t1NextDay }"
      data-testid="drag-preview-bar"
      role="status"
    >
      <NtBadge v-if="dragNotice.t1NextDay" tone="warn" data-testid="drag-t1-badge">T+1 次日生效</NtBadge>
      <NtBadge v-else-if="dragNotice.outOfRange" tone="danger">超信号区间</NtBadge>
      <NtBadge v-else-if="dragNotice.intent === 'order_replace'" tone="accent">撤改预览</NtBadge>
      <span class="drag-preview__msg">{{ dragNotice.message }}</span>
      <div class="drag-preview__acts">
        <NtButton
          v-if="dragNotice.intent === 'order_replace' || (dragNotice.intent === 'exit_rule' && (dragNotice.sellableShares ?? 0) > 0)"
          size="sm"
          variant="primary"
          data-testid="drag-apply-btn"
          @click="applyDragPreviewToTicket"
        >
          {{ dragNotice.intent === 'order_replace' ? '预填改价单' : `预填可卖 ${dragNotice.sellableShares} 股` }}
        </NtButton>
        <button type="button" class="drag-preview__close" aria-label="关闭预览" @click="dragNotice = null">✕</button>
      </div>
    </div>

    <!-- 主图画布（离线立即收敛至结构化空态，零无限骨架屏） -->
    <div class="chart-ws__canvas">
      <div v-if="isChartOffline && !bars.length" class="nt-offline-state chart-ws__offline">
        <span class="nt-offline-state__badge">OFFLINE</span>
        <span class="nt-offline-state__title">{{ symbol || '—' }} 行情 K 线离线 · 价格 —</span>
        <span class="nt-offline-state__meta">{{ chartReason || '后端 admin(:2001) 未连接，已停止等待' }}</span>
        <NtButton size="sm" :loading="chartLoading" @click="loadChart(true)">重试加载</NtButton>
      </div>

      <NtKline
        v-else
        ref="klineRef"
        :bars="bars"
        :indicators="indicators"
        :plot-config="DECK_PLOT_CONFIG"
        :vwap="vwap"
        :mode="chartFreq === 'ts' ? 'timeshare' : 'kline'"
        :freq="chartFreq === 'ts' ? '1m' : chartFreq"
        :symbol="symbol"
        :pre-close="chartPreClose"
        :chip-bands="chartChipBands"
        :watermark="symbol"
        :interactive-lines="interactivePriceLines"
        :cost="costLine"
        :kronos="kronosForecast"
        :kronos-enabled="kronosEnabled"
        :change-points="bocpdMarkers"
        :divergence-bands="divergenceBands"
        :show-toolbar="false"
        height="100%"
        @toggle-kronos="setKronosEnabled"
        @adjust-price-line="onAdjustPriceLine"
      />
    </div>
  </section>
</template>

<style scoped>
.chart-ws {
  min-height: 0;
  height: 100%;
  background: var(--nt-bg-1);
}

.chart-ws__head {
  padding: 0 var(--nt-sp-2, 8px);
  gap: 6px;
  min-width: 0;
  height: 34px;
  min-height: 34px;
  max-height: 34px;
  flex-wrap: nowrap;
}

.chart-ws__subbar {
  display: flex;
  align-items: center;
  gap: 6px;
  height: 28px;
  min-height: 28px;
  padding: 0 var(--nt-sp-2, 8px);
  border-bottom: 1px solid var(--nt-border-0);
  background: var(--nt-data-bg);
  flex-shrink: 0;
  flex-wrap: nowrap;
  overflow-x: auto;
  scrollbar-width: none;
}

.chart-ws__subbar::-webkit-scrollbar {
  display: none;
}

.chart-ws__left {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
  flex: 1 1 auto;
}

.chart-ws__sym {
  font-size: var(--nt-fs-body);
  font-weight: 600;
  color: var(--nt-text-0);
  white-space: nowrap;
  min-width: 0;
  flex-shrink: 1;
  overflow: hidden;
  text-overflow: ellipsis;
}

.chart-ws__empty-sym {
  color: var(--nt-text-3);
}

.chart-ws__price {
  display: inline-flex;
  align-items: baseline;
  gap: 5px;
  font-size: var(--nt-fs-body);
  white-space: nowrap;
  flex-shrink: 0;
}

.chart-ws__price strong {
  color: var(--nt-text-0);
  font-weight: 700;
}

.chart-ws__pct {
  font-size: var(--nt-fs-micro);
  font-weight: 600;
}

.chart-ws__freqs {
  display: inline-flex;
  align-items: center;
  gap: 2px;
  padding: 2px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-0);
  border: 1px solid var(--nt-border-0);
  flex-shrink: 0;
}

.freq-more {
  position: relative;
  display: inline-flex;
}

.freq-btn {
  height: 20px;
  padding: 0 7px;
  border: 0;
  border-radius: var(--nt-radius-s);
  background: transparent;
  color: var(--nt-text-3);
  font: inherit;
  font-size: var(--nt-fs-micro);
  font-weight: 500;
  white-space: nowrap;
  cursor: pointer;
}

.freq-btn:hover {
  color: var(--nt-text-1);
}

.freq-btn.is-active {
  background: var(--nt-bg-3);
  color: var(--nt-accent);
  font-weight: 600;
}

.freq-dropdown {
  position: absolute;
  top: calc(100% + 4px);
  left: 0;
  z-index: 30;
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 68px;
  padding: 4px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-2);
  background: var(--nt-overlay-bg, var(--nt-bg-2));
  box-shadow: var(--nt-shadow-depth);
}

.freq-dropdown__item {
  height: 24px;
  padding: 0 8px;
  border: 0;
  border-radius: var(--nt-radius-s);
  background: transparent;
  color: var(--nt-text-2);
  font-size: var(--nt-fs-micro);
  text-align: left;
  white-space: nowrap;
  cursor: pointer;
}

.freq-dropdown__item:hover {
  background: var(--nt-bg-3);
  color: var(--nt-text-0);
}

.freq-dropdown__item.is-active {
  background: var(--nt-accent-soft);
  color: var(--nt-accent);
  font-weight: 600;
}

.chart-ws__right {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  flex-shrink: 0;
  white-space: nowrap;
}

.kronos-btn,
.chip-btn {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  height: 20px;
  padding: 0 7px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-0);
  color: var(--nt-text-3);
  font: inherit;
  font-size: var(--nt-fs-micro);
  font-weight: 600;
  white-space: nowrap;
  flex-shrink: 0;
  cursor: pointer;
}

.kronos-btn.is-active {
  border-color: var(--nt-ai-border);
  background: var(--nt-ai-soft);
  color: var(--nt-ai);
}

.kronos-btn.is-muted {
  color: var(--nt-text-3);
  border-color: var(--nt-border-0);
  opacity: 0.78;
}

.chip-btn {
  margin-left: auto;
  font-weight: 500;
}

.chip-btn.is-active {
  border-color: var(--nt-accent-border);
  background: var(--nt-accent-soft);
  color: var(--nt-accent);
}

.micro-pill {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 20px;
  padding: 0 7px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-bg-0);
  color: var(--nt-text-3);
  font-size: var(--nt-fs-micro);
  font-weight: 500;
  white-space: nowrap;
  flex-shrink: 0;
}

.micro-pill.is-ok {
  color: var(--nt-success);
  border-color: color-mix(in srgb, var(--nt-success) 32%, var(--nt-border-0));
  background: var(--nt-success-soft);
}

.micro-pill.is-warn {
  color: var(--nt-warn);
  border-color: color-mix(in srgb, var(--nt-warn) 38%, var(--nt-border-0));
  background: var(--nt-warn-soft);
}

.micro-pill.is-danger {
  color: var(--nt-danger);
  border-color: color-mix(in srgb, var(--nt-danger) 50%, var(--nt-border-0));
  background: var(--nt-danger-soft);
  font-weight: 600;
}

.micro-pill__dot {
  width: 6px;
  height: 6px;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-danger);
}

.drag-preview {
  display: flex;
  align-items: center;
  gap: 8px;
  min-height: 28px;
  padding: 3px 8px;
  border-bottom: 1px solid var(--nt-border-1);
  background: var(--nt-accent-soft);
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-1);
  flex-shrink: 0;
}

.drag-preview.is-warn {
  background: var(--nt-warn-soft);
  border-bottom-color: color-mix(in srgb, var(--nt-warn) 40%, var(--nt-border-1));
}

.drag-preview__msg {
  flex: 1 1 auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.drag-preview__acts {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  flex-shrink: 0;
}

.drag-preview__close {
  width: 20px;
  height: 20px;
  padding: 0;
  border: 0;
  border-radius: var(--nt-radius-s);
  background: transparent;
  color: var(--nt-text-3);
  font-size: var(--nt-fs-micro);
  cursor: pointer;
}

.drag-preview__close:hover {
  background: var(--nt-bg-2);
  color: var(--nt-text-0);
}

.act-btn {
  height: 22px;
  padding: 0 6px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-2);
  color: var(--nt-text-2);
  font: inherit;
  font-size: var(--nt-fs-micro);
  font-weight: 500;
  cursor: pointer;
}

.act-btn:hover {
  color: var(--nt-text-0);
  border-color: var(--nt-border-2);
}

.act-btn--ai {
  color: var(--nt-ai);
  border-color: var(--nt-ai-border);
  background: var(--nt-ai-soft);
}

.freq-btn:focus-visible,
.kronos-btn:focus-visible,
.chip-btn:focus-visible,
.act-btn:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 1px;
}

.chart-ws__canvas {
  position: relative;
  flex: 1 1 auto;
  min-height: 340px;
  background: var(--nt-data-bg);
  overflow: hidden;
}

.chart-ws__offline {
  position: absolute;
  inset: 0;
  border: 0;
  border-radius: 0;
  background-color: var(--nt-data-bg);
  background-image:
    linear-gradient(to right, var(--nt-border-0) 1px, transparent 1px),
    linear-gradient(to bottom, var(--nt-border-0) 1px, transparent 1px);
  background-size: 48px 36px;
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

.up {
  color: var(--nt-up);
}

.down {
  color: var(--nt-down);
}
</style>
