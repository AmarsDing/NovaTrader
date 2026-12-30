<script setup lang="ts">
/**
 * 下单条（底条恒随）：下单 / 当前委托 / 委托记录 / 持仓成交。
 * - 收敛至全站唯一 <OrderTicketCore mode="compact">（零重复下单逻辑），严格 autoExecute: false；
 * - 委托/持仓/成交全量迁至 <NtTable dense virtual>，含成交进度条、共享时钟委托挂龄、真实 TCA VWAP 滑点 join；
 * - 接入 usePanelLinkGroup()（带 sourcePanelId 回声抑制）与 WS 断连陈旧操作锁（!isLive()）；
 * - 760px 窄宽保持 ≤36px 单行标题栏不换行。
 */
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { fetchLiveTca } from '@/api/deep'
import { getOpsReadiness, type OpsReadiness } from '@/api/ops'
import NtBlockerCard from '@/display/NtBlockerCard.vue'
import { useAccountStore } from '@/stores/account'
import { useAdmissionStore } from '@/stores/admission'
import { useAuthStore } from '@/stores/auth'
import { useRiskStore } from '@/stores/risk'
import { usePanelLinkGroup } from '@/stores/symbol'
import { useTradeStore } from '@/stores/trade'
import NtBadge from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtFreshness from '@/ui/NtFreshness.vue'
import NtTable, { type NtTableColumn } from '@/ui/NtTable.vue'
import NtTabs from '@/ui/NtTabs.vue'
import { statusOf } from '@/ui/status-map'
import { useToast } from '@/ui/useToast'
import { minBuyLot } from '@/utils/ashare-lot'
import { openDeeplink } from '@/utils/deeplink'
import {
  amount,
  canCancelOrder,
  clock,
  compactAmount,
  messageOf,
  pnlClass,
  price,
  pricePrecision,
  sideLabel,
} from '@/utils/format'
import { withOfflineSettlement } from '@/utils/offline-guard'
import { loadPanelPrefs, savePanelPrefs } from '@/utils/panel-prefs'
import { serverNow } from '@/utils/server-clock'
import { normalizeCode } from '@/utils/symbol'
import OrderTicketCore, { type OrderPrefillPatch } from '@/widgets/OrderTicketCore.vue'
import { getWorkbench } from '@/workspace/inject'
import { consumePanelParams, onPanelParams } from '@/workspace/panel-bus'
import { isLive } from '@/ws/hub'

const auth = useAuthStore()
const accountStore = useAccountStore()
const admission = useAdmissionStore()
const risk = useRiskStore()
const trade = useTradeStore()
const toast = useToast()

const rootEl = ref<HTMLElement | null>(null)
const panelId = ref('trade-bar')
const panelLink = usePanelLinkGroup(panelId)

type TabId = 'order' | 'open' | 'all' | 'hold'
const PREFS_KEY = 'nt.prefs.trade-bar.v1'
const PREFS_ALLOW = { tab: ['order', 'open', 'all', 'hold'] } as const
const tab = ref<TabId>((loadPanelPrefs(PREFS_KEY, PREFS_ALLOW).tab as TabId | undefined) ?? 'order')
watch([tab], () => savePanelPrefs(PREFS_KEY, PREFS_ALLOW, { tab: tab.value }))

const ticketRef = ref<InstanceType<typeof OrderTicketCore> | null>(null)
const pendingPrefill = ref<OrderPrefillPatch | null>(null)

const liveAllowed = computed(() => admission.liveEnabled)
const book = computed<'SIM' | 'LIVE'>(() => (accountStore.book === 'LIVE' ? 'LIVE' : 'SIM'))
const SYMBOL_RE = /^\d{6}\.(SZ|SH|BJ)$/i

let disposed = false

/** 共享时钟（1s 驱动委托挂龄 + WS 新鲜态），零行内 setInterval。 */
const nowTick = ref(serverNow())
const wsLive = computed(() => {
  void nowTick.value
  return typeof isLive === 'function' ? isLive() : true
})
const staleLockReason = computed(() =>
  wsLive.value ? '' : '行情/指令链路已断开或陈旧，交易操作已自动锁定',
)

/** 真实 TCA 滑点索引：clientOrderId -> vwapSlippageBps（严格来源于 fetchLiveTca，缺失显 —）。 */
const tcaSlippageMap = ref<Map<string, number | null>>(new Map())

async function refreshTca(force = false) {
  const res = await withOfflineSettlement(() => fetchLiveTca({ account: book.value }), {
    timeoutMs: 3500,
    fastFailIfOffline: !force,
  })
  if (disposed || !res.ok) return
  const map = new Map<string, number | null>()
  for (const ord of res.data.orders) {
    if (ord.clientOrderId) map.set(ord.clientOrderId, ord.vwapSlippageBps)
  }
  tcaSlippageMap.value = map
}

