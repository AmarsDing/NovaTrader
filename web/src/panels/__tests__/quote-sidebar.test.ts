/**
 * 单券行情侧栏（P0 + 机构终端升级）：
 * - 恒随联动组 symbol store；头部 4 色联动组徽章；
 * - 已过期琥珀徽标 / WS 断开「非实时」/ 零值「未知」/ 五档盘口 + activeOrders 一键撤单；
 * - 1m WS bar 帧盘中累计量额 / 换手率 / 量比正确更新；
 * - 移除死占位「快讯」页签，verbose .nt-note 收归 NtHint；
 * - 离线经 withOfflineSettlement 收敛为 1 块干净离线状态而非 3 块堆叠报错。
 */
import { flushPromises, shallowMount, type VueWrapper } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import QuoteSidebar from '../market/quote-sidebar.panel.vue'
import NtDepthBoard from '@/viz/NtDepthBoard.vue'
import NtErrorGuide from '@/ui/NtErrorGuide.vue'
import NtFreshness from '@/ui/NtFreshness.vue'
import NtHint from '@/ui/NtHint.vue'
import { useSecurityStore } from '@/stores/security'
import { useSymbolStore } from '@/stores/symbol'
import { useTradeStore } from '@/stores/trade'
import { setPanelLinkGroup } from '@/workspace/panel-registry'
import { resetReachabilityState } from '@/utils/offline-guard'

const mock = vi.hoisted(() => ({
  quote: vi.fn(),
  timeline: vi.fn(),
  chip: vi.fn(),
  seats: vi.fn(),
  live: [] as boolean[],
  pushHandlers: [] as Array<(msg: unknown) => void>,
}))
/* W1/FE-M4：面板新增筹码/席位两卡——mock 补齐两接口；两卡三态渲染另有专项断言（见组末）。 */
vi.mock('@/api/market', () => ({
  getQuote: mock.quote,
  getChipDistribution: mock.chip,
  getSeatStats: mock.seats,
}))
vi.mock('@/api/intel', () => ({ timeline: mock.timeline }))
vi.mock('@/ws/hub', () => ({
  link: { health: 'ok', ws: 'open', sync: 'ready', lastAt: null, error: '' },
  subscribe: () => vi.fn(),
  onPush: (fn: (msg: unknown) => void) => {
    mock.pushHandlers.push(fn)
    return vi.fn()
  },
  isLive: () => mock.live[mock.live.length - 1] ?? true,
}))
vi.mock('@/ws/data-frame', () => ({
  dataFrame: {
    schedule: (_key: string, fn: () => void) => fn(),
    scheduleThrottled: (_key: string, _ms: number, fn: () => void) => fn(),
  },
}))
vi.mock('@/workspace/panel-bus', () => ({ consumePanelParams: () => undefined, onPanelParams: () => vi.fn() }))
vi.mock('@/workspace/inject', () => ({ getWorkbench: () => null }))

const QUOTE = {
  symbol: '600519.SH', name: '贵州茅台', market: 'SH', tradeStatus: 'SUSPEND',
  last: 1705, chg: -5, pctChg: -0.29, open: 1708, high: 1712, low: 1700, prevClose: 1710,
  volume: 21000, amount: 3.58e7, turnoverRate: 0, amplitude: 0,
  bid: [{ price: 1704.99, volume: 100 }, { price: 1704.98, volume: 200 }],
  ask: [{ price: 1705.01, volume: 120 }, { price: 1705.02, volume: 80 }],
  peTtm: 0, pb: 0, circMv: 0, totalMv: 0, limitUp: 1881, limitDown: 1539,
  noLimit: false, source: 'snap', asOf: '2026-10-19T10:30:00+08:00', stale: true, found: true,
}

let wrapper: VueWrapper | undefined

async function mountPanel() {
  wrapper = shallowMount(QuoteSidebar, { global: { renderStubDefaultSlot: true } })
  await flushPromises()
  return wrapper
}

