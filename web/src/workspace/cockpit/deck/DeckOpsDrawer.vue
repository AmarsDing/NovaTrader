<script lang="ts">
export type OpsDrawerTab = 'holdings' | 'closeout' | 'plan'
</script>

<script setup lang="ts">
/**
 * 作战中枢 · 中栏底部操作抽屉（DeckOpsDrawer · 3-Tab 机构级运营抽屉）：
 * - Tab 1：持仓、监管风险（DeckHoldingRisk）、PB3 全部严重异动停牌空间（10d/30d + 尾盘减半试算）、
 *          止损/止盈距离 + T+1 四分账、30s 急跌三路定性（修复非当前持仓微结构实时拉取与预填卖价）、
 *          以及 Wave 2A 算法母单跟踪器（含实时撤母单）；
 * - Tab 2：收盘清点（严守没取到 ≠ 0 + activeBook 严格隔离 + 费用合计 + T+0/T+1 拆分 + 未撤挂单）；
 * - Tab 3：计划对账（集成可编辑 DeckDayPlan）& 异动变点（BOCPD / EWMA-CUSUM / OFI/VPIN 假突破雷达 + 盘中异动流）。
 */
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import {
  cancelAlgoOrder,
  diagnoseIntradayDrop,
  fetchIntradayT0,
  fetchMicrostructure,
  fetchPlaybooks,
  listAlgoOrders,
  type AlgoParentOrder,
  type DropDiagnoseResponse,
  type IntradayT0Status,
  type PlaybookPosture,
  type SevereAnomalyHoldingHeadroom,
  type SymbolMicrostructureReport,
} from '@/api/deep'
import type { IntradayAlert } from '@/api/market'
import type { Fill, Order } from '@/api/trade'
import SymbolName from '@/display/SymbolName.vue'
import NtBadge, { type BadgeTone } from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import { highVpin, vpinLabel, vpinPercentile } from '@/workspace/cockpit/deck/vpin'
import NtHint from '@/ui/NtHint.vue'
import NtMissing from '@/ui/NtMissing.vue'
import { useToast } from '@/ui/useToast'
import {
  amount,
  canCancelOrder,
  clock,
  messageOf,
  orderStatusLabel,
  pnlClass,
  price,
  ratioPct,
  sideLabel,
  signed,
} from '@/utils/format'
import { withOfflineSettlement } from '@/utils/offline-guard'
import { serverNow } from '@/utils/server-clock'
import { shanghaiParts } from '@/utils/time'
import { isToday } from '@/utils/trade-calendar'
import type { HoldingRow } from '@/view/deck-pulse'
import { extractPb3Headroom, type SevereAnomalyHeadroomView } from '@/view/risk-scenario'
import { isCancellingOrderStatus, isNonTerminalOrderStatus, normalizeBook } from '@/view/trade-draft'
import DeckDayPlan from '@/workspace/cockpit/DeckDayPlan.vue'
import DeckHoldingRisk from '@/workspace/cockpit/DeckHoldingRisk.vue'
import { isLive } from '@/ws/hub'

const props = withDefaults(
  defineProps<{
    activeTab: OpsDrawerTab
    book: 'SIM' | 'LIVE'
    activeSymbol: string
    /* 账户与持仓/委托/成交 */
    accountOk: boolean
    positionsOk: boolean
    tradeReady: boolean
    signalReady: boolean
    candidatesReady?: boolean
    realized: number | null
    unrealized: number | null
    cash: number | null
    holdingRows: HoldingRow[]
    todayQtyOf: Map<string, number>
    orders: Order[]
    fills: Fill[]
    signalsTotal: number
    signalsExecuted: number
    signalsExpired: number
    missedCount: number
    isViewer: boolean
    cancelBusyId: string
    /* 可选外部注入六大剧本态势（不传则自动拉取 fetchPlaybooks） */
    playbooks?: PlaybookPosture | null
    /* 微结构与异动 */
    microstructure: SymbolMicrostructureReport | null
    microstructureOffline?: boolean
    alerts: IntradayAlert[]
    alertsReady: boolean
    offline?: boolean
  }>(),
  {
    candidatesReady: false,
    playbooks: null,
    microstructureOffline: false,
    offline: false,
  },
)

const emit = defineEmits<{
  (e: 'update:activeTab', tab: OpsDrawerTab): void
  (e: 'pick-holding', symbol: string): void
  (e: 'prefill-sell', payload: { symbol: string; shares: number | null; price?: number | null }): void
  (e: 'cancel-order', orderId: string): void
  (e: 'open-f10', symbol: string): void
  (e: 'open-review'): void
  (e: 'open-trade'): void
}>()

const toast = useToast()
const ledgerSub = ref<'positions' | 'orders' | 'fills' | 'algos'>('positions')

const vpinRank = computed(() => vpinPercentile(props.microstructure))
const holdingSymbols = computed(() => props.holdingRows.map((h) => h.symbol))

/** 严格按 activeBook 过滤委托，杜绝 SIM/LIVE 跨账本混算。 */
const scopedOrders = computed<Order[]>(() =>
  props.orders.filter((o) => {
    const b = normalizeBook(o.account)
    return !b || b === props.book
  }),
)

/** 各标的在途卖单冻结股数（保留 SUBMITTED / cancelling 非终态语义）。 */
const pendingSellBySymbol = computed<Map<string, number>>(() => {
  const m = new Map<string, number>()
  for (const o of scopedOrders.value) {
    if (o.side !== 'sell' || !isNonTerminalOrderStatus(o.status)) continue
    const sym = o.symbol.toUpperCase()
    const rem = Math.max(0, (o.volume ?? 0) - (o.filled ?? 0))
    m.set(sym, (m.get(sym) ?? 0) + rem)
  }
  return m
})

function t1SplitOf(pos: HoldingRow): {
  total: number | null
  available: number | null
  todayFrozen: number | null
  pendingSell: number
} {
  const sym = pos.symbol.toUpperCase()
  const pendingSell = pendingSellBySymbol.value.get(sym) ?? 0
  const todayFromMap = props.todayQtyOf.get(pos.symbol) ?? props.todayQtyOf.get(sym)
  const total = pos.quantity
  const available = pos.available
  const todayFrozen =
    todayFromMap != null
      ? todayFromMap
      : total != null && available != null
        ? Math.max(0, total - available - pendingSell)
        : null
  return { total, available, todayFrozen, pendingSell }
}

function holdingPriceOf(symbol: string): number | null {
  const sym = symbol.trim().toUpperCase()
  const hit = props.holdingRows.find((h) => h.symbol.toUpperCase() === sym)
  return hit?.lastPrice != null && Number.isFinite(hit.lastPrice) && hit.lastPrice > 0 ? hit.lastPrice : null
}

function emitPrefillSellFor(symbol: string, shares: number | null) {
  emit('prefill-sell', {
    symbol,
    shares,
    price: holdingPriceOf(symbol),
  })
}

/* ── PB3 严重异动停牌空间（全部持仓，绝不仅展示 list[0]！） ──────────────── */
const internalPlaybooks = ref<PlaybookPosture | null>(null)
let pbCtrl: AbortController | null = null
let pbSeq = 0

