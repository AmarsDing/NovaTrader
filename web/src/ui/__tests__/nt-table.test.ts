/**
 * NtTable Pro 合约测试：
 *  - 默认路径（≤80 行、无 sortable/tableId）DOM 与基线一致：无排序指示器、无 tabindex/aria-sort、无 spacer；
 *  - 排序三态循环 升→降→还原、切列从升序起、空值恒排尾、同值保原序、compare 自定义、受控/非受控两模式；
 *  - 自动虚拟滚动（> 80 行自动启用，同时保留显式 virtual=true/false 开关）；
 *  - flash: 'price' | 'diff' 300ms 语义红绿闪烁，data-motion="reduced" 抑制；
 *  - kind: 'sparkline' 渲染内联 NtSparkline；
 *  - row-dblclick / row-contextmenu / selectedKey 行选中态；
 *  - 表头列显隐菜单（NtContextMenu）按 tableId 持久化至 localStorage。
 */
import { mount } from '@vue/test-utils'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { nextTick } from 'vue'
import NtTable, { type NtTableColumn } from '../NtTable.vue'
import { windowRange } from '../useVirtualRows'

interface Row {
  id: string
  symbol: string
  price: number | null
  diff?: number | null
  volume: number
  trend?: (number | null)[]
  [key: string]: unknown
}

const rows: Row[] = [
  { id: 'a', symbol: '600519.SH', price: 1700, diff: 1.5, volume: 300, trend: [1680, 1690, 1700] },
  { id: 'b', symbol: '000001.SZ', price: null, diff: -0.5, volume: 100, trend: [12, 11.8, 11.5] },
  { id: 'c', symbol: '300750.SZ', price: 180, diff: 0, volume: 200, trend: [] },
]

function cols(extra?: Partial<NtTableColumn<Row>>): NtTableColumn<Row>[] {
  return [
    { key: 'symbol', title: '证券' },
    { key: 'price', title: '价格', align: 'right', sortable: true, ...extra },
    { key: 'volume', title: '数量', align: 'right', sortable: true },
  ]
}

function bodyText(w: ReturnType<typeof mount>): string[] {
  return w.findAll('tbody tr:not(.nt-table__spacer)').map((tr) => tr.text())
}

afterEach(() => {
  vi.useRealTimers()
  document.documentElement.removeAttribute('data-motion')
  document.documentElement.removeAttribute('data-visual-quality')
  document.body.innerHTML = ''
  localStorage.clear()
})

describe('NtTable 默认路径兼容', () => {
  it('无 sortable 列且 ≤80 行时表头与基线一致：无指示器/无 tabindex/无 aria-sort/无列按钮', () => {
    const plain: NtTableColumn<Row>[] = [
      { key: 'symbol', title: '证券' },
      { key: 'price', title: '价格', align: 'right' },
    ]
    const w = mount(NtTable<Row>, { props: { columns: plain, rows } })
    const ths = w.findAll('th')
    expect(ths).toHaveLength(2)
    expect(w.find('.nt-table__sort').exists()).toBe(false)
    expect(w.find('.nt-table__col-btn').exists()).toBe(false)
    expect(ths[0].attributes('tabindex')).toBeUndefined()
    expect(ths[0].attributes('aria-sort')).toBeUndefined()
    expect(w.findAll('tbody tr')).toHaveLength(3)
    expect(w.find('.nt-table__spacer').exists()).toBe(false)
  })

  it('空态默认行与基线一致', () => {
    const w = mount(NtTable<Row>, { props: { columns: cols(), rows: [] } })
    expect(w.get('.nt-table__empty').text()).toBe('暂无数据')
  })

  it('数值单元格自动应用 mono 类保障 tabular-nums 对齐，缺值显 —', () => {
    const plain: NtTableColumn<Row>[] = [
      { key: 'symbol', title: '证券' },
      { key: 'price', title: '价格' },
    ]
    const w = mount(NtTable<Row>, { props: { columns: plain, rows } })
    const trs = w.findAll('tbody tr')
    expect(trs[0].findAll('td')[1].classes()).toContain('mono')
    expect(trs[1].findAll('td')[1].text()).toBe('—')
  })
})

