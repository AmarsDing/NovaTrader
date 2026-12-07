<script setup lang="ts">
/**
 * ③ 自动交易与风控（曜石 B4，2026-12-07 重排为一张舱面）：
 * - 顶带：自动驾驶档位 L0 / L1 / L2 + 模拟盘 20 日准入进度 + 执行通道
 * - 主区：条件单（单条授权 / 撤权，走 api/automation）+ 委托与执行意图审计
 * - 右栏：漏选归因（listCandidates + groupMissed；今日没有时用近 7 日漏斗聚合）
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
  { code: 'L0', title: '只观察', desc: '只采集数据、出简报和四维评分，不下任何委托。' },
  { code: 'L1', title: '人工确认', desc: '规则算好价格和仓位，人工确认后过风控执行。' },
  { code: 'L2', title: '条件巡航', desc: '预授权的条件单在区间内触发后自动提交模拟盘；实盘要满 20 日准入。' },
] as const

const paperDays = computed(() => account.paperDays ?? admission.report?.consecutive_days ?? null)
const admissionPct = computed(() => {
  const days = paperDays.value ?? 0
  return Math.round(Math.max(0, Math.min(1, days / PAPER_DAYS_REQUIRED)) * 100)
})

/** 计划状态 → 状态点颜色 */
function planTone(rec: PlanRecord): string {
  if (rec.state === 'revoked') return ''
  if (rec.mode === 'sim_auto') return 'nd-state--accent'
  return 'nd-state--warn'
}

