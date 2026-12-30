<script setup lang="ts">
/**
 * 作战航道 · 右侧随行执行舱（DeckExecutionDock · 曜石 Obsidian）：
 * - 严格遵守 1440×900 下 ≤700px 首屏纵向预算，保证「② 确认下单」零滚动常驻首屏；
 * - 定向收窄订阅 WS market 帧中的 compactDepth 实时五档，直连 <NtDepthBoard>（含上下文 0px 封单情报条与板块价格笼子边界线）；
 * - 实时计算并传入 circMv / dayTurnover / cageUp / cageDown；
 * - 实盘/模拟环境氛围框（.is-live -> --nt-danger / .is-sim -> --nt-warn，禁橙红）+ 断线撤单保护；
 * - 底部收敛至唯一 <OrderTicketCore mode="dock">（支持 5 种真实 Wave 2A EMS 算法与完整 A 股价格笼子）。
 */
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import type { QuoteLevel, QuoteView } from '@/api/market'
import type { Order, Position } from '@/api/trade'
import NtPriceRuler from '@/display/NtPriceRuler.vue'
import NtRiskGateStrip, { type RiskGateLamp } from '@/display/NtRiskGateStrip.vue'
import SymbolName from '@/display/SymbolName.vue'
import { useAccountStore } from '@/stores/account'
import { useSecurityStore } from '@/stores/security'
import NtButton from '@/ui/NtButton.vue'
import { canCancelOrder, pick, pnlClass, ppText, price, sideLabel, strategyLabel, type RawRecord } from '@/utils/format'
import { calcPriceCage, limitPrices } from '@/utils/limit'
import { laneRemainText, type DeskTicket } from '@/view/decision-desk'
import { isCancellingOrderStatus, isNonTerminalOrderStatus, type SignalDraftContext } from '@/view/trade-draft'
import NtDepthBoard, { type DepthActiveOrder, type DepthLevel } from '@/viz/NtDepthBoard.vue'
import OrderTicketCore, { type OrderPrefillPatch } from '@/widgets/OrderTicketCore.vue'
import { isLive, onPush, subscribe, type WsPushMessage } from '@/ws/hub'
import type { CompactDepth } from '@/ws/topics'

const props = defineProps<{
  selected: DeskTicket | null
  selectedPosition: Position | null
  book: 'SIM' | 'LIVE'
  manualCodeInput: string
  manualSymbol: string
  manualSide: 'buy' | 'sell'
  manualQuote: QuoteView | null
  manualQuoteBusy: boolean
  lookupError?: string
  activeOrders: Order[]
  riskGates: RiskGateLamp[]
  nowTick: number
  planBusy: boolean
  focused?: boolean
}>()

const emit = defineEmits<{
  (e: 'update:manualCodeInput', val: string): void
  (e: 'update:manualSide', val: 'buy' | 'sell'): void
  (e: 'lookup', code?: string): void
  (e: 'cancel-order', orderId: string): void
  (e: 'open-panel', panelId: string, params?: Record<string, unknown>): void
  (e: 'open-ai'): void
  (e: 'plan-request'): void
  (e: 'quote-loaded', quote: QuoteView | null): void
}>()

const accountStore = useAccountStore()
const securityStore = useSecurityStore()
const ticketRef = ref<InstanceType<typeof OrderTicketCore> | null>(null)

const activeSymbol = computed(() => props.selected?.symbol || props.manualSymbol)
const activeSide = computed<'buy' | 'sell'>(() =>
  props.selected ? (props.selected.side === 'sell' ? 'sell' : 'buy') : props.manualSide,
)

/* ---------- 定向收窄 WS compactDepth 实时五档流 ---------- */
const wsDepth = ref<{ symbol: string; depth: CompactDepth } | null>(null)
let unsubMarket: (() => void) | null = null
let unsubPush: (() => void) | null = null

function parseCompactLevels(pairs: [number, number][] | undefined): DepthLevel[] {
  if (!Array.isArray(pairs)) return []
  return pairs
    .filter((item) => Array.isArray(item) && item.length >= 2)
    .map(([px, vol]) => ({
      price: typeof px === 'number' && Number.isFinite(px) && px > 0 ? px : null,
      volume: typeof vol === 'number' && Number.isFinite(vol) && vol >= 0 ? vol : null,
    }))
    .filter((l) => l.price != null)
}