beforeEach(() => {
  setActivePinia(createPinia())
  resetReachabilityState()
  setPanelLinkGroup('quote-sidebar', 'global')
  vi.resetAllMocks()
  mock.live.length = 0
  mock.pushHandlers.length = 0
  mock.quote.mockResolvedValue({ ...QUOTE })
  mock.timeline.mockResolvedValue({ items: [], sentiment: null })
  // 默认：筹码不可用（status≠ok 走 reason 显位）、席位无行——两卡不挡主链路断言。
  mock.chip.mockResolvedValue({ symbol: '600519.SH', status: 'not_meaningful', reason: '流通股本缺失，无法计算换手率', profit: null, avgCost: null, cost90Lo: null, cost90Hi: null, cost70Lo: null, cost70Hi: null, concentration90: null, concentration70: null, peakPrice: null, price: null, daysUsed: 0, cumTurnoverPct: 0, windowStart: '', windowEnd: '' })
  mock.seats.mockResolvedValue({ tradeDate: '2026-10-19', found: false, rows: [], asOf: '' })
})

describe('quote sidebar（视频落地 P0）', () => {
  it('恒随 store：停牌+已过期徽标、零值显未知、五档/涨跌停价渲染、手动查询不写 store', async () => {
    mock.live.push(true)
    await mountPanel()
    // 初始无当前证券：空态提示，不发请求。
    expect(wrapper!.text()).toContain('还没有当前证券')
    expect(mock.quote).not.toHaveBeenCalled()

    const store = useSymbolStore()
    store.setSymbol('600519', 'QL')
    await flushPromises()
    const text = wrapper!.text()
    expect(mock.quote).toHaveBeenCalledWith('600519.SH')
    expect(store.code).toBe('600519.SH')
    expect(store.name).toBe('贵州茅台')
    expect(text).toContain('1,705.00')
    expect(text).toContain('停牌')
    expect(text).toContain('已过期')
    expect(text).not.toContain('无涨跌幅')
    // PE-TTM/PB/换手/振幅为 0 → 未知；涨跌停价真实渲染。
    expect(text).toContain('未知')
    expect(text).toContain('1,881.00')
    expect(text).toContain('1,539.00')
    // B3：五档移交 NtDepthBoard（shallowMount 下桩化），断言接线——档位/侧标真传，卖1/买2 与价格渲染由组件自测担保。
    const board = wrapper!.findComponent(NtDepthBoard)
    expect(board.exists()).toBe(true)
    expect(board.props('sideLabels')).toBe(true)
    expect(board.props('asks')).toEqual(QUOTE.ask)
    expect(board.props('bids')).toEqual(QUOTE.bid)
    expect(text).not.toContain('合成·待数据')
    // WS 在线 → cut=false（非实时语义由 NtFreshness cut 唯一承载；shallowMount 下子件桩化，断言接线而非子件渲染）。
    expect(wrapper!.findComponent(NtFreshness).props('cut')).toBe(false)
    // 情报拉取成功但为空=真的「没有相关消息」（与「未返回」造假「读取中」区分开，数据纪律三态）。
    expect(text).toContain('没有相关消息。')
    // 死占位「快讯」（P1 待接入）与冗长 .nt-note 已被清除
    expect(text).not.toContain('P1 待接入')
    expect(wrapper!.findAll('.nt-note')).toHaveLength(0)
    // 头部 4 色联动组徽章
    expect(wrapper!.find('.link-indicator').text()).toContain('全局')
  })

  it('WS 断连 NtFreshness 收 cut（「断 ·」渲染由子件自测担保），ST 停牌外 noLimit 显「无涨跌幅」且涨跌停价显「无」', async () => {
    mock.live.push(false)
    mock.quote.mockResolvedValue({ ...QUOTE, tradeStatus: 'TRADE', noLimit: true, limitUp: 0, limitDown: 0 })
    await mountPanel()
    useSymbolStore().setSymbol('920001', 'QL')
    await flushPromises()
    const text = wrapper!.text()
    expect(wrapper!.findComponent(NtFreshness).props('cut')).toBe(true)
    expect(text).toContain('无涨跌幅')
    expect(text).not.toContain('1,881.00')
  })

  it('查无此券：错误提示与空态，不编造行情', async () => {
    mock.quote.mockResolvedValue({
      symbol: '000001.SZ', name: '', market: '', tradeStatus: '',
      last: 0, chg: 0, pctChg: 0, open: 0, high: 0, low: 0, prevClose: 0, volume: 0, amount: 0,
      turnoverRate: 0, amplitude: 0, bid: [], ask: [], peTtm: 0, pb: 0, circMv: 0, totalMv: 0,
      limitUp: 0, limitDown: 0, noLimit: false, source: '', asOf: '', stale: false, found: false,
    })
    await mountPanel()
    useSymbolStore().setSymbol('000001', 'QL')
    await flushPromises()
    // B3：错误文案改挂在 NtErrorGuide（shallowMount 下桩化），断言接线（props）而非子件渲染。
    expect(wrapper!.findComponent(NtErrorGuide).props('error')).toContain('还没有这只证券的行情')
    // found=false → source 空=无回退来源：盘口空态先说「行情未取到」，不冒充「快照不可用，按日线回退」（禁虚构）。
    expect(wrapper!.text()).toContain('行情未取到')
    expect(wrapper!.text()).not.toContain('按日线回退')
    // found=false → 所有字段行都是「未知」，不假渲染价格。
    expect(wrapper!.text()).not.toContain('0.00')
  })

  it('附录 B-2：52 周高/低携带则渲染区间，缺窗显「—」不虚构', async () => {
    mock.live.push(true)
    mock.quote.mockResolvedValue({ ...QUOTE, high52w: 1900, low52w: 900 })
    await mountPanel()
    useSymbolStore().setSymbol('600519', 'QL')
    await flushPromises()
    expect(wrapper!.text()).toContain('900.00 / 1,900.00')
  })

  it('情报三态：拉取失败显「消息未返回」，不永冒「读取中」也不冒充「没有相关消息」', async () => {
    mock.live.push(true)
    mock.timeline.mockRejectedValue(new Error('boom'))
    await mountPanel()
    useSymbolStore().setSymbol('600519', 'QL')
    await flushPromises()
    const text = wrapper!.text()
    expect(text).toContain('消息未返回，不能判断有无相关消息。')
    expect(text).not.toContain('没有相关消息。')
    expect(text).not.toContain('读取中……')
  })

  it('情报条目键盘可达：role=button + tabindex=0（B3 走查销号）', async () => {
    mock.live.push(true)
    mock.timeline.mockResolvedValue({
      items: [{ id: 'n1', time: '2026-10-27T09:30:00+08:00', title: '快讯一条' }],
      sentiment: null,
    })
    await mountPanel()
    useSymbolStore().setSymbol('600519', 'QL')
    await flushPromises()
    const li = wrapper!.find('.news li')
    expect(li.exists()).toBe(true)
    expect(li.attributes('role')).toBe('button')
    expect(li.attributes('tabindex')).toBe('0')
  })

  it('FE-M4/W1：筹码卡渲获利比例/成本区/筹码峰，席位卡渲胜率与均收（均收红涨绿跌）', async () => {
    mock.live.push(true)
    mock.chip.mockResolvedValue({
      symbol: '600519.SH', status: 'ok', reason: '', profit: 0.62, avgCost: 1500.5,
      cost90Lo: 1200, cost90Hi: 1800, cost70Lo: 1350, cost70Hi: 1680,
      concentration90: 0.2, concentration70: 0.11, peakPrice: 1550, price: 1705,
      daysUsed: 240, cumTurnoverPct: 230.5, windowStart: '2025-10-20', windowEnd: '2026-10-19',
    })
    mock.seats.mockResolvedValue({
      tradeDate: '2026-10-19', found: true, asOf: '2026-10-19',
      rows: [{ seat: '华泰证券深圳益田路', asOf: '2026-10-19', lookback: 60, sample: 12, sampleT5: 8,
        winRateT1: 0.62, avgRetT1: 0.032, medRetT1: null, winRateT5: 0.5, avgRetT5: -0.012, medRetT5: null, source: 'tdx' }],
    })
    await mountPanel()
    useSymbolStore().setSymbol('600519', 'QL')
    await flushPromises()
    const text = wrapper!.text()
    expect(text).toContain('获利比例')
    expect(text).toContain('62.00%')
    expect(text).toContain('1,200.00 – 1,800.00')
    expect(text).toContain('华泰证券深圳益田路')
    expect(text).toContain('T+1 胜率 62% · 均收 +3.20%')
    expect(text).toContain('T+5 胜率 50% · 均收 -1.20%')
    // 全市场口径以 NtBadge + NtHint 承载（不再堆叠冗长 .nt-note），不冒充个股关联
    expect(text).toContain('全市场龙虎榜')
    const hints = wrapper!.findAllComponents(NtHint).map((h) => String(h.props('text')))
    expect(hints.some((t) => t.includes('全市场龙虎榜口径'))).toBe(true)
    expect(wrapper!.findAll('.nt-note')).toHaveLength(0)
  })

  it('向 NtDepthBoard 传递当前标的 activeOrders 并支持一键撤单', async () => {
    mock.live.push(true)
    const trade = useTradeStore()
    const cancelSpy = vi.spyOn(trade, 'cancel').mockResolvedValue()
    trade.orders = [
      {
        id: 'ord-1',
        account: 'SIM',
        symbol: '600519.SH',
        side: 'buy',
        status: 'submitted',
        price: 1704.99,
        volume: 200,
        filled: 100,
        reason: '',
        signalId: '',
        strategyVersion: '',
        createdAt: '',
        source: '',
      },
      {
        id: 'ord-other',
        account: 'SIM',
        symbol: '000001.SZ',
        side: 'buy',
        status: 'submitted',
        price: 12.0,
        volume: 100,
        filled: 0,
        reason: '',
        signalId: '',
        strategyVersion: '',
        createdAt: '',
        source: '',
      },
    ]

    await mountPanel()
    useSymbolStore().setSymbol('600519', 'QL')
    await flushPromises()

    const board = wrapper!.findComponent(NtDepthBoard)
    expect(board.props('activeOrders')).toEqual([
      { id: 'ord-1', side: 'buy', price: 1704.99, qty: 100, status: 'submitted' },
    ])
    board.vm.$emit('cancel-order', { id: 'ord-1', side: 'buy', price: 1704.99, qty: 100 })
    await flushPromises()
    expect(cancelSpy).toHaveBeenCalledWith('SIM', 'ord-1')
  })

  it('1m WS bar 帧正确增量更新日内量额、换手率与量比（不用单分钟覆盖当日累计）', async () => {
    mock.live.push(true)
    useSecurityStore().put([{ code: '600519.SH', name: '贵州茅台', circMv: 1e9 }])
    await mountPanel()
    useSymbolStore().setSymbol('600519', 'QL')
    await flushPromises()

    const push = (msg: unknown) => mock.pushHandlers.forEach((h) => h(msg))
    // 收到 1m bar 帧：bar.volume=5000 / bar.amount=8.5e6 + volume_ratio=2.35
    push({
      topic: 'market',
      data: {
        symbol: '600519.SH',
        freq: '1m',
        volume_ratio: 2.35,
        bar: { time: '2026-10-19T10:31:00+08:00', close: 1706, high: 1715, low: 1700, volume: 5000, amount: 8.5e6 },
      },
    })
    await flushPromises()

    const text = wrapper!.text()
    expect(text).toContain('1,706.00')
    expect(text).toContain('2.35')
    // 原 volume=21000 + 5000 = 26000（2.60 万），而非被覆盖成 5000
    expect(text).toContain('2.60 万')
    // 原 amount=3.58e7 + 8.5e6 = 4.43e7（4430.00 万），自动推导换手率 4.43%
    expect(text).toContain('4430.00 万')
    expect(text).toContain('4.43%')
  })

  it('后端离线经 withOfflineSettlement 收敛为 1 块统一离线状态而非 3 块堆叠失败', async () => {
    const netErr = new TypeError('Failed to fetch')
    mock.quote.mockRejectedValue(netErr)
    mock.timeline.mockRejectedValue(netErr)
    mock.chip.mockRejectedValue(netErr)
    mock.seats.mockRejectedValue(netErr)

    await mountPanel()
    useSymbolStore().setSymbol('600519', 'QL')
    await flushPromises()

    expect(wrapper!.findAll('.nt-offline-state')).toHaveLength(1)
    expect(wrapper!.text()).toContain('后端离线')
    expect(wrapper!.text()).not.toContain('筹码分布读取失败')
    expect(wrapper!.text()).not.toContain('席位胜率读取失败')
  })

  it('FE-M4/W1：筹码不可用显后端 reason 原样，席位无行显基准日口径（不自封不冒充）', async () => {
    mock.live.push(true)
    await mountPanel()
    useSymbolStore().setSymbol('600519', 'QL')
    await flushPromises()
    const text = wrapper!.text()
    expect(text).toContain('筹码分布不可用：流通股本缺失，无法计算换手率')
    expect(text).toContain('2026-10-19 龙虎榜无席位统计行')
  })
})
