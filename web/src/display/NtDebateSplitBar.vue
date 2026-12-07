<script setup lang="ts">
/**
 * 投委会多空博弈分裂条（融合 TradingAgents-CN 多空辩论 + 长桥分裂拔河条 + FinRobot 规则/AI硬隔离）。
 * 纯展示件：只消费 DeskTicket 的 votes / objections / degraded，不引入 store/router。
 */
import { computed } from 'vue'
import type { DimVote } from '@/view/decision-desk'

const props = defineProps<{
  votes: DimVote[]
  objections: string[]
  degraded: boolean
  focusDim?: string
}>()

const emit = defineEmits<{ (e: 'point-dim', key: string): void }>()

const validScores = computed(() => props.votes.map((v) => v.score).filter((n): n is number => n != null))

/** 多空共振比例：由有效四维均值推导；无有效分数时返回 null（没取到 ≠ 0）。 */
const bullPct = computed<number | null>(() => {
  if (!validScores.value.length) return null
  const avg = validScores.value.reduce((a, b) => a + b, 0) / validScores.value.length
  return Math.max(5, Math.min(95, Math.round(avg)))
})

function kindOf(key: string): '规则' | 'AI' {
  return key === 'technical' || key === 'capital' ? '规则' : 'AI'
}
</script>

<template>
  <div class="debate-box">
    <div class="debate-head">
      <span class="debate-title">✦ 投委会四维博弈</span>
      <span v-if="degraded" class="debate-status warn">模型降级 · 仅规则分</span>
      <span v-else-if="objections.length" class="debate-status warn">存在 {{ objections.length }} 项异议</span>
      <span v-else-if="bullPct != null" class="debate-status ok">四维方向一致</span>
      <span v-else class="debate-status muted">四维未调用</span>
    </div>

    <div class="split-row mono">
      <span class="split-bull">{{ bullPct != null ? `多 ${bullPct}%` : '多 —' }}</span>
      <div class="split-track" role="img" :aria-label="bullPct != null ? `多方共振 ${bullPct}%` : '暂无评分'">
        <span class="split-track__bull" :style="{ width: `${bullPct ?? 50}%` }" />
        <span class="split-track__bear" :style="{ width: `${bullPct != null ? 100 - bullPct : 50}%` }" />
      </div>
      <span class="split-bear">{{ bullPct != null ? `阻 ${100 - bullPct}%` : '阻 —' }}</span>
    </div>

    <div class="dim-grid">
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
  </div>
</template>

<style scoped>
.debate-box {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 12px 12px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-bg);
}

.debate-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  font-size: var(--nt-fs-caption);
}

.debate-title {
  font-weight: 600;
  color: var(--nt-ai);
}

.debate-status {
  font-size: var(--nt-fs-micro);
}

.debate-status.ok {
  color: var(--nt-success);
}

.debate-status.warn {
  color: var(--nt-warn);
}

.debate-status.muted {
  color: var(--nt-text-3);
}

.split-row {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: var(--nt-fs-caption);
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
  padding: 8px 8px;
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
  color: var(--nt-accent-2);
}

.dim-item__score {
  color: var(--nt-accent-2);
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
  background: var(--nt-accent-2);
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

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}
</style>
