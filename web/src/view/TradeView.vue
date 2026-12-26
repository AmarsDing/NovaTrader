<script setup lang="ts">
/**
 * 全量交易中心（TradeView · 曜石 Obsidian）：
 * - 委托单完全收敛至全站唯一 <OrderTicketCore mode="full">（零重复表单/试算/确认逻辑）；
 * - 持仓 / 委托 / 成交三表全面升级至 NtTable 虚拟滚动 + 跳变闪烁 + 列显隐持久化；
 * - 持仓行双击（row-dblclick）一键预填反向卖单至 OrderTicketCore；
 * - 活动委托行右键（NtContextMenu）支持：撤单 / 改价重下 / 查看 F10 基本面 / CSV 导出。
 */
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { fetchLiveTca } from '@/api/deep'
import { getRiskState, type RiskStateView } from '@/api/risk'
import {
  cancelOrder,
  getAccount,
  getChannelStatus,
  listFills,
  listOrders,
  listPositions,
  type AccountSnapshot,
  type ChannelStatus,
  type Fill,
  type Order,
  type Position,
} from '@/api/trade'
import { router } from '@/router'
import { useAccountStore } from '@/stores/account'
import { useAdmissionStore } from '@/stores/admission'
import { useAuthStore } from '@/stores/auth'
import { useF10Store } from '@/stores/f10'
import { useRiskStore } from '@/stores/risk'
import { usePanelLinkGroup } from '@/stores/symbol'
import NtBadge from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtContextMenu, { type NtContextMenuItem } from '@/ui/NtContextMenu.vue'
import NtErrorGuide from '@/ui/NtErrorGuide.vue'
import NtHint from '@/ui/NtHint.vue'
import NtSelect from '@/ui/NtSelect.vue'
import NtTable, { type NtTableColumn } from '@/ui/NtTable.vue'
import { useToast } from '@/ui/useToast'
import { downloadCsv } from '@/utils/csv'
import {
  amount,
  canCancelOrder,
  messageOf,
  orderStatusLabel,
  pnlClass,
  pnlSign,
  price,
  ratioPct,
  sideLabel,
  signed,
} from '@/utils/format'
import { loadPanelPrefs, savePanelPrefs } from '@/utils/panel-prefs'
import { withOfflineSettlement } from '@/utils/offline-guard'
import { serverNow } from '@/utils/server-clock'
import { formatDate, formatDateTime } from '@/utils/time'
import OrderTicketCore from '@/widgets/OrderTicketCore.vue'
import { consumePanelParams, onPanelParams } from '@/workspace/panel-bus'
import * as wsHub from '@/ws/hub'
import { onPush, onResync } from '@/ws/hub'
import { PAPER_DAYS_REQUIRED } from './decision-desk'
import { createPageRefresh } from './page-refresh'
import PaperAdmission from './PaperAdmission.vue'
import { draftPrice, normalizeBook, signalContextOf, type SignalDraftContext } from './trade-draft'

const auth = useAuthStore()
const accountStore = useAccountStore()
const riskStore = useRiskStore()
const admission = useAdmissionStore()
const toast = useToast()

const pageEl = ref<HTMLElement | null>(null)
const panelId = ref('trade')
const panelLink = usePanelLinkGroup(panelId)
const nowTick = ref(serverNow())
const tcaVwapMap = ref<Record<string, number | null>>({})
const wsLive = computed(() => (typeof wsHub.isLive === 'function' ? wsHub.isLive() : true))

let ageTimer: ReturnType<typeof setInterval> | null = null

function formatOrderAge(createdAt: string | undefined, nowMs: number): string {
  if (!createdAt) return '—'
  const ts = Date.parse(createdAt)
  if (!Number.isFinite(ts)) return '—'
  const sec = Math.max(0, Math.floor((nowMs - ts) / 1000))
  if (sec < 60) return `${sec}s`
  const min = Math.floor(sec / 60)
  const remSec = sec % 60
  if (min < 60) return `${min}m${String(remSec).padStart(2, '0')}s`
  const hr = Math.floor(min / 60)
  const remMin = min % 60
  return `${hr}h${String(remMin).padStart(2, '0')}m`
}

watch(panelLink.symbol, (sym) => {
  if (panelLink.isSelfEcho.value || !sym) return
  if (typeof ticketRef.value?.prefill === 'function') {
    ticketRef.value.prefill({ symbol: sym })
  }
})

const ticketRef = ref<InstanceType<typeof OrderTicketCore> | null>(null)
const account = ref('SIM')
const positions = ref<Position[]>([])
const orders = ref<Order[]>([])
const fills = ref<Fill[]>([])
const error = ref('')
const hint = ref('')
const loading = ref(false)
const accountSnapshot = ref<AccountSnapshot | null>(null)
const riskSnapshot = ref<RiskStateView | null>(null)
const channelStatus = ref<ChannelStatus | null>(null)
const positionsOk = ref(false)
const ordersOk = ref(false)
const fillsOk = ref(false)
const readAt = ref(0)
const signalContext = ref<SignalDraftContext | null>(null)

