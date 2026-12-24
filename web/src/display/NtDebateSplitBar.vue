<script setup lang="ts">
/**
 * 投委会多空博弈分裂条（W1-T3 升级）：
 * - 支持 CRO 风控一票否决（croVeto + croVetoReason）覆盖提示并弱化多方评分条；
 * - 支持显式分歧度 disagreementScore（无值不虚构）；
 * - 清理非图表区的 --nt-accent-2 泄露，规则轨统一走 --nt-accent、AI 轨走 --nt-ai；
 * - 支持点击展开红蓝对抗 3-Tab 面板（NtDebatePanel），保持向后兼容既有 props 与 point-dim 事件。
 * 纯展示件：不引入 store/router。
 */
import { computed, ref, watch } from 'vue'
import type { DimVote } from '@/view/decision-desk'
import NtDebatePanel, { type DebateBundle, type DebateCitation } from './NtDebatePanel.vue'

const props = withDefaults(
  defineProps<{
    votes: DimVote[]
    objections: string[]
    degraded: boolean
    focusDim?: string
    /** 允许点击拔河条或展开钮打开红蓝对抗详情；传入 debate 时自动启用。 */
    expandable?: boolean
    /** 受控展开态；未传入时由组件内部管理。 */
    expanded?: boolean
    /** 可选的红蓝对抗 3-Tab 数据，展开后直接渲染 NtDebatePanel。 */
    debate?: DebateBundle | null
    /** CRO / 风控一票否决覆盖标志。 */
    croVeto?: boolean
    /** CRO 否决原因说明。 */
    croVetoReason?: string
    /** 投委会分歧度（0–1 比率或 0–100 百分数；null 表示未返回）。 */
    disagreementScore?: number | null
  }>(),
  {
    focusDim: '',
    expandable: false,
    expanded: undefined,
    debate: null,
    croVeto: false,
    croVetoReason: '',
    disagreementScore: null,
  },
)

const emit = defineEmits<{
  (e: 'point-dim', key: string): void
  (e: 'update:expanded', value: boolean): void
  (e: 'toggle-expand', value: boolean): void
  (e: 'select-citation', citation: DebateCitation): void
}>()

const innerExpanded = ref(false)
watch(
  () => props.expanded,
  (val) => {
    if (typeof val === 'boolean') innerExpanded.value = val
  },
)

const canExpand = computed(() => Boolean(props.expandable || props.debate))
const isExpanded = computed(() => (typeof props.expanded === 'boolean' ? props.expanded : innerExpanded.value))

function toggleExpand() {
  if (!canExpand.value) return
  const next = !isExpanded.value
  innerExpanded.value = next
  emit('update:expanded', next)
  emit('toggle-expand', next)
}

const validScores = computed(() => props.votes.map((v) => v.score).filter((n): n is number => n != null))

/** 多空共振比例：由有效四维均值推导；无有效分数时返回 null（没取到 ≠ 0）。 */
const bullPct = computed<number | null>(() => {
  if (!validScores.value.length) return null
  const avg = validScores.value.reduce((a, b) => a + b, 0) / validScores.value.length
  return Math.max(5, Math.min(95, Math.round(avg)))
})

const disagreementInfo = computed<{ text: string; high: boolean } | null>(() => {
  const v = props.disagreementScore
  if (v == null || !Number.isFinite(v) || v < 0) return null
  const pct = v <= 1 ? Math.round(v * 100) : Math.round(v)
  return { text: `分歧 ${pct}%`, high: pct >= 40 }
})

function kindOf(key: string): '规则' | 'AI' {
  return key === 'technical' || key === 'capital' ? '规则' : 'AI'
}
</script>

