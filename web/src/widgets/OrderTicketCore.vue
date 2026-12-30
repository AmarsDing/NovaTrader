<script setup lang="ts">
/**
 * OrderTicketCore — 全站唯一委托单核心组件（曜石 Obsidian）。
 * 收敛 trade-bar（compact）、CommandDeckView（dock）与 TradeView（full）三处下单链路为单一真相：
 * - 按执行通道动态开放 A 股全报单类型：限价 / 对手方最优 / 五档即成剩撤 / 市价（东财文件单仅限限价）；
 * - 价格输入框支持 ↑/↓ 键盘最小价位跳动（pricePrecision(symbol)：股票 0.01，ETF/可转债 0.001）；
 * - 快捷填价钮：涨停扫板 / 卖一+1跳 / 对手价 / 现价锚（无行情数据时禁点并标因，严守「没取到 ≠ 0」）；
 * - A 股板块手数与余股全清校验（主板/创业板 100 整倍、科创板 ≥200 逐股、北交所 ≥100 逐股）；
 * - 完整保留 M08 Fail-Closed 两段风控试算 + ConfirmSheet 30s 倒计时确认 + clientOrderId/intentId 幂等键 + 本地待核账本。
 */
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { createAlertRule, type AlertRuleDraft } from '@/api/alert-rules'
import {
  listAlgoOrders,
  planAlgoOrder,
  submitAlgoOrder,
  type AlgoOrderRequest,
  type AlgoParentOrder,
  type AlgoPlanPreview,
  type AlgoType,
} from '@/api/deep'
import { getQuote, type QuoteView } from '@/api/market'
import { previewOrder, type PreviewBody, type PreviewReply, type RiskStateView } from '@/api/risk'
import { getSignal } from '@/api/signals'
import { getOrder, placeOrder, type AccountSnapshot, type Order, type OrderDraft, type Position } from '@/api/trade'
import SymbolName from '@/display/SymbolName.vue'
import { useAccountStore } from '@/stores/account'
import { useAdmissionStore } from '@/stores/admission'
import { useAuthStore } from '@/stores/auth'
import { askConfirm } from '@/stores/confirm'
import { useRiskStore } from '@/stores/risk'
import { useSymbolStore } from '@/stores/symbol'
import { useTradeStore } from '@/stores/trade'
import NtBadge from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtErrorGuide from '@/ui/NtErrorGuide.vue'
import NtHint from '@/ui/NtHint.vue'
import NtInput from '@/ui/NtInput.vue'
import { getShellBridge } from '@/ui/shell-bridge'
import { useToast } from '@/ui/useToast'
import {
  calcFeeBufferedMaxBuyShares,
  calcLimitPrices,
  isValidOrderVolume,
  maxOrderVolume,
  minBuyLot,
  minCommissionFriction,
  roundBuyShares,
  volumeHint,
} from '@/utils/ashare-lot'
import { amount, compactAmount, messageOf, orderStatusLabel, pnlClass, price, pricePrecision, sideLabel } from '@/utils/format'
import { calcPriceCage, isCallAuctionPhase, noCancelWindowCountdown } from '@/utils/limit'
import { deskNotify } from '@/utils/notify'
import { serverNow } from '@/utils/server-clock'
import { normalizeCode } from '@/utils/symbol'
import { formatDateTime } from '@/utils/time'
import { sizeByRisk } from '@/view/signal-evidence'
import {
  isNonTerminalOrderStatus,
  isUnacceptedOrderStatus,
  normalizeBook,
  pendingTradeKey,
  readPendingTrade,
  signalDraftBlock,
  type SignalDraftContext,
} from '@/view/trade-draft'
import { isLive } from '@/ws/hub'

export type OrderTicketMode = 'compact' | 'dock' | 'full'
export type OrderPriceType = 'limit' | 'opponent' | 'best5_cancel' | 'market'
export type OrderAlgoMode = 'direct' | 'TWAP' | 'UVWAP' | 'POV' | 'ICEBERG' | 'LIMIT_SWEEP' | 'twap' | 'iceberg'
export type NormalizedAlgoMode = 'direct' | 'TWAP' | 'UVWAP' | 'POV' | 'ICEBERG' | 'LIMIT_SWEEP'
export type BrokerChannelKind = 'sim' | 'qmt' | 'emfile' | string

export interface OrderPrefillPatch {
  symbol?: string
  side?: 'buy' | 'sell'
  price?: number | string | null
  volume?: number | string | null
  orderType?: OrderPriceType
  algoMode?: OrderAlgoMode
  signalContext?: SignalDraftContext | null
  /** 是否保留当前信号上下文（默认在 symbol/side 变更时解除） */
  preserveSignal?: boolean
}

export interface OrderTypeOption {
  value: OrderPriceType
  label: string
  short: string
  hint: string
  disabled: boolean
  disabledReason: string
}

const SYMBOL_RE = /^\d{6}\.(SZ|SH|BJ)$/i
const ECHO_RE = /^\d{6}(?:\.(?:SH|SZ|BJ))?$/i
const FRACTIONS = [
  { pct: 0.25, label: '1/4' },
  { pct: 1 / 3, label: '1/3' },
  { pct: 0.5, label: '1/2' },
  { pct: 1, label: '全仓' },
] as const
const RISK_AMOUNT_KEY = 'nt.deck.riskAmount'

const EMS_ALGO_OPTIONS: readonly { value: NormalizedAlgoMode; label: string; desc: string }[] = [
  { value: 'direct', label: '直报', desc: '常规单笔直接申报' },
  { value: 'TWAP', label: 'TWAP', desc: '时间加权均匀拆单' },
  { value: 'UVWAP', label: 'UVWAP', desc: 'U 型成交量曲线加权拆单' },
  { value: 'POV', label: 'POV', desc: '按成交量参与率跟踪拆单（≤5%）' },
  { value: 'ICEBERG', label: 'ICEBERG', desc: '冰山显露分批补挂' },
  { value: 'LIMIT_SWEEP', label: 'LIMIT_SWEEP', desc: '保护限价阶梯扫单' },
] as const

function normalizeAlgoMode(raw?: OrderAlgoMode): NormalizedAlgoMode {
  if (!raw || raw === 'direct') return 'direct'
  const up = String(raw).toUpperCase()
  if (up === 'TWAP' || up === 'UVWAP' || up === 'POV' || up === 'ICEBERG' || up === 'LIMIT_SWEEP') {
    return up
  }
  return 'direct'
}

const props = withDefaults(
  defineProps<{
    mode?: OrderTicketMode
    /** 当前账本（省略时自动跟随 accountStore.book）。 */
    book?: 'SIM' | 'LIVE' | string
    /** 执行通道类型，决定报单类型动态可用集（sim/qmt 全开放，emfile 仅限价）。 */
    channel?: BrokerChannelKind
    /** 受控初始代码（dock 模式联动选中信号或快查代码）。 */
    symbol?: string
    /** 受控方向。 */
    side?: 'buy' | 'sell'
    /** dock 模式下由宿主传入最新行情，避免重复拉取。 */
    externalQuote?: QuoteView | null
    /** 选中信号建议止损价（dock 风险定仓使用）。 */
    signalStop?: number | null
    /** 选中信号建议仓位比例（0-1），用于默认股数估算。 */
    signalPositionPct?: number | null
    /** 绑定的信号上下文（full/dock 均可传，提交前复核）。 */
    signalContext?: SignalDraftContext | null
    /** 宿主注入的账户快照/持仓/风控状态/委托列表（full 模式自有轮询可传入）。 */
    accountSnapshot?: AccountSnapshot | null
    positions?: Position[] | null
    positionsOk?: boolean | null
    orders?: Order[] | null
    ordersOk?: boolean | null
    riskSnapshot?: RiskStateView | null
    readAt?: number | null
    /** 是否启用 Alt+B / Alt+S 安全组合热键（compact 下单条默认开）。 */
    enableHotkeys?: boolean
    /** compact 模式下是否允许跟随全局 symbolStore 切票。 */
    followSymbolStore?: boolean
    /** dock 模式下显示「转L2」条件单入口。 */
    showPlanAction?: boolean
    planBusy?: boolean
    /** full 模式在提交前后通知宿主刷新页面数据。 */
    beforeSubmitRefresh?: (() => Promise<void>) | null
    /** 可选：宿主外部挂起阻断原因（例如父页加载中或信号查重）。 */
    externalBlock?: string
  }>(),
  {
    mode: 'full',
    book: '',
    channel: '',
    symbol: '',
    side: 'buy',
    externalQuote: null,
    signalStop: null,
    signalPositionPct: null,
    signalContext: null,
    accountSnapshot: null,
    positions: null,
    positionsOk: null,
    orders: null,
    ordersOk: null,
    riskSnapshot: null,
    readAt: null,
    enableHotkeys: false,
    followSymbolStore: false,
    showPlanAction: false,
    planBusy: false,
    beforeSubmitRefresh: null,
    externalBlock: '',
  },
)

const emit = defineEmits<{
  (e: 'submitted', order: Order, draft: OrderDraft): void
  (e: 'symbol-change', symbol: string): void
  (e: 'side-change', side: 'buy' | 'sell'): void
  (e: 'price-change', price: string): void
  (e: 'quote-loaded', quote: QuoteView | null): void
  (e: 'signal-cleared', reason: string): void
  (e: 'plan-request'): void
  (e: 'reconciled', order: Order): void
}>()

const auth = useAuthStore()
const accountStore = useAccountStore()
const admission = useAdmissionStore()
const riskStore = useRiskStore()
const symbolStore = useSymbolStore()
const tradeStore = useTradeStore()
const toast = useToast()

const rootEl = ref<HTMLElement | null>(null)
const clockMs = ref(serverNow())
let clockTimer: ReturnType<typeof setInterval> | null = null
let disposed = false

/* ---------- 账本与通道推断 ---------- */

const activeBook = computed<'SIM' | 'LIVE'>(() => {
  const raw = (props.book || accountStore.book || 'SIM').toUpperCase()
  return raw === 'LIVE' ? 'LIVE' : 'SIM'
})

const effectiveChannel = computed<string>(() => {
  if (props.channel) return props.channel.toLowerCase()
  return activeBook.value === 'SIM' ? 'sim' : 'qmt'
})

const isEmFileChannel = computed(() => {
  const ch = effectiveChannel.value
  return ch === 'emfile' || ch === 'remote' || ch === 'file'
})

const isUnknownLiveChannel = computed(() => {
  const ch = effectiveChannel.value
  return activeBook.value === 'LIVE' && (ch === 'unknown' || ch === '')
})

const limitOnlyChannel = computed(() => isEmFileChannel.value || isUnknownLiveChannel.value)

const orderType = ref<OrderPriceType>('limit')
const algoMode = ref<NormalizedAlgoMode>('direct')
const algoDurationMin = ref<number>(15)
const algoSliceIntervalSec = ref<number>(60)
const algoUrgency = ref<number>(0.5)
const algoParticipationCap = ref<number>(0.05)
const algoDisplayQty = ref<number>(minBuyLot(props.symbol || '600519.SH'))
const algoAggressionTicks = ref<number>(1)
const algoMaxReprices = ref<number>(3)
const algoRepriceIntervalSec = ref<number>(15)
const algoSweepPriceType = ref<'best5_cancel' | 'opponent' | 'limit'>('best5_cancel')

const wsOnline = computed(() => {
  void clockMs.value
  return isLive()
})
const inCallAuction = computed(() => isCallAuctionPhase(clockMs.value))
const noCancelInfo = computed(() => noCancelWindowCountdown(clockMs.value))
const isEmsMode = computed(() => algoMode.value !== 'direct')

const emsDisabled = computed(() => limitOnlyChannel.value || auth.isViewer() || inCallAuction.value)
const emsDisabledReason = computed(() => {
  if (auth.isViewer()) return '仅 Owner 角色允许启用机构算法母单（Viewer 只读）'
  if (inCallAuction.value) return '集合竞价阶段仅支持直报限价，暂停算法拆单'
  if (isUnknownLiveChannel.value) return '实盘执行通道未确认，暂仅开放直报限价（Fail-Closed）'
  if (isEmFileChannel.value) return '东财文件单通道不支持算法拆单；MiniQMT / SIM 通道支持 5 种 EMS 算法'
  return ''
})

const orderTypeOptions = computed<OrderTypeOption[]>(() => {
  const limitOnly = limitOnlyChannel.value || inCallAuction.value
  const reason = inCallAuction.value
    ? '集合竞价阶段（09:15–09:25 / 14:57–15:00）仅支持限价申报'
    : isUnknownLiveChannel.value
      ? '实盘执行通道未确认，当前仅开放限价委托（Fail-Closed）'
      : '东财文件单通道仅支持限价委托；MiniQMT / SIM 通道开放全报单类型'
  return [
    {
      value: 'limit',
      label: '限价',
      short: '限价',
      hint: '指定精确价格申报，适合常规挂单与精确低吸。',
      disabled: false,
      disabledReason: '',
    },
    {
      value: 'opponent',
      label: '对手方最优',
      short: '对手最优',
      hint: '以当前对手盘最优价即时申报，适合超短线快速扫单。',
      disabled: limitOnly,
      disabledReason: limitOnly ? reason : '',
    },
    {
      value: 'best5_cancel',
      label: '五档即成剩撤',
      short: '五档剩撤',
      hint: '在对手方前五档内即时成交，未成部分自动撤销，防挂单暴露。',
      disabled: limitOnly,
      disabledReason: limitOnly ? reason : '',
    },
    {
      value: 'market',
      label: '市价',
      short: '市价',
      hint: '市价委托（按沪深京交易所规则自动映射保护限价笼子）。',
      disabled: limitOnly,
      disabledReason: limitOnly ? reason : '',
    },
  ]
})

watch([limitOnlyChannel, inCallAuction], ([limitOnly, auction]) => {
  if ((limitOnly || auction) && orderType.value !== 'limit') {
    orderType.value = 'limit'
  }
  if ((limitOnly || auction || auth.isViewer()) && algoMode.value !== 'direct') {
    algoMode.value = 'direct'
  }
})

/* ---------- 表单状态与外部同步 ---------- */

const form = reactive({
  symbol: props.symbol || (props.followSymbolStore ? symbolStore.code : ''),
  side: props.side as 'buy' | 'sell',
  price: '',
  volume: props.mode === 'dock' && SYMBOL_RE.test(props.symbol) ? String(minBuyLot(props.symbol)) : '',
})

const localSignalCtx = ref<SignalDraftContext | null>(props.signalContext ?? null)
const acknowledgedSignals = reactive(new Set<string>())
const touched = ref(false)

let formEditedSinceSymbol = false
let lastSyncedCode = form.symbol

watch(
  () => props.signalContext,
  (next) => {
    localSignalCtx.value = next ?? null
  },
)

watch(
  () => props.symbol,
  (next) => {
    if (!next && props.mode !== 'dock') return
    const norm = normalizeCode(next) || next.trim().toUpperCase()
    if (norm !== form.symbol) {
      lastSyncedCode = norm
      formEditedSinceSymbol = false
      form.symbol = norm
    }
  },
)

watch(
  () => props.side,
  (next) => {
    if (next === 'buy' || next === 'sell') form.side = next
  },
)

watch(
  () => symbolStore.code,
  (code) => {
    if (!props.followSymbolStore || !code || formEditedSinceSymbol) return
    lastSyncedCode = code
    form.symbol = code
  },
)

/**
 * 换标的即作废旧价与旧量：10 元的旧价留在 1800 元的新票上，热键一按就是一张废单。
 * flush 必须是 sync：prefill 先写代码、同一拍再写新价，若推迟到下一拍会把新价清掉。
 */
watch(
  () => form.symbol,
  (next, prev) => {
    if (normalizeCode(prev) === normalizeCode(next)) return
    form.price = ''
    form.volume = props.mode === 'dock' && SYMBOL_RE.test(next) ? String(minBuyLot(next)) : ''
    riskForm.stop = ''
    touched.value = false
  },
  { flush: 'sync' },
)

