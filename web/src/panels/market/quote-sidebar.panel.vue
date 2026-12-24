<script setup lang="ts">
/**
 * 单券行情侧栏（支持多实例 + 4 色符号联动组 + WS 捎带五档直消费）：
 * - 切代码 REST 首刷 + 手动刷新 + WS resume 重连恢复；
 * - 实时盘中彻底移除 800ms REST GET /quote 放大轮询！改为直消费 admin Hub 定向 ui_lease 帧捎带的
 *   compactDepth（bids/asks/limit_up/limit_down/obi_top5/ts）与报价增量，经 data-frame.ts 15Hz 节流原地刷新；
 * - 严守「没取到 ≠ 0」：缺省/零值分别显「—」/「未知」，五档缺档不补 0；
 * - 支持 4 色联动组（global / red / blue / green / purple / unlinked），unlinked 保持独立标的。
 */
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import {
  getChipDistribution,
  getQuote,
  getSeatStats,
  type ChipDistribution,
  type QuoteLevel,
  type QuoteView,
  type SeatStatsReply,
} from '@/api/market'
import { timeline, type IntelItem } from '@/api/intel'
import NtBadge from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtContextMenu, { type NtContextMenuItem } from '@/ui/NtContextMenu.vue'
import NtErrorGuide from '@/ui/NtErrorGuide.vue'
import NtFreshness from '@/ui/NtFreshness.vue'
import NtHint from '@/ui/NtHint.vue'
import NtIcon from '@/ui/NtIcon.vue'
import NtInput from '@/ui/NtInput.vue'
import SymbolName from '@/display/SymbolName.vue'
import { statusOf, type StatusEntry } from '@/ui/status-map'
import { useToast } from '@/ui/useToast'
import {
  canCancelOrder,
  clock,
  compactAmount,
  messageOf,
  num,
  pick,
  pnlClass,
  ppText,
  price,
  ratioPct,
  signed,
  toneOf,
  type RawRecord,
} from '@/utils/format'
import {
  useBackendReachability,
  withOfflineSettlement,
  type SettlementStatus,
} from '@/utils/offline-guard'
import { normalizeCode } from '@/utils/symbol'
import { useAccountStore } from '@/stores/account'
import { useF10Store } from '@/stores/f10'
import { useSecurityStore } from '@/stores/security'
import { FDC3_CHANNELS, usePanelLinkGroup, useSymbolStore } from '@/stores/symbol'
import { useTradeStore } from '@/stores/trade'
import { getWorkbench } from '@/workspace/inject'
import { consumePanelParams, onPanelParams } from '@/workspace/panel-bus'
import { setPanelLinkGroup } from '@/workspace/panel-registry'
import * as wsHub from '@/ws/hub'
import { isLive, onPush, subscribe, type WsPushMessage } from '@/ws/hub'
import { dataFrame } from '@/ws/data-frame'
import { quoteFlash, type FlashSample } from '@/utils/quote-flash'
import NtDepthBoard, { type DepthActiveOrder } from '@/viz/NtDepthBoard.vue'

const symbolStore = useSymbolStore()
const security = useSecurityStore()
const accountStore = useAccountStore()
const tradeStore = useTradeStore()
const f10Store = useF10Store()
const toast = useToast()
const hasHubLink = (() => {
  try {
    return Object.prototype.hasOwnProperty.call(wsHub, 'link') && Boolean((wsHub as { link?: unknown }).link)
  } catch {
    return false
  }
})()
const reachability = hasHubLink ? useBackendReachability() : null

const pageEl = ref<HTMLElement | null>(null)
const panelId = ref('quote-sidebar')
const panelLink = usePanelLinkGroup(panelId)
const linkGroup = panelLink.group
const linkGroupMeta = panelLink.channel
const localCode = ref('')

const linkMenuOpen = ref(false)
const linkMenuX = ref(0)
const linkMenuY = ref(0)
const linkBtnRef = ref<HTMLElement | null>(null)

const linkMenuItems = computed<NtContextMenuItem[]>(() =>
  FDC3_CHANNELS.map((opt) => ({
    id: `qs-link-${opt.id}`,
    label: `[${opt.glyph}] ${opt.label}`,
    checked: linkGroup.value === opt.id,
    shortcut: opt.id === 'unlinked' ? '局部' : symbolStore.getGroupSymbol(opt.id) || '—',
    action: () => {
      setPanelLinkGroup(panelId.value, opt.id)
      panelLink.setGroup(opt.id)
      if (opt.id !== 'global' && opt.id !== 'unlinked' && !symbolStore.getGroupSymbol(opt.id) && code.value) {
        symbolStore.setGroupSymbol(opt.id, code.value, `${panelId.value}:group`)
      }
    },
  })),
)

function openLinkMenu(event: MouseEvent) {
  const rect = (event.currentTarget as HTMLElement | null)?.getBoundingClientRect()
  linkMenuX.value = rect ? rect.left : event.clientX
  linkMenuY.value = rect ? rect.bottom + 4 : event.clientY
  linkMenuOpen.value = !linkMenuOpen.value
}

const code = computed(() => {
  if (linkGroup.value === 'unlinked') return localCode.value
  return panelLink.symbol.value
})

/** 从联动组切入「独立不联动 (unlinked)」时，用切组前展示的标的为 localCode 预种，避免侧栏瞬间变空。 */
watch(
  linkGroup,
  (nextGroup, prevGroup) => {
    if (nextGroup === 'unlinked' && !localCode.value) {
      const seed =
        (prevGroup && prevGroup !== 'unlinked' ? symbolStore.getGroupSymbol(prevGroup) : '') ||
        quote.value?.symbol ||
        draft.value ||
        symbolStore.code ||
        ''
      const norm = normalizeCode(seed)
      if (norm) localCode.value = norm
    }
  },
  { flush: 'sync' },
)

/** FE-M4/W1：筹码分布卡（随个股加载）与席位胜率卡（全市场口径，挂载一次）。 */
const chip = ref<ChipDistribution | null>(null)
const chipFailed = ref(false)
const seats = ref<SeatStatsReply | null>(null)
const seatsFailed = ref(false)

/** 面板头的手输框：跟随当前联动组代码；回车/失焦写回对应组。 */
const draft = ref(code.value)
const quote = ref<QuoteView | null>(null)
const news = ref<IntelItem[]>([])
const newsReady = ref(false)
const newsFailed = ref(false)
const error = ref('')
const loading = ref(false)
const offlineStatus = ref<SettlementStatus>('idle')
const offlineReason = ref('')
const isOffline = computed(() => offlineStatus.value === 'offline' && !quote.value)
const liveNow = computed(() => isLive())
const freshAt = computed(() => {
  const raw = quote.value?.asOf
  if (!raw) return null
  const t = Date.parse(raw)
  return Number.isFinite(t) ? t : null
})

