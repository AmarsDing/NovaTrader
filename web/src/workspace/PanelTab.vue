<script setup lang="ts">
/**
 * 自定义标签页：
 * - 8px 4 色符号联动点（Global / Red / Blue / Green / Purple / Unlinked），绑定 useSymbolStore；
 * - 链路异常状态点（异常才现身）+ 标题 + 未读告警角标（§8.6）；
 * - 非单例面板（market / quote-sidebar / intel）提供一键新开分屏实例（+）；
 * - 白名单内支持弹出独立窗口（⧉）+ 关闭（×）。
 */
import { computed, nextTick, onBeforeUnmount, onScopeDispose, ref, watch } from 'vue'
import type { DockviewPanelApi } from 'dockview-core'
import NtStatusDot from '@/ui/NtStatusDot.vue'
import { useNotifyStore } from '@/stores/notify'
import { useSymbolStore, type SymbolLinkGroup } from '@/stores/symbol'
import { isLive, link } from '@/ws/hub'
import { basePanelId, canPopout, getPanel, getPanelLinkGroup, setPanelLinkGroup } from './panel-registry'
import { getWorkbench } from './inject'

interface LinkGroupOption {
  id: SymbolLinkGroup
  label: string
  short: string
}

const LINK_OPTIONS: readonly LinkGroupOption[] = [
  { id: 'global', label: '全局联动', short: '全局' },
  { id: 'red', label: '红色联动组', short: '红组' },
  { id: 'blue', label: '蓝色联动组', short: '蓝组' },
  { id: 'green', label: '绿色联动组', short: '绿组' },
  { id: 'purple', label: '紫色联动组', short: '紫组' },
  { id: 'unlinked', label: '独立不联动', short: '独立' },
]

const props = defineProps<{
  title: string
  panelId: string
  api: DockviewPanelApi
}>()

const symbolStore = useSymbolStore()
const notify = useNotifyStore()

const baseId = computed(() => basePanelId(props.panelId))
const panelDef = computed(() => getPanel(props.panelId))
const multiInstance = computed(() => panelDef.value?.singleton === false)
const poppable = computed(() => canPopout(props.panelId))

const linkGroup = computed<SymbolLinkGroup>(() => getPanelLinkGroup(props.panelId))
const currentGroupMeta = computed(() => LINK_OPTIONS.find((item) => item.id === linkGroup.value) ?? LINK_OPTIONS[0])
const currentGroupSymbol = computed(() => symbolStore.getGroupSymbol(linkGroup.value))
const linkDotTitle = computed(() => {
  const sym = currentGroupSymbol.value
  return sym ? `符号联动：${currentGroupMeta.value.label}（${sym}）· 点击切换` : `符号联动：${currentGroupMeta.value.label} · 点击切换`
})

const menuOpen = ref(false)
const triggerEl = ref<HTMLButtonElement | null>(null)
const menuEl = ref<HTMLDivElement | null>(null)
const menuStyle = ref<Record<string, string>>({ top: '0px', left: '0px' })

function positionMenu() {
  const rect = triggerEl.value?.getBoundingClientRect()
  if (!rect) return
  const menuW = 176
  const menuH = 212
  const vw = typeof window !== 'undefined' ? window.innerWidth : 1280
  const vh = typeof window !== 'undefined' ? window.innerHeight : 720
  const left = Math.max(8, Math.min(rect.left, vw - menuW - 8))
  const top = rect.bottom + 6 + menuH > vh ? Math.max(8, rect.top - menuH - 6) : rect.bottom + 6
  menuStyle.value = { top: `${Math.round(top)}px`, left: `${Math.round(left)}px` }
}

function closeMenu(restoreFocus = false) {
  if (!menuOpen.value) return
  menuOpen.value = false
  if (restoreFocus) {
    void nextTick(() => triggerEl.value?.focus())
  }
}

function toggleMenu() {
  if (menuOpen.value) {
    closeMenu()
    return
  }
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

function onDocKeydown(ev: KeyboardEvent) {
  if (!menuOpen.value) return
  if (ev.key === 'Escape') {
    ev.preventDefault()
    ev.stopPropagation()
    closeMenu(true)
  }
}

watch(menuOpen, (open) => {
  if (open) {
    window.addEventListener('pointerdown', onDocPointerDown, true)
    window.addEventListener('keydown', onDocKeydown, true)
    window.addEventListener('resize', positionMenu)
  } else {
    window.removeEventListener('pointerdown', onDocPointerDown, true)
    window.removeEventListener('keydown', onDocKeydown, true)
    window.removeEventListener('resize', positionMenu)
  }
})

onBeforeUnmount(() => {
  window.removeEventListener('pointerdown', onDocPointerDown, true)
  window.removeEventListener('keydown', onDocKeydown, true)
  window.removeEventListener('resize', positionMenu)
})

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
})
onScopeDispose(() => disposeActive.dispose())

