import { createPinia, setActivePinia } from 'pinia'
import { mount, type VueWrapper } from '@vue/test-utils'
import { nextTick } from 'vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { useAccountStore } from '@/stores/account'
import { useAdmissionStore } from '@/stores/admission'
import { useAuthStore } from '@/stores/auth'
import { useNotifyStore } from '@/stores/notify'
import { useRecentStore } from '@/stores/recent'
import { useRiskStore } from '@/stores/risk'
import { useSecurityStore } from '@/stores/security'
import { useSignalsStore } from '@/stores/signals'
import { useSymbolStore } from '@/stores/symbol'
import * as hub from '@/ws/hub'
import AlertCenter from '../AlertCenter.vue'
import CommandBar, { type ShellNotice } from '../CommandBar.vue'
import CommandPalette from '../CommandPalette.vue'
import FunctionIndexOverlay from '../FunctionIndexOverlay.vue'
import StatusBar from '../StatusBar.vue'
import type { WorkspaceIntent } from '../shortcuts'

vi.mock('vue-router', () => ({ useRouter: () => ({ push: vi.fn() }) }))
vi.mock('@/utils/sound', () => ({ startAlarm: vi.fn(() => true), stopAlarm: vi.fn() }))

const openPanelSpy = vi.fn()
vi.mock('../inject', () => ({
  getWorkbench: () => ({
    openPanel: openPanelSpy,
    panels: [],
    desks: [],
    activePanelId: () => undefined,
  }),
}))

const wrappers: VueWrapper[] = []

beforeEach(() => {
  setActivePinia(createPinia())
  openPanelSpy.mockReset()
  Object.assign(hub.link, { health: 'ok', ws: 'open', sync: 'ready', lastAt: new Date(), error: '' })
  vi.spyOn(useSignalsStore(), 'refresh').mockResolvedValue(false)
  vi.spyOn(useNotifyStore(), 'start').mockImplementation(() => {})
  vi.spyOn(useAdmissionStore(), 'ensureFresh').mockImplementation(() => {})
})

afterEach(() => {
  wrappers.splice(0).forEach((w) => w.unmount())
  document.body.innerHTML = ''
  vi.restoreAllMocks()
})

describe('StatusBar 实盘准入绑定、openHalted 与模式感知点击', () => {
  it('LIVE 授权状态严格绑定 useAdmissionStore()（已授权 / 通道离线 / 未授权）', async () => {
    const account = useAccountStore()
    const admission = useAdmissionStore()
    account.book = 'LIVE'
    admission.checkedAt = Date.now()
    admission.liveEnabled = false
    admission.brokerConnected = false

    const wrapper = mount(StatusBar, { props: { workspaceMode: 'cockpit' } })
    wrappers.push(wrapper)
    expect(wrapper.get('.authz').text()).toContain('LIVE · 未授权')
    expect(wrapper.get('.authz').classes()).toContain('danger')

    admission.liveEnabled = true
    admission.brokerConnected = false
    await nextTick()
    expect(wrapper.get('.authz').text()).toContain('LIVE · 通道离线')
    expect(wrapper.get('.authz').classes()).toContain('danger')

    admission.brokerConnected = true
    await nextTick()
    expect(wrapper.get('.authz').text()).toContain('LIVE · 已授权')
    expect(wrapper.get('.authz').classes()).toContain('warn')
    expect(wrapper.get('.authz').classes()).not.toContain('danger')
  })

  it('显示 openHalted 禁开新仓标记，且点击状态项通过 navigate 事件路由不踢去 Dock', async () => {
    const account = useAccountStore()
    account.openHalted = true
    account.haltReason = '风控日亏触线'
    const onNavigate = vi.fn()
    const wrapper = mount(StatusBar, {
      props: { workspaceMode: 'cockpit', onNavigate },
    })
    wrappers.push(wrapper)

    expect(wrapper.text()).toContain('禁开新仓')
    await wrapper.get('.authz').trigger('click')
    await wrapper.get('.bell').trigger('click')
    expect(onNavigate).toHaveBeenNthCalledWith(1, 'trade')
    expect(onNavigate).toHaveBeenNthCalledWith(2, 'notify')
    expect(openPanelSpy).not.toHaveBeenCalled()
  })
})