describe('NtTable 列排序', () => {
  it('点击表头按 升序 → 降序 → 还原 循环并外发 sort-change', async () => {
    const w = mount(NtTable<Row>, { props: { columns: cols(), rows } })
    const priceTh = w.findAll('th')[1]
    await priceTh.trigger('click')
    expect(bodyText(w)[0]).toContain('300750') // 180 升序最小（null 排尾）
    await priceTh.trigger('click')
    expect(bodyText(w)[0]).toContain('600519') // 1700 降序最大
    await priceTh.trigger('click')
    expect(bodyText(w)[0]).toContain('600519') // 还原原序
    const ev = w.emitted('sort-change')!
    expect(ev).toHaveLength(3)
    expect(ev[0]).toEqual(['price', 'asc'])
    expect(ev[1]).toEqual(['price', 'desc'])
    expect(ev[2]).toEqual(['price', ''])
  })

  it('空值（null 或空串）升序降序都恒排尾', async () => {
    const w = mount(NtTable<Row>, { props: { columns: cols(), rows } })
    const priceTh = w.findAll('th')[1]
    await priceTh.trigger('click')
    let text = bodyText(w)
    expect(text[text.length - 1]).toContain('000001')
    await priceTh.trigger('click')
    text = bodyText(w)
    expect(text[text.length - 1]).toContain('000001')
  })

  it('切换到另一列从升序重新开始', async () => {
    const w = mount(NtTable<Row>, { props: { columns: cols(), rows } })
    await w.findAll('th')[1].trigger('click')
    await w.findAll('th')[2].trigger('click')
    expect(bodyText(w)[0]).toContain('000001')
    expect(w.emitted('sort-change')!.at(-1)).toEqual(['volume', 'asc'])
  })

  it('同值保持原序（索引决胜）', async () => {
    const tie: Row[] = [
      { id: 'x', symbol: 'A', price: 10, volume: 1 },
      { id: 'y', symbol: 'B', price: 10, volume: 2 },
    ]
    const w = mount(NtTable<Row>, { props: { columns: cols(), rows: tie } })
    await w.findAll('th')[1].trigger('click')
    expect(bodyText(w)[0]).toContain('A')
  })

  it('自定义 compare 生效', async () => {
    const byLen: NtTableColumn<Row>[] = [
      { key: 'symbol', title: '证券', sortable: true, compare: (a, b) => a.symbol.length - b.symbol.length },
    ]
    const w = mount(NtTable<Row>, { props: { columns: byLen, rows } })
    await w.find('th').trigger('click')
    expect(w.emitted('sort-change')![0]).toEqual(['symbol', 'asc'])
  })

  it('受控模式：内部不改状态，显示跟随 props', async () => {
    const w = mount(NtTable<Row>, {
      props: { columns: cols(), rows, sortKey: 'price', sortDir: 'desc' as const },
    })
    expect(bodyText(w)[0]).toContain('600519')
    await w.findAll('th')[1].trigger('click')
    expect(w.emitted('sort-change')!.at(-1)).toEqual(['price', ''])
    expect(bodyText(w)[0]).toContain('600519')
  })

  it('aria-sort 与键盘：Enter/Space 触发，非 sortable 列无 aria-sort', async () => {
    const w = mount(NtTable<Row>, { props: { columns: cols(), rows } })
    const ths = w.findAll('th')
    expect(ths[0].attributes('aria-sort')).toBeUndefined()
    expect(ths[1].attributes('aria-sort')).toBe('none')
    expect(ths[1].attributes('tabindex')).toBe('0')
    await ths[1].trigger('keydown.enter')
    expect(ths[1].attributes('aria-sort')).toBe('ascending')
    await ths[1].trigger('keydown.space')
    expect(w.emitted('sort-change')).toHaveLength(2)
  })
})