let loadSeq = 0
let disposed = false
let activeAbort: AbortController | null = null
let unsubscribe: (() => void) | undefined
let offPush: (() => void) | undefined
let offParams: (() => void) | undefined
/** 1m WS bar 增量累计追踪（避免用单分钟成交覆盖日级累计，同时保证盘中量额/换手实时递增）。 */
let lastBarCum: { symbol: string; barTime: string; barVol: number; barAmt: number } | null = null

const flashSample = ref<FlashSample | null>(null)
const offFlash = quoteFlash.onChange((map) => {
  flashSample.value = map.get(code.value) ?? null
})
const qFlashClass = computed(() => {
  const sample = flashSample.value
  if (!sample || !sample.flashing) return ''
  return sample.direction === 'up' ? 'q-flash--up' : sample.direction === 'down' ? 'q-flash--down' : ''
})

async function load(withNews = false, forceRetry = false) {
  const sym = code.value
  if (!sym) return
  activeAbort?.abort()
  const ctrl = new AbortController()
  activeAbort = ctrl
  const seq = ++loadSeq
  loading.value = true
  error.value = ''
  if (forceRetry) offlineReason.value = ''

  const settleOpts = {
    timeoutMs: 3500,
    fastFailIfOffline: !forceRetry && hasHubLink,
    signal: ctrl.signal,
  }

  try {
    const [qRes, intelRes, chipRes] = await Promise.all([
      withOfflineSettlement(() => getQuote(sym), settleOpts),
      withNews ? withOfflineSettlement(() => timeline(sym), settleOpts) : Promise.resolve(null),
      withOfflineSettlement(() => getChipDistribution(sym), settleOpts),
    ])
    if (disposed || seq !== loadSeq || sym !== code.value) return

    if (!qRes.ok) {
      if (qRes.offline) {
        offlineStatus.value = 'offline'
        offlineReason.value = qRes.reason
        error.value = ''
      } else {
        offlineStatus.value = 'error'
        offlineReason.value = ''
        error.value = messageOf(qRes.error)
      }
      return
    }

    offlineStatus.value = 'ready'
    offlineReason.value = ''
    lastBarCum = null
    const q = qRes.data
    const prev = quote.value
    if (prev && q.found && prev.last > 0 && q.last > 0 && q.last !== prev.last) {
      quoteFlash.mark(sym, q.last > prev.last ? 'up' : 'down')
    }
    // 若同标的已有 WS 实时五档而 REST 回包暂缺五档，保留实时五档不回退空态。
    const keepWsDepth = prev && prev.symbol === sym && q.found
    quote.value =
      keepWsDepth && !q.bid.length && !q.ask.length && (prev.bid.length || prev.ask.length)
        ? { ...q, bid: prev.bid, ask: prev.ask }
        : q
    chip.value = chipRes.ok ? chipRes.data : null
    chipFailed.value = !chipRes.ok
    if (q.found && q.name) symbolStore.fillName(sym, q.name)
    if (withNews && intelRes) {
      news.value = intelRes.ok ? intelRes.data.items.slice(0, 8) : []
      newsReady.value = true
      newsFailed.value = !intelRes.ok
    }
    if (!q.found) error.value = '还没有这只证券的行情，先确认代码与数据采集。'
  } finally {
    if (seq === loadSeq) loading.value = false
  }
}

async function loadSeats(forceRetry = false) {
  const res = await withOfflineSettlement(() => getSeatStats('', 8), {
    timeoutMs: 3500,
    fastFailIfOffline: !forceRetry && hasHubLink,
  })
  if (disposed) return
  if (res.ok) {
    seats.value = res.data
    seatsFailed.value = false
  } else {
    seatsFailed.value = !res.offline
  }
}

function retryReconnect() {
  void load(true, true)
  void loadSeats(true)
}

function resub() {
  unsubscribe?.()
  unsubscribe = code.value ? subscribe('market', { symbol: code.value }) : undefined
}

/** 解析 WS 捎带的五档盘口数组（兼容 [[price, vol], ...] 与 [{price, volume}, ...]），严禁补 0。 */
function parseWsLevels(raw: unknown): QuoteLevel[] {
  if (!Array.isArray(raw)) return []
  const out: QuoteLevel[] = []
  for (const item of raw) {
    if (out.length >= 5) break
    if (Array.isArray(item) && item.length >= 2) {
      const p = num(item[0])
      const v = num(item[1])
      if (p != null && p > 0 && v != null && v >= 0) out.push({ price: p, volume: v })
    } else if (item && typeof item === 'object') {
      const rec = item as RawRecord
      const p = num(pick(rec, 'price'))
      const v = num(pick(rec, 'volume', 'vol'))
      if (p != null && p > 0 && v != null && v >= 0) out.push({ price: p, volume: v })
    }
  }
  return out
}

function emptyQuoteShell(sym: string): QuoteView {
  return {
    symbol: sym,
    name: security.resolve(sym).name || '',
    market: security.get(sym)?.market || '',
    tradeStatus: '',
    last: 0,
    chg: 0,
    pctChg: 0,
    open: 0,
    high: 0,
    low: 0,
    prevClose: 0,
    volume: 0,
    amount: 0,
    turnoverRate: 0,
    amplitude: 0,
    bid: [],
    ask: [],
    peTtm: 0,
    pb: 0,
    circMv: 0,
    totalMv: 0,
    limitUp: 0,
    limitDown: 0,
    noLimit: false,
    high52w: null,
    low52w: null,
    volumeRatio: null,
    source: 'snap',
    asOf: '',
    stale: false,
    found: true,
  }
}

