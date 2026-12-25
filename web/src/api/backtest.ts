import { request, type RequestOptions } from '@/api/http'
import { asList, num, pick, type RawRecord } from '@/utils/format'
import type {
  BacktestReport as BaseBacktestReport,
  BacktestTask,
  BacktestTaskDetail,
  BacktestTrade as BaseBacktestTrade,
  ReportMetrics,
  StrategyMeta,
  TrustBar,
} from './types/backtest'

export interface BacktestRequestOptions {
  signal?: AbortSignal
  timeoutMs?: number
}

function mergeOpts(base?: RequestOptions, opts?: BacktestRequestOptions): RequestOptions | undefined {
  const hasSignal = opts?.signal !== undefined
  const hasTimeout = opts?.timeoutMs !== undefined
  if (!hasSignal && !hasTimeout) return base
  return {
    ...(base ?? {}),
    ...(hasSignal ? { signal: opts!.signal } : {}),
    ...(hasTimeout ? { timeoutMs: opts!.timeoutMs } : {}),
  }
}

function callReq<T = unknown>(path: string, base?: RequestOptions, opts?: BacktestRequestOptions): Promise<T> {
  const merged = mergeOpts(base, opts)
  return merged ? request<T>(path, merged) : request<T>(path)
}

export interface BacktestTrade extends BaseBacktestTrade {
  decisionId?: string
  signalId?: string
}

export type {
  BacktestTask,
  BacktestTaskDetail,
  EquityPoint,
  ReportMetrics,
  StrategyMeta,
  TrustBar,
} from './types/backtest'

/** Brinson-Fachler (1985) 单行业三因子归因明细（没取到 ≠ 0，缺失字段保留 null）。 */
export interface BrinsonSectorEffect {
  sector: string
  portfolioWeight: number | null
  benchmarkWeight: number | null
  activeWeight: number | null
  portfolioReturn: number | null
  benchmarkReturn: number | null
  allocation: number | null
  selection: number | null
  interaction: number | null
  totalEffect: number | null
}

/** 组合相对基准的 Brinson-Fachler 行业归因汇总。 */
export interface BrinsonAttribution {
  portfolioReturn: number | null
  benchmarkReturn: number | null
  excessReturn: number | null
  allocation: number | null
  selection: number | null
  interaction: number | null
  residual: number | null
  sectors: BrinsonSectorEffect[]
}

/** Politis-Romano 平稳循环分块重采样 Monte Carlo 分位数与尾部风险。 */
export interface MonteCarloSummary {
  runs: number | null
  block: number | null
  method: string
  returnP2_5: number | null
  returnP5: number | null
  returnP50: number | null
  returnP95: number | null
  returnP97_5: number | null
  drawdownP2_5: number | null
  drawdownP5: number | null
  drawdownP50: number | null
  drawdownP95: number | null
  drawdownP97_5: number | null
  drawdownP99: number | null
  drawdownCVaR95: number | null
  lossProb: number | null
  ddThreshold: number | null
  ddBreach: number | null
}

/** 滚动前推单窗（支持 Purge / Embargo 隔离带与 PBO 过拟合概率）。 */
export interface WalkForwardWindow {
  trainStart: string
  trainEnd: string
  testStart: string
  testEnd: string
  purgeDays: number | null
  embargoDays: number | null
  robustness: number | null
  pbo: number | null
  train?: ReportMetrics | null
  test?: ReportMetrics | null
}

/** 滚动前推（Purged / Embargoed Walk-Forward）样本外拼接表现。 */
export interface WalkForwardSummary {
  purgeDays: number | null
  embargoDays: number | null
  oosSharpeRatio: number | null
  meanIsSharpe: number | null
  sharpeDecay: number | null
  stitchedDsr: number | null
  flags: string[]
  combined?: ReportMetrics | null
  windows: WalkForwardWindow[]
}