watch(
  () => form.symbol,
  (next) => {
    if (next === lastSyncedCode) formEditedSinceSymbol = false
    else formEditedSinceSymbol = true
    emit('symbol-change', next)
    const ctx = localSignalCtx.value
    if (ctx && ctx.symbol !== next.trim().toUpperCase()) {
      localSignalCtx.value = null
      form.price = ''
      form.volume = ''
      const note = '证券或方向已修改，已解除原信号关联并清空旧价格；当前为手动委托'
      submitHint.value = note
      emit('signal-cleared', note)
    }
  },
)

watch(
  () => form.side,
  (next) => {
    emit('side-change', next)
    const ctx = localSignalCtx.value
    if (ctx && ctx.side !== next) {
      localSignalCtx.value = null
      form.price = ''
      form.volume = ''
      const note = '证券或方向已修改，已解除原信号关联并清空旧价格；当前为手动委托'
      submitHint.value = note
      emit('signal-cleared', note)
    }
  },
)

watch(
  () => form.price,
  (next) => {
    emit('price-change', next)
  },
)

/* ---------- 实时行情与五档盘口锚 ---------- */

const internalQuote = ref<QuoteView | null>(null)
let quoteSeq = 0

async function refreshLiveQuote(sym: string) {
  const seq = ++quoteSeq
  if (props.externalQuote && props.externalQuote.symbol.toUpperCase() === sym.trim().toUpperCase()) {
    internalQuote.value = props.externalQuote
    return
  }
  const s = sym.trim().toUpperCase()
  if (!SYMBOL_RE.test(s)) {
    internalQuote.value = null
    return
  }
  try {
    const q = await getQuote(s)
    if (disposed || seq !== quoteSeq) return
    internalQuote.value = q?.found && q.symbol.toUpperCase() === s ? q : null
    emit('quote-loaded', internalQuote.value)
  } catch {
    if (!disposed && seq === quoteSeq) internalQuote.value = null
  }
}

watch(
  () => props.externalQuote,
  (q) => {
    if (q) internalQuote.value = q
  },
  { immediate: true },
)

/** 自取行情每 5 秒续一次；以前只在换票时取一次，对手价会停在十几分钟前。 */
const QUOTE_REFRESH_MS = 5_000
let quoteTimer: ReturnType<typeof setInterval> | null = null

function tickQuote() {
  if (disposed || document.hidden || !isLive()) return
  void refreshLiveQuote(form.symbol)
}

watch(
  () => form.symbol,
  (s) => {
    void refreshLiveQuote(s)
  },
  { immediate: true },
)

/** 盘口只在行情新鲜且推送在线时可用；过期的买一卖一不能拿来填价或算笼子。 */
const bookUsable = computed(() => wsOnline.value && activeQuote.value != null && !activeQuote.value.stale)

const activeQuote = computed<QuoteView | null>(() => {
  const sym = form.symbol.trim().toUpperCase()
  if (props.externalQuote && props.externalQuote.symbol.toUpperCase() === sym && props.externalQuote.found) {
    return props.externalQuote
  }
  if (internalQuote.value && internalQuote.value.symbol.toUpperCase() === sym && internalQuote.value.found) {
    return internalQuote.value
  }
  return null
})

/* ---------- 账户 / 持仓 / 委托 / 风控 统一视图 ---------- */

const effPositions = computed<Position[]>(() => props.positions ?? accountStore.positions)
const effPositionsOk = computed<boolean>(() =>
  props.positionsOk !== null && props.positionsOk !== undefined ? props.positionsOk : accountStore.positionsOk,
)
const effOrders = computed<Order[]>(() => props.orders ?? tradeStore.orders)
const effOrdersOk = computed<boolean>(() =>
  props.ordersOk !== null && props.ordersOk !== undefined ? props.ordersOk : true,
)
const effAccount = computed<AccountSnapshot | null>(() => props.accountSnapshot ?? accountStore.snapshot ?? null)
// 未注入快照时先看 store 的现金与权益：它们随推送更新，snapshot 只随 REST 轮询更新。
const effCash = computed<number | null>(() =>
  props.accountSnapshot ? props.accountSnapshot.cash : (accountStore.cash ?? effAccount.value?.cash ?? null),
)
const effEquity = computed<number | null>(() =>
  props.accountSnapshot ? props.accountSnapshot.equity : (accountStore.equity ?? effAccount.value?.equity ?? null),
)
const effOpenHalted = computed<boolean>(() => effAccount.value?.openHalted ?? accountStore.openHalted)
const effHaltReason = computed<string>(() => effAccount.value?.haltReason || accountStore.haltReason || '')

const effRiskReady = computed<boolean>(() => {
  if (props.riskSnapshot) {
    return (
      ['L0', 'L1', 'L2', 'L3'].includes(props.riskSnapshot.mode) &&
      props.riskSnapshot.engineReady !== false &&
      props.riskSnapshot.configReady !== false
    )
  }
  return riskStore.ready
})

const effRiskMode = computed<string>(() => props.riskSnapshot?.mode ?? riskStore.mode)
const effKillActive = computed<boolean>(() => props.riskSnapshot?.killActive ?? riskStore.killActive)

const positionOf = computed<Position | null>(() => {
  const code = form.symbol.trim().toUpperCase()
  if (!code) return null
  return effPositions.value.find((p) => p.symbol.toUpperCase() === code) ?? null
})

/* ---------- 价格精度、Tick 键盘步进与快捷价位 ---------- */

const digits = computed<2 | 3>(() => pricePrecision(form.symbol))
const tickSize = computed<number>(() => (digits.value === 3 ? 0.001 : 0.01))
const tickScale = computed<number>(() => (digits.value === 3 ? 1000 : 100))

function formatTickPrice(px: number): string {
  return px.toFixed(digits.value)
}

const limitAnchor = computed<{ up: number; down: number } | null>(() => {
  const q = activeQuote.value
  if (q?.noLimit) return null
  if (q && Number.isFinite(q.limitUp) && q.limitUp > 0 && Number.isFinite(q.limitDown) && q.limitDown > 0) {
    return { up: q.limitUp, down: q.limitDown }
  }
  return calcLimitPrices(q?.prevClose, form.symbol)
})

/** 现价锚：新鲜行情优先，持仓现价（随账户快照，慢半拍）其次，最后才用过期行情。 */
const anchorPrice = computed<number | null>(() => {
  const last = activeQuote.value?.last
  const quoted = last != null && last > 0 ? last : null
  if (quoted != null && bookUsable.value) return quoted
  if (positionOf.value?.lastPrice != null && positionOf.value.lastPrice > 0) return positionOf.value.lastPrice
  return quoted
})

const ask1Price = computed<number | null>(() => {
  if (!bookUsable.value) return null
  const first = activeQuote.value?.ask?.[0]
  return first && Number.isFinite(first.price) && first.price > 0 ? first.price : null
})

const bid1Price = computed<number | null>(() => {
  if (!bookUsable.value) return null
  const first = activeQuote.value?.bid?.[0]
  return first && Number.isFinite(first.price) && first.price > 0 ? first.price : null
})

/** 对手价：买入取卖一价，卖出取买一价；无实时盘口返回 null（严守没取到 ≠ 0）。 */
const opponentPrice = computed<number | null>(() => (form.side === 'buy' ? ask1Price.value : bid1Price.value))

/** 卖一 + 1 跳（受涨停价钳位，防止超出涨停废单）。 */
const ask1PlusTickPrice = computed<number | null>(() => {
  if (ask1Price.value == null) return null
  const scale = tickScale.value
  let next = (Math.round(ask1Price.value * scale) + 1) / scale
  if (limitAnchor.value && next > limitAnchor.value.up) next = limitAnchor.value.up
  return next
})

function applyPriceValue(px: number | null) {
  if (px == null || !Number.isFinite(px) || px <= 0) return
  form.price = formatTickPrice(px)
}

/** 价格输入框 ↑ / ↓ 键盘跳动（对齐 pricePrecision(symbol) 精确整数刻）。 */
function onPriceKeydown(e: KeyboardEvent) {
  if (e.key !== 'ArrowUp' && e.key !== 'ArrowDown') return
  e.preventDefault()
  const stepDir = e.key === 'ArrowUp' ? 1 : -1
  const scale = tickScale.value
  const parsed = Number(form.price)
  const base = Number.isFinite(parsed) && parsed > 0 ? parsed : (anchorPrice.value ?? 0)
  if (base <= 0) {
    if (stepDir > 0) form.price = formatTickPrice(tickSize.value)
    return
  }
  let nextTicks = Math.round(base * scale) + stepDir
  if (nextTicks < 1) nextTicks = 1
  let nextPrice = nextTicks / scale
  if (limitAnchor.value) {
    if (nextPrice > limitAnchor.value.up) nextPrice = limitAnchor.value.up
    if (nextPrice < limitAnchor.value.down) nextPrice = limitAnchor.value.down
  }
  form.price = formatTickPrice(nextPrice)
}

function selectOrderType(opt: OrderTypeOption) {
  if (opt.disabled) return
  orderType.value = opt.value
  // 切换至非限价单时，若价格为空且有对手价/现价锚，自动回填参考保护价以供 M08 风控试算
  if (opt.value !== 'limit' && !priceOk.value) {
    const refPx = opponentPrice.value ?? anchorPrice.value
    if (refPx != null) applyPriceValue(refPx)
  }
}

/* ---------- 表单合法性与仓位计算 ---------- */

const symbolOk = computed(() => SYMBOL_RE.test(form.symbol.trim()))
const echoOk = computed(() => ECHO_RE.test(form.symbol.trim()))
const priceNum = computed(() => Number(form.price))
const volumeNum = computed(() => Number(form.volume))
const priceOk = computed(() => Number.isFinite(priceNum.value) && priceNum.value > 0)
const maxSingleVol = computed(() => maxOrderVolume(form.symbol))
const exceedsMaxVolume = computed(() => Number.isFinite(volumeNum.value) && volumeNum.value > maxSingleVol.value)
const volumeOk = computed(
  () =>
    !exceedsMaxVolume.value &&
    isValidOrderVolume(form.symbol, form.side, volumeNum.value, positionOf.value?.available ?? null),
)
const volumePlaceholder = computed(() => volumeHint(form.symbol, form.side))
const formOk = computed(() => symbolOk.value && priceOk.value && volumeOk.value)
const fieldError = computed(() => {
  if (!symbolOk.value) return '请先填写有效证券代码'
  if (!priceOk.value) return '委托价格必须大于 0'
  if (exceedsMaxVolume.value) return `单笔申报数量超板块上限 ${maxSingleVol.value.toLocaleString('zh-CN')} 股`
  if (!volumeOk.value) return `委托数量须为正整数，${volumePlaceholder.value}`
  return ''
})
/** 价格须落在最小变动价位上（股票 0.01，ETF / 可转债 0.001），否则交易所直接废单。 */
const tickViolation = computed(() => {
  if (!symbolOk.value || !priceOk.value) return ''
  const ticks = priceNum.value * tickScale.value
  if (Math.abs(ticks - Math.round(ticks)) < 1e-6) return ''
  return `价格须是 ${tickSize.value.toFixed(digits.value)} 元的整数倍`
})

/* ---------- A 股板块价格笼子、涨跌停边界预检、¥5 最低佣金摩擦与 T+1 四分账 ---------- */

const priceCage = computed(() =>
  calcPriceCage({
    symbol: form.symbol,
    side: form.side,
    ask1: ask1Price.value,
    bid1: bid1Price.value,
    last: anchorPrice.value,
    prevClose: activeQuote.value?.prevClose ?? null,
    now: clockMs.value,
  }),
)

const cageViolation = computed<{
  clampPrice: number
  outOfCageAction: 'REJECTED' | 'STAGED_INACTIVE'
  reason: string
} | null>(() => {
  const cage = priceCage.value
  // 盘口过期时本地算不准笼子，交给后端风控判断，免得误拦卖单。
  if (!cage.active || !priceOk.value || !bookUsable.value) return null
  const eps = 1e-9
  if (form.side === 'buy' && cage.upper != null && priceNum.value > cage.upper + eps) {
    return {
      clampPrice: cage.upper,
      outOfCageAction: cage.outOfCageAction,
      reason:
        cage.outOfCageAction === 'STAGED_INACTIVE'
          ? `超出创业板买笼上限 ${formatTickPrice(cage.upper)}（STAGED_INACTIVE 暂存未激活）`
          : `超出买笼上限 ${formatTickPrice(cage.upper)}（REJECTED 交易所废单）`,
    }
  }
  if (form.side === 'sell' && cage.lower != null && priceNum.value < cage.lower - eps) {
    return {
      clampPrice: cage.lower,
      outOfCageAction: cage.outOfCageAction,
      reason:
        cage.outOfCageAction === 'STAGED_INACTIVE'
          ? `低于创业板卖笼下限 ${formatTickPrice(cage.lower)}（STAGED_INACTIVE 暂存未激活）`
          : `低于卖笼下限 ${formatTickPrice(cage.lower)}（REJECTED 交易所废单）`,
    }
  }
  return null
})

function clampToCagePrice() {
  if (!cageViolation.value) return
  applyPriceValue(cageViolation.value.clampPrice)
}

const limitBandViolation = computed<{ clampPrice: number; message: string } | null>(() => {
  if (!limitAnchor.value || !priceOk.value) return null
  const eps = 1e-9
  if (priceNum.value > limitAnchor.value.up + eps) {
    return {
      clampPrice: limitAnchor.value.up,
      message: `委托价高于涨停价 ${formatTickPrice(limitAnchor.value.up)}`,
    }
  }
  if (priceNum.value < limitAnchor.value.down - eps) {
    return {
      clampPrice: limitAnchor.value.down,
      message: `委托价低于跌停价 ${formatTickPrice(limitAnchor.value.down)}`,
    }
  }
  return null
})

function clampToLimitBand() {
  if (!limitBandViolation.value) return
  applyPriceValue(limitBandViolation.value.clampPrice)
}

const estimate = computed<number | null>(() =>
  priceOk.value && volumeNum.value > 0 ? priceNum.value * volumeNum.value : null,
)

const commissionFriction = computed(() => minCommissionFriction(estimate.value ?? 0))

const buyable = computed<number | null>(() => {
  if (!priceOk.value || effCash.value == null) return null
  return calcFeeBufferedMaxBuyShares(effCash.value, priceNum.value, form.symbol)
})

const availableShares = computed(() => {
  if (!symbolOk.value) return null
  if (form.side === 'buy') return buyable.value
  if (!effPositionsOk.value) return null
  return positionOf.value ? positionOf.value.available : 0
})

/** T+1 持仓四分账：总持 / 可卖 / 今冻 / 在途卖冻（严守没取到 ≠ 0）。 */
const t1Split = computed<{
  total: number | null
  available: number | null
  todayFrozen: number | null
  pendingSellFrozen: number
} | null>(() => {
  const pos = positionOf.value
  const sym = form.symbol.trim().toUpperCase()
  if (!pos && !sym) return null
  let pendingSellFrozen = 0
  for (const o of effOrders.value) {
    if (o.symbol.toUpperCase() !== sym || o.side !== 'sell') continue
    if (!isNonTerminalOrderStatus(o.status)) continue
    const rem = Math.max(0, (o.volume ?? 0) - (o.filled ?? 0))
    pendingSellFrozen += rem
  }
  if (!pos && pendingSellFrozen === 0) return null
  const total = pos?.quantity ?? null
  const available = pos?.available ?? null
  const todayFrozen =
    total != null && available != null ? Math.max(0, total - available - pendingSellFrozen) : null
  return { total, available, todayFrozen, pendingSellFrozen }
})

const emsEstimatedSlices = computed<number>(() => {
  if (algoMode.value === 'TWAP' || algoMode.value === 'UVWAP') {
    const interval = Math.max(10, Math.round(algoSliceIntervalSec.value || 60))
    const durSec = Math.max(60, Math.round((algoDurationMin.value || 15) * 60))
    return Math.max(1, Math.round(durSec / interval))
  }
  if (algoMode.value === 'ICEBERG') {
    const disp = Math.max(1, Math.round(algoDisplayQty.value || minBuyLot(form.symbol)))
    return volumeNum.value > 0 ? Math.max(1, Math.ceil(volumeNum.value / disp)) : 1
  }
  return 1
})

