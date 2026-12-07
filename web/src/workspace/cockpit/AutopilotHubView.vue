<script setup lang="ts">
/**
 * ③ 自动交易与风控（NovaTrader Next V2）：
 * - 顶带：L0 观察 / L1 半自动 / L2 条件巡航 权限切换器 + SIM 20 日实盘准入环 + 东财文件单通道状态
 * - 左栏：条件巡航计划队列（支持单条授权 / 撤回，全走 api/automation 真契约）
 * - 右栏：Miss-Funnel 漏选归因漏斗（走 api/strategy listCandidates + groupMissed）
 */
import { computed, onMounted, ref } from 'vue'
import { authorizePlan, listIntents, listPlans, type ExecutionIntent, type PlanRecord } from '@/api/automation'
import { getMissFunnel, listCandidates, type MissFunnelDayItem } from '@/api/strategy'
import { cancelOrder, getChannelStatus, listOrders, type ChannelStatus, type Order } from '@/api/trade'
import SymbolName from '@/display/SymbolName.vue'
import NtButton from '@/ui/NtButton.vue'
import NtErrorGuide from '@/ui/NtErrorGuide.vue'
import { useToast } from '@/ui/useToast'
import { useAccountStore } from '@/stores/account'
import { useAdmissionStore } from '@/stores/admission'
import { useAuthStore } from '@/stores/auth'
import { useRiskStore } from '@/stores/risk'
import { buildMissed, groupMissed, PAPER_DAYS_REQUIRED } from '@/view/decision-desk'
import { canCancelOrder, messageOf, missLabel, orderStatusLabel, price, sideLabel } from '@/utils/format'

const emit = defineEmits<{ (e: 'open-panel', panelId: string, params?: Record<string, unknown>): void }>()

const auth = useAuthStore()
const account = useAccountStore()
const admission = useAdmissionStore()
const risk = useRiskStore()
const toast = useToast()

const loading = ref(false)
const modeBusy = ref(false)
const planBusyId = ref('')
const error = ref('')
const plans = ref<PlanRecord[]>([])
const intents = ref<ExecutionIntent[]>([])
const orders = ref<Order[]>([])
const auditTab = ref<'orders' | 'intents'>('orders')
const showAllIntents = ref(false)
const cancelBusyId = ref('')
const channels = ref<ChannelStatus[]>([])
const missedCount = ref(0)
const missedGroups = ref<ReturnType<typeof groupMissed>>([])
const missWindowLabel = ref('今日')
const historyFunnelDays = ref<MissFunnelDayItem[]>([])

const MODES = [
  { code: 'L0', title: 'L0 纯观察', tag: '只读', desc: '仅采集数据、输出简报与四维评分，不触发任何委托。' },
  { code: 'L1', title: 'L1 半自动确认', tag: '推荐', desc: '规则算好价格与仓位，经人工确认后过风控执行。' },
  { code: 'L2', title: 'L2 条件巡航', tag: '受控', desc: '预授权条件单在区间触发后自动提交 SIM（实盘需满 20 日准入）。' },
] as const

const paperDays = computed(() => account.paperDays ?? admission.report?.consecutive_days ?? null)
const ringOffset = computed(() => {
  const days = paperDays.value ?? 0
  const ratio = Math.max(0, Math.min(1, days / PAPER_DAYS_REQUIRED))
  return 201 * (1 - ratio)
})

const maxGroupCount = computed(() => Math.max(1, ...missedGroups.value.map((g) => g.count)))

