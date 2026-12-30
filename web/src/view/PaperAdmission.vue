<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { grantLive, revokeLive } from '@/api/admission'
import { getOpsReadiness, type ReadinessGate } from '@/api/ops'
import { useAdmissionStore } from '@/stores/admission'
import { useAuthStore } from '@/stores/auth'
import { clock, messageOf } from '@/utils/format'
import { openDeeplink } from '@/utils/deeplink'
import { blockingGaps, gateItems, LIVE_GATE_ADVISORY } from '@/utils/preflight'
import { admissionDots } from '@/view/risk-scenario'
import NtButton from '@/ui/NtButton.vue'
import NtErrorGuide from '@/ui/NtErrorGuide.vue'
import NtHint from '@/ui/NtHint.vue'
import NtModal from '@/ui/NtModal.vue'
import NtTooltip from '@/ui/NtTooltip.vue'
import NtPreflightChecklist, { type PreflightItem } from '@/display/NtPreflightChecklist.vue'

const auth = useAuthStore()
/** FE-T4：准入信封唯一读口收编进 stores/admission（TradeView/下单条同源），本卡只做呈现。 */
const admission = useAdmissionStore()
const report = computed(() => admission.report)
const liveEnabled = computed(() => admission.liveEnabled)
const brokerConnected = computed(() => admission.brokerConnected)
const error = computed(() => admission.uncertain ? '授权结果待核对，请重新核验' : admission.error)
const busy = computed(() => admission.busy)
const sample = computed(() => {
  const latest = report.value?.latest_observation
  return latest && typeof latest.observed_at === 'string' && Number.isFinite(Date.parse(latest.observed_at)) ? latest : null
})
const coverage = computed(() => {
  const s = sample.value
  if (!s?.universe_known || !s.universe || s.fresh == null) return '样本范围未核实'
  return (100 * s.fresh / s.universe).toFixed(1) + '%'
})
let disposed = false

function refreshNow(): void {
  void admission.refresh()
}

/** 20 日响应式准入格（未核验时全中性填充，严守 没取到 ≠ 0） */
const dotSlots = computed(() => {
  const required = report.value?.required_days ?? 20
  const known = report.value ? admissionDots(report.value.days, required) : []
  const pad = Math.max(0, required - known.length)
  return [
    ...known.map((d) => ({ key: d.day, status: d.status, hint: d.hint })),
    ...Array.from({ length: pad }, (_, idx) => ({
      key: `empty-${idx}`,
      status: 'neutral',
      hint: report.value ? '尚无该日准入记录' : '准入证据未核验（没取到 ≠ 0）',
    })),
  ]
})

/* ---------- W3c 启用模态：实盘授权申请 + 收回（同件双态） ---------- */
const grantOpen = ref(false)
const granting = ref(false)
const grantError = ref('')
const gates = ref<ReadinessGate[]>([])
let grantFetchSeq = 0

async function openGrant() {
  if (auth.isViewer() || !auth.operatorName) return
  grantError.value = ''
  grantOpen.value = true
  gates.value = []
  const seq = ++grantFetchSeq
  try {
    const r = await getOpsReadiness()
    if (seq === grantFetchSeq && !disposed) gates.value = r.gates
  } catch {
    /* 就绪口不可达：提示行保持未证实，不锁申请 */
  }
}

const grantItems = computed<PreflightItem[]>(() => {
  const r = report.value
  const items: PreflightItem[] = [
    {
      key: 'run_evidence',
      label: '连续模拟运行证据',
      state: r ? (r.run_evidence_ready ? 'ok' : 'warn') : 'unknown',
      why: r ? (r.run_evidence_ready ? undefined : '连续合格交易日未满，服务端会拒绝授权') : '证据未读到——按未证实处理',
      progress: r ? { done: r.consecutive_days, total: r.required_days } : undefined,
    },
  ]
  for (const t of r?.other_required_evidence ?? []) {
    items.push({ key: `ore:${t}`, label: t, state: 'warn', blocking: false, why: '不构成授权前置，但长期缺失应保持人工审慎' })
  }
  items.push(...gateItems(gates.value, LIVE_GATE_ADVISORY))
  items.push({
    key: 'broker_channel',
    label: '文件单通道',
    state: brokerConnected.value ? 'ok' : 'warn',
    blocking: false,
    why: brokerConnected.value ? undefined : '通道未核平时不能发出新委托。可单独申请授权',
  })
  return items
})

const grantBlockText = computed(() => {
  if (admission.uncertain) return '结果待核对，请先刷新授权状态'
  if (auth.isViewer()) return '当前是查看角色，不能改实盘授权'
  if (!auth.operatorName) return '操作人身份缺失，不能留痕授权'
  const g = blockingGaps(grantItems.value)
  if (g.length) return g.map((i) => `${i.label}${i.why ? `：${i.why}` : ''}`).join('；')
  return ''
})

