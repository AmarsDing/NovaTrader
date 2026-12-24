/* eslint-disable vue/one-component-per-file */
/**
 * W1-T3 UI 基件综合回归测试：
 * - 统一 LIFO Esc 栈（NtModal + 内层 NtContextMenu / NtTooltip / closable=false consumeOnly）；
 * - NtTooltip & NtHint body Teleport、aria-describedby、视口翻转钳位与 Esc 退场；
 * - NtContextMenu 捕获阶段外部滚动关闭（内部滚动不关）；
 * - NtToast & useToast shell-bridge 解耦与可点击回执链接；
 * - NtTable 固定列、Shift+Click 多列排序、NaN 排序安全、内联筛选、loading/NtEmpty、
 *   键盘导航（j/k/Home/End/Shift+F10）、scrollToIndex、progress/bps 列与 300ms 冷静窗；
 * - NtTabs / NtSegmented WAI-ARIA 方向键导航；
 * - NtInput invalid role="alert" + aria-invalid；
 * - NtSecretText revealable=false 与 unset='—' 分家；
 * - status-map 扩充词表（autopilot / playbook / lifecycle / plan / auth / quote / board）。
 */
import { mount } from '@vue/test-utils'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, nextTick, ref } from 'vue'
import NtModal from '../NtModal.vue'
import NtContextMenu from '../NtContextMenu.vue'
import NtTooltip from '../NtTooltip.vue'
import NtHint from '../NtHint.vue'
import NtToast from '../NtToast.vue'
import NtTable, { type NtTableColumn } from '../NtTable.vue'
import NtTabs from '../NtTabs.vue'
import NtSegmented from '../NtSegmented.vue'
import NtInput from '../NtInput.vue'
import NtSecretText from '../NtSecretText.vue'
import { useToast } from '../useToast'
import { resetShellBridge } from '../shell-bridge'
import { hasBlockingModal } from '../useOverlay'
import {
  autopilotStatusEntry,
  lifecycleStatusEntry,
  planStatusEntry,
  playbookStatusEntry,
  statusOf,
} from '../status-map'

afterEach(() => {
  vi.useRealTimers()
  resetShellBridge()
  document.body.innerHTML = ''
})

function dispatchEsc() {
  const ev = new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true })
  window.dispatchEvent(ev)
  return ev
}

describe('统一 LIFO Esc 栈（NtModal + NtContextMenu + closable=false）', () => {
  it('NtModal 内打开 NtContextMenu 时，首按 Esc 只关菜单、再按 Esc 才关外层 Modal', async () => {
    const Host = defineComponent({
      components: { NtModal, NtContextMenu },
      setup() {
        const modalOpen = ref(true)
        const menuOpen = ref(false)
        return { modalOpen, menuOpen }
      },
      template: `
        <NtModal v-model:open="modalOpen" title="外层弹框">
          <button type="button" class="open-menu" @click="menuOpen = true">开菜单</button>
          <NtContextMenu
            v-model:open="menuOpen"
            :x="100"
            :y="100"
            :items="[{ id: 'a', label: '操作 A' }]"
          />
        </NtModal>
      `,
    })

    const w = mount(Host, { attachTo: document.body })
    await nextTick()
    expect(hasBlockingModal()).toBe(true)

    // 打开内层菜单
    document.querySelector<HTMLButtonElement>('.open-menu')!.click()
    await nextTick()
    expect(document.querySelector('.nt-ctx')).not.toBeNull()
    expect(w.vm.modalOpen).toBe(true)

    // 第一次按 Esc：仅关闭内层菜单，外层 Modal 必须保持打开！
    dispatchEsc()
    await nextTick()
    expect(w.vm.menuOpen).toBe(false)
    expect(w.vm.modalOpen).toBe(true)

    // 第二次按 Esc：关闭外层 Modal
    dispatchEsc()
    await nextTick()
    expect(w.vm.modalOpen).toBe(false)
    expect(hasBlockingModal()).toBe(false)
    w.unmount()
  })

  it('closable=false 的模态消费 Esc 不关闭自身，且不穿透关闭底下的外层模态', async () => {
    const Host = defineComponent({
      components: { NtModal },
      setup() {
        const outer = ref(true)
        const inner = ref(true)
        return { outer, inner }
      },
      template: `
        <NtModal v-model:open="outer" title="外层">外</NtModal>
        <NtModal v-model:open="inner" title="强确认" :closable="false">内</NtModal>
      `,
    })

    const w = mount(Host, { attachTo: document.body })
    await nextTick()
    const ev = dispatchEsc()
    await nextTick()
    expect(ev.defaultPrevented).toBe(true)
    expect(w.vm.inner).toBe(true)
    expect(w.vm.outer).toBe(true)
    w.unmount()
  })
})

