<script setup lang="ts">
/**
 * 7 阶段策略生命周期流水线（S0→S6，V2-3D）：
 * - 调用 fetchStrategyLifecycle() 展示 S0 孵化 → S1 离线闸 → S2 影子 → S3 20日SIM → S4 微仓实盘 → S5 全额生产 → S6 衰退重训；
 * - 水平管道呈现各阶段策略数量与准入/门禁状态，支持点击阶段过滤并展开各策略门禁逐项通过/失败/缺失明细与 DDG-DA 重训告警；
 * - 接入 offline-guard，后端离线立即呈现结构化空态与 —（绝不展示虚假 0）。
 */
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import {
  fetchStrategyLifecycle,
  type LifecycleDecisionItem,
  type LifecycleOverview,
} from '@/api/deep'
import NtBadge, { type BadgeTone } from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtHint from '@/ui/NtHint.vue'
import { ratioPct } from '@/utils/format'
import { withOfflineSettlement, type SettlementStatus } from '@/utils/offline-guard'

interface StageDef {
  stage: string
  shortLabel: string
  tier: string
}

const CANONICAL_STAGES: StageDef[] = [
  { stage: 'S0', shortLabel: '孵化', tier: 'L0' },
  { stage: 'S1', shortLabel: '离线闸', tier: 'L0' },
  { stage: 'S2', shortLabel: '影子', tier: 'L0' },
  { stage: 'S3', shortLabel: '20日SIM', tier: 'L1' },
  { stage: 'S4', shortLabel: '微仓实盘', tier: 'L2' },
  { stage: 'S5', shortLabel: '全额生产', tier: 'L2/L3' },
  { stage: 'S6', shortLabel: '衰退重训', tier: 'L0' },
]

const props = withDefaults(
  defineProps<{
    compactOffline?: boolean
  }>(),
  { compactOffline: false },
)

const status = ref<SettlementStatus>('idle')
const offlineReason = ref('')
const errorText = ref('')
const overview = ref<LifecycleOverview | null>(null)
const selectedStage = ref<string>('')
const expandedStrategy = ref<string>('')

let ctrl: AbortController | null = null

const isLoaded = computed(() => status.value === 'ready' && overview.value != null)

const stageNodes = computed(() => {
  const metaMap = new Map(overview.value?.stages.map((s) => [s.stage.toUpperCase(), s]) ?? [])
  const strategies = overview.value?.strategies ?? []

  return CANONICAL_STAGES.map((def) => {
    const meta = metaMap.get(def.stage)
    const items = strategies.filter((s) => s.currentStage.toUpperCase() === def.stage)
    const hasBlocker = items.some((s) => s.blockers.length > 0 || s.checks.some((c) => c.status === 'fail'))
    const hasRetrain = items.some((s) => s.retrainTrigger?.triggered)
    const hasPromote = items.some((s) => s.transition === 'promote')

    let dotClass = ''
    if (!isLoaded.value) dotClass = 'is-offline'
    else if (hasRetrain || def.stage === 'S6' && items.length > 0) dotClass = 'is-danger'
    else if (hasBlocker) dotClass = 'is-warn'
    else if (hasPromote || items.length > 0) dotClass = 'is-ok'

    return {
      stage: def.stage,
      label: def.shortLabel,
      fullTitle: meta?.title || def.shortLabel,
      tier: meta?.automationTier || def.tier,
      count: isLoaded.value ? items.length : null,
      dotClass,
    }
  })
})

const filteredStrategies = computed<LifecycleDecisionItem[]>(() => {
  const all = overview.value?.strategies ?? []
  if (!selectedStage.value) return all
  return all.filter((s) => s.currentStage.toUpperCase() === selectedStage.value)
})

function toggleStage(stage: string) {
  selectedStage.value = selectedStage.value === stage ? '' : stage
}

function toggleExpand(strategy: string) {
  expandedStrategy.value = expandedStrategy.value === strategy ? '' : strategy
}

function transitionMeta(tr: string): { label: string; tone: BadgeTone } {
  const t = (tr || '').toLowerCase()
  if (t === 'promote') return { label: '可晋升', tone: 'success' }
  if (t === 'recover') return { label: '可恢复', tone: 'accent' }
  if (t === 'demote') return { label: '建议降级', tone: 'warn' }
  if (t === 'retire') return { label: '建议退役', tone: 'danger' }
  return { label: '维持', tone: 'neutral' }
}

