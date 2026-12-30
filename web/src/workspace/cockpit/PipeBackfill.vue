<script setup lang="ts">
/**
 * 数据管线 ·「回补」区块（W2-TE 机构级 DataOps 升级）：
 * - 挂载即水合最近回补任务（listBackfills 优先，兼容 session 缓存任务 ID 兜底），附带真实可视化进度条；
 * - 接入 getKlineGaps() 近 5 日日线连续性检查与一键缺口修复，同时承接 qual-tbl 的单键修复入口；
 * - 任务轮询完成时向上 emit('completed', job) 触发中枢 refreshAll()；
 * - 移除 680px 人为表单宽度上限，完整铺满宽屏卡片；严守「没取到 ≠ 0」纪律与零裸色。
 */
import { computed, onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import {
  BACKFILL_DOMAINS,
  getBackfill,
  listBackfills,
  startBackfill,
  type BackfillJob,
} from '@/api/datahub'
import { ApiError } from '@/api/http'
import { getKlineGaps, type KlineGapDay, type KlineGapsSummary } from '@/api/market'
import { useAuthStore } from '@/stores/auth'
import NtBadge from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtHint from '@/ui/NtHint.vue'
import { messageOf } from '@/utils/format'
import { useBackendReachability, withOfflineSettlement } from '@/utils/offline-guard'
import { formatDate } from '@/utils/time'

export interface BackfillRepairPayload {
  domain: string
  startDate: string
  endDate: string
  symbols?: string[]
}

const SESSION_JOBS_KEY = 'nt_pipe_backfill_ids_v1'

const props = withDefaults(
  defineProps<{
    /** 由 PipelineHubView 统一透传的后端离线态，折叠冗余离线横幅与重复重试按钮。 */
    hubOffline?: boolean
    offlineReason?: string
  }>(),
  { hubOffline: false, offlineReason: '' },
)

const emit = defineEmits<{
  (e: 'completed', job: BackfillJob): void
}>()

const auth = useAuthStore()
const reach = useBackendReachability()

const effectiveOffline = computed(() => Boolean(props.hubOffline || reach.isOffline.value))
const submitDisabledReason = computed(() => {
  if (auth.isViewer()) return '只读角色不可发起回补'
  if (effectiveOffline.value) return '后端 DataHub 离线，待连接恢复后可发起回补'
  return ''
})

const form = reactive({
  domain: 'daily_bar',
  start: formatDate(new Date(Date.now() - 3 * 86_400_000)),
  end: formatDate(new Date()),
  symbols: '',
})
const jobs = ref<BackfillJob[]>([])
const jobsLoaded = ref(false)
const historyError = ref('')
let historyVersion = 0
const checkedDates = ref(false)
const dateError = computed(() =>
  checkedDates.value && (!form.start || !form.end || form.start > form.end)
    ? '开始日期必须早于或等于结束日期'
    : '',
)
const gaps = ref<KlineGapsSummary | null>(null)
const gapsLoaded = ref(false)
const busy = ref(false)
const hydrating = ref(false)
const err = ref('')

const timers = new Map<string, ReturnType<typeof setTimeout>>()
const pollFailures = new Map<string, number>()
const MAX_POLL_FAILURES = 3
const unmountCtrl = new AbortController()

function readSessionJobIds(): string[] {
  try {
    const raw = JSON.parse(sessionStorage.getItem(SESSION_JOBS_KEY) || '[]') as unknown
    return Array.isArray(raw) ? raw.filter((v): v is string => typeof v === 'string' && v.trim().length > 0).slice(0, 8) : []
  } catch {
    return []
  }
}

function saveSessionJobIds(list: BackfillJob[]) {
  try {
    const ids = list.map((j) => j.id).filter(Boolean).slice(0, 8)
    sessionStorage.setItem(SESSION_JOBS_KEY, JSON.stringify(ids))
  } catch {
    /* sessionStorage optional */
  }
}

function upsertJob(job: BackfillJob) {
  const next = [job, ...jobs.value.filter((x) => !job.id || x.id !== job.id)].slice(0, 10)
  jobs.value = next
  saveSessionJobIds(next)
}

function poll(id: string) {
  const previous = timers.get(id)
  if (previous) clearTimeout(previous)
  const t = setTimeout(async () => {
    timers.delete(id)
    const res = await withOfflineSettlement(() => getBackfill(id), {
      timeoutMs: 3000,
      signal: unmountCtrl.signal,
    })
    if (unmountCtrl.signal.aborted) return
    if (res.ok) {
      pollFailures.delete(id)
      const prev = jobs.value.find((x) => x.id === id)
      const j = res.data
      jobs.value = jobs.value.map((x) => (x.id === id ? j : x))
      saveSessionJobIds(jobs.value)
      if (j.status === 'pending' || j.status === 'running') {
        poll(id)
      } else if (j.status === 'success' && prev?.status !== 'success') {
        emit('completed', j)
        void loadGaps(true)
      }
      return
    }
    if (res.offline) {
      err.value = `${res.reason}（任务 #${id} 轮询已暂停）`
      return
    }
    const nextFail = (pollFailures.get(id) ?? 0) + 1
    pollFailures.set(id, nextFail)
    if (nextFail < MAX_POLL_FAILURES) {
      poll(id)
    } else {
      err.value = `任务 #${id} 进度查询连续失败，请点击刷新或重连后端`
    }
  }, 3000)
  timers.set(id, t)
}

async function listBackfillsApi(limit = 10): Promise<BackfillJob[]> {
  const out = await listBackfills(limit, { signal: unmountCtrl.signal })
  return Array.isArray(out) ? out : []
}

async function loadBackfills(force = false) {
  const version = ++historyVersion
  hydrating.value = true
  const opts = {
    timeoutMs: 3200,
    fastFailIfOffline: !force,
    signal: unmountCtrl.signal,
  }
  const res = await withOfflineSettlement(() => listBackfillsApi(10), opts)
  if (unmountCtrl.signal.aborted || version !== historyVersion) return

  if (res.ok) {
    hydrating.value = false
    historyError.value = ''
    jobs.value = res.data.slice(0, 10)
    jobsLoaded.value = true
    saveSessionJobIds(jobs.value)
    for (const j of jobs.value) {
      if (j.id && (j.status === 'pending' || j.status === 'running')) poll(j.id)
    }
    return
  }

  jobsLoaded.value = false
  historyError.value = `最近 10 条回补任务没取到（${res.reason}），请刷新重试。`
  // 若旧网关尚未开放 /api/datahub/backfills (404/405/501)，退化为按本会话已记录的任务 ID 逐个水合
  const status = res.error instanceof ApiError ? res.error.status : null
  if (!res.offline && (status === 404 || status === 405 || status === 501)) {
    historyError.value = `最近 10 条回补历史不可用（HTTP ${status}），仅能查询本会话记录。`
    const cachedIds = readSessionJobIds()
    if (cachedIds.length) {
      const results = await Promise.all(
        cachedIds.map((id) => withOfflineSettlement(() => getBackfill(id), opts)),
      )
      if (unmountCtrl.signal.aborted || version !== historyVersion) return
      const hydrated: BackfillJob[] = []
      for (const r of results) {
        if (r.ok) hydrated.push(r.data)
      }
      jobs.value = hydrated
      if (hydrated.length < cachedIds.length) {
        historyError.value += `本会话另有 ${cachedIds.length - hydrated.length} 条未能读取。`
      }
      for (const j of hydrated) {
        if (j.id && (j.status === 'pending' || j.status === 'running')) poll(j.id)
      }
    }
  }
  hydrating.value = false
}

async function loadGaps(force = false) {
  const res = await withOfflineSettlement(() => getKlineGaps(5, { signal: unmountCtrl.signal }), {
    timeoutMs: 3200,
    fastFailIfOffline: !force,
    signal: unmountCtrl.signal,
  })
  if (unmountCtrl.signal.aborted) return
  if (res.ok) {
    gaps.value = res.data
    gapsLoaded.value = true
  } else {
    gaps.value = null
    gapsLoaded.value = false
  }
}

async function reload(force = false) {
  await Promise.all([loadBackfills(force), loadGaps(force)])
}

async function submit() {
  err.value = ''
  checkedDates.value = true
  if (dateError.value || busy.value || submitDisabledReason.value) return
  busy.value = true
  try {
    const symbols = form.symbols
      .split(/[\s,，;；]+/)
      .map((s) => s.trim())
      .filter(Boolean)
    const res = await withOfflineSettlement(
      () =>
        startBackfill({
          domain: form.domain,
          startDate: form.start,
          endDate: form.end,
          symbols,
          requestedBy: auth.operatorName,
        }),
      {
        timeoutMs: 5000,
        fastFailIfOffline: false,
        signal: unmountCtrl.signal,
      },
    )
    if (!res.ok) {
      err.value = res.offline ? res.reason : messageOf(res.error)
      return
    }
    const job = res.data
    ++historyVersion
    hydrating.value = false
    upsertJob(job)
    if (job.id && (job.status === 'pending' || job.status === 'running')) {
      poll(job.id)
    } else if (job.status === 'success') {
      emit('completed', job)
      void loadGaps(true)
    }
  } finally {
    busy.value = false
  }
}

/** 从 K 线缺口条或质量工单表一键填充并发起回补修复。 */
async function repairGap(payload: BackfillRepairPayload) {
  if (auth.isViewer() || effectiveOffline.value || busy.value) return
  const validDomain = BACKFILL_DOMAINS.some((d) => d.value === payload.domain) ? payload.domain : 'daily_bar'
  form.domain = validDomain
  if (payload.startDate) form.start = payload.startDate
  if (payload.endDate) form.end = payload.endDate
  form.symbols = (payload.symbols ?? []).filter(Boolean).join(',')
  await submit()
}

function repairGapDay(day: KlineGapDay) {
  const targetSymbols = day.sample.length > 0 && day.sample.length >= day.missing ? day.sample : []
  void repairGap({
    domain: 'daily_bar',
    startDate: day.tradeDate,
    endDate: day.tradeDate,
    symbols: targetSymbols,
  })
}

const gapDays = computed<KlineGapDay[]>(() => {
  if (!gapsLoaded.value || !gaps.value?.found) return []
  return gaps.value.days.filter((d) => d.missing > 0)
})

function progressPct(j: BackfillJob): number | null {
  if (j.total > 0) return Math.min(100, Math.max(0, Math.round((j.done / j.total) * 100)))
  if (j.status === 'success') return 100
  return null
}

function progressTone(j: BackfillJob): 'ok' | 'danger' | 'accent' {
  if (j.status === 'success') return 'ok'
  if (j.status === 'failed') return 'danger'
  return 'accent'
}

onMounted(() => {
  void reload(false)
})

onBeforeUnmount(() => {
  unmountCtrl.abort()
  timers.forEach((t) => clearTimeout(t))
  timers.clear()
  pollFailures.clear()
})

defineExpose({ reload, repairGap })

const STATUS: Record<string, string> = { pending: '排队中', running: '进行中', success: '完成', failed: '失败' }
function domainLabel(v: string): string {
  return BACKFILL_DOMAINS.find((d) => d.value === v)?.label || v
}
</script>

<template>
  <section class="nt-terminal-card bf-card" aria-label="数据回补">
    <header class="nt-card-head bf-head">
      <div class="nt-card-head__left">
        <h2 class="nt-card-head__title">数据回补</h2>
        <NtHint text="按日期从源头重抓指定数据域。挂载自动水合历史回补任务并核验近 5 日日线缺口；标的留空为全市场，回补完成后自动刷新中枢状态。" />
      </div>
      <div class="nt-card-head__actions">
        <span class="nt-card-head__meta">
          {{ jobsLoaded ? `${jobs.length} 任务` : jobs.length ? `已知 ${jobs.length} 任务` : '— 任务' }}
        </span>
        <NtButton v-if="!hubOffline" size="sm" variant="quiet" :loading="hydrating" @click="reload(true)">刷新</NtButton>
      </div>
    </header>

    <div class="bf-body">
      <!-- K 线连续性缺口核验与一键修复条 -->
      <div class="bf-gaps" role="region" aria-label="日线连续性缺口">
        <div class="bf-gaps__head">
          <span class="bf-gaps__title">近 5 日日线连续性</span>
          <template v-if="!gapsLoaded">
            <NtBadge tone="neutral" dot>缺口未核验 (—)</NtBadge>
          </template>
          <template v-else-if="gapDays.length">
            <NtBadge tone="warn" dot>发现 {{ gapDays.length }} 日缺口 · 共缺 {{ gaps?.missingTotal ?? '—' }} 条</NtBadge>
          </template>
          <template v-else>
            <NtBadge tone="success" dot>无缺口（已核验）</NtBadge>
          </template>
        </div>
        <div v-if="gapDays.length" class="bf-gaps__list">
          <div v-for="day in gapDays" :key="day.tradeDate" class="bf-gap-chip">
            <span class="nd-mono">{{ day.tradeDate }}</span>
            <span class="bf-gap-chip__cnt nt-tabular">缺 {{ day.missing }}/{{ day.universe }}</span>
            <NtButton
              size="sm"
              variant="quiet"
              :disabled="auth.isViewer() || effectiveOffline || busy"
              :disabled-reason="submitDisabledReason"
              @click="repairGapDay(day)"
            >
              一键修复
            </NtButton>
          </div>
        </div>
      </div>

      <form class="bf-form" @submit.prevent="submit">
        <label class="bf-field">
          <span class="bf-field__label">数据域</span>
          <select v-model="form.domain" class="bf-ctl" aria-label="数据域">
            <option v-for="d in BACKFILL_DOMAINS" :key="d.value" :value="d.value">{{ d.label }}</option>
          </select>
        </label>
        <label class="bf-field">
          <span class="bf-field__label">开始日期</span>
          <input v-model="form.start" type="date" class="bf-ctl nt-tabular" aria-label="开始日期" />
        </label>
        <label class="bf-field">
          <span class="bf-field__label">结束日期</span>
          <input v-model="form.end" type="date" class="bf-ctl nt-tabular" aria-label="结束日期" />
        </label>
        <label class="bf-field">
          <span class="bf-field__label">标的</span>
          <input
            v-model="form.symbols"
            type="text"
            class="bf-ctl nt-tabular"
            placeholder="留空全市场"
            aria-label="标的代码，逗号分隔"
          />
        </label>
        <div class="bf-submit">
          <NtButton
            type="submit"
            size="sm"
            variant="ghost"
            :loading="busy"
            :disabled="auth.isViewer() || effectiveOffline"
            :disabled-reason="submitDisabledReason"
          >
            发起回补
          </NtButton>
        </div>
      </form>

      <p v-if="dateError || err" class="bf-err" role="alert">{{ dateError || err }}</p>
      <p v-if="historyError && !effectiveOffline" class="bf-err" role="alert">{{ historyError }}</p>

      <div v-if="jobs.length" class="bf-table-wrap">
        <table class="nd-tbl bf-tbl">
          <thead>
            <tr>
              <th scope="col">任务</th>
              <th scope="col">日期区间</th>
              <th scope="col">进度</th>
              <th scope="col" class="r">落库行</th>
              <th scope="col">状态</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="j in jobs" :key="j.id || j.createdAt">
              <td>{{ domainLabel(j.domain) }} <span class="nd-mono t3">#{{ j.id || '—' }}</span></td>
              <td class="nd-mono t2">{{ j.startDate || '—' }} ~ {{ j.endDate || '—' }}</td>
              <td class="bf-prog-cell">
                <div class="bf-prog-row">
                  <div
                    class="bf-prog-track"
                    role="progressbar"
                    :aria-valuenow="progressPct(j) ?? undefined"
                    aria-valuemin="0"
                    aria-valuemax="100"
                  >
                    <i
                      class="bf-prog-fill"
                      :class="`bf-prog-fill--${progressTone(j)}`"
                      :style="{ width: `${progressPct(j) ?? 0}%` }"
                    />
                  </div>
                  <span class="nd-mono bf-prog-txt">
                    {{ j.total ? `${j.done}/${j.total}` : progressPct(j) != null ? `${progressPct(j)}%` : '—' }}
                  </span>
                </div>
              </td>
              <td class="r nd-mono">{{ j.status === 'success' || j.rows > 0 ? j.rows : '—' }}</td>
              <td>
                <span
                  class="nd-state"
                  :class="j.status === 'success' ? 'nd-state--ok' : j.status === 'failed' ? 'nd-state--danger' : 'nd-state--accent'"
                >
                  {{ STATUS[j.status] || j.status || '—' }}
                </span>
                <span v-if="j.error" class="t3 bf-job-err" :title="j.error">{{ j.error.slice(0, 36) }}</span>
              </td>
            </tr>
          </tbody>
        </table>
      </div>

      <div v-else-if="!historyError || effectiveOffline" class="bf-placeholder" :class="{ 'is-offline': effectiveOffline }" role="status">
        <span class="bf-placeholder__dot" aria-hidden="true" />
        <template v-if="effectiveOffline">
          <span class="nd-mono">—</span>
          <span>等待连接 · DataHub 恢复后可触发按域回补</span>
        </template>
        <span v-else-if="!jobsLoaded">{{ hydrating ? '正在读取回补任务…' : '回补任务没取到，不代表没有任务在跑；稍后刷新重试。仍可提交新的回补。' }}</span>
        <span v-else>暂无回补任务记录，选择数据域与日期区间或点击缺口修复即可触发。</span>
      </div>
    </div>
  </section>
</template>

<style scoped>
.bf-card {
  container: pipe-bf / inline-size;
}

.bf-head {
  flex-wrap: nowrap;
  height: var(--nt-card-head-h, 34px);
}

.bf-body {
  padding: 10px 12px 12px;
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  gap: 10px;
}

.bf-gaps {
  display: grid;
  gap: 6px;
  padding: 8px 10px;
  border: 1px solid var(--nt-border-0);
  border-radius: var(--nt-radius-s);
  background: var(--nt-data-inset);
}

.bf-gaps__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}

