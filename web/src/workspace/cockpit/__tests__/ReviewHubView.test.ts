import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { useAccountStore } from '@/stores/account'
import { clearReviewDedupCache } from '@/view/review-depth'
import { resetReachabilityState } from '@/utils/offline-guard'

const m = vi.hoisted(() => ({
  getLadder: vi.fn(),
  getBars: vi.fn(),
  getLimitPremium: vi.fn(),
  listPredictionChecks: vi.fn(),
  getStrategyPerformance: vi.fn(),
  getFrozenEmotion: vi.fn(),
  getProgramReview: vi.fn(),
  fetchMetrics28: vi.fn(),
  fetchTcaCalibration: vi.fn(),
  fetchLiveTca: vi.fn(),
  runTcaCalibration: vi.fn(),
  computeMetrics28: vi.fn(),
  listTasks: vi.fn(),
  getReport: vi.fn(),
  getTask: vi.fn(),
  getShadowStats: vi.fn(),
  getRegimeHistory: vi.fn(),
  getScoreVsPnl: vi.fn(),
  exportNav: vi.fn(),
  request: vi.fn(),
  getArenaLeaderboard: vi.fn(),
  getOverrideAlpha: vi.fn(),
  runWhatIf: vi.fn(),
  listPositions: vi.fn(),
  getAccount: vi.fn(),
}))

vi.mock('@/api/market', () => ({
  getLadder: m.getLadder,
  getLimitPremium: m.getLimitPremium,
  getBars: m.getBars,
}))
vi.mock('@/api/brain', () => ({
  listPredictionChecks: m.listPredictionChecks,
  getFrozenEmotion: m.getFrozenEmotion,
  getProgramReview: m.getProgramReview,
  generateAIReview: vi.fn(),
}))
vi.mock('@/api/strategy', () => ({
  getStrategyPerformance: m.getStrategyPerformance,
  getScoreVsPnl: m.getScoreVsPnl,
}))
vi.mock('@/api/deep', () => ({
  fetchMetrics28: m.fetchMetrics28,
  fetchTcaCalibration: m.fetchTcaCalibration,
  fetchLiveTca: m.fetchLiveTca,
  runTcaCalibration: m.runTcaCalibration,
  computeMetrics28: m.computeMetrics28,
}))
vi.mock('@/api/backtest', () => ({
  listTasks: m.listTasks,
  getReport: m.getReport,
  getTask: m.getTask,
  getShadowStats: m.getShadowStats,
  getPeriodReport: vi.fn().mockResolvedValue({ period: 'week', start: '', end: '', books: [], introspections: [], tasks: [], proposals: [] }),
}))
vi.mock('@/api/regime', () => ({
  getRegimeHistory: m.getRegimeHistory,
}))
vi.mock('@/api/nav', () => ({
  exportNav: m.exportNav,
}))
vi.mock('@/api/arena', () => ({
  getArenaLeaderboard: m.getArenaLeaderboard,
  getArenaEntryDetail: vi.fn(),
  runWhatIf: m.runWhatIf,
}))
vi.mock('@/api/hitl', () => ({
  getOverrideAlpha: m.getOverrideAlpha,
}))
vi.mock('@/api/trade', () => ({
  listPositions: m.listPositions,
  getAccount: m.getAccount,
}))
vi.mock('@/api/http', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/http')>()
  return {
    ...actual,
    request: m.request,
  }
})
vi.mock('@/stores/auth', () => ({
  useAuthStore: () => ({ isViewer: () => false, operatorName: 'admin' }),
}))

import ReviewHubView from '../ReviewHubView.vue'
import TradeReplayModal from '@/view/TradeReplayModal.vue'