async function loadPlaybooks(forceRetry = false) {
  if (props.playbooks !== null || typeof fetchPlaybooks !== 'function') return
  pbCtrl?.abort()
  const ctrl = new AbortController()
  pbCtrl = ctrl
  const seq = ++pbSeq
  const res = await withOfflineSettlement(
    (sig) => fetchPlaybooks({ account: props.book }, { signal: sig }),
    { timeoutMs: 2800, fastFailIfOffline: !forceRetry, signal: ctrl.signal },
  )
  if (disposed || seq !== pbSeq || ctrl.signal.aborted) return
  internalPlaybooks.value = res.ok ? res.data : null
}

const effectivePlaybooks = computed<PlaybookPosture | null>(() => props.playbooks ?? internalPlaybooks.value)

/** 汇总 PB3 全部严重异动持仓（兼容 severeAnomalyHoldings 与 severeAnomalyHeadroom）。 */
const severeAnomalyList = computed<SevereAnomalyHeadroomView[]>(() => {
  const posture = effectivePlaybooks.value
  if (!posture) return []
  const bySym = new Map<string, SevereAnomalyHeadroomView>()
  const ingest = (list: readonly SevereAnomalyHoldingHeadroom[] | undefined) => {
    if (!Array.isArray(list)) return
    for (const item of list) {
      const sym = (item.symbol || '').trim().toUpperCase()
      if (!sym) continue
      const headroom = item.regNextUpHeadroomPct
      let status: SevereAnomalyHeadroomView['status'] = 'unverified'
      const raw = (item.status || '').toLowerCase()
      if (raw === 'triggered' || raw === 'armed' || raw === 'safe' || raw === 'unverified') {
        status = raw
      } else if (headroom != null) {
        status = headroom < 4 ? 'triggered' : headroom < 8 ? 'armed' : 'safe'
      }
      bySym.set(sym, {
        symbol: sym,
        cumReturn10dPct: item.cumReturn10dPct,
        cumReturn30dPct: item.cumReturn30dPct,
        regNextUpHeadroomPct: headroom,
        trimShares: item.trimShares != null && item.trimShares > 0 ? Math.round(item.trimShares) : item.trimShares === 0 ? 0 : null,
        status,
      })
    }
  }
  for (const h of extractPb3Headroom(posture)) {
    bySym.set(h.symbol.toUpperCase(), h)
  }
  ingest(posture.severeAnomalyHoldings)
  for (const pb of posture.playbooks ?? []) {
    ingest(pb.severeAnomalyHoldings)
  }
  return [...bySym.values()].sort((a, b) => {
    const ah = a.regNextUpHeadroomPct ?? Number.POSITIVE_INFINITY
    const bh = b.regNextUpHeadroomPct ?? Number.POSITIVE_INFINITY
    return ah - bh || a.symbol.localeCompare(b.symbol)
  })
})

/* ── Wave 2A 算法母单跟踪器（listAlgoOrders + cancelAlgoOrder） ──────────── */
const algoOrders = ref<AlgoParentOrder[]>([])
const algoOrdersReady = ref(false)
const algoCancelBusyId = ref('')
let algoCtrl: AbortController | null = null
let algoSeq = 0

async function loadAlgoOrders(forceRetry = false) {
  if (typeof listAlgoOrders !== 'function') return
  algoCtrl?.abort()
  const ctrl = new AbortController()
  algoCtrl = ctrl
  const seq = ++algoSeq
  const res = await withOfflineSettlement(
    (sig) => listAlgoOrders({ account: props.book }, { signal: sig }),
    { timeoutMs: 2800, fastFailIfOffline: !forceRetry, signal: ctrl.signal },
  )
  if (disposed || seq !== algoSeq || ctrl.signal.aborted) return
  if (res.ok) {
    algoOrders.value = res.data
    algoOrdersReady.value = true
  } else {
    algoOrdersReady.value = false
  }
}

const activeAlgoCount = computed(() =>
  algoOrders.value.filter((a) => a.status.toLowerCase() === 'active').length,
)

async function onCancelAlgoParent(parent: AlgoParentOrder) {
  if (props.isViewer || !isLive() || algoCancelBusyId.value || typeof cancelAlgoOrder !== 'function') return
  algoCancelBusyId.value = parent.parentId
  try {
    const updated = await cancelAlgoOrder(parent.parentId)
    algoOrders.value = algoOrders.value.map((item) =>
      item.parentId === parent.parentId ? updated : item,
    )
    void toast.success('算法母单已撤单', `${parent.symbol} · ${parent.algo}`)
  } catch (err) {
    const status = (err as { status?: number } | null)?.status
    const msg =
      status === 403
        ? '权限受限 (403)：仅 Owner 可撤销机构算法母单'
        : status === 503
          ? 'EMS 引擎暂不可用 (503 Fail-Closed)'
          : messageOf(err)
    void toast.error('撤母单失败', msg)
  } finally {
    algoCancelBusyId.value = ''
  }
}

/* ── Tab 1: 30s 急跌三路定性诊断（修复非当前持仓的实时微结构拉取） ──────── */
const diagBusySymbol = ref('')
const diagResult = ref<DropDiagnoseResponse | null>(null)
const diagOffline = ref(false)
const diagError = ref('')
let diagCtrl: AbortController | null = null
let disposed = false

const DROP_CLASS_META: Record<string, { label: string; tone: BadgeTone; summary: string }> = {
  MarketMispricing: {
    label: '大盘误杀',
    tone: 'success',
    summary: '龙头封死、指数拖累所致，避免在恐慌地板盲目割肉',
  },
  LeaderBrokenContagion: {
    label: '龙头炸板传导',
    tone: 'warn',
    summary: '板块核心龙头炸板且传递熵扩散，建议按纪律减仓撤退',
  },
  IdiosyncraticDump: {
    label: '个股独立派发',
    tone: 'danger',
    summary: 'OFI 翻负 + VPIN/BOCPD 变点共振，建议立即执行止损退出',
  },
  none: {
    label: '未触发急跌阈值',
    tone: 'neutral',
    summary: '当前 30 秒跌幅与微结构未构成极端急跌形态，维持常规监控',
  },
}

const diagMeta = computed(() => {
  const cls = diagResult.value?.dropClass || 'none'
  return DROP_CLASS_META[cls] ?? { label: cls, tone: 'neutral' as BadgeTone, summary: '' }
})

