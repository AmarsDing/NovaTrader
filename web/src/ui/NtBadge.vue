<script setup lang="ts">
export type BadgeTone = 'neutral' | 'accent' | 'success' | 'warn' | 'danger' | 'info' | 'ai' | 'up' | 'down'

withDefaults(defineProps<{ tone?: BadgeTone; dot?: boolean }>(), { tone: 'neutral', dot: false })
</script>

<template>
  <span class="nt-badge" :class="`nt-badge--${tone}`">
    <i v-if="dot" class="nt-badge__dot" aria-hidden="true" />
    <slot />
  </span>
</template>

<style scoped>
.nt-badge {
  display: inline-flex;
  align-items: center;
  flex-shrink: 0;
  gap: 4px;
  min-height: 20px;
  padding: 1px 7px;
  font-size: var(--nt-fs-caption);
  font-weight: var(--nt-badge-weight, 600);
  font-variant-numeric: tabular-nums;
  line-height: 16px;
  /* 形状与柔底浓度走组件令牌：Aether 是胶囊 + 描边，曜石是小方角、极细发丝内边、12% 柔底 */
  border-radius: var(--nt-badge-radius, var(--nt-radius-pill));
  border: var(--nt-badge-border-w, 1px) solid var(--nt-border-1);
  box-shadow: inset 0 0 0 1px var(--nt-border-0);
  color: var(--nt-text-2);
  background: var(--nt-bg-2);
  white-space: nowrap;
}

.nt-badge--accent {
  color: color-mix(in srgb, var(--nt-accent) 78%, var(--nt-text-1));
  border-color: var(--nt-accent-border);
  box-shadow: inset 0 0 0 1px color-mix(in srgb, var(--nt-accent) 24%, transparent);
  background: var(--nt-accent-soft);
}

.nt-badge--success {
  color: color-mix(in srgb, var(--nt-success) 78%, var(--nt-text-1));
  border-color: color-mix(in srgb, var(--nt-success) 40%, transparent);
  box-shadow: inset 0 0 0 1px color-mix(in srgb, var(--nt-success) 24%, transparent);
  background: color-mix(in srgb, var(--nt-success) var(--nt-badge-tint, 8%), transparent);
}

.nt-badge--warn {
  color: color-mix(in srgb, var(--nt-warn) 78%, var(--nt-text-1));
  border-color: color-mix(in srgb, var(--nt-warn) 40%, transparent);
  box-shadow: inset 0 0 0 1px color-mix(in srgb, var(--nt-warn) 24%, transparent);
  background: color-mix(in srgb, var(--nt-warn) var(--nt-badge-tint, 8%), transparent);
}

.nt-badge--danger {
  color: color-mix(in srgb, var(--nt-danger) 78%, var(--nt-text-1));
  border-color: color-mix(in srgb, var(--nt-danger) 40%, transparent);
  box-shadow: inset 0 0 0 1px color-mix(in srgb, var(--nt-danger) 24%, transparent);
  background: color-mix(in srgb, var(--nt-danger) var(--nt-badge-tint, 8%), transparent);
}

/* B1.5 留账：info 蓝词已全站收编（产物面零调用），本档只为走查页 golden 定格帧续命——
   graphics-update 重刷批随「走查行换轨 ai」一并删除。 */
.nt-badge--info {
  color: color-mix(in srgb, var(--nt-info) 78%, var(--nt-text-1));
  border-color: color-mix(in srgb, var(--nt-info) 40%, transparent);
  box-shadow: inset 0 0 0 1px color-mix(in srgb, var(--nt-info) 24%, transparent);
  background: color-mix(in srgb, var(--nt-info) var(--nt-badge-tint, 8%), transparent);
}

/* AI 紫章（直觉2 第五个词）：AI 产物/研判语义专用，不再借 info 蓝或 accent 顶替。 */
.nt-badge--ai {
  color: color-mix(in srgb, var(--nt-ai) 78%, var(--nt-text-1));
  border-color: color-mix(in srgb, var(--nt-ai) 40%, transparent);
  box-shadow: inset 0 0 0 1px color-mix(in srgb, var(--nt-ai) 24%, transparent);
  background: color-mix(in srgb, var(--nt-ai) var(--nt-badge-tint, 8%), transparent);
}

/* 涨跌方向章（红涨绿跌 §0.3 冻结）：封板等市场语义不再借 danger/success。 */
.nt-badge--up {
  color: color-mix(in srgb, var(--nt-up) 78%, var(--nt-text-1));
  border-color: color-mix(in srgb, var(--nt-up) 40%, transparent);
  box-shadow: inset 0 0 0 1px color-mix(in srgb, var(--nt-up) 24%, transparent);
  background: color-mix(in srgb, var(--nt-up) var(--nt-badge-tint, 8%), transparent);
}

.nt-badge--down {
  color: color-mix(in srgb, var(--nt-down) 78%, var(--nt-text-1));
  border-color: color-mix(in srgb, var(--nt-down) 40%, transparent);
  box-shadow: inset 0 0 0 1px color-mix(in srgb, var(--nt-down) 24%, transparent);
  background: color-mix(in srgb, var(--nt-down) var(--nt-badge-tint, 8%), transparent);
}

.nt-badge__dot {
  width: 5px;
  height: 5px;
  flex-shrink: 0;
  border-radius: 50%;
  background: currentColor;
}
</style>
