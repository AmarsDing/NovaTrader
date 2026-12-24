<script setup lang="ts">
/**
 * NtStatCard（W1-T3 精修）：
 * 发丝线三段式解剖（Head 标签+提示 / Value 主数值 / Sub 辅说明）；
 * 支持 variant="hairline" 无外框发丝矩阵单元与默认 card 卡片两态，严格等宽 tabular-nums。
 */
import NtHint from '@/ui/NtHint.vue'

export type StatTone = 'neutral' | 'up' | 'down' | 'accent' | 'warn' | 'danger' | 'success'

withDefaults(
  defineProps<{
    label: string
    value: string
    sub?: string
    hint?: string
    tone?: StatTone
    hero?: boolean
    /** 'card' 独立发丝边框卡（默认，兼容存量）；'hairline' 矩阵单元格（消除盒子套盒子）。 */
    variant?: 'card' | 'hairline'
  }>(),
  { sub: '', hint: '', tone: 'neutral', hero: false, variant: 'card' },
)
</script>

<template>
  <article
    class="nt-stat"
    :class="[`nt-stat--${variant}`, { 'nt-stat--hero': hero }]"
  >
    <header class="nt-stat__head">
      <p class="nt-stat__k">{{ label }}</p>
      <NtHint v-if="hint" :text="hint" />
    </header>
    <p class="nt-stat__v" :class="[tone, { 'nt-holo-num': hero }]">{{ value }}</p>
    <p v-if="sub" class="nt-stat__s">{{ sub }}</p>
    <slot />
  </article>
</template>

<style scoped>
.nt-stat {
  display: flex;
  flex-direction: column;
  gap: 4px;
  min-width: 0;
  padding: 12px;
  background: var(--nt-data-bg, var(--nt-bg-1));
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-m);
}

.nt-stat--hairline {
  padding: 8px 12px;
  background: transparent;
  border: none;
  border-radius: 0;
}

.nt-stat__head {
  display: flex;
  align-items: center;
  gap: 4px;
  min-width: 0;
}

.nt-stat__k {
  margin: 0;
  font-size: var(--nt-fs-micro);
  line-height: 1.3;
  color: var(--nt-text-3);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.nt-stat__v {
  margin: 0;
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  font-size: var(--nt-fs-num-lg);
  line-height: 1.25;
  font-weight: 700;
  color: var(--nt-text-1);
}

.nt-stat--hero .nt-stat__v {
  font-size: var(--nt-fs-hero);
  /* hero 档须排在 tone 规则之前，涨跌等语义色仍压过 hero 档 */
  color: var(--nt-text-0, var(--nt-text-1));
}

.nt-stat__v.up {
  color: var(--nt-up);
}

.nt-stat__v.down {
  color: var(--nt-down);
}

.nt-stat__v.accent {
  color: var(--nt-accent);
}

.nt-stat__v.warn {
  color: var(--nt-warn);
}

.nt-stat__v.danger {
  color: var(--nt-danger);
}

.nt-stat__v.success {
  color: var(--nt-success);
}

.nt-stat__s {
  margin: 0;
  padding-top: 4px;
  border-top: 1px solid var(--nt-border-0);
  font-size: var(--nt-fs-micro);
  line-height: 1.35;
  color: var(--nt-text-2);
}
</style>