describe('NtTooltip & NtHint Teleport、视口翻转钳位与 Esc 退场', () => {
  it('NtHint 悬停后 Teleport 到 document.body，绑定 aria-describedby，且 Esc 可关闭', async () => {
    vi.useFakeTimers()
    const w = mount(NtHint, {
      props: { text: '阈值口径说明', placement: 'top' },
      attachTo: document.body,
    })

    const btn = w.find('button.nt-hint')
    await w.find('.nt-tip').trigger('mouseenter')
    vi.advanceTimersByTime(200)
    await nextTick()

    const bubble = document.querySelector<HTMLElement>('.nt-tip__bubble')
    expect(bubble).not.toBeNull()
    expect(bubble?.textContent?.trim()).toBe('阈值口径说明')
    expect(btn.attributes('aria-describedby')).toBe(bubble?.id)
    expect(bubble?.parentElement).toBe(document.body)

    dispatchEsc()
    await nextTick()
    expect(document.querySelector('.nt-tip__bubble')).toBeNull()
    w.unmount()
  })

  it('宿主贴近视口顶部时 placement="top" 自动翻转至 bottom 并钳位在安全边距内', async () => {
    vi.useFakeTimers()
    Object.defineProperty(window, 'innerWidth', { value: 600, configurable: true })
    Object.defineProperty(window, 'innerHeight', { value: 400, configurable: true })

    const w = mount(NtTooltip, {
      props: { text: '顶部溢出测试文案', placement: 'top', delay: 0 },
      slots: { default: '<button>触发</button>' },
      attachTo: document.body,
    })

    vi.spyOn(w.element, 'getBoundingClientRect').mockReturnValue({
      top: 4,
      bottom: 24,
      left: 590,
      right: 600,
      width: 10,
      height: 20,
      x: 590,
      y: 4,
      toJSON: () => ({}),
    })

    await w.trigger('mouseenter')
    await nextTick()
    const bubble = document.querySelector<HTMLElement>('.nt-tip__bubble')!
    expect(bubble.dataset.placement).toBe('bottom')
    expect(parseInt(bubble.style.left, 10)).toBeGreaterThanOrEqual(8)
    expect(parseInt(bubble.style.top, 10)).toBeGreaterThanOrEqual(8)
    w.unmount()
  })
})

describe('NtContextMenu 捕获阶段外部滚动关闭', () => {
  it('外部容器滚动自动关闭菜单，菜单内部滚动不误关', async () => {
    const w = mount(NtContextMenu, {
      props: {
        open: true,
        x: 80,
        y: 80,
        items: [{ id: 'x', label: '操作 X' }],
      },
      attachTo: document.body,
    })
    await nextTick()

    const menu = document.querySelector<HTMLElement>('.nt-ctx')!
    // 内部滚动不关闭
    menu.dispatchEvent(new Event('scroll', { bubbles: false }))
    await nextTick()
    expect(w.emitted('update:open')).toBeUndefined()

    // 外部容器滚动触发捕获阶段关闭
    const scroller = document.createElement('div')
    document.body.appendChild(scroller)
    scroller.dispatchEvent(new Event('scroll', { bubbles: false }))
    await nextTick()
    expect(w.emitted('update:open')).toEqual([[false]])
    w.unmount()
  })
})

describe('NtToast & useToast 解耦回执链接', () => {
  it('无 store 依赖可推送/渲染带可点击回执链接的通知并自动关闭', async () => {
    const onAction = vi.fn()
    const w = mount(NtToast, { attachTo: document.body })
    const toast = useToast()

    toast.success('委托已提交', '600519.SH 买入 100 股', {
      symbol: '600519.SH',
      actionLabel: '查看委托 ›',
      onAction,
    })
    await nextTick()

    const actionBtn = document.querySelector<HTMLButtonElement>('.nt-toast__action')
    expect(actionBtn).not.toBeNull()
    expect(actionBtn?.textContent?.trim()).toBe('查看委托 ›')

    actionBtn!.click()
    await nextTick()
    expect(onAction).toHaveBeenCalledTimes(1)
    expect(document.querySelector('.nt-toast')).toBeNull()
    w.unmount()
  })
})

