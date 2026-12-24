<script setup lang="ts">
/**
 * 影子·自省·进化·准入·赛马面板（M07 + W4-E）。
 * 五个 tab：影子统计、赛马与归因（Live Arena + Override Alpha）、自省记录、进化提案（owner 审批）、模拟盘 20 交易日准入检查表。
 */
import { computed, onMounted, ref, watch } from 'vue'
import {
  approveProposal,
  getAdmission,
  getShadowStats,
  listIntrospections,
  listProposals,
  listStrategies,
  rejectProposal,
  runIntrospection,
  type Admission,
  type Introspection,
  type Proposal,
  type ShadowStats,
  type StrategyMeta,
} from '@/api/backtest'
import type { OverrideAlphaReport } from '@/api/hitl'
import { exportNav } from '@/api/nav'
import { getRegimeHistory, type RegimeSnapshot } from '@/api/regime'
import { getScoreVsPnl, type ScoreVsPnl } from '@/api/strategy'
import { useAuthStore } from '@/stores/auth'
import { useSymbolStore } from '@/stores/symbol'
import { navDayCache, navStats } from '@/view/review-depth'
import { formatDate } from '@/utils/time'
import { serverNow } from '@/utils/server-clock'
import NtBadge from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtErrorGuide from '@/ui/NtErrorGuide.vue'
import NtHint from '@/ui/NtHint.vue'
import NtInput from '@/ui/NtInput.vue'
import NtSelect from '@/ui/NtSelect.vue'
import NtStatCard from '@/display/NtStatCard.vue'
import NtTabs from '@/ui/NtTabs.vue'
import NtTable, { type NtTableColumn } from '@/ui/NtTable.vue'
import NtTimeline, { type TimelineEntry } from '@/display/NtTimeline.vue'
import { statusOf } from '@/ui/status-map'
import { withOfflineSettlement } from '@/utils/offline-guard'
import { clock, intText, messageOf, pnlClass, ratioPct } from '@/utils/format'
import { loadPanelPrefs, savePanelPrefs } from '@/utils/panel-prefs'
import InstitutionalMetricsStrip from '@/workspace/cockpit/review/InstitutionalMetricsStrip.vue'
import LiveArenaBoard from '@/workspace/cockpit/review/LiveArenaBoard.vue'
import OverrideAlphaCard from '@/workspace/cockpit/review/OverrideAlphaCard.vue'
import { buildInstitutionalSnapshot } from '@/workspace/cockpit/review/review-metrics'

const auth = useAuthStore()
const symbolStore = useSymbolStore()

// W3-2 面板偏好持久化：键版勿改，扩展 arena 页签兼容旧档。
const PREFS_KEY = 'nt.prefs.evolution.v1'
const PREFS_ALLOW = { tab: ['shadow', 'arena', 'intro', 'proposal', 'admission'], strategy: '*' } as const
const prefs = loadPanelPrefs(PREFS_KEY, PREFS_ALLOW)

const tab = ref(prefs.tab ?? 'shadow')
const loading = ref(false)
const offline = ref(false)
const offlineReason = ref('')
const error = ref('')

const shadow = ref<ShadowStats | null>(null)
const introspections = ref<Introspection[]>([])
const proposals = ref<Proposal[]>([])
const admission = ref<Admission | null>(null)
const strategies = ref<StrategyMeta[]>([])
const strategy = ref(prefs.strategy ?? '')
const overrideAlpha = ref<OverrideAlphaReport | null>(null)
const regimeHistory = ref<RegimeSnapshot[]>([])
const navDays = ref<Array<{ date: string; ret: number | null }>>([])
const scoreVsPnl = ref<ScoreVsPnl | null>(null)

const running = ref(false)
const actingId = ref('')

const institutionalSnapshot = computed(() =>
  buildInstitutionalSnapshot({
    shadow: shadow.value,
    scoreVsPnl: scoreVsPnl.value,
    overrideAlpha: overrideAlpha.value,
    regimeHistory: regimeHistory.value,
    navDays: navDays.value,
  }),
)

function inspectArenaSymbol(code: string) {
  if (code) symbolStore.setSymbol(code, 'evolution-arena')
}