watch(book, () => {
  void accountStore.refresh()
  void trade.refresh(book.value)
  void refreshTca()
})

function flushPrefill(patch: OrderPrefillPatch) {
  const safePatch: OrderPrefillPatch = { ...patch }
  if (typeof ticketRef.value?.prefill === 'function') {
    ticketRef.value.prefill(safePatch)
    pendingPrefill.value = null
  } else {
    pendingPrefill.value = { ...(pendingPrefill.value ?? {}), ...safePatch }
  }
}

watch(
  () => tab.value === 'order',
  async (isOrder) => {
    if (!isOrder || !pendingPrefill.value) return
    await nextTick()
    if (typeof ticketRef.value?.prefill === 'function' && pendingPrefill.value) {
      ticketRef.value.prefill(pendingPrefill.value)
      pendingPrefill.value = null
    }
  },
)

/** 监听 FDC3 联动组标的切换（抑制本面板发起的回声，避免重复刷新）。 */
watch(
  () => panelLink.symbol.value,
  (next) => {
    if (!next || panelLink.group.value === 'unlinked' || panelLink.isSelfEcho.value) return
    if (SYMBOL_RE.test(next)) {
      flushPrefill({ symbol: next })
    }
  },
)

function broadcastSymbol(code: string) {
  const next = normalizeCode(code)
  if (!next || !SYMBOL_RE.test(next)) return
  panelLink.broadcast(next)
}

function applyOrderParams(params: Record<string, unknown>) {
  const patch: OrderPrefillPatch = {}
  const pSymbol = params.symbol
  if (typeof pSymbol === 'string' && pSymbol.trim()) {
    const next = normalizeCode(pSymbol)
    if (next && SYMBOL_RE.test(next)) {
      patch.symbol = next
      broadcastSymbol(next)
    }
  }
  const pSide = params.side
  if (pSide === 'buy' || pSide === 'sell') patch.side = pSide
  if (params.price != null) patch.price = params.price as number | string
  if (params.volume != null && Number.isFinite(Number(params.volume)) && Number(params.volume) > 0) {
    patch.volume = Number(params.volume)
  }
  if (Object.keys(patch).length > 0) flushPrefill(patch)
}

const offPanelParams = onPanelParams('trade-bar', applyOrderParams)

function onQuickPrice(ev: Event) {
  const detail = (ev as CustomEvent<{ symbol?: string; price?: number; side?: 'buy' | 'sell'; autoExecute?: boolean }>).detail
  if (!detail) return
  const patch: OrderPrefillPatch = {}
  if (detail.symbol != null && detail.symbol !== '') {
    const next = normalizeCode(detail.symbol)
    if (!next || !SYMBOL_RE.test(next)) return
    patch.symbol = next
    patch.volume = minBuyLot(next)
  }
  if (detail.side === 'buy' || detail.side === 'sell') patch.side = detail.side
  if (detail.price != null && Number.isFinite(detail.price) && detail.price > 0) {
    patch.price = detail.price
    tab.value = 'order'
  }
  /* 永远 autoExecute: false，仅预填试算不自动发单 */
  flushPrefill(patch)
}

function onOrderSubmitted() {
  tab.value = 'open'
}

/* ---------- 执行链闸门前置引导 ---------- */

const TRADE_GATES = ['risk_engine', 'risk_config', 'risk_killswitch', 'sim_admission', 'broker_gw']
const readiness = ref<OpsReadiness | null>(null)
const readinessBlockers = computed(() => (readiness.value?.blockers ?? []).filter((b) => TRADE_GATES.includes(b.gate)))
const offlineReason = ref('')

async function refreshReadiness(force = false) {
  const res = await withOfflineSettlement(() => getOpsReadiness(), {
    timeoutMs: 3500,
    fastFailIfOffline: !force,
  })
  if (disposed) return
  if (res.ok) {
    readiness.value = res.data
    offlineReason.value = ''
  } else if (res.offline) {
    offlineReason.value = res.reason
  }
}

/* ---------- 委托 / 持仓 / 成交 表格模型 ---------- */

const openOrders = computed(() => trade.orders.filter((o) => canCancelOrder(o.status)))
const cancellingAll = ref(false)
const cancelAllArmed = ref(false)
let cancelArmTimer: ReturnType<typeof setTimeout> | undefined

function formatOrderAge(iso: string | null | undefined, nowMs: number): string {
  if (!iso) return '—'
  const t = Date.parse(iso)
  if (!Number.isFinite(t)) return '—'
  const sec = Math.max(0, Math.floor((nowMs - t) / 1000))
  if (sec < 60) return `${sec}s`
  const min = Math.floor(sec / 60)
  if (min < 60) return `${min}m${String(sec % 60).padStart(2, '0')}s`
  const hr = Math.floor(min / 60)
  return `${hr}h${String(min % 60).padStart(2, '0')}m`
}

