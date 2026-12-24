<script setup lang="ts">
/**
 * NtContextMenu：曜石 Obsidian 精密右键上下文菜单（W1-T3 升级版）。
 * - ownerDocument 感知 Teleport + defaultView 视口碰撞翻转（多屏 popout 窗口零漂移）；
 * - 捕获阶段外部滚动自动收起（菜单自身滚动不误关）；
 * - 1px 内描边 + 上沿细光 + 浮层统一令牌（--nt-overlay-*），零裸色；
 * - 接入 useOverlay LIFO Esc 栈（先消费 Esc 再退外层）+ 外部点击关闭 + 焦点回退；
 * - 完整键盘导航（ArrowUp/Down、Home/End、Enter/Space、Tab、Esc）。
 */
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import NtIcon from './NtIcon.vue'
import type { IconName } from './icons'
import { useOverlay } from './useOverlay'

export interface NtContextMenuItem {
  /** 菜单项唯一标识。 */
  id: string
  /** 显示文案；divider 为 true 时可省略。 */
  label?: string
  /** 左侧图标（NtIcon 合法图标名）。 */
  icon?: IconName
  /** 右侧快捷键提示（如 F10 / Ctrl+C / Alt+B）。 */
  shortcut?: string
  /** 危险操作语义样式（走 --nt-danger / --nt-danger-soft）。 */
  danger?: boolean
  /** 禁用态。 */
  disabled?: boolean
  /** 勾选态（显式传 boolean 时显示勾选位，适用于列显隐等切换菜单）。 */
  checked?: boolean
  /** 分隔线。 */
  divider?: boolean
  /** 选中回调。 */
  action?: () => void
}

const props = withDefaults(
  defineProps<{
    open: boolean
    x: number
    y: number
    items: NtContextMenuItem[]
    minWidth?: number
    maxHeight?: number
    ariaLabel?: string
    /** 选中菜单项后是否保持打开（多选列显隐菜单场景）。 */
    keepOpenOnSelect?: boolean
    /** 默认 Teleport 到宿主 ownerDocument.body 防父容器 overflow 裁剪。 */
    teleport?: boolean
    /** 外部点击判定忽略的触发元素（防止点击开关按钮时先在 mousedown 关闭、再在 click 立刻重开）。 */
    ignoreOutside?: HTMLElement | null
  }>(),
  {
    minWidth: 184,
    maxHeight: 360,
    ariaLabel: '上下文菜单',
    keepOpenOnSelect: false,
    teleport: true,
    ignoreOutside: null,
  },
)

const emit = defineEmits<{
  (e: 'update:open', value: boolean): void
  (e: 'select', item: NtContextMenuItem): void
  (e: 'close'): void
}>()

const VIEWPORT_PAD = 8
const ESTIMATED_ITEM_H = 30
const ESTIMATED_DIVIDER_H = 9

const anchorRef = ref<HTMLElement | null>(null)
const menuRef = ref<HTMLElement | null>(null)
const posX = ref(0)
const posY = ref(0)
const flippedX = ref(false)
const flippedY = ref(false)
const activeIdx = ref(-1)
let previousFocus: HTMLElement | null = null
let boundDoc: Document | null = null
let boundWin: Window | null = null
let unmounted = false
let openSeq = 0

function getHostDocument(): Document | null {
  if (props.ignoreOutside?.ownerDocument) return props.ignoreOutside.ownerDocument
  if (anchorRef.value?.ownerDocument) return anchorRef.value.ownerDocument
  return typeof document !== 'undefined' ? document : null
}

function getHostWindow(doc: Document | null): Window | null {
  return doc?.defaultView ?? (typeof window !== 'undefined' ? window : null)
}

const teleportTarget = computed<HTMLElement | string>(() => {
  const doc = getHostDocument()
  return doc?.body ?? 'body'
})

const hasLeadingSlot = computed(() =>
  props.items.some((item) => !item.divider && (item.icon !== undefined || item.checked !== undefined)),
)

const enabledIndices = computed<number[]>(() => {
  const out: number[] = []
  props.items.forEach((item, idx) => {
    if (!item.divider && !item.disabled) out.push(idx)
  })
  return out
})