function handleWsMarketPush(msg: WsPushMessage) {
  if (msg.topic !== 'market' || !msg.data || typeof msg.data !== 'object') return
  const data = msg.data as RawRecord
  const sym = String(pick<string>(data, 'symbol', 'code') ?? '').trim().toUpperCase()
  const active = activeSymbol.value.trim().toUpperCase()
  if (!active || (sym && sym !== active)) return
  const rawDepth = (data.depth ?? data.compactDepth ?? data.compact_depth) as CompactDepth | undefined
  if (!rawDepth || typeof rawDepth !== 'object') return
  if (!Array.isArray(rawDepth.bids) && !Array.isArray(rawDepth.asks)) return
  wsDepth.value = { symbol: active, depth: rawDepth }
}

function bindDepthSubscription() {
  unsubMarket?.()
  unsubMarket = null
  const code = activeSymbol.value.trim().toUpperCase()
  if (!code) return
  unsubMarket = subscribe('market', { symbol: code })
}

watch(
  activeSymbol,
  () => {
    wsDepth.value = null
    bindDepthSubscription()
  },
  { immediate: true },
)

const matchedQuote = computed<QuoteView | null>(() => {
  const sym = activeSymbol.value.trim().toUpperCase()
  if (!sym || !props.manualQuote?.found) return null
  return props.manualQuote.symbol.toUpperCase() === sym ? props.manualQuote : null
})

const activeWsDepth = computed<CompactDepth | null>(() => {
  const sym = activeSymbol.value.trim().toUpperCase()
  if (!sym || !wsDepth.value || wsDepth.value.symbol !== sym) return null
  return wsDepth.value.depth
})

const depthAsks = computed<DepthLevel[]>(() => {
  const live = activeWsDepth.value
  if (live && (live.asks?.length || live.bids?.length)) {
    return parseCompactLevels(live.asks)
  }
  return (matchedQuote.value?.ask ?? []).map((l) => ({
    price: l.price > 0 ? l.price : null,
    volume: l.volume >= 0 ? l.volume : null,
  }))
})

const depthBids = computed<DepthLevel[]>(() => {
  const live = activeWsDepth.value
  if (live && (live.asks?.length || live.bids?.length)) {
    return parseCompactLevels(live.bids)
  }
  return (matchedQuote.value?.bid ?? []).map((l) => ({
    price: l.price > 0 ? l.price : null,
    volume: l.volume >= 0 ? l.volume : null,
  }))
})

/** 将实时 WS compactDepth 合并进传给 OrderTicketCore 的行情，确保笼子/对手价始终同步。 */
const mergedTicketQuote = computed<QuoteView | null>(() => {
  const base = matchedQuote.value
  const live = activeWsDepth.value
  if (!base) return null
  if (!live) return base
  const ask: QuoteLevel[] = live.asks?.length
    ? parseCompactLevels(live.asks).map((l) => ({ price: l.price ?? 0, volume: l.volume ?? 0 }))
    : base.ask
  const bid: QuoteLevel[] = live.bids?.length
    ? parseCompactLevels(live.bids).map((l) => ({ price: l.price ?? 0, volume: l.volume ?? 0 }))
    : base.bid
  return {
    ...base,
    ask,
    bid,
    limitUp: live.limit_up != null && live.limit_up > 0 ? live.limit_up : base.limitUp,
    limitDown: live.limit_down != null && live.limit_down > 0 ? live.limit_down : base.limitDown,
  }
})

const currentAnchorPrice = computed<number | null>(() => {
  // 只认真实成交价。以前没持仓时拿信号的计划入场价顶替，会把 10 元的计划价当成现价显示并算价格笼子。
  if (matchedQuote.value && matchedQuote.value.last > 0) return matchedQuote.value.last
  const held = props.selectedPosition?.lastPrice
  return held != null && held > 0 ? held : null
})

const preClosePrice = computed<number | null>(() => {
  const pc = matchedQuote.value?.prevClose
  return pc != null && Number.isFinite(pc) && pc > 0 ? pc : null
})

const circMv = computed<number | null>(() => {
  if (matchedQuote.value && matchedQuote.value.circMv > 0) return matchedQuote.value.circMv
  const sec = activeSymbol.value ? securityStore.get(activeSymbol.value) : null
  return sec?.circMv != null && sec.circMv > 0 ? sec.circMv : null
})