const emsSliceError = computed<string>(() => {
  if (!isEmsMode.value || !volumeOk.value) return ''
  const minLot = minBuyLot(form.symbol)
  if (algoMode.value === 'TWAP' || algoMode.value === 'UVWAP') {
    const perSlice = Math.floor(volumeNum.value / emsEstimatedSlices.value)
    if (perSlice < minLot) {
      return `子切片均值 ${perSlice} 股低于板块起买手数 ${minLot} 股，请减少切片或增大总量`
    }
  } else if (algoMode.value === 'ICEBERG') {
    const disp = Math.round(algoDisplayQty.value || 0)
    if (disp < minLot) {
      return `冰山显露量 ${disp} 股低于板块起买手数 ${minLot} 股`
    }
    if (disp > volumeNum.value) {
      return `冰山显露量不可超过总委托量 ${volumeNum.value} 股`
    }
  } else if (algoMode.value === 'POV') {
    if (!Number.isFinite(algoParticipationCap.value) || algoParticipationCap.value <= 0 || algoParticipationCap.value > 0.05 + 1e-9) {
      return 'POV 参与率须在 0.5%–5.0% 之间（R14 自设上限 5%）'
    }
  }
  return ''
})

const orderWeightText = computed(() => {
  if (!priceOk.value || !Number.isFinite(volumeNum.value) || volumeNum.value <= 0 || !effEquity.value || effEquity.value <= 0) {
    return '—'
  }
  return `${(((priceNum.value * volumeNum.value) / effEquity.value) * 100).toFixed(1)}%`
})

function fractionShares(pct: number): { shares: number; reason: string } {
  if (form.side === 'buy') {
    if (effCash.value == null) return { shares: 0, reason: '可用现金未读到——请刷新重试' }
    if (!priceOk.value) return { shares: 0, reason: '请先填正限价，再按可用现金折算' }
    const maxBuy = calcFeeBufferedMaxBuyShares(effCash.value, priceNum.value, form.symbol)
    const shares = pct >= 1 ? maxBuy : roundBuyShares(form.symbol, maxBuy * pct)
    return shares > 0
      ? { shares, reason: '' }
      : { shares: 0, reason: `按此档（已扣费用缓冲）折算不足起买股数（${volumeHint(form.symbol, 'buy')}）` }
  }
  const available = positionOf.value?.available
  if (available == null || available <= 0) return { shares: 0, reason: '该票不在持仓或无可卖股数（可能受 T+1 冻结）' }
  const shares = pct >= 1 ? available : roundBuyShares(form.symbol, available * pct)
  return shares > 0
    ? { shares, reason: '' }
    : { shares: 0, reason: `按此档折算不足起卖股数（${volumeHint(form.symbol, 'sell')}）` }
}

function fractionTitle(pct: number): string {
  const r = fractionShares(pct)
  if (r.reason) return r.reason
  return form.side === 'buy'
    ? `按可用现金 ${Math.round(pct * 100)}% 折算 → ${r.shares} 股`
    : `按该票可卖 ${Math.round(pct * 100)}% 折算 → ${r.shares} 股`
}

function applyFraction(pct: number) {
  const { shares, reason } = fractionShares(pct)
  if (shares > 0) {
    form.volume = String(shares)
    submitHint.value = ''
  } else if (reason && props.mode === 'dock') {
    submitHint.value = reason
  }
}

/* ---------- dock 模式：按单笔愿亏风险定仓 ---------- */

function readRiskAmount(): string {
  try {
    return localStorage.getItem(RISK_AMOUNT_KEY) || '2000'
  } catch {
    return '2000'
  }
}

const riskForm = reactive({ amount: readRiskAmount(), stop: '' })
watch(
  () => riskForm.amount,
  (v) => {
    try {
      localStorage.setItem(RISK_AMOUNT_KEY, v)
    } catch {
      /* ignore storage errors */
    }
  },
)

const riskStop = computed<number | null>(() => {
  if (props.signalStop != null && props.signalStop > 0) return props.signalStop
  const n = Number(riskForm.stop)
  return Number.isFinite(n) && n > 0 ? n : null
})

const riskSize = computed(() =>
  sizeByRisk(form.symbol, Number(riskForm.amount), priceOk.value ? priceNum.value : null, riskStop.value, effCash.value),
)

/** 按信号建议仓位比例估算的规整买入手数（仅在有权益/资金与正限价时计算，缺任一腿为 null）。 */
const suggestedSignalShares = computed<number | null>(() => {
  const pct = props.signalPositionPct
  const capital = effEquity.value ?? effCash.value
  if (pct == null || !Number.isFinite(pct) || pct <= 0 || capital == null || capital <= 0 || !priceOk.value) {
    return null
  }
  const shares = roundBuyShares(form.symbol, (capital * pct) / priceNum.value)
  return shares > 0 ? shares : null
})

function applyRiskSize() {
  const r = riskSize.value
  if (!r) {
    submitHint.value = '请先填限价和止损，且止损须低于限价。'
    return
  }
  if (r.shares <= 0) {
    submitHint.value = `按当前风险预算不足一手（${volumeHint(form.symbol, 'buy')}）。`
    return
  }
  form.volume = String(r.shares)
  submitHint.value = r.cappedByCash ? '按风险算出的股数超过可用资金，已按资金封顶。' : ''
}

/* ---------- compact 模式：TP/SL R 倍数联动 + 告警规则 ---------- */

const tpEnabled = ref(false)
const slEnabled = ref(false)
const tpPct = ref('')
const slPct = ref('')

const riskReward = computed<number | null>(() => {
  if (!tpEnabled.value || !slEnabled.value || !priceOk.value) return null
  const tp = Number(tpPct.value)
  const sl = Number(slPct.value)
  if (!Number.isFinite(tp) || !Number.isFinite(sl) || tp <= 0 || sl <= 0) return null
  return tp / sl
})

async function linkAlertRules(snap: { symbol: string; price: number; tp: number; sl: number }) {
  const { symbol, price: px, tp, sl } = snap
  const operator = auth.operatorName
  if (Number.isFinite(tp) && tp > 0) {
    const draft: AlertRuleDraft = {
      symbol,
      condition: 'above',
      targetPrice: (px * (1 + tp / 100)).toFixed(3),
      note: `止盈 ${tp}%（下单联动）`,
    }
    await createAlertRule(draft, operator).catch(() => {
      void toast.warn('止盈告警未建成', `${symbol} 上破 ${tp}% 规则未受理——请到风控链面板核对`)
    })
  }
  if (Number.isFinite(sl) && sl > 0 && sl < 100) {
    const draft: AlertRuleDraft = {
      symbol,
      condition: 'below',
      targetPrice: (px * (1 - sl / 100)).toFixed(3),
      note: `止损 ${sl}%（下单联动）`,
    }
    await createAlertRule(draft, operator).catch(() => {
      void toast.warn('止损告警未建成', `${symbol} 下破 ${sl}% 规则未受理——请到风控链面板核对`)
    })
  } else if (Number.isFinite(sl) && sl >= 100) {
    void toast.warn('止损告警未建成', '止损幅度须小于 100%，本次未布防')
  }
}

/* ---------- 本地防重账本（Journal） ---------- */

const uncertainDraft = ref<OrderDraft | null>(null)
const journalError = ref('')
const journalKey = computed(() => pendingTradeKey(auth.operatorName))

function syncJournal() {
  try {
    uncertainDraft.value = readPendingTrade(localStorage, journalKey.value)
    journalError.value = ''
  } catch {
    journalError.value = '待核对委托记录无法读取，暂不能提交新委托'
  }
}
syncJournal()

function settleJournal(clientOrderId: string) {
  const pending = readPendingTrade(localStorage, journalKey.value)
  if (pending?.clientOrderId === clientOrderId) localStorage.removeItem(journalKey.value)
  uncertainDraft.value = readPendingTrade(localStorage, journalKey.value)
}

function rememberSignalOrder(draft: OrderDraft, order: Order) {
  if (
    draft.signalId &&
    ((order.filled != null && order.filled > 0) || isNonTerminalOrderStatus(order.status))
  ) {
    acknowledgedSignals.add(`${normalizeBook(draft.account)}:${draft.signalId}`)
  }
}

/* ---------- 阶段一：M08 干跑风控试算 + Wave 2A 5-Algo EMS 拆单预览 ---------- */

const preview = ref<PreviewReply | null>(null)
const algoPlan = ref<AlgoPlanPreview | null>(null)
const algoPlanError = ref('')
const previewOrderId = ref('')
const previewIntentId = ref('')
const previewError = ref('')
const previewing = ref(false)
let previewSeq = 0
let previewTimer: ReturnType<typeof setTimeout> | undefined

const algoCageClamped = computed(() => Boolean(algoPlan.value?.slices.some((s) => s.cageClamped)))

function newUuid(): string {
  if (typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function') {
    return crypto.randomUUID()
  }
  return `${Date.now()}-${Math.random().toString(36).slice(2, 10)}`
}

/** 识别 EMS 403/503 Fail-Closed 业务态，绝不触发离线熔断。 */
function formatEmsError(err: unknown): string {
  const status = (err as { status?: number } | null)?.status
  if (status === 403) {
    return '权限受限 (403)：仅 Owner 角色可操作机构算法母单（Fail-Closed）'
  }
  if (status === 503) {
    return 'EMS 算法引擎暂不可用 (503 Fail-Closed)：请检查审计链或执行通道就绪状态'
  }
  return messageOf(err)
}

function buildAlgoOrderRequest(parentId?: string): AlgoOrderRequest {
  const q = activeQuote.value
  const now = serverNow()
  const endMs = now + Math.max(1, algoDurationMin.value) * 60_000
  const req: AlgoOrderRequest = {
    parent_id: parentId,
    account: activeBook.value,
    symbol: form.symbol.trim().toUpperCase(),
    side: form.side,
    algo: algoMode.value as AlgoType,
    total_volume: volumeNum.value,
    available_volume: form.side === 'sell' ? (positionOf.value?.available ?? undefined) : undefined,
    limit_price: priceNum.value,
    decision_price: anchorPrice.value ?? priceNum.value,
    source: 'manual',
    operator: auth.operatorName,
    signal_id: localSignalCtx.value?.signalId,
    strategy_version: localSignalCtx.value?.strategyVersionId,
    quote: q
      ? {
          symbol: q.symbol,
          bid1: bid1Price.value ?? undefined,
          ask1: ask1Price.value ?? undefined,
          bid1_vol: q.bid?.[0]?.volume,
          ask1_vol: q.ask?.[0]?.volume,
          last: q.last > 0 ? q.last : undefined,
          prev_close: q.prevClose > 0 ? q.prevClose : undefined,
          limit_up: limitAnchor.value?.up,
          limit_down: limitAnchor.value?.down,
          tick_size: tickSize.value,
        }
      : undefined,
  }
  if (algoMode.value === 'TWAP' || algoMode.value === 'UVWAP') {
    req.slice_interval_sec = Math.max(10, Math.round(algoSliceIntervalSec.value || 60))
    req.urgency = algoUrgency.value
    req.start_time = new Date(now).toISOString()
    req.end_time = new Date(endMs).toISOString()
  } else if (algoMode.value === 'POV') {
    req.participation_cap = algoParticipationCap.value
    req.slice_interval_sec = Math.max(10, Math.round(algoSliceIntervalSec.value || 60))
  } else if (algoMode.value === 'ICEBERG') {
    req.display_qty = Math.round(algoDisplayQty.value || minBuyLot(form.symbol))
    req.max_reprices = Math.max(0, Math.round(algoMaxReprices.value || 3))
    req.reprice_interval_sec = Math.max(5, Math.round(algoRepriceIntervalSec.value || 15))
  } else if (algoMode.value === 'LIMIT_SWEEP') {
    req.sweep_price_type = algoSweepPriceType.value
    req.aggression_ticks = Math.max(0, Math.round(algoAggressionTicks.value || 1))
    req.max_reprices = Math.max(0, Math.round(algoMaxReprices.value || 3))
  }
  return req
}

function previewBodyFor(clientOrderId: string): PreviewBody {
  const body: PreviewBody = {
    client_order_id: clientOrderId,
    account_type: activeBook.value,
    symbol: form.symbol.trim().toUpperCase(),
    side: form.side,
    price: priceNum.value,
    volume: volumeNum.value,
    price_type: orderType.value,
    source: 'manual',
    operator: auth.operatorName,
  }
  if (isEmsMode.value) {
    body.algo_mode = algoMode.value
  }
  return body
}

async function runDryPreview(seq: number, manualTrigger = false) {
  const cid = manualTrigger ? `nt-${newUuid()}` : `preview-${newUuid()}`
  const iid = newUuid()
  try {
    const riskPromise = previewOrder(previewBodyFor(cid))
    const algoPromise =
      isEmsMode.value && !emsSliceError.value
        ? planAlgoOrder(buildAlgoOrderRequest(cid))
            .then((plan) => ({ ok: true as const, plan }))
            .catch((err) => ({ ok: false as const, err }))
        : Promise.resolve(null)

    const [result, algoRes] = await Promise.all([riskPromise, algoPromise])
    if (disposed || seq !== previewSeq) return
    preview.value = result
    previewOrderId.value = cid
    previewIntentId.value = iid
    previewError.value = ''

    if (algoRes) {
      if (algoRes.ok) {
        algoPlan.value = algoRes.plan
        algoPlanError.value = ''
      } else {
        algoPlan.value = null
        algoPlanError.value = formatEmsError(algoRes.err)
      }
    } else {
      algoPlan.value = null
      algoPlanError.value = ''
    }

    if (manualTrigger) {
      if (algoPlanError.value) {
        submitError.value = algoPlanError.value
      } else if (result.approved) {
        const effVol = result.adjusted && result.volume != null && result.volume > 0 ? result.volume : volumeNum.value
        const adjText = result.adjusted && effVol !== volumeNum.value ? `（风控缩量至 ${effVol} 股）` : ''
        const emsText = algoPlan.value ? ` · ${algoPlan.value.algo} 共 ${algoPlan.value.sliceCount ?? algoPlan.value.slices.length} 片` : ''
        submitHint.value = `试算通过：${form.symbol.trim().toUpperCase()} ${sideLabel(form.side)} ${effVol} 股 @ ${formatTickPrice(priceNum.value)}${adjText}${emsText}，已解锁确认下单。`
        submitError.value = ''
      } else if (props.mode !== 'dock') {
        submitError.value = `风控拒绝${result.blockRule ? `（${result.blockRule}）` : ''}：${result.reason || '未通过试算（Fail-Closed）'}`
      }
    }
  } catch (err) {
    if (disposed || seq !== previewSeq) return
    preview.value = null
    algoPlan.value = null
    algoPlanError.value = ''
    previewOrderId.value = ''
    previewIntentId.value = ''
    previewError.value = messageOf(err)
    if (manualTrigger) {
      submitError.value = `试算失败：${previewError.value}`
    }
  } finally {
    if (seq === previewSeq) previewing.value = false
  }
}

async function triggerManualTrial() {
  if (auth.isViewer() || props.externalBlock || previewing.value || submitting.value) return
  touched.value = true
  submitError.value = ''
  submitHint.value = ''
  if (!formOk.value) {
    submitError.value = fieldError.value
    return
  }
  if (emsSliceError.value) {
    submitError.value = emsSliceError.value
    return
  }
  previewing.value = true
  await runDryPreview(++previewSeq, true)
}