async function loadAll() {
  loading.value = true
  error.value = ''
  const book = account.book === 'LIVE' ? 'LIVE' : 'SIM'
  const [planRes, candRes, chanRes, funnelRes, intentRes, orderRes] = await Promise.allSettled([
    listPlans(book),
    listCandidates(),
    getChannelStatus(),
    getMissFunnel(7),
    listIntents(book),
    listOrders(book),
    risk.refresh(),
    admission.refresh(),
    account.refresh(),
  ])
  if (planRes.status === 'fulfilled') plans.value = planRes.value
  else plans.value = []
  if (intentRes.status === 'fulfilled') intents.value = intentRes.value
  else intents.value = []
  if (orderRes.status === 'fulfilled') orders.value = orderRes.value
  else orders.value = []
  if (funnelRes.status === 'fulfilled') historyFunnelDays.value = funnelRes.value
  else historyFunnelDays.value = []

  const todayMissed = candRes.status === 'fulfilled' ? buildMissed(candRes.value) : []
  if (todayMissed.length) {
    missWindowLabel.value = '今日'
    missedCount.value = todayMissed.length
    missedGroups.value = groupMissed(todayMissed)
  } else if (historyFunnelDays.value.length) {
    const agg = new Map<string, number>()
    let total = 0
    for (const day of historyFunnelDays.value) {
      for (const item of day.reasons) {
        agg.set(item.reason, (agg.get(item.reason) ?? 0) + item.count)
        total += item.count
      }
    }
    missWindowLabel.value = `近 ${historyFunnelDays.value.length} 交易日累计`
    missedCount.value = total
    missedGroups.value = [...agg.entries()]
      .sort((a, b) => b[1] - a[1])
      .map(([reason, count]) => ({
        reason,
        label: missLabel(reason),
        count,
        rows: [],
      }))
  } else {
    missWindowLabel.value = '今日'
    missedCount.value = 0
    missedGroups.value = []
  }
  if (chanRes.status === 'fulfilled') channels.value = chanRes.value
  loading.value = false
}

async function selectMode(mode: string) {
  if (auth.isViewer() || modeBusy.value || risk.mode === mode) return
  modeBusy.value = true
  error.value = ''
  try {
    await risk.switchMode({ mode, operator: auth.operatorName })
    toast.success('风控模式已切换', `当前模式：${mode}`)
  } catch (err) {
    error.value = messageOf(err)
  } finally {
    modeBusy.value = false
  }
}

async function toggleAuth(rec: PlanRecord, mode: 'sim_auto' | 'sim_confirm' | 'revoke') {
  if (auth.isViewer() || planBusyId.value) return
  planBusyId.value = rec.plan.plan_id
  error.value = ''
  try {
    await authorizePlan(rec, mode, auth.operatorName)
    toast.success('计划状态已更新', `${rec.plan.symbol} → ${mode}`)
    await loadAll()
  } catch (err) {
    error.value = messageOf(err)
  } finally {
    planBusyId.value = ''
  }
}

async function cancelOneOrder(orderId: string) {
  if (auth.isViewer() || cancelBusyId.value) return
  cancelBusyId.value = orderId
  error.value = ''
  try {
    await cancelOrder(orderId)
    toast.success('撤单请求已发送', orderId)
    await loadAll()
  } catch (err) {
    error.value = messageOf(err)
  } finally {
    cancelBusyId.value = ''
  }
}

onMounted(loadAll)
</script>

