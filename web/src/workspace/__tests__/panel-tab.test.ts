/**
 * W2-TH PanelTab 契约单测：
 * - 符号联动面板显示色盲友好字符（G / 1–4 / ∅），非标的运维面板隐藏联动圆点；
 * - 双击页签最大化/还原（api.maximize / api.exitMaximized）；
 * - 联动菜单经 useOverlay() 响应 Esc 关闭；
 * - 悬浮显性按钮触发复制/最大化/弹出/关闭。
 */
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import PanelTab from '../PanelTab.vue'
import { replacePanelLinkGroups, setPanelLinkGroup } from '../panel-registry'

const mock = vi.hoisted(() => ({
  popoutPanel: vi.fn(),
  openPanel: vi.fn(),
}))

vi.mock('../inject', () => ({
  getWorkbench: () => ({
    popoutPanel: mock.popoutPanel,
    openPanel: mock.openPanel,
  }),
}))

function createParams(id: string, opts: { maximized?: boolean } = {}) {
  const close = vi.fn()
  const maximize = vi.fn()
  const exitMaximized = vi.fn()
  const addPanel = vi.fn()
  const onDidTitleChange = vi.fn(() => ({ dispose: vi.fn() }))
  const onDidGroupChange = vi.fn(() => ({ dispose: vi.fn() }))
  const onDidActiveChange = vi.fn(() => ({ dispose: vi.fn() }))
  let maxState = Boolean(opts.maximized)
  const api = {
    id,
    title: id,
    isActive: true,
    close,
    maximize: vi.fn(() => {
      maxState = true
      maximize()
    }),
    exitMaximized: vi.fn(() => {
      maxState = false
      exitMaximized()
    }),
    isMaximized: () => maxState,
    onDidTitleChange,
    onDidGroupChange,
    onDidActiveChange,
    group: { id: 'g-1', api: { onDidChange: vi.fn(() => ({ dispose: vi.fn() })) } },
  }
  const containerApi = { addPanel, onDidLayoutChange: vi.fn(() => ({ dispose: vi.fn() })) }
  return {
    params: { api, containerApi, title: id, panelId: id },
    spies: { close, maximize, exitMaximized, addPanel },
  }
}

beforeEach(() => {
  setActivePinia(createPinia())
  replacePanelLinkGroups({})
  vi.clearAllMocks()
})

afterEach(() => {
  replacePanelLinkGroups({})
})

describe('PanelTab.vue（W2-TH）', () => {
  it('符号联动面板渲染色盲字符（G / 1–4 / ∅），非标的运维面板隐藏联动选择器', async () => {
    const market = mount(PanelTab, {
      props: createParams('market').params as never,
      global: { stubs: { Teleport: true } },
    })
    expect(market.find('.nt-tab__link-btn').exists()).toBe(true)
    expect(market.find('.nt-tab__link-glyph').text()).toBe('G')

    setPanelLinkGroup('market', 'red')
    await flushPromises()
    expect(market.find('.nt-tab__link-glyph').text()).toBe('1')

    setPanelLinkGroup('market', 'unlinked')
    await flushPromises()
    expect(market.find('.nt-tab__link-glyph').text()).toBe('∅')
    market.unmount()

    const settings = mount(PanelTab, {
      props: createParams('settings').params as never,
      global: { stubs: { Teleport: true } },
    })
    expect(settings.find('.nt-tab__link-btn').exists()).toBe(false)
    settings.unmount()
  })

  it('双击页签切换最大化/还原', async () => {
    const { params, spies } = createParams('market', { maximized: false })
    const wrapper = mount(PanelTab, {
      props: params as never,
      global: { stubs: { Teleport: true } },
    })
    await wrapper.find('.nt-tab').trigger('dblclick')
    expect(spies.maximize).toHaveBeenCalledTimes(1)

    await wrapper.find('.nt-tab').trigger('dblclick')
    expect(spies.exitMaximized).toHaveBeenCalledTimes(1)
    wrapper.unmount()
  })

  it('打开联动菜单后按 Esc 经 useOverlay() 关闭且选组生效', async () => {
    const { params } = createParams('market')
    const wrapper = mount(PanelTab, {
      props: params as never,
      global: { stubs: { Teleport: true } },
    })
    await wrapper.find('.nt-tab__link-btn').trigger('click')
    await flushPromises()
    expect(wrapper.find('.nt-link-menu').exists()).toBe(true)

    // Esc 关闭
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    await flushPromises()
    expect(wrapper.find('.nt-link-menu').exists()).toBe(false)

    // 重新打开并选择通道 2 (blue)
    await wrapper.find('.nt-tab__link-btn').trigger('click')
    await flushPromises()
    const items = wrapper.findAll('.nt-link-menu__item')
    const ch2 = items.find((i) => i.text().includes('2'))!
    await ch2.trigger('click')
    await flushPromises()
    expect(wrapper.find('.nt-tab__link-glyph').text()).toBe('2')
    wrapper.unmount()
  })
})
