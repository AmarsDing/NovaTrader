<script setup lang="ts">
/**
 * 数据管线 ·「调度与到达」区块（V3 SLA 漂移与重试可观测性升级）：
 * - 新增「SLA 漂移」列（finishedAt - slot，按 s/m/h 展示），超过 5m 标 warn、超过 15m 标 danger 并高亮行；
 * - 同任务同时刻多次重试不再吞掉中间失败：合并展示末次状态同时保留历史尝试错误，渲染「1/3」尝试计数徽章与错误提示；
 * - 接入父级 hubOffline 统一连接态，折叠冗余离线框与重复重试按钮，改为 1px solid var(--nt-border-0) 紧凑行内占位；
 * - 严守「没取到 ≠ 0」：离线或缺失时刻一律显 —。
 */
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { listTaskRuns, type TaskRunView } from '@/api/journal'
import NtBadge from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtErrorGuide from '@/ui/NtErrorGuide.vue'
import NtHint from '@/ui/NtHint.vue'
import { clock } from '@/utils/format'
import { useBackendReachability, withOfflineSettlement } from '@/utils/offline-guard'
import { parseTime } from '@/utils/time'

type LoadState = 'loading' | 'ready' | 'offline' | 'error'
type SlaLevel = 'none' | 'ok' | 'warn' | 'danger'

const SLA_WARN_MS = 5 * 60_000
const SLA_DANGER_MS = 15 * 60_000
const DEFAULT_MAX_ATTEMPTS = 3

const props = withDefaults(
  defineProps<{
    /** 由 PipelineHubView 统一透传的后端离线态：隐藏卡片级重复重试按钮并收敛为单行占位。 */
    hubOffline?: boolean
    offlineReason?: string
  }>(),
  { hubOffline: false, offlineReason: '' },
)

const reach = useBackendReachability()
const runs = ref<TaskRunView[]>([])
const state = ref<LoadState>('loading')
const localOfflineReason = ref('')
const errorReason = ref('')
const date = ref('')
const scope = ref<'datahub' | 'all'>('datahub')
const refreshing = ref(false)
let activeCtrl: AbortController | null = null

const effectiveOffline = computed(() => state.value === 'offline' || (props.hubOffline && state.value !== 'ready'))

async function load(force = false) {
  activeCtrl?.abort()
  activeCtrl = new AbortController()
  const isFirst = state.value !== 'ready'
  if (isFirst) state.value = 'loading'
  refreshing.value = true
  errorReason.value = ''
  localOfflineReason.value = ''

  const res = await withOfflineSettlement(
    () => listTaskRuns('', scope.value === 'datahub' ? 'datahub.' : ''),
    {
      timeoutMs: 3200,
      fastFailIfOffline: !force,
      signal: activeCtrl.signal,
    },
  )

  refreshing.value = false
  if (activeCtrl.signal.aborted) return

  if (res.ok) {
    runs.value = res.data.runs
    date.value = res.data.date
    state.value = 'ready'
  } else if (res.offline) {
    runs.value = []
    date.value = ''
    localOfflineReason.value = res.reason
    state.value = 'offline'
  } else {
    runs.value = []
    date.value = ''
    errorReason.value = res.reason
    state.value = 'error'
  }
}

function switchScope(next: 'datahub' | 'all') {
  if (scope.value === next) return
  scope.value = next
  void load(false)
}

onMounted(() => {
  void load(false)
})

onBeforeUnmount(() => {
  activeCtrl?.abort()
  activeCtrl = null
})

defineExpose({ reload: load })

function parseSlotTime(slot: string, runDate: string): Date | null {
  const raw = String(slot || '').trim()
  if (!raw) return null
  const direct = parseTime(raw)
  if (direct) return direct
  const hm = raw.match(/^(\d{1,2}):(\d{2})(?::(\d{2}))?$/)
  if (hm && /^\d{4}-\d{2}-\d{2}$/.test(runDate)) {
    const hh = hm[1].padStart(2, '0')
    const mm = hm[2]
    const ss = hm[3] || '00'
    return parseTime(`${runDate} ${hh}:${mm}:${ss}`)
  }
  return null
}

