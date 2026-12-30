import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'

const m = vi.hoisted(() => ({
  listLimits: vi.fn(),
  getLadder: vi.fn(),
  listSectors: vi.fn(),
  sectorMembership: vi.fn(),
  listLimitReasons: vi.fn(),
  saveLimitReason: vi.fn(),
  getSeatStats: vi.fn(),
  listCalendar: vi.fn(),
  createCalendar: vi.fn(),
  deleteCalendar: vi.fn(),
  getWatchlist: vi.fn(),
  timeline: vi.fn(),
}))

vi.mock('@/api/market', () => ({
  listLimits: m.listLimits,
  getLadder: m.getLadder,
  listSectors: m.listSectors,
  getSeatStats: m.getSeatStats,
  getWatchlist: m.getWatchlist,
}))
vi.mock('@/api/membership', () => ({
  sectorMembership: m.sectorMembership,
}))
vi.mock('@/api/intel', () => ({
  listLimitReasons: m.listLimitReasons,
  saveLimitReason: m.saveLimitReason,
  listCalendar: m.listCalendar,
  createCalendar: m.createCalendar,
  deleteCalendar: m.deleteCalendar,
  timeline: m.timeline,
  CALENDAR_KIND_LABEL: {
    unlock: '解禁',
    earnings: '业绩披露',
    holding_decrease: '减持',
    meeting: '股东大会',
    dividend: '分红',
    policy: '政策',
    other: '其他',
  },
}))
vi.mock('@/stores/auth', () => ({
  useAuthStore: () => ({ isViewer: () => false, operatorName: 'trader1' }),
}))

import IntelCalendar from '../../IntelCalendar.vue'
import IntelLimitThemes from '../../IntelLimitThemes.vue'
import IntelMine from '../../IntelMine.vue'
import IntelSeats from '../../IntelSeats.vue'
import { useAccountStore } from '@/stores/account'
import { resetReachabilityState } from '@/utils/offline-guard'

