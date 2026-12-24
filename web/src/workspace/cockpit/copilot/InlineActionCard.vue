<script setup lang="ts">
/**
 * 安全动态内联动作卡（严守 AI 安全红线：永不自动提交订单！）：
 * 1. prefill_order_trial【预填风控试算卡】：点击派发预填事件到 <OrderTicketCore> / 下单条并触发 M08 风控试算；
 * 2. set_alert_rule【一键布防告警卡】：预填 M08 告警规则价格阈值（支持打开告警规则面板或人工二次点击写入）；
 * 3. evidence_jump【证据溯源跳板卡】：点击高亮/直达 F10 / 龙虎榜 / 风控链 / 因果图谱。
 */
import { computed, ref } from 'vue'
import { createAlertRule, validateRuleDraft } from '@/api/alert-rules'
import type { SseInlineCard } from '@/api/sse-client'
import { useAuthStore } from '@/stores/auth'
import { useF10Store, type F10Tab } from '@/stores/f10'
import { useSymbolStore } from '@/stores/symbol'
import NtBadge, { type BadgeTone } from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtIcon from '@/ui/NtIcon.vue'
import NtMissing from '@/ui/NtMissing.vue'
import { useToast } from '@/ui/useToast'
import { num, pick, price, type RawRecord } from '@/utils/format'
import { getWorkbench } from '@/workspace/inject'

export interface InlineCardActionReceipt {
  cardId: string
  type: string
  target: string
  symbol: string
}

const props = defineProps<{
  card: SseInlineCard
}>()

const emit = defineEmits<{
  (e: 'action', receipt: InlineCardActionReceipt): void
}>()

const auth = useAuthStore()
const f10 = useF10Store()
const symbolStore = useSymbolStore()
const toast = useToast()

const armingAlert = ref(false)
const armedAlert = ref(false)
const alertErr = ref('')

const payload = computed<RawRecord>(() => props.card.payload || {})
const cardSymbol = computed(() => props.card.symbol || pick<string>(payload.value, 'symbol') || symbolStore.code || '')

/* ---------- 1. 预填风控试算卡字段 ---------- */
const orderSide = computed<'buy' | 'sell' | 'watch'>(() => {
  const s = (pick<string>(payload.value, 'side') || 'buy').toLowerCase()
  if (s === 'sell') return 'sell'
  if (s === 'watch') return 'watch'
  return 'buy'
})
const entryPrice = computed(() => num(pick(payload.value, 'entry_price', 'entryPrice')))
const stopLoss = computed(() => num(pick(payload.value, 'stop_loss', 'stopLoss')))
const takeProfit = computed(() => num(pick(payload.value, 'take_profit', 'takeProfit')))

const sideLabel = computed(() => (orderSide.value === 'sell' ? '卖出参考' : orderSide.value === 'watch' ? '观察参考' : '买入参考'))
const sideTone = computed<BadgeTone>(() => (orderSide.value === 'sell' ? 'down' : orderSide.value === 'watch' ? 'warn' : 'up'))

/* ---------- 2. 一键布防告警卡字段 ---------- */
const rawAlertCond = computed(() => (pick<string>(payload.value, 'condition') || 'price_below').toLowerCase())
const m08Condition = computed<'above' | 'below' | 'crosses'>(() => {
  if (rawAlertCond.value.includes('above') || rawAlertCond.value.includes('up')) return 'above'
  if (rawAlertCond.value.includes('cross')) return 'crosses'
  return 'below'
})
const alertCondLabel = computed(() =>
  m08Condition.value === 'above' ? '价格上破' : m08Condition.value === 'crosses' ? '价格穿越' : '价格下破',
)
const triggerPrice = computed(() => num(pick(payload.value, 'trigger_price', 'triggerPrice', 'target_price', 'targetPrice')))
const redlineText = computed(() => pick<string>(payload.value, 'redline_text', 'redlineText', 'note') || props.card.subtitle || '')

/* ---------- 3. 证据溯源跳板卡字段 ---------- */
interface EvidenceLinkItem {
  id: string
  label: string
  targetPane: string
  value: string
  source: string
}

const evidenceItems = computed<EvidenceLinkItem[]>(() => {
  const list = Array.isArray(payload.value.items) ? (payload.value.items as RawRecord[]) : []
  return list.map((row) => ({
    id: pick<string>(row, 'id') || '',
    label: pick<string>(row, 'label', 'title') || pick<string>(row, 'id') || '证据',
    targetPane: pick<string>(row, 'target_pane', 'targetPane') || 'kline-desk',
    value: pick<string>(row, 'value') || '',
    source: pick<string>(row, 'source') || '',
  }))
})