async function submitGrant(revokeMode: boolean) {
  if (granting.value || admission.uncertain || auth.isViewer() || !auth.operatorName) return
  granting.value = true
  grantError.value = ''
  try {
    const env = revokeMode ? await revokeLive(auth.operatorName) : await grantLive(auth.operatorName)
    admission.applyEnvelope(env)
    if (!disposed) grantOpen.value = false
  } catch (e) {
    grantError.value = '结果待核对，正在重新读取授权状态'
    const known = await admission.recheckMutation()
    if (known && admission.liveEnabled === !revokeMode) grantOpen.value = false
    grantError.value = known ? messageOf(e) : '结果待核对，请刷新授权状态后再操作'
  } finally {
    granting.value = false
  }
}

function onGuide(link: string) {
  grantOpen.value = false
  openDeeplink(link)
}

const reasons: Record<string, string> = {
  missing_session_slots: '盘中采样缺失',
  closing_proof_missing: '闭市对账证据缺失',
  trading_day_not_final: '当日尚未结算',
  account_unknown_or_stale: '账户快照缺失或陈旧',
  account_day_start_unknown: '日初基线未确认',
  ledger_or_reconciliation_unmatched: '账本对账未匹配',
  risk_unknown_or_stale: '风险状态未就绪或陈旧',
  killswitch_unknown_or_active: '急停状态未知或已触发',
  configuration_not_loaded: '配置加载版本未对齐',
  sim_mode_not_active: '未运行于 SIM 授权模式',
  unresolved_execution_identity: '存在原单待核对',
  outbox_unavailable_or_backlogged: '事件投递异常或积压',
  market_universe_unknown: '全市场覆盖基数未知',
  market_coverage_insufficient: '全市场覆盖不足',
  market_source_time_stale: '行情源时间陈旧',
  closing_market_evidence_missing: '收盘行情证据不足',
  market_source_unknown: '行情来源未确认',
  collection_dependency_error: '采样依赖读取失败',
  invalid_evidence_identity: '采样身份或哈希无效',
  collection_too_slow: '证据采集超时',
  future_evidence: '发现未来时刻证据',
}

onMounted(() => {
  admission.startPolling()
})
onBeforeUnmount(() => {
  disposed = true
})
</script>

<template>
  <section class="admission nt-terminal-card" aria-label="连续模拟运行证据">
    <header class="nt-card-head">
      <div class="nt-card-head__left">
        <h3 class="nt-card-head__title">连续模拟运行 · 准入证据</h3>
      </div>
      <div class="nt-card-head__actions">
        <NtButton size="sm" :loading="busy" @click="refreshNow">核验</NtButton>
        <NtButton
          v-if="report"
          size="sm"
          variant="primary"
          :disabled="auth.isViewer() || !auth.operatorName"
          :disabled-reason="auth.isViewer() ? '当前是查看角色，不能改实盘授权' : !auth.operatorName ? '操作人身份缺失，不能留痕授权' : ''"
          @click="void openGrant()"
          >{{ liveEnabled ? '实盘授权（已开）' : '实盘授权' }}</NtButton
        >
        <NtHint text="每 30 秒留证：盘中采样完整、行情覆盖与闭市对账均合格才计入一天，连续达标 20 个真实交易日方可申请放行实盘总闸与 L2/L3 实盘权限。" />
      </div>
    </header>

    <div class="admission__body">
      <NtErrorGuide :error="error" />
      <p v-if="!report" class="note">真实交易日证据尚未核验；连续合格天数未知。</p>
      <template v-else>
        <div class="headline">
          <strong>{{ report.consecutive_days }}<small> / {{ report.required_days }} 个连续合格交易日</small></strong>
          <span :class="{ ok: report.run_evidence_ready }">{{ report.run_evidence_ready ? '运行证据已达门槛' : '运行证据尚未达标' }}</span>
        </div>
        <p class="note">
          截至 {{ clock(report.evaluated_at) }} · 最近已闭市交易日 {{ report.latest_closed_trading_day }}。
        </p>
        <p v-if="sample" class="note">
          最近采样 {{ sample.observed_at.slice(0, 10) }} {{ clock(sample.observed_at) }}
          · 行情覆盖 {{ coverage }} · 未决意图 {{ sample.unresolved_intents ?? '未知' }}
          · 风控 {{ sample.risk_mode || '未知' }} · 急停{{ sample.kill_active == null ? '待核对' : sample.kill_active ? '已触发' : '未触发' }}
        </p>
      </template>

      <!-- 响应式 20 日准入进度格（未核验时保持中性填充） -->
      <ol class="admit__dots" aria-label="20日准入证据格">
        <li v-for="d in dotSlots" :key="d.key">
          <NtTooltip :text="d.hint">
            <span class="admit__dot" :class="`is-${d.status}`" tabindex="0" :aria-label="d.hint" />
          </NtTooltip>
        </li>
      </ol>

      <template v-if="report">
        <details>
          <summary>查看每日覆盖与阻断原因</summary>
          <div class="table-wrap">
            <table>
              <thead>
                <tr>
                  <th>交易日</th>
                  <th>合格采样</th>
                  <th>缺失 / 异常</th>
                  <th>闭市对账</th>
                  <th>结论 / 原因</th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="d in report.days" :key="d.trading_day">
                  <td>{{ d.trading_day }}</td>
                  <td>{{ d.healthy_slots }} / {{ d.required_slots }}</td>
                  <td>{{ d.missing_slots }} / {{ d.unhealthy_slots }}</td>
                  <td>{{ d.closing_proof ? '已核验' : '未核验' }}</td>
                  <td>
                    <b :class="{ good: d.status === 'qualified', bad: d.status !== 'qualified' && d.status !== 'running' }">{{
                      d.status === 'qualified' ? '合格' : d.status === 'running' ? '运行中' : '证据不足'
                    }}</b>
                    <p v-for="(n, reason) in d.reasons" :key="reason">{{ reasons[reason] || reason }} · {{ n }}</p>
                  </td>
                </tr>
              </tbody>
            </table>
          </div>
        </details>
        <p class="authority" :class="{ 'is-live': liveEnabled }">
          {{
            liveEnabled
              ? brokerConnected
                ? '实盘授权已开，柜台已核平。新委托仍需通过风控与运行证据检查。'
                : '实盘授权已开。柜台离线或尚未核平，当前禁止新委托。'
              : `实盘执行权限：未开放。运行天数达标后，仍需完成 ${report.other_required_evidence.join('、')}。`
          }}
        </p>
      </template>
    </div>

    <!-- W3c 启用模态：申请走清单前置检查（必堵=准入证据）；收回走审计开关确认（同件双态）。 -->
    <NtModal v-model:open="grantOpen" :title="liveEnabled ? '实盘授权（当前已开）' : '申请实盘授权'" width="520px">
      <template v-if="liveEnabled">
        <p class="note">
          收回走同一审计开关关闭：新实盘委托即刻 fail-closed；已提交委托按原编号继续处理，不会自动撤单。
        </p>
      </template>
      <template v-else>
        <p class="note">「必需」项未达不能提交，逐项核对下面状态；链路与通道为提示项，不以在线为准。</p>
        <NtPreflightChecklist :items="grantItems" title="实盘授权前置检查" @navigate="onGuide" />
      </template>
      <NtErrorGuide :error="grantError" />
      <NtButton v-if="admission.uncertain" size="sm" :loading="busy" @click="refreshNow">刷新授权状态</NtButton>
      <template #footer>
        <NtButton variant="quiet" size="sm" @click="grantOpen = false">先不处理</NtButton>
        <NtButton
          v-if="liveEnabled"
          size="sm"
          variant="danger"
          :loading="granting"
          :disabled="auth.isViewer() || !auth.operatorName"
          @click="void submitGrant(true)"
          >收回实盘授权</NtButton
        >
        <NtButton
          v-else
          size="sm"
          variant="primary"
          :loading="granting"
          :disabled="!!grantBlockText"
          :disabled-reason="grantBlockText"
          @click="void submitGrant(false)"
          >提交实盘授权申请</NtButton
        >
      </template>
    </NtModal>
  </section>