async function loadInstitutionalExtras(force = false) {
  const today = formatDate(serverNow())
  const start = formatDate(new Date(serverNow() - 90 * 86_400_000))
  const opts = { timeoutMs: 1200, fastFailIfOffline: !force }
  const loadNav = async () => {
    if (!force && navDayCache.day === today && navDayCache.data.length) {
      return navStats(navDayCache.data).days
    }
    const r = await exportNav({ account: 'SIM', start_date: start, end_date: today, frequency: '1d' })
    const pts = r.report.points.map((p) => ({ date: p.date, equity: p.equity }))
    navDayCache.day = today
    navDayCache.data = pts
    return navStats(pts).days
  }

  const [regRes, navRes, scoreRes] = await Promise.all([
    withOfflineSettlement(() => getRegimeHistory({ days: 90 }), opts),
    withOfflineSettlement(() => loadNav(), opts),
    withOfflineSettlement(() => getScoreVsPnl(200), opts),
  ])
  if (regRes.ok) regimeHistory.value = regRes.data.items
  if (navRes.ok) navDays.value = navRes.data
  if (scoreRes.ok) scoreVsPnl.value = scoreRes.data
}

const admissionProgressPct = computed<number | null>(() => {
  const days = admission.value?.tradingDays
  const req = admission.value?.requiredDays ?? 20
  if (days == null || req <= 0) return null
  return Math.max(0, Math.min(100, Math.round((days / req) * 100)))
})

/* 影子统计：horizons（持有窗口）与 buckets（分数桶）两张表，都是比率口径。 */
interface HorizonRow extends Record<string, unknown> {
  horizon: number
  count: number | null
  avgReturn: number | null
  winRate: number | null
}
const horizonColumns: NtTableColumn<HorizonRow>[] = [
  { key: 'horizon', title: '持有窗口', align: 'right' },
  { key: 'count', title: '样本', align: 'right' },
  { key: 'avgReturn', title: '平均收益', align: 'right' },
  { key: 'winRate', title: '胜率', align: 'right' },
]
const horizonRows = computed<HorizonRow[]>(() =>
  (shadow.value?.horizons ?? []).map((h) => ({ ...h })).sort((a, b) => a.horizon - b.horizon),
)

interface BucketRow extends Record<string, unknown> {
  bucket: string
  count: number | null
  avgT1: number | null
  avgT3: number | null
  avgT5: number | null
}
const bucketColumns: NtTableColumn<BucketRow>[] = [
  { key: 'bucket', title: '分数桶' },
  { key: 'count', title: '样本', align: 'right' },
  { key: 'avgT1', title: 'T+1 均值', align: 'right' },
  { key: 'avgT3', title: 'T+3 均值', align: 'right' },
  { key: 'avgT5', title: 'T+5 均值', align: 'right' },
]
const bucketRows = computed<BucketRow[]>(() => (shadow.value?.buckets ?? []).map((b) => ({ ...b })))

const introEntries = computed<TimelineEntry[]>(() =>
  introspections.value.map((r) => ({
    id: r.id || r.tradeDate + r.book,
    time: r.tradeDate || clock(r.createdAt),
    title: `${r.book || '—'} · 窗口 ${r.windowDays ?? '—'} 日 · 样本 ${r.sampleCount ?? '—'} · 胜率 ${ratioPct(r.winRate)} · 漏选 ${r.missedCount ?? 0}`,
    body: r.note || r.triggerReason || '',
    tag: r.triggered ? statusOf('alert.triggered').text : '',
    tone: r.triggered ? 'warn' : 'neutral',
  })),
)

type ProposalRow = Proposal & Record<string, unknown>
const proposalColumns: NtTableColumn<ProposalRow>[] = [
  { key: 'title', title: '提案' },
  { key: 'strategy', title: '策略', mono: true },
  { key: 'status', title: '状态' },
  { key: 'createdAt', title: '提出时间', mono: true },
  { key: 'decidedAt', title: '决定时间', mono: true },
  { key: 'reason', title: '审批理由' },
]
const proposalRows = computed(() => proposals.value as unknown as ProposalRow[])

const pendingProposals = computed(() => proposals.value.filter((p) => p.status === 'pending'))
const decideReasons = ref<Record<string, string>>({})

