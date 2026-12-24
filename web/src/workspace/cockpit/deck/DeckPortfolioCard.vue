<script setup lang="ts">
/**
 * 作战航道 · 右侧随行风险预算与账本卡（持仓 / 委托 / 成交）。
 * 单行 36px 紧凑页签栏，支持点击持仓一键预填卖单、在途委托一键撤单及持仓监管风险透视。
 */
import type { Fill, Order } from '@/api/trade'
import NtRiskBudget from '@/display/NtRiskBudget.vue'
import SymbolName from '@/display/SymbolName.vue'
import NtButton from '@/ui/NtButton.vue'
import { canCancelOrder, clock, orderStatusLabel, pnlClass, price, ratioPct, sideLabel, signed } from '@/utils/format'
import type { BudgetRow, HoldingRow } from '@/view/deck-pulse'
import { isCancellingOrderStatus } from '@/view/trade-draft'
import DeckHoldingRisk from '@/workspace/cockpit/DeckHoldingRisk.vue'
import { isLive } from '@/ws/hub'

defineProps<{
  book: string
  cash: number | null
  portTab: 'positions' | 'orders' | 'fills'
  budgetRows: BudgetRow[]
  limitsReady: boolean
  holdingSymbols: string[]
  holdingRows: HoldingRow[]
  todayQtyOf: Map<string, number>
  orders: Order[]
  fills: Fill[]
  isViewer: boolean
  cancelBusyId: string
}>()

const emit = defineEmits<{
  (e: 'update:portTab', tab: 'positions' | 'orders' | 'fills'): void
  (e: 'pick-holding', symbol: string): void
  (e: 'cancel-order', orderId: string): void
  (e: 'open-f10', symbol: string): void
  (e: 'open-trade'): void
  (e: 'open-autopilot'): void
}>()
</script>

<template>
  <div class="port-wrap">
    <section class="cabin-shell" aria-label="风险预算">
      <NtRiskBudget :rows="budgetRows" :ready="limitsReady" @more="emit('open-autopilot')" />
    </section>

    <section class="cabin-shell port-card" aria-label="随行持仓与当日委托">
      <header class="port-head">
        <div class="port-tabs" role="tablist" aria-label="随行账本">
          <button
            type="button"
            role="tab"
            class="chip"
            :class="{ active: portTab === 'positions' }"
            :aria-selected="portTab === 'positions'"
            @click="emit('update:portTab', 'positions')"
          >
            持仓 ({{ holdingRows.length }})
          </button>
          <button
            type="button"
            role="tab"
            class="chip"
            :class="{ active: portTab === 'orders' }"
            :aria-selected="portTab === 'orders'"
            @click="emit('update:portTab', 'orders')"
          >
            委托 ({{ orders.length }})
          </button>
          <button
            type="button"
            role="tab"
            class="chip"
            :class="{ active: portTab === 'fills' }"
            :aria-selected="portTab === 'fills'"
            @click="emit('update:portTab', 'fills')"
          >
            成交 ({{ fills.length }})
          </button>
        </div>
        <div class="port-head__right">
          <DeckHoldingRisk :symbols="holdingSymbols" @open="(s) => emit('open-f10', s)" />
          <button type="button" class="nd-link" @click="emit('open-trade')">完整账本 →</button>
        </div>
      </header>

      <template v-if="portTab === 'positions'">
        <div v-if="holdingRows.length" class="port-list">
          <div
            v-for="pos in holdingRows.slice(0, 6)"
            :key="pos.symbol"
            class="port-row click-row"
            :class="{ 'is-stop-hit': pos.stopHit }"
            role="button"
            tabindex="0"
            @click="emit('pick-holding', pos.symbol)"
            @keydown.enter.prevent="emit('pick-holding', pos.symbol)"
            @keydown.space.prevent="emit('pick-holding', pos.symbol)"
          >
            <div class="port-row__l">
              <SymbolName :code="pos.symbol" mode="inline" />
              <span class="mono port-sub">
                持 {{ pos.quantity ?? '—' }}
                <template v-if="todayQtyOf.get(pos.symbol)">
                  （今 {{ todayQtyOf.get(pos.symbol) }} / 昨 {{ (pos.quantity ?? 0) - (todayQtyOf.get(pos.symbol) ?? 0) }}）
                </template>
                / 可卖 {{ pos.available ?? '—' }} · 成本 {{ price(pos.avgCost, pos.symbol) }}
              </span>
              <span v-if="pos.stop != null || pos.take != null" class="mono port-sub">
                <template v-if="pos.stopHit">
                  <span class="port-stop">已破止损 {{ price(pos.stop, pos.symbol) }}</span>
                </template>
                <template v-else>
                  止损 {{ price(pos.stop, pos.symbol) }}
                  <span v-if="pos.toStop != null" class="t3">（{{ ratioPct(pos.toStop, 1) }}）</span>
                </template>
                · 止盈 {{ price(pos.take, pos.symbol) }}
                <span v-if="pos.toTake != null" class="t3">（+{{ ratioPct(pos.toTake, 1) }}）</span>
              </span>
            </div>
            <div class="port-row__r mono">
              <strong>{{ price(pos.lastPrice, pos.symbol) }}</strong>
              <span class="port-sub" :class="pnlClass(pos.pnl)">
                {{ signed(pos.pnl) }} · {{ pos.pnlPct != null && pos.pnlPct > 0 ? '+' : '' }}{{ ratioPct(pos.pnlPct, 1) }}
              </span>
            </div>
          </div>
        </div>
        <p v-else class="port-empty">
          当前 {{ book }} 账本空仓（可用资金 {{ cash != null ? `${(cash / 10000).toFixed(2)} 万` : '—' }}）。
        </p>
      </template>

      <template v-else-if="portTab === 'orders'">
        <div v-if="orders.length" class="port-list">
          <div v-for="o in orders.slice(0, 5)" :key="o.id" class="port-row">
            <div class="port-row__l">
              <div class="port-row__top">
                <SymbolName :code="o.symbol" mode="inline" />
                <span :class="o.side === 'buy' ? 'up' : 'down'">{{ sideLabel(o.side) }}</span>
              </div>
              <span class="mono port-sub">{{ price(o.price, o.symbol) }} × {{ o.volume ?? '—' }} · {{ orderStatusLabel(o.status) }}</span>
            </div>
            <div class="port-row__r">
              <span v-if="isCancellingOrderStatus(o.status)" class="mono port-sub">撤单中…</span>
              <NtButton
                v-else-if="!isViewer && canCancelOrder(o.status)"
                size="sm"
                variant="quiet"
                :loading="cancelBusyId === o.id"
                :disabled="!isLive()"
                :title="!isLive() ? '实时链路断开，暂禁撤单' : '撤单'"
                @click="emit('cancel-order', o.id)"
              >
                撤单
              </NtButton>
              <span v-else class="mono port-sub">{{ o.filled ?? '—' }} 成交</span>
            </div>
          </div>
        </div>
        <p v-else class="port-empty">当前 {{ book }} 账本暂无委托记录。</p>
      </template>

      <template v-else>
        <div v-if="fills.length" class="port-list">
          <div v-for="f in fills.slice(0, 5)" :key="f.id + f.time" class="port-row">
            <div class="port-row__l">
              <SymbolName :code="f.symbol" mode="inline" />
              <span class="mono port-sub">{{ clock(f.time) || '—' }}</span>
            </div>
            <div class="port-row__r mono">
              <strong :class="f.side === 'buy' ? 'up' : 'down'">{{ sideLabel(f.side) }} {{ price(f.price, f.symbol) }}</strong>
              <span class="port-sub">{{ f.qty ?? '—' }} 股</span>
            </div>
          </div>
        </div>
        <p v-else class="port-empty">今日暂无成交回报。</p>
      </template>
    </section>
  </div>