function fillPctOf(volume: number | null | undefined, filled: number | null | undefined): number | null {
  if (volume == null || volume <= 0 || filled == null) return null
  return Math.max(0, Math.min(100, (filled / volume) * 100))
}

interface OrderRow extends Record<string, unknown> {
  id: string
  symbol: string
  side: string
  price: number | null
  volume: number | null
  filled: number | null
  fillPct: number | null
  age: string
  vwapSlippageBps: number | null
  status: string
  reason: string
  actions: string
}

const openOrderColumns: NtTableColumn<OrderRow>[] = [
  { key: 'id', title: '编号', width: '112px', mono: true },
  { key: 'symbol', title: '证券', kind: 'symbol', symbolMode: 'inline', width: '148px' },
  { key: 'side', title: '方向', width: '56px' },
  { key: 'price', title: '限价', align: 'right', mono: true, width: '78px' },
  { key: 'volume', title: '数量', align: 'right', mono: true, width: '72px' },
  { key: 'fillPct', title: '进度', kind: 'progress', progressMax: 100, width: '96px' },
  { key: 'age', title: '挂龄', align: 'right', mono: true, width: '68px' },
  { key: 'vwapSlippageBps', title: '滑点(bps)', kind: 'bps', bpsPrecision: 1, width: '84px' },
  { key: 'status', title: '状态', width: '124px' },
  { key: 'actions', title: '操作', width: '116px' },
]

const allOrderColumns: NtTableColumn<OrderRow>[] = openOrderColumns.filter((c) => c.key !== 'actions')

function toOrderRows(list: typeof trade.orders): OrderRow[] {
  const nowMs = nowTick.value
  const slip = tcaSlippageMap.value
  return list.map((o) => ({
    id: o.id,
    symbol: o.symbol,
    side: o.side,
    price: o.price,
    volume: o.volume,
    filled: o.filled,
    fillPct: fillPctOf(o.volume, o.filled),
    age: formatOrderAge(o.createdAt || (o as { time?: string }).time, nowMs),
    vwapSlippageBps: slip.has(o.id) ? (slip.get(o.id) ?? null) : null,
    status: o.status,
    reason: o.reason ?? '',
    actions: o.id,
  }))
}

const openOrderRows = computed<OrderRow[]>(() => toOrderRows(openOrders.value))
const allOrderRows = computed<OrderRow[]>(() => toOrderRows(trade.orders))

async function cancelAllOpen() {
  if (auth.isViewer() || cancellingAll.value || !openOrders.value.length || !wsLive.value) return
  if (book.value === 'LIVE' && !cancelAllArmed.value) {
    cancelAllArmed.value = true
    if (cancelArmTimer) clearTimeout(cancelArmTimer)
    cancelArmTimer = setTimeout(() => {
      cancelAllArmed.value = false
    }, 8000)
    void toast.warn('请再次点击确认实盘全撤', `将撤销当前 ${openOrders.value.length} 笔实盘未终态委托（8 秒内有效）`)
    return
  }
  cancelAllArmed.value = false
  if (cancelArmTimer) clearTimeout(cancelArmTimer)
  cancellingAll.value = true
  try {
    const targets = [...openOrders.value]
    const settled = await Promise.allSettled(targets.map((o) => trade.cancel(book.value, o.id)))
    const ok = settled.filter((s) => s.status === 'fulfilled').length
    const failed = settled.filter((s): s is PromiseRejectedResult => s.status === 'rejected')
    void accountStore.refresh()
    if (failed.length === 0) void toast.success('一键全撤已发出', `共撤销 ${ok} 笔未终态委托`)
    else if (ok === 0) void toast.warn('一键全撤失败', messageOf(failed[0]?.reason))
    else void toast.warn('部分撤单未成功', `成功 ${ok} 笔，失败 ${failed.length} 笔`)
  } finally {
    cancellingAll.value = false
  }
}

interface NetPnlBreakdown {
  gross: number
  sellNotional: number
  stampDuty: number
  stampExempt: boolean
  commission: number
  transferFee: number
  totalSellFee: number
  net: number
  netRatio: number | null
}

/** A 股卖出平仓净浮盈明细（2023-08 印花税 0.05%，ETF/LOF/可转债/REITs 免征；过户费 0.001%；佣金按万2.5 最低5元估算）。 */
function netPnlBreakdown(p: {
  symbol: string
  quantity: number | null
  avgCost: number | null
  lastPrice: number | null
}): NetPnlBreakdown | null {
  if (p.quantity == null || p.avgCost == null || p.lastPrice == null) return null
  const gross = (p.lastPrice - p.avgCost) * p.quantity
  const sellNotional = Math.max(0, p.lastPrice * p.quantity)
  const stampExempt = pricePrecision(p.symbol) === 3
  const stampDuty = stampExempt ? 0 : sellNotional * 0.0005
  const transferFee = stampExempt ? 0 : sellNotional * 0.00001
  const commission = sellNotional > 0 ? Math.max(5, sellNotional * 0.00025) : 0
  const totalSellFee = stampDuty + transferFee + commission
  const net = gross - totalSellFee
  const costBase = p.avgCost * p.quantity
  const netRatio = costBase > 0 ? net / costBase : null
  return {
    gross,
    sellNotional,
    stampDuty,
    stampExempt,
    commission,
    transferFee,
    totalSellFee,
    net,
    netRatio,
  }
}