const dayTurnover = computed<number | null>(() => {
  return matchedQuote.value && matchedQuote.value.amount > 0 ? matchedQuote.value.amount : null
})

/* ---------- 板块价格笼子边界（与 backend/pkg/ashare/cage.go 同口径） ---------- */
const cageBounds = computed<{ up: number | null; down: number | null }>(() => {
  const sym = activeSymbol.value.trim()
  if (!sym) return { up: null, down: null }
  const ask1 = depthAsks.value[0]?.price ?? null
  const bid1 = depthBids.value[0]?.price ?? null
  const last = currentAnchorPrice.value
  const prevClose = preClosePrice.value
  const buyCage = calcPriceCage({ symbol: sym, side: 'buy', ask1, bid1, last, prevClose, now: props.nowTick })
  const sellCage = calcPriceCage({ symbol: sym, side: 'sell', ask1, bid1, last, prevClose, now: props.nowTick })
  return {
    up: buyCage.active ? buyCage.upper : null,
    down: sellCage.active ? sellCage.lower : null,
  }
})

/** 涨跌停封死态判定（供封单情报与风控上下文参考，常态 0px 占位）。 */
const limitSealState = computed<{ atLimitUp: boolean; atLimitDown: boolean }>(() => {
  const bounds = limitPrices(preClosePrice.value, activeSymbol.value)
  if (!bounds) return { atLimitUp: false, atLimitDown: false }
  const eps = 1e-6
  const ask1 = depthAsks.value[0]
  const bid1 = depthBids.value[0]
  const ask1Empty = !ask1 || ask1.price == null || (ask1.volume != null && ask1.volume <= 0)
  const bid1Empty = !bid1 || bid1.price == null || (bid1.volume != null && bid1.volume <= 0)
  return {
    atLimitUp: bid1?.price != null && Math.abs(bid1.price - bounds.up) <= eps && ask1Empty,
    atLimitDown: ask1?.price != null && Math.abs(ask1.price - bounds.down) <= eps && bid1Empty,
  }
})

const signalContext = computed<SignalDraftContext | null>(() => {
  const t = props.selected
  if (!t) return null
  return {
    signalId: t.id,
    strategyVersionId: t.strategyVersionId,
    book: t.book.toLowerCase() === 'live' ? 'LIVE' : 'SIM',
    symbol: t.symbol.toUpperCase(),
    side: t.side === 'sell' ? 'sell' : 'buy',
    validUntil: t.validUntil,
  }
})

/* ---------- 己方在途挂单徽标（保留 SUBMITTED / cancelling 非终态语义） ---------- */
const symbolActiveOrders = computed<DepthActiveOrder[]>(() => {
  const sym = activeSymbol.value.toUpperCase()
  return props.activeOrders
    .filter(
      (o) =>
        o.symbol.toUpperCase() === sym &&
        (canCancelOrder(o.status) || isNonTerminalOrderStatus(o.status)) &&
        o.price != null &&
        o.price > 0,
    )
    .map((o) => ({
      id: o.id,
      side: o.side === 'sell' ? 'sell' : 'buy',
      price: o.price!,
      qty: o.volume != null && o.filled != null ? Math.max(0, o.volume - o.filled) : o.volume,
      status: o.status,
    }))
})

function onDepthPickPrice(px: number, side: 'buy' | 'sell') {
  if (!props.selected) emit('update:manualSide', side)
  ticketRef.value?.prefill({
    symbol: activeSymbol.value,
    side: props.selected ? activeSide.value : side,
    price: px,
    preserveSignal: Boolean(props.selected),
  })
}

function onDepthCancelOrder(ord: DepthActiveOrder) {
  if (!isLive() || isCancellingOrderStatus(ord.status)) return
  emit('cancel-order', ord.id)
}

function syncSelectedToTicket() {
  const t = props.selected
  if (!t || typeof ticketRef.value?.prefill !== 'function') return
  const p = props.selectedPosition?.lastPrice ?? t.entry ?? t.entryLow
  ticketRef.value.prefill({
    symbol: t.symbol,
    side: t.side === 'sell' ? 'sell' : 'buy',
    price: p ?? '',
    signalContext: signalContext.value,
  })
}

watch(
  () => props.selected?.id,
  () => syncSelectedToTicket(),
  { flush: 'post' },
)

