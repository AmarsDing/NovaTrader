import { request, type RequestOptions } from '@/api/http'
import { asList, num, pick, type RawRecord } from '@/utils/format'

export interface RiskRequestOptions {
  signal?: AbortSignal
  timeoutMs?: number
}

function mergeOpts(base?: RequestOptions, opts?: RiskRequestOptions): RequestOptions | undefined {
  const hasSignal = opts?.signal !== undefined
  const hasTimeout = opts?.timeoutMs !== undefined
  if (!hasSignal && !hasTimeout) return base
  return {
    ...(base ?? {}),
    ...(hasSignal ? { signal: opts!.signal } : {}),
    ...(hasTimeout ? { timeoutMs: opts!.timeoutMs } : {}),
  }
}

function callReq<T = unknown>(path: string, base?: RequestOptions, opts?: RiskRequestOptions): Promise<T> {
  const merged = mergeOpts(base, opts)
  return merged ? request<T>(path, merged) : request<T>(path)
}

/* ---------- 统一 R00–R19 规则链目录与后端默认阈值（镜像 backend/pkg/risk/check.go & params.go） ---------- */

export interface RiskRuleMeta {
  code: string
  name: string
  effect: '阻断' | '缩量' | '降仓'
  summary: string
  defaults?: Record<string, number>
  highlight?: boolean
}

/** 后端 pkg/risk/params.go 权威默认红线（严禁面板各自硬编码漂移阈值）。 */
export const RISK_DEFAULTS = {
  maxStockHhi: 0.15,
  maxSectorHhi: 0.25,
  maxPortfolioCvar: 0.025,
  maxCancelRatio: 0.4,
  minOrderRestSec: 3,
  maxMinuteParticipation: 0.05,
  minSevereAnomalyHeadroom: 0.04,
} as const

export const RISK_RULE_CATALOG: readonly RiskRuleMeta[] = [
  { code: 'R00', name: '输入无效', effect: '阻断', summary: '委托参数缺失、格式非法或审计链不可用（Fail-Closed）' },
  { code: 'R01', name: '授权与急停', effect: '阻断', summary: '模式与准入放行；急停仅放行人工卖出' },
  { code: 'R02', name: '行情与快照新鲜', effect: '阻断', summary: '行情延迟与账户快照时效硬闸门' },
  {
    code: 'R03',
    name: '可交易与公司行动',
    effect: '阻断',
    summary: '停牌/ST/上市天数 + 08:30 公司行动避雷黑名单 + 严重异动余量 ≥4%',
    defaults: { minSevereAnomalyHeadroom: RISK_DEFAULTS.minSevereAnomalyHeadroom },
  },
  { code: 'R04', name: '涨跌停与价格笼子', effect: '阻断', summary: '当日涨跌停与沪深京分板块连续竞价价格笼子校验' },
  { code: 'R05', name: '手数规整', effect: '阻断', summary: '100 股整数倍、科创(≥200)/北交(≥100)最小申报单位与单笔上限' },
  { code: 'R06', name: '可卖与 T+1', effect: '阻断', summary: '卖出不超可卖股数（available - frozen_sell），严守 T+1 锁定' },
  { code: 'R07', name: '单票仓位上限', effect: '缩量', summary: '单票市值 ≤ 权益 × max_single_pct' },
  { code: 'R08', name: '总仓与情绪系数', effect: '缩量', summary: '总持仓+在途 ≤ 权益 × max_total_pct × 情绪系数' },
  { code: 'R09', name: '板块集中度', effect: '缩量', summary: '单板块 ≤ 权益 × max_sector_pct' },
  { code: 'R10', name: '当日开仓笔数', effect: '阻断', summary: '当日买入笔数 ≤ max_daily_buys' },
  { code: 'R11', name: '流动性参与率', effect: '缩量', summary: '成交额下限与日内参与率控制' },
  { code: 'R12', name: '可用资金校验', effect: '缩量', summary: '委托金额+费用 ≤ 可用资金（扣在途）' },
  { code: 'R13', name: '禁止自成交', effect: '阻断', summary: '同账户同代码反向活动挂单拦截' },
  {
    code: 'R14',
    name: '程序化交易保守线（自设）',
    effect: '阻断',
    summary: '高频认定线 300笔/s·2万笔/日（交易所）；撤单≤40% / 留存≥3s / 量比≤5% 为本系统自设保守线',
    defaults: {
      maxCancelRatio: RISK_DEFAULTS.maxCancelRatio,
      minOrderRestSec: RISK_DEFAULTS.minOrderRestSec,
      maxMinuteParticipation: RISK_DEFAULTS.maxMinuteParticipation,
    },
    highlight: true,
  },
  { code: 'R15', name: '日内亏损熔断', effect: '阻断', summary: '账户当日亏损锁存或市场熔断禁开仓' },
  { code: 'R16', name: '连亏保护锁定', effect: '阻断', summary: '同标的连亏或平仓冷却期内自动买单锁定' },
  {
    code: 'R17',
    name: '危机流动性降仓',
    effect: '降仓',
    summary: '跌停≥50/微盘踩踏/贴水扩/DTL 触发 Lv1(60%)→Lv2(40%)→Lv3(≤20%)',
    highlight: true,
  },
  {
    code: 'R18',
    name: '组合集中度 HHI',
    effect: '缩量',
    summary: '个股 HHI ≤ 0.15（risk.max_stock_hhi）且板块 HHI ≤ 0.25（risk.max_sector_hhi）',
    defaults: {
      maxStockHhi: RISK_DEFAULTS.maxStockHhi,
      maxSectorHhi: RISK_DEFAULTS.maxSectorHhi,
    },
    highlight: true,
  },
  {
    code: 'R19',
    name: '组合 VaR/CVaR 预算',
    effect: '阻断',
    summary: '组合日度 95% CVaR ≤ 2.5%（risk.max_portfolio_cvar）',
    defaults: { maxPortfolioCvar: RISK_DEFAULTS.maxPortfolioCvar },
    highlight: true,
  },
] as const