</template>

<style scoped>
.port-wrap {
  display: flex;
  flex-direction: column;
}

.cabin-shell {
  display: flex;
  flex-direction: column;
  gap: 12px;
  padding: 14px var(--nt-gutter, 20px);
  border-top: 1px solid var(--nt-border-1);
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

.t3 {
  color: var(--nt-text-3);
}

.port-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  min-height: 32px;
  flex-wrap: nowrap;
}

.port-head__right {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex-shrink: 0;
  white-space: nowrap;
}

.port-tabs {
  display: flex;
  gap: 2px;
  padding: 2px;
  border-radius: var(--nt-radius-m);
  background: var(--nt-bg-0);
  box-shadow: inset 0 0 0 1px var(--nt-border-0);
}

.chip {
  height: 24px;
  padding: 0 8px;
  border: 0;
  border-radius: var(--nt-radius-s);
  background: none;
  color: var(--nt-text-3);
  font: inherit;
  font-size: var(--nt-fs-caption);
  white-space: nowrap;
  cursor: pointer;
}

.chip:hover {
  color: var(--nt-text-1);
}

.chip.active {
  background: var(--nt-bg-2);
  color: var(--nt-text-1);
}

.chip:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 1px;
}

.port-list {
  display: grid;
  margin: 0 -8px;
}

.port-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  min-height: 44px;
  padding: 4px 8px;
  border-radius: var(--nt-radius-s);
}

.port-row + .port-row {
  box-shadow: inset 0 1px 0 var(--nt-border-0);
}

.port-row.click-row {
  cursor: pointer;
}

.port-row.click-row:hover {
  background: var(--nt-bg-2);
}

.port-row.click-row:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: -2px;
}

.port-row__l {
  display: grid;
  min-width: 0;
}

.port-row__top {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: var(--nt-fs-body);
}

.port-row__r {
  flex: none;
  display: grid;
  justify-items: end;
  font-size: var(--nt-fs-body);
}

.port-row__r strong {
  font-weight: 500;
  color: var(--nt-text-1);
}

.port-sub {
  font-size: var(--nt-fs-micro);
  line-height: 16px;
  color: var(--nt-text-3);
}

.port-stop {
  color: var(--nt-danger);
}

.port-row.is-stop-hit {
  box-shadow: inset 2px 0 0 var(--nt-danger);
}

.port-empty {
  margin: 0;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}
</style>
