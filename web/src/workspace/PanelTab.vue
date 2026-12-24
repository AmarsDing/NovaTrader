<script setup lang="ts">
/**
 * 自定义标签页（W2-TH 专家多屏升级）：
 * - 仅标的联动型面板显示 FDC3 通道选择器（非标的运维/配置/复盘面板自动隐藏）；
 * - 令牌化色觉安全通道点（--nt-link-1..4，零黄/琥珀冲突）+ 色觉无关字母数字徽标（G / 1–4 / ∅）；
 * - 静默链路状态点（quiet-until-stale：仅断链/陈旧时现身）+ 中文标题无截断保护（非激活/非悬停时隐藏 +/⤢/⧉/×）；
 * - 双击页签最大化/还原所在面板组；
 * - ownerDocument 感知 Teleport（弹窗内准确挂载至对应窗口 body）+ useOverlay() 统一 LIFO Esc 调度（零 window capture Esc）；
 * - 所有紧凑按钮统一 min-height: 0 对齐。
 */
import { computed, nextTick, onBeforeUnmount, onScopeDispose, ref, watch } from 'vue'
import type { DockviewPanelApi } from 'dockview-core'
import NtStatusDot from '@/ui/NtStatusDot.vue'
import { useOverlay } from '@/ui/useOverlay'
import { useNotifyStore } from '@/stores/notify'
import { FDC3_CHANNELS, getFdc3Channel, useSymbolStore, type SymbolLinkGroup } from '@/stores/symbol'
import { isLive, link } from '@/ws/hub'
import {
  basePanelId,
  canPopout,
  getPanel,
  getPanelLinkGroup,
  isSymbolLinkedPanel,
  setPanelLinkGroup,
} from './panel-registry'
import { getWorkbench } from './inject'

const props = defineProps<{
  title: string
  panelId: string
  api: DockviewPanelApi
}>()

const symbolStore = useSymbolStore()
const notify = useNotifyStore()

const baseId = computed(() => basePanelId(props.panelId))
const panelDef = computed(() => getPanel(props.panelId))
const showLinkPicker = computed(() => isSymbolLinkedPanel(props.panelId))
const multiInstance = computed(() => panelDef.value?.singleton === false)
const poppable = computed(() => canPopout(props.panelId))

const linkGroup = computed<SymbolLinkGroup>(() => getPanelLinkGroup(props.panelId))
const currentChannel = computed(() => getFdc3Channel(linkGroup.value))
const currentGroupSymbol = computed(() => symbolStore.getGroupSymbol(linkGroup.value))
const linkDotTitle = computed(() => {
  const sym = currentGroupSymbol.value
  const ch = currentChannel.value
  return sym
    ? `符号联动 [${ch.glyph}]：${ch.label}（${sym}）· 点击切换`
    : `符号联动 [${ch.glyph}]：${ch.label} · 点击切换`
})

const menuOpen = ref(false)
const triggerEl = ref<HTMLButtonElement | null>(null)
const menuEl = ref<HTMLDivElement | null>(null)
const menuStyle = ref<Record<string, string>>({ top: '0px', left: '0px', zIndex: '90' })
const isMaximized = ref(Boolean(props.api.isMaximized?.()))

/** 多屏 popout 感知宿主文档与窗口，确保菜单落在当前弹窗内而非主窗体。 */
function ownerDoc(): Document | null {
  return triggerEl.value?.ownerDocument ?? (typeof document !== 'undefined' ? document : null)
}

function ownerWin(): Window | null {
  return ownerDoc()?.defaultView ?? (typeof window !== 'undefined' ? window : null)
}

const teleportTarget = computed<HTMLElement | string>(() => ownerDoc()?.body ?? 'body')

const overlay = useOverlay(() => closeMenu(true))

function positionMenu() {
  const rect = triggerEl.value?.getBoundingClientRect()
  if (!rect) return
  const win = ownerWin()
  const menuW = 192
  const menuH = 220
  const vw = win?.innerWidth ?? 1280
  const vh = win?.innerHeight ?? 720
  const left = Math.max(8, Math.min(rect.left, vw - menuW - 8))
  const top = rect.bottom + 6 + menuH > vh ? Math.max(8, rect.top - menuH - 6) : rect.bottom + 6
  menuStyle.value = {
    top: `${Math.round(top)}px`,
    left: `${Math.round(left)}px`,
    zIndex: String(overlay.zIndex.value),
  }
}

function closeMenu(restoreFocus = false) {
  if (!menuOpen.value) return
  menuOpen.value = false
  overlay.close()
  if (restoreFocus) {
    void nextTick(() => triggerEl.value?.focus())
  }
}

function toggleMenu() {
  if (menuOpen.value) {
    closeMenu()
    return
  }
  overlay.open({ ownerDocument: ownerDoc() })
  positionMenu()
  menuOpen.value = true
}