/** 直接消费 WS 定向帧捎带的 compactDepth 与报价字段（15Hz rAF 合批，零 REST 放大）。 */
function applyWsMarketFrame(sym: string, payload: RawRecord) {
  if (disposed || sym !== code.value) return
  const depthObj = payload.depth && typeof payload.depth === 'object' ? (payload.depth as RawRecord) : null
  const barObj = payload.bar && typeof payload.bar === 'object' ? (payload.bar as RawRecord) : null
  const frameFreq = (
    pick<string>(payload, 'freq') ??
    (barObj ? pick<string>(barObj, 'freq') : undefined) ??
    ''
  )
    .trim()
    .toLowerCase()
  // admin Hub 会把 compactDepth 捎带在 1m bar 帧上：分钟 bar 的 open/volume/amount 仅代表单分钟而非当日累计，
  // 严禁用单分钟字段覆写日级今开/总量/总额。
  const isIntradayBarFrame = barObj != null || (frameFreq !== '' && frameFreq !== '1d')

  const nextBids = parseWsLevels(depthObj?.bids ?? depthObj?.bid ?? payload.bids ?? payload.bid)
  const nextAsks = parseWsLevels(depthObj?.asks ?? depthObj?.ask ?? payload.asks ?? payload.ask)

  const liveLast = num(
    pick(payload, 'last', 'price', 'close') ?? (barObj ? pick(barObj, 'close') : undefined),
  )
  const liveOpen = isIntradayBarFrame ? num(pick(payload, 'dayOpen', 'day_open')) : num(pick(payload, 'open'))
  const liveHigh = num(pick(payload, 'high') ?? (barObj ? pick(barObj, 'high') : undefined))
  const liveLow = num(pick(payload, 'low') ?? (barObj ? pick(barObj, 'low') : undefined))
  const livePrevClose = isIntradayBarFrame
    ? num(pick(payload, 'prevClose', 'prev_close', 'pre_close'))
    : num(pick(payload, 'prevClose', 'prev_close', 'pre_close'))
  // 1m bar 帧优先取显式日级累计量额（cumVolume/totalVolume/depth.volume）；
  // 若仅下发单分钟 bar.volume/amount，按 barTime 追踪分钟增量叠加到当日基数，绝不覆写为单分钟值也不丢弃实时更新。
  const liveCumVol = num(
    pick(payload, 'cumVolume', 'cum_volume', 'totalVolume', 'total_volume', 'dayVolume', 'day_volume') ??
      (depthObj ? pick(depthObj, 'cumVolume', 'cum_volume', 'totalVolume', 'total_volume', 'volume') : undefined) ??
      (!isIntradayBarFrame ? pick(payload, 'volume') : undefined),
  )
  const liveCumAmt = num(
    pick(payload, 'cumAmount', 'cum_amount', 'totalAmount', 'total_amount', 'dayAmount', 'day_amount') ??
      (depthObj ? pick(depthObj, 'cumAmount', 'cum_amount', 'totalAmount', 'total_amount', 'amount') : undefined) ??
      (!isIntradayBarFrame ? pick(payload, 'amount') : undefined),
  )
  const barVol = isIntradayBarFrame ? num(barObj ? pick(barObj, 'volume') : pick(payload, 'volume')) : null
  const barAmt = isIntradayBarFrame ? num(barObj ? pick(barObj, 'amount') : pick(payload, 'amount')) : null
  const barTime =
    (barObj ? pick<string>(barObj, 'time', 'barTime', 'bar_time') : undefined) ??
    pick<string>(payload, 'barTime', 'bar_time', 'time', 'ts') ??
    ''
  const liveTurnover = num(
    pick(payload, 'turnoverRate', 'turnover_rate') ??
      (depthObj ? pick(depthObj, 'turnoverRate', 'turnover_rate') : undefined),
  )
  const liveVolRatio = num(
    pick(payload, 'volumeRatio', 'volume_ratio') ??
      (depthObj ? pick(depthObj, 'volumeRatio', 'volume_ratio') : undefined),
  )
  const liveLimitUp = num(
    (depthObj ? pick(depthObj, 'limit_up', 'limitUp') : undefined) ?? pick(payload, 'limit_up', 'limitUpPrice', 'limit_up_price'),
  )
  const liveLimitDown = num(
    (depthObj ? pick(depthObj, 'limit_down', 'limitDown') : undefined) ??
      pick(payload, 'limit_down', 'limitDownPrice', 'limit_down_price'),
  )
  const liveAsOf =
    (depthObj ? pick<string>(depthObj, 'ts', 'asOf', 'as_of') : undefined) ??
    pick<string>(payload, 'asOf', 'as_of', 'ts', 'timestamp', 'time') ??
    (barObj ? pick<string>(barObj, 'time') : undefined)

  const hasAnyUpdate =
    nextBids.length > 0 ||
    nextAsks.length > 0 ||
    (liveLast != null && liveLast > 0) ||
    (liveCumVol != null && liveCumVol > 0) ||
    (liveCumAmt != null && liveCumAmt > 0) ||
    (barVol != null && barVol > 0) ||
    (barAmt != null && barAmt > 0) ||
    (liveTurnover != null && liveTurnover > 0) ||
    liveVolRatio != null ||
    (liveLimitUp != null && liveLimitUp > 0) ||
    (liveLimitDown != null && liveLimitDown > 0)
  if (!hasAnyUpdate) return

  const base = quote.value && quote.value.symbol === sym ? quote.value : emptyQuoteShell(sym)
  const prevLast = base.last

  let nextVolume = base.volume
  let nextAmount = base.amount
  if (liveCumVol != null && liveCumVol > 0) {
    nextVolume = liveCumVol
  } else if (isIntradayBarFrame && barVol != null && barVol > 0 && base.volume > 0) {
    const sameBar = lastBarCum && lastBarCum.symbol === sym && barTime !== '' && lastBarCum.barTime === barTime
    const deltaVol = sameBar ? Math.max(0, barVol - lastBarCum!.barVol) : barVol
    nextVolume = base.volume + deltaVol
  }
  if (liveCumAmt != null && liveCumAmt > 0) {
    nextAmount = liveCumAmt
  } else if (isIntradayBarFrame && barAmt != null && barAmt > 0 && base.amount > 0) {
    const sameBar = lastBarCum && lastBarCum.symbol === sym && barTime !== '' && lastBarCum.barTime === barTime
    const deltaAmt = sameBar ? Math.max(0, barAmt - lastBarCum!.barAmt) : barAmt
    nextAmount = base.amount + deltaAmt
  }
  if (isIntradayBarFrame && barTime && (barVol != null || barAmt != null)) {
    const prevSame = lastBarCum && lastBarCum.symbol === sym && lastBarCum.barTime === barTime
    lastBarCum = {
      symbol: sym,
      barTime,
      barVol: barVol != null ? barVol : (prevSame ? lastBarCum!.barVol : 0),
      barAmt: barAmt != null ? barAmt : (prevSame ? lastBarCum!.barAmt : 0),
    }
  }

  let nextTurnover = liveTurnover != null && liveTurnover > 0 ? liveTurnover : base.turnoverRate
  if (liveTurnover == null && nextAmount > base.amount) {
    const circMv = base.circMv || basic.value?.circMv || 0
    if (circMv > 0) {
      nextTurnover = (nextAmount / circMv) * 100
    }
  }

  const next: QuoteView = {
    ...base,
    found: true,
    stale: false,
    source: 'snap',
    bid: nextBids.length ? nextBids : base.bid,
    ask: nextAsks.length ? nextAsks : base.ask,
    last: liveLast != null && liveLast > 0 ? liveLast : base.last,
    open: liveOpen != null && liveOpen > 0 ? liveOpen : base.open,
    high: liveHigh != null && liveHigh > 0 ? Math.max(base.high, liveHigh) : base.high,
    low: liveLow != null && liveLow > 0 ? (base.low > 0 ? Math.min(base.low, liveLow) : liveLow) : base.low,
    prevClose: livePrevClose != null && livePrevClose > 0 ? livePrevClose : base.prevClose,
    volume: nextVolume,
    amount: nextAmount,
    turnoverRate: nextTurnover,
    volumeRatio: liveVolRatio != null ? liveVolRatio : base.volumeRatio,
    limitUp: liveLimitUp != null && liveLimitUp > 0 ? liveLimitUp : base.limitUp,
    limitDown: liveLimitDown != null && liveLimitDown > 0 ? liveLimitDown : base.limitDown,
    asOf: liveAsOf || base.asOf,
  }

  if (next.last > 0 && next.prevClose > 0) {
    next.chg = next.last - next.prevClose
    next.pctChg = (next.chg / next.prevClose) * 100
    if (next.high > 0 && next.low > 0) {
      next.amplitude = ((next.high - next.low) / next.prevClose) * 100
    }
  }

  if (prevLast > 0 && next.last > 0 && next.last !== prevLast) {
    quoteFlash.mark(sym, next.last > prevLast ? 'up' : 'down')
  }
  quote.value = next
  error.value = ''
}