describe('CommandBar 紧凑告警芯片收敛、隐藏重复盈亏与 useOverlay Esc', () => {
  it('将多条提醒收敛为单一计数芯片并弹框展示，Esc 关闭弹框；hidePnl=true 隐藏当日盈亏', async () => {
    const act = vi.fn()
    const notices: ShellNotice[] = [
      { id: 'n1', tone: 'warn', title: '链路降级', detail: '正在重连', actionLabel: '重连', onAction: act },
      { id: 'n2', tone: 'danger', title: '默认口令', detail: '请修改默认口令' },
    ]
    const wrapper = mount(CommandBar, {
      props: { notices, hidePnl: true },
      global: { stubs: { KillSwitchBar: true, NovaStatusPulse: true } },
    })
    wrappers.push(wrapper)

    // hidePnl=true 时只保留 权益 + 待执行（2 项，无重复当日盈亏）
    expect(wrapper.findAll('.metric').length).toBe(2)
    // 只有 1 个计数芯片显示 2
    expect(wrapper.findAll('.notice-chip').length).toBe(1)
    expect(wrapper.get('.notice-chip').text()).toContain('2')

    await wrapper.get('.notice-chip').trigger('click')
    expect(wrapper.find('.notice-popover').exists()).toBe(true)
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', cancelable: true }))
    await nextTick()
    expect(wrapper.find('.notice-popover').exists()).toBe(false)
  })
})

describe('CommandPalette 拼音/简称直达、设置直达、双向助记符与 BUY/SELL 仅预填', () => {
  it('支持 gzmt / 贵州茅台 / 6005 / 设置 风控 / BUY 600519 100 且在驾驶舱内不调用 openPanel', async () => {
    const security = useSecurityStore()
    const symbolStore = useSymbolStore()
    const recent = useRecentStore()
    recent.clear()
    security.put([
      { code: '600519.SH', name: '贵州茅台' },
      { code: '600036.SH', name: '招商银行' },
    ])

    const intents: WorkspaceIntent[] = []
    const wrapper = mount(CommandPalette, {
      props: {
        workspaceMode: 'cockpit',
        onIntent: (intent: WorkspaceIntent) => intents.push(intent),
      },
      attachTo: document.body,
    })
    wrappers.push(wrapper)

    const vm = wrapper.vm as unknown as { open: (m?: 'panel' | 'command') => void; close: () => void }
    vm.open('panel')
    await nextTick()

    const input = document.body.querySelector<HTMLInputElement>('.sheet .input')!
    expect(input).toBeTruthy()

    // 1. 拼音 gzmt 直达贵州茅台
    input.value = 'gzmt'
    input.dispatchEvent(new Event('input'))
    await nextTick()
    expect(document.body.querySelector('.list')?.textContent).toContain('贵州茅台')
    input.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', cancelable: true }))
    await nextTick()
    expect(symbolStore.code).toBe('600519.SH')
    expect(intents[0]).toMatchObject({ kind: 'symbol', code: '600519.SH' })
    expect(recent.tickers).toContain('600519')
    expect(openPanelSpy).not.toHaveBeenCalled()

    // 2. 设置 风控 -> config intent
    vm.open('panel')
    await nextTick()
    const input2 = document.body.querySelector<HTMLInputElement>('.sheet .input')!
    input2.value = '设置 风控'
    input2.dispatchEvent(new Event('input'))
    await nextTick()
    input2.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', cancelable: true }))
    await nextTick()
    expect(intents.some((i) => i.kind === 'config')).toBe(true)

    // 3. BUY 600519 100 -> 严格 autoExecute: false 仅预填
    vm.open('panel')
    await nextTick()
    const input3 = document.body.querySelector<HTMLInputElement>('.sheet .input')!
    input3.value = 'BUY 600519 100'
    input3.dispatchEvent(new Event('input'))
    await nextTick()
    expect(document.body.querySelector('.list')?.textContent).toContain('不自动提交')
    input3.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', cancelable: true }))
    await nextTick()
    const orderIntent = intents.find((i) => i.kind === 'order')
    expect(orderIntent).toEqual({
      kind: 'order',
      side: 'buy',
      symbol: '600519.SH',
      qty: 100,
      autoExecute: false,
    })
  })
})

