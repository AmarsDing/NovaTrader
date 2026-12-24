<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { cancelResearchJob, createResearchJob, listResearchJobs, type ResearchJob } from '@/api/research'
import { clock, messageOf, num, ratioPct } from '@/utils/format'
import NtBadge from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtErrorGuide from '@/ui/NtErrorGuide.vue'
import NtHint from '@/ui/NtHint.vue'
import NtInput from '@/ui/NtInput.vue'
import NtSelect, { type SelectOption } from '@/ui/NtSelect.vue'
import NtStatCard from '@/display/NtStatCard.vue'
import { createPageRefresh } from './page-refresh'
import { onPush, onResync, subscribe } from '@/ws/hub'
import AccountNavExport from './AccountNavExport.vue'
import PortfolioPreview from './PortfolioPreview.vue'

const jobs = ref<ResearchJob[]>([])
const ready = ref(false)
const loading = ref(false)
const writing = ref(false)
const error = ref('')
const selectedId = ref('')
const draftPrepared = ref(false)

function useNavInput(input: { inputJson: string; manifestId: string; asOf: string }) {
  draft.value.kind = 'performance'
  draft.value.manifest_id = input.manifestId
  draft.value.as_of = input.asOf
  draft.value.input_json = input.inputJson
  draftPrepared.value = true
}

const draft = ref({
  kind: 'performance',
  manifest_id: '',
  as_of: '',
  input_json: '',
  options_json: '{}',
  timeout_seconds: '60',
  seed: 0,
})

const selected = computed(() => jobs.value.find((j) => j.id === selectedId.value) ?? null)
const active = (j: ResearchJob) => ['queued', 'running'].includes(j.status)
const output = computed(() => {
  const v = selected.value?.result?.result
  return v && typeof v === 'object' && !Array.isArray(v) ? (v as Record<string, unknown>) : null
})
const metrics = computed(() => {
  const v = output.value?.metrics
  return v && typeof v === 'object' && !Array.isArray(v) ? (v as Record<string, unknown>) : null
})
const periodsText = computed(() => {
  const n = metrics.value ? num(metrics.value.return_periods) : null
  return n == null ? '观测期数未返回' : `共 ${n} 期观测`
})
const weights = computed(() => {
  const v = output.value?.weights
  return v && typeof v === 'object' && !Array.isArray(v)
    ? Object.entries(v).filter(([, n]) => typeof n === 'number')
    : []
})

const kinds: Record<string, string> = {
  performance: '费用后净值 · QuantStats',
  portfolio: '影子组合 · PyPortfolioOpt',
  vectorbt: '可选参数筛选 · vectorbt',
  jev_evaluate: 'Jev 标签评价',
  prediction_archive: '前瞻预测归档',
  prediction_evaluate: '预测样本外评价',
}

const kindOptions: SelectOption[] = Object.entries(kinds).map(([value, label]) => ({ value, label }))

const statuses: Record<string, string> = {
  queued: '排队',
  running: '运行中',
  succeeded: '已完成',
  unavailable: '依赖不可用',
  rejected: '输入被拒绝',
  failed: '失败',
  timed_out: '超时',
  cancelled: '已取消',
  unknown: '结果待核对',
}

function statusTone(st: string): 'success' | 'danger' | 'warn' | 'accent' | 'neutral' {
  if (st === 'succeeded') return 'success'
  if (st === 'failed' || st === 'rejected' || st === 'timed_out') return 'danger'
  if (st === 'queued' || st === 'running') return 'accent'
  if (st === 'unavailable' || st === 'unknown') return 'warn'
  return 'neutral'
}

let disposed = false
let timer: ReturnType<typeof setInterval> | undefined
let offPush: (() => void) | undefined
let offResync: (() => void) | undefined
let offSubscription: (() => void) | undefined

const refresh = createPageRefresh({
  key: () => 'research',
  pushIntervalMs: 2000,
  read: async () => {
    loading.value = true
    try {
      const list = await listResearchJobs()
      if (disposed) return false
      jobs.value = list
      ready.value = true
      error.value = ''
      return true
    } catch (e) {
      if (!disposed) {
        jobs.value = []
        ready.value = false
        error.value = messageOf(e)
      }
      return false
    } finally {
      if (!disposed) loading.value = false
    }
  },
})

async function create() {
  if (writing.value) return
  writing.value = true
  error.value = ''
  try {
    const input: unknown = JSON.parse(draft.value.input_json)
    const options: unknown = JSON.parse(draft.value.options_json)
    if (
      !input ||
      typeof input !== 'object' ||
      Array.isArray(input) ||
      !options ||
      typeof options !== 'object' ||
      Array.isArray(options)
    ) {
      throw new Error('输入和选项须为完整 JSON 对象')
    }
    if (!draft.value.manifest_id.trim() || !Number.isFinite(Date.parse(draft.value.as_of))) {
      throw new Error('请填写冻结数据集与明确的截止时刻')
    }
    const timeoutNum = Number.parseInt(String(draft.value.timeout_seconds), 10)
    const job = await createResearchJob({
      ...draft.value,
      timeout_seconds: Number.isFinite(timeoutNum) && timeoutNum > 0 ? Math.min(300, timeoutNum) : 60,
    })
    selectedId.value = job.id
    await refresh.refresh()
  } catch (e) {
    error.value = messageOf(e)
  } finally {
    writing.value = false
  }
}