watch(
  () => [
    form.symbol,
    form.side,
    form.price,
    form.volume,
    orderType.value,
    algoMode.value,
    algoDurationMin.value,
    algoSliceIntervalSec.value,
    algoUrgency.value,
    algoMaxReprices.value,
    algoRepriceIntervalSec.value,
    algoAggressionTicks.value,
    algoParticipationCap.value,
    algoDisplayQty.value,
    algoSweepPriceType.value,
    activeBook.value,
  ] as const,
  () => {
    // 即使停在无效值或需手动试算，旧请求也不得回写或解锁新委托。
    const seq = ++previewSeq
    previewing.value = false
    if (!uncertainDraft.value && !submitting.value) {
      submitError.value = ''
      submitHint.value = ''
    }
    preview.value = null
    algoPlan.value = null
    algoPlanError.value = ''
    previewOrderId.value = ''
    previewIntentId.value = ''
    previewError.value = ''
    if (previewTimer) clearTimeout(previewTimer)
    previewTimer = undefined
    // dock 模式坚持显式两步按钮试算；compact/full 保持停笔 250ms 自动干跑试算
    if (props.mode === 'dock' || auth.isViewer() || !formOk.value || Boolean(emsSliceError.value)) return
    previewTimer = setTimeout(() => {
      previewTimer = undefined
      if (disposed) return
      previewing.value = true
      void runDryPreview(seq, false)
    }, 250)
  },
  { flush: 'sync' },
)

const previewBlocked = computed(() => (preview.value && !preview.value.approved ? preview.value : null))
const previewFailedHits = computed(() => (preview.value?.hits ?? []).filter((hit) => {
  if (hit.pass) return false
  const blocked = previewBlocked.value
  return props.mode !== 'dock' || !blocked || hit.code !== blocked.blockRule ||
    Boolean(hit.detail && !blocked.reason.includes(hit.detail))
}))
const dockRejection = computed(() => {
  const blocked = previewBlocked.value
  if (!blocked) return ''
  if (blocked.blockRule === 'R03' && blocked.reason.includes('CLOSED')) return 'R03 · 当前休市，不接受委托'
  return `${blocked.blockRule || '风控拦截'} · ${blocked.reason || '未通过试算，请核对委托'}`
})
/** 放行但缺数据没核对的规则：不拦单，但要让人知道哪几条其实没查。 */
const previewUnchecked = computed(() => (preview.value?.hits ?? []).filter((h) => h.unchecked))

/* ---------- 阶段二：Fail-Closed 闸门 + ConfirmSheet 30s + 幂等落单 ---------- */

const submitting = ref(false)
const reversing = ref(false)
const submitError = ref('')
const submitHint = ref('')

const liveAllowed = computed(() => admission.liveEnabled)

const signalBlock = computed(() =>
  signalDraftBlock(
    localSignalCtx.value,
    { account: activeBook.value, symbol: form.symbol, side: form.side },
    clockMs.value,
  ),
)

const signalOrderBlock = computed(() => {
  const ctx = localSignalCtx.value
  if (!ctx) return ''
  const key = `${ctx.book}:${ctx.signalId}`
  if (acknowledgedSignals.has(key)) return '此信号已有已核实委托，请查看原委托与持仓，不能重复执行'
  const existing = effOrders.value.find(
    (order) =>
      order.signalId === ctx.signalId &&
      (!normalizeBook(order.account) || normalizeBook(order.account) === ctx.book) &&
      ((order.filled != null && order.filled > 0) || isNonTerminalOrderStatus(order.status)),
  )
  return existing ? `此信号已有关联委托 ${existing.id}（${orderStatusLabel(existing.status)}），请先核对原委托` : ''
})

function checkFreshnessBlock(): string {
  const now = serverNow()
  if (props.readAt != null) {
    if (!props.accountSnapshot || props.accountSnapshot.cash == null || props.accountSnapshot.equity == null || !effPositionsOk.value || !effOrdersOk.value || !props.riskSnapshot || !props.readAt || now - props.readAt > 30_000) {
      return '账户、持仓、委托或风控状态未读到最新结果，暂不能提交'
    }
    if (!['L0', 'L1', 'L2', 'L3'].includes(props.riskSnapshot.mode)) return '运行授权未知，暂不能提交'
    if (props.riskSnapshot.engineReady === false || props.riskSnapshot.configReady === false) return '风控引擎或配置尚未就绪，暂不能提交'
    if (normalizeBook(props.accountSnapshot.account) !== normalizeBook(activeBook.value)) return '账户响应与当前账本不一致，暂不能提交'
    return ''
  }
  if (!effRiskReady.value || (riskStore.checkedAt && now - riskStore.checkedAt > 30_000)) {
    return '风控状态未读到最新结果，暂不能提交'
  }
  if (!accountStore.accountOk || !accountStore.positionsOk) {
    return '账户或持仓未读到最新结果，暂不能提交'
  }
  if (accountStore.checkedAt && now - accountStore.checkedAt > 30_000) {
    return '账本读数超过 30 秒未刷新，暂不能提交'
  }
  if (accountStore.snapshot && normalizeBook(accountStore.snapshot.account) !== normalizeBook(activeBook.value)) {
    return '账户响应与当前账本不一致，暂不能提交'
  }
  return ''
}

const submitBlock = computed(() => {
  if (props.externalBlock) return props.externalBlock
  if (auth.isViewer()) return '当前是查看角色，不能下单'
  if (journalError.value) return journalError.value
  if (uncertainDraft.value) return '上一笔委托结果待核对，暂不重复提交'
  if (signalBlock.value) return signalBlock.value
  if (signalOrderBlock.value) return signalOrderBlock.value
  if (!formOk.value) return fieldError.value
  if (tickViolation.value) return tickViolation.value
  if (limitBandViolation.value) return `${limitBandViolation.value.message}，请先点击「贴限价」调整`
  if (cageViolation.value?.outOfCageAction === 'REJECTED') return `${cageViolation.value.reason}，请点击「贴笼价」`
  if (emsSliceError.value) return emsSliceError.value
  if (algoPlanError.value) return algoPlanError.value
  if (form.side === 'buy' && effKillActive.value) return '急停已触发，不能新买入'
  if (form.side === 'buy' && effOpenHalted.value) return effHaltReason.value || '账户已停止新开仓'
  if (form.side === 'buy' && effRiskMode.value === 'L0') return '当前处于 L0 观察模式，不能新买入'
  if (activeBook.value === 'LIVE' && !liveAllowed.value) return '实盘执行权限尚未开放，仅支持 SIM 委托'
  const freshErr = checkFreshnessBlock()
  if (freshErr) return freshErr
  if (!isLive()) return '行情推送离线，提交与撤单已锁定'
  if (props.mode === 'dock' && !preview.value?.approved) return '请先完成「① 风控试算」并放行'
  if (previewError.value) return `试算不可用，暂不放开提交：${previewError.value}`
  if (previewBlocked.value) {
    return `风控试算未放行${previewBlocked.value.blockRule ? `（${previewBlocked.value.blockRule}）` : ''}：${previewBlocked.value.reason || '请调整委托后重试'}`
  }
  return ''
})

const canSubmit = computed(() => !submitBlock.value && !submitting.value && !previewing.value)

function checkDynamicRiskGuards(side: 'buy' | 'sell', book: 'SIM' | 'LIVE'): string {
  if (props.externalBlock) return props.externalBlock
  if (auth.isViewer()) return '当前是查看角色，不能下单'
  if (book === 'LIVE' && !liveAllowed.value) return '实盘执行权限尚未开放，仅支持 SIM 委托'
  if (side === 'buy' && effKillActive.value) return '急停已触发，不能新买入'
  if (side === 'buy' && effOpenHalted.value) return effHaltReason.value || '账户已停止新开仓'
  if (side === 'buy' && effRiskMode.value === 'L0') return '当前处于 L0 观察模式，不能新买入'
  if (!isLive()) return '行情推送离线，提交与撤单已锁定'
  return ''
}

async function submitOrder() {
  if (submitting.value) return
  submitError.value = ''
  submitHint.value = ''
  touched.value = true

  // 入口完整闸门校验：回车提交路径与 submitBlock 100% 同口径，杜绝绕过禁用按钮
  if (journalError.value) {
    submitError.value = journalError.value
    return
  }
  syncJournal()
  if (uncertainDraft.value) {
    submitError.value = `已有待核对委托（${uncertainDraft.value.clientOrderId}），请先核对原单后再提交新委托`
    return
  }
  const preGuardErr = checkDynamicRiskGuards(form.side, activeBook.value)
  if (preGuardErr) {
    submitError.value = preGuardErr
    return
  }
  if (signalBlock.value) {
    submitError.value = signalBlock.value
    return
  }
  if (signalOrderBlock.value) {
    submitError.value = signalOrderBlock.value
    return
  }
  if (exceedsMaxVolume.value) {
    submitError.value = `单笔申报数量超板块上限 ${maxSingleVol.value.toLocaleString('zh-CN')} 股`
    return
  }
  if (!formOk.value) {
    submitError.value = fieldError.value
    return
  }
  if (tickViolation.value) {
    submitError.value = tickViolation.value
    return
  }
  if (limitBandViolation.value) {
    submitError.value = `${limitBandViolation.value.message}，请先点击「贴限价」调整`
    return
  }
  if (cageViolation.value?.outOfCageAction === 'REJECTED') {
    submitError.value = `${cageViolation.value.reason}，请点击「贴笼价」`
    return
  }
  if (emsSliceError.value) {
    submitError.value = emsSliceError.value
    return
  }
  if (props.mode === 'dock' && !preview.value?.approved) {
    submitError.value = '请先完成「① 风控试算」并放行后再确认下单'
    return
  }

  const origSymbol = form.symbol.trim().toUpperCase()
  const origSide = form.side
  const origPrice = priceNum.value
  const origVolume = volumeNum.value
  const origOrderType = orderType.value
  const origAlgoMode = algoMode.value
  const origBook = activeBook.value
  const origSignal = localSignalCtx.value

  const clientOrderId =
    props.mode === 'dock' && previewOrderId.value ? previewOrderId.value : `manual-${newUuid()}`
  const intentId = props.mode === 'dock' && previewIntentId.value ? previewIntentId.value : newUuid()

  const draft: OrderDraft & {
    priceType?: OrderPriceType
    price_type?: OrderPriceType
    algoMode?: NormalizedAlgoMode
  } = {
    clientOrderId,
    account: origBook,
    symbol: origSymbol,
    side: origSide,
    price: origPrice,
    volume: origVolume,
    source: 'manual',
    operator: auth.operatorName,
    signalId: origSignal?.signalId,
    strategyVersion: origSignal?.strategyVersionId,
    intentId,
    referencePrice: anchorPrice.value ?? undefined,
    priceType: origOrderType,
    price_type: origOrderType,
    ...(origAlgoMode !== 'direct' ? { algoMode: origAlgoMode } : {}),
  }

  let postStarted = false
  submitting.value = true
  try {
    if (props.beforeSubmitRefresh) {
      await props.beforeSubmitRefresh()
    } else {
      await Promise.all([accountStore.refresh(), riskStore.refresh()])
    }
    if (disposed) return

    // 刷新后全量复核动态风控闸门（急停 / 停止开仓 / L0 / LIVE 准入 / 推送在线 / 新鲜度）
    const postRefreshGuard = checkDynamicRiskGuards(origSide, activeBook.value)
    if (postRefreshGuard) {
      submitError.value = postRefreshGuard
      return
    }
    const freshErr = checkFreshnessBlock()
    if (freshErr) {
      submitError.value = freshErr
      return
    }
    if (signalBlock.value) {
      submitError.value = signalBlock.value
      return
    }
    if (signalOrderBlock.value) {
      submitError.value = signalOrderBlock.value
      return
    }

    if (origSignal) {
      const signal = await getSignal(origSignal.signalId)
      if (disposed) return
      if (signal.status.toLowerCase() !== 'approved') {
        throw new Error('信号不再处于可确认状态，请查看最新计划')
      }
      if (
        normalizeBook(signal.book) !== origSignal.book ||
        signal.symbol.toUpperCase() !== origSignal.symbol ||
        signal.side !== origSignal.side ||
        signal.strategyVersionId !== origSignal.strategyVersionId
      ) {
        throw new Error('信号身份或策略版本已变化，请重新选择')
      }
      const blocked = signalDraftBlock({ ...origSignal, validUntil: signal.validUntil }, draft, serverNow())
      if (blocked) throw new Error(blocked)
      if (
        signal.side === 'buy' &&
        (signal.entryLow == null || signal.entryHigh == null || draft.price < signal.entryLow || draft.price > signal.entryHigh)
      ) {
        throw new Error('限价不在当前信号的入场区间，请重新核对计划')
      }
    }

    // 落单前二次全新风控试算（dock 模式若已用同 clientOrderId 试算通过仍执行最新校验以防状态漂移）
    let pv: PreviewReply
    try {
      pv = await previewOrder(previewBodyFor(draft.clientOrderId))
    } catch (err) {
      submitError.value = `风控试算未返回，暂不能提交：${messageOf(err)}`
      return
    }
    if (disposed) return
    preview.value = pv
    previewError.value = ''
    if (!pv.approved) {
      submitError.value = `风控试算未放行${pv.blockRule ? `（${pv.blockRule}）` : ''}：${pv.reason || '未给出原因'}`
      return
    }

    // 检查试算期间是否表单漂移
    if (
      form.symbol.trim().toUpperCase() !== origSymbol ||
      form.side !== origSide ||
      priceNum.value !== origPrice ||
      volumeNum.value !== origVolume ||
      orderType.value !== origOrderType ||
      algoMode.value !== origAlgoMode ||
      activeBook.value !== origBook ||
      localSignalCtx.value !== origSignal
    ) {
      submitHint.value = '检查期间表单已变化，请重新核对后再提交'
      return
    }

    // LIVE 实盘强制 ConfirmSheet 30 秒倒计时确认（含试算摘要 + 幂等键 + 算法信息）
    if (draft.account === 'LIVE') {
      const decision = await askConfirm(
        {
          ...draft,
          algo: origAlgoMode !== 'direct' ? origAlgoMode : undefined,
          sliceCount: origAlgoMode !== 'direct' ? (algoPlan.value?.sliceCount ?? emsEstimatedSlices.value) : undefined,
          previewAmount: pv.amount,
          previewFee: pv.fee,
          previewCashDelta: pv.cashDelta,
          previewAdjusted: pv.adjusted,
          previewVolume: pv.volume,
        },
        true,
      )
      if (decision !== 'ok') {
        submitHint.value = '实盘确认已作废，委托未提交'
        return
      }
      if (props.beforeSubmitRefresh) {
        await props.beforeSubmitRefresh()
      } else {
        await Promise.all([accountStore.refresh(), riskStore.refresh()])
      }
      if (disposed) return
      if (
        form.symbol.trim().toUpperCase() !== origSymbol ||
        form.side !== origSide ||
        priceNum.value !== origPrice ||
        volumeNum.value !== origVolume ||
        orderType.value !== origOrderType ||
        algoMode.value !== origAlgoMode ||
        localSignalCtx.value !== origSignal ||
        activeBook.value !== origBook
      ) {
        submitHint.value = '确认期间标的、价格、报单类型或信号上下文已变化，请重新试算核对'
        return
      }
      const postConfirmGuard = checkDynamicRiskGuards(origSide, activeBook.value)
      if (postConfirmGuard) {
        submitError.value = postConfirmGuard
        return
      }
      const postConfirmFresh = checkFreshnessBlock()
      if (postConfirmFresh) {
        submitError.value = postConfirmFresh
        return
      }
    }

    const openOrdersReceiptAction = () => {
      getShellBridge().openPanel?.('trade', { symbol: draft.symbol, tab: 'orders' })
    }

    // 防重账本写前再查一次。算法母单同样登记：超时后再点一次就是第二张母单。
    const existingPending = readPendingTrade(localStorage, journalKey.value)
    if (existingPending) {
      uncertainDraft.value = existingPending
      submitError.value = '已有委托结果待核对，未创建新委托'
      return
    }
    const pendingRecord = { ...draft, savedAt: serverNow() }
    localStorage.setItem(journalKey.value, JSON.stringify(pendingRecord))
    uncertainDraft.value = pendingRecord
    postStarted = true

    // 分支 A：Wave 2A 5-Algo EMS 机构算法母单（TWAP / UVWAP / POV / ICEBERG / LIMIT_SWEEP）
    if (origAlgoMode !== 'direct') {
      const parent: AlgoParentOrder = await submitAlgoOrder(buildAlgoOrderRequest(draft.clientOrderId))
      settleJournal(draft.clientOrderId)
      if (parent.status === 'failed' || parent.status === 'cancelled') {
        throw new Error(parent.reason || '算法母单未能启动')
      }
      const placedOrder: Order = {
        id: parent.parentId || draft.clientOrderId,
        account: parent.account || origBook,
        symbol: parent.symbol || origSymbol,
        side: parent.side || origSide,
        status: parent.status || 'submitted',
        price: parent.limitPrice ?? origPrice,
        volume: parent.totalVolume ?? origVolume,
        filled: parent.filledVolume ?? 0,
        reason: parent.reason || `${origAlgoMode} 算法母单`,
      }
      const label = `${origAlgoMode} ${sideLabel(draft.side)} ${draft.symbol} ${draft.volume} 股`
      submitHint.value = `算法母单已受理 ${label} · 编号 ${placedOrder.id.slice(0, 16)}…`
      void toast.success('算法母单已受理', `${label} @ ${formatTickPrice(draft.price)}`, {
        symbol: draft.symbol,
        account: draft.account,
        actionLabel: '查看委托 ›',
        onAction: openOrdersReceiptAction,
      })
      void deskNotify(draft.account === 'LIVE' ? '实盘算法母单已受理' : '模拟算法母单已受理', label, 'success')
      formEditedSinceSymbol = false
      preview.value = null
      algoPlan.value = null
      previewOrderId.value = ''
      previewIntentId.value = ''
      void accountStore.refresh()
      void tradeStore.refresh(origBook)
      window.dispatchEvent(new CustomEvent('nt:algo-orders-dirty', { detail: { account: origBook, parentId: placedOrder.id } }))
      emit('submitted', placedOrder, draft)
      return
    }

    // 分支 B：常规单笔直报委托
    const placed = await placeOrder(draft)
    if (placed.id !== draft.clientOrderId || !placed.status) {
      throw new Error('委托响应缺少对应编号或状态')
    }
    rememberSignalOrder(draft, placed)
    settleJournal(draft.clientOrderId)

    // 后端用 200 + status=rejected 表示拒单：不能报「已受理」，也不能布止盈止损告警。
    if (isUnacceptedOrderStatus(placed.status)) {
      const why = placed.reason || '后端未给出原因'
      submitError.value = `委托${orderStatusLabel(placed.status)}：${why}`
      void toast.error(`委托${orderStatusLabel(placed.status)}`, `${sideLabel(draft.side)} ${draft.symbol} · ${why}`)
      void deskNotify(draft.account === 'LIVE' ? '实盘委托未受理' : '模拟委托未受理', `${draft.symbol} · ${why}`, 'warn')
      preview.value = null
      previewOrderId.value = ''
      previewIntentId.value = ''
      void accountStore.refresh()
      void tradeStore.refresh(origBook)
      return
    }

    // 风控可能缩量，回执数量才是真正报出去的数量。
    const placedVolume = placed.volume != null && placed.volume > 0 ? placed.volume : draft.volume
    const cutNote = placedVolume !== draft.volume ? `（风控由 ${draft.volume} 股缩量）` : ''
    const label = `${sideLabel(draft.side)} ${draft.symbol} ${placedVolume} 股${cutNote}`
    submitHint.value = `已受理 ${label} · ${orderStatusLabel(placed.status)}${placed.reason ? `（${placed.reason}）` : ''} · 编号 ${draft.clientOrderId.slice(0, 16)}…`
    void toast.success('委托已受理', `${label} @ ${formatTickPrice(draft.price)}`, {
      symbol: draft.symbol,
      account: draft.account,
      actionLabel: '查看委托 ›',
      onAction: openOrdersReceiptAction,
    })
    void deskNotify(draft.account === 'LIVE' ? '实盘委托已受理' : '模拟委托已受理', label, 'success')

    if (props.mode === 'compact' && origSide === 'buy') {
      void linkAlertRules({
        symbol: origSymbol,
        price: origPrice,
        tp: tpEnabled.value ? Number(tpPct.value) : 0,
        sl: slEnabled.value ? Number(slPct.value) : 0,
      })
      tpEnabled.value = false
      slEnabled.value = false
      tpPct.value = ''
      slPct.value = ''
    }

    formEditedSinceSymbol = false
    preview.value = null
    previewOrderId.value = ''
    previewIntentId.value = ''
    void accountStore.refresh()
    void tradeStore.refresh(origBook)
    emit('submitted', placed, draft)
  } catch (err) {
    const status = (err as { status?: number } | null)?.status
    if (postStarted && status != null && [400, 401, 403, 404, 422].includes(status)) {
      try {
        settleJournal(draft.clientOrderId)
      } catch {
        journalError.value = '本地核对记录未能清除，请先核对原委托'
      }
    }
    const msg = origAlgoMode !== 'direct' ? formatEmsError(err) : messageOf(err)
    if (status === 0) {
      submitError.value = `委托结果未知（网络异常）：编号 ${draft.clientOrderId}，请先核对原单后再决定重试`
      void deskNotify('委托结果待核', draft.clientOrderId, 'warn')
    } else {
      submitError.value = uncertainDraft.value ? `${msg} · 委托结果待核对，请先查原编号` : `委托未受理：${msg}`
      void toast.warn('委托未受理', msg)
    }
  } finally {
    submitting.value = false
  }
}