export const RISK_RULE_MAP: Readonly<Record<string, RiskRuleMeta>> = Object.fromEntries(
  RISK_RULE_CATALOG.map((item) => [item.code, item]),
)

export function getRiskRuleMeta(code: string): RiskRuleMeta | undefined {
  return RISK_RULE_MAP[code.trim().toUpperCase()]
}

export interface RiskStateView {
  configRevision?: number | null
  configReady?: boolean
  engineReady?: boolean
  mode: string
  killActive: boolean
  killSource: string
  killReason: string
  killAt: string
  /** 风控参数（后端 map<string,string>，值都是字符串形式的数字/布尔） */
  params: Record<string, string>
  buysToday: number | null
  marketBreaker: string
  /** 账户类型 → 当日锁存的熔断原因（StateReply.breakers） */
  breakers: Record<string, string>
  /** 账户类型 → 最近快照时刻（StateReply.account_as_of） */
  accountAsOf: Record<string, string>
  /** 风控看到的最后一笔行情时刻（StateReply.last_quote_at） */
  lastQuoteAt: string
}

export interface KillBody {
  reason?: string
  source?: string
  operator?: string
  [key: string]: unknown
}

export interface ModeBody {
  mode: string
  operator?: string
  [key: string]: unknown
}

export interface ParamBody {
  key: string
  value: unknown
  operator?: string
  [key: string]: unknown
}

export async function getRiskState(opts?: RiskRequestOptions): Promise<RiskStateView> {
  const raw = await callReq('/api/risk/state', undefined, opts)
  const record = (raw && typeof raw === 'object' ? raw : {}) as RawRecord
  const kill = (record.killSwitch || record.kill_switch || {}) as RawRecord
  return {
    configRevision: num(pick(record, 'configRevision', 'config_revision')),
    configReady:
      typeof (record.configReady ?? record.config_ready) === 'boolean'
        ? ((record.configReady ?? record.config_ready) as boolean)
        : undefined,
    engineReady: typeof record.ready === 'boolean' ? record.ready : undefined,
    mode: pick<string>(record, 'mode') || '',
    killActive: !!kill.active,
    killSource: pick<string>(kill, 'source') || '',
    killReason: pick<string>(kill, 'reason') || '',
    killAt: pick<string>(kill, 'at') || '',
    params: stringMap(record.params),
    buysToday: num(pick(record, 'buysToday', 'buys_today')),
    marketBreaker: pick<string>(record, 'marketBreaker', 'market_breaker') || '',
    breakers: stringMap(record.breakers),
    accountAsOf: stringMap(record.accountAsOf ?? record.account_as_of),
    lastQuoteAt: pick<string>(record, 'lastQuoteAt', 'last_quote_at') || '',
  }
}