let readSequence = 0
let disposed = false
let contextVersion = 0
const refreshKey = () => `${account.value}:${contextVersion}`
const refreshes = createPageRefresh({ key: refreshKey, read: readPage, pushIntervalMs: 0 })
let pollTimer: ReturnType<typeof setInterval> | null = null

const PREFS_KEY = 'nt.prefs.view.trade.v1'
const PREFS_ALLOW = { orderFilter: ['open', 'all'] } as const
const orderFilter = ref<'open' | 'all'>(
  (loadPanelPrefs(PREFS_KEY, PREFS_ALLOW).orderFilter as 'open' | 'all' | undefined) ?? 'open',
)
watch([orderFilter], () => savePanelPrefs(PREFS_KEY, PREFS_ALLOW, { orderFilter: orderFilter.value }))

const cancelAllBusy = ref(false)
const cancelAllArmed = ref(false)
let cancelAllTimer: ReturnType<typeof setTimeout> | null = null

const liveAllowed = computed(() => admission.liveEnabled)
const accountOptions = computed(() => [
  { value: 'SIM', label: 'SIM 模拟' },
  {
    value: 'LIVE',
    label: liveAllowed.value
      ? 'LIVE 实盘（总闸已开，委托仍走确认与风控）'
      : `LIVE 实盘（未授权：连续 ${PAPER_DAYS_REQUIRED} 日证据达标后走下方授权开关）`,
    disabled: !liveAllowed.value,
  },
])

const effectiveChannel = computed(() => {
  if (account.value === 'SIM') return 'sim'
  const ch = channelStatus.value?.channel?.toLowerCase() || ''
  return ch && ch !== 'sim' ? ch : 'unknown'
})

/* ---------- 表格行定义与列配置 ---------- */

interface PosRow extends Record<string, unknown> {
  symbol: string
  quantity: number | null
  available: number | null
  avgCost: number | null
  lastPrice: number | null
  marketValue: number | null
  pnl: number | null
  pnlPct: number | null
  actions: string
}

interface OrderRow extends Record<string, unknown> {
  id: string
  symbol: string
  side: string
  status: string
  price: number | null
  volume: number | null
  filled: number | null
  fillPct: number | null
  age: string
  vwapSlippageBps: number | null
  reason: string
  createdAt: string
  actions: string
}

interface FillRow extends Record<string, unknown> {
  id: string
  time: string
  symbol: string
  side: string
  price: number | null
  qty: number | null
  amount: number | null
  vwapSlippageBps: number | null
  actions: string
}

const posColumns: NtTableColumn<PosRow>[] = [
  { key: 'symbol', title: '证券', kind: 'symbol', symbolMode: 'inline', width: '150px', hideable: false },
  { key: 'quantity', title: '数量', align: 'right', sortable: true },
  { key: 'available', title: '可卖', align: 'right', sortable: true },
  { key: 'avgCost', title: '成本', align: 'right', sortable: true },
  { key: 'lastPrice', title: '现价', align: 'right', sortable: true, flash: 'price' },
  { key: 'marketValue', title: '市值', align: 'right', sortable: true },
  { key: 'pnl', title: '浮动盈亏', align: 'right', sortable: true, flash: 'diff' },
  { key: 'pnlPct', title: '盈亏%', align: 'right', sortable: true },
  { key: 'actions', title: '操作', width: '108px', hideable: false },
]

const orderColumns: NtTableColumn<OrderRow>[] = [
  { key: 'id', title: '编号', width: '128px' },
  { key: 'symbol', title: '证券', kind: 'symbol', symbolMode: 'inline', width: '148px', hideable: false },
  { key: 'side', title: '方向', width: '56px' },
  { key: 'status', title: '状态', width: '88px' },
  { key: 'price', title: '价格', align: 'right', sortable: true },
  { key: 'volume', title: '数量', align: 'right', sortable: true },
  { key: 'fillPct', title: '进度', kind: 'progress', progressMax: 100, width: '96px' },
  { key: 'age', title: '时长', align: 'right', mono: true, width: '68px' },
  { key: 'vwapSlippageBps', title: 'VWAP滑点', kind: 'bps', align: 'right', sortable: true, width: '92px' },
  { key: 'actions', title: '操作', width: '148px', hideable: false },
]

const fillColumns: NtTableColumn<FillRow>[] = [
  { key: 'time', title: '时间', sortable: true, width: '132px' },
  { key: 'symbol', title: '证券', kind: 'symbol', symbolMode: 'inline', width: '148px', hideable: false },
  { key: 'side', title: '方向', width: '56px' },
  { key: 'price', title: '价格', align: 'right', sortable: true },
  { key: 'qty', title: '数量', align: 'right', sortable: true },
  { key: 'amount', title: '金额', align: 'right', sortable: true },
  { key: 'vwapSlippageBps', title: 'VWAP滑点', kind: 'bps', align: 'right', sortable: true, width: '92px' },
  { key: 'actions', title: '操作', width: '68px', hideable: false },
]

const posRows = computed<PosRow[]>(() =>
  positions.value.map((p) => {
    const marketValue = p.lastPrice != null && p.quantity != null ? p.lastPrice * p.quantity : null
    const cost = p.avgCost != null && p.quantity != null ? p.avgCost * p.quantity : null
    const pnl = marketValue != null && cost != null ? marketValue - cost : null
    const pnlPct = pnl != null && cost ? pnl / cost : null
    return { ...p, marketValue, pnl, pnlPct, actions: p.symbol }
  }),
)