<template>
  <div class="debate-box" :class="{ 'debate-box--veto': croVeto }">
    <div class="debate-head">
      <span class="debate-title">✦ 投委会四维博弈</span>
      <div class="debate-head__right">
        <span v-if="disagreementInfo" class="debate-disagree mono" :class="{ 'is-high': disagreementInfo.high }">
          {{ disagreementInfo.text }}
        </span>
        <span v-if="croVeto" class="debate-status danger" role="alert">CRO 一票否决</span>
        <span v-else-if="degraded" class="debate-status warn">模型降级 · 仅规则分</span>
        <span v-else-if="objections.length" class="debate-status warn">存在 {{ objections.length }} 项异议</span>
        <span v-else-if="bullPct != null" class="debate-status ok">四维方向一致</span>
        <span v-else class="debate-status muted">四维未调用</span>

        <button
          v-if="canExpand"
          type="button"
          class="debate-expand-btn"
          :aria-expanded="isExpanded"
          @click="toggleExpand"
        >
          {{ isExpanded ? '收起辩论 ▲' : '展开辩论 ▼' }}
        </button>
      </div>
    </div>

    <div v-if="croVeto" class="debate-veto-banner" role="alert">
      <strong>风控否决覆盖：</strong>
      <span>{{ croVetoReason || '首席风控官（CRO）已触发硬否决，多方评分仅供归因参考。' }}</span>
    </div>

    <div
      class="split-row mono"
      :class="{ 'is-clickable': canExpand, 'is-dimmed': croVeto }"
      :role="canExpand ? 'button' : undefined"
      :tabindex="canExpand ? 0 : undefined"
      :aria-expanded="canExpand ? isExpanded : undefined"
      @click="toggleExpand"
      @keydown.enter.prevent="toggleExpand"
      @keydown.space.prevent="toggleExpand"
    >
      <span class="split-bull">{{ bullPct != null ? `多 ${bullPct}%` : '多 —' }}</span>
      <div class="split-track" role="img" :aria-label="bullPct != null ? `多方共振 ${bullPct}%` : '暂无评分'">
        <span class="split-track__bull" :style="{ width: `${bullPct ?? 50}%` }" />
        <span class="split-track__bear" :style="{ width: `${bullPct != null ? 100 - bullPct : 50}%` }" />
      </div>
      <span class="split-bear">{{ bullPct != null ? `阻 ${100 - bullPct}%` : '阻 —' }}</span>
    </div>

    <div class="dim-grid" :class="{ 'is-dimmed': croVeto }">
      <button
        v-for="vote in votes"
        :key="vote.key"
        type="button"
        class="dim-item"
        :class="{
          against: vote.against,
          focus: focusDim === vote.key,
          ai: kindOf(vote.key) === 'AI' && !vote.against,
        }"
        @click="emit('point-dim', vote.key)"
      >
        <div class="dim-item__top">
          <span class="dim-item__name">
            {{ vote.label }}
            <em class="dim-kind" :class="kindOf(vote.key) === 'AI' ? 'dim-kind--ai' : 'dim-kind--rule'">
              [{{ kindOf(vote.key) }}]
            </em>
          </span>
          <strong class="dim-item__score mono">{{ vote.score ?? '—' }}</strong>
        </div>
        <div class="dim-bar" aria-hidden="true">
          <span class="dim-bar__fill" :style="{ width: `${vote.score != null ? Math.min(100, Math.max(0, vote.score)) : 0}%` }" />
        </div>
        <span class="dim-item__note" :title="vote.comment || undefined">
          {{ vote.comment || (vote.score == null ? '未返回' : vote.against ? '低于中立线 50' : '方向一致') }}
        </span>
      </button>
    </div>

    <div v-if="canExpand && isExpanded" class="debate-drawer">
      <slot name="detail">
        <NtDebatePanel
          :bull="debate?.bull ?? null"
          :bear="debate?.bear ?? null"
          :judge="debate?.judge ?? null"
          :degraded="degraded"
          embedded
          @select-citation="emit('select-citation', $event)"
        />
      </slot>
    </div>
  </div>
</template>

<style scoped>
.debate-box {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 12px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-bg);
}

.debate-box--veto {
  border-color: var(--nt-danger);
}

.debate-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  min-height: 24px;
  font-size: var(--nt-fs-caption);
  flex-wrap: nowrap;
}

.debate-head__right {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex-shrink: 0;
}

.debate-title {
  font-weight: 600;
  color: var(--nt-ai);
  white-space: nowrap;
}

.debate-disagree {
  padding: 1px 6px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-bg-2);
  color: var(--nt-text-2);
  font-size: var(--nt-fs-micro);
  white-space: nowrap;
}

.debate-disagree.is-high {
  border-color: var(--nt-warn);
  background: var(--nt-warn-soft);
  color: var(--nt-warn);
}

.debate-status {
  font-size: var(--nt-fs-micro);
  white-space: nowrap;
}

