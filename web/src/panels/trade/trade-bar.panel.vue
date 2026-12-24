<script setup lang="ts">
/**
 * 下单条（底条恒随）：下单 / 当前委托 / 委托记录 / 持仓成交。
 * 已收敛至全站唯一 <OrderTicketCore mode="compact">（零重复下单逻辑），
 * 保留执行链前置检查（NtBlockerCard）、XD 助记符与盘口快填价接线、一键全撤与账本新鲜度提示。
 */
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { getOpsReadiness, type OpsReadiness } from '@/api/ops'
import NtBlockerCard from '@/display/NtBlockerCard.vue'
import SymbolName from '@/display/SymbolName.vue'
import { useAccountStore } from '@/stores/account'
import { useAdmissionStore } from '@/stores/admission'
import { useAuthStore } from '@/stores/auth'
import { useRiskStore } from '@/stores/risk'
import { useSymbolStore } from '@/stores/symbol'
import { useTradeStore } from '@/stores/trade'
import NtBadge from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtFreshness from '@/ui/NtFreshness.vue'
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
const symbolStore = useSymbolStore()
const toast = useToast()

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

watch(book, () => {
  void accountStore.refresh()
  void trade.refresh(book.value)
})

function flushPrefill(patch: OrderPrefillPatch) {
  if (typeof ticketRef.value?.prefill === 'function') {
    ticketRef.value.prefill(patch)
    pendingPrefill.value = null
  } else {
    pendingPrefill.value = { ...(pendingPrefill.value ?? {}), ...patch }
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

function applyOrderParams(params: Record<string, unknown>) {
  const patch: OrderPrefillPatch = {}
  const pSymbol = params.symbol
  if (typeof pSymbol === 'string' && pSymbol.trim()) {
    const next = normalizeCode(pSymbol)
    if (next && SYMBOL_RE.test(next)) {
      patch.symbol = next
      symbolStore.setSymbol(next, 'trade-bar')
    }
  }
  const pSide = params.side
  if (pSide === 'buy' || pSide === 'sell') patch.side = pSide
  if (params.price != null) patch.price = params.price as number | string
  if (Object.keys(patch).length > 0) flushPrefill(patch)
}

const offPanelParams = onPanelParams('trade-bar', applyOrderParams)

function onQuickPrice(ev: Event) {
  const detail = (ev as CustomEvent<{ symbol?: string; price?: number; side?: 'buy' | 'sell' }>).detail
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
  /* fail-silent：下单安全另有 M08 试算 fail-closed 兜底 */
}

/* ---------- 委托 / 持仓 / 成交 列表 ---------- */

const openOrders = computed(() => trade.orders.filter((o) => canCancelOrder(o.status)))
const cancellingAll = ref(false)
const cancelAllArmed = ref(false)
let cancelArmTimer: ReturnType<typeof setTimeout> | undefined

async function cancelAllOpen() {
  if (auth.isViewer() || cancellingAll.value || !openOrders.value.length) return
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
}

function openTradePanel() {
  getWorkbench()?.openPanel('trade')
}

onMounted(() => {
  const staged = consumePanelParams('trade-bar')
  if (staged) applyOrderParams(staged)
  window.addEventListener('nt:quick-price', onQuickPrice)
  refreshBook()
  void refreshReadiness()
  admission.startPolling()
  refreshTimer = setInterval(() => {
    if (disposed || document.hidden || !isLive()) return
    void trade.refresh(book.value)
  }, REFRESH_MS)
  readinessTimer = setInterval(() => {
    if (disposed || document.hidden) return
    void refreshReadiness()
  }, READINESS_MS)
})

onBeforeUnmount(() => {
  disposed = true
  offPanelParams()
  window.removeEventListener('nt:quick-price', onQuickPrice)
  if (refreshTimer) clearInterval(refreshTimer)
  if (readinessTimer) clearInterval(readinessTimer)
  if (cancelArmTimer) clearTimeout(cancelArmTimer)
})
</script>

<template>
  <div class="nt-page tb">
    <header class="bar">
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
          授权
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

    <section v-else-if="tab === 'open'">
      <p v-if="!trade.ready && !trade.orders.length" class="nt-empty">委托未读到，点「刷新」重试。</p>
      <p v-else-if="!openOrders.length" class="nt-empty">当前没有未终态委托。</p>
      <template v-else>
        <div class="open-bar">
          <span class="nt-note">共 {{ openOrders.length }} 笔未终态委托</span>
          <NtButton
            v-if="!auth.isViewer()"
            size="sm"
            variant="danger"
            :loading="cancellingAll"
            @click="cancelAllOpen"
          >
            {{ cancelAllArmed ? '确认全撤 LIVE?' : '一键全撤' }}
          </NtButton>
        </div>
        <div class="sheet-wrap">
        <table class="sheet">
          <thead>
            <tr>
              <th>编号</th>
              <th>证券</th>
              <th>方向</th>
              <th class="r">限价</th>
              <th class="r">数量</th>
              <th class="r">已成</th>
              <th>状态</th>
              <th></th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="o in openOrders" :key="o.id">
              <td class="mono">{{ o.id.slice(0, 13) }}…</td>
              <td><SymbolName :code="o.symbol" mode="inline" /></td>
              <td :class="pnlClass(o.side === 'buy' ? 1 : o.side === 'sell' ? -1 : 0)">{{ sideLabel(o.side) }}</td>
              <td class="mono r">{{ price(o.price, o.symbol) }}</td>
              <td class="mono r">{{ o.volume ?? '—' }}</td>
              <td class="mono r">{{ o.filled ?? '—' }}</td>
              <td>
                <NtBadge :tone="orderStatusEntry(o.status)?.tone ?? 'neutral'">
                  {{ orderStatusEntry(o.status)?.text ?? (o.status || '—') }}
                </NtBadge>
                <template v-if="o.reason"> · {{ o.reason }}</template>
              </td>
              <td>
                <NtButton v-if="o.status.toLowerCase() === 'pending_confirm'" size="sm" @click="void trade.confirm(book, o.id)">
                  确认
                </NtButton>
                <NtButton size="sm" variant="ghost" @click="void trade.cancel(book, o.id)">撤销</NtButton>
              </td>
            </tr>
          </tbody>
        </table>
        </div>
      </template>
    </section>

    <section v-else-if="tab === 'all'">
      <p v-if="!trade.orders.length" class="nt-empty">
        {{ trade.ready ? '还没有委托。' : '委托未读到，点「刷新」重试。' }}
      </p>
      <div v-else class="sheet-wrap">
      <table class="sheet">
        <thead>
          <tr>
            <th>编号</th>
            <th>证券</th>
            <th>方向</th>
            <th class="r">限价</th>
            <th class="r">数量</th>
            <th class="r">已成</th>
            <th>状态</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="o in trade.orders" :key="o.id">
            <td class="mono">{{ o.id.slice(0, 13) }}…</td>
            <td><SymbolName :code="o.symbol" mode="inline" /></td>
            <td :class="pnlClass(o.side === 'buy' ? 1 : o.side === 'sell' ? -1 : 0)">{{ sideLabel(o.side) }}</td>
            <td class="mono r">{{ price(o.price, o.symbol) }}</td>
            <td class="mono r">{{ o.volume ?? '—' }}</td>
            <td class="mono r">{{ o.filled ?? '—' }}</td>
            <td>
              <NtBadge :tone="orderStatusEntry(o.status)?.tone ?? 'neutral'">
                {{ orderStatusEntry(o.status)?.text ?? (o.status || '—') }}
              </NtBadge>
            </td>
          </tr>
        </tbody>
      </table>
      </div>
    </section>

    <section v-else>
      <div class="hold">
        <div>
          <div class="hold__head">
            <h2 class="nt-panel__title">持仓</h2>
            <NtFreshness label="账本" :at="bookFreshAt" />
          </div>
          <p v-if="!accountStore.positionsOk" class="nt-empty">持仓未读到，不能按账面为空处理；点「刷新」重试。</p>
          <p v-else-if="!trade.ready && !accountStore.positions.length" class="nt-empty">读取中…</p>
          <div v-else-if="accountStore.positions.length" class="sheet-wrap">
          <table class="sheet">
            <thead>
              <tr>
                <th>证券</th>
                <th class="r">数量</th>
                <th class="r">可用</th>
                <th class="r">成本</th>
                <th class="r">现价</th>
                <th class="r" title="悬停查看扣印花税/佣金/过户费后的 A 股净平仓浮盈">浮盈额</th>
                <th class="r" title="悬停查看扣费净浮盈率">浮盈%</th>
                <th class="r">今日可卖</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="p in accountStore.positions" :key="p.symbol">
                <td><SymbolName :code="p.symbol" mode="inline" /></td>
                <td class="mono r">{{ p.quantity ?? '—' }}</td>
                <td class="mono r">{{ p.available ?? '—' }}</td>
                <td class="mono r">{{ price(p.avgCost, p.symbol) }}</td>
                <td class="mono r" :class="pnlClass(p.lastPrice != null && p.avgCost != null ? p.lastPrice - p.avgCost : 0)">
                  {{ price(p.lastPrice, p.symbol) }}
                </td>
                <td
                  class="mono r"
                  :class="[pnlClass(pnlAmount(p)), { 'pnl-tip': Boolean(pnlTooltip(p)) }]"
                  :title="pnlTooltip(p)"
                >
                  {{ pnlAmount(p) != null ? amount(pnlAmount(p)) : '—' }}
                </td>
                <td
                  class="mono r"
                  :class="[pnlClass(pnlRatioText(p).value), { 'pnl-tip': Boolean(pnlTooltip(p)) }]"
                  :title="pnlTooltip(p)"
                >
                  {{ pnlRatioText(p).text }}
                </td>
                <td
                  class="sellable r"
                  :class="{ 'sellable--hold': sellable(p).hold }"
                  :title="sellable(p).title"
                >
                  {{ sellable(p).text }}
                </td>
              </tr>
            </tbody>
          </table>
          </div>
          <p v-else class="nt-empty">当前账本没有持仓。</p>
        </div>
        <div>
          <div class="hold__head">
            <h2 class="nt-panel__title">最近成交</h2>
          </div>
          <p v-if="!trade.fills.length" class="nt-empty">{{ trade.ready ? '还没有成交。' : '成交未读到。' }}</p>
          <div v-else class="sheet-wrap">
          <table class="sheet">
            <thead>
              <tr>
                <th>时间</th>
                <th>证券</th>
                <th>方向</th>
                <th class="r">量</th>
                <th class="r">价</th>
                <th class="r">额</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="(f, i) in trade.fills.slice(0, 8)" :key="f.id + i">
                <td class="mono dim">{{ clock(f.time) || '—' }}</td>
                <td><SymbolName :code="f.symbol" mode="inline" /></td>
                <td :class="pnlClass(f.side === 'buy' ? 1 : -1)">{{ sideLabel(f.side) }}</td>
                <td class="mono r">{{ f.qty ?? '—' }}</td>
                <td class="mono r">{{ price(f.price, f.symbol) }}</td>
                <td class="mono r">{{ compactAmount(f.amount) }}</td>
              </tr>
            </tbody>
          </table>
          </div>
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
  gap: 8px 12px;
  min-height: 36px;
  padding-bottom: 6px;
  border-bottom: 1px solid var(--nt-border-1);
  flex-wrap: nowrap;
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
  gap: 8px;
  white-space: nowrap;
  flex-shrink: 0;
}

.auth {
  display: inline-flex;
  align-items: center;
  gap: 6px;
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

.tb__offline {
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

.sheet-wrap {
  width: 100%;
  overflow-x: auto;
}

.sheet {
  width: 100%;
  border-collapse: collapse;
  font-size: var(--nt-fs-caption);
}

.sheet th {
  text-align: left;
  font-weight: 500;
  color: var(--nt-text-3);
  padding: var(--nt-cell-pad);
  border-bottom: 1px solid var(--nt-border-1);
  white-space: nowrap;
}

.sheet td {
  padding: var(--nt-cell-pad);
  border-bottom: 1px solid var(--nt-border-0);
  white-space: nowrap;
}

.sheet th.r,
.sheet td.r {
  text-align: right;
}

.sheet td.pnl-tip {
  text-decoration: underline dotted var(--nt-border-2);
  text-underline-offset: 2px;
  cursor: help;
}

.sheet td.dim {
  color: var(--nt-text-3);
}

.sheet td.sellable {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  color: var(--nt-text-2);
}

.sheet td.sellable--hold {
  color: var(--nt-text-3);
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

.open-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  margin-bottom: 8px;
}

.hold {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 16px;
}

.hold__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  min-height: 32px;
  margin-bottom: 4px;
}

@container (max-width: 820px) {
  .hold {
    grid-template-columns: 1fr;
  }
}

@container (max-width: 760px) {
  .bar {
    flex-wrap: wrap;
    gap: 6px 10px;
  }

  .bar__left {
    flex: 1 1 100%;
  }

  .bar__right {
    flex: 1 1 100%;
    flex-wrap: wrap;
    justify-content: space-between;
    gap: 6px;
  }

  .readout {
    padding: 0 6px;
    font-size: var(--nt-fs-micro);
  }
}

@container (max-width: 520px) {
  .readout__equity {
    display: none;
  }
}
</style>
