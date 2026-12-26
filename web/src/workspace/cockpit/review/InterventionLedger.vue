<script setup lang="ts">
/** 干预成绩账本：照机器 / 实际 / 不做 三条线。数字全部来自后端结算；少于 30 次只列记录。 */
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { getAutonomyConfig, getInterventionLedger, updateAutonomyConfig, type AutonomyConfig, type InterventionLedger, type LedgerRow } from '@/api/hitl'
import { useAuthStore } from '@/stores/auth'
import NtButton from '@/ui/NtButton.vue'
import NtHint from '@/ui/NtHint.vue'
import { messageOf, pnlClass } from '@/utils/format'

const props = withDefaults(defineProps<{ book?: 'SIM' | 'LIVE' }>(), { book: 'SIM' })
const auth = useAuthStore()
const data = ref<InterventionLedger | null>(null)
const error = ref('')
const cfg = ref<AutonomyConfig | null>(null)
const volumePct = ref(20)
const pricePct = ref(0.5)
const saving = ref(false)
const notice = ref('')
let seq = 0

const ACTION: Record<string, string> = { approve: '批准', halve: '减半', adjust: '小幅修改', veto: '否决', timeout_cancel: '超时未下单' }

const concluded = computed(() => Boolean(data.value) && data.value!.verdict !== 'insufficient')
const lines = computed(() => [
  { key: 'machine', label: '完全照机器', value: data.value?.machine ?? null },
  { key: 'actual', label: '实际', value: data.value?.actual ?? null },
  { key: 'nothing', label: '完全不做', value: data.value?.nothing ?? null },
])

function yuan(v: number | null): string {
  if (v == null) return '—'
  return `${v > 0 ? '+' : ''}${Math.round(v).toLocaleString('zh-CN')} 元`
}

function change(r: LedgerRow): string {
  const from = `${r.machinePrice ?? '—'} × ${r.machineVolume ?? '—'}`
  return r.decidedVolume ? `${from} → ${r.decidedPrice ?? '—'} × ${r.decidedVolume}` : `${from} → 不下单`
}

async function load() {
  const mine = ++seq
  error.value = ''
  try {
    const [ledger, conf] = await Promise.all([getInterventionLedger(props.book), getAutonomyConfig().catch(() => null)])
    if (mine !== seq) return
    data.value = ledger
    cfg.value = conf
    if (conf) {
      volumePct.value = Math.round((conf.adjustVolumePct ?? 0.2) * 1000) / 10
      pricePct.value = Math.round((conf.adjustPricePct ?? 0.005) * 10000) / 100
    }
  } catch (err) {
    if (mine !== seq) return
    data.value = null
    error.value = messageOf(err)
  }
}

async function saveBounds() {
  if (saving.value || auth.isViewer()) return
  saving.value = true
  notice.value = ''
  try {
    const next = await updateAutonomyConfig({
      adjust_volume_pct: volumePct.value / 100,
      adjust_price_pct: pricePct.value / 100,
      actor: auth.operatorName,
      reason_code: 'adjust_bounds_update',
    })
    cfg.value = next
    notice.value = next.adjustEffectiveAt ? '已保存，放宽部分 10 分钟后生效' : '已保存，立即生效'
  } catch (err) {
    notice.value = `没有保存：${messageOf(err)}`
  } finally {
    saving.value = false
  }
}

watch(() => props.book, () => void load(), { immediate: true })
onBeforeUnmount(() => {
  seq++
})
</script>