function onPushMessage(msg: WsPushMessage) {
  if (msg.topic === 'resume') {
    // 断线恢复后做一次权威快照对齐（不再 800ms 轮询放大）
    if (code.value) void load()
    return
  }
  if (msg.topic !== 'market' || !msg.data || typeof msg.data !== 'object') return
  const data = msg.data as RawRecord
  const barRec = data.bar && typeof data.bar === 'object' ? (data.bar as RawRecord) : null
  const rawSym =
    pick<string>(data, 'symbol', 'stockCode', 'stock_code', 'code') ??
    (barRec ? pick<string>(barRec, 'symbol', 'stockCode', 'stock_code', 'code') : undefined)
  if (!rawSym) return
  const sym = normalizeCode(rawSym)
  if (!sym || sym !== code.value) return
  dataFrame.schedule(`quote-sidebar:${panelId.value}:${sym}`, () => {
    applyWsMarketFrame(sym, data)
  })
}

function applyStoreCode(next: string) {
  if (!next) return
  if (draft.value !== next) draft.value = next
  lastBarCum = null
  quote.value = null
  news.value = []
  newsReady.value = false
  newsFailed.value = false
  resub()
  void load(true)
}

function setCurrentSymbol(raw: string) {
  const norm = normalizeCode(raw)
  if (!norm) return false
  if (linkGroup.value === 'unlinked') {
    if (localCode.value === norm) return false
    localCode.value = norm
    return true
  }
  const changed = panelLink.broadcast(norm, undefined, { forceSelfRefetch: false })
  if (changed) applyStoreCode(norm)
  return changed
}

function submitDraft() {
  if (setCurrentSymbol(draft.value)) return
  // 同值：等同手动刷新（强制探活恢复）
  void load(true, true)
}

watch(
  code,
  (next, before) => {
    if (panelLink.isSelfEcho.value) return
    if (next && next !== before) applyStoreCode(next)
  },
  { flush: 'sync' },
)

/* ---------- 展示派生 ---------- */

const tone = computed(() => toneOf(quote.value?.pctChg ?? null))
const priceNow = computed(() => (quote.value && quote.value.last > 0 ? price(quote.value.last, code.value) : '未知'))
const statusBadges = computed<StatusEntry[]>(() => {
  const q = quote.value
  const out: StatusEntry[] = []
  if (!q) return out
  if (q.tradeStatus === 'SUSPEND') out.push(statusOf('quote.suspended'))
  if (q.noLimit) out.push(statusOf('quote.nolimit'))
  if (q.stale) out.push(statusOf('quote.stale'))
  return out
})

interface FieldItem {
  label: string
  value: string
}

const MISS_QUOTE = '未知'
const MISS_FIELD = '—'
function isMiss(v: string) {
  return v === MISS_QUOTE || v === MISS_FIELD
}

const basic = computed(() => (code.value ? security.get(code.value) : undefined))
const industryText = computed(() => basic.value?.industry || MISS_FIELD)

const priceFields = computed<FieldItem[]>(() => {
  const q = quote.value
  if (!q || !q.found) {
    return ['昨收', '今开', '最高', '最低', '振幅', '涨停价', '跌停价'].map((label) => ({ label, value: MISS_QUOTE }))
  }
  const fmtPx = (v: number) => (v ? price(v, code.value) : MISS_QUOTE)
  return [
    { label: '昨收', value: fmtPx(q.prevClose) },
    { label: '今开', value: fmtPx(q.open) },
    { label: '最高', value: fmtPx(q.high) },
    { label: '最低', value: fmtPx(q.low) },
    { label: '振幅', value: q.amplitude > 0 ? ppText(q.amplitude) : MISS_QUOTE },
    { label: '涨停价', value: q.noLimit ? '无' : fmtPx(q.limitUp) },
    { label: '跌停价', value: q.noLimit ? '无' : fmtPx(q.limitDown) },
  ]
})

const volumeFields = computed<FieldItem[]>(() => {
  const q = quote.value
  if (!q || !q.found) {
    return [
      { label: '总量', value: MISS_QUOTE },
      { label: '总额', value: MISS_QUOTE },
      { label: '换手', value: MISS_QUOTE },
      { label: '量比', value: MISS_FIELD },
      { label: '52周高/低', value: MISS_FIELD },
    ]
  }
  return [
    { label: '总量', value: q.volume ? compactAmount(q.volume) : MISS_QUOTE },
    { label: '总额', value: q.amount ? compactAmount(q.amount) : MISS_QUOTE },
    { label: '换手', value: q.turnoverRate > 0 ? ppText(q.turnoverRate) : MISS_QUOTE },
    { label: '量比', value: q.volumeRatio != null ? q.volumeRatio.toFixed(2) : MISS_FIELD },
    {
      label: '52周高/低',
      value: q.high52w && q.low52w ? `${price(q.low52w, code.value)} / ${price(q.high52w, code.value)}` : MISS_FIELD,
    },
  ]
})

