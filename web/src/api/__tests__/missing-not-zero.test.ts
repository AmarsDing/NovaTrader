import { createPinia, setActivePinia } from 'pinia'
import { mount, shallowMount, type VueWrapper } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { nextTick } from 'vue'
import { normalizeBrinsonAttribution, normalizeMonteCarlo, normalizeTrustBar } from '@/api/backtest'
import {
  fetchAuctionBoard,
  fetchLiveTca,
  fetchMetrics28,
  fetchMicrostructure,
  fetchPortfolioMatrix,
  type CallAuctionBoardReport,
} from '@/api/deep'
import { normalizeHorizonCarStats } from '@/api/intel'
import { getAuction, getIntradayAlerts, getLimitPremium, getQuote, listSectors } from '@/api/market'
import { brainLatencyHistogram, getFrozenEmotion } from '@/api/brain'
import { getRiskLimits, normalizeRiskLimitValue } from '@/api/risk'
import { normalizeSignal } from '@/api/signals'
import { getDriverAttributions } from '@/api/strategy'
import { request } from '@/api/http'
import NtEmpty from '@/ui/NtEmpty.vue'
import NtMissing from '@/ui/NtMissing.vue'
import { ppText, ratioPct } from '@/utils/format'
import { signedPp, signedRatioPct } from '@/view/panorama'
import NtAttributionWaterfall from '@/viz/NtAttributionWaterfall.vue'
import NtCarBoxplot, { type CarStudyInput } from '@/viz/NtCarBoxplot.vue'
import NtDepthBoard from '@/viz/NtDepthBoard.vue'
import NtEChart from '@/viz/NtEChart.vue'
import NtGauge from '@/viz/NtGauge.vue'
import NtSectorBar from '@/viz/NtSectorBar.vue'
import NtSparkline from '@/viz/NtSparkline.vue'
import DeckScannerColumn from '@/workspace/cockpit/deck/DeckScannerColumn.vue'

vi.mock('@/api/http', () => ({ request: vi.fn() }))

const echartMock = vi.hoisted(() => ({
  setOption: vi.fn(),
  clear: vi.fn(),
  resize: vi.fn(),
  dispose: vi.fn(),
  on: vi.fn(),
  getZr: () => ({ storage: { getDisplayList: () => [] }, refreshImmediately: vi.fn() }),
}))

vi.mock('echarts/core', () => ({
  use: vi.fn(),
  init: vi.fn(() => echartMock),
}))

const requestMock = vi.mocked(request)
const wrappers: VueWrapper[] = []

// api-fill 批次：getQuote/getIntradayAlerts/normalizeSignal 回填名称字典，函数体内 useSecurityStore，需激活 pinia
beforeEach(() => {
  setActivePinia(createPinia())
  vi.stubGlobal(
    'ResizeObserver',
    class {
      observe() {}
      disconnect() {}
    },
  )
})

afterEach(() => {
  wrappers.splice(0).forEach((w) => w.unmount())
  vi.unstubAllGlobals()
})

/**
 * 「没取到≠0」（P3-10c）fix 字段贯通钉死：
 * 后端折叠破口修复后，proto optional 缺键必须在归一化层落到 null（显「—」/「样本不足」），
 * 不得回退成 0 伪装读数；哨兵字段（键恒在/契约 0=未知）保持 ?? 0，不得误改 ?? null。
 */
