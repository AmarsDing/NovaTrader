<script setup lang="ts">
/**
 * 缺失取数自愈紧凑徽章 + 内联弹层（严格遵守 AGENTS.md §6 #19）：
 * - 绝不在主视图大版面平铺告警墙，收敛为工具栏紧凑计数徽章「缺失项 (N)」；
 * - 点击展开内联浮层，列出失败工具明细与一键「单点重试补数」及「用补齐数据重算」；
 * - 支持 Esc 优先消费关闭（不误关外层抽屉）及点击外部关闭。
 */
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import type { SseMissingTask } from '@/api/sse-client'
import NtBadge from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtIcon from '@/ui/NtIcon.vue'

const props = withDefaults(
  defineProps<{
    items: SseMissingTask[]
    busy?: boolean
    retryingId?: string
    disabled?: boolean
  }>(),
  {
    busy: false,
    retryingId: '',
    disabled: false,
  },
)

const emit = defineEmits<{
  (e: 'retry-one', item: SseMissingTask): void
  (e: 'rerun-all'): void
}>()

const open = ref(false)
const hostRef = ref<HTMLElement | null>(null)
const triggerRef = ref<HTMLButtonElement | null>(null)

const unrecoveredCount = computed(() => props.items.filter((i) => !i.recovered).length)
const recoveredCount = computed(() => props.items.filter((i) => i.recovered).length)

function toggle() {
  open.value = !open.value
}

function close(restoreFocus = false) {
  open.value = false
  if (restoreFocus) {
    triggerRef.value?.focus()
  }
}

function onDocClick(ev: MouseEvent) {
  if (!open.value) return
  if (hostRef.value && !hostRef.value.contains(ev.target as Node)) {
    close(false)
  }
}

function onKeydown(ev: KeyboardEvent) {
  if (ev.key === 'Escape' && open.value) {
    ev.preventDefault()
    ev.stopPropagation()
    close(true)
  }
}

onMounted(() => {
  document.addEventListener('mousedown', onDocClick)
  window.addEventListener('keydown', onKeydown, true)
})

onBeforeUnmount(() => {
  document.removeEventListener('mousedown', onDocClick)
  window.removeEventListener('keydown', onKeydown, true)
})
</script>

<template>
  <div v-if="items.length" ref="hostRef" class="missing-wrap">
    <button
      ref="triggerRef"
      type="button"
      class="missing-trigger"
      :class="unrecoveredCount > 0 ? 'is-warn' : 'is-healed'"
      :aria-expanded="open"
      aria-haspopup="dialog"
      @click="toggle"
    >
      <NtIcon :name="unrecoveredCount > 0 ? 'warning' : 'check'" :size="14" />
      <span class="missing-trigger__label">
        {{ unrecoveredCount > 0 ? `缺失项 (${unrecoveredCount})` : `已补齐 (${recoveredCount})` }}
      </span>
    </button>

    <div v-if="open" class="missing-popover" role="dialog" aria-label="缺失取数自愈清单">
      <header class="missing-popover__head">
        <div class="missing-popover__title">
          <NtIcon name="warning" :size="14" />
          <span>数据缺失自愈</span>
          <span class="mono missing-popover__count">{{ unrecoveredCount }}/{{ items.length }}</span>
        </div>
        <button type="button" class="missing-close" aria-label="关闭缺失清单" @click="close(true)">
          <NtIcon name="close" :size="14" />
        </button>
      </header>

      <ul class="missing-list">
        <li v-for="item in items" :key="item.id || `${item.stage}-${item.tool}`" class="missing-row">
          <div class="missing-row__info">
            <div class="missing-row__top">
              <span class="missing-row__tool mono">{{ item.tool || 'unknown_tool' }}</span>
              <NtBadge :tone="item.recovered ? 'success' : 'warn'">
                {{ item.recovered ? '已补齐' : '缺失' }}
              </NtBadge>
              <span v-if="item.retryCount !== null && item.retryCount > 0" class="missing-row__retry mono">
                重试 {{ item.retryCount }}
              </span>
            </div>
            <p class="missing-row__reason">{{ item.lastError || item.reason || '源未返回有效记录' }}</p>
          </div>

          <NtButton
            v-if="!item.recovered"
            size="sm"
            variant="ghost"
            icon="refresh"
            :loading="retryingId === item.id"
            :disabled="busy || disabled"
            @click="emit('retry-one', item)"
          >
            单点重试补数
          </NtButton>
        </li>
      </ul>

      <footer class="missing-popover__foot">
        <NtButton
          size="sm"
          variant="primary"
          icon="refresh"
          :loading="busy && !retryingId"
          :disabled="busy || disabled"
          @click="emit('rerun-all')"
        >
          用补齐数据重算
        </NtButton>
      </footer>
    </div>
  </div>
</template>

<style scoped>
.missing-wrap {
  position: relative;
  display: inline-flex;
  flex-shrink: 0;
}

.missing-trigger {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  min-height: 24px;
  padding: 0 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid color-mix(in srgb, var(--nt-warn) 45%, transparent);
  background: var(--nt-warn-soft);
  color: var(--nt-warn);
  font: 600 var(--nt-fs-micro)/1 var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
  flex-shrink: 0;
  cursor: pointer;
  transition:
    background var(--nt-transition),
    border-color var(--nt-transition);
}

.missing-trigger.is-healed {
  border-color: color-mix(in srgb, var(--nt-success) 45%, transparent);
  background: var(--nt-success-soft);
  color: var(--nt-success);
}

.missing-trigger:hover {
  border-color: currentColor;
}

.missing-trigger:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.missing-popover {
  position: absolute;
  top: calc(100% + 6px);
  right: 0;
  z-index: 95;
  width: min(380px, calc(100vw - 32px));
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 12px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-overlay-border);
  background: var(--nt-overlay-bg);
  -webkit-backdrop-filter: var(--nt-overlay-filter);
  backdrop-filter: var(--nt-overlay-filter);
  box-shadow: var(--nt-shadow-depth);
}

.missing-popover__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  min-height: 28px;
  padding-bottom: 6px;
  border-bottom: 1px solid var(--nt-border-1);
}

.missing-popover__title {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  color: var(--nt-warn);
}

.missing-popover__count {
  color: var(--nt-text-3);
  font-weight: 500;
}

.missing-close {
  display: inline-grid;
  place-items: center;
  width: 24px;
  height: 24px;
  padding: 0;
  border-radius: var(--nt-radius-s);
  border: 1px solid transparent;
  background: transparent;
  color: var(--nt-text-3);
  cursor: pointer;
}

.missing-close:hover {
  color: var(--nt-text-1);
  background: var(--nt-bg-2);
}

.missing-close:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.missing-list {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 6px;
  max-height: 220px;
  overflow-y: auto;
}

.missing-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
}

.missing-row__info {
  display: flex;
  flex-direction: column;
  gap: 4px;
  min-width: 0;
  flex: 1;
}

.missing-row__top {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}

.missing-row__tool {
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  color: var(--nt-text-1);
}

.missing-row__retry {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.missing-row__reason {
  margin: 0;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  line-height: 1.4;
  word-break: break-word;
}

.missing-popover__foot {
  display: flex;
  justify-content: flex-end;
  padding-top: 6px;
  border-top: 1px solid var(--nt-border-1);
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}
</style>