const valuationFields = computed<FieldItem[]>(() => {
  const b = basic.value
  return [
    { label: '流通市值', value: b?.circMv ? compactAmount(b.circMv) : MISS_FIELD },
    { label: 'PE(TTM)', value: b?.peTtm ? b.peTtm.toFixed(1) : MISS_FIELD },
    { label: 'PB', value: b?.pb ? b.pb.toFixed(2) : MISS_FIELD },
    { label: '总市值', value: b?.totalMv ? compactAmount(b.totalMv) : MISS_FIELD },
  ]
})

const depthSource = computed<{ lastPrice: number | null; preClose: number | null }>(() => {
  const q = quote.value
  return {
    lastPrice: q && q.last > 0 ? q.last : null,
    preClose: q && !q.noLimit && q.prevClose > 0 ? q.prevClose : null,
  }
})

/** 当前标的在途可撤挂单：供 NtDepthBoard 在对应五档行渲染己方挂单徽标并一键撤单。 */
const activeOrders = computed<DepthActiveOrder[]>(() => {
  const sym = code.value.toUpperCase()
  if (!sym) return []
  return tradeStore.orders
    .filter((o) => normalizeCode(o.symbol).toUpperCase() === sym && canCancelOrder(o.status) && o.price != null && o.price > 0)
    .map((o) => ({
      id: o.id,
      side: o.side === 'sell' ? 'sell' : 'buy',
      price: o.price!,
      qty: o.volume != null && o.filled != null ? Math.max(0, o.volume - o.filled) : o.volume,
      status: o.status,
    }))
})

async function onDepthCancelOrder(ord: DepthActiveOrder) {
  try {
    await tradeStore.cancel(accountStore.book || 'SIM', ord.id)
    toast.info(`已撤单：${ord.id}`)
  } catch (err) {
    toast.error(`撤单失败：${messageOf(err)}`)
  }
}

const chipHintText = computed(() => {
  const c = chip.value
  if (c && c.status === 'ok') {
    return `窗口 ${c.windowStart} – ${c.windowEnd} · 累计换手 ${ppText(c.cumTurnoverPct)} · 纯计算模型（前复权日K×换手率），不落库。`
  }
  return '纯计算模型（前复权日K×换手率），不落库；缺流通股本或日线不足时显后端原因。'
})

const seatsHintText = computed(() => {
  const s = seats.value
  if (s?.found) {
    return `全市场龙虎榜口径（与当前个股无关）· 基准日 ${s.tradeDate || s.asOf} · 窗口 ${s.rows[0]?.lookback ?? '—'} 交易日。`
  }
  return '全市场龙虎榜滚动窗口席位胜率统计（与当前个股无关）。'
})

const chipFields = computed<FieldItem[]>(() => {
  const c = chip.value
  if (!c || c.status !== 'ok') return []
  const band = (lo: number | null, hi: number | null) =>
    lo != null && hi != null ? `${price(lo, code.value)} – ${price(hi, code.value)}` : MISS_FIELD
  return [
    { label: '获利比例', value: c.profit != null ? ratioPct(c.profit) : MISS_FIELD },
    { label: '加权平均成本', value: c.avgCost != null ? price(c.avgCost, code.value) : MISS_FIELD },
    { label: '90%成本区', value: band(c.cost90Lo, c.cost90Hi) },
    { label: '90%集中度', value: c.concentration90 != null ? ratioPct(c.concentration90) : MISS_FIELD },
    { label: '70%成本区', value: band(c.cost70Lo, c.cost70Hi) },
    { label: '筹码峰', value: c.peakPrice != null ? price(c.peakPrice, code.value) : MISS_FIELD },
  ]
})

function signedPct(v: number | null): string {
  return v == null ? '—' : `${v >= 0 ? '+' : ''}${ratioPct(v)}`
}

const scalarChips = computed<Array<{ label: string; value: string; miss: boolean }>>(() => {
  const q = quote.value
  const b = basic.value
  const items = [
    { label: '换手', value: q && q.found && q.turnoverRate > 0 ? ppText(q.turnoverRate) : MISS_FIELD },
    { label: '振幅', value: q && q.found && q.amplitude > 0 ? ppText(q.amplitude) : MISS_FIELD },
    { label: '量比', value: q && q.found && q.volumeRatio != null ? q.volumeRatio.toFixed(2) : MISS_FIELD },
    { label: '流值', value: b?.circMv ? compactAmount(b.circMv) : MISS_FIELD },
    { label: 'PE', value: b?.peTtm ? b.peTtm.toFixed(1) : MISS_FIELD },
  ]
  return items.map((item) => ({ ...item, miss: isMiss(item.value) }))
})

function quickPrefillOrder(side: 'buy' | 'sell') {
  const sym = quote.value?.symbol || code.value
  if (!sym) return
  const px = quote.value && quote.value.last > 0 ? quote.value.last : undefined
  window.dispatchEvent(new CustomEvent('nt:quick-price', { detail: { symbol: sym, price: px, side, autoExecute: false } }))
  getWorkbench()?.openPanel('trade-bar', { symbol: sym, side, ...(px != null ? { price: px } : {}), autoExecute: false })
}

function openKline() {
  const sym = quote.value?.symbol || code.value
  if (!sym) return
  panelLink.broadcast(sym, quote.value?.name || undefined, { forceSelfRefetch: false })
  getWorkbench()?.openPanel('market', { symbol: sym, linkGroup: linkGroup.value })
}

function openF10() {
  const sym = quote.value?.symbol || code.value
  if (!sym) return
  f10Store.openFor(sym, 'quote')
}

function openIntel(item?: IntelItem) {
  getWorkbench()?.openPanel('intel', {
    symbol: code.value || undefined,
    highlight: item?.id || undefined,
  })
}

function bindParamsFor(id: string) {
  offParams?.()
  offParams = onPanelParams(id, (p) => {
    if (typeof p.symbol === 'string') setCurrentSymbol(p.symbol)
  })
}

function syncPanelIdFromDom(isInitial = false) {
  const host = pageEl.value?.closest<HTMLElement>('[data-nt-panel-id]')
  const detected = host?.dataset.ntPanelId?.trim()
  if (!detected || detected === panelId.value) return
  panelId.value = detected
  if (isInitial) return
  const staged = consumePanelParams(detected)
  if (staged && typeof staged.symbol === 'string') setCurrentSymbol(staged.symbol)
  bindParamsFor(detected)
}

function onPanelIdAssigned() {
  syncPanelIdFromDom(false)
}

