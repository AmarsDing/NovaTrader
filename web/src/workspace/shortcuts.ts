/**
 * 工作台热键表（输入态保护：焦点在输入框/下拉/文本域/富文本时不触发）：
 * - B / S：驾驶舱内直接聚焦买/卖执行舱；多屏模式下打开交易面板并预填买/卖；
 * - 1..5：驾驶舱内切换 5 大主航道；1..9 多屏模式下切换组内第 N 个面板；
 * - F10：打开当前标的 F10 基本面与公告抽屉（严格遵守 A 股行业肌肉记忆）；
 * - Shift+T：打开交易面板；Shift+K：Kill Switch；Shift+M：涨停梯队；Shift+R：风控链；
 * - Shift+1..4：切换 G6 交易时段桌；Shift+5..9：套用已保存的布局预设；
 * - F1：打开 G2 帮助浮层（preventDefault 拦浏览器帮助）。
 */
import { matchDeskHotkey } from './desks'
import { getWorkbench } from './inject'
import { useLayoutStore } from '@/stores/layout'
import { getPanel } from './panel-registry'
import type { DockviewApi } from 'dockview-core'

export interface HotkeyOptions {
  dock: () => DockviewApi | null
  openKillSwitch: () => void
  /** F1：打开功能卡帮助浮层（G2）。 */
  openHelp: () => void
  /** 当前工作模式（默认 dock 兼容旧调用方）。 */
  getMode?: () => 'cockpit' | 'dock'
  /** 驾驶舱模式 1..5 切换主航道。 */
  selectMissionIndex?: (index: number) => void
  /** 驾驶舱模式 B/S 聚焦内嵌买/卖执行舱，不再粗暴踢出驾驶舱。 */
  openCockpitOrder?: (side: 'buy' | 'sell') => void
  /** F10：打开当前证券 F10 基本面抽屉。 */
  openF10?: () => void
}

export function isEditable(target: EventTarget | null): boolean {
  const el = target as HTMLElement | null
  if (!el || !el.tagName) return false
  const tag = el.tagName
  if (tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT') return true
  if (el.isContentEditable) return true
  return !!el.closest?.('[contenteditable="true"]')
}

export function startHotkeys(opts: HotkeyOptions): () => void {
  function activateNth(index: number) {
    if (opts.getMode?.() === 'cockpit' && opts.selectMissionIndex) {
      if (index >= 0 && index < 5) opts.selectMissionIndex(index)
      return
    }
    const api = opts.dock()
    const group = api?.activeGroup
    const panel = group?.panels[index]
    panel?.api.setActive()
  }

  function orderTicket(side: 'buy' | 'sell') {
    if (opts.getMode?.() === 'cockpit' && opts.openCockpitOrder) {
      opts.openCockpitOrder(side)
      return
    }
    if (!getPanel('trade')) return
    getWorkbench()?.openPanel('trade', side === 'buy' ? { side: 'buy' } : { side: 'sell' })
  }

  function hasBlockingModal(): boolean {
    return typeof document !== 'undefined' && !!document.querySelector('[aria-modal="true"]')
  }

  function onKeydown(event: KeyboardEvent) {
    if (event.ctrlKey || event.metaKey || event.altKey) return
    if (isEditable(event.target) || hasBlockingModal()) return
    const key = event.key

    if (!event.shiftKey && key === 'F1') {
      event.preventDefault()
      opts.openHelp()
      return
    }
    if (!event.shiftKey && key === 'F10' && opts.openF10) {
      event.preventDefault()
      opts.openF10()
      return
    }
    if (!event.shiftKey && (key === 'b' || key === 'B')) {
      event.preventDefault()
      orderTicket('buy')
      return
    }
    if (!event.shiftKey && (key === 's' || key === 'S')) {
      event.preventDefault()
      orderTicket('sell')
      return
    }
    if (!event.shiftKey && key >= '1' && key <= '9') {
      event.preventDefault()
      activateNth(Number(key) - 1)
      return
    }
    if (event.shiftKey) {
      const desk = matchDeskHotkey(event)
      if (desk) {
        event.preventDefault()
        getWorkbench()?.applyDesk(desk.id)
        return
      }
      if (!event.ctrlKey && !event.metaKey && !event.altKey) {
        const m = /^Digit([5-9])$/.exec(event.code)
        if (m) {
          const name = useLayoutStore().presetByHotkey(Number(m[1]))
          const wb = getWorkbench()
          const snapshot = name ? useLayoutStore().presets[name] : null
          if (name && wb && snapshot) {
            event.preventDefault()
            wb.applyLayout(snapshot)
            return
          }
        }
      }
      switch (key) {
        case 'T':
          event.preventDefault()
          getWorkbench()?.openPanel('trade')
          return
        case 'K':
          event.preventDefault()
          opts.openKillSwitch()
          return
        case 'M':
          event.preventDefault()
          getWorkbench()?.openPanel('limit-ladder')
          return
        case 'R':
          event.preventDefault()
          getWorkbench()?.openPanel('risk-chain')
          return
        default:
          return
      }
    }
  }

  window.addEventListener('keydown', onKeydown)
  return () => window.removeEventListener('keydown', onKeydown)
}