async function runDropDiagnose(symbol: string) {
  const clean = symbol.trim()
  if (!clean || diagBusySymbol.value) return
  diagCtrl?.abort()
  diagCtrl = new AbortController()
  diagBusySymbol.value = clean
  diagError.value = ''
  diagOffline.value = false

  let ms: SymbolMicrostructureReport | null =
    props.microstructure && props.microstructure.symbol.toUpperCase() === clean.toUpperCase()
      ? props.microstructure
      : null

  // 修复非当前主图标的：实时拉取目标持仓专属微结构（OFI / VPIN / BOCPD），绝不传空漏诊
  if (!ms && typeof fetchMicrostructure === 'function') {
    const msRes = await withOfflineSettlement(
      (sig) => fetchMicrostructure(clean, {}, { signal: sig }),
      { timeoutMs: 2500, fastFailIfOffline: false, signal: diagCtrl.signal },
    )
    if (disposed) return
    if (msRes.ok && msRes.data.found) {
      ms = msRes.data
    }
  }

  const res = await withOfflineSettlement(
    (sig) =>
      diagnoseIntradayDrop(
        {
          symbol: clean,
          book: props.book,
          ofi_z: ms?.ofiWobi.available ? ms.ofiWobi.ofi : null,
          vpin_pct: ms?.vpin.available ? ms.vpin.percentileRank : null,
          bocpd_prob: ms?.bocpd.available ? ms.bocpd.changePointProb : null,
        },
        { signal: sig },
      ),
    { timeoutMs: 3500, fastFailIfOffline: false, signal: diagCtrl.signal },
  )

  if (disposed) return
  diagBusySymbol.value = ''
  if (res.ok) {
    diagResult.value = res.data
    diagOffline.value = false
  } else {
    diagResult.value = null
    diagOffline.value = res.offline
    diagError.value = res.reason
  }
}

/* ── Tab 2: 收盘清点（严格数据诚实 + activeBook 隔离 + 费用 / T+0 拆分 / 未撤挂单） ── */
const t0Status = ref<IntradayT0Status | null>(null)
let t0Ctrl: AbortController | null = null
let t0Seq = 0

async function loadIntradayT0(forceRetry = false) {
  if (typeof fetchIntradayT0 !== 'function') return
  t0Ctrl?.abort()
  const ctrl = new AbortController()
  t0Ctrl = ctrl
  const seq = ++t0Seq
  const res = await withOfflineSettlement(
    (sig) => fetchIntradayT0({ account: props.book }, { signal: sig }),
    { timeoutMs: 2800, fastFailIfOffline: !forceRetry, signal: ctrl.signal },
  )
  if (disposed || seq !== t0Seq || ctrl.signal.aborted) return
  t0Status.value = res.ok ? res.data : null
}

const tradeVerified = computed(() => !props.offline && props.tradeReady)
const signalsVerified = computed(() => !props.offline && props.signalReady)
const candidatesVerified = computed(() => !props.offline && props.candidatesReady)
const accountVerified = computed(() => !props.offline && props.accountOk)

const closeout = computed(() => {
  if (!tradeVerified.value) {
    return {
      verified: false,
      buys: null as number | null,
      sells: null as number | null,
      buyAmt: null as number | null,
      sellAmt: null as number | null,
      fees: null as number | null,
      orders: null as number | null,
      rejected: null as number | null,
      uncancelled: null as number | null,
      t0Trips: null as number | null,
      t1FrozenShares: null as number | null,
    }
  }
  // 收盘清点只算当天：接口给的是最近几百笔，跨很多天。
  const fills = props.fills.filter((f) => isToday(f.time))
  const orders = scopedOrders.value.filter((o) => isToday(o.createdAt))
  const buys = fills.filter((f) => f.side === 'buy')
  const sells = fills.filter((f) => f.side === 'sell')
  const sum = (xs: Fill[]) => xs.reduce((acc, f) => acc + (f.amount ?? (f.price ?? 0) * (f.qty ?? 0)), 0)
  const rejected = orders.filter((o) => /reject|拒/i.test(o.status)).length
  const uncancelled = scopedOrders.value.filter((o) => isNonTerminalOrderStatus(o.status)).length

  // 费用汇总：严守「没取到 ≠ 0」——有成交但全部缺失 fee 时返回 null
  const knownFees = fills.filter((f) => f.fee != null && Number.isFinite(f.fee))
  // 有一笔费用没取到，合计就不是真合计。
  const fees = fills.length === 0 ? 0 : knownFees.length === fills.length ? knownFees.reduce((acc, f) => acc + (f.fee ?? 0), 0) : null

  // T+0 回转次数（优先使用后端 fetchIntradayT0 权威值，否则按同日同标的双边成交推导）
  let t0Trips: number | null = t0Status.value?.totalRoundTripsToday ?? null
  if (t0Trips == null) {
    const buySyms = new Set(buys.map((f) => f.symbol.toUpperCase()))
    const sellSyms = new Set(sells.map((f) => f.symbol.toUpperCase()))
    let both = 0
    for (const sym of buySyms) {
      if (sellSyms.has(sym)) both += 1
    }
    t0Trips = both
  }

  let t1FrozenShares = 0
  for (const qty of props.todayQtyOf.values()) {
    if (Number.isFinite(qty) && qty > 0) t1FrozenShares += qty
  }

  return {
    verified: true,
    buys: buys.length,
    sells: sells.length,
    buyAmt: sum(buys),
    sellAmt: sum(sells),
    fees,
    orders: orders.length,
    rejected,
    uncancelled,
    t0Trips,
    t1FrozenShares,
  }
})

const signalExecRateText = computed(() => {
  if (!signalsVerified.value || props.signalsTotal <= 0) return '—'
  return ratioPct(props.signalsExecuted / props.signalsTotal, 0)
})

/* ── Tab 3: 计划对账（集成可编辑 DeckDayPlan）+ 异动变点 ──────────────── */
const dayPlanMode = computed<'pre' | 'post'>(() => {
  const parts = shanghaiParts(serverNow())
  if (!parts) return 'pre'
  return parts.hour >= 15 ? 'post' : 'pre'
})

function fmtProb(val: number | null | undefined): string {
  if (val == null || !Number.isFinite(val)) return '—'
  return `${(Math.max(0, Math.min(1, val)) * 100).toFixed(1)}%`
}

function fmtNum(val: number | null | undefined, digits = 2): string {
  if (val == null || !Number.isFinite(val)) return '—'
  return val.toFixed(digits)
}

const ALERT_LABEL: Record<string, { text: string; tone: BadgeTone }> = {
  limit_up: { text: '封板', tone: 'up' },
  break: { text: '炸板', tone: 'danger' },
  surge: { text: '急拉', tone: 'warn' },
}

function onAlgoDirty() {
  void loadAlgoOrders(true)
}

watch(
  () => [props.activeTab, props.book] as const,
  ([tab]) => {
    if (tab === 'holdings') {
      void loadPlaybooks(false)
      void loadAlgoOrders(false)
    } else if (tab === 'closeout') {
      void loadIntradayT0(false)
    }
  },
  { immediate: true },
)

onMounted(() => {
  window.addEventListener('nt:algo-orders-dirty', onAlgoDirty)
})

onBeforeUnmount(() => {
  disposed = true
  diagCtrl?.abort()
  pbCtrl?.abort()
  algoCtrl?.abort()
  t0Ctrl?.abort()
  window.removeEventListener('nt:algo-orders-dirty', onAlgoDirty)
})
</script>

