import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { useLayoutStore } from '@/stores/layout'
import { registerWorkbench, unregisterWorkbench, type WorkbenchApi } from '../inject'
import { createShortcutRegistry, globalShortcutRegistry } from '../shortcut-registry'
import { startHotkeys } from '../shortcuts'

function dispatchKey(init: KeyboardEventInit & { key: string; code?: string }, target: EventTarget = window): KeyboardEvent {
  const ev = new KeyboardEvent('keydown', { cancelable: true, bubbles: true, ...init })
  target.dispatchEvent(ev)
  return ev
}

describe('shortcuts 全局热键统一注册与安全守卫', () => {
  let stop: (() => void) | null = null

  beforeEach(() => {
    setActivePinia(createPinia())
  })

  afterEach(() => {
    stop?.()
    stop = null
    unregisterWorkbench()
    document.body.innerHTML = ''
    vi.restoreAllMocks()
  })

  it('globalShortcutRegistry 完整登记全部全局热键，使用 Alt+B / Alt+S 且不存在裸 B / S', () => {
    const specs = globalShortcutRegistry.list()
    const combos = specs.map((s) => s.combo)
    expect(combos).toContain('alt+B')
    expect(combos).toContain('alt+S')
    expect(combos).toContain('F1')
    expect(combos).toContain('F10')
    expect(combos).toContain('shift+K')
    expect(combos).toContain('shift+1')
    expect(combos).toContain('shift+9')
    expect(combos).not.toContain('B')
    expect(combos).not.toContain('S')
  })

  it('裸 B / S 绝不触发下单；Alt+B / Alt+S 安全触发买/卖（含 macOS code 兜底）', () => {
    const openCockpitOrder = vi.fn()
    const openHelp = vi.fn()
    const openKillSwitch = vi.fn()
    const openF10 = vi.fn()

    stop = startHotkeys({
      dock: () => null,
      openHelp,
      openKillSwitch,
      openF10,
      getMode: () => 'cockpit',
      openCockpitOrder,
      registry: createShortcutRegistry(),
    })

    // 裸 B / S 必须被忽略
    const bareB = dispatchKey({ key: 'b' })
    const bareS = dispatchKey({ key: 'S' })
    expect(bareB.defaultPrevented).toBe(false)
    expect(bareS.defaultPrevented).toBe(false)
    expect(openCockpitOrder).not.toHaveBeenCalled()

    // Alt+B / Alt+S 正确触发
    const altB = dispatchKey({ key: 'b', code: 'KeyB', altKey: true })
    const altS = dispatchKey({ key: 'ß', code: 'KeyS', altKey: true })
    expect(altB.defaultPrevented).toBe(true)
    expect(altS.defaultPrevented).toBe(true)
    expect(openCockpitOrder).toHaveBeenNthCalledWith(1, 'buy')
    expect(openCockpitOrder).toHaveBeenNthCalledWith(2, 'sell')

    dispatchKey({ key: 'F1' })
    dispatchKey({ key: 'F10' })
    dispatchKey({ key: 'K', shiftKey: true })
    expect(openHelp).toHaveBeenCalledTimes(1)
    expect(openF10).toHaveBeenCalledTimes(1)
    expect(openKillSwitch).toHaveBeenCalledTimes(1)
  })

  it('驾驶舱（cockpit）模式下守卫 Shift+1..9，绝不误改隐藏的 DockHost', () => {
    const applyDesk = vi.fn()
    const applyLayout = vi.fn()
    const openPanel = vi.fn()
    const selectMissionIndex = vi.fn()

    registerWorkbench({
      panels: [],
      desks: [],
      openPanel,
      captureLayout: vi.fn(),
      applyDesk,
      applyLayout,
      resetToDefault: vi.fn(),
      undoLayout: vi.fn(),
      redoLayout: vi.fn(),
      popoutPanel: vi.fn(),
      activePanelId: () => undefined,
    } as unknown as WorkbenchApi)

    const layout = useLayoutStore()
    layout.presets['我的盘中'] = { grid: {}, panels: {} }
    layout.presetHotkeys['5'] = '我的盘中'

    let mode: 'cockpit' | 'dock' = 'cockpit'
    stop = startHotkeys({
      dock: () => null,
      openHelp: vi.fn(),
      openKillSwitch: vi.fn(),
      getMode: () => mode,
      selectMissionIndex,
      registry: createShortcutRegistry(),
    })

    // cockpit 模式下：1..5 切换航道，Shift+1..9 必须静默放行
    dispatchKey({ key: '2' })
    expect(selectMissionIndex).toHaveBeenCalledWith(1)

    const evDeskCockpit = dispatchKey({ key: '!', code: 'Digit1', shiftKey: true })
    const evPresetCockpit = dispatchKey({ key: '%', code: 'Digit5', shiftKey: true })
    expect(evDeskCockpit.defaultPrevented).toBe(false)
    expect(evPresetCockpit.defaultPrevented).toBe(false)
    expect(applyDesk).not.toHaveBeenCalled()
    expect(applyLayout).not.toHaveBeenCalled()

    // 切到 dock 模式后：Shift+1 切时段桌，Shift+5 套用预设
    mode = 'dock'
    const evDeskDock = dispatchKey({ key: '!', code: 'Digit1', shiftKey: true })
    const evPresetDock = dispatchKey({ key: '%', code: 'Digit5', shiftKey: true })
    expect(evDeskDock.defaultPrevented).toBe(true)
    expect(evPresetDock.defaultPrevented).toBe(true)
    expect(applyDesk).toHaveBeenCalledWith('preopen')
    expect(applyLayout).toHaveBeenCalledTimes(1)
  })

  it('输入框焦点与模态窗（aria-modal="true"）期间不触发全局热键', () => {
    const openKillSwitch = vi.fn()
    stop = startHotkeys({
      dock: () => null,
      openHelp: vi.fn(),
      openKillSwitch,
      registry: createShortcutRegistry(),
    })

    const input = document.createElement('input')
    document.body.appendChild(input)
    dispatchKey({ key: 'K', shiftKey: true }, input)
    expect(openKillSwitch).not.toHaveBeenCalled()

    const dialog = document.createElement('div')
    dialog.setAttribute('aria-modal', 'true')
    document.body.appendChild(dialog)
    dispatchKey({ key: 'K', shiftKey: true })
    expect(openKillSwitch).not.toHaveBeenCalled()
  })
})