function selectGroup(next: SymbolLinkGroup) {
  setPanelLinkGroup(props.panelId, next)
  // 首次切入某个空色组时，若全局已有活跃标的则顺手预种，避免图表瞬间变空；
  // source 记 `${props.panelId}:tab` 与面板自身 panelId 区分，避免被面板自身的 self-echo 守卫误丢弃。
  if (next !== 'global' && next !== 'unlinked' && !symbolStore.getGroupSymbol(next) && symbolStore.code) {
    symbolStore.setGroupSymbol(next, symbolStore.code, `${props.panelId}:tab`)
  }
  closeMenu(true)
}

function onDocPointerDown(ev: PointerEvent) {
  if (!menuOpen.value) return
  const target = ev.target as Node | null
  if (target && (triggerEl.value?.contains(target) || menuEl.value?.contains(target))) return
  closeMenu()
}

let boundWin: Window | null = null
function unbindMenuListeners() {
  if (!boundWin) return
  boundWin.removeEventListener('pointerdown', onDocPointerDown, true)
  boundWin.removeEventListener('resize', positionMenu)
  boundWin = null
}

watch(menuOpen, (open) => {
  unbindMenuListeners()
  if (open) {
    boundWin = ownerWin()
    boundWin?.addEventListener('pointerdown', onDocPointerDown, true)
    boundWin?.addEventListener('resize', positionMenu)
  }
})

onBeforeUnmount(() => {
  unbindMenuListeners()
  overlay.close()
})

/** Quiet-until-stale：在线实时（isLive()===true）不占任何视觉像素，仅异常/陈旧时亮起状态点。 */
const status = computed<'stale' | 'down' | null>(() => {
  if (isLive()) return null
  if (link.ws === 'open' || link.ws === 'connecting' || link.lastAt) return 'stale'
  return link.health === 'down' ? 'down' : null
})

/** 本页签的未读告警角标（notify store attention，面板激活即清）。 */
const attention = computed(() => notify.attention[props.panelId] ?? notify.attention[baseId.value])

/* dockview api.isActive 非 Vue 响应式，靠 onDidActiveChange 同步进 ref 再 watch。 */
const tabActive = ref(props.api.isActive)
const disposeActive = props.api.onDidActiveChange((e) => {
  tabActive.value = e.isActive
  isMaximized.value = Boolean(props.api.isMaximized?.())
})
onScopeDispose(() => disposeActive.dispose())

/* 面板成为激活页签 → 已读语义，清掉它的角标。 */
watch(tabActive, (active) => {
  if (active) {
    notify.clearAttention(props.panelId)
    if (baseId.value !== props.panelId) notify.clearAttention(baseId.value)
  }
})

function toggleMaximize() {
  if (props.api.isMaximized?.()) {
    props.api.exitMaximized?.()
    isMaximized.value = false
  } else {
    props.api.maximize?.()
    isMaximized.value = true
  }
}

function spawnSibling() {
  getWorkbench()?.openPanel(baseId.value, { newInstance: true })
}

function popout() {
  getWorkbench()?.popoutPanel(props.panelId)
}

function close() {
  props.api.close()
}
</script>