function gateSummary(item: LifecycleDecisionItem) {
  let pass = 0
  let fail = 0
  let missing = 0
  for (const c of item.checks) {
    if (c.passed || c.status === 'pass') pass++
    else if (c.status === 'fail') fail++
    else missing++
  }
  return { pass, fail, missing, total: item.checks.length }
}

function checkTone(statusStr: string, passed: boolean): BadgeTone {
  if (passed || statusStr === 'pass') return 'success'
  if (statusStr === 'fail') return 'danger'
  return 'warn'
}

async function load(forceRetry = false): Promise<void> {
  ctrl?.abort()
  ctrl = new AbortController()
  const signal = ctrl.signal

  status.value = 'loading'
  offlineReason.value = ''
  errorText.value = ''

  const res = await withOfflineSettlement(
    (sig) => fetchStrategyLifecycle({}, { signal: sig }),
    { timeoutMs: 3500, fastFailIfOffline: !forceRetry, signal },
  )

  if (signal.aborted) return

  if (res.ok) {
    overview.value = res.data
    status.value = 'ready'
    return
  }

  overview.value = null
  if (res.offline) {
    status.value = 'offline'
    offlineReason.value = res.reason
  } else {
    status.value = 'error'
    errorText.value = res.reason || '策略生命周期状态未返回'
  }
}

onMounted(() => {
  void load(false)
})

onBeforeUnmount(() => {
  ctrl?.abort()
  ctrl = null
})

defineExpose({ load })
</script>