onMounted(() => {
  unsubPush = onPush(handleWsMarketPush)
  syncSelectedToTicket()
})

onBeforeUnmount(() => {
  unsubMarket?.()
  unsubMarket = null
  unsubPush?.()
  unsubPush = null
})

function prefill(patch: OrderPrefillPatch) {
  if (typeof ticketRef.value?.prefill !== 'function') return
  const enriched: OrderPrefillPatch = { ...patch }
  // 修复同标的 prefill-sell 未带价格时（如急跌诊断/尾盘减半试算），自动补齐持仓现价或盘口现价
  if (enriched.price === undefined && enriched.symbol) {
    const code = enriched.symbol.trim().toUpperCase()
    const pos = accountStore.positions.find((p) => p.symbol.toUpperCase() === code)
    if (pos?.lastPrice != null && pos.lastPrice > 0) {
      enriched.price = pos.lastPrice
    } else if (props.manualQuote?.found && props.manualQuote.symbol.toUpperCase() === code && props.manualQuote.last > 0) {
      enriched.price = props.manualQuote.last
    }
  }
  ticketRef.value.prefill(enriched)
}

function triggerManualTrial() {
  return ticketRef.value?.triggerManualTrial?.()
}

defineExpose({ prefill, triggerManualTrial })
</script>