/** 提交后多久仍查不到，才认定「没有送达」。短于这个时间，原请求可能还在路上。 */
const UNDELIVERED_AFTER_MS = 15_000

async function lookupPending(draft: OrderDraft): Promise<Order | null> {
  const algo = (draft as { algoMode?: string }).algoMode
  if (algo && algo !== 'direct') {
    const parent = (await listAlgoOrders({ account: draft.account })).find((p) => p.parentId === draft.clientOrderId)
    if (!parent) return null
    return {
      id: parent.parentId,
      account: parent.account || draft.account,
      symbol: parent.symbol || draft.symbol,
      side: parent.side || draft.side,
      status: parent.status,
      price: parent.limitPrice,
      volume: parent.totalVolume,
      filled: parent.filledVolume,
      reason: parent.reason,
    }
  }
  try {
    return await getOrder(draft.clientOrderId)
  } catch (err) {
    if ((err as { status?: number } | null)?.status === 404) return null
    throw err
  }
}

async function reconcileSubmission() {
  const draft = uncertainDraft.value
  if (!draft || submitting.value) return
  submitting.value = true
  submitError.value = ''
  try {
    const order = await lookupPending(draft)
    if (!order) {
      // 后端明确没有这笔：以前会永远停在「待核对」，此后一张单都下不了。
      const savedAt = Number((draft as { savedAt?: unknown }).savedAt)
      const age = Number.isFinite(savedAt) && savedAt > 0 ? serverNow() - savedAt : UNDELIVERED_AFTER_MS
      if (age < UNDELIVERED_AFTER_MS) {
        const wait = Math.ceil((UNDELIVERED_AFTER_MS - age) / 1000)
        submitError.value = `后端暂未查到原委托，请 ${wait} 秒后再核对一次`
        return
      }
      settleJournal(draft.clientOrderId)
      submitHint.value = `后端没有编号 ${draft.clientOrderId} 的委托，原请求未送达；已解除锁定，可以重新下单`
      return
    }
    if (order.id !== draft.clientOrderId || !order.status) {
      throw new Error('返回的委托编号或状态无法核实')
    }
    rememberSignalOrder(draft, order)
    settleJournal(draft.clientOrderId)
    submitHint.value = `已核实原委托：${orderStatusLabel(order.status)}`
    void accountStore.refresh()
    void tradeStore.refresh(activeBook.value)
    emit('reconciled', order)
  } catch (err) {
    submitError.value = `${messageOf(err)} · 原委托结果仍未核实，未生成新委托`
  } finally {
    submitting.value = false
  }
}

/* ---------- 反手（compact 持仓票一键卖全可卖 → 预填买回原量） ---------- */

async function reversePosition() {
  if (auth.isViewer() || reversing.value || submitting.value) return
  const pos = positionOf.value
  if (!pos || pos.available == null || pos.available <= 0) return
  if (activeBook.value === 'LIVE' && !liveAllowed.value) return
  submitError.value = ''
  submitHint.value = ''
  syncJournal()
  if (uncertainDraft.value || journalError.value) {
    submitError.value = journalError.value || `已有待核对委托（${uncertainDraft.value?.clientOrderId}），请先核对原单再反手`
    return
  }
  reversing.value = true
  let posted = ''
  try {
    if (!isLive()) {
      submitError.value = '行情推送离线，提交与撤单已锁定'
      return
    }
    const sellPrice = anchorPrice.value ?? (priceOk.value ? priceNum.value : null)
    if (sellPrice == null) {
      submitError.value = '反手缺价格证据：该票暂无现价锚，请先填正限价再点反手'
      return
    }
    const freshErr = checkFreshnessBlock()
    if (freshErr) {
      submitError.value = freshErr
      return
    }
    const sellDraft: OrderDraft = {
      clientOrderId: `reverse-sell-${newUuid()}`,
      account: activeBook.value,
      symbol: form.symbol.trim().toUpperCase(),
      side: 'sell',
      price: sellPrice,
      volume: pos.available,
      source: 'manual',
      operator: auth.operatorName,
      intentId: newUuid(),
    }
    let pv: PreviewReply
    try {
      pv = await previewOrder({
        client_order_id: sellDraft.clientOrderId,
        account_type: sellDraft.account,
        symbol: sellDraft.symbol,
        side: sellDraft.side,
        price: sellDraft.price,
        volume: sellDraft.volume,
        price_type: 'limit',
        source: 'manual',
        operator: sellDraft.operator,
      })
    } catch (err) {
      submitError.value = `反手风控试算未返回，未落单：${messageOf(err)}`
      return
    }
    if (!pv.approved) {
      submitError.value = `反手风控试算未放行${pv.blockRule ? `（${pv.blockRule}）` : ''}：${pv.reason || '未给出原因'}`
      return
    }
    if (sellDraft.account === 'LIVE') {
      const reply = await askConfirm(
        {
          ...sellDraft,
          previewAmount: pv.amount,
          previewFee: pv.fee,
          previewCashDelta: pv.cashDelta,
          previewAdjusted: pv.adjusted,
          previewVolume: pv.volume,
        },
        true,
      )
      if (reply !== 'ok') {
        submitHint.value = '实盘反手确认已作废，委托未提交'
        return
      }
    }
    const pendingRecord = { ...sellDraft, savedAt: serverNow() }
    localStorage.setItem(journalKey.value, JSON.stringify(pendingRecord))
    uncertainDraft.value = pendingRecord
    posted = sellDraft.clientOrderId
    const sold = await placeOrder(sellDraft)
    settleJournal(sellDraft.clientOrderId)
    void tradeStore.refresh(activeBook.value)
    if (isUnacceptedOrderStatus(sold.status)) {
      submitError.value = `反手卖单${orderStatusLabel(sold.status)}：${sold.reason || '后端未给出原因'}，未预填买单`
      return
    }
    void toast.success('反手卖单已受理', `卖出 ${pos.symbol} ${sold.volume ?? pos.available} 股`)
    if (form.symbol.trim().toUpperCase() !== sellDraft.symbol) {
      submitHint.value = '反手卖单已受理；下单条已换到别的证券，未预填买单'
      return
    }
    form.side = 'buy'
    form.price = formatTickPrice(sellPrice)
    form.volume = String(pos.available)
    submitHint.value = '反手卖单已受理；买单已预填（同价同量），请核对后提交'
  } catch (err) {
    const status = (err as { status?: number } | null)?.status
    if (posted && status != null && [400, 401, 403, 404, 422].includes(status)) {
      settleJournal(posted)
      posted = ''
    }
    submitError.value = posted
      ? `反手卖单结果未知：${messageOf(err)}，请先核对原单`
      : `反手卖单未受理：${messageOf(err)}`
  } finally {
    reversing.value = false
  }
}

/* ---------- 全局 Alt+B / Alt+S 已收归 W1-T5 globalShortcutRegistry（禁在组件内挂重复 window keydown，防模态下穿透触发） ---------- */

onMounted(() => {
  clockTimer = setInterval(() => {
    clockMs.value = serverNow()
  }, 1000)
  quoteTimer = setInterval(tickQuote, QUOTE_REFRESH_MS)
})

onBeforeUnmount(() => {
  disposed = true
  if (previewTimer) clearTimeout(previewTimer)
  if (clockTimer) clearInterval(clockTimer)
  if (quoteTimer) clearInterval(quoteTimer)
})

/* ---------- 暴露给宿主的预填/核对方法 ---------- */

function prefill(patch: OrderPrefillPatch) {
  if (patch.symbol !== undefined && patch.symbol !== '') {
    const norm = normalizeCode(patch.symbol) || patch.symbol.trim().toUpperCase()
    if (norm) {
      if (patch.signalContext !== undefined) {
        localSignalCtx.value = patch.signalContext
      } else if (!patch.preserveSignal) {
        localSignalCtx.value = null
      }
      lastSyncedCode = norm
      formEditedSinceSymbol = false
      form.symbol = norm
    }
  } else if (patch.signalContext !== undefined) {
    localSignalCtx.value = patch.signalContext
  }

  if (patch.side === 'buy' || patch.side === 'sell') {
    form.side = patch.side
  }
  if (patch.orderType) {
    const opt = orderTypeOptions.value.find((o) => o.value === patch.orderType)
    if (opt && !opt.disabled) orderType.value = patch.orderType
  }
  if (patch.algoMode) {
    algoMode.value = emsDisabled.value ? 'direct' : normalizeAlgoMode(patch.algoMode)
  }
  if (patch.price !== undefined) {
    if (patch.price === null || patch.price === '') {
      form.price = ''
    } else {
      const n = Number(patch.price)
      form.price = Number.isFinite(n) && n > 0 ? formatTickPrice(n) : ''
    }
  }
  if (patch.volume !== undefined) {
    form.volume = patch.volume === null ? '' : String(patch.volume)
  } else if (patch.signalContext && form.side === 'buy' && suggestedSignalShares.value != null) {
    form.volume = String(suggestedSignalShares.value)
  }
  preview.value = null
  algoPlan.value = null
  algoPlanError.value = ''
  previewOrderId.value = ''
  previewIntentId.value = ''
  previewError.value = ''
  submitError.value = ''
  submitHint.value = ''
}

function resetForm() {
  form.price = ''
  form.volume = ''
  preview.value = null
  algoPlan.value = null
  algoPlanError.value = ''
  previewOrderId.value = ''
  previewIntentId.value = ''
  previewError.value = ''
  submitError.value = ''
  submitHint.value = ''
}

defineExpose({
  prefill,
  reconcileSubmission,
  resetForm,
  triggerManualTrial,
  submitOrder,
})
</script>