interface ParamDiffRow {
  key: string
  base: number | null
  next: number | null
  changed: boolean
  [key: string]: unknown
}
const diffColumns: NtTableColumn<ParamDiffRow>[] = [
  { key: 'key', title: '参数', mono: true },
  { key: 'base', title: '当前值', align: 'right', mono: true },
  { key: 'next', title: '提案值', align: 'right', mono: true },
]
function diffRowsOf(p: Proposal): ParamDiffRow[] {
  const keys = [...new Set([...Object.keys(p.baseParams), ...Object.keys(p.params)])].sort()
  return keys.map((key) => {
    const base = Object.prototype.hasOwnProperty.call(p.baseParams, key) ? p.baseParams[key] : null
    const next = Object.prototype.hasOwnProperty.call(p.params, key) ? p.params[key] : null
    return { key, base, next, changed: base !== next }
  })
}

interface MetricDiffRow {
  key: string
  base: string
  next: string
  [key: string]: unknown
}
const metricColumns: NtTableColumn<MetricDiffRow>[] = [
  { key: 'key', title: '指标', mono: true },
  { key: 'base', title: '基线', align: 'right', mono: true },
  { key: 'next', title: '提案', align: 'right', mono: true },
]
function metricText(v: unknown): string {
  if (typeof v === 'number' && Number.isFinite(v)) return Math.abs(v) >= 100 ? v.toFixed(2) : String(Number(v.toFixed(4)))
  if (v == null) return '—'
  return String(v)
}
function metricRowsOf(p: Proposal): MetricDiffRow[] {
  const keys = [...new Set([...Object.keys(p.baseMetrics), ...Object.keys(p.newMetrics)])].sort()
  return keys
    .map((key) => ({ key, base: metricText(p.baseMetrics[key]), next: metricText(p.newMetrics[key]) }))
    .filter((row) => row.base !== '—' || row.next !== '—')
}

function proposalStatus(status: string | null | undefined) {
  if (status === 'approved') return statusOf('evolution.approved')
  if (status === 'rejected') return statusOf('evolution.rejected')
  if (status === 'pending' || !status) return statusOf('evolution.pending')
  return { text: status, tone: 'warn' as const }
}

async function loadAll(force = false) {
  loading.value = true
  error.value = ''
  const opts = { timeoutMs: 1200, fastFailIfOffline: !force }
  try {
    if (!strategies.value.length) {
      const stratRes = await withOfflineSettlement(() => listStrategies(), opts)
      if (stratRes.ok) {
        strategies.value = stratRes.data
        if (!strategy.value && strategies.value[0]) strategy.value = strategies.value[0].name
      } else if (stratRes.offline) {
        offline.value = true
        offlineReason.value = stratRes.reason
        return
      } else {
        error.value = stratRes.reason
      }
    }
    void loadInstitutionalExtras(force)
    const [s, i, p, a] = await Promise.all([
      withOfflineSettlement(() => getShadowStats(), opts),
      withOfflineSettlement(() => listIntrospections(), opts),
      withOfflineSettlement(() => listProposals(), opts),
      strategy.value
        ? withOfflineSettlement(() => getAdmission(strategy.value), opts)
        : Promise.resolve({ ok: true as const, status: 'ready' as const, data: null, offline: false as const, timedOut: false as const, error: null, reason: '' }),
    ])
    if (s.ok) shadow.value = s.data
    if (i.ok) introspections.value = i.data
    if (p.ok) proposals.value = p.data
    if (a.ok) admission.value = a.data

    const anyOk = s.ok || i.ok || p.ok || (strategy.value ? a.ok : false)
    const allOffline = !anyOk && s.offline && i.offline && p.offline
    if (allOffline) {
      offline.value = true
      offlineReason.value = s.reason || i.reason || p.reason
      return
    }
    if (anyOk) {
      offline.value = false
      offlineReason.value = ''
    }
    const firstErr = [s, i, p, a].find((res) => !res.ok && !res.offline)
    if (firstErr && !firstErr.ok) error.value = firstErr.reason
  } finally {
    loading.value = false
  }
}

async function runIntro() {
  if (auth.isViewer()) return
  running.value = true
  error.value = ''
  try {
    await runIntrospection()
    introspections.value = await listIntrospections()
  } catch (err) {
    error.value = messageOf(err)
  } finally {
    running.value = false
  }
}

async function decide(id: string, action: 'approve' | 'reject') {
  if (auth.isViewer()) return
  const reason = (decideReasons.value[id] ?? '').trim()
  if (!reason) {
    error.value = '请先填写审批理由（必填，写入审计）'
    return
  }
  actingId.value = id
  error.value = ''
  try {
    if (action === 'approve') await approveProposal(id, reason)
    else await rejectProposal(id, reason)
    delete decideReasons.value[id]
    proposals.value = await listProposals()
    if (strategy.value) admission.value = await getAdmission(strategy.value)
  } catch (err) {
    error.value = messageOf(err)
  } finally {
    actingId.value = ''
  }
}

