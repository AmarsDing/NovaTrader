import { createPinia, setActivePinia } from 'pinia'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { effectScope, nextTick } from 'vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { useAccountStore } from '@/stores/account'
import { useF10Store } from '@/stores/f10'
import { useLayoutStore } from '@/stores/layout'
import { useNotifyStore } from '@/stores/notify'
import { useRiskStore } from '@/stores/risk'
import { useSecurityStore } from '@/stores/security'
import { useSignalsStore } from '@/stores/signals'
import { useSymbolStore } from '@/stores/symbol'
import NtContextMenu, { type NtContextMenuItem } from '@/ui/NtContextMenu.vue'
import NtModal from '@/ui/NtModal.vue'
import NtTooltip from '@/ui/NtTooltip.vue'
import { hasBlockingModal as hasOverlayBlockingModal, hasOpenOverlay, useOverlay } from '@/ui/useOverlay'
import { link } from '@/ws/hub'
import AlertCenter from './AlertCenter.vue'
import CommandBar from './CommandBar.vue'
import CommandPalette from './CommandPalette.vue'
import { registerWorkbench, unregisterWorkbench, type WorkbenchApi } from './inject'
import {
  createShortcutRegistry,
  ensureGlobalShortcuts,
  GLOBAL_SHORTCUT_SPECS,
  ShortcutConflictError,
} from './shortcut-registry'
import { startHotkeys } from './shortcuts'
import StatusBar from './StatusBar.vue'

vi.mock('vue-router', () => ({ useRouter: () => ({ push: vi.fn() }) }))
const wrappers: VueWrapper[] = []

beforeEach(() => {
  vi.useFakeTimers()
  setActivePinia(createPinia())
  unregisterWorkbench()
  Object.assign(link, { health: 'unknown', ws: 'idle', sync: 'idle', lastAt: null, error: '' })
  vi.spyOn(useSignalsStore(), 'refresh').mockResolvedValue(false)
  vi.spyOn(useNotifyStore(), 'start').mockImplementation(() => {})
})

afterEach(() => {
  wrappers.splice(0).forEach((wrapper) => wrapper.unmount())
  unregisterWorkbench()
  vi.restoreAllMocks()
  vi.useRealTimers()
})

function makeMockWorkbench(overrides: Partial<WorkbenchApi> = {}): WorkbenchApi {
  return {
    openPanel: vi.fn(),
    captureLayout: vi.fn(() => ({})),
    applyLayout: vi.fn(),
    resetToDefault: vi.fn(),
    applyDesk: vi.fn(() => true),
    undoLayout: vi.fn(() => true),
    redoLayout: vi.fn(() => true),
    popoutPanel: vi.fn(),
    activePanelId: vi.fn(() => undefined),
    panels: [],
    desks: [],
    ...overrides,
  }
}

function dispatchEsc(): KeyboardEvent {
  const ev = new KeyboardEvent('keydown', { key: 'Escape', cancelable: true, bubbles: true })
  window.dispatchEvent(ev)
  return ev
}

it('专家布局改名、删除和导入即时更新反馈，菜单仍可重置默认布局', async () => {
  const wb = makeMockWorkbench()
  registerWorkbench(wb)
  const wrapper = mount(CommandBar, {
    props: { workspaceMode: 'dock' },
    global: { stubs: { KillSwitchBar: true, NovaStatusPulse: true } },
  })
  wrappers.push(wrapper)
  await wrapper.get('.preset-wrap button').trigger('click')
  await wrapper.get('.preset-menu__save input').setValue('测试桌')
  await wrapper.get('.preset-menu__savebtn').trigger('click')
  expect(wrapper.get('.preset-menu__hint').text()).toBe('已保存「测试桌」')
  await wrapper.get('[aria-label="重命名"]').trigger('click')
  const rename = wrapper.get('.preset-menu__row input')
  await rename.setValue('改名桌')
  await rename.trigger('keydown.enter')
  expect(wrapper.get('.preset-menu__hint').text()).toBe('已改名为「改名桌」')
  await wrapper.get('[aria-label="删除预设"]').trigger('click')
  expect(wrapper.get('.preset-menu__hint').text()).toBe('已删除「改名桌」')
  const upload = wrapper.get('input[type="file"]')
  const file = { text: vi.fn().mockResolvedValueOnce('{"改名桌":{}}').mockResolvedValueOnce('{') }
  Object.defineProperty(upload.element, 'files', { value: [file] })
  await upload.trigger('change')
  await flushPromises()
  expect(wrapper.get('.preset-menu__hint').text()).toBe('已导入 1 个模板')
  await upload.trigger('change')
  await flushPromises()
  expect(wrapper.get('.preset-menu__hint').text()).toBe('导入失败')
  await wrapper.get('.preset-menu__foot button').trigger('click')
  expect(wb.resetToDefault).toHaveBeenCalledOnce()
})

