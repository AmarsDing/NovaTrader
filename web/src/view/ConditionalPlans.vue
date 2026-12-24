<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import {
  authorizePlan,
  createPlan,
  executePlan,
  listIntents,
  listPlans,
  type ExecutionIntent,
  type PlanRecord,
} from '@/api/automation'
import { useAccountStore } from '@/stores/account'
import { useAuthStore } from '@/stores/auth'
import { getOpsReadiness, type ReadinessGate } from '@/api/ops'
import { onPush, onResync } from '@/ws/hub'
import { createPageRefresh } from './page-refresh'
import { amount, clock, messageOf, price } from '@/utils/format'
import { serverNow } from '@/utils/server-clock'
import { openDeeplink } from '@/utils/deeplink'
import { blockingGaps, gateItems, PLAN_AUTH_GATES } from '@/utils/preflight'
import { planStatusEntry } from '@/ui/status-map'
import NtButton from '@/ui/NtButton.vue'
import NtErrorGuide from '@/ui/NtErrorGuide.vue'
import NtHint from '@/ui/NtHint.vue'
import NtModal from '@/ui/NtModal.vue'
import NtPreflightChecklist, { type PreflightItem } from '@/display/NtPreflightChecklist.vue'
import SymbolName from '@/display/SymbolName.vue'