export interface BacktestReport extends BaseBacktestReport {
  brinsonAttribution?: BrinsonAttribution | null
  monteCarlo?: MonteCarloSummary | null
  walkForward?: WalkForwardSummary | null
}

export async function listStrategies(opts?: BacktestRequestOptions): Promise<StrategyMeta[]> {
  const data = await callReq('/api/backtest/strategies', undefined, opts)
  return asList(data, 'strategies').map((raw) => ({
    name: pick<string>(raw, 'name') || '',
    title: pick<string>(raw, 'title') || pick<string>(raw, 'name') || '',
  }))
}

export async function listTasks(opts?: BacktestRequestOptions): Promise<BacktestTask[]> {
  const data = await callReq('/api/backtest/tasks', { query: { limit: 30 } }, opts)
  return asList(data, 'tasks').map(normalizeTask)
}

export function createTask(body: Record<string, unknown>, opts?: BacktestRequestOptions): Promise<unknown> {
  return callReq('/api/backtest/tasks', { method: 'POST', json: body }, opts)
}

function normalizeReportMetrics(raw: unknown): ReportMetrics {
  const m = (raw && typeof raw === 'object' ? raw : {}) as RawRecord
  return {
    totalReturn: num(pick(m, 'total_return', 'totalReturn')),
    annualReturn: num(pick(m, 'annual_return', 'annualReturn')),
    maxDrawdown: num(pick(m, 'max_drawdown', 'maxDrawdown')),
    sharpe: num(pick(m, 'sharpe')),
    winRate: num(pick(m, 'win_rate', 'winRate')),
    profitFactor: num(pick(m, 'profit_factor', 'profitFactor')),
    rounds: num(pick(m, 'rounds')),
  }
}

export function normalizeBrinsonAttribution(raw: unknown): BrinsonAttribution | null {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return null
  const r = raw as RawRecord
  return {
    portfolioReturn: num(pick(r, 'portfolio_return', 'portfolioReturn')),
    benchmarkReturn: num(pick(r, 'benchmark_return', 'benchmarkReturn')),
    excessReturn: num(pick(r, 'excess_return', 'excessReturn')),
    allocation: num(pick(r, 'allocation')),
    selection: num(pick(r, 'selection')),
    interaction: num(pick(r, 'interaction')),
    residual: num(pick(r, 'residual')),
    sectors: asList<RawRecord>(r, 'sectors').map((s) => ({
      sector: pick<string>(s, 'sector') || '',
      portfolioWeight: num(pick(s, 'portfolio_weight', 'portfolioWeight')),
      benchmarkWeight: num(pick(s, 'benchmark_weight', 'benchmarkWeight')),
      activeWeight: num(pick(s, 'active_weight', 'activeWeight')),
      portfolioReturn: num(pick(s, 'portfolio_return', 'portfolioReturn')),
      benchmarkReturn: num(pick(s, 'benchmark_return', 'benchmarkReturn')),
      allocation: num(pick(s, 'allocation')),
      selection: num(pick(s, 'selection')),
      interaction: num(pick(s, 'interaction')),
      totalEffect: num(pick(s, 'total_effect', 'totalEffect')),
    })),
  }
}