function computeSlaDriftMs(slot: string, finishedAt: string, runDate: string): number | null {
  if (!slot || !finishedAt) return null
  const s = parseSlotTime(slot, runDate)
  const f = parseTime(finishedAt)
  if (!s || !f) return null
  return f.getTime() - s.getTime()
}

function slaLevelOf(ms: number | null): SlaLevel {
  if (ms == null) return 'none'
  if (ms >= SLA_DANGER_MS) return 'danger'
  if (ms >= SLA_WARN_MS) return 'warn'
  return 'ok'
}

function formatDrift(ms: number | null): string {
  if (ms == null || !Number.isFinite(ms)) return '—'
  const sign = ms > 0 ? '+' : ms < 0 ? '-' : ''
  const abs = Math.abs(ms)
  if (abs < 60_000) return `${sign}${(abs / 1000).toFixed(1)}s`
  if (abs < 3_600_000) return `${sign}${(abs / 60_000).toFixed(1)}m`
  return `${sign}${(abs / 3_600_000).toFixed(1)}h`
}

interface Row {
  key: string
  task: string
  slot: string
  attempts: number
  maxAttempts: number
  priorErrors: string[]
  status: string
  finishedAt: string
  durationMs: number | null
  slaDriftMs: number | null
  slaLevel: SlaLevel
  error: string
}

const rows = computed<Row[]>(() => {
  const grouped = new Map<string, TaskRunView[]>()
  for (const r of runs.value) {
    const key = `${r.taskName}|${r.slot}`
    const list = grouped.get(key)
    if (list) list.push(r)
    else grouped.set(key, [r])
  }

  const out: Row[] = []
  for (const [key, list] of grouped.entries()) {
    const sorted = [...list].sort((a, b) => a.attempt - b.attempt)
    const latest = sorted[sorted.length - 1]
    const attempts = Math.max(latest.attempt, sorted.length)
    const maxAttempts = Math.max(DEFAULT_MAX_ATTEMPTS, attempts)
    const priorErrors = sorted
      .slice(0, -1)
      .filter((a) => Boolean(a.error) || /fail|error/i.test(a.status))
      .map((a) => `#${a.attempt} (${STATUS[a.status] || a.status}): ${a.error || '执行失败'}`)
    const slaDriftMs = computeSlaDriftMs(latest.slot, latest.finishedAt, date.value)
    out.push({
      key,
      task: latest.taskName,
      slot: latest.slot,
      attempts,
      maxAttempts,
      priorErrors,
      status: latest.status,
      finishedAt: latest.finishedAt,
      durationMs: latest.durationMs,
      slaDriftMs,
      slaLevel: slaLevelOf(slaDriftMs),
      error: latest.error,
    })
  }
  return out.sort((a, b) => a.slot.localeCompare(b.slot))
})

const failed = computed(() => rows.value.filter((r) => /fail|error/i.test(r.status)).length)
const running = computed(() => rows.value.filter((r) => /running|pending/i.test(r.status)).length)
const slaBreaches = computed(() => rows.value.filter((r) => r.slaLevel === 'warn' || r.slaLevel === 'danger').length)

function tone(status: string): string {
  if (/success|ok|done/i.test(status)) return 'nd-state--ok'
  if (/fail|error/i.test(status)) return 'nd-state--danger'
  if (/running|pending/i.test(status)) return 'nd-state--accent'
  return ''
}

function attemptClass(r: Row): string {
  if (/fail|error/i.test(r.status) && r.attempts >= r.maxAttempts) return 'tr-att--danger'
  if (r.attempts > 1 || r.priorErrors.length > 0) return 'tr-att--warn'
  return ''
}

function attemptTitle(r: Row): string {
  const head = `第 ${r.attempts}/${r.maxAttempts} 次尝试`
  if (!r.priorErrors.length) return head
  return `${head}；前序异常：${r.priorErrors.join('；')}`
}

