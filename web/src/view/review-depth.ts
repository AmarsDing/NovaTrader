/**
 * 复盘与绩效页的纯计算与共享请求去重层（业务深度方案 D5 + W4-E 机构升级）：
 * - 评分后验：评分分档 + 剔除 <30 样本薄桶后的 Spearman 秩单调检验；
 * - 净值统计：区间收益、最大回撤、逐日水下回撤、最长连涨 / 连跌天数、逐日收益；
 * - 账本 / 基准 / 窗口共享作用域常量与并发在途请求去重（避免 ReviewHubView 与 ReviewPerformance 重复拉取）。
 * 严守「没取到 ≠ 0」：所有缺失/样本不足统计量均返回 null。
 */
import { getShadowStats, type ShadowStats } from '@/api/backtest'
import { request } from '@/api/http'
import { getBars, type Bar } from '@/api/market'
import { exportNav } from '@/api/nav'
import { getRegimeHistory } from '@/api/regime'
import { getScoreVsPnl, type ScorePnlPoint, type ScoreVsPnl } from '@/api/strategy'
import { asList, num, pick, type RawRecord } from '@/utils/format'
import { serverNow } from '@/utils/server-clock'
import { formatDate } from '@/utils/time'

export const MIN_SAMPLE = 30

export type ReviewBook = 'SIM' | 'LIVE'
export type ReviewWindowDays = 20 | 60 | 90

export const REVIEW_WINDOW_OPTIONS: ReadonlyArray<ReviewWindowDays> = [20, 60, 90]

export const BENCHMARK_OPTIONS = [
  { code: '000300.SH', label: '沪深300', short: '000300' },
  { code: '000905.SH', label: '中证500', short: '000905' },
  { code: '000852.SH', label: '中证1000', short: '000852' },
  { code: '399006.SZ', label: '创业板指', short: '399006' },
] as const

export type BenchmarkCode = (typeof BENCHMARK_OPTIONS)[number]['code']

export function benchmarkLabel(code: string): string {
  return BENCHMARK_OPTIONS.find((b) => b.code === code)?.label ?? code
}

export interface ScoreBucket {
  label: string
  low: number
  high: number
  n: number
  thin: boolean
  avgReturn: number | null
  winRate: number | null
}

export interface SpearmanBucketCheck {
  /** Spearman 秩相关系数 ρ（validCount < 2 时为 null） */
  rho: number | null
  /** 参与检验的非薄桶数量（n >= MIN_SAMPLE） */
  validCount: number
  /** 被剔除的薄桶数量（n < MIN_SAMPLE） */
  excludedThin: number
  /** 是否通过单调递增检验（严格 null 表示有效分档不足两档） */
  monotonic: boolean | null
}

const EDGES: [number, number, string][] = [
  [0, 75, '75 分以下'],
  [75, 80, '75–80'],
  [80, 85, '80–85'],
  [85, 90, '85–90'],
  [90, 101, '90 分以上'],
]

export function scoreBuckets(points: ScorePnlPoint[]): ScoreBucket[] {
  return EDGES.map(([low, high, label]) => {
    const pts = points.filter((p) => p.score >= low && p.score < high)
    const n = pts.length
    return {
      label,
      low,
      high,
      n,
      thin: n < MIN_SAMPLE,
      avgReturn: n ? pts.reduce((s, p) => s + p.actualReturn, 0) / n : null,
      winRate: n ? pts.filter((p) => p.actualReturn > 0).length / n : null,
    }
  }).filter((b) => b.n > 0)
}

/** 计算含并列值的平均秩（1-based）。 */
function averageRanks(values: number[]): number[] {
  const indexed = values.map((v, i) => ({ v, i })).sort((a, b) => a.v - b.v)
  const ranks = new Array<number>(values.length)
  let i = 0
  while (i < indexed.length) {
    let j = i
    while (j + 1 < indexed.length && Math.abs(indexed[j + 1]!.v - indexed[i]!.v) <= 1e-12) {
      j++
    }
    const avgRank = (i + j) / 2 + 1
    for (let k = i; k <= j; k++) {
      ranks[indexed[k]!.i] = avgRank
    }
    i = j + 1
  }
  return ranks
}

function pearsonCorrelation(xs: number[], ys: number[]): number | null {
  const n = xs.length
  if (n < 2 || ys.length !== n) return null
  const mx = xs.reduce((a, b) => a + b, 0) / n
  const my = ys.reduce((a, b) => a + b, 0) / n
  let numSum = 0
  let dx2 = 0
  let dy2 = 0
  for (let i = 0; i < n; i++) {
    const dx = xs[i]! - mx
    const dy = ys[i]! - my
    numSum += dx * dy
    dx2 += dx * dx
    dy2 += dy * dy
  }
  if (dx2 <= 1e-16 || dy2 <= 1e-16) return 0
  return numSum / Math.sqrt(dx2 * dy2)
}