describe('ReviewHubView ⑤ 复盘与绩效', () => {
  beforeEach(() => {
    resetReachabilityState()
    clearReviewDedupCache()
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
    m.fetchMetrics28.mockResolvedValue({
      asOf: '2026-12-04T15:30:00Z',
      strategy: 'firstboard',
      taskId: 88,
      totalCount: 28,
      availableCount: 4,
      missingCount: 24,
      passCount: 3,
      warnCount: 1,
      failCount: 0,
      pillars: [],
      metrics: [
        { index: 10, key: 'dsr', pillar: 'risk_adjusted', label: 'DSR', value: 0.964, unit: 'prob', status: 'ok', threshold: '>0.95', note: '' },
        { index: 11, key: 'pbo', pillar: 'risk_adjusted', label: 'PBO', value: 0.21, unit: 'prob', status: 'ok', threshold: '<0.30', note: '' },
        { index: 17, key: 'skewness', pillar: 'tail_risk', label: 'Skew', value: 0.42, unit: 'ratio', status: 'ok', threshold: '>=-0.5', note: '' },
        { index: 18, key: 'excess_kurtosis', pillar: 'tail_risk', label: 'Kurt', value: 1.65, unit: 'ratio', status: 'ok', threshold: '<=6.0', note: '' },
      ],
    })
    m.listTasks.mockResolvedValue([
      {
        id: 'wf-12',
        name: '首板滚动前推',
        kind: 'walkforward',
        strategy: 'firstboard',
        freq: '1d',
        status: 'done',
        progress: 100,
        message: '',
        start: '2026-01-01',
        end: '2026-12-04',
        totalReturn: 0.19,
        maxDrawdown: 0.05,
        winRate: 0.62,
        hasReport: true,
      },
    ])
    m.getReport.mockResolvedValue({
      metrics: { totalReturn: 0.19, annualReturn: 0.35, maxDrawdown: 0.05, sharpe: 2.1, winRate: 0.62, profitFactor: 1.9, rounds: 32 },
      equity: [],
      warnings: [],
      assumptions: [],
    })
    m.getTask.mockResolvedValue({
      id: 'wf-12',
      name: '首板滚动前推',
      kind: 'walkforward',
      strategy: 'firstboard',
      freq: '1d',
      status: 'done',
      progress: 100,
      message: '',
      start: '2026-01-01',
      end: '2026-12-04',
      totalReturn: 0.19,
      maxDrawdown: 0.05,
      winRate: 0.62,
      hasReport: true,
      trustBar: {
        barsTotal: 200,
        tradingDays: 180,
        tradeCount: 32,
        windowStart: '2026-01-01',
        windowEnd: '2026-12-04',
        costModel: 'fee+slippage',
        feeBps: 5,
        slippageBps: 8,
        blindVerified: true,
        pboVerified: true,
        datasetManifestId: 'm1',
        datasetHash: 'h1',
      },
      config: null,
    })
    m.request.mockResolvedValue({
      report: {
        walk_forward: {
          purge_days: 2,
          embargo_days: 3,
          sharpe_decay: 0.78,
          combined: { total_return: 0.19, sharpe: 1.85, max_drawdown: 0.05, rounds: 32 },
          flags: [],
          windows: [
            {
              train_start: '2026-01-01',
              train_end: '2026-04-30',
              test_start: '2026-05-08',
              test_end: '2026-07-31',
              best: { min_score: 80 },
              train: { total_return: 0.14, sharpe: 2.3 },
              test: { total_return: 0.10, sharpe: 1.8 },
              robustness: 0.82,
            },
            {
              train_start: '2026-05-01',
              train_end: '2026-08-31',
              test_start: '2026-09-08',
              test_end: '2026-11-30',
              best: { min_score: 82 },
              train: { total_return: 0.12, sharpe: 2.4 },
              test: { total_return: 0.09, sharpe: 1.9 },
              robustness: 0.86,
            },
          ],
        },
      },
    })
    m.getShadowStats.mockResolvedValue({ total: 0, pending: 0, monotonic: false, horizons: [], buckets: [] })
    m.getRegimeHistory.mockResolvedValue({ items: [] })
    m.getScoreVsPnl.mockResolvedValue({ points: [], pearson: 0, sample: 0 })
    m.exportNav.mockResolvedValue({
      report: { version: 1, scope: 'account_nav_export', account_type: 'SIM', account_id: 'default', frequency: '1d', points: [], expected_dates: [], initial_date: '', missing_dates: [], reasons: [], cash_flow_policy: '', calendar_version: '', manifest_id: '', manifest_hash: '', research_as_of: '' },
      inputJson: '',
      inputSha256: '',
      inputReady: false,
      ledgerHash: '',
    })
    m.getArenaLeaderboard.mockResolvedValue({ asOf: '', requiredDays: 20, paperDays: 0, entries: [] })
    m.getOverrideAlpha.mockResolvedValue({ totalOverrides: 0, evaluatedSamples: 0, pendingSamples: 0, meanOverrideAlphaT5: null, cumulativeAlphaT5: null, winRateT5: null, quadrants: { goodVeto: null, missedWinner: null, goodApprove: null, badApprove: null }, byReasonCode: [], entries: [] })
    m.fetchTcaCalibration.mockResolvedValue({ asOf: '', strategy: '', taskId: null, source: 'all', degraded: true, note: '', delayBps: null, slippageBps: null, opportunityBps: null, feesBps: null, totalIsBps: null, fillRate: null, excursion: { basis: '', sampleCount: null, skippedCount: null, avgMfe: null, medianMfe: null, avgMae: null, medianMae: null, avgExitEfficiency: null, medianExitEfficiency: null, avgGiveback: null, edgeRatio: null, diagnosticTags: [] }, diagnosticTags: [], buckets: [], matchRuleByBucket: {} })
    m.fetchLiveTca.mockResolvedValue({ account: 'SIM', asOf: '', totalOrders: null, validOrders: null, skippedOrders: null, totalPaperNotional: null, fillRate: null, delayCost: null, arrivalSlippageCost: null, opportunityCost: null, explicitFees: null, totalIsCost: null, delayBps: null, arrivalSlippageBps: null, opportunityBps: null, explicitFeeBps: null, totalIsBps: null, avgVwapSlippageBps: null, avgParticipationRate: null, orders: [] })
    m.runWhatIf.mockResolvedValue({ scenarioName: '', asOf: '', book: 'paper', positionsCount: 0, degraded: true, note: '', baseEquity: null, stressedEquity: null, totalMarketValue: null, estimatedPnl: null, portfolioDrawdownPct: null, limitDownLockedCount: null, suggestedR17Tier: '', recommendations: [], positions: [] })
    m.listPositions.mockResolvedValue([])
    m.getAccount.mockResolvedValue({ account: 'SIM', cash: 0, equity: 0, realized: 0, unrealized: 0, dayPnl: 0, paperDays: 0, openHalted: false, haltReason: '' })
  })

  it('自动回落至最近交易日，封板率按百分口径正确展示（57.7% 而非 5773.0%）、接入 Metrics28/WalkForward 并支持点击标的回传', async () => {
    const w = mount(ReviewHubView, {
      global: {
        stubs: {
          ReviewPerformance: true,
          ReviewJournal: true,
          ReviewReplay: true,
          NtEChart: true,
          NtEquityCurve: true,
        },
      },
    })
    await flushPromises()
    expect(w.text()).toContain('2026-12-04')
    expect(w.text()).toContain('57.7%')
    expect(w.text()).not.toContain('5773')
    expect(w.text()).toContain('33 / 23 / 46')
    expect(w.text()).toContain('半导体 6')
    expect(w.text()).toContain('退潮期控制仓位')
    expect(w.text()).toContain('样本不足')
    // 顶部全部升级为曜石 .nt-terminal-card，无遗留 .nd-blank
    expect(w.findAll('[data-testid="review-top-bento"] .nt-terminal-card')).toHaveLength(5)
    expect(w.findAll('.nd-blank')).toHaveLength(0)
    // 28 项指标水合与 Walk-Forward / Brinson 双栏渲染
    expect(m.fetchMetrics28).toHaveBeenCalled()
    expect(w.text()).toContain('96.4%')
    expect(w.text()).toContain('21.0%')
    expect(w.text()).toContain('0.42')
    expect(w.text()).toContain('Walk-Forward 样本外验证')
    expect(w.text()).toContain('78.0%')
    expect(w.text()).toContain('Brinson 归因与盘后瀑布')

    await w.find('.click-row').trigger('click')
    expect(w.emitted('inspect-symbol')?.[0]).toEqual(['600198.SH'])

    // 4 标志机构准入门禁条 + 3 渐进子页签（绩效与归因 / 样本外与演化 / 交易日志与回放）
    expect(w.findAll('[data-testid="review-admission-gates"] .gate-item')).toHaveLength(4)
    const subTabs = w.findAll('[data-testid="review-subtabs"] [role="tab"]')
    expect(subTabs.map((t) => t.text())).toEqual(['绩效与归因', '样本外与演化', '交易日志与回放'])
    expect(subTabs[0].attributes('aria-selected')).toBe('true')
    // 顶部每张 4 槽 KPI 卡至多 1 枚焦点大字（.kpi-slot--focal）
    const topCards = w.findAll('[data-testid="review-top-bento"] .nt-terminal-card')
    for (const card of topCards) {
      expect(card.findAll('.kpi-slot--focal').length).toBeLessThanOrEqual(1)
    }
    await subTabs[1].trigger('click')
    expect(subTabs[1].attributes('aria-selected')).toBe('true')
    await subTabs[2].trigger('click')
    expect(subTabs[2].attributes('aria-selected')).toBe('true')
    w.unmount()
  })

  it('日期切换按复盘日请求溢价和晋级率，拒绝错日数据并隐藏未定稿最高价', async () => {
    const latest = await m.getLimitPremium()
    latest.days = [{ ...latest.summary, tradeDate: '2026-12-03' }]
    latest.rows[0] = { ...latest.rows[0], hasClose: false, highPremium: 0 }
    const w = mount(ReviewHubView, {
      global: { stubs: { ReviewPerformance: true, ReviewJournal: true, ReviewReplay: true, NtEChart: true, NtEquityCurve: true } },
    })
    await flushPromises()
    expect(w.findAll('.click-row td')[3]!.text()).toBe('—')
    expect(w.find('.review-pre h3').text()).toBe('涨跌家数')
    await w.findAll('[aria-label="选择复盘日"] button').find((b) => b.text() === '12-03')!.trigger('click')
    await flushPromises()
    expect(m.getLimitPremium).toHaveBeenLastCalledWith(5, 16, { tradeDate: '2026-12-03' })
    expect(m.getLadder).toHaveBeenLastCalledWith(5, { to: '2026-12-03' })
    expect(w.text()).toContain('溢价日期与复盘日不一致')
    expect(w.find('.click-row').exists()).toBe(false)
    expect(w.text()).not.toContain('样本 91')
    expect(w.findAll('[aria-label="选择复盘日"] button')).toHaveLength(2)
    w.unmount()
  })

  it.each([
    { failure: Object.assign(new Error('周末日历未覆盖'), { status: 500 }), reason: 'HTTP 500 · 周末日历未覆盖' },
    { failure: new TypeError('Failed to fetch'), reason: '离线或不可达' },
  ])('AI 周报查询失败（$reason）就地说明原因，重试 404 才显示无存档', async ({ failure, reason }) => {
    const w = mount(ReviewHubView, {
      global: { stubs: { ReviewPerformance: true, ReviewJournal: true, ReviewReplay: true, NtEChart: true, NtEquityCurve: true } },
    })
    await flushPromises()
    m.getProgramReview.mockRejectedValueOnce(failure)
    await w.findAll('[role="tab"]').find((b) => b.text() === 'AI 周报')!.trigger('click')
    await flushPromises()
    const report = w.get('[aria-label="复盘报告"]')
    expect(report.text()).toContain('AI 周报查询失败')
    expect(report.text()).toContain(reason)
    expect(report.text()).not.toContain('存档')
    m.getProgramReview.mockRejectedValueOnce(Object.assign(new Error('not found: 2026-12-31 没有 kind=ai_week 的复盘'), { status: 404 }))
    await report.get('[role="alert"] button').trigger('click')
    await flushPromises()
    expect(report.text()).toContain('本周最后交易日 2026-12-31 暂无「AI 周报」存档')
    expect(report.text()).not.toContain('离线待同步')
    expect(report.find('[role="alert"]').exists()).toBe(false)
    m.getProgramReview.mockResolvedValueOnce({ date: '2026-12-04', model: '', content: '未调用汇总模型', lessons: ['无可用要点'], statsJson: '{}' })
    await report.findAll('[role="tab"]').find((b) => b.text() === 'AI 日复盘')!.trigger('click')
    await flushPromises()
    expect(report.text()).not.toContain('本周最后交易日')
    expect(report.text()).toContain('未调用汇总模型')
    expect(report.text()).not.toContain('明日纪律')
    w.unmount()
  })

  it('5m 回放请求 1m 行情并将同一时段的分钟线合并后绘制', async () => {
    m.getBars.mockResolvedValue([
      { time: '2026-12-04T09:30:00+08:00', open: 10, high: 11, low: 9, close: 11, volume: 80, amount: 840 },
      { time: '2026-12-04T09:31:00+08:00', open: 11, high: 12, low: 10, close: 12, volume: 90, amount: 990 },
    ])
    const w = mount(TradeReplayModal, {
      props: {
        open: true, initialFreq: '5m',
        trades: [{ seq: 1, symbol: '003023.SZ', side: '', time: '2026-12-04T09:31:00+08:00', price: null, quantity: null, amount: null, pnl: null, reason: '开板异动' }],
      },
      global: { stubs: { NtModal: { template: '<div><slot /></div>' }, SymbolName: true, NtKline: true } },
    })
    await flushPromises()
    expect(m.getBars).toHaveBeenCalledWith('003023.SZ', '1m', expect.any(Object), expect.any(Object))
    const chart = w.getComponent({ name: 'NtKline' })
    expect(chart.props('freq')).toBe('5m')
    expect(chart.props('bars')).toMatchObject([{ open: 10, high: 12, low: 9, close: 12, volume: 170 }])
    w.unmount()
  })

  it('离线时仅渲染一个统一顶栏可达性条，上半区严格保持 4 槽 NtMissing 占位且不误报无存档，并响应 SIM/LIVE 账本切换', async () => {
    const netErr = new TypeError('Failed to fetch')
    m.getLadder.mockRejectedValue(netErr)
    m.getLimitPremium.mockRejectedValue(netErr)
    m.listPredictionChecks.mockRejectedValue(netErr)
    m.getStrategyPerformance.mockRejectedValue(netErr)
    m.fetchMetrics28.mockRejectedValue(netErr)
    m.listTasks.mockRejectedValue(netErr)
    m.getArenaLeaderboard.mockRejectedValue(netErr)
    m.getOverrideAlpha.mockRejectedValue(netErr)
    m.fetchTcaCalibration.mockRejectedValue(netErr)

    const w = mount(ReviewHubView, {
      global: {
        stubs: {
          ReviewPerformance: true,
          ReviewJournal: true,
          ReviewReplay: true,
          NtEChart: true,
          NtEquityCurve: true,
        },
      },
    })
    await flushPromises()

    // 仅存在 1 个顶栏统一离线横幅，子卡零 .nt-offline-state 堆叠
    expect(w.findAll('[data-testid="review-unified-offline-banner"]')).toHaveLength(1)
    const banner = w.get('[data-testid="review-unified-offline-banner"]').text()
    expect(banner).toContain('梯队、溢价、预测核对和策略表现')
    expect(banner).not.toContain('admin')
    expect(w.findAll('button').filter((button) => button.text() === '手动重试')).toHaveLength(1)
    expect(w.findAll('.nt-offline-state')).toHaveLength(0)
    // 严格遵守「没取到 ≠ 空」：离线时上半区不显示误导性空存档文案
    expect(w.text()).not.toContain('没有收盘情绪定稿存档')
    expect(w.text()).toContain('离线待同步')
    expect(m.getProgramReview).not.toHaveBeenCalled()
    const report = w.get('[aria-label="复盘报告"]')
    expect(report.text()).toContain('离线待同步')
    expect(report.text()).not.toContain('存档')

    // 切换账本 SIM -> LIVE 同步更新 useAccountStore().book
    const account = useAccountStore()
    expect(account.book).toBe('SIM')
    const liveBtn = w.findAll('.scope-bar button.nd-seg__btn').find((b) => b.text() === 'LIVE')
    expect(liveBtn).toBeTruthy()
    await liveBtn!.trigger('click')
    expect(account.book).toBe('LIVE')
    w.unmount()
  })
})