const overlay = useOverlay(() => {
  closeMenu()
})

function closeMenu() {
  if (!props.open) return
  emit('update:open', false)
  emit('close')
}

function restoreFocus() {
  const el = previousFocus
  previousFocus = null
  if (el && typeof el.focus === 'function' && el.isConnected) {
    el.focus()
  }
}

function estimateMenuHeight(): number {
  let h = 8
  for (const item of props.items) {
    h += item.divider ? ESTIMATED_DIVIDER_H : ESTIMATED_ITEM_H
  }
  return Math.min(props.maxHeight, h)
}

function updatePosition() {
  const doc = getHostDocument()
  const win = getHostWindow(doc)
  const vw = win?.innerWidth ?? 1280
  const vh = win?.innerHeight ?? 720
  const rect = menuRef.value?.getBoundingClientRect()
  const w = rect && rect.width > 0 ? rect.width : props.minWidth
  const h = rect && rect.height > 0 ? rect.height : estimateMenuHeight()

  let nextX = props.x
  let nextY = props.y
  let flipX = false
  let flipY = false

  if (nextX + w > vw - VIEWPORT_PAD) {
    nextX = props.x - w
    flipX = true
  }
  if (nextY + h > vh - VIEWPORT_PAD) {
    nextY = props.y - h
    flipY = true
  }

  const maxX = Math.max(VIEWPORT_PAD, vw - w - VIEWPORT_PAD)
  const maxY = Math.max(VIEWPORT_PAD, vh - h - VIEWPORT_PAD)
  posX.value = Math.round(Math.min(maxX, Math.max(VIEWPORT_PAD, nextX)))
  posY.value = Math.round(Math.min(maxY, Math.max(VIEWPORT_PAD, nextY)))
  flippedX.value = flipX
  flippedY.value = flipY
}

function onDocPointerDown(event: MouseEvent) {
  const target = event.target as Node | null
  if (target && (menuRef.value?.contains(target) || props.ignoreOutside?.contains(target))) return
  closeMenu()
}

function onDocScroll(event: Event) {
  const target = event.target as Node | null
  if (target && menuRef.value?.contains(target)) return
  closeMenu()
}

function onWindowResize() {
  closeMenu()
}

function bindDocListeners() {
  if (boundDoc) return
  const doc = getHostDocument()
  if (!doc) return
  const win = getHostWindow(doc)
  boundDoc = doc
  boundWin = win
  doc.addEventListener('mousedown', onDocPointerDown, true)
  doc.addEventListener('scroll', onDocScroll, true)
  win?.addEventListener('resize', onWindowResize)
}

function unbindDocListeners() {
  if (!boundDoc) return
  boundDoc.removeEventListener('mousedown', onDocPointerDown, true)
  boundDoc.removeEventListener('scroll', onDocScroll, true)
  boundWin?.removeEventListener('resize', onWindowResize)
  boundDoc = null
  boundWin = null
}

function focusActiveOrMenu() {
  const menu = menuRef.value
  if (!menu) return
  if (activeIdx.value >= 0) {
    const btn = menu.querySelector<HTMLElement>(`[data-ctx-idx="${activeIdx.value}"]`)
    if (btn) {
      btn.focus()
      return
    }
  }
  menu.focus()
}

watch(
  () => props.open,
  async (isOpen) => {
    const seq = ++openSeq
    if (isOpen) {
      const doc = getHostDocument()
      previousFocus = doc && doc.activeElement instanceof HTMLElement ? doc.activeElement : null
      overlay.open({ ownerDocument: doc })
      activeIdx.value = enabledIndices.value[0] ?? -1
      await nextTick()
      if (unmounted || seq !== openSeq || !props.open) return
      updatePosition()
      bindDocListeners()
      focusActiveOrMenu()
    } else {
      overlay.close()
      unbindDocListeners()
      activeIdx.value = -1
      restoreFocus()
    }
  },
  { immediate: true },
)

