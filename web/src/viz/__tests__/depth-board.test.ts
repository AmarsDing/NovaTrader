import { afterEach, describe, expect, it } from 'vitest'
import { mount, type VueWrapper } from '@vue/test-utils'
import NtMissing from '@/ui/NtMissing.vue'
import { buildSyntheticDepth } from '../depth-synth'
import NtDepthBoard, { type DepthActiveOrder } from '../NtDepthBoard.vue'

const wrappers: VueWrapper[] = []

afterEach(() => {
  while (wrappers.length) wrappers.pop()?.unmount()
})

describe('buildSyntheticDepth：最近价阶梯合成', () => {
  it('常规模块：上下各五档，按 tick 累进，不伪造挂单量', () => {
    const depth = buildSyntheticDepth(10.35, { symbol: '600519.SH', preClose: 10 })
    expect(depth).not.toBeNull()
    expect(depth?.asks.map((l) => l.price)).toEqual([10.36, 10.37, 10.38, 10.39, 10.4])
    expect(depth?.bids.map((l) => l.price)).toEqual([10.34, 10.33, 10.32, 10.31, 10.3])
    expect(depth?.asks.every((l) => l.volume === null)).toBe(true)
    expect(depth?.bids.every((l) => l.volume === null)).toBe(true)
  })

  it('临近涨停封顶：只出到封板价（含封板价本身）', () => {
    const depth = buildSyntheticDepth(10.09, { symbol: '600519.SH', preClose: 9.2 })
    expect(depth?.asks.map((l) => l.price)).toEqual([10.1, 10.11, 10.12])
    const growth = buildSyntheticDepth(11.98, { symbol: '300750.SZ', preClose: 10 })
    expect(growth?.asks.map((l) => l.price)).toEqual([11.99, 12])
  })

  it('封涨停时卖侧为空、买侧照出；封跌停镜像', () => {
    const up = buildSyntheticDepth(11, { symbol: '600519.SH', preClose: 10 })
    expect(up?.asks).toEqual([])
    expect(up?.bids.map((l) => l.price)).toEqual([10.99, 10.98, 10.97, 10.96, 10.95])
    const down = buildSyntheticDepth(9, { symbol: '600519.SH', preClose: 10 })
    expect(down?.bids).toEqual([])
    expect(down?.asks.map((l) => l.price)).toEqual([9.01, 9.02, 9.03, 9.04, 9.05])
  })

  it('缺昨收不做封顶；自定义 tick；无效最近价返回 null', () => {
    const free = buildSyntheticDepth(5.11, { symbol: '' })
    expect(free?.asks.map((l) => l.price)).toEqual([5.12, 5.13, 5.14, 5.15, 5.16])
    const ticked = buildSyntheticDepth(10, { tick: 0.05 })
    expect(ticked?.asks.map((l) => l.price)).toEqual([10.05, 10.1, 10.15, 10.2, 10.25])
    expect(buildSyntheticDepth(null, {})).toBeNull()
    expect(buildSyntheticDepth(0, {})).toBeNull()
    expect(buildSyntheticDepth(Number.NaN, {})).toBeNull()
  })
})