/** proto 的 map<string,string>：只收字符串值，别的类型丢掉，不猜 */
function stringMap(value: unknown): Record<string, string> {
  const out: Record<string, string> = {}
  if (!value || typeof value !== 'object') return out
  for (const [key, item] of Object.entries(value as RawRecord)) {
    if (typeof item === 'string') out[key] = item
    else if (typeof item === 'number' || typeof item === 'boolean') out[key] = String(item)
  }
  return out
}

export function triggerKillSwitch(body: KillBody, opts?: RiskRequestOptions): Promise<unknown> {
  return callReq('/api/risk/killswitch', { method: 'POST', json: body }, opts)
}

/* ---------- R00–R19 规则链预检（M08） ---------- */

/** 后端 pkg/risk.Unchecked：规则放行但没有数据、实际没核对。 */
export const RULE_UNCHECKED = '未核对（缺数据）'

export interface RuleHit {
  code: string
  name: string
  pass: boolean
  /** 放行但缺数据没核对，不能显示成「通过」。 */
  unchecked?: boolean
  detail: string
}

export interface CheckReply {
  pass: boolean
  rule: string
  detail: string
  hits: RuleHit[]
  traceId: string
}

export interface CheckBody {
  symbol?: string
  side?: string
  price?: number
  qty?: number
  account?: string
  [key: string]: unknown
}

function ruleHit(h: RawRecord): RuleHit {
  const pass = !!(h.pass ?? h.ok)
  const detail = pick<string>(h, 'note', 'detail', 'reason', 'message') || ''
  return {
    code: pick<string>(h, 'rule', 'code', 'id') || '',
    name: pick<string>(h, 'name', 'title') || '',
    pass,
    unchecked: pass && detail.includes(RULE_UNCHECKED),
    detail,
  }
}

export async function checkOrder(body: CheckBody, opts?: RiskRequestOptions): Promise<CheckReply> {
  const raw = (await callReq('/api/risk/check', { method: 'POST', json: body }, opts)) as RawRecord
  const record = (raw && typeof raw === 'object' ? raw : {}) as RawRecord
  const hits = Array.isArray(record.results)
    ? record.results
    : Array.isArray(record.hits)
      ? record.hits
      : Array.isArray(record.rules)
        ? record.rules
        : []
  return {
    pass: !!(record.approved ?? record.pass ?? record.ok ?? record.allowed),
    rule: pick<string>(record, 'rule', 'blockedBy', 'blocked_by') || '',
    detail: pick<string>(record, 'reason', 'detail', 'message') || '',
    hits: (hits as RawRecord[]).map(ruleHit),
    traceId: pick<string>(record, 'traceId', 'trace_id') || '',
  }
}

/* ---------- G7 干跑试算：不下单的风控预检 + 金额/费用/现金影响 ---------- */

export interface PreviewBody {
  client_order_id?: string
  account_type: string
  symbol: string
  side: string
  price: number
  volume: number
  source?: string
  operator?: string
  [key: string]: unknown
}

export interface PreviewReply {
  approved: boolean
  blockRule: string
  reason: string
  /** 风控缩量后的股数（未缩量为申报数） */
  volume: number | null
  adjusted: boolean
  amount: number | null
  fee: number | null
  /** 买入为负、卖出为正 */
  cashDelta: number | null
  hits: RuleHit[]
}

export async function previewOrder(body: PreviewBody, opts?: RiskRequestOptions): Promise<PreviewReply> {
  const raw = (await callReq('/api/risk/preview', { method: 'POST', json: body }, opts)) as RawRecord
  const record = (raw && typeof raw === 'object' ? raw : {}) as RawRecord
  return {
    approved: !!record.approved,
    blockRule: pick<string>(record, 'blockRule', 'block_rule') || '',
    reason: pick<string>(record, 'reason', 'message') || '',
    volume: num(pick(record, 'volume')),
    adjusted: !!record.adjusted,
    amount: num(pick(record, 'amount')),
    fee: num(pick(record, 'fee')),
    cashDelta: num(pick(record, 'cashDelta', 'cash_delta')),
    hits: asList<RawRecord>(record, 'results').map(ruleHit),
  }
}

