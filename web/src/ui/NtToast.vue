<script setup lang="ts">
/**
 * NtToast（W1-T3 解耦升级版）：
 * - 零 store 依赖：经 shell-bridge.ts 读取/关闭 toast（未注册桥接时使用内置响应式 fallback）；
 * - 固定于 CommandBar + NtRegimeRibbon 下方（top: calc(var(--nt-topbar-h, 44px) + 32px + 8px)），绝不遮挡顶栏控键；
 * - 支持带回执链接的可交互通知（actionLabel + onAction，如「查看委托 ›」）。
 */
import { computed } from 'vue'
import NtIcon from './NtIcon.vue'
import type { IconName } from './icons'
import { dismissFallbackToast, getFallbackToasts, getShellBridge, type ToastRecord } from './shell-bridge'

const ICON: Record<ToastRecord['kind'], IconName> = {
  info: 'bell',
  success: 'check',
  warn: 'warning',
  error: 'close',
}

const toasts = computed<ToastRecord[]>(() => {
  const bridge = getShellBridge()
  return bridge.getToasts ? bridge.getToasts() : getFallbackToasts()
})

function dismiss(id: number) {
  const bridge = getShellBridge()
  if (bridge.dismissToast) bridge.dismissToast(id)
  else dismissFallbackToast(id)
}

function runAction(toast: ToastRecord) {
  toast.onAction?.()
  dismiss(toast.id)
}
</script>

<template>
  <Teleport to="body">
    <div class="nt-toasts" aria-live="polite">
      <TransitionGroup name="nt-toast">
        <div
          v-for="t in toasts"
          :key="t.id"
          class="nt-toast"
          :class="`nt-toast--${t.kind}`"
          :role="t.kind === 'error' ? 'alert' : 'status'"
        >
          <NtIcon :name="ICON[t.kind] || 'bell'" :size="16" class="nt-toast__icon" />
          <div class="nt-toast__body">
            <p class="nt-toast__title">{{ t.title }}</p>
            <p v-if="t.body" class="nt-toast__text">{{ t.body }}</p>
            <div v-if="t.actionLabel && t.onAction" class="nt-toast__actions">
              <button type="button" class="nt-toast__action" @click="runAction(t)">
                {{ t.actionLabel }}
              </button>
            </div>
          </div>
          <button type="button" class="nt-toast__close" aria-label="关闭通知" @click="dismiss(t.id)">
            <NtIcon name="close" :size="16" />
          </button>
        </div>
      </TransitionGroup>
    </div>
  </Teleport>
</template>

<style scoped>
.nt-toasts {
  position: fixed;
  top: calc(var(--nt-topbar-h, 44px) + 32px + 8px);
  right: 16px;
  z-index: 120;
  display: flex;
  flex-direction: column;
  gap: 8px;
  width: min(340px, calc(100vw - 32px));
  pointer-events: none;
}

.nt-toast {
  display: flex;
  gap: 12px;
  align-items: flex-start;
  padding: 12px;
  background: var(--nt-overlay-bg);
  border: 1px solid var(--nt-overlay-border);
  box-shadow: var(--nt-edge-light), var(--nt-shadow-depth);
  -webkit-backdrop-filter: var(--nt-overlay-filter);
  backdrop-filter: var(--nt-overlay-filter);
  border-radius: var(--nt-radius-m);
  pointer-events: auto;
}

.nt-toast--info {
  border-left: 3px solid var(--nt-accent);
}

.nt-toast--success {
  border-left: 3px solid var(--nt-success);
}

.nt-toast--warn {
  border-left: 3px solid var(--nt-warn);
}

.nt-toast--error {
  border-left: 3px solid var(--nt-danger);
}

.nt-toast__icon {
  flex: none;
  margin-top: 2px;
}

.nt-toast__body {
  flex: 1;
  min-width: 0;
}

.nt-toast__title {
  margin: 0;
  font-size: var(--nt-fs-panel);
  font-weight: 600;
  color: var(--nt-text-1);
}

.nt-toast__text {
  margin: 4px 0 0;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
  word-break: break-all;
}

.nt-toast__actions {
  margin-top: 8px;
}

.nt-toast__action {
  min-height: 0;
  padding: 2px 8px;
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  color: var(--nt-accent);
  background: var(--nt-accent-soft);
  border: 1px solid var(--nt-accent-border);
  border-radius: var(--nt-radius-s);
  cursor: pointer;
  white-space: nowrap;
}

.nt-toast__action:hover {
  background: var(--nt-accent-hover);
}

.nt-toast__action:focus-visible {
  outline: none;
  box-shadow: 0 0 0 2px var(--nt-focus-ring);
}

.nt-toast__close {
  min-height: 0;
  padding: 4px;
  color: var(--nt-text-3);
  background: none;
  border: none;
  cursor: pointer;
}

.nt-toast__close:hover {
  color: var(--nt-text-1);
}

.nt-toast__close:focus-visible {
  outline: none;
  box-shadow: 0 0 0 2px var(--nt-focus-ring);
  border-radius: var(--nt-radius-s);
}

.nt-toast-enter-active,
.nt-toast-leave-active {
  transition: opacity var(--nt-dur-2, 200ms) var(--nt-ease, ease), transform var(--nt-dur-2, 200ms) var(--nt-ease, ease);
}

.nt-toast-enter-from {
  opacity: 0;
  transform: translateX(18px);
}

.nt-toast-leave-to {
  opacity: 0;
  transform: translateY(-6px);
}

:global(:root[data-motion='reduced']) .nt-toast-enter-active,
:global(:root[data-motion='reduced']) .nt-toast-leave-active,
:global(:root[data-visual-quality='eco']) .nt-toast-enter-active,
:global(:root[data-visual-quality='eco']) .nt-toast-leave-active {
  transition: none;
}
</style>