function driftTitle(r: Row): string {
  if (r.slaDriftMs == null) return '未到达或缺少计划时间戳，无法计算 SLA 漂移'
  const base = `到达时刻 − 计划时刻 = ${formatDrift(r.slaDriftMs)}`
  if (r.slaLevel === 'danger') return `${base}（严重超 SLA ≥15m）`
  if (r.slaLevel === 'warn') return `${base}（SLA 预警 ≥5m）`
  return `${base}（SLA 正常）`
}

const STATUS: Record<string, string> = {
  success: '完成',
  failed: '失败',
  running: '进行中',
  pending: '排队',
  skipped: '跳过',
}

function dur(ms: number | null): string {
  if (ms == null) return '—'
  if (ms < 60_000) return `${(ms / 1000).toFixed(1)}s`
  return `${(ms / 60_000).toFixed(1)}m`
}
</script>

<template>
  <section class="nt-terminal-card" aria-label="调度与到达">
    <header class="nt-card-head tr-head">
      <div class="nt-card-head__left">
        <h2 class="nt-card-head__title">调度与到达</h2>
        <NtHint text="今日定时任务执行台账：计划时刻、到达时刻、SLA 漂移（到达 − 计划，≥5m 预警 / ≥15m 严重超时）、耗时与重试次数（悬停查看历史失败原因）。" />
        <span v-if="state === 'ready'" class="nt-card-head__meta">
          {{ date || '今日' }} · {{ rows.length }} 次<template v-if="failed"> · <span class="danger">失败 {{ failed }}</span></template><template v-if="slaBreaches"> · <span class="warn">超时 {{ slaBreaches }}</span></template><template v-if="running"> · 进行中 {{ running }}</template>
        </span>
        <span v-else class="nt-card-head__meta">— 次</span>
      </div>
      <div class="nt-card-head__actions">
        <NtButton v-if="!hubOffline" size="sm" variant="quiet" :loading="refreshing" @click="load(true)">刷新</NtButton>
      </div>
    </header>
    <div class="nt-card-subbar tr-subbar">
      <div class="nd-seg" role="group" aria-label="任务范围">
        <button type="button" class="nd-seg__btn" :aria-pressed="scope === 'datahub'" @click="switchScope('datahub')">采集</button>
        <button type="button" class="nd-seg__btn" :aria-pressed="scope === 'all'" @click="switchScope('all')">全部</button>
      </div>
    </div>

    <div class="tr-body">
      <div v-if="effectiveOffline" class="tr-offline-inline" role="status">
        <span class="tr-offline-inline__dot" aria-hidden="true" />
        <span class="nd-mono">—</span>
        <span class="tr-offline-inline__txt">等待连接 · 调度到达台账暂不可核验</span>
        <span v-if="!hubOffline && (localOfflineReason || reach.reason.value)" class="tr-offline-inline__meta">
          {{ localOfflineReason || reach.reason.value }}
        </span>
        <button v-if="!hubOffline" type="button" class="nd-link" @click="load(true)">重试</button>
      </div>

      <div v-else-if="state === 'error'" class="tr-pad">
        <NtErrorGuide :error="errorReason" context="读取调度记录" retry="重试" :retry-loading="refreshing" @retry="load(true)" />
      </div>

      <div v-else-if="state === 'loading'" class="tr-loading">
        <NtBadge tone="neutral" dot>核验调度记录中…</NtBadge>
      </div>

      <div v-else-if="!rows.length" class="tr-empty">
        今日暂无调度执行记录（已核验 · 非交易日或未到计划触发时刻）。
      </div>

      <div v-else class="tr-scroll">
        <table class="nd-tbl tr-tbl">
          <thead>
            <tr>
              <th scope="col">任务</th>
              <th scope="col" class="r">计划</th>
              <th scope="col" class="r">到达</th>
              <th scope="col" class="r">SLA 漂移</th>
              <th scope="col" class="r">耗时</th>
              <th scope="col" class="r">尝试</th>
              <th scope="col">状态</th>
            </tr>
          </thead>
          <tbody>
            <tr
              v-for="r in rows"
              :key="r.key"
              :class="{
                'tr-row--sla-warn': r.slaLevel === 'warn',
                'tr-row--sla-danger': r.slaLevel === 'danger',
              }"
            >
              <td class="nd-mono tr-task" :title="r.task">{{ r.task }}</td>
              <td class="r nd-mono">{{ clock(r.slot) || r.slot || '—' }}</td>
              <td class="r nd-mono t2">{{ r.finishedAt ? clock(r.finishedAt) : '—' }}</td>
              <td
                class="r nd-mono"
                :class="r.slaLevel === 'danger' ? 'danger sla-bold' : r.slaLevel === 'warn' ? 'warn sla-bold' : 't2'"
                :title="driftTitle(r)"
              >
                {{ formatDrift(r.slaDriftMs) }}
              </td>
              <td class="r nd-mono">{{ dur(r.durationMs) }}</td>
              <td class="r">
                <span class="tr-att nd-mono" :class="attemptClass(r)" :title="attemptTitle(r)">
                  {{ r.attempts }}/{{ r.maxAttempts }}
                </span>
              </td>
              <td>
                <span class="nd-state" :class="tone(r.status)">{{ STATUS[r.status] || r.status || '—' }}</span>
                <span v-if="r.error" class="err" :title="r.error"> {{ r.error.slice(0, 32) }}</span>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </div>
  </section>
