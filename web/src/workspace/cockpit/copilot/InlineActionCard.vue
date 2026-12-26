<script setup lang="ts">
/**
 * 安全动态内联动作卡（严守 AI 安全红线：永不自动提交订单，autoExecute 恒为 false！）：
 * 1. prefill_order_trial【预填风控试算卡】：点击派发预填事件到下单条并触发 M08 风控试算；
 * 2. set_alert_rule【一键布防告警卡】：预填 M08 告警规则价格阈值（支持人工二次点击写入）；
 * 3. evidence_jump【证据溯源跳板卡】：模式感知智能联动（优先 shell-bridge.openPanel，绝不把 Cockpit 踢去 Dock！）；
 * 4. add_watchlist【加入自选候选池卡】：基于 withOfflineSettlement 读写真实 /api/market/watchlist 租约；
 * 5. create_conditional_plan【预填条件计划卡】：仅预填或生成草稿计划（autoExecute: false，绝不自动授权执行）。
 */
import { computed, ref } from 'vue'
import { createAlertRule, validateRuleDraft } from '@/api/alert-rules'
import { createPlan } from '@/api/automation'
import { getWatchlist, setWatchlist } from '@/api/market'
import type { SseInlineCard } from '@/api/sse-client'
import { useAccountStore } from '@/stores/account'
import { useAuthStore } from '@/stores/auth'
import { useF10Store, type F10Tab } from '@/stores/f10'
import { useSymbolStore } from '@/stores/symbol'
import NtBadge, { type BadgeTone } from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtIcon from '@/ui/NtIcon.vue'
import NtMissing from '@/ui/NtMissing.vue'
import { getShellBridge } from '@/ui/shell-bridge'
import { useToast } from '@/ui/useToast'
import { num, pick, price, type RawRecord } from '@/utils/format'
import {
  WRITE_SETTLEMENT_TIMEOUT_MS,
  withOfflineSettlement,
  writeFailureText,
} from '@/utils/offline-guard'
import { normalizeCode } from '@/utils/symbol'
import { getWorkbench } from '@/workspace/inject'

export interface InlineCardActionReceipt {
  cardId: string
  type: string
  target: string
  symbol: string
}

const props = defineProps<{
  card: SseInlineCard
  workspaceMode?: 'cockpit' | 'dock'
}>()

const emit = defineEmits<{
  (e: 'action', receipt: InlineCardActionReceipt): void
}>()

const auth = useAuthStore()
const account = useAccountStore()
const f10 = useF10Store()
const symbolStore = useSymbolStore()
const toast = useToast()

const armingAlert = ref(false)
const armedAlert = ref(false)
const alertErr = ref('')

const addingWatchlist = ref(false)
const addedWatchlist = ref(false)
const watchlistErr = ref('')

const creatingPlan = ref(false)
const createdPlanId = ref('')
const planErr = ref('')

const payload = computed<RawRecord>(() => props.card.payload || {})
const cardSymbol = computed(() => {
  const raw = props.card.symbol || pick<string>(payload.value, 'symbol') || symbolStore.code || ''
  return raw ? normalizeCode(raw) : ''
})

/**
 * 模式感知面板打开器：
 * - 生产工作台下优先走 shell-bridge.openPanel（经 WorkbenchView.navigateIntent，Cockpit 内留在航道不踢去 Dock）；
 * - 若未注册 shell-bridge（如纯 Dock 宿主或单测），回退 getWorkbench().openPanel。
 */
function openPanelSmart(panelId: string, params?: Record<string, unknown>) {
  const bridgeOpen = getShellBridge().openPanel
  if (bridgeOpen) {
    bridgeOpen(panelId, params)
    return
  }
  if (props.workspaceMode === 'cockpit') {
    window.dispatchEvent(new CustomEvent('nt:cockpit-navigate', { detail: { panelId, params } }))
    return
  }
  getWorkbench()?.openPanel(panelId, params)
}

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

/* ---------- 4. 加入自选卡字段 ---------- */
const watchlistReason = computed(() => pick<string>(payload.value, 'reason', 'note') || props.card.subtitle || '')

