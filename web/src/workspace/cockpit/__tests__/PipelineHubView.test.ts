import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { ApiError } from '@/api/http'
import { resetReachabilityState } from '@/utils/offline-guard'

const mocks = vi.hoisted(() => ({
  getSourceCatalog: vi.fn(),
  listSources: vi.fn(),
  getQuality: vi.fn(),
  listSourceAvailability: vi.fn(),
  collectDomain: vi.fn(),
  startBackfill: vi.fn(),
  getBackfill: vi.fn(),
  listBackfills: vi.fn(),
  getKlineGaps: vi.fn(),
  getOpsReadiness: vi.fn(),
  getOpsDb: vi.fn(),
  getOpsGpu: vi.fn(),
  getOpsNats: vi.fn(),
  getOpsBrokerFiles: vi.fn(),
  listTaskRuns: vi.fn(),
  brainUsage: vi.fn(),
  brainLatencyHistogram: vi.fn(),
  brainStats: vi.fn(),
  routerPush: vi.fn(),
  toastSuccess: vi.fn(),
  toastError: vi.fn(),
}))

vi.mock('vue-router', () => ({
  useRouter: () => ({ push: mocks.routerPush }),
}))

vi.mock('@/ui/useToast', () => ({
  useToast: () => ({ success: mocks.toastSuccess, error: mocks.toastError }),
}))

vi.mock('@/stores/auth', () => ({
  useAuthStore: () => ({ isViewer: () => false, operatorName: 'ops-lead' }),
}))

vi.mock('@/api/datahub', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/datahub')>()
  return {
    ...actual,
    getSourceCatalog: mocks.getSourceCatalog,
    listSources: mocks.listSources,
    getQuality: mocks.getQuality,
    listSourceAvailability: mocks.listSourceAvailability,
    collectDomain: mocks.collectDomain,
    startBackfill: mocks.startBackfill,
    getBackfill: mocks.getBackfill,
    listBackfills: mocks.listBackfills,
  }
})

vi.mock('@/api/market', () => ({
  getKlineGaps: mocks.getKlineGaps,
}))

vi.mock('@/api/ops', () => ({
  getOpsReadiness: mocks.getOpsReadiness,
  getOpsDb: mocks.getOpsDb,
  getOpsGpu: mocks.getOpsGpu,
  getOpsNats: mocks.getOpsNats,
  getOpsBrokerFiles: mocks.getOpsBrokerFiles,
}))

vi.mock('@/api/journal', () => ({
  listTaskRuns: mocks.listTaskRuns,
}))

vi.mock('@/api/brain', () => ({
  brainUsage: mocks.brainUsage,
  brainLatencyHistogram: mocks.brainLatencyHistogram,
  brainStats: mocks.brainStats,
}))

import PipelineHubView from '../PipelineHubView.vue'
import PipeTaskRuns from '../PipeTaskRuns.vue'
import PipeModelUsage from '../PipeModelUsage.vue'
import PipeBackfill from '../PipeBackfill.vue'
import NtPipelineTopology from '@/viz/NtPipelineTopology.vue'

const NOW_ISO = new Date().toISOString()