export function normalizeMonteCarlo(raw: unknown): MonteCarloSummary | null {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return null
  const r = raw as RawRecord
  return {
    runs: num(pick(r, 'runs')),
    block: num(pick(r, 'block')),
    method: pick<string>(r, 'method') || '',
    returnP2_5: num(pick(r, 'return_p2_5', 'returnP2_5')),
    returnP5: num(pick(r, 'return_p5', 'returnP5')),
    returnP50: num(pick(r, 'return_p50', 'returnP50')),
    returnP95: num(pick(r, 'return_p95', 'returnP95')),
    returnP97_5: num(pick(r, 'return_p97_5', 'returnP97_5')),
    drawdownP2_5: num(pick(r, 'drawdown_p2_5', 'drawdownP2_5')),
    drawdownP5: num(pick(r, 'drawdown_p5', 'drawdownP5')),
    drawdownP50: num(pick(r, 'drawdown_p50', 'drawdownP50')),
    drawdownP95: num(pick(r, 'drawdown_p95', 'drawdownP95')),
    drawdownP97_5: num(pick(r, 'drawdown_p97_5', 'drawdownP97_5')),
    drawdownP99: num(pick(r, 'drawdown_p99', 'drawdownP99')),
    drawdownCVaR95: num(pick(r, 'drawdown_cvar95', 'drawdownCVaR95', 'drawdownCvar95')),
    lossProb: num(pick(r, 'loss_prob', 'lossProb')),
    ddThreshold: num(pick(r, 'dd_threshold', 'ddThreshold')),
    ddBreach: num(pick(r, 'dd_breach', 'ddBreach')),
  }
}

export function normalizeWalkForward(raw: unknown): WalkForwardSummary | null {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return null
  const r = raw as RawRecord
  const combinedRaw = r.combined && typeof r.combined === 'object' ? (r.combined as RawRecord) : null
  const combined = combinedRaw ? normalizeReportMetrics(combinedRaw) : null
  return {
    purgeDays: num(pick(r, 'purge_days', 'purgeDays')),
    embargoDays: num(pick(r, 'embargo_days', 'embargoDays')),
    oosSharpeRatio:
      num(pick(r, 'oos_sharpe_ratio', 'oosSharpeRatio', 'oos_sharpe', 'oosSharpe')) ?? combined?.sharpe ?? null,
    meanIsSharpe: num(pick(r, 'mean_is_sharpe', 'meanIsSharpe')),
    sharpeDecay: num(pick(r, 'sharpe_decay', 'sharpeDecay')),
    stitchedDsr: num(pick(r, 'stitched_dsr', 'stitchedDsr')),
    flags: Array.isArray(r.flags) ? r.flags.map(String) : [],
    combined,
    windows: asList<RawRecord>(r, 'windows').map((w) => ({
      trainStart: pick<string>(w, 'train_start', 'trainStart') || '',
      trainEnd: pick<string>(w, 'train_end', 'trainEnd') || '',
      testStart: pick<string>(w, 'test_start', 'testStart') || '',
      testEnd: pick<string>(w, 'test_end', 'testEnd') || '',
      purgeDays: num(pick(w, 'purge_days', 'purgeDays')),
      embargoDays: num(pick(w, 'embargo_days', 'embargoDays')),
      robustness: num(pick(w, 'robustness')),
      pbo: num(pick(w, 'pbo')),
      train: w.train && typeof w.train === 'object' ? normalizeReportMetrics(w.train) : null,
      test: w.test && typeof w.test === 'object' ? normalizeReportMetrics(w.test) : null,
    })),
  }
}

export async function getReport(id: string, opts?: BacktestRequestOptions): Promise<BacktestReport> {
  const data = await callReq(`/api/backtest/tasks/${encodeURIComponent(id)}/report`, undefined, opts)
  const record = (data && typeof data === 'object' ? data : {}) as RawRecord
  const report = (record.report && typeof record.report === 'object' ? record.report : record) as RawRecord
  const equity = Array.isArray(report.equity) ? (report.equity as RawRecord[]) : []
  const brinsonAttribution = normalizeBrinsonAttribution(
    report.brinson ?? report.brinson_attribution ?? report.brinsonAttribution,
  )
  const monteCarlo = normalizeMonteCarlo(report.monte_carlo ?? report.monteCarlo)
  const walkForward = normalizeWalkForward(report.walk_forward ?? report.walkForward)
  return {
    metrics: normalizeReportMetrics(report.metrics),
    equity: equity.map((raw) => ({
      day: String(pick(raw, 'day') || '').slice(0, 10),
      equity: num(pick(raw, 'equity')),
      benchmark: num(pick(raw, 'benchmark')),
      drawdown: num(pick(raw, 'drawdown')),
    })),
    warnings: Array.isArray(report.warnings) ? report.warnings.map(String) : [],
    assumptions: Array.isArray(report.assumptions) ? report.assumptions.map(String) : [],
    ...(brinsonAttribution ? { brinsonAttribution } : {}),
    ...(monteCarlo ? { monteCarlo } : {}),
    ...(walkForward ? { walkForward } : {}),
  }
}

