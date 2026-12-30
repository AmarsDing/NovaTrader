<script setup lang="ts">
/**
 * 工作台宿主：dockview 实例 + 32px Dock 专属子工具栏 + 原子布局/联动组快照 + 弹窗标题与右键防护。
 * - 主题走 theme/dockview-theme.css（.dockview-theme-nt 把 --dv-* 映射到 --nt-*）；
 * - Dock 专属 32px 子工具栏：盘前/竞价/盘中/盘后一键切桌 + 可见撤销/重做 + 活跃组快捷分屏/整理；
 * - 布局与 FDC3 联动组原子快照：captureAtomicSnapshot() 绑定 api.toJSON() + allPanelLinkGroups()，
 *   Undo/Redo 原子恢复；账号切换自动 resetHistory() 并重载对应账号布局；
 * - 弹窗标题统一设置为 `'${panel.title} — NovaTrader'` 并抑制独立窗原生 contextmenu。
 */
import { computed, getCurrentInstance, onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue'
import NtContextMenu, { type NtContextMenuItem } from '@/ui/NtContextMenu.vue'
import { createDockview, type DockviewApi, type DockviewTheme, type IDockviewPanel } from 'dockview-core'
import { useAuthStore } from '@/stores/auth'
import { useLayoutStore } from '@/stores/layout'
import { SYMBOL_LINK_GROUPS, useSymbolStore, type SymbolLinkGroup } from '@/stores/symbol'
import { registerWorkbench, unregisterWorkbench, type WorkbenchApi } from './inject'
import { stagePanelParams } from './panel-bus'
import {
  allPanelLinkGroups,
  basePanelId,
  canPopout,
  getPanel,
  getPanelLinkGroup,
  listPanels,
  replacePanelLinkGroups,
  setPanelLinkGroup,
} from './panel-registry'
import { DEFAULT_LAYOUT, PUBLIC_LAYOUT, DESKS, getDesk, type DeskPanelSpec } from './desks'
import { isPublicResearch } from '@/utils/product'
import {
  cancelLayoutMutation,
  canRedoLayout,
  canUndoLayout,
  createLayoutBundle,
  isLayoutBundle,
  recordLayout,
  redoLayout,
  resetHistory,
  scheduleLayoutMutation,
  syncCommittedLayout,
  undoLayout,
} from './layout-history'
import { createVueRenderers } from './vue-renderer'
import { buildPanelTabMenu } from './panel-tab-menu'

const SAVE_DEBOUNCE_MS = 500
const VALID_LINK_GROUPS = new Set<string>(SYMBOL_LINK_GROUPS)

interface PanelMinConstraints {
  minimumWidth: number
  minimumHeight: number
}

const DEFAULT_PANEL_CONSTRAINTS: PanelMinConstraints = {
  minimumWidth: 260,
  minimumHeight: 160,
}

/** 按基础面板 ID 声明 Dockview 组最小尺寸，防止三列作战桌或拖拽把核心面板压扁截断。 */
const PANEL_MIN_CONSTRAINTS: Record<string, PanelMinConstraints> = {
  'trade-bar': { minimumWidth: 420, minimumHeight: 190 },
  screener: { minimumWidth: 520, minimumHeight: 240 },
  // 窄行情工具栏按容器换行，1280 桌面仍可并排显示两份行情、信号和报价。
  market: { minimumWidth: 310, minimumHeight: 220 },
  'quote-sidebar': { minimumWidth: 280, minimumHeight: 240 },
  'market-board': { minimumWidth: 360, minimumHeight: 220 },
  'limit-ladder': { minimumWidth: 320, minimumHeight: 220 },
  overview: { minimumWidth: 320, minimumHeight: 200 },
  signals: { minimumWidth: 300, minimumHeight: 200 },
}

function panelConstraints(id: string): PanelMinConstraints {
  return PANEL_MIN_CONSTRAINTS[basePanelId(id)] ?? DEFAULT_PANEL_CONSTRAINTS
}

const ntTheme: DockviewTheme = {
  name: 'nt',
  className: 'dockview-theme-nt',
  colorScheme: 'dark',
}

const emit = defineEmits<{ (e: 'panel-activated', id: string): void }>()

const host = ref<HTMLElement | null>(null)
const auth = useAuthStore()
const layout = useLayoutStore()
const symbolStore = useSymbolStore()

const activeDeskId = ref<string>('')
const tabMenu = shallowRef<{ x: number; y: number; anchor: HTMLElement | null; items: NtContextMenuItem[] } | null>(null)

/** 保留 Dockview 的页签命中和长按识别，交由统一菜单负责方向键、弹层定位与回焦。 */
function showTabMenu(params: Parameters<typeof buildPanelTabMenu>[0]) {
  const { event } = params
  event.preventDefault()
  const anchor = (event.target as Element | null)?.closest<HTMLElement>('.dv-tab') ?? null
  anchor?.focus({ preventScroll: true })
  const rect = anchor?.getBoundingClientRect()
  const keyboard = event.clientX === 0 && event.clientY === 0
  tabMenu.value = {
    x: keyboard && rect ? rect.left : event.clientX,
    y: keyboard && rect ? rect.bottom : event.clientY,
    anchor,
    items: buildPanelTabMenu(params).map((item, idx) => {
      const id = `tab-action-${idx}`
      return typeof item === 'string' ? { id, divider: true } : { id, label: item.label, disabled: item.disabled, action: item.action }
    }),
  }
  return []
}
const activePanelRef = ref<string>('')
const canSplitActive = ref(false)
const canCloseOthersActive = ref(false)
const canCloseRightActive = ref(false)
const isActiveMaximized = ref(false)

let api: DockviewApi | null = null
let offLayoutChange: { dispose: () => void } | null = null
let offAddPanel: { dispose: () => void } | null = null
let offActivePanel: { dispose: () => void } | null = null
let offAddPopout: { dispose: () => void } | null = null
let saveTimer: ReturnType<typeof setTimeout> | null = null
/** 正在程序化套用布局：期间不写盘也不走手势防抖，避免中间态覆盖存储或重复入栈。 */
let applying = false

const accountId = computed(() => auth.user?.name || 'local')

function accountKey(): string {
  return accountId.value
}

function captureAtomicSnapshot() {
  if (!api) return null
  return createLayoutBundle(api.toJSON(), allPanelLinkGroups(), activeDeskId.value)
}

function syncSymbolStoreLinkGroups(map: Record<string, SymbolLinkGroup>): void {
  const target = symbolStore.panelLinkGroups
  for (const key of Object.keys(target)) {
    if (!(key in map)) delete target[key]
  }
  for (const [k, v] of Object.entries(map)) {
    target[k] = v
  }
}

function updateActiveControls(): void {
  const panel = api?.activePanel
  activePanelRef.value = panel?.id ?? ''
  if (!panel) {
    canSplitActive.value = false
    canCloseOthersActive.value = false
    canCloseRightActive.value = false
    isActiveMaximized.value = false
    return
  }
  const groupPanels = panel.group?.panels ?? []
  const idx = groupPanels.findIndex((p) => p.id === panel.id)
  const canDup = getPanel(panel.id)?.singleton === false
  canCloseOthersActive.value = groupPanels.length > 1
  canCloseRightActive.value = idx >= 0 && idx < groupPanels.length - 1
  canSplitActive.value = canCloseOthersActive.value || canDup
  isActiveMaximized.value = Boolean(panel.api?.isMaximized?.())
}

/** 统一设置独立弹窗标题 `'${panel.title} — NovaTrader'` 并抑制原生右键菜单。 */
function hardenPopoutWindow(win: Window | null | undefined, panelTitle: string): void {
  if (!win) return
  try {
    win.document.title = `${panelTitle} — NovaTrader`
    const key = '__ntPopoutCtxGuarded'
    if (!(win as unknown as Record<string, boolean>)[key]) {
      ;(win as unknown as Record<string, boolean>)[key] = true
      win.addEventListener('contextmenu', (ev) => ev.preventDefault())
    }
  } catch {
    /* 跨域或已关闭弹窗静默忽略 */
  }
}

/** 给面板内容宿主元素挂上 data-nt-panel-id，供多实例视图感知自身实例 id 与 4 色联动组。 */
function stampPanelDom(panel: IDockviewPanel): void {
  const el = panel.view?.content?.element
  if (!el) return
  if (el.dataset.ntPanelId !== panel.id) {
    el.dataset.ntPanelId = panel.id
  }
  window.dispatchEvent(new CustomEvent('nt:panel-id-assigned', { detail: { panelId: panel.id, element: el } }))
}

function stampAllPanels(): void {
  if (!api) return
  for (const panel of api.panels) {
    stampPanelDom(panel)
  }
}

/** 按声明顺序铺面板（默认屏与桌面包共用同一构建管线；ref 必须先于依赖者出现）。 */
function buildPanels(dock: DockviewApi, specs: DeskPanelSpec[]) {
  for (const spec of specs) {
    const def = getPanel(spec.id)
    if (!def) continue
    if (spec.params) stagePanelParams(spec.id, spec.params)
    const { minimumWidth, minimumHeight } = panelConstraints(def.id)
    dock.addPanel({
      id: spec.id,
      component: def.id,
      title: def.title,
      minimumWidth,
      minimumHeight,
      position: spec.ref && dock.getPanel(spec.ref) ? { referencePanel: spec.ref, direction: spec.direction ?? 'within' } : undefined,
    })
  }
}

function buildDefault(dock: DockviewApi) {
  buildPanels(dock, isPublicResearch.value ? PUBLIC_LAYOUT : DEFAULT_LAYOUT)
}

/** 为非单例面板分配最小未占用的实例编号（若基础 id 尚未开启则优先占基础 id，否则分配 #2, #3...）。 */
function nextInstanceId(baseId: string): { id: string; index: number } {
  if (!api) return { id: `${baseId}#2`, index: 2 }
  if (!api.getPanel(baseId)) return { id: baseId, index: 1 }
  let n = 2
  while (api.getPanel(`${baseId}#${n}`)) {
    n += 1
  }
  return { id: `${baseId}#${n}`, index: n }
}

function openPanel(id: string, params?: Record<string, unknown>) {
  const baseId = basePanelId(id)
  const def = getPanel(baseId)
  if (!def || !api) return

  // 单例面板或调用方显式指定已有实例 id：聚焦既有面板
  const direct = api.getPanel(id)
  if (def.singleton) {
    if (params) stagePanelParams(def.id, params)
    if (direct) {
      direct.api.setActive()
      emit('panel-activated', direct.id)
      return
    }
    const reference = api.activePanel?.id ?? api.panels[api.panels.length - 1]?.id
    const { minimumWidth, minimumHeight } = panelConstraints(def.id)
    api.addPanel({
      id: def.id,
      component: def.id,
      title: def.title,
      minimumWidth,
      minimumHeight,
      position: reference ? { referencePanel: reference, direction: 'within' } : undefined,
    })
    emit('panel-activated', def.id)
    return
  }

  const forceNew = params?.newInstance === true
  const rawLinkGroup = typeof params?.linkGroup === 'string' ? params.linkGroup : ''
  const preferredLinkGroup: SymbolLinkGroup | null = VALID_LINK_GROUPS.has(rawLinkGroup)
    ? (rawLinkGroup as SymbolLinkGroup)
    : null
  const cleanParams = params ? { ...params } : undefined
  if (cleanParams) {
    delete cleanParams.newInstance
    delete cleanParams.focusExisting
    delete cleanParams.linkGroup
  }
  const hasCleanParams = Boolean(cleanParams && Object.keys(cleanParams).length)

  if (!forceNew) {
    let existingTarget: IDockviewPanel | null
    if (id !== baseId) {
      existingTarget = direct ?? null
    } else if (preferredLinkGroup !== null) {
      existingTarget =
        api.panels.find((p) => basePanelId(p.id) === baseId && getPanelLinkGroup(p.id) === preferredLinkGroup) ?? null
    } else {
      const activeSameType = api.activePanel && basePanelId(api.activePanel.id) === baseId ? api.activePanel : null
      existingTarget = activeSameType ?? direct ?? api.panels.find((p) => basePanelId(p.id) === baseId) ?? null
    }
    if (existingTarget) {
      if (hasCleanParams) stagePanelParams(existingTarget.id, cleanParams!)
      existingTarget.api.setActive()
      emit('panel-activated', existingTarget.id)
      return
    }
  }

  let targetId = id
  let targetTitle = def.title
  if (forceNew || (preferredLinkGroup !== null && id === baseId)) {
    const alloc = nextInstanceId(baseId)
    targetId = alloc.id
    targetTitle = alloc.index > 1 ? `${def.title} #${alloc.index}` : def.title
  } else if (id !== baseId) {
    const suffix = id.slice(baseId.length + 1)
    targetTitle = suffix ? `${def.title} #${suffix}` : def.title
  }

  if (preferredLinkGroup) {
    setPanelLinkGroup(targetId, preferredLinkGroup)
  }

  if (hasCleanParams) {
    stagePanelParams(targetId, cleanParams!)
  }

  const active = api.activePanel
  const existingSibling = api.panels.find((p) => basePanelId(p.id) === baseId) ?? null
  const reference =
    active && basePanelId(active.id) === baseId
      ? active.id
      : (existingSibling?.id ?? active?.id ?? api.panels[api.panels.length - 1]?.id)
  const direction = existingSibling ? 'right' : 'within'
  const { minimumWidth, minimumHeight } = panelConstraints(def.id)
  api.addPanel({
    id: targetId,
    component: def.id,
    title: targetTitle,
    minimumWidth,
    minimumHeight,
    position: reference ? { referencePanel: reference, direction } : undefined,
  })
  emit('panel-activated', targetId)
}

function persist(notifyCloud = true) {
  if (!api) return
  layout.save(accountKey(), api.toJSON())
  if (notifyCloud) {
    window.dispatchEvent(new CustomEvent('nt:workspace-prefs-dirty', { detail: { source: 'dock-layout' } }))
  }
}

function onLayoutChanged() {
  if (applying || !api) return
  updateActiveControls()
  scheduleSave()
  scheduleLayoutMutation(captureAtomicSnapshot())
}

function onLinkGroupDirty(ev: Event) {
  if (applying || !api) return
  const detail = (ev as CustomEvent<{ source?: string }>).detail
  if (detail?.source !== 'link-group') return
  scheduleLayoutMutation(captureAtomicSnapshot())
}

function scheduleSave() {
  if (applying) return
  if (saveTimer) clearTimeout(saveTimer)
  saveTimer = setTimeout(() => {
    saveTimer = null
    persist()
  }, SAVE_DEBOUNCE_MS)
}

/** 丢弃存储布局里已下线/未知的面板，避免开出一堆「未知面板」（多实例 #N 经 basePanelId 识别保留）。 */
function pruneUnknownPanels() {
  if (!api) return
  for (const panel of [...api.panels]) {
    if (!getPanel(panel.id)) panel.api.close()
  }
}

function applyLayout(next: unknown, opts: { persist?: boolean; record?: boolean; notifyCloud?: boolean } = {}) {
  if (!api) return
  if (opts.record !== false) recordLayout(captureAtomicSnapshot())
  const bundle = isLayoutBundle(next) ? next : null
  const dockJson = bundle ? bundle.dock : next
  activeDeskId.value = ''
  applying = true
  try {
    api.fromJSON(dockJson as never)
    if (bundle?.deskId && getDesk(bundle.deskId) && api.panels.length) activeDeskId.value = bundle.deskId
  } catch {
    api.clear()
    buildDefault(api)
  }
  pruneUnknownPanels()
  if (bundle) {
    replacePanelLinkGroups(bundle.linkGroups)
    syncSymbolStoreLinkGroups(bundle.linkGroups)
  }
  if (!api.panels.length) buildDefault(api)
  applying = false
  stampAllPanels()
  updateActiveControls()
  syncCommittedLayout(captureAtomicSnapshot())
  if (opts.persist !== false) persist(opts.notifyCloud !== false)
}

function resetToDefault() {
  if (!api) return
  recordLayout(captureAtomicSnapshot())
  activeDeskId.value = ''
  applying = true
  api.clear()
  buildDefault(api)
  applying = false
  stampAllPanels()
  updateActiveControls()
  syncCommittedLayout(captureAtomicSnapshot())
  persist()
}

/** G6 桌面包：记录原子快照 → 清空 → 按声明重建（参数走 panel-bus）→ 聚焦并持久化。 */
function applyDesk(id: string): boolean {
  const desk = getDesk(id)
  if (!api || !desk) return false
  recordLayout(captureAtomicSnapshot())
  activeDeskId.value = desk.id
  applying = true
  api.clear()
  buildPanels(api, desk.panels)
  applying = false
  if (!api.panels.length) buildDefault(api)
  stampAllPanels()
  api.getPanel(desk.focus)?.api.setActive()
  updateActiveControls()
  syncCommittedLayout(captureAtomicSnapshot())
  persist()
  emit('panel-activated', desk.focus)
  return true
}

function undoLast(): boolean {
  if (!api) return false
  const prev = undoLayout(captureAtomicSnapshot())
  if (prev == null) return false
  applyLayout(prev, { record: false })
  return true
}

function redoNext(): boolean {
  if (!api) return false
  const next = redoLayout(captureAtomicSnapshot())
  if (next == null) return false
  applyLayout(next, { record: false })
  return true
}

/* ---------- 子工具栏可见动作（镜像 tab 右键菜单全部操作） ---------- */

function splitActiveRight() {
  const panel = api?.activePanel
  if (!api || !panel) return
  const panels = panel.group?.panels ?? []
  if (panels.length > 1) {
    const newGroup = api.addGroup({ referenceGroup: panel.group, direction: 'right' })
    panel.api.moveTo({ group: newGroup })
    panel.api.setActive()
    updateActiveControls()
    return
  }
  const def = getPanel(panel.id)
  if (def?.singleton === false) {
    openPanel(basePanelId(panel.id), { newInstance: true })
  }
}

function toggleMaximizeActive() {
  const panel = api?.activePanel
  if (!panel) return
  if (panel.api.isMaximized()) panel.api.exitMaximized()
  else panel.api.maximize()
  updateActiveControls()
}

function closeOthersInActiveGroup() {
  const panel = api?.activePanel
  if (!panel) return
  for (const p of [...(panel.group?.panels ?? [])]) {
    if (p.id !== panel.id) p.api.close()
  }
  updateActiveControls()
}

function closeRightInActiveGroup() {
  const panel = api?.activePanel
  if (!panel) return
  const list = [...(panel.group?.panels ?? [])]
  const idx = list.findIndex((p) => p.id === panel.id)
  if (idx < 0) return
  for (let i = idx + 1; i < list.length; i += 1) {
    list[i]?.api.close()
  }
  updateActiveControls()
}

const workbench: WorkbenchApi = {
  openPanel,
  captureLayout: () => api?.toJSON() ?? null,
  applyLayout,
  resetToDefault,
  applyDesk,
  undoLayout: undoLast,
  redoLayout: redoNext,
  popoutPanel: (id: string) => void popoutPanel(id),
  activePanelId: () => api?.activePanel?.id ?? undefined,
  panels: listPanels(),
  desks: DESKS,
}

/** 把面板弹成独立窗口（dockview popout）；不允许的面板静默拒绝，并写入弹窗标题与右键防护。 */
async function popoutPanel(id: string): Promise<boolean> {
  if (!api || !canPopout(id)) return false
  const panel = api.getPanel(id)
  if (!panel) return false
  const title = panel.title || getPanel(id)?.title || id
  try {
    const ok = await api.addPopoutGroup(panel)
    if (ok) {
      const popWin = panel.api?.getWindow?.() ?? panel.view?.content?.element?.ownerDocument?.defaultView
      hardenPopoutWindow(popWin, title)
    }
    return ok
  } catch {
    return false
  }
}

/** 从隐藏态（v-show=false）切显后重算 dockview 尺寸，并守卫所有可见组不被压扁。 */
function relayout() {
  if (!api || !host.value) return
  const w = host.value.clientWidth
  const h = host.value.clientHeight
  if (w <= 0 || h <= 0) return
  api.layout(w, h, true)

  const overview = api.getPanel('overview')
  if (overview && w >= 900 && overview.group.api.width < 280) {
    overview.group.api.setSize({ width: Math.round(w * 0.5) })
  }

  for (const group of api.groups) {
    if (group.api.location.type !== 'grid' || !group.panels.length) continue
    let reqMinW = 0
    let reqMinH = 0
    for (const p of group.panels) {
      const c = panelConstraints(p.id)
      if (c.minimumWidth > reqMinW) reqMinW = c.minimumWidth
      if (c.minimumHeight > reqMinH) reqMinH = c.minimumHeight
    }
    const clampedW = Math.min(reqMinW, Math.floor(w * 0.65))
    const clampedH = Math.min(reqMinH, Math.floor(h * 0.65))
    const patch: { width?: number; height?: number } = {}
    if (clampedW > 0 && w >= clampedW && group.api.width > 0 && group.api.width < clampedW) {
      patch.width = clampedW
    }
    if (clampedH > 0 && h >= clampedH && group.api.height > 0 && group.api.height < clampedH) {
      patch.height = clampedH
    }
    if (patch.width !== undefined || patch.height !== undefined) {
      group.api.setSize(patch)
    }
  }
}

/** 账号切换时清撤销/重做栈并重载目标账号布局。 */
watch(accountId, (next, prev) => {
  if (!api || next === prev) return
  resetHistory()
  activeDeskId.value = ''
  const stored = layout.load(next)
  if (stored) {
    applyLayout(stored, { persist: false, record: false })
  } else {
    applying = true
    api.clear()
    buildDefault(api)
    applying = false
    stampAllPanels()
    updateActiveControls()
    syncCommittedLayout(captureAtomicSnapshot())
  }
})

// 模块级注册：须在 setup 同步完成，供同页先挂载的 CommandBar 等懒取。
registerWorkbench(workbench)
defineExpose({
  openPanel,
  applyLayout,
  resetToDefault,
  resetHistory,
  relayout,
  captureLayout: workbench.captureLayout,
  /** 热键等宿主逻辑用：拿 dockview 实例（可能还没建好）。 */
  getApi: () => api,
})

onMounted(() => {
  if (!host.value) return
  const instance = getCurrentInstance()
  const renderers = createVueRenderers(instance!.appContext)

  api = createDockview(host.value, {
    className: 'nt-dock',
    theme: ntTheme,
    // 自定义标签页：dockview 只在 defaultTabComponent 有值时才走 createTabComponent。
    defaultTabComponent: 'nt-tab',
    createComponent: renderers.createComponent,
    createTabComponent: renderers.createTabComponent,
    createWatermarkComponent: renderers.createWatermarkComponent,
    // G2 面板菜单：tab 右键/长按菜单项纯层（与可见控件一一镜像）。
    getTabContextMenuItems: showTabMenu,
    disableFloatingGroups: false,
    popoutUrl: '/popout.html',
  })

  offAddPanel = api.onDidAddPanel((panel) => {
    stampPanelDom(panel)
    updateActiveControls()
  })

  offActivePanel = api.onDidActivePanelChange((ev) => {
    updateActiveControls()
    const activeId = (ev as { panel?: { id?: string }; id?: string } | undefined)?.panel?.id
      ?? (ev as { id?: string } | undefined)?.id
    // 启动建默认屏、恢复布局时 dockview 也会报「激活」，那不是用户在开面板；
    // 不挡住的话，每次进工作台都会被踢到专家多屏，驾驶舱当不成首屏。
    if (activeId && !applying) emit('panel-activated', activeId)
  })

  offAddPopout = api.onDidAddPopoutGroup((popoutGroup) => {
    const firstPanel = popoutGroup.group?.activePanel ?? popoutGroup.group?.panels?.[0]
    const title = firstPanel?.title || (firstPanel ? getPanel(firstPanel.id)?.title : '') || '多屏面板'
    hardenPopoutWindow(popoutGroup.window, title)
  })

  const stored = layout.load(accountKey())
  if (stored) applyLayout(stored, { persist: false, record: false })
  if (!api.panels.length) {
    applying = true
    buildDefault(api)
    applying = false
  }
  stampAllPanels()
  updateActiveControls()
  syncCommittedLayout(captureAtomicSnapshot())

  offLayoutChange = api.onDidLayoutChange(onLayoutChanged)
  window.addEventListener('nt:workspace-prefs-dirty', onLinkGroupDirty)
  layout.loadPresets()
})

onBeforeUnmount(() => {
  if (saveTimer) clearTimeout(saveTimer)
  saveTimer = null
  cancelLayoutMutation()
  window.removeEventListener('nt:workspace-prefs-dirty', onLinkGroupDirty)
  offAddPopout?.dispose()
  offAddPopout = null
  offActivePanel?.dispose()
  offActivePanel = null
  offAddPanel?.dispose()
  offAddPanel = null
  offLayoutChange?.dispose()
  offLayoutChange = null
  api?.dispose()
  api = null
  unregisterWorkbench(workbench)
})
</script>

<template>
  <div class="dock-shell">
    <!-- Dock 专家模式专属 32px 子工具栏：时段桌快速切换 + 撤销/重做 + 组布局可见操作 -->
    <div class="dock-subbar" role="toolbar" aria-label="多屏工作区工具栏">
      <div class="dock-subbar__group" role="group" aria-label="交易时段工作桌">
        <span class="dock-subbar__label">时段桌</span>
        <button
          v-for="desk in DESKS"
          :key="desk.id"
          type="button"
          class="dock-pill"
          :class="{ 'is-active': activeDeskId === desk.id }"
          :aria-pressed="activeDeskId === desk.id"
          :title="`${desk.title} (Shift+${desk.hotkey}) · ${desk.description}`"
          @click="applyDesk(desk.id)"
        >
          {{ desk.shortTitle }}
        </button>
      </div>

      <div class="dock-subbar__right">
        <div class="dock-subbar__group" role="group" aria-label="活跃面板组操作">
          <button
            type="button"
            class="dock-btn"
            :disabled="!canSplitActive"
            title="将当前面板向右分屏或新开分屏实例"
            @click="splitActiveRight"
          >
            分屏
          </button>
          <button
            type="button"
            class="dock-btn"
            :disabled="!activePanelRef"
            :title="isActiveMaximized ? '还原当前面板组' : '最大化当前面板组（也可双击页签）'"
            @click="toggleMaximizeActive"
          >
            {{ isActiveMaximized ? '还原' : '最大化' }}
          </button>
          <button
            type="button"
            class="dock-btn"
            :disabled="!canCloseOthersActive"
            title="关闭同组内其他面板"
            @click="closeOthersInActiveGroup"
          >
            关其他
          </button>
          <button
            type="button"
            class="dock-btn"
            :disabled="!canCloseRightActive"
            title="关闭同组内右侧面板"
            @click="closeRightInActiveGroup"
          >
            关右侧
          </button>
        </div>

        <span class="dock-subbar__sep" aria-hidden="true" />

        <div class="dock-subbar__group" role="group" aria-label="布局撤销与重做">
          <button
            type="button"
            class="dock-btn"
            :disabled="!canUndoLayout"
            title="撤销布局变更（Ctrl+Z）"
            @click="undoLast"
          >
            撤销
          </button>
          <button
            type="button"
            class="dock-btn"
            :disabled="!canRedoLayout"
            title="重做布局变更（Ctrl+Y / Ctrl+Shift+Z）"
            @click="redoNext"
          >
            重做
          </button>
        </div>
      </div>
    </div>

    <div ref="host" class="dock-host" />
    <NtContextMenu
      :open="!!tabMenu"
      :x="tabMenu?.x ?? 0"
      :y="tabMenu?.y ?? 0"
      :items="tabMenu?.items ?? []"
      :ignore-outside="tabMenu?.anchor"
      aria-label="面板操作"
      @close="tabMenu = null"
    />
  </div>
</template>

<style scoped>
.dock-shell {
  display: flex;
  flex-direction: column;
  flex: 1;
  min-height: 0;
  min-width: 0;
  overflow: hidden;
}

.dock-subbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--nt-sp-2);
  height: 32px;
  min-height: 32px;
  max-height: 32px;
  padding: 0 var(--nt-sp-3);
  background: var(--nt-bg-1);
  border-bottom: 1px solid var(--nt-border-1);
  flex-shrink: 0;
  overflow-x: auto;
  scrollbar-width: none;
  white-space: nowrap;
}

