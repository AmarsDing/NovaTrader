<script setup lang="ts">
/**
 * 模型运行链路面板（M05）：分层（tier）调用统计 + 令牌用量 + 手动触发分析链路观察。
 * FE-B1/W0-3 合并：原「模型统计」面板的失败率汇总与数据时点锚已并入本面板，不再单开面板。
 * 数据走 useBrainStore.tiers（connection-watchdog 周期刷新），分析进度走 brain 主题 WS 推送。
 */
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import * as httpApi from '@/api/http'
import { analyzeBrain, brainUsage, type Analysis, type BrainTierUsage, type BrainUsage } from '@/api/brain'
import { useBrainStore } from '@/stores/brain'
import NtBadge, { type BadgeTone } from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtErrorGuide from '@/ui/NtErrorGuide.vue'
import NtFreshness from '@/ui/NtFreshness.vue'
import NtHint from '@/ui/NtHint.vue'
import NtInput from '@/ui/NtInput.vue'
import NtSelect from '@/ui/NtSelect.vue'
import NtStatCard, { type StatTone } from '@/display/NtStatCard.vue'
import NtStatusDot from '@/ui/NtStatusDot.vue'
import NtTable, { type NtTableColumn } from '@/ui/NtTable.vue'
import NtTimeline, { type TimelineEntry } from '@/display/NtTimeline.vue'
import SymbolName from '@/display/SymbolName.vue'
import { linkStatus } from '@/ui/status-map'
import { clock, compactAmount, intText, messageOf, num, ratioPct } from '@/utils/format'
import { withOfflineSettlement } from '@/utils/offline-guard'
import { link, onPush, subscribe, type WsPushMessage } from '@/ws/hub'

const brain = useBrainStore()

const hasHttpApiError = typeof (httpApi as Record<string, unknown>).ApiError === 'function'
async function safeSettle<T>(task: () => Promise<T>, force = false) {
  if (hasHttpApiError) {
    return withOfflineSettlement(task, { timeoutMs: 3500, fastFailIfOffline: !force })
  }
  try {
    const data = await task()
    return { ok: true as const, data, offline: false as const, reason: '' }
  } catch (err) {
    return { ok: false as const, offline: false as const, error: err, reason: messageOf(err) }
  }
}

const symbol = ref('')
const analyzing = ref(false)
const result = ref<Analysis | null>(null)
const error = ref('')
const progress = ref<TimelineEntry[]>([])
/** 推送没连上时收不到进度，不能说成「没有推理在跑」。 */
const progressEmpty = computed(() => {
  if (link.ws !== 'open') return '实时推送没连上，收不到推理进度；研判可能仍在进行'
  return analyzing.value ? '等待推理进度推送…' : '暂无推理进度'
})
/** 推理进度 done/total（WS brain 主题帧里带）。 */
const progDone = ref<number | null>(null)
const progTotal = ref<number | null>(null)

/** 固定行并行流式看板（零回流）：每条固定 32px 行高，WS brain 帧按 stage 原地更新。 */
type StreamLaneStatus = 'idle' | 'running' | 'done' | 'error'
interface StreamLane {
  id: string
  label: string
  status: StreamLaneStatus
  excerpt: string
  score: number | null
  updatedAt: string
}

const CANONICAL_LANES: Array<{ id: string; label: string; aliases: string[] }> = [
  { id: 'tech', label: '技术面', aliases: ['tech', 'technical', '技术', '技术面'] },
  { id: 'news', label: '消息面', aliases: ['news', 'intel', 'sentiment', '消息', '消息面', '情报'] },
  { id: 'fund', label: '资金面', aliases: ['fund', 'flow', 'capital', '资金', '资金面'] },
  { id: 'macro', label: '外围', aliases: ['macro', 'overseas', 'outer', '外围', '宏观'] },
  { id: 'synthesis', label: '合成裁决', aliases: ['synthesis', 'verdict', 'judge', 'final', '合成', '裁决', '汇总'] },
]

function createDefaultLanes(): StreamLane[] {
  return CANONICAL_LANES.map((l) => ({
    id: l.id,
    label: l.label,
    status: 'idle',
    excerpt: '待命',
    score: null,
    updatedAt: '',
  }))
}

