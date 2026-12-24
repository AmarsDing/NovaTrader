/**
 * 工作台全局热键接线（统一由 shortcut-registry 驱动，输入态与模态窗自动保护）：
 * - Alt+B / Alt+S：安全下单热键（对齐 CLAUDE.md，废除裸 B/S）；驾驶舱内聚焦买/卖执行舱，多屏打开交易面板预填；
 * - 1..5：驾驶舱内切换 5 大主航道；1..9 多屏模式下切换组内第 N 个面板；
 * - F10：打开当前标的 F10 基本面与公告抽屉（严格遵守 A 股行业肌肉记忆）；
 * - Shift+T：打开交易面板；Shift+K：Kill Switch；Shift+M：涨停梯队；Shift+R：风控链；
 * - Shift+1..4：仅多屏（dock）模式切换 G6 交易时段桌；Shift+5..9：仅多屏（dock）模式套用布局预设
 *   （驾驶舱 cockpit 模式下严格守卫放行，不误改隐藏的 DockHost）；
 * - F1：打开 G2 帮助浮层（preventDefault 拦浏览器帮助）。
 */
import type { DockviewApi } from 'dockview-core'
import { useLayoutStore } from '@/stores/layout'
import { deskByHotkey } from './desks'
import { getWorkbench } from './inject'
import { getPanel } from './panel-registry'
import {
  ensureGlobalShortcuts,
  globalShortcutRegistry,
  isEditableTarget,
  type ShortcutRegistry,
} from './shortcut-registry'

export interface HotkeyOptions {
  dock: () => DockviewApi | null
  openKillSwitch: () => void
  /** F1：打开功能卡帮助浮层（G2）。 */
  openHelp: () => void
  /** 当前工作模式（默认 dock 兼容旧调用方）。 */
  getMode?: () => 'cockpit' | 'dock'
  /** 驾驶舱模式 1..5 切换主航道。 */
  selectMissionIndex?: (index: number) => void
  /** 驾驶舱模式 Alt+B / Alt+S 聚焦内嵌买/卖执行舱，不再粗暴踢出驾驶舱。 */
  openCockpitOrder?: (side: 'buy' | 'sell') => void
  /** F10：打开当前证券 F10 基本面抽屉。 */
  openF10?: () => void
  /** 可注入自定义注册表实例（单测隔离用；默认走全站 globalShortcutRegistry）。 */
  registry?: ShortcutRegistry
}

export function isEditable(target: EventTarget | null): boolean {
  return isEditableTarget(target)
}

export function startHotkeys(opts: HotkeyOptions): () => void {
  const registry = opts.registry ?? globalShortcutRegistry
  ensureGlobalShortcuts(registry)

  const currentMode = (): 'cockpit' | 'dock' => opts.getMode?.() ?? 'dock'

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

  const unbinds: Array<() => void> = [
    registry.bind('global.help', () => {
      opts.openHelp()
      return true
    }),
    registry.bind('global.f10', () => {
      if (!opts.openF10) return false
      opts.openF10()
      return true
    }),
    registry.bind('global.order.buy', () => orderTicket('buy')),
    registry.bind('global.order.sell', () => orderTicket('sell')),
    registry.bind('global.panel.trade', () => {
      getWorkbench()?.openPanel('trade')
      return true
    }),
    registry.bind('global.killswitch', () => {
      opts.openKillSwitch()
      return true
    }),
    registry.bind('global.panel.limit-ladder', () => {
      getWorkbench()?.openPanel('limit-ladder')
      return true
    }),
    registry.bind('global.panel.risk-chain', () => {
      getWorkbench()?.openPanel('risk-chain')
      return true
    }),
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

  function hasBlockingModal(): boolean {
    return typeof document !== 'undefined' && !!document.querySelector('[aria-modal="true"]')
  }

  function onKeydown(event: KeyboardEvent) {
    if (isEditable(event.target) || hasBlockingModal()) return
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