const orderRows = computed<OrderRow[]>(() => {
  const rows = orders.value.map((o): OrderRow => {
    const vol = o.volume
    const filled = o.filled
    const fillPct = vol != null && vol > 0 && filled != null ? Math.min(100, (filled / vol) * 100) : null
    const orderTime = o.createdAt || (o as { time?: string }).time || ''
    return {
      ...o,
      fillPct,
      age: formatOrderAge(orderTime, nowTick.value),
      vwapSlippageBps: Object.prototype.hasOwnProperty.call(tcaVwapMap.value, o.id) ? tcaVwapMap.value[o.id]! : null,
      reason: o.reason || '',
      createdAt: orderTime,
      actions: o.id,
    }
  })
  if (orderFilter.value === 'open') return rows.filter((row) => canCancelOrder(row.status))
  return rows
})

const hiddenTerminal = computed(
  () => orderFilter.value === 'open' && orders.value.some((row) => !canCancelOrder(row.status)),
)
const openOrders = computed(() => orders.value.filter((row) => canCancelOrder(row.status)))
const fillRows = computed<FillRow[]>(() =>
  fills.value.map((f) => ({
    ...f,
    vwapSlippageBps: Object.prototype.hasOwnProperty.call(tcaVwapMap.value, f.id) ? tcaVwapMap.value[f.id]! : null,
    actions: f.symbol,
  })),
)

const fillSummary = computed(() => {
  if (!fills.value.length) return null
  let buy = 0
  let sell = 0
  for (const f of fills.value) {
    const amt = f.amount ?? (f.price != null && f.qty != null ? f.price * f.qty : 0)
    if (f.side === 'buy') buy += amt
    else if (f.side === 'sell') sell += amt
  }
  return { count: fills.value.length, buy, sell, net: sell - buy }
})

// 账户 REST 不带当日盈亏，值来自推送；只在同一账本时借用。
const pnlDay = computed(
  () =>
    accountSnapshot.value?.dayPnl ??
    (accountSnapshot.value?.account?.toUpperCase() === accountStore.book ? accountStore.dayPnl : null),
)
const dailyBuyLimit = computed(
  () => riskStore.params?.['risk.max_daily_buys'] ?? riskStore.params?.['max_daily_buys'] ?? '—',
)
const pnlRealized = computed(() => accountSnapshot.value?.realized ?? null)
const pnlUnrealized = computed(() => accountSnapshot.value?.unrealized ?? null)

const channelPill = computed(() => {
  const c = channelStatus.value
  if (!c) return { tone: 'neutral' as const, text: '通道：未知', title: '通道状态读取失败或服务端未跟踪' }
  const stamp = formatDateTime(c.since) || c.since
  const since = stamp ? ` · 自 ${stamp}` : ''
  switch (c.status) {
    case 'connected':
      return { tone: 'success' as const, text: `${c.channel.toUpperCase()} 正常`, title: `撮合通道心跳正常${since}` }
    case 'degraded':
      return { tone: 'warn' as const, text: `${c.channel.toUpperCase()} 降级`, title: `快照回路连续失败${since}` }
    case 'down':
      return { tone: 'danger' as const, text: `${c.channel.toUpperCase()} 断开`, title: `通道持续失败${since}` }
    case 'idle':
      return { tone: 'neutral' as const, text: `${c.channel.toUpperCase()} 未连接`, title: `引擎尚未首次心跳${since}` }
    default:
      return { tone: 'neutral' as const, text: '通道：未知', title: `未识别状态 ${c.status || '(空)'}${since}` }
  }
})

/* ---------- 账户切换与刷新 ---------- */

watch(
  account,
  (value) => {
    contextVersion += 1
    if (value === 'LIVE' && !liveAllowed.value) {
      hint.value = '实盘执行权限尚未开放，已切回 SIM；连续运行证据见下方核验'
      account.value = 'SIM'
      return
    }
    accountStore.book = value
    accountSnapshot.value = null
    riskSnapshot.value = null
    readAt.value = 0
    positions.value = []
    orders.value = []
    fills.value = []
    tcaVwapMap.value = {}
    positionsOk.value = ordersOk.value = fillsOk.value = false
    void accountStore.refresh()
    void load()
  },
  { immediate: true, flush: 'sync' },
)

function load() {
  return refreshes.refresh()
}

async function refreshForSubmit() {
  await load()
}