/** 契约零值折缺：0=未统计/未声明 → null（线上永不伪造统计量；0 成交笔数除外——那是有信息的「样本不足」）。 */
function zeroAsMissing(v: number | null): number | null {
  return v !== null && v !== 0 ? v : null
}

/**
 * W8a 契约归一：trust_bar 零值=未验证/未声明（判据位 false、样本量 0、声明串空），
 * 数值 0 在适配层折成 null（缺位≠ 0）；整条 trust_bar 缺包时亦合成全缺位对象，
 * 前端只按 null/''/false 显缺位徽注，不得整段另设分支渲染「已验证」（R-UI-20/23）。
 * 注：tradeCount 保留 0——proto 契约明确「0 笔=样本不足结论位」，属有信息的真事实。
 */
export function normalizeTrustBar(raw?: RawRecord | null): TrustBar {
  const r = (raw && typeof raw === 'object' ? raw : {}) as RawRecord
  return {
    barsTotal: zeroAsMissing(num(pick(r, 'barsTotal', 'bars_total'))),
    tradingDays: zeroAsMissing(num(pick(r, 'tradingDays', 'trading_days'))),
    tradeCount: num(pick(r, 'tradeCount', 'trade_count')),
    windowStart: pick<string>(r, 'windowStart', 'window_start') || '',
    windowEnd: pick<string>(r, 'windowEnd', 'window_end') || '',
    costModel: pick<string>(r, 'costModel', 'cost_model') || '',
    feeBps: zeroAsMissing(num(pick(r, 'feeBps', 'fee_bps'))),
    slippageBps: zeroAsMissing(num(pick(r, 'slippageBps', 'slippage_bps'))),
    blindVerified: !!(r.blindVerified ?? r.blind_verified),
    pboVerified: !!(r.pboVerified ?? r.pbo_verified),
    datasetManifestId: pick<string>(r, 'datasetManifestId', 'dataset_manifest_id') || '',
    datasetHash: pick<string>(r, 'datasetHash', 'dataset_hash') || '',
  }
}

/** 详情读口：信任条判据+原始参数随 GetTask 下发（列表读口不付判据，见 W8c 注记）。 */
export async function getTask(id: string, opts?: BacktestRequestOptions): Promise<BacktestTaskDetail> {
  const data = await callReq(`/api/backtest/tasks/${encodeURIComponent(id)}`, undefined, opts)
  const raw = (data && typeof data === 'object' ? data : {}) as RawRecord
  const base = normalizeTask(raw)
  const trustBar = normalizeTrustBar(pick<RawRecord>(raw, 'trustBar', 'trust_bar'))
  const config = pick<RawRecord>(raw, 'config')
  return { ...base, trustBar, config: config && typeof config === 'object' ? (config as RawRecord) : null }
}

/**
 * 后端 pnl 是非 optional 的 double，只在清仓那一腿写整回合净盈亏，买入、部分卖出、除权入账都是 0。
 * 把这些 0 当真会让「一买一卖全赚」的胜率变成 50%，所以还原成「没有」。清仓净盈亏含费用，恰好为 0 可忽略。
 */
function closingPnl(raw: RawRecord): number | null {
  const side = (pick<string>(raw, 'side') || '').toLowerCase()
  if (side === 'buy' || side === 'dividend') return null
  return num(pick(raw, 'pnl')) || null
}

const TRADES_PAGE = 1000
const TRADES_MAX = 5000