.bf-gaps__title {
  font-size: var(--nt-fs-micro);
  font-weight: 600;
  color: var(--nt-text-2);
}

.bf-gaps__list {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}

.bf-gap-chip {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 2px 4px 2px 8px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-1);
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-1);
}

.bf-gap-chip__cnt {
  color: var(--nt-warn);
}

.bf-form {
  display: grid;
  grid-template-columns: minmax(0, 1fr) repeat(2, minmax(132px, 1.25fr)) minmax(0, 1.1fr) max-content;
  align-items: end;
  gap: 8px;
  width: 100%;
}

@container pipe-bf (max-width: 620px) {
  .bf-form {
    grid-template-columns: repeat(3, minmax(0, 1fr));
  }
  .bf-field:last-of-type {
    grid-column: span 2;
  }
  .bf-submit {
    justify-content: flex-end;
  }
}

@container pipe-bf (max-width: 460px) {
  .bf-form {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }

  .bf-submit {
    grid-column: 1 / -1;
    display: flex;
    justify-content: flex-end;
  }
}

.bf-field {
  display: grid;
  gap: 4px;
  min-width: 0;
}

.bf-field__label {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  line-height: 1.2;
  white-space: nowrap;
}

.bf-ctl {
  width: 100%;
  min-width: 0;
  height: 28px;
  padding: 0 8px;
  border: 1px solid var(--nt-field-border, var(--nt-border-1));
  border-radius: var(--nt-radius-s);
  background: var(--nt-data-inset, var(--nt-bg-0));
  color: var(--nt-text-1);
  font-size: var(--nt-fs-caption);
  line-height: 1;
  transition: border-color var(--nt-dur-1, 120ms) var(--nt-ease, ease);
}