async function readPage(key: string): Promise<boolean> {
  const book = account.value
  const sequence = ++readSequence
  admission.ensureFresh()
  loading.value = true
  error.value = ''
  const [pos, ord, fill, acc, riskRes, chan, tcaRes] = await Promise.allSettled([
    listPositions(book),
    listOrders(book),
    listFills(book),
    getAccount(book),
    getRiskState(),
    getChannelStatus(),
    withOfflineSettlement((signal) => fetchLiveTca({ account: book }, { signal }), { timeoutMs: 2500 }),
  ])
  if (disposed || key !== refreshKey() || sequence !== readSequence || account.value !== book) return false
  if (tcaRes.status === 'fulfilled' && tcaRes.value.ok) {
    const map: Record<string, number | null> = {}
    for (const o of tcaRes.value.data.orders) {
      if (o.clientOrderId) map[o.clientOrderId] = o.vwapSlippageBps
    }
    tcaVwapMap.value = map
  }
  positionsOk.value = pos.status === 'fulfilled'
  ordersOk.value = ord.status === 'fulfilled'
  fillsOk.value = fill.status === 'fulfilled'
  const channels = chan.status === 'fulfilled' ? chan.value : []
  channelStatus.value =
    book === 'SIM'
      ? (channels.find((c) => c.channel.toLowerCase() === 'sim') ?? null)
      : (channels.find((c) => {
          const ch = c.channel.toLowerCase()
          return ch !== 'sim' && ['qmt', 'miniqmt', 'emfile', 'remote', 'live'].includes(ch)
        }) ?? null)
  positions.value = pos.status === 'fulfilled' ? pos.value : []
  orders.value = ord.status === 'fulfilled' ? ord.value : []
  fills.value = fill.status === 'fulfilled' ? fill.value : []
  accountSnapshot.value =
    acc.status === 'fulfilled' &&
    normalizeBook(acc.value.account) === normalizeBook(book) &&
    acc.value.equity != null &&
    acc.value.cash != null
      ? acc.value
      : null
  riskSnapshot.value =
    riskRes.status === 'fulfilled' && ['L0', 'L1', 'L2', 'L3'].includes(riskRes.value.mode) ? riskRes.value : null
  readAt.value = serverNow()

  const failed = [pos, ord, fill, acc, riskRes].find((item) => item.status === 'rejected')
  if (failed) error.value = messageOf((failed as PromiseRejectedResult).reason)
  const ready =
    positionsOk.value && ordersOk.value && fillsOk.value && accountSnapshot.value != null && riskSnapshot.value != null
  if (!ready && !failed) error.value = '账户或风控核心字段未完成核对'
  loading.value = false
  return ready
}

/* ---------- 撤单 / 改价 / 导出 CSV / 双击持仓反卖 ---------- */

async function cancel(id: string) {
  if (!wsLive.value) return
  error.value = ''
  try {
    await cancelOrder(id)
    void toast.success('撤单请求已发送', id)
    await load()
  } catch (err) {
    error.value = messageOf(err)
  }
}

async function modifyOrder(row: OrderRow) {
  if (auth.isViewer() || !wsLive.value || !canCancelOrder(row.status)) return
  const remaining =
    row.volume != null && row.filled != null && row.filled > 0
      ? Math.max(0, row.volume - row.filled)
      : row.volume
  if (remaining != null && remaining <= 0) {
    void toast.warn('无可改价剩余股数', `${row.symbol} 已全部成交`)
    return
  }
  error.value = ''
  try {
    await cancelOrder(row.id)
    if (typeof ticketRef.value?.prefill === 'function') {
      ticketRef.value.prefill({
        symbol: row.symbol,
        side: row.side === 'sell' ? 'sell' : 'buy',
        price: row.price ?? '',
        volume: remaining ?? '',
      })
    }
    const qtyNote = remaining != null ? `剩余 ${remaining} 股` : ''
    void toast.info('已撤原单并预填改价单', `${row.symbol} ${qtyNote} 请调整限价后重新风控试算提交`.trim())
    await load()
  } catch (err) {
    error.value = `改价撤原单失败：${messageOf(err)}`
  }
}

async function cancelAll() {
  if (!wsLive.value) return
  const list = openOrders.value
  if (!list.length) return
  if (!cancelAllArmed.value) {
    cancelAllArmed.value = true
    if (cancelAllTimer) clearTimeout(cancelAllTimer)
    cancelAllTimer = setTimeout(() => {
      cancelAllArmed.value = false
    }, 8000)
    return
  }
  cancelAllArmed.value = false
  if (cancelAllTimer) clearTimeout(cancelAllTimer)
  cancelAllBusy.value = true
  error.value = ''
  hint.value = ''
  let ok = 0
  let failed = 0
  for (const order of list) {
    try {
      await cancelOrder(order.id)
      ok += 1
    } catch {
      failed += 1
    }
  }
  cancelAllBusy.value = false
  hint.value = `已提交撤单 ${ok} 笔${failed ? `，${failed} 笔失败` : ''}`
  await load()
}

function prefillReverseSell(row: PosRow) {
  panelLink.broadcast(row.symbol, undefined, { forceSelfRefetch: false })
  const qty = row.available != null && row.available > 0 ? row.available : row.quantity
  if (typeof ticketRef.value?.prefill === 'function') {
    ticketRef.value.prefill({
      symbol: row.symbol,
      side: 'sell',
      price: row.lastPrice ?? row.avgCost ?? '',
      volume: qty ?? '',
    })
  }
  const tip =
    row.available === 0
      ? `${row.symbol} 当前可卖为 0（T+1 冻结），已预填代码与参考价`
      : `已预填反向卖单：${row.symbol} ${qty ?? ''} 股 @ ${price(row.lastPrice ?? row.avgCost, row.symbol)}`
  hint.value = tip
  void toast.info('已预填反向卖单', tip)
}

