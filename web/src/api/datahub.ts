import { request } from '@/api/http'
import { asList, num, pick, type RawRecord } from '@/utils/format'
import type { DataSource, QualityIssue } from './types/datahub'

export type { BackfillTask, DataSource, QualityIssue } from './types/datahub'

export async function listSources(): Promise<DataSource[]> {
  const data = await request('/api/datahub/sources')
  return asList(data, 'items', 'sources').map(normalizeSource)
}

export function setSourceEnabled(source: string, enabled: boolean): Promise<unknown> {
  return request(`/api/datahub/sources/${encodeURIComponent(source)}/enabled`, {
    method: 'POST',
    json: { enabled },
  })
}

export function triggerBackfill(body: Record<string, unknown>): Promise<unknown> {
  return request('/api/datahub/backfill', { method: 'POST', json: body })
}

export function collectDomain(domain: string, body: Record<string, unknown> = {}): Promise<unknown> {
  return request(`/api/datahub/collect/${encodeURIComponent(domain)}`, { method: 'POST', json: body })
}

/**
 * 数据质量问题清单（ListQualityIssuesReply.issues）。
 * query 支持 trade_date / domain / limit；返回的是逐条问题，不是按域汇总。
 */
export async function getQuality(query: Record<string, unknown> = {}): Promise<QualityIssue[]> {
  const data = await request('/api/datahub/quality', { query })
  return asList(data, 'issues', 'items', 'reports').map((raw) => ({
    id: String(pick(raw, 'id') ?? ''),
    domain: pick<string>(raw, 'domain') || '',
    checkName: pick<string>(raw, 'checkName', 'check_name') || '',
    symbol: pick<string>(raw, 'symbol') || '',
    tradeDate: pick<string>(raw, 'tradeDate', 'trade_date') || '',
    severity: pick<string>(raw, 'severity') || '',
    source: pick<string>(raw, 'source') || '',
    otherSource: pick<string>(raw, 'otherSource', 'other_source') || '',
    message: pick<string>(raw, 'message', 'detail') || '',
    hits: num(pick(raw, 'hits')),
    lastSeen: pick<string>(raw, 'lastSeen', 'last_seen') || '',
  }))
}

/**
 * 源目录（GET /api/datahub/source-catalog）：「每个源能提供什么数据」的单一事实源。
 * 费用档/凭证枚举缺失留 ''（前端显「—」），不用默认值冒充（没取到≠0）。
 */
export interface SourceManifest {
  id: string
  /** false = 已登记键位/已建未启用（静态表 declared 域透传，源墙可见可配）。 */
  registered: boolean
  domains: string[]
  feeTier: 'free' | 'freemium' | 'paid' | ''
  feeNote: string
  official: boolean
  requires: 'none' | 'token' | 'key' | 'sidecar' | ''
  via: string
  notes: string
  riskNote: string
}

/** 域降级链画像：yaml 默认链（运行态覆盖由 /api/config 兜出）+ 全部可挂该域的候选源。 */
export interface DomainChainInfo {
  name: string
  defaultChain: string[]
  candidates: string[]
}

export interface SourceCatalog {
  version: number | null
  generatedAt: string
  servicesNote: string
  sources: SourceManifest[]
  domains: DomainChainInfo[]
}

function strList(value: unknown): string[] {
  return Array.isArray(value) ? value.filter((v): v is string => typeof v === 'string') : []
}

function normalizeManifest(raw: RawRecord): SourceManifest {
  const feeTier = pick<string>(raw, 'fee_tier', 'feeTier') || ''
  const requires = pick<string>(raw, 'requires') || ''
  return {
    id: pick<string>(raw, 'name', 'id') || '',
    registered: raw.registered === true,
    domains: strList(pick(raw, 'domains')),
    feeTier: feeTier === 'free' || feeTier === 'freemium' || feeTier === 'paid' ? feeTier : '',
    feeNote: pick<string>(raw, 'fee_note', 'feeNote') || '',
    official: raw.official === true,
    requires: requires === 'none' || requires === 'token' || requires === 'key' || requires === 'sidecar' ? requires : '',
    via: pick<string>(raw, 'via') || '',
    notes: pick<string>(raw, 'notes') || '',
    riskNote: pick<string>(raw, 'risk_note', 'riskNote') || '',
  }
}