const props = defineProps<{ signalId?: string }>()
const account = useAccountStore()
const auth = useAuthStore()
const rows = ref<PlanRecord[]>([])
const intents = ref<ExecutionIntent[]>([])
const ready = ref(false)
const loading = ref(false)
const busy = ref(false)
const error = ref('')
/** 计划有效期判定走 P2-10 服务端钟（未校准回退本地）：过期判定与后端同一时源。 */
const now = ref(serverNow())
const focused = computed(() => rows.value.filter((r) => !props.signalId || String(r.plan.signal_id) === props.signalId))
const unknown = computed(() => intents.value.filter((i) => ['claimed', 'unknown'].includes(i.state)))
const selectedSignal = computed(() => Number(props.signalId))
/* 审计操作人单一出处（displayName || name，与 KillSwitchBar/trade-bar 同口径）：授权/执行/撤权全链共用。 */
const operator = computed(() => auth.operatorName)
const canManage = computed(() => auth.user?.role === 'owner')
let generation = 0
let disposed = false
const refresh = createPageRefresh({
  key: () => `${account.book}:${generation}`,
  pushIntervalMs: 2000,
  read: async (key) => {
    loading.value = true
    try {
      const [p, i] = await Promise.all([listPlans(account.book), listIntents(account.book)])
      if (disposed || key !== `${account.book}:${generation}`) return false
      rows.value = p
      intents.value = i
      ready.value = true
      error.value = ''
      return true
    } catch (e) {
      if (!disposed && key === `${account.book}:${generation}`) {
        ready.value = false
        rows.value = []
        intents.value = []
        error.value = messageOf(e)
      }
      return false
    } finally {
      if (!disposed && key === `${account.book}:${generation}`) loading.value = false
    }
  },
})
async function mutate(action: () => Promise<unknown>) {
  if (busy.value) return
  busy.value = true
  error.value = ''
  try {
    await action()
    await refresh.refresh()
  } catch (e) {
    error.value = messageOf(e)
  } finally {
    busy.value = false
  }
}
/* ---------- W3c 启用模态：计划授权（策略启用）清单式前置检查（R-UI-30/36） ---------- */
const authOpen = ref(false)
const authBusy = ref(false)
const authError = ref('')
const authTarget = ref<{ plan: PlanRecord; title: string; mode: 'sim_auto' | 'sim_confirm' } | null>(null)
const gates = ref<ReadinessGate[]>([])
const gatesBusy = ref(false)
let authFetchSeq = 0
function openAuth(plan: PlanRecord, mode: 'sim_auto' | 'sim_confirm') {
  if (!canManage.value || !operator.value) return
  authError.value = ''
  authTarget.value = { plan, title: mode === 'sim_auto' ? '授权 SIM 条件自动' : '授权逐次确认', mode }
  authOpen.value = true
  /* 不带上轮快照进场：取到前必堵行全按「未证实」落锁；就绪口不可达同锁（fail-closed，没取到≠0）。 */
  gates.value = []
  gatesBusy.value = true
  const seq = ++authFetchSeq
  void getOpsReadiness()
    .then((r) => {
      /* 代际+卸载双守门：重开/卸载后晚到的旧响应不得盖新（R-UI-35 慢响应顾序纪律）。 */
      if (seq === authFetchSeq && !disposed) gates.value = r.gates
    })
    .catch(() => {
      /* 保持未证实：不静默放行 */
    })
    .finally(() => {
      if (seq === authFetchSeq) gatesBusy.value = false
    })
}
const authItems = computed<PreflightItem[]>(() => gateItems(gates.value, PLAN_AUTH_GATES))
const authBlockText = computed(() => {
  if (!canManage.value) return '仅 owner 可授权计划'
  if (!operator.value) return '操作人身份缺失，不能留痕授权'
  if (gatesBusy.value) return '就绪口核验中，稍候'
  const g = blockingGaps(authItems.value)
  if (g.length) return g.map((i) => `${i.label}${i.why ? `：${i.why}` : ''}`).join('；')
  return ''
})
async function confirmAuth() {
  const t = authTarget.value
  if (!t || authBlockText.value) return
  authBusy.value = true
  authError.value = ''
  try {
    await authorizePlan(t.plan, t.mode, operator.value)
    authOpen.value = false
    await refresh.refresh()
  } catch (e) {
    authError.value = messageOf(e)
  } finally {
    authBusy.value = false
  }
}
/** 清单「去处理」：先收模态再跳修复位——全屏 scrim 不关会遮住刚打开的目标面板（跳转即白点）。 */
function onGuide(link: string) {
  authOpen.value = false
  openDeeplink(link)
}
function expired(r: PlanRecord) {
  return Date.parse(r.plan.valid_until) <= now.value
}
const PLAN_STATE_EXTRA: Record<string, string> = {
  authorized: '等待条件',
  executed: '已形成原订单',
  revoked: '已撤权',
  superseded: '旧版本',
  blocked: '已阻断',
}
function label(state: string) {
  const mapped = planStatusEntry(state)
  if (mapped) return mapped.text
  return PLAN_STATE_EXTRA[state] ?? '待核对'
}
const INTENT_STATE_LABELS: Record<string, string> = {
  claimed: '已认领待核',
  submitted: '已提交',
  filled: '已成交',
  cancelled: '已撤销',
  rejected: '已拒绝',
  failed: '执行失败',
  unknown: '原单待核对',
}
function intentLabel(state: string) {
  return INTENT_STATE_LABELS[(state || '').toLowerCase()] ?? '待核对'
}
function freeze() {
  return mutate(() => createPlan(selectedSignal.value, account.book))
}
let offPush: (() => void) | undefined
let offResync: (() => void) | undefined
let timer: ReturnType<typeof setInterval> | undefined
onMounted(() => {
  void refresh.refresh()
  offPush = onPush(async (msg) => {
    if (['position', 'signal', 'alert'].includes(msg.topic)) {
      if (!(await refresh.fromPush())) throw new Error('条件计划尚未恢复')
    }
  })
  offResync = onResync(['position'], async () => {
    if (!(await refresh.refresh())) throw new Error('执行意图尚未恢复')
  })
  timer = setInterval(() => {
    now.value = serverNow()
    if (!document.hidden) void refresh.refresh()
  }, 5000)
})
watch(
  () => account.book,
  () => {
    generation++
    ready.value = false
    rows.value = []
    intents.value = []
    void refresh.refresh()
  },
  { flush: 'sync' },
)
onBeforeUnmount(() => {
  disposed = true
  generation++
  refresh.dispose()
  offPush?.()
  offResync?.()
  if (timer) clearInterval(timer)
})
</script>