onMounted(() => {
  syncPanelIdFromDom(true)
  window.addEventListener('nt:panel-id-assigned', onPanelIdAssigned)

  const params = consumePanelParams(panelId.value)
  const staged = typeof params?.symbol === 'string' ? params.symbol : ''
  if (staged) setCurrentSymbol(staged)
  bindParamsFor(panelId.value)

  if (code.value) applyStoreCode(code.value)
  void loadSeats()
  offPush = onPush(onPushMessage)
})

onBeforeUnmount(() => {
  disposed = true
  activeAbort?.abort()
  activeAbort = null
  reachability?.stop()
  unsubscribe?.()
  offPush?.()
  offParams?.()
  offFlash()
  window.removeEventListener('nt:panel-id-assigned', onPanelIdAssigned)
})

function onDepthPick(px: number, side: 'buy' | 'sell') {
  const sym = quote.value?.symbol || code.value
  if (!sym) return
  window.dispatchEvent(new CustomEvent('nt:quick-price', { detail: { symbol: sym, price: px, side, autoExecute: false } }))
}
</script>

<template>
  <div ref="pageEl" class="nt-terminal-card qs">
    <header class="nt-card-head qs-head">
      <div class="nt-card-head__left qs-head__left">
        <h1 class="nt-card-head__title qs-head__title">行情侧栏</h1>
        <NtHint
          text="随所选 FDC3 4 色联动组同步标的；盘中五档直消费 WS 定向帧经 15Hz 数据帧合批刷新；支持盘口点价、快捷预填与己方挂单一键撤单。"
          placement="bottom"
        />
      </div>
      <div class="nt-card-head__actions">
        <button
          ref="linkBtnRef"
          type="button"
          class="link-indicator"
          :title="`当前符号联动组 [${linkGroupMeta.glyph}]：${linkGroupMeta.label}（${code || '未选'}）· 点击切换`"
          :aria-label="`符号联动组 [${linkGroupMeta.glyph}]：${linkGroupMeta.label}`"
          aria-haspopup="menu"
          :aria-expanded="linkMenuOpen"
          @click="openLinkMenu"
        >
          <span class="link-dot" :data-group="linkGroup" aria-hidden="true" />
          <span class="link-glyph" aria-hidden="true">{{ linkGroupMeta.glyph }}</span>
          <span>{{ linkGroupMeta.shortLabel }}</span>
        </button>
      </div>
    </header>

    <div class="qs-body">
    <form class="qs-form" @submit.prevent="submitDraft">
      <label class="qs-form__input">
        <span class="qs-form__label">代码</span>
        <NtInput v-model="draft" placeholder="600519.SH" mono @blur="submitDraft" />
      </label>
      <NtButton size="sm" :loading="loading" @click="submitDraft">刷新</NtButton>
    </form>

    <div v-if="code" class="qs-quick" role="group" aria-label="快捷操作">
      <button type="button" class="qs-pill qs-pill--up" title="预填买单试算（不自动提交）" @click="quickPrefillOrder('buy')">买</button>
      <button type="button" class="qs-pill qs-pill--down" title="预填卖单试算（不自动提交）" @click="quickPrefillOrder('sell')">卖</button>
      <button type="button" class="qs-pill" title="在同组打开 K 线图" @click="openKline">K线</button>
      <button type="button" class="qs-pill" title="打开 F10 基本面全景" @click="openF10">F10</button>
      <button type="button" class="qs-pill" title="打开个股情报流" @click="openIntel()">情报</button>
    </div>

    <p v-if="!code" class="nt-empty">还没有当前证券。用命令面板 GP 600519 或在行情面板选一只。</p>
    <div v-else-if="isOffline" class="nt-offline-state" role="status" aria-live="polite">
      <span class="nt-offline-state__badge">
        <NtIcon name="warning" :size="12" />
        <span>后端离线</span>
      </span>
      <div class="nt-offline-state__title">单券行情服务暂不可达</div>
      <div class="nt-offline-state__meta">
        {{ offlineReason || reachability?.reason || '后端服务 admin（2001）离线或不可达' }} · 缺失读数以 — / 未知表达
      </div>
      <NtButton size="sm" variant="primary" icon="refresh" :loading="loading" @click="retryReconnect">
        重新连接
      </NtButton>
    </div>
    <NtErrorGuide v-else :error="error" />

    <template v-if="quote && !isOffline">
      <header class="head">
        <div class="head__id">
          <SymbolName :code="code" mode="stacked" f10 />
          <div class="head__tags">
            <NtBadge v-if="basic?.market" tone="neutral">{{ basic.market }}</NtBadge>
            <NtBadge v-if="basic?.st" :tone="statusOf('security.st').tone">{{ statusOf('security.st').text }}</NtBadge>
            <NtBadge v-if="basic?.suspended" :tone="statusOf('security.suspended').tone">{{ statusOf('security.suspended').text }}</NtBadge>
            <span class="head__ind" :class="{ miss: isMiss(industryText) }">{{ industryText }}</span>
          </div>
        </div>
        <div class="head__main" :class="tone">
          <b class="last" :class="qFlashClass">{{ priceNow }}</b>
          <span class="chg">
            {{
              quote.last > 0
                ? quote.prevClose > 0
                  ? `${signed(quote.chg)} · ${quote.pctChg >= 0 ? '+' : ''}${quote.pctChg.toFixed(2)}%`
                  : '昨收缺失'
                : ''
            }}
          </span>
        </div>
        <div class="head__meta">
          <NtFreshness label="行情" :at="freshAt" :cut="!liveNow" />
          <span v-for="b in statusBadges" :key="b.text"><NtBadge :tone="b.tone">{{ b.text }}</NtBadge></span>
          <span class="asof">
            {{ quote.asOf ? clock(quote.asOf) : '时间未知' }}
            <template v-if="quote.source"> · {{ quote.source === 'snap' ? '盘中快照' : '日线回退' }}</template>
          </span>
        </div>
      </header>

      <div class="scalar-band" aria-label="关键标量速览">
        <div v-for="chipItem in scalarChips" :key="chipItem.label" class="scalar-chip">
          <span class="scalar-chip__k">{{ chipItem.label }}</span>
          <b class="scalar-chip__v" :class="{ miss: chipItem.miss }">{{ chipItem.value }}</b>
        </div>
      </div>

      <section class="book nt-panel">
        <h2 class="nt-panel__title">五档盘口</h2>
        <NtDepthBoard
          v-if="quote.found && (quote.bid.length || quote.ask.length || depthSource.lastPrice != null)"
          :asks="quote.ask"
          :bids="quote.bid"
          :last-price="depthSource.lastPrice"
          :symbol="quote.symbol"
          :pre-close="depthSource.preClose"
          :active-orders="activeOrders"
          side-labels
          pickable
          @pick-price="onDepthPick"
          @cancel-order="onDepthCancelOrder"
        />
        <p v-else class="nt-empty">
          当前数据源没有盘口（{{ !quote.found ? '行情未取到' : quote.source === 'snap' ? '盘口缺失' : '快照不可用，按日线回退' }}）。
        </p>
      </section>

      <section class="grid nt-panel">
        <h2 class="nt-panel__title">价格</h2>
        <dl class="pairs">
          <template v-for="f in priceFields" :key="f.label">
            <dt>{{ f.label }}</dt>
            <dd :class="{ miss: isMiss(f.value) }">{{ f.value }}</dd>
          </template>
        </dl>
      </section>

      <section class="grid nt-panel">
        <h2 class="nt-panel__title">量额</h2>
        <dl class="pairs">
          <template v-for="f in volumeFields" :key="f.label">
            <dt>{{ f.label }}</dt>
            <dd :class="{ miss: isMiss(f.value) }">{{ f.value }}</dd>
          </template>
        </dl>
      </section>

      <section class="grid nt-panel">
        <h2 class="nt-panel__title">估值</h2>
        <dl class="pairs">
          <template v-for="f in valuationFields" :key="f.label">
            <dt>{{ f.label }}</dt>
            <dd :class="{ miss: isMiss(f.value) }">{{ f.value }}</dd>
          </template>
        </dl>
      </section>

      <section class="grid nt-panel">
        <div class="sec-head">
          <h2 class="nt-panel__title">筹码分布</h2>
          <NtHint :text="chipHintText" />
        </div>
        <p v-if="chipFailed" class="nt-empty">筹码分布读取失败，不能判断筹码结构——稍后刷新重试。</p>
        <p v-else-if="!chip" class="nt-empty">筹码分布读取中……</p>
        <p v-else-if="chip.status !== 'ok'" class="nt-empty">筹码分布不可用：{{ chip.reason || chip.status }}。</p>
        <template v-else>
          <dl class="pairs">
            <template v-for="f in chipFields" :key="f.label">
              <dt>{{ f.label }}</dt>
              <dd :class="{ miss: isMiss(f.value) }">{{ f.value }}</dd>
            </template>
          </dl>
        </template>
      </section>

      <section class="grid nt-panel">
        <div class="sec-head">
          <h2 class="nt-panel__title">席位胜率</h2>
          <div class="sec-head__meta">
            <NtBadge tone="neutral">全市场龙虎榜</NtBadge>
            <NtHint :text="seatsHintText" />
          </div>
        </div>
        <p v-if="seatsFailed" class="nt-empty">席位胜率读取失败，不能判断龙虎榜席位质量——稍后重试。</p>
        <p v-else-if="!seats" class="nt-empty">席位胜率读取中……</p>
        <p v-else-if="!seats.found" class="nt-empty">
          {{ seats.tradeDate || '当日' }} 龙虎榜无席位统计行（当日无上榜或任务未跑）。
        </p>
        <template v-else>
          <ul class="seats">
            <li v-for="row in seats.rows" :key="row.seat">
              <div class="seats__head">
                <b>{{ row.seat }}</b>
                <span>上榜 {{ row.sample }} 次</span>
              </div>
              <div class="seats__line">
                <span>
                  T+1 胜率 {{ row.winRateT1 != null ? ratioPct(row.winRateT1, 0) : '—' }} · 均收
                  <i :class="pnlClass(row.avgRetT1)">{{ signedPct(row.avgRetT1) }}</i>
                </span>
                <span>
                  T+5 胜率 {{ row.winRateT5 != null ? ratioPct(row.winRateT5, 0) : '—' }} · 均收
                  <i :class="pnlClass(row.avgRetT5)">{{ signedPct(row.avgRetT5) }}</i>
                </span>
              </div>
            </li>
          </ul>
        </template>
      </section>

      <section class="nt-panel">
        <div class="sec-head">
          <h2 class="nt-panel__title">相关情报</h2>
          <NtButton size="sm" variant="ghost" @click="openIntel()">打开情报面板</NtButton>
        </div>
        <p v-if="!news.length" class="nt-empty">
          {{ newsFailed ? '消息未返回，不能判断有无相关消息。' : newsReady ? '没有相关消息。' : '读取中……' }}
        </p>
        <ul v-else class="news">
          <li
            v-for="item in news"
            :key="item.id || item.time + item.title"
            role="button"
            tabindex="0"
            title="打开情报面板查看"
            @click="openIntel(item)"
            @keydown.enter.prevent="openIntel(item)"
            @keydown.space.prevent="openIntel(item)"
          >
            <b>{{ clock(item.time) || '—' }}</b>
            <span>{{ item.title }}</span>
          </li>
        </ul>
      </section>
    </template>
    </div>

    <NtContextMenu
      v-model:open="linkMenuOpen"
      :x="linkMenuX"
      :y="linkMenuY"
      :items="linkMenuItems"
      :ignore-outside="linkBtnRef"
      aria-label="选择符号联动组"
    />
  </div>