/* ---------- 风控日报（M08） ---------- */

export interface RiskReportRow {
  metric: string
  value: string
  note: string
}

/** 规则命中次数（DailyReportReply.rejects） */
export interface RuleCount {
  rule: string
  name: string
  count: number | null
}

/** 风控事件（DailyReportReply.events）：kind = killswitch / mode / breaker / reject_rate */
export interface RiskEventItem {
  kind: string
  active: boolean
  mode: string
  source: string
  reason: string
  operator: string
  at: string
}

export interface RiskReport {
  date: string
  rows: RiskReportRow[]
  summary: string
  generatedAt: string
  checks: number | null
  approved: number | null
  rejected: number | null
  /** 放行但被缩量的笔数 */
  adjusted: number | null
  p99Ms: number | null
  rejects: RuleCount[]
  events: RiskEventItem[]
}

/**
 * 风控日报。`date` 传 YYYY-MM-DD 可取历史某日（急停历史「近 7 日」就是逐日取）。
 * 后端 DailyReportReply 没有 rows/summary 字段：指标行由真实计数拼出，
 * 摘要保持后端原样（今天没有就是空串，不编一段话）。
 */
export async function getRiskReport(date = '', opts?: RiskRequestOptions): Promise<RiskReport> {
  const raw = await callReq('/api/risk/report', { query: { date } }, opts)
  const record = (raw && typeof raw === 'object' ? raw : {}) as RawRecord
  const rejects = asList<RawRecord>(record, 'rejects').map((item) => ({
    rule: pick<string>(item, 'rule', 'code') || '',
    name: pick<string>(item, 'name', 'title') || '',
    count: num(pick(item, 'count')),
  }))
  const events = asList<RawRecord>(record, 'events').map((item) => ({
    kind: pick<string>(item, 'kind') || '',
    active: !!item.active,
    mode: pick<string>(item, 'mode') || '',
    source: pick<string>(item, 'source') || '',
    reason: pick<string>(item, 'reason') || '',
    operator: pick<string>(item, 'operator') || '',
    at: pick<string>(item, 'at') || '',
  }))
  const checks = num(pick(record, 'checks'))
  const approved = num(pick(record, 'approved'))
  const rejected = num(pick(record, 'rejected'))
  const adjusted = num(pick(record, 'adjusted'))
  const p99Us = num(pick(record, 'p99LatencyUs', 'p99_latency_us'))
  const given = asList<RawRecord>(record, 'rows', 'items').map((r) => ({
    metric: pick<string>(r, 'metric', 'name', 'key') || '',
    value: pick<string>(r, 'value', 'val') || '',
    note: pick<string>(r, 'note', 'comment') || '',
  }))
  const rows = given.length > 0 ? given : reportRows(checks, approved, rejected, adjusted, p99Us, rejects)
  return {
    date: pick<string>(record, 'date', 'tradeDate', 'trade_date') || '',
    rows,
    summary: pick<string>(record, 'summary', 'digest') || '',
    generatedAt: pick<string>(record, 'generatedAt', 'generated_at', 'asOf', 'as_of') || '',
    checks,
    approved,
    rejected,
    adjusted,
    p99Ms: p99Us == null ? null : p99Us / 1000,
    rejects,
    events,
  }
}

/** 后端只给计数，不给指标行：这里按计数拼行，缺的计数写「未返回」而不是 0 */
function reportRows(
  checks: number | null,
  approved: number | null,
  rejected: number | null,
  adjusted: number | null,
  p99Us: number | null,
  rejects: RuleCount[],
): RiskReportRow[] {
  const text = (value: number | null) => (value == null ? '未返回' : String(Math.round(value)))
  const rows: RiskReportRow[] = [
    { metric: '风控校验次数', value: text(checks), note: '' },
    { metric: '放行', value: text(approved), note: adjusted == null ? '' : `其中缩量放行 ${Math.round(adjusted)}` },
    { metric: '拒绝', value: text(rejected), note: '' },
    { metric: 'P99 延迟', value: p99Us == null ? '未返回' : `${(p99Us / 1000).toFixed(1)} ms`, note: '' },
  ]
  for (const item of rejects) {
    rows.push({ metric: `${item.rule} ${item.name}`.trim(), value: text(item.count), note: '拒绝次数' })
  }
  return rows
}