<template>
  <div ref="rootEl" class="otc" :class="[`otc--${mode}`, activeBook === 'LIVE' ? 'is-live' : 'is-sim']">
    <div v-if="auth.isViewer()" role="status"><NtBadge tone="warn">观察账号，仅查看</NtBadge></div>
    <!-- 合并单行：报单类型 + Wave 2A 5-Algo EMS 选择器 + compact 内联买一/卖一微行情 -->
    <div class="otc__type-row">
      <div class="otc__type-seg" role="radiogroup" aria-label="报单类型">
        <button
          v-for="opt in orderTypeOptions"
          :key="opt.value"
          type="button"
          role="radio"
          class="otc__type-btn"
          :class="{ 'is-active': orderType === opt.value }"
          :aria-checked="orderType === opt.value"
          :disabled="opt.disabled"
          :title="opt.disabled ? opt.disabledReason : opt.hint"
          @click="selectOrderType(opt)"
        >
          {{ mode === 'dock' ? opt.short : opt.label }}
        </button>
      </div>
      <select
        v-model="algoMode"
        class="otc__ems-select mono"
        :class="{ 'is-active': isEmsMode }"
        aria-label="EMS 算法模式"
        data-testid="ems-algo-select"
        :disabled="emsDisabled"
        :title="emsDisabled ? emsDisabledReason : '选择机构算法执行（TWAP/UVWAP/POV/ICEBERG/LIMIT_SWEEP），直报为单笔限价/市价'"
      >
        <option v-for="opt in EMS_ALGO_OPTIONS" :key="opt.value" :value="opt.value">
          {{ opt.label }}
        </option>
      </select>
      <NtHint
        :text="`当前通道 ${effectiveChannel.toUpperCase()}：价格框支持 ↑/↓ 按最小价位（${tickSize} 元）步进；所有直报与 EMS 算法母单均须过 M08 风控试算与 Fail-Closed 闸门。`"
      />
      <NtBadge v-if="mode !== 'dock' && orderType !== 'limit'" tone="accent">
        {{ orderTypeOptions.find((o) => o.value === orderType)?.short }}
      </NtBadge>
      <NtBadge v-if="mode !== 'dock' && isEmsMode" tone="accent">
        {{ algoMode }}
      </NtBadge>

      <!-- compact 模式：右侧内联 买一 / 卖一 盘口微条（点击直接回填限价，无数据时显 —） -->
      <div v-if="mode === 'compact'" class="otc__l1-ticker mono" aria-label="盘口一档微行情">
        <button
          type="button"
          class="otc__l1-btn otc__l1-btn--bid"
          :disabled="bid1Price == null"
          :title="bid1Price != null ? `买一 ${formatTickPrice(bid1Price)}，点击填入限价` : '暂无买一盘口'"
          @click="applyPriceValue(bid1Price)"
        >
          <span class="otc__l1-lbl">买一</span>
          <strong class="otc__l1-px">{{ bid1Price != null ? formatTickPrice(bid1Price) : '—' }}</strong>
        </button>
        <span class="otc__l1-sep" aria-hidden="true">/</span>
        <button
          type="button"
          class="otc__l1-btn otc__l1-btn--ask"
          :disabled="ask1Price == null"
          :title="ask1Price != null ? `卖一 ${formatTickPrice(ask1Price)}，点击填入限价` : '暂无卖一盘口'"
          @click="applyPriceValue(ask1Price)"
        >
          <span class="otc__l1-lbl">卖一</span>
          <strong class="otc__l1-px">{{ ask1Price != null ? formatTickPrice(ask1Price) : '—' }}</strong>
        </button>
      </div>
    </div>

    <!-- EMS 算法参数微条（仅选中非直报算法时展开，常态 0px 零占位） -->
    <div v-if="isEmsMode" class="otc__algo-params mono" data-testid="ems-params-panel" aria-label="EMS 算法拆单参数">
      <span class="otc__algo-tag">{{ algoMode }}</span>

      <template v-if="algoMode === 'TWAP' || algoMode === 'UVWAP'">
        <label class="otc__algo-field">
          <span>时长</span>
          <select v-model.number="algoDurationMin" class="otc__algo-sel mono" aria-label="算法时长">
            <option :value="5">5m</option>
            <option :value="15">15m</option>
            <option :value="30">30m</option>
            <option :value="60">60m</option>
          </select>
        </label>
        <label class="otc__algo-field">
          <span>间隔</span>
          <select v-model.number="algoSliceIntervalSec" class="otc__algo-sel mono" aria-label="切片间隔">
            <option :value="30">30s</option>
            <option :value="60">60s</option>
            <option :value="120">120s</option>
            <option :value="300">300s</option>
          </select>
        </label>
        <span class="otc__algo-note">约 {{ emsEstimatedSlices }} 片</span>
      </template>

      <template v-else-if="algoMode === 'POV'">
        <label class="otc__algo-field">
          <span>参与率</span>
          <select v-model.number="algoParticipationCap" class="otc__algo-sel mono" aria-label="POV 参与率上限">
            <option :value="0.01">1%</option>
            <option :value="0.02">2%</option>
            <option :value="0.03">3%</option>
            <option :value="0.05">5% (R14上限)</option>
          </select>
        </label>
        <label class="otc__algo-field">
          <span>周期</span>
          <select v-model.number="algoSliceIntervalSec" class="otc__algo-sel mono" aria-label="POV 检测周期">
            <option :value="30">30s</option>
            <option :value="60">60s</option>
          </select>
        </label>
      </template>

      <template v-else-if="algoMode === 'ICEBERG'">
        <label class="otc__algo-field">
          <span>显露股数</span>
          <input
            v-model.number="algoDisplayQty"
            type="number"
            :min="minBuyLot(form.symbol || '600519.SH')"
            :step="minBuyLot(form.symbol || '600519.SH')"
            class="otc__algo-in mono"
            aria-label="冰山显露股数"
          />
        </label>
        <label class="otc__algo-field">
          <span>追价次</span>
          <input v-model.number="algoMaxReprices" type="number" min="0" max="10" class="otc__algo-in mono" aria-label="冰山最大追价次数" />
        </label>
      </template>

      <template v-else-if="algoMode === 'LIMIT_SWEEP'">
        <label class="otc__algo-field">
          <span>扫单型</span>
          <select v-model="algoSweepPriceType" class="otc__algo-sel mono" aria-label="扫单价格类型">
            <option value="best5_cancel">五档剩撤</option>
            <option value="opponent">对手最优</option>
            <option value="limit">保护限价</option>
          </select>
        </label>
        <label class="otc__algo-field">
          <span>激进跳</span>
          <input v-model.number="algoAggressionTicks" type="number" min="0" max="5" class="otc__algo-in mono" aria-label="扫单激进跳数" />
        </label>
      </template>

      <button type="button" class="otc__algo-clear" title="恢复直报模式" @click="algoMode = 'direct'">直报</button>
      <p v-if="emsSliceError" class="otc__algo-err" role="alert" data-testid="ems-slice-error">{{ emsSliceError }}</p>
    </div>

    <!-- 上下文护栏警示条：仅在断线 / 不可撤单锁定期 / 涨跌停越界 / 价格笼子越界时显现（常态 0px 零占位） -->
    <div v-if="!wsOnline" class="otc__guard-bar is-warn" data-testid="ws-stale-lock" role="alert">
      <NtBadge tone="warn">链路离线</NtBadge>
      <span>实时行情推送断开，提交与撤单已锁定</span>
    </div>

    <div v-if="noCancelInfo.active" class="otc__guard-bar is-danger" data-testid="no-cancel-warning" role="alert">
      <NtBadge tone="danger">不可撤单</NtBadge>
      <span class="mono">{{ noCancelInfo.warning }}</span>
    </div>

    <div v-if="limitBandViolation" class="otc__guard-bar is-danger" data-testid="limit-band-warn" role="alert">
      <NtBadge tone="danger">超涨跌停</NtBadge>
      <span class="mono">{{ limitBandViolation.message }}</span>
      <button type="button" class="otc__clamp-btn mono" data-testid="limit-clamp-btn" @click="clampToLimitBand">
        贴限价 {{ formatTickPrice(limitBandViolation.clampPrice) }}
      </button>
    </div>

    <div
      v-else-if="cageViolation"
      class="otc__guard-bar"
      :class="cageViolation.outOfCageAction === 'STAGED_INACTIVE' ? 'is-warn' : 'is-danger'"
      data-testid="price-cage-warn"
      role="alert"
    >
      <NtBadge :tone="cageViolation.outOfCageAction === 'STAGED_INACTIVE' ? 'warn' : 'danger'">
        {{ cageViolation.outOfCageAction === 'STAGED_INACTIVE' ? '暂存未激活' : '超笼废单' }}
      </NtBadge>
      <span class="mono">{{ cageViolation.reason }}</span>
      <button type="button" class="otc__clamp-btn mono" data-testid="cage-clamp-btn" @click="clampToCagePrice">
        贴笼价 {{ formatTickPrice(cageViolation.clampPrice) }}
      </button>
    </div>

    <form class="otc__form" @submit.prevent="submitOrder">
      <!-- 买卖方向切换（dock 顶部由外部/内置共用；compact/full 内置双色锚） -->
      <div v-if="mode !== 'dock'" class="otc__side" role="group" aria-label="买卖方向">
        <button
          type="button"
          class="otc__side-btn otc__side-btn--buy"
          :class="{ 'is-active': form.side === 'buy' }"
          :aria-pressed="form.side === 'buy'"
          :title="enableHotkeys ? '买入（Alt+B 合法即提交）' : '买入方向'"
          @click="form.side = 'buy'"
        >
          <span>买入</span>
          <kbd v-if="enableHotkeys" class="otc__kbd">Alt+B</kbd>
        </button>
        <button
          type="button"
          class="otc__side-btn otc__side-btn--sell"
          :class="{ 'is-active': form.side === 'sell' }"
          :aria-pressed="form.side === 'sell'"
          :title="enableHotkeys ? '卖出（Alt+S 合法即提交，F10 归还基本面）' : '卖出方向'"
          @click="form.side = 'sell'"
        >
          <span>卖出</span>
          <kbd v-if="enableHotkeys" class="otc__kbd">Alt+S</kbd>
        </button>
      </div>

      <!-- 代码输入（dock 模式下代码由上方标的头统一持有，不重复占格） -->
      <div v-if="mode !== 'dock'" class="otc__field otc__field--symbol">
        <NtInput
          v-model="form.symbol"
          label="代码"
          placeholder="600519.SH"
          mono
          :invalid="touched && !symbolOk"
        />
        <div v-if="mode === 'full' && echoOk" class="otc__echo" title="名称回显：显「名称未返回」时请人工二读代码">
          <SymbolName :code="form.symbol" mode="inline" :clickable="false" />
        </div>
      </div>

      <!-- 价格输入 + ↑/↓ Tick 键盘步进 -->
      <div class="otc__field otc__field--price">
        <label class="otc__label">
          <span>{{ orderType === 'limit' ? '限价 (元)' : '保护/参考价 (元)' }}</span>
          <span class="otc__tick-tag mono">±{{ tickSize }}</span>
        </label>
        <span class="otc__input-shell" :class="{ 'is-invalid': touched && !priceOk }">
          <input
            v-model="form.price"
            type="number"
            :step="tickSize"
            min="0"
            class="otc__num-in mono"
            :placeholder="formatTickPrice(0)"
            aria-label="委托价格"
            :aria-invalid="touched && !priceOk"
            @keydown="onPriceKeydown"
          />
          <span class="otc__steppers" aria-hidden="true">
            <button
              type="button"
              class="otc__step-btn"
              tabindex="-1"
              title="上调 1 跳 (↑)"
              @click="onPriceKeydown({ key: 'ArrowUp', preventDefault: () => {} } as KeyboardEvent)"
            >▲</button>
            <button
              type="button"
              class="otc__step-btn"
              tabindex="-1"
              title="下调 1 跳 (↓)"
              @click="onPriceKeydown({ key: 'ArrowDown', preventDefault: () => {} } as KeyboardEvent)"
            >▼</button>
          </span>
        </span>
      </div>

      <!-- 股数输入 -->
      <div class="otc__field otc__field--vol">
        <label class="otc__label">
          <span>数量 (股)</span>
          <NtHint :text="`当前板块规则：${volumePlaceholder}`" />
        </label>
        <span class="otc__input-shell" :class="{ 'is-invalid': touched && !volumeOk }">
          <input
            v-model="form.volume"
            type="number"
            step="1"
            min="0"
            class="otc__num-in mono"
            :placeholder="String(minBuyLot(form.symbol || '600519.SH'))"
            aria-label="委托数量"
            :aria-invalid="touched && !volumeOk"
          />
        </span>
      </div>

      <!-- 占权益速览（dock 模式同排展示） -->
      <div v-if="mode === 'dock'" class="otc__field otc__field--weight">
        <span class="otc__label otc__label--right">占权益</span>
        <strong class="otc__weight mono">{{ orderWeightText }}</strong>
      </div>

      <!-- compact / full 主提交按钮与输入同排右对齐，Tab 顺序与视觉一致 -->
      <div v-if="mode !== 'dock'" class="otc__actions">
        <NtButton
          type="submit"
          variant="primary"
          size="md"
          :loading="submitting"
          :disabled="!canSubmit"
          :disabled-reason="submitBlock"
        >
          提交委托
        </NtButton>
      </div>

      <!-- 第 2 排工具带：compact 模式下左右平衡排布快捷价位与仓位/R倍数/反手；dock/full 保持各自独立行 -->
      <div class="otc__tools-row">
        <!-- 快捷填价条（涨停扫板 / 卖一+1跳 / 对手价 / 现价 / 跌停卖） -->
        <div class="otc__quick-row" role="group" aria-label="快捷价格">
          <button
            v-if="!(mode === 'dock' && form.side === 'sell')"
            type="button"
            class="otc__qbtn otc__qbtn--up mono"
            :disabled="limitAnchor == null"
            :title="limitAnchor ? `填入当日涨停价 ${formatTickPrice(limitAnchor.up)}` : '暂无涨停价数据'"
            @click="applyPriceValue(limitAnchor?.up ?? null)"
          >
            涨停扫板<span v-if="limitAnchor && mode !== 'dock'"> {{ formatTickPrice(limitAnchor.up) }}</span>
          </button>
          <button
            v-if="mode === 'dock' && form.side === 'sell'"
            type="button"
            class="otc__qbtn otc__qbtn--down mono"
            data-testid="panic-limit-down-btn"
            :disabled="limitAnchor == null"
            :title="limitAnchor ? `恐慌核按钮：按跌停价 ${formatTickPrice(limitAnchor.down)} 预填卖单` : '暂无跌停价数据'"
            @click="applyPriceValue(limitAnchor?.down ?? null)"
          >
            跌停卖
          </button>
          <button
            type="button"
            class="otc__qbtn mono"
            :disabled="ask1PlusTickPrice == null"
            :title="ask1PlusTickPrice ? `卖一价 + 1 跳（${formatTickPrice(ask1PlusTickPrice)}）` : '暂无实时卖一盘口'"
            @click="applyPriceValue(ask1PlusTickPrice)"
          >
            卖一+1跳
          </button>
          <button
            type="button"
            class="otc__qbtn mono"
            :disabled="opponentPrice == null"
            :title="opponentPrice ? `${form.side === 'buy' ? '卖一' : '买一'}对手价 ${formatTickPrice(opponentPrice)}` : '暂无实时对手盘口'"
            @click="applyPriceValue(opponentPrice)"
          >
            对手价<span v-if="opponentPrice != null && mode !== 'dock'"> {{ formatTickPrice(opponentPrice) }}</span>
          </button>
          <button
            v-if="anchorPrice != null"
            type="button"
            class="otc__qbtn mono"
            :title="`填入最新价 ${formatTickPrice(anchorPrice)}`"
            @click="applyPriceValue(anchorPrice)"
          >
            现价 {{ formatTickPrice(anchorPrice) }}
          </button>
          <button
            v-if="mode !== 'dock' && limitAnchor != null"
            type="button"
            class="otc__qbtn otc__qbtn--down mono"
            :title="`填入当日跌停价 ${formatTickPrice(limitAnchor.down)}`"
            @click="applyPriceValue(limitAnchor.down)"
          >
            跌停 {{ formatTickPrice(limitAnchor.down) }}
          </button>
        </div>

        <!-- 仓位快捷分档（[1/4, 1/3, 1/2, 全仓/全清]，费用缓冲最大可买） -->
        <div class="otc__frac-row" role="group" aria-label="仓位快捷比例">
          <span
            v-for="item in FRACTIONS"
            :key="item.label"
            class="otc__frac-wrap"
            :title="fractionTitle(item.pct)"
            :aria-label="fractionTitle(item.pct)"
            :tabindex="!fractionShares(item.pct).shares ? 0 : undefined"
          >
            <button
              type="button"
              class="otc__frac-btn mono"
              :disabled="!fractionShares(item.pct).shares"
              @click="applyFraction(item.pct)"
            >
              {{ item.pct === 1 ? (form.side === 'sell' ? '全清' : '全仓') : item.label }}
            </button>
          </span>

          <button
            v-if="mode === 'dock' && form.side === 'buy' && suggestedSignalShares != null"
            type="button"
            class="otc__frac-btn otc__frac-btn--suggest mono"
            :title="`按信号建议仓位 ${(signalPositionPct! * 100).toFixed(1)}% 折算 → ${suggestedSignalShares} 股`"
            @click="form.volume = String(suggestedSignalShares)"
          >
            建议 {{ suggestedSignalShares }}
          </button>

          <!-- compact 模式：TP/SL R 倍数联动 -->
          <div v-if="mode === 'compact' && form.side === 'buy'" class="otc__rr" role="group" aria-label="止盈止损联动">
            <label class="otc__rr-cell">
              <input v-model="tpEnabled" type="checkbox" />
              <span>止盈</span>
              <input v-if="tpEnabled" v-model="tpPct" type="number" step="0.5" placeholder="%" class="otc__rr-in mono" />
            </label>
            <label class="otc__rr-cell">
              <input v-model="slEnabled" type="checkbox" />
              <span>止损</span>
              <input v-if="slEnabled" v-model="slPct" type="number" step="0.5" placeholder="%" class="otc__rr-in mono" />
            </label>
            <span v-if="riskReward != null" class="otc__rr-val mono" :class="{ 'is-warn': riskReward < 1 }">
              R {{ riskReward.toFixed(1) }}
            </span>
          </div>

          <!-- compact 模式：持仓反手 -->
          <NtButton
            v-if="mode === 'compact' && positionOf && positionOf.available != null && positionOf.available > 0"
            type="button"
            variant="quiet"
            size="sm"
            :loading="reversing"
            :disabled="reversing || auth.isViewer() || (activeBook === 'LIVE' && !liveAllowed)"
            title="反手：卖全可卖 → 买回原量（两步显式，卖单受理后买单预填待确认）"
            @click="reversePosition"
          >
            反手
          </NtButton>
        </div>
      </div>

      <!-- dock 模式：按单笔愿亏定仓 -->
      <div v-if="mode === 'dock' && form.side === 'buy'" class="otc__risk-size">
        <label class="otc__rs-f">
          <span>愿亏</span>
          <input v-model="riskForm.amount" type="number" step="100" min="0" class="mono" aria-label="单笔愿亏金额（元）" />
          <span>元</span>
        </label>
        <label class="otc__rs-f">
          <span>止损</span>
          <strong v-if="signalStop != null && signalStop > 0" class="mono">{{ price(signalStop, form.symbol) }}</strong>
          <input v-else v-model="riskForm.stop" type="number" :step="tickSize" min="0" class="mono" placeholder="0.00" aria-label="止损价（元）" />
        </label>
        <span class="otc__rs-out mono">
          <template v-if="riskSize && riskSize.shares > 0">→ {{ riskSize.shares }} 股</template>
          <template v-else-if="riskSize">→ 不足一手</template>
          <template v-else>→ —</template>
        </span>
        <button
          type="button"
          class="otc__qbtn"
          :disabled="!riskSize || riskSize.shares <= 0"
          @click="applyRiskSize"
        >
          填入
        </button>
        <NtHint text="股数 = 单笔愿亏 ÷ (限价 − 止损)，按板块手数向下取整，超可用资金按资金封顶。" />
      </div>

      <!-- dock 显式两段风控确认按钮（--nt-on-up / --nt-on-down 方向语义） -->
      <div v-if="mode === 'dock'" class="otc__actions" :class="{ 'has-plan': showPlanAction }">
        <NtButton
          type="button"
          variant="ghost"
          size="md"
          block
          class="otc__btn-trial"
          :loading="previewing"
          :disabled="previewing || submitting || auth.isViewer() || Boolean(externalBlock)"
          @click="triggerManualTrial"
        >
          ① 风控试算
        </NtButton>
        <NtButton
          type="submit"
          variant="primary"
          size="md"
          block
          class="otc__btn-confirm"
          :class="form.side === 'buy' ? 'is-buy-cta' : 'is-sell-cta'"
          :loading="submitting"
          :disabled="!canSubmit"
          :disabled-reason="submitBlock"
        >
          ② 确认{{ activeBook === 'LIVE' ? '实盘' : '模拟' }}{{ isEmsMode ? algoMode : '' }}{{ sideLabel(form.side) }}
        </NtButton>
        <NtButton
          v-if="showPlanAction"
          type="button"
          variant="quiet"
          size="md"
          class="otc__btn-plan"
          :loading="planBusy"
          :disabled="planBusy || auth.isViewer()"
          title="按规则价格生成 L2 条件巡航单草稿"
          @click="emit('plan-request')"
        >
          转L2
        </NtButton>
      </div>
    </form>

    <!-- T+1 四分账（总持 / 可卖 / 今冻 / 在途卖冻） -->
    <div v-if="t1Split" class="otc__t1-strip mono" data-testid="t1-split" aria-label="T+1 持仓分账">
      <span>总持 <strong>{{ t1Split.total ?? '—' }}</strong></span>
      <span>可卖 <strong class="is-ok-txt">{{ t1Split.available ?? '—' }}</strong></span>
      <span>今冻 <strong>{{ t1Split.todayFrozen ?? '—' }}</strong></span>
      <span>在途卖冻 <strong>{{ t1Split.pendingSellFrozen }}</strong></span>
    </div>

    <!-- 资金与持仓参考行 + ¥5 最低佣金摩擦提示 -->
    <div v-if="mode === 'dock'" class="otc__bp-strip mono" aria-label="购买力速览">
      <span>可用 <strong>{{ effCash != null ? compactAmount(effCash) : '—' }}</strong></span>
      <span>{{ form.side === 'sell' ? '可卖' : '可买' }} <strong>{{ availableShares != null ? `${availableShares}股` : '—' }}</strong></span>
      <span>预估 <strong>{{ estimate != null ? compactAmount(estimate) : '—' }}</strong></span>
      <span
        v-if="commissionFriction.hitsMinFloor"
        class="otc__friction-pill"
        data-testid="min-commission-hint"
        :title="commissionFriction.warning"
      >
        ¥5低佣({{ commissionFriction.effectiveRate != null ? `${(commissionFriction.effectiveRate * 100).toFixed(2)}%` : '—' }})
      </span>
    </div>
    <div v-else-if="mode === 'full'" class="otc__quote-line mono">
      <span>可用 <strong>{{ amount(effCash) }}</strong></span>
      <span>预估 <strong>{{ estimate == null ? '—' : amount(estimate) }}</strong></span>
      <span>{{ form.side === 'sell' ? '可卖' : '可买' }} <strong>{{ availableShares == null ? '—' : `${availableShares} 股` }}</strong></span>
      <span
        v-if="commissionFriction.hitsMinFloor"
        class="otc__friction-pill"
        data-testid="min-commission-hint"
        :title="commissionFriction.warning"
      >
        {{ commissionFriction.warning }}
      </span>
      <span v-if="positionOf">
        持仓现价 <strong>{{ price(positionOf.lastPrice, form.symbol) }}</strong>
        / 成本 <strong>{{ price(positionOf.avgCost, form.symbol) }}</strong>
        / 可卖 <strong>{{ positionOf.available ?? '—' }}</strong>
      </span>
    </div>

    <!-- 信号上下文条（若绑定信号） -->
    <p v-if="localSignalCtx" class="otc__signal-bar mono">
      <NtBadge tone="accent">信号 {{ localSignalCtx.signalId || '—' }}</NtBadge>
      <span>策略版本 {{ localSignalCtx.strategyVersionId || '—' }}</span>
      <span>{{ localSignalCtx.book || '—' }}</span>
      <span>有效至 {{ formatDateTime(localSignalCtx.validUntil) || '—' }}</span>
    </p>

    <!-- EMS 算法拆单计划预览（含 cageClamped 徽标） -->
    <section
      v-if="isEmsMode && (algoPlan || algoPlanError)"
      class="otc__algo-preview mono"
      :class="{ 'is-error': Boolean(algoPlanError) }"
      data-testid="ems-plan-preview"
      aria-live="polite"
    >
      <template v-if="algoPlanError">
        <span class="is-bad-txt">{{ algoPlanError }}</span>
      </template>
      <template v-else-if="algoPlan">
        <div class="otc__algo-preview-head">
          <span>{{ algoPlan.algo }} 计划：共 <strong>{{ algoPlan.sliceCount ?? algoPlan.slices.length }}</strong> 片 · 总 {{ algoPlan.totalVolume ?? volumeNum }} 股</span>
          <NtBadge v-if="algoCageClamped" tone="warn" data-testid="algo-cage-clamped">已贴笼价</NtBadge>
        </div>
      </template>
    </section>

    <!-- M08 风控试算结果条 -->
    <section
      v-if="preview || previewing || previewError"
      class="otc__preview mono"
      :class="{ 'is-blocked': Boolean(previewBlocked), 'is-ok': Boolean(preview?.approved) }"
      aria-live="polite"
    >
      <template v-if="previewing && !preview">M08 风控试算中…</template>
      <template v-else-if="previewError">试算不可用：{{ previewError }}</template>
      <template v-else-if="preview">
        <div class="otc__preview-line">
          <span :class="preview.approved ? 'is-ok-txt' : 'is-bad-txt'">
            {{
              preview.approved
                ? `试算放行${preview.adjusted && preview.volume != null ? `（缩量至 ${preview.volume} 股）` : ''}`
                : `试算拦截${mode !== 'dock' && preview.blockRule ? ` ${preview.blockRule}` : ''}`
            }}
          </span>
          <span>金额 {{ amount(preview.amount) }}</span>
          <span>费用 {{ amount(preview.fee) }}</span>
          <span :class="pnlClass(preview.cashDelta)">现金 {{ amount(preview.cashDelta) }}</span>
        </div>
        <p v-if="mode !== 'dock' && !preview.approved && preview.reason" class="otc__preview-reason">{{ preview.reason }}</p>
        <p v-if="previewFailedHits.length" class="otc__preview-fails">
          未过规则：
          <span v-for="hit in previewFailedHits" :key="hit.code" class="otc__fail-item">
            {{ hit.code }} {{ hit.name }}<template v-if="hit.detail">：{{ hit.detail }}</template>
          </span>
        </p>
        <p v-if="previewUnchecked.length" class="otc__preview-reason">
          <span v-for="hit in previewUnchecked" :key="hit.code">{{ hit.code }} {{ hit.detail }}；</span>
        </p>
      </template>
    </section>

    <!-- 待核原委托兜底按钮 -->
    <div v-if="uncertainDraft" class="otc__reconcile">
      <span class="mono">待核原单 {{ uncertainDraft.clientOrderId }}</span>
      <NtButton size="sm" :loading="submitting" @click="reconcileSubmission">核对原委托结果</NtButton>
    </div>

    <p v-if="mode === 'dock' && previewBlocked" class="otc__dock-result" role="alert">
      {{ dockRejection }}
    </p>
    <NtErrorGuide v-else-if="submitError" :error="submitError" />
    <p v-else-if="submitHint" class="otc__hint" role="status">{{ submitHint }}</p>
    <p v-else-if="submitBlock && touched" class="otc__hint otc__hint--warn" role="alert">{{ submitBlock }}</p>
  </div>