const streamLanes = ref<StreamLane[]>(createDefaultLanes())

function resolveLaneId(stageRaw: string): string {
  const low = stageRaw.trim().toLowerCase()
  for (const lane of CANONICAL_LANES) {
    if (lane.aliases.some((a) => low.includes(a))) return lane.id
  }
  return 'synthesis'
}

function laneStatusTone(status: StreamLaneStatus): BadgeTone {
  if (status === 'done') return 'success'
  if (status === 'running') return 'accent'
  if (status === 'error') return 'danger'
  return 'neutral'
}

function laneStatusText(status: StreamLaneStatus): string {
  if (status === 'done') return '完成'
  if (status === 'running') return '流式'
  if (status === 'error') return '异常'
  return '待命'
}

const progPct = computed(() => {
  if (progDone.value == null || progTotal.value == null || progTotal.value <= 0) return null
  return Math.min(100, Math.round((progDone.value / progTotal.value) * 100))
})

interface TierRow {
  tier: string
  model: string
  calls: number | null
  failures: number | null
  p50Ms: number | null
  p95Ms: number | null
  kvCacheUsage: number | null
  inFlight: number | null
  queued: number | null
  state: string
  [key: string]: unknown
}

const columns: NtTableColumn<TierRow>[] = [
  { key: 'tier', title: '层级' },
  { key: 'model', title: '模型', mono: true },
  { key: 'calls', title: '调用', align: 'right' },
  { key: 'failures', title: '失败', align: 'right' },
  { key: 'p50Ms', title: 'P50(ms)', align: 'right' },
  { key: 'p95Ms', title: 'P95(ms)', align: 'right' },
  { key: 'kvCacheUsage', title: 'KV缓存', align: 'right' },
  { key: 'inFlight', title: '在飞', align: 'right' },
  { key: 'queued', title: '排队', align: 'right' },
  { key: 'state', title: '状态' },
]

const rows = computed<TierRow[]>(() =>
  brain.tiers.map((t) => ({
    tier: t.tier || '—',
    model: t.model || '—',
    calls: t.calls,
    failures: t.failures,
    p50Ms: t.p50Ms,
    p95Ms: t.p95Ms,
    kvCacheUsage: t.kvCacheUsage,
    inFlight: t.inFlight,
    queued: t.queued,
    state: t.circuitOpen ? '熔断' : t.configured ? '正常' : '未配置',
  })),
)

const lastScore = computed(() => (result.value?.score == null ? '—' : String(Math.round(result.value.score))))
/** 评分着色与四维同一阈值（≥60 行动主色，<60 琥珀）——分数在同屏两套标尺是撒谎。 */
const scoreTone = computed(() => (result.value?.score == null ? '' : result.value.score >= 60 ? 'ok' : 'low'))

/** 汇总口径：逐层缺失不计入、全缺返回 null（数据纪律「没取到≠0」，null 由 intText 显「—」）。 */
function sumNullable(vals: (number | null)[]): number | null {
  let acc = 0
  let seen = false
  for (const v of vals) {
    if (v != null) {
      acc += v
      seen = true
    }
  }
  return seen ? acc : null
}

/** 层级状态章色调（词随 status-map 在途波入 brain.state 册后迁 statusOf）。 */
function tierBadgeTone(state: string): BadgeTone {
  if (state === '熔断') return 'danger'
  if (state === '正常') return 'success'
  return 'neutral'
}

const totalCalls = computed(() => sumNullable(brain.tiers.map((t) => t.calls)))
const totalFailures = computed(() => sumNullable(brain.tiers.map((t) => t.failures)))
const circuitCount = computed(() => brain.tiers.filter((t) => t.circuitOpen).length)
const failuresTone = computed<StatTone>(() => (totalFailures.value ? 'danger' : 'neutral'))
const circuitTone = computed<StatTone>(() => (circuitCount.value ? 'danger' : 'neutral'))
/** FE-B1 并入：总失败率=已知层之和/总调用（调用全缺为 null 显「—」；失败缺失层按 0 参与，口径同原模型统计）。 */
const failRate = computed(() =>
  totalCalls.value != null && totalCalls.value > 0 ? (totalFailures.value ?? 0) / totalCalls.value : null,
)
const failRateTone = computed<StatTone>(() => (failRate.value != null && failRate.value > 0.05 ? 'danger' : 'neutral'))