export function resetKillSwitch(body: KillBody, opts?: RiskRequestOptions): Promise<unknown> {
  return callReq('/api/risk/killswitch/reset', { method: 'POST', json: body }, opts)
}

/* ---------- BE-11 拒绝聚合：日报 TopN 与 N 日拦截率曲线（只读） ---------- */

export interface RejectDay {
  date: string
  checks: number
  rejected: number
  /** rejected/checks；checks 为 0 时是 0（后端口径） */
  rejectRate: number
}

export interface RejectTrend {
  /** 窗口结束日（YYYY-MM-DD，上海时区） */
  end: string
  days: number
  /** 按日期升序，窗口内每日一格（无数据日全 0） */
  trend: RejectDay[]
  /** 窗口内按规则聚合，count 降序、rule 升序兜底 */
  topRules: RuleCount[]
}

/** 拒绝聚合：end 空为今天（上海），days<=0 后端取默认 7，上限 31。 */
export async function getRejectTrend(end = '', days = 7, opts?: RiskRequestOptions): Promise<RejectTrend> {
  const query: Record<string, string> = {}
  if (end) query.end = end
  if (days > 0) query.days = String(days)
  const raw = await callReq('/api/risk/rejects/trend', { query }, opts)
  const record = (raw && typeof raw === 'object' ? raw : {}) as RawRecord
  return {
    end: pick<string>(record, 'end') || '',
    days: num(pick(record, 'days')) ?? 0,
    trend: asList<RawRecord>(record, 'trend').map((d) => ({
      date: pick<string>(d, 'date') || '',
      checks: num(pick(d, 'checks')) ?? 0,
      rejected: num(pick(d, 'rejected')) ?? 0,
      rejectRate: num(pick(d, 'rejectRate', 'reject_rate')) ?? 0,
    })),
    topRules: asList<RawRecord>(record, 'topRules', 'top_rules').map((r) => ({
      rule: pick<string>(r, 'rule') || '',
      name: pick<string>(r, 'name') || '',
      count: num(pick(r, 'count')),
    })),
  }
}

/* ---------- FE-R2 拒绝明细：抽屉逐条记录（只读，与 risk_check 行一一对应） ---------- */

export interface RejectRecordQuery {
  /** 窗口结束日 YYYY-MM-DD，空为今天（上海时区） */
  end?: string
  /** 回看天数（含结束日）；<=0 后端取默认 1，上限 31 */
  days?: number
  /** 规则号精确过滤（R00–R19，含 R17 危机阶梯 / R18 HHI 集中度 / R19 组合 CVaR），空为全部 */
  rule?: string
  /** 标的精确过滤，空为全部 */
  symbol?: string
  /** 操作人精确过滤，空为全部 */
  operator?: string
  /** 账户类型 SIM / LIVE，空为全部 */
  accountType?: string
  /** 拒绝原因子串（不区分大小写），空为全部 */
  reason?: string
  /** 分页偏移，<0 后端归 0 */
  offset?: number
  /** 页大小，<=0 后端取默认 50，上限 200 */
  limit?: number
}

export interface RejectRecordItem {
  clientOrderId: string
  accountType: string
  symbol: string
  /** buy / sell */
  side: string
  /** auto / watch / manual */
  source: string
  operator: string
  price: number
  volumeReq: number
  volumeFinal: number
  /** 触发拒绝的规则号 R00–R19 */
  rule: string
  /** 规则中文名（与 R00–R19 链一致） */
  ruleName: string
  reason: string
  latencyUs: number
  /** RFC3339 */
  createdAt: string
}

export interface RejectRecords {
  end: string
  days: number
  /** 过滤条件下窗口内拒绝总数 */
  total: number
  offset: number
  limit: number
  /** 按 created_at 降序 */
  items: RejectRecordItem[]
}

