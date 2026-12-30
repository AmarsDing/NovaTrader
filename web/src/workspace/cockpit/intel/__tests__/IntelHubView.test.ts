import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'

const m = vi.hoisted(() => ({
  listNarratives: vi.fn(),
  getEventImpact: vi.fn(),
  analyzeEventImpact: vi.fn(),
  calibrateEventImpact: vi.fn(),
  queryCausalGraph: vi.fn(),
  seedCausalGraph: vi.fn(),
  overrideCausalEdge: vi.fn(),
  listPolicyDiffs: vi.fn(),
  runPolicyDiff: vi.fn(),
  getHoldingShock: vi.fn(),
  getImpactToday: vi.fn(),
  getImpactCalibration: vi.fn(),
  getImpactChain: vi.fn(),
  listLhbSeatProfiles: vi.fn(),
  getSeatStats: vi.fn(),
  getRegRisk: vi.fn(),
  getEventStudy: vi.fn(),
  listCalendar: vi.fn(),
  getBriefing: vi.fn(),
  runBriefing: vi.fn(),
  hotWords: vi.fn(),
  timeline: vi.fn(),
  getBars: vi.fn(),
  getWatchlist: vi.fn(),
}))

vi.mock('@/api/causal', () => ({
  listNarratives: m.listNarratives,
  getEventImpact: m.getEventImpact,
  analyzeEventImpact: m.analyzeEventImpact,
  calibrateEventImpact: m.calibrateEventImpact,
  queryCausalGraph: m.queryCausalGraph,
  seedCausalGraph: m.seedCausalGraph,
  overrideCausalEdge: m.overrideCausalEdge,
  listPolicyDiffs: m.listPolicyDiffs,
  runPolicyDiff: m.runPolicyDiff,
  getHoldingShock: m.getHoldingShock,
}))
vi.mock('@/api/impact', () => ({
  getImpactToday: m.getImpactToday,
  getImpactCalibration: m.getImpactCalibration,
  getImpactChain: m.getImpactChain,
}))
vi.mock('@/api/regime', () => ({
  listLhbSeatProfiles: m.listLhbSeatProfiles,
}))
vi.mock('@/api/brain', () => ({
  getBriefing: m.getBriefing,
  runBriefing: m.runBriefing,
}))
vi.mock('@/api/intel', () => ({
  CALENDAR_KIND_LABEL: {
    unlock: '解禁',
    earnings: '业绩披露',
    holding_decrease: '减持',
    meeting: '股东大会',
    dividend: '分红',
    policy: '政策',
    other: '其他',
  },
  getEventStudy: m.getEventStudy,
  listCalendar: m.listCalendar,
  hotWords: m.hotWords,
  timeline: m.timeline,
  lagMinutes: () => null,
  SOURCE_TIER_LABEL: { A: '法定披露', B: '媒体研报', C: '快讯社交' },
}))
vi.mock('@/api/market', () => ({
  getWatchlist: m.getWatchlist,
  getBars: m.getBars,
  getRegRisk: m.getRegRisk,
  getSeatStats: m.getSeatStats,
}))
vi.mock('@/stores/auth', () => ({
  useAuthStore: () => ({ isViewer: () => false, operatorName: 'trader1' }),
}))

import IntelHubView from '../../IntelHubView.vue'
import { useSymbolStore } from '@/stores/symbol'
import NtSelect from '@/ui/NtSelect.vue'
import { useAiRequestStore } from '@/stores/ai-request'
import { resetReachabilityState } from '@/utils/offline-guard'