/* ---------- 批次 A2：令牌用量（Brain.Usage 接口早已就绪，本批接线） ---------- */
/** 私有化部署的算力账：窗口内 prompt/completion tokens 与调用/失败计数，逐层可拆开。 */
const usageWindow = ref<string>('today')
const usageWindowOptions = [
  { value: 'today', label: '今日' },
  { value: '1h', label: '近 1 小时' },
  { value: '24h', label: '近 24 小时' },
]
const usage = ref<BrainUsage | null>(null)
/** 独立降级：用量接口失败不拖死链路统计（ready 旗标同 limit-ladder 口径）。 */
const usageReady = ref(false)
const usageLoading = ref(false)

type UsageRow = BrainTierUsage & Record<string, unknown>
const usageColumns: NtTableColumn<UsageRow>[] = [
  { key: 'tier', title: '层级' },
  { key: 'model', title: '模型', mono: true },
  { key: 'promptTokens', title: '输入 tokens', align: 'right', mono: true },
  { key: 'completionTokens', title: '输出 tokens', align: 'right', mono: true },
  { key: 'totalTokens', title: '合计 tokens', align: 'right', mono: true },
  { key: 'calls', title: '调用', align: 'right' },
  { key: 'failures', title: '失败', align: 'right' },
]
const usageRows = computed<UsageRow[]>(() => (usage.value?.tiers ?? []) as UsageRow[])

async function loadUsage(force = false) {
  usageLoading.value = true
  const res = await safeSettle(() => brainUsage(usageWindow.value as 'today' | '1h' | '24h'), force)
  usageLoading.value = false
  if (res.ok) {
    usage.value = res.data
    usageReady.value = true
  } else {
    usage.value = null
    usageReady.value = false
  }
}

function refreshAll(force = false) {
  void brain.refresh()
  void loadUsage(force)
}

watch(usageWindow, () => void loadUsage())

/** §10-15：四维得分→链路状态键（无分 off / <60 stale / 其余 ok），tone 由 NtStatusDot 承接，文案走 linkStatus 册。 */
function dimStatus(dim: { score: number | null }): 'off' | 'stale' | 'ok' {
  if (dim.score == null) return 'off'
  return dim.score >= 60 ? 'ok' : 'stale'
}

function onPushMessage(msg: WsPushMessage) {
  if (msg.topic !== 'brain') return
  const data = (msg.data ?? {}) as Record<string, unknown>
  const stage = String(data.stage || data.phase || data.agent || 'progress')
  const text = String(data.delta || data.message || data.symbol || '')
  const done = num(data.done)
  const total = num(data.total)
  if (done != null) progDone.value = done
  if (total != null) progTotal.value = total

  const laneId = resolveLaneId(stage)
  const statusRaw = String(data.status || '').toLowerCase()
  const scoreVal = num(data.score)
  streamLanes.value = streamLanes.value.map((lane) => {
    if (lane.id !== laneId) return lane
    const nextStatus: StreamLaneStatus =
      statusRaw === 'error' || statusRaw === 'failed'
        ? 'error'
        : statusRaw === 'done' || statusRaw === 'completed' || (done != null && total != null && done >= total)
          ? 'done'
          : 'running'
    return {
      ...lane,
      status: nextStatus,
      excerpt: text || stage,
      score: scoreVal ?? lane.score,
      updatedAt: clock(new Date()),
    }
  })

  progress.value = [
    { id: `${Date.now()}-${progress.value.length}`, time: stage, title: text || stage, tone: 'accent' },
    ...progress.value.slice(0, 19),
  ]
}