/** 拒绝明细：抽屉逐条记录，参数口径与后端一致（见 RejectRecordQuery 注释）。 */
export async function getRejectRecords(
  q: RejectRecordQuery = {},
  opts?: RiskRequestOptions,
): Promise<RejectRecords> {
  const query: Record<string, string> = {}
  if (q.end) query.end = q.end
  if (q.days && q.days > 0) query.days = String(q.days)
  if (q.rule) query.rule = q.rule
  if (q.symbol) query.symbol = q.symbol
  if (q.operator) query.operator = q.operator
  if (q.accountType) query.account_type = q.accountType
  if (q.reason) query.reason = q.reason
  if (q.offset && q.offset > 0) query.offset = String(q.offset)
  if (q.limit && q.limit > 0) query.limit = String(q.limit)
  const raw = await callReq('/api/risk/rejects', { query }, opts)
  const record = (raw && typeof raw === 'object' ? raw : {}) as RawRecord
  return {
    end: pick<string>(record, 'end') || '',
    days: num(pick(record, 'days')) ?? 0,
    total: num(pick(record, 'total')) ?? 0,
    offset: num(pick(record, 'offset')) ?? 0,
    limit: num(pick(record, 'limit')) ?? 0,
    items: asList<RawRecord>(record, 'items').map((it) => ({
      clientOrderId: pick<string>(it, 'clientOrderId', 'client_order_id') || '',
      accountType: pick<string>(it, 'accountType', 'account_type') || '',
      symbol: pick<string>(it, 'symbol') || '',
      side: pick<string>(it, 'side') || '',
      source: pick<string>(it, 'source') || '',
      operator: pick<string>(it, 'operator') || '',
      price: num(pick(it, 'price')) ?? 0,
      volumeReq: num(pick(it, 'volumeReq', 'volume_req')) ?? 0,
      volumeFinal: num(pick(it, 'volumeFinal', 'volume_final')) ?? 0,
      rule: pick<string>(it, 'rule') || '',
      ruleName: pick<string>(it, 'ruleName', 'rule_name') || '',
      reason: pick<string>(it, 'reason') || '',
      latencyUs: num(pick(it, 'latencyUs', 'latency_us')) ?? 0,
      createdAt: pick<string>(it, 'createdAt', 'created_at') || '',
    })),
  }
}

export function setMode(body: ModeBody, opts?: RiskRequestOptions): Promise<unknown> {
  return callReq('/api/risk/mode', { method: 'POST', json: body }, opts)
}

export function updateParam(body: ParamBody, opts?: RiskRequestOptions): Promise<unknown> {
  return callReq('/api/risk/params', { method: 'POST', json: body }, opts)
}

/* ---------- 监控驾驶舱 P1：限额上限 × 当前用量（只读，含 R18 HHI / R19 CVaR，SIM/LIVE 严格隔离） ---------- */

/**
 * 后端限额哨兵转缺失（严格遵循「没取到 ≠ 0」）：
 * - 后端 `limits.go` 用 `-1` 表达 limit/used/ratio 不可得；
 * - 特殊情况：`risk.daily_loss_pct` 的 `used` 为除 `-1` 外的负数（如 `-0.015`）表示当日盈利，须原样保留；
 * - 其余场景任何 `-1` 或缺失均归一为 `null`，绝不泄漏 `-1` 哨兵也不伪造 `0`。
 */
export function normalizeRiskLimitValue(raw: unknown, allowNegative = false): number | null {
  const v = num(raw)
  if (v == null) return null
  if (v === -1) return null
  if (!allowNegative && v < 0) return null
  return v
}

export interface RiskLimitItem {
  key: string
  name: string
  unit: string
  limit: number | null
  used: number | null
  ratio: number | null
  note: string
}

export async function getRiskLimits(
  accountType = '',
  opts?: RiskRequestOptions,
): Promise<RiskLimitItem[]> {
  const data = await callReq(
    '/api/risk/limits',
    { query: accountType ? { account_type: accountType } : {} },
    opts,
  )
  return asList(data, 'items').map((raw) => {
    const key = pick<string>(raw, 'key') || ''
    const unit = pick<string>(raw, 'unit') || ''
    const allowNegUsed = key === 'risk.daily_loss_pct' || unit === '%'
    return {
      key,
      name: pick<string>(raw, 'name') || '',
      unit,
      limit: normalizeRiskLimitValue(pick(raw, 'limit'), false),
      used: normalizeRiskLimitValue(pick(raw, 'used'), allowNegUsed),
      ratio: normalizeRiskLimitValue(pick(raw, 'ratio'), false),
      note: pick<string>(raw, 'note') || '',
    }
  })
}