it('账户读取失败不显示旧权益/盈亏，待执行信号未同步不显示假零', async () => {
  const account = useAccountStore()
  account.equity = 100000
  account.unrealized = 1000
  account.accountOk = false
  const wrapper = mount(CommandBar, { global: { stubs: { KillSwitchBar: true, NovaStatusPulse: true } } })
  wrappers.push(wrapper)
  expect(wrapper.findAll('.metric .value').map((item) => item.text())).toEqual(['—', '—', '—'])
  expect(wrapper.text()).toContain('待核对')
  expect(wrapper.text()).toContain('待同步')
  account.accountOk = true
  account.checkedAt = Date.now()
  await nextTick()
  expect(wrapper.text()).toContain('非实时')
  expect(wrapper.find('.metric.up').exists()).toBe(false)
  Object.assign(link, { health: 'ok', ws: 'open', sync: 'ready' })
  useSignalsStore().ready = true
  await nextTick()
  expect(wrapper.text()).toContain('已核对')
  expect(wrapper.findAll('.metric .value')[2].text()).toBe('0')
})

it('连接成功但未同步不显示实时或Kill Switch未触发，失败原因可见', async () => {
  const risk = useRiskStore()
  risk.mode = 'L1'
  risk.ready = false
  const wrapper = mount(StatusBar)
  wrappers.push(wrapper)
  // 链路五态册（§7.1）无「待检测」键：health unknown 归 off 档，文案取册词「关闭」（禁自封散值）。
  expect(wrapper.text()).toContain('关闭')
  expect(wrapper.text()).toContain('急停 状态待核对')
  expect(wrapper.text()).not.toContain('急停 未触发')
  Object.assign(link, { health: 'ok', ws: 'open', sync: 'syncing' })
  await nextTick()
  expect(wrapper.text()).toContain('权威状态同步中')
  expect(wrapper.text()).toContain('不是实时')
  Object.assign(link, { sync: 'required', error: '恢复 position 失败：账户响应未核对' })
  await nextTick()
  const wsCell = wrapper.get('.cell--ws')
  expect(wsCell.attributes('role')).toBe('status')
  expect(wsCell.text()).toContain('推送通道')
  expect(wsCell.text()).toContain('账户响应未核对')
  expect(wrapper.find('.recovery-error').exists()).toBe(false)
  expect(wrapper.get('[role="status"]').text()).toContain('账户响应未核对')
  expect(wrapper.text()).toContain('待恢复')
  Object.assign(link, { sync: 'ready', error: '' })
  risk.ready = true
  useAccountStore().accountOk = true
  await nextTick()
  expect(wrapper.text()).toContain('数据实时')
  expect(wrapper.text()).toContain('账户已核对')
  expect(wrapper.text()).toContain('模式 L1')
  expect(wrapper.text()).toContain('急停 未触发')
})

it('StatusBar 离线时只在链路/同步主簇保留告警黄，下游账户/风控单元静默降噪且急停仍高亮危险色', async () => {
  const risk = useRiskStore()
  risk.mode = 'L1'
  risk.ready = false
  risk.killActive = false
  Object.assign(link, { health: 'down', ws: 'closed', sync: 'required', error: '通道中断' })
  const wrapper = mount(StatusBar)
  wrappers.push(wrapper)

  expect(wrapper.findAll('.cluster').length).toBeGreaterThanOrEqual(3)
  expect(wrapper.get('.cluster--link').findAll('.pending').length).toBe(2)
  expect(wrapper.get('.cluster--risk').findAll('.pending').length).toBe(0)
  expect(wrapper.get('.cluster--risk').findAll('.muted').length).toBeGreaterThanOrEqual(3)

  risk.killActive = true
  await nextTick()
  expect(wrapper.get('.cluster--risk').find('.warn').text()).toContain('急停')
})