async function runAnalysis() {
  const code = symbol.value.trim()
  if (!code) return
  analyzing.value = true
  error.value = ''
  progress.value = []
  progDone.value = null
  progTotal.value = null
  streamLanes.value = createDefaultLanes().map((l) => ({ ...l, status: 'running', excerpt: `等待 ${code} 流式返回…` }))
  const res = await safeSettle(() => analyzeBrain({ symbol: code }), true)
  analyzing.value = false
  if (res.ok) {
    result.value = res.data
    const nowText = clock(new Date())
    streamLanes.value = streamLanes.value.map((lane) => {
      if (lane.id === 'synthesis') {
        return {
          ...lane,
          status: 'done',
          score: res.data.score,
          excerpt: res.data.verdict || '合成完成',
          updatedAt: nowText,
        }
      }
      const match = res.data.dimensions.find((d) => resolveLaneId(d.name) === lane.id)
      if (!match) return { ...lane, status: 'done', excerpt: '已完成', updatedAt: nowText }
      return {
        ...lane,
        status: 'done',
        score: match.score,
        excerpt: match.comment || '复核完成',
        updatedAt: nowText,
      }
    })
  } else {
    error.value = res.reason
    streamLanes.value = streamLanes.value.map((lane) => ({
      ...lane,
      status: lane.status === 'done' ? 'done' : 'error',
      excerpt: lane.status === 'done' ? lane.excerpt : error.value,
    }))
  }
}

let offPush: (() => void) | undefined
let unsubscribe: (() => void) | undefined

onMounted(() => {
  refreshAll()
  unsubscribe = subscribe('brain')
  offPush = onPush(onPushMessage)
})

onBeforeUnmount(() => {
  offPush?.()
  unsubscribe?.()
})
</script>