watch(
  () => [props.x, props.y, props.items.length],
  async () => {
    if (!props.open) return
    const seq = openSeq
    await nextTick()
    if (unmounted || seq !== openSeq || !props.open) return
    updatePosition()
  },
)

onBeforeUnmount(() => {
  unmounted = true
  openSeq += 1
  overlay.close()
  unbindDocListeners()
})

function moveActive(step: 1 | -1) {
  const list = enabledIndices.value
  if (!list.length) return
  const pos = list.indexOf(activeIdx.value)
  const nextPos = pos < 0 ? (step === 1 ? 0 : list.length - 1) : (pos + step + list.length) % list.length
  activeIdx.value = list[nextPos]
  focusActiveOrMenu()
}

function selectItem(item: NtContextMenuItem) {
  if (item.divider || item.disabled) return
  item.action?.()
  emit('select', item)
  if (!props.keepOpenOnSelect) closeMenu()
}

function onMenuKeydown(event: KeyboardEvent) {
  if (event.key === 'ArrowDown') {
    event.preventDefault()
    moveActive(1)
  } else if (event.key === 'ArrowUp') {
    event.preventDefault()
    moveActive(-1)
  } else if (event.key === 'Home') {
    event.preventDefault()
    const first = enabledIndices.value[0]
    if (first !== undefined) {
      activeIdx.value = first
      focusActiveOrMenu()
    }
  } else if (event.key === 'End') {
    event.preventDefault()
    const last = enabledIndices.value[enabledIndices.value.length - 1]
    if (last !== undefined) {
      activeIdx.value = last
      focusActiveOrMenu()
    }
  } else if (event.key === 'Enter' || event.key === ' ') {
    event.preventDefault()
    const item = props.items[activeIdx.value]
    if (item) selectItem(item)
  } else if (event.key === 'Escape') {
    if (overlay.isTop()) {
      event.preventDefault()
      event.stopPropagation()
      closeMenu()
    }
  } else if (event.key === 'Tab') {
    event.preventDefault()
    closeMenu()
  }
}

function onItemMouseEnter(idx: number, item: NtContextMenuItem) {
  if (item.divider || item.disabled) return
  activeIdx.value = idx
}

const menuStyle = computed(() => ({
  left: `${posX.value}px`,
  top: `${posY.value}px`,
  minWidth: `${props.minWidth}px`,
  maxHeight: `${props.maxHeight}px`,
  zIndex: overlay.zIndex.value,
}))
</script>

<template>
  <span ref="anchorRef" class="nt-ctx-anchor" aria-hidden="true" />
  <Teleport :to="teleportTarget" :disabled="!teleport">
    <div
      v-if="open"
      ref="menuRef"
      class="nt-ctx"
      :class="{
        'nt-ctx--flip-x': flippedX,
        'nt-ctx--flip-y': flippedY,
      }"
      :style="menuStyle"
      role="menu"
      :aria-label="ariaLabel"
      :data-flipped-x="flippedX ? 'true' : 'false'"
      :data-flipped-y="flippedY ? 'true' : 'false'"
      tabindex="-1"
      @keydown="onMenuKeydown"
      @contextmenu.prevent
    >
      <template v-for="(item, idx) in items" :key="item.id">
        <div v-if="item.divider" class="nt-ctx__divider" role="separator" />
        <button
          v-else
          type="button"
          class="nt-ctx__item"
          :class="{
            'nt-ctx__item--active': activeIdx === idx && !item.disabled,
            'nt-ctx__item--danger': item.danger,
            'nt-ctx__item--disabled': item.disabled,
          }"
          :data-ctx-idx="idx"
          :role="item.checked !== undefined ? 'menuitemcheckbox' : 'menuitem'"
          :aria-checked="item.checked"
          :aria-disabled="item.disabled ? 'true' : undefined"
          :disabled="item.disabled"
          :tabindex="activeIdx === idx ? 0 : -1"
          @mouseenter="onItemMouseEnter(idx, item)"
          @click="selectItem(item)"
        >
          <span v-if="hasLeadingSlot" class="nt-ctx__lead" aria-hidden="true">
            <NtIcon v-if="item.checked === true" name="check" :size="14" class="nt-ctx__check" />
            <NtIcon v-else-if="item.icon" :name="item.icon" :size="14" />
          </span>
          <span class="nt-ctx__label">{{ item.label }}</span>
          <span v-if="item.shortcut" class="nt-ctx__shortcut">{{ item.shortcut }}</span>
        </button>
      </template>
    </div>
  </Teleport>
