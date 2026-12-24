<script setup lang="ts">
/**
 * 顶部紧凑「未完成 (N)」断点检查点下拉菜单：
 * - 列出 paused / running / aborted / failed 状态的检查点（thread_id）；
 * - 支持一键按 thread_id 断点续跑（resume）；
 * - 支持 Esc 优先关闭与点击外部关闭。
 */
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import type { RunCheckpoint } from '@/api/sse-client'
import NtBadge, { type BadgeTone } from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtIcon from '@/ui/NtIcon.vue'
import { clock } from '@/utils/format'
import { computeModeLabel } from './types'

const props = withDefaults(
  defineProps<{
    checkpoints: RunCheckpoint[]
    loading?: boolean
    offline?: boolean
    busy?: boolean
    disabled?: boolean
    activeThreadId?: string
  }>(),
  {
    loading: false,
    offline: false,
    busy: false,
    disabled: false,
    activeThreadId: '',
  },
)

const emit = defineEmits<{
  (e: 'resume', cp: RunCheckpoint): void
  (e: 'refresh'): void
}>()

const open = ref(false)
const hostRef = ref<HTMLElement | null>(null)
const triggerRef = ref<HTMLButtonElement | null>(null)

const unfinished = computed(() =>
  props.checkpoints.filter((cp) => cp.status !== 'done'),
)

function isResumable(cp: RunCheckpoint): boolean {
  return cp.status !== 'aborted' && cp.status !== 'done'
}

function resumeDisabledReason(cp: RunCheckpoint): string {
  if (props.disabled) return '只读角色不可续跑'
  if (cp.status === 'aborted') return '任务已中止，无法恢复'
  if (props.busy) return '当前已有流式任务运行中'
  return ''
}

function statusMeta(status: string): { label: string; tone: BadgeTone } {
  switch (status) {
    case 'paused':
      return { label: '已暂停', tone: 'warn' }
    case 'running':
      return { label: '运行中', tone: 'ai' }
    case 'aborted':
      return { label: '已中止', tone: 'neutral' }
    case 'failed':
      return { label: '失败', tone: 'danger' }
    default:
      return { label: status || '—', tone: 'neutral' }
  }
}

function unrecoveredMissing(cp: RunCheckpoint): number {
  return cp.missingTasks.filter((m) => !m.recovered).length
}

function toggle() {
  open.value = !open.value
  if (open.value) emit('refresh')
}

function close(restoreFocus = false) {
  open.value = false
  if (restoreFocus) {
    triggerRef.value?.focus()
  }
}

function onSelectResume(cp: RunCheckpoint) {
  if (props.disabled || props.busy || !isResumable(cp)) return
  close(false)
  emit('resume', cp)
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
  <div ref="hostRef" class="cp-wrap">
    <button
      ref="triggerRef"
      type="button"
      class="cp-trigger"
      :class="{ 'has-items': unfinished.length > 0, 'is-offline': offline && !unfinished.length }"
      :aria-expanded="open"
      aria-haspopup="menu"
      @click="toggle"
    >
      <span v-if="unfinished.length > 0 || offline" class="cp-dot" :class="{ 'is-offline': offline && !unfinished.length }" aria-hidden="true" />
      <span class="mono">未完成 ({{ offline && !unfinished.length ? '—' : unfinished.length }})</span>
    </button>

    <div v-if="open" class="cp-menu" role="menu" aria-label="未完成研判断点检查点">
      <header class="cp-menu__head">
        <div class="cp-menu__head-left">
          <span class="cp-menu__title">断点检查点 · 续跑</span>
          <NtBadge v-if="offline && unfinished.length" tone="warn">离线缓存</NtBadge>
        </div>
        <button
          type="button"
          class="cp-refresh"
          :disabled="loading"
          aria-label="刷新检查点列表"
          @click="emit('refresh')"
        >
          <NtIcon name="refresh" :size="14" />
        </button>
      </header>

      <div v-if="offline && !unfinished.length" class="cp-offline" role="status">
        <div class="cp-offline__main">
          <NtBadge tone="warn">离线</NtBadge>
          <span class="cp-offline__text">检查点服务暂不可达（未完成 —）</span>
        </div>
        <button type="button" class="cp-retry" :disabled="loading" @click="emit('refresh')">
          重试
        </button>
      </div>
      <div v-else-if="loading && !unfinished.length" class="cp-empty">加载中…</div>
      <div v-else-if="!unfinished.length" class="cp-empty">暂无未完成检查点</div>
      <ul v-else class="cp-list">
        <li
          v-for="cp in unfinished"
          :key="cp.threadId"
          class="cp-item"
          :class="{ 'is-active': cp.threadId === activeThreadId }"
          role="menuitem"
        >
          <div class="cp-item__main">
            <div class="cp-item__top">
              <strong class="mono cp-item__sym">{{ cp.symbol || '—' }}</strong>
              <NtBadge :tone="statusMeta(cp.status).tone">{{ statusMeta(cp.status).label }}</NtBadge>
              <span class="cp-item__mode">{{ computeModeLabel(cp.mode) }}</span>
            </div>
            <div class="cp-item__meta mono">
              <span>已完成 {{ cp.completedStages.length }} 步</span>
              <span v-if="unrecoveredMissing(cp) > 0" class="cp-item__miss">
                缺失 {{ unrecoveredMissing(cp) }}
              </span>
              <span v-if="cp.updatedAt">{{ clock(cp.updatedAt) }}</span>
            </div>
          </div>

          <NtButton
            size="sm"
            variant="ghost"
            :disabled="busy || disabled || !isResumable(cp)"
            :disabled-reason="resumeDisabledReason(cp)"
            @click="onSelectResume(cp)"
          >
            {{ cp.status === 'aborted' ? '不可恢复' : '续跑' }}
          </NtButton>
        </li>
      </ul>
    </div>
  </div>
</template>

<style scoped>
.cp-wrap {
  position: relative;
  display: inline-flex;
  flex-shrink: 0;
}

.cp-trigger {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  min-height: 26px;
  padding: 0 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-bg-2);
  color: var(--nt-text-2);
  font-size: var(--nt-fs-micro);
  font-weight: 500;
  white-space: nowrap;
  flex-shrink: 0;
  cursor: pointer;
  transition:
    border-color var(--nt-transition),
    background var(--nt-transition),
    color var(--nt-transition);
}