function pnlAmount(p: { quantity: number | null; avgCost: number | null; lastPrice: number | null }): number | null {
  if (p.quantity == null || p.avgCost == null || p.lastPrice == null) return null
  return (p.lastPrice - p.avgCost) * p.quantity
}

function pnlRatioText(p: { avgCost: number | null; lastPrice: number | null }): { text: string; value: number | null } {
  if (p.avgCost == null || p.avgCost === 0 || p.lastPrice == null) return { text: '—', value: null }
  const r = (p.lastPrice - p.avgCost) / p.avgCost
  return { text: `${r > 0 ? '+' : ''}${(r * 100).toFixed(1)}%`, value: r }
}

function pnlTooltip(p: {
  symbol: string
  quantity: number | null
  avgCost: number | null
  lastPrice: number | null
}): string | undefined {
  const b = netPnlBreakdown(p)
  if (!b) return undefined
  const sign = (v: number) => (v > 0 ? `+${amount(v)}` : amount(v))
  const stampNote = b.stampExempt ? '印花税 0.00（免征）' : `印花税 ${amount(b.stampDuty)}`
  const ratioPart = b.netRatio != null ? ` (${b.netRatio > 0 ? '+' : ''}${(b.netRatio * 100).toFixed(2)}%)` : ''
  return `毛浮盈 ${sign(b.gross)} ｜ 预估卖出费 ${amount(b.totalSellFee)}（${stampNote} + 佣金 ${amount(b.commission)} + 过户 ${amount(b.transferFee)}）｜ 扣费净浮盈 ${sign(b.net)}${ratioPart}`
}

function sellable(p: { quantity: number | null; available: number | null }): { text: string; hold: boolean; title: string } {
  if (p.available == null) return { text: '—', hold: false, title: '可卖股数未读到' }
  const locked = p.quantity != null && p.quantity > p.available ? p.quantity - p.available : 0
  if (p.available === 0) {
    return {
      text: locked > 0 ? `T+1 锁 ${locked}` : 'T+1 不可卖',
      hold: true,
      title: locked > 0 ? `今买 ${locked} 股受 T+1 冻结，次交易日可卖` : '今日无可卖股份（T+1 冻结）',
    }
  }
  if (locked > 0) {
    return {
      text: `${p.available} (锁${locked})`,
      hold: false,
      title: `可卖 ${p.available} 股，另有 ${locked} 股今买受 T+1 冻结`,
    }
  }
  return { text: String(p.available), hold: false, title: `全额可卖 ${p.available} 股` }
}

interface PositionRow extends Record<string, unknown> {
  symbol: string
  quantity: number | null
  available: number | null
  avgCost: number | null
  lastPrice: number | null
  pnlAmt: number | null
  pnlPct: string
  sellableText: string
}

const positionColumns: NtTableColumn<PositionRow>[] = [
  { key: 'symbol', title: '证券', kind: 'symbol', symbolMode: 'inline', width: '148px' },
  { key: 'quantity', title: '数量', align: 'right', mono: true, width: '68px' },
  { key: 'available', title: '可用', align: 'right', mono: true, width: '68px' },
  { key: 'avgCost', title: '成本', align: 'right', mono: true, width: '74px' },
  { key: 'lastPrice', title: '现价', align: 'right', mono: true, width: '74px' },
  { key: 'pnlAmt', title: '浮盈额', align: 'right', mono: true, width: '82px' },
  { key: 'pnlPct', title: '浮盈%', align: 'right', mono: true, width: '68px' },
  { key: 'sellableText', title: '今日可卖', align: 'right', mono: true, width: '96px' },
]

const positionRows = computed<PositionRow[]>(() =>
  accountStore.positions.map((p) => ({
    symbol: p.symbol,
    quantity: p.quantity,
    available: p.available,
    avgCost: p.avgCost,
    lastPrice: p.lastPrice,
    pnlAmt: pnlAmount(p),
    pnlPct: pnlRatioText(p).text,
    sellableText: sellable(p).text,
  })),
)