<template>
  <section class="nt-terminal-card ops-drawer" aria-label="盘中运营与诊断抽屉">
    <!-- 34px 紧凑三页签标题栏 -->
    <header class="nt-card-head ops-drawer__head">
      <div class="ops-drawer__tabs" role="tablist" aria-label="运营子视图">
        <button
          type="button"
          role="tab"
          class="ops-tab"
          :class="{ 'is-active': activeTab === 'holdings' }"
          :aria-selected="activeTab === 'holdings'"
          @click="emit('update:activeTab', 'holdings')"
        >
          <span>持仓与 30s 急跌诊断</span>
          <span class="ops-tab__cnt mono">{{ positionsOk && !offline ? holdingRows.length : '—' }}</span>
        </button>
        <button
          type="button"
          role="tab"
          class="ops-tab"
          :class="{ 'is-active': activeTab === 'closeout' }"
          :aria-selected="activeTab === 'closeout'"
          @click="emit('update:activeTab', 'closeout')"
        >
          <span>收盘清点</span>
        </button>
        <button
          type="button"
          role="tab"
          class="ops-tab"
          :class="{ 'is-active': activeTab === 'plan' }"
          :aria-selected="activeTab === 'plan'"
          @click="emit('update:activeTab', 'plan')"
        >
          <span>计划对账 & 异动变点</span>
          <span
            v-if="microstructure?.fakeBreakout.detected || (microstructure?.bocpd.changePointProb ?? 0) >= 0.7"
            class="ops-tab__alert"
            aria-label="存在异动变点警报"
          />
        </button>
      </div>

      <div class="nt-card-head__actions">
        <NtButton
          v-if="activeTab === 'holdings' && activeSymbol"
          size="sm"
          variant="ghost"
          :loading="diagBusySymbol === activeSymbol"
          title="对当前主图标的执行 30 秒急跌三路定性诊断"
          @click="runDropDiagnose(activeSymbol)"
        >
          诊断 {{ activeSymbol.split('.')[0] }}
        </NtButton>
        <NtButton v-if="activeTab === 'closeout'" size="sm" variant="ghost" @click="emit('open-review')">
          完整复盘 →
        </NtButton>
        <NtHint text="持仓与 30s 急跌：含监管风险告警、PB3 严重异动停牌余量与尾盘减半试算、算法母单实时撤单；收盘清点：按账本隔离，严守没取到 ≠ 0；计划对账：支持直接编辑保存日计划。" />
      </div>
    </header>

    <!-- ══ Tab 1: 持仓与 30s 急跌诊断 ══ -->
    <div v-if="activeTab === 'holdings'" class="ops-drawer__body" role="tabpanel" aria-label="持仓与 30s 急跌诊断">
      <!-- 子栏：持仓 / 委托 / 成交 / 算法母单 + DeckHoldingRisk 监管风险按钮 -->
      <div class="ledger-bar">
        <div class="ledger-seg" role="group" aria-label="账本切片">
          <button
            type="button"
            class="seg-btn"
            :class="{ 'is-on': ledgerSub === 'positions' }"
            @click="ledgerSub = 'positions'"
          >
            持仓 <em class="mono">{{ positionsOk && !offline ? holdingRows.length : '—' }}</em>
          </button>
          <button
            type="button"
            class="seg-btn"
            :class="{ 'is-on': ledgerSub === 'orders' }"
            @click="ledgerSub = 'orders'"
          >
            委托 <em class="mono">{{ tradeVerified ? scopedOrders.length : '—' }}</em>
          </button>
          <button
            type="button"
            class="seg-btn"
            :class="{ 'is-on': ledgerSub === 'fills' }"
            @click="ledgerSub = 'fills'"
          >
            成交 <em class="mono" title="最近的成交，含往日">{{ tradeVerified ? fills.length : '—' }}</em>
          </button>
          <button
            type="button"
            class="seg-btn"
            :class="{ 'is-on': ledgerSub === 'algos' }"
            data-testid="ops-algos-tab"
            @click="ledgerSub = 'algos'; loadAlgoOrders(false)"
          >
            算法母单 <em class="mono">{{ algoOrdersReady && !offline ? activeAlgoCount : '—' }}</em>
          </button>
        </div>

        <div class="ledger-bar__right">
          <DeckHoldingRisk :symbols="holdingSymbols" @open="(s) => emit('open-f10', s)" />
          <button type="button" class="ops-link" @click="emit('open-trade')">完整账本 →</button>
        </div>
      </div>

      <!-- PB3 严重异动停牌空间条：渲染全部 severeAnomalyHoldings（绝不截断为 list[0]） -->
      <div
        v-if="severeAnomalyList.length"
        class="pb3-strip"
        data-testid="pb3-headroom-strip"
        aria-label="PB3 严重异动停牌余量"
      >
        <div
          v-for="item in severeAnomalyList"
          :key="item.symbol"
          class="pb3-chip mono"
          :class="`is-${item.status}`"
          data-testid="pb3-headroom-badge"
        >
          <SymbolName :code="item.symbol" mode="inline" :clickable="false" />
          <NtBadge :tone="item.status === 'triggered' ? 'danger' : item.status === 'armed' ? 'warn' : 'neutral'">
            余量 {{ item.regNextUpHeadroomPct != null ? `${item.regNextUpHeadroomPct.toFixed(1)}%` : '—' }}
          </NtBadge>
          <span class="sub-dim">
            10d {{ item.cumReturn10dPct != null ? `${item.cumReturn10dPct > 0 ? '+' : ''}${item.cumReturn10dPct.toFixed(1)}%` : '—' }}
            · 30d {{ item.cumReturn30dPct != null ? `${item.cumReturn30dPct > 0 ? '+' : ''}${item.cumReturn30dPct.toFixed(1)}%` : '—' }}
          </span>
          <NtButton
            v-if="item.trimShares != null && item.trimShares > 0"
            size="sm"
            variant="danger"
            data-testid="pb3-trim-btn"
            @click="emitPrefillSellFor(item.symbol, item.trimShares)"
          >
            尾盘减半试算 ({{ item.trimShares }}股)
          </NtButton>
        </div>
      </div>

      <!-- 30s 急跌三路定性诊断结果卡 -->
      <div v-if="diagResult || diagOffline || diagError" class="diag-card" role="region" aria-label="30s 急跌三路定性结果">
        <template v-if="diagOffline">
          <div class="diag-card__head">
            <NtBadge tone="warn">OFFLINE</NtBadge>
            <span class="diag-card__title">30s 急跌诊断服务离线 · 读数 —</span>
            <button type="button" class="diag-close" aria-label="关闭诊断卡" @click="diagOffline = false; diagError = ''">✕</button>
          </div>
          <p class="diag-card__reason">{{ diagError || '后端 admin(:2001) 暂不可达' }}</p>
        </template>

        <template v-else-if="diagError">
          <div class="diag-card__head">
            <NtBadge tone="danger">诊断失败</NtBadge>
            <span class="diag-card__title">{{ diagError }}</span>
            <button type="button" class="diag-close" aria-label="关闭诊断卡" @click="diagError = ''">✕</button>
          </div>
        </template>

        <template v-else-if="diagResult">
          <div class="diag-card__head">
            <div class="diag-card__left">
              <SymbolName :code="diagResult.symbol" mode="inline" :clickable="false" />
              <NtBadge :tone="diagMeta.tone">{{ diagMeta.label }}</NtBadge>
              <span v-if="diagResult.triggeredExitTier" class="diag-tier mono">{{ diagResult.triggeredExitTier }}</span>
            </div>
            <div class="diag-card__right mono">
              <span>置信 {{ fmtProb(diagResult.confidence) }}</span>
              <span>建议减仓 {{ diagResult.sellRatio != null ? ratioPct(diagResult.sellRatio, 0) : '—' }}</span>
              <NtButton
                v-if="diagResult.dropClass === 'LeaderBrokenContagion' || diagResult.dropClass === 'IdiosyncraticDump'"
                size="sm"
                variant="danger"
                @click="emitPrefillSellFor(diagResult.symbol, diagResult.recommendedShares)"
              >
                预填卖单试算
              </NtButton>
              <button type="button" class="diag-close" aria-label="关闭诊断卡" @click="diagResult = null">✕</button>
            </div>
          </div>
          <p class="diag-card__reason">
            {{ diagResult.reason || diagMeta.summary }}
            <span v-if="diagResult.missingInputs.length" class="diag-missing mono">
              · 缺失输入：{{ diagResult.missingInputs.join(', ') }}
            </span>
          </p>
        </template>
      </div>

      <!-- 列表滚动区 -->
      <div class="ops-drawer__scroll">
        <!-- 持仓表（含 T+1 四分账 + 止损/止盈距离） -->
        <template v-if="ledgerSub === 'positions'">
          <div v-if="offline || !positionsOk" class="nt-offline-state ops-empty">
            <span class="nt-offline-state__badge">UNVERIFIED</span>
            <span class="nt-offline-state__title">{{ book }} 持仓未核对 · 读数 —</span>
            <span class="nt-offline-state__meta">离线时不按空仓处理，恢复连接后自动同步</span>
          </div>

          <table v-else-if="holdingRows.length" class="ops-tbl">
            <thead>
              <tr>
                <th scope="col">标的 / 止损止盈</th>
                <th scope="col" class="r">T+1（总/可卖/今冻/在途）</th>
                <th scope="col" class="r">现价 / 成本</th>
                <th scope="col" class="r">浮动盈亏</th>
                <th scope="col" class="r">30s 急跌定性</th>
              </tr>
            </thead>
            <tbody>
              <tr
                v-for="pos in holdingRows"
                :key="pos.symbol"
                :class="{ 'is-stop-hit': pos.stopHit }"
                tabindex="0"
                @keydown.enter.self="emit('pick-holding', pos.symbol)"
                @keydown.space.self.prevent="emit('pick-holding', pos.symbol)"
                @click="emit('pick-holding', pos.symbol)"
              >
                <td>
                  <div class="cell-stack">
                    <div class="cell-sym">
                      <SymbolName :code="pos.symbol" mode="inline" :clickable="false" />
                      <span v-if="pos.stopHit" class="stop-tag">破止损</span>
                    </div>
                    <span v-if="pos.stop != null || pos.take != null" class="sub-dim mono">
                      损 {{ price(pos.stop, pos.symbol) }}<template v-if="pos.toStop != null">({{ ratioPct(pos.toStop, 1) }})</template>
                      · 盈 {{ price(pos.take, pos.symbol) }}<template v-if="pos.toTake != null">(+{{ ratioPct(pos.toTake, 1) }})</template>
                    </span>
                  </div>
                </td>
                <td class="r mono" data-testid="holding-t1-cell">
                  {{ t1SplitOf(pos).total ?? '—' }} / {{ t1SplitOf(pos).available ?? '—' }}
                  <span class="sub-dim">
                    / 今{{ t1SplitOf(pos).todayFrozen ?? '—' }} / 途{{ t1SplitOf(pos).pendingSell }}
                  </span>
                </td>
                <td class="r mono">
                  <strong>{{ price(pos.lastPrice, pos.symbol) }}</strong>
                  <span class="sub-dim"> / {{ price(pos.avgCost, pos.symbol) }}</span>
                </td>
                <td class="r mono" :class="pnlClass(pos.pnl)">
                  {{ signed(pos.pnl) }}
                  <span class="sub-dim">
                    ({{ pos.pnlPct != null && pos.pnlPct > 0 ? '+' : '' }}{{ ratioPct(pos.pnlPct, 1) }})
                  </span>
                </td>
                <td class="r" @click.stop>
                  <NtButton
                    size="sm"
                    variant="ghost"
                    :loading="diagBusySymbol === pos.symbol"
                    @click="runDropDiagnose(pos.symbol)"
                  >
                    30s 诊断
                  </NtButton>
                </td>
              </tr>
            </tbody>
          </table>

          <div v-else class="ops-blank">
            {{ book }} 账本当前空仓（可用资金 <span class="mono">{{ cash != null ? `${(cash / 10000).toFixed(2)} 万` : '—' }}</span>）
          </div>
        </template>

        <!-- 委托表（strict activeBook scoping + 非终态 SUBMITTED/cancelling 保留 + !wsOnline 撤单锁定） -->
        <template v-else-if="ledgerSub === 'orders'">
          <div v-if="!tradeVerified" class="nt-offline-state ops-empty">
            <span class="nt-offline-state__badge">UNVERIFIED</span>
            <span class="nt-offline-state__title">委托流水未核对 · 读数 —</span>
          </div>
          <table v-else-if="scopedOrders.length" class="ops-tbl">
            <thead>
              <tr>
                <th scope="col">标的</th>
                <th scope="col">方向</th>
                <th scope="col" class="r">委托价 × 股数</th>
                <th scope="col">状态</th>
                <th scope="col" class="r">操作</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="o in scopedOrders.slice(0, 12)" :key="o.id">
                <td><SymbolName :code="o.symbol" mode="inline" :clickable="false" /></td>
                <td :class="o.side === 'buy' ? 'is-up' : 'is-down'">{{ sideLabel(o.side) }}</td>
                <td class="r mono">{{ price(o.price, o.symbol) }} × {{ o.volume ?? '—' }}</td>
                <td class="sub-dim">{{ isCancellingOrderStatus(o.status) ? '撤单中…' : orderStatusLabel(o.status) }}</td>
                <td class="r">
                  <span v-if="isCancellingOrderStatus(o.status)" class="mono sub-dim">撤单中…</span>
                  <NtButton
                    v-else-if="!isViewer && canCancelOrder(o.status)"
                    size="sm"
                    variant="ghost"
                    :loading="cancelBusyId === o.id"
                    :disabled="!isLive()"
                    :title="!isLive() ? '实时推送离线，暂禁撤单' : '撤销该笔委托'"
                    @click="emit('cancel-order', o.id)"
                  >
                    撤单
                  </NtButton>
                  <span v-else class="mono sub-dim">{{ o.filled ?? '—' }} 成</span>
                </td>
              </tr>
            </tbody>
          </table>
          <div v-else class="ops-blank">当前 {{ book }} 账本暂无委托记录</div>
        </template>

        <!-- 成交表 -->
        <template v-else-if="ledgerSub === 'fills'">
          <div v-if="!tradeVerified" class="nt-offline-state ops-empty">
            <span class="nt-offline-state__badge">UNVERIFIED</span>
            <span class="nt-offline-state__title">成交回报未核对 · 读数 —</span>
          </div>
          <table v-else-if="fills.length" class="ops-tbl">
            <thead>
              <tr>
                <th scope="col">时间</th>
                <th scope="col">标的</th>
                <th scope="col">方向</th>
                <th scope="col" class="r">成交价</th>
                <th scope="col" class="r">数量</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="f in fills.slice(0, 12)" :key="`${f.id}-${f.time}`">
                <td class="mono sub-dim">{{ clock(f.time) || '—' }}</td>
                <td><SymbolName :code="f.symbol" mode="inline" :clickable="false" /></td>
                <td :class="f.side === 'buy' ? 'is-up' : 'is-down'">{{ sideLabel(f.side) }}</td>
                <td class="r mono">{{ price(f.price, f.symbol) }}</td>
                <td class="r mono">{{ f.qty ?? '—' }}</td>
              </tr>
            </tbody>
          </table>
          <div v-else class="ops-blank">最近没有成交回报</div>
        </template>

        <!-- Wave 2A 活跃算法母单跟踪器（含实时撤母单） -->
        <template v-else>
          <div v-if="offline || !algoOrdersReady" class="nt-offline-state ops-empty">
            <span class="nt-offline-state__badge">UNVERIFIED</span>
            <span class="nt-offline-state__title">{{ book }} 算法母单未核对 · 读数 —</span>
            <NtButton size="sm" variant="ghost" @click="loadAlgoOrders(true)">重试同步</NtButton>
          </div>
          <table v-else-if="algoOrders.length" class="ops-tbl" data-testid="algo-parent-table">
            <thead>
              <tr>
                <th scope="col">标的 / 算法</th>
                <th scope="col">方向</th>
                <th scope="col" class="r">已成 / 总量</th>
                <th scope="col">子单 / 状态</th>
                <th scope="col" class="r">操作</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="parent in algoOrders" :key="parent.parentId">
                <td>
                  <div class="cell-sym">
                    <SymbolName :code="parent.symbol" mode="inline" :clickable="false" />
                    <NtBadge tone="accent">{{ parent.algo }}</NtBadge>
                  </div>
                </td>
                <td :class="parent.side === 'buy' ? 'is-up' : 'is-down'">{{ sideLabel(parent.side) }}</td>
                <td class="r mono">{{ parent.filledVolume ?? 0 }} / {{ parent.totalVolume ?? '—' }}</td>
                <td class="mono sub-dim">
                  {{ parent.childOrderIds.length }}片 · {{ parent.status }}
                </td>
                <td class="r">
                  <NtButton
                    v-if="!isViewer && parent.status.toLowerCase() === 'active'"
                    size="sm"
                    variant="danger"
                    data-testid="cancel-algo-parent-btn"
                    :loading="algoCancelBusyId === parent.parentId"
                    :disabled="!isLive()"
                    :title="!isLive() ? '实时推送离线，暂禁撤母单' : '撤销该算法母单及活跃子单'"
                    @click="onCancelAlgoParent(parent)"
                  >
                    撤母单
                  </NtButton>
                  <span v-else class="mono sub-dim">{{ parent.status }}</span>
                </td>
              </tr>
            </tbody>
          </table>
          <div v-else class="ops-blank">当前 {{ book }} 账本暂无机构算法母单</div>
        </template>
      </div>
    </div>

    <!-- ══ Tab 2: 收盘清点（DATA HONESTY + activeBook 隔离 + 费用 / T+0 拆分 / 未撤挂单） ══ -->
    <div v-else-if="activeTab === 'closeout'" class="ops-drawer__body" role="tabpanel" aria-label="收盘清点">
      <div class="ops-drawer__scroll">
        <div v-if="offline || (!tradeVerified && !signalsVerified && !accountVerified)" class="closeout-warn" role="status">
          <NtBadge tone="warn">未核对 / 离线</NtBadge>
          <span>{{ book }} 账本与成交流水未核对，全部指标严格显示「—」，绝不用 0 冒充无成交。</span>
        </div>

        <div class="closeout-grid mono">
          <div class="co-card">
            <span class="co-card__k">{{ book }} 今日成交（买 / 卖）</span>
            <strong class="co-card__v" data-testid="closeout-fills">
              <template v-if="closeout.verified">{{ closeout.buys }} / {{ closeout.sells }}</template>
              <template v-else>— / —</template>
            </strong>
            <span class="co-card__s" data-testid="closeout-amounts">
              <template v-if="closeout.verified">
                买 {{ amount(closeout.buyAmt) }} · 卖 {{ amount(closeout.sellAmt) }}
              </template>
              <template v-else>买 — · 卖 —</template>
            </span>
          </div>

          <div class="co-card">
            <span class="co-card__k">委托 / 未撤 / 拒单</span>
            <strong class="co-card__v" data-testid="closeout-orders">
              {{ closeout.verified ? closeout.orders : '—' }}
            </strong>
            <span class="co-card__s" data-testid="closeout-uncancelled">
              未撤 {{ closeout.verified ? closeout.uncancelled : '—' }} · 被拒 {{ closeout.verified ? closeout.rejected : '—' }}
            </span>
          </div>

          <div class="co-card">
            <span class="co-card__k">信号执行率</span>
            <strong class="co-card__v" data-testid="closeout-signals">
              <template v-if="signalsVerified">{{ signalsExecuted }} / {{ signalsTotal }}</template>
              <template v-else>— / —</template>
            </strong>
            <span class="co-card__s" data-testid="closeout-missed">
              执行率 {{ signalExecRateText }} · 过期 {{ signalsVerified ? signalsExpired : '—' }} · 漏选 {{ candidatesVerified ? missedCount : '—' }}
            </span>
          </div>

          <div class="co-card">
            <span class="co-card__k">盈亏 / 费用 / T+0·T+1</span>
            <strong class="co-card__v" :class="accountVerified ? pnlClass(realized) : ''" data-testid="closeout-pnl">
              {{ accountVerified ? signed(realized) : '—' }}
            </strong>
            <span class="co-card__s co-card__fees" data-testid="closeout-fees-t0">
              <span>浮动 {{ accountVerified ? signed(unrealized) : '—' }}</span>
              <span>费用 {{ closeout.verified && closeout.fees != null ? amount(closeout.fees) : '—' }}</span>
              <span>T+0 {{ closeout.verified && closeout.t0Trips != null ? `${closeout.t0Trips}回` : '—' }}</span>
              <span>T+1冻 {{ closeout.verified ? `${closeout.t1FrozenShares}股` : '—' }}</span>
            </span>
          </div>
        </div>
      </div>
    </div>

    <!-- ══ Tab 3: 计划对账（集成可编辑 DeckDayPlan）& 异动变点 ══ -->
    <div v-else class="ops-drawer__body" role="tabpanel" aria-label="计划对账与异动变点">
      <div class="ops-drawer__scroll plan-scroll">
        <!-- 微结构异动变点条（BOCPD P_cp & 假突破指纹） -->
        <div class="ms-panel">
          <div class="ms-panel__head">
            <span class="ms-panel__title">异动变点雷达 · {{ activeSymbol || '—' }}</span>
            <NtBadge
              v-if="microstructure?.found && microstructure.fakeBreakout.detected"
              tone="danger"
              dot
            >
              假突破警报
            </NtBadge>
            <NtBadge
              v-else-if="microstructure?.found && microstructure.degraded"
              tone="warn"
            >
              降级近似
            </NtBadge>
            <NtBadge v-else-if="offline || microstructureOffline" tone="warn">离线</NtBadge>
          </div>

          <div class="ms-grid mono">
            <div class="ms-cell">
              <span class="ms-cell__k">BOCPD P_cp</span>
              <strong
                class="ms-cell__v"
                :class="(microstructure?.bocpd.changePointProb ?? 0) >= 0.7 ? 'is-danger' : (microstructure?.bocpd.changePointProb ?? 0) >= 0.5 ? 'is-warn' : ''"
                data-testid="bocpd-prob"
              >
                {{ microstructure?.found && microstructure.bocpd.available ? fmtProb(microstructure.bocpd.changePointProb) : '—' }}
              </strong>
              <span class="ms-cell__s">
                游程 {{ microstructure?.found && microstructure.bocpd.mapRunLength != null ? `${microstructure.bocpd.mapRunLength} bar` : '—' }}
              </span>
            </div>

            <div class="ms-cell">
              <span class="ms-cell__k">EWMA-CUSUM Z</span>
              <strong
                class="ms-cell__v"
                :class="microstructure?.ewmaCusum.driftDetected ? 'is-warn' : ''"
              >
                {{ microstructure?.found && microstructure.ewmaCusum.available ? fmtNum(microstructure.ewmaCusum.zScore, 2) : '—' }}
              </strong>
              <span class="ms-cell__s">
                {{ microstructure?.found && microstructure.ewmaCusum.driftDetected ? `漂移 ${microstructure.ewmaCusum.direction}` : '稳态 / —' }}
              </span>
            </div>

            <div class="ms-cell">
              <span class="ms-cell__k">OFI / WOBI</span>
              <strong class="ms-cell__v">
                {{ microstructure?.found && microstructure.ofiWobi.available ? fmtNum(microstructure.ofiWobi.ofi, 2) : '—' }}
                /
                {{ microstructure?.found && microstructure.ofiWobi.available ? fmtNum(microstructure.ofiWobi.wobi, 2) : '—' }}
              </strong>
              <span class="ms-cell__s">
                Top5 OBI {{ microstructure?.found && microstructure.ofiWobi.top5Obi != null ? fmtNum(microstructure.ofiWobi.top5Obi, 2) : '—' }}
              </span>
            </div>

            <div class="ms-cell">
              <span class="ms-cell__k">VPIN 毒性分位</span>
              <strong
                class="ms-cell__v"
                :class="highVpin(vpinRank) ? 'is-danger' : ''"
              >
                {{ vpinLabel(vpinRank) }}
              </strong>
              <span class="ms-cell__s">
                撤成比 {{ microstructure?.found && microstructure.fakeBreakout.cancelToTradeRatio != null ? fmtNum(microstructure.fakeBreakout.cancelToTradeRatio, 2) : '—' }}
              </span>
            </div>
          </div>

          <div
            v-if="microstructure?.found && microstructure.fakeBreakout.detected"
            class="fb-alert"
            role="alert"
            data-testid="fake-breakout-alert"
          >
            <strong>假突破微结构指纹命中（置信 {{ fmtProb(microstructure.fakeBreakout.confidence) }}）：</strong>
            <span>{{ microstructure.fakeBreakout.reasons.join('；') || '新高伴随 Top-5 OBI 翻负与撤单飙升' }}</span>
          </div>
        </div>

        <!-- 日计划查看/编辑（集成 DeckDayPlan）+ 盘中异动双栏 -->
        <div class="plan-split">
          <div class="plan-box" data-testid="ops-day-plan-box">
            <DeckDayPlan
              :mode="dayPlanMode"
              :book="book"
              compact
              @pick="(s) => emit('pick-holding', s)"
            />
          </div>

          <div class="plan-box">
            <div class="plan-box__head">
              <span>盘中异动流</span>
              <span class="mono sub-dim">{{ alertsReady && !offline ? alerts.length : '—' }}</span>
            </div>
            <div v-if="offline || !alertsReady" class="plan-muted">
              异动流离线 · 读数 <NtMissing label="—" />
            </div>
            <ul v-else-if="alerts.length" class="plan-list">
              <li v-for="a in alerts.slice(0, 6)" :key="`${a.symbol}-${a.kind}-${a.time}`" class="plan-row">
                <span class="mono sub-dim">{{ clock(a.time) || '—' }}</span>
                <button type="button" class="plan-sym" @click="emit('pick-holding', a.symbol)">
                  <SymbolName :code="a.symbol" mode="inline" :clickable="false" />
                </button>
                <NtBadge :tone="ALERT_LABEL[a.kind]?.tone ?? 'neutral'">
                  {{ ALERT_LABEL[a.kind]?.text ?? a.kind }}
                </NtBadge>
              </li>
            </ul>
            <div v-else class="plan-muted">暂无盘中急拉/封板/炸板记录</div>
          </div>
        </div>
      </div>
    </div>
  </section>