<template>
  <span
    class="nt-tab"
    :class="{ 'is-active': tabActive, 'is-menu-open': menuOpen }"
    title="双击最大化 / 还原面板组"
    @dblclick.stop="toggleMaximize"
  >
    <button
      v-if="showLinkPicker"
      ref="triggerEl"
      type="button"
      class="nt-tab__link-btn"
      :data-group="linkGroup"
      :title="linkDotTitle"
      :aria-label="linkDotTitle"
      aria-haspopup="menu"
      :aria-expanded="menuOpen"
      @click.stop="toggleMenu"
      @mousedown.stop
      @dblclick.stop
    >
      <span class="nt-tab__link-dot" :data-group="linkGroup" aria-hidden="true" />
      <span class="nt-tab__link-glyph" aria-hidden="true">{{ currentChannel.glyph }}</span>
    </button>

    <NtStatusDot v-if="status" :status="status" />
    <span class="nt-tab__title">{{ title }}</span>
    <span v-if="attention" class="nt-tab__badge" :data-level="attention.level">×{{ attention.count }}</span>

    <span class="nt-tab__actions" @dblclick.stop>
      <button
        v-if="multiInstance"
        type="button"
        class="nt-tab__act nt-tab__add"
        title="新开同类型分屏实例"
        aria-label="新开同类型分屏实例"
        @click.stop="spawnSibling"
        @mousedown.stop
      >
        +
      </button>
      <button
        type="button"
        class="nt-tab__act nt-tab__max"
        :title="isMaximized ? '还原面板组' : '最大化面板组'"
        :aria-label="isMaximized ? '还原面板组' : '最大化面板组'"
        @click.stop="toggleMaximize"
        @mousedown.stop
      >
        {{ isMaximized ? '⤡' : '⤢' }}
      </button>
      <button
        v-if="poppable"
        type="button"
        class="nt-tab__act nt-tab__pop"
        title="弹出为独立窗口"
        aria-label="弹出为独立窗口"
        @click.stop="popout"
        @mousedown.stop
      >
        ⧉
      </button>
      <button
        type="button"
        class="nt-tab__act nt-tab__close"
        title="关闭面板"
        aria-label="关闭面板"
        @click.stop="close"
        @mousedown.stop
      >
        ×
      </button>
    </span>

    <Teleport :to="teleportTarget">
      <div
        v-if="menuOpen"
        ref="menuEl"
        class="nt-link-menu"
        role="menu"
        aria-label="选择 FDC3 符号联动组"
        :style="menuStyle"
        @contextmenu.prevent
      >
        <div class="nt-link-menu__head">符号联动通道（FDC3）</div>
        <button
          v-for="opt in FDC3_CHANNELS"
          :key="opt.id"
          type="button"
          role="menuitemradio"
          class="nt-link-menu__item"
          :class="{ 'is-active': linkGroup === opt.id }"
          :aria-checked="linkGroup === opt.id"
          @click="selectGroup(opt.id)"
        >
          <span class="nt-tab__link-dot" :data-group="opt.id" aria-hidden="true" />
          <span class="nt-link-menu__glyph" :data-group="opt.id">{{ opt.glyph }}</span>
          <span class="nt-link-menu__name">{{ opt.label }}</span>
          <span class="nt-link-menu__code">
            {{ opt.id === 'unlinked' ? '局部' : symbolStore.getGroupSymbol(opt.id) || '—' }}
          </span>
        </button>
      </div>
    </Teleport>
  </span>
</template>

<style scoped>
.nt-tab {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  min-width: 0;
  max-width: 100%;
  white-space: nowrap;
  user-select: none;
}

.nt-tab__link-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 2px;
  height: 18px;
  min-height: 0;
  padding: 0 4px;
  border: 1px solid var(--nt-border-0);
  border-radius: var(--nt-radius-s);
  background: transparent;
  color: var(--nt-text-2);
  font-family: var(--nt-font-mono);
  font-size: var(--nt-fs-micro);
  line-height: 1;
  cursor: pointer;
  flex-shrink: 0;
  transition: background var(--nt-dur-1, 120ms) var(--nt-ease, ease), border-color var(--nt-dur-1, 120ms) var(--nt-ease, ease);
}

.nt-tab__link-btn:hover {
  background: var(--nt-bg-2);
  border-color: var(--nt-border-2);
}

.nt-tab__link-btn:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 1px;
}

.nt-tab__link-dot {
  display: inline-block;
  width: 7px;
  height: 7px;
  border-radius: var(--nt-radius-pill);
  flex-shrink: 0;
  background: var(--nt-text-2);
  border: 1px solid transparent;
  box-sizing: border-box;
}

.nt-tab__link-dot[data-group='global'] {
  background: var(--nt-text-2);
}

.nt-tab__link-dot[data-group='red'] {
  background: var(--nt-link-1, var(--nt-up));
}

.nt-tab__link-dot[data-group='blue'] {
  background: var(--nt-link-2, var(--nt-accent));
}

.nt-tab__link-dot[data-group='green'] {
  background: var(--nt-link-3, var(--nt-down));
}

.nt-tab__link-dot[data-group='purple'] {
  background: var(--nt-link-4, var(--nt-ai));
}

.nt-tab__link-dot[data-group='unlinked'] {
  background: transparent;
  border: 1.5px solid var(--nt-text-3);
}

.nt-tab__link-glyph {
  font-weight: 600;
  line-height: 1;
  color: var(--nt-text-2);
}

.nt-tab__title {
  overflow: hidden;
  text-overflow: ellipsis;
  min-width: 0;
}

.nt-tab__badge {
  display: inline-flex;
  align-items: center;
  margin-left: 2px;
  padding: 0 4px;
  border-radius: var(--nt-radius-s);
  border: var(--nt-badge-border-w, 1px) solid var(--nt-accent-border);
  background: var(--nt-accent-soft);
  color: var(--nt-accent);
  font-size: var(--nt-fs-micro);
  line-height: 1.5;
  flex-shrink: 0;
}

/* §8.6 L3 琥珀单次脉冲；L2 走上面的静态 accent 章。 */
.nt-tab__badge[data-level='L3'] {
  border-color: var(--nt-warn);
  background: var(--nt-warn-soft, transparent);
  color: var(--nt-warn);
  animation: nt-tab-badge-pulse 0.9s ease-out 1;
}