</template>

<style scoped>
.qs {
  height: 100%;
  min-height: 0;
  font-size: var(--nt-fs-body);
}

.qs-body {
  flex: 1 1 auto;
  min-height: 0;
  overflow: auto;
  padding: var(--nt-sp-2) var(--nt-sp-3) var(--nt-sp-3);
}

.qs-head {
  flex-wrap: nowrap;
}

.qs-head__left {
  display: inline-flex;
  align-items: center;
  gap: var(--nt-sp-2);
}

.qs-head__title {
  margin: 0;
  font-size: var(--nt-fs-panel);
  line-height: 1.35;
  font-weight: 600;
  color: var(--nt-text-1);
  white-space: nowrap;
}

.qs-quick {
  display: flex;
  align-items: center;
  gap: var(--nt-sp-1);
  margin-bottom: var(--nt-sp-2);
  flex-wrap: nowrap;
  overflow-x: auto;
  scrollbar-width: none;
}

.qs-quick::-webkit-scrollbar {
  display: none;
}

.qs-pill {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  height: 22px;
  min-height: 0;
  padding: 0 8px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-0);
  color: var(--nt-text-2);
  font-family: inherit;
  font-size: var(--nt-fs-micro);
  font-weight: 500;
  white-space: nowrap;
  cursor: pointer;
}