export async function getSourceCatalog(): Promise<SourceCatalog> {
  const data = await request('/api/datahub/source-catalog')
  const raw = (data && typeof data === 'object' ? data : {}) as RawRecord
  return {
    version: num(pick(raw, 'version')),
    generatedAt: pick<string>(raw, 'generated_at', 'generatedAt') || '',
    servicesNote: pick<string>(raw, 'services_note', 'servicesNote') || '',
    sources: asList(raw, 'sources').map(normalizeManifest),
    domains: asList(raw, 'domains').map((entry) => ({
      name: pick<string>(entry, 'name') || '',
      defaultChain: strList(pick(entry, 'default_chain', 'defaultChain')),
      candidates: strList(pick(entry, 'candidates')),
    })),
  }
}

function optionalNum(raw: RawRecord, ...keys: string[]): number | null {
  for (const key of keys) {
    if (Object.prototype.hasOwnProperty.call(raw, key) && raw[key] != null && raw[key] !== '') return num(raw[key])
  }
  return null
}

/**
 * SourceStatus → DataSource。成功时间与失败时间分开映射：
 * 混在一个 `lastAt` 里会让「最近成功」在只失败过的源上显示成失败时刻。
 */
function normalizeSource(raw: RawRecord): DataSource {
  const source = pick<string>(raw, 'source', 'name', 'id') || ''
  const domain = pick<string>(raw, 'domain', 'kind', 'type') || ''
  const state = pick<string>(raw, 'state', 'status') || ''
  const lastError = pick<string>(raw, 'lastError', 'last_error') || ''
  return {
    id: domain ? `${domain}:${source}` : source,
    name: source,
    kind: domain,
    enabled: raw.enabled === true,
    status: state,
    detail: lastError || state,
    successRate: optionalNum(raw, 'successRate', 'success_rate'),
    latencyMs: optionalNum(raw, 'lastLatencyMs', 'last_latency_ms'),
    avgLatencyMs: optionalNum(raw, 'avgLatencyMs', 'avg_latency_ms'),
    quotaUsed: optionalNum(raw, 'quotaUsed', 'quota_used'),
    quotaLimit: optionalNum(raw, 'quotaLimit', 'quota_limit'),
    active: raw.active === true,
    priority: optionalNum(raw, 'priority'),
    official: raw.official === true,
    consecutiveFailures: optionalNum(raw, 'consecutiveFailures', 'consecutive_failures'),
    successCount: optionalNum(raw, 'successCount', 'success_count'),
    failureCount: optionalNum(raw, 'failureCount', 'failure_count'),
    lastAt: pick<string>(raw, 'lastSuccessAt', 'last_success_at', 'lastAt', 'last_at') || '',
    lastFailureAt: pick<string>(raw, 'lastFailureAt', 'last_failure_at') || '',
    lastError,
  }
}

/* ---------- 业务深度方案 D6：回补任务（Backfill / GetBackfill 的结构化读写） ---------- */

export interface BackfillJob {
  id: string
  domain: string
  startDate: string
  endDate: string
  symbols: string[]
  source: string
  /** pending / running / success / failed */
  status: string
  total: number
  done: number
  rows: number
  error: string
  createdAt: string
  finishedAt: string
}

export function normalizeBackfillJob(raw: unknown): BackfillJob {
  const r = (raw && typeof raw === 'object' ? raw : {}) as RawRecord
  return {
    id: String(pick(r, 'id') ?? ''),
    domain: pick<string>(r, 'domain') || '',
    startDate: pick<string>(r, 'startDate', 'start_date') || '',
    endDate: pick<string>(r, 'endDate', 'end_date') || '',
    symbols: asList(r, 'symbols').map((s) => String(s)),
    source: pick<string>(r, 'source') || '',
    status: pick<string>(r, 'status') || '',
    total: num(pick(r, 'total')) ?? 0,
    done: num(pick(r, 'done')) ?? 0,
    rows: num(pick(r, 'rows')) ?? 0,
    error: pick<string>(r, 'error') || '',
    createdAt: pick<string>(r, 'createdAt', 'created_at') || '',
    finishedAt: pick<string>(r, 'finishedAt', 'finished_at') || '',
  }
}