<template>
  <div class="ap-wrap">
    <NtErrorGuide :error="error" retry="重试" :retry-loading="loading" @retry="loadAll" />

    <!-- Top Strip: Mode Selector + 20-Day Admission Ring + Broker Gateway -->
    <section class="ap-top">
      <div class="glass-card ap-modes">
        <div class="card-head">
          <h2>自动驾驶权限档位</h2>
          <span class="sub">大模型不直接下单 · 规则算价 · 必过风控</span>
        </div>
        <div class="mode-grid">
          <button
            v-for="m in MODES"
            :key="m.code"
            type="button"
            class="mode-btn"
            :class="{ active: risk.mode === m.code }"
            :disabled="auth.isViewer() || modeBusy"
            @click="selectMode(m.code)"
          >
            <div class="mode-btn__top">
              <strong>{{ m.title }}</strong>
              <span class="mono tag">{{ m.tag }}</span>
            </div>
            <p>{{ m.desc }}</p>
          </button>
        </div>
      </div>

      <div class="glass-card ap-ring">
        <svg viewBox="0 0 80 80" class="ring-svg" role="img" aria-label="SIM 20日准入进度">
          <circle cx="40" cy="40" r="32" class="ring-bg" />
          <circle
            cx="40"
            cy="40"
            r="32"
            class="ring-fg"
            stroke-dasharray="201"
            :stroke-dashoffset="ringOffset"
            transform="rotate(-90 40 40)"
          />
          <text x="40" y="44" text-anchor="middle" class="ring-txt mono">
            {{ paperDays != null ? `${paperDays}/${PAPER_DAYS_REQUIRED}` : '—' }}
          </text>
        </svg>
        <div class="ring-meta">
          <h3>SIM 实盘准入</h3>
          <p>连续达标 {{ paperDays ?? '—' }} / {{ PAPER_DAYS_REQUIRED }} 交易日</p>
          <p class="mono">实盘总闸：{{ admission.liveEnabled ? '已放行' : 'Fail-Closed 锁定' }}</p>
          <button type="button" class="link-btn" @click="emit('open-panel', 'trade')">核验准入证据 →</button>
        </div>
      </div>

      <div class="glass-card ap-broker">
        <div class="card-head">
          <h3>东财文件单通道</h3>
          <span class="chan-pill" :class="admission.brokerConnected ? 'ok' : 'warn'">
            {{ admission.brokerConnected ? '已连接' : 'SIM 隔离中' }}
          </span>
        </div>
        <p class="sub">broker-gw · Windows 东方财富量化 CSV 文件单</p>
        <div v-if="channels.length" class="chan-list mono">
          <span v-for="c in channels" :key="c.channel">{{ c.channel }}: {{ c.status }}</span>
        </div>
        <p v-else class="sub">不阻塞 SIM 模拟撮合；实盘放行前须恢复通道。</p>
        <button type="button" class="link-btn" @click="emit('open-panel', 'risk-chain')">打开风控链规则 →</button>
      </div>
    </section>

    <!-- Bottom Split: Conditional Plans + Execution Audit | Miss Funnel -->
    <div class="ap-bottom">
      <div class="ap-left-col">
        <section class="glass-card">
          <header class="card-head">
            <div>
              <h2>条件巡航与执行计划（{{ account.book }}）</h2>
              <p class="sub">每条条件单带快照版本号与失效条件，支持一键暂停/撤权</p>
            </div>
            <NtButton size="sm" :loading="loading" @click="loadAll">刷新</NtButton>
          </header>

          <div v-if="plans.length" class="plan-list">
            <div v-for="rec in plans" :key="rec.plan.plan_id" class="plan-row">
              <div class="plan-row__main">
                <div class="plan-row__head">
                  <span class="mono plan-id">{{ rec.plan.plan_id }}</span>
                  <SymbolName :code="rec.plan.symbol" mode="inline" />
                  <span class="side" :class="rec.plan.side === 'buy' ? 'up' : 'down'">
                    {{ sideLabel(rec.plan.side) }}
                  </span>
                  <span class="mono px">
                    区间 {{ price(rec.plan.entry_low) }}–{{ price(rec.plan.entry_high) }} · 止损 {{ price(rec.plan.stop_loss) }} · 止盈 {{ price(rec.plan.take_profit) }}
                  </span>
                </div>
                <p class="plan-summary">{{ rec.plan.summary || rec.reason || '规则生成条件单' }}</p>
              </div>
              <div class="plan-row__acts">
                <span class="state-pill mono">{{ rec.state }} · {{ rec.mode || 'draft' }}</span>
                <NtButton
                  v-if="!auth.isViewer() && rec.mode !== 'sim_auto'"
                  size="sm"
                  :loading="planBusyId === rec.plan.plan_id"
                  @click="toggleAuth(rec, 'sim_auto')"
                >
                  授权巡航
                </NtButton>
                <NtButton
                  v-if="!auth.isViewer() && rec.state !== 'revoked'"
                  size="sm"
                  variant="quiet"
                  :loading="planBusyId === rec.plan.plan_id"
                  @click="toggleAuth(rec, 'revoke')"
                >
                  撤权
                </NtButton>
              </div>
            </div>
          </div>
          <p v-else class="empty-note">
            当前账本暂无活跃条件巡航计划。可在「作战中枢」选中信号点击「转L2」创建，或在下方审计近期委托与执行意图。
          </p>
        </section>

        <!-- Execution Orders & Historical Intents Audit -->
        <section class="glass-card">
          <header class="card-head">
            <div>
              <h2>执行委托与意图审计（{{ account.book }}）</h2>
              <p class="sub">逐笔核对委托身份、风控回报与历史幂等执行意图</p>
            </div>
            <div class="audit-tabs">
              <button
                type="button"
                class="tab-chip"
                :class="{ active: auditTab === 'orders' }"
                @click="auditTab = 'orders'"
              >
                近期委托 ({{ orders.length }})
              </button>
              <button
                type="button"
                class="tab-chip"
                :class="{ active: auditTab === 'intents' }"
                @click="auditTab = 'intents'"
              >
                执行意图 ({{ intents.length }})
              </button>
            </div>
          </header>

          <template v-if="auditTab === 'orders'">
            <div v-if="orders.length" class="tbl-wrap">
              <table class="audit-tbl">
                <thead>
                  <tr>
                    <th>标的</th>
                    <th>方向</th>
                    <th class="r">价格</th>
                    <th class="r">数量 / 成交</th>
                    <th>状态 / 备注</th>
                    <th class="r">操作</th>
                  </tr>
                </thead>
                <tbody>
                  <tr v-for="o in orders.slice(0, 10)" :key="o.id">
                    <td><SymbolName :code="o.symbol" mode="inline" /></td>
                    <td :class="o.side === 'buy' ? 'up' : 'down'">{{ sideLabel(o.side) }}</td>
                    <td class="r mono">{{ price(o.price) }}</td>
                    <td class="r mono">{{ o.volume ?? '—' }} / {{ o.filled ?? 0 }}</td>
                    <td>
                      <span class="state-pill mono">{{ orderStatusLabel(o.status) }}</span>
                      <span v-if="o.reason" class="ord-reason">{{ o.reason }}</span>
                    </td>
                    <td class="r">
                      <NtButton
                        v-if="!auth.isViewer() && canCancelOrder(o.status)"
                        size="sm"
                        variant="quiet"
                        :loading="cancelBusyId === o.id"
                        @click="cancelOneOrder(o.id)"
                      >
                        撤单
                      </NtButton>
                      <span v-else class="mono muted">—</span>
                    </td>
                  </tr>
                </tbody>
              </table>
            </div>
            <p v-else class="empty-note">当前账本暂无委托记录。</p>
          </template>

          <template v-else>
            <div v-if="intents.length" class="tbl-wrap">
              <table class="audit-tbl">
                <thead>
                  <tr>
                    <th>原委托编号</th>
                    <th>计划</th>
                    <th>状态</th>
                    <th>说明</th>
                  </tr>
                </thead>
                <tbody>
                  <tr v-for="it in (showAllIntents ? intents : intents.slice(0, 6))" :key="it.client_order_id + it.business_key">
                    <td class="mono">{{ it.client_order_id.slice(0, 18) }}</td>
                    <td class="mono">{{ it.plan_id || '手动单' }}</td>
                    <td><span class="state-pill mono">{{ it.state }}</span></td>
                    <td class="intent-reason">{{ it.reason || '—' }}</td>
                  </tr>
                </tbody>
              </table>
            </div>
            <div v-if="intents.length > 6" class="audit-foot">
              <button type="button" class="link-btn" @click="showAllIntents = !showAllIntents">
                {{ showAllIntents ? '收起至 6 条' : `展开全部 ${intents.length} 条执行意图` }}
              </button>
            </div>
            <p v-else-if="!intents.length" class="empty-note">暂无历史执行意图记录。</p>
          </template>
        </section>
      </div>

      <section class="glass-card">
        <header class="card-head">
          <div>
            <h2>Miss-Funnel 漏选归因（{{ missWindowLabel }} · 共 {{ missedCount }} 只）</h2>
            <p class="sub">
              {{ missedGroups.some((g) => g.rows.length > 0) ? '统计规则与风控拦截原因，点击标的直达信号中枢核查' : '按近多日拦截原因聚合统计，点右侧按钮打开信号中枢核查明细' }}
            </p>
          </div>
          <NtButton size="sm" variant="quiet" @click="emit('open-panel', 'signals')">信号中枢 →</NtButton>
        </header>

        <div v-if="missedGroups.length" class="miss-list">
          <div v-for="g in missedGroups" :key="g.reason" class="miss-card">
            <div class="miss-card__top">
              <strong>{{ g.label }}</strong>
              <span class="mono">{{ g.count }} 只</span>
            </div>
            <div class="miss-bar">
              <span :style="{ width: `${Math.max(6, Math.round((g.count / maxGroupCount) * 100))}%` }" />
            </div>
            <div class="miss-samples">
              <button
                v-for="row in g.rows.slice(0, 4)"
                :key="row.symbol + row.strategy"
                type="button"
                class="sample-chip"
                @click="emit('open-panel', 'signals', { symbol: row.symbol })"
              >
                <SymbolName :code="row.symbol" mode="inline" />
                <span class="mono">{{ row.ruleScore ?? '—' }}</span>
              </button>
            </div>
          </div>
        </div>
        <p v-else class="empty-note">暂无候选漏选记录。</p>
      </section>
    </div>
  </div>