describe('P3-10c fix 字段：缺键贯通 null，不落 0', () => {
  beforeEach(() => {
    requestMock.mockReset()
    // api-fill 批次：getQuote/getIntradayAlerts/normalizeSignal 回填名称字典，函数体内 useSecurityStore，需激活 pinia
    setActivePinia(createPinia())
  })

  it('getAuction：四推导字段缺键 → null；auctionAmount 键恒在缺键按哨兵 0', async () => {
    requestMock.mockResolvedValue({
      found: true,
      totalAmount: 1_000_000,
      limitUpCount: 1,
      limitUps: [
        // 新股：无 auction_pct / vol_ratio / turnover / unmatched 键（proto optional 省略发送）
        { symbol: '000001.SZ', auction_amount: 500_000, auction_limit_up: true },
        // 平开真 0 必须原样贯通，不得被吞成 null
        { symbol: '600519.SH', auction_pct: 0, auction_amount: 300_000, auction_vol_ratio: 0, auction_turnover: 0, auction_unmatched: 0, auction_limit_up: false },
      ],
      topRush: [],
      asOf: '09:25',
    })
    const s = await getAuction()
    expect(s.limitUps[0]).toMatchObject({
      symbol: '000001.SZ',
      auctionPct: null,
      auctionVolRatio: null,
      auctionTurnover: null,
      auctionUnmatched: null,
      auctionAmount: 500_000,
    })
    expect(s.limitUps[1]).toMatchObject({ auctionPct: 0, auctionVolRatio: 0, auctionTurnover: 0, auctionUnmatched: 0 })
  })

  it('getLimitPremium：openAvg/highAvg 缺键 → null；sample/limitAgain/closeAvg 恒有哨兵', async () => {
    requestMock.mockResolvedValue({
      found: true,
      summary: {
        tradeDate: '2026-10-19',
        baseDate: '2026-10-18',
        sample: 12,
        limitAgain: 0,
        // 开盘口径整批缺 → open_avg 省略；快照收盘补齐前 → high_avg 省略
        closeAvg: 0.012,
        closeWin: 0.5,
        hasClose: true,
      },
      days: [],
      rows: [],
    })
    const p = await getLimitPremium()
    expect(p.summary).toMatchObject({ openAvg: null, highAvg: null, closeAvg: 0.012, closeWin: 0.5, sample: 12, limitAgain: 0 })
  })

  it('brainLatencyHistogram：空窗 total=0 → p50/p95 为 null（0ms 不是合法分位值）', async () => {
    requestMock.mockResolvedValue({ windowMinutes: 60, total: 0, p50Ms: 0, p95Ms: 0, buckets: [] })
    const h = await brainLatencyHistogram()
    expect(h.total).toBe(0)
    expect(h.p50Ms).toBeNull()
    expect(h.p95Ms).toBeNull()

    requestMock.mockResolvedValue({ windowMinutes: 60, total: 42, p50Ms: 320, p95_ms: 1500, buckets: [{ leMs: 500, count: 30 }] })
    const h2 = await brainLatencyHistogram()
    expect(h2.p50Ms).toBe(320)
    expect(h2.p95Ms).toBe(1500)
    expect(h2.buckets).toEqual([{ leMs: 500, count: 30 }])
  })

  it('getFrozenEmotion：structureGaps 脏值（null/0）过滤，不得吞成「0板断层」', async () => {
    requestMock.mockResolvedValue({ date: '2026-10-19', structureGaps: [null, 0, 2, 3, 'x'] })
    const e = await getFrozenEmotion('2026-10-19')
    expect(e.structureGaps).toEqual([2, 3])
  })

  it('normalizeSignal：high_value 后端唯一权威，降级高分不回退复活（原 >=85 回退已删）', async () => {
    const degraded = normalizeSignal({ symbol: '000001.SZ', finalScore: 86.7, highValue: false, aiDegraded: true })
    expect(degraded.highValue).toBe(false)
    // 老接口缺 high_value 键时也不得有前端 >=85 回退
    const legacy = normalizeSignal({ symbol: '000001.SZ', finalScore: 90 })
    expect(legacy.highValue).toBe(false)
  })

  it('getIntradayAlerts：pct/price 缺键 → null（首个真实 missing 路径 P3-10 §6），真 0 涨幅原样贯通', async () => {
    requestMock.mockResolvedValue({
      found: true,
      alerts: [
        // 老版本/将来真缺失写入方：proto optional 省略 pct/price 键
        { symbol: '000001.SZ', name: '测试股', kind: 'limit_up', time: '2026-10-19T09:40:00+08:00' },
        // 平开贴昨收触发时真 0 涨幅必须保留，不得被吞成 null
        { symbol: '600519.SH', name: '贵州茅台', kind: 'break', time: '2026-10-19T10:05:00+08:00', pct: 0, price: 1700.5 },
      ],
    })
    const rows = await getIntradayAlerts('2026-10-19')
    expect(rows[0]).toMatchObject({ symbol: '000001.SZ', pct: null, price: null })
    expect(rows[1]).toMatchObject({ symbol: '600519.SH', pct: 0, price: 1700.5 })
  })

  it('getQuote 哨兵：契约 0=未知保持 0（勿改 null）；prevClose=0 是派生不可算总闸门', async () => {
    requestMock.mockResolvedValue({ symbol: '301999.SZ', last: 15.2, prevClose: 0, chg: 0, pctChg: 0, found: true, source: 'snap' })
    const q = await getQuote('301999.SZ')
    expect(q.last).toBe(15.2)
    expect(q.prevClose).toBe(0)
    expect(q.pctChg).toBe(0)
  })

  it('量比缺省为 null，真值原样（E-06）', async () => {
    requestMock.mockResolvedValue({ symbol: '600000.SH', last: 10, found: true, source: 'snap' })
    expect((await getQuote('600000.SH')).volumeRatio).toBeNull()
    requestMock.mockResolvedValue({ symbol: '600000.SH', last: 10, found: true, source: 'snap', volume_ratio: 1.85 })
    expect((await getQuote('600000.SH')).volumeRatio).toBe(1.85)
  })

  it('板块持续天数缺省为 null，中军与封顶标记照读（E-02）', async () => {
    requestMock.mockResolvedValue({
      sectors: [
        { sector_code: 'BK1', name: '算力', core_symbol: '600000.SH', top_streak: 4, top_streak_capped: true },
        { sector_code: 'BK2', name: '银行' },
      ],
    })
    const rows = await listSectors(8)
    expect(rows[0]).toMatchObject({ core: '600000.SH', topStreak: 4, topStreakCapped: true })
    expect(rows[1]).toMatchObject({ core: '', topStreak: null, topStreakCapped: false })
  })
})