/** 持仓行双击反向平仓预填（严格 autoExecute: false，仅切换下单页签并预填卖单待确认）。 */
function onPositionDblClick(row: PositionRow) {
  const code = normalizeCode(row.symbol)
  if (!code) return
  broadcastSymbol(code)
  const qty = row.available != null && row.available > 0 ? row.available : undefined
  const patch: OrderPrefillPatch = {
    symbol: code,
    side: 'sell',
    ...(row.lastPrice != null && row.lastPrice > 0 ? { price: row.lastPrice } : {}),
    ...(qty ? { volume: qty } : {}),
  }
  tab.value = 'order'
  flushPrefill(patch)
  if (!qty) {
    void toast.warn('T+1 冻结提示', `${code} 今日可卖为 0，已预填代码待次日或确认`)
  }
}

/** 委托行双击反向预填平仓/补单（autoExecute: false）。 */
function onOrderDblClick(row: OrderRow) {
  const code = normalizeCode(row.symbol)
  if (!code) return
  broadcastSymbol(code)
  const reverseSide: 'buy' | 'sell' = row.side === 'buy' ? 'sell' : 'buy'
  tab.value = 'order'
  flushPrefill({
    symbol: code,
    side: reverseSide,
    ...(row.price != null && row.price > 0 ? { price: row.price } : {}),
    ...(row.volume != null && row.volume > 0 ? { volume: row.volume } : {}),
  })
}

interface FillRow extends Record<string, unknown> {
  rowKey: string
  time: string
  symbol: string
  side: string
  qty: number | null
  price: number | null
  amount: number | null
}

const fillColumns: NtTableColumn<FillRow>[] = [
  { key: 'time', title: '时间', mono: true, width: '78px' },
  { key: 'symbol', title: '证券', kind: 'symbol', symbolMode: 'inline', width: '148px' },
  { key: 'side', title: '方向', width: '56px' },
  { key: 'qty', title: '量', align: 'right', mono: true, width: '68px' },
  { key: 'price', title: '价', align: 'right', mono: true, width: '74px' },
  { key: 'amount', title: '额', align: 'right', mono: true, width: '82px' },
]

const fillRows = computed<FillRow[]>(() =>
  trade.fills.slice(0, 50).map((f, i) => ({
    rowKey: `${f.id}-${i}`,
    time: clock(f.time) || '—',
    symbol: f.symbol,
    side: f.side,
    qty: f.qty,
    price: f.price,
    amount: f.amount,
  })),
)

function orderStatusEntry(status: string | null | undefined) {
  const key = String(status || '').toLowerCase()
  if (key === 'new' || key === 'pending') return statusOf('order.pending')
  if (key === 'accepted' || key === 'submitted') return statusOf('order.submitted')
  if (key === 'pending_confirm') return statusOf('order.pending_confirm')
  if (key === 'partial') return statusOf('order.partial')
  if (key === 'filled') return statusOf('order.filled')
  if (key === 'cancelled' || key === 'canceled') return statusOf('order.cancelled')
  if (key === 'rejected') return statusOf('order.rejected')
  if (key === 'expired') return statusOf('order.expired')
  return null
}

const badge = computed(() => {
  if (book.value === 'LIVE') {
    return liveAllowed.value
      ? {
          text: statusOf('auth.live').text,
          tone: statusOf('auth.live').tone,
          note: '实盘总闸已开（admission 信封）；新委托仍走确认与风控试算',
        }
      : {
          text: `LIVE · ${statusOf('auth.unauthorized').text}`,
          tone: statusOf('auth.unauthorized').tone,
          note: '实盘总闸未开：经交易面板的准入证据与授权开关核验',
        }
  }
  return {
    text: statusOf('auth.sim').text,
    tone: statusOf('auth.sim').tone,
    note: '模拟账本撮合，不等同实盘成交',
  }
})

const REFRESH_MS = 10_000
const READINESS_MS = 30_000
let refreshTimer: ReturnType<typeof setInterval> | undefined
let readinessTimer: ReturnType<typeof setInterval> | undefined
let clockTimer: ReturnType<typeof setInterval> | undefined
const bookFreshAt = ref<number | null>(null)

function refreshBook(force = false) {
  const opts = { timeoutMs: 3500, fastFailIfOffline: !force }
  void Promise.all([
    withOfflineSettlement(() => accountStore.refresh(), opts),
    withOfflineSettlement(() => trade.refresh(book.value), opts),
    withOfflineSettlement(() => risk.refresh(), opts),
  ]).then(([accRes, trdRes, rskRes]) => {
    if (disposed) return
    if (accRes.ok || trdRes.ok || rskRes.ok) {
      bookFreshAt.value = serverNow()
      offlineReason.value = ''
    } else if (accRes.offline || trdRes.offline || rskRes.offline) {
      offlineReason.value = accRes.reason || trdRes.reason || rskRes.reason
    }
  })
  void refreshTca(force)
}

function openTradePanel() {
  getWorkbench()?.openPanel('trade')
}

