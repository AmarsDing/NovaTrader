<script setup lang="ts">
import { onUnmounted, ref } from 'vue'

withDefaults(defineProps<{ text?: string; placement?: 'top' | 'bottom' }>(), {
  text: '',
  placement: 'top',
})

const open = ref(false)
const host = ref<HTMLElement | null>(null)
/** 宿主靠近视口左右边缘时气泡改为贴边对齐，避免被截断 */
const edge = ref<'' | 'left' | 'right'>('')
let timer: ReturnType<typeof setTimeout> | null = null

function show() {
  const r = host.value?.getBoundingClientRect()
  edge.value = !r ? '' : r.right > window.innerWidth - 140 ? 'right' : r.left < 140 ? 'left' : ''
  timer = setTimeout(() => {
    open.value = true
  }, 200)
}

function hide() {
  if (timer) clearTimeout(timer)
  timer = null
  open.value = false
}

onUnmounted(() => {
  if (timer) clearTimeout(timer)
})
</script>

<template>
  <span ref="host" class="nt-tip" @mouseenter="show" @mouseleave="hide" @focusin="show" @focusout="hide">
    <slot />
    <span v-if="open && text" class="nt-tip__bubble" :class="[`nt-tip__bubble--${placement}`, edge ? `nt-tip__bubble--${edge}` : '']" role="tooltip">
      {{ text }}
    </span>
  </span>
</template>

<style scoped>
.nt-tip {
  position: relative;
  display: inline-flex;
}

.nt-tip__bubble {
  position: absolute;
  left: 50%;
  z-index: 60;
  /* 宿主常是 16px 图标：不设 max-content 会按宿主宽度逐字换行 */
  width: max-content;
  max-width: 260px;
  padding: 4px 8px;
  font-size: var(--nt-fs-caption);
  line-height: 1.45;
  color: var(--nt-text-1);
  white-space: normal;
  background: var(--nt-bg-3);
  border: 1px solid var(--nt-border-2);
  border-radius: var(--nt-radius-m);
  box-shadow: var(--nt-edge-light), var(--nt-shadow-depth);
  pointer-events: none;
}

.nt-tip__bubble--top {
  bottom: calc(100% + 8px);
  transform: translateX(-50%);
}

.nt-tip__bubble--bottom {
  top: calc(100% + 8px);
  transform: translateX(-50%);
}

.nt-tip__bubble--right {
  left: auto;
  right: 0;
  transform: none;
}

.nt-tip__bubble--left {
  left: 0;
  transform: none;
}
</style>
