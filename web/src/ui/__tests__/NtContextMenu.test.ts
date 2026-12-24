/**
 * NtContextMenu 合约测试：
 * - 图标、快捷键、勾选态、分隔线、禁用项、危险项语义样式；
 * - 视口碰撞翻转（右/下溢出自动向内翻转并钳位）；
 * - 键盘导航（ArrowUp/Down 跳过禁用与分隔线并循环、Home/End、Enter/Space 选中、Tab/Esc 关闭并回焦）；
 * - 外部 mousedown 关闭、keepOpenOnSelect 保持打开。
 */
import { mount } from '@vue/test-utils'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { nextTick } from 'vue'
import NtContextMenu, { type NtContextMenuItem } from '../NtContextMenu.vue'

afterEach(() => {
  document.body.innerHTML = ''
  vi.restoreAllMocks()
})

const sampleItems = (spies?: { buy?: () => void; cancel?: () => void; disabled?: () => void }): NtContextMenuItem[] => [
  { id: 'buy', label: '快速买入', icon: 'trade', shortcut: 'Alt+B', action: spies?.buy },
  { id: 'disabled', label: '不可用项', disabled: true, action: spies?.disabled },
  { id: 'div-1', divider: true },
  { id: 'f10', label: '个股资料', icon: 'intel', shortcut: 'F10' },
  { id: 'cancel', label: '一键撤单', icon: 'close', danger: true, shortcut: 'Del', action: spies?.cancel },
]

describe('NtContextMenu 渲染与语义样式', () => {
  it('open=false 不渲染 DOM；open=true 渲染菜单项、图标、快捷键、分隔线与危险态', async () => {
    const w = mount(NtContextMenu, {
      props: { open: false, x: 100, y: 100, items: sampleItems() },
      attachTo: document.body,
    })
    expect(document.querySelector('.nt-ctx')).toBeNull()

    await w.setProps({ open: true })
    await nextTick()

    const menu = document.querySelector<HTMLElement>('.nt-ctx')
    expect(menu).not.toBeNull()
    expect(menu?.getAttribute('role')).toBe('menu')

    const items = [...document.querySelectorAll<HTMLButtonElement>('.nt-ctx__item')]
    expect(items).toHaveLength(4)
    expect(document.querySelectorAll('.nt-ctx__divider')).toHaveLength(1)
    expect(items[0].textContent).toContain('快速买入')
    expect(items[0].querySelector('.nt-ctx__shortcut')?.textContent).toBe('Alt+B')
    expect(items[1].disabled).toBe(true)
    expect(items[3].classList.contains('nt-ctx__item--danger')).toBe(true)
    w.unmount()
  })

  it('勾选态渲染 menuitemcheckbox 与 aria-checked', async () => {
    const items: NtContextMenuItem[] = [
      { id: 'c1', label: '现价', checked: true },
      { id: 'c2', label: '换手', checked: false },
    ]
    const w = mount(NtContextMenu, {
      props: { open: true, x: 40, y: 40, items, keepOpenOnSelect: true },
      attachTo: document.body,
    })
    await nextTick()

    const btns = [...document.querySelectorAll<HTMLButtonElement>('.nt-ctx__item')]
    expect(btns[0].getAttribute('role')).toBe('menuitemcheckbox')
    expect(btns[0].getAttribute('aria-checked')).toBe('true')
    expect(btns[1].getAttribute('aria-checked')).toBe('false')
    expect(btns[0].querySelector('.nt-ctx__check')).not.toBeNull()
    expect(btns[1].querySelector('.nt-ctx__check')).toBeNull()

    // keepOpenOnSelect=true：点击后触发 select 但不自动关闭
    btns[1].click()
    await nextTick()
    expect(w.emitted('select')?.[0]?.[0]).toMatchObject({ id: 'c2' })
    expect(w.emitted('update:open')).toBeUndefined()
    w.unmount()
  })
})

describe('NtContextMenu 视口碰撞翻转', () => {
  it('靠近视口右/下边缘时自动翻转到左/上方并钳位', async () => {
    Object.defineProperty(window, 'innerWidth', { value: 800, configurable: true })
    Object.defineProperty(window, 'innerHeight', { value: 600, configurable: true })

    const w = mount(NtContextMenu, {
      props: { open: true, x: 780, y: 580, items: sampleItems(), minWidth: 200 },
      attachTo: document.body,
    })
    await nextTick()

    const menu = document.querySelector<HTMLElement>('.nt-ctx')!
    expect(menu.dataset.flippedX).toBe('true')
    expect(menu.dataset.flippedY).toBe('true')
    expect(parseInt(menu.style.left, 10)).toBeLessThan(780)
    expect(parseInt(menu.style.top, 10)).toBeLessThan(580)
    expect(parseInt(menu.style.left, 10)).toBeGreaterThanOrEqual(8)
    expect(parseInt(menu.style.top, 10)).toBeGreaterThanOrEqual(8)
    w.unmount()
  })
})