<template>
  <section class="iled" aria-label="干预成绩账本">
    <h3 class="iled__t">
      我的改动值多少钱
      <NtHint
        text="同一批机器建议，按同一口径算三种做法：完全照机器、实际、完全不做。都持有到第 5 个交易日收盘，扣佣金、印花税和过户费；涨停买不进、跌停卖不掉、成交量不够的部分不算成交。干预净贡献 = 实际 − 完全照机器。"
      />
    </h3>
    <p v-if="error" class="iled__muted" role="alert">账本没有返回：{{ error }}</p>
    <template v-else-if="data">
      <dl class="iled__lines">
        <div v-for="l in lines" :key="l.key">
          <dt>{{ l.label }}</dt>
          <dd class="mono">{{ yuan(l.value) }}</dd>
        </div>
        <div v-if="concluded">
          <dt>干预净贡献</dt>
          <dd class="mono" :class="pnlClass(data.net)">{{ yuan(data.net) }}</dd>
        </div>
      </dl>
      <p class="iled__verdict" data-testid="ledger-verdict">
        {{ data.verdictText }}<template v-if="concluded && data.netLow != null && data.netHigh != null">（{{ yuan(data.netLow) }} 到 {{ yuan(data.netHigh) }}）</template>
      </p>
      <p class="iled__muted">
        改动 {{ data.interventions ?? '—' }} 次，已结算 {{ data.settled ?? '—' }}，等到期 {{ data.pending ?? '—' }}，缺行情无法结算 {{ data.unresolved ?? '—' }}；原样批准 {{ data.approvals ?? '—' }} 次；超时未下单 {{ data.timeouts ?? '—' }} 次，不算你的判断
      </p>
      <div v-if="data.rows.length" class="iled__scroll">
        <table>
          <thead>
            <tr><th>时间</th><th>股票</th><th>决定</th><th>原建议 → 改后</th><th>照机器</th><th>实际</th><th>不做</th></tr>
          </thead>
          <tbody>
            <tr v-for="r in data.rows.slice(0, 20)" :key="r.id">
              <td class="mono">{{ r.at.slice(5, 10) }}</td>
              <td class="mono">{{ r.symbol }}</td>
              <td :title="r.reasonCode">{{ ACTION[r.action] ?? r.action }}</td>
              <td class="mono">{{ change(r) }}</td>
              <template v-if="r.status === 'settled'">
                <td class="mono" :title="r.machine?.note">{{ yuan(r.machine?.pnl ?? null) }}</td>
                <td class="mono" :title="r.actual?.note">{{ yuan(r.actual?.pnl ?? null) }}</td>
                <td class="mono">{{ yuan(r.nothing?.pnl ?? null) }}</td>
              </template>
              <td v-else colspan="3" class="iled__muted">{{ r.statusText }}</td>
            </tr>
          </tbody>
        </table>
      </div>
    </template>
    <p v-else class="iled__muted">正在读取账本</p>

    <div v-if="cfg" class="iled__cfg">
      <span>审批时可小幅修改：数量 ±</span>
      <input v-model.number="volumePct" type="number" min="0" max="50" step="1" aria-label="数量可调百分比" />
      <span>%，价格 ±</span>
      <input v-model.number="pricePct" type="number" min="0" max="2" step="0.1" aria-label="价格可调百分比" />
      <span>%</span>
      <NtButton size="sm" :loading="saving" :disabled="auth.isViewer()" @click="saveBounds">保存</NtButton>
      <span class="iled__muted">{{ notice || '放宽要等 10 分钟才生效，收紧立即生效' }}</span>
    </div>
  </section>
</template>

<style scoped>
.iled {
  display: grid;
  gap: 8px;
  min-width: 0;
  padding: 12px;
  border-bottom: 1px solid var(--nt-border-1);
}

.iled__t {
  margin: 0;
  font-size: var(--nt-fs-body);
}

.iled__lines {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(120px, 1fr));
  gap: 8px;
  margin: 0;
}

.iled__lines dt,
.iled__muted {
  margin: 0;
  color: var(--nt-text-3);
  font-size: var(--nt-fs-caption);
}

.iled__lines dd {
  margin: 0;
  font-size: var(--nt-fs-title);
}

.iled__verdict {
  margin: 0;
}

.iled__scroll {
  overflow-x: auto;
}

.iled table {
  width: 100%;
  border-collapse: collapse;
  font-size: var(--nt-fs-caption);
  white-space: nowrap;
}

.iled th,
.iled td {
  padding: 4px 8px 4px 0;
  border-bottom: 1px solid var(--nt-border-1);
  text-align: left;
}

.iled__cfg {
  display: flex;
  flex-wrap: wrap;
  gap: 4px 8px;
  align-items: center;
  font-size: var(--nt-fs-caption);
}

.iled__cfg input {
  width: 64px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  background: transparent;
  color: inherit;
  font: inherit;
}
</style>