<template>
  <section class="plans nt-terminal-card" aria-label="持久条件计划">
    <header class="nt-card-head">
      <div class="nt-card-head__left">
        <h3 class="nt-card-head__title">条件计划 · {{ account.book }}</h3>
      </div>
      <div class="nt-card-head__actions">
        <NtButton size="sm" :loading="loading" @click="refresh.refresh()">核对</NtButton>
        <NtButton
          v-if="Number.isInteger(selectedSignal) && selectedSignal > 0"
          size="sm"
          :disabled="busy || !canManage || account.book !== 'SIM'"
          @click="freeze"
          >冻结当前事实</NtButton
        >
        <NtHint text="先核对何时行动与何时失效，再选择 SIM 授权；实际股数由规则预算和最新 R01–R19 风控链决定。授权经 W3c 必堵前置检查（Fail-Closed）。" />
      </div>
    </header>
    <div class="plans__body">
      <NtErrorGuide :error="error" />
      <p v-if="!ready" class="note">计划与原订单状态尚未核验。</p>
      <p v-else-if="!focused.length" class="note">当前没有持久计划；可从有效信号冻结事实。</p>
      <aside v-if="unknown.length" class="unresolved">
        {{ unknown.length }} 个原意图待核对，保留原订单身份；不会按重试按钮生成新单。
      </aside>
      <article v-for="r in focused.slice(0, 12)" :key="r.plan.plan_id + ':' + r.plan.revision" class="plan">
        <div class="plan-title">
          <b><SymbolName :code="r.plan.symbol" f10 /> · v{{ r.plan.revision }}</b>
          <span :class="{ warn: expired(r) }">{{
            expired(r) && r.state === 'authorized' ? '已过期' : label(r.state)
          }}</span>
        </div>
        <p class="summary">{{ r.plan.summary }}</p>
        <dl>
          <div>
            <dt>规则入场区间</dt>
            <dd>{{ price(r.plan.entry_low) }}–{{ price(r.plan.entry_high) }}</dd>
          </div>
          <div>
            <dt>止损 / 止盈</dt>
            <dd>{{ price(r.plan.stop_loss) }} / {{ price(r.plan.take_profit) }}</dd>
          </div>
          <div>
            <dt>金额预算上限</dt>
            <dd>{{ amount(r.plan.max_notional) }}</dd>
          </div>
          <div>
            <dt>有效至</dt>
            <dd>{{ clock(r.plan.valid_until) || '有效期未返回' }}</dd>
          </div>
        </dl>
        <p class="meta">
          配置 v{{ r.snapshot.config_revision }} · 策略 v{{ r.snapshot.strategy_revision }} · 账户快照
          {{ r.snapshot.account_generation }} · {{ r.mode === 'sim_auto' ? '服务器自动等待条件' : '需要当前确认' }}
        </p>
        <details>
          <summary>证据、反证与失效条件</summary>
          <p>{{ r.snapshot.reason }}</p>
          <p v-for="line in [...r.plan.invalidation, ...r.snapshot.counter_evidence, ...r.snapshot.unknowns]" :key="line">
            {{ line }}
          </p>
          <p v-for="line in r.snapshot.evidence" :key="line">证据 {{ line }}</p>
          <code>{{ r.plan.plan_id }}</code>
        </details>
        <div class="actions">
          <template v-if="r.plan.account_type === 'SIM' && !expired(r) && ['draft', 'revoked'].includes(r.state)">
            <NtButton size="sm" :disabled="busy || !canManage || !operator" @click="openAuth(r, 'sim_confirm')">逐次确认</NtButton>
            <NtButton size="sm" :disabled="busy || !canManage || !operator" @click="openAuth(r, 'sim_auto')"
              >授权 SIM 条件自动</NtButton
            >
          </template>
          <template v-if="r.state === 'authorized'">
            <NtButton
              v-if="r.mode === 'sim_confirm'"
              size="sm"
              :disabled="busy || !canManage || expired(r) || !operator"
              @click="mutate(() => executePlan(r, operator))"
              >核条件并提交 SIM</NtButton
            >
            <NtButton
              size="sm"
              variant="danger"
              :disabled="busy || !canManage || !operator"
              @click="mutate(() => authorizePlan(r, 'revoke', operator))"
              >撤销授权</NtButton
            >
          </template>
          <NtButton
            v-if="!['executed', 'superseded'].includes(r.state)"
            size="sm"
            :disabled="busy || !canManage"
            @click="mutate(() => createPlan(r.plan.signal_id, account.book, r))"
            >重新核验并生成新版</NtButton
          >
        </div>
        <p v-if="r.reason" class="note">{{ r.reason }}</p>
      </article>
      <details v-if="ready && intents.length">
        <summary>原订单与执行意图 · {{ intents.length }}</summary>
        <div v-for="i in intents.slice(0, 20)" :key="i.client_order_id" class="intent">
          <code>{{ i.client_order_id }}</code><span>{{ intentLabel(i.state) }}</span>
          <p>{{ i.reason }}</p>
        </div>
      </details>
    </div>
    <!-- W3c 启用模态（策略启用）：「必需」项未就位禁提交并逐条说明；提示项断了会空跑但不伤现状仓位。 -->
    <NtModal v-model:open="authOpen" :title="authTarget?.title || '计划授权'" width="520px">
      <p class="note">
        「必需」项未就位不能提交（fail-closed）；数据源/模型为提示项，断了会空跑但不伤现状仓位，可授权后补处理。
      </p>
      <NtPreflightChecklist :items="authItems" title="计划授权前置检查" @navigate="onGuide" />
      <NtErrorGuide :error="authError" />
      <template #footer>
        <NtButton variant="quiet" size="sm" @click="authOpen = false">先不授权</NtButton>
        <NtButton
          size="sm"
          variant="primary"
          :loading="authBusy"
          :disabled="!!authBlockText"
          :disabled-reason="authBlockText"
          @click="void confirmAuth()"
          >确认授权</NtButton
        >
      </template>
    </NtModal>
  </section>