</template>

<style scoped>
.ap-wrap {
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.ap-top {
  display: grid;
  grid-template-columns: minmax(0, 1.8fr) minmax(240px, 0.9fr) minmax(240px, 0.9fr);
  gap: 12px;
}

.ap-bottom {
  display: grid;
  grid-template-columns: minmax(0, 1.35fr) minmax(300px, 1fr);
  gap: 12px;
  align-items: start;
}

.ap-left-col {
  display: flex;
  flex-direction: column;
  gap: 12px;
  min-width: 0;
}

.audit-tabs {
  display: flex;
  gap: 8px;
}

.tab-chip {
  padding: 4px 12px;
  border-radius: var(--nt-radius-pill);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-bg);
  color: var(--nt-text-2);
  font: inherit;
  font-size: var(--nt-fs-caption);
  cursor: pointer;
}

.tab-chip.active {
  border-color: var(--nt-accent);
  background: var(--nt-accent-soft);
  color: var(--nt-accent);
  font-weight: 600;
}

.tbl-wrap {
  width: 100%;
  overflow-x: auto;
  border-radius: var(--nt-radius-m);
  background: var(--nt-data-inset);
}

.audit-tbl {
  width: 100%;
  border-collapse: collapse;
  font-size: var(--nt-fs-caption);
}