<template>
  <section class="lc nt-terminal-card" aria-label="7 阶段策略生命周期流水线">
    <header class="nt-card-head">
      <div class="nt-card-head__left">
        <h2 class="nt-card-head__title">7 阶段策略生命周期 (S0→S6)</h2>
        <NtHint
          text="Fail-Closed 策略晋升与淘汰流水线：S0 孵化 → S1 离线统计闸（Lookahead=PASS ∧ PBO<0.30 ∧ DSR>0.95）→ S2 事前影子校准 → S3 连续 ≥20 真实交易日 SIM 赛马 → S4 微仓实盘试点（实盘/模拟衰减 <35%）→ S5 全额生产 → S6 衰退降权 / DDG-DA 漂移重训（PSI≥0.25 或 60日 IC 衰减）。"
        />
        <NtBadge v-if="isLoaded" tone="neutral">
          策略 <span class="nt-tabular">{{ overview?.strategies.length }}</span>
        </NtBadge>
        <NtBadge v-else-if="status === 'offline'" tone="warn">离线</NtBadge>
      </div>

      <div class="nt-card-head__actions">
        <NtButton
          v-if="selectedStage"
          size="sm"
          variant="quiet"
          @click="selectedStage = ''"
        >
          全部阶段
        </NtButton>
        <NtButton size="sm" variant="quiet" :loading="status === 'loading'" @click="load(true)">刷新</NtButton>
      </div>
    </header>

    <div class="lc__body">
      <div v-if="status === 'offline' && props.compactOffline" class="lc__offline-inline" role="status" aria-live="polite">
        <span class="t2">S0→S6 策略生命周期门禁未连接（均按 — 处理）</span>
        <span class="nt-tabular t3">S0–S6 各阶段计数 —</span>
      </div>

      <div v-else-if="status === 'offline'" class="nt-offline-state" role="status" aria-live="polite">
        <span class="nt-offline-state__badge">离线 · 没取到 ≠ 0</span>
        <span class="nt-offline-state__title">策略生命周期门禁状态未连接</span>
        <span class="nt-offline-state__meta">{{ offlineReason || '后端服务不可达' }}</span>
        <NtButton size="sm" @click="load(true)">重试连接</NtButton>
      </div>

      <template v-else>
      <div v-if="status === 'error'" class="lc__err" role="alert">
        <span>{{ errorText }}</span>
        <NtButton size="sm" variant="quiet" @click="load(true)">重试</NtButton>
      </div>

      <!-- 水平 7 阶段流水线（S0 -> S6） -->
      <ol class="lc__pipe" aria-label="S0 到 S6 生命周期阶段">
        <li v-for="node in stageNodes" :key="node.stage" class="lc__pipe-item">
          <button
            type="button"
            class="lc__node"
            :class="{ 'is-selected': selectedStage === node.stage, 'has-items': (node.count ?? 0) > 0 }"
            :aria-pressed="selectedStage === node.stage"
            :title="`${node.stage} ${node.fullTitle}（${node.tier}）`"
            @click="toggleStage(node.stage)"
          >
            <div class="lc__node-top">
              <span class="lc__stage nt-tabular">{{ node.stage }}</span>
              <i class="lc__dot" :class="node.dotClass" aria-hidden="true" />
            </div>
            <span class="lc__label">{{ node.label }}</span>
            <strong class="lc__count nt-tabular">{{ node.count ?? '—' }}</strong>
          </button>
        </li>
      </ol>

      <!-- 策略门禁明细表 -->
      <div v-if="isLoaded && filteredStrategies.length" class="lc__list">
        <div
          v-for="item in filteredStrategies"
          :key="item.strategy"
          class="lc__row"
          :class="{ 'is-expanded': expandedStrategy === item.strategy }"
        >
          <button
            type="button"
            class="lc__row-btn"
            :aria-expanded="expandedStrategy === item.strategy"
            @click="toggleExpand(item.strategy)"
          >
            <div class="lc__row-main">
              <strong class="lc__strat">{{ item.strategy }}</strong>
              <span class="lc__flow nt-tabular">
                {{ item.currentStage }}
                <template v-if="item.nextStage && item.nextStage !== item.currentStage">
                  → {{ item.nextStage }}
                </template>
              </span>
              <NtBadge :tone="transitionMeta(item.transition).tone">
                {{ transitionMeta(item.transition).label }}
              </NtBadge>
              <NtBadge v-if="item.retrainTrigger?.triggered" tone="ai">DDG-DA重训</NtBadge>
            </div>

            <div class="lc__row-right nt-tabular">
              <span class="lc__gates" title="门禁通过 / 失败 / 缺失">
                <em class="ok">{{ gateSummary(item).pass }}过</em>
                <em :class="gateSummary(item).fail > 0 ? 'danger' : 't3'">{{ gateSummary(item).fail }}阻</em>
                <em :class="gateSummary(item).missing > 0 ? 'warn' : 't3'">{{ gateSummary(item).missing }}缺</em>
              </span>
              <span class="lc__wt">
                {{ item.recommendedWeight != null ? ratioPct(item.recommendedWeight, 1) : '—' }}
              </span>
            </div>
          </button>

          <div v-if="expandedStrategy === item.strategy" class="lc__checks">
            <div v-for="chk in item.checks" :key="chk.key" class="lc__chk">
              <NtBadge :tone="checkTone(chk.status, chk.passed)">
                {{ chk.passed || chk.status === 'pass' ? 'PASS' : chk.status === 'fail' ? 'FAIL' : '缺失' }}
              </NtBadge>
              <span class="lc__chk-label">{{ chk.label }}</span>
              <span class="nt-tabular lc__chk-obs">{{ chk.observedText || '—' }}</span>
              <span class="nt-tabular t3 lc__chk-th">闸 {{ chk.threshold || '—' }}</span>
            </div>
            <p v-if="item.blockers.length" class="lc__blocker">
              阻塞项：{{ item.blockers.join('；') }}
            </p>
          </div>
        </div>
      </div>

      <p v-else-if="isLoaded" class="lc__empty">
        {{ selectedStage ? `${selectedStage} 阶段当前暂无策略。` : '当前暂无已登记的生命周期评估策略。' }}
      </p>
      </template>
    </div>
  </section>
</template>

<style scoped>
.lc__body {
  display: flex;
  flex-direction: column;
  gap: var(--nt-sp-2);
  padding: var(--nt-sp-3);
  min-width: 0;
}

.lc__offline-inline {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--nt-sp-2);
  flex-wrap: wrap;
  padding: 6px 10px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
  font-size: var(--nt-fs-micro);
}