describe('NtTable FINOS Perspective 级升级特性', () => {
  interface Row extends Record<string, unknown> {
    id: string
    symbol: string
    group: string
    price: number | null
    progress: number | null
    slipBps: number | null
  }

  const data: Row[] = [
    { id: '1', symbol: '600519', group: 'A', price: Number.NaN, progress: 75, slipBps: 12.4 },
    { id: '2', symbol: '300750', group: 'B', price: 180, progress: null, slipBps: -4.2 },
    { id: '3', symbol: '000001', group: 'A', price: 12, progress: 40, slipBps: 0 },
  ]

  const columns: NtTableColumn<Row>[] = [
    { key: 'symbol', title: '代码', width: '100px', pinned: 'left', filterable: true },
    { key: 'group', title: '组', sortable: true },
    { key: 'price', title: '现价', align: 'right', sortable: true, flash: 'price' },
    { key: 'progress', title: '进度', kind: 'progress' },
    { key: 'slipBps', title: '滑点', kind: 'bps', align: 'right', width: '90px', pinned: 'right' },
  ]

  it('固定列 pinned、progress/bps 渲染器、NaN 排序恒排尾与 Shift+Click 多列排序', async () => {
    const w = mount(NtTable<Row>, {
      props: { columns, rows: data, multiSort: true },
    })

    // 固定列类名与偏移
    const ths = w.findAll('thead tr:first-child th')
    expect(ths[0].classes()).toContain('nt-table__pin--left-edge')
    expect(ths[0].attributes('style')).toContain('left: 0px')
    expect(ths[4].classes()).toContain('nt-table__pin--right-edge')
    expect(ths[4].attributes('style')).toContain('right: 0px')

    // progress & bps 渲染
    expect(w.find('.nt-table__prog-val').text()).toBe('75%')
    expect(w.find('.nt-table__bps--up').text()).toBe('+12.4 bps')
    expect(w.find('.nt-table__bps--down').text()).toBe('-4.2 bps')

    // NaN 排序恒排尾
    await ths[2].trigger('click')
    const rowsAfterPrice = w.findAll('tbody tr').map((tr) => tr.text())
    expect(rowsAfterPrice[0]).toContain('000001')
    expect(rowsAfterPrice[2]).toContain('600519')

    // Shift+Click 多列排序：先按 group 升序，再 Shift+Click 按 price 升序
    await ths[1].trigger('click')
    await ths[2].trigger('click', { shiftKey: true })
    expect(w.findAll('.nt-table__sort-idx').map((el) => el.text())).toEqual(['1', '2'])
    expect(w.emitted('multi-sort-change')?.at(-1)?.[0]).toEqual([
      { key: 'group', dir: 'asc' },
      { key: 'price', dir: 'asc' },
    ])
  })

  it('内联列筛选、loading 骨架、NtEmpty 富空态与键盘导航/scrollToIndex', async () => {
    const w = mount(NtTable<Row>, {
      props: { columns, rows: data, clickable: true },
    })

    // 内联筛选
    const flt = w.find<HTMLInputElement>('.nt-table__filter-input')
    await flt.setValue('300')
    expect(w.findAll('tbody tr')).toHaveLength(1)
    expect(w.find('tbody tr').text()).toContain('300750')

    // 清空筛选，测 j/k/End/Shift+F10 键盘导航
    await flt.setValue('')
    await w.find('.nt-table').trigger('keydown', { key: 'j' })
    expect(w.emitted('update:selectedKey')?.at(-1)).toEqual(['1'])
    await w.find('.nt-table').trigger('keydown', { key: 'End' })
    expect(w.emitted('update:selectedKey')?.at(-1)).toEqual(['3'])
    await w.find('.nt-table').trigger('keydown', { key: 'F10', shiftKey: true })
    expect(w.emitted('row-contextmenu')).toHaveLength(1)

    // scrollToIndex 暴露可用
    expect(typeof w.vm.scrollToIndex).toBe('function')
    w.vm.scrollToIndex(1)

    // loading 态渲染 NtSkeleton
    await w.setProps({ loading: true, skeletonRows: 4 })
    expect(w.find('.nt-skel').exists()).toBe(true)
    expect(w.findAll('.nt-skel__row')).toHaveLength(4)

    // NtEmpty 富空态
    await w.setProps({ loading: false, rows: [], emptyState: 'missing', emptyHint: '上游未返回', emptyAction: '重试' })
    expect(w.find('.nt-empty-box--missing').exists()).toBe(true)
    await w.find('.nt-empty-box button').trigger('click')
    expect(w.emitted('empty-action')).toHaveLength(1)
  })

  it('300ms 冷静窗：同一单元格刚闪烁后在冷却期内不重复触发闪烁', async () => {
    vi.useFakeTimers()
    const w = mount(NtTable<Row>, {
      props: {
        columns: [
          { key: 'symbol', title: '代码' },
          { key: 'price', title: '现价', flash: 'price' },
        ],
        rows: [{ id: '1', symbol: '600519', group: 'A', price: 100, progress: null, slipBps: null }],
      },
    })

    // 首次变动触发闪烁
    await w.setProps({
      rows: [{ id: '1', symbol: '600519', group: 'A', price: 101, progress: null, slipBps: null }],
    })
    await nextTick()
    expect(w.find('.nt-table__cell--flash-up').exists()).toBe(true)

    // 300ms 后闪态结束，但仍在 300ms 冷静窗内（300..600ms）
    vi.advanceTimersByTime(310)
    await nextTick()
    expect(w.find('.nt-table__cell--flash-up').exists()).toBe(false)

    await w.setProps({
      rows: [{ id: '1', symbol: '600519', group: 'A', price: 102, progress: null, slipBps: null }],
    })
    await nextTick()
    expect(w.find('.nt-table__cell--flash-up').exists()).toBe(false)

    // 超过 600ms 冷静窗后允许再次闪烁
    vi.advanceTimersByTime(310)
    await w.setProps({
      rows: [{ id: '1', symbol: '600519', group: 'A', price: 103, progress: null, slipBps: null }],
    })
    await nextTick()
    expect(w.find('.nt-table__cell--flash-up').exists()).toBe(true)
  })
})