</template>

<style scoped>
.ops-drawer {
  min-height: 0;
  height: 100%;
  background: var(--nt-bg-1);
}

.ops-drawer__head {
  padding: 0 10px;
}

.ops-drawer__tabs {
  display: inline-flex;
  align-items: stretch;
  gap: 4px;
  height: 100%;
  min-width: 0;
}

.ops-tab {
  position: relative;
  display: inline-flex;
  align-items: center;
  gap: 5px;
  padding: 0 8px;
  border: 0;
  background: transparent;
  color: var(--nt-text-3);
  font: inherit;
  font-size: var(--nt-fs-caption);
  font-weight: 500;
  white-space: nowrap;
  cursor: pointer;
}

.ops-tab:hover {
  color: var(--nt-text-1);
}

.ops-tab.is-active {
  color: var(--nt-text-0);
  font-weight: 600;
}

.ops-tab.is-active::after {
  content: '';
  position: absolute;
  left: 6px;
  right: 6px;
  bottom: 0;
  height: 2px;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-accent);
}

.ops-tab:focus-visible,
.seg-btn:focus-visible,
.ops-link:focus-visible,
.diag-close:focus-visible,
.plan-sym:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: -2px;
}

.ops-tab__cnt {
  padding: 0 4px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-2);
  color: var(--nt-text-2);
  font-size: var(--nt-fs-micro);
}