describe('W3-T2 回归锁定：统一 LIFO useOverlay() Esc 栈（模态 / 菜单 / 浮层提示 / L4 AlertCenter）', () => {
  it('NtModal → NtContextMenu → NtTooltip 三层叠放按 LIFO 顺序逐层消费 Esc，zIndex 严格递增', async () => {
    const modal = mount(NtModal, {
      attachTo: document.body,
      props: { open: true, title: '外层模态' },
      global: { stubs: { Teleport: true } },
    })
    wrappers.push(modal)
    await nextTick()

    const menuItems: NtContextMenuItem[] = [
      { id: 'f10', label: '打开 F10' },
      { id: 'buy', label: '预填买单' },
    ]
    const menu = mount(NtContextMenu, {
      attachTo: document.body,
      props: { open: true, x: 100, y: 100, items: menuItems },
      global: { stubs: { Teleport: true } },
    })
    wrappers.push(menu)
    await nextTick()

    const tip = mount(NtTooltip, {
      attachTo: document.body,
      props: { text: '字段口径说明', delay: 0 },
      slots: { default: '<button type="button" class="tip-trigger">?</button>' },
      global: { stubs: { Teleport: true } },
    })
    wrappers.push(tip)
    await tip.find('.nt-tip').trigger('mouseenter')
    await nextTick()

    expect(tip.find('[role="tooltip"]').exists()).toBe(true)
    const modalZ = Number((modal.find('.nt-modal').element as HTMLElement).style.zIndex)
    const menuZ = Number((menu.find('.nt-ctx').element as HTMLElement).style.zIndex)
    const tipZ = Number((tip.find('[role="tooltip"]').element as HTMLElement).style.zIndex)
    expect(modalZ).toBeGreaterThanOrEqual(90)
    expect(menuZ).toBeGreaterThan(modalZ)
    expect(tipZ).toBeGreaterThan(menuZ)

    // 第 1 次 Esc：仅关闭栈顶 NtTooltip，菜单与模态均保持打开
    const esc1 = dispatchEsc()
    await nextTick()
    expect(esc1.defaultPrevented).toBe(true)
    expect(tip.find('[role="tooltip"]').exists()).toBe(false)
    expect(menu.emitted('update:open')).toBeUndefined()
    expect(modal.emitted('update:open')).toBeUndefined()

    // 第 2 次 Esc：仅关闭栈顶 NtContextMenu，外层模态保持打开
    const esc2 = dispatchEsc()
    await nextTick()
    expect(esc2.defaultPrevented).toBe(true)
    expect(menu.emitted('update:open')?.[0]).toEqual([false])
    expect(modal.emitted('update:open')).toBeUndefined()
    await menu.setProps({ open: false })
    await nextTick()

    // 第 3 次 Esc：关闭最底层 NtModal
    const esc3 = dispatchEsc()
    await nextTick()
    expect(esc3.defaultPrevented).toBe(true)
    expect(modal.emitted('update:open')?.[0]).toEqual([false])
    await modal.setProps({ open: false })
    await nextTick()
    expect(hasOpenOverlay()).toBe(false)
  })

  it('L4 AlertCenter KillSwitch 与 closable=false 模态消费 Esc 不关闭自身，且绝不穿透关闭下层弹层', async () => {
    const outerEsc = vi.fn()
    const scope = effectScope()
    const outer = scope.run(() => useOverlay(outerEsc))!
    outer.open()
    expect(hasOpenOverlay()).toBe(true)

    // 1. closable=false 的强确认 NtModal：消费 Esc，不发射关闭、不穿透至 outer
    const lockedModal = mount(NtModal, {
      attachTo: document.body,
      props: { open: true, title: '不可跳过确认', closable: false },
      global: { stubs: { Teleport: true } },
    })
    wrappers.push(lockedModal)
    await nextTick()
    expect(hasOverlayBlockingModal()).toBe(true)

    const evLocked = dispatchEsc()
    await nextTick()
    expect(evLocked.defaultPrevented).toBe(true)
    expect(lockedModal.emitted('update:open')).toBeUndefined()
    expect(outerEsc).not.toHaveBeenCalled()
    await lockedModal.setProps({ open: false })
    await nextTick()

    // 2. L4 AlertCenter KillSwitch 激活叠在 outer 之上：按 Esc 锁存且显示提示，不穿透 outer
    const risk = useRiskStore()
    risk.killActive = true
    risk.killReason = '熔断锁存'
    const ac = mount(AlertCenter, {
      attachTo: document.body,
      props: { workspaceMode: 'cockpit' },
      global: { stubs: { Teleport: true } },
    })
    wrappers.push(ac)
    await nextTick()
    expect(ac.find('[role="alertdialog"]').exists()).toBe(true)

    const evKill = dispatchEsc()
    await nextTick()
    expect(evKill.defaultPrevented).toBe(true)
    expect(ac.find('[role="alertdialog"]').exists()).toBe(true)
    expect(ac.text()).toContain('Kill Switch 锁定期间不可按 Esc 静默跳过')
    expect(outerEsc).not.toHaveBeenCalled()

    // 显式点击确认后，未复位 Kill Switch 持久警示条 .ac-banner 常驻
    await ac.find('.ac-ack').trigger('click')
    await nextTick()
    expect(ac.find('[role="alertdialog"]').exists()).toBe(false)
    expect(ac.find('.ac-banner').exists()).toBe(true)
    expect(ac.find('.ac-banner').text()).toContain('KILL SWITCH 未复位')

    // 再按 Esc 才回落到外层 outer，且同 handle 重开不膨胀 zIndex、scope 销毁自动出栈
    const zBefore = outer.zIndex.value
    outer.open()
    expect(outer.zIndex.value).toBe(zBefore)
    dispatchEsc()
    expect(outerEsc).toHaveBeenCalledTimes(1)
    scope.stop()
    expect(hasOpenOverlay()).toBe(false)
  })
})