watch(strategy, (value, previous) => {
  if (value && value !== previous) void loadAll()
})

watch([tab, strategy], () =>
  savePanelPrefs(PREFS_KEY, PREFS_ALLOW, { tab: tab.value, strategy: strategy.value }),
)

watch(
  strategies,
  (list) => {
    if (list.length && strategy.value && !list.some((item) => item.name === strategy.value)) {
      strategy.value = list[0].name
    }
  },
  { flush: 'sync' },
)

onMounted(() => void loadAll(false))
</script>

<template>
  <div class="nt-page">
    <header class="nt-head evo-head">
      <div class="evo-head__left">
        <h1 class="nt-title">影子 · 赛马 · 进化 · 准入</h1>
        <NtHint text="策略 7 阶段生命周期治理：影子单后验、Live Arena 多策略/模型赛马、Override Alpha 人机归因、自省与进化提案审批，以及连续 20 个真实交易日模拟盘准入闸门。" />
        <NtBadge v-if="offline" tone="warn">离线待同步</NtBadge>
        <NtBadge v-else tone="neutral">
          SIM <span class="mono">{{ admission?.tradingDays ?? '—' }}/{{ admission?.requiredDays ?? 20 }}d</span>
        </NtBadge>
        <NtBadge v-if="admission?.ready" :tone="statusOf('evolution.admitted').tone" dot>
          {{ statusOf('evolution.admitted').text }}
        </NtBadge>
      </div>
      <div class="evo-head__actions">
        <NtButton size="sm" :loading="loading" @click="loadAll(true)">{{ offline ? '手动重试' : '刷新' }}</NtButton>
      </div>
    </header>

    <div v-if="offline" class="nt-offline-state evo-offline">
      <div class="evo-offline__info">
        <span class="nt-offline-state__badge">离线待同步</span>
        <span class="nt-offline-state__meta">{{ offlineReason || '后端 admin 未连接，影子统计、自省与准入状态暂显示 —' }}</span>
      </div>
      <NtButton size="sm" variant="quiet" :loading="loading" @click="loadAll(true)">手动重试</NtButton>
    </div>

    <NtTabs
      v-model="tab"
      :items="[
        { value: 'shadow', label: '影子统计' },
        { value: 'arena', label: '赛马与归因' },
        { value: 'intro', label: '自省' },
        { value: 'proposal', label: '提案' },
        { value: 'admission', label: '准入' },
      ]"
    />

    <NtErrorGuide :error="error" />

    <section v-show="tab === 'shadow'" class="nt-panel">
      <h2 class="nt-panel__title">影子统计</h2>
      <div class="nt-cards">
        <NtStatCard label="信号总数" :value="intText(shadow?.total ?? null)" />
        <NtStatCard label="待后验" :value="intText(shadow?.pending ?? null)" />
        <NtStatCard
          label="窗口单调性"
          :value="shadow ? (shadow.monotonic ? '成立' : '不成立') : '—'"
          :tone="shadow ? (shadow.monotonic ? 'accent' : 'warn') : 'neutral'"
          sub="T+1/3/5 均值随窗口变长应当更好"
        />
      </div>
      <h3 class="sub">按持有窗口</h3>
      <NtTable :columns="horizonColumns" :rows="horizonRows" row-key="horizon" dense empty="还没有影子统计">
        <template #cell-horizon="{ row }">T+{{ row.horizon }}</template>
        <template #cell-count="{ row }">{{ row.count ?? '—' }}</template>
        <template #cell-avgReturn="{ row }">
          <span :class="pnlClass(row.avgReturn)">{{ ratioPct(row.avgReturn) }}</span>
        </template>
        <template #cell-winRate="{ row }">{{ ratioPct(row.winRate) }}</template>
      </NtTable>
      <h3 class="sub">按信号分数桶</h3>
      <NtTable :columns="bucketColumns" :rows="bucketRows" row-key="bucket" dense empty="还没有分数桶统计">
        <template #cell-count="{ row }">{{ row.count ?? '—' }}</template>
        <template #cell-avgT1="{ row }">
          <span :class="pnlClass(row.avgT1)">{{ ratioPct(row.avgT1) }}</span>
        </template>
        <template #cell-avgT3="{ row }">
          <span :class="pnlClass(row.avgT3)">{{ ratioPct(row.avgT3) }}</span>
        </template>
        <template #cell-avgT5="{ row }">
          <span :class="pnlClass(row.avgT5)">{{ ratioPct(row.avgT5) }}</span>
        </template>
      </NtTable>

      <div class="evo-inst">
        <InstitutionalMetricsStrip :snapshot="institutionalSnapshot" :offline="offline" compact title="28 项机构级指标 & Regime 矩阵" />
      </div>
    </section>

    <section v-show="tab === 'arena'" class="nt-panel evo-arena">
      <LiveArenaBoard compact @inspect-symbol="inspectArenaSymbol" />
      <OverrideAlphaCard compact @loaded="(rep) => { overrideAlpha = rep }" />
    </section>

    <section v-show="tab === 'intro'" class="nt-panel">
      <h2 class="nt-panel__title">
        自省记录
        <NtButton v-if="!auth.isViewer()" size="sm" :loading="running" @click="runIntro">立即执行</NtButton>
      </h2>
      <NtTimeline :items="introEntries" empty="还没有自省记录" />
    </section>

    <section v-show="tab === 'proposal'" class="nt-panel">
      <h2 class="nt-panel__title">进化提案</h2>
      <NtTable :columns="proposalColumns" :rows="proposalRows" row-key="id" dense empty="还没有进化提案">
        <template #cell-createdAt="{ row }">{{ clock(row.createdAt) }}</template>
        <template #cell-decidedAt="{ row }">{{ row.decidedAt ? clock(row.decidedAt) : '—' }}</template>
        <template #cell-reason="{ row }">{{ row.reason || '—' }}</template>
        <template #cell-status="{ row }">
          <NtBadge :tone="proposalStatus(row.status).tone">{{ proposalStatus(row.status).text }}</NtBadge>
        </template>
      </NtTable>

      <template v-if="pendingProposals.length">
        <h3 class="sub">待审批 · {{ pendingProposals.length }} 条</h3>
        <article v-for="p in pendingProposals" :key="p.id" class="pending__card">
          <header class="pending__head">
            <b class="pending__title">{{ p.title }}</b>
            <span class="pending__meta">{{ p.strategy || '—' }} · 提出 {{ clock(p.createdAt) }}</span>
          </header>
          <p v-if="p.body" class="pending__body">{{ p.body }}</p>
          <div class="pending__grids">
            <div class="pending__grid">
              <h4 class="pending__sub">参数改动</h4>
              <NtTable
                :columns="diffColumns"
                :rows="diffRowsOf(p)"
                row-key="key"
                dense
                empty="提案未携带参数（旧格式），无法对比"
              >
                <template #cell-base="{ row }">{{ row.base == null ? '（新增）' : row.base }}</template>
                <template #cell-next="{ row }">
                  <span :class="{ 'diff-changed': row.changed }">{{ row.next == null ? '（删除）' : row.next }}</span>
                </template>
              </NtTable>
            </div>
            <div class="pending__grid">
              <h4 class="pending__sub">指标对比（透传口径见提案正文）</h4>
              <NtTable
                :columns="metricColumns"
                :rows="metricRowsOf(p)"
                row-key="key"
                dense
                empty="提案未携带指标对比"
              />
            </div>
          </div>
          <div v-if="!auth.isViewer()" class="pending__decide">
            <div class="pending__reason">
              <NtInput v-model="decideReasons[p.id]" placeholder="审批理由（必填，写入审计）" />
            </div>
            <NtButton size="sm" variant="success" :loading="actingId === p.id" @click="decide(p.id, 'approve')"
              >通过</NtButton
            >
            <NtButton size="sm" variant="danger" :loading="actingId === p.id" @click="decide(p.id, 'reject')"
              >拒绝</NtButton
            >
          </div>
        </article>
      </template>
    </section>

    <section v-show="tab === 'admission'" class="nt-panel">
      <div class="adm-bar">
        <div class="adm-bar__left">
          <h2 class="nt-panel__title">准入检查表</h2>
          <NtHint text="模拟盘连续满 20 个真实交易日且全部检查项通过，方允许开放 L2 半自动实盘准入。" />
        </div>
        <NtSelect
          v-if="strategies.length"
          v-model="strategy"
          label="策略"
          :options="strategies.map((item) => ({ value: item.name, label: item.title || item.name }))"
        />
      </div>

      <div class="adm-progress">
        <div class="adm-progress__top">
          <span>20 交易日模拟盘准入进度</span>
          <span class="mono">{{ admission?.tradingDays ?? '—' }} / {{ admission?.requiredDays ?? 20 }} 日（{{ admissionProgressPct != null ? `${admissionProgressPct}%` : '—' }}）</span>
        </div>
        <div class="adm-progress__track">
          <div
            class="adm-progress__fill"
            :class="{ 'adm-progress__fill--ready': admission?.ready }"
            :style="{ width: admissionProgressPct != null ? `${admissionProgressPct}%` : '0%' }"
          />
        </div>
      </div>

      <ol v-if="admission?.items.length" class="checks">
        <li v-for="item in admission.items" :key="item.key" class="checks__item" :class="{ fail: item.status === 'fail' }">
          <span class="checks__verdict">{{ item.status === 'pass' ? '✓' : item.status === 'unknown' ? '·' : '✗' }}</span>
          <span class="checks__label">{{ item.label }}</span>
          <span v-if="item.detail" class="checks__detail">{{ item.detail }}</span>
        </li>
      </ol>
      <p v-else class="nt-note">还没有准入数据。</p>
    </section>
  </div>
