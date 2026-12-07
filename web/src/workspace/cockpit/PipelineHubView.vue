<script setup lang="ts">
/**
 * ④ 数据管线拓扑（曜石 B4，2026-12-07 重排为一张舱面）：
 * 链路拓扑 + 计数 → 数据源明细表（按状态筛选）→ 数据质量工单。
 * 支持按域补采，以及跳到凭证配置与实时拓扑画布。
 */
import { computed, onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import {
  collectDomain,
  getQuality,
  getSourceCatalog,
  listSources,
  type DataSource,
  type QualityIssue,
  type SourceCatalog,
} from '@/api/datahub'
import { sourceStatus } from '@/display/source-rows'
import NtButton from '@/ui/NtButton.vue'
import NtErrorGuide from '@/ui/NtErrorGuide.vue'
import { useToast } from '@/ui/useToast'
import NtPipelineTopology from '@/viz/NtPipelineTopology.vue'
import { useAuthStore } from '@/stores/auth'
import { clock, datahubDomainLabel, messageOf, ratioPct } from '@/utils/format'

const emit = defineEmits<{ (e: 'open-panel', panelId: string): void }>()

const router = useRouter()
const auth = useAuthStore()
const toast = useToast()

const catalog = ref<SourceCatalog | null>(null)
const sources = ref<DataSource[]>([])
const quality = ref<QualityIssue[]>([])
const loading = ref(false)
const collecting = ref('')
const error = ref('')
const statusFilter = ref<'all' | 'issue' | 'live' | 'off'>('all')
const showAllSources = ref(false)

function domainOf(s: DataSource): string {
  return datahubDomainLabel(s.domain || s.kind)
}

const summary = computed(() => {
  const names = new Set(sources.value.map((s) => s.name))
  let ok = 0
  let down = 0
  for (const name of names) {
    const rows = sources.value.filter((r) => r.name === name)
    const states = rows.map((r) => sourceStatus(r))
    if (states.some((s) => s === 'live' || s === 'ok')) ok++
    else if (states.some((s) => s === 'down')) down++
  }
  return { total: names.size, ok, down }
})

const filterCounts = computed(() => {
  let issue = 0
  let live = 0
  let off = 0
  for (const s of sources.value) {
    const st = sourceStatus(s)
    if (st === 'live' || st === 'ok') live++
    else if (st === 'down' || st === 'stale') issue++
    else off++
  }
  return { all: sources.value.length, issue, live, off }
})

const filteredSources = computed(() =>
  sources.value.filter((s) => {
    const st = sourceStatus(s)
    if (statusFilter.value === 'live') return st === 'live' || st === 'ok'
    if (statusFilter.value === 'issue') return st === 'down' || st === 'stale'
    if (statusFilter.value === 'off') return st === 'off'
    return true
  }),
)

/** 源状态 → 中文与状态点颜色 */
function statusText(s: DataSource): string {
  const st = sourceStatus(s)
  return st === 'live' || st === 'ok' ? '在线' : st === 'stale' ? '滞后' : st === 'down' ? '异常' : '未启用'
}
function statusTone(s: DataSource): string {
  const st = sourceStatus(s)
  return st === 'live' || st === 'ok' ? 'nd-state--ok' : st === 'stale' ? 'nd-state--warn' : st === 'down' ? 'nd-state--danger' : ''
}

const visibleSources = computed(() => (showAllSources.value ? filteredSources.value : filteredSources.value.slice(0, 12)))

async function loadAll() {
  loading.value = true
  error.value = ''
  const [catRes, srcRes, qualRes] = await Promise.allSettled([
    getSourceCatalog(),
    listSources(),
    getQuality({ limit: 12 }),
  ])
  if (catRes.status === 'fulfilled') catalog.value = catRes.value
  if (srcRes.status === 'fulfilled') sources.value = srcRes.value
  if (qualRes.status === 'fulfilled') quality.value = qualRes.value
  if (catRes.status === 'rejected' && srcRes.status === 'rejected') {
    error.value = messageOf(srcRes.reason)
  }
  loading.value = false
}

async function runCollect(domain: string) {
  if (auth.isViewer() || collecting.value) return
  collecting.value = domain
  try {
    await collectDomain(domain)
    toast.success('已触发按域采集', `域：${datahubDomainLabel(domain)}`)
    await loadAll()
  } catch (err) {
    toast.error('触发采集失败', messageOf(err))
  } finally {
    collecting.value = ''
  }
}

onMounted(loadAll)
</script>

<template>
  <div class="nd-deck">
    <div v-if="error" class="nd-error">
      <NtErrorGuide :error="error" retry="重试" :retry-loading="loading" @retry="loadAll" />
    </div>

    <div class="nd-pane">
      <section class="nd-sec" aria-label="链路拓扑">
        <header class="nd-sec__head">
          <h2 class="nd-sec__title">链路拓扑</h2>
          <span class="nd-sec__hint">数据源 → 采集 → 总线 → 业务服务 → 存储，主备降级链按域展开</span>
          <div class="nd-sec__meta">
            <NtButton v-if="!auth.isViewer()" size="sm" :loading="collecting === 'daily_bar'" title="按域触发日线补采" @click="runCollect('daily_bar')">补采日线</NtButton>
            <NtButton v-if="!auth.isViewer()" size="sm" :loading="collecting === 'sector'" title="按域触发板块补采" @click="runCollect('sector')">补采板块</NtButton>
            <NtButton size="sm" variant="ghost" title="打开全链路实时运行拓扑监控画布" @click="router.push('/monitor')">实时画布</NtButton>
            <NtButton size="sm" variant="primary" title="凭证、启停与降级链配置" @click="emit('open-panel', 'datasource-center')">凭证与降级链</NtButton>
            <NtButton size="sm" :loading="loading" @click="loadAll">刷新</NtButton>
          </div>
        </header>

        <div class="nd-kpis kpis">
          <div class="nd-kpi">
            <div class="nd-kpi__k">源在线</div>
            <div class="nd-kpi__v">{{ summary.ok }}<small>/ {{ summary.total }}</small></div>
            <div class="nd-kpi__s">按源名去重</div>
          </div>
          <div class="nd-kpi">
            <div class="nd-kpi__k">离线 / 断路</div>
            <div class="nd-kpi__v" :class="{ warn: summary.down > 0 }">{{ summary.down }}</div>
            <div class="nd-kpi__s">取不到就留空，不拿 0 顶替</div>
          </div>
          <div class="nd-kpi">
            <div class="nd-kpi__k">异常 / 滞后条目</div>
            <div class="nd-kpi__v" :class="{ warn: filterCounts.issue > 0 }">{{ filterCounts.issue }}</div>
            <div class="nd-kpi__s">共 {{ filterCounts.all }} 条源记录</div>
          </div>
          <div class="nd-kpi">
            <div class="nd-kpi__k">质量工单</div>
            <div class="nd-kpi__v" :class="{ warn: quality.length > 0 }">{{ quality.length }}</div>
            <div class="nd-kpi__s">最近 12 条</div>
          </div>
        </div>

        <div class="topo">
          <NtPipelineTopology :catalog="catalog" :sources="sources" />
        </div>
      </section>

      <section class="nd-sec" aria-label="数据源">
        <header class="nd-sec__head">
          <h2 class="nd-sec__title">数据源</h2>
          <div class="nd-seg" role="group" aria-label="按状态筛选">
            <button type="button" class="nd-seg__btn" :aria-pressed="statusFilter === 'all'" @click="statusFilter = 'all'">全部<span class="nd-mono">{{ filterCounts.all }}</span></button>
            <button type="button" class="nd-seg__btn" :aria-pressed="statusFilter === 'issue'" @click="statusFilter = 'issue'">异常 / 滞后<span class="nd-mono">{{ filterCounts.issue }}</span></button>
            <button type="button" class="nd-seg__btn" :aria-pressed="statusFilter === 'live'" @click="statusFilter = 'live'">在线<span class="nd-mono">{{ filterCounts.live }}</span></button>
            <button type="button" class="nd-seg__btn" :aria-pressed="statusFilter === 'off'" @click="statusFilter = 'off'">未启用<span class="nd-mono">{{ filterCounts.off }}</span></button>
          </div>
          <div class="nd-sec__meta">
            <span class="nd-sec__hint">显示 <span class="nd-mono">{{ visibleSources.length }} / {{ filteredSources.length }}</span></span>
            <button v-if="filteredSources.length > 12" type="button" class="nd-link" @click="showAllSources = !showAllSources">
              {{ showAllSources ? '收起' : '展开全部' }}
            </button>
          </div>
        </header>
        <table v-if="visibleSources.length" class="nd-tbl">
          <thead>
            <tr>
              <th scope="col">数据源</th>
              <th scope="col">数据域</th>
              <th scope="col">状态</th>
              <th scope="col" class="r">成功率</th>
              <th scope="col" class="r">延迟</th>
              <th scope="col" class="r">最近成功</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="s in visibleSources" :key="s.id || `${s.name}-${s.domain || s.kind}`">
              <td class="name">{{ s.name }}</td>
              <td class="t2">{{ domainOf(s) }}</td>
              <td><span class="nd-state" :class="statusTone(s)">{{ statusText(s) }}</span></td>
              <td class="r nd-mono">{{ ratioPct(s.successRate, 1) }}</td>
              <td class="r nd-mono">{{ s.latencyMs != null ? `${Math.round(s.latencyMs)} ms` : '—' }}</td>
              <td class="r nd-mono t2">{{ s.lastAt ? clock(s.lastAt) : '未落库' }}</td>
            </tr>
          </tbody>
        </table>
        <p v-else class="nd-blank">{{ sources.length ? '当前筛选下没有数据源。' : '数据源目录还没返回。' }}</p>
      </section>

      <section class="nd-sec" aria-label="数据质量工单">
        <header class="nd-sec__head">
          <h2 class="nd-sec__title">数据质量工单</h2>
          <span class="nd-sec__hint nd-mono">{{ quality.length }} 条</span>
        </header>
        <table v-if="quality.length" class="nd-tbl">
          <thead>
            <tr>
              <th scope="col">数据域</th>
              <th scope="col">问题</th>
              <th scope="col" class="r">来源</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="q in quality.slice(0, 12)" :key="q.id">
              <td class="t2">{{ datahubDomainLabel(q.domain) }}</td>
              <td class="wrap">{{ q.message || q.checkName }}</td>
              <td class="r nd-mono t2">{{ q.source || '—' }}</td>
            </tr>
          </tbody>
        </table>
        <p v-else class="nd-blank">最近没有数据质量工单。</p>
      </section>
    </div>
  </div>
</template>

<style scoped>
.kpis {
  border-top: 1px solid var(--nt-border-0);
}

.nd-kpi__v.warn {
  color: var(--nt-warn);
}

.topo {
  padding: 8px var(--nt-gutter, 20px) 16px;
  border-top: 1px solid var(--nt-border-0);
}

.name {
  font-weight: 500;
}

.t2 {
  color: var(--nt-text-2);
}
</style>