<template>
  <div class="nt-page bm">
    <header class="nt-card-head bm-head">
      <div class="bm-head__left">
        <h1 class="nt-title">模型运行链路</h1>
        <NtHint text="分层调用统计随连接看门狗 10s 刷新；下方固定行并行流式看板实时呈现多 Agent 推理进度（零高度跳动）。" />
      </div>
      <div class="head-side">
        <NtFreshness label="模型" :at="brain.lastOkAt" :stale-after-ms="15000" />
        <NtButton size="sm" :loading="brain.loading || usageLoading" @click="refreshAll(true)">刷新统计</NtButton>
      </div>
    </header>

    <section class="nt-terminal-card bm-card">
      <h2 class="nt-panel__title">分层统计</h2>
      <!-- 先给结论再给明细：总量/失败/熔断三卡收口，熔断红章在明细行里点名 -->
      <div class="nt-cards kpi">
        <NtStatCard label="总调用" :value="intText(totalCalls)" sub="全层合计" />
        <NtStatCard label="失败" :value="intText(totalFailures)" sub="全层合计" :tone="failuresTone" />
        <!-- FE-B1：原模型统计的失败率口径移此——一张卡顶一个面板。 -->
        <NtStatCard label="失败率" :value="ratioPct(failRate)" :tone="failRateTone" sub="失败 / 总调用" />
        <NtStatCard label="熔断层" :value="`${circuitCount} / ${rows.length}`" sub="熔断 / 已上报" :tone="circuitTone" />
      </div>
      <NtTable
        :columns="columns"
        :rows="rows"
        row-key="tier"
        dense
        :empty="brain.loading ? '读取中…' : brain.ready ? '还没有模型层上报统计' : '统计未返回——模型服务无应答，点右上刷新统计重试'"
      >
        <template #cell-kvCacheUsage="{ row }">
          <!-- kvCacheUsage 是份额口径（0.32=32%），走 ratioPct；null=服务未上报，不伪装 0%。 -->
          {{ row.kvCacheUsage == null ? '—' : ratioPct(row.kvCacheUsage, 0) }}
        </template>
        <template #cell-state="{ row }">
          <NtBadge :tone="tierBadgeTone(row.state)" dot>{{ row.state }}</NtBadge>
        </template>
      </NtTable>
    </section>

    <section class="nt-terminal-card bm-card">
      <h2 class="nt-panel__title">
        令牌用量
        <span v-if="usage?.since" class="nt-note">窗口自 {{ clock(usage.since) }}</span>
      </h2>
      <p class="usage-head">
        <NtSelect v-model="usageWindow" label="窗口" :options="usageWindowOptions" />
      </p>
      <p v-if="!usageReady" class="nt-empty">用量未返回——模型服务无应答或 llm_call_log 未开启。</p>
      <template v-else-if="usage">
        <div class="nt-cards kpi">
          <NtStatCard label="合计 tokens" :value="compactAmount(usage.total.totalTokens)" sub="输入 + 输出" />
          <NtStatCard label="输入 tokens" :value="compactAmount(usage.total.promptTokens)" />
          <NtStatCard label="输出 tokens" :value="compactAmount(usage.total.completionTokens)" />
          <NtStatCard
            label="调用 / 失败"
            :value="`${intText(usage.total.calls)} / ${intText(usage.total.failures)}`"
            :tone="usage.total.failures ? 'danger' : 'neutral'"
            sub="全层合计"
          />
        </div>
        <NtTable :columns="usageColumns" :rows="usageRows" row-key="tier" dense empty="窗口内没有模型调用">
          <template #cell-promptTokens="{ row }">{{ compactAmount(row.promptTokens) }}</template>
          <template #cell-completionTokens="{ row }">{{ compactAmount(row.completionTokens) }}</template>
          <template #cell-totalTokens="{ row }">{{ compactAmount(row.totalTokens) }}</template>
        </NtTable>
      </template>
    </section>

    <section class="nt-terminal-card bm-card">
      <h2 class="nt-panel__title">并行流式推理看板 & 手动分析</h2>
      <div class="run">
        <NtInput v-model="symbol" placeholder="如 000001.SZ" class="run__symbol" @keydown.enter="runAnalysis" />
        <NtButton size="sm" :loading="analyzing" :disabled="!symbol.trim()" @click="runAnalysis">分析</NtButton>
        <span v-if="result" class="run__score">
          得分 <b :class="scoreTone">{{ lastScore }}</b> · {{ result.verdict || '—' }}
        </span>
      </div>
      <NtErrorGuide :error="error" />
      <div v-if="progPct != null" class="prog">
        <div class="prog__track"><i class="prog__bar" :style="{ width: `${progPct}%` }" /></div>
        <span class="prog__text">{{ progDone }}/{{ progTotal }}</span>
      </div>
      <!-- 固定行并行流式看板：每行严格 32px 固定高度，避免流式 token 推高页面导致回流 -->
      <ul class="stream-board" aria-label="多 Agent 并行流式推理看板">
        <li v-for="lane in streamLanes" :key="lane.id" class="stream-lane" :data-status="lane.status">
          <span class="stream-lane__label">{{ lane.label }}</span>
          <NtBadge :tone="laneStatusTone(lane.status)" dot>{{ laneStatusText(lane.status) }}</NtBadge>
          <span class="stream-lane__excerpt" :title="lane.excerpt">{{ lane.excerpt }}</span>
          <span class="stream-lane__score mono">{{ lane.score != null ? intText(lane.score) : '—' }}</span>
          <span class="stream-lane__time mono">{{ lane.updatedAt || '—' }}</span>
        </li>
      </ul>
      <NtTimeline :items="progress" :empty="progressEmpty" />
    </section>

    <section v-if="result" class="nt-terminal-card bm-card">
      <h2 class="nt-panel__title result__title">
        <!-- §10-15：自制「代码+名称」双件统一 SymbolName(inline)，缺名显「名称未返回」 -->
        最近结果 · <SymbolName :code="result.symbol" mode="inline" />
      </h2>
      <p class="nt-note">
        模型 {{ result.model || '—' }}<template v-if="result.generatedAt"> · 生成于 {{ clock(result.generatedAt) }}</template>
      </p>
      <ul class="dims">
        <li v-for="dim in result.dimensions" :key="dim.name">
          <NtStatusDot :status="dimStatus(dim)" :label="dim.name" />
          <b>{{ intText(dim.score) }}</b>
          <!-- 四维状态文案走 status-map 链路册（正常/陈旧/关闭），tone 仍由 NtStatusDot 键承担 -->
          <span class="dim-state">{{ linkStatus(dimStatus(dim)).text }}</span>
          <span>{{ dim.comment }}</span>
        </li>
      </ul>
      <template v-if="result.reasons.length">
        <h3 class="sub">理由</h3>
        <ul class="lines">
          <li v-for="(line, index) in result.reasons.slice(0, 5)" :key="index">{{ line }}</li>
        </ul>
      </template>
      <template v-if="result.risks.length">
        <h3 class="sub warn">风险（模型的反对意见）</h3>
        <ul class="lines warn">
          <li v-for="(line, index) in result.risks" :key="index">{{ line }}</li>
        </ul>
      </template>
    </section>
  </div>
