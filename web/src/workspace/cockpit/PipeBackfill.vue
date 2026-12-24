<script setup lang="ts">
/**
 * 数据管线 ·「回补」区块（V3 机构级 DataOps 升级）：
 * - 表单严控在 max-width: 680px 单行紧凑网格内；
 * - 接入父级 hubOffline 统一连接态与 offline-guard，移除重复离线徽章与虚线框，
 *   使用 1px solid var(--nt-border-0) 实线内嵌提示条；
 * - 表单主按钮降级为 variant="ghost"（局部提交动作），不与中枢顶部唯一主操作 CTA 抢焦点；
 * - 只读角色及离线态均带明确禁用原因；严守「没取到 ≠ 0」。
 */
import { computed, onBeforeUnmount, reactive, ref } from 'vue'
import { BACKFILL_DOMAINS, getBackfill, startBackfill, type BackfillJob } from '@/api/datahub'
import NtButton from '@/ui/NtButton.vue'
import NtHint from '@/ui/NtHint.vue'
import { useAuthStore } from '@/stores/auth'
import { messageOf } from '@/utils/format'
import { useBackendReachability, withOfflineSettlement } from '@/utils/offline-guard'
import { formatDate } from '@/utils/time'

const props = withDefaults(
  defineProps<{
    /** 由 PipelineHubView 统一透传的后端离线态，折叠冗余离线横幅与重复重试按钮。 */
    hubOffline?: boolean
    offlineReason?: string
  }>(),
  { hubOffline: false, offlineReason: '' },
)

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
const busy = ref(false)
const err = ref('')

const timers = new Map<string, ReturnType<typeof setTimeout>>()
const pollFailures = new Map<string, number>()
const MAX_POLL_FAILURES = 3
const unmountCtrl = new AbortController()

function stopPoll(id: string) {
  const existing = timers.get(id)
  if (existing) {
    clearTimeout(existing)
    timers.delete(id)
  }
  pollFailures.delete(id)
}

function poll(id: string) {
  stopPoll(id)
  const t = setTimeout(async () => {
    timers.delete(id)
    const res = await withOfflineSettlement(() => getBackfill(id), {
      timeoutMs: 3000,
      signal: unmountCtrl.signal,
    })
    if (res.ok) {
      pollFailures.delete(id)
      const j = res.data
      jobs.value = jobs.value.map((x) => (x.id === id ? j : x))
      if (j.status === 'pending' || j.status === 'running') poll(id)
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

async function submit() {
  err.value = ''
  if (!form.start || !form.end || form.start > form.end) {
    err.value = '开始日期必须早于或等于结束日期'
    return
  }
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
    jobs.value = [job, ...jobs.value.filter((x) => !job.id || x.id !== job.id)].slice(0, 6)
    if (job.id && (job.status === 'pending' || job.status === 'running')) poll(job.id)
  } finally {
    busy.value = false
  }
}

onBeforeUnmount(() => {
  unmountCtrl.abort()
  timers.forEach((t) => clearTimeout(t))
  timers.clear()
  pollFailures.clear()
})

const STATUS: Record<string, string> = { pending: '排队中', running: '进行中', success: '完成', failed: '失败' }
function domainLabel(v: string): string {
  return BACKFILL_DOMAINS.find((d) => d.value === v)?.label || v
}
</script>

<template>
  <section class="nt-terminal-card bf-card" aria-label="数据回补">
    <header class="nt-card-head">
      <div class="nt-card-head__left">
        <h2 class="nt-card-head__title">数据回补</h2>
        <NtHint text="按日期从源头重抓指定数据域。标的留空为全市场，范围越大耗时越长；回补覆盖同日已落库记录，发起前请核对区间。" />
      </div>
      <div class="nt-card-head__actions">
        <span class="nt-card-head__meta">本会话 {{ jobs.length ? `${jobs.length} 任务` : '—' }}</span>
      </div>
    </header>

    <div class="bf-body">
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

      <p v-if="err" class="bf-err" role="alert">{{ err }}</p>

      <div v-if="jobs.length" class="bf-table-wrap">
        <table class="nd-tbl bf-tbl">
          <thead>
            <tr>
              <th scope="col">任务</th>
              <th scope="col">日期区间</th>
              <th scope="col" class="r">进度</th>
              <th scope="col" class="r">落库行</th>
              <th scope="col">状态</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="j in jobs" :key="j.id || j.createdAt">
              <td>{{ domainLabel(j.domain) }} <span class="nd-mono t3">#{{ j.id || '—' }}</span></td>
              <td class="nd-mono t2">{{ j.startDate || '—' }} ~ {{ j.endDate || '—' }}</td>
              <td class="r nd-mono">{{ j.total ? `${j.done}/${j.total}` : '—' }}</td>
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

      <div v-else class="bf-placeholder" :class="{ 'is-offline': effectiveOffline }" role="status">
        <span class="bf-placeholder__dot" aria-hidden="true" />
        <template v-if="effectiveOffline">
          <span class="nd-mono">—</span>
          <span>等待连接 · DataHub 恢复后可触发按域回补</span>
        </template>
        <span v-else>本次打开后尚未发起回补任务，选择数据域与日期区间即可触发。</span>
      </div>
    </div>
  </section>
</template>

<style scoped>
.bf-card {
  container: pipe-bf / inline-size;
}

.bf-body {
  padding: 10px 12px 12px;
  display: grid;
  gap: 10px;
}

.bf-form {
  display: grid;
  grid-template-columns: minmax(96px, 1fr) minmax(118px, 1.05fr) minmax(118px, 1.05fr) minmax(108px, 1.15fr) auto;
  align-items: end;
  gap: 8px;
  width: 100%;
  max-width: 680px;
}

@container pipe-bf (max-width: 540px) {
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