describe('useVirtualRows windowRange 纯计算', () => {
  it('基本窗口：scrollTop/viewport 求可视范围并含 overscan', () => {
    const { start, end } = windowRange(260, 260, 100, 26, 6)
    expect(start).toBe(4)
    expect(end).toBe(26)
  })

  it('顶部与底部夹紧', () => {
    expect(windowRange(0, 260, 100, 26, 6)).toEqual({ start: 0, end: 16 })
    expect(windowRange(99999, 260, 100, 26, 6)).toEqual({ start: 84, end: 100 })
  })

  it('空数据与非法行高退化为空窗', () => {
    expect(windowRange(0, 260, 0, 26)).toEqual({ start: 0, end: 0 })
    expect(windowRange(0, 260, 100, 0)).toEqual({ start: 0, end: 0 })
  })
})

describe('NtTable Pro 自动与显式虚拟滚动', () => {
  const makeRows = (n: number): Row[] =>
    Array.from({ length: n }, (_, i) => ({
      id: `r${i}`,
      symbol: `S${i}`,
      price: i,
      volume: i,
    }))

  it('不将空态 78px 当成数据行，299 行加载后首中末段都能覆盖视口', async () => {
    const bounds = vi.spyOn(HTMLTableRowElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLTableRowElement) {
      return { height: this.hasAttribute('data-row-index') ? 27 : 78 } as DOMRect
    })
    const height = vi.spyOn(Element.prototype, 'clientHeight', 'get').mockReturnValue(635)
    const w = mount(NtTable<Row>, { props: { columns: cols(), rows: [], virtual: true, height: '100%' } })
    try {
      await nextTick()
      await w.setProps({ rows: makeRows(299) })
      await nextTick()
      await nextTick()
      for (const offset of [0, 450, 3900, 299 * 27 - 635]) {
        w.element.scrollTop = offset
        await w.trigger('scroll')
        const rendered = w.findAll('tr[data-row-index]')
        expect(rendered.length).toBeGreaterThanOrEqual(24)
        expect(Number(rendered[0]!.attributes('data-row-index'))).toBeLessThanOrEqual(Math.floor(offset / 27))
        expect(Number(rendered.at(-1)!.attributes('data-row-index'))).toBeGreaterThanOrEqual(Math.ceil((offset + 635) / 27) - 1)
      }
    } finally {
      w.unmount()
      bounds.mockRestore()
      height.mockRestore()
    }
  })

  it('行数 > 80 且未传 virtual：自动启用虚拟滚动与 spacer', async () => {
    const w = mount(NtTable<Row>, {
      props: { columns: cols(), rows: makeRows(120), rowHeight: 26 },
    })
    await nextTick()
    const bodyRows = w.findAll('tbody tr:not(.nt-table__spacer)')
    expect(bodyRows.length).toBeLessThan(20)
    expect(bodyRows.length).toBeGreaterThan(0)
    expect(w.find('.nt-table__spacer').exists()).toBe(true)
    expect(w.find('.nt-table').classes()).toContain('nt-table--virtual')
  })

  it('行数 ≤ 80 且未传 virtual：保持全量渲染、无 spacer', () => {
    const w = mount(NtTable<Row>, { props: { columns: cols(), rows: makeRows(80) } })
    expect(w.findAll('tbody tr')).toHaveLength(80)
    expect(w.find('.nt-table__spacer').exists()).toBe(false)
  })

  it('显式 virtual=false：即使行数 > 80 也不启用虚拟滚动', () => {
    const w = mount(NtTable<Row>, { props: { columns: cols(), rows: makeRows(120), virtual: false } })
    expect(w.findAll('tbody tr')).toHaveLength(120)
    expect(w.find('.nt-table__spacer').exists()).toBe(false)
  })

  it('显式 virtual=true + height：即使 ≤80 行也按窗口渲染并应用指定高度', async () => {
    const w = mount(NtTable<Row>, {
      props: { columns: cols(), rows: makeRows(40), virtual: true, height: '260px', rowHeight: 26 },
    })
    await nextTick()
    expect(w.findAll('tbody tr:not(.nt-table__spacer)').length).toBeLessThan(20)
    expect(w.find('.nt-table__spacer').exists()).toBe(true)
    expect(w.find('.nt-table').attributes('style')).toContain('height: 260px')
  })

  it('排序与虚拟叠加：窗口取自排序后序列', async () => {
    const w = mount(NtTable<Row>, {
      props: { columns: cols(), rows: makeRows(200), virtual: true, height: '260px', rowHeight: 26 },
    })
    await nextTick()
    await w.findAll('th')[1].trigger('click')
    await w.findAll('th')[1].trigger('click')
    expect(bodyText(w)[0]).toContain('S199')
  })
})

