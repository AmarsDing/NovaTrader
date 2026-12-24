<script setup lang="ts">
/**
 * 作战航道 · 右侧随行执行舱（DeckExecutionDock · 曜石 Obsidian）：
 * - 统一承载选中信号票或任意标的快查头；
 * - 集成升级版 <NtDepthBoard>（五档盘口 + 委比委差条 + 盘口行内己方挂单徽标一键撤单 + 点价预填）；
 * - 规则定价 R 倍数标尺（NtPriceRuler）+ 5 道风控闸门灯（NtRiskGateStrip）；
 * - 底部收敛至唯一 <OrderTicketCore mode="dock">（支持全报单类型、↑/↓ 跳动、快捷价、M08 两段试算确认）。
 */
import { computed, onMounted, ref, watch } from 'vue'
import type { QuoteView } from '@/api/market'
import type { Order, Position } from '@/api/trade'
import NtPriceRuler from '@/display/NtPriceRuler.vue'
import NtRiskGateStrip, { type RiskGateLamp } from '@/display/NtRiskGateStrip.vue'
import SymbolName from '@/display/SymbolName.vue'
import NtButton from '@/ui/NtButton.vue'
import { canCancelOrder, pnlClass, ppText, price, sideLabel, strategyLabel } from '@/utils/format'
import { laneRemainText, type DeskTicket } from '@/view/decision-desk'
import type { SignalDraftContext } from '@/view/trade-draft'
import NtDepthBoard, { type DepthActiveOrder, type DepthLevel } from '@/viz/NtDepthBoard.vue'
import OrderTicketCore, { type OrderPrefillPatch } from '@/widgets/OrderTicketCore.vue'

