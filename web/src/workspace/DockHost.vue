<script setup lang="ts">
/**
 * 工作台宿主：dockview 实例 + 布局持久化 + 多实例面板打开契约 + 手势级撤销捕获。
 * - 主题走 theme/dockview-theme.css（.dockview-theme-nt 把 --dv-* 映射到 --nt-*）；
 * - 布局：onDidLayoutChange 防抖 500ms → localStorage（stores/layout，按账号分键）+ 云同步脏标；
 * - 手动拖拽/关闭面板：onDidLayoutChange 同步喂入 layout-history（800ms 防抖合批），
 *   使 Ctrl+Z 真正撤销误关面板与拖拽排布；
 * - 多实例面板（singleton=false，如 market / quote-sidebar / intel）：支持并排多开，实例 id 为 `<base>#2`；
 * - 每个面板内容宿主自动打标 `data-nt-panel-id`，供多实例组件感知自身 id 与 4 色联动组。
 */
import { getCurrentInstance, onBeforeUnmount, onMounted, ref } from 'vue'
import { createDockview, type DockviewApi, type DockviewTheme, type IDockviewPanel } from 'dockview-core'
import { useAuthStore } from '@/stores/auth'
import { useLayoutStore } from '@/stores/layout'
import { SYMBOL_LINK_GROUPS, type SymbolLinkGroup } from '@/stores/symbol'
import { registerWorkbench, unregisterWorkbench, type WorkbenchApi } from './inject'
import { stagePanelParams } from './panel-bus'
import { basePanelId, canPopout, getPanel, getPanelLinkGroup, listPanels, setPanelLinkGroup } from './panel-registry'
import { DEFAULT_LAYOUT, DESKS, getDesk, type DeskPanelSpec } from './desks'
import {
  cancelLayoutMutation,
  recordLayout,
  redoLayout,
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
  market: { minimumWidth: 360, minimumHeight: 220 },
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

let api: DockviewApi | null = null
let offLayoutChange: { dispose: () => void } | null = null
let offAddPanel: { dispose: () => void } | null = null
let saveTimer: ReturnType<typeof setTimeout> | null = null
/** 正在程序化套用布局：期间不写盘也不走手势防抖，避免中间态覆盖存储或重复入栈。 */
let applying = false

function accountKey(): string {
  return auth.user?.name || 'local'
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
      position: spec.ref ? { referencePanel: spec.ref, direction: spec.direction ?? 'within' } : undefined,
    })
  }
}

function buildDefault(dock: DockviewApi) {
  buildPanels(dock, DEFAULT_LAYOUT)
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

  // 非单例面板（market / quote-sidebar / intel / screener）：
  // 1) 仅当显式要求新开分屏实例（params.newInstance === true）或指定了尚未存在的具名实例 id（如 screener#2）时分配新实例；
  // 2) 若传入 linkGroup（例如选股器右键「切至同组 K 线」），严格只匹配同联动组既有实例；
  //    若同组暂无实例，绝不劫持其他颜色组的面板，而是分配新实例并绑定 preferredLinkGroup 侧开；
  // 3) 未指定 linkGroup 时的常规点击标的 / 助记符跳转（GP / QL / QB / SC）优先复用已有实例，恪守「切 symbol 不换布局」。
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
      // 4 色联动组严格隔离：仅复用绑定到同一联动组的同类型实例，绝不跨组覆盖。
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
  // 若已存在同类面板则默认右并排（含跨联动组新开同组 K 线），方便多组对照。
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
  scheduleSave()
  scheduleLayoutMutation(api.toJSON())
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
  // 程序化整版切换前先留快照（G6 撤销）；启动恢复与 Undo/Redo 内部套用显式 record:false。
  if (opts.record !== false) recordLayout(api.toJSON())
  applying = true
  try {
    api.fromJSON(next as never)
  } catch {
    api.clear()
    buildDefault(api)
  }
  pruneUnknownPanels()
  applying = false
  if (!api.panels.length) buildDefault(api)
  stampAllPanels()
  syncCommittedLayout(api.toJSON())
  if (opts.persist !== false) persist(opts.notifyCloud !== false)
}

function resetToDefault() {
  if (!api) return
  recordLayout(api.toJSON())
  applying = true
  api.clear()
  buildDefault(api)
  applying = false
  stampAllPanels()
  syncCommittedLayout(api.toJSON())
  persist()
}

/** G6 桌面包：记录快照 → 清空 → 按声明重建（参数走 panel-bus）→ 聚焦并持久化。切桌销毁浮窗。 */
function applyDesk(id: string): boolean {
  const desk = getDesk(id)
  if (!api || !desk) return false
  recordLayout(api.toJSON())
  applying = true
  api.clear()
  buildPanels(api, desk.panels)
  applying = false
  if (!api.panels.length) buildDefault(api)
  stampAllPanels()
  api.getPanel(desk.focus)?.api.setActive()
  syncCommittedLayout(api.toJSON())
  persist()
  emit('panel-activated', desk.focus)
  return true
}

function undoLast(): boolean {
  if (!api) return false
  const prev = undoLayout(api.toJSON())
  if (prev == null) return false
  applyLayout(prev, { record: false })
  return true
}

function redoNext(): boolean {
  if (!api) return false
  const next = redoLayout(api.toJSON())
  if (next == null) return false
  applyLayout(next, { record: false })
  return true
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

/** 把面板弹成独立窗口（dockview popout）；不允许的面板静默拒绝。 */
async function popoutPanel(id: string): Promise<boolean> {
  if (!api || !canPopout(id)) return false
  const panel = api.getPanel(id)
  if (!panel) return false
  try {
    return await api.addPopoutGroup(panel)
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

// 模块级注册：须在 setup 同步完成，供同页先挂载的 CommandBar 等懒取。
registerWorkbench(workbench)
defineExpose({
  openPanel,
  applyLayout,
  resetToDefault,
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
    // G2 面板菜单：tab 右键/长按菜单项纯层（功能卡 F1 / 弹出（白名单把关）/ 关闭）；渲染与 Esc 由 dockview 自营。
    getTabContextMenuItems: buildPanelTabMenu,
    disableFloatingGroups: false,
    popoutUrl: '/popout.html',
  })

  offAddPanel = api.onDidAddPanel((panel) => {
    stampPanelDom(panel)
  })

  const stored = layout.load(accountKey())
  if (stored) applyLayout(stored, { persist: false, record: false })
  if (!api.panels.length) {
    applying = true
    buildDefault(api)
    applying = false
  }
  stampAllPanels()
  syncCommittedLayout(api.toJSON())

  offLayoutChange = api.onDidLayoutChange(onLayoutChanged)
  layout.loadPresets()
})

onBeforeUnmount(() => {
  if (saveTimer) clearTimeout(saveTimer)
  saveTimer = null
  cancelLayoutMutation()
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
  <div ref="host" class="dock-host" />
</template>

<style scoped>
.dock-host {
  position: relative;
  flex: 1;
  min-height: 0;
  min-width: 0;
  overflow: hidden;
}
</style>
