<script setup lang="ts">
/**
 * ④ 数据管线拓扑（NovaTrader Next V2）：
 * 将 DataHub 的源目录、域降级链、健康态与质量问题收敛为一屏流向拓扑，
 * 支持一键按域补采与快速跳转至凭证配置面板。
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
  <div class="pipe-wrap">
    <NtErrorGuide :error="error" retry="重试" :retry-loading="loading" @retry="loadAll" />

    <section class="glass-card">
      <header class="card-head">
        <div class="title-group">
          <span class="icon-seat" aria-hidden="true">⛁</span>
          <div>
            <h2>多源数据采集与主备降级拓扑</h2>
            <p>
              源在线 <strong class="mono">{{ summary.ok }}/{{ summary.total }}</strong>
              · 离线/断路 <strong class="mono">{{ summary.down }}</strong>
              · 质量工单 <strong class="mono">{{ quality.length }}</strong>
            </p>
          </div>
        </div>

        <div class="head-actions">
          <NtButton v-if="!auth.isViewer()" size="sm" :loading="collecting === 'daily_bar'" @click="runCollect('daily_bar')">
            补采日线
          </NtButton>
          <NtButton v-if="!auth.isViewer()" size="sm" :loading="collecting === 'sector'" @click="runCollect('sector')">
            补采板块
          </NtButton>
          <NtButton size="sm" variant="primary" @click="emit('open-panel', 'datasource-center')">
            凭证与降级链配置 →
          </NtButton>
          <NtButton size="sm" variant="ghost" title="打开全链路实时运行拓扑监控画布" @click="router.push('/monitor')">
            实时拓扑画布 ↗
          </NtButton>
          <NtButton size="sm" :loading="loading" @click="loadAll">刷新</NtButton>
        </div>
      </header>

      <NtPipelineTopology :catalog="catalog" :sources="sources" />

      <div v-if="sources.length" class="src-section">
        <div class="src-toolbar">
          <div class="filter-bar">
            <button
              type="button"
              class="flt-chip"
              :class="{ active: statusFilter === 'all' }"
              @click="statusFilter = 'all'"
            >
              全部 ({{ filterCounts.all }})
            </button>
            <button
              type="button"
              class="flt-chip"
              :class="{ active: statusFilter === 'issue' }"
              @click="statusFilter = 'issue'"
            >
              异常/陈旧 ({{ filterCounts.issue }})
            </button>
            <button
              type="button"
              class="flt-chip"
              :class="{ active: statusFilter === 'live' }"
              @click="statusFilter = 'live'"
            >
              在线 ({{ filterCounts.live }})
            </button>
            <button
              type="button"
              class="flt-chip"
              :class="{ active: statusFilter === 'off' }"
              @click="statusFilter = 'off'"
            >
              未启用 ({{ filterCounts.off }})
            </button>
          </div>
          <div class="src-count mono">
            显示 {{ visibleSources.length }} / {{ filteredSources.length }} 条
            <button
              v-if="filteredSources.length > 12"
              type="button"
              class="expand-btn"
              @click="showAllSources = !showAllSources"
            >
              {{ showAllSources ? '收起' : `展开全部 ${filteredSources.length} 条` }}
            </button>
          </div>
        </div>

        <div class="src-grid">
          <div v-for="s in visibleSources" :key="s.id || `${s.name}-${s.domain || s.kind}`" class="src-card">
            <div class="src-card__top">
              <strong class="mono">{{ s.name }}</strong>
              <span class="st-dot" :class="`st-dot--${sourceStatus(s)}`">
                {{ sourceStatus(s) === 'live' ? '在线' : sourceStatus(s) === 'stale' ? '滞后' : sourceStatus(s) === 'down' ? '异常' : '未启用' }}
              </span>
            </div>
            <div class="src-card__meta mono">
              <span>域 {{ domainOf(s) }}</span>
              <span>成功率 {{ ratioPct(s.successRate, 0) }}</span>
            </div>
            <div class="src-card__foot mono">
              <span>延迟 {{ s.latencyMs != null ? `${Math.round(s.latencyMs)}ms` : '—' }}</span>
              <span>{{ s.lastAt ? clock(s.lastAt) : '未落库' }}</span>
            </div>
          </div>
        </div>
      </div>

      <div v-if="quality.length" class="qual-block">
        <h3>近期数据质量工单（{{ quality.length }}）</h3>
        <div class="qual-list">
          <div v-for="q in quality.slice(0, 6)" :key="q.id" class="qual-row">
            <span class="mono qual-dom">{{ datahubDomainLabel(q.domain) }}</span>
            <span class="qual-msg">{{ q.message || q.checkName }}</span>
            <span class="mono qual-src">{{ q.source || '—' }}</span>
          </div>
        </div>
      </div>
    </section>
  </div>
</template>

<style scoped>
.pipe-wrap {
  display: flex;
  flex-direction: column;
  gap: 12px;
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
  gap: 12px;
}

.title-group {
  display: flex;
  align-items: flex-start;
  gap: 12px;
}

.title-group h2 {
  margin: 0;
  font-size: var(--nt-fs-title);
  font-weight: 700;
  color: var(--nt-text-1);
}

.title-group p {
  margin: 2px 0 0;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.icon-seat {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 32px;
  height: 32px;
  flex-shrink: 0;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-accent-border);
  background: var(--nt-accent-soft);
  color: var(--nt-accent-2);
  font-size: var(--nt-fs-num-lg);
  line-height: 1;
}

.head-actions {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}

.src-section {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.src-toolbar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}

.filter-bar {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}

.flt-chip {
  padding: 4px 12px;
  border-radius: var(--nt-radius-pill);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-bg);
  color: var(--nt-text-2);
  font: inherit;
  font-size: var(--nt-fs-caption);
  cursor: pointer;
}

.flt-chip:hover {
  border-color: var(--nt-border-2);
  color: var(--nt-text-1);
}

.flt-chip.active {
  border-color: var(--nt-accent);
  background: var(--nt-accent-soft);
  color: var(--nt-accent);
}

.src-count {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.expand-btn {
  padding: 4px 8px;
  border-radius: var(--nt-radius-pill);
  border: 1px solid var(--nt-accent-border);
  background: var(--nt-accent-soft);
  color: var(--nt-accent);
  font: inherit;
  font-size: var(--nt-fs-micro);
  cursor: pointer;
}

.src-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(210px, 1fr));
  gap: 8px;
}

.src-card {
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: 8px 12px;
  border-radius: var(--nt-radius-m);
  background: var(--nt-data-inset);
  font-size: var(--nt-fs-caption);
}

.src-card__top,
.src-card__meta,
.src-card__foot {
  display: flex;
  justify-content: space-between;
  gap: 8px;
}

.src-card__top strong {
  color: var(--nt-text-1);
}

.src-card__meta {
  color: var(--nt-text-2);
}

.src-card__foot {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.st-dot {
  font-size: var(--nt-fs-micro);
  text-transform: uppercase;
}

.st-dot--live,
.st-dot--ok {
  color: var(--nt-success);
}

.st-dot--stale {
  color: var(--nt-warn);
}

.st-dot--down {
  color: var(--nt-danger);
}

.st-dot--off {
  color: var(--nt-text-3);
}

.qual-block h3 {
  margin: 0 0 8px;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.qual-list {
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.qual-row {
  display: grid;
  grid-template-columns: 96px minmax(0, 1fr) auto;
  align-items: baseline;
  gap: 8px;
  padding: 8px 12px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-data-inset);
  font-size: var(--nt-fs-caption);
}

.qual-dom {
  color: var(--nt-warn);
}

.qual-msg {
  color: var(--nt-text-1);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.qual-src {
  color: var(--nt-text-3);
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}
</style>
