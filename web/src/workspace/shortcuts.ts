/**
 * 工作台全局热键接线（统一由 shortcut-registry 驱动，IME / repeat / 输入态 / 模态窗四重保护）：
 * - Ctrl+K / Ctrl+Shift+P / Ctrl+Shift+K / `/`：打开命令面板（面板态 / 命令态）；
 * - Alt+B / Alt+S：全站唯一安全下单预填热键（对齐 CLAUDE.md，废除裸 B/S；绝不穿透模态窗）；
 * - Ctrl+Z / Ctrl+Shift+Z / Ctrl+Y：仅专家多屏（dock）模式布局撤销 / 重做（含反馈回调）；
 * - 1..5：驾驶舱内切换 5 大主航道；1..9 多屏模式下切换组内第 N 个面板；
 * - F10：打开当前标的 F10 基本面与公告抽屉（严格遵守 A 股行业肌肉记忆）；
 * - Shift+T / Shift+K / Shift+M / Shift+R：模式感知打开交易 / Kill Switch / 涨停梯队 / 风控链；
 * - Shift+1..4 / Shift+5..9：仅多屏（dock）模式切换时段桌或布局预设（驾驶舱模式守卫放行）；
 * - Shift+V：简洁视图 / 专业视图切换（裸 V 不占用，避免误触）；
 * - F1：打开 G2 帮助浮层（preventDefault 拦浏览器帮助）。
 */
import type { DockviewApi } from 'dockview-core'
import { useLayoutStore } from '@/stores/layout'
import { inTauri } from '@/utils/tauri'
import { deskByHotkey } from './desks'
import { getWorkbench } from './inject'
import { getPanel } from './panel-registry'
import {
  ensureGlobalShortcuts,
  globalShortcutRegistry,
  hasBlockingModal,
  isComposingEvent,
  isDestructiveWebViewKey,
  isEditableTarget,
  shouldSuppressContextMenu,
  type ShortcutRegistry,
} from './shortcut-registry'

export type MissionTabId = 'command' | 'intel' | 'autopilot' | 'pipeline' | 'review'

export type WorkspaceIntent =
  | { kind: 'mission'; tab: MissionTabId }
  | { kind: 'symbol'; code: string; name?: string; source?: string }
  | { kind: 'order'; side: 'buy' | 'sell'; symbol?: string; qty?: number | null; autoExecute?: false }
  | { kind: 'f10'; code?: string; tab?: 'quote' | 'chips' | 'overview' | 'announce' | 'signals' | 'mine' | 'ai' }
  | { kind: 'lhb'; code: string }
  | { kind: 'ai'; code?: string; prompt?: string }
  | { kind: 'panel'; panelId: string; params?: Record<string, unknown>; forceDock?: boolean }
  | { kind: 'config'; category?: string }
  | { kind: 'notify' }

export interface HotkeyOptions {
  dock: () => DockviewApi | null
  openKillSwitch: () => void
  /** F1：打开功能卡帮助浮层（G2）。 */
  openHelp: () => void
  /** Ctrl+K / Ctrl+Shift+P / `/`：打开命令面板。 */
  openPalette?: (mode: 'panel' | 'command') => void
  /** 当前工作模式（默认 dock 兼容旧调用方）。 */
  getMode?: () => 'cockpit' | 'dock'
  /** 驾驶舱模式 1..5 切换主航道。 */
  selectMissionIndex?: (index: number) => void
  /** 驾驶舱模式 Alt+B / Alt+S 聚焦内嵌买/卖执行舱，不再粗暴踢出驾驶舱。 */
  openCockpitOrder?: (side: 'buy' | 'sell') => void
  /** Shift+V：简洁 / 专业视图切换。 */
  toggleViewLevel?: () => void
  /** F10：打开当前证券 F10 基本面抽屉。 */
  openF10?: () => void
  /** 模式感知打开面板/航道回调（缺省回退 DockHost.openPanel）。 */
  openPanel?: (panelId: string, params?: Record<string, unknown>) => void
  /** Dock 布局撤销/重做（缺省回退 getWorkbench().undoLayout/redoLayout）。 */
  undoLayout?: () => boolean
  redoLayout?: () => boolean
  /** Dock 布局撤销/重做结果提示回调。 */
  onLayoutFeedback?: (kind: 'undo' | 'redo', applied: boolean) => void
  /** 可注入自定义注册表实例（单测隔离用；默认走全站 globalShortcutRegistry）。 */
  registry?: ShortcutRegistry
}

export function isEditable(target: EventTarget | null): boolean {
  return isEditableTarget(target)
}

/**
 * 为主窗或 Dockview popout 窗口挂接桌面端护栏：
 * 1. 全局抑制浏览器原生 contextmenu（放行输入框与已选文本复制，AGENTS.md §6 #18）；
 * 2. Tauri 桌面运行时抑制 WebView2 破坏性默认热键（F5 / Ctrl+R / Ctrl+P / Alt+Left / Alt+Right）。
 */
export function attachDesktopWindowGuardrails(
  win: Window,
  opts: { isDesktop?: () => boolean } = {},
): () => void {
  const isDesktop = opts.isDesktop ?? inTauri
  const onContextMenu = (event: MouseEvent) => {
    if (shouldSuppressContextMenu(event, win)) {
      event.preventDefault()
    }
  }
  const onKeydown = (event: KeyboardEvent) => {
    if (!isDesktop()) return
    if (isComposingEvent(event)) return
    if (isDestructiveWebViewKey(event)) {
      event.preventDefault()
    }
  }
  win.addEventListener('contextmenu', onContextMenu)
  win.addEventListener('keydown', onKeydown)
  return () => {
    win.removeEventListener('contextmenu', onContextMenu)
    win.removeEventListener('keydown', onKeydown)
  }
}

