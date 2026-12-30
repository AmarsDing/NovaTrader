import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { useLayoutStore } from '@/stores/layout'
import DockHost from '../DockHost.vue'
import { getWorkbench } from '../inject'
import { resetHistory } from '../layout-history'

/* 面板内容与本用例无关，换成空壳，避免触网 */
vi.mock('../vue-renderer', () => ({
  createVueRenderers: () => {
    const make = () => ({ element: document.createElement('div'), init() {}, dispose() {} })
    return { createComponent: make, createTabComponent: make, createWatermarkComponent: make }
  },
}))

beforeEach(() => {
  resetHistory()
  localStorage.clear()
  setActivePinia(createPinia())
  vi.stubGlobal('ResizeObserver', class { observe() {} unobserve() {} disconnect() {} })
})
afterEach(() => vi.unstubAllGlobals())

it('模板与重置清除时段高亮，撤销重做同步还原时段', async () => {
  const wrapper = mount(DockHost, { attachTo: document.body })
  try {
    const wb = getWorkbench()!
    const preset = wb.captureLayout()
    const selected = () => wrapper.findAll('.dock-pill[aria-pressed="true"]').map((btn) => btn.text())
    wb.applyDesk('auction')
    await flushPromises()
    expect(selected()).toEqual(['竞价'])
    wb.applyLayout(preset)
    await flushPromises()
    expect(selected()).toEqual([])
    wb.undoLayout()
    await flushPromises()
    expect(selected()).toEqual(['竞价'])
    wb.redoLayout()
    await flushPromises()
    expect(selected()).toEqual([])
    wb.applyDesk('trading')
    wb.resetToDefault()
    await flushPromises()
    expect(selected()).toEqual([])
    expect(wrapper.vm.getApi()!.panels.map(p => p.id).sort()).toEqual(['market', 'overview', 'signals', 'trade-bar'])
  } finally {
    wrapper.unmount()
  }
})

it('行情右键菜单的方向键移动焦点，Esc 回到页签', async () => {
  const wrapper = mount(DockHost, { attachTo: document.body })
  try {
    const tab = wrapper.get('.dv-tab[aria-label="行情"]')
    await tab.trigger('contextmenu')
    await flushPromises()
    const items = document.querySelectorAll('[aria-label="面板操作"] [role="menuitem"]')
    expect(items).toHaveLength(8)
    expect(document.activeElement).toBe(items[0])
    for (const i of [1, 2]) {
      document.activeElement!.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown', bubbles: true }))
      await flushPromises()
      expect(document.activeElement).toBe(items[i])
      expect(items[i].classList.contains('nt-ctx__item--active')).toBe(true)
    }
    document.activeElement!.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    await flushPromises()
    expect(document.querySelector('[aria-label="面板操作"]')).toBeNull()
    expect(document.activeElement).toBe(tab.element)
  } finally {
    wrapper.unmount()
  }
})

it('启动建默认屏与恢复已存布局都不算「用户开了面板」，不会把人踢到专家多屏', async () => {
  const first = mount(DockHost, { attachTo: document.body })
  await flushPromises()
  expect(first.vm.getApi()!.panels.length).toBeGreaterThan(0)
  expect(first.emitted('panel-activated')).toBeUndefined()
  const saved = first.vm.captureLayout()
  first.unmount()

  useLayoutStore().save('local', saved)
  const second = mount(DockHost, { attachTo: document.body })
  await flushPromises()
  expect(second.emitted('panel-activated')).toBeUndefined()

  second.vm.openPanel('backtest')
  expect(second.emitted('panel-activated')?.at(-1)).toEqual(['backtest'])
  second.unmount()
})