async function cancel(j: ResearchJob) {
  if (writing.value) return
  writing.value = true
  try {
    await cancelResearchJob(j.id)
    await refresh.refresh()
  } catch (e) {
    error.value = messageOf(e)
  } finally {
    writing.value = false
  }
}

onMounted(() => {
  void refresh.refresh()
  offSubscription = subscribe('brain')
  offPush = onPush(async (msg) => {
    if (msg.metadata?.subject === 'sys.research' && !(await refresh.fromPush())) throw new Error('研究状态尚未恢复')
  })
  offResync = onResync(['brain'], async () => {
    if (!(await refresh.refresh())) throw new Error('研究状态尚未恢复')
  })
  timer = setInterval(() => {
    if (!document.hidden && jobs.value.some(active)) void refresh.refresh()
  }, 5000)
})

onBeforeUnmount(() => {
  disposed = true
  refresh.dispose()
  offPush?.()
  offResync?.()
  offSubscription?.()
  if (timer) clearInterval(timer)
})
</script>

<template>
  <section class="nt-terminal-card research" aria-label="隔离研究任务">
    <header class="nt-card-head research-head">
      <div class="nt-card-head__left">
        <h2 class="nt-card-head__title">研究任务与产物</h2>
        <span class="nt-card-head__meta nt-tabular">
          {{ ready ? `${jobs.length} 任务` : '— 任务' }}
        </span>
      </div>
      <div class="nt-card-head__actions">
        <NtButton size="sm" variant="quiet" :loading="loading" @click="refresh.refresh()">核对任务</NtButton>
        <NtHint text="冻结数据 → 有界研究 → 结果核验。研究产物可供审阅，策略晋级和交易授权另行核验。" />
      </div>
    </header>

    <div class="research-body">
      <NtErrorGuide :error="error" />
      <p v-if="!ready" class="research-status">研究任务尚未核验。</p>
      <p v-else-if="!jobs.length" class="research-status">当前没有研究任务。</p>

      <div v-if="jobs.length" class="research-grid">
        <div class="job-list">
          <button
            v-for="j in jobs"
            :key="j.id"
            type="button"
            class="job-item"
            :class="{ selected: selectedId === j.id }"
            @click="selectedId = j.id"
          >
            <div class="job-item__top">
              <b>{{ kinds[j.kind] || j.kind }}</b>
              <NtBadge :tone="statusTone(j.status)">{{ statuses[j.status] || j.status }}</NtBadge>
            </div>
            <small class="nt-tabular">{{ clock(j.createdAt) }} · v{{ j.revision }}</small>
          </button>
        </div>

        <article v-if="selected" class="result">
          <div class="result__head">
            <h3>{{ kinds[selected.kind] || selected.kind }}</h3>
            <NtBadge :tone="statusTone(selected.status)" dot>{{ statuses[selected.status] || selected.status }}</NtBadge>
          </div>
          <p v-if="selected.cancelRequested" class="warn">已请求取消，等待服务器停止与状态回执。</p>
          <p v-if="selected.reason" class="warn">{{ selected.reason }}</p>
          <div v-if="metrics" class="metrics">
            <NtStatCard label="费用后累计收益" :value="ratioPct(metrics.total_return)" :sub="periodsText" />
            <NtStatCard label="最大回撤" :value="ratioPct(metrics.max_drawdown)" sub="净值峰谷口径" />
            <NtStatCard label="Sharpe" :value="num(metrics.sharpe)?.toFixed(2) ?? '—'" :sub="periodsText" />
            <NtStatCard
              label="收益观测期数"
              :value="num(metrics.return_periods) == null ? '—' : String(metrics.return_periods)"
              sub="样本量"
            />
          </div>
          <template v-if="weights.length">
            <div class="weights-head">
              <strong>影子目标权重</strong>
              <NtHint text="仅目标权重参考；实际股数、可卖数量和最新风控尚未转换。" />
            </div>
            <table class="nd-tbl">
              <thead>
                <tr>
                  <th>标的</th>
                  <th class="r">目标权重</th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="[symbol, weight] in weights" :key="symbol">
                  <td class="nd-mono">{{ symbol }}</td>
                  <td class="r nd-mono">{{ ratioPct(weight) }}</td>
                </tr>
              </tbody>
            </table>
          </template>
          <p v-if="output?.solver_status" class="research-status">求解状态 {{ output.solver_status }}</p>
          <PortfolioPreview
            v-if="selected.kind === 'portfolio' && selected.status === 'succeeded'"
            :key="selected.id"
            :run-id="selected.id"
          />
          <details class="research-details">
            <summary>数据版本与结果依据</summary>
            <p>冻结数据集 {{ selected.manifestId }}</p>
            <code>{{ selected.manifestHash }}</code>
            <p>输入哈希 {{ selected.inputHash }}</p>
            <p>产物哈希 {{ selected.artifactHash || '尚未返回' }}</p>
            <pre v-if="selected.result">{{ JSON.stringify(selected.result, null, 2) }}</pre>
          </details>
          <div v-if="active(selected)" class="result__actions">
            <NtButton
              variant="danger"
              size="sm"
              :disabled="writing || selected.cancelRequested"
              @click="cancel(selected)"
            >
              请求取消
            </NtButton>
          </div>
        </article>
      </div>

      <AccountNavExport :manifest-id="draft.manifest_id" @use-input="useNavInput" />

      <details class="new-job" :open="draftPrepared">
        <summary>
          从已审核输入建立研究任务
          <NtHint text="输入须绑定数据集哈希和截止时刻。正式账户净值需完整估值、费用与显式基准；不能用信号分数代替。研究 worker 未启用时服务器会明确拒绝。" />
        </summary>
        <form class="job-form" @submit.prevent="create">
          <NtSelect v-model="draft.kind" label="研究能力" :options="kindOptions" />
          <NtInput v-model="draft.manifest_id" label="冻结 manifest_id" mono />
          <NtInput v-model="draft.as_of" label="截止时刻（含时区）" placeholder="2026-10-16T15:00:00+08:00" mono />
          <NtInput v-model="draft.timeout_seconds" label="墙钟预算（秒）" type="number" mono />
          <label class="wide json-field">
            <span>精确输入 JSON</span>
            <textarea v-model="draft.input_json" rows="6" spellcheck="false" required />
          </label>
          <label class="wide json-field">
            <span>研究选项 JSON</span>
            <textarea v-model="draft.options_json" rows="3" spellcheck="false" />
          </label>
          <div class="wide">
            <NtButton type="submit" variant="primary" :loading="writing">建立隔离研究任务</NtButton>
          </div>
        </form>
      </details>
    </div>
  </section>