export function startHotkeys(opts: HotkeyOptions): () => void {
  const registry = opts.registry ?? globalShortcutRegistry
  ensureGlobalShortcuts(registry)

  const currentMode = (): 'cockpit' | 'dock' => opts.getMode?.() ?? 'dock'

  function openPanelAware(panelId: string, params?: Record<string, unknown>): boolean {
    if (opts.openPanel) {
      opts.openPanel(panelId, params)
      return true
    }
    const wb = getWorkbench()
    if (!wb) return false
    wb.openPanel(panelId, params)
    return true
  }

  function activateNth(index: number): boolean {
    if (currentMode() === 'cockpit') {
      if (opts.selectMissionIndex && index >= 0 && index < 5) {
        opts.selectMissionIndex(index)
        return true
      }
      return false
    }
    const api = opts.dock()
    const group = api?.activeGroup
    const panel = group?.panels[index]
    if (!panel) return false
    panel.api.setActive()
    return true
  }

  function orderTicket(side: 'buy' | 'sell'): boolean {
    if (currentMode() === 'cockpit' && opts.openCockpitOrder) {
      opts.openCockpitOrder(side)
      return true
    }
    if (!getPanel('trade')) return false
    getWorkbench()?.openPanel('trade', side === 'buy' ? { side: 'buy' } : { side: 'sell' })
    return true
  }

  function applyDeskSlot(slot: number): boolean {
    // 驾驶舱模式下禁止操作隐藏的 DockHost 桌面包。
    if (currentMode() === 'cockpit') return false
    const desk = deskByHotkey(slot)
    if (!desk) return false
    getWorkbench()?.applyDesk(desk.id)
    return true
  }

  function applyPresetSlot(slot: number): boolean {
    // 驾驶舱模式下禁止操作隐藏的 DockHost 布局预设。
    if (currentMode() === 'cockpit') return false
    const layout = useLayoutStore()
    const name = layout.presetByHotkey(slot)
    const wb = getWorkbench()
    const snapshot = name ? layout.presets[name] : null
    if (!name || !wb || !snapshot) return false
    wb.applyLayout(snapshot)
    return true
  }

  function runLayoutHistory(kind: 'undo' | 'redo'): boolean {
    // Ctrl+Z / Ctrl+Shift+Z / Ctrl+Y 严格限定在专家多屏（dock）模式，避免在驾驶舱静默改动隐藏布局。
    if (currentMode() !== 'dock') return false
    const ok =
      kind === 'undo'
        ? Boolean(opts.undoLayout ? opts.undoLayout() : getWorkbench()?.undoLayout())
        : Boolean(opts.redoLayout ? opts.redoLayout() : getWorkbench()?.redoLayout())
    opts.onLayoutFeedback?.(kind, ok)
    return true
  }

  function triggerPalette(mode: 'panel' | 'command'): boolean {
    if (!opts.openPalette) return false
    opts.openPalette(mode)
    return true
  }

  const unbinds: Array<() => void> = [
    registry.bind('global.palette.panel', () => triggerPalette('panel')),
    registry.bind('global.palette.panel.meta', () => triggerPalette('panel')),
    registry.bind('global.palette.command', () => triggerPalette('command')),
    registry.bind('global.palette.command.meta', () => triggerPalette('command')),
    registry.bind('global.palette.command.alt', () => triggerPalette('command')),
    registry.bind('global.palette.command.alt.meta', () => triggerPalette('command')),
    registry.bind('global.palette.slash', () => triggerPalette('panel')),
    registry.bind('global.layout.undo', () => runLayoutHistory('undo')),
    registry.bind('global.layout.undo.meta', () => runLayoutHistory('undo')),
    registry.bind('global.layout.redo', () => runLayoutHistory('redo')),
    registry.bind('global.layout.redo.meta', () => runLayoutHistory('redo')),
    registry.bind('global.layout.redo.win', () => runLayoutHistory('redo')),
    registry.bind('global.help', () => {
      opts.openHelp()
      return true
    }),
    registry.bind('global.f10', () => {
      if (!opts.openF10) return false
      opts.openF10()
      return true
    }),
    registry.bind('global.view.level', () => {
      if (!opts.toggleViewLevel) return false
      opts.toggleViewLevel()
      return true
    }),
    registry.bind('global.order.buy', () => orderTicket('buy')),
    registry.bind('global.order.sell', () => orderTicket('sell')),
    registry.bind('global.panel.trade', () => openPanelAware('trade')),
    registry.bind('global.killswitch', () => {
      opts.openKillSwitch()
      return true
    }),
    registry.bind('global.panel.limit-ladder', () => openPanelAware('limit-ladder')),
    registry.bind('global.panel.risk-chain', () => openPanelAware('risk-chain')),
  ]

  for (let i = 1; i <= 9; i++) {
    const idx = i - 1
    unbinds.push(registry.bind(`global.slot.${i}`, () => activateNth(idx)))
  }
  for (let slot = 1; slot <= 4; slot++) {
    unbinds.push(registry.bind(`global.desk.${slot}`, () => applyDeskSlot(slot)))
  }
  for (let slot = 5; slot <= 9; slot++) {
    unbinds.push(registry.bind(`global.preset.${slot}`, () => applyPresetSlot(slot)))
  }

  function onKeydown(event: KeyboardEvent) {
    if (event.defaultPrevented || isComposingEvent(event) || event.repeat || hasBlockingModal()) return
    if (registry.run(event, 'global')) {
      event.preventDefault()
    }
  }

  window.addEventListener('keydown', onKeydown)
  return () => {
    window.removeEventListener('keydown', onKeydown)
    for (const unbind of unbinds) unbind()
  }
}