/** 通道状态 → 状态点颜色 */
function channelTone(status: string): string {
  const st = (status || '').toLowerCase()
  if (['ok', 'online', 'connected', 'ready', 'healthy'].some((k) => st.includes(k))) return 'nd-state--ok'
  if (['down', 'error', 'fail', 'offline', 'disconnected'].some((k) => st.includes(k))) return 'nd-state--danger'
  return ''
}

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
  <div class="nd-deck nd-deck--split">
    <div v-if="error" class="nd-error">
      <NtErrorGuide :error="error" retry="重试" :retry-loading="loading" @retry="loadAll" />
    </div>

    <!-- 顶带：档位 / 准入 / 通道 -->
    <div class="nd-band band">
      <section class="band__cell band__cell--modes" aria-label="自动驾驶档位">
        <div class="band__head">
          <h2 class="nd-sec__title">自动驾驶档位</h2>
          <span class="nd-sec__hint">智脑不直接下单 · 规则算价 · 必过风控</span>
        </div>
        <div class="modes" role="group" aria-label="切换档位">
          <button
            v-for="m in MODES"
            :key="m.code"
            type="button"
            class="mode"
            :aria-pressed="risk.mode === m.code"
            :disabled="auth.isViewer() || modeBusy"
            :title="m.desc"
            @click="selectMode(m.code)"
          >
            <strong class="nd-mono">{{ m.code }}</strong>
            <span>{{ m.title }}</span>
          </button>
        </div>
        <p class="band__note">{{ MODES.find((m) => m.code === risk.mode)?.desc || '档位未核对，提交保持拦截。' }}</p>
      </section>

      <section class="band__cell" aria-label="模拟盘准入">
        <div class="band__head">
          <h2 class="nd-sec__title">模拟盘准入</h2>
          <span class="nd-sec__hint">连续 {{ PAPER_DAYS_REQUIRED }} 个交易日</span>
        </div>
        <div class="admit">
          <span class="admit__big nd-mono">{{ paperDays ?? '—' }}</span>
          <span class="admit__unit">/ {{ PAPER_DAYS_REQUIRED }} 日达标</span>
        </div>
        <div class="nd-bar admit__bar" role="img" :aria-label="`已达标 ${paperDays ?? '未知'} 日，共需 ${PAPER_DAYS_REQUIRED} 日`">
          <i :style="{ width: `${admissionPct}%` }" />
        </div>
        <div class="band__foot">
          <span class="nd-state" :class="admission.liveEnabled ? 'nd-state--ok' : 'nd-state--warn'">
            实盘总闸{{ admission.liveEnabled ? '已放行' : '锁定' }}
          </span>
          <button type="button" class="nd-link" @click="emit('open-panel', 'trade')">核验准入证据</button>
        </div>
      </section>

      <section class="band__cell" aria-label="执行通道">
        <div class="band__head">
          <h2 class="nd-sec__title">执行通道</h2>
          <span class="nd-tag" :class="admission.brokerConnected ? 'nd-tag--ok' : 'nd-tag--warn'">
            东财文件单{{ admission.brokerConnected ? '已连接' : '未连接' }}
          </span>
        </div>
        <ul v-if="channels.length" class="chan">
          <li v-for="c in channels" :key="c.channel">
            <span class="nd-state" :class="channelTone(c.status)">{{ c.channel }}</span>
            <span class="nd-mono chan__st">{{ c.status }}</span>
          </li>
        </ul>
        <p v-else class="band__note">不影响模拟盘。实盘放行前要先恢复通道。</p>
        <div class="band__foot">
          <button type="button" class="nd-link" @click="emit('open-panel', 'risk-chain')">打开风控链规则</button>
        </div>
      </section>
    </div>

    <!-- 主区：条件单 + 执行审计 -->
    <div class="nd-pane">
      <section class="nd-sec" aria-label="条件单">
        <header class="nd-sec__head">
          <h2 class="nd-sec__title">条件单</h2>
          <span class="nd-sec__hint">{{ account.book }} · 每张带快照版本和失效条件</span>
          <div class="nd-sec__meta">
            <NtButton size="sm" :loading="loading" @click="loadAll">刷新</NtButton>
          </div>
        </header>
        <table v-if="plans.length" class="nd-tbl">
          <thead>
            <tr>
              <th scope="col">标的 / 计划</th>
              <th scope="col">方向</th>
              <th scope="col" class="r">入场区间</th>
              <th scope="col" class="r">止损</th>
              <th scope="col" class="r">止盈</th>
              <th scope="col">状态</th>
              <th scope="col" class="r">操作</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="rec in plans" :key="rec.plan.plan_id" :title="rec.plan.summary || rec.reason || '规则生成条件单'">
              <td>
                <div class="sym">
                  <SymbolName :code="rec.plan.symbol" mode="inline" />
                  <span class="nd-mono sym__sub">{{ rec.plan.plan_id }}</span>
                </div>
              </td>
              <td><span class="nd-tag" :class="rec.plan.side === 'buy' ? 'nd-tag--up' : 'nd-tag--down'">{{ sideLabel(rec.plan.side) }}</span></td>
              <td class="r nd-mono">{{ price(rec.plan.entry_low) }} – {{ price(rec.plan.entry_high) }}</td>
              <td class="r nd-mono">{{ price(rec.plan.stop_loss) }}</td>
              <td class="r nd-mono">{{ price(rec.plan.take_profit) }}</td>
              <td><span class="nd-state nd-mono" :class="planTone(rec)">{{ rec.state }} · {{ rec.mode || 'draft' }}</span></td>
              <td class="r">
                <span class="acts">
                  <NtButton
                    v-if="!auth.isViewer() && rec.mode !== 'sim_auto'"
                    size="sm"
                    :loading="planBusyId === rec.plan.plan_id"
                    @click="toggleAuth(rec, 'sim_auto')"
                  >授权巡航</NtButton>
                  <NtButton
                    v-if="!auth.isViewer() && rec.state !== 'revoked'"
                    size="sm"
                    variant="quiet"
                    :loading="planBusyId === rec.plan.plan_id"
                    @click="toggleAuth(rec, 'revoke')"
                  >撤权</NtButton>
                </span>
              </td>
            </tr>
          </tbody>
        </table>
        <p v-else class="nd-blank">没有活跃的条件单。在「作战中枢」选中信号后点「转L2」创建。</p>
      </section>

      <section class="nd-sec" aria-label="委托与执行意图">
        <header class="nd-sec__head">
          <h2 class="nd-sec__title">执行审计</h2>
          <div class="nd-seg" role="tablist" aria-label="审计类型">
            <button type="button" role="tab" class="nd-seg__btn" :aria-selected="auditTab === 'orders'" @click="auditTab = 'orders'">
              近期委托<span class="nd-mono">{{ orders.length }}</span>
            </button>
            <button type="button" role="tab" class="nd-seg__btn" :aria-selected="auditTab === 'intents'" @click="auditTab = 'intents'">
              执行意图<span class="nd-mono">{{ intents.length }}</span>
            </button>
          </div>
          <span class="nd-sec__hint">同一意图只执行一次</span>
        </header>

        <template v-if="auditTab === 'orders'">
          <table v-if="orders.length" class="nd-tbl">
            <thead>
              <tr>
                <th scope="col">标的</th>
                <th scope="col">方向</th>
                <th scope="col" class="r">价格</th>
                <th scope="col" class="r">数量 / 成交</th>
                <th scope="col">状态</th>
                <th scope="col">说明</th>
                <th scope="col" class="r">操作</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="o in orders.slice(0, 10)" :key="o.id">
                <td><SymbolName :code="o.symbol" mode="inline" /></td>
                <td><span class="nd-tag" :class="o.side === 'buy' ? 'nd-tag--up' : 'nd-tag--down'">{{ sideLabel(o.side) }}</span></td>
                <td class="r nd-mono">{{ price(o.price) }}</td>
                <td class="r nd-mono">{{ o.volume ?? '—' }} / {{ o.filled ?? 0 }}</td>
                <td><span class="nd-state">{{ orderStatusLabel(o.status) }}</span></td>
                <td class="reason">{{ o.reason || '—' }}</td>
                <td class="r">
                  <NtButton
                    v-if="!auth.isViewer() && canCancelOrder(o.status)"
                    size="sm"
                    variant="quiet"
                    :loading="cancelBusyId === o.id"
                    @click="cancelOneOrder(o.id)"
                  >撤单</NtButton>
                  <span v-else class="muted">—</span>
                </td>
              </tr>
            </tbody>
          </table>
          <p v-else class="nd-blank">当前账本没有委托记录。</p>
        </template>

        <template v-else>
          <table v-if="intents.length" class="nd-tbl">
            <thead>
              <tr>
                <th scope="col">委托编号</th>
                <th scope="col">计划</th>
                <th scope="col">状态</th>
                <th scope="col">说明</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="it in (showAllIntents ? intents : intents.slice(0, 8))" :key="it.client_order_id + it.business_key">
                <td class="nd-mono">{{ it.client_order_id.slice(0, 18) }}</td>
                <td class="nd-mono">{{ it.plan_id || '手动单' }}</td>
                <td><span class="nd-state nd-mono">{{ it.state }}</span></td>
                <td class="reason">{{ it.reason || '—' }}</td>
              </tr>
            </tbody>
          </table>
          <p v-if="intents.length > 8" class="more">
            <button type="button" class="nd-link" @click="showAllIntents = !showAllIntents">
              {{ showAllIntents ? '收起到 8 条' : `展开全部 ${intents.length} 条` }}
            </button>
          </p>
          <p v-else-if="!intents.length" class="nd-blank">没有执行意图记录。</p>
        </template>
      </section>
    </div>

    <!-- 右栏：漏选归因 -->
    <aside class="nd-pane" aria-label="漏选归因">
      <section class="nd-sec">
        <header class="nd-sec__head">
          <h2 class="nd-sec__title">漏选归因</h2>
          <span class="nd-sec__hint">{{ missWindowLabel }} · 共 <span class="nd-mono">{{ missedCount }}</span> 只</span>
          <div class="nd-sec__meta">
            <button type="button" class="nd-link" @click="emit('open-panel', 'signals')">信号中枢</button>
          </div>
        </header>
        <ul v-if="missedGroups.length" class="miss">
          <li v-for="g in missedGroups" :key="g.reason" class="miss__row">
            <div class="miss__top">
              <span class="miss__label">{{ g.label }}</span>
              <span class="nd-mono miss__count">{{ g.count }} 只</span>
            </div>
            <div class="nd-bar miss__bar"><i :style="{ width: `${Math.max(4, Math.round((g.count / maxGroupCount) * 100))}%` }" /></div>
            <div v-if="g.rows.length" class="miss__samples">
              <button
                v-for="row in g.rows.slice(0, 4)"
                :key="row.symbol + row.strategy"
                type="button"
                class="sample"
                :title="`规则分 ${row.ruleScore ?? '—'}，打开信号中枢核查`"
                @click="emit('open-panel', 'signals', { symbol: row.symbol })"
              >
                <SymbolName :code="row.symbol" mode="inline" :clickable="false" />
                <span class="nd-mono">{{ row.ruleScore ?? '—' }}</span>
              </button>
            </div>
          </li>
        </ul>
        <p v-else class="nd-blank">没有漏选记录。</p>
      </section>
    </aside>
  </div>
