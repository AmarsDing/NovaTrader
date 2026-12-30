/**
 * 量化选股扫描器（screener.panel.vue）单测：
 * - 消除 MAX_ENRICH_SYMBOLS=24 饿死：批量 fetchSecurityBasics 最高 100 只 + 渐进分波补数，第 25+ 只候选正常收敛 Veto pass；
 * - 板块筛选胶囊（全部/主板/创业板/科创板/北交所）精确过滤；
 * - 综合分来源归属标签（信号/竞价/板块/ETF）清晰标注；
 * - 后端离线即时收敛至统一 .nt-offline-state。
 */
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import ScreenerPanel from '../market/screener.panel.vue'
import { resetReachabilityState } from '@/utils/offline-guard'
import { useSecurityStore } from '@/stores/security'

const mocks = vi.hoisted(() => ({
  fetchAuctionBoard: vi.fn(),
  fetchEtfRotation: vi.fn(),
  fetchSectorRoles: vi.fn(),
  fetchSecurityBasics: vi.fn(),
  getBars: vi.fn(),
  getFactors: vi.fn(),
  getQuote: vi.fn(),
  listLimits: vi.fn(),
  listSignals: vi.fn(),
  listCandidates: vi.fn(),
}))

vi.mock('@/api/deep', () => ({
  fetchAuctionBoard: mocks.fetchAuctionBoard,
  fetchEtfRotation: mocks.fetchEtfRotation,
  fetchSectorRoles: mocks.fetchSectorRoles,
}))

vi.mock('@/api/market', () => ({
  fetchSecurityBasics: mocks.fetchSecurityBasics,
  getBars: mocks.getBars,
  getFactors: mocks.getFactors,
  getQuote: mocks.getQuote,
  listLimits: mocks.listLimits,
}))

vi.mock('@/api/signals', () => ({ listSignals: mocks.listSignals }))
vi.mock('@/api/strategy', () => ({ listCandidates: mocks.listCandidates }))
vi.mock('@/ws/hub', () => ({
  link: { health: 'ok', ws: 'open', sync: 'ready', lastAt: null, error: '' },
  subscribe: () => vi.fn(),
  onPush: () => vi.fn(),
  isLive: () => true,
}))
vi.mock('@/workspace/inject', () => ({ getWorkbench: () => null }))

const sleep = (ms: number) => new Promise<void>((r) => setTimeout(r, ms))
let wrapper: VueWrapper | undefined

function makeQuote(symbol: string, pctChg = 4.2) {
  return {
    symbol,
    name: `标的${symbol.slice(0, 6)}`,
    market: symbol.endsWith('.SH') ? 'SH' : symbol.endsWith('.BJ') ? 'BJ' : 'SZ',
    tradeStatus: 'TRADE',
    last: 12.5,
    chg: 0.5,
    pctChg,
    open: 12.0,
    high: 12.6,
    low: 11.9,
    prevClose: 12.0,
    volume: 100000,
    amount: 1.25e8,
    turnoverRate: 8.5,
    amplitude: 5.8,
    bid: [],
    ask: [],
    peTtm: 20,
    pb: 2,
    circMv: 5e9,
    totalMv: 8e9,
    limitUp: 13.2,
    limitDown: 10.8,
    noLimit: false,
    high52w: 15,
    low52w: 8,
    volumeRatio: 1.8,
    source: 'snap',
    asOf: '2026-12-24T10:30:00+08:00',
    stale: false,
    found: true,
  }
}

beforeEach(() => {
  setActivePinia(createPinia())
  localStorage.clear()
  resetReachabilityState()
  vi.resetAllMocks()

  mocks.fetchSectorRoles.mockResolvedValue({ asOf: '2026-12-24T10:30:00+08:00', sectors: [] })
  mocks.fetchAuctionBoard.mockResolvedValue({ asOf: '2026-12-24T10:30:00+08:00', items: [] })
  mocks.listLimits.mockResolvedValue([])
  mocks.listSignals.mockResolvedValue([])
  mocks.listCandidates.mockResolvedValue([])
  mocks.fetchEtfRotation.mockResolvedValue({
    asOf: '2026-12-24T10:30:00+08:00',
    universe: [],
    result: { rows: [] },
  })
  mocks.fetchSecurityBasics.mockImplementation(async (codes: string[]) =>
    codes.map((code) => ({
      code,
      name: `名称${code.slice(0, 6)}`,
      st: false,
      suspended: false,
      updatedAt: Date.now(),
    })),
  )
  mocks.getQuote.mockImplementation(async (sym: string) => makeQuote(sym))
  mocks.getFactors.mockResolvedValue([])
  mocks.getBars.mockResolvedValue([])
})

afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
})

describe('量化选股扫描器（screener.panel.vue）', () => {
  it('跨板块的同一标的只批量写入一次证券名称', async () => {
    const put = vi.spyOn(useSecurityStore(), 'put')
    const members = ['600519.SH', '000001.SZ'].map((symbol) => ({
      symbol, name: '样本' + symbol, role: 'Follower', roleCn: '跟风', warnings: [],
      score: 76, pctChg: 2.5, amount: 3e8, turnoverRate: 3.2, consecutive: 0,
    }))
    mocks.fetchSectorRoles.mockResolvedValue({ sectors: Array.from({ length: 12 }, () => ({ members })) })
    wrapper = mount(ScreenerPanel)
    await flushPromises()
    const writes = put.mock.calls.flatMap(([batch]) => batch.filter((x) => x.name?.startsWith('样本')))
    expect(writes).toHaveLength(2)
    put.mockRestore()
  })

  it('部分来源失败时保留可用结果并标记未加载来源，刷新成功后解除提示', async () => {
    mocks.fetchSectorRoles.mockRejectedValueOnce(new Error('timeout'))
    wrapper = mount(ScreenerPanel)
    await flushPromises()
    expect(mocks.fetchSectorRoles).toHaveBeenCalledWith({ top: 12, view: 'screener' }, expect.anything())
    expect(wrapper.get('.source-gap').text()).toContain('板块角色未加载')
    await wrapper.get('.source-gap button').trigger('click')
    await flushPromises()
    expect(wrapper.find('.source-gap').exists()).toBe(false)
  })

  it('涨幅与换手率区间倒置就地报错，改回相等即恢复', async () => {
    wrapper = mount(ScreenerPanel)
    await flushPromises()
    for (const field of ['涨幅', '换手率']) {
      const min = wrapper.get(`[aria-label="最小${field}百分比"]`)
      const max = wrapper.get(`[aria-label="最大${field}百分比"]`)
      await min.setValue('10')
      await max.setValue('5')
      expect(wrapper.get('.filter-error').text()).toContain(`${field}下限不能高于上限`)
      expect(min.attributes('aria-invalid')).toBe('true')
      await max.setValue('10')
      expect(wrapper.find('.filter-error').exists()).toBe(false)
    }
  })

  it('批量 fetchSecurityBasics 支持 >24 只且渐进补数覆盖第 25+ 只候选，避免 Veto 饿死', async () => {
    const syms = Array.from({ length: 30 }, (_, i) => `600${String(100 + i).padStart(3, '0')}.SH`)
    mocks.listSignals.mockResolvedValue(
      syms.map((symbol, idx) => ({
        id: `sig-${idx}`,
        symbol,
        name: `股${idx}`,
        strategy: 'momentum_v2',
        score: 80 - idx * 0.5,
        entry: 12.5,
        status: 'approved',
        reason: '',
        time: '2026-12-24T10:30:00+08:00',
      })),
    )

    wrapper = mount(ScreenerPanel, {
      global: {
        stubs: {
          SymbolName: { props: ['code'], template: '<span class="sym">{{ code }}</span>' },
          NtSparkline: true,
        },
      },
    })
    await flushPromises()
    await sleep(120)
    await flushPromises()

    // 一次批量拉取 30 只基础档案（不再被 24 截断）
    expect(mocks.fetchSecurityBasics).toHaveBeenCalled()
    expect(mocks.fetchSecurityBasics.mock.calls[0]?.[0]).toHaveLength(30)
    // 渐进两波补数覆盖全部 30 只（超过旧 24 上限）
    expect(mocks.getQuote.mock.calls.length).toBeGreaterThanOrEqual(30)
    expect(wrapper.find('.screener-foot .foot-pass').text()).toBe('30')
  })

  it('板块筛选胶囊（全部/主板/创业板/科创板/北交所）与综合分来源标签（信号/竞价/板块/ETF）', async () => {
    mocks.listSignals.mockResolvedValue([
      {
        id: 's1',
        symbol: '600519.SH',
        name: '贵州茅台',
        strategy: 'trend_alpha',
        score: 91.2,
        entry: 1700,
        status: 'approved',
        reason: '',
        time: '2026-12-24T10:30:00+08:00',
      },
      {
        id: 's2',
        symbol: '300750.SZ',
        name: '宁德时代',
        strategy: 'call_auction_v1',
        score: 88.5,
        entry: 220,
        status: 'approved',
        reason: '',
        time: '2026-12-24T10:30:00+08:00',
      },
    ])
    mocks.fetchSectorRoles.mockResolvedValue({
      asOf: '2026-12-24T10:30:00+08:00',
      sectors: [
        {
          sectorName: '半导体',
          members: [
            {
              symbol: '688981.SH',
              name: '中芯国际',
              role: 'CapacityCore',
              roleCn: '中军',
              score: 84.0,
              pctChg: 5.5,
              turnoverRate: 6.2,
              amount: 3e9,
              consecutive: 0,
              warnings: [],
            },
            {
              symbol: '920001.BJ',
              name: '北交样例',
              role: 'TurnoverLeader',
              roleCn: '换手龙',
              score: 79.0,
              pctChg: 12.0,
              turnoverRate: 18.0,
              amount: 2e8,
              consecutive: 2,
              warnings: [],
            },
          ],
        },
      ],
    })

    wrapper = mount(ScreenerPanel, {
      global: {
        stubs: {
          SymbolName: { props: ['code'], template: '<span class="sym">{{ code }}</span>' },
          NtSparkline: true,
        },
      },
    })
    await flushPromises()
    await sleep(60)
    await flushPromises()

    const boardPills = wrapper.findAll('.board-pill')
    expect(boardPills.map((b) => b.text())).toEqual(['全部', '主板', '创业板', '科创板', '北交所'])

    // 综合分来源归属标签：信号 / 竞价 / 板块
    const srcTags = wrapper.findAll('.score-src').map((el) => el.text())
    expect(srcTags).toContain('信号')
    expect(srcTags).toContain('竞价')
    expect(srcTags).toContain('板块')

    // 点击「科创板」仅保留 688981.SH
    await boardPills[3]!.trigger('click')
    await flushPromises()
    expect(wrapper.findAll('.sym').map((s) => s.text())).toEqual(['688981.SH'])

    // 点击「北交所」仅保留 920001.BJ
    await boardPills[4]!.trigger('click')
    await flushPromises()
    expect(wrapper.findAll('.sym').map((s) => s.text())).toEqual(['920001.BJ'])

    // 切「免税 ETF」验证 ETF 来源标签
    mocks.fetchEtfRotation.mockResolvedValue({
      asOf: '2026-12-24T10:30:00+08:00',
      universe: [],
      result: {
        rows: [
          {
            symbol: '510300.SH',
            name: '沪深300ETF',
            assetClass: '宽基',
            isT0: false,
            stampDutyFree: true,
            dataReady: true,
            lastClose: 4.12,
            trendScore: 0.76,
            filtered: false,
            filterReasons: [],
          },
        ],
      },
    })
    const etfPreset = wrapper.findAll('.preset-pill').find((b) => b.text().includes('ETF'))!
    await etfPreset.trigger('click')
    await flushPromises()
    expect(wrapper.find('.score-src--etf').text()).toBe('ETF')
  })

  it('后端全线离线时即时收敛为结构化离线空态', async () => {
    const netErr = new TypeError('Failed to fetch')
    mocks.fetchSectorRoles.mockRejectedValue(netErr)
    mocks.fetchAuctionBoard.mockRejectedValue(netErr)
    mocks.listLimits.mockRejectedValue(netErr)
    mocks.listSignals.mockRejectedValue(netErr)
    mocks.listCandidates.mockRejectedValue(netErr)

    wrapper = mount(ScreenerPanel, {
      global: {
        stubs: {
          SymbolName: { props: ['code'], template: '<span class="sym">{{ code }}</span>' },
          NtSparkline: true,
        },
      },
    })
    await flushPromises()
    expect(wrapper.find('.nt-offline-state').exists()).toBe(true)
    expect(wrapper.text()).toContain('后端离线')
  })
})