describe('IntelHubView 3-Zone 因果叙事与龙虎榜席位生态终端', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    resetReachabilityState()
    vi.resetAllMocks()

    m.getImpactToday.mockResolvedValue({
      asOf: '2026-12-24T01:30:00Z',
      session: '2026-12-24',
      cells: [
        {
          key: 'policy', label: '政策', kind: 'forecast', direction: 1, headline: '1 条消息在生效，合计偏利好', meanBp: null, lo80: null, hi80: null,
          target: '沪深 300', grade: 'D', gradeLabel: '先验、无幅度', validLabel: '', dataDate: '', stale: false, drivers: [],
          events: [{ profileId: 901, title: '央行超预期下调 LPR 15BP', taxonomy: '货币政策', direction: 1, path: '' }], eventCount: 1, missing: [],
        },
      ],
      sectors: [],
      holdings: [],
      pending: false,
      note: '',
    })
    m.getImpactCalibration.mockResolvedValue({ overall: null, groups: [], recent: [], tampered: 0, note: '还没有冻结过预测' })
    m.getImpactChain.mockRejectedValue(new Error('暂无'))

    m.listNarratives.mockResolvedValue({
      total: 3,
      narratives: [
        {
          id: 11,
          threadKey: 'macro-rate-cut',
          title: '央行超预期下调 LPR 15BP',
          taxonomyCode: 'MACRO.RATE',
          lifecycleStage: 'accelerating',
          viralVelocity: 2.8,
          posteriorProb: 0.86,
          activeUntil: '2026-12-30T00:00:00Z',
          eventCount: 4,
          createdAt: '2026-12-24T01:00:00Z',
          updatedAt: '2026-12-24T01:30:00Z',
        },
        {
          id: 12,
          threadKey: 'rumor-repeat',
          title: '老旧传闻复述：算力加税',
          taxonomyCode: 'POLICY.TECH',
          lifecycleStage: 'fading',
          viralVelocity: 0.4,
          posteriorProb: 0.25,
          activeUntil: '2026-12-25T00:00:00Z',
          eventCount: 9,
          createdAt: '2026-12-24T00:10:00Z',
          updatedAt: '2026-12-24T00:20:00Z',
        },
        {
          id: 13,
          threadKey: 'unlinked-thread',
          title: '尚未生成画像的萌芽叙事',
          taxonomyCode: 'THEME.AI',
          lifecycleStage: 'budding',
          viralVelocity: 1.1,
          posteriorProb: 0.45,
          activeUntil: '2026-12-29T00:00:00Z',
          eventCount: 1,
          createdAt: '2026-12-24T00:05:00Z',
          updatedAt: '2026-12-24T00:05:00Z',
        },
      ],
    })

    // 注意：真实 profileId 为 901 / 902，故意与 NarrativeThread.id (11 / 12) 不同以检验绝不混用
    m.getEventImpact.mockImplementation(async (id: number) => {
      if (id === 901) {
        return {
          id: 901,
          clusterId: 501,
          threadId: 11,
          title: '央行超预期下调 LPR 15BP',
          taxonomyCode: 'MACRO.RATE',
          taxonomyCategory: 'MACRO',
          taxonomyName: '货币利率',
          actOrThreat: 'ACT',
          credibilityTier: 'T1',
          credibilityWeight: 1,
          autoBuyAllowed: true,
          noveltyScore: 92,
          surpriseScore: 0.8,
          mechanisms: ['erp_valuation'],
          scope: 'market',
          horizonType: 'SWING',
          decayModel: 'exponential',
          halfLifeHours: 48,
          initialMagnitude: 88,
          preEventCar: 0.04,
          pricedInRatio: 0.68,
          regimeAtEvent: 'WARM',
          humanVerified: false,
          createdAt: '2026-12-24T01:00:00Z',
          updatedAt: '2026-12-24T01:30:00Z',
          currentDecay: {
            rawDecayed: 84,
            effectiveImpact: 82.4,
            decayFactor: 0.95,
            pricedInFactor: 0.46,
            effectiveHalfLifeHours: 48,
            decayModel: 'exponential',
            pricedInMissing: false,
            elapsedHours: 2,
            expired: false,
          },
          leakage: {
            preEventCar: 0.04,
            expectedCar: 0.058,
            pricedInRatio: 0.68,
            leakageDetected: true,
            status: 'high_leakage_warning',
            warning: '事件前已提前定价 68%',
          },
          narrative: {
            id: 11,
            threadKey: 'macro-rate-cut',
            title: '央行超预期下调 LPR 15BP',
            taxonomyCode: 'MACRO.RATE',
            lifecycleStage: 'accelerating',
            viralVelocity: 2.8,
            posteriorProb: 0.86,
            activeUntil: '2026-12-30T00:00:00Z',
            eventCount: 4,
            createdAt: '2026-12-24T01:00:00Z',
            updatedAt: '2026-12-24T01:30:00Z',
          },
          propagations: [
            {
              id: 301,
              profileId: 901,
              targetNodeId: 3,
              targetKey: 'sector:bank',
              targetName: '银行',
              targetType: 'sector',
              hopCount: 2,
              direction: -1,
              propagatedScore: -12.4,
              causalPath: [
                {
                  edgeId: 88,
                  srcNodeId: 1,
                  srcKey: 'macro:lpr',
                  srcName: 'LPR 下调',
                  dstNodeId: 3,
                  dstKey: 'sector:bank',
                  dstName: '银行',
                  relationType: 'nim_compression',
                  polarity: -1,
                  weight: 0.72,
                  lagDays: 2,
                },
              ],
              histCarT1: null,
              histCarT5: null,
              histCarT20: null,
              histWinRate: null,
              histSampleN: null,
              insufficientSample: true,
            },
          ],
          eventStudy: {
            sampleN: 12,
            insufficientSample: false,
            note: '',
            t1: { sampleN: 12, insufficientSample: false, median: 0.018, p25: 0.005, p75: 0.032, winRate: 0.75 },
            t5: { sampleN: 12, insufficientSample: false, median: 0.035, p25: 0.01, p75: 0.06, winRate: 0.67 },
            t20: { sampleN: 12, insufficientSample: false, median: 0.052, p25: 0.015, p75: 0.09, winRate: 0.67 },
          },
        }
      }
      if (id === 902) {
        return {
          id: 902,
          clusterId: 502,
          threadId: 12,
          title: '老旧传闻复述：算力加税',
          taxonomyCode: 'POLICY.TECH',
          taxonomyCategory: 'POLICY',
          taxonomyName: '科技政策',
          actOrThreat: 'THREAT',
          credibilityTier: 'T4',
          credibilityWeight: 0.2,
          autoBuyAllowed: false,
          noveltyScore: 25,
          surpriseScore: 0.1,
          mechanisms: [],
          scope: 'sector',
          horizonType: 'PULSE',
          decayModel: 'exponential',
          halfLifeHours: 12,
          initialMagnitude: 32,
          preEventCar: null,
          pricedInRatio: 0.2,
          regimeAtEvent: 'WARM',
          humanVerified: false,
          createdAt: '2026-12-24T00:10:00Z',
          updatedAt: '2026-12-24T00:20:00Z',
          currentDecay: {
            rawDecayed: 18,
            effectiveImpact: 15,
            decayFactor: 0.56,
            pricedInFactor: 0.84,
            effectiveHalfLifeHours: 12,
            decayModel: 'exponential',
            pricedInMissing: false,
            elapsedHours: 8,
            expired: false,
          },
          leakage: null,
          narrative: {
            id: 12,
            threadKey: 'rumor-repeat',
            title: '老旧传闻复述：算力加税',
            taxonomyCode: 'POLICY.TECH',
            lifecycleStage: 'fading',
            viralVelocity: 0.4,
            posteriorProb: 0.25,
            activeUntil: '2026-12-25T00:00:00Z',
            eventCount: 9,
            createdAt: '2026-12-24T00:10:00Z',
            updatedAt: '2026-12-24T00:20:00Z',
          },
          propagations: [],
          eventStudy: null,
        }
      }
      throw new Error(`unexpected profile id ${id}`)
    })

    m.queryCausalGraph.mockResolvedValue({
      asOf: '2026-12-24T01:30:00Z',
      rootKey: 'macro:lpr',
      nodes: [
        { id: 1, nodeKey: 'macro:lpr', nodeType: 'macro', name: 'LPR 下调', aliases: [], validFrom: '', validTo: null },
        { id: 2, nodeKey: 'sector:broker', nodeType: 'sector', name: '券商', aliases: [], validFrom: '', validTo: null },
      ],
      edges: [
        {
          id: 77,
          srcNodeId: 1,
          dstNodeId: 2,
          srcKey: 'macro:lpr',
          dstKey: 'sector:broker',
          srcName: 'LPR 下调',
          dstName: '券商',
          relationType: 'erp_valuation',
          polarity: 1,
          weight: 0.82,
          lagDays: 1,
          source: 'seed',
          confidence: 0.9,
          validFrom: '',
          validTo: null,
          recordedAt: '',
        },
      ],
      propagations: [],
    })

    m.listPolicyDiffs.mockResolvedValue({
      total: 1,
      diffs: [
        {
          id: 9,
          sourceDocId: 2,
          prevDocId: 1,
          hawkishDovishDelta: -0.35,
          currStanceScore: -0.4,
          prevStanceScore: -0.05,
          addedPhrases: ['适度宽松', '加强超常规逆周期调节'],
          removedPhrases: ['稳健中性'],
          changedPairs: [{ removed: '保持流动性合理充裕', added: '保持流动性充裕', similarity: 0.86 }],
          pathSurpriseNote: '措辞明显转鸽，强化流动性宽松预期。',
          createdAt: '2026-12-24T01:00:00Z',
        },
      ],
    })

    m.getHoldingShock.mockResolvedValue({
      asOf: '2026-12-24T01:30:00Z',
      book: '',
      holdingCount: 2,
      exposedHoldingCount: 1,
      portfolioNetShock: 18.5,
      items: [
        {
          symbol: '600030.SH',
          name: '中信证券',
          book: 'sim',
          quantity: 1000,
          marketValue: 26500,
          netShockScore: 18.5,
          shockLabel: 'bullish',
          riskFlags: [],
          impact: {
            estimate: { meanBp: 62, lo80: 20, hi80: 104, predLo80: -310, predHi80: 434, probPositive: 0.58 },
            decision: { action: 'notify', label: '只提示', reasons: [], positionScale: 1, needConfirm: false },
            measured: 1,
            priorOnly: 0,
            note: '',
          },
          drivers: [
            {
              profileId: 901,
              clusterId: 501,
              eventTitle: '央行超预期下调 LPR 15BP',
              taxonomyCode: 'MACRO.RATE',
              actOrThreat: 'ACT',
              credibilityTier: 'T1',
              autoBuyAllowed: true,
              matchType: 'sector',
              hopCount: 1,
              direction: 1,
              decayedShock: 18.5,
              targetNodeName: '券商',
              leakageWarning: true,
            },
            {
              profileId: 902,
              clusterId: 502,
              eventTitle: '老旧传闻复述：算力加税',
              taxonomyCode: 'POLICY.TECH',
              actOrThreat: 'THREAT',
              credibilityTier: 'T4',
              autoBuyAllowed: false,
              matchType: 'direct',
              hopCount: 0,
              direction: -1,
              decayedShock: -2.0,
              targetNodeName: '算力',
              leakageWarning: false,
            },
          ],
        },
        {
          symbol: '600519.SH',
          name: '贵州茅台',
          book: 'sim',
          quantity: 100,
          marketValue: 150000,
          netShockScore: null,
          shockLabel: 'unexposed',
          riskFlags: [],
          drivers: [],
        },
      ],
    })

    m.calibrateEventImpact.mockImplementation(async () => ({
      ...(await m.getEventImpact(901)),
      pricedInRatio: 0.95,
      humanVerified: true,
    }))

    m.overrideCausalEdge.mockResolvedValue({
      id: 88,
      srcNodeId: 1,
      dstNodeId: 3,
      srcKey: 'macro:lpr',
      dstKey: 'sector:bank',
      srcName: 'LPR 下调',
      dstName: '银行',
      relationType: 'nim_compression',
      polarity: -1,
      weight: 0.3,
      lagDays: 2,
      source: 'human',
      confidence: 1,
      validFrom: '',
      validTo: null,
      recordedAt: '',
    })

    m.listLhbSeatProfiles.mockResolvedValue({
      count: 4,
      items: [
        {
          seatName: '机构专用',
          seatTag: 'institution',
          winRateT1: 0.65,
          avgPremiumT1: 0.029,
          sampleCnt: 38,
          updatedAt: '2026-12-24T01:30:00Z',
        },
        {
          seatName: '国泰君安南京太平南路营业部',
          seatTag: 'hot_money',
          winRateT1: 0.59,
          avgPremiumT1: 0.036,
          sampleCnt: 22,
          updatedAt: '2026-12-24T01:30:00Z',
        },
        {
          seatName: '中金上海分公司',
          seatTag: 'quant',
          winRateT1: 0.41,
          avgPremiumT1: -0.018,
          sampleCnt: 54,
          updatedAt: '2026-12-24T01:30:00Z',
        },
        {
          seatName: '东财拉萨团结路第二营业部',
          seatTag: 'lasa',
          winRateT1: null,
          avgPremiumT1: null,
          sampleCnt: 16,
          updatedAt: '2026-12-24T01:30:00Z',
        },
      ],
    })

    m.getSeatStats.mockResolvedValue({
      tradeDate: '2026-12-23',
      found: true,
      asOf: '2026-12-23T15:30:00+08:00',
      rows: [
        {
          seat: '机构专用',
          asOf: '2026-12-23',
          lookback: 60,
          sample: 38,
          sampleT5: 32,
          winRateT1: 0.65,
          avgRetT1: 0.029,
          medRetT1: 0.021,
          winRateT5: 0.72,
          avgRetT5: 0.051,
          medRetT5: 0.04,
          source: 'lhb',
        },
      ],
    })

    m.getRegRisk.mockResolvedValue({
      symbol: '600030.SH',
      board: 'main',
      st: false,
      threshold: 20,
      dev3: 3.1,
      dev10: 6.2,
      nextUp: null,
      nextDown: null,
      status: 'normal',
      benchmark: 'index',
      benchmarkCode: '000001.SH',
      days: [],
    })

    m.listCalendar.mockResolvedValue([])
    m.timeline.mockResolvedValue({ sentiment: null, items: [] })
    m.getEventStudy.mockResolvedValue({
      sampleN: 12,
      insufficientSample: false,
      note: '',
      t1: { sampleN: 12, insufficientSample: false, median: 0.018, p25: 0.005, p75: 0.032, winRate: 0.75, tStat: 2.15, pValue: 0.042, ci95Low: 0.004, ci95High: 0.031, significant: true },
      t5: { sampleN: 12, insufficientSample: false, median: 0.035, p25: 0.01, p75: 0.06, winRate: 0.67, tStat: 2.68, pValue: 0.014, ci95Low: 0.012, ci95High: 0.058, significant: true },
      t20: { sampleN: 12, insufficientSample: false, median: 0.052, p25: 0.015, p75: 0.09, winRate: 0.67, tStat: 1.85, pValue: 0.088, ci95Low: -0.005, ci95High: 0.109, significant: false },
    })
    m.seedCausalGraph.mockResolvedValue({ nodesUpserted: 18, edgesUpserted: 24 })
  })

  it('追踪先校验代码，同一交易日的每条情报均有独立标签，降级与空态按接口来源显示', async () => {
    m.getBars.mockResolvedValue(Array.from({ length: 40 }, (_, i) => ({
      time: new Date(Date.UTC(2026, 11, i - 10)).toISOString(), close: 100 + i,
    })))
    m.timeline.mockResolvedValue({ sentiment: null, items: Array.from({ length: 8 }, (_, i) => ({
      id: String(i), time: `2026-12-${i < 6 ? 28 : 29}T0${i}:00:00Z`, title: `消息${i}`, kind: 'news',
    })) })
    m.getWatchlist.mockResolvedValue([{ symbols: ['600519.SH'] }])
    m.getBriefing.mockResolvedValue({
      degraded: true, reason: '模型不可用：llm: unavailable: tier "large" not configured', risks: [' '],
      news: [], evidence: [], positions: [], watchlist: [],
    })
    m.getSeatStats.mockResolvedValue({ found: false, rows: [], tradeDate: '2026-12-29', asOf: '' })
    m.hotWords.mockResolvedValue([])
    const w = mount(IntelHubView, { attachTo: document.body, global: { stubs: {
      IntelLimitThemes: true, SymbolName: true, teleport: true, NtCausalGraph: true, NtCarBoxplot: true,
    } } })
    await flushPromises()
    await w.get('.seat-name-btn').trigger('click')
    expect(w.get('.seat-detail').text()).toContain('机构专用')
    await w.get('.nt-modal [aria-label="关闭"]').trigger('click')
    const input = w.get('.hub-code-form input')
    const submit = () => w.get('.hub-code-form').trigger('submit')
    const originalCode = useSymbolStore().code
    await input.setValue('abc')
    await submit()
    expect(input.attributes('aria-invalid')).toBe('true')
    expect(m.getBars).not.toHaveBeenCalled()
    expect(useSymbolStore().code).toBe(originalCode)
    await input.setValue('000001')
    await submit()
    await flushPromises()
    expect(m.getBars).toHaveBeenCalledTimes(1)
    expect(useSymbolStore().code).toBe('000001.SZ')
    const labels = w.findAll('.anchor__pill')
    expect(labels).toHaveLength(8)
    const xs = labels.map(el => Number(el.attributes('x')))
    for (const [i, label] of labels.entries()) {
      if (i) expect(xs[i] - xs[i - 1]).toBeGreaterThan(32)
      await label.trigger('click')
      expect(w.get('.anchor-card__title').text()).toBe(`消息${i}`)
    }
    expect(w.findAll('.anchor__dot')).toHaveLength(2)
    expect(w.get('.brief__reason').text()).toContain('尚未配置')
    expect(w.find('[aria-label="风险提示"]').exists()).toBe(false)
    expect(w.get('[aria-label="席位追踪"]').text()).toContain('暂无席位统计快照')
    const mine = w.get('[aria-label="和我有关"]')
    await mine.findAll('button').find(b => b.text() === '持仓')!.trigger('click')
    expect(mine.text()).toContain('当前没有持仓')
    const calendar = w.get('[aria-label="事件日历"]')
    await calendar.findAll('button').find(b => b.text().includes('登记'))!.trigger('click')
    await flushPromises()
    const add = w.get('.nt-modal__foot .nt-btn--primary')
    await add.trigger('click')
    await flushPromises()
    expect(w.get('.cal-modal-form [role="alert"]').text()).toContain('事件说明')
    expect(document.activeElement?.getAttribute('aria-label')).toBe('事件说明')
    await w.get('input[aria-label="事件日期"]').setValue('2026-02-30')
    await add.trigger('click')
    expect(w.get('.cal-modal-form [role="alert"]').text()).toContain('有效日期')
    w.unmount()
  })

  it('渲染三栏 Bento（叙事雷达+政策Diff / 因果图谱+龙虎榜四维席位 / CAR+持仓冲击），含后验概率条与陷阱预警', async () => {
    const w = mount(IntelHubView, {
      global: {
        stubs: {
          NtCausalGraph: {
            props: ['edges', 'title'],
            template:
              '<div class="stub-causal-graph" :data-title="title" :data-edge-88-weight="edges.find(e => e.id === 88)?.weight" @click="$emit(\'override-edge\', { edge: { id: 88, srcName: \'LPR 下调\', dstName: \'银行\' }, patch: { weight: 0.3 } })" />',
            emits: ['override-edge', 'select-node', 'update:max-hops'],
          },
          NtCarBoxplot: true,
          NtIntelPriceTrack: true,
          IntelMine: true,
          IntelLimitThemes: true,
          IntelCalendar: true,
          IntelSeats: true,
        },
      },
    })
    await flushPromises()

    // 确认只用真实的 driver.profileId (901 / 902) 调用 getEventImpact，绝不传 NarrativeThread.id (11 / 12 / 13)
    const calledIds = m.getEventImpact.mock.calls.map((c) => c[0])
    expect(calledIds).toEqual(expect.arrayContaining([901, 902]))
    expect(calledIds).not.toContain(11)
    expect(calledIds).not.toContain(12)
    expect(calledIds).not.toContain(13)

    const txt = w.text()
    // 三栏 Bento 结构校验
    expect(w.find('.bento-col--left').exists()).toBe(true)
    expect(w.find('.bento-col--center').exists()).toBe(true)
    expect(w.find('.bento-col--right').exists()).toBe(true)

    expect(txt).toContain('央行超预期下调 LPR 15BP')
    expect(txt).toContain('实锤 GPRA')
    expect(txt).toContain('T1')
    expect(txt).toContain('后验 P(H|E)')
    expect(txt).toContain('86%')
    expect(txt).toContain('泄密 >60%')
    expect(txt).toContain('68%')

    // 低新颖度重复折叠计数（限定检查叙事雷达面板内部）
    const radarEl = w.find('.radar')
    expect(radarEl.text()).toContain('已折叠低新颖度重复叙事')
    expect(radarEl.text()).not.toContain('老旧传闻复述：算力加税')
    await w.find('.radar__fold-toggle').trigger('click')
    expect(radarEl.text()).toContain('老旧传闻复述：算力加税')

    // 政策语义 Diff 左右分栏芯片
    expect(w.find('.pdiff__side-by-side').exists()).toBe(true)
    expect(w.text()).toContain('+ 适度宽松')
    expect(w.text()).toContain('− 稳健中性')

    // 龙虎榜四维席位生态画像表（全量拉取 4 维，本地筛选不擦除其余维度与陷阱预警）
    expect(m.listLhbSeatProfiles).toHaveBeenCalledWith(expect.objectContaining({ limit: 120 }))
    const lhbEl = w.find('.lhb-card')
    expect(lhbEl.exists()).toBe(true)
    expect(lhbEl.text()).toContain('机构专用')
    expect(lhbEl.text()).toContain('顶级游资')
    expect(lhbEl.text()).toContain('高频量化席位')
    expect(lhbEl.text()).toContain('拉萨散户天团')
    expect(lhbEl.text()).toContain('量化核按钮')
    expect(lhbEl.text()).toContain('拉萨接盘')
    expect(lhbEl.text()).toContain('+2.90%')
    expect(lhbEl.text()).toContain('-1.80%')

    // 图谱标题保持精简防溢出，当前叙事在下方焦点条展示
    const graphStubCheck = w.find('.stub-causal-graph')
    expect(graphStubCheck.attributes('data-title')).toBe('因果传导图谱')
    expect(w.find('.graph-focus-strip').text()).toContain('央行超预期下调 LPR 15BP')

    // 持仓冲击透视：跳数语义为「1跳」「直连」，绝不与事件研究/席位次日窗口「T+1」混淆
    const shockEl = w.find('.shock')
    expect(shockEl.text()).toContain('600030')
    expect(shockEl.text()).toContain('利好暴露')
    expect(shockEl.text()).toContain('+18.5')
    expect(shockEl.text()).toContain('1跳')
    expect(shockEl.text()).toContain('直连')
    expect(shockEl.text()).not.toContain('T+1')
    expect(shockEl.text()).toContain('未暴露持仓')

    // 来自 propagations 的边 #88 初始权重 0.72，右键覆写后立即 upsert 至 0.3
    const graphStub = w.find('.stub-causal-graph')
    expect(graphStub.attributes('data-edge-88-weight')).toBe('0.72')
    await graphStub.trigger('click')
    await flushPromises()
    expect(m.overrideCausalEdge).toHaveBeenCalledWith(
      88,
      expect.objectContaining({ weight: 0.3, actor: 'trader1' }),
    )
    expect(graphStub.attributes('data-edge-88-weight')).toBe('0.3')
  })

  it('已关联画像的叙事一键校准调用 calibrateEventImpact；无画像编号的叙事禁用校准且不发出非法 analyze 请求', async () => {
    const w = mount(IntelHubView, {
      global: {
        stubs: {
          NtCausalGraph: true,
          NtCarBoxplot: true,
          NtIntelPriceTrack: true,
          IntelMine: true,
          IntelLimitThemes: true,
          IntelCalendar: true,
          IntelSeats: true,
          Teleport: true,
        },
      },
    })
    await flushPromises()

    const calButtons = w.findAll('.ncard__cal-btn')
    // 第一张（有 profileId=901）可点击，第二张（unlinked-thread，无 profileId/clusterId）禁用
    expect(calButtons[0]!.attributes('disabled')).toBeUndefined()
    expect(calButtons[1]!.attributes('disabled')).toBeDefined()

    await calButtons[0]!.trigger('click')
    await flushPromises()

    const pricedInBtn = w.findAll('.nt-ctx__item').find((b) => b.text().includes('标为已定价'))
    expect(pricedInBtn).toBeTruthy()
    await pricedInBtn!.trigger('click')
    await flushPromises()

    expect(m.calibrateEventImpact).toHaveBeenCalledWith(
      901,
      expect.objectContaining({
        priced_in_ratio: 0.95,
        actor: 'trader1',
        reason_code: 'human_mark_priced_in',
      }),
      { idType: 'profile' },
    )
    expect(m.analyzeEventImpact).not.toHaveBeenCalled()
    expect(w.text()).toContain('已校准')
  })

  it('接口 500 时四张卡都写没取到，不写暂无', async () => {
    const e = Object.assign(new Error('HTTP 500'), { status: 500 })
    for (const fn of [m.queryCausalGraph, m.listNarratives, m.listPolicyDiffs, m.getHoldingShock, m.listLhbSeatProfiles]) fn.mockRejectedValue(e)
    const w = mount(IntelHubView, {
      global: { stubs: { NtIntelPriceTrack: true, IntelMine: true, IntelLimitThemes: true, IntelCalendar: true, IntelSeats: true } },
    })
    await flushPromises()
    for (const t of ['叙事线程没取到', '政策比对没取到', '龙虎榜席位没取到', '持仓冲击没取到']) expect(w.text()).toContain(t)
    for (const t of ['暂无活跃叙事线程', '暂无政策语义比对', '暂无龙虎榜四维席位画像', '当前账户尚无持仓记录']) expect(w.text()).not.toContain(t)
    w.unmount()
  })

  it('后端离线时收口为顶栏 1 条统一状态与「全部重连」，零虚线 .nt-offline-state 框与零无限骨架屏', async () => {
    const netErr = new TypeError('Failed to fetch')
    m.listNarratives.mockRejectedValue(netErr)
    m.queryCausalGraph.mockRejectedValue(netErr)
    m.listPolicyDiffs.mockRejectedValue(netErr)
    m.getHoldingShock.mockRejectedValue(netErr)
    m.listLhbSeatProfiles.mockRejectedValue(netErr)

    const w = mount(IntelHubView, {
      global: {
        stubs: {
          NtIntelPriceTrack: true,
          IntelMine: true,
          IntelLimitThemes: true,
          IntelCalendar: true,
          IntelSeats: true,
        },
      },
    })
    await flushPromises()

    // 零无限骨架屏残留 & 零冗余虚线 .nt-offline-state 框
    expect(w.findAll('.nt-skel').length).toBe(0)
    expect(w.findAll('.nt-offline-state').length).toBe(0)

    // 顶栏单一统一离线状态胶囊 + 单一「全部重连」按钮
    const hubConn = w.find('.hub-conn')
    expect(hubConn.exists()).toBe(true)
    expect(hubConn.text()).toContain('后端离线 · 5/5 已收敛')
    const reconnectBtns = w.findAll('.hub-reconnect-btn')
    expect(reconnectBtns).toHaveLength(1)
    expect(reconnectBtns[0]!.text()).toContain('全部重连')

    // 卡片内部零重复「重新连接」按钮，均呈细线空态与 —
    expect(w.find('.bento-grid').text()).not.toContain('重新连接')
    expect(w.text()).toContain('暂无数据 · 离线')

    const shockEl = w.find('.shock')
    expect(shockEl.text()).toContain('暂无数据 · 离线')
    expect(shockEl.text()).toContain('—')

    const lhbEl = w.find('.lhb-card')
    expect(lhbEl.text()).toContain('暂无数据 · 离线')
    expect(lhbEl.text()).toContain('—')

    // 点击唯一「全部重连」统一刷新全部 5 路因果与席位接口
    m.listNarratives.mockClear()
    m.queryCausalGraph.mockClear()
    m.listPolicyDiffs.mockClear()
    m.getHoldingShock.mockClear()
    m.listLhbSeatProfiles.mockClear()
    await reconnectBtns[0]!.trigger('click')
    await flushPromises()
    expect(m.listNarratives).toHaveBeenCalledTimes(1)
    expect(m.queryCausalGraph).toHaveBeenCalledTimes(1)
    expect(m.listPolicyDiffs).toHaveBeenCalledTimes(1)
    expect(m.getHoldingShock).toHaveBeenCalledTimes(1)
    expect(m.listLhbSeatProfiles).toHaveBeenCalledTimes(1)
  })

  it('龙虎榜按「机构」筛选时仅过滤表格行，完整保留四维生态概览、量化/拉萨陷阱预警与顶栏预警计数', async () => {
    const w = mount(IntelHubView, {
      global: {
        stubs: {
          NtCausalGraph: true,
          NtCarBoxplot: true,
          NtIntelPriceTrack: true,
          IntelMine: true,
          IntelLimitThemes: true,
          IntelCalendar: true,
          IntelSeats: true,
        },
      },
    })
    await flushPromises()

    expect(m.listLhbSeatProfiles).toHaveBeenCalledTimes(1)
    const alertCountBefore = w.find('.hub-alert-btn .mono').text()
    expect(alertCountBefore).toBe('3')

    // 点击「机构专用」维度卡片进行过滤
    const dimBtns = w.findAll('.lhb-dim')
    expect(dimBtns).toHaveLength(4)
    await dimBtns[0]!.trigger('click')
    await flushPromises()

    // 绝不带 tag 重拉覆写全量数据
    expect(m.listLhbSeatProfiles).toHaveBeenCalledTimes(1)

    // 表格仅剩机构专用 1 行，不含中金/拉萨行
    const tableBody = w.find('.lhb-card tbody').text()
    expect(tableBody).toContain('机构专用')
    expect(tableBody).not.toContain('中金上海分公司')
    expect(tableBody).not.toContain('东财拉萨团结路第二营业部')

    // 4 个维度概览卡完好保留；重复的表上 .lhb-traps 已移除，陷阱预警统一收口在顶栏「预警」弹框
    expect(dimBtns[0]!.text()).toContain('1')
    expect(dimBtns[1]!.text()).toContain('1')
    expect(dimBtns[2]!.text()).toContain('1')
    expect(dimBtns[3]!.text()).toContain('1')
    expect(w.find('.lhb-traps').exists()).toBe(false)
    expect(w.find('.hub-alert-btn .mono').text()).toBe('3')
    await w.find('.hub-alert-btn').trigger('click')
    await flushPromises()
    expect(document.body.textContent || w.text()).toContain('量化主导陷阱')
    expect(document.body.textContent || w.text()).toContain('拉萨天团预警')
  })

  it('没有持仓时也按叙事关联的字符串画像号读取详情，不使用线程号或不安全的数字', async () => {
    m.getHoldingShock.mockResolvedValueOnce({ items: [] })
    m.listNarratives.mockResolvedValueOnce({ total: 2, narratives: [
      { id: 11, title: '利率', threadKey: 'macro-rate-cut', profileId: '901', clusterId: '501' },
      { id: 18, title: '测试', threadKey: 'test', profileId: '99999999999999999', clusterId: '700' },
    ] })
    const w = mount(IntelHubView, { global: { stubs: { NtCausalGraph: true, NtCarBoxplot: true, NtIntelPriceTrack: true, IntelSeats: true } } })
    await flushPromises()
    expect(m.getEventImpact).toHaveBeenCalledWith(901, expect.objectContaining({ idType: 'profile' }))
    expect(m.getEventImpact).toHaveBeenCalledWith(700, expect.objectContaining({ idType: 'cluster' }))
    expect(m.getEventImpact.mock.calls.map(([id]) => id)).not.toContain(18)
    w.unmount()
  })

  it('接口首条为低新颖度折叠叙事时，仍自动选中 I(t) 最高的主栏叙事作为初始焦点', async () => {
    // 故意把低新颖度折叠项（rumor-repeat）排在 API 返回第 0 位
    m.listNarratives.mockResolvedValueOnce({
      total: 2,
      narratives: [
        {
          id: 12,
          threadKey: 'rumor-repeat',
          title: '老旧传闻复述：算力加税',
          taxonomyCode: 'POLICY.TECH',
          lifecycleStage: 'fading',
          viralVelocity: 0.4,
          posteriorProb: 0.25,
          activeUntil: '2026-12-25T00:00:00Z',
          eventCount: 9,
          createdAt: '2026-12-24T00:10:00Z',
          updatedAt: '2026-12-24T00:20:00Z',
        },
        {
          id: 11,
          threadKey: 'macro-rate-cut',
          title: '央行超预期下调 LPR 15BP',
          taxonomyCode: 'MACRO.RATE',
          lifecycleStage: 'accelerating',
          viralVelocity: 2.8,
          posteriorProb: 0.86,
          activeUntil: '2026-12-30T00:00:00Z',
          eventCount: 4,
          createdAt: '2026-12-24T01:00:00Z',
          updatedAt: '2026-12-24T01:30:00Z',
        },
      ],
    })

    const w = mount(IntelHubView, {
      global: {
        stubs: {
          NtCausalGraph: true,
          NtCarBoxplot: true,
          NtIntelPriceTrack: true,
          IntelMine: true,
          IntelLimitThemes: true,
          IntelCalendar: true,
          IntelSeats: true,
        },
      },
    })
    await flushPromises()

    expect(w.find('.graph-focus-strip').text()).toContain('央行超预期下调 LPR 15BP')
    expect(w.find('.ncard.is-selected').text()).toContain('央行超预期下调 LPR 15BP')
  })

  it('深度遥测与交互：扩散速度/快捷筛选、路径检视器、CAR 窗口非对称比、四象限切换、发散冲击贡献与政策相似度展开', async () => {
    // 政策 Diff 构造 4 条逐句改写以检验展开/收起
    m.listPolicyDiffs.mockResolvedValueOnce({
      total: 1,
      diffs: [
        {
          id: 9,
          sourceDocId: 2,
          prevDocId: 1,
          hawkishDovishDelta: -0.35,
          currStanceScore: -0.4,
          prevStanceScore: -0.05,
          addedPhrases: ['适度宽松'],
          removedPhrases: ['稳健中性'],
          changedPairs: [
            { removed: '保持流动性合理充裕', added: '保持流动性充裕', similarity: 0.86 },
            { removed: '句2旧', added: '句2新', similarity: 0.72 },
            { removed: '句3旧', added: '句3新', similarity: 0.68 },
            { removed: '句4旧', added: '句4新', similarity: 0.54 },
          ],
          pathSurpriseNote: '措辞明显转鸽。',
          createdAt: '2026-12-24T01:00:00Z',
        },
      ],
    })

    // 因果图谱混入一个不相关种子孤立根（macro:oil -> sector:ship），验证默认聚焦子图自动隔离
    m.queryCausalGraph.mockResolvedValueOnce({
      asOf: '2026-12-24T01:30:00Z',
      rootKey: 'macro:lpr',
      nodes: [
        { id: 1, nodeKey: 'macro:lpr', nodeType: 'macro', name: 'LPR 下调', aliases: [], validFrom: '', validTo: null },
        { id: 2, nodeKey: 'sector:broker', nodeType: 'sector', name: '券商', aliases: [], validFrom: '', validTo: null },
        { id: 9, nodeKey: 'macro:oil', nodeType: 'macro', name: '原油暴涨', aliases: [], validFrom: '', validTo: null },
        { id: 10, nodeKey: 'sector:ship', nodeType: 'sector', name: '航运', aliases: [], validFrom: '', validTo: null },
      ],
      edges: [
        {
          id: 77,
          srcNodeId: 1,
          dstNodeId: 2,
          srcKey: 'macro:lpr',
          dstKey: 'sector:broker',
          srcName: 'LPR 下调',
          dstName: '券商',
          relationType: 'erp_valuation',
          polarity: 1,
          weight: 0.82,
          lagDays: 1,
          source: 'seed',
          confidence: 0.9,
          validFrom: '',
          validTo: null,
          recordedAt: '',
        },
        {
          id: 78,
          srcNodeId: 9,
          dstNodeId: 10,
          srcKey: 'macro:oil',
          dstKey: 'sector:ship',
          srcName: '原油暴涨',
          dstName: '航运',
          relationType: 'freight_up',
          polarity: 1,
          weight: 0.7,
          lagDays: 1,
          source: 'seed',
          confidence: 0.8,
          validFrom: '',
          validTo: null,
          recordedAt: '',
        },
      ],
      propagations: [],
    })

    const w = mount(IntelHubView, {
      global: {
        stubs: {
          NtCausalGraph: {
            props: ['nodes', 'height', 'readonly'],
            template:
              '<div class="stub-graph" :data-height="height" :data-readonly="String(readonly)" :data-node-count="nodes.length" @click="$emit(\'select-node\', { id: 3, nodeKey: \'sector:bank\', nodeType: \'sector\', name: \'银行\', aliases: [], validFrom: \'\', validTo: null })" />',
            emits: ['select-node', 'select-edge', 'select-path', 'override-edge', 'update:max-hops'],
          },
          NtCarBoxplot: {
            props: ['height'],
            template:
              '<div class="stub-car" :data-height="height" @click="$emit(\'select-horizon\', \'t5\')" />',
            emits: ['select-horizon'],
          },
          NtIntelPriceTrack: true,
          IntelMine: true,
          IntelLimitThemes: true,
          IntelCalendar: true,
          IntelSeats: true,
        },
      },
    })
    await flushPromises()

    // 1) NarrativeRadarPanel 展示 viralVelocity & eventCount 芯片 + 快捷筛选
    const radarEl = w.find('.radar')
    expect(radarEl.text()).toContain('2.8x/h')
    expect(radarEl.text()).toContain('4源')
    const filterBtns = radarEl.findAll('.radar__filter-pill')
    expect(filterBtns.map((b) => b.text())).toEqual(['全部', 'GPRA实锤', '泄密>60%', '禁T4'])
    await filterBtns[1]!.trigger('click') // GPRA实锤
    expect(radarEl.findAll('.ncard')).toHaveLength(1)
    await filterBtns[0]!.trigger('click') // 恢复全部

    // 2) NtCausalGraph 接收 height="100%" / readonly="false" 且隔离无关孤立种子根（3 个连通节点而非 5 个）
    const graphStub = w.find('.stub-graph')
    expect(graphStub.attributes('data-height')).toBe('100%')
    expect(graphStub.attributes('data-readonly')).toBe('false')
    expect(graphStub.attributes('data-node-count')).toBe('3')
    expect(w.find('.graph-scope-btn').text()).toContain('全量图谱')
    await w.find('.graph-scope-btn').trigger('click')
    expect(graphStub.attributes('data-node-count')).toBe('5')

    // 点击节点呼出内联因果路径检视器
    await graphStub.trigger('click')
    const inspector = w.find('.graph-inspector')
    expect(inspector.exists()).toBe(true)
    expect(inspector.text()).toContain('LPR 下调 → 银行')
    expect(inspector.text()).toContain('权 0.72')
    expect(inspector.text()).toContain('滞 2d')

    // 3) NtCarBoxplot 接收 height="100%" 并联动 @select-horizon 展示非对称比
    const carStub = w.find('.stub-car')
    expect(carStub.attributes('data-height')).toBe('100%')
    await carStub.trigger('click')
    const horizonStrip = w.find('.car-horizon-strip')
    expect(horizonStrip.exists()).toBe(true)
    expect(horizonStrip.text()).toContain('T+5')
    expect(horizonStrip.text()).toContain('N=12')
    expect(horizonStrip.text()).toContain('非对称 6.00x')

    // 4) PolicySemanticDiffCard 渲染 similarity 徽标与 >3 条展开/收起按钮
    const pdiffEl = w.find('.pdiff')
    expect(pdiffEl.text()).toContain('86% 相似')
    expect(pdiffEl.findAll('.pdiff__pair')).toHaveLength(3)
    await pdiffEl.find('.pdiff__pairs-toggle').trigger('click')
    expect(pdiffEl.findAll('.pdiff__pair')).toHaveLength(4)
    expect(pdiffEl.text()).toContain('54% 相似')

    // 5) LhbSeatEcologyCard 展示期望边际列并支持切换四象限视图
    const lhbEl = w.find('.lhb-card')
    expect(lhbEl.text()).toContain('期望边际')
    await lhbEl.find('.lhb-view-toggle').trigger('click')
    expect(lhbEl.find('.lhb-quad__svg').exists()).toBe(true)
    expect(lhbEl.findAll('.lhb-quad__dot')).toHaveLength(3)

    // 6) HoldingShockCard 主数字为 bp + 80% 区间，±100 综合分退为次要信息；点击驱动反选叙事
    const shockEl = w.find('.shock')
    expect(shockEl.find('.shock__meter-zero').exists()).toBe(true)
    expect(shockEl.find('.shock__meter-range').exists()).toBe(true)
    expect(shockEl.find('.shock__score').text()).toBe('+62 bp')
    expect(shockEl.text()).toContain('−310 ~ +434 bp')
    expect(shockEl.text()).toContain('综合分 +18.5')
    const driverBtn = shockEl.findAll('.shock__driver')[1]! // 第二个驱动：老旧传闻复述
    await driverBtn.trigger('click')
    await flushPromises()
    expect(w.find('.graph-focus-strip').text()).toContain('老旧传闻复述：算力加税')
  })

  it('首屏先给今日影响，点开消息打开说明抽屉并按画像编号取传导链', async () => {
    const w = mount(IntelHubView, {
      global: {
        stubs: {
          NtCausalGraph: {
            props: ['edges', 'title'],
            template:
              '<div class="stub-causal-graph" :data-title="title" :data-edge-88-weight="edges.find(e => e.id === 88)?.weight" @click="$emit(\'override-edge\', { edge: { id: 88, srcName: \'LPR 下调\', dstName: \'银行\' }, patch: { weight: 0.3 } })" />',
            emits: ['override-edge', 'select-node', 'update:max-hops'],
          },
          NtCarBoxplot: true,
          NtIntelPriceTrack: true,
          IntelMine: true,
          IntelLimitThemes: true,
          IntelCalendar: true,
          IntelSeats: true,
        },
      },
    })
    await flushPromises()
    expect(w.find('.mib').text()).toContain('先验、无幅度')
    await w.find('[data-testid="impact-cell-policy"]').trigger('click')
    await w.find('.mib__event').trigger('click')
    await flushPromises()
    expect(m.getImpactChain).toHaveBeenCalledWith(901, expect.objectContaining({ idType: 'profile' }))
    expect(document.querySelector('.eid')?.textContent).toContain('这条事件的影响没取到')
    w.unmount()
  })

  it('瞬态离线刷新保留已有持仓与席位缓存并标注「离线缓存」，绝不误清空已拉取数据', async () => {
    const w = mount(IntelHubView, {
      global: {
        stubs: {
          NtCausalGraph: true,
          NtCarBoxplot: true,
          NtIntelPriceTrack: true,
          IntelMine: true,
          IntelLimitThemes: true,
          IntelCalendar: true,
          IntelSeats: true,
        },
      },
    })
    await flushPromises()
    expect(w.find('.shock').text()).toContain('600030')
    expect(w.find('.lhb-card').text()).toContain('机构专用')

    // 模拟随后发生瞬态网络断连
    const netErr = new TypeError('Failed to fetch')
    m.listNarratives.mockRejectedValue(netErr)
    m.queryCausalGraph.mockRejectedValue(netErr)
    m.listPolicyDiffs.mockRejectedValue(netErr)
    m.getHoldingShock.mockRejectedValue(netErr)
    m.listLhbSeatProfiles.mockRejectedValue(netErr)

    await w.find('button[aria-label="刷新因果情报工作台"]').trigger('click')
    await flushPromises()

    // 持仓冲击与龙虎榜席位保留缓存数据，同时头部展示「离线缓存」徽标，且零虚线盒
    expect(w.findAll('.nt-offline-state')).toHaveLength(0)
    expect(w.find('.shock').text()).toContain('离线缓存')
    expect(w.find('.shock').text()).toContain('600030')
    expect(w.find('.lhb-card').text()).toContain('离线缓存')
    expect(w.find('.lhb-card').text()).toContain('机构专用')
  })

  it('Wave 2 Track C：参数化 EventStudy 显著性、空图谱 seedCausalGraph CTA、生命周期筛选、懒生成画像、精准 AI 传播标的与政策 Diff 解耦联动', async () => {
    m.analyzeEventImpact.mockResolvedValue({
      id: 903,
      clusterId: 503,
      threadId: 13,
      title: '尚未生成画像的萌芽叙事',
      taxonomyCode: 'THEME.AI',
      taxonomyCategory: 'THEME',
      taxonomyName: 'AI 算力',
      actOrThreat: 'ACT',
      credibilityTier: 'T2',
      credibilityWeight: 0.8,
      autoBuyAllowed: true,
      noveltyScore: 90,
      surpriseScore: 0.6,
      mechanisms: [],
      scope: 'sector',
      horizonType: 'SWING',
      decayModel: 'exponential',
      halfLifeHours: 24,
      initialMagnitude: 70,
      preEventCar: null,
      pricedInRatio: 0.15,
      regimeAtEvent: 'WARM',
      humanVerified: false,
      createdAt: '2026-12-24T01:00:00Z',
      updatedAt: '2026-12-24T01:00:00Z',
      currentDecay: {
        rawDecayed: 66,
        effectiveImpact: 64,
        decayFactor: 0.94,
        pricedInFactor: 0.9,
        effectiveHalfLifeHours: 24,
        decayModel: 'exponential',
        pricedInMissing: false,
        elapsedHours: 1,
        expired: false,
      },
      leakage: null,
      narrative: null,
      propagations: [
        {
          id: 401,
          profileId: 903,
          targetNodeId: 8,
          targetKey: '300308.SZ',
          targetName: '中际旭创',
          targetType: 'stock',
          hopCount: 1,
          direction: 1,
          propagatedScore: 24.5,
          causalPath: [],
          histCarT1: null,
          histCarT5: null,
          histCarT20: null,
          histWinRate: null,
          histSampleN: null,
          insufficientSample: true,
        },
      ],
      eventStudy: null,
    })

    // 注入持仓监管异动 + 问询公告 + 近7日解禁日历
    m.getRegRisk.mockResolvedValue({
      symbol: '600030.SH',
      board: 'main',
      st: false,
      threshold: 20,
      dev3: 21.4,
      dev10: 28.5,
      nextUp: null,
      nextDown: null,
      status: 'abnormal',
      benchmark: 'index',
      benchmarkCode: '000001.SH',
      days: [],
    })
    m.timeline.mockResolvedValue({
      sentiment: -0.3,
      items: [
        {
          id: 'ann-1',
          title: '关于收到交易所问询函及大股东减持计划的公告',
          time: '2026-12-24T01:10:00Z',
          sentiment: -0.5,
          importance: 5,
          source: '上交所',
          kind: 'announcement',
        },
      ],
    })
    const todayStr = new Date().toISOString().slice(0, 10)
    m.listCalendar.mockResolvedValue([
      {
        id: 'cal-1',
        date: todayStr,
        symbol: '600030.SH',
        kind: 'unlock',
        title: '首发限售股解禁',
        origin: 'manual',
        newsId: '',
        operator: 'trader1',
      },
    ])

    const w = mount(IntelHubView, {
      global: {
        stubs: {
          NtCausalGraph: true,
          NtCarBoxplot: true,
          NtIntelPriceTrack: true,
          IntelMine: true,
          IntelLimitThemes: true,
          IntelCalendar: true,
          IntelSeats: true,
          Teleport: true,
        },
      },
    })
    await flushPromises()

    // 1) 参数化 Event Study 显著性（t-stat / p-value / 95% CI）
    expect(m.getEventStudy).toHaveBeenCalledWith(901, expect.any(Object))
    const carStrip = w.find('.car-horizon-strip')
    expect(carStrip.exists()).toBe(true)
    expect(carStrip.text()).toContain('t=+2.68')
    expect(carStrip.text()).toContain('p=0.014*')
    expect(carStrip.text()).toContain('95%CI [+1.20%, +5.80%]')

    // 2) HoldingShockCard 融合监管偏离 + 问询公告 + 日历雷区
    const shockText = w.find('.shock').text()
    expect(shockText).toContain('异动 3d:21%')
    expect(shockText).toContain('关于收到交易所问询函')

    // 3) 龙虎榜统一 T+5 胜率 + T-1 日期戳 + 1d/3d 严格隔离
    const lhbText = w.find('.lhb-card').text()
    expect(lhbText).toContain('72%')
    expect(lhbText).toContain('12-23')
    const scope3dBtn = w.findAll('.lhb-card button').find((b) => b.text().trim() === '3日榜')
    expect(scope3dBtn).toBeTruthy()
    await scope3dBtn!.trigger('click')
    expect(w.find('.lhb-card').text()).toContain('当前 3 日龙虎榜口径暂无席位记录')

    // 4) NarrativeRadarPanel 生命周期阶段筛选 + 懒生成画像 + AI 传入传播标的而非默认 600519.SH
    const buddingBtn = w.findAll('.radar__stage-pill').find((b) => b.text().trim() === '萌芽')
    expect(buddingBtn).toBeTruthy()
    await buddingBtn!.trigger('click')
    expect(w.findAll('.radar .ncard')).toHaveLength(1)
    expect(w.find('.radar .ncard').text()).toContain('尚未生成画像的萌芽叙事')

    await w.find('.ncard__gen-btn').trigger('click')
    await flushPromises()
    expect(m.analyzeEventImpact).toHaveBeenCalledWith(
      expect.objectContaining({ title: '尚未生成画像的萌芽叙事', thread_key: 'unlinked-thread' }),
      expect.any(Object),
    )

    // 触发右键菜单「交给智脑事件推演」，校验传入的 symbol 为传播目标 300308.SZ（而非默认 600519.SH）
    await w.find('.radar .ncard').trigger('contextmenu', { clientX: 50, clientY: 50 })
    await flushPromises()
    const askAiBtn = w.findAll('.nt-ctx__item').find((b) => b.text().includes('交给智脑事件推演'))
    expect(askAiBtn).toBeTruthy()
    await askAiBtn!.trigger('click')
    const aiStore = useAiRequestStore()
    expect(aiStore.current?.symbol).toBe('300308.SZ')
    expect(aiStore.current?.symbol).not.toBe('600519.SH')

    // 5) PolicySemanticDiffCard 丰富文档标题 + AI 解读 + 联动图谱
    const pdiffEl = w.find('.pdiff')
    expect(pdiffEl.find('.pdiff__doc-title').text()).toContain('高层宏观定调 · 适度宽松')
    await pdiffEl.find('.pdiff__ai-btn').trigger('click')
    expect(aiStore.current?.task).toBe('event')
    expect(aiStore.current?.context).toContain('适度宽松')

    // 6) 模式感知跨航道导航 emits（点击「作战」发出 inspect-symbol & navigate('command')）
    const drillBtn = w.findAll('.hub-code-form button').find((b) => b.text().trim() === '作战')
    expect(drillBtn).toBeTruthy()
    await drillBtn!.trigger('click')
    expect(w.emitted('inspect-symbol')?.[0]).toEqual(['600519.SH'])
    expect(w.emitted('navigate')?.[0]).toEqual(['command'])
  })

  it('PIT 重新查询雷达和图谱，拒绝未来创建或更新的版本，实时回切不再携带截止时间', async () => {
    const w = mount(IntelHubView, { global: { stubs: {
      NtCausalGraph: true, NtCarBoxplot: true, NtIntelPriceTrack: true,
      IntelMine: true, IntelLimitThemes: true, IntelCalendar: true, IntelSeats: true, NtSelect: true,
    } } })
    await flushPromises()
    const pit = w.getComponent(NtSelect)
    const past = '2000-01-01T00:00:00Z'
    const future = '2100-01-01T00:00:00Z'
    m.listNarratives.mockResolvedValueOnce({ narratives: [
      { id: 30, threadKey: 'visible', title: '截止可见', createdAt: past, updatedAt: past },
      { id: 31, threadKey: 'new', title: '未来新增', createdAt: future, updatedAt: future },
      { id: 32, threadKey: 'changed', title: '未来改写', createdAt: past, updatedAt: future },
    ] })
    pit.vm.$emit('update:modelValue', '30')
    await flushPromises()
    const asOf = m.listNarratives.mock.lastCall?.[0].asOf
    expect(Date.parse(asOf)).toBeLessThan(Date.now())
    expect(m.queryCausalGraph.mock.lastCall?.[0].asOf).toBe(asOf)
    expect(m.getHoldingShock.mock.lastCall?.[0].asOf).toBe(asOf)
    expect(w.findAll('.ncard')).toHaveLength(1)
    expect(w.get('.ncard').text()).toContain('截止可见')
    pit.vm.$emit('update:modelValue', '')
    await flushPromises()
    expect(m.listNarratives.mock.lastCall?.[0].asOf).toBeUndefined()
    expect(w.get('.radar').text()).toContain('央行超预期下调')
    w.unmount()
  })

  it('根节点 404 清除旧图，阶段筛选改选可见焦点，无匹配时清除焦点', async () => {
    const w = mount(IntelHubView, { global: { stubs: {
      NtCausalGraph: true, NtCarBoxplot: true, NtIntelPriceTrack: true,
      IntelMine: true, IntelLimitThemes: true, IntelCalendar: true, IntelSeats: true,
    } } })
    await flushPromises()
    expect(w.find('nt-causal-graph-stub').exists()).toBe(true)
    m.queryCausalGraph.mockRejectedValueOnce(Object.assign(new Error('节点无效'), { status: 404 }))
    await w.get('.ncard.is-selected').trigger('click')
    await flushPromises()
    expect(w.find('nt-causal-graph-stub').exists()).toBe(false)
    expect(w.get('.bento-slot--graph').text()).toContain('暂无有效传导节点')
    await w.findAll('.radar__stage-pill').find((b) => b.text() === '萌芽')!.trigger('click')
    await flushPromises()
    expect(w.get('.graph-focus-strip').text()).toContain('尚未生成画像的萌芽叙事')
    await w.findAll('.radar__filter-pill')[1]!.trigger('click')
    await flushPromises()
    expect(w.find('.graph-focus-strip').exists()).toBe(false)
    expect(w.find('nt-causal-graph-stub').exists()).toBe(false)
    w.unmount()
  })

  it('空因果图谱展示「初始化种子图谱」CTA，点击调用 seedCausalGraph 并重新拉取图谱', async () => {
    m.listNarratives.mockResolvedValueOnce({ total: 0, narratives: [] })
    m.getHoldingShock.mockResolvedValueOnce({
      asOf: '',
      book: '',
      holdingCount: 0,
      exposedHoldingCount: 0,
      portfolioNetShock: null,
      items: [],
    })
    m.queryCausalGraph.mockResolvedValueOnce({
      asOf: '',
      rootKey: '',
      nodes: [],
      edges: [],
      propagations: [],
    })

    const w = mount(IntelHubView, {
      global: {
        stubs: {
          NtCausalGraph: true,
          NtCarBoxplot: true,
          NtIntelPriceTrack: true,
          IntelMine: true,
          IntelLimitThemes: true,
          IntelCalendar: true,
          IntelSeats: true,
        },
      },
    })
    await flushPromises()

    const seedBtn = w.find('.seed-graph-btn')
    expect(seedBtn.exists()).toBe(true)
    expect(seedBtn.text()).toContain('初始化种子图谱')
    await seedBtn.trigger('click')
    await flushPromises()
    expect(m.seedCausalGraph).toHaveBeenCalledTimes(1)
    expect(m.queryCausalGraph).toHaveBeenCalledTimes(2)
  })
})