function exportPositionsCsv() {
  const day = formatDate(serverNow()) || 'today'
  downloadCsv(`novatrader-positions-${account.value}-${day}.csv`, [
    {
      title: `持仓明细 (${account.value})`,
      header: ['代码', '数量', '可卖', '成本价', '现价', '市值', '浮动盈亏', '盈亏率'],
      rows: posRows.value.map((r) => [
        r.symbol,
        r.quantity,
        r.available,
        r.avgCost,
        r.lastPrice,
        r.marketValue,
        r.pnl,
        r.pnlPct != null ? (r.pnlPct * 100).toFixed(2) + '%' : '',
      ]),
    },
  ])
}

function exportOrdersCsv() {
  const day = formatDate(serverNow()) || 'today'
  downloadCsv(`novatrader-orders-${account.value}-${day}.csv`, [
    {
      title: `委托明细 (${account.value})`,
      header: ['委托编号', '代码', '方向', '状态', '价格', '委托数量', '已成数量', '说明'],
      rows: orderRows.value.map((r) => [
        r.id,
        r.symbol,
        sideLabel(r.side),
        orderStatusLabel(r.status),
        r.price,
        r.volume,
        r.filled,
        r.reason,
      ]),
    },
  ])
}

function exportFillsCsv() {
  const day = formatDate(serverNow()) || 'today'
  downloadCsv(`novatrader-fills-${account.value}-${day}.csv`, [
    {
      title: `成交明细 (${account.value})`,
      header: ['时间', '委托编号', '代码', '方向', '成交价', '成交数量', '成交金额'],
      rows: fillRows.value.map((r) => [r.time, r.id, r.symbol, sideLabel(r.side), r.price, r.qty, r.amount]),
    },
  ])
}

/* ---------- 统一右键上下文菜单（NtContextMenu） ---------- */

const ctxMenu = reactive<{
  open: boolean
  x: number
  y: number
  label: string
  items: NtContextMenuItem[]
}>({
  open: false,
  x: 0,
  y: 0,
  label: '上下文操作',
  items: [],
})

function openContextMenu(event: MouseEvent, label: string, items: NtContextMenuItem[]) {
  ctxMenu.x = event.clientX
  ctxMenu.y = event.clientY
  ctxMenu.label = label
  ctxMenu.items = items
  ctxMenu.open = true
}

function onPositionContextMenu(row: PosRow, event: MouseEvent) {
  openContextMenu(event, `${row.symbol} 持仓操作`, [
    {
      id: 'pos-sell',
      label: '预填反向卖单',
      icon: 'trade',
      shortcut: '双击',
      action: () => prefillReverseSell(row),
    },
    {
      id: 'pos-f10',
      label: '查看 F10 基本面',
      icon: 'intel',
      shortcut: 'F10',
      action: () => useF10Store().openFor(row.symbol, 'quote'),
    },
    { id: 'pos-div', divider: true },
    {
      id: 'pos-csv',
      label: '导出持仓 CSV',
      icon: 'expand',
      action: exportPositionsCsv,
    },
  ])
}

function onOrderContextMenu(row: OrderRow, event: MouseEvent) {
  const cancellable = canCancelOrder(row.status) && !auth.isViewer() && wsLive.value
  openContextMenu(event, `${row.symbol} 委托操作`, [
    {
      id: 'ord-cancel',
      label: '撤销此笔委托',
      icon: 'close',
      danger: true,
      disabled: !cancellable,
      action: () => void cancel(row.id),
    },
    {
      id: 'ord-modify',
      label: '改价重下（先撤后预填）',
      icon: 'edit',
      disabled: !cancellable,
      action: () => void modifyOrder(row),
    },
    {
      id: 'ord-f10',
      label: '查看 F10 基本面',
      icon: 'intel',
      shortcut: 'F10',
      action: () => useF10Store().openFor(row.symbol, 'quote'),
    },
    { id: 'ord-div', divider: true },
    {
      id: 'ord-csv',
      label: '导出当前委托 CSV',
      icon: 'expand',
      action: exportOrdersCsv,
    },
  ])
}

function onFillContextMenu(row: FillRow, event: MouseEvent) {
  openContextMenu(event, `${row.symbol} 成交操作`, [
    {
      id: 'fill-f10',
      label: '查看 F10 基本面',
      icon: 'intel',
      shortcut: 'F10',
      action: () => useF10Store().openFor(row.symbol, 'quote'),
    },
    {
      id: 'fill-csv',
      label: '导出成交 CSV',
      icon: 'expand',
      action: exportFillsCsv,
    },
  ])
}

/* ---------- 面板参数与 OrderTicketCore 回调 ---------- */

function applyOrderParams(params: Record<string, unknown>) {
  const symbol = params.symbol
  const side = params.side
  const px = params.price
  const nextContext = signalContextOf(params)
  if (nextContext?.book && nextContext.book !== account.value) {
    account.value = nextContext.book
  }
  signalContext.value = nextContext
  if (typeof ticketRef.value?.prefill === 'function') {
    ticketRef.value.prefill({
      symbol: typeof symbol === 'string' && symbol ? symbol.trim().toUpperCase() : undefined,
      side: side === 'buy' || side === 'sell' ? side : undefined,
      price: Object.prototype.hasOwnProperty.call(params, 'price') ? draftPrice(px) : undefined,
      volume: nextContext ? '' : undefined,
      signalContext: nextContext,
    })
  }
}