</template>

<style scoped>
.evo-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  min-height: 38px;
  flex-wrap: nowrap;
}

.evo-head__left {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
}

.evo-head__actions {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex-shrink: 0;
}

.evo-inst {
  margin-top: 16px;
}

.evo-offline {
  flex-direction: row;
  justify-content: space-between;
  padding: 8px 12px;
  text-align: left;
}

.evo-offline__info {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.evo-arena {
  display: grid;
  gap: 16px;
}

.sub {
  margin: 16px 0 0;
  font-size: var(--nt-fs-body);
  font-weight: 600;
}

.pending__card {
  margin-top: 12px;
  display: grid;
  gap: 8px;
  padding: 12px 12px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-2);
}

.pending__head {
  display: flex;
  align-items: baseline;
  gap: 8px;
  flex-wrap: wrap;
}

.pending__title {
  font-size: var(--nt-fs-panel);
  color: var(--nt-text-1);
}

.pending__meta {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.pending__body {
  margin: 0;
  font-size: var(--nt-fs-caption);
  line-height: 1.6;
  color: var(--nt-text-2);
  white-space: pre-wrap;
}

.pending__grids {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(280px, 1fr));
  gap: 8px;
}

.pending__grid {
  min-width: 0;
}

.pending__sub {
  margin: 0 0 8px;
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  color: var(--nt-text-2);
}