</template>

<style scoped>
.research {
  margin-top: 12px;
}

.research-head {
  flex-wrap: nowrap;
  height: var(--nt-card-head-h, 34px);
}

.research-body {
  padding: 12px;
  display: grid;
  gap: 12px;
  background: var(--nt-data-bg);
}

.research-status {
  margin: 0;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
}

.research-grid {
  display: grid;
  grid-template-columns: minmax(200px, 280px) minmax(0, 1fr);
  gap: 12px;
}

.job-list {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.job-item {
  display: grid;
  text-align: left;
  gap: 4px;
  padding: 10px 12px;
  background: var(--nt-bg-1);
  color: var(--nt-text-1);
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  cursor: pointer;
}

.job-item.selected {
  border-color: var(--nt-accent);
  background: var(--nt-accent-soft);
}

.job-item__top {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}

.job-item small {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.result {
  min-width: 0;
  background: var(--nt-bg-1);
  border: 1px solid var(--nt-border-1);
  padding: 12px;
  border-radius: var(--nt-radius-s);
  display: grid;
  gap: 10px;
}

.result__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}

.result__head h3 {
  margin: 0;
  font-size: var(--nt-fs-panel);
}

.result__actions {
  display: flex;
  justify-content: flex-end;
}

.metrics {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(120px, 1fr));
  gap: 8px;
}

.weights-head {
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
}

.research-details,
.new-job {
  font-size: var(--nt-fs-caption);
}

summary {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  cursor: pointer;
  color: var(--nt-accent);
}

code,
pre {
  font: var(--nt-fs-caption) var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  overflow-wrap: anywhere;
  white-space: pre-wrap;
}

pre {
  max-height: 320px;
  overflow: auto;
  padding: 8px;
  border: 1px solid var(--nt-border-0);
  border-radius: var(--nt-radius-s);
  background: var(--nt-data-inset);
}

.job-form {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 12px;
  margin-top: 12px;
}

.json-field {
  display: flex;
  flex-direction: column;
  gap: 4px;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.json-field textarea {
  padding: 8px;
  background: var(--nt-field-bg, var(--nt-bg-0));
  color: var(--nt-text-1);
  border: 1px solid var(--nt-field-border, var(--nt-border-1));
  border-radius: var(--nt-radius-s);
  font: var(--nt-fs-caption) var(--nt-font-mono);
  resize: vertical;
}

.json-field textarea:focus-visible {
  outline: none;
  border-color: var(--nt-accent);
  box-shadow: 0 0 0 2px var(--nt-focus-ring);
}

.wide {
  grid-column: 1 / -1;
}

.warn {
  margin: 0;
  color: var(--nt-warn);
  font-size: var(--nt-fs-caption);
}

@media (max-width: 720px) {
  .research-grid,
  .job-form {
    grid-template-columns: 1fr;
  }
}
</style>