</template>

<style scoped>
.tr-head {
  flex-wrap: nowrap;
  height: var(--nt-card-head-h, 34px);
}

.tr-subbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  height: 28px;
  padding: 0 12px;
  border-bottom: 1px solid var(--nt-border-0);
  background: var(--nt-bg-1);
}

.tr-body {
  background: var(--nt-data-bg);
}

.tr-offline-inline {
  margin: 8px 12px;
  padding: 7px 10px;
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px 8px;
  border: 1px solid var(--nt-border-0);
  border-left: 2px solid var(--nt-warn);
  border-radius: var(--nt-radius-s);
  background: var(--nt-data-inset);
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.tr-offline-inline__dot {
  width: 6px;
  height: 6px;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-warn);
  flex-shrink: 0;
}

.tr-offline-inline__txt {
  color: var(--nt-text-2);
}

.tr-offline-inline__meta {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.tr-pad {
  padding: 10px 12px;
}

.tr-loading,
.tr-empty {
  padding: 12px;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.tr-scroll {
  max-height: 224px;
  overflow: auto;
}

.tr-tbl th {
  position: sticky;
  top: 0;
  z-index: 1;
  background: var(--nt-bg-1);
  height: 28px;
  padding: 0 7px;
  font-size: var(--nt-fs-micro);
}

.tr-tbl td {
  height: 30px;
  padding: 0 7px;
  font-size: var(--nt-fs-caption);
}

.tr-tbl th:first-child,
.tr-tbl td:first-child {
  padding-left: 12px;
}

.tr-tbl th:last-child,
.tr-tbl td:last-child {
  padding-right: 12px;
}

.tr-task {
  max-width: 152px;
  overflow: hidden;
  text-overflow: ellipsis;
}

.tr-row--sla-warn td:first-child {
  box-shadow: inset 2px 0 0 var(--nt-warn);
}

.tr-row--sla-danger td:first-child {
  box-shadow: inset 2px 0 0 var(--nt-danger);
}

.sla-bold {
  font-weight: 600;
}

.tr-att {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-width: 28px;
  height: 18px;
  padding: 0 5px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-2);
  color: var(--nt-text-2);
  font-size: var(--nt-fs-micro);
}

.tr-att--warn {
  background: var(--nt-warn-soft);
  color: var(--nt-warn);
}

.tr-att--danger {
  background: var(--nt-danger-soft);
  color: var(--nt-danger);
}

.danger {
  color: var(--nt-danger);
}

.warn {
  color: var(--nt-warn);
}

.t2 {
  color: var(--nt-text-2);
}

.err {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}
</style>