@keyframes nt-tab-badge-pulse {
  0% {
    transform: scale(1);
    box-shadow: 0 0 0 0 color-mix(in srgb, var(--nt-warn) 55%, transparent);
  }
  45% {
    transform: scale(1.18);
    box-shadow: 0 0 8px 1px color-mix(in srgb, var(--nt-warn) 55%, transparent);
  }
  100% {
    transform: scale(1);
    box-shadow: 0 0 0 0 color-mix(in srgb, var(--nt-warn) 0%, transparent);
  }
}

:root[data-motion='reduced'] .nt-tab__badge[data-level='L3'] {
  animation: none;
}

:global(:root[data-motion='reduced']) .nt-tab__link-btn {
  transition: none;
}

/* 非激活/非悬停时收起动作按钮组，释放水平空间避免中文标题截断。 */
.nt-tab__actions {
  display: inline-flex;
  align-items: center;
  gap: 1px;
  flex-shrink: 0;
  max-width: 0;
  overflow: hidden;
  opacity: 0;
  pointer-events: none;
}

.nt-tab.is-active .nt-tab__actions,
.nt-tab:hover .nt-tab__actions,
.nt-tab:focus-within .nt-tab__actions {
  max-width: 112px;
  overflow: visible;
  opacity: 1;
  pointer-events: auto;
}

.nt-tab__act {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-height: 0;
  height: 18px;
  min-width: 18px;
  border: none;
  background: transparent;
  color: var(--nt-text-3);
  cursor: pointer;
  font-size: var(--nt-fs-caption);
  line-height: 1;
  padding: 0 3px;
  border-radius: var(--nt-radius-s);
  flex-shrink: 0;
}

.nt-tab__act:hover {
  color: var(--nt-tab-on-fg, var(--nt-accent));
  background: var(--nt-row-hover, var(--nt-accent-soft));
}

.nt-tab__act:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 1px;
}
</style>

<style>
.nt-link-menu {
  position: fixed;
  width: 192px;
  padding: 4px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-overlay-border, var(--nt-border-2));
  background: var(--nt-overlay-bg, var(--nt-bg-2));
  -webkit-backdrop-filter: var(--nt-overlay-filter, none);
  backdrop-filter: var(--nt-overlay-filter, none);
  box-shadow: var(--nt-shadow-depth);
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.nt-link-menu__head {
  padding: 4px 8px;
  font-size: var(--nt-fs-micro);
  font-weight: 600;
  color: var(--nt-text-3);
  border-bottom: 1px solid var(--nt-border-0);
  margin-bottom: 2px;
}

.nt-link-menu__item {
  display: flex;
  align-items: center;
  gap: 6px;
  width: 100%;
  height: 28px;
  min-height: 0;
  padding: 0 8px;
  border: none;
  border-radius: var(--nt-radius-s);
  background: transparent;
  color: var(--nt-text-1);
  font: inherit;
  font-size: var(--nt-fs-caption);
  cursor: pointer;
  text-align: left;
  white-space: nowrap;
}

.nt-link-menu__item:hover {
  background: var(--nt-bg-3);
}

.nt-link-menu__item.is-active {
  background: var(--nt-accent-soft);
  color: var(--nt-text-0);
  font-weight: 600;
}

.nt-link-menu__item:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: -2px;
}

.nt-link-menu__glyph {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 16px;
  height: 16px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-0);
  border: 1px solid var(--nt-border-0);
  font-family: var(--nt-font-mono);
  font-size: var(--nt-fs-micro);
  font-weight: 600;
  color: var(--nt-text-2);
  flex-shrink: 0;
}

.nt-link-menu__name {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
}

.nt-link-menu__code {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  flex-shrink: 0;
}

.nt-link-menu__item .nt-tab__link-dot {
  display: inline-block;
  width: 8px;
  height: 8px;
  border-radius: var(--nt-radius-pill);
  flex-shrink: 0;
  box-sizing: border-box;
}

.nt-link-menu__item .nt-tab__link-dot[data-group='global'] {
  background: var(--nt-text-2);
}

.nt-link-menu__item .nt-tab__link-dot[data-group='red'] {
  background: var(--nt-link-1, var(--nt-up));
}

.nt-link-menu__item .nt-tab__link-dot[data-group='blue'] {
  background: var(--nt-link-2, var(--nt-accent));
}

.nt-link-menu__item .nt-tab__link-dot[data-group='green'] {
  background: var(--nt-link-3, var(--nt-down));
}

.nt-link-menu__item .nt-tab__link-dot[data-group='purple'] {
  background: var(--nt-link-4, var(--nt-ai));
}

.nt-link-menu__item .nt-tab__link-dot[data-group='unlinked'] {
  background: transparent;
  border: 1.5px solid var(--nt-text-3);
}
</style>
