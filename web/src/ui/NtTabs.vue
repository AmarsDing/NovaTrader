<script setup lang="ts">
/**
 * NtTabs（W1-T3）：
 * - 完整 WAI-ARIA tablist 键盘导航（ArrowLeft / ArrowRight / Home / End + roving tabindex）；
 * - 密度联动高度（normal 32px / compact 28px）。
 */
import { nextTick, ref } from 'vue'

export interface TabItem {
  value: string | number
  label: string
}

const props = withDefaults(defineProps<{ modelValue?: string | number | null; items?: TabItem[] }>(), {
  modelValue: '',
  items: () => [],
})

const emit = defineEmits<{ (e: 'update:modelValue', value: string | number): void }>()

const listRef = ref<HTMLElement | null>(null)

function isSelected(tab: TabItem): boolean {
  return String(tab.value) === String(props.modelValue)
}

function selectByIndex(index: number) {
  const list = props.items
  if (!list.length) return
  const clamped = (index + list.length) % list.length
  const item = list[clamped]
  emit('update:modelValue', item.value)
  void nextTick(() => {
    const btns = listRef.value?.querySelectorAll<HTMLButtonElement>('[role="tab"]')
    btns?.[clamped]?.focus()
  })
}

function onKeydown(event: KeyboardEvent, index: number) {
  if (event.key === 'ArrowRight') {
    event.preventDefault()
    selectByIndex(index + 1)
  } else if (event.key === 'ArrowLeft') {
    event.preventDefault()
    selectByIndex(index - 1)
  } else if (event.key === 'Home') {
    event.preventDefault()
    selectByIndex(0)
  } else if (event.key === 'End') {
    event.preventDefault()
    selectByIndex(props.items.length - 1)
  }
}
</script>

<template>
  <div ref="listRef" class="nt-tabs" role="tablist">
    <button
      v-for="(tab, idx) in items"
      :key="String(tab.value)"
      type="button"
      role="tab"
      :aria-selected="isSelected(tab)"
      :tabindex="isSelected(tab) || (!items.some(isSelected) && idx === 0) ? 0 : -1"
      class="nt-tabs__item"
      :class="{ on: isSelected(tab) }"
      @click="emit('update:modelValue', tab.value)"
      @keydown="onKeydown($event, idx)"
    >
      {{ tab.label }}
    </button>
  </div>
</template>

<style scoped>
.nt-tabs {
  display: flex;
  gap: 2px;
  min-width: 0;
  overflow-x: auto;
  scrollbar-width: none;
  border-bottom: 1px solid var(--nt-border-1);
}

.nt-tabs::-webkit-scrollbar {
  display: none;
}

.nt-tabs__item {
  position: relative;
  min-height: var(--nt-ctl-h, 32px);
  padding: 0 12px;
  font-size: var(--nt-fs-panel);
  font-weight: 500;
  color: var(--nt-text-2);
  background: transparent;
  border: none;
  white-space: nowrap;
  flex-shrink: 0;
  cursor: pointer;
  transition: color var(--nt-transition);
}

:global(:root[data-density='compact']) .nt-tabs__item {
  min-height: var(--nt-ctl-h, 28px);
  padding: 0 8px;
}

.nt-tabs__item:hover {
  color: var(--nt-text-1);
}

.nt-tabs__item.on {
  color: var(--nt-tab-on-fg, var(--nt-accent));
}

.nt-tabs__item:focus-visible {
  outline: none;
  box-shadow: inset 0 0 0 2px var(--nt-focus-ring);
}

.nt-tabs__item.on::after {
  content: '';
  position: absolute;
  left: 12px;
  right: 12px;
  bottom: -1px;
  height: 2px;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-accent);
}
</style>
