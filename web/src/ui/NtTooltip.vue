<script setup lang="ts">
/**
 * NtTooltip（W1-T3 升级版）：
 * - Teleport 至宿主 ownerDocument.body，彻底避免被 .nt-terminal-card { overflow: hidden } 裁剪；
 * - 视口碰撞检测与自动上下翻转 + 四向安全边距钳位；
 * - 接入 useOverlay LIFO 栈，Esc 仅关闭当前悬浮提示而不误关外层模态；
 * - 提供 aria-describedby 关联与 -webkit-backdrop-filter 浮层令牌。
 */
import { computed, nextTick, onBeforeUnmount, ref } from 'vue'
import { useOverlay } from './useOverlay'

const props = withDefaults(
  defineProps<{
    text?: string
    placement?: 'top' | 'bottom'
    /** 悬停延时（ms），默认 200ms。 */
    delay?: number
  }>(),
  {
    text: '',
    placement: 'top',
    delay: 200,
  },
)

const VIEWPORT_PAD = 8
const GAP = 8
const FALLBACK_W = 220
const FALLBACK_H = 36

const tooltipId = `nt-tip-${Math.random().toString(36).slice(2, 9)}`
const open = ref(false)
const host = ref<HTMLElement | null>(null)
const bubble = ref<HTMLElement | null>(null)
const posX = ref(VIEWPORT_PAD)
const posY = ref(VIEWPORT_PAD)
const actualPlacement = ref<'top' | 'bottom'>(props.placement)
let timer: ReturnType<typeof setTimeout> | null = null

const teleportTarget = computed<HTMLElement | string>(() => host.value?.ownerDocument?.body ?? 'body')

const overlay = useOverlay(() => {
  hide()
})

function updatePosition() {
  const el = host.value
  if (!el) return
  const doc = el.ownerDocument || document
  const win = doc.defaultView ?? (typeof window !== 'undefined' ? window : null)
  const vw = win?.innerWidth ?? 1280
  const vh = win?.innerHeight ?? 720
  const r = el.getBoundingClientRect()
  const bRect = bubble.value?.getBoundingClientRect()
  const w = bRect && bRect.width > 0 ? bRect.width : FALLBACK_W
  const h = bRect && bRect.height > 0 ? bRect.height : FALLBACK_H

  let place: 'top' | 'bottom' = props.placement
  const topSpace = r.top - GAP - VIEWPORT_PAD
  const bottomSpace = vh - r.bottom - GAP - VIEWPORT_PAD
  if (place === 'top' && topSpace < h && bottomSpace >= topSpace) {
    place = 'bottom'
  } else if (place === 'bottom' && bottomSpace < h && topSpace > bottomSpace) {
    place = 'top'
  }

  const rawTop = place === 'top' ? r.top - h - GAP : r.bottom + GAP
  const rawLeft = r.left + r.width / 2 - w / 2

  const maxLeft = Math.max(VIEWPORT_PAD, vw - w - VIEWPORT_PAD)
  const maxTop = Math.max(VIEWPORT_PAD, vh - h - VIEWPORT_PAD)

  actualPlacement.value = place
  posX.value = Math.round(Math.min(maxLeft, Math.max(VIEWPORT_PAD, rawLeft)))
  posY.value = Math.round(Math.min(maxTop, Math.max(VIEWPORT_PAD, rawTop)))
}

async function openNow() {
  if (!props.text) return
  open.value = true
  overlay.open({ ownerDocument: host.value?.ownerDocument ?? null })
  await nextTick()
  if (!open.value) return
  updatePosition()
}

function show() {
  if (!props.text) return
  if (timer) clearTimeout(timer)
  if (props.delay <= 0) {
    void openNow()
    return
  }
  timer = setTimeout(() => {
    timer = null
    void openNow()
  }, props.delay)
}

function hide() {
  if (timer) clearTimeout(timer)
  timer = null
  if (open.value) {
    open.value = false
    overlay.close()
  }
}

onBeforeUnmount(() => {
  if (timer) clearTimeout(timer)
  timer = null
  overlay.close()
})
</script>

<template>
  <span
    ref="host"
    class="nt-tip"
    :aria-describedby="open && text ? tooltipId : undefined"
    @mouseenter="show"
    @mouseleave="hide"
    @focusin="show"
    @focusout="hide"
  >
    <slot :tooltip-id="open && text ? tooltipId : undefined" />
    <Teleport :to="teleportTarget">
      <span
        v-if="open && text"
        :id="tooltipId"
        ref="bubble"
        class="nt-tip__bubble"
        :class="`nt-tip__bubble--${actualPlacement}`"
        :data-placement="actualPlacement"
        :style="{ left: `${posX}px`, top: `${posY}px`, zIndex: overlay.zIndex.value }"
        role="tooltip"
      >
        {{ text }}
      </span>
    </Teleport>
  </span>
</template>

<style scoped>
.nt-tip {
  position: relative;
  display: inline-flex;
  align-items: center;
}

.nt-tip__bubble {
  position: fixed;
  width: max-content;
  max-width: min(280px, calc(100vw - 16px));
  padding: 6px 8px;
  font-size: var(--nt-fs-caption);
  line-height: 1.45;
  color: var(--nt-text-1);
  white-space: normal;
  background: var(--nt-overlay-bg, var(--nt-bg-3));
  border: 1px solid var(--nt-overlay-border, var(--nt-border-2));
  border-radius: var(--nt-radius-m);
  box-shadow: var(--nt-edge-light), var(--nt-shadow-depth);
  -webkit-backdrop-filter: var(--nt-overlay-filter);
  backdrop-filter: var(--nt-overlay-filter);
  pointer-events: none;
}
</style>
