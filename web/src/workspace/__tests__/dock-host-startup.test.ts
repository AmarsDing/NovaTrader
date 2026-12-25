import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { useLayoutStore } from '@/stores/layout'
import DockHost from '../DockHost.vue'

/* 面板内容与本用例无关，换成空壳，避免触网 */
vi.mock('../vue-renderer', () => ({
  createVueRenderers: () => {
    const make = () => ({ element: document.createElement('div'), init() {}, dispose() {} })
    return { createComponent: make, createTabComponent: make, createWatermarkComponent: make }
  },
}))

beforeEach(() => {
  localStorage.clear()
  setActivePinia(createPinia())
  vi.stubGlobal('ResizeObserver', class { observe() {} unobserve() {} disconnect() {} })
})
afterEach(() => vi.unstubAllGlobals())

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