function onSubmitted() {
  void load()
}

function onReconciled() {
  void load()
}

function onSignalCleared(msg: string) {
  signalContext.value = null
  hint.value = msg
}

const offPanelParams = onPanelParams('trade', applyOrderParams)

function syncPanelIdFromDom() {
  const host = pageEl.value?.closest<HTMLElement>('[data-nt-panel-id]')
  const detected = host?.dataset.ntPanelId?.trim()
  if (detected && detected !== panelId.value) panelId.value = detected
}

onMounted(() => {
  syncPanelIdFromDom()
  window.addEventListener('nt:panel-id-assigned', syncPanelIdFromDom)
  admission.startPolling()
  const panelParams = consumePanelParams('trade') ?? {}
  const q = router.currentRoute.value.query
  applyOrderParams({
    ...panelParams,
    symbol: panelParams.symbol ?? q.symbol,
    side: panelParams.side ?? q.side,
    price: panelParams.price ?? q.price,
  })
  if (!signalContext.value?.book && (accountStore.book || 'SIM') !== account.value) {
    account.value = accountStore.book
  }
  ageTimer = setInterval(() => {
    if (!document.hidden) nowTick.value = serverNow()
  }, 1000)
  pollTimer = setInterval(() => {
    if (!document.hidden) void load()
  }, 10_000)
  document.addEventListener('visibilitychange', onVisible)
})

function onVisible() {
  if (!document.hidden) void load()
}

const offPush = onPush(async (message) => {
  if (!['position', 'alert', 'resume'].includes(message.topic)) return
  const key = refreshKey()
  const ready = await load()
  if (!disposed && key === refreshKey() && !ready) throw new Error('交易面板账户或风控状态尚未恢复')
})

const offResync = onResync(['position', 'alert'], async () => {
  const key = refreshKey()
  const ready = await load()
  if (!disposed && key === refreshKey() && !ready) throw new Error('交易面板账户或风控状态尚未恢复')
})

onBeforeUnmount(() => {
  disposed = true
  contextVersion += 1
  refreshes.dispose()
  readSequence += 1
  offPanelParams()
  offPush()
  offResync()
  window.removeEventListener('nt:panel-id-assigned', syncPanelIdFromDom)
  document.removeEventListener('visibilitychange', onVisible)
  if (ageTimer) clearInterval(ageTimer)
  if (pollTimer) clearInterval(pollTimer)
  if (cancelAllTimer) clearTimeout(cancelAllTimer)
})
</script>