/* 面板成为激活页签 → 已读语义，清掉它的角标。 */
watch(tabActive, (active) => {
  if (active) {
    notify.clearAttention(props.panelId)
    if (baseId.value !== props.panelId) notify.clearAttention(baseId.value)
  }
})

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
  <span class="nt-tab">
    <button
      ref="triggerEl"
      type="button"
      class="nt-tab__link-btn"
      :title="linkDotTitle"
      :aria-label="linkDotTitle"
      aria-haspopup="menu"
      :aria-expanded="menuOpen"
      @click.stop="toggleMenu"
      @mousedown.stop
    >
      <span class="nt-tab__link-dot" :data-group="linkGroup" aria-hidden="true" />
    </button>

    <NtStatusDot v-if="status" :status="status" />
    <span class="nt-tab__title">{{ title }}</span>
    <span v-if="attention" class="nt-tab__badge" :data-level="attention.level">×{{ attention.count }}</span>
    <button
      v-if="multiInstance"
      type="button"
      class="nt-tab__add"
      title="新开同类型分屏实例"
      aria-label="新开同类型分屏实例"
      @click.stop="spawnSibling"
      @mousedown.stop
    >
      +
    </button>
    <button v-if="poppable" type="button" class="nt-tab__pop" title="弹出为独立窗口" @click.stop="popout">⧉</button>
    <button type="button" class="nt-tab__close" title="关闭面板" @click.stop="close">×</button>

    <Teleport to="body">
      <div
        v-if="menuOpen"
        ref="menuEl"
        class="nt-link-menu"
        role="menu"
        aria-label="选择 4 色符号联动组"
        :style="menuStyle"
        @contextmenu.prevent
      >
        <div class="nt-link-menu__head">符号联动组</div>
        <button
          v-for="opt in LINK_OPTIONS"
          :key="opt.id"
          type="button"
          role="menuitemradio"
          class="nt-link-menu__item"
          :class="{ 'is-active': linkGroup === opt.id }"
          :aria-checked="linkGroup === opt.id"
          @click="selectGroup(opt.id)"
        >
          <span class="nt-tab__link-dot" :data-group="opt.id" aria-hidden="true" />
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
  white-space: nowrap;
}

.nt-tab__link-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 16px;
  height: 16px;
  padding: 0;
  border: none;
  border-radius: var(--nt-radius-s);
  background: transparent;
  cursor: pointer;
  flex-shrink: 0;
  transition: background var(--nt-dur-1, 120ms) var(--nt-ease, ease);
}

.nt-tab__link-btn:hover {
  background: var(--nt-bg-2);
}

.nt-tab__link-btn:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 1px;
}

.nt-tab__link-dot {
  display: inline-block;
  width: 8px;
  height: 8px;
  border-radius: var(--nt-radius-pill);
  flex-shrink: 0;
  background: var(--nt-accent);
  border: 1px solid transparent;
  box-sizing: border-box;
}

.nt-tab__link-dot[data-group='global'] {
  background: var(--nt-accent);
}

.nt-tab__link-dot[data-group='red'] {
  background: var(--nt-up);
}

.nt-tab__link-dot[data-group='blue'] {
  background: var(--nt-info);
}

.nt-tab__link-dot[data-group='green'] {
  background: var(--nt-down);
}

.nt-tab__link-dot[data-group='purple'] {
  background: var(--nt-ai);
}

.nt-tab__link-dot[data-group='unlinked'] {
  background: transparent;
  border: 1.5px solid var(--nt-text-3);
}

.nt-tab__title {
  overflow: hidden;
  text-overflow: ellipsis;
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

/* 减少动态档：脉冲退化为静态章（全局 animation:none 之外的显式兜底，与 f10-hover 同约）。 */
:root[data-motion='reduced'] .nt-tab__badge[data-level='L3'] {
  animation: none;
}

:global(:root[data-motion='reduced']) .nt-tab__link-btn {
  transition: none;
}

.nt-tab__add,
.nt-tab__pop,
.nt-tab__close {
  border: none;
  background: transparent;
  color: var(--nt-text-3);
  cursor: pointer;
  font-size: var(--nt-fs-caption);
  line-height: 1;
  padding: 2px 4px;
  border-radius: var(--nt-radius-s);
  flex-shrink: 0;
}

.nt-tab__add:hover,
.nt-tab__pop:hover,
.nt-tab__close:hover {
  color: var(--nt-tab-on-fg, var(--nt-accent));
  background: var(--nt-row-hover, var(--nt-accent-soft));
}

.nt-tab__add:focus-visible,
.nt-tab__pop:focus-visible,
.nt-tab__close:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 1px;
}
</style>

<style>
.nt-link-menu {
  position: fixed;
  z-index: 200;
  width: 176px;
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
  gap: 8px;
  width: 100%;
  height: 28px;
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
  background: var(--nt-accent);
}

.nt-link-menu__item .nt-tab__link-dot[data-group='red'] {
  background: var(--nt-up);
}

.nt-link-menu__item .nt-tab__link-dot[data-group='blue'] {
  background: var(--nt-info);
}

.nt-link-menu__item .nt-tab__link-dot[data-group='green'] {
  background: var(--nt-down);
}

.nt-link-menu__item .nt-tab__link-dot[data-group='purple'] {
  background: var(--nt-ai);
}

.nt-link-menu__item .nt-tab__link-dot[data-group='unlinked'] {
  background: transparent;
  border: 1.5px solid var(--nt-text-3);
}
</style>