const props = defineProps<{
  selected: DeskTicket | null
  selectedPosition: Position | null
  book: 'SIM' | 'LIVE'
  manualCodeInput: string
  manualSymbol: string
  manualSide: 'buy' | 'sell'
  manualQuote: QuoteView | null
  manualQuoteBusy: boolean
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

const ticketRef = ref<InstanceType<typeof OrderTicketCore> | null>(null)

const activeSymbol = computed(() => props.selected?.symbol || props.manualSymbol)
const activeSide = computed<'buy' | 'sell'>(() =>
  props.selected ? (props.selected.side === 'sell' ? 'sell' : 'buy') : props.manualSide,
)

const currentAnchorPrice = computed<number | null>(() => {
  if (props.selected) {
    if (props.selectedPosition?.lastPrice != null) return props.selectedPosition.lastPrice
    return props.selected.entry ?? props.selected.entryLow ?? null
  }
  if (props.manualQuote?.found && props.manualQuote.last > 0) return props.manualQuote.last
  return null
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

/* ---------- 升级版五档盘口映射（真实五档 + 己方在途挂单徽标） ---------- */

const depthAsks = computed<DepthLevel[]>(() =>
  (props.manualQuote?.found && props.manualQuote.symbol.toUpperCase() === activeSymbol.value.toUpperCase()
    ? props.manualQuote.ask
    : []
  ).map((l) => ({ price: l.price > 0 ? l.price : null, volume: l.volume >= 0 ? l.volume : null })),
)

const depthBids = computed<DepthLevel[]>(() =>
  (props.manualQuote?.found && props.manualQuote.symbol.toUpperCase() === activeSymbol.value.toUpperCase()
    ? props.manualQuote.bid
    : []
  ).map((l) => ({ price: l.price > 0 ? l.price : null, volume: l.volume >= 0 ? l.volume : null })),
)

const symbolActiveOrders = computed<DepthActiveOrder[]>(() => {
  const sym = activeSymbol.value.toUpperCase()
  return props.activeOrders
    .filter((o) => o.symbol.toUpperCase() === sym && canCancelOrder(o.status) && o.price != null && o.price > 0)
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
  emit('cancel-order', ord.id)
}

function syncSelectedToTicket() {
  const t = props.selected
  if (!t || typeof ticketRef.value?.prefill !== 'function') return
  const p = currentAnchorPrice.value ?? t.entry ?? t.entryLow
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
  syncSelectedToTicket()
})

function prefill(patch: OrderPrefillPatch) {
  if (typeof ticketRef.value?.prefill === 'function') {
    ticketRef.value.prefill(patch)
  }
}

defineExpose({ prefill })
</script>

<template>
  <aside class="cabin-shell" :class="{ 'is-session-focus': focused }" aria-label="随行决策与执行舱">
    <!-- 顶部标的头：选中信号 vs 任意标的快查 -->
    <template v-if="selected">
      <header class="cabin-head">
        <div class="cabin-head__left">
          <div class="cabin-title-row">
            <SymbolName :code="selected.symbol" mode="inline" />
            <span class="side-pill" :class="selected.side === 'buy' ? 'up' : 'down'">
              {{ sideLabel(selected.side) }}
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
        :current-price="selectedPosition?.lastPrice ?? null"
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
            <SymbolName :code="manualSymbol" mode="inline" />
            <span class="side-pill" :class="manualSide === 'buy' ? 'up' : 'down'">
              快查 · {{ sideLabel(manualSide) }}
            </span>
          </div>
          <form class="quick-lookup" @submit.prevent="emit('lookup')">
            <input
              :value="manualCodeInput"
              type="text"
              class="quick-lookup__in mono"
              placeholder="输入代码如 600519"
              @input="emit('update:manualCodeInput', ($event.target as HTMLInputElement).value)"
            />
            <NtButton size="sm" :loading="manualQuoteBusy" @click="emit('lookup')">查行情</NtButton>
          </form>
        </div>

        <div class="cabin-head__right">
          <div class="hero-price mono" :class="manualQuote?.found ? pnlClass(manualQuote.pctChg) : ''">
            {{ manualQuote?.found && manualQuote.last > 0 ? price(manualQuote.last, manualSymbol) : '—' }}
          </div>
          <div class="score-sub mono" :class="manualQuote?.found ? pnlClass(manualQuote.pctChg) : ''">
            <template v-if="manualQuote?.found && manualQuote.prevClose > 0">
              {{ manualQuote.pctChg > 0 ? '+' : '' }}{{ ppText(manualQuote.pctChg, 2) }}
            </template>
            <template v-else>无实时盘口</template>
          </div>
        </div>
      </header>

      <div v-if="manualQuote?.found" class="quote-mini mono">
        <span>涨停 <em class="up">{{ manualQuote.limitUp > 0 ? price(manualQuote.limitUp, manualSymbol) : '—' }}</em></span>
        <span>跌停 <em class="down">{{ manualQuote.limitDown > 0 ? price(manualQuote.limitDown, manualSymbol) : '—' }}</em></span>
        <span>换手 {{ manualQuote.turnoverRate > 0 ? `${manualQuote.turnoverRate.toFixed(2)}%` : '—' }}</span>
        <span>量比 {{ manualQuote.volumeRatio != null ? manualQuote.volumeRatio.toFixed(2) : '—' }}</span>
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
          <button type="button" class="nd-link" @click="emit('open-panel', 'market', { symbol: activeSymbol })">K线</button>
          <button type="button" class="nd-link nd-link--ai" @click="emit('open-ai')">✦智脑</button>
        </div>
      </div>
    </template>

    <!-- 升级版五档盘口（累计深度 + 双侧同尺度 + 己方在途挂单徽标一键撤单 + 点价预填；去外盒免盒套盒） -->
    <div class="depth-strip">
      <NtDepthBoard
        compact
        :asks="depthAsks"
        :bids="depthBids"
        :last-price="currentAnchorPrice"
        :symbol="activeSymbol"
        :pre-close="manualQuote?.prevClose ?? null"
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

    <!-- 唯一委托单内核（mode="dock"） -->
    <div class="exec-dock-box">
      <OrderTicketCore
        ref="ticketRef"
        mode="dock"
        :book="book"
        :symbol="activeSymbol"
        :side="activeSide"
        :external-quote="manualQuote"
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
  gap: 10px;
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
  gap: 8px;
  min-width: 0;
  font-size: var(--nt-fs-title);
  font-weight: 600;
  color: var(--nt-text-1);
}

.side-pill {
  flex: none;
  display: inline-flex;
  align-items: center;
  height: 20px;
  padding: 0 8px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-2);
  color: var(--nt-text-2);
  font-size: var(--nt-fs-micro);
  font-weight: 500;
}

.side-pill.up {
  color: var(--nt-up);
  background: var(--nt-up-soft);
}

.side-pill.down {
  color: var(--nt-down);
  background: var(--nt-down-soft);
}

.cabin-meta {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.cabin-head__right {
  flex: none;
  text-align: right;
}

.hero-price {
  font-family: var(--nt-font-display, var(--nt-font-sans));
  font-variant-numeric: tabular-nums;
  font-size: var(--nt-fs-num-lg);
  line-height: 22px;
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
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.quick-lookup {
  display: flex;
  align-items: center;
  gap: 6px;
}

.quick-lookup__in {
  flex: 1 1 auto;
  width: 0;
  min-width: 92px;
  max-width: 152px;
  height: 26px;
  padding: 0 8px;
  border: 0;
  border-radius: var(--nt-radius-m);
  background: var(--nt-bg-0);
  box-shadow: inset 0 0 0 1px var(--nt-border-1);
  color: var(--nt-text-1);
  font-size: var(--nt-fs-caption);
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
  gap: 4px 8px;
  padding: 3px 8px;
  border-radius: var(--nt-radius-m);
  background: var(--nt-bg-0);
  font-size: var(--nt-fs-micro);
  line-height: 1.3;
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
  height: 22px;
  padding: 0 12px;
  border: 0;
  border-radius: var(--nt-radius-s);
  background: none;
  color: var(--nt-text-3);
  font: inherit;
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  cursor: pointer;
}

.side-btn.active {
  background: var(--nt-bg-2);
  color: var(--nt-text-1);
}

.side-btn.active.up {
  color: var(--nt-up);
  background: var(--nt-up-soft);
}

.side-btn.active.down {
  color: var(--nt-down);
  background: var(--nt-down-soft);
}

.side-btn:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.quick-links {
  display: inline-flex;
  align-items: center;
  gap: 12px;
}

.depth-strip {
  padding-top: 3px;
  border-top: 1px solid var(--nt-border-0);
}

.exec-dock-box {
  padding-top: 4px;
  border-top: 1px solid var(--nt-border-0);
}
</style>