</template>

<style scoped>
/* 顶带：档位格稍宽，其余等分 */
.band {
  display: grid;
  grid-template-columns: minmax(0, 1.4fr) minmax(0, 1fr) minmax(0, 1fr);
}

.band__cell {
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 12px;
  padding: 16px var(--nt-gutter, 20px);
}

.band__cell + .band__cell {
  border-left: 1px solid var(--nt-border-1);
}

.band__head {
  display: flex;
  align-items: center;
  gap: 8px 12px;
  min-width: 0;
}

.band__head .nd-tag {
  margin-left: auto;
}

.band__note {
  margin: 0;
  font-size: var(--nt-fs-caption);
  line-height: 20px;
  color: var(--nt-text-3);
  text-wrap: pretty;
}

.band__foot {
  margin-top: auto;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  font-size: var(--nt-fs-caption);
}

.modes {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 4px;
}

.mode {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 4px;
  min-width: 0;
  padding: 8px 12px 12px;
  border: 0;
  border-radius: var(--nt-radius-m);
  background: var(--nt-bg-2);
  color: var(--nt-text-3);
  font: inherit;
  font-size: var(--nt-fs-caption);
  text-align: left;
  cursor: pointer;
  transition: background var(--nt-transition);
}

.mode strong {
  font-size: var(--nt-fs-panel);
  font-weight: 600;
  color: var(--nt-text-2);
}

