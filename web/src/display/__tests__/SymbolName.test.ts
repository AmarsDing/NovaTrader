/**
 * SymbolName 组件（方案 §6.1，W1-T3 零 store 解耦 + FDC3 面板上下文路由）合同测试：
 * - 四模式渲染：inline 名称+裸六位 / stacked 名称上行代码下行 / compact 只名 / code 只码；
 * - 缺名显弱化「名称未返回」（数据纪律：禁空串冒充、禁拿代码冒充名称占位）；
 * - 点击经 shell-bridge.openSymbol 派发，自动解析外层 [data-nt-panel-id] 供 FDC3 联动与 Cockpit 承接；
 * - 挂载与换码经 shell-bridge.ensureSymbols 补名（normalizeCode 三市场归一）；
 * - 顺带钉住 NtTable kind:'symbol' 快捷列渲 SymbolName。
 */
import { mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { reactive } from 'vue'
import SymbolName from '../SymbolName.vue'
import NtTable, { type NtTableColumn } from '@/ui/NtTable.vue'
import { registerShellBridge, resetShellBridge, type SymbolSummary } from '@/ui/shell-bridge'
import { normalizeCode } from '@/utils/symbol'

const dict = reactive<Record<string, SymbolSummary>>({})
const openSymbolSpy = vi.fn()
const ensureSymbolsSpy = vi.fn()

function seed(items: Array<{ code: string; name: string }>) {
  for (const item of items) {
    const code = normalizeCode(item.code)
    dict[code] = { code, name: item.name, hasName: Boolean(item.name) }
  }
}

beforeEach(() => {
  for (const k of Object.keys(dict)) delete dict[k]
  openSymbolSpy.mockReset()
  ensureSymbolsSpy.mockReset()
  resetShellBridge()
  registerShellBridge({
    resolveSymbol: (code: string) => {
      const norm = normalizeCode(code)
      return dict[norm] ?? { code: norm, name: '', hasName: false }
    },
    ensureSymbols: ensureSymbolsSpy,
    openSymbol: openSymbolSpy,
  })
})

afterEach(() => {
  resetShellBridge()
  document.body.innerHTML = ''
})

describe('SymbolName 四模式渲染', () => {
  it('inline：名称 + 裸六位代码一行', () => {
    seed([{ code: '300750', name: '宁德时代' }])
    const wrapper = mount(SymbolName, { props: { code: '300750', mode: 'inline' } })
    expect(wrapper.classes()).toContain('sn--inline')
    expect(wrapper.find('.sn__name').text()).toBe('宁德时代')
    expect(wrapper.find('.sn__code').text()).toBe('300750')
  })

  it('stacked：名称行在上（主重）、代码行在下', () => {
    seed([{ code: '600519.SH', name: '贵州茅台' }])
    const wrapper = mount(SymbolName, { props: { code: '600519', mode: 'stacked' } })
    expect(wrapper.classes()).toContain('sn--stacked')
    const name = wrapper.find('.sn__name')
    const code = wrapper.find('.sn__code')
    expect(name.text()).toBe('贵州茅台')
    expect(code.text()).toBe('600519')
    expect(name.element.compareDocumentPosition(code.element) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  })

  it('compact：只显名称，不渲代码槽', () => {
    seed([{ code: '000001', name: '平安银行' }])
    const wrapper = mount(SymbolName, { props: { code: '000001', mode: 'compact' } })
    expect(wrapper.find('.sn__name').text()).toBe('平安银行')
    expect(wrapper.find('.sn__code').exists()).toBe(false)
  })

  it('code：只显 mono 代码（豁免位），无名称槽', () => {
    seed([{ code: '688981', name: '中芯国际' }])
    const wrapper = mount(SymbolName, { props: { code: '688981', mode: 'code' } })
    expect(wrapper.find('.sn__name').exists()).toBe(false)
    expect(wrapper.find('.sn__code').text()).toBe('688981')
  })
})

describe('SymbolName 缺名数据纪律', () => {
  it('名称未取到：名称槽显弱化「名称未返回」，不留空白、不拿代码冒充', () => {
    const wrapper = mount(SymbolName, { props: { code: '430047' } })
    expect(wrapper.find('.sn__name').text()).toBe('名称未返回')
    expect(wrapper.classes()).toContain('sn--noname')
    expect(wrapper.find('.sn__code').text()).toBe('430047')
    expect(wrapper.find('.sn__name').text()).not.toContain('430047')
  })

  it('compact 缺名同样显「名称未返回」', () => {
    const wrapper = mount(SymbolName, { props: { code: '830799', mode: 'compact' } })
    expect(wrapper.find('.sn__name').text()).toBe('名称未返回')
    expect(wrapper.classes()).toContain('sn--noname')
  })
})

describe('SymbolName 点击行为与 panelId 解析', () => {
  it('inline 默认可点：调用 shell-bridge.openSymbol 规范全码', async () => {
    const wrapper = mount(SymbolName, { props: { code: '300750' } })
    await wrapper.trigger('click')
    expect(openSymbolSpy).toHaveBeenCalledWith('300750.SZ', {
      source: 'SymbolName',
      panelId: undefined,
      f10: false,
    })
  })

  it('自动解析外层 [data-nt-panel-id] 传入 openSymbol（FDC3 联动组与 Cockpit 承接）', async () => {
    const host = document.createElement('div')
    host.setAttribute('data-nt-panel-id', 'panel-scanner-1')
    document.body.appendChild(host)

    const wrapper = mount(SymbolName, {
      props: { code: '600519', f10: true },
      attachTo: host,
    })
    await wrapper.trigger('click')
    expect(openSymbolSpy).toHaveBeenCalledWith('600519.SH', {
      source: 'SymbolName',
      panelId: 'panel-scanner-1',
      f10: true,
    })
    wrapper.unmount()
  })

  it('code 模式默认不可点：无 role/button 语义，点击不派发', async () => {
    const wrapper = mount(SymbolName, { props: { code: '600519', mode: 'code' } })
    expect(wrapper.attributes('role')).toBeUndefined()
    expect(wrapper.attributes('tabindex')).toBeUndefined()
    await wrapper.trigger('click')
    expect(openSymbolSpy).not.toHaveBeenCalled()
  })

  it('clickable=false 钉死不可点；clickable=true 可覆写 code 模式', async () => {
    const off = mount(SymbolName, { props: { code: '600519', clickable: false } })
    await off.trigger('click')
    expect(openSymbolSpy).not.toHaveBeenCalled()

    const on = mount(SymbolName, { props: { code: '600519', mode: 'code', clickable: true } })
    await on.trigger('click')
    expect(openSymbolSpy).toHaveBeenCalledWith('600519.SH', {
      source: 'SymbolName',
      panelId: undefined,
      f10: false,
    })
  })

  it('未注册桥接时静默降级不抛错，仍 emit select', async () => {
    resetShellBridge()
    const wrapper = mount(SymbolName, { props: { code: '000001' } })
    await wrapper.trigger('click')
    expect(wrapper.emitted('select')?.[0]).toEqual([
      '000001.SZ',
      { source: 'SymbolName', panelId: undefined, f10: false },
    ])
  })
})

describe('SymbolName 名称字典联动', () => {
  it('挂载与换码均调用 ensureSymbols 规范全码', async () => {
    const wrapper = mount(SymbolName, { props: { code: '920001' } })
    expect(ensureSymbolsSpy).toHaveBeenCalledWith(['920001.BJ'])
    await wrapper.setProps({ code: '000001' })
    expect(ensureSymbolsSpy).toHaveBeenCalledWith(['000001.SZ'])
  })
})

describe('NtTable kind:"symbol" 快捷列', () => {
  interface Row extends Record<string, unknown> {
    symbol: string
    last: number
  }

  it('cell 值按证券代码渲 SymbolName，其余列行为不变', () => {
    seed([{ code: '600519.SH', name: '贵州茅台' }])
    const columns: NtTableColumn<Row>[] = [
      { key: 'symbol', title: '证券', kind: 'symbol' },
      { key: 'last', title: '现价', align: 'right' },
    ]
    const wrapper = mount(NtTable<Row>, {
      props: { columns, rows: [{ symbol: '600519', last: 1705 }] },
    })
    const sn = wrapper.find('.sn')
    expect(sn.exists()).toBe(true)
    expect(sn.find('.sn__name').text()).toBe('贵州茅台')
    expect(sn.find('.sn__code').text()).toBe('600519')
    expect(wrapper.text()).toContain('1705')
  })

  it('具名槽仍可覆盖 symbol 列（槽位优先）', () => {
    seed([{ code: '600519.SH', name: '贵州茅台' }])
    const columns: NtTableColumn<Row>[] = [{ key: 'symbol', title: '证券', kind: 'symbol' }]
    const wrapper = mount(NtTable<Row>, {
      props: { columns, rows: [{ symbol: '600519', last: 0 }] },
      slots: { 'cell-symbol': `<span class="custom-cell">覆盖</span>` },
    })
    expect(wrapper.find('.custom-cell').exists()).toBe(true)
    expect(wrapper.find('.sn').exists()).toBe(false)
  })
})