.lc__err {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--nt-sp-2);
  padding: var(--nt-sp-2) var(--nt-sp-3);
  border-radius: var(--nt-radius-m);
  border: 1px solid color-mix(in srgb, var(--nt-danger) 40%, transparent);
  background: var(--nt-danger-soft);
  color: var(--nt-danger);
  font-size: var(--nt-fs-caption);
}

.lc__pipe {
  margin: 0;
  padding: 0;
  list-style: none;
  display: grid;
  grid-template-columns: repeat(7, minmax(0, 1fr));
  gap: 6px;
}

.lc__pipe-item {
  position: relative;
  min-width: 0;
}

.lc__node {
  width: 100%;
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: 8px 6px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-bg);
  color: var(--nt-text-1);
  font: inherit;
  text-align: left;
  cursor: pointer;
  min-width: 0;
  transition: border-color var(--nt-dur-1) var(--nt-ease), background-color var(--nt-dur-1) var(--nt-ease);
}

.lc__node:hover {
  background: var(--nt-bg-2);
  border-color: var(--nt-border-2);
}

.lc__node.is-selected {
  border-color: var(--nt-accent-border);
  background: var(--nt-accent-soft);
}

.lc__node:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.lc__node-top {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 4px;
}

.lc__stage {
  font-size: var(--nt-fs-micro);
  font-weight: 600;
  color: var(--nt-accent);
}

.lc__dot {
  width: 6px;
  height: 6px;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-text-3);
  flex-shrink: 0;
}

.lc__dot.is-ok {
  background: var(--nt-success);
}

.lc__dot.is-warn {
  background: var(--nt-warn);
}

.lc__dot.is-danger {
  background: var(--nt-danger);
}

.lc__dot.is-offline {
  background: var(--nt-border-2);
}

.lc__label {
  font-size: var(--nt-fs-micro);
  line-height: 15px;
  color: var(--nt-text-2);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.lc__count {
  font-size: var(--nt-fs-panel);
  line-height: 18px;
  font-weight: 600;
  color: var(--nt-text-1);
}

.lc__list {
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.lc__row {
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-bg);
  overflow: hidden;
}

.lc__row.is-expanded {
  border-color: var(--nt-border-2);
}

.lc__row-btn {
  width: 100%;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--nt-sp-2);
  padding: 8px 10px;
  border: 0;
  background: transparent;
  color: inherit;
  font: inherit;
  cursor: pointer;
  text-align: left;
}

.lc__row-btn:hover {
  background: var(--nt-bg-2);
}

.lc__row-btn:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: -2px;
}

.lc__row-main {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
  flex-wrap: wrap;
}

.lc__strat {
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  color: var(--nt-text-1);
}

.lc__flow {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
}

.lc__row-right {
  display: inline-flex;
  align-items: center;
  gap: 10px;
  flex-shrink: 0;
  font-size: var(--nt-fs-micro);
}

.lc__gates {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}

.lc__gates em {
  font-style: normal;
}

.lc__wt {
  min-width: 42px;
  text-align: right;
  font-weight: 600;
  color: var(--nt-text-1);
}

.lc__checks {
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: 8px 10px;
  border-top: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
}

.lc__chk {
  display: grid;
  grid-template-columns: 48px minmax(0, 1fr) auto auto;
  gap: 8px;
  align-items: center;
  font-size: var(--nt-fs-micro);
}

.lc__chk-label {
  color: var(--nt-text-1);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.lc__chk-obs {
  color: var(--nt-text-1);
  text-align: right;
}

.lc__chk-th {
  text-align: right;
}

.lc__blocker {
  margin: 4px 0 0;
  font-size: var(--nt-fs-micro);
  color: var(--nt-danger);
}

.lc__empty {
  margin: 0;
  padding: var(--nt-sp-2) 4px;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.ok {
  color: var(--nt-success);
}

.warn {
  color: var(--nt-warn);
}

.danger {
  color: var(--nt-danger);
}

.t2 {
  color: var(--nt-text-2);
}

.t3 {
  color: var(--nt-text-3);
}

@container nd-pane (max-width: 560px) {
  .lc__pipe {
    grid-template-columns: repeat(4, minmax(0, 1fr));
  }
}
</style>