.bf-ctl:hover {
  border-color: var(--nt-border-2);
}

.bf-ctl:focus-visible {
  outline: none;
  border-color: var(--nt-accent);
  box-shadow: 0 0 0 2px var(--nt-focus-ring);
}

.bf-submit {
  display: flex;
  align-items: center;
  height: 28px;
}

.bf-err {
  margin: 0;
  padding: 6px 10px;
  border-radius: var(--nt-radius-s);
  border: 1px solid color-mix(in srgb, var(--nt-danger) 35%, transparent);
  background: var(--nt-danger-soft);
  font-size: var(--nt-fs-caption);
  color: var(--nt-danger);
}

.bf-table-wrap {
  overflow-x: auto;
  border: 1px solid var(--nt-border-0);
  border-radius: var(--nt-radius-s);
  background: var(--nt-data-bg);
}

.bf-tbl th,
.bf-tbl td {
  height: 30px;
  padding: 0 10px;
  font-size: var(--nt-fs-caption);
}

.bf-tbl th:first-child,
.bf-tbl td:first-child {
  padding-left: 10px;
}

.bf-tbl th:last-child,
.bf-tbl td:last-child {
  padding-right: 10px;
}

.bf-prog-cell {
  min-width: 120px;
}

.bf-prog-row {
  display: flex;
  align-items: center;
  gap: 6px;
}