const QUICK_JUMP_TARGETS = [
  { key: 'f10', label: 'F10 全景', icon: 'chart' as const },
  { key: 'lhb', label: '龙虎榜', icon: 'signal' as const },
  { key: 'risk-chain', label: '风控链', icon: 'shield' as const },
  { key: 'causal-graph', label: '因果图谱', icon: 'link' as const },
] as const

/* ---------- 动作处理（绝不自动下单） ---------- */

function handlePrefillOrderTrial() {
  const sym = cardSymbol.value
  if (sym) symbolStore.setSymbol(sym, 'ai-copilot')
  const dispatchSide: 'buy' | 'sell' = orderSide.value === 'sell' ? 'sell' : 'buy'
  const detail = {
    symbol: sym,
    side: dispatchSide,
    price: entryPrice.value ?? undefined,
    entryPrice: entryPrice.value,
    stopLoss: stopLoss.value,
    takeProfit: takeProfit.value,
    triggerTrial: true,
    readOnlyPrefill: true,
    autoExecute: false as const,
    source: 'ai-copilot',
  }
  window.dispatchEvent(new CustomEvent('nt:quick-price', { detail }))
  window.dispatchEvent(new CustomEvent('nt:prefill-order-trial', { detail }))
  toast.info('已预填下单试算', `${sym} 仅预填参考位，请核对后由 M08 风控试算放行`)
  emit('action', { cardId: props.card.id, type: props.card.type, target: 'order-ticket-trial', symbol: sym })
}

function handlePrefillAlertRule() {
  const sym = cardSymbol.value
  if (sym) symbolStore.setSymbol(sym, 'ai-copilot')
  const detail = {
    symbol: sym,
    condition: m08Condition.value,
    targetPrice: triggerPrice.value,
    note: redlineText.value,
    autoExecute: false as const,
    source: 'ai-copilot',
  }
  window.dispatchEvent(new CustomEvent('nt:prefill-alert-rule', { detail }))
  getWorkbench()?.openPanel('alert-rules', { prefill: detail })
  toast.info('已预填 M08 告警规则', `${sym} ${alertCondLabel.value} ${triggerPrice.value != null ? price(triggerPrice.value, sym) : '—'}`)
  emit('action', { cardId: props.card.id, type: props.card.type, target: 'alert-rules-prefill', symbol: sym })
}

async function handleDirectArmAlert() {
  if (auth.isViewer() || armingAlert.value || triggerPrice.value === null) return
  const draft = {
    symbol: cardSymbol.value,
    condition: m08Condition.value,
    targetPrice: String(triggerPrice.value),
    note: redlineText.value.slice(0, 120),
  }
  const invalid = validateRuleDraft(draft)
  if (invalid) {
    alertErr.value = invalid
    return
  }
  armingAlert.value = true
  alertErr.value = ''
  try {
    await createAlertRule(draft, auth.operatorName)
    armedAlert.value = true
    toast.success('M08 告警已布防', `${draft.symbol} ${alertCondLabel.value} ${price(triggerPrice.value, draft.symbol)}`)
    emit('action', { cardId: props.card.id, type: props.card.type, target: 'alert-rules-armed', symbol: draft.symbol })
  } catch (err) {
    alertErr.value = err instanceof Error ? err.message : '写入告警规则失败'
  } finally {
    armingAlert.value = false
  }
}

function jumpTarget(target: string, evidenceId = '') {
  const sym = cardSymbol.value
  if (sym) symbolStore.setSymbol(sym, 'ai-copilot')

  const wb = getWorkbench()
  switch (target) {
    case 'f10':
    case 'kline-desk': {
      const tab: F10Tab = target === 'f10' ? 'overview' : 'quote'
      if (sym) f10.openFor(sym, tab)
      break
    }
    case 'lhb':
    case 'capital-flow': {
      if (sym) f10.openFor(sym, 'chips')
      break
    }
    case 'risk-chain': {
      wb?.openPanel('risk-chain', { symbol: sym })
      break
    }
    case 'knowledge-cases': {
      wb?.openPanel('kb-search', { symbol: sym, query: evidenceId })
      break
    }
    case 'causal-graph':
    case 'intel-radar':
    case 'regime-pulse': {
      wb?.openPanel('intel', { symbol: sym, highlight: evidenceId, view: target })
      break
    }
    default: {
      if (sym) f10.openFor(sym, 'quote')
      break
    }
  }

  window.dispatchEvent(
    new CustomEvent('nt:evidence-jump', {
      detail: { target, symbol: sym, evidenceId, source: 'ai-copilot' },
    }),
  )
  emit('action', { cardId: props.card.id, type: props.card.type, target, symbol: sym })
}
</script>