</template>

<style scoped>
.otc {
  container-type: inline-size;
  display: flex;
  flex-direction: column;
  gap: 8px;
  min-width: 0;
}

.otc--dock {
  gap: 4px;
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

/* ── 报单类型选择器 + compact 盘口微条 ───────────────────────────────────── */
.otc__type-row {
  display: flex;
  align-items: center;
  gap: 6px 8px;
  flex-wrap: wrap;
  min-width: 0;
}

.otc--dock .otc__type-row {
  gap: 4px;
  flex-wrap: nowrap;
}

.otc__type-seg {
  display: inline-flex;
  align-items: center;
  gap: 2px;
  padding: 2px;
  border-radius: var(--nt-radius-m);
  background: var(--nt-bg-0);
  box-shadow: inset 0 0 0 1px var(--nt-border-1);
  min-width: 0;
  max-width: 100%;
  overflow-x: auto;
  scrollbar-width: none;
}

.otc__type-seg::-webkit-scrollbar {
  display: none;
}

.otc--dock .otc__type-seg {
  flex: 1 1 auto;
  min-width: 0;
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  overflow-x: visible;
}

.otc__ems-select {
  height: 24px;
  padding: 0 6px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-m);
  background: var(--nt-bg-0);
  color: var(--nt-text-2);
  font-size: var(--nt-fs-micro);
  font-weight: 600;
  flex-shrink: 0;
  cursor: pointer;
}

.otc--dock .otc__ems-select {
  height: 22px;
  max-width: 92px;
  padding: 0 4px;
}

.otc__ems-select.is-active {
  border-color: var(--nt-accent-border);
  background: var(--nt-accent-soft);
  color: var(--nt-accent);
}

.otc__ems-select:disabled {
  opacity: 0.45;
  cursor: not-allowed;
}

.otc__ems-select:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 1px;
}

.otc__algo-err {
  flex: 1 1 100%;
  margin: 2px 0 0;
  font-size: var(--nt-fs-micro);
  color: var(--nt-danger);
}

.otc__guard-bar {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 4px 6px;
  padding: 3px 6px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  font-size: var(--nt-fs-micro);
  line-height: 1.3;
  color: var(--nt-text-1);
}

.otc__guard-bar.is-warn {
  border-color: color-mix(in srgb, var(--nt-warn) 48%, var(--nt-border-1));
  background: var(--nt-warn-soft);
  color: var(--nt-warn);
}

.otc__guard-bar.is-danger {
  border-color: color-mix(in srgb, var(--nt-danger) 55%, var(--nt-border-1));
  background: var(--nt-danger-soft);
  color: var(--nt-danger);
}

.otc__clamp-btn {
  margin-left: auto;
  height: 20px;
  padding: 0 6px;
  border: 1px solid currentColor;
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-1);
  color: inherit;
  font-size: var(--nt-fs-micro);
  font-weight: 600;
  white-space: nowrap;
  cursor: pointer;
}

.otc__clamp-btn:hover {
  background: var(--nt-bg-2);
}

.otc__t1-strip {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
  padding: 2px 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-bg-0);
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  white-space: nowrap;
  overflow-x: auto;
  scrollbar-width: none;
}

.otc__t1-strip::-webkit-scrollbar {
  display: none;
}

.otc__t1-strip strong {
  color: var(--nt-text-1);
  font-weight: 600;
}

.otc__friction-pill {
  color: var(--nt-warn);
  font-size: var(--nt-fs-micro);
  font-weight: 600;
  white-space: nowrap;
}

.otc__algo-preview {
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: 4px 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-accent-border);
  background: var(--nt-accent-soft);
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-1);
}

.otc__algo-preview.is-error {
  border-color: color-mix(in srgb, var(--nt-danger) 55%, var(--nt-border-1));
  background: var(--nt-danger-soft);
}

.otc__algo-preview-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
}

.otc__btn-confirm.is-buy-cta:not(:disabled) {
  background: var(--nt-up);
  border-color: var(--nt-up);
  color: var(--nt-on-up);
}

.otc__btn-confirm.is-sell-cta:not(:disabled) {
  background: var(--nt-down);
  border-color: var(--nt-down);
  color: var(--nt-on-down);
}

.otc__algo-params {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px 10px;
  padding: 4px 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-accent-border);
  background: var(--nt-accent-soft);
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
}

.otc__algo-tag {
  font-weight: 600;
  color: var(--nt-accent);
}

.otc__algo-field {
  display: inline-flex;
  align-items: center;
  gap: 4px;
}

.otc__algo-sel,
.otc__algo-in {
  height: 20px;
  padding: 0 4px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-0);
  color: var(--nt-text-1);
  font-size: var(--nt-fs-micro);
}

.otc__algo-in {
  width: 42px;
}

.otc__algo-note {
  color: var(--nt-text-3);
}

.otc__algo-clear {
  margin-left: auto;
  height: 20px;
  padding: 0 6px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-1);
  color: var(--nt-text-2);
  font: inherit;
  font-size: var(--nt-fs-micro);
  cursor: pointer;
}

.otc__algo-clear:hover {
  color: var(--nt-text-1);
  border-color: var(--nt-border-2);
}

.otc__type-btn {
  height: 22px;
  padding: 0 8px;
  border: 0;
  border-radius: var(--nt-radius-s);
  background: transparent;
  color: var(--nt-text-3);
  font: inherit;
  font-size: var(--nt-fs-caption);
  font-weight: 500;
  white-space: nowrap;
  flex-shrink: 0;
  cursor: pointer;
  transition:
    background var(--nt-transition),
    color var(--nt-transition);
}