function syncPanelIdFromDom() {
  const host = rootEl.value?.closest<HTMLElement>('[data-nt-panel-id]')
  const detected = host?.dataset.ntPanelId?.trim()
  if (detected && detected !== panelId.value) panelId.value = detected
}

onMounted(() => {
  syncPanelIdFromDom()
  window.addEventListener('nt:panel-id-assigned', syncPanelIdFromDom)
  const staged = consumePanelParams('trade-bar')
  if (staged) applyOrderParams(staged)
  window.addEventListener('nt:quick-price', onQuickPrice)
  refreshBook()
  void refreshReadiness()
  admission.startPolling()
  clockTimer = setInterval(() => {
    if (!disposed && !document.hidden) nowTick.value = serverNow()
  }, 1000)
  refreshTimer = setInterval(() => {
    if (disposed || document.hidden || !wsLive.value) return
    void trade.refresh(book.value)
    void refreshTca()
  }, REFRESH_MS)
  readinessTimer = setInterval(() => {
    if (disposed || document.hidden) return
    void refreshReadiness()
  }, READINESS_MS)
})

onBeforeUnmount(() => {
  disposed = true
  offPanelParams()
  window.removeEventListener('nt:panel-id-assigned', syncPanelIdFromDom)
  window.removeEventListener('nt:quick-price', onQuickPrice)
  if (clockTimer) clearInterval(clockTimer)
  if (refreshTimer) clearInterval(refreshTimer)
  if (readinessTimer) clearInterval(readinessTimer)
  if (cancelArmTimer) clearTimeout(cancelArmTimer)
})
</script>