</template>

<style scoped>
.bm {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.bm-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  min-height: 34px;
  flex-wrap: nowrap;
}

.bm-head__left {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  white-space: nowrap;
}

.bm-card {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 8px 12px;
}

.stream-board {
  list-style: none;
  margin: 4px 0 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.stream-lane {
  display: grid;
  grid-template-columns: 76px 64px minmax(0, 1fr) 44px 62px;
  align-items: center;
  gap: 8px;
  height: 32px;
  min-height: 32px;
  max-height: 32px;
  padding: 0 8px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  background: var(--nt-data-inset);
  overflow: hidden;
  font-size: var(--nt-fs-caption);
}

.stream-lane[data-status='running'] {
  border-color: var(--nt-accent-border);
}

.stream-lane[data-status='error'] {
  border-color: color-mix(in srgb, var(--nt-danger) 50%, var(--nt-border-1));
}

.stream-lane__label {
  color: var(--nt-text-1);
  font-weight: 500;
  white-space: nowrap;
}

.stream-lane__excerpt {
  color: var(--nt-text-2);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  min-width: 0;
}

.stream-lane__score {
  text-align: right;
  color: var(--nt-text-1);
  font-weight: 600;
}

.stream-lane__time {
  text-align: right;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

/* SymbolName 嵌进 h2：跟随标题字号、基线对齐。 */
.result__title :deep(.sn) {
  font-size: inherit;
}

.head-side {
  display: flex;
  align-items: center;
  gap: 8px;
}

.run {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.run__symbol {
  width: 160px;
}

.run__score {
  font-size: var(--nt-fs-body);
  color: var(--nt-text-2);
}

.run__score b {
  font-family: var(--nt-font-mono);
  color: var(--nt-accent);
}

.run__score b.low {
  color: var(--nt-warn);
}

.kpi {
  margin-bottom: 12px;
}

.usage-head {
  margin: 0 0 12px;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
}

/* 令牌用量卡内 select：宽度按内容给，不顶满整行。 */
.usage-head :deep(.nt-select select) {
  min-width: 110px;
}

.dims {
  list-style: none;
  margin: 0;
  padding: 0;
  display: grid;
  gap: 8px;
}

.dims li {
  display: flex;
  align-items: baseline;
  gap: 8px;
  font-size: var(--nt-fs-body);
  color: var(--nt-text-2);
}

.dims b {
  font-family: var(--nt-font-mono);
  min-width: 2.2em;
  color: var(--nt-text-1);
}

.dim-state {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  white-space: nowrap;
}

.prog {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-top: 8px;
}

.prog__track {
  flex: 1;
  height: 6px;
  background: var(--nt-bg-2);
  border-radius: 999px;
  overflow: hidden;
}

.prog__bar {
  display: block;
  height: 100%;
  background: var(--nt-accent);
  transition: width 0.4s ease;
}

.prog__text {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  font-family: var(--nt-font-mono);
  min-width: 48px;
  text-align: right;
}

.sub {
  margin: 12px 0 0;
  font-size: var(--nt-fs-body);
  font-weight: 600;
}

.sub.warn {
  color: var(--nt-warn);
}

.lines {
  list-style: none;
  margin: 8px 0 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 4px;
  font-size: var(--nt-fs-body);
  color: var(--nt-text-2);
}

.lines.warn {
  color: var(--nt-warn);
}
</style>