.ops-tab__alert {
  width: 6px;
  height: 6px;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-danger);
}

.ops-drawer__body {
  flex: 1 1 auto;
  min-height: 0;
  display: flex;
  flex-direction: column;
  background: var(--nt-data-bg);
}

.ledger-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 4px 10px;
  border-bottom: 1px solid var(--nt-border-0);
  background: var(--nt-bg-1);
  flex-shrink: 0;
}

.ledger-bar__right {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex-shrink: 0;
}

.ledger-seg {
  display: inline-flex;
  align-items: center;
  gap: 2px;
  padding: 2px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-0);
  border: 1px solid var(--nt-border-0);
}

.seg-btn {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 20px;
  padding: 0 7px;
  border: 0;
  border-radius: var(--nt-radius-s);
  background: transparent;
  color: var(--nt-text-3);
  font: inherit;
  font-size: var(--nt-fs-micro);
  white-space: nowrap;
  cursor: pointer;
}

.seg-btn em {
  font-style: normal;
  color: var(--nt-text-2);
}

.seg-btn.is-on {
  background: var(--nt-bg-2);
  color: var(--nt-text-0);
  font-weight: 600;
}

.ops-link {
  border: 0;
  background: transparent;
  color: var(--nt-accent);
  font: inherit;
  font-size: var(--nt-fs-micro);
  white-space: nowrap;
  cursor: pointer;
}

