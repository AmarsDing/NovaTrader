import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'

const m = vi.hoisted(() => ({
  getLadder: vi.fn(),
  getLimitPremium: vi.fn(),
  listPredictionChecks: vi.fn(),
  getStrategyPerformance: vi.fn(),
  getFrozenEmotion: vi.fn(),
  getProgramReview: vi.fn(),
}))

vi.mock('@/api/market', () => ({
  getLadder: m.getLadder,
  getLimitPremium: m.getLimitPremium,
}))
vi.mock('@/api/brain', () => ({
  listPredictionChecks: m.listPredictionChecks,
  getFrozenEmotion: m.getFrozenEmotion,
  getProgramReview: m.getProgramReview,
  generateAIReview: vi.fn(),
}))
vi.mock('@/api/strategy', () => ({
  getStrategyPerformance: m.getStrategyPerformance,
}))
vi.mock('@/stores/auth', () => ({
  useAuthStore: () => ({ isViewer: () => false, operatorName: 'admin' }),
}))

import ReviewHubView from '../ReviewHubView.vue'

describe('ReviewHubView ⑤ 复盘与绩效', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.resetAllMocks()
    m.getLadder.mockResolvedValue({
      days: [{ tradeDate: '2026-12-04', steps: [] }],
      total: [{ fromHeight: 1, sample: 202, succeeded: 30, rate: 0.1485 }],
    })
    m.getLimitPremium.mockResolvedValue({
      tradeDate: '2026-12-04',
      found: true,
      live: false,
      summary: {
        tradeDate: '2026-12-04',
        baseDate: '2026-12-03',
        sample: 91,
        limitAgain: 9,
        openAvg: 0.0167,
        closeAvg: -0.0193,
        closeWin: 0.33,
        highAvg: 0.0408,
        hasClose: true,
      },
      days: [],
      rows: [
        {
          symbol: '600198.SH',
          name: '大唐电信',
          tradeDate: '2026-12-04',
          baseDate: '2026-12-03',
          consecutive: 2,
          baseClose: 7.28,
          open: 8.01,
          close: 8.01,
          openPremium: 0.1003,
          closePremium: 0.1003,
          highPremium: 0.1003,
          limitAgain: true,
          hasClose: true,
          source: '1d',
        },
      ],
      asOf: '',
    })
    m.listPredictionChecks.mockResolvedValue([
      {
        signalDate: '2026-12-03',
        checkDate: '2026-12-04',
        source: 'daily',
        candidateCount: 12,
        hitCount: 5,
        relimitCount: 2,
        hitRate: 0.4167,
        avgPct: 0.023,
        maxPct: 0.1,
        partial: false,
        missing: [],
        candidates: [],
        results: [],
      },
    ])
    m.getStrategyPerformance.mockResolvedValue({
      sample: 0,
      winRate: 0,
      plRatio: 0,
      maxDrawdown: 0,
      avgReturn: 0,
      attributions: [],
    })
    m.getFrozenEmotion.mockResolvedValue({
      date: '2026-12-04',
      upCount: 56,
      downCount: 15,
      brokenCount: 21,
      sealRate: 57.73,
      maxHeight: 3,
      promo12: null,
      promo23: null,
      promoHigh: null,
      tierAvg: null,
      tierMedian: null,
      tierRedRate: null,
      tierRelimit: null,
      ladderJson: '',
      firstBoardJson: '',
      themeTreeJson: '[{"reason":"半导体","count":6,"max_height":1,"symbols":["600171.SH"]}]',
      prevTierJson: '',
      sealQualityJson: '{"never_broken":33,"resealed":23,"early_seal":46}',
      structureGaps: [],
      partial: false,
      missing: [],
      source: 'frozen',
      capturedAt: '',
    })
    m.getProgramReview.mockResolvedValue({
      date: '2026-12-04',
      content: '## 涨跌家数\n涨停 56 家，跌停 15 家',
      statsJson: '',
      lessons: ['退潮期控制仓位'],
      model: '',
    })
  })

  it('自动回落至最近交易日，封板率按百分口径正确展示（57.7% 而非 5773.0%）并支持点击标的回传', async () => {
    const w = mount(ReviewHubView)
    await flushPromises()
    expect(w.text()).toContain('2026-12-04')
    expect(w.text()).toContain('57.7%')
    expect(w.text()).not.toContain('5773')
    expect(w.text()).toContain('33 / 23 / 46')
    expect(w.text()).toContain('半导体 6')
    expect(w.text()).toContain('退潮期控制仓位')
    expect(w.text()).toContain('样本不足')
    await w.find('.click-row').trigger('click')
    expect(w.emitted('inspect-symbol')?.[0]).toEqual(['600198.SH'])
  })
})