describe('W3-T3 回归锁：API 适配器「没取到 ≠ 0」与 risk -1 哨兵转 null', () => {
  beforeEach(() => {
    requestMock.mockReset()
    setActivePinia(createPinia())
  })

  it('deep / strategy / backtest / intel 适配器：缺键与空包保持 null，真 0 原样保留', async () => {
    // 1. fetchAuctionBoard: explosion_ratio > 1.5 原样保留，缺失为 null，真 0 保持 0
    requestMock.mockResolvedValueOnce({
      found: true,
      underperforming_trap_count: 0,
      items: [
        {
          symbol: '300750.SZ',
          name: '宁德时代',
          classification: 'SuperExpectedWeakToStrong',
          today_gap: 0,
          explosion_ratio: 1.85,
          withdraw_trap_ratio: null,
        },
        {
          symbol: '000001.SZ',
          name: '平安银行',
          classification: 'Normal',
          explosion_ratio: 0,
        },
      ],
    })
    const board = await fetchAuctionBoard()
    expect(board.underperformingTrapCount).toBe(0)
    expect(board.totalCount).toBeNull()
    expect(board.items[0]).toMatchObject({
      todayGap: 0,
      expectedGap: null,
      gapSurprise: null,
      explosionRatio: 1.85,
      withdrawTrapRatio: null,
      weakToStrongScore: null,
      auctionAmount: null,
    })
    expect(board.items[1]).toMatchObject({
      todayGap: null,
      explosionRatio: 0,
      rampSlope: null,
    })

    // 2. fetchMicrostructure / fetchPortfolioMatrix / fetchLiveTca / fetchMetrics28 空响应全 null
    requestMock.mockResolvedValueOnce({})
    const micro = await fetchMicrostructure('600519.SH')
    expect(micro.ofiWobi.ofi).toBeNull()
    expect(micro.ofiWobi.wobi).toBeNull()
    expect(micro.vpin.vpin).toBeNull()
    expect(micro.bocpd.changePointProb).toBeNull()
    expect(micro.sealDecayRate).toBeNull()

    requestMock.mockResolvedValueOnce({ account: 'SIM', budget: { total_equity: null, layers: [{ id: 'A' }] } })
    const mat = await fetchPortfolioMatrix({ account: 'SIM' })
    expect(mat.budget.totalEquity).toBeNull()
    expect(mat.budget.effectiveRiskCap).toBeNull()
    expect(mat.budget.layers[0].effectiveCny).toBeNull()

    requestMock.mockResolvedValueOnce({
      account: 'SIM',
      delay_bps: 0,
      explicit_fees: 0,
      orders: [{ client_order_id: 'o1', symbol: '600519.SH', delay_bps: 0 }],
    })
    const tca = await fetchLiveTca({ account: 'SIM' })
    expect(tca.delayBps).toBe(0)
    expect(tca.explicitFees).toBe(0)
    expect(tca.opportunityBps).toBeNull()
    expect(tca.totalIsBps).toBeNull()
    expect(tca.orders[0].delayBps).toBe(0)
    expect(tca.orders[0].opportunityCost).toBeNull()

    requestMock.mockResolvedValueOnce({
      metrics: [{ key: 'dsr', label: 'DSR', value: null, status: 'missing' }],
    })
    const m28 = await fetchMetrics28()
    expect(m28.totalCount).toBeNull()
    expect(m28.metrics[0].value).toBeNull()

    // 3. getDriverAttributions: base_prob/final_prob/driver.value 缺省保留 null，真 0 保留 0
    requestMock.mockResolvedValueOnce({
      symbol: '600519.SH',
      latest: {
        symbol: '600519.SH',
        veto_passed: true,
        shap_drivers: [
          { feature: 'missing_feat', label: '缺失因子', value: null, contribution: 0 },
          { feature: 'zero_feat', label: '零值因子', value: 0, contribution: 0.02 },
        ],
      },
    })
    const attr = await getDriverAttributions('600519.SH')
    expect(attr.latest?.baseProb).toBeNull()
    expect(attr.latest?.finalProb).toBeNull()
    expect(attr.latest?.shapDrivers[0].value).toBeNull()
    expect(attr.latest?.shapDrivers[1].value).toBe(0)

    // 4. backtest / intel normalizers
    const mc = normalizeMonteCarlo({ runs: 1000, return_p50: 0 })
    expect(mc?.returnP50).toBe(0)
    expect(mc?.returnP2_5).toBeNull()
    expect(mc?.drawdownCVaR95).toBeNull()

    const brinson = normalizeBrinsonAttribution({ allocation: 0, sectors: [{ sector: '电子' }] })
    expect(brinson?.allocation).toBe(0)
    expect(brinson?.selection).toBeNull()
    expect(brinson?.sectors[0].activeWeight).toBeNull()

    const trust = normalizeTrustBar({ bars_total: 0, trading_days: 0, trade_count: 0, fee_bps: 0, slippage_bps: 0 })
    expect(trust.barsTotal).toBeNull()
    expect(trust.tradingDays).toBeNull()
    expect(trust.feeBps).toBeNull()
    expect(trust.slippageBps).toBeNull()
    expect(trust.tradeCount).toBe(0) // 0 笔成交是有信息的样本不足事实

    const car = normalizeHorizonCarStats({
      sample_n: 2,
      insufficient_sample: true,
      median: 0,
      p25: 0,
      p75: 0,
      win_rate: 0,
      mean: 0,
      std: 0,
      min: 0,
      max: 0,
      t_stat: 0,
      p_value: 0,
      ci95_low: 0,
      ci95_high: 0,
      significant: true,
    })
    expect(car.median).toBeNull()
    expect(car.winRate).toBeNull()
    expect(car.pValue).toBeNull()
    expect(car.ci95Low).toBeNull()
    expect(car.ci95High).toBeNull()
    expect(car.significant).toBe(false)
  })

  it('normalizeRiskLimitValue 与 getRiskLimits：-1 哨兵永不泄漏、盈利日负值保留、真 0 保留', async () => {
    // 哨兵 -1 无论 allowNegative 真假一律折 null
    expect(normalizeRiskLimitValue(-1, false)).toBeNull()
    expect(normalizeRiskLimitValue(-1, true)).toBeNull()
    expect(normalizeRiskLimitValue('-1', true)).toBeNull()
    expect(normalizeRiskLimitValue(null)).toBeNull()
    expect(normalizeRiskLimitValue(undefined)).toBeNull()
    expect(normalizeRiskLimitValue('')).toBeNull()
    expect(normalizeRiskLimitValue(Number.NaN)).toBeNull()
    expect(normalizeRiskLimitValue(Number.POSITIVE_INFINITY)).toBeNull()

    // 非 -1 负值仅在 allowNegative=true 时保留（当日盈利口径）
    expect(normalizeRiskLimitValue(-0.015, false)).toBeNull()
    expect(normalizeRiskLimitValue(-0.015, true)).toBe(-0.015)

    // 真 0 与正值原样保留
    expect(normalizeRiskLimitValue(0, false)).toBe(0)
    expect(normalizeRiskLimitValue(0, true)).toBe(0)
    expect(normalizeRiskLimitValue(0.15, false)).toBe(0.15)
    expect(normalizeRiskLimitValue(0.25, false)).toBe(0.25)

    requestMock.mockResolvedValueOnce({
      items: [
        { key: 'risk.max_stock_hhi', name: '个股集中度 HHI', unit: 'HHI', limit: 0.15, used: -1, ratio: -1, note: 'R18' },
        { key: 'risk.max_sector_hhi', name: '板块集中度 HHI', unit: 'HHI', limit: 0.25, used: -1, ratio: -1, note: 'R18' },
        { key: 'risk.max_portfolio_cvar', name: '组合 CVaR', unit: '%', limit: -1, used: -1, ratio: -1, note: 'R19' },
        { key: 'risk.daily_loss_pct', name: '当日亏损', unit: '%', limit: 0.02, used: -0.018, ratio: -1, note: 'R15 盈利日' },
        { key: 'risk.daily_loss_pct', name: '当日亏损(缺失)', unit: '%', limit: 0.02, used: -1, ratio: -1, note: 'R15 缺失' },
        { key: 'risk.max_daily_buys', name: '当日开仓笔数', unit: '笔', limit: 5, used: 0, ratio: 0, note: 'R10 零开仓' },
      ],
    })
    const limits = await getRiskLimits('SIM')
    expect(limits[0]).toMatchObject({ key: 'risk.max_stock_hhi', limit: 0.15, used: null, ratio: null })
    expect(limits[1]).toMatchObject({ key: 'risk.max_sector_hhi', limit: 0.25, used: null, ratio: null })
    expect(limits[2]).toMatchObject({ key: 'risk.max_portfolio_cvar', limit: null, used: null, ratio: null })
    expect(limits[3]).toMatchObject({ key: 'risk.daily_loss_pct', limit: 0.02, used: -0.018, ratio: null })
    expect(limits[4]).toMatchObject({ key: 'risk.daily_loss_pct', limit: 0.02, used: null, ratio: null })
    expect(limits[5]).toMatchObject({ key: 'risk.max_daily_buys', limit: 5, used: 0, ratio: 0 })
  })
})