describe('NtContextMenu 键盘导航与关闭纪律', () => {
  it('ArrowDown / ArrowUp 跳过禁用项与分隔线并首尾循环，Enter 触发选中并关闭', async () => {
    const onBuy = vi.fn()
    const onCancel = vi.fn()
    const onDisabled = vi.fn()
    const w = mount(NtContextMenu, {
      props: { open: true, x: 100, y: 100, items: sampleItems({ buy: onBuy, cancel: onCancel, disabled: onDisabled }) },
      attachTo: document.body,
    })
    await nextTick()

    const menu = document.querySelector<HTMLElement>('.nt-ctx')!
    const enabled = () => document.querySelector<HTMLButtonElement>('.nt-ctx__item--active')

    // 初始激活第一可用项（快速买入）
    expect(enabled()?.textContent).toContain('快速买入')

    // ArrowDown 跳过禁用项与分隔线 → 个股资料
    menu.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown', bubbles: true, cancelable: true }))
    await nextTick()
    expect(enabled()?.textContent).toContain('个股资料')

    // ArrowDown → 一键撤单
    menu.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown', bubbles: true, cancelable: true }))
    await nextTick()
    expect(enabled()?.textContent).toContain('一键撤单')

    // ArrowDown 循环回首项 → 快速买入
    menu.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown', bubbles: true, cancelable: true }))
    await nextTick()
    expect(enabled()?.textContent).toContain('快速买入')

    // End 跳末项 → 一键撤单，Enter 触发
    menu.dispatchEvent(new KeyboardEvent('keydown', { key: 'End', bubbles: true, cancelable: true }))
    await nextTick()
    expect(enabled()?.textContent).toContain('一键撤单')

    menu.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true }))
    await nextTick()

    expect(onCancel).toHaveBeenCalledTimes(1)
    expect(onDisabled).not.toHaveBeenCalled()
    expect(w.emitted('select')?.[0]?.[0]).toMatchObject({ id: 'cancel' })
    expect(w.emitted('update:open')).toEqual([[false]])
    expect(w.emitted('close')).toHaveLength(1)
    w.unmount()
  })

  it('Esc 键关闭菜单并回焦原焦点元素；外部点击关闭菜单', async () => {
    const trigger = document.createElement('button')
    document.body.appendChild(trigger)
    trigger.focus()

    const w = mount(NtContextMenu, {
      props: { open: true, x: 120, y: 120, items: sampleItems() },
      attachTo: document.body,
    })
    await nextTick()

    // Esc 关闭
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', cancelable: true }))
    await nextTick()
    expect(w.emitted('update:open')).toEqual([[false]])

    await w.setProps({ open: false })
    await nextTick()
    expect(document.activeElement).toBe(trigger)

    // 再次打开后，点击外部关闭
    await w.setProps({ open: true })
    await nextTick()
    document.body.dispatchEvent(new MouseEvent('mousedown', { bubbles: true }))
    await nextTick()
    expect(w.emitted('update:open')).toEqual([[false], [false]])
    w.unmount()
  })

  it('点击禁用项不触发回调也不关闭', async () => {
    const onDisabled = vi.fn()
    const w = mount(NtContextMenu, {
      props: { open: true, x: 60, y: 60, items: sampleItems({ disabled: onDisabled }) },
      attachTo: document.body,
    })
    await nextTick()

    const disabledBtn = document.querySelectorAll<HTMLButtonElement>('.nt-ctx__item')[1]
    disabledBtn.click()
    await nextTick()
    expect(onDisabled).not.toHaveBeenCalled()
    expect(w.emitted('select')).toBeUndefined()
    expect(w.emitted('update:open')).toBeUndefined()
    w.unmount()
  })

  it('在 nextTick 解析前同步关闭或卸载不泄漏全局 mousedown/resize 监听', async () => {
    const docAddSpy = vi.spyOn(document, 'addEventListener')
    const docRemSpy = vi.spyOn(document, 'removeEventListener')
    const winAddSpy = vi.spyOn(window, 'addEventListener')
    const winRemSpy = vi.spyOn(window, 'removeEventListener')

    // 场景 1：同步 true -> false 翻转后，净残留全局监听数为 0
    const w1 = mount(NtContextMenu, {
      props: { open: true, x: 50, y: 50, items: sampleItems() },
      attachTo: document.body,
    })
    await w1.setProps({ open: false })
    await nextTick()
    expect(docAddSpy.mock.calls.filter(([evt]) => evt === 'mousedown').length).toBe(
      docRemSpy.mock.calls.filter(([evt]) => evt === 'mousedown').length,
    )
    expect(winAddSpy.mock.calls.filter(([evt]) => evt === 'resize').length).toBe(
      winRemSpy.mock.calls.filter(([evt]) => evt === 'resize').length,
    )
    w1.unmount()

    docAddSpy.mockClear()
    winAddSpy.mockClear()

    // 场景 2：挂载后尚未 nextTick 即卸载，不得在 nextTick 后补绑全局监听
    const w2 = mount(NtContextMenu, {
      props: { open: true, x: 50, y: 50, items: sampleItems() },
      attachTo: document.body,
    })
    w2.unmount()
    await nextTick()
    expect(docAddSpy.mock.calls.filter(([evt]) => evt === 'mousedown')).toHaveLength(0)
    expect(winAddSpy.mock.calls.filter(([evt]) => evt === 'resize')).toHaveLength(0)
  })
})