<template>
  <article class="action-card" :class="`action-card--${card.type}`" :aria-label="card.title">
    <!-- 1. 预填风控试算卡 -->
    <template v-if="card.type === 'prefill_order_trial'">
      <header class="card-head">
        <div class="card-head__left">
          <NtIcon name="trade" :size="15" />
          <h4 class="card-title">{{ card.title || '预填风控试算卡' }}</h4>
          <NtBadge :tone="sideTone">{{ sideLabel }}</NtBadge>
        </div>
        <NtBadge tone="neutral">仅预填 · R01-R17</NtBadge>
      </header>

      <div class="level-grid">
        <div class="level-cell">
          <span class="level-cell__label">参考入场</span>
          <strong v-if="entryPrice !== null" class="level-cell__val mono">{{ price(entryPrice, cardSymbol) }}</strong>
          <NtMissing v-else label="—" />
        </div>
        <div class="level-cell">
          <span class="level-cell__label">规则止损</span>
          <strong v-if="stopLoss !== null" class="level-cell__val mono is-down">{{ price(stopLoss, cardSymbol) }}</strong>
          <NtMissing v-else label="—" />
        </div>
        <div class="level-cell">
          <span class="level-cell__label">规则止盈</span>
          <strong v-if="takeProfit !== null" class="level-cell__val mono is-up">{{ price(takeProfit, cardSymbol) }}</strong>
          <NtMissing v-else label="—" />
        </div>
      </div>

      <footer class="card-foot">
        <span class="card-note">点击只预填下单票并触发 M08 试算，绝不自动报单</span>
        <NtButton size="sm" variant="primary" icon="shield" @click="handlePrefillOrderTrial">
          预填风控试算
        </NtButton>
      </footer>
    </template>

    <!-- 2. 一键布防告警卡 -->
    <template v-else-if="card.type === 'set_alert_rule'">
      <header class="card-head">
        <div class="card-head__left">
          <NtIcon name="bell" :size="15" />
          <h4 class="card-title">{{ card.title || '一键布防告警卡' }}</h4>
          <NtBadge tone="warn">{{ alertCondLabel }}</NtBadge>
        </div>
        <span class="card-price mono">
          <template v-if="triggerPrice !== null">{{ price(triggerPrice, cardSymbol) }}</template>
          <NtMissing v-else label="—" />
        </span>
      </header>

      <p v-if="redlineText" class="card-sub">{{ redlineText }}</p>
      <p v-if="alertErr" class="card-err" role="alert">{{ alertErr }}</p>

      <footer class="card-foot">
        <NtBadge v-if="armedAlert" tone="success">已写入 M08</NtBadge>
        <span v-else class="card-note">M08 2s 节拍盯盘触发</span>
        <div class="card-actions">
          <NtButton size="sm" variant="ghost" icon="bell" @click="handlePrefillAlertRule">
            预填告警阈值
          </NtButton>
          <NtButton
            v-if="!auth.isViewer() && triggerPrice !== null && !armedAlert"
            size="sm"
            variant="quiet"
            :loading="armingAlert"
            @click="handleDirectArmAlert"
          >
            确认布防
          </NtButton>
        </div>
      </footer>
    </template>

    <!-- 3. 证据溯源跳板卡 -->
    <template v-else-if="card.type === 'evidence_jump'">
      <header class="card-head">
        <div class="card-head__left">
          <NtIcon name="link" :size="15" />
          <h4 class="card-title">{{ card.title || '证据溯源跳板卡' }}</h4>
        </div>
        <span class="card-sym mono">{{ cardSymbol || '—' }}</span>
      </header>

      <div class="jump-bar" aria-label="快捷溯源视图">
        <button
          v-for="jt in QUICK_JUMP_TARGETS"
          :key="jt.key"
          type="button"
          class="jump-chip"
          @click="jumpTarget(jt.key)"
        >
          <NtIcon :name="jt.icon" :size="13" />
          <span>{{ jt.label }}</span>
        </button>
      </div>

      <div v-if="evidenceItems.length" class="ev-list">
        <button
          v-for="item in evidenceItems"
          :key="item.id || item.label"
          type="button"
          class="ev-row"
          @click="jumpTarget(item.targetPane, item.id)"
        >
          <span class="ev-row__id mono">{{ item.id }}</span>
          <span class="ev-row__label">{{ item.label }}</span>
          <span v-if="item.value || item.source" class="ev-row__val mono">{{ item.value || item.source }}</span>
        </button>
      </div>
    </template>

    <!-- 通用只读兜底 -->
    <template v-else>
      <header class="card-head">
        <div class="card-head__left">
          <NtIcon name="brain" :size="15" />
          <h4 class="card-title">{{ card.title || card.type }}</h4>
        </div>
        <NtBadge tone="ai">只读建议</NtBadge>
      </header>
      <p v-if="card.subtitle" class="card-sub">{{ card.subtitle }}</p>
    </template>
  </article>