/**
 * 计算评分分档与实际平均收益的 Spearman 秩相关：
 * 默认严格剔除样本 < 30 的薄桶（thin），避免小样本噪音误判单调性；
 * 仅当有效分档 ≥ 2 且 Spearman ρ > 0.5（两档时要求严格递增）且最高档跑赢最低档时判为单调。
 */
export function bucketsSpearman(
  b: ScoreBucket[],
  options: { excludeThin?: boolean } = {},
): SpearmanBucketCheck {
  const excludeThin = options.excludeThin ?? true
  const withRet = b.filter((x) => x.avgReturn != null && Number.isFinite(x.avgReturn))
  const valid = excludeThin ? withRet.filter((x) => !x.thin) : withRet
  const excludedThin = withRet.length - valid.length

  if (valid.length < 2) {
    return {
      rho: null,
      validCount: valid.length,
      excludedThin,
      monotonic: null,
    }
  }

  const ordered = [...valid].sort((a, b2) => a.low - b2.low)
  const xs = ordered.map((_, idx) => idx + 1)
  const ys = ordered.map((x) => x.avgReturn!)

  let rho: number | null
  if (ordered.length === 2) {
    rho = ys[1]! > ys[0]! ? 1 : ys[1]! < ys[0]! ? -1 : 0
  } else {
    rho = pearsonCorrelation(averageRanks(xs), averageRanks(ys))
  }

  const endpointsPositive = ys[ys.length - 1]! > ys[0]!
  const monotonic = rho != null && rho > 0.5 && endpointsPositive

  return {
    rho,
    validCount: ordered.length,
    excludedThin,
    monotonic,
  }
}

/**
 * 高分档收益是否随评分单调递增：
 * 剔除 <30 样本薄桶后执行 Spearman 秩单调检验（两档以上检测中间档位倒挂）。
 * 有效非薄分档不足两档时返回 null（不误判）。
 */
export function bucketsMonotonic(b: ScoreBucket[]): boolean | null {
  return bucketsSpearman(b, { excludeThin: true }).monotonic
}

export interface NavDay {
  date: string
  equity: number
  /** 相对上一日收益率 */
  ret: number | null
  /** 当日相对历史前高的水下回撤（非正小数，如 -0.042；创新高为 0） */
  drawdown: number
}

export interface NavStats {
  days: NavDay[]
  ret: number | null
  maxDrawdown: number | null
  /** 最大回撤发生的谷底日 */
  troughDate: string
  winStreak: number
  lossStreak: number
  upDays: number
  downDays: number
}

export function navStats(points: { date: string; equity: number | null }[]): NavStats {
  const clean = points
    .filter((p): p is { date: string; equity: number } => p.equity != null && Number.isFinite(p.equity) && p.equity > 0)
    .sort((a, b) => a.date.localeCompare(b.date))
  let peak = 0
  let maxDd = 0
  let trough = ''
  let win = 0
  let loss = 0
  let curW = 0
  let curL = 0
  const days: NavDay[] = []
  for (let i = 0; i < clean.length; i++) {
    const p = clean[i]!
    const ret = i ? p.equity / clean[i - 1]!.equity - 1 : null
    if (p.equity > peak) peak = p.equity
    const dd = peak > 0 ? 1 - p.equity / peak : 0
    if (dd > maxDd) {
      maxDd = dd
      trough = p.date
    }
    days.push({
      date: p.date,
      equity: p.equity,
      ret,
      drawdown: dd > 0 ? -dd : 0,
    })
    if (ret == null) continue
    if (ret > 0) {
      curW++
      curL = 0
    } else if (ret < 0) {
      curL++
      curW = 0
    } else {
      curW = 0
      curL = 0
    }
    win = Math.max(win, curW)
    loss = Math.max(loss, curL)
  }
  return {
    days,
    ret: days.length >= 2 ? days[days.length - 1]!.equity / days[0]!.equity - 1 : null,
    maxDrawdown: days.length >= 2 ? maxDd : null,
    troughDate: trough,
    winStreak: win,
    lossStreak: loss,
    upDays: days.filter((d) => (d.ret ?? 0) > 0).length,
    downDays: days.filter((d) => (d.ret ?? 0) < 0).length,
  }
}

/** 净值导出按天缓存（兼容存量引用，默认记录 SIM 当日缓存）。 */
export const navDayCache: { day: string; book?: ReviewBook; windowDays?: number; data: { date: string; equity: number | null }[] } = {
  day: '',
  data: [],
}

/* ============================================================================
 * 复盘舱并发请求去重与短时缓存（消除 ReviewHubView / ReviewPerformance 重复并发请求）
 * ============================================================================ */

interface CacheEntry<T> {
  at: number
  value: T
}

const inFlightRequests = new Map<string, Promise<unknown>>()
const resolvedCache = new Map<string, CacheEntry<unknown>>()

export function clearReviewDedupCache(): void {
  inFlightRequests.clear()
  resolvedCache.clear()
  navDayCache.day = ''
  navDayCache.book = undefined
  navDayCache.windowDays = undefined
  navDayCache.data = []
}