describe('NtDepthBoard 合成兜底渲染', () => {
  it('双边无档且有最近价 → 合成阶梯 + 「合成·待数据」标注，量柱不渲染，委比/委差显 NtMissing', () => {
    const wrapper = mount(NtDepthBoard, {
      props: { lastPrice: 10.35, symbol: '600519.SH', preClose: 10 },
    })
    wrappers.push(wrapper)
    expect(wrapper.find('.nt-depth__tag').exists()).toBe(true)
    expect(wrapper.find('.nt-depth__tag').text()).toBe('合成·待数据')
    expect(wrapper.find('.nt-depth__last').text()).toBe('10.35')
    const rows = wrapper.findAll('.nt-depth__row')
    expect(rows).toHaveLength(10)
    expect(rows.every((row) => row.classes().includes('nt-depth__row--syn'))).toBe(true)
    expect(rows[0].find('.nt-depth__price').text()).toBe('10.40')
    expect(rows[4].find('.nt-depth__price').text()).toBe('10.36')
    expect(rows[5].find('.nt-depth__price').text()).toBe('10.34')
    expect(wrapper.findAll('.nt-depth__bar')).toHaveLength(0)
    expect(wrapper.findAllComponents(NtMissing)).toHaveLength(2)
    expect(wrapper.find('.nt-depth__balance-bid').exists()).toBe(false)
    expect(wrapper.text()).toContain('—')
  })

  it('封涨停：卖侧空档，只画买侧且不越过封板价', () => {
    const wrapper = mount(NtDepthBoard, {
      props: { lastPrice: 11, symbol: '600519.SH', preClose: 10 },
    })
    wrappers.push(wrapper)
    expect(wrapper.text()).not.toContain('11.01')
    expect(wrapper.text()).toContain('10.99')
    expect(wrapper.findAll('.nt-depth__row')).toHaveLength(5)
  })

  it('已有真实档位 → 完全不合成（不混真/合），量柱与委比委差正常计算', () => {
    const wrapper = mount(NtDepthBoard, {
      props: {
        lastPrice: 10.35,
        preClose: 10,
        symbol: '600519.SH',
        asks: [
          { price: 10.36, volume: 120 },
          { price: 10.37, volume: 60 },
        ],
        bids: [
          { price: 10.34, volume: 200 },
          { price: 10.33, volume: 100 },
        ],
      },
    })
    wrappers.push(wrapper)
    expect(wrapper.find('.nt-depth__tag').exists()).toBe(false)
    expect(wrapper.findAll('.nt-depth__bar')).toHaveLength(4)
    // 卖盘倒序渲染：首行是卖二(60, 50%)，次行是卖一(120, 100%)
    const bars = wrapper.findAll('.nt-depth__bar')
    expect(bars[0].attributes('style')).toContain('width: 50%')
    expect(bars[1].attributes('style')).toContain('width: 100%')
    // 买盘正序渲染：首行是买一(200, 100%)，次行是买二(100, 50%)
    expect(bars[2].attributes('style')).toContain('width: 100%')
    expect(bars[3].attributes('style')).toContain('width: 50%')
    expect(wrapper.findAll('.nt-depth__vol')[1].text()).toBe('120')

    // 委比 = (300 - 180) / 480 = +25.00%，委差 = +120
    const vals = wrapper.findAll('.nt-depth__metric-val')
    expect(vals[0].text()).toBe('+25.00%')
    expect(vals[0].classes()).toContain('up')
    expect(vals[1].text()).toBe('+120')
    expect(vals[1].classes()).toContain('up')
    expect(wrapper.find('.nt-depth__balance-bid').attributes('style')).toContain('width: 62.5%')
    expect(wrapper.find('.nt-depth__balance-ask').attributes('style')).toContain('width: 37.5%')
  })

  it('卖压占优时委比委差染 down（绿）', () => {
    const wrapper = mount(NtDepthBoard, {
      props: {
        symbol: '600519.SH',
        asks: [{ price: 10.36, volume: 300 }],
        bids: [{ price: 10.34, volume: 100 }],
      },
    })
    wrappers.push(wrapper)
    const vals = wrapper.findAll('.nt-depth__metric-val')
    expect(vals[0].text()).toBe('-50.00%')
    expect(vals[0].classes()).toContain('down')
    expect(vals[1].text()).toBe('-200')
    expect(vals[1].classes()).toContain('down')
  })

  it('既无档也无最近价 → 纯空态，委比/委差显 NtMissing', () => {
    const wrapper = mount(NtDepthBoard)
    wrappers.push(wrapper)
    expect(wrapper.find('.nt-depth__mid').text()).toBe('—')
    expect(wrapper.findAll('.nt-depth__row')).toHaveLength(0)
    expect(wrapper.find('.nt-depth__tag').exists()).toBe(false)
    expect(wrapper.findAllComponents(NtMissing)).toHaveLength(2)
  })
})

