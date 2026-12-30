import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { nextTick } from 'vue'
import { mount, type VueWrapper } from '@vue/test-utils'
import * as echarts from 'echarts/core'
import type { CausalEdge, CausalNode } from '@/api/causal'
import NtCausalGraph from '../NtCausalGraph.vue'

const handlers = new Map<string, (params: unknown) => void>()

const mockChart = vi.hoisted(() => ({
  setOption: vi.fn(),
  clear: vi.fn(),
  resize: vi.fn(),
  dispose: vi.fn(),
  on: vi.fn((event: string, cb: (params: unknown) => void) => {
    handlers.set(event, cb)
  }),
}))

vi.mock('echarts/core', () => ({
  use: vi.fn(),
  init: vi.fn(() => mockChart),
}))

const NODES: CausalNode[] = [
  { id: 1, nodeKey: 'geo:hormuz', nodeType: 'chokepoint', name: '霍尔木兹海峡', aliases: [], validFrom: '2026-01-01', validTo: null },
  { id: 2, nodeKey: 'sector:oil', nodeType: 'sector', name: '油气开采', aliases: [], validFrom: '2026-01-01', validTo: null },
  { id: 3, nodeKey: 'sector:air', nodeType: 'sector', name: '航空运输', aliases: [], validFrom: '2026-01-01', validTo: null },
  { id: 4, nodeKey: 'sector:chem', nodeType: 'sector', name: '煤化工替代', aliases: [], validFrom: '2026-01-01', validTo: null },
]

const EDGES: CausalEdge[] = [
  {
    id: 101,
    srcNodeId: 1,
    dstNodeId: 2,
    srcKey: 'geo:hormuz',
    dstKey: 'sector:oil',
    srcName: '霍尔木兹海峡',
    dstName: '油气开采',
    relationType: 'supply_squeeze',
    polarity: 1,
    weight: 0.9,
    lagDays: 1,
    source: 'seed',
    confidence: 0.9,
    validFrom: '2026-01-01',
    validTo: null,
    recordedAt: '2026-01-01',
  },
  {
    id: 102,
    srcNodeId: 1,
    dstNodeId: 3,
    srcKey: 'geo:hormuz',
    dstKey: 'sector:air',
    srcName: '霍尔木兹海峡',
    dstName: '航空运输',
    relationType: 'cost_shock',
    polarity: -1,
    weight: 0.7,
    lagDays: 2,
    source: 'seed',
    confidence: 0.85,
    validFrom: '2026-01-01',
    validTo: null,
    recordedAt: '2026-01-01',
  },
  {
    id: 103,
    srcNodeId: 2,
    dstNodeId: 4,
    srcKey: 'sector:oil',
    dstKey: 'sector:chem',
    srcName: '油气开采',
    dstName: '煤化工替代',
    relationType: 'spillover',
    polarity: 0,
    weight: 0.5,
    lagDays: 3,
    source: 'llm',
    confidence: 0.7,
    validFrom: '2026-01-01',
    validTo: null,
    recordedAt: '2026-01-01',
  },
]

const wrappers: VueWrapper[] = []
let styleEl: HTMLStyleElement

beforeEach(() => {
  vi.clearAllMocks()
  handlers.clear()
  vi.stubGlobal('ResizeObserver', class { observe() {} disconnect() {} })
  styleEl = document.createElement('style')
  styleEl.textContent = `
    :root {
      --nt-up: #ff6561;
      --nt-down: #37b671;
      --nt-ai: #bc9dfb;
      --nt-accent: #5cc3ff;
      --nt-bg-2: #1c2735;
      --nt-border-2: #365e78;
      --nt-text-0: #f5f8fc;
      --nt-text-1: #dfe5ec;
      --nt-text-2: #aeb5bf;
      --nt-text-3: #9199a4;
    }
  `
  document.head.append(styleEl)
})

afterEach(() => {
  wrappers.splice(0).forEach((w) => w.unmount())
  styleEl.remove()
  document.body.innerHTML = ''
  vi.unstubAllGlobals()
})