</template>

<style scoped>
.nt-ctx-anchor {
  display: none;
}

.nt-ctx {
  position: fixed;
  display: flex;
  flex-direction: column;
  gap: 2px;
  padding: 4px;
  overflow-y: auto;
  color: var(--nt-text-1);
  background: var(--nt-overlay-bg);
  border: 1px solid var(--nt-overlay-border);
  border-radius: var(--nt-radius-m);
  box-shadow: var(--nt-edge-light), inset 0 0 0 1px var(--nt-border-0), var(--nt-shadow-depth);
  -webkit-backdrop-filter: var(--nt-overlay-filter);
  backdrop-filter: var(--nt-overlay-filter);
  transform-origin: top left;
  animation: nt-ctx-in var(--nt-dur-1, 120ms) var(--nt-ease, ease-out);
  user-select: none;
}

.nt-ctx--flip-x {
  transform-origin: top right;
}

.nt-ctx--flip-y {
  transform-origin: bottom left;
}

.nt-ctx--flip-x.nt-ctx--flip-y {
  transform-origin: bottom right;
}

.nt-ctx:focus {
  outline: none;
}

.nt-ctx__item {
  display: flex;
  align-items: center;
  gap: 8px;
  width: 100%;
  min-height: 28px;
  padding: 4px 8px;
  font-family: var(--nt-font-sans);
  font-size: var(--nt-fs-body);
  line-height: 1.35;
  color: var(--nt-text-1);
  text-align: left;
  background: transparent;
  border: none;
  border-radius: var(--nt-radius-s);
  cursor: pointer;
  transition:
    background-color var(--nt-dur-1, 120ms) var(--nt-ease, ease),
    color var(--nt-dur-1, 120ms) var(--nt-ease, ease);
}

.nt-ctx__item:hover:not(:disabled),
.nt-ctx__item--active:not(:disabled) {
  color: var(--nt-text-0);
  background: var(--nt-bg-3);
}

.nt-ctx__item:active:not(:disabled) {
  background: var(--nt-bg-2);
}

.nt-ctx__item:focus-visible {
  outline: none;
  box-shadow: inset 0 0 0 2px var(--nt-focus-ring);
}

.nt-ctx__item--danger {
  color: var(--nt-danger);
}

.nt-ctx__item--danger:hover:not(:disabled),
.nt-ctx__item--danger.nt-ctx__item--active:not(:disabled) {
  color: var(--nt-danger);
  background: var(--nt-danger-soft);
}

.nt-ctx__item--disabled,
.nt-ctx__item:disabled {
  color: var(--nt-text-3);
  opacity: 0.48;
  cursor: not-allowed;
}

.nt-ctx__lead {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 16px;
  height: 16px;
  flex: none;
  color: var(--nt-text-2);
}

.nt-ctx__item--danger .nt-ctx__lead {
  color: var(--nt-danger);
}

.nt-ctx__check {
  color: var(--nt-accent);
}

.nt-ctx__label {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.nt-ctx__shortcut {
  flex: none;
  margin-left: 12px;
  font-family: var(--nt-font-mono);
  font-size: var(--nt-fs-micro);
  font-variant-numeric: tabular-nums;
  color: var(--nt-text-3);
  white-space: nowrap;
}

.nt-ctx__divider {
  height: 1px;
  margin: 4px 6px;
  background: var(--nt-border-1);
}

@keyframes nt-ctx-in {
  from {
    opacity: 0;
    transform: scale(0.97);
  }
  to {
    opacity: 1;
    transform: scale(1);
  }
}

:global(:root[data-motion='reduced']) .nt-ctx,
:global(:root[data-visual-quality='eco']) .nt-ctx {
  animation: none;
}
</style>
