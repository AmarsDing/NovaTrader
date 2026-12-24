<script setup lang="ts">
/**
 * 风险预算（业务深度方案第一期 D1 + W1-T3 精修）：回答「还能加仓吗」。
 * - ratio === 0 或缺失时严格返回 0%（不画虚假 2% 绿条）；仅 ratio > 0 时保底 2% 可见细丝；
 * - 紧凑操作按钮 min-height: 0 防全局 button 32px 膨胀。
 */
import type { BudgetRow } from '@/view/deck-pulse'
import NtHint from '@/ui/NtHint.vue'

withDefaults(defineProps<{ rows: BudgetRow[]; ready?: boolean }>(), { ready: true })
const emit = defineEmits<{ (e: 'more'): void }>()

function width(r: BudgetRow): string {
  if (r.ratio == null || !Number.isFinite(r.ratio) || r.ratio <= 0) return '0%'
  return `${Math.max(2, Math.min(100, r.ratio * 100))}%`
}
</script>

<template>
  <div class="budget">
    <div class="budget__head">
      <span class="budget__title">风险预算</span>
      <NtHint text="风控链 R07–R15 的上限与当前用量，含情绪系数。用量达到 70% 变黄，90% 变红。账户快照不完整时显示缺失，不按 0 算。" />
      <button type="button" class="nd-link budget__more" @click="emit('more')">风控链</button>
    </div>
    <ul v-if="rows.length" class="budget__list">
      <li v-for="r in rows" :key="r.key" class="budget__row" :class="`is-${r.tone}`">
        <span class="budget__name" :title="r.note">{{ r.name }}</span>
        <span class="budget__val mono">{{ r.usedText }}<span class="t3"> / {{ r.limitText }}</span></span>
        <span class="budget__left">{{ r.leftText || (r.tone === 'unknown' ? '未核对' : '') }}</span>
        <span class="budget__bar" aria-hidden="true"><i :style="{ width: width(r) }" /></span>
      </li>
    </ul>
    <p v-else class="budget__empty">{{ ready ? '风控没有返回限额。' : '风控限额没有返回。' }}</p>
  </div>
</template>

<style scoped>
.budget {
  padding: 12px var(--nt-gutter, 20px) 16px;
}

.budget__head {
  display: flex;
  align-items: center;
  gap: 8px;
  min-height: 24px;
  margin-bottom: 8px;
}

.budget__title {
  font-size: var(--nt-fs-panel);
  font-weight: 600;
  color: var(--nt-text-1);
}

.budget__more {
  margin-left: auto;
  min-height: 0;
  height: 22px;
  padding: 0 8px;
  line-height: 1;
}

.budget__list {
  display: grid;
  gap: 8px;
  margin: 0;
  padding: 0;
  list-style: none;
}

.budget__row {
  display: grid;
  grid-template-columns: minmax(64px, auto) minmax(0, 1fr) auto;
  align-items: baseline;
  gap: 4px 12px;
  font-size: var(--nt-fs-caption);
}

.budget__name {
  color: var(--nt-text-2);
  white-space: nowrap;
}

.budget__val {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--nt-text-1);
}

.budget__left {
  color: var(--nt-text-3);
  white-space: nowrap;
}

.budget__bar {
  grid-column: 1 / -1;
  display: block;
  height: 4px;
  overflow: hidden;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-bg-3);
}

.budget__bar > i {
  display: block;
  height: 100%;
  border-radius: inherit;
  background: var(--nt-success);
}

.is-warn .budget__bar > i {
  background: var(--nt-warn);
}

.is-warn .budget__left {
  color: var(--nt-warn);
}

.is-danger .budget__bar > i {
  background: var(--nt-danger);
}

.is-danger .budget__left {
  color: var(--nt-danger);
}

.is-unknown .budget__val {
  color: var(--nt-text-3);
}

.budget__empty {
  margin: 0;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

.t3 {
  color: var(--nt-text-3);
}
</style>