.bf-prog-track {
  flex: 1 1 auto;
  min-width: 56px;
  height: 5px;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-bg-2);
  overflow: hidden;
}

.bf-prog-fill {
  display: block;
  height: 100%;
  border-radius: var(--nt-radius-pill);
  transition: width var(--nt-dur-2, 200ms) var(--nt-ease, ease);
}

.bf-prog-fill--accent {
  background: var(--nt-accent);
}

.bf-prog-fill--ok {
  background: var(--nt-success);
}

.bf-prog-fill--danger {
  background: var(--nt-danger);
}

.bf-prog-txt {
  flex: none;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
}

.bf-job-err {
  margin-left: 6px;
  font-size: var(--nt-fs-micro);
}

.bf-placeholder {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 7px 10px;
  border: 1px solid var(--nt-border-0);
  border-radius: var(--nt-radius-s);
  background: var(--nt-data-inset);
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.bf-placeholder.is-offline {
  border-left: 2px solid var(--nt-warn);
}

.bf-placeholder__dot {
  width: 6px;
  height: 6px;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-border-2);
  flex-shrink: 0;
}

.bf-placeholder.is-offline .bf-placeholder__dot {
  background: var(--nt-warn);
}

.t2 {
  color: var(--nt-text-2);
}

.t3 {
  color: var(--nt-text-3);
}
</style>