.pending__decide {
  display: flex;
  align-items: center;
  gap: 8px;
}

.pending__reason {
  flex: 1;
  min-width: 0;
}

.pending__reason :deep(input) {
  width: 100%;
}

.diff-changed {
  color: var(--nt-accent);
  font-weight: 600;
}

.adm-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
}

.adm-bar__left {
  display: inline-flex;
  align-items: center;
  gap: 8px;
}

.adm-progress {
  margin: 12px 0;
  padding: 10px 12px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-bg);
  display: grid;
  gap: 6px;
}

.adm-progress__top {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
}

.adm-progress__track {
  height: 6px;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-bg-0);
  overflow: hidden;
}

.adm-progress__fill {
  height: 100%;
  background: var(--nt-accent);
  border-radius: var(--nt-radius-pill);
  transition: width var(--nt-dur-2, 200ms) var(--nt-ease, ease);
}

.adm-progress__fill--ready {
  background: var(--nt-success);
}

.checks {
  list-style: none;
  margin: 0;
  padding: 0;
  display: grid;
  gap: 8px;
}

.checks__item {
  display: flex;
  gap: 8px;
  align-items: baseline;
  padding: 8px 12px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-2);
  font-size: var(--nt-fs-body);
}

.checks__item.fail {
  border-color: color-mix(in srgb, var(--nt-danger) 40%, transparent);
}

.checks__verdict {
  color: var(--nt-success);
  font-family: var(--nt-font-mono);
}

.checks__item.fail .checks__verdict {
  color: var(--nt-danger);
}

.checks__label {
  color: var(--nt-text-1);
  flex: 1;
}

.checks__detail {
  color: var(--nt-text-3);
  font-size: var(--nt-fs-caption);
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

:global(:root[data-motion='reduced']) .adm-progress__fill,
:global(:root[data-visual-quality='eco']) .adm-progress__fill {
  transition: none;
}
</style>