/* ---------- 5. 条件计划预填卡字段 ---------- */
const planSignalId = computed(() => num(pick(payload.value, 'signal_id', 'signalId')))
const planEntryLow = computed(() => num(pick(payload.value, 'entry_low', 'entryLow', 'entry_price', 'entryPrice')))
const planEntryHigh = computed(() => num(pick(payload.value, 'entry_high', 'entryHigh')))
const planLimitPrice = computed(() => num(pick(payload.value, 'limit_price', 'limitPrice')))
const planStopLoss = computed(() => num(pick(payload.value, 'stop_loss', 'stopLoss')))
const planTakeProfit = computed(() => num(pick(payload.value, 'take_profit', 'takeProfit')))
const planInvalidation = computed(() => {
  const raw = payload.value.invalidation
  if (Array.isArray(raw)) return raw.map(String).filter(Boolean).join('；')
  return pick<string>(payload.value, 'invalidation_cond', 'invalidationCond', 'note') || props.card.subtitle || ''
})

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
  openPanelSmart('alert-rules', { prefill: detail })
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
    const settled = await withOfflineSettlement(
      () => createAlertRule(draft, auth.operatorName),
      { timeoutMs: WRITE_SETTLEMENT_TIMEOUT_MS, fastFailIfOffline: false },
    )
    if (!settled.ok) {
      alertErr.value = writeFailureText(settled) || '写入告警规则失败'
      return
    }
    armedAlert.value = true
    toast.success('M08 告警已布防', `${draft.symbol} ${alertCondLabel.value} ${price(triggerPrice.value, draft.symbol)}`)
    emit('action', { cardId: props.card.id, type: props.card.type, target: 'alert-rules-armed', symbol: draft.symbol })
  } finally {
    armingAlert.value = false
  }
}

async function handleAddWatchlist() {
  const sym = cardSymbol.value
  if (!sym || auth.isViewer() || addingWatchlist.value || addedWatchlist.value) return
  addingWatchlist.value = true
  watchlistErr.value = ''
  const owner = auth.operatorName || 'web'
  try {
    const existing = await withOfflineSettlement(
      (signal) => getWatchlist(owner, { signal }),
      { fastFailIfOffline: false },
    )
    // 写入是整份覆盖：原名单没读到就写，会把用户的自选冲成只剩这一只。
    if (!existing.ok) {
      watchlistErr.value = `原自选没读到，未改动：${existing.reason}`
      return
    }
    const currentSymbols = existing.data.find((l) => l.owner === owner)?.symbols.map(normalizeCode) ?? []
    const nextSymbols = [...new Set([...currentSymbols, sym])]
    const saved = await withOfflineSettlement(
      (signal) => setWatchlist(owner, nextSymbols, { signal }),
      { fastFailIfOffline: false },
    )
    if (!saved.ok) {
      watchlistErr.value = saved.reason || '加入自选失败'
      return
    }
    addedWatchlist.value = true
    window.dispatchEvent(new CustomEvent('nt:watchlist-updated', { detail: { owner, symbols: nextSymbols, symbol: sym } }))
    toast.success('已加入自选候选池', `${sym}（共 ${nextSymbols.length} 只，租约 10 分钟）`)
    emit('action', { cardId: props.card.id, type: props.card.type, target: 'watchlist-added', symbol: sym })
  } finally {
    addingWatchlist.value = false
  }
}

function handlePrefillConditionalPlan() {
  const sym = cardSymbol.value
  if (sym) symbolStore.setSymbol(sym, 'ai-copilot')
  const detail = {
    symbol: sym,
    signalId: planSignalId.value,
    entryLow: planEntryLow.value,
    entryHigh: planEntryHigh.value,
    limitPrice: planLimitPrice.value,
    stopLoss: planStopLoss.value,
    takeProfit: planTakeProfit.value,
    invalidation: planInvalidation.value,
    readOnlyPrefill: true,
    autoExecute: false as const,
    source: 'ai-copilot',
  }
  window.dispatchEvent(new CustomEvent('nt:prefill-conditional-plan', { detail }))
  openPanelSmart('signals', { symbol: sym, prefillPlan: detail })
  toast.info('已预填条件执行计划', `${sym} 仅生成预填参数，须人工审核授权（永不自动执行）`)
  emit('action', { cardId: props.card.id, type: props.card.type, target: 'conditional-plan-prefill', symbol: sym })
}

async function handleCreateDraftPlan() {
  const sym = cardSymbol.value
  const sigId = planSignalId.value
  if (!sigId || sigId <= 0 || auth.isViewer() || creatingPlan.value || createdPlanId.value) return
  creatingPlan.value = true
  planErr.value = ''
  try {
    const book = account.book === 'LIVE' ? 'LIVE' : 'SIM'
    const settled = await withOfflineSettlement(
      () => createPlan(Math.round(sigId), book),
      { timeoutMs: WRITE_SETTLEMENT_TIMEOUT_MS, fastFailIfOffline: false },
    )
    if (!settled.ok) {
      planErr.value = writeFailureText(settled) || '创建条件计划草稿失败'
      return
    }
    createdPlanId.value = settled.data.plan.plan_id
    toast.success('已创建条件计划草稿', `${sym} 计划 #${createdPlanId.value}（待人工授权，未启用自动执行）`)
    emit('action', { cardId: props.card.id, type: props.card.type, target: 'conditional-plan-draft', symbol: sym })
  } finally {
    creatingPlan.value = false
  }
}