/**
 * 相同 key 在途并发请求共享同一 Promise；成功后在 ttlMs 内复用缓存。
 * force=true 时绕过旧缓存重新拉取，并在完成后刷新缓存。
 */
export async function dedupRequest<T>(
  key: string,
  fetcher: () => Promise<T>,
  opts: { force?: boolean; ttlMs?: number } = {},
): Promise<T> {
  const ttlMs = opts.ttlMs ?? 15_000
  if (!opts.force) {
    const cached = resolvedCache.get(key)
    if (cached && Date.now() - cached.at <= ttlMs) {
      return cached.value as T
    }
    const existing = inFlightRequests.get(key)
    if (existing) {
      return existing as Promise<T>
    }
  } else {
    resolvedCache.delete(key)
  }

  const p = Promise.resolve()
    .then(fetcher)
    .then((res) => {
      resolvedCache.set(key, { at: Date.now(), value: res })
      return res
    })
    .finally(() => {
      if (inFlightRequests.get(key) === p) {
        inFlightRequests.delete(key)
      }
    })

  inFlightRequests.set(key, p)
  return p
}

function daysAgoDate(days: number): string {
  return formatDate(new Date(serverNow() - days * 86_400_000))
}

/**
 * 拉取账本净值点列（严守 SIM/LIVE 账本主权，绝不把 SIM 净值静默冒充 LIVE）：
 * - SIM 走标准 exportNav()；
 * - LIVE 请求 `/api/trade/nav/export` 的 LIVE 账本，若后端返回空/未启用则返回空数组（界面显 —，绝不降级混用 SIM）。
 */
export async function fetchNavSeriesDedup(
  book: ReviewBook,
  windowDays: ReviewWindowDays = 90,
  force = false,
): Promise<{ date: string; equity: number | null }[]> {
  const today = formatDate(serverNow())
  const startDate = daysAgoDate(windowDays)
  const key = `nav:${book}:${windowDays}:${today}`

  if (!force && book === 'SIM' && windowDays === 90 && navDayCache.day === today && navDayCache.book === 'SIM' && navDayCache.data.length) {
    return navDayCache.data
  }

  return dedupRequest(
    key,
    async () => {
      if (book === 'SIM') {
        const res = await exportNav({
          account: 'SIM',
          start_date: startDate,
          end_date: today,
          frequency: '1d',
        })
        const pts = res.report.points.map((p) => ({ date: p.date, equity: p.equity }))
        if (windowDays === 90) {
          navDayCache.day = today
          navDayCache.book = 'SIM'
          navDayCache.windowDays = 90
          navDayCache.data = pts
        }
        return pts
      }

      // LIVE 账本独立查询：严格校验返回账本不是 SIM，绝不跨账本混用
      const raw = (await request('/api/trade/nav/export', {
        method: 'POST',
        json: { account: 'LIVE', start_date: startDate, end_date: today, frequency: '1d' },
      })) as RawRecord
      const jsonStr = pick<string>(raw, 'reportJson', 'report_json')
      if (typeof jsonStr === 'string' && jsonStr.trim()) {
        const parsed = JSON.parse(jsonStr) as RawRecord
        const acct = String(pick(parsed, 'account_type', 'accountType') ?? '').toUpperCase()
        if (acct && acct !== 'LIVE') return []
        return asList<RawRecord>(parsed, 'points').map((pt) => ({
          date: String(pick(pt, 'date') ?? '').slice(0, 10),
          equity: num(pick(pt, 'equity')),
        }))
      }
      const pts = asList<RawRecord>(raw, 'points')
      return pts.map((pt) => ({
        date: String(pick(pt, 'date') ?? '').slice(0, 10),
        equity: num(pick(pt, 'equity')),
      }))
    },
    { force, ttlMs: 30_000 },
  )
}

export function fetchShadowStatsDedup(force = false): Promise<ShadowStats> {
  return dedupRequest('shadow:stats', () => getShadowStats(), { force, ttlMs: 20_000 })
}

export function fetchScoreVsPnlDedup(last = 200, force = false): Promise<ScoreVsPnl> {
  return dedupRequest(`strategy:score-vs-pnl:${last}`, () => getScoreVsPnl(last), { force, ttlMs: 20_000 })
}

export function fetchRegimeHistoryDedup(days = 90, force = false): ReturnType<typeof getRegimeHistory> {
  return dedupRequest(`regime:history:${days}`, () => getRegimeHistory({ days }), { force, ttlMs: 30_000 })
}

export function fetchBenchmarkBarsDedup(
  benchmark: BenchmarkCode,
  windowDays: ReviewWindowDays = 90,
  force = false,
): Promise<Bar[]> {
  return dedupRequest(
    `market:benchmark:${benchmark}:${windowDays}`,
    () => getBars(benchmark, '1d', { limit: Math.max(windowDays + 20, 60) }),
    { force, ttlMs: 60_000 },
  )
}