<template>
  <aside
    class="cabin-shell"
    :class="[book === 'LIVE' ? 'is-live' : 'is-sim', { 'is-session-focus': focused }]"
    :data-limit-up="limitSealState.atLimitUp ? 'true' : 'false'"
    :data-limit-down="limitSealState.atLimitDown ? 'true' : 'false'"
    aria-label="随行决策与执行舱"
  >
    <!-- 顶部标的头：选中信号 vs 任意标的快查 -->
    <template v-if="selected">
      <header class="cabin-head">
        <div class="cabin-head__left">
          <div class="cabin-title-row">
            <SymbolName :code="selected.symbol" mode="inline" />
            <span class="side-pill" :class="selected.side === 'buy' ? 'up' : 'down'">
              {{ sideLabel(selected.side) }}
            </span>
            <span class="book-pill mono" :class="book === 'LIVE' ? 'is-live' : 'is-sim'">
              {{ book }}
            </span>
          </div>
          <div class="cabin-meta mono">
            <span>{{ strategyLabel(selected.strategy) }}</span>
            <span>·</span>
            <span>{{ laneRemainText(selected.validUntil, nowTick) }}</span>
          </div>
        </div>
        <div class="cabin-head__right">
          <div class="hero-price mono">
            {{ currentAnchorPrice != null ? price(currentAnchorPrice, selected.symbol) : '—' }}
          </div>
          <div class="score-sub mono">
            {{ selected.degraded ? `规则 ${selected.ruleScore ?? '—'}` : `四维 ${selected.score ?? '—'}` }}
          </div>
        </div>
      </header>

      <NtPriceRuler
        compact
        :entry-low="selected.entryLow"
        :entry-high="selected.entryHigh"
        :entry="selected.entry"
        :current-price="currentAnchorPrice"
        :stop="selected.stop"
        :take="selected.take"
        :atr="selected.atr"
        :side="selected.side"
      />
    </template>

    <template v-else>
      <header class="cabin-head">
        <div class="cabin-head__left">
          <div class="cabin-title-row">
            <SymbolName v-if="manualSymbol" :code="manualSymbol" mode="inline" />
            <span v-else>{{ manualQuoteBusy ? '查询中' : '待选证券' }}</span>
            <span class="side-pill" :class="manualSide === 'buy' ? 'up' : 'down'">
              快查 · {{ sideLabel(manualSide) }}
            </span>
            <span class="book-pill mono" :class="book === 'LIVE' ? 'is-live' : 'is-sim'">
              {{ book }}
            </span>
          </div>
          <form class="quick-lookup" @submit.prevent="emit('lookup')">
            <input
              :value="manualCodeInput"
              type="text"
              class="quick-lookup__in mono"
              aria-label="证券代码"
              :aria-invalid="Boolean(lookupError)"
              placeholder="输入代码如 600519"
              @input="emit('update:manualCodeInput', ($event.target as HTMLInputElement).value)"
            />
            <NtButton type="submit" size="sm" :loading="manualQuoteBusy">查行情</NtButton>
          </form>
        </div>

        <div class="cabin-head__right">
          <div class="hero-price mono" :class="matchedQuote ? pnlClass(matchedQuote.pctChg) : ''">
            {{ matchedQuote && matchedQuote.last > 0 ? price(matchedQuote.last, manualSymbol) : '—' }}
          </div>
          <div class="score-sub mono" :class="matchedQuote ? pnlClass(matchedQuote.pctChg) : ''">
            <template v-if="matchedQuote && matchedQuote.prevClose > 0">
              {{ matchedQuote.pctChg > 0 ? '+' : '' }}{{ ppText(matchedQuote.pctChg, 2) }}
            </template>
            <template v-else>无实时盘口</template>
          </div>
        </div>
      </header>

      <div v-if="lookupError" class="lookup-error" role="alert">{{ lookupError }}</div>
      <div v-if="matchedQuote" class="quote-mini mono">
        <span>涨停 <em class="up">{{ matchedQuote.limitUp > 0 ? price(matchedQuote.limitUp, manualSymbol) : '—' }}</em></span>
        <span>跌停 <em class="down">{{ matchedQuote.limitDown > 0 ? price(matchedQuote.limitDown, manualSymbol) : '—' }}</em></span>
        <span>换手 {{ matchedQuote.turnoverRate > 0 ? `${matchedQuote.turnoverRate.toFixed(2)}%` : '—' }}</span>
        <span>量比 {{ matchedQuote.volumeRatio != null ? matchedQuote.volumeRatio.toFixed(2) : '—' }}</span>
      </div>

      <div class="manual-controls">
        <div class="side-toggle" role="group" aria-label="买卖方向">
          <button
            type="button"
            class="side-btn"
            :class="{ active: manualSide === 'buy', up: manualSide === 'buy' }"
            @click="emit('update:manualSide', 'buy')"
          >
            买入
          </button>
          <button
            type="button"
            class="side-btn"
            :class="{ active: manualSide === 'sell', down: manualSide === 'sell' }"
            @click="emit('update:manualSide', 'sell')"
          >
            卖出
          </button>
        </div>
        <div class="quick-links">
          <button type="button" class="nd-link" :disabled="!activeSymbol" @click="emit('open-panel', 'market', { symbol: activeSymbol })">K线</button>
          <button type="button" class="nd-link nd-link--ai" @click="emit('open-ai')">✦智脑</button>
        </div>
      </div>
    </template>

    <!-- 实时五档盘口（WS compactDepth 增量推送 + 0px 上下文封单情报条 + 价格笼子分割线 + 己方挂单徽标） -->
    <div class="depth-strip">
      <NtDepthBoard
        compact
        :asks="depthAsks"
        :bids="depthBids"
        :last-price="currentAnchorPrice"
        :symbol="activeSymbol"
        :pre-close="preClosePrice"
        :circ-mv="circMv"
        :day-turnover="dayTurnover"
        :cage-up="cageBounds.up"
        :cage-down="cageBounds.down"
        :active-orders="symbolActiveOrders"
        depth-mode="cumulative"
        shared-scale
        side-labels
        pickable
        @pick-price="onDepthPickPrice"
        @cancel-order="onDepthCancelOrder"
      />
    </div>

    <NtRiskGateStrip compact :gates="riskGates" @inspect="(p) => emit('open-panel', p)" />

    <!-- 唯一委托单内核（mode="dock"，700px 首屏预算内 ② 确认下单免滚直达） -->
    <div class="exec-dock-box">
      <OrderTicketCore
        ref="ticketRef"
        mode="dock"
        :book="book"
        :symbol="activeSymbol"
        :side="activeSide"
        :external-quote="mergedTicketQuote"
        :external-block="!activeSymbol ? (lookupError || '请先查询证券行情') : ''"
        :signal-stop="selected?.stop ?? null"
        :signal-position-pct="selected?.risk.requestedPct ?? null"
        :signal-context="signalContext"
        :show-plan-action="Boolean(selected)"
        :plan-busy="planBusy"
        @plan-request="emit('plan-request')"
        @quote-loaded="(q) => emit('quote-loaded', q)"
      />
    </div>
  </aside>
</template>

<style scoped>
.cabin-shell {
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: 6px 8px;
  border-top: 2px solid transparent;
}