describe('NtDepthBoard 3 位小数精度与己方挂单撤单徽标', () => {
  it('ETF（510300.SH）与可转债（113050.SH）按 pricePrecision 展示 3 位小数', () => {
    const etf = mount(NtDepthBoard, {
      props: {
        symbol: '510300.SH',
        asks: [{ price: 3.852, volume: 500 }],
        bids: [{ price: 3.851, volume: 700 }],
      },
    })
    wrappers.push(etf)
    expect(etf.findAll('.nt-depth__price').map((el) => el.text())).toEqual(['3.852', '3.851'])

    const cb = mount(NtDepthBoard, {
      props: {
        symbol: '113050.SH',
        asks: [{ price: 121.3, volume: 20 }],
        bids: [{ price: 121.255, volume: 30 }],
      },
    })
    wrappers.push(cb)
    expect(cb.findAll('.nt-depth__price').map((el) => el.text())).toEqual(['121.300', '121.255'])
  })

  it('activeOrders 在匹配买卖价位行显示己方挂单徽标，点击一键撤单且不误触 pick-price', async () => {
    const orders: DepthActiveOrder[] = [
      { id: 'ord-s1', side: 'sell', price: 3.852, qty: 200, status: 'submitted' },
      { id: 'ord-b1', side: 'buy', price: 3.851, qty: 400, status: 'partial' },
      // 已成交终态单不应显示
      { id: 'ord-done', side: 'buy', price: 3.851, qty: 100, status: 'filled' },
    ]
    const wrapper = mount(NtDepthBoard, {
      props: {
        symbol: '510300.SH',
        pickable: true,
        asks: [{ price: 3.852, volume: 500 }],
        bids: [{ price: 3.851, volume: 700 }],
        activeOrders: orders,
      },
    })
    wrappers.push(wrapper)

    const badges = wrapper.findAll('.nt-depth__order-badge')
    expect(badges).toHaveLength(2)
    expect(badges[0].text()).toContain('己 200')
    expect(badges[1].text()).toContain('己 400')

    // 点击撤单徽标触发 cancel-order 且不触发行的 pick-price
    await badges[1].trigger('click')
    expect(wrapper.emitted('cancel-order')).toHaveLength(1)
    expect(wrapper.emitted('cancel-order')?.[0]?.[0]).toEqual(orders[1])
    expect(wrapper.emitted('pick-price')).toBeUndefined()

    // 点击行本身照常触发 pick-price
    await wrapper.findAll('.nt-depth__row')[0].trigger('click')
    expect(wrapper.emitted('pick-price')).toEqual([[3.852, 'buy']])
  })

  it('合成盘口不挂己方订单徽标', () => {
    const wrapper = mount(NtDepthBoard, {
      props: {
        lastPrice: 10.35,
        symbol: '600519.SH',
        preClose: 10,
        activeOrders: [{ id: 'ord-1', side: 'buy', price: 10.34, qty: 100 }],
      },
    })
    wrappers.push(wrapper)
    expect(wrapper.findAll('.nt-depth__order-badge')).toHaveLength(0)
  })
})