.cp-trigger.has-items {
  border-color: color-mix(in srgb, var(--nt-warn) 45%, var(--nt-border-1));
  color: var(--nt-text-1);
}

.cp-trigger.is-offline {
  border-color: color-mix(in srgb, var(--nt-warn) 35%, var(--nt-border-1));
  color: var(--nt-text-3);
}

.cp-trigger:hover {
  border-color: var(--nt-accent-border);
  background: var(--nt-bg-3);
  color: var(--nt-text-1);
}

.cp-trigger:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.cp-dot {
  width: 6px;
  height: 6px;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-warn);
  flex-shrink: 0;
}

.cp-dot.is-offline {
  background: color-mix(in srgb, var(--nt-warn) 65%, var(--nt-border-2));
}

.cp-menu {
  position: absolute;
  top: calc(100% + 6px);
  right: 0;
  z-index: 95;
  width: min(340px, calc(100vw - 32px));
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 10px 12px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-overlay-border);
  background: var(--nt-overlay-bg);
  -webkit-backdrop-filter: var(--nt-overlay-filter);
  backdrop-filter: var(--nt-overlay-filter);
  box-shadow: var(--nt-shadow-depth);
}

.cp-menu__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  min-height: 24px;
  padding-bottom: 6px;
  border-bottom: 1px solid var(--nt-border-1);
}

.cp-menu__head-left {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
}

.cp-menu__title {
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  color: var(--nt-text-1);
}

.cp-offline {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid color-mix(in srgb, var(--nt-warn) 40%, var(--nt-border-1));
  background: var(--nt-data-inset);
}

.cp-offline__main {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
}

.cp-offline__text {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  line-height: 1.4;
}

.cp-retry {
  min-height: 22px;
  padding: 0 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-bg-2);
  color: var(--nt-text-2);
  font: 500 var(--nt-fs-micro)/1 var(--nt-font-sans);
  white-space: nowrap;
  flex-shrink: 0;
  cursor: pointer;
}

.cp-retry:hover:not(:disabled) {
  border-color: var(--nt-accent-border);
  background: var(--nt-bg-3);
  color: var(--nt-text-1);
}

.cp-retry:disabled {
  opacity: 0.45;
  cursor: not-allowed;
}

.cp-retry:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.cp-refresh {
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

.cp-refresh:hover:not(:disabled) {
  color: var(--nt-text-1);
  background: var(--nt-bg-2);
}

.cp-refresh:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.cp-empty {
  padding: 12px 4px;
  text-align: center;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.cp-list {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 6px;
  max-height: 240px;
  overflow-y: auto;
}

.cp-item {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
}

.cp-item.is-active {
  border-color: var(--nt-ai-border);
}

.cp-item__main {
  display: flex;
  flex-direction: column;
  gap: 4px;
  min-width: 0;
  flex: 1;
}

.cp-item__top {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}

.cp-item__sym {
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-1);
}

.cp-item__mode {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.cp-item__meta {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.cp-item__miss {
  color: var(--nt-warn);
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}
</style>
