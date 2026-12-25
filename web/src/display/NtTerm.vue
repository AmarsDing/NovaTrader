<script setup lang="ts">
/**
 * 术语小提示：给一个词加虚下划线，悬停或键盘聚焦时弹出大白话解释。
 * 解释统一来自 utils/glossary；没收录的词、或用户在外观里关掉提示时，退回普通文字，不占焦点。
 * 放在按钮 / 可点击行里时传 passive：只留悬停，不再多一个 Tab 停靠点（避免嵌套可聚焦元素）。
 */
import { computed } from 'vue'
import NtTooltip from '@/ui/NtTooltip.vue'
import { termTipsEnabled } from '@/ui/term-tips'
import { glossaryText } from '@/utils/glossary'

const props = withDefaults(
  defineProps<{ term: string; placement?: 'top' | 'bottom'; passive?: boolean }>(),
  { placement: 'top', passive: false },
)
const text = computed(() => (termTipsEnabled.value ? glossaryText(props.term) : ''))
</script>

<template>
  <NtTooltip v-if="text" :text="text" :placement="placement">
    <span class="nt-term" :tabindex="passive ? undefined : 0"><slot>{{ term }}</slot></span>
  </NtTooltip>
  <span v-else><slot>{{ term }}</slot></span>
</template>

<style scoped>
.nt-term {
  color: inherit;
  text-decoration: underline dotted var(--nt-text-3);
  text-underline-offset: 3px;
  cursor: help;
}

.nt-term:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
  border-radius: var(--nt-radius-s);
}
</style>