function setupOnlineMocks() {
  mocks.getSourceCatalog.mockResolvedValue({
    version: 1,
    generatedAt: NOW_ISO,
    servicesNote: '',
    sources: [
      { id: 'eastmoney', registered: true, domains: ['daily_bar', 'news'], feeTier: 'free', feeNote: '', official: false, requires: 'none', via: '', notes: '', riskNote: '' },
      { id: 'tushare', registered: true, domains: ['daily_bar', 'finance', 'security'], feeTier: 'paid', feeNote: '', official: true, requires: 'token', via: '', notes: '', riskNote: '' },
    ],
    domains: [
      { name: 'daily_bar', defaultChain: ['eastmoney', 'tushare'], candidates: [] },
      { name: 'news', defaultChain: ['eastmoney'], candidates: [] },
      { name: 'finance', defaultChain: ['tushare'], candidates: [] },
      { name: 'security', defaultChain: ['tushare'], candidates: [] },
    ],
  })

  // eastmoney is live on news, but open (circuit-broken) on daily_bar; tushare P1 active serves daily_bar (failover!)
  mocks.listSources.mockResolvedValue([
    {
      id: 'daily_bar:eastmoney',
      name: 'eastmoney',
      kind: 'daily_bar',
      enabled: true,
      status: 'open',
      detail: 'timeout 504',
      lastAt: NOW_ISO,
      successRate: 0.42,
      latencyMs: 2450,
      avgLatencyMs: 600,
      quotaUsed: 480,
      quotaLimit: 500,
      active: false,
      priority: 0,
      official: false,
      consecutiveFailures: 4,
      lastFailureAt: NOW_ISO,
      lastError: 'timeout 504',
    },
    {
      id: 'daily_bar:tushare',
      name: 'tushare',
      kind: 'daily_bar',
      enabled: true,
      status: 'closed',
      detail: 'closed',
      lastAt: NOW_ISO,
      successRate: 0.995,
      latencyMs: 180,
      avgLatencyMs: 160,
      quotaUsed: 120,
      quotaLimit: 1000,
      active: true,
      priority: 1,
      official: true,
      consecutiveFailures: 0,
    },
    {
      id: 'news:eastmoney',
      name: 'eastmoney',
      kind: 'news',
      enabled: true,
      status: 'closed',
      detail: 'closed',
      lastAt: NOW_ISO,
      successRate: 0.99,
      latencyMs: 120,
      avgLatencyMs: 110,
      quotaUsed: null,
      quotaLimit: null,
      active: true,
      priority: 0,
      official: false,
      consecutiveFailures: 0,
    },
    {
      id: 'finance:tushare',
      name: 'tushare',
      kind: 'finance',
      enabled: true,
      status: 'closed',
      detail: 'closed',
      lastAt: NOW_ISO,
      successRate: 1,
      latencyMs: 210,
      avgLatencyMs: 200,
      active: true,
      priority: 0,
      official: true,
      consecutiveFailures: 0,
    },
    {
      id: 'security:akshare',
      name: 'akshare',
      kind: 'security',
      enabled: true,
      status: 'coverage_unknown',
      detail: 'coverage_unknown',
      lastAt: NOW_ISO,
      successRate: 0.95,
      latencyMs: 320,
      avgLatencyMs: 300,
      active: true,
      priority: 0,
      official: false,
      consecutiveFailures: 0,
    },
  ])

  mocks.getQuality.mockImplementation(async (query?: Record<string, unknown>) => {
    if (query?.domain === 'finance') {
      return [
        {
          id: 'q-pit-1',
          domain: 'finance',
          checkName: 'pit_ann_date_missing',
          symbol: '600519.SH',
          tradeDate: '2026-12-23',
          severity: 'medium',
          source: 'tushare',
          otherSource: '',
          message: 'ann_date 缺失 2 条',
          hits: 2,
          lastSeen: NOW_ISO,
        },
      ]
    }
    if (query?.domain) return []
    return [
      {
        id: 'q-rec-1',
        domain: 'daily_bar',
        checkName: 'cross_source_close_diff',
        symbol: '000001.SZ',
        tradeDate: '2026-12-24',
        severity: 'high',
        source: 'eastmoney',
        otherSource: 'tushare',
        message: '收盘价双源偏差 0.32%',
        hits: 3,
        lastSeen: NOW_ISO,
      },
    ]
  })

  mocks.listSourceAvailability.mockResolvedValue({
    from: '2026-12-17T00:00:00Z',
    items: [
      { domain: 'daily_bar', source: 'tushare', priority: 1, state: 'closed', availability: 0.996, outages: 0, lastOutageAt: '', since: '2026-12-17T00:00:00Z' },
    ],
    interruptions: [],
  })

  mocks.getOpsReadiness.mockResolvedValue({
    asOf: NOW_ISO,
    ready: true,
    gates: [{ gate: 'datahub_sources', state: 'ok' }],
    blockers: [],
  })

  mocks.getOpsDb.mockResolvedValue({
    pool: { maxOpen: 40, open: 10, inUse: 4, idle: 6, waitCount: 0, waitMs: 0, usedPct: 25 },
    sizeBytes: 1024 * 1024 * 512,
    sizePretty: '512 MB',
    maxConnections: 100,
    connections: { total: 10, active: 2, idle: 8, idleInTx: 0 },
    slowAvailable: false,
    slowNote: '',
    slowTop: [],
    note: '',
  })

  mocks.listTaskRuns.mockResolvedValue({
    date: '2026-12-24',
    runs: [
      {
        taskName: 'datahub.daily_bar',
        slot: '2026-12-24T15:30:00+08:00',
        attempt: 1,
        status: 'failed',
        startedAt: '2026-12-24T15:30:05+08:00',
        finishedAt: '2026-12-24T15:31:00+08:00',
        durationMs: 55_000,
        error: 'upstream 502',
      },
      {
        taskName: 'datahub.daily_bar',
        slot: '2026-12-24T15:30:00+08:00',
        attempt: 2,
        status: 'success',
        startedAt: '2026-12-24T15:47:00+08:00',
        finishedAt: '2026-12-24T15:48:00+08:00',
        durationMs: 60_000,
        error: '',
      },
      {
        taskName: 'datahub.sector',
        slot: '2026-12-24T15:35:00+08:00',
        attempt: 1,
        status: 'success',
        startedAt: '2026-12-24T15:35:02+08:00',
        finishedAt: '2026-12-24T15:35:25+08:00',
        durationMs: 23_000,
        error: '',
      },
    ],
  })

  mocks.brainUsage.mockResolvedValue({
    window: 'today',
    since: NOW_ISO,
    tiers: [
      { tier: 'fast', model: 'qwen-7b', promptTokens: 300, completionTokens: 200, totalTokens: 500, calls: 1, failures: 0 },
    ],
    total: { tier: '', model: '', promptTokens: 300, completionTokens: 200, totalTokens: 500, calls: 1, failures: 0 },
  })

  mocks.brainStats.mockResolvedValue([
    {
      tier: 'fast',
      model: 'qwen-7b',
      configured: true,
      calls: 1,
      failures: 0,
      p50Ms: 140,
      p95Ms: 280,
      inFlight: 1,
      queued: 0,
      circuitOpen: false,
      kvCacheUsage: 0.38,
      running: 1,
      waiting: 0,
    },
    {
      tier: 'deep',
      model: 'qwen-122b',
      configured: true,
      calls: 10,
      failures: 1,
      p50Ms: 920,
      p95Ms: 2400,
      inFlight: 0,
      queued: 0,
      circuitOpen: false,
      kvCacheUsage: null,
      running: null,
      waiting: null,
    },
  ])

  mocks.brainLatencyHistogram.mockResolvedValue({
    windowMinutes: 60,
    total: 50,
    p50Ms: 180,
    p95Ms: 1650,
    buckets: [
      { leMs: 100, count: 10 },
      { leMs: 250, count: 20 },
      { leMs: 500, count: 8 },
      { leMs: 1000, count: 6 },
      { leMs: 2000, count: 4 },
      { leMs: 5000, count: 1 },
      { leMs: 0, count: 1 },
    ],
  })

  mocks.getOpsGpu.mockResolvedValue({
    gpus: [{ name: 'DGX Spark GB10', memUsedMiB: 24576, memTotalMiB: 131072, utilPct: 41, tempC: 78, powerW: 245 }],
    gpuAvailable: true,
    gpuNote: '',
    brainInFlight: 1,
    brainQueued: 0,
    brainTokensPerHour: 12500,
    brainCallsToday: 11,
  })

  mocks.getOpsNats.mockResolvedValue({
    connected: true,
    note: '',
    inMsgs: 200,
    outMsgs: 195,
    reconnects: 0,
    stream: { name: 'NT', messages: 200, bytes: 8192 },
    consumers: [
      { durable: 'strategy-scan', subject: 'market.bar.*', missing: false, pending: 4, ackPending: 1, deliveredSeq: 196, lag: 4, oldestPendingAgeMs: 1200 },
    ],
    lagTotal: 4,
    pendingTotal: 4,
  })

  mocks.getOpsBrokerFiles.mockResolvedValue({
    available: true,
    note: 'MiniQMT 文件单通道',
    pending: 1,
    written: 12,
    consumed: 11,
    leftover: 0,
    lastOk: NOW_ISO,
  })

  mocks.listBackfills.mockResolvedValue([
    {
      id: 'bf-101',
      domain: 'daily_bar',
      startDate: '2026-12-20',
      endDate: '2026-12-24',
      symbols: [],
      source: 'tushare',
      status: 'running',
      total: 4,
      done: 2,
      rows: 10240,
      error: '',
      createdAt: NOW_ISO,
      finishedAt: '',
    },
  ])

  mocks.getKlineGaps.mockResolvedValue({
    tradeDate: '2026-12-24',
    found: true,
    universe: 5000,
    days: [
      { tradeDate: '2026-12-23', universe: 5000, missing: 12, present: 4988, sample: ['000001.SZ'], asOf: NOW_ISO },
    ],
    missingTotal: 12,
    asOf: NOW_ISO,
  })
}