<template>
  <div ref="rootEl" class="nt-page tb">
    <header class="bar nt-card-head">
      <div class="bar__left">
        <NtTabs
          v-model="tab"
          :items="[
            { value: 'order', label: '下单' },
            { value: 'open', label: `当前委托${openOrders.length ? ` ${openOrders.length}` : ''}` },
            { value: 'all', label: '委托记录' },
            { value: 'hold', label: '持仓成交' },
          ]"
        />
      </div>
      <div class="bar__right">
        <span class="auth" :title="badge.note">
          <span class="auth__label">授权</span>
          <NtBadge :tone="badge.tone">{{ badge.text }}</NtBadge>
        </span>
        <span class="readout">
          <span class="readout__book">{{ book }}</span>
          <span class="readout__sep">·</span>
          <span>可用 {{ accountStore.cash != null ? compactAmount(accountStore.cash) : '—' }}</span>
          <span class="readout__equity">
            · 净值 {{ accountStore.equity != null ? compactAmount(accountStore.equity) : '—' }}
          </span>
        </span>
        <NtButton size="sm" variant="ghost" :loading="trade.loading" @click="refreshBook(true); void refreshReadiness(true)">刷新</NtButton>
        <NtButton size="sm" variant="ghost" title="全量订单中心（信号草稿/核对流水）" @click="openTradePanel">
          交易面板 ↗
        </NtButton>
      </div>
    </header>

    <div v-if="offlineReason && tab !== 'order'" class="tb__offline" role="status">
      <span>后端账本离线收敛：{{ offlineReason }}</span>
      <NtButton size="sm" variant="ghost" @click="refreshBook(true); void refreshReadiness(true)">重试连接</NtButton>
    </div>

    <div v-if="!wsLive && tab !== 'order'" class="tb__stale" role="status">
      <span>{{ staleLockReason }}</span>
      <NtButton size="sm" variant="ghost" @click="refreshBook(true)">重新同步</NtButton>
    </div>

    <section v-if="tab === 'order'" class="order">
      <NtBlockerCard
        v-if="readiness && !readiness.ready && readinessBlockers.length"
        :ready="false"
        :blockers="readinessBlockers"
        :as-of="clock(readiness.asOf)"
        title="下单前置检查"
        @navigate="openDeeplink"
      />
      <OrderTicketCore
        ref="ticketRef"
        mode="compact"
        :book="book"
        :enable-hotkeys="tab === 'order'"
        follow-symbol-store
        @submitted="onOrderSubmitted"
      />
    </section>

    <section v-else-if="tab === 'open'" class="nt-terminal-card tb-card">
      <p v-if="!trade.ready && !trade.orders.length" class="nt-empty">委托未读到，点「刷新」重试。</p>
      <p v-else-if="!openOrders.length" class="nt-empty">当前没有未终态委托。</p>
      <template v-else>
        <div class="nt-card-subbar open-bar">
          <span class="nt-note">共 {{ openOrders.length }} 笔未终态委托 · 双击行反向预填</span>
          <NtButton
            v-if="!auth.isViewer()"
            size="sm"
            variant="danger"
            :loading="cancellingAll"
            :disabled="!wsLive"
            :title="staleLockReason || '撤销全部未终态委托'"
            @click="cancelAllOpen"
          >
            {{ cancelAllArmed ? '确认全撤 LIVE?' : '一键全撤' }}
          </NtButton>
        </div>
        <NtTable
          :columns="openOrderColumns"
          :rows="openOrderRows"
          row-key="id"
          table-id="trade-bar-open"
          dense
          virtual
          clickable
          height="240px"
          empty="当前没有未终态委托。"
          @row-dblclick="onOrderDblClick"
        >
          <template #cell-id="{ row }">
            <span class="mono">{{ row.id.slice(0, 13) }}…</span>
          </template>
          <template #cell-side="{ row }">
            <span :class="pnlClass(row.side === 'buy' ? 1 : row.side === 'sell' ? -1 : 0)">{{ sideLabel(row.side) }}</span>
          </template>
          <template #cell-price="{ row }">{{ price(row.price, row.symbol) }}</template>
          <template #cell-volume="{ row }">{{ row.volume ?? '—' }}</template>
          <template #cell-status="{ row }">
            <NtBadge :tone="orderStatusEntry(row.status)?.tone ?? 'neutral'">
              {{ orderStatusEntry(row.status)?.text ?? (row.status || '—') }}
            </NtBadge>
            <span v-if="row.reason" class="tb-reason"> · {{ row.reason }}</span>
          </template>
          <template #cell-actions="{ row }">
            <div class="tb-ops" @click.stop>
              <NtButton
                v-if="row.status.toLowerCase() === 'pending_confirm'"
                size="sm"
                :disabled="!wsLive"
                :title="staleLockReason || '确认委托'"
                @click="void trade.confirm(book, row.id)"
              >
                确认
              </NtButton>
              <NtButton
                size="sm"
                variant="ghost"
                :disabled="!wsLive"
                :title="staleLockReason || '撤销委托'"
                @click="void trade.cancel(book, row.id)"
              >
                撤销
              </NtButton>
            </div>
          </template>
        </NtTable>
      </template>
    </section>

    <section v-else-if="tab === 'all'" class="nt-terminal-card tb-card">
      <p v-if="!trade.orders.length" class="nt-empty">
        {{ trade.ready ? '还没有委托。' : '委托未读到，点「刷新」重试。' }}
      </p>
      <NtTable
        v-else
        :columns="allOrderColumns"
        :rows="allOrderRows"
        row-key="id"
        table-id="trade-bar-all"
        dense
        virtual
        clickable
        height="260px"
        empty="还没有委托。"
        @row-dblclick="onOrderDblClick"
      >
        <template #cell-id="{ row }">
          <span class="mono">{{ row.id.slice(0, 13) }}…</span>
        </template>
        <template #cell-side="{ row }">
          <span :class="pnlClass(row.side === 'buy' ? 1 : row.side === 'sell' ? -1 : 0)">{{ sideLabel(row.side) }}</span>
        </template>
        <template #cell-price="{ row }">{{ price(row.price, row.symbol) }}</template>
        <template #cell-volume="{ row }">{{ row.volume ?? '—' }}</template>
        <template #cell-status="{ row }">
          <NtBadge :tone="orderStatusEntry(row.status)?.tone ?? 'neutral'">
            {{ orderStatusEntry(row.status)?.text ?? (row.status || '—') }}
          </NtBadge>
        </template>
      </NtTable>
    </section>

    <section v-else>
      <div class="hold">
        <div class="nt-terminal-card tb-card">
          <div class="nt-card-head hold__head">
            <h2 class="nt-panel__title">持仓</h2>
            <span class="nt-note">双击行反向平仓预填</span>
            <NtFreshness label="账本" :at="bookFreshAt" />
          </div>
          <p v-if="!accountStore.positionsOk" class="nt-empty">持仓未读到，不能按账面为空处理；点「刷新」重试。</p>
          <p v-else-if="!trade.ready && !accountStore.positions.length" class="nt-empty">读取中…</p>
          <NtTable
            v-else-if="accountStore.positions.length"
            :columns="positionColumns"
            :rows="positionRows"
            row-key="symbol"
            table-id="trade-bar-positions"
            dense
            virtual
            clickable
            height="220px"
            empty="当前账本没有持仓。"
            @row-dblclick="onPositionDblClick"
          >
            <template #cell-quantity="{ row }">{{ row.quantity ?? '—' }}</template>
            <template #cell-available="{ row }">{{ row.available ?? '—' }}</template>
            <template #cell-avgCost="{ row }">{{ price(row.avgCost, row.symbol) }}</template>
            <template #cell-lastPrice="{ row }">
              <span :class="pnlClass(row.lastPrice != null && row.avgCost != null ? row.lastPrice - row.avgCost : 0)">
                {{ price(row.lastPrice, row.symbol) }}
              </span>
            </template>
            <template #cell-pnlAmt="{ row }">
              <span
                :class="[pnlClass(row.pnlAmt), { 'pnl-tip': Boolean(pnlTooltip(row)) }]"
                :title="pnlTooltip(row)"
              >
                {{ row.pnlAmt != null ? amount(row.pnlAmt) : '—' }}
              </span>
            </template>
            <template #cell-pnlPct="{ row }">
              <span
                :class="[pnlClass(pnlRatioText(row).value), { 'pnl-tip': Boolean(pnlTooltip(row)) }]"
                :title="pnlTooltip(row)"
              >
                {{ row.pnlPct }}
              </span>
            </template>
            <template #cell-sellableText="{ row }">
              <span
                class="sellable"
                :class="{ 'sellable--hold': sellable(row).hold }"
                :title="sellable(row).title"
              >
                {{ row.sellableText }}
              </span>
            </template>
          </NtTable>
          <p v-else class="nt-empty">当前账本没有持仓。</p>
        </div>

        <div class="nt-terminal-card tb-card">
          <div class="nt-card-head hold__head">
            <h2 class="nt-panel__title">最近成交</h2>
          </div>
          <p v-if="!trade.fills.length" class="nt-empty">{{ trade.ready ? '还没有成交。' : '成交未读到。' }}</p>
          <NtTable
            v-else
            :columns="fillColumns"
            :rows="fillRows"
            row-key="rowKey"
            table-id="trade-bar-fills"
            dense
            virtual
            height="220px"
            empty="还没有成交。"
          >
            <template #cell-time="{ row }">
              <span class="mono dim">{{ row.time }}</span>
            </template>
            <template #cell-side="{ row }">
              <span :class="pnlClass(row.side === 'buy' ? 1 : -1)">{{ sideLabel(row.side) }}</span>
            </template>
            <template #cell-qty="{ row }">{{ row.qty ?? '—' }}</template>
            <template #cell-price="{ row }">{{ price(row.price, row.symbol) }}</template>
            <template #cell-amount="{ row }">{{ compactAmount(row.amount) }}</template>
          </NtTable>
        </div>
      </div>
    </section>
  </div>