/** 逐页取全（最多 5000 笔）。以前只取最早的 200 笔，按股票汇总和出场分布都是残缺样本算出来的。 */
export async function listTrades(id: string, opts?: BacktestRequestOptions): Promise<BacktestTrade[]> {
  const rows: RawRecord[] = []
  while (rows.length < TRADES_MAX) {
    const data = await callReq(
      `/api/backtest/tasks/${encodeURIComponent(id)}/trades`,
      { query: { limit: TRADES_PAGE, ...(rows.length ? { offset: rows.length } : {}) } },
      opts,
    )
    const page = asList(data, 'trades')
    rows.push(...page)
    if (page.length < TRADES_PAGE) break
  }
  return rows.map((raw) => {
    const decisionRaw = pick<string | number>(raw, 'decisionId', 'decision_id')
    const signalRaw = pick<string | number>(raw, 'signalId', 'signal_id')
    const decisionId =
      decisionRaw != null && String(decisionRaw).trim() !== '' ? String(decisionRaw).trim() : undefined
    const signalId = signalRaw != null && String(signalRaw).trim() !== '' ? String(signalRaw).trim() : undefined
    return {
      seq: num(pick(raw, 'seq')),
      symbol: pick<string>(raw, 'symbol') || '',
      side: pick<string>(raw, 'side') || '',
      time: pick<string>(raw, 'time') || '',
      price: num(pick(raw, 'price')),
      quantity: num(pick(raw, 'quantity')),
      amount: num(pick(raw, 'amount')),
      pnl: closingPnl(raw),
      reason: pick<string>(raw, 'reason') || '',
      ...(decisionId !== undefined ? { decisionId } : {}),
      ...(signalId !== undefined ? { signalId } : {}),
    }
  })
}

function normalizeTask(raw: RawRecord): BacktestTask {
  const summary = (raw.summary && typeof raw.summary === 'object' ? raw.summary : {}) as RawRecord
  return {
    id: pick<string>(raw, 'id') || '',
    name: pick<string>(raw, 'name') || '',
    kind: pick<string>(raw, 'kind') || '',
    strategy: pick<string>(raw, 'strategy') || '',
    freq: pick<string>(raw, 'freq') || '',
    status: pick<string>(raw, 'status') || '',
    progress: num(pick(raw, 'progress')),
    message: pick<string>(raw, 'message') || pick<string>(raw, 'error') || '',
    start: pick<string>(raw, 'startDate', 'start_date') || '',
    end: pick<string>(raw, 'endDate', 'end_date') || '',
    totalReturn: num(pick(summary, 'totalReturn', 'total_return')),
    maxDrawdown: num(pick(summary, 'maxDrawdown', 'max_drawdown')),
    winRate: num(pick(summary, 'winRate', 'win_rate')),
    hasReport: !!(summary.hasReport || summary.has_report),
  }
}

/* ---------- M07 自进化：影子 / 自省 / 提案 / 准入 ---------- */

/** 影子统计某一持有窗口的聚合（比率口径）。 */
export interface ShadowHorizon {
  horizon: number
  count: number | null
  avgReturn: number | null
  winRate: number | null
}

/** 影子统计按信号分数桶的聚合（比率口径）。 */
export interface ShadowBucket {
  bucket: string
  count: number | null
  avgT1: number | null
  avgT3: number | null
  avgT5: number | null
}

/** 影子统计（策略影子仓后验，非实盘对比）。 */
export interface ShadowStats {
  total: number | null
  pending: number | null
  monotonic: boolean
  horizons: ShadowHorizon[]
  buckets: ShadowBucket[]
}