.debate-status.ok {
  color: var(--nt-success);
}

.debate-status.warn {
  color: var(--nt-warn);
}

.debate-status.danger {
  color: var(--nt-danger);
  font-weight: 600;
}

.debate-status.muted {
  color: var(--nt-text-3);
}

.debate-veto-banner {
  padding: 6px 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid color-mix(in srgb, var(--nt-danger) 45%, transparent);
  border-left: 2px solid var(--nt-danger);
  background: var(--nt-danger-soft);
  color: var(--nt-text-1);
  font-size: var(--nt-fs-micro);
  line-height: 1.4;
}

.debate-veto-banner strong {
  color: var(--nt-danger);
}

.debate-expand-btn {
  min-height: 0;
  height: 22px;
  padding: 0 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-bg-2);
  color: var(--nt-text-2);
  font-size: var(--nt-fs-micro);
  white-space: nowrap;
  flex-shrink: 0;
  cursor: pointer;
  transition:
    background var(--nt-transition),
    border-color var(--nt-transition),
    color var(--nt-transition);
}

.debate-expand-btn:hover {
  background: var(--nt-bg-3);
  border-color: var(--nt-border-2);
  color: var(--nt-text-1);
}

.debate-expand-btn:focus-visible {
  outline: none;
  box-shadow: 0 0 0 2px var(--nt-focus-ring);
}

.split-row {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: var(--nt-fs-caption);
  border-radius: var(--nt-radius-s);
}

.split-row.is-dimmed,
.dim-grid.is-dimmed {
  opacity: 0.58;
}

.split-row.is-clickable {
  padding: 2px 4px;
  margin: -2px -4px;
  cursor: pointer;
  transition: background var(--nt-transition);
}

.split-row.is-clickable:hover {
  background: var(--nt-bg-2);
}

.split-row.is-clickable:focus-visible {
  outline: none;
  box-shadow: 0 0 0 2px var(--nt-focus-ring);
}

.split-bull {
  color: var(--nt-up);
  font-weight: 600;
}

.split-bear {
  color: var(--nt-warn);
  font-weight: 600;
}

.split-track {
  flex: 1;
  display: flex;
  height: 7px;
  border-radius: var(--nt-radius-pill);
  overflow: hidden;
  background: var(--nt-bg-3);
}

.split-track__bull {
  background: var(--nt-up);
  transition: width var(--nt-transition);
}

.split-track__bear {
  background: var(--nt-warn);
  transition: width var(--nt-transition);
}

.dim-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 8px;
}

.dim-item {
  display: flex;
  flex-direction: column;
  gap: 4px;
  min-height: 0;
  padding: 8px;
  text-align: left;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-inset);
  color: var(--nt-text-1);
  font: inherit;
  cursor: pointer;
  transition: border-color var(--nt-transition);
}

.dim-item:hover {
  border-color: var(--nt-border-2);
}

.dim-item:focus-visible {
  outline: none;
  box-shadow: 0 0 0 2px var(--nt-focus-ring);
}

.dim-item.against {
  border-color: var(--nt-warn);
}

.dim-item.focus {
  border-color: var(--nt-accent);
}

.dim-item__top {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 4px;
  font-size: var(--nt-fs-caption);
}

.dim-item__name {
  color: var(--nt-text-2);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.dim-kind {
  font-style: normal;
  font-size: var(--nt-fs-micro);
}

.dim-kind--ai {
  color: var(--nt-ai);
}

.dim-kind--rule {
  color: var(--nt-accent);
}

.dim-item__score {
  color: var(--nt-accent);
  font-weight: 700;
}

.dim-item.ai .dim-item__score {
  color: var(--nt-ai);
}

.dim-item.against .dim-item__score {
  color: var(--nt-warn);
}

.dim-bar {
  width: 100%;
  height: 4px;
  border-radius: var(--nt-radius-pill);
  overflow: hidden;
  background: var(--nt-bg-2);
}

.dim-bar__fill {
  display: block;
  height: 100%;
  background: var(--nt-accent);
}

.dim-item.ai .dim-bar__fill {
  background: var(--nt-ai);
}

.dim-item.against .dim-bar__fill {
  background: var(--nt-warn);
}

.dim-item__note {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.debate-drawer {
  padding-top: 4px;
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}
</style>
