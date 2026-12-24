/**
 * G2 面板菜单：dockview tab 上下文菜单项纯函数（宿主交给 createDockview 的 getTabContextMenuItems）。
 * 需求根：对标提升方案 G2「F1 功能卡……入口在面板菜单」及专家多屏零隐藏动作纪律：
 * - 每项右键动作均在可见控件中镜像（功能卡=F1/顶栏，复制分屏=Tab `+`，向右分屏/关闭其他/关闭右侧=Dock 子工具栏，
 *   最大化/还原=Tab 双击及 `⤢` 按钮，弹出=Tab `⧉`，关闭=Tab `×`）；
 * - 刻意不用内建 'popout' / 'close' / 'maximize'：确保白名单把关且全中文无夹杂英文；
 * - 对齐纯层纪律：返回的只是菜单数据，副作用收在 action 闭包内。
 */
import type { ContextMenuItem, GetTabContextMenuItemsParams, IDockviewPanel } from 'dockview-core'
import { getWorkbench } from './inject'
import { basePanelId, canPopout, getPanel } from './panel-registry'

/** 将面板移动到同组右侧新建分屏组（若组内仅单面板且可多开则改用新开分屏实例）。 */
function splitPanelRight(params: GetTabContextMenuItemsParams): void {
  const { panel, group, api } = params
  const panels = group?.panels ?? []
  if (panels.length > 1 && api?.addGroup && panel?.api?.moveTo) {
    const newGroup = api.addGroup({ referenceGroup: group, direction: 'right' })
    panel.api.moveTo({ group: newGroup })
    panel.api.setActive?.()
    return
  }
  const def = getPanel(panel.id)
  if (def?.singleton === false) {
    getWorkbench()?.openPanel(basePanelId(panel.id), { newInstance: true })
  }
}

/** 切换当前面板所在组最大化 / 还原。 */
function toggleMaximize(params: GetTabContextMenuItemsParams): void {
  const panelApi = params.panel?.api
  if (!panelApi) return
  if (panelApi.isMaximized?.()) panelApi.exitMaximized?.()
  else panelApi.maximize?.()
}

/** 关闭同组内除当前面板外的其他面板。 */
function closeOtherPanels(params: GetTabContextMenuItemsParams): void {
  const panels: IDockviewPanel[] = [...(params.group?.panels ?? [])]
  for (const p of panels) {
    if (p.id !== params.panel.id) p.api?.close?.()
  }
}

/** 关闭同组内当前面板右侧的全部面板。 */
function closeRightPanels(params: GetTabContextMenuItemsParams): void {
  const panels: IDockviewPanel[] = [...(params.group?.panels ?? [])]
  const idx = panels.findIndex((p) => p.id === params.panel.id)
  if (idx < 0) return
  for (let i = idx + 1; i < panels.length; i += 1) {
    panels[i]?.api?.close?.()
  }
}

/** tab 右键/长按菜单：功能卡 → 复制/分屏/最大化 → 弹出（白名单把关）→ 关闭/关闭其他/关闭右侧。 */
export function buildPanelTabMenu(params: GetTabContextMenuItemsParams): ContextMenuItem[] {
  const panelId = params.panel.id
  const def = getPanel(panelId)
  const canDuplicate = def?.singleton === false
  const groupPanels = params.group?.panels ?? []
  const idx = groupPanels.findIndex((p) => p.id === panelId)
  const hasOthers = groupPanels.length > 1
  const hasRight = idx >= 0 && idx < groupPanels.length - 1
  const canSplit = hasOthers || canDuplicate
  const maximized = Boolean(params.panel?.api?.isMaximized?.())

  return [
    {
      label: '功能卡（F1）',
      action: () => window.dispatchEvent(new CustomEvent('nt:open-help', { detail: { panelId } })),
    },
    'separator',
    {
      label: '复制分屏实例',
      disabled: !canDuplicate,
      action: () => getWorkbench()?.openPanel(basePanelId(panelId), { newInstance: true }),
    },
    {
      label: '向右分屏',
      disabled: !canSplit,
      action: () => splitPanelRight(params),
    },
    {
      label: maximized ? '还原面板组' : '最大化面板组',
      action: () => toggleMaximize(params),
    },
    'separator',
    {
      label: '弹出为独立窗口',
      disabled: !canPopout(panelId),
      action: () => void getWorkbench()?.popoutPanel(panelId),
    },
    'separator',
    { label: '关闭面板', action: () => params.panel.api.close() },
    {
      label: '关闭其他面板',
      disabled: !hasOthers,
      action: () => closeOtherPanels(params),
    },
    {
      label: '关闭右侧面板',
      disabled: !hasRight,
      action: () => closeRightPanels(params),
    },
  ]
}