.dock-subbar::-webkit-scrollbar {
  display: none;
}

.dock-subbar__group {
  display: inline-flex;
  align-items: center;
  gap: var(--nt-sp-1);
  flex-shrink: 0;
}

.dock-subbar__right {
  display: inline-flex;
  align-items: center;
  gap: var(--nt-sp-2);
  flex-shrink: 0;
}

.dock-subbar__label {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  margin-right: 2px;
}

.dock-subbar__sep {
  width: 1px;
  height: 14px;
  background: var(--nt-border-1);
  flex-shrink: 0;
}

.dock-pill,
.dock-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  height: 22px;
  min-height: 0;
  padding: 0 8px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-0);
  color: var(--nt-text-2);
  font-family: inherit;
  font-size: var(--nt-fs-micro);
  font-weight: 500;
  line-height: 1;
  cursor: pointer;
  white-space: nowrap;
}

.dock-pill:hover,
.dock-btn:hover:not(:disabled) {
  color: var(--nt-text-1);
  background: var(--nt-bg-2);
  border-color: var(--nt-border-2);
}

.dock-pill.is-active {
  color: var(--nt-accent);
  background: var(--nt-accent-soft);
  border-color: var(--nt-accent-border);
  font-weight: 600;
}

.dock-btn:disabled {
  opacity: 0.42;
  cursor: not-allowed;
}

.dock-pill:focus-visible,
.dock-btn:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: -1px;
}

.dock-host {
  position: relative;
  flex: 1;
  min-height: 0;
  min-width: 0;
  overflow: hidden;
}

/* 连续复制分屏可能超出整组最小宽度。允许在该分组中滚动到末栏。 */
.dock-host :deep(.dv-grid-view .dv-split-view-container.dv-horizontal) {
  overflow-x: auto;
  scrollbar-width: thin;
}
</style>