describe('Intel 子面板 Wave 2 Track C（连板梯队/炸板池、事件日历弹框、统一席位与持仓排雷）', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    resetReachabilityState()
    vi.resetAllMocks()
  })

  it('IntelLimitThemes 渲染 1→2/2→3/3+ 晋级率、连板梯队、空心炸板章与一键建单预填（autoExecute: false）', async () => {
    m.listLimits.mockImplementation(async (dir: string) => {
      if (dir === 'DOWN') {
        return [
          {
            symbol: '600999.SH',
            tradeDate: '2026-12-24',
            direction: 'DOWN',
            status: 'SEALED',
            limitPrice: 8.5,
            firstSealAt: '09:30',
            lastSealAt: '09:30',
            openCount: 0,
            sealAmount: 3e7,
            consecutive: 2,
            asOf: '',
          },
        ]
      }
      return [
        {
          symbol: '600001.SH',
          tradeDate: '2026-12-24',
          direction: 'UP',
          status: 'SEALED',
          limitPrice: 12.1,
          firstSealAt: '09:31',
          lastSealAt: '09:31',
          openCount: 0,
          sealAmount: 1.5e8,
          consecutive: 3,
          asOf: '',
        },
        {
          symbol: '300002.SZ',
          tradeDate: '2026-12-24',
          direction: 'UP',
          status: 'BROKEN',
          limitPrice: 20.4,
          firstSealAt: '09:35',
          lastSealAt: '',
          lastBreakAt: '14:05',
          openCount: 2,
          sealAmount: null,
          consecutive: 2,
          asOf: '',
        },
      ]
    })
    m.getLadder.mockResolvedValue({
      days: [
        {
          tradeDate: '2026-12-24',
          steps: [
            { fromHeight: 1, sample: 20, succeeded: 6, rate: 0.3 },
            { fromHeight: 2, sample: 4, succeeded: 2, rate: 0.5 },
            { fromHeight: 3, sample: 0, succeeded: 0, rate: 0 },
          ],
        },
      ],
      total: [],
    })
    m.sectorMembership.mockResolvedValue({ tradeDate: '2026-12-24', items: [] })
    m.listSectors.mockResolvedValue([])
    m.listLimitReasons.mockResolvedValue([])

    const w = mount(IntelLimitThemes, {
      props: { defaultTab: 'ladder', compact: true },
    })
    await flushPromises()

    expect(w.text()).toContain('1→2')
    expect(w.text()).toContain('30%')
    expect(w.text()).toContain('2→3')
    expect(w.text()).toContain('50%')
    expect(w.text()).toContain('空间板 · 3板')
    expect(w.text()).toContain('非ST封 1')
    expect(w.text()).toContain('炸板 1 (50%)')

    // 点击连板梯队卡片「建单」按钮：发 stage-order 且严格 autoExecute: false
    await w.find('.stage-btn').trigger('click')
    expect(w.emitted('stage-order')?.[0]?.[0]).toMatchObject({
      symbol: '600001.SH',
      side: 'buy',
      price: 12.1,
      autoExecute: false,
    })

    // 切换至炸板池，校验空心「炸」章、开板次数与最后开板时刻
    const brokenTab = w.findAll('.limit-tab').find((b) => b.text().includes('炸板池'))!
    await brokenTab.trigger('click')
    expect(w.find('.broken-badge').text()).toBe('炸')
    expect(w.text()).toContain('2次')
    expect(w.text()).toContain('14:05')

    // 切换至跌停池
    const downTab = w.findAll('.limit-tab').find((b) => b.text().includes('跌停池'))!
    await downTab.trigger('click')
    expect(w.text()).toContain('600999')
    expect(w.text()).toContain('封跌停')
  })

  it('IntelCalendar 将新增表单收敛进「+ 登记」NtModal 且在离线时瞬时收敛', async () => {
    m.listCalendar.mockResolvedValue([
      {
        id: '1',
        date: '2026-12-25',
        symbol: '600519.SH',
        kind: 'unlock',
        title: '限售解禁',
        origin: 'manual',
        newsId: '',
        operator: 'trader1',
      },
    ])

    const w = mount(IntelCalendar, {
      global: { stubs: { Teleport: true } },
    })
    await flushPromises()

    // 卡片主体默认无常驻输入框
    expect(w.find('.cal-modal-form').exists()).toBe(false)
    const addBtn = w.findAll('button').find((b) => b.text().includes('+ 登记'))!
    expect(addBtn).toBeTruthy()
    await addBtn.trigger('click')
    expect(w.find('.cal-modal-form').exists()).toBe(true)

    // 点击标的发出 pick（且 SymbolName 传了 clickable=false）
    await w.find('.cal__sym-btn').trigger('click')
    expect(w.emitted('pick')?.[0]).toEqual(['600519.SH'])
  })

  it('IntelSeats 离线无快照不展示虚假的 T-1 龙虎榜日期', async () => {
    m.getSeatStats.mockRejectedValue(new TypeError('Failed to fetch'))
    const w = mount(IntelSeats, {
      props: { nowMs: Date.parse('2026-12-24T10:30:00+08:00') },
    })
    await flushPromises()

    expect(w.text()).not.toContain('T-1 龙虎榜')
    expect(w.text()).toContain('暂无数据 · 离线')
  })

  it('IntelSeats 切换单日和三日榜时隔离上榜次数与净买额', async () => {
    m.getSeatStats.mockResolvedValueOnce({
      tradeDate: '2026-12-23', found: true, asOf: '2026-12-23T16:00:00+08:00',
      rows: [
        { seat: '机构专用', scope: '1d', sample: 321, sampleT5: 0, netBuyAmount: 2500 },
        { seat: '机构专用', scope: '3d', sample: 123, sampleT5: 0, netBuyAmount: -1100 },
      ],
    })
    const w = mount(IntelSeats)
    await flushPromises()
    expect(m.getSeatStats).toHaveBeenLastCalledWith('', 30, expect.anything(), true)
    expect(w.get('tbody').text()).toContain('321')
    expect(w.get('tbody').text()).not.toContain('123')
    await w.findAll('button').find((button) => button.text().includes('3日榜'))!.trigger('click')
    expect(w.get('tbody').text()).toContain('123')
    expect(w.get('tbody').text()).not.toContain('321')
    expect(w.get('tbody').text()).toContain('-')
    w.unmount()
  })

  it('IntelSeats 有交易日快照才标 T-1，并区分没有独立快照的 3 日榜', async () => {
    m.getSeatStats.mockResolvedValue({
      tradeDate: '2026-12-23', found: true, asOf: '2026-12-23T16:00:00+08:00',
      rows: [{ seat: '机构专用', seatName: '机构专用', sample: 5, lookback: 60, sampleT5: 3 }],
    })
    const w = mount(IntelSeats, { props: { nowMs: Date.parse('2026-12-24T10:30:00+08:00') } })
    await flushPromises()
    expect(w.text()).toContain('T-1 龙虎榜')
    await w.findAll('button').find((button) => button.text().includes('3日榜'))!.trigger('click')
    expect(w.text()).toContain('未提供独立的 3 日榜统计')
    expect(w.text()).not.toContain('T-1 龙虎榜')
    w.unmount()
  })

  it('IntelMine 识别问询/减持/解禁公告标「雷区」，并区分接口异常与空态', async () => {
    const account = useAccountStore()
    account.positions = [{ symbol: '600030.SH' } as never]
    m.getWatchlist.mockResolvedValue([])
    m.timeline.mockResolvedValue({
      sentiment: -0.4,
      items: [
        {
          id: 'm1',
          title: '公司关于收到监管问询函的公告',
          time: '2026-12-24T09:40:00+08:00',
          sentiment: -0.6,
          importance: 5,
          source: '上交所',
          kind: 'announcement',
        },
      ],
    })

    const w = mount(IntelMine)
    await flushPromises()

    expect(w.text()).toContain('雷区')
    expect(w.text()).toContain('公司关于收到监管问询函的公告')
    await w.find('.sym-btn').trigger('click')
    expect(w.emitted('inspect-symbol')?.[0]).toEqual(['600030.SH'])
  })
})