.qs-pill:hover {
  color: var(--nt-text-1);
  background: var(--nt-bg-2);
  border-color: var(--nt-border-2);
}

.qs-pill--up {
  color: var(--nt-up);
  border-color: color-mix(in srgb, var(--nt-up) 45%, var(--nt-border-1));
  background: var(--nt-up-soft);
}

.qs-pill--down {
  color: var(--nt-down);
  border-color: color-mix(in srgb, var(--nt-down) 45%, var(--nt-border-1));
  background: var(--nt-down-soft);
}

.qs-pill:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: -1px;
}

.scalar-band {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: var(--nt-sp-1);
  margin-bottom: var(--nt-sp-2);
}

.scalar-chip {
  display: inline-flex;
  align-items: baseline;
  gap: 4px;
  padding: 2px 6px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
  font-size: var(--nt-fs-micro);
  white-space: nowrap;
}

.scalar-chip__k {
  color: var(--nt-text-3);
}

.scalar-chip__v {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  font-weight: 600;
  color: var(--nt-text-1);
}

.scalar-chip__v.miss {
  color: var(--nt-text-3);
  font-weight: 400;
}

.link-indicator {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  height: 24px;
  min-height: 0;
  padding: 0 8px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-0);
  color: var(--nt-text-2);
  font-size: var(--nt-fs-caption);
  line-height: 1;
  white-space: nowrap;
  flex-shrink: 0;
  cursor: pointer;
}

.link-indicator:hover {
  color: var(--nt-text-1);
  background: var(--nt-bg-2);
  border-color: var(--nt-border-2);
}

.link-indicator:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: -1px;
}

.link-glyph {
  font-family: var(--nt-font-mono);
  font-size: var(--nt-fs-micro);
  font-weight: 600;
}

.link-dot {
  display: inline-block;
  width: 8px;
  height: 8px;
  border-radius: var(--nt-radius-pill);
  flex-shrink: 0;
  background: var(--nt-text-2);
  box-sizing: border-box;
}

.link-dot[data-group='global'] {
  background: var(--nt-text-2);
}

.link-dot[data-group='red'] {
  background: var(--nt-link-1, var(--nt-up));
}

.link-dot[data-group='blue'] {
  background: var(--nt-link-2, var(--nt-accent));
}

.link-dot[data-group='green'] {
  background: var(--nt-link-3, var(--nt-down));
}

.link-dot[data-group='purple'] {
  background: var(--nt-link-4, var(--nt-ai));
}

.link-dot[data-group='unlinked'] {
  background: transparent;
  border: 1.5px solid var(--nt-text-3);
}

.sec-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--nt-sp-2);
  margin-bottom: var(--nt-sp-2);
}

.sec-head .nt-panel__title {
  margin: 0;
}

.sec-head__meta {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}

.qs-form {
  display: flex;
  align-items: center;
  flex-wrap: nowrap;
  gap: var(--nt-sp-2);
  margin-bottom: var(--nt-sp-3);
}

.qs-form__input {
  display: inline-flex;
  align-items: center;
  gap: var(--nt-sp-2);
  flex: 1;
  min-width: 0;
}

.qs-form__label {
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
  white-space: nowrap;
}

.qs-form :deep(.nt-btn) {
  white-space: nowrap;
  flex-shrink: 0;
}

.head {
  display: flex;
  justify-content: space-between;
  align-items: flex-end;
  flex-wrap: wrap;
  gap: var(--nt-sp-2);
  padding: var(--nt-sp-3);
  margin-bottom: var(--nt-sp-3);
  background: var(--nt-data-bg);
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-l);
}

.head__id {
  display: flex;
  flex-direction: column;
  gap: var(--nt-sp-1);
  min-width: 0;
}

.head__tags {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: var(--nt-sp-2);
}

.head__ind {
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
}

.head__ind.miss {
  color: var(--nt-text-3);
}

.head__main {
  display: flex;
  align-items: baseline;
  gap: var(--nt-sp-2);
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

.last {
  font-size: var(--nt-fs-hero);
  font-weight: 700;
  color: var(--nt-text-0);
  line-height: 1.15;
  letter-spacing: -0.02em;
  padding: 0 4px;
  margin: 0 -4px;
  border-radius: var(--nt-radius-s);
}

.q-flash--up {
  animation: qs-flash-up 0.3s ease-out;
}

.q-flash--down {
  animation: qs-flash-down 0.3s ease-out;
}

@keyframes qs-flash-up {
  0% {
    background: color-mix(in srgb, var(--nt-up) 32%, transparent);
  }
  100% {
    background: transparent;
  }
}

@keyframes qs-flash-down {
  0% {
    background: color-mix(in srgb, var(--nt-down) 32%, transparent);
  }
  100% {
    background: transparent;
  }
}

.chg {
  font-size: var(--nt-fs-body);
  font-weight: 600;
}

.head__meta {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  min-width: 0;
  gap: var(--nt-sp-2);
}

.asof {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.book,
.grid {
  margin-bottom: var(--nt-sp-3);
}

.pairs {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 4px 16px;
  margin: 0;
  font-size: var(--nt-fs-body);
}

.pairs dt {
  color: var(--nt-text-3);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.pairs dd {
  margin: 0;
  text-align: right;
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  color: var(--nt-text-1);
  min-width: 0;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.pairs dd.miss {
  color: var(--nt-text-3);
}

.seats {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: var(--nt-sp-2);
}

.seats li {
  display: flex;
  flex-direction: column;
  gap: 2px;
  font-size: var(--nt-fs-body);
}

.seats__head {
  display: flex;
  justify-content: space-between;
  gap: var(--nt-sp-2);
}

.seats__head b {
  font-weight: 500;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.seats__head span {
  flex: none;
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  color: var(--nt-text-3);
  font-size: var(--nt-fs-micro);
}

.seats__line {
  display: flex;
  justify-content: space-between;
  gap: var(--nt-sp-2);
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
}

.seats__line i {
  font-style: normal;
}

.news {
  list-style: none;
  margin: var(--nt-sp-2) 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: var(--nt-sp-2);
  max-height: 220px;
  overflow: auto;
}

.news li {
  display: flex;
  align-items: flex-start;
  gap: var(--nt-sp-2);
  font-size: var(--nt-fs-body);
  cursor: pointer;
}

.news li:hover span {
  color: var(--nt-text-1);
}

.news li:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
  box-shadow: 0 0 0 2px var(--nt-focus-ring);
}

.news li:focus-visible span {
  color: var(--nt-text-1);
}

.news b {
  flex: none;
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  font-weight: 500;
  color: var(--nt-text-3);
}
</style>