</template>

<style scoped>
.action-card {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 10px 12px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-bg);
}

.action-card--prefill_order_trial {
  border-left: 3px solid var(--nt-accent);
}

.action-card--set_alert_rule {
  border-left: 3px solid var(--nt-warn);
}

.action-card--evidence_jump {
  border-left: 3px solid var(--nt-ai);
}

.card-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  min-height: 28px;
  flex-wrap: nowrap;
}

.card-head__left {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
  color: var(--nt-text-1);
}

.card-title {
  margin: 0;
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  line-height: 1.35;
  color: var(--nt-text-1);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.card-price {
  font-size: var(--nt-fs-panel);
  font-weight: 700;
  color: var(--nt-warn);
  flex-shrink: 0;
}

.card-sym {
  font-size: var(--nt-fs-micro);
  color: var(--nt-ai);
  flex-shrink: 0;
}

.level-grid {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 6px;
}

.level-cell {
  display: flex;
  flex-direction: column;
  gap: 2px;
  padding: 6px 8px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-data-inset);
  border: 1px solid var(--nt-border-0);
}

.level-cell__label {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.level-cell__val {
  font-size: var(--nt-fs-body);
  font-weight: 600;
  color: var(--nt-text-1);
}

.level-cell__val.is-up {
  color: var(--nt-up);
}

.level-cell__val.is-down {
  color: var(--nt-down);
}

.card-sub {
  margin: 0;
  font-size: var(--nt-fs-caption);
  line-height: 1.45;
  color: var(--nt-text-2);
}

.card-err {
  margin: 0;
  padding: 4px 8px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-danger-soft);
  color: var(--nt-danger);
  font-size: var(--nt-fs-micro);
}

.card-foot {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  flex-wrap: nowrap;
  padding-top: 6px;
  border-top: 1px solid var(--nt-border-0);
}

.card-note {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.card-actions {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  flex-shrink: 0;
}

.jump-bar {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: nowrap;
  overflow-x: auto;
  scrollbar-width: none;
}

.jump-bar::-webkit-scrollbar {
  display: none;
}

.jump-chip {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  min-height: 24px;
  padding: 0 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-bg-2);
  color: var(--nt-text-2);
  font: 500 var(--nt-fs-micro)/1 var(--nt-font-sans);
  white-space: nowrap;
  flex-shrink: 0;
  cursor: pointer;
  transition:
    border-color var(--nt-transition),
    background var(--nt-transition),
    color var(--nt-transition);
}

.jump-chip:hover {
  border-color: var(--nt-ai-border);
  background: var(--nt-ai-soft);
  color: var(--nt-ai);
}

.jump-chip:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.ev-list {
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.ev-row {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 5px 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
  color: var(--nt-text-2);
  font: inherit;
  font-size: var(--nt-fs-micro);
  text-align: left;
  cursor: pointer;
  transition:
    border-color var(--nt-transition),
    background var(--nt-transition);
}

.ev-row:hover {
  border-color: var(--nt-ai-border);
  background: var(--nt-bg-2);
  color: var(--nt-text-1);
}

.ev-row:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.ev-row__id {
  color: var(--nt-ai);
  font-weight: 600;
  flex-shrink: 0;
}

.ev-row__label {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.ev-row__val {
  color: var(--nt-text-1);
  flex-shrink: 0;
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}
</style>