.mode:hover:not(:disabled) {
  background: var(--nt-bg-3);
}

.mode[aria-pressed='true'] {
  background: var(--nt-accent-soft);
  box-shadow: inset 0 0 0 1px var(--nt-accent-border);
  color: var(--nt-text-1);
}

.mode[aria-pressed='true'] strong {
  color: var(--nt-accent);
}

.mode:disabled {
  cursor: not-allowed;
}

.mode:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.admit {
  display: flex;
  align-items: baseline;
  gap: 4px;
}

.admit__big {
  font-size: var(--nt-fs-hero);
  line-height: 32px;
  font-weight: 600;
  letter-spacing: -0.02em;
  color: var(--nt-text-1);
}

.admit__unit {
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.admit__bar {
  height: 8px;
}

.admit__bar > i {
  background: var(--nt-success);
}

.chan {
  margin: 0;
  padding: 0;
  list-style: none;
  display: grid;
  gap: 8px;
}

.chan li {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  font-size: var(--nt-fs-caption);
}

.chan__st {
  color: var(--nt-text-3);
}

.sym {
  display: flex;
  flex-direction: column;
  gap: 0;
}

.sym__sub {
  font-size: var(--nt-fs-micro);
  line-height: 16px;
  color: var(--nt-text-3);
}

.acts {
  display: inline-flex;
  gap: 8px;
}

.reason {
  max-width: 320px;
  overflow: hidden;
  text-overflow: ellipsis;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.muted {
  color: var(--nt-text-3);
}

.more {
  margin: 0;
  padding: 12px var(--nt-gutter, 20px);
  border-top: 1px solid var(--nt-border-0);
}

.miss {
  margin: 0;
  padding: 0 var(--nt-gutter, 20px) 16px;
  list-style: none;
}

.miss__row {
  display: grid;
  gap: 8px;
  padding: 12px 0;
  border-top: 1px solid var(--nt-border-0);
}

.miss__top {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 12px;
}

.miss__label {
  font-size: var(--nt-fs-body);
  font-weight: 500;
  color: var(--nt-text-1);
}

.miss__count {
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
}

/* 只有最大的一类用预警色，其余中性灰，避免整栏一片黄 */
.miss__bar > i {
  background: var(--nt-text-3);
}

.miss__row:first-child .miss__bar > i {
  background: var(--nt-warn);
}

.miss__samples {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}

.sample {
  display: inline-flex;
  align-items: baseline;
  gap: 8px;
  height: 24px;
  padding: 0 8px;
  border: 0;
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-2);
  color: var(--nt-text-1);
  font: inherit;
  font-size: var(--nt-fs-caption);
  line-height: 24px;
  cursor: pointer;
}

.sample .nd-mono {
  color: var(--nt-text-3);
}

.sample:hover {
  background: var(--nt-bg-3);
}

.sample:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

@media (max-width: 1279px) {
  .band {
    grid-template-columns: minmax(0, 1fr) minmax(0, 1fr);
  }

  .band__cell--modes {
    grid-column: 1 / -1;
    border-bottom: 1px solid var(--nt-border-1);
  }

  .band__cell:nth-child(2) {
    border-left: 0;
  }
}

@media (max-width: 879px) {
  .band {
    grid-template-columns: minmax(0, 1fr);
  }

  .band__cell + .band__cell {
    border-left: 0;
    border-top: 1px solid var(--nt-border-1);
  }
}
</style>