describe('W3-T3 回归锁：零 100× 量级猜测（<=1 / <=1.5 断崖）与 explosionRatio > 1.5', () => {
  it('format / panorama 显式口径函数：大于 1 与大于 1.5 的比率一律线性 ×100，百分点永不 ×100', () => {
    // 比率口径（无 <=1 或 <=1.5 断崖）
    expect(ratioPct(0.085)).toBe('8.50%')
    expect(ratioPct(1.0)).toBe('100.00%')
    expect(ratioPct(1.5)).toBe('150.00%')
    expect(ratioPct(1.85)).toBe('185.00%')
    expect(ratioPct(null)).toBe('—')

    expect(signedRatioPct(0.085)).toBe('+8.50%')
    expect(signedRatioPct(1.05)).toBe('+105.00%')
    expect(signedRatioPct(1.85)).toBe('+185.00%')
    expect(signedRatioPct(0)).toBe('0.00%')
    expect(signedRatioPct(null)).toBe('—')

    // 百分点口径（即使 |v| <= 1 也绝不偷乘 100）
    expect(ppText(0.5)).toBe('0.50%')
    expect(ppText(1.5)).toBe('1.50%')
    expect(ppText(null)).toBe('—')

    expect(signedPp(0.35)).toBe('+0.35%')
    expect(signedPp(-0.5)).toBe('-0.50%')
    expect(signedPp(0)).toBe('0.00%')
    expect(signedPp(null)).toBe('—')
  })

  it('DeckScannerColumn 竞价博弈：explosionRatio > 1.5 渲染 185%（非 1.9%），缺失显 —，真 0 显 0.0%', () => {
    const auctionReport: CallAuctionBoardReport = {
      tradeDate: '2026-12-24',
      asOf: '2026-12-24T09:24:00+08:00',
      found: true,
      stale: false,
      degraded: false,
      window: {
        code: 'call_auction',
        name: '集合竞价',
        timeRange: '09:15-09:25',
        semantics: '竞价撮合',
        riskBias: 'high_alpha',
        windowIndex: 1,
      },
      totalCount: 3,
      superExpectedCount: 1,
      underperformingTrapCount: 0,
      fakeSpoofTrapCount: 0,
      items: [
        {
          symbol: '300750.SZ',
          name: '宁德时代',
          classification: 'SuperExpectedWeakToStrong',
          todayGap: 0.062,
          expectedGap: 0.02,
          gapSurprise: 0.042,
          withdrawTrapRatio: 0.12,
          rampSlope: 0.45,
          explosionRatio: 1.85,
          weakToStrongScore: 88,
          auctionAmount: 320_000_000,
          auctionTurnover: 0.032,
          auctionVolRatio: 3.1,
          auctionUnmatched: 120_000,
          prevSealType: 'T字板',
          prevConsecutive: 2,
          prevTurnover: 0.11,
          limitUp: false,
          trapFlags: [],
          reasons: ['爆量弱转强'],
          degraded: false,
          asOf: '09:24',
        },
        {
          symbol: '600519.SH',
          name: '贵州茅台',
          classification: 'Normal',
          todayGap: 0,
          expectedGap: 0,
          gapSurprise: 0,
          withdrawTrapRatio: 0,
          rampSlope: 0,
          explosionRatio: 0,
          weakToStrongScore: null,
          auctionAmount: 0,
          auctionTurnover: 0,
          auctionVolRatio: 0,
          auctionUnmatched: 0,
          prevSealType: '',
          prevConsecutive: null,
          prevTurnover: null,
          limitUp: false,
          trapFlags: [],
          reasons: [],
          degraded: false,
          asOf: '09:24',
        },
        {
          symbol: '000001.SZ',
          name: '平安银行',
          classification: 'Normal',
          todayGap: null,
          expectedGap: null,
          gapSurprise: null,
          withdrawTrapRatio: null,
          rampSlope: null,
          explosionRatio: null,
          weakToStrongScore: null,
          auctionAmount: null,
          auctionTurnover: null,
          auctionVolRatio: null,
          auctionUnmatched: null,
          prevSealType: '',
          prevConsecutive: null,
          prevTurnover: null,
          limitUp: false,
          trapFlags: [],
          reasons: [],
          degraded: true,
          asOf: '09:24',
        },
      ],
    }

    const w = mount(DeckScannerColumn, {
      props: {
        activeTab: 'auction',
        deckTab: 'pending',
        radarFilter: 'all',
        signalReady: true,
        pendingCount: 0,
        executedCount: 0,
        tabTickets: [],
        missed: [],
        selectedId: '',
        activeSymbol: '300750.SZ',
        nowTick: Date.parse('2026-12-24T09:24:00+08:00'),
        auctionReport,
        auctionLoading: false,
        auctionOffline: false,
        sectorRoles: null,
        sectorRolesLoading: false,
        sectorRolesOffline: false,
      },
    })
    wrappers.push(w)

    const cards = w.findAll('[role="option"]')
    expect(cards).toHaveLength(3)

    // 第 1 行：explosionRatio=1.85 (>1.5) 必须显示 185% 且高亮 is-accent，绝不回落成 1.9%
    const exp1 = cards[0].findAll('.auc-m').find((m) => m.text().includes('爆量比'))!
    expect(exp1.find('strong').text()).toBe('185%')
    expect(exp1.find('strong').classes()).toContain('is-accent')

    // 第 2 行：真 0 显示 0.0% 且不高亮
    const exp2 = cards[1].findAll('.auc-m').find((m) => m.text().includes('爆量比'))!
    expect(exp2.find('strong').text()).toBe('0.0%')
    expect(exp2.find('strong').classes()).not.toContain('is-accent')

    // 第 3 行：null 显示 — 且不高亮
    const exp3 = cards[2].findAll('.auc-m').find((m) => m.text().includes('爆量比'))!
    expect(exp3.find('strong').text()).toBe('—')
    expect(exp3.find('strong').classes()).not.toContain('is-accent')
  })
})