.ops-link:hover {
  text-decoration: underline;
}

/* ── PB3 严重异动停牌空间条（展示全部触发/警戒标的） ── */
.pb3-strip {
  display: flex;
  flex-wrap: wrap;
  gap: 4px 6px;
  padding: 5px 10px;
  border-bottom: 1px solid var(--nt-border-0);
  background: var(--nt-bg-0);
  flex-shrink: 0;
}

.pb3-chip {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 3px 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-bg-1);
  font-size: var(--nt-fs-micro);
}

.pb3-chip.is-triggered {
  border-color: color-mix(in srgb, var(--nt-danger) 55%, var(--nt-border-1));
  background: var(--nt-danger-soft);
}

.pb3-chip.is-armed {
  border-color: color-mix(in srgb, var(--nt-warn) 50%, var(--nt-border-1));
  background: var(--nt-warn-soft);
}

/* ── 30s 急跌三路定性结果卡 ── */
.diag-card {
  margin: 6px 10px 0;
  padding: 7px 10px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  border-left: 2px solid var(--nt-accent);
  background: var(--nt-data-inset);
  display: flex;
  flex-direction: column;
  gap: 4px;
  flex-shrink: 0;
}

.diag-card__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  flex-wrap: wrap;
}

.diag-card__left,
.diag-card__right {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
}