function jumpTarget(target: string, evidenceId = '') {
  const sym = cardSymbol.value
  if (sym) symbolStore.setSymbol(sym, 'ai-copilot')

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
      openPanelSmart('risk-chain', { symbol: sym })
      break
    }
    case 'knowledge-cases': {
      openPanelSmart('kb-search', { symbol: sym, query: evidenceId })
      break
    }
    case 'causal-graph':
    case 'intel-radar':
    case 'regime-pulse': {
      openPanelSmart('intel', { symbol: sym, highlight: evidenceId, view: target })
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

    <!-- 4. 加入自选候选池卡 -->
    <template v-else-if="card.type === 'add_watchlist'">
      <header class="card-head">
        <div class="card-head__left">
          <NtIcon name="signal" :size="15" />
          <h4 class="card-title">{{ card.title || '加入自选观察池' }}</h4>
        </div>
        <span class="card-sym mono">{{ cardSymbol || '—' }}</span>
      </header>

      <p v-if="watchlistReason" class="card-sub">{{ watchlistReason }}</p>
      <p v-if="watchlistErr" class="card-err" role="alert">{{ watchlistErr }}</p>

      <footer class="card-foot">
        <NtBadge v-if="addedWatchlist" tone="success">已加入自选</NtBadge>
        <span v-else class="card-note">仅加入观察池跟踪行情，不触发交易</span>
        <NtButton
          v-if="!auth.isViewer() && !addedWatchlist"
          size="sm"
          variant="primary"
          :loading="addingWatchlist"
          :disabled="!cardSymbol"
          @click="handleAddWatchlist"
        >
          加入自选
        </NtButton>
      </footer>
    </template>

    <!-- 5. 预填条件计划卡（严守 autoExecute: false） -->
    <template v-else-if="card.type === 'create_conditional_plan'">
      <header class="card-head">
        <div class="card-head__left">
          <NtIcon name="shield" :size="15" />
          <h4 class="card-title">{{ card.title || '条件执行计划预填卡' }}</h4>
        </div>
        <NtBadge tone="neutral">仅草稿 · 人工授权</NtBadge>
      </header>

      <div class="level-grid">
        <div class="level-cell">
          <span class="level-cell__label">触发区间</span>
          <strong v-if="planEntryLow !== null || planLimitPrice !== null" class="level-cell__val mono">
            <template v-if="planEntryLow !== null && planEntryHigh !== null">
              {{ price(planEntryLow, cardSymbol) }}–{{ price(planEntryHigh, cardSymbol) }}
            </template>
            <template v-else>
              {{ price(planLimitPrice ?? planEntryLow, cardSymbol) }}
            </template>
          </strong>
          <NtMissing v-else label="—" />
        </div>
        <div class="level-cell">
          <span class="level-cell__label">计划止损</span>
          <strong v-if="planStopLoss !== null" class="level-cell__val mono is-down">{{ price(planStopLoss, cardSymbol) }}</strong>
          <NtMissing v-else label="—" />
        </div>
        <div class="level-cell">
          <span class="level-cell__label">计划止盈</span>
          <strong v-if="planTakeProfit !== null" class="level-cell__val mono is-up">{{ price(planTakeProfit, cardSymbol) }}</strong>
          <NtMissing v-else label="—" />
        </div>
      </div>

      <p v-if="planInvalidation" class="card-sub">失效条件：{{ planInvalidation }}</p>
      <p v-if="planErr" class="card-err" role="alert">{{ planErr }}</p>

      <footer class="card-foot">
        <NtBadge v-if="createdPlanId" tone="success">草稿 #{{ createdPlanId }}</NtBadge>
        <span v-else class="card-note">仅预填/建草稿，须人工二次授权，绝不自动报单</span>
        <div class="card-actions">
          <NtButton size="sm" variant="ghost" @click="handlePrefillConditionalPlan">
            预填条件计划
          </NtButton>
          <NtButton
            v-if="!auth.isViewer() && planSignalId !== null && planSignalId > 0 && !createdPlanId"
            size="sm"
            variant="primary"
            :loading="creatingPlan"
            @click="handleCreateDraftPlan"
          >
            生成草稿计划
          </NtButton>
        </div>
      </footer>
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

.action-card--add_watchlist {
  border-left: 3px solid var(--nt-up);
}

.action-card--create_conditional_plan {
  border-left: 3px solid var(--nt-accent);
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
