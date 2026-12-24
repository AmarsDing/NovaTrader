<script setup lang="ts">
/**
 * 说明小图标（工作区前端规则第 20 条）：16px 圆圈感叹号，悬停或键盘聚焦时弹出说明。
 * 口径、阈值、数据来源这类解释一律放这里，不在界面上常驻成段文字。
 */
import NtTooltip from '@/ui/NtTooltip.vue'

withDefaults(defineProps<{ text: string; placement?: 'top' | 'bottom' }>(), { placement: 'top' })
</script>

<template>
  <NtTooltip :text="text" :placement="placement">
    <button type="button" class="nt-hint" :aria-label="text" @click.stop.prevent>!</button>
  </NtTooltip>
</template>

<style scoped>
.nt-hint {
  display: inline-grid;
  place-items: center;
  flex: none;
  width: 16px;
  height: 16px;
  /* 全局 button 有 32px 最小高度与内边距，这里要清掉 */
  min-width: 0;
  min-height: 0;
  padding: 0;
  border: 1px solid currentColor;
  border-radius: var(--nt-radius-pill);
  background: none;
  color: var(--nt-text-3);
  font: 600 10px/1 var(--nt-font-sans);
  cursor: help;
  opacity: 0.8;
}

.nt-hint:hover {
  color: var(--nt-text-1);
  opacity: 1;
}

.nt-hint:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}
</style>