export async function getShadowStats(opts?: BacktestRequestOptions): Promise<ShadowStats> {
  // 哨兵钉死（P3-10c）：horizon 是后端常量表（shadowHorizons=1/3/5）逐档恒发射，proto 非 optional，
  // ?? 0 是从不触发的冗余哨兵（伪造的 T+0 在结构上被堵死）；count/avgReturn/winRate 已 number|null 贯通缺失。
  const data = await callReq('/api/backtest/shadow/stats', undefined, opts)
  const raw = (data && typeof data === 'object' ? data : {}) as RawRecord
  return {
    total: num(pick(raw, 'total')),
    pending: num(pick(raw, 'pending')),
    monotonic: !!raw.monotonic,
    horizons: asList<RawRecord>(raw, 'horizons').map((row) => ({
      horizon: num(pick(row, 'horizon')) ?? 0,
      count: num(pick(row, 'count')),
      avgReturn: num(pick(row, 'avgReturn', 'avg_return')),
      winRate: num(pick(row, 'winRate', 'win_rate')),
    })),
    buckets: asList<RawRecord>(raw, 'buckets').map((row) => ({
      bucket: pick<string>(row, 'bucket') || '',
      count: num(pick(row, 'count')),
      avgT1: num(pick(row, 'avgT1', 'avg_t1')),
      avgT3: num(pick(row, 'avgT3', 'avg_t3')),
      avgT5: num(pick(row, 'avgT5', 'avg_t5')),
    })),
  }
}

/** 自省记录（盘后窗口统计 + 触发原因）。 */
export interface Introspection {
  id: string
  tradeDate: string
  book: string
  windowDays: number | null
  sampleCount: number | null
  winRate: number | null
  avgReturn: number | null
  maxDrawdown: number | null
  missedCount: number | null
  attribution: Record<string, number>
  triggered: boolean
  triggerReason: string
  note: string
  createdAt: string
}

export async function listIntrospections(opts?: BacktestRequestOptions): Promise<Introspection[]> {
  // 哨兵钉死（P3-10c）：attribution map 值来自后端归因计数器（只在 ++ 时开键，恒 ≥1 真计数），
  // proto3 map 条目恒发射，num(v) ?? 0 不可达；missedCount 恒有值（0=漏选确实 0 只）。
  const data = await callReq('/api/backtest/introspections', undefined, opts)
  return asList<RawRecord>(data, 'items', 'introspections').map((raw) => ({
    id: String(pick(raw, 'id') ?? ''),
    tradeDate: pick<string>(raw, 'tradeDate', 'trade_date') || '',
    book: pick<string>(raw, 'book') || '',
    windowDays: num(pick(raw, 'windowDays', 'window_days')),
    sampleCount: num(pick(raw, 'sampleCount', 'sample_count')),
    winRate: num(pick(raw, 'winRate', 'win_rate')),
    avgReturn: num(pick(raw, 'avgReturn', 'avg_return')),
    maxDrawdown: num(pick(raw, 'maxDrawdown', 'max_drawdown')),
    missedCount: num(pick(raw, 'missedCount', 'missed_count')),
    attribution:
      raw.attribution && typeof raw.attribution === 'object'
        ? Object.fromEntries(Object.entries(raw.attribution as RawRecord).map(([k, v]) => [k, num(v) ?? 0]))
        : {},
    triggered: !!raw.triggered,
    triggerReason: pick<string>(raw, 'triggerReason', 'trigger_reason') || '',
    note: pick<string>(raw, 'note') || '',
    createdAt: pick<string>(raw, 'createdAt', 'created_at') || '',
  }))
}

export function runIntrospection(opts?: BacktestRequestOptions): Promise<unknown> {
  return callReq('/api/backtest/introspections/run', { method: 'POST', json: {} }, opts)
}

/** 进化提案（approve/reject 需 owner）。 */
export interface Proposal {
  id: string
  title: string
  body: string
  strategy: string
  status: string
  createdAt: string
  decidedAt: string
  reason: string
  /** 参数基线（批准前）；空对象=旧格式提案未携带。 */
  baseParams: Record<string, number>
  /** 提案参数（批准后生效）。 */
  params: Record<string, number>
  /** 基线/提案绩效指标（Struct 透传，键值原样；渲染层只读不猜口径）。 */
  baseMetrics: Record<string, unknown>
  newMetrics: Record<string, unknown>
}