.audit-tbl th {
  padding: 8px 8px;
  text-align: left;
  color: var(--nt-text-3);
  border-bottom: 1px solid var(--nt-border-1);
}

.audit-tbl td {
  padding: 8px 8px;
  border-bottom: 1px solid var(--nt-border-1);
  color: var(--nt-text-1);
}

.audit-tbl th.r,
.audit-tbl td.r {
  text-align: right;
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

.ord-reason,
.intent-reason {
  margin-left: 8px;
  color: var(--nt-text-3);
  font-size: var(--nt-fs-micro);
}

.audit-foot {
  display: flex;
  justify-content: flex-end;
}

.muted {
  color: var(--nt-text-3);
}

.glass-card {
  display: flex;
  flex-direction: column;
  gap: 12px;
  padding: 12px 16px;
  background: var(--nt-glass-sheen), var(--nt-data-bg);
  border: 1px solid var(--nt-glass-border);
  border-radius: var(--nt-radius-l);
  box-shadow: var(--nt-edge-light);
}

.card-head {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}

.card-head h2,
.card-head h3,
.ring-meta h3 {
  margin: 0;
  font-size: var(--nt-fs-title);
  font-weight: 700;
  color: var(--nt-text-1);
}

.sub {
  margin: 2px 0 0;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.mode-grid {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 8px;
}

.mode-btn {
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: 12px;
  text-align: left;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-inset);
  color: var(--nt-text-1);
  font: inherit;
  cursor: pointer;
  transition: border-color var(--nt-transition), background var(--nt-transition);
}

.mode-btn:hover:not(:disabled) {
  border-color: var(--nt-border-2);
}

.mode-btn.active {
  border-color: var(--nt-accent);
  background: var(--nt-bg-3);
  box-shadow: inset 3px 0 var(--nt-accent);
}

.mode-btn:disabled {
  opacity: 0.65;
  cursor: not-allowed;
}

.mode-btn__top {
  display: flex;
  justify-content: space-between;
  align-items: center;
  font-size: var(--nt-fs-body);
}

.mode-btn__top strong {
  color: var(--nt-text-1);
}

.mode-btn p {
  margin: 0;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.tag {
  font-size: var(--nt-fs-micro);
  color: var(--nt-accent);
}

.ap-ring {
  flex-direction: row;
  align-items: center;
  gap: 16px;
}

.ring-svg {
  width: 72px;
  height: 72px;
  flex-shrink: 0;
}

.ring-bg {
  fill: none;
  stroke: var(--nt-border-1);
  stroke-width: 6;
}

.ring-fg {
  fill: none;
  stroke: var(--nt-accent);
  stroke-width: 6;
  stroke-linecap: round;
}

.ring-txt {
  fill: var(--nt-text-0);
  font-size: var(--nt-fs-panel);
  font-weight: 700;
}

.ring-meta {
  display: flex;
  flex-direction: column;
  gap: 4px;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
}

.ring-meta p {
  margin: 0;
}

.chan-pill {
  padding: 2px 8px;
  border-radius: var(--nt-radius-pill);
  border: 1px solid currentColor;
  font-size: var(--nt-fs-micro);
}

.chan-pill.ok {
  color: var(--nt-success);
}

.chan-pill.warn {
  color: var(--nt-warn);
}

.chan-list {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-1);
}

.link-btn {
  align-self: flex-start;
  padding: 0;
  border: none;
  background: none;
  color: var(--nt-accent);
  font: inherit;
  font-size: var(--nt-fs-caption);
  cursor: pointer;
}

.link-btn:hover {
  text-decoration: underline;
}

.plan-list,
.miss-list {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.plan-row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 12px;
  border-radius: var(--nt-radius-m);
  background: var(--nt-data-inset);
}

.plan-row__head {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  font-size: var(--nt-fs-body);
}

.plan-id {
  color: var(--nt-accent);
  font-weight: 600;
}

.px {
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
}

.plan-summary {
  margin: 4px 0 0;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.plan-row__acts {
  display: flex;
  align-items: center;
  gap: 8px;
}

.state-pill {
  padding: 2px 8px;
  border-radius: var(--nt-radius-pill);
  border: 1px solid var(--nt-border-2);
  color: var(--nt-text-2);
  font-size: var(--nt-fs-micro);
}

.miss-card {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 8px 12px;
  border-radius: var(--nt-radius-m);
  background: var(--nt-data-inset);
}

.miss-card__top {
  display: flex;
  justify-content: space-between;
  font-size: var(--nt-fs-body);
  color: var(--nt-text-1);
}

.miss-bar {
  width: 100%;
  height: 5px;
  border-radius: var(--nt-radius-pill);
  overflow: hidden;
  background: var(--nt-bg-0);
}

.miss-bar span {
  display: block;
  height: 100%;
  background: var(--nt-accent-2);
}

.miss-samples {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}

.sample-chip {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  padding: 2px 8px;
  border-radius: var(--nt-radius-pill);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-inset);
  color: var(--nt-text-2);
  font: inherit;
  font-size: var(--nt-fs-micro);
  cursor: pointer;
}

.sample-chip:hover {
  border-color: var(--nt-accent);
}

.empty-note {
  margin: 0;
  padding: 16px;
  text-align: center;
  border-radius: var(--nt-radius-m);
  background: var(--nt-data-inset);
  color: var(--nt-text-3);
  font-size: var(--nt-fs-caption);
}

.up {
  color: var(--nt-up);
}

.down {
  color: var(--nt-down);
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

@media (max-width: 1080px) {
  .ap-top,
  .ap-bottom {
    grid-template-columns: 1fr;
  }
  .mode-grid {
    grid-template-columns: 1fr;
  }
}
</style>