</template>

<style scoped>
.admission {
  margin-block: var(--nt-sp-2);
}

.admission__body {
  display: flex;
  flex-direction: column;
  gap: var(--nt-sp-2);
  padding: var(--nt-sp-3);
  min-width: 0;
}

.headline {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--nt-sp-3);
  flex-wrap: wrap;
}

.headline strong {
  font: var(--nt-fs-hero) var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  color: var(--nt-text-1);
}

small {
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
}

.headline span {
  font-size: var(--nt-fs-caption);
  color: var(--nt-warn);
}

.headline span.ok {
  color: var(--nt-text-2);
}

.admit__dots {
  display: grid;
  grid-template-columns: repeat(20, minmax(4px, 1fr));
  gap: 4px;
  margin: 0;
  padding: 0;
  list-style: none;
}

.admit__dots :deep(.nt-tip) {
  display: flex;
  width: 100%;
}

.admit__dot {
  display: block;
  width: 100%;
  height: 8px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-3);
}

.admit__dot.is-qualified {
  background: var(--nt-success);
}

.admit__dot.is-running {
  background: var(--nt-accent);
}

.admit__dot.is-incomplete {
  background: var(--nt-warn);
}

.admit__dot.is-neutral {
  background: var(--nt-bg-3);
}

.note,
.authority,
details {
  margin: 0;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
  line-height: 1.6;
}

.authority {
  padding: var(--nt-sp-2);
  border-left: 2px solid var(--nt-accent);
  background: var(--nt-data-inset);
}

.authority.is-live {
  border-left-color: var(--nt-danger);
}

summary {
  cursor: pointer;
  color: var(--nt-text-1);
}

.table-wrap {
  overflow-x: auto;
  margin-top: var(--nt-sp-2);
}

table {
  width: 100%;
  border-collapse: collapse;
  background: var(--nt-data-bg);
  white-space: nowrap;
}

th,
td {
  padding: var(--nt-sp-2);
  text-align: left;
  border-bottom: 1px solid var(--nt-border-0);
  vertical-align: top;
}

td p {
  margin: 0;
}

b {
  color: var(--nt-text-2);
}

b.good {
  color: var(--nt-accent);
}

b.bad {
  color: var(--nt-warn);
}
</style>