describe('NtTable Pro flash 闪烁与 sparkline 列', () => {
  it('flash 列：首次加载不闪烁；数值上涨闪 up、下跌闪 down，300ms 后自动清除', async () => {
    vi.useFakeTimers()
    const flashCols: NtTableColumn<Row>[] = [
      { key: 'symbol', title: '证券' },
      { key: 'price', title: '现价', align: 'right', flash: 'price' },
      { key: 'diff', title: '涨跌', align: 'right', flash: 'diff' },
    ]
    const w = mount(NtTable<Row>, {
      props: {
        columns: flashCols,
        rows: [{ id: 'a', symbol: '600519.SH', price: 1700, diff: 1.0, volume: 100 }],
      },
    })
    await nextTick()
    expect(w.find('.nt-table__cell--flash-up').exists()).toBe(false)
    expect(w.find('.nt-table__cell--flash-down').exists()).toBe(false)

    // price 上涨 1700 → 1705, diff 下跌 1.0 → 0.5
    await w.setProps({
      rows: [{ id: 'a', symbol: '600519.SH', price: 1705, diff: 0.5, volume: 100 }],
    })
    await nextTick()
    const cells = w.findAll('tbody td')
    expect(cells[1].classes()).toContain('nt-table__cell--flash-up')
    expect(cells[2].classes()).toContain('nt-table__cell--flash-down')

    // 300ms 后自动清除闪烁类
    vi.advanceTimersByTime(300)
    await nextTick()
    expect(w.find('.nt-table__cell--flash-up').exists()).toBe(false)
    expect(w.find('.nt-table__cell--flash-down').exists()).toBe(false)
  })

  it('data-motion="reduced" 时抑制单元格闪烁动画', async () => {
    vi.useFakeTimers()
    document.documentElement.setAttribute('data-motion', 'reduced')
    const flashCols: NtTableColumn<Row>[] = [
      { key: 'symbol', title: '证券' },
      { key: 'price', title: '现价', align: 'right', flash: 'price' },
    ]
    const w = mount(NtTable<Row>, {
      props: { columns: flashCols, rows: [{ id: 'a', symbol: '600519.SH', price: 10, volume: 1 }] },
    })
    await w.setProps({ rows: [{ id: 'a', symbol: '600519.SH', price: 11, volume: 1 }] })
    await nextTick()
    expect(w.find('.nt-table__cell--flash-up').exists()).toBe(false)
  })

  it('kind="sparkline" 渲染内联 NtSparkline（涨红跌绿语义描边，缺数据时安全占位）', () => {
    const sparkCols: NtTableColumn<Row>[] = [
      { key: 'symbol', title: '证券' },
      { key: 'trend', title: '分时', kind: 'sparkline', sparkWidth: 64, sparkHeight: 18 },
    ]
    const w = mount(NtTable<Row>, { props: { columns: sparkCols, rows } })
    const svgs = w.findAll('svg.nt-spark')
    expect(svgs).toHaveLength(2)
    expect(svgs[0].find('polyline').attributes('stroke')).toBe('var(--nt-up)')
    expect(svgs[1].find('polyline').attributes('stroke')).toBe('var(--nt-down)')
    // 第三行空数组显示 NtSparkline 缺数据占位
    expect(w.findAll('.nt-spark__empty')).toHaveLength(1)
  })
})