describe('W3-T3 回归锁：Viz 原语零「没取到 ≠ 0」与零 100× 量级猜测', () => {
  it('NtAttributionWaterfall：固定 prob/score 口径无 |val|<=1 断崖，缺失因子入灰槽不画 0 柱', () => {
    const probWf = mount(NtAttributionWaterfall, {
      props: {
        scoreUnit: 'prob',
        baseProb: 0.4,
        finalProb: 1.05,
        drivers: [
          { key: 'big', label: '强推力', contribution: 1.25 },
          { key: 'miss', label: '未覆盖因子', contribution: null, status: 'missing', note: '数据源离线' },
        ],
      },
    })
    wrappers.push(probWf)
    expect(probWf.text()).toContain('+125.0pp')
    expect(probWf.text()).toContain('40.0%')
    expect(probWf.text()).toContain('105.0%')
    expect(probWf.findAll('.nt-shap__missing-slot')).toHaveLength(1)
    expect(probWf.find('.nt-shap__missing-slot').text()).toContain('未覆盖/降级近似')
    expect(probWf.find('.nt-shap__missing-slot').text()).toContain('—')

    const scoreWf = mount(NtAttributionWaterfall, {
      props: {
        scoreUnit: 'score',
        baseScore: 50,
        finalScore: 50.5,
        drivers: [{ key: 's1', label: '微调分', contribution: 0.5 }],
      },
    })
    wrappers.push(scoreWf)
    expect(scoreWf.find('.nt-shap__val').text()).toBe('+0.5')
    expect(scoreWf.find('.nt-shap__val').text()).not.toContain('50.0')
  })

  it('NtDepthBoard：任一有价档 volume=null 禁用委比委差，合成盘口不编造挂单量', () => {
    const partialNull = mount(NtDepthBoard, {
      props: {
        symbol: '600519.SH',
        asks: [{ price: 1500.2, volume: 120 }],
        bids: [{ price: 1500.0, volume: null }],
      },
    })
    wrappers.push(partialNull)
    expect(partialNull.findAllComponents(NtMissing)).toHaveLength(2)

    const synth = mount(NtDepthBoard, {
      props: { symbol: '600519.SH', lastPrice: 1500.0, preClose: 1490.0, asks: [], bids: [] },
    })
    wrappers.push(synth)
    expect(synth.text()).toContain('合成·待数据')
    expect(synth.findAllComponents(NtMissing)).toHaveLength(2)
    expect(synth.findAll('.nt-depth__bar')).toHaveLength(0)
  })

  it('NtGauge / NtSparkline / NtSectorBar / NtCarBoxplot：缺失不伪造 0，显式口径零猜测', async () => {
    // NtGauge: null/NaN 不画值弧、不拼单位；真 0 正常画弧与单位
    const gNull = mount(NtGauge, { props: { value: null, min: -20, max: 100, unit: '%' } })
    const gNan = mount(NtGauge, { props: { value: Number.NaN, min: 0, max: 100, unit: '%' } })
    const gZero = mount(NtGauge, { props: { value: 0, min: 0, max: 100, unit: '%' } })
    wrappers.push(gNull, gNan, gZero)
    expect(gNull.findAll('path')).toHaveLength(1)
    expect(gNull.find('.nt-gauge__value').text()).toBe('—')
    expect(gNan.findAll('path')).toHaveLength(1)
    expect(gNan.find('.nt-gauge__value').text()).toBe('—')
    expect(gZero.findAll('path')).toHaveLength(2)
    expect(gZero.find('.nt-gauge__value').text()).toBe('0%')

    // NtSparkline: 全 null 渲染无数据占位；中间 null 断线成 2 段 polyline，绝不向 0 塌陷
    const spEmpty = mount(NtSparkline, { props: { values: [null, null, null] } })
    const spSplit = mount(NtSparkline, { props: { values: [10, 12, null, 15, 18] } })
    wrappers.push(spEmpty, spSplit)
    expect(spEmpty.text()).toContain('无数据')
    expect(spEmpty.find('svg').exists()).toBe(false)
    expect(spSplit.findAll('polyline')).toHaveLength(2)

    // NtSectorBar: null 省略柱条（value===null）且 tooltip 显 '—'，空列表走 NtEmpty
    const sb = shallowMount(NtSectorBar, {
      props: {
        rows: [
          { name: '算力', avgPct: null },
          { name: '银行', avgPct: 0 },
          { name: '半导体', avgPct: 2.4 },
        ],
      },
    })
    const sbEmpty = mount(NtSectorBar, { props: { rows: [] } })
    wrappers.push(sb, sbEmpty)
    const sbOpt = sb.getComponent(NtEChart).props('option') as {
      tooltip: { formatter: (params: unknown) => string }
      series: Array<{ data: Array<{ value: number | null; itemStyle: { color: string } }> }>
    }
    expect(sbOpt.series[0].data[0].value).toBeNull()
    expect(sbOpt.series[0].data[0].itemStyle.color).toBe(sbOpt.series[0].data[1].itemStyle.color)
    expect(sbOpt.tooltip.formatter([{ dataIndex: 0 }])).toContain('—')
    expect(sbEmpty.findComponent(NtEmpty).exists()).toBe(true)

    // NtCarBoxplot: 显式 winRateFormat 锁定零量级猜测；小样本 N<3 强制守卫
    const study: CarStudyInput = {
      sampleN: 12,
      t1: { sampleN: 12, p25: 0.01, median: 0.02, p75: 0.03, winRate: 0.6 },
      t5: { sampleN: 12, p25: 0.01, median: 0.03, p75: 0.05, winRate: 0.65 },
      t20: { sampleN: 12, p25: 0.02, median: 0.04, p75: 0.06, winRate: 0.7 },
    }
    const carRatio = mount(NtCarBoxplot, { props: { study, winRateFormat: 'ratio' } })
    const carPct = mount(NtCarBoxplot, { props: { study, winRateFormat: 'pct' } })
    const carSmall = mount(NtCarBoxplot, {
      props: {
        study: {
          sampleN: 2,
          insufficientSample: true,
          t1: { sampleN: 2, p25: 0.01, median: 0.02, p75: 0.03, winRate: 0.5 },
          t5: { sampleN: 2, p25: 0.01, median: 0.02, p75: 0.03, winRate: 0.5 },
          t20: { sampleN: 2, p25: 0.01, median: 0.02, p75: 0.03, winRate: 0.5 },
        },
      },
    })
    wrappers.push(carRatio, carPct, carSmall)
    await nextTick()
    expect(carRatio.text()).toContain('60%')
    expect(carPct.text()).toContain('1%')
    expect(carPct.text()).not.toContain('60%')
    expect(carSmall.text()).toContain('历史样本不足 (N<3)')
    expect(carSmall.findAllComponents(NtMissing).length).toBeGreaterThanOrEqual(3)
  })
})