/** map<string,double> 归一：只收数值项，非数值键丢弃（proto map<double> 契约）。 */
function numMap(raw: RawRecord, ...keys: string[]): Record<string, number> {
  const src = pick<Record<string, unknown>>(raw, ...keys)
  const out: Record<string, number> = {}
  if (src && typeof src === 'object') {
    for (const [k, v] of Object.entries(src)) {
      const n = num(v)
      if (n != null) out[k] = n
    }
  }
  return out
}

function structMap(raw: RawRecord, ...keys: string[]): Record<string, unknown> {
  const src = pick<Record<string, unknown>>(raw, ...keys)
  return src && typeof src === 'object' ? src : {}
}

export async function listProposals(opts?: BacktestRequestOptions): Promise<Proposal[]> {
  const data = await callReq('/api/backtest/proposals', undefined, opts)
  return asList(data, 'items', 'proposals').map((raw) => ({
    id: pick<string>(raw, 'id') || '',
    title: pick<string>(raw, 'title', 'subject') || '',
    body: pick<string>(raw, 'body', 'text', 'content') || '',
    strategy: pick<string>(raw, 'strategy') || '',
    status: pick<string>(raw, 'status', 'state') || '',
    createdAt: pick<string>(raw, 'createdAt', 'created_at') || '',
    decidedAt: pick<string>(raw, 'decidedAt', 'decided_at') || '',
    reason: pick<string>(raw, 'reason') || '',
    baseParams: numMap(raw, 'baseParams', 'base_params'),
    params: numMap(raw, 'params'),
    baseMetrics: structMap(raw, 'baseMetrics', 'base_metrics'),
    newMetrics: structMap(raw, 'newMetrics', 'new_metrics'),
  }))
}

export function approveProposal(id: string, reason = '', opts?: BacktestRequestOptions): Promise<unknown> {
  return callReq(
    `/api/backtest/proposals/${encodeURIComponent(id)}/approve`,
    { method: 'POST', json: { reason } },
    opts,
  )
}

export function rejectProposal(id: string, reason = '', opts?: BacktestRequestOptions): Promise<unknown> {
  return callReq(
    `/api/backtest/proposals/${encodeURIComponent(id)}/reject`,
    { method: 'POST', json: { reason } },
    opts,
  )
}

/** 模拟盘 20 交易日准入检查表。 */
export interface AdmissionItem {
  key: string
  label: string
  pass: boolean
  status: string
  detail: string
}

export interface Admission {
  ready: boolean
  tradingDays: number | null
  requiredDays: number | null
  items: AdmissionItem[]
}

export async function getAdmission(strategy = '', opts?: BacktestRequestOptions): Promise<Admission> {
  const data = await callReq('/api/backtest/admission', { query: strategy ? { strategy } : {} }, opts)
  const record = (data && typeof data === 'object' ? data : {}) as RawRecord
  const items = Array.isArray(record.items) ? record.items : Array.isArray(record.checks) ? record.checks : []
  const mapped = (items as RawRecord[]).map((r) => {
    const status = (pick<string>(r, 'status') || '').toLowerCase()
    return {
      key: pick<string>(r, 'key', 'id') || '',
      label: pick<string>(r, 'title', 'label', 'name') || '',
      pass: status === 'pass' || !!(r.pass ?? r.ok),
      status: status || (r.pass || r.ok ? 'pass' : 'fail'),
      detail: pick<string>(r, 'detail', 'reason', 'message') || '',
    }
  })
  const paper = mapped.find((item) => item.key === 'paper_days')
  const days = paper?.detail.match(/(\d+)/)
  const required = paper?.label.match(/(\d+)/)
  return {
    ready: !!(record.ready ?? record.admitted),
    tradingDays: num(pick(record, 'tradingDays', 'trading_days', 'days')) ?? (days ? Number(days[1]) : null),
    requiredDays: num(pick(record, 'requiredDays', 'required_days', 'target')) ?? (required ? Number(required[1]) : null),
    items: mapped,
  }
}