.diag-card__title {
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  color: var(--nt-text-1);
}

.diag-tier {
  padding: 1px 5px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-2);
  color: var(--nt-text-2);
}

.diag-close {
  width: 20px;
  height: 20px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-2);
  color: var(--nt-text-2);
  cursor: pointer;
}

.diag-card__reason {
  margin: 0;
  font-size: var(--nt-fs-caption);
  line-height: 1.4;
  color: var(--nt-text-1);
}

.diag-missing {
  color: var(--nt-warn);
}

.ops-drawer__scroll {
  flex: 1 1 auto;
  min-height: 0;
  overflow-y: auto;
  padding: 8px 10px;
}

.ops-empty {
  margin: 0;
  border: 0;
  border-top: 1px solid var(--nt-border-0);
  border-bottom: 1px solid var(--nt-border-0);
  border-left: 2px solid var(--nt-warn);
  border-radius: 0;
  padding: 10px 12px;
}

.ops-blank {
  padding: 18px 8px;
  text-align: center;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

/* ── 紧凑持仓/委托/成交/算法母单表 ── */
.ops-tbl {
  width: 100%;
  border-collapse: collapse;
  font-size: var(--nt-fs-caption);
}

.ops-tbl th,
.ops-tbl td {
  padding: 5px 6px;
  border-bottom: 1px solid var(--nt-border-0);
  text-align: left;
  white-space: nowrap;
}

.ops-tbl thead th {
  position: sticky;
  top: 0;
  background: var(--nt-th-bg);
  color: var(--nt-text-3);
  font-weight: 500;
  font-size: var(--nt-fs-micro);
  z-index: 2;
}

.ops-tbl tbody tr {
  cursor: pointer;
}

.ops-tbl tbody tr:hover {
  background: var(--nt-row-hover);
}

.ops-tbl tbody tr:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: -2px;
}

.ops-tbl tbody tr.is-stop-hit {
  box-shadow: inset 2px 0 0 var(--nt-danger);
}

.ops-tbl .r {
  text-align: right;
}

.cell-stack {
  display: flex;
  flex-direction: column;
  gap: 1px;
}

.cell-sym {
  display: inline-flex;
  align-items: center;
  gap: 5px;
}

.stop-tag {
  padding: 0 4px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-danger-soft);
  color: var(--nt-danger);
  font-size: var(--nt-fs-micro);
  font-weight: 600;
}

.sub-dim {
  color: var(--nt-text-3);
  font-size: var(--nt-fs-micro);
}

/* ── Tab 2: 收盘清点 ── */
.closeout-warn {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-bottom: 8px;
  padding: 6px 10px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  border-left: 2px solid var(--nt-warn);
  background: var(--nt-data-inset);
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
}

.closeout-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 6px;
}

.co-card {
  display: flex;
  flex-direction: column;
  gap: 2px;
  padding: 8px 10px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
}

.co-card__k {
  font-family: var(--nt-font-sans);
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.co-card__v {
  font-size: var(--nt-fs-num-lg);
  font-weight: 600;
  color: var(--nt-text-0);
}

.co-card__s {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.co-card__fees {
  display: flex;
  flex-wrap: wrap;
  gap: var(--nt-sp-1) var(--nt-sp-3);
}

.co-card__fees > span {
  white-space: nowrap;
}

/* ── Tab 3: 异动变点 & 计划对账 ── */
.plan-scroll {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.ms-panel {
  border: 1px solid var(--nt-border-0);
  border-radius: var(--nt-radius-s);
  background: var(--nt-data-inset);
  padding: 7px 9px;
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.ms-panel__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}

.ms-panel__title {
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  color: var(--nt-text-1);
}

.ms-grid {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 6px;
}

.ms-cell {
  display: flex;
  flex-direction: column;
  gap: 2px;
  padding: 6px 8px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-1);
  border: 1px solid var(--nt-border-0);
}

.ms-cell__k {
  font-family: var(--nt-font-sans);
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.ms-cell__v {
  font-size: var(--nt-fs-body);
  font-weight: 700;
  color: var(--nt-text-1);
}

.ms-cell__s {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.fb-alert {
  padding: 6px 8px;
  border-radius: var(--nt-radius-s);
  border-left: 3px solid var(--nt-danger);
  background: var(--nt-danger-soft);
  color: var(--nt-danger);
  font-size: var(--nt-fs-caption);
}

.plan-split {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(100%, 420px), 1fr));
  gap: 8px;
}

.plan-box {
  border: 1px solid var(--nt-border-0);
  border-radius: var(--nt-radius-s);
  background: var(--nt-data-inset);
  padding: 7px 9px;
  display: flex;
  flex-direction: column;
  gap: 6px;
  min-width: 0;
}

.plan-box :deep(.plan__head) {
  flex-wrap: wrap;
}

.plan-box :deep(.plan__t),
.plan-box :deep(.plan__head .nd-mono) {
  white-space: nowrap;
}

.plan-box__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  color: var(--nt-text-1);
}

.plan-list {
  margin: 0;
  padding: 0;
  list-style: none;
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.plan-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
  font-size: var(--nt-fs-micro);
  padding: 3px 0;
  border-top: 1px solid var(--nt-border-0);
}

.plan-row:first-child {
  border-top: 0;
}

.plan-sym {
  border: 0;
  padding: 0;
  background: transparent;
  color: var(--nt-text-1);
  font: inherit;
  cursor: pointer;
}

.plan-sym:hover {
  color: var(--nt-accent);
}

.plan-muted {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

.up,
.is-up {
  color: var(--nt-up);
}

.down,
.is-down {
  color: var(--nt-down);
}

.is-warn {
  color: var(--nt-warn);
}

.is-danger {
  color: var(--nt-danger);
}

.is-accent {
  color: var(--nt-accent);
}
</style>