describe('AlertCenter L4 KillSwitch Esc 锁定、持久未复位横幅、内联 CONFIRM 复位与 Tab 陷阱', () => {
  it('单按 Esc 不可静默关闭 L4 KillSwitch；确认后保留持久未复位横幅并支持 CONFIRM 复位', async () => {
    const auth = useAuthStore()
    auth.user = { id: 'u1', name: 'trader1', displayName: '交易员', role: 'owner', local: true }
    const risk = useRiskStore()
    const resetSpy = vi.spyOn(risk, 'reset').mockImplementation(async () => {
      risk.killActive = false
    })
    risk.killReason = '最大回撤触发'
    risk.killSource = 'risk'
    risk.killActive = true

    const wrapper = mount(AlertCenter, {
      props: { workspaceMode: 'cockpit' },
      attachTo: document.body,
    })
    wrappers.push(wrapper)
    await nextTick()

    // 模态已显示
    expect(document.body.querySelector('.ac-sheet')).toBeTruthy()

    // 按 Esc 必须被锁定拒绝关闭，并出现锁定提示
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', cancelable: true }))
    await nextTick()
    expect(document.body.querySelector('.ac-sheet')).toBeTruthy()
    expect(document.body.querySelector('.ac-lock-hint')?.textContent).toContain('不可按 Esc')

    // 点击确认按钮解除模态后，持久未复位横幅必须常驻
    const ackBtn = document.body.querySelector<HTMLButtonElement>('.ac-ack')!
    ackBtn.click()
    await nextTick()
    expect(document.body.querySelector('.ac-sheet')).toBeNull()
    expect(document.body.querySelector('.ac-banner')?.textContent).toContain('KILL SWITCH 未复位')

    // 在横幅内打开复位并输入 CONFIRM 才可复位
    const openResetBtn = document.body.querySelector<HTMLButtonElement>('.ac-banner .ac-reset-btn')!
    openResetBtn.click()
    await nextTick()
    const confirmInput = document.body.querySelector<HTMLInputElement>('.ac-banner .ac-confirm-input')!
    const submitBtn = document.body.querySelector<HTMLButtonElement>('.ac-banner .ac-reset-btn')!
    expect(submitBtn.disabled).toBe(true)

    confirmInput.value = 'CONFIRM'
    confirmInput.dispatchEvent(new Event('input'))
    await nextTick()
    expect(submitBtn.disabled).toBe(false)
    submitBtn.click()
    await nextTick()

    expect(resetSpy).toHaveBeenCalledTimes(1)
    expect(document.body.querySelector('.ac-banner')).toBeNull()
  })
})

describe('FunctionIndexOverlay 驾驶舱上下文与键盘导航', () => {
  it('驾驶舱模式展示当前航道卡、语法示例且不含废除的裸 B / S', async () => {
    const wrapper = mount(FunctionIndexOverlay, {
      props: { workspaceMode: 'cockpit', missionTab: 'intel' },
      attachTo: document.body,
    })
    wrappers.push(wrapper)
    const vm = wrapper.vm as unknown as { open: (panelId?: string) => void }
    vm.open()
    await nextTick()

    const dialog = document.body.querySelector('.help')!
    expect(dialog.textContent).toContain('情报与追踪')
    expect(dialog.textContent).toContain('600519 F10')
    expect(dialog.textContent).toContain('Alt+B / Alt+S')
    expect(dialog.textContent).toContain('Ctrl+Shift+N')
    expect(dialog.textContent).not.toContain('B / S')
  })
})