describe('NtDepthBoard 机构级深度增强（昨收着色 · 累计深度 · 同尺度 · 价差% · 万手压缩 · ETF 0.001 合成）', () => {
  it('depth-synth 对 ETF/可转债自动使用 pricePrecision 对应的 0.001 tick', () => {
    const etfDepth = buildSyntheticDepth(3.851, { symbol: '510300.SH', preClose: 3.85 })
    expect(etfDepth?.asks.map((l) => l.price)).toEqual([3.852, 3.853, 3.854, 3.855, 3.856])
    expect(etfDepth?.bids.map((l) => l.price)).toEqual([3.85, 3.849, 3.848, 3.847, 3.846])

    const cbDepth = buildSyntheticDepth(121.3, { symbol: '113050.SH', preClose: 120 })
    expect(cbDepth?.asks[0]?.price).toBe(121.301)
    expect(cbDepth?.bids[0]?.price).toBe(121.299)
  })

  it('价格相对 preClose 着色（> 昨收 up、< 昨收 down、== 昨收中性）；缺 preClose 保持中性', () => {
    const wrapper = mount(NtDepthBoard, {
      props: {
        symbol: '600519.SH',
        preClose: 10,
        lastPrice: 10,
        asks: [
          { price: 10.01, volume: 100 },
          { price: 10.02, volume: 100 },
        ],
        bids: [
          { price: 10, volume: 100 },
          { price: 9.99, volume: 100 },
        ],
      },
    })
    wrappers.push(wrapper)
    const prices = wrapper.findAll('.nt-depth__price')
    // 卖2(10.02) > 10 -> up, 卖1(10.01) > 10 -> up, 买1(10.00) == 10 -> flat, 买2(9.99) < 10 -> down
    expect(prices[0].classes()).toContain('up')
    expect(prices[1].classes()).toContain('up')
    expect(prices[2].classes()).not.toContain('up')
    expect(prices[2].classes()).not.toContain('down')
    expect(prices[3].classes()).toContain('down')

    const noRef = mount(NtDepthBoard, {
      props: {
        symbol: '600519.SH',
        asks: [{ price: 10.01, volume: 100 }],
        bids: [{ price: 9.99, volume: 100 }],
      },
    })
    wrappers.push(noRef)
    for (const p of noRef.findAll('.nt-depth__price')) {
      expect(p.classes()).not.toContain('up')
      expect(p.classes()).not.toContain('down')
    }
  })

  it('depthMode="cumulative" 与 sharedScale=true 正确计算累计量柱及双侧同尺度宽度', () => {
    const wrapper = mount(NtDepthBoard, {
      props: {
        symbol: '600519.SH',
        preClose: 10,
        depthMode: 'cumulative',
        sharedScale: true,
        asks: [
          { price: 10.01, volume: 100 },
          { price: 10.02, volume: 100 },
        ],
        bids: [
          { price: 10, volume: 200 },
          { price: 9.99, volume: 200 },
        ],
      },
    })
    wrappers.push(wrapper)
    // asks cumulative: ask1=100, ask2=200 (display reversed: [200, 100])
    // bids cumulative: bid1=200, bid2=400
    // sharedScale max = 400 -> ask2=50%, ask1=25%, bid1=50%, bid2=100%
    const bars = wrapper.findAll('.nt-depth__bar')
    expect(bars[0].attributes('style')).toContain('width: 50%')
    expect(bars[1].attributes('style')).toContain('width: 25%')
    expect(bars[2].attributes('style')).toContain('width: 50%')
    expect(bars[3].attributes('style')).toContain('width: 100%')
  })

  it('展示价差百分比、买卖五档合计数及 10 万手以上紧凑格式', () => {
    const wrapper = mount(NtDepthBoard, {
      props: {
        symbol: '600519.SH',
        preClose: 10,
        asks: [{ price: 10.01, volume: 125_000 }],
        bids: [{ price: 10, volume: 250_000 }],
      },
    })
    wrappers.push(wrapper)
    expect(wrapper.find('.nt-depth__spread').text()).toBe('价差 0.01 · 0.10%')
    const vols = wrapper.findAll('.nt-depth__vol').map((v) => v.text())
    expect(vols).toEqual(['12.5万', '25.0万'])
    expect(wrapper.find('.nt-depth__totals').text()).toContain('买五 25.0万')
    expect(wrapper.find('.nt-depth__totals').text()).toContain('卖五 12.5万')
  })

  it('compact 属性启用紧凑行高样式，默认关闭以保持标准定格不变', () => {
    const standard = mount(NtDepthBoard, {
      props: { symbol: '600519.SH', asks: [{ price: 10.01, volume: 100 }], bids: [{ price: 10, volume: 100 }] },
    })
    wrappers.push(standard)
    expect(standard.find('.nt-depth').classes()).not.toContain('nt-depth--compact')

    const compact = mount(NtDepthBoard, {
      props: {
        symbol: '600519.SH',
        compact: true,
        asks: [{ price: 10.01, volume: 100 }],
        bids: [{ price: 10, volume: 100 }],
      },
    })
    wrappers.push(compact)
    expect(compact.find('.nt-depth').classes()).toContain('nt-depth--compact')
  })
})