.otc--dock .otc__type-btn {
  height: 20px;
  padding: 0 3px;
  font-size: var(--nt-fs-micro);
  text-align: center;
  overflow: hidden;
  text-overflow: ellipsis;
}

.otc--dock .otc__algo-btn {
  height: 20px;
  padding: 0 5px;
}

.otc__type-btn:hover:not(:disabled) {
  color: var(--nt-text-1);
  background: var(--nt-bg-2);
}

.otc__type-btn.is-active {
  color: var(--nt-text-0);
  background: var(--nt-bg-3);
}

.otc__type-btn:disabled {
  opacity: 0.4;
  cursor: not-allowed;
}

.otc__type-btn:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 1px;
}

/* compact 内联 买一/卖一 微行情 */
.otc__l1-ticker {
  margin-left: auto;
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 24px;
  padding: 0 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
  font-size: var(--nt-fs-micro);
  white-space: nowrap;
  flex-shrink: 0;
}

.otc__l1-btn {
  display: inline-flex;
  align-items: baseline;
  gap: 4px;
  padding: 1px 4px;
  border: 0;
  border-radius: var(--nt-radius-s);
  background: transparent;
  color: var(--nt-text-2);
  font: inherit;
  cursor: pointer;
  transition:
    background var(--nt-transition),
    color var(--nt-transition);
}

.otc__l1-btn:hover:not(:disabled) {
  background: var(--nt-bg-2);
}

.otc__l1-btn:disabled {
  cursor: default;
}

.otc__l1-btn:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 1px;
}

.otc__l1-lbl {
  color: var(--nt-text-3);
}

.otc__l1-px {
  font-weight: 600;
  color: var(--nt-text-1);
}

.otc__l1-btn--bid:not(:disabled) .otc__l1-px {
  color: var(--nt-up);
}

.otc__l1-btn--ask:not(:disabled) .otc__l1-px {
  color: var(--nt-down);
}

.otc__l1-sep {
  color: var(--nt-border-2);
}

/* ── 主表单布局：按 mode 精准分流 ────────────────────────────────────────── */
.otc__form {
  display: flex;
  flex-direction: column;
  gap: 8px;
  min-width: 0;
}

.otc--compact .otc__form {
  display: grid;
  grid-template-columns: auto minmax(84px, 136px) minmax(84px, 1fr) minmax(84px, 1fr) auto;
  align-items: end;
  gap: 8px;
}

.otc--full .otc__form {
  display: grid;
  grid-template-columns: auto minmax(140px, 1.2fr) minmax(130px, 1fr) minmax(120px, 1fr) auto;
  align-items: end;
  gap: 8px 12px;
}

.otc--dock .otc__form {
  display: grid;
  grid-template-columns: minmax(0, 1fr) minmax(0, 1fr) minmax(52px, auto);
  align-items: end;
  gap: 4px 6px;
}

.otc__tools-row {
  display: contents;
}

.otc--compact .otc__tools-row {
  grid-column: 1 / -1;
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 8px;
  padding-top: 8px;
  border-top: 1px solid var(--nt-border-0);
}

.otc--dock .otc__quick-row,
.otc--dock .otc__frac-row,
.otc--dock .otc__risk-size,
.otc--dock .otc__actions {
  grid-column: 1 / -1;
}

.otc--full .otc__quick-row,
.otc--full .otc__frac-row {
  grid-column: 1 / -1;
}

/* ── 买卖双色分段胶囊（与 32px 输入框基线严丝合缝） ──────────────────────── */
.otc__side {
  display: inline-flex;
  align-items: center;
  gap: 2px;
  height: 32px;
  padding: 2px;
  border-radius: var(--nt-radius-m);
  background: var(--nt-bg-0);
  box-shadow: inset 0 0 0 1px var(--nt-border-1);
  flex-shrink: 0;
}

.otc__side-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 5px;
  height: 28px;
  padding: 0 10px;
  border: 1px solid transparent;
  border-radius: var(--nt-radius-s);
  background: transparent;
  font: inherit;
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  white-space: nowrap;
  flex-shrink: 0;
  cursor: pointer;
  transition:
    background var(--nt-transition),
    border-color var(--nt-transition),
    color var(--nt-transition);
}

.otc--compact .otc__side-btn {
  padding: 0 10px;
}

.otc__side-btn--buy {
  color: var(--nt-up);
}

.otc__side-btn--buy:hover:not(.is-active) {
  background: var(--nt-up-soft);
}

.otc__side-btn--buy.is-active {
  background: var(--nt-up);
  color: var(--nt-on-up);
  border-color: transparent;
}

.otc__side-btn--sell {
  color: var(--nt-down);
}

.otc__side-btn--sell:hover:not(.is-active) {
  background: var(--nt-down-soft);
}

.otc__side-btn--sell.is-active {
  background: var(--nt-down);
  color: var(--nt-on-down);
  border-color: transparent;
}

.otc__side-btn:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.otc__kbd {
  font-family: var(--nt-font-mono);
  font-size: var(--nt-fs-micro);
  line-height: 1;
  padding: 2px 4px;
  border-radius: var(--nt-radius-s);
  border: 1px solid currentColor;
}

/* ── 字段与数值步进外壳（focus-within 独占轮廓） ─────────────────────────── */
.otc__field {
  display: flex;
  flex-direction: column;
  gap: 4px;
  min-width: 0;
}

.otc__field--symbol {
  min-width: 0;
}

.otc__echo {
  font-size: var(--nt-fs-micro);
  line-height: 16px;
}

.otc__label {
  display: inline-flex;
  align-items: center;
  justify-content: space-between;
  gap: 4px;
  font-size: var(--nt-fs-caption);
  line-height: 16px;
  color: var(--nt-text-3);
  white-space: nowrap;
}

.otc__label--right {
  justify-content: flex-end;
}

.otc__tick-tag {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.otc__input-shell {
  display: flex;
  align-items: center;
  height: 32px;
  padding: 0 4px 0 10px;
  border-radius: var(--nt-ctl-radius, var(--nt-radius-m));
  background: var(--nt-field-bg, var(--nt-bg-0));
  border: 1px solid var(--nt-field-border, var(--nt-border-1));
  transition: border-color var(--nt-transition);
}

.otc--dock .otc__field {
  gap: 2px;
}

.otc--dock .otc__label {
  font-size: var(--nt-fs-micro);
  line-height: 14px;
}

.otc--dock .otc__input-shell {
  height: 28px;
  padding: 0 3px 0 8px;
}

.otc__input-shell:focus-within {
  border-color: var(--nt-accent);
  box-shadow: 0 0 0 2px var(--nt-focus-ring);
}

.otc__input-shell.is-invalid {
  border-color: var(--nt-danger);
}

.otc__num-in {
  flex: 1 1 auto;
  width: 0;
  min-width: 0;
  height: 100%;
  padding: 0;
  border: 0;
  background: transparent;
  color: var(--nt-text-1);
  font-size: var(--nt-fs-panel);
  outline: none;
}

.otc--dock .otc__num-in {
  font-size: var(--nt-fs-body);
  font-weight: 600;
}

.otc__steppers {
  display: flex;
  flex-direction: column;
  gap: 1px;
  margin-left: 4px;
}

.otc__step-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 16px;
  height: 12px;
  padding: 0;
  border: 0;
  border-radius: var(--nt-radius-s);
  background: transparent;
  color: var(--nt-text-3);
  font-size: var(--nt-fs-micro);
  line-height: 1;
  cursor: pointer;
}

.otc__step-btn:hover {
  background: var(--nt-bg-2);
  color: var(--nt-text-1);
}

.otc__weight {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  height: 32px;
  font-size: var(--nt-fs-body);
  font-weight: 600;
  color: var(--nt-accent);
  white-space: nowrap;
}

.otc--dock .otc__weight {
  height: 28px;
}

.otc--dock .otc__step-btn {
  height: 11px;
}

/* ── 快捷价位 & 仓位比例条 ───────────────────────────────────────────────── */
.otc__quick-row,
.otc__frac-row {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
}

.otc--dock .otc__quick-row,
.otc--dock .otc__frac-row {
  gap: 4px;
  flex-wrap: nowrap;
  min-width: 0;
}

.otc--dock .otc__quick-row .otc__qbtn {
  flex: 1 1 auto;
  min-width: 0;
  height: 22px;
  justify-content: center;
  padding: 0 4px;
  overflow: hidden;
  text-overflow: ellipsis;
}

.otc--dock .otc__frac-wrap {
  flex: 1 1 0;
  min-width: 0;
}

.otc--dock .otc__frac-wrap > .otc__frac-btn {
  width: 100%;
  height: 22px;
  justify-content: center;
  padding: 0 4px;
}

.otc--dock .otc__frac-btn--suggest {
  flex: 0 1 auto;
  width: auto;
  min-width: 0;
  height: 22px;
  justify-content: center;
  padding: 0 6px;
}

.otc__qbtn,
.otc__frac-btn {
  display: inline-flex;
  align-items: center;
  height: 24px;
  padding: 0 8px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-2);
  color: var(--nt-text-2);
  font-size: var(--nt-fs-micro);
  font-weight: 500;
  white-space: nowrap;
  flex-shrink: 0;
  cursor: pointer;
  transition:
    background var(--nt-transition),
    border-color var(--nt-transition),
    color var(--nt-transition);
}

.otc__qbtn:hover:not(:disabled),
.otc__frac-btn:hover:not(:disabled) {
  background: var(--nt-bg-3);
  border-color: var(--nt-border-2);
  color: var(--nt-text-1);
}

.otc__qbtn--up:not(:disabled) {
  color: var(--nt-up);
  border-color: color-mix(in srgb, var(--nt-up) 35%, var(--nt-border-1));
  background: var(--nt-up-soft);
}

.otc__qbtn--down:not(:disabled) {
  color: var(--nt-down);
  border-color: color-mix(in srgb, var(--nt-down) 35%, var(--nt-border-1));
  background: var(--nt-down-soft);
}

.otc__qbtn:disabled,
.otc__frac-btn:disabled {
  opacity: 0.42;
  cursor: not-allowed;
}

.otc__qbtn:focus-visible,
.otc__frac-btn:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 1px;
}

.otc__frac-wrap {
  display: inline-flex;
}

/* ── compact R 倍数联动 ──────────────────────────────────────────────────── */
.otc__rr {
  display: inline-flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px 8px;
  padding-left: 8px;
  margin-left: 2px;
  border-left: 1px solid var(--nt-border-1);
  min-width: 0;
}

.otc__rr-cell {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
  white-space: nowrap;
  cursor: pointer;
}

.otc__rr-in {
  width: 48px;
  height: 22px;
  padding: 0 6px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-0);
  color: var(--nt-text-1);
  font-size: var(--nt-fs-caption);
}

.otc__rr-val {
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  color: var(--nt-text-2);
  white-space: nowrap;
}

.otc__rr-val.is-warn {
  color: var(--nt-warn);
}

/* ── dock 风险定仓条 ─────────────────────────────────────────────────────── */
.otc__risk-size {
  display: flex;
  flex-wrap: nowrap;
  align-items: center;
  gap: 4px;
  padding: 3px 6px;
  border-radius: var(--nt-radius-m);
  background: var(--nt-bg-0);
  border: 1px solid var(--nt-border-0);
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  min-width: 0;
}

.otc__rs-f {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  white-space: nowrap;
  flex-shrink: 0;
}

.otc__rs-f input {
  width: 8ch;
  appearance: textfield;
  height: 20px;
  padding: 0 4px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-1);
  color: var(--nt-text-1);
  font-size: var(--nt-fs-micro);
  outline: none;
}

.otc__rs-f:nth-child(2) input {
  width: calc(9ch + 12px);
}

.otc__rs-f input::-webkit-inner-spin-button {
  appearance: none;
}

.otc__risk-size .otc__qbtn {
  height: 20px;
  padding: 0 6px;
}

.otc__rs-f input:focus,
.otc__rs-f input:focus-visible {
  border-color: var(--nt-accent);
  box-shadow: 0 0 0 2px var(--nt-focus-ring);
}

.otc__rs-f strong,
.otc__rs-out {
  color: var(--nt-text-1);
  font-weight: 600;
}

.otc__rs-out {
  margin-left: auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* ── 操作按钮排 ──────────────────────────────────────────────────────────── */
.otc__actions {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: nowrap;
  flex-shrink: 0;
}

.otc--dock .otc__actions {
  display: grid;
  grid-template-columns: minmax(0, 1fr) minmax(0, 1.35fr);
  gap: 6px;
}

.otc--dock .otc__actions.has-plan {
  grid-template-columns: minmax(0, 1fr) minmax(0, 1.35fr) auto;
}

.otc--dock .otc__actions :deep(.nt-btn) {
  min-height: 30px;
  height: 30px;
  padding: 0 8px;
  font-size: var(--nt-fs-body);
}

.otc--dock .otc__preview {
  padding: 5px 8px;
}

.otc__dock-result {
  position: sticky;
  bottom: 0;
  margin: 0;
  padding: 4px 8px;
  background: var(--nt-bg-1);
  color: var(--nt-danger);
  font-size: var(--nt-fs-caption);
  overflow-wrap: anywhere;
}

/* ── 资金参考、购买力速览、信号条、试算反馈 ──────────────────────────────── */
.otc__bp-strip {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 2px 8px;
  padding: 2px 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
  font-size: var(--nt-fs-micro);
  line-height: 16px;
  color: var(--nt-text-3);
  white-space: nowrap;
}

.otc__bp-strip strong {
  color: var(--nt-text-1);
  font-weight: 600;
}

.otc__quote-line {
  display: flex;
  flex-wrap: wrap;
  gap: 4px 16px;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.otc__quote-line strong {
  color: var(--nt-text-1);
  font-weight: 500;
}

.otc__signal-bar {
  margin: 0;
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
}

.otc__preview {
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: 8px 12px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-inset);
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
}

.otc__preview.is-ok {
  border-color: color-mix(in srgb, var(--nt-success) 45%, var(--nt-border-1));
}

.otc__preview.is-blocked {
  border-color: color-mix(in srgb, var(--nt-danger) 55%, var(--nt-border-1));
  background: var(--nt-danger-soft);
}

.otc__preview-line {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 4px 12px;
}

.is-ok-txt {
  color: var(--nt-success);
  font-weight: 600;
}

.is-bad-txt {
  color: var(--nt-danger);
  font-weight: 600;
}

.otc__preview-reason,
.otc__preview-fails {
  margin: 0;
  color: var(--nt-danger);
}

.otc__fail-item {
  margin-right: 8px;
}

.otc__reconcile {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 8px 12px;
  border-radius: var(--nt-radius-m);
  border: 1px solid color-mix(in srgb, var(--nt-warn) 50%, var(--nt-border-1));
  background: var(--nt-warn-soft);
  font-size: var(--nt-fs-caption);
  color: var(--nt-warn);
}

.otc__hint {
  margin: 0;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
}

.otc__hint--warn {
  color: var(--nt-warn);
}

@container (max-width: 920px) {
  .otc--full .otc__form {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }

  .otc--full .otc__side {
    grid-column: 1 / -1;
    justify-self: start;
  }

  .otc--full .otc__actions {
    grid-column: 1 / -1;
    justify-content: flex-end;
  }
}

@container (max-width: 720px) {
  .otc--compact .otc__form {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }

  .otc--compact .otc__side {
    grid-column: 1 / -1;
    justify-self: start;
  }

  .otc--compact .otc__actions {
    grid-column: 1 / -1;
    justify-content: flex-end;
  }

  .otc--compact .otc__tools-row {
    align-items: flex-start;
  }

  .otc__type-row {
    flex-wrap: wrap;
  }
}

@container (max-width: 520px) {
  .otc--compact .otc__kbd {
    display: none;
  }

  .otc--compact .otc__rr {
    padding-left: 0;
    margin-left: 0;
    border-left: 0;
  }

  .otc__l1-ticker {
    margin-left: 0;
  }
}
</style>