function setupOfflineMocks() {
  const err = new ApiError('无法连接 admin（2001）', 0)
  mocks.getSourceCatalog.mockRejectedValue(err)
  mocks.listSources.mockRejectedValue(err)
  mocks.getQuality.mockRejectedValue(err)
  mocks.listSourceAvailability.mockRejectedValue(err)
  mocks.getOpsReadiness.mockRejectedValue(err)
  mocks.getOpsDb.mockRejectedValue(err)
  mocks.getOpsNats.mockRejectedValue(err)
  mocks.getOpsBrokerFiles.mockRejectedValue(err)
  mocks.listBackfills.mockRejectedValue(err)
  mocks.getKlineGaps.mockRejectedValue(err)
  mocks.listTaskRuns.mockRejectedValue(err)
  mocks.brainUsage.mockRejectedValue(err)
  mocks.brainLatencyHistogram.mockRejectedValue(err)
  mocks.brainStats.mockRejectedValue(err)
  mocks.getOpsGpu.mockRejectedValue(err)
}

describe('PipelineHubView ④ 数据管线中枢 (V3 DataOps & Compute Telemetry)', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.resetAllMocks()
    resetReachabilityState()
  })

  it('在线态：修复工具栏主次层级、逐流聚合+主备切换、SLA/熔断/配额列、诚实 PIT 徽章与跨源差异', async () => {
    setupOnlineMocks()
    const w = mount(PipelineHubView)
    await flushPromises()

    // 1) Toolbar action hierarchy: primary CTA = 补采日线, overflow actions moved into ⋯ menu, 发起回补 is ghost
    const headBtns = w.findAll('.pipe-head__actions button')
    const collectBtn = headBtns.find((b) => b.text().includes('补采日线'))
    const moreBtn = headBtns.find((b) => b.text().includes('⋯'))
    expect(collectBtn?.classes()).toContain('nt-btn--primary')
    expect(moreBtn?.exists()).toBe(true)

    const backfillSubmit = w.find('.bf-submit button')
    expect(backfillSubmit.classes()).toContain('nt-btn--ghost')
    expect(backfillSubmit.classes()).not.toContain('nt-btn--primary')

    // NATS & BrokerFiles telemetry strip
    expect(w.find('[data-testid="nats-telemetry"]').text()).toContain('积压 4')
    expect(w.find('[data-testid="nats-telemetry"]').text()).toContain('strategy-scan:4')
    expect(w.find('[data-testid="broker-files-telemetry"]').text()).toContain('目录在线')
    expect(w.find('[data-testid="broker-files-telemetry"]').text()).toContain('已消费')

    // 2) Cross-domain aggregation does NOT mask eastmoney daily_bar breaker failure
    const kpiText = w.find('.pipe-kpis').text()
    expect(kpiText).toContain('熔断 / 故障流')
    expect(kpiText).toContain('涉及 1 源')
    expect(kpiText).toContain('主备切换 / 降级流')
    expect(kpiText).toContain('1域')

    // Active failover highlight block (localized circuit-breaker state)
    expect(w.text()).toContain('主备接管 1 域')
    expect(w.find('.impact--failover').text()).toContain('P0 eastmoney (熔断) → P1 tushare 主用')

    // 3) src-tbl upgraded columns: P0/P1 + 备源主用, latency/avg SLA breach, consecutiveFailures + localized breaker, quota
    const srcTbl = w.find('.src-tbl')
    expect(srcTbl.text()).toContain('主备/优先级')
    expect(srcTbl.text()).toContain('延迟/均值')
    expect(srcTbl.text()).toContain('连败/熔断')
    expect(srcTbl.text()).toContain('配额')
    expect(srcTbl.text()).toContain('P1')
    expect(srcTbl.text()).toContain('备源主用')
    expect(srcTbl.text()).toContain('2450 / 600ms')
    expect(srcTbl.text()).toContain('480/500')
    expect(srcTbl.text()).toContain('熔断')
    expect(srcTbl.text()).toContain('未验证')
    expect(srcTbl.text()).not.toContain('cov_unk')
    expect(srcTbl.find('.src-tbl td.danger.sla-strong').exists()).toBe(true)

    // 从实际可见域节点进入操作栏
    const topo = w.findComponent(NtPipelineTopology)
    await topo.get('[aria-label^="数据域 "]').trigger('click')
    await flushPromises()
    expect(w.find('.pipe-topo-actions').text()).toContain('补采该域')
    expect(w.find('.pipe-topo-actions').text()).toContain('配置源')
    mocks.collectDomain.mockResolvedValue({})
    await w.get('.pipe-topo-actions button').trigger('click')
    await flushPromises()
    expect(mocks.collectDomain).toHaveBeenCalledWith('daily_bar')

    // 4) Eliminate false-green PIT / survivorship / partition badges
    const pitItems = w.findAll('.pit-item')
    expect(pitItems.map((el) => el.text()).join(' | ')).not.toContain('完备')
    expect(pitItems.map((el) => el.text()).join(' | ')).not.toContain('就绪')
    expect(w.find('.pit-grid .nt-badge--success').exists()).toBe(false)
    // daily_bar has eastmoney open while tushare active -> degraded warn (源滞后)
    expect(pitItems[0].text()).toContain('源滞后')
    // Targeted finance query found 1 issue even though general quality only returned daily_bar -> 告警 1
    expect(pitItems[1].text()).toContain('告警 1')
    // security source is coverage_unknown -> 覆盖未核
    expect(pitItems[2].text()).toContain('覆盖未核')

    // 5) qual-tbl surfaces symbol, tradeDate, checkName, and cross-source otherSource diff
    const qualTbl = w.find('.qual-tbl')
    expect(qualTbl.text()).toContain('cross_source_close_diff')
    expect(qualTbl.text()).toContain('000001.SZ')
    expect(qualTbl.text()).toContain('2026-12-24')
    expect(qualTbl.text()).toContain('↔ tushare')
  })

  it('离线态：收敛为单一顶栏离线横幅，零 .nt-offline-state 框与零子卡重复重试按钮，严格「没取到 ≠ 0」', async () => {
    setupOfflineMocks()
    const w = mount(PipelineHubView)
    await flushPromises()

    // Single unified offline banner
    expect(w.findAll('.pipe-offline-banner')).toHaveLength(1)
    // ZERO legacy dashed .nt-offline-state boxes
    expect(w.findAll('.nt-offline-state')).toHaveLength(0)

    // Primary button in header switches to 重连探活
    const headPrimary = w.find('.pipe-head__actions .nt-btn--primary')
    expect(headPrimary.exists()).toBe(true)
    expect(headPrimary.text()).toContain('重连探活')

    // No duplicate retry buttons inside PipeTaskRuns / PipeModelUsage / source table / quality table
    expect(w.find('.tr-offline-inline button').exists()).toBe(false)
    expect(w.find('.mu-inline-note button').exists()).toBe(false)
    expect(w.find('.src-body button').exists()).toBe(false)
    expect(w.find('.qual-body button').exists()).toBe(false)

    // Strict missing ≠ 0 across KPIs
    const kpiValues = w.findAll('.pipe-kpi__v').map((el) => el.text())
    for (const val of kpiValues) {
      expect(val).toContain('—')
      expect(val).not.toMatch(/\b0\b/)
    }
  })

  it('PipeTaskRuns：计算 SLA 漂移（finishedAt - slot）、高亮超时行并保留历史尝试失败提示', async () => {
    setupOnlineMocks()
    const w = mount(PipeTaskRuns)
    await flushPromises()

    expect(w.text()).toContain('SLA 漂移')
    expect(w.text()).toContain('+18.0m')
    expect(w.text()).toContain('+25.0s')
    expect(w.text()).toContain('超时 1')
    expect(w.find('tr.tr-row--sla-danger').exists()).toBe(true)

    const attBadges = w.findAll('.tr-att')
    expect(attBadges[0].text()).toBe('2/3')
    expect(attBadges[0].attributes('title')).toContain('upstream 502')
    expect(attBadges[1].text()).toBe('1/3')
  })

  it('PipeModelUsage：真实容量饱和度替代假 100% 条、接入 GPU 温功耗吞吐与 8 桶尾延迟直方图', async () => {
    setupOnlineMocks()
    const w = mount(PipeModelUsage)
    await flushPromises()

    // 7B has only 500 tokens (100% of day tokens), but kvCacheUsage is 0.38 -> bar width MUST be 38%, NOT 100%!
    const core7b = w.find('[data-core="7b"]')
    expect(core7b.text()).toContain('KV 缓存')
    expect(core7b.text()).toContain('38%')
    expect(core7b.text()).not.toContain('(100%)')
    expect(core7b.find('.mu-bar > i').attributes('style')).toContain('width: 38%')

    // 122B has no kv/queue telemetry -> falls back to real error budget 1/10 (10.0%)
    const core122b = w.find('[data-core="122b"]')
    expect(core122b.text()).toContain('累计失败率')
    expect(core122b.text()).toContain('1/10 (10.0%)')

    // 没有对应统计行，配置状态无法核验
    const coreKronos = w.find('[data-core="kronos"]')
    expect(coreKronos.get('.nt-badge').text()).toContain('未核验')
    expect(coreKronos.text()).toContain('时序调用')

    // GPU telemetry integrates tempC, powerW, brainTokensPerHour
    const gpuBar = w.find('.mu-gpu')
    expect(gpuBar.text()).toContain('DGX Spark GB10')
    expect(gpuBar.text()).toContain('温度 78°C')
    expect(gpuBar.text()).toContain('功耗 245W')
    expect(gpuBar.text()).toContain('吞吐 12.5k/h')

    // Latency tail histogram rendered with tail highlight classes and '>5s' instead of '+Inf'
    expect(w.findAll('.mu-hist__col')).toHaveLength(7)
    expect(w.find('.mu-hist').text()).toContain('>5s')
    expect(w.find('.mu-hist').text()).not.toContain('+Inf')
    expect(w.find('.mu-hist__fill--warn').exists()).toBe(true)
    expect(w.find('.mu-hist__fill--danger').exists()).toBe(true)

    // Split prompt / completion / total tokens + explicit cost '—' column
    const muTbl = w.find('.mu-tbl')
    expect(muTbl.text()).toContain('输入 Token')
    expect(muTbl.text()).toContain('输出 Token')
    expect(muTbl.text()).toContain('合计 Token')
    expect(muTbl.text()).toContain('费用')

    // Window selector switches brainUsage('1h') / brainUsage('24h')
    const btn1h = w.findAll('.mu-subbar button').find((b) => b.text() === '1h')
    await btn1h!.trigger('click')
    await flushPromises()
    expect(mocks.brainUsage).toHaveBeenCalledWith('1h')
  })

  it('PipeModelUsage：matchTier("122b") 正确识别 tier="large" 档位', async () => {
    setupOnlineMocks()
    mocks.brainStats.mockResolvedValue([
      {
        tier: 'large',
        model: 'custom-model',
        configured: true,
        calls: 25,
        failures: 0,
        p50Ms: 650,
        p95Ms: 1400,
        inFlight: 0,
        queued: 0,
        circuitOpen: false,
        kvCacheUsage: 0.5,
      },
    ])
    const w = mount(PipeModelUsage)
    await flushPromises()
    const core122b = w.find('[data-core="122b"]')
    expect(core122b.text()).toContain('已配置')
    expect(core122b.text()).toContain('未核验')
    expect(core122b.text()).not.toContain('在线')
    expect(core122b.text()).toContain('50%')
  })

  it('拓扑筛选、重置与关闭同步清理操作栏，热图缩放生效', async () => {
    setupOnlineMocks()
    const w = mount(PipelineHubView)
    await flushPromises()
    const topo = w.getComponent(NtPipelineTopology)
    const tap = (text: string) => topo.findAll('button').find((b) => b.text() === text)!.trigger('click')
    const select = () => topo.get('[aria-label^="数据域 "]').trigger('keydown.enter')
    await select()
    expect(topo.findAll('.pipe-topo-actions')).toHaveLength(1)
    expect(topo.find('.topo-inspector').exists()).toBe(false)
    await tap('未启用')
    expect(topo.find('.pipe-topo-actions').exists()).toBe(false)
    await tap('重置')
    expect(topo.find('.node.dimmed').exists()).toBe(false)
    await select()
    await tap('关闭')
    expect(topo.find('.node.focused').exists()).toBe(false)
    await select()
    await tap('重置')
    expect(topo.find('.pipe-topo-actions').exists()).toBe(false)
    await tap('HEAT')
    await tap('+')
    expect(topo.get('.topo-heat__tbl').attributes('style')).toContain('1.15')
    expect(mocks.collectDomain).not.toHaveBeenCalled()
    w.unmount()
  })

  it('历史全部失败且模型未配置时，不将模型标为在线', async () => {
    setupOnlineMocks()
    const tier = { tier: 'fast', model: 'qwen-7b', calls: 17692, failures: 17692, totalTokens: 0 }
    mocks.brainStats.mockResolvedValue([{ ...tier, configured: false }])
    mocks.brainUsage.mockResolvedValue({ tiers: [tier], total: tier })
    const w = mount(PipeModelUsage)
    await flushPromises()
    const core = w.get('[data-core="7b"]')
    expect(core.text()).toContain('未配置')
    expect(core.text()).not.toContain('在线')
    expect(core.text()).toContain('17692/17692')
    w.unmount()
  })

  it('回补历史 404 不显示空记录，纠正日期立即清除校验错误', async () => {
    setupOnlineMocks()
    sessionStorage.clear()
    mocks.listBackfills.mockRejectedValue(new ApiError('HTTP 404', 404))
    const w = mount(PipeBackfill)
    await flushPromises()
    expect(w.text()).toContain('HTTP 404')
    expect(w.text()).toContain('仅能查询本会话')
    expect(w.text()).not.toContain('暂无回补任务记录')
    expect(w.text()).not.toContain('0 任务')
    await w.get('[aria-label="开始日期"]').setValue('2026-12-29')
    await w.get('[aria-label="结束日期"]').setValue('2026-12-28')
    await w.get('form').trigger('submit')
    expect(w.text()).toContain('开始日期必须')
    await w.get('[aria-label="结束日期"]').setValue('2026-12-29')
    expect(w.text()).not.toContain('开始日期必须')
    expect(mocks.startBackfill).not.toHaveBeenCalled()
    w.unmount()
  })

  it('PipeBackfill：任务列表 500 时写没取到，不写暂无任务', async () => {
    setupOnlineMocks()
    mocks.listBackfills.mockRejectedValue(new ApiError('HTTP 500', 500))
    const w = mount(PipeBackfill)
    await flushPromises()
    expect(w.text()).toContain('回补任务没取到')
    expect(w.text()).not.toContain('暂无回补任务记录')
    w.unmount()
  })

  it('PipeBackfill：挂载水合 listBackfills + 进度条 + getKlineGaps 一键修复 + 完成触发 completed', async () => {
    setupOnlineMocks()
    mocks.startBackfill.mockResolvedValue({
      id: 'bf-202',
      domain: 'daily_bar',
      startDate: '2026-12-23',
      endDate: '2026-12-23',
      symbols: [],
      source: 'tushare',
      status: 'success',
      total: 1,
      done: 1,
      rows: 5000,
      error: '',
      createdAt: NOW_ISO,
      finishedAt: NOW_ISO,
    })
    const w = mount(PipeBackfill)
    await flushPromises()

    expect(mocks.listBackfills).toHaveBeenCalled()
    expect(mocks.getKlineGaps).toHaveBeenCalledWith(5, expect.anything())
    expect(w.text()).toContain('#bf-101')
    expect(w.find('[role="progressbar"]').attributes('aria-valuenow')).toBe('50')
    expect(w.text()).toContain('发现 1 日缺口')

    // 1-click gap repair emits completed when job finishes
    const repairBtn = w.find('.bf-gap-chip button')
    await repairBtn.trigger('click')
    await flushPromises()
    expect(mocks.startBackfill).toHaveBeenCalledWith(expect.objectContaining({ domain: 'daily_bar', startDate: '2026-12-23' }))
    expect(w.emitted('completed')).toBeTruthy()
    w.unmount()
  })

  it('Freshness Lag 分级 SLA（quiet-until-stale）：超线显滞后标签，达标静默不刷屏', async () => {
    setupOnlineMocks()
    const staleIso = new Date(Date.now() - 25_000).toISOString()
    mocks.listSources.mockResolvedValue([
      {
        id: 'snapshot:tdx',
        name: 'tdx',
        kind: 'snapshot',
        enabled: true,
        status: 'closed',
        detail: 'closed',
        lastAt: staleIso,
        successRate: 1,
        latencyMs: 30,
        avgLatencyMs: 30,
        active: true,
        priority: 0,
        official: true,
        consecutiveFailures: 0,
      },
      {
        id: 'daily_bar:tushare',
        name: 'tushare',
        kind: 'daily_bar',
        enabled: true,
        status: 'closed',
        detail: 'closed',
        lastAt: new Date().toISOString(),
        successRate: 1,
        latencyMs: 120,
        avgLatencyMs: 120,
        active: true,
        priority: 0,
        official: true,
        consecutiveFailures: 0,
      },
    ])
    const w = mount(PipelineHubView)
    await flushPromises()
    // Only the stale snapshot stream gets a lag badge (quiet-until-stale)
    const lagTags = w.findAll('.src-lag-tag')
    expect(lagTags).toHaveLength(1)
    expect(lagTags[0].text()).toContain('+')
    w.unmount()
  })

  it('全源健康且工单为 0 时仍严禁假绿：分区显「池在线·未核分区」，PIT/退市显「源活跃·未核验覆盖」', async () => {
    setupOnlineMocks()
    mocks.listSources.mockResolvedValue([
      {
        id: 'daily_bar:tushare',
        name: 'tushare',
        kind: 'daily_bar',
        enabled: true,
        status: 'closed',
        detail: 'closed',
        lastAt: NOW_ISO,
        successRate: 1,
        latencyMs: 120,
        avgLatencyMs: 110,
        active: true,
        priority: 0,
        official: true,
        consecutiveFailures: 0,
      },
      {
        id: 'finance:tushare',
        name: 'tushare',
        kind: 'finance',
        enabled: true,
        status: 'closed',
        detail: 'closed',
        lastAt: NOW_ISO,
        successRate: 1,
        latencyMs: 150,
        avgLatencyMs: 140,
        active: true,
        priority: 0,
        official: true,
        consecutiveFailures: 0,
      },
      {
        id: 'security:tushare',
        name: 'tushare',
        kind: 'security',
        enabled: true,
        status: 'closed',
        detail: 'closed',
        lastAt: NOW_ISO,
        successRate: 1,
        latencyMs: 90,
        avgLatencyMs: 95,
        active: true,
        priority: 0,
        official: true,
        consecutiveFailures: 0,
      },
    ])
    mocks.getQuality.mockResolvedValue([])

    const w = mount(PipelineHubView)
    await flushPromises()

    const pitItems = w.findAll('.pit-item')
    expect(pitItems[0].text()).toContain('池在线·未核分区')
    expect(pitItems[1].text()).toContain('源活跃·未核验覆盖')
    expect(pitItems[2].text()).toContain('源活跃·未核验覆盖')
    expect(w.find('.pit-grid .nt-badge--success').exists()).toBe(false)
    expect(w.find('.pit-grid').text()).not.toContain('完备')
    expect(w.find('.pit-grid').text()).not.toContain('就绪')
  })
})