<template>
  <div ref="pageEl" class="nt-page trade-view">
    <header class="tv-head">
      <div class="tv-head__left">
        <h1 class="tv-title">交易中心</h1>
        <NtHint
          text="Alt+B 买入 · Alt+S 卖出 · Shift+K 急停 · 持仓行双击预填反向卖单 · 活动委托右键撤单/改价/F10/导出 CSV。所有实盘单均走 M08 试算与 30s 倒计时确认。"
        />
        <NtBadge v-if="riskStore.buysToday != null" tone="neutral">
          今日买入 <span class="mono">{{ riskStore.buysToday }}/{{ dailyBuyLimit }}</span>
        </NtBadge>
        <NtBadge :tone="channelPill.tone" :title="channelPill.title">{{ channelPill.text }}</NtBadge>
        <div class="pnl-strip mono" title="当日盈亏分解：已实现 / 浮动 / 当日口径">
          <span>当日 <b :class="pnlClass(pnlDay)">{{ signed(pnlDay) }}</b></span>
          <span>已实现 <b :class="pnlClass(pnlRealized)">{{ signed(pnlRealized) }}</b></span>
          <span>浮动 <b :class="pnlClass(pnlUnrealized)">{{ signed(pnlUnrealized) }}</b></span>
        </div>
      </div>
      <div class="tv-head__right">
        <NtSelect v-model="account" label="账户" :options="accountOptions" />
        <NtButton size="sm" variant="ghost" :loading="loading" @click="load">刷新</NtButton>
      </div>
    </header>

    <section class="nt-panel tv-ticket">
      <OrderTicketCore
        ref="ticketRef"
        mode="full"
        :book="account"
        :channel="effectiveChannel"
        :signal-context="signalContext"
        :account-snapshot="accountSnapshot"
        :positions="positions"
        :positions-ok="positionsOk"
        :orders="orders"
        :orders-ok="ordersOk"
        :risk-snapshot="riskSnapshot"
        :read-at="readAt"
        :before-submit-refresh="refreshForSubmit"
        @submitted="onSubmitted"
        @reconciled="onReconciled"
        @signal-cleared="onSignalCleared"
      />
    </section>

    <NtErrorGuide v-if="error" :error="error" />
    <p v-if="hint" class="tv-hint" role="status">{{ hint }}</p>

    <PaperAdmission />

    <!-- 持仓表（虚拟滚动 + 双击反卖 + 右键菜单） -->
    <section class="tv-sec">
      <header class="tv-sec__head">
        <div class="tv-sec__title-wrap">
          <h2 class="tv-sec__title">持仓</h2>
          <NtBadge tone="neutral">{{ posRows.length }}</NtBadge>
          <NtHint text="双击任意持仓行自动向委托单预填反向卖出（默认填入可卖股数与最新价）；右键可查看 F10 或导出 CSV。" />
        </div>
        <div class="tv-sec__actions">
          <NtButton size="sm" variant="ghost" :disabled="!posRows.length" @click="exportPositionsCsv">导出 CSV</NtButton>
        </div>
      </header>
      <NtTable
        :columns="posColumns"
        :rows="posRows"
        row-key="symbol"
        table-id="trade-positions"
        virtual
        height="260px"
        clickable
        :empty="loading ? '读取中…' : positionsOk ? '暂无持仓' : '持仓未返回，不能当作空仓'"
        @row-dblclick="(row) => prefillReverseSell(row)"
        @row-contextmenu="onPositionContextMenu"
      >
        <template #cell-avgCost="{ row, value }">{{ price(value as number | null, row.symbol) }}</template>
        <template #cell-lastPrice="{ row, value }">{{ price(value as number | null, row.symbol) }}</template>
        <template #cell-marketValue="{ value }">{{ amount(value as number | null) }}</template>
        <template #cell-pnl="{ value }">
          <span :class="pnlClass(value)">{{ pnlSign(value) }}{{ amount(value) }}</span>
        </template>
        <template #cell-pnlPct="{ value }">
          <span :class="pnlClass(value)">{{ ratioPct(value) }}</span>
        </template>
        <template #cell-actions="{ row }">
          <div class="tv-row-acts" @click.stop>
            <NtButton size="sm" variant="ghost" title="预填反向卖单" @click="prefillReverseSell(row)">反卖</NtButton>
            <NtButton size="sm" variant="quiet" title="查看 F10 基本面" @click="useF10Store().openFor(row.symbol, 'quote')">F10</NtButton>
          </div>
        </template>
      </NtTable>
    </section>

    <!-- 委托表（虚拟滚动 + 进度/时长/TCA 滑点 + 全部可见行操作与右键菜单镜像） -->
    <section class="tv-sec">
      <header class="tv-sec__head">
        <div class="tv-sec__title-wrap">
          <h2 class="tv-sec__title">委托</h2>
          <div class="tv-seg" role="group" aria-label="委托筛选">
            <button type="button" class="tv-seg__btn" :class="{ 'is-on': orderFilter === 'open' }" @click="orderFilter = 'open'">
              可撤 <span class="mono">{{ openOrders.length }}</span>
            </button>
            <button type="button" class="tv-seg__btn" :class="{ 'is-on': orderFilter === 'all' }" @click="orderFilter = 'all'">
              全部 <span class="mono">{{ orders.length }}</span>
            </button>
          </div>
          <NtBadge v-if="hiddenTerminal" tone="neutral">终态已收起</NtBadge>
          <NtHint text="行内按钮与右键菜单一致：支持撤单、改价重下、打开 F10 与导出 CSV；实时链路断开时自动锁定撤改。" />
        </div>
        <div class="tv-sec__actions">
          <NtButton size="sm" variant="ghost" :disabled="!orderRows.length" @click="exportOrdersCsv">导出 CSV</NtButton>
          <NtButton
            v-if="openOrders.length && !auth.isViewer()"
            size="sm"
            variant="danger"
            :loading="cancelAllBusy"
            :disabled="!wsLive"
            :title="!wsLive ? '实时链路未就绪，全撤已锁定' : undefined"
            @click="cancelAll"
          >
            {{ cancelAllArmed ? `确认全撤 ${openOrders.length} 笔？` : `一键全撤（${openOrders.length}）` }}
          </NtButton>
        </div>
      </header>
      <NtTable
        :columns="orderColumns"
        :rows="orderRows"
        row-key="id"
        table-id="trade-orders"
        virtual
        height="300px"
        :empty="
          loading
            ? '读取中…'
            : !ordersOk
              ? '委托未返回，不能当作无委托'
              : orderFilter === 'open'
                ? '没有可撤委托'
                : '暂无委托'
        "
        @row-contextmenu="onOrderContextMenu"
      >
        <template #cell-side="{ value }">
          <span :class="value === 'buy' ? 'up' : 'down'">{{ sideLabel(value) }}</span>
        </template>
        <template #cell-status="{ value }">{{ orderStatusLabel(value) }}</template>
        <template #cell-price="{ row, value }">{{ price(value as number | null, row.symbol) }}</template>
        <template #cell-actions="{ row }">
          <div class="tv-row-acts" @click.stop>
            <NtButton
              v-if="canCancelOrder(row.status) && !auth.isViewer()"
              size="sm"
              variant="ghost"
              :disabled="!wsLive"
              :title="!wsLive ? '实时链路未就绪，改价已锁定' : '先撤原单再预填改价单'"
              @click="modifyOrder(row)"
            >
              改价重下
            </NtButton>
            <NtButton
              v-if="canCancelOrder(row.status) && !auth.isViewer()"
              size="sm"
              variant="ghost"
              :disabled="!wsLive"
              :title="!wsLive ? '实时链路未就绪，撤单已锁定' : undefined"
              @click="cancel(String(row.id))"
            >
              撤单
            </NtButton>
            <NtButton size="sm" variant="quiet" title="查看 F10 基本面" @click="useF10Store().openFor(row.symbol, 'quote')">
              F10
            </NtButton>
          </div>
        </template>
      </NtTable>
    </section>

    <!-- 成交表（虚拟滚动 + TCA 滑点 + CSV 导出） -->
    <section class="tv-sec">
      <header class="tv-sec__head">
        <div class="tv-sec__title-wrap">
          <h2 class="tv-sec__title">成交</h2>
          <span v-if="fillSummary" class="tv-fill-sum mono">
            {{ fillSummary.count }} 笔 · 买 {{ amount(fillSummary.buy) }} · 卖 {{ amount(fillSummary.sell) }} · 净额
            <strong :class="pnlClass(fillSummary.net)">{{ pnlSign(fillSummary.net) }}{{ amount(fillSummary.net) }}</strong>
          </span>
        </div>
        <div class="tv-sec__actions">
          <NtButton size="sm" variant="ghost" :disabled="!fillRows.length" @click="exportFillsCsv">导出 CSV</NtButton>
        </div>
      </header>
      <NtTable
        :columns="fillColumns"
        :rows="fillRows"
        row-key="id"
        table-id="trade-fills"
        virtual
        height="240px"
        :empty="loading ? '读取中…' : fillsOk ? '暂无成交明细' : '成交明细未返回'"
        @row-contextmenu="onFillContextMenu"
      >
        <template #cell-side="{ value }">
          <span :class="value === 'buy' ? 'up' : 'down'">{{ sideLabel(value) }}</span>
        </template>
        <template #cell-price="{ row, value }">{{ price(value as number | null, row.symbol) }}</template>
        <template #cell-amount="{ value }">{{ amount(value as number | null) }}</template>
        <template #cell-actions="{ row }">
          <NtButton size="sm" variant="quiet" title="查看 F10 基本面" @click.stop="useF10Store().openFor(row.symbol, 'quote')">
            F10
          </NtButton>
        </template>
      </NtTable>
    </section>

    <NtContextMenu
      v-model:open="ctxMenu.open"
      :x="ctxMenu.x"
      :y="ctxMenu.y"
      :items="ctxMenu.items"
      :aria-label="ctxMenu.label"
    />
  </div>