</template>

<style scoped>
.tb {
  container-type: inline-size;
  display: flex;
  flex-direction: column;
  gap: 8px;
  min-width: 0;
  font-size: var(--nt-fs-body);
}

.bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  height: 34px;
  min-height: 32px;
  max-height: 36px;
  padding: 0 4px 4px;
  border-bottom: 1px solid var(--nt-border-1);
  flex-wrap: nowrap;
  overflow: hidden;
}

.bar__left {
  min-width: 0;
  flex: 1 1 auto;
  overflow-x: auto;
  scrollbar-width: none;
}

.bar__left::-webkit-scrollbar {
  display: none;
}

.bar__right {
  display: flex;
  align-items: center;
  gap: 6px;
  white-space: nowrap;
  flex-shrink: 0;
}

.auth {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.readout {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 24px;
  padding: 0 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
}

.tb__offline,
.tb__stale {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 6px 10px;
  border-radius: var(--nt-radius-s);
  border: 1px solid color-mix(in srgb, var(--nt-warn) 45%, var(--nt-border-1));
  background: var(--nt-warn-soft);
  font-size: var(--nt-fs-caption);
  color: var(--nt-warn);
}

.order {
  display: flex;
  flex-direction: column;
  gap: 8px;
  min-width: 0;
  padding: 10px 12px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-bg);
}

.tb-card {
  display: flex;
  flex-direction: column;
  gap: 6px;
  min-width: 0;
  padding: 8px;
}

.open-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  min-height: 28px;
}

.tb-ops {
  display: inline-flex;
  align-items: center;
  gap: 4px;
}

.tb-reason {
  color: var(--nt-text-3);
  font-size: var(--nt-fs-micro);
}

.pnl-tip {
  text-decoration: underline dotted var(--nt-border-2);
  text-underline-offset: 2px;
  cursor: help;
}

.dim {
  color: var(--nt-text-3);
}

.sellable {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  color: var(--nt-text-2);
}

.sellable--hold {
  color: var(--nt-text-3);
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

.hold {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 12px;
}

.hold__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  min-height: 32px;
}

@container (max-width: 820px) {
  .hold {
    grid-template-columns: 1fr;
  }
}

@container (max-width: 760px) {
  .bar {
    flex-wrap: nowrap;
    max-height: 36px;
    gap: 4px;
  }

  .auth__label,
  .readout__equity {
    display: none;
  }

  .readout {
    padding: 0 6px;
    font-size: var(--nt-fs-micro);
  }
}

@container (max-width: 680px) {
  .readout {
    display: none;
  }
}

@container (max-width: 540px) {
  .bar__left :deep(.nt-tabs__item) {
    padding-inline: var(--nt-sp-1);
    font-size: var(--nt-fs-caption);
  }
}
</style>