describe('NtCausalGraph 1–3 跳因果传导图谱', () => {
  it('按极性编码受益/受损/外溢边色与权重线宽，并支持 1–3 跳过滤', async () => {
    const w = mount(NtCausalGraph, {
      props: {
        nodes: NODES,
        edges: EDGES,
        rootKey: 'geo:hormuz',
        maxHops: 3,
      },
    })
    wrappers.push(w)

    const opt = mockChart.setOption.mock.lastCall?.[0] as {
      series: { data: { id: string }[]; links: { id: string; lineStyle: { color: string; width: number } }[] }[]
    }
    expect(opt.series[0].data).toHaveLength(4)
    expect(opt.series[0].links).toHaveLength(3)

    const upLink = opt.series[0].links.find((l) => l.id === '101')!
    const dnLink = opt.series[0].links.find((l) => l.id === '102')!
    const aiLink = opt.series[0].links.find((l) => l.id === '103')!
    expect(upLink.lineStyle.color).toBe('#ff6561')
    expect(dnLink.lineStyle.color).toBe('#37b671')
    expect(aiLink.lineStyle.color).toBe('#bc9dfb')
    expect(upLink.lineStyle.width).toBeGreaterThan(aiLink.lineStyle.width)

    // 切换至 1 跳 → 仅保留霍尔木兹海峡与直接 1 跳（油气、航空），过滤 2 跳煤化工
    const segBtns = w.findAll('.nt-seg__item')
    await segBtns[0].trigger('click')
    await nextTick()
    expect(w.emitted('update:maxHops')?.[0]).toEqual([1])
    const opt1 = mockChart.setOption.mock.lastCall?.[0] as { series: { data: { id: string }[] }[] }
    expect(opt1.series[0].data.map((d) => d.id)).not.toContain('sector:chem')
  })

  it('点击节点派发 select-node，右键传导边弹出 NtContextMenu 支持禁用/调权及 Esc 关闭', async () => {
    const w = mount(NtCausalGraph, {
      props: { nodes: NODES, edges: EDGES, rootKey: 'geo:hormuz' },
      attachTo: document.body,
    })
    wrappers.push(w)

    handlers.get('click')?.({ dataType: 'node', data: { rawNode: NODES[1] } })
    expect(w.emitted('select-node')?.[0]).toEqual([NODES[1]])

    // 模拟 ECharts 右键传导边
    const preventDefault = vi.fn()
    handlers.get('contextmenu')?.({
      dataType: 'edge',
      data: { rawEdge: EDGES[0] },
      event: { event: { preventDefault, clientX: 120, clientY: 80 } },
    })
    await nextTick()
    await nextTick()
    expect(preventDefault).toHaveBeenCalledTimes(1)
    const menu = document.body.querySelector('[role="menu"]')
    expect(menu).not.toBeNull()
    expect(menu?.textContent).toContain('霍尔木兹海峡 → 油气开采')

    // 点击「禁用此传导边」
    const disableBtn = Array.from(document.body.querySelectorAll<HTMLButtonElement>('[role="menuitem"]')).find((el) =>
      el.textContent?.includes('禁用此传导边'),
    )
    expect(disableBtn).toBeDefined()
    disableBtn!.click()
    await nextTick()
    expect(w.emitted('disable-edge')?.[0]).toEqual([{ edge: EDGES[0], disabled: true }])
    expect(w.emitted('override-edge')?.[0]?.[0]).toMatchObject({ edge: EDGES[0], patch: { disable: true } })
    expect(document.body.querySelector('[role="menu"]')).toBeNull()

    // 再次右键并调整权重（设为中权重 0.60）
    handlers.get('contextmenu')?.({
      dataType: 'edge',
      data: { rawEdge: EDGES[1] },
      event: { event: { preventDefault, clientX: 100, clientY: 90 } },
    })
    await nextTick()
    await nextTick()
    const midWeightBtn = Array.from(document.body.querySelectorAll<HTMLButtonElement>('[role="menuitemcheckbox"]')).find((el) =>
      el.textContent?.includes('设为中权重'),
    )
    expect(midWeightBtn).toBeDefined()
    midWeightBtn!.click()
    await nextTick()
    expect(w.emitted('adjust-weight')?.[0]).toEqual([{ edge: EDGES[1], weight: 0.6 }])

    // 再次打开并用 Esc 关闭
    handlers.get('contextmenu')?.({
      dataType: 'edge',
      data: { rawEdge: EDGES[1] },
      event: { event: { preventDefault, clientX: 100, clientY: 90 } },
    })
    await nextTick()
    await nextTick()
    expect(document.body.querySelector('[role="menu"]')).not.toBeNull()
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await nextTick()
    expect(document.body.querySelector('[role="menu"]')).toBeNull()
  })

  it('无节点时渲染空态且不初始化 ECharts', () => {
    const w = mount(NtCausalGraph, { props: { nodes: [], edges: [] } })
    wrappers.push(w)
    expect(w.text()).toContain('暂无因果传导图谱')
    expect(mockChart.setOption).not.toHaveBeenCalled()
  })

  it('loading: true -> false 与 false -> true -> false 正确初始化、释放并重建 ECharts 实例', async () => {
    const initSpy = vi.mocked(echarts.init)
    const w = mount(NtCausalGraph, {
      props: { nodes: NODES, edges: EDGES, rootKey: 'geo:hormuz', loading: true },
    })
    wrappers.push(w)
    expect(initSpy).not.toHaveBeenCalled()
    expect(mockChart.setOption).not.toHaveBeenCalled()

    // true -> false：DOM 挂载后自动初始化
    await w.setProps({ loading: false })
    await nextTick()
    expect(initSpy).toHaveBeenCalledTimes(1)
    expect(mockChart.setOption).toHaveBeenCalledTimes(1)

    // false -> true：卸载释放旧实例防止挂在离屏 DOM
    await w.setProps({ loading: true })
    await nextTick()
    expect(mockChart.dispose).toHaveBeenCalledTimes(1)

    // true -> false：在新 DOM 节点上重新初始化
    await w.setProps({ loading: false })
    await nextTick()
    expect(initSpy).toHaveBeenCalledTimes(2)
    expect(mockChart.setOption).toHaveBeenCalledTimes(2)
  })

  it('tooltip HTML 转义节点与边名称防 XSS，且权重为 null 时菜单头显示 w=—', async () => {
    const xssNode: CausalNode = {
      ...NODES[0],
      name: '<img src=x onerror=alert(1)>海峡',
      nodeType: '<script>bad</script>',
    }
    const nullWeightEdge: CausalEdge = {
      ...EDGES[0],
      srcName: '<b>源</b>',
      dstName: '油气&化工',
      weight: null,
    }
    const w = mount(NtCausalGraph, {
      props: { nodes: [xssNode, NODES[1]], edges: [nullWeightEdge], rootKey: 'geo:hormuz' },
      attachTo: document.body,
    })
    wrappers.push(w)

    const opt = mockChart.setOption.mock.lastCall?.[0] as {
      tooltip: { formatter: (params: unknown) => string }
    }
    const nodeTip = opt.tooltip.formatter({ dataType: 'node', data: { rawNode: xssNode, hop: 0, propagatedScore: null } })
    expect(nodeTip).not.toContain('<img')
    expect(nodeTip).not.toContain('<script>')
    expect(nodeTip).toContain('&lt;img src=x onerror=alert(1)&gt;海峡')
    expect(nodeTip).toContain('&lt;script&gt;bad&lt;/script&gt;')

    const edgeTip = opt.tooltip.formatter({ dataType: 'edge', data: { rawEdge: nullWeightEdge } })
    expect(edgeTip).not.toContain('<b>')
    expect(edgeTip).toContain('&lt;b&gt;源&lt;/b&gt; → 油气&amp;化工')

    handlers.get('contextmenu')?.({
      dataType: 'edge',
      data: { rawEdge: nullWeightEdge },
      event: { event: { preventDefault: vi.fn(), clientX: 80, clientY: 60 } },
    })
    await nextTick()
    await nextTick()
    const menuText = document.body.querySelector('[role="menu"]')?.textContent ?? ''
    expect(menuText).toContain('w=—')
    expect(menuText).not.toContain('w=0.50')
  })

  it('密集图限行且关闭边标签，选择末端路径后立即入图并保留全部边', async () => {
    const destinations = Array.from({ length: 120 }, (_, i) => ({
      ...NODES[1]!, id: 100 + i, nodeKey: 'sector:' + i, name: '板块' + i,
    }))
    const edges = destinations.map((node, i) => ({
      ...EDGES[0]!, id: 300 + i, dstKey: node.nodeKey, dstNodeId: node.id,
    }))
    const w = mount(NtCausalGraph, { props: { nodes: [NODES[0]!, ...destinations], edges, readonly: true } })
    wrappers.push(w)
    const plot = () => (mockChart.setOption.mock.lastCall?.[0] as {
      series: { data: { id: string }[]; links: { label: { show: boolean } }[] }[]
    }).series[0]!
    expect(plot().data.length).toBeLessThanOrEqual(9)
    expect(plot().links.every((link) => !link.label.show)).toBe(true)
    expect(w.findAll('select option')).toHaveLength(121)
    await w.get('select').setValue('419')
    expect(plot().data.some((item) => item.id === 'sector:119')).toBe(true)
    expect(w.find('.graph-inspector__actions').exists()).toBe(false)
  })

  it('readonly 模式禁止右键边修改操作，自适应纵间距防止 >6 节点重叠，支持 height=100% 并派发 select-path', async () => {
    const denseNodes: CausalNode[] = [
      NODES[0]!,
      ...Array.from({ length: 8 }, (_, idx) => ({
        id: 10 + idx,
        nodeKey: `sector:s${idx}`,
        nodeType: 'sector',
        name: `传导板块${idx + 1}`,
        aliases: [],
        validFrom: '2026-01-01',
        validTo: null,
      })),
    ]
    const denseEdges: CausalEdge[] = denseNodes.slice(1).map((dst, idx) => ({
      ...EDGES[0]!,
      id: 200 + idx,
      dstNodeId: dst.id,
      dstKey: dst.nodeKey,
      dstName: dst.name,
    }))

    const w = mount(NtCausalGraph, {
      props: {
        nodes: denseNodes,
        edges: denseEdges,
        rootKey: 'geo:hormuz',
        readonly: true,
        height: '100%',
      },
      attachTo: document.body,
    })
    wrappers.push(w)

    expect(w.find('.nt-causal').classes()).toContain('is-fill-height')

    // 1 跳 8 个节点纵坐标相邻间距 >= 64px，避免标签重叠
    const opt = mockChart.setOption.mock.lastCall?.[0] as {
      tooltip: { formatter: (params: unknown) => string }
      series: { data: { id: string; hop: number; y: number }[] }[]
    }
    const hop1Ys = opt.series[0]!.data
      .filter((d) => d.hop === 1)
      .map((d) => d.y)
      .sort((a, b) => a - b)
    expect(hop1Ys).toHaveLength(8)
    for (let i = 1; i < hop1Ys.length; i++) {
      expect(hop1Ys[i]! - hop1Ys[i - 1]!).toBeGreaterThanOrEqual(64)
    }

    // readonly 提示文案不引导写操作
    const edgeTip = opt.tooltip.formatter({ dataType: 'edge', data: { rawEdge: denseEdges[0] } })
    expect(edgeTip).toContain('只读视图')
    expect(edgeTip).not.toContain('右键可禁用或调权')

    // readonly 右键边不弹出修改菜单
    handlers.get('contextmenu')?.({
      dataType: 'edge',
      data: { rawEdge: denseEdges[0] },
      event: { event: { preventDefault: vi.fn(), clientX: 80, clientY: 60 } },
    })
    await nextTick()
    expect(document.body.querySelector('[role="menu"]')).toBeNull()

    // 点击节点与边派发 select-path 含完整 pathKeys
    handlers.get('click')?.({ dataType: 'node', data: { rawNode: denseNodes[1] } })
    expect(w.emitted('select-path')?.[0]?.[0]).toMatchObject({
      kind: 'node',
      hop: 1,
      pathKeys: ['geo:hormuz', 'sector:s0'],
    })
    handlers.get('click')?.({ dataType: 'edge', data: { rawEdge: denseEdges[0] } })
    expect(w.emitted('select-path')?.[1]?.[0]).toMatchObject({
      kind: 'edge',
      pathKeys: ['geo:hormuz', 'sector:s0'],
    })
  })
})
