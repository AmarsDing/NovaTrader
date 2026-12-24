/**
 * G2 / W2-TH 面板菜单纯层钉死：
 * - 中文自配菜单项（功能卡 / 复制分屏 / 向右分屏 / 最大化 / 弹出 / 关闭 / 关其他 / 关右侧），禁英文字段；
 * - 每项右键动作均在 DockHost 顶条或页签按钮中有显性镜像入口；
 * - 弹出白名单纪律与多实例 baseId 解析（market#2 仍命中 market 权限）。
 */
import { afterEach, describe, expect, it, vi } from 'vitest'
import { buildPanelTabMenu } from '../panel-tab-menu'

const popoutPanel = vi.hoisted(() => vi.fn())
const openPanel = vi.hoisted(() => vi.fn())
vi.mock('../inject', () => ({ getWorkbench: () => ({ popoutPanel, openPanel }) }))

interface FakePanelOpts {
  id: string
  maximized?: boolean
  groupPanels?: Array<{ id: string; api: { close: ReturnType<typeof vi.fn> } }>
  close?: ReturnType<typeof vi.fn>
  maximize?: ReturnType<typeof vi.fn>
  exitMaximized?: ReturnType<typeof vi.fn>
  addPanel?: ReturnType<typeof vi.fn>
}

function fakeParams(idOrOpts: string | FakePanelOpts): Parameters<typeof buildPanelTabMenu>[0] {
  const opts: FakePanelOpts = typeof idOrOpts === 'string' ? { id: idOrOpts } : idOrOpts
  const close = opts.close ?? vi.fn()
  const maximize = opts.maximize ?? vi.fn()
  const exitMaximized = opts.exitMaximized ?? vi.fn()
  const addPanel = opts.addPanel ?? vi.fn()
  const selfPanel = { id: opts.id, api: { close, maximize, exitMaximized, isMaximized: () => Boolean(opts.maximized) } }
  const panels = opts.groupPanels ?? [selfPanel]
  return {
    panel: selfPanel,
    group: { id: 'g-1', panels },
    api: { addPanel },
  } as unknown as Parameters<typeof buildPanelTabMenu>[0]
}

function shape(items: ReturnType<typeof buildPanelTabMenu>) {
  return items.map((item) =>
    typeof item === 'string' ? item : { label: item.label, disabled: item.disabled === true },
  )
}

function findItem(items: ReturnType<typeof buildPanelTabMenu>, label: string) {
  const hit = items.find((i) => typeof i !== 'string' && i.label === label)
  if (!hit || typeof hit === 'string') throw new Error(`未找到菜单项: ${label}`)
  return hit
}

afterEach(() => {
  vi.restoreAllMocks()
  popoutPanel.mockClear()
  openPanel.mockClear()
})

describe('buildPanelTabMenu 项序与形态（W2-TH）', () => {
  it('中文全自配菜单：功能卡 / 复制 / 分屏 / 最大化 / 弹出 / 关闭 / 关其他 / 关右侧', () => {
    expect(shape(buildPanelTabMenu(fakeParams('market')))).toEqual([
      { label: '功能卡（F1）', disabled: false },
      'separator',
      { label: '复制分屏实例', disabled: false },
      { label: '向右分屏', disabled: false },
      { label: '最大化面板组', disabled: false },
      'separator',
      { label: '弹出为独立窗口', disabled: false },
      'separator',
      { label: '关闭面板', disabled: false },
      { label: '关闭其他面板', disabled: true },
      { label: '关闭右侧面板', disabled: true },
    ])
  })

  it('刻意不回退内建 popout/close 项，菜单项绝不夹杂英文内置标识', () => {
    for (const item of buildPanelTabMenu(fakeParams('market'))) {
      expect(item).not.toBe('popout')
      expect(item).not.toBe('close')
    }
  })

  it('单实例面板（如 settings）禁用复制与分屏；已最大化态显示「还原面板组」', () => {
    const items = buildPanelTabMenu(fakeParams({ id: 'settings', maximized: true }))
    expect(findItem(items, '复制分屏实例').disabled).toBe(true)
    expect(findItem(items, '向右分屏').disabled).toBe(true)
    expect(findItem(items, '还原面板组').disabled).toBeFalsy()
    expect(findItem(items, '弹出为独立窗口').disabled).toBe(true)
  })
})

describe('帮助入口与操作回调', () => {
  it('action 派 nt:open-help 且 detail.panelId 随 tab 面板', () => {
    const spy = vi.spyOn(window, 'dispatchEvent')
    const items = buildPanelTabMenu(fakeParams('signals'))
    findItem(items, '功能卡（F1）').action?.()
    expect(spy).toHaveBeenCalledTimes(1)
    const event = spy.mock.calls[0]?.[0] as CustomEvent<{ panelId?: string }>
    expect(event.type).toBe('nt:open-help')
    expect(event.detail.panelId).toBe('signals')
  })

  it('关闭其他与关闭右侧精准调用目标面板 api.close()', () => {
    const c1 = vi.fn()
    const c2 = vi.fn()
    const c3 = vi.fn()
    const p1 = { id: 'overview', api: { close: c1 } }
    const p2 = { id: 'market', api: { close: c2 } }
    const p3 = { id: 'signals', api: { close: c3 } }

    const items = buildPanelTabMenu(fakeParams({ id: 'market', groupPanels: [p1, p2, p3] }))
    expect(findItem(items, '关闭其他面板').disabled).toBe(false)
    expect(findItem(items, '关闭右侧面板').disabled).toBe(false)

    findItem(items, '关闭右侧面板').action?.()
    expect(c3).toHaveBeenCalledTimes(1)
    expect(c1).not.toHaveBeenCalled()
    expect(c2).not.toHaveBeenCalled()

    findItem(items, '关闭其他面板').action?.()
    expect(c1).toHaveBeenCalledTimes(1)
    expect(c3).toHaveBeenCalledTimes(2)
    expect(c2).not.toHaveBeenCalled()
  })

  it('最大化与还原分别调用 api.maximize / api.exitMaximized', () => {
    const maximize = vi.fn()
    const exitMaximized = vi.fn()
    const itemsA = buildPanelTabMenu(fakeParams({ id: 'market', maximized: false, maximize, exitMaximized }))
    findItem(itemsA, '最大化面板组').action?.()
    expect(maximize).toHaveBeenCalledTimes(1)

    const itemsB = buildPanelTabMenu(fakeParams({ id: 'market', maximized: true, maximize, exitMaximized }))
    findItem(itemsB, '还原面板组').action?.()
    expect(exitMaximized).toHaveBeenCalledTimes(1)
  })
})

describe('弹出项白名单纪律', () => {
  it('白名单面板（risk-report）可用且走 workbench.popoutPanel 统一把关', () => {
    const items = buildPanelTabMenu(fakeParams('risk-report'))
    const popout = findItem(items, '弹出为独立窗口')
    expect(popout.disabled).not.toBe(true)
    popout.action?.()
    expect(popoutPanel).toHaveBeenCalledWith('risk-report')
  })

  it('禁弹面板（trade 等写入面）disabled', () => {
    const items = buildPanelTabMenu(fakeParams('trade'))
    expect(findItem(items, '弹出为独立窗口').disabled).toBe(true)
  })

  it('未知面板按禁弹处理', () => {
    const items = buildPanelTabMenu(fakeParams('no-such-panel'))
    expect(findItem(items, '弹出为独立窗口').disabled).toBe(true)
  })
})