/** 发起回补：domain 必填，日期 YYYY-MM-DD；symbols 空为全市场。 */
export async function startBackfill(body: { domain: string; startDate: string; endDate: string; symbols?: string[]; requestedBy?: string }): Promise<BackfillJob> {
  return normalizeBackfillJob(
    await request('/api/datahub/backfill', {
      method: 'POST',
      json: { domain: body.domain, start_date: body.startDate, end_date: body.endDate, symbols: body.symbols ?? [], requested_by: body.requestedBy || undefined },
    }),
  )
}

export async function getBackfill(id: string): Promise<BackfillJob> {
  return normalizeBackfillJob(await request(`/api/datahub/backfill/${encodeURIComponent(id)}`))
}

export async function listBackfills(limit = 10, opts?: { signal?: AbortSignal }): Promise<BackfillJob[]> {
  const data = await request('/api/datahub/backfills', { query: { limit }, signal: opts?.signal })
  return asList(data, 'items', 'jobs', 'backfills').map(normalizeBackfillJob)
}

/** 可回补的数据域（与 datahub.proto BackfillRequest 注释一致）。 */
export const BACKFILL_DOMAINS: { value: string; label: string }[] = [
  { value: 'daily_bar', label: '日线' },
  { value: 'adj_factor', label: '复权因子' },
  { value: 'minute_bar', label: '分钟线' },
  { value: 'money_flow', label: '资金流' },
  { value: 'lhb', label: '龙虎榜' },
  { value: 'margin', label: '两融' },
  { value: 'hsgt_top10', label: '沪深股通十大' },
  { value: 'daily_basic', label: '每日市值与换手' },
  { value: 'limit_pool', label: '涨跌停池' },
  { value: 'finance', label: '财务' },
  { value: 'security', label: '证券基础信息' },
  { value: 'sector', label: '板块成分' },
]

/* ── 数据源历史可用率（业务深度方案 N-08） ─────────────────────────────── */

export interface SourceAvailability {
  domain: string
  source: string
  priority: number
  state: string
  /** 分数；没有可观察的时段为 null */
  availability: number | null
  outages: number
  lastOutageAt: string
  /** 有记录的起点；晚于窗口起点说明记录从那时才开始 */
  since: string
}

export interface SourceInterruption {
  domain: string
  source: string
  state: string
  error: string
  at: string
  /** 空串表示还没恢复 */
  backAt: string
}

export interface SourceAvailabilityReport {
  from: string
  items: SourceAvailability[]
  interruptions: SourceInterruption[]
}

export async function listSourceAvailability(days = 7): Promise<SourceAvailabilityReport> {
  const data = await request('/api/datahub/source-availability', { query: { days } })
  const raw = (data && typeof data === 'object' ? data : {}) as Record<string, unknown>
  return {
    from: pick<string>(raw, 'from') || '',
    items: asList(raw, 'items').map((r) => ({
      domain: pick<string>(r, 'domain') || '',
      source: pick<string>(r, 'source') || '',
      priority: num(pick(r, 'priority')) ?? 0,
      state: pick<string>(r, 'state') || '',
      availability: num(pick(r, 'availability')),
      outages: num(pick(r, 'outages')) ?? 0,
      lastOutageAt: pick<string>(r, 'lastOutageAt', 'last_outage_at') || '',
      since: pick<string>(r, 'since') || '',
    })),
    interruptions: asList(raw, 'interruptions').map((r) => ({
      domain: pick<string>(r, 'domain') || '',
      source: pick<string>(r, 'source') || '',
      state: pick<string>(r, 'state') || '',
      error: pick<string>(r, 'error') || '',
      at: pick<string>(r, 'at') || '',
      backAt: pick<string>(r, 'backAt', 'back_at') || '',
    })),
  }
}