/* ---------- 业务深度方案 D5（只读）：周报 / 月报（backtest PeriodReport，此前前端零调用） ---------- */

export interface PeriodBook {
  book: string
  days: number
  startEquity: number | null
  endEquity: number | null
  /** 小数 */
  ret: number | null
  maxDrawdown: number | null
}

export interface PeriodIntro {
  day: string
  sampleCount: number
  winRate: number | null
  avgReturn: number | null
  missedCount: number
  triggered: boolean
}

export interface PeriodTask {
  id: string
  kind: string
  name: string
  strategy: string
  status: string
  finishedAt: string
  totalReturn: number | null
  maxDrawdown: number | null
  sharpe: number | null
}

export interface PeriodProposal {
  id: string
  strategy: string
  status: string
  reason: string
  createdAt: string
  decidedBy: string
}

export interface PeriodReport {
  period: string
  start: string
  end: string
  books: PeriodBook[]
  introspections: PeriodIntro[]
  tasks: PeriodTask[]
  proposals: PeriodProposal[]
}

export async function getPeriodReport(
  period: 'week' | 'month',
  date = '',
  opts?: BacktestRequestOptions,
): Promise<PeriodReport> {
  const data = await callReq(
    '/api/backtest/reports/period',
    { query: { period, date: date || undefined } },
    opts,
  )
  const raw = (data ?? {}) as RawRecord
  const rep = (raw.report && typeof raw.report === 'object' ? raw.report : {}) as RawRecord
  return {
    period: pick<string>(raw, 'period') || period,
    start: pick<string>(raw, 'start') || '',
    end: pick<string>(raw, 'end') || '',
    books: asList<RawRecord>(rep, 'books').map((b) => ({
      book: pick<string>(b, 'book') || '',
      days: num(pick(b, 'days')) ?? 0,
      startEquity: num(pick(b, 'start_equity', 'startEquity')),
      endEquity: num(pick(b, 'end_equity', 'endEquity')),
      ret: num(pick(b, 'return')),
      maxDrawdown: num(pick(b, 'max_drawdown', 'maxDrawdown')),
    })),
    introspections: asList<RawRecord>(rep, 'introspections').map((r) => ({
      day: pick<string>(r, 'day') || '',
      sampleCount: num(pick(r, 'sample_count', 'sampleCount')) ?? 0,
      winRate: num(pick(r, 'win_rate', 'winRate')),
      avgReturn: num(pick(r, 'avg_return', 'avgReturn')),
      missedCount: num(pick(r, 'missed_count', 'missedCount')) ?? 0,
      triggered: !!r.triggered,
    })),
    tasks: asList<RawRecord>(rep, 'tasks').map((t) => ({
      id: String(pick(t, 'id') ?? ''),
      kind: pick<string>(t, 'kind') || '',
      name: pick<string>(t, 'name') || '',
      strategy: pick<string>(t, 'strategy') || '',
      status: pick<string>(t, 'status') || '',
      finishedAt: pick<string>(t, 'finished_at', 'finishedAt') || '',
      totalReturn: num(pick(t, 'total_return', 'totalReturn')),
      maxDrawdown: num(pick(t, 'max_drawdown', 'maxDrawdown')),
      sharpe: num(pick(t, 'sharpe')),
    })),
    proposals: asList<RawRecord>(rep, 'proposals').map((p) => ({
      id: String(pick(p, 'id') ?? ''),
      strategy: pick<string>(p, 'strategy') || '',
      status: pick<string>(p, 'status') || '',
      reason: pick<string>(p, 'reason') || '',
      createdAt: pick<string>(p, 'created_at', 'createdAt') || '',
      decidedBy: pick<string>(p, 'decided_by', 'decidedBy') || '',
    })),
  }
}