describe('W3-T2 回归锁定：Alt+B / Alt+S 单主人热键与驾驶舱模式收敛（0 意外 Dock 踢出）', () => {
  it('GLOBAL_SHORTCUT_SPECS 严守单主人 Alt+B/Alt+S，彻底废除裸 B/S，重复登记抛 ShortcutConflictError', () => {
    const altBSpecs = GLOBAL_SHORTCUT_SPECS.filter((s) => s.combo.toLowerCase() === 'alt+b')
    const altSSpecs = GLOBAL_SHORTCUT_SPECS.filter((s) => s.combo.toLowerCase() === 'alt+s')
    expect(altBSpecs).toHaveLength(1)
    expect(altBSpecs[0]!.id).toBe('global.order.buy')
    expect(altSSpecs).toHaveLength(1)
    expect(altSSpecs[0]!.id).toBe('global.order.sell')

    // 禁止任何裸 B / S 登记
    expect(GLOBAL_SHORTCUT_SPECS.some((s) => s.combo.toUpperCase() === 'B' || s.combo.toUpperCase() === 'S')).toBe(false)

    // 单主人冲突检测：同 scope 重复登记 Alt+B / Alt+S 立刻抛 ShortcutConflictError
    const reg = createShortcutRegistry()
    ensureGlobalShortcuts(reg)
    expect(() =>
      reg.register({ id: 'rogue.buy', combo: 'alt+b', desc: '非法重复绑定', scope: 'global' }),
    ).toThrow(ShortcutConflictError)
    expect(() =>
      reg.register({ id: 'rogue.sell', combo: 'ALT+S', desc: '非法重复绑定', scope: 'global' }),
    ).toThrow(ShortcutConflictError)
  })

  it('startHotkeys 在驾驶舱模式下：Alt+B/S 仅聚焦内嵌执行舱、1..5 切航道、Shift+1..9/Ctrl+Z 禁动 Dock（0 踢出）', () => {
    const wb = makeMockWorkbench()
    registerWorkbench(wb)
    const layout = useLayoutStore()
    layout.savePreset('custom', { grid: {} })

    const selectMissionIndex = vi.fn()
    const openCockpitOrder = vi.fn()
    const openPanelAware = vi.fn()
    const undoLayout = vi.fn(() => true)
    const redoLayout = vi.fn(() => true)
    const reg = createShortcutRegistry()

    const stop = startHotkeys({
      dock: () => null,
      openKillSwitch: vi.fn(),
      openHelp: vi.fn(),
      openPalette: vi.fn(),
      getMode: () => 'cockpit',
      selectMissionIndex,
      openCockpitOrder,
      openPanel: openPanelAware,
      undoLayout,
      redoLayout,
      registry: reg,
    })

    try {
      // 1. 裸 B / S 不触发下单
      window.dispatchEvent(new KeyboardEvent('keydown', { key: 'b', cancelable: true }))
      window.dispatchEvent(new KeyboardEvent('keydown', { key: 's', cancelable: true }))
      expect(openCockpitOrder).not.toHaveBeenCalled()
      expect(wb.openPanel).not.toHaveBeenCalled()

      // 2. Alt+B / Alt+S 严格走 openCockpitOrder，0 次 Dock openPanel 调用
      const evBuy = new KeyboardEvent('keydown', { key: 'b', altKey: true, cancelable: true })
      window.dispatchEvent(evBuy)
      expect(evBuy.defaultPrevented).toBe(true)
      expect(openCockpitOrder).toHaveBeenNthCalledWith(1, 'buy')

      const evSell = new KeyboardEvent('keydown', { key: 's', altKey: true, cancelable: true })
      window.dispatchEvent(evSell)
      expect(evSell.defaultPrevented).toBe(true)
      expect(openCockpitOrder).toHaveBeenNthCalledWith(2, 'sell')
      expect(wb.openPanel).not.toHaveBeenCalled()

      // 3. 输入框内按 Alt+B、IME 组字、repeat 及 aria-modal 阻塞期间全部守卫放行
      const input = document.createElement('input')
      document.body.appendChild(input)
      input.dispatchEvent(new KeyboardEvent('keydown', { key: 'b', altKey: true, bubbles: true, cancelable: true }))
      window.dispatchEvent(new KeyboardEvent('keydown', { key: 'b', altKey: true, repeat: true, cancelable: true }))
      window.dispatchEvent(new KeyboardEvent('keydown', { key: 'b', altKey: true, isComposing: true, cancelable: true }))
      expect(openCockpitOrder).toHaveBeenCalledTimes(2)
      input.remove()

      const modalGate = document.createElement('div')
      modalGate.setAttribute('aria-modal', 'true')
      document.body.appendChild(modalGate)
      window.dispatchEvent(new KeyboardEvent('keydown', { key: 's', altKey: true, cancelable: true }))
      expect(openCockpitOrder).toHaveBeenCalledTimes(2)
      modalGate.remove()

      // 4. 驾驶舱 1..5 切航道；Shift+1..9（桌面包/预设）与 Ctrl+Z/Y（布局历史）不触发隐藏 Dock
      window.dispatchEvent(new KeyboardEvent('keydown', { key: '3', cancelable: true }))
      expect(selectMissionIndex).toHaveBeenCalledWith(2)

      window.dispatchEvent(new KeyboardEvent('keydown', { key: '1', code: 'Digit1', shiftKey: true, cancelable: true }))
      window.dispatchEvent(new KeyboardEvent('keydown', { key: '5', code: 'Digit5', shiftKey: true, cancelable: true }))
      window.dispatchEvent(new KeyboardEvent('keydown', { key: 'z', ctrlKey: true, cancelable: true }))
      window.dispatchEvent(new KeyboardEvent('keydown', { key: 'y', ctrlKey: true, cancelable: true }))
      expect(wb.applyDesk).not.toHaveBeenCalled()
      expect(wb.applyLayout).not.toHaveBeenCalled()
      expect(undoLayout).not.toHaveBeenCalled()
      expect(redoLayout).not.toHaveBeenCalled()
      expect(wb.openPanel).not.toHaveBeenCalled()

      // 5. Shift+T / Shift+M / Shift+R 经由模式感知 openPanel 路由，不直接调用 wb.openPanel 踢去 Dock
      window.dispatchEvent(new KeyboardEvent('keydown', { key: 'T', shiftKey: true, cancelable: true }))
      window.dispatchEvent(new KeyboardEvent('keydown', { key: 'M', shiftKey: true, cancelable: true }))
      window.dispatchEvent(new KeyboardEvent('keydown', { key: 'R', shiftKey: true, cancelable: true }))
      expect(openPanelAware.mock.calls.map((c) => c[0])).toEqual(['trade', 'limit-ladder', 'risk-chain'])
      expect(wb.openPanel).not.toHaveBeenCalled()
    } finally {
      stop()
    }
  })

  it('CommandPalette 与 AlertCenter 在驾驶舱模式下执行标的直达 / F10 / BUY 预填 / 告警详情均保持 0 次 Dock 踢出', async () => {
    const wb = makeMockWorkbench()
    registerWorkbench(wb)
    useSecurityStore().put([{ code: '600519.SH', name: '贵州茅台', market: 'SH', industry: '白酒' }])

    // 1. CommandPalette 独立挂载（workspaceMode='cockpit'）：执行 BUY 600519 100 / 600519 F10 / gzmt GP
    const cp = mount(CommandPalette, {
      attachTo: document.body,
      props: { workspaceMode: 'cockpit', missionTab: 'command' },
      global: { stubs: { Teleport: true } },
    })
    wrappers.push(cp)

    const cockpitOrderSpy = vi.fn()
    const prefillSpy = vi.fn()
    window.addEventListener('nt:cockpit-order', cockpitOrderSpy)
    window.addEventListener('nt:prefill-order-trial', prefillSpy)

    try {
      ;(cp.vm as unknown as { open: (mode?: 'panel' | 'command') => void }).open('panel')
      await nextTick()
      const input = cp.find('input.input')
      await input.setValue('BUY 600519 100')
      await nextTick()
      await input.trigger('keydown', { key: 'Enter' })
      await flushPromises()

      expect(cockpitOrderSpy).toHaveBeenCalledTimes(1)
      expect((cockpitOrderSpy.mock.calls[0]![0] as CustomEvent).detail).toMatchObject({
        side: 'buy',
        symbol: '600519.SH',
        qty: 100,
        autoExecute: false,
      })
      expect(prefillSpy).toHaveBeenCalledTimes(1)
      expect((prefillSpy.mock.calls[0]![0] as CustomEvent).detail).toMatchObject({
        side: 'buy',
        symbol: '600519.SH',
        qty: 100,
        autoExecute: false,
      })

      // 600519 F10 打开 F10 抽屉而非踢出 Dock
      ;(cp.vm as unknown as { open: (mode?: 'panel' | 'command') => void }).open('panel')
      await nextTick()
      await cp.find('input.input').setValue('600519 F10')
      await nextTick()
      await cp.find('input.input').trigger('keydown', { key: 'Enter' })
      await flushPromises()
      expect(useF10Store().open).toBe(true)
      expect(useF10Store().code).toBe('600519.SH')

      // gzmt GP 在 cockpit 模式仅更新当前标的，绝不调 wb.openPanel 踢去 Dock
      ;(cp.vm as unknown as { open: (mode?: 'panel' | 'command') => void }).open('panel')
      await nextTick()
      await cp.find('input.input').setValue('gzmt GP')
      await nextTick()
      await cp.find('input.input').trigger('keydown', { key: 'Enter' })
      await flushPromises()
      expect(useSymbolStore().code).toBe('600519.SH')
      expect(wb.openPanel).not.toHaveBeenCalled()
    } finally {
      window.removeEventListener('nt:cockpit-order', cockpitOrderSpy)
      window.removeEventListener('nt:prefill-order-trial', prefillSpy)
    }

    // 2. AlertCenter 点击「去看详情」发射 navigate-detail，不直接踢出到 Dock
    const onNavigateDetail = vi.fn()
    const ac = mount(AlertCenter, {
      attachTo: document.body,
      props: {
        workspaceMode: 'cockpit',
        extra: null,
        onNavigateDetail,
      },
      global: { stubs: { Teleport: true } },
    })
    wrappers.push(ac)
    await ac.setProps({
      extra: {
        id: 'brk-1',
        kind: 'breaker',
        source: 'risk',
        title: '熔断已锁存',
        body: '触发熔断',
        at: '2026-12-24T10:00:00Z',
      },
    })
    await nextTick()
    const detailBtn = ac.findAll('button').find((b) => b.text().trim() === '去看详情')
    expect(detailBtn).toBeTruthy()
    await detailBtn!.trigger('click')
    await nextTick()
    expect(onNavigateDetail).toHaveBeenCalledWith({ kind: 'breaker', panelId: 'risk-chain' })
    expect(wb.openPanel).not.toHaveBeenCalled()
  })
})