.cabin-shell.is-live {
  border-top-color: var(--nt-danger);
}

.lookup-error {
  color: var(--nt-danger);
  font-size: var(--nt-fs-caption);
}

.cabin-shell.is-sim {
  border-top-color: var(--nt-warn);
}

.cabin-shell.is-session-focus {
  box-shadow: inset 3px 0 0 var(--nt-accent);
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

.cabin-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 8px;
}

.cabin-head__left {
  flex: 1 1 auto;
  display: grid;
  gap: 3px;
  min-width: 0;
}

.cabin-title-row {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
  font-size: var(--nt-fs-panel);
  font-weight: 600;
  color: var(--nt-text-1);
}

.side-pill,
.book-pill {
  flex: none;
  display: inline-flex;
  align-items: center;
  height: 18px;
  padding: 0 6px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-2);
  color: var(--nt-text-2);
  font-size: var(--nt-fs-micro);
  font-weight: 600;
}

.side-pill.up {
  color: var(--nt-up);
  background: var(--nt-up-soft);
}

.side-pill.down {
  color: var(--nt-down);
  background: var(--nt-down-soft);
}

.book-pill.is-live {
  color: var(--nt-danger);
  background: var(--nt-danger-soft);
}

.book-pill.is-sim {
  color: var(--nt-warn);
  background: var(--nt-warn-soft);
}

.cabin-meta {
  display: flex;
  flex-wrap: nowrap;
  gap: 6px;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.cabin-head__right {
  flex: none;
  text-align: right;
}

.hero-price {
  font-family: var(--nt-font-display, var(--nt-font-sans));
  font-variant-numeric: tabular-nums;
  font-size: var(--nt-fs-num-lg);
  line-height: 20px;
  font-weight: 600;
  letter-spacing: -0.02em;
  color: var(--nt-text-0);
}

.hero-price.up {
  color: var(--nt-up);
}

.hero-price.down {
  color: var(--nt-down);
}

.score-sub {
  margin-top: 1px;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.quick-lookup {
  display: flex;
  align-items: center;
  gap: 4px;
}

.quick-lookup__in {
  flex: 1 1 auto;
  width: 0;
  min-width: 88px;
  max-width: 148px;
  height: 24px;
  padding: 0 8px;
  border: 0;
  border-radius: var(--nt-radius-m);
  background: var(--nt-bg-0);
  box-shadow: inset 0 0 0 1px var(--nt-border-1);
  color: var(--nt-text-1);
  font-size: var(--nt-fs-micro);
  outline: none;
}

.quick-lookup__in:focus,
.quick-lookup__in:focus-visible {
  box-shadow:
    inset 0 0 0 1px var(--nt-accent),
    0 0 0 2px var(--nt-focus-ring);
}

.quote-mini {
  display: grid;
  grid-template-columns: repeat(4, auto);
  justify-content: space-between;
  gap: 4px 6px;
  padding: 2px 6px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-0);
  font-size: var(--nt-fs-micro);
  line-height: 1.25;
  color: var(--nt-text-3);
}

.quote-mini em {
  font-style: normal;
}

.manual-controls {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}

.side-toggle {
  display: flex;
  gap: 2px;
  padding: 2px;
  border-radius: var(--nt-radius-m);
  background: var(--nt-bg-0);
  box-shadow: inset 0 0 0 1px var(--nt-border-0);
}

.side-btn {
  height: 20px;
  padding: 0 10px;
  border: 0;
  border-radius: var(--nt-radius-s);
  background: none;
  color: var(--nt-text-3);
  font: inherit;
  font-size: var(--nt-fs-micro);
  font-weight: 600;
  cursor: pointer;
}

.side-btn.active {
  background: var(--nt-bg-2);
  color: var(--nt-text-1);
}

.side-btn.active.up {
  color: var(--nt-on-up);
  background: var(--nt-up);
}

.side-btn.active.down {
  color: var(--nt-on-down);
  background: var(--nt-down);
}

.side-btn:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.quick-links {
  display: inline-flex;
  align-items: center;
  gap: 10px;
}

.depth-strip {
  padding-top: 2px;
  border-top: 1px solid var(--nt-border-0);
}

.exec-dock-box {
  padding-top: 3px;
  border-top: 1px solid var(--nt-border-0);
}
</style>