describe('NtTable Pro 行交互与表头列显隐持久化', () => {
  it('发射 row-dblclick、row-contextmenu（阻止原生菜单）及 selectedKey 选中行态', async () => {
    const w = mount(NtTable<Row>, {
      props: { columns: cols(), rows, selectedKey: 'c', clickable: true },
    })
    const trs = w.findAll('tbody tr')
    expect(trs[2].classes()).toContain('nt-table__row--selected')
    expect(trs[2].attributes('aria-selected')).toBe('true')

    await trs[0].trigger('dblclick')
    expect(w.emitted('row-dblclick')?.[0]?.[0]).toEqual(rows[0])

    const ctxEv = new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: 150, clientY: 90 })
    trs[1].element.dispatchEvent(ctxEv)
    await nextTick()
    expect(ctxEv.defaultPrevented).toBe(true)
    expect(w.emitted('row-contextmenu')?.[0]?.[0]).toEqual(rows[1])
  })

  it('tableId 开启表头列显隐菜单并持久化到 localStorage，重挂后自动恢复', async () => {
    const tableCols: NtTableColumn<Row>[] = [
      { key: 'symbol', title: '证券', hideable: false },
      { key: 'price', title: '价格', align: 'right' },
      { key: 'volume', title: '数量', align: 'right' },
    ]
    const w = mount(NtTable<Row>, {
      props: { columns: tableCols, rows, tableId: 'positions-main' },
      attachTo: document.body,
    })

    // 右键表头打开列显隐菜单
    const thead = w.find('thead')
    await thead.trigger('contextmenu', { clientX: 200, clientY: 50 })
    await nextTick()

    const menuItems = [...document.querySelectorAll<HTMLButtonElement>('.nt-ctx__item')]
    expect(menuItems).toHaveLength(3)
    expect(menuItems[0].disabled).toBe(true) // hideable: false 锁定不可隐藏

    // 取消勾选「数量」列
    menuItems[2].click()
    await nextTick()

    expect(w.findAll('th').map((th) => th.text())).toEqual(['证券', '价格'])
    expect(w.emitted('columns-change')?.[0]).toEqual([['symbol', 'price']])
    expect(JSON.parse(localStorage.getItem('nt_table_cols:positions-main') || '[]')).toEqual(['volume'])
    w.unmount()

    // 重新挂载同 tableId，自动恢复隐藏状态
    const w2 = mount(NtTable<Row>, {
      props: { columns: tableCols, rows, tableId: 'positions-main' },
      attachTo: document.body,
    })
    expect(w2.findAll('th').map((th) => th.text())).toEqual(['证券', '价格'])

    // 点击「恢复全部列」清空持久化
    await w2.find('.nt-table__col-btn').trigger('click')
    await nextTick()
    expect(w2.find('.nt-table').classes()).toContain('nt-table--col-toggle')
    const resetBtn = [...document.querySelectorAll<HTMLButtonElement>('.nt-ctx__item')].find((b) =>
      b.textContent?.includes('恢复全部列'),
    )
    expect(resetBtn).toBeDefined()
    resetBtn!.click()
    await nextTick()
    expect(w2.findAll('th')).toHaveLength(3)
    expect(localStorage.getItem('nt_table_cols:positions-main')).toBeNull()

    // 再次点击列按钮（完整模拟 mousedown + click）可干净切换关闭菜单，不再先关后重开
    const colBtn = w2.find('.nt-table__col-btn')
    await colBtn.trigger('click')
    await nextTick()
    expect(document.querySelector('.nt-ctx')).not.toBeNull()

    colBtn.element.dispatchEvent(new MouseEvent('mousedown', { bubbles: true }))
    await nextTick()
    await colBtn.trigger('click')
    await nextTick()
    expect(document.querySelector('.nt-ctx')).toBeNull()
    w2.unmount()
  })
})