</template>

<style scoped>
.plans {
  margin-block: var(--nt-sp-3);
}

.plans__body {
  display: flex;
  flex-direction: column;
  gap: var(--nt-sp-2);
  padding: var(--nt-sp-3);
  min-width: 0;
}

.plan-title,
.actions {
  display: flex;
  align-items: center;
  gap: var(--nt-sp-2);
  flex-wrap: wrap;
}

.note,
.meta {
  margin: 0;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
}

.plan {
  padding: var(--nt-sp-3);
  background: var(--nt-data-bg);
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
}

.plan-title {
  justify-content: space-between;
}

.plan-title span {
  color: var(--nt-accent);
  font-size: var(--nt-fs-micro);
}

.summary {
  margin: 4px 0 8px;
  font-size: var(--nt-fs-panel);
  font-weight: 600;
  color: var(--nt-text-1);
}

dl {
  margin: 0 0 8px;
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(130px, 1fr));
  gap: var(--nt-sp-2);
}

dt {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
}

dd {
  margin: 4px 0 0;
  font: var(--nt-fs-panel) var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  color: var(--nt-text-1);
}

details {
  margin: 8px 0;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
}

summary {
  cursor: pointer;
  color: var(--nt-text-1);
}

.actions {
  margin-top: var(--nt-sp-2);
}

.unresolved,
.warn {
  color: var(--nt-warn);
}

.unresolved {
  padding: var(--nt-sp-2);
  border: 1px solid var(--nt-warn);
  border-radius: var(--nt-radius-s);
  font-size: var(--nt-fs-caption);
}

code {
  overflow-wrap: anywhere;
}

.intent {
  padding: 6px 0;
  border-bottom: 1px solid var(--nt-border-0);
}

.intent span {
  margin-left: 12px;
}
</style>