describe('NtTabs / NtSegmented WAI-ARIA 键盘导航与表单基件精修', () => {
  it('NtTabs 支持 ArrowRight / ArrowLeft / Home / End 循环切换', async () => {
    const items = [
      { value: 'a', label: 'A' },
      { value: 'b', label: 'B' },
      { value: 'c', label: 'C' },
    ]
    const w = mount(NtTabs, { props: { modelValue: 'a', items } })
    const btns = w.findAll('[role="tab"]')
    await btns[0].trigger('keydown', { key: 'ArrowRight' })
    expect(w.emitted('update:modelValue')?.[0]).toEqual(['b'])
    await btns[0].trigger('keydown', { key: 'End' })
    expect(w.emitted('update:modelValue')?.[1]).toEqual(['c'])
    await btns[0].trigger('keydown', { key: 'ArrowLeft' })
    expect(w.emitted('update:modelValue')?.[2]).toEqual(['c'])
  })

  it('NtSegmented 支持 ArrowRight / ArrowLeft / Home / End 键盘导航', async () => {
    const options = [
      { value: '1m', label: '1分' },
      { value: '5m', label: '5分' },
      { value: '1d', label: '日K' },
    ]
    const w = mount(NtSegmented, { props: { modelValue: '1m', options } })
    const btns = w.findAll('[role="radio"]')
    await btns[0].trigger('keydown', { key: 'ArrowRight' })
    expect(w.emitted('update:modelValue')?.[0]).toEqual(['5m'])
    await btns[0].trigger('keydown', { key: 'End' })
    expect(w.emitted('update:modelValue')?.[1]).toEqual(['1d'])
    await btns[2].trigger('keydown', { key: 'Home' })
    expect(w.emitted('update:modelValue')?.[2]).toEqual(['1m'])
  })

  it('NtInput invalid=true 挂 aria-invalid 与 role="alert" 错误提示', () => {
    const w = mount(NtInput, { props: { modelValue: '', invalid: true, hint: '价格超出价格笼子' } })
    expect(w.find('input').attributes('aria-invalid')).toBe('true')
    const hint = w.find('.nt-input__hint')
    expect(hint.attributes('role')).toBe('alert')
    expect(hint.classes()).toContain('nt-input__hint--invalid')
  })

  it('NtSecretText revealable=false 隐藏切明文钮；unset=true 显「—」永不与「•••」混用', () => {
    const writeOnly = mount(NtSecretText, { props: { text: 'secret', revealable: false, tail: 'a1b2' } })
    expect(writeOnly.find('.nt-secret-text').text()).toBe('••••a1b2')
    expect(writeOnly.find('.nt-secret-btn').exists()).toBe(false)

    const unset = mount(NtSecretText, { props: { text: '', unset: true } })
    expect(unset.attributes('data-state')).toBe('unset')
    expect(unset.find('.nt-secret-text').text()).toBe('—')
    expect(unset.find('.nt-secret-btn').exists()).toBe(false)
  })

  it('status-map 第十五批完整中文状态词表查询可用且册外安全返回 null', () => {
    expect(statusOf('autopilot.l0')).toEqual({ text: 'L0 急停锁定', tone: 'danger' })
    expect(statusOf('playbook.pb1')).toEqual({ text: 'PB1 指数熔断降仓', tone: 'danger' })
    expect(statusOf('lifecycle.live')).toEqual({ text: '实盘运行', tone: 'success' })
    expect(statusOf('plan.pending_auth')).toEqual({ text: '待授权', tone: 'warn' })
    expect(autopilotStatusEntry('L2')?.text).toBe('L2 半自动协同')
    expect(playbookStatusEntry('PB6')?.tone).toBe('danger')
    expect(lifecycleStatusEntry('admitted')?.text).toBe('已准入')
    expect(planStatusEntry('armed')?.text).toBe('已布防')
    expect(planStatusEntry('unknown_state')).toBeNull()
  })
})