</template>

<style scoped>
.trade-view {
  display: flex;
  flex-direction: column;
  gap: 12px;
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

.tv-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  min-height: 36px;
  padding-bottom: 8px;
  border-bottom: 1px solid var(--nt-border-1);
  flex-wrap: nowrap;
}

.tv-head__left {
  display: flex;
  align-items: center;
  gap: 10px;
  min-width: 0;
  flex-wrap: nowrap;
  overflow: hidden;
}

.tv-title {
  margin: 0;
  font-size: var(--nt-fs-title);
  line-height: 1.35;
  font-weight: 600;
  color: var(--nt-text-1);
  white-space: nowrap;
}

.tv-head__right {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-shrink: 0;
  white-space: nowrap;
}

.pnl-strip {
  display: inline-flex;
  align-items: center;
  gap: 12px;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
  white-space: nowrap;
}

.pnl-strip b {
  font-weight: 600;
}

.pnl-strip b.up {
  color: var(--nt-up);
}

.pnl-strip b.down {
  color: var(--nt-down);
}

.tv-ticket {
  padding: 12px 16px;
}

.tv-hint {
  margin: 0;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
}

.tv-sec {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.tv-sec__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  min-height: 32px;
  max-height: 40px;
  flex-wrap: nowrap;
}

.tv-sec__title-wrap {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  white-space: nowrap;
}

.tv-sec__title {
  margin: 0;
  font-size: var(--nt-fs-panel);
  line-height: 1.35;
  font-weight: 600;
  color: var(--nt-text-1);
  white-space: nowrap;
}

.tv-sec__actions {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex-shrink: 0;
  white-space: nowrap;
}

.tv-seg {
  display: inline-flex;
  gap: 2px;
  padding: 2px;
  border-radius: var(--nt-radius-m);
  background: var(--nt-bg-0);
  box-shadow: inset 0 0 0 1px var(--nt-border-1);
}

.tv-seg__btn {
  height: 24px;
  padding: 0 10px;
  border: 0;
  border-radius: var(--nt-radius-s);
  background: transparent;
  color: var(--nt-text-3);
  font: inherit;
  font-size: var(--nt-fs-caption);
  white-space: nowrap;
  cursor: pointer;
}

.tv-seg__btn:hover {
  color: var(--nt-text-1);
}

.tv-seg__btn.is-on {
  background: var(--nt-bg-3);
  color: var(--nt-text-0);
}

.tv-seg__btn:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 1px;
}

.tv-fill-sum {
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
  white-space: nowrap;
}

.tv-fill-sum strong.up {
  color: var(--nt-up);
}

.tv-fill-sum strong.down {
  color: var(--nt-down);
}

.tv-row-acts {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  white-space: nowrap;
}
</style>
