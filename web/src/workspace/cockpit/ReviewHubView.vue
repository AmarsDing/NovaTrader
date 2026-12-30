<script setup lang="ts">
/**
 * ⑤ 复盘与绩效（Wave 2 机构级 Tear Sheet 工作站重构）：
 * - 顶部固定单行 nowrap `.scope-bar`（SIM/LIVE + NtSelect 基准 + 复盘日 + 窗口 + 导出 MD/PNG + 刷新）；
 * - 紧凑 4 标志机构准入门禁条（20日 SIM 准入 / OOS 样本外 / 未来函数自检 / CSCV PBO）；
 * - 发丝线矩阵 `InstitutionalMetricsStrip`（单卡至多 1 枚 --nt-text-0 焦点大字）；
 * - 3 渐进子页签（0ms 切换）：「绩效与归因」/「样本外与演化」/「交易日志与回放」，告别 >4500px 瀑布长墙；
 * - 独立 `extrasSeq` 竞态守卫，全链路透传 `activeBook`、`selectedWindow`、`selectedWfTaskId` / `activeStrategy`；
 * - 净值回撤谷底日点击跨链直达「交易日志与回放」→ `ReviewReplay`。
 */
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import type { ArenaEntry, WhatIfResult } from '@/api/arena'
import {
  getReport,
  getTask,
  listTasks,
  type BacktestReport,
  type BacktestTask,
  type ShadowStats,
  type TrustBar,
} from '@/api/backtest'
import {
  generateAIReview,
  getFrozenEmotion,
  getProgramReview,
  listPredictionChecks,
  type FrozenEmotion,
  type PredictionCheck,
  type ProgramReview,
  type ReviewKind,
} from '@/api/brain'
import { fetchMetrics28, type Metrics28Report, type TcaCalibrationReport } from '@/api/deep'
import type { OverrideAlphaReport } from '@/api/hitl'
import { request } from '@/api/http'
import type { Journal, JournalTrip } from '@/api/journal'
import { getLadder, getLimitPremium, type LadderSummary, type PremiumSummary } from '@/api/market'
import type { RegimeSnapshot } from '@/api/regime'
import { getStrategyPerformance, type ScoreVsPnl, type StrategyPerformance } from '@/api/strategy'
import SymbolName from '@/display/SymbolName.vue'
import {
  BENCHMARK_OPTIONS,
  benchmarkLabel,
  clearReviewDedupCache,
  fetchNavSeriesDedup,
  fetchRegimeHistoryDedup,
  fetchScoreVsPnlDedup,
  fetchShadowStatsDedup,
  navStats,
  REVIEW_WINDOW_OPTIONS,
  type BenchmarkCode,
  type ReviewBook,
  type ReviewWindowDays,
} from '@/view/review-depth'
import ReviewPerformance from '@/workspace/cockpit/ReviewPerformance.vue'
import ReviewJournal from '@/workspace/cockpit/ReviewJournal.vue'
import ReviewReplay from '@/workspace/cockpit/ReviewReplay.vue'
import BrinsonAttributionCard from '@/workspace/cockpit/review/BrinsonAttributionCard.vue'
import InstitutionalMetricsStrip from '@/workspace/cockpit/review/InstitutionalMetricsStrip.vue'
import FactorShadowCard from '@/workspace/cockpit/review/FactorShadowCard.vue'
import LiveArenaBoard from '@/workspace/cockpit/review/LiveArenaBoard.vue'
import OverrideAlphaCard from '@/workspace/cockpit/review/OverrideAlphaCard.vue'
import RegimeMatrixCard from '@/workspace/cockpit/review/RegimeMatrixCard.vue'
import TcaCalibratorCard from '@/workspace/cockpit/review/TcaCalibratorCard.vue'
import WalkForwardCockpitCard from '@/workspace/cockpit/review/WalkForwardCockpitCard.vue'
import WhatIfSandbox from '@/workspace/cockpit/review/WhatIfSandbox.vue'
import {
  buildBrinsonInputsFromJournal,
  buildInstitutionalSnapshot,
  buildPostTradeWaterfall,
  computeBrinsonAttribution,
  downloadMarkdownSnapshot,
  exportReviewPngSnapshot,
  normalizeBackendBrinson,
  parseWalkForwardReport,
  type BenchmarkRelativeMetrics,
  type ReviewExportPayload,
  type WalkForwardSummary,
} from '@/workspace/cockpit/review/review-metrics'
import NtAiLabel from '@/ui/NtAiLabel.vue'
import NtBadge from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtErrorGuide from '@/ui/NtErrorGuide.vue'
import NtHint from '@/ui/NtHint.vue'
import NtMissing from '@/ui/NtMissing.vue'
import NtSelect, { type SelectOption } from '@/ui/NtSelect.vue'
import NtTabs, { type TabItem } from '@/ui/NtTabs.vue'
import { useToast } from '@/ui/useToast'
import { useAccountStore } from '@/stores/account'
import { useAuthStore } from '@/stores/auth'
import { useBackendReachability, withOfflineSettlement } from '@/utils/offline-guard'
import { can } from '@/utils/product'
import { messageOf, pnlClass, ppText, ratioPct, type RawRecord } from '@/utils/format'
import { formatDate } from '@/utils/time'

const emit = defineEmits<{
  (e: 'inspect-symbol', code: string): void
  (e: 'open-panel', panelId: string): void
}>()

const auth = useAuthStore()
const account = useAccountStore()
const toast = useToast()
const reachability = useBackendReachability()

const activeBook = computed<ReviewBook>(() => (account.book === 'LIVE' ? 'LIVE' : 'SIM'))
const selectedBenchmark = ref<BenchmarkCode>('000300.SH')
const selectedWindow = ref<ReviewWindowDays>(90)

type ReviewSubTab = 'perf' | 'oos' | 'journal'
const activeSubTab = ref<ReviewSubTab>('perf')
const shadowOpened = ref(false)
watch(activeSubTab, (tab) => {
  if (tab === 'oos') shadowOpened.value = true
})
const subTabItems: TabItem[] = [
  { value: 'perf', label: '绩效与归因' },
  { value: 'oos', label: '样本外与演化' },
  { value: 'journal', label: '交易日志与回放' },
]

const benchmarkSelectOptions: SelectOption[] = BENCHMARK_OPTIONS.map((bm) => ({
  value: bm.code,
  label: `${bm.short} ${bm.label}`,
}))

const refreshing = ref(false)
const dateLoading = ref(false)
const reportLoading = ref(false)
const loading = computed(() => refreshing.value || dateLoading.value || reportLoading.value)
const offline = ref(false)
const offlineReason = ref('')
const genBusy = ref(false)
const error = ref('')
const reviewDate = ref(formatDate(new Date()))
const reviewKind = ref<ReviewKind>('program')
const replayTargetDate = ref('')

const frozen = ref<FrozenEmotion | null>(null)
const reviewError = ref('')
const reportMissing = ref(false)
const missingWeekEnd = ref('')
const dateError = ref('')
const checksError = ref('')
const review = ref<ProgramReview | null>(null)
const ladder = ref<LadderSummary | null>(null)
const premium = ref<PremiumSummary | null>(null)
const allChecks = ref<PredictionCheck[]>([])
const checks = computed(() => allChecks.value.filter((item) => item.checkDate && item.checkDate <= reviewDate.value))
const availableDates = ref<string[]>([])
const perf = ref<StrategyPerformance | null>(null)

const shadowStats = ref<ShadowStats | null>(null)
const regimeHistory = ref<RegimeSnapshot[]>([])
const navDays = ref<Array<{ date: string; ret: number | null }>>([])
const scoreVsPnl = ref<ScoreVsPnl | null>(null)
const metrics28 = ref<Metrics28Report | null>(null)
const latestReport = ref<BacktestReport | null>(null)
const latestRawReport = ref<RawRecord | null>(null)
const latestTrustBar = ref<TrustBar | null>(null)

const walkForwardTasks = ref<BacktestTask[]>([])
const selectedWfTaskId = ref('')
const walkForwardSummary = ref<WalkForwardSummary | null>(null)
const wfLoading = ref(false)

const arenaEntries = ref<ArenaEntry[]>([])
const overrideAlpha = ref<OverrideAlphaReport | null>(null)
const tcaReport = ref<TcaCalibrationReport | null>(null)
const whatIfResult = ref<WhatIfResult | null>(null)
const journalTrips = ref<JournalTrip[]>([])
const benchmarkMetrics = ref<BenchmarkRelativeMetrics | null>(null)

let loadAllSeq = 0
let extrasSeq = 0
let sliceSeq = 0
let reportSeq = 0
let wfSeq = 0
let disposed = false

const effectiveOffline = computed(() => offline.value || reachability.isOffline.value)
// 重试返回 404 时共享离线状态可能尚未恢复，报告卡优先采用本次查询结果。
const reportOffline = computed(() => effectiveOffline.value && !reportMissing.value && !review.value?.content)
const effectiveOfflineReason = computed(
  () => offlineReason.value || reachability.reason.value || '复盘服务连接中断，暂时无法同步。请稍后重试。',
)

const activeWfTask = computed(() => walkForwardTasks.value.find((t) => t.id === selectedWfTaskId.value) ?? null)
const activeStrategy = computed(() => activeWfTask.value?.strategy || metrics28.value?.strategy || '')
const activeTaskIdNum = computed<number | undefined>(() => {
  const n = Number(selectedWfTaskId.value)
  if (Number.isSafeInteger(n) && n > 0) return n
  return metrics28.value?.taskId ?? undefined
})

const institutionalSnapshot = computed(() =>
  buildInstitutionalSnapshot({
    rawReport: latestRawReport.value,
    report: latestReport.value,
    trustBar: latestTrustBar.value,
    metrics28: metrics28.value,
    perf: perf.value,
    shadow: shadowStats.value,
    scoreVsPnl: scoreVsPnl.value,
    overrideAlpha: overrideAlpha.value,
    tca: tcaReport.value,
    benchmark: benchmarkMetrics.value,
    regimeHistory: regimeHistory.value,
    navDays: navDays.value,
  }),
)

const brinsonAttribution = computed(() => {
  const fromReport = normalizeBackendBrinson(latestReport.value?.brinsonAttribution)
  if (fromReport) return fromReport
  const inputs = buildBrinsonInputsFromJournal(journalTrips.value)
  return computeBrinsonAttribution(inputs, {
    benchmarkTotalReturn: benchmarkMetrics.value?.benchmarkReturn ?? null,
  })
})

const postTradeWaterfall = computed(() =>
  buildPostTradeWaterfall({
    brinson: brinsonAttribution.value,
    trips: journalTrips.value,
    tca: tcaReport.value,
    overrideAlpha: overrideAlpha.value,
    benchmark: benchmarkMetrics.value,
  }),
)

const currentBenchmarkLabel = computed(() => benchmarkLabel(selectedBenchmark.value))
const latestCheck = computed(() => checks.value[0] ?? null)
const reportLabel = computed(() => ({ program: '程序版', ai: 'AI 日复盘', ai_week: 'AI 周报' })[reviewKind.value])
const missingReportLabel = computed(() => {
  const scope = reviewKind.value !== 'ai_week' ? reviewDate.value
    : missingWeekEnd.value ? `本周最后交易日 ${missingWeekEnd.value}` : `${reviewDate.value} 所在周`
  return `${scope} 暂无「${reportLabel.value}」存档`
})
// 降级存档中的 lessons 可能是逐日数据或缺失说明，不应作为操作建议。
const showLessons = computed(() => Boolean(review.value?.lessons.length && (reviewKind.value === 'program' || review.value.model?.trim())))
const reportLines = computed(() => (review.value?.content ?? '').split(/\r?\n/).filter((line) => line.trim()).map((line) => ({
  heading: /^#{1,6}\s+/.test(line),
  text: line.replace(/^(?:#{1,6}|>)\s+/, '').replace(/\*\*(.*?)\*\*/g, '$1')
    .replace(/market_sentiment/g, '市场情绪').replace(/limit_pool/g, '涨停池')
    .replace(/margin_detail/g, '两融明细').replace(/去 market_data 查 1d 数据/g, '请检查日线行情').replace(/market_data/g, '行情数据'),
})))
const dateMissing = computed(() => {
  if (dateLoading.value || (refreshing.value && !availableDates.value.length)) return '读取中'
  if (effectiveOffline.value) return ''
  return dateError.value ? '数据未取得' : '当日无存档'
})

/** 紧凑 4 标志机构准入门禁条（严守「没取到 ≠ 过闸」）。 */
interface AdmissionGateFlag {
  key: string
  label: string
  value: string
  tone: 'success' | 'warn' | 'danger' | 'neutral'
}

const admissionFlags = computed<AdmissionGateFlag[]>(() => {
  // 1. 20日 SIM 准入
  const topArena = arenaEntries.value[0] ?? null
  const simDone = topArena?.simAdmission.completedDays ?? null
  const simReq = topArena?.simAdmission.requiredDays ?? 20
  const simReady = topArena?.simAdmission.ready ?? false
  const simFlag: AdmissionGateFlag =
    simDone != null
      ? {
          key: 'sim',
          label: '20日 SIM 准入',
          value: simReady ? `通过 (${simDone}/${simReq}d)` : `${simDone}/${simReq}d`,
          tone: simReady ? 'success' : 'warn',
        }
      : { key: 'sim', label: '20日 SIM 准入', value: '—', tone: 'neutral' }

  // 2. OOS 样本外门禁
  const wf = walkForwardSummary.value
  const oosFlag: AdmissionGateFlag = wf
    ? wf.hasOosDecay
      ? { key: 'oos', label: '样本外 OOS', value: '样本外衰减', tone: 'danger' }
      : wf.sharpeEfficiencyRatio != null && wf.sharpeEfficiencyRatio >= 0.7
        ? { key: 'oos', label: '样本外 OOS', value: `稳健 ${ratioPct(wf.sharpeEfficiencyRatio, 0)}`, tone: 'success' }
        : { key: 'oos', label: '样本外 OOS', value: '观察中', tone: 'warn' }
    : { key: 'oos', label: '样本外 OOS', value: '—', tone: 'neutral' }

  // 3. 未来函数自检
  const lh = institutionalSnapshot.value.extra.lookaheadPass
  const lhFlag: AdmissionGateFlag =
    lh === true
      ? { key: 'lookahead', label: '未来函数自检', value: 'PASS', tone: 'success' }
      : lh === false
        ? { key: 'lookahead', label: '未来函数自检', value: 'FAIL', tone: 'danger' }
        : { key: 'lookahead', label: '未来函数自检', value: '—', tone: 'neutral' }

  // 4. CSCV / PBO 门禁
  const pboItem = institutionalSnapshot.value.metrics.find((m) => m.key === 'pbo')
  const pboVal = typeof pboItem?.value === 'number' ? pboItem.value : null
  const pboFlag: AdmissionGateFlag =
    pboVal != null
      ? {
          key: 'pbo',
          label: 'CSCV / PBO',
          value: ratioPct(pboVal, 1),
          tone: pboVal < 0.3 ? 'success' : pboVal < 0.5 ? 'warn' : 'danger',
        }
      : latestTrustBar.value?.pboVerified
        ? { key: 'pbo', label: 'CSCV / PBO', value: '已过闸', tone: 'success' }
        : { key: 'pbo', label: 'CSCV / PBO', value: '—', tone: 'neutral' }

  return [simFlag, oosFlag, lhFlag, pboFlag]
})

interface ThemeTag {
  name: string
  count: number
}

interface SealQuality {
  oneSeal: number | null
  reSeal: number | null
  morningSeal: number | null
}

function parseJsonSafe<T>(raw: string): T | null {
  if (!raw) return null
  try {
    return JSON.parse(raw) as T
  } catch {
    return null
  }
}

const topThemes = computed<ThemeTag[]>(() => {
  if (!frozen.value?.themeTreeJson) return []
  const parsed = parseJsonSafe<unknown>(frozen.value.themeTreeJson)
  if (!parsed) return []
  if (Array.isArray(parsed)) {
    return parsed
      .map((item) => {
        const r = item as Record<string, unknown>
        const name = String(r.reason ?? r.theme ?? r.name ?? r.sector ?? '').trim()
        const count = Number(
          r.count ?? r.size ?? (Array.isArray(r.stocks) ? r.stocks.length : Array.isArray(r.symbols) ? r.symbols.length : 0),
        )
        return { name, count: Number.isFinite(count) ? count : 0 }
      })
      .filter((t) => t.name && t.count > 0)
      .slice(0, 8)
  }
  if (typeof parsed === 'object') {
    return Object.entries(parsed as Record<string, unknown>)
      .map(([name, val]) => ({ name, count: Array.isArray(val) ? val.length : Number(val) || 0 }))
      .filter((t) => t.count > 0)
      .sort((a, b) => b.count - a.count)
      .slice(0, 8)
  }
  return []
})

const sealQuality = computed<SealQuality>(() => {
  const parsed = parseJsonSafe<Record<string, unknown>>(frozen.value?.sealQualityJson ?? '')
  if (!parsed) return { oneSeal: null, reSeal: null, morningSeal: null }
  const pickInt = (...keys: string[]): number | null => {
    for (const k of keys) {
      const n = Number(parsed[k])
      if (parsed[k] != null && Number.isFinite(n)) return n
    }
    return null
  }
  return {
    oneSeal: pickInt('never_broken', 'one_seal', 'oneSeal', 'solid', 'never_opened'),
    reSeal: pickInt('resealed', 're_seal', 'reSeal', 'rebound'),
    morningSeal: pickInt('early_seal', 'morning_seal', 'morningSeal', 'am_seal', 'early'),
  }
})

function sealRateFmt(v: number | null | undefined): string {
  if (v == null || !Number.isFinite(v)) return '—'
  return v > 1 ? ppText(v, 1) : ratioPct(v, 1)
}

function pctFmt(ratio: number | null | undefined): string {
  if (ratio == null || !Number.isFinite(ratio)) return '—'
  const val = ratio * 100
  return `${val > 0 ? '+' : ''}${val.toFixed(2)}%`
}

function selectBook(next: ReviewBook) {
  if (account.book === next) return
  account.book = next
}

function onSelectBenchmark(val: string | number) {
  selectedBenchmark.value = String(val) as BenchmarkCode
}

function onJournalLoaded(journal: Journal) {
  journalTrips.value = journal.trips
}

function onBenchmarkComputed(metrics: BenchmarkRelativeMetrics) {
  benchmarkMetrics.value = metrics
}

function onSelectTroughDate(date: string) {
  if (!date) return
  replayTargetDate.value = date
  activeSubTab.value = 'journal'
}

function buildExportPayload(): ReviewExportPayload {
  return {
    date: reviewDate.value,
    book: activeBook.value,
    windowDays: selectedWindow.value,
    benchmarkLabel: currentBenchmarkLabel.value,
    reportError: [reviewError.value, dateError.value].filter(Boolean).join(' · '),
    title: 'NovaTrader 复盘与绩效快照',
    frozen: frozen.value,
    premium: premium.value,
    review: review.value,
    institutional: institutionalSnapshot.value,
    arenaEntries: arenaEntries.value,
    overrideAlpha: overrideAlpha.value,
    whatIf: whatIfResult.value,
    walkForward: walkForwardSummary.value,
    brinson: brinsonAttribution.value,
    benchmark: benchmarkMetrics.value,
  }
}

function exportMarkdown() {
  downloadMarkdownSnapshot(buildExportPayload())
  toast.success('已导出复盘 Markdown 快照', `日期：${reviewDate.value}`)
}

const exportingPng = ref(false)
async function exportPng() {
  const payload = buildExportPayload()
  exportingPng.value = true
  try {
    const ok = await exportReviewPngSnapshot(payload)
    if (ok) toast.success('已生成复盘 PNG 快照', `日期：${payload.date}`)
    else toast.error('导出 PNG 失败', '当前环境无法生成图像')
  } catch (err) {
    toast.error('导出 PNG 失败', messageOf(err))
  } finally {
    exportingPng.value = false
  }
}

function archiveError(error: unknown, reason: string) {
  const status = (error as { status?: number } | null)?.status
  return status === 404 ? '' : status ? `HTTP ${status} · ${reason}` : reason
}

async function loadReport(day: string, kind: ReviewKind, force = false) {
  const seq = ++reportSeq
  reportLoading.value = true
  reviewError.value = ''
  reportMissing.value = false
  missingWeekEnd.value = ''
  review.value = null
  const res = await withOfflineSettlement(() => getProgramReview(day, kind), { fastFailIfOffline: !force })
  if (disposed || seq !== reportSeq) return
  reportLoading.value = false
  if (!res.ok) {
    reviewError.value = archiveError(res.error, res.reason)
    reportMissing.value = (res.error as { status?: number } | null)?.status === 404
    if (kind === 'ai_week' && reportMissing.value && res.error instanceof Error) {
      // 仅使用服务端实际对齐的交易日，节假日不能直接假定为周五。
      missingWeekEnd.value = res.error.message.match(/(\d{4}-\d{2}-\d{2})\s+没有 kind=ai_week/)?.[1] ?? ''
    }
  } else if (kind !== 'ai_week' && res.data.date !== day) reviewError.value = '返回的报告日期与复盘日不一致'
  else review.value = res.data
}

async function loadDateSlices(day: string, force = false, initial?: { prem: PremiumSummary | null; lad: LadderSummary | null }) {
  const seq = ++sliceSeq
  dateLoading.value = true
  dateError.value = ''
  frozen.value = null
  ladder.value = null
  premium.value = null
  const opts = { fastFailIfOffline: !force }
  const [frozRes, premRes, ladRes] = await Promise.all([
    withOfflineSettlement(() => getFrozenEmotion(day), opts),
    withOfflineSettlement(() => initial?.prem?.tradeDate === day
      ? Promise.resolve(initial.prem) : getLimitPremium(5, 16, { tradeDate: day }), opts),
    withOfflineSettlement(() => initial?.lad?.days[0]?.tradeDate === day
      ? Promise.resolve(initial.lad) : getLadder(5, { to: day }), opts),
  ])
  if (disposed || seq !== sliceSeq) return
  dateLoading.value = false
  const issues: string[] = []
  if (frozRes.ok) {
    if (frozRes.data.date === day) frozen.value = frozRes.data
    else issues.push('收盘定稿日期不一致')
  } else {
    const reason = archiveError(frozRes.error, frozRes.reason)
    if (reason) issues.push(`收盘定稿读取失败 · ${reason}`)
  }
  if (!premRes.ok) issues.push(`溢价读取失败 · ${premRes.reason}`)
  else {
    const data = premRes.data
    if (data.tradeDate !== day || (data.summary && data.summary.tradeDate !== day)) {
      issues.push('溢价日期与复盘日不一致，已隐藏')
    } else {
      premium.value = { ...data, rows: data.rows.filter((row) => row.tradeDate === day) }
    }
  }
  if (!ladRes.ok) issues.push(`晋级率读取失败 · ${ladRes.reason}`)
  else if (ladRes.data.days.some((entry) => entry.tradeDate > day)) issues.push('晋级率包含复盘日之后的数据，已隐藏')
  else ladder.value = ladRes.data
  dateError.value = issues.join(' · ')
}

async function loadWalkForwardTask(task: BacktestTask, force = false) {
  const seq = ++wfSeq
  selectedWfTaskId.value = task.id
  wfLoading.value = true
  const opts = { timeoutMs: 1400, fastFailIfOffline: !force }
  const rawRes = await withOfflineSettlement(
    () => request(`/api/backtest/tasks/${encodeURIComponent(task.id)}/report`),
    opts,
  )
  if (disposed || seq !== wfSeq) return
  wfLoading.value = false
  if (rawRes.ok) {
    walkForwardSummary.value = parseWalkForwardReport(rawRes.data, {
      taskId: task.id,
      taskName: task.name,
      strategy: task.strategy,
    })
  } else {
    walkForwardSummary.value = null
  }
}

async function onSelectWfTask(taskId: string) {
  const found = walkForwardTasks.value.find((t) => t.id === taskId)
  if (found) await loadWalkForwardTask(found, false)
}

/** 独立 extrasSeq 竞态守卫：book/window 切换与全量刷新互不覆盖乱序。 */
async function loadInstitutionalExtras(force = false) {
  const seq = ++extrasSeq
  const opts = { timeoutMs: 1200, fastFailIfOffline: !force }
  const book = activeBook.value
  const win = selectedWindow.value

  const [shadRes, regRes, navRes, scoreRes, m28Res, tasksRes] = await Promise.allSettled([
    withOfflineSettlement(() => fetchShadowStatsDedup(force), opts),
    withOfflineSettlement(() => fetchRegimeHistoryDedup(win, force), opts),
    withOfflineSettlement(() => fetchNavSeriesDedup(book, win, force), opts),
    withOfflineSettlement(() => fetchScoreVsPnlDedup(200, force), opts),
    withOfflineSettlement(() => fetchMetrics28(), opts),
    withOfflineSettlement(() => listTasks(), opts),
  ])
  if (disposed || seq !== extrasSeq) return

  if (shadRes.status === 'fulfilled' && shadRes.value.ok) shadowStats.value = shadRes.value.data
  if (regRes.status === 'fulfilled' && regRes.value.ok) regimeHistory.value = regRes.value.data.items
  if (navRes.status === 'fulfilled' && navRes.value.ok) navDays.value = navStats(navRes.value.data).days
  if (scoreRes.status === 'fulfilled' && scoreRes.value.ok) scoreVsPnl.value = scoreRes.value.data
  if (m28Res.status === 'fulfilled' && m28Res.value.ok) metrics28.value = m28Res.value.data

  if (tasksRes.status === 'fulfilled' && tasksRes.value.ok) {
    const allTasks = tasksRes.value.data
    const completed = allTasks.filter((t) => t.hasReport || t.status === 'done' || t.status === 'succeeded')
    const wfList = completed.filter((t) => t.kind.toLowerCase().includes('walk'))
    walkForwardTasks.value = wfList

    const primaryTask = completed.find((t) => t.kind === 'single') ?? completed[0] ?? null
    const wfTask = wfList.find((t) => t.id === selectedWfTaskId.value) ?? wfList[0] ?? null

    const followUps: Promise<unknown>[] = []
    if (primaryTask) {
      followUps.push(
        Promise.all([
          withOfflineSettlement(() => getReport(primaryTask.id), opts),
          withOfflineSettlement(() => getTask(primaryTask.id), opts),
          withOfflineSettlement(() => request(`/api/backtest/tasks/${encodeURIComponent(primaryTask.id)}/report`), opts),
        ]).then(([repRes, taskDetRes, rawRes]) => {
          if (disposed || seq !== extrasSeq) return
          if (repRes.ok) latestReport.value = repRes.data
          if (taskDetRes.ok) latestTrustBar.value = taskDetRes.data.trustBar
          if (rawRes.ok && rawRes.data && typeof rawRes.data === 'object') {
            latestRawReport.value = rawRes.data as RawRecord
          }
        }),
      )
    }
    if (wfTask) {
      followUps.push(loadWalkForwardTask(wfTask, force))
    } else {
      walkForwardSummary.value = null
      selectedWfTaskId.value = ''
    }
    if (followUps.length) {
      await Promise.allSettled(followUps)
    }
  }
}

async function loadAll(explicitDate?: string, force = false) {
  const seq = ++loadAllSeq
  const originalSlice = sliceSeq
  refreshing.value = true
  error.value = ''
  if (force) clearReviewDedupCache()
  const opts = { timeoutMs: 1200, fastFailIfOffline: !force }

  const extrasPromise = loadInstitutionalExtras(force)
  const primaryPromise = Promise.all([
    withOfflineSettlement(() => getLadder(5), opts),
    withOfflineSettlement(() => getLimitPremium(5, 16), opts),
    withOfflineSettlement(() => listPredictionChecks(10), opts),
    withOfflineSettlement(() => getStrategyPerformance(20), opts),
  ])

  const [primaryRes] = await Promise.allSettled([primaryPromise])
  if (disposed || seq !== loadAllSeq) return

  if (primaryRes.status === 'fulfilled') {
    const [ladRes, premRes, chkRes, perfRes] = primaryRes.value
    allChecks.value = chkRes.ok ? chkRes.data : []
    const dates = new Set(allChecks.value.map((c) => c.checkDate))
    if (ladRes.ok) for (const d of ladRes.data.days) dates.add(d.tradeDate)
    if (premRes.ok) {
      dates.add(premRes.data.tradeDate)
      for (const d of premRes.data.days) dates.add(d.tradeDate)
    }
    const choices = [...dates].filter(Boolean).sort().reverse().slice(0, 7)
    if (choices.length) availableDates.value = choices
    checksError.value = chkRes.ok ? '' : chkRes.reason
    perf.value = perfRes.ok ? perfRes.data : null

    const anyOnline = ladRes.ok || premRes.ok || chkRes.ok || perfRes.ok
    const allOffline = !anyOnline && ladRes.offline && premRes.offline && chkRes.offline && perfRes.offline
    if (allOffline) {
      offline.value = true
      // 底栏探活正常时，这四项查询也可能超时，不能据此判断整个网关离线。
      const timeout = [ladRes, premRes, chkRes, perfRes].some((r) => /超时|timeout/i.test(r.reason))
      offlineReason.value = `梯队、溢价、预测核对和策略表现${timeout ? '请求超时' : '未能加载'}，已有读数保留上次结果。请手动重试。`
      await Promise.allSettled([extrasPromise])
      if (!disposed && seq === loadAllSeq) refreshing.value = false
      return
    }
    if (anyOnline) {
      offline.value = false
      offlineReason.value = ''
    }
  }

  if (originalSlice === sliceSeq) {
    const targetDay = explicitDate ||
      (availableDates.value.includes(reviewDate.value) ? reviewDate.value : availableDates.value[0] || reviewDate.value)
    reviewDate.value = targetDay
    const [lad, prem] = primaryRes.status === 'fulfilled' ? primaryRes.value : []
    await Promise.allSettled([
      loadDateSlices(targetDay, force, { prem: prem?.data ?? null, lad: lad?.data ?? null }),
      loadReport(targetDay, reviewKind.value, force),
    ])
  }
  await extrasPromise
  if (!disposed && seq === loadAllSeq) refreshing.value = false
}

async function switchDate(day: string) {
  if (!day || day === reviewDate.value) return
  reviewDate.value = day
  await Promise.all([loadDateSlices(day, true), loadReport(day, reviewKind.value, true)])
}

async function switchKind(kind: ReviewKind) {
  if (reviewKind.value === kind) return
  reviewKind.value = kind
  await loadReport(reviewDate.value, kind, true)
}

async function triggerAIReview() {
  if (auth.isViewer() || genBusy.value) return
  genBusy.value = true
  error.value = ''
  try {
    const kind = reviewKind.value === 'ai_week' ? 'ai_week' : 'ai'
    const day = reviewDate.value
    const generated = await generateAIReview(day, kind)
    if (disposed) return
    // 生成要一两分钟，期间用户可能已切到别的日期：不能把旧日期的复盘贴上去。
    if (day === reviewDate.value) {
      reportSeq += 1
      review.value = generated
      reviewKind.value = kind
      reportLoading.value = false
      reportMissing.value = false
      reviewError.value = ''
    }
    toast.success('AI 复盘已生成', `日期：${day}`)
  } catch (err) {
    error.value = messageOf(err)
  } finally {
    genBusy.value = false
  }
}

watch(activeBook, () => {
  // 新账本的净值没读到之前先清空，否则 SIM 的曲线会挂在 LIVE 名下。
  navDays.value = []
})
watch([activeBook, selectedWindow], () => {
  benchmarkMetrics.value = null
  journalTrips.value = []
  arenaEntries.value = []
  overrideAlpha.value = null
  tcaReport.value = null
  navDays.value = []
  void loadInstitutionalExtras(false)
})
watch(selectedBenchmark, () => { benchmarkMetrics.value = null })
watch(reviewDate, (day) => { replayTargetDate.value = day })

onMounted(() => void loadAll())
onBeforeUnmount(() => {
  disposed = true
  loadAllSeq += 1
  extrasSeq += 1
  sliceSeq += 1
  wfSeq += 1
})
</script>

<template>
  <div class="rh-shell">
    <div v-if="error" class="rh-error">
      <NtErrorGuide :error="error" retry="重新加载" :retry-loading="loading" @retry="loadAll(reviewDate, true)" />
    </div>

    <!-- 1. 固定单行 nowrap 作用域工具栏（Book / NtSelect 基准 / 复盘日 / 窗口 / 导出 / 刷新） -->
    <header class="scope-bar" aria-label="复盘作用域与操作工具栏">
      <div class="scope-bar__left">
        <div class="nd-seg" role="group" aria-label="交易账本">
          <button type="button" class="nd-seg__btn nd-mono" :aria-pressed="activeBook === 'SIM'" @click="selectBook('SIM')">
            SIM
          </button>
          <button type="button" class="nd-seg__btn nd-mono" :aria-pressed="activeBook === 'LIVE'" @click="selectBook('LIVE')">
            LIVE
          </button>
        </div>

        <div class="scope-bm">
          <span class="scope-select__k">基准</span>
          <NtSelect
            :model-value="selectedBenchmark"
            :options="benchmarkSelectOptions"
            aria-label="选择对比基准指数"
            @update:model-value="onSelectBenchmark"
          />
        </div>

        <div class="scope-dates">
          <span class="scope-dates__k">复盘日</span>
          <div v-if="availableDates.length" class="nd-seg" role="group" aria-label="选择复盘日">
            <button
              v-for="d in availableDates"
              :key="d"
              type="button"
              class="nd-seg__btn nd-mono"
              :aria-pressed="reviewDate === d"
              @click="switchDate(d)"
            >
              {{ d.slice(5) }}
            </button>
          </div>
          <span v-else class="scope-dates__v nd-mono">{{ reviewDate }}</span>
        </div>

        <div class="nd-seg" role="group" aria-label="回看窗口">
          <button
            v-for="w in REVIEW_WINDOW_OPTIONS"
            :key="w"
            type="button"
            class="nd-seg__btn nd-mono"
            :aria-pressed="selectedWindow === w"
            @click="selectedWindow = w"
          >
            {{ w }}D
          </button>
        </div>
      </div>

      <div class="scope-bar__actions">
        <NtButton size="sm" variant="quiet" :disabled="loading" title="导出全部 28 项指标" @click="exportMarkdown">导出 MD</NtButton>
        <NtButton size="sm" variant="quiet" :disabled="loading" :loading="exportingPng" title="导出核心 10 项指标摘要" @click="exportPng">导出 PNG</NtButton>
        <button type="button" class="nd-link" @click="emit('open-panel', 'emotion-review')">完整复盘面板</button>
        <NtButton size="sm" :loading="loading" @click="loadAll(reviewDate, true)">
          {{ effectiveOffline ? '手动重试' : '刷新' }}
        </NtButton>
      </div>
    </header>

    <!-- 2. 唯一顶栏后端可达性收敛带 -->
    <div v-if="effectiveOffline" class="reach-banner" role="status" aria-live="polite" data-testid="review-unified-offline-banner">
      <div class="reach-banner__info">
        <NtBadge tone="warn">离线待同步</NtBadge>
        <span class="reach-banner__text nd-mono">{{ effectiveOfflineReason }}</span>
      </div>
    </div>
    <div v-else-if="dateError" class="card-inset-row" role="alert">{{ dateError }}</div>
    <span v-else-if="dateLoading" aria-live="polite">正在读取 {{ reviewDate }} 收盘定稿与溢价…</span>

    <!-- 3. 紧凑 4 标志机构准入门禁条 -->
    <div class="gate-strip" data-testid="review-admission-gates" aria-label="机构准入门禁总览">
      <div v-for="flag in admissionFlags" :key="flag.key" class="gate-item">
        <span class="gate-item__k">{{ flag.label }}</span>
        <NtBadge :tone="flag.tone">{{ flag.value }}</NtBadge>
      </div>
    </div>

    <!-- 4. 固定发丝线矩阵 28 项机构级指标带 -->
    <InstitutionalMetricsStrip
      :snapshot="institutionalSnapshot"
      :loading="loading"
      :offline="effectiveOffline"
      :show-regime-matrix="false"
    />

    <!-- 5. 3 渐进子页签（0ms 切换，重构 >4500px 瀑布墙为机构 Tear Sheet） -->
    <div class="rh-tabs" data-testid="review-subtabs">
      <NtTabs v-model="activeSubTab" :items="subTabItems" />
    </div>

    <!-- ── 页签 1：绩效与归因 ───────────────────────────────────────────── -->
    <div v-show="activeSubTab === 'perf'" class="rh-pane" data-testid="review-tab-perf">
      <!-- 顶部 5 卡盘后定稿与绩效 Bento（每卡至多 1 枚 --nt-text-0 焦点数字） -->
      <div class="top-bento" data-testid="review-top-bento">
        <!-- 卡片 A：收盘定稿 -->
        <section class="nt-terminal-card top-card" aria-label="收盘定稿">
          <header class="nt-card-head">
            <div class="nt-card-head__left">
              <h2 class="nt-card-head__title">收盘定稿</h2>
              <span class="nt-card-head__meta">{{ reviewDate }}</span>
              <NtBadge v-if="frozen?.partial" tone="warn">部分字段缺失</NtBadge>
              <NtBadge v-else-if="effectiveOffline && !frozen" tone="warn">离线待同步</NtBadge>
            </div>
            <div class="nt-card-head__actions">
              <NtHint text="收盘定稿严格遵循「没取到 ≠ 空」：离线或无存档日保留 4 槽固定结构并以 — 占位。" />
            </div>
          </header>

          <div class="top-card__body">
            <div class="kpi-4">
              <div class="kpi-slot">
                <span class="kpi-slot__k">涨停 / 跌停</span>
                <span class="kpi-slot__v nd-mono">
                  <template v-if="frozen && (frozen.upCount != null || frozen.downCount != null)">
                    <span :class="{ up: frozen.upCount != null }">{{ frozen.upCount ?? '—' }}</span>
                    <small>/</small>
                    <span :class="{ down: frozen.downCount != null }">{{ frozen.downCount ?? '—' }}</span>
                  </template>
                  <NtMissing v-else label="—" :reason="dateMissing" />
                </span>
              </div>
              <div class="kpi-slot kpi-slot--focal">
                <span class="kpi-slot__k">封板率</span>
                <span class="kpi-slot__v nd-mono">
                  <template v-if="frozen?.sealRate != null">{{ sealRateFmt(frozen.sealRate) }}</template>
                  <NtMissing v-else label="—" :reason="dateMissing" />
                </span>
                <span class="kpi-slot__s nd-mono">炸板 {{ frozen?.brokenCount ?? '—' }} 家</span>
              </div>
              <div class="kpi-slot">
                <span class="kpi-slot__k">空间最高板</span>
                <span class="kpi-slot__v nd-mono accent">
                  <template v-if="frozen?.maxHeight != null">{{ frozen.maxHeight }}<small>板</small></template>
                  <NtMissing v-else label="—" :reason="dateMissing" />
                </span>
              </div>
              <div class="kpi-slot">
                <span class="kpi-slot__k">一封 / 回封 / 早盘封</span>
                <span class="kpi-slot__v nd-mono">
                  <template v-if="sealQuality.oneSeal != null || sealQuality.reSeal != null || sealQuality.morningSeal != null">
                    {{ sealQuality.oneSeal ?? '—' }} / {{ sealQuality.reSeal ?? '—' }} / {{ sealQuality.morningSeal ?? '—' }}
                  </template>
                  <NtMissing v-else label="—" :reason="dateMissing" />
                </span>
              </div>
            </div>

            <div v-if="ladder?.total.length" class="promo">
              <div class="promo__head">
                <span class="promo__title">连板晋级率</span>
                <span class="promo__hint nd-mono">截至 {{ reviewDate }} · 近 {{ ladder.days.length }} 个交易日</span>
              </div>
              <div class="promo__grid">
                <div v-for="step in ladder.total" :key="step.fromHeight" class="promo__cell">
                  <span class="promo__k">{{ step.fromHeight }} → {{ step.fromHeight + 1 }} 板</span>
                  <strong class="nd-mono">{{ step.sample > 0 ? ratioPct(step.rate, 1) : '—' }}</strong>
                  <span class="nd-bar">
                    <i :style="{ width: `${step.sample > 0 ? Math.max(2, Math.round(step.rate * 100)) : 0}%` }" />
                  </span>
                  <span class="nd-mono promo__s">{{ step.succeeded }} / {{ step.sample }}</span>
                </div>
              </div>
            </div>

            <div v-if="topThemes.length" class="themes">
              <span class="themes__k">涨停题材</span>
              <span v-for="t in topThemes" :key="t.name" class="theme">
                {{ t.name }} <span class="nd-mono">{{ t.count }}</span>
              </span>
            </div>
          </div>
        </section>

        <!-- 卡片 B：昨日涨停，今天怎么走 -->
        <section class="nt-terminal-card top-card" aria-label="昨日涨停今日溢价">
          <header class="nt-card-head">
            <div class="nt-card-head__left">
              <h2 class="nt-card-head__title">昨日涨停，今天怎么走</h2>
              <span class="nt-card-head__meta nd-mono">{{ reviewDate }}</span>
              <NtBadge v-if="effectiveOffline && !premium" tone="warn">离线待同步</NtBadge>
            </div>
            <div class="nt-card-head__actions">
              <span v-if="premium?.summary" class="nt-card-head__meta">
                样本 {{ premium.summary.sample }} · 再板 <span :class="{ up: premium.summary.hasClose }">{{ premium.summary.hasClose ? premium.summary.limitAgain : '—' }}</span>
              </span>
            </div>
          </header>

          <div class="top-card__body">
            <div class="kpi-4">
              <div class="kpi-slot">
                <span class="kpi-slot__k">开盘溢价</span>
                <span class="kpi-slot__v nd-mono" :class="pnlClass(premium?.summary?.openAvg ?? null)">
                  <template v-if="premium?.summary?.openAvg != null">{{ pctFmt(premium.summary.openAvg) }}</template>
                  <NtMissing v-else label="—" :reason="dateMissing" />
                </span>
              </div>
              <div class="kpi-slot">
                <span class="kpi-slot__k">最高溢价</span>
                <span class="kpi-slot__v nd-mono" :class="pnlClass(premium?.summary?.highAvg ?? null)">
                  <template v-if="premium?.summary?.highAvg != null">{{ pctFmt(premium.summary.highAvg) }}</template>
                  <NtMissing v-else label="—" :reason="dateMissing" />
                </span>
              </div>
              <div class="kpi-slot kpi-slot--focal">
                <span class="kpi-slot__k">收盘溢价</span>
                <span
                  class="kpi-slot__v nd-mono"
                  :class="pnlClass(premium?.summary?.hasClose ? premium.summary.closeAvg : null)"
                >
                  <template v-if="premium?.summary?.hasClose">{{ pctFmt(premium.summary.closeAvg) }}</template>
                  <NtMissing v-else label="—" :reason="premium?.summary ? '尚未定稿' : dateMissing" />
                </span>
              </div>
              <div class="kpi-slot">
                <span class="kpi-slot__k">收盘红盘率</span>
                <span class="kpi-slot__v nd-mono">
                  <template v-if="premium?.summary?.hasClose">{{ ratioPct(premium.summary.closeWin, 1) }}</template>
                  <NtMissing v-else label="—" :reason="premium?.summary ? '尚未定稿' : dateMissing" />
                </span>
              </div>
            </div>

            <div v-if="premium?.rows.length" class="card-tbl-wrap">
              <table class="nd-tbl card-tbl">
                <thead>
                  <tr>
                    <th scope="col">标的</th>
                    <th scope="col" class="r">连板</th>
                    <th scope="col" class="r">开盘</th>
                    <th scope="col" class="r">最高</th>
                    <th scope="col" class="r">收盘</th>
                    <th scope="col">次日</th>
                  </tr>
                </thead>
                <tbody>
                  <tr
                    v-for="r in premium.rows.slice(0, 8)"
                    :key="r.symbol"
                    class="click-row"
                    tabindex="0"
                    title="到作战中枢快查盘口与风控试算"
                    @click="emit('inspect-symbol', r.symbol)"
                    @keydown.enter.prevent="emit('inspect-symbol', r.symbol)"
                  >
                    <td><SymbolName :code="r.symbol" mode="inline" :clickable="false" /></td>
                    <td class="r nd-mono">{{ r.consecutive }} 板</td>
                    <td class="r nd-mono" :class="pnlClass(r.open > 0 ? r.openPremium : null)">{{ pctFmt(r.open > 0 ? r.openPremium : null) }}</td>
                    <td class="r nd-mono" :class="pnlClass(r.hasClose ? r.highPremium : null)">
                      <template v-if="r.hasClose && premium.summary?.highAvg != null">{{ pctFmt(r.highPremium) }}</template>
                      <NtMissing v-else label="—" title="最高溢价尚未归档" />
                    </td>
                    <td class="r nd-mono" :class="pnlClass(r.hasClose ? r.closePremium : null)">
                      {{ r.hasClose ? pctFmt(r.closePremium) : '—' }}
                    </td>
                    <td>
                      <span class="nd-state" :class="r.hasClose && r.limitAgain ? 'nd-state--accent' : ''">
                        {{ !r.hasClose ? '待定稿' : r.limitAgain ? '再涨停' : '非板' }}
                      </span>
                    </td>
                  </tr>
                </tbody>
              </table>
            </div>
            <div v-else-if="!dateLoading" class="card-inset-row">
              <NtMissing label="—" :reason="effectiveOffline ? '离线待同步' : dateError && !premium ? '溢价未读取' : '当日无溢价明细存档'" />
            </div>
          </div>
        </section>

        <!-- 卡片 C：候选池对账 -->
        <section class="nt-terminal-card top-card" aria-label="明日验证对账">
          <header class="nt-card-head">
            <div class="nt-card-head__left">
              <h2 class="nt-card-head__title">候选池对账</h2>
              <span class="nt-card-head__meta">近 {{ checks.length }} 期</span>
              <NtBadge v-if="effectiveOffline && !checks.length" tone="warn">离线待同步</NtBadge>
            </div>
            <div class="nt-card-head__actions">
              <NtHint text="前一日收盘候选池在次日真实行情中的命中率、平均涨幅与再涨停验证留痕。" />
            </div>
          </header>

          <div class="top-card__body">
            <div class="kpi-4">
              <div class="kpi-slot">
                <span class="kpi-slot__k">最近候选</span>
                <span class="kpi-slot__v nd-mono">
                  <template v-if="latestCheck?.candidateCount != null">{{ latestCheck.candidateCount }}<small>只</small></template>
                  <NtMissing v-else label="—" :reason="effectiveOffline ? '离线待同步' : '当日无存档'" />
                </span>
              </div>
              <div class="kpi-slot kpi-slot--focal">
                <span class="kpi-slot__k">最新命中率</span>
                <span class="kpi-slot__v nd-mono">
                  <template v-if="latestCheck?.hitRate != null">{{ ratioPct(latestCheck.hitRate, 1) }}</template>
                  <NtMissing v-else label="—" :reason="effectiveOffline ? '离线待同步' : '当日无存档'" />
                </span>
              </div>
              <div class="kpi-slot">
                <span class="kpi-slot__k">最新平均涨幅</span>
                <span class="kpi-slot__v nd-mono" :class="pnlClass(latestCheck?.avgPct ?? null)">
                  <template v-if="latestCheck?.avgPct != null">{{ pctFmt(latestCheck.avgPct) }}</template>
                  <NtMissing v-else label="—" :reason="effectiveOffline ? '离线待同步' : '当日无存档'" />
                </span>
              </div>
              <div class="kpi-slot">
                <span class="kpi-slot__k">再涨停家数</span>
                <span class="kpi-slot__v nd-mono">
                  <template v-if="latestCheck?.relimitCount != null">{{ latestCheck.relimitCount }}<small>家</small></template>
                  <NtMissing v-else label="—" :reason="effectiveOffline ? '离线待同步' : '当日无存档'" />
                </span>
              </div>
            </div>

            <div v-if="checks.length" class="card-tbl-wrap">
              <table class="nd-tbl card-tbl">
                <thead>
                  <tr>
                    <th scope="col">信号日 → 验证日</th>
                    <th scope="col" class="r">候选</th>
                    <th scope="col" class="r">命中率</th>
                    <th scope="col" class="r">平均涨幅</th>
                    <th scope="col" class="r">再涨停</th>
                  </tr>
                </thead>
                <tbody>
                  <tr v-for="c in checks.slice(0, 6)" :key="`${c.signalDate}-${c.checkDate}`">
                    <td class="nd-mono">{{ c.signalDate }} → {{ c.checkDate }}</td>
                    <td class="r nd-mono">
                      {{ c.candidateCount != null ? c.candidateCount : c.missing.includes('briefing') ? '缺简报' : '—' }}
                    </td>
                    <td class="r nd-mono">{{ ratioPct(c.hitRate, 1) }}</td>
                    <td class="r nd-mono" :class="pnlClass(c.avgPct)">{{ pctFmt(c.avgPct) }}</td>
                    <td class="r nd-mono">{{ c.relimitCount ?? '—' }}</td>
                  </tr>
                </tbody>
              </table>
            </div>
            <div v-else class="card-inset-row">
              <NtMissing label="—" :reason="effectiveOffline ? '离线待同步' : '当日无存档'" />
              <span class="t3">{{ effectiveOffline ? '离线待同步，恢复连接后加载候选池次日验证对账' : checksError ? `次日验证没读到：${checksError}` : '暂无候选池次日验证存档' }}</span>
            </div>
          </div>
        </section>

        <!-- 卡片 D：策略绩效 -->
        <section class="nt-terminal-card top-card" aria-label="策略绩效">
          <header class="nt-card-head">
            <div class="nt-card-head__left">
              <h2 class="nt-card-head__title">策略绩效</h2>
              <span class="nt-card-head__meta">策略当前快照 · 近 20 笔已闭环</span>
              <NtBadge v-if="perf && perf.sample > 0 && perf.sample < 20" tone="warn">
                样本 {{ perf.sample }} 笔，不足 20
              </NtBadge>
              <NtBadge v-else-if="perf && perf.sample === 0 && !effectiveOffline" tone="warn">样本不足</NtBadge>
              <NtBadge v-else-if="effectiveOffline && !perf" tone="warn">离线待同步</NtBadge>
            </div>
            <div class="nt-card-head__actions">
              <button type="button" class="nd-link" @click="emit('open-panel', 'backtest')">回测与进化</button>
            </div>
          </header>

          <div class="top-card__body">
            <div class="kpi-4">
              <div class="kpi-slot">
                <span class="kpi-slot__k">样本</span>
                <span class="kpi-slot__v nd-mono">
                  <template v-if="perf && perf.sample > 0">{{ perf.sample }}<small>笔</small></template>
                  <NtMissing v-else label="—" :reason="effectiveOffline ? '离线待同步' : '样本不足'" />
                </span>
              </div>
              <div class="kpi-slot kpi-slot--focal">
                <span class="kpi-slot__k">胜率</span>
                <span class="kpi-slot__v nd-mono">
                  <template v-if="perf && perf.sample > 0">{{ ratioPct(perf.winRate, 1) }}</template>
                  <NtMissing v-else label="—" :reason="effectiveOffline ? '离线待同步' : '样本不足'" />
                </span>
              </div>
              <div class="kpi-slot">
                <span class="kpi-slot__k">盈亏比</span>
                <span class="kpi-slot__v nd-mono">
                  <template v-if="perf && perf.sample > 0">{{ perf.plRatio.toFixed(2) }}</template>
                  <NtMissing v-else label="—" :reason="effectiveOffline ? '离线待同步' : '样本不足'" />
                </span>
              </div>
              <div class="kpi-slot">
                <span class="kpi-slot__k">最大回撤</span>
                <span class="kpi-slot__v nd-mono down">
                  <template v-if="perf && perf.sample > 0">{{ ratioPct(perf.maxDrawdown, 2) }}</template>
                  <NtMissing v-else label="—" :reason="effectiveOffline ? '离线待同步' : '样本不足'" />
                </span>
              </div>
            </div>

            <div class="card-inset-row">
              <template v-if="perf && perf.sample > 0">
                <span class="t2">单笔均值收益</span>
                <strong class="nd-mono" :class="pnlClass(perf.avgReturn)">{{ pctFmt(perf.avgReturn) }}</strong>
                <span class="t3">· 对照基准 {{ currentBenchmarkLabel }}</span>
              </template>
              <template v-else>
                <NtMissing label="—" :reason="effectiveOffline ? '离线待同步' : '样本不足'" />
                <span class="t3">
                  {{
                    effectiveOffline
                      ? '离线待同步，策略闭环绩效恢复连接后自动计算'
                      : '已闭环交易样本不足（0 笔），平仓成交后自动计算胜率与盈亏比，绝不拿 0 顶替'
                  }}
                </span>
              </template>
            </div>
          </div>
        </section>

        <!-- 卡片 E：复盘报告 -->
        <section class="nt-terminal-card top-card top-card--wide" aria-label="复盘报告">
          <header class="nt-card-head">
            <div class="nt-card-head__left">
              <h2 class="nt-card-head__title" :class="{ 'nd-sec__title--ai': reviewKind !== 'program' }">
                <span v-if="reviewKind !== 'program'" aria-hidden="true">✦</span>复盘报告
              </h2>
              <span class="nt-card-head__meta nd-mono">{{ review?.date || reviewDate }}</span>
              <NtAiLabel v-if="reviewKind !== 'program' && review?.content && review.model" :model="review.model" />
              <NtBadge v-if="reportOffline" tone="warn">离线待同步</NtBadge>
            </div>
            <div class="nt-card-head__actions">
              <NtButton v-if="!auth.isViewer()" size="sm" :loading="genBusy" @click="triggerAIReview">生成 AI 复盘</NtButton>
            </div>
          </header>

          <div class="nt-card-subbar card-subbar">
            <div class="nd-seg" role="tablist" aria-label="复盘版本">
              <button
                type="button"
                role="tab"
                class="nd-seg__btn"
                :aria-selected="reviewKind === 'program'"
                @click="switchKind('program')"
              >
                程序版
              </button>
              <button
                type="button"
                role="tab"
                class="nd-seg__btn"
                :aria-selected="reviewKind === 'ai'"
                @click="switchKind('ai')"
              >
                AI 日复盘
              </button>
              <button
                type="button"
                role="tab"
                class="nd-seg__btn"
                :aria-selected="reviewKind === 'ai_week'"
                @click="switchKind('ai_week')"
              >
                AI 周报
              </button>
            </div>
          </div>

          <div class="top-card__body">
            <div v-if="reportLoading" class="card-inset-row" aria-live="polite">正在查询{{ reportLabel }}…</div>
            <div v-else-if="reviewError" class="card-inset-row" role="alert" data-testid="review-report-error">
              <span>{{ reportLabel }}查询失败 · {{ reviewError }}</span>
              <NtButton size="sm" variant="quiet" @click="loadReport(reviewDate, reviewKind, true)">重试查询</NtButton>
            </div>
            <div v-else-if="review?.content" class="review-split" :class="{ 'review-split--single': !showLessons }">
              <article class="review-pre" tabindex="0">
                <template v-for="(line, i) in reportLines" :key="i">
                  <h3 v-if="line.heading">{{ line.text }}</h3>
                  <p v-else>{{ line.text }}</p>
                </template>
              </article>
              <div v-if="showLessons" class="lessons">
                <span class="lessons__title">明日纪律</span>
                <ol class="lessons__list">
                  <li v-for="(l, i) in review.lessons" :key="i">
                    <span class="nd-mono">{{ String(i + 1).padStart(2, '0') }}</span>
                    <span>{{ l }}</span>
                  </li>
                </ol>
              </div>
            </div>
            <div v-else class="card-inset-row">
              <NtMissing label="—" :reason="reportOffline ? '离线待同步' : missingReportLabel" />
            </div>
          </div>
        </section>
      </div>

      <!-- 净值与策略绩效（含回撤谷底点击跳转回放） -->
      <ReviewPerformance
        :book="activeBook"
        :benchmark="selectedBenchmark"
        :window-days="selectedWindow"
        :suppress-offline-banner="true"
        @open-panel="(id) => emit('open-panel', id)"
        @benchmark-computed="onBenchmarkComputed"
        @select-trough-date="onSelectTroughDate"
      />

      <!-- 对称双栏：Brinson 行业归因与盘后瀑布 | 5 态 Regime 热力矩阵 -->
      <div class="bento-pair" data-testid="bento-pair-brinson-regime">
        <div class="bento-pair__col">
          <BrinsonAttributionCard
            :brinson="brinsonAttribution"
            :report-brinson="latestReport?.brinsonAttribution ?? null"
            :waterfall="postTradeWaterfall"
            :benchmark="benchmarkMetrics"
            :benchmark-label="currentBenchmarkLabel"
            :loading="loading"
            :offline="effectiveOffline"
          />
        </div>
        <div class="bento-pair__col bento-pair__col--right">
          <RegimeMatrixCard
            :cells="institutionalSnapshot.regimeMatrix"
            :offline="effectiveOffline"
            :loading="loading"
            :suppress-offline-banner="true"
          />
        </div>
      </div>

      <!-- 对称双栏：TCA & MFE/MAE 校准 | Override Alpha 四象限 -->
      <div class="bento-pair" data-testid="bento-pair-tca-hitl">
        <div class="bento-pair__col">
          <TcaCalibratorCard
            :strategy="activeStrategy"
            :task-id="activeTaskIdNum"
            :book="activeBook"
            :window-days="selectedWindow"
            :suppress-offline-banner="true"
            @loaded="(rep) => { tcaReport = rep }"
            @metrics28-updated="(m) => { metrics28 = m }"
          />
        </div>
        <div class="bento-pair__col bento-pair__col--right">
          <OverrideAlphaCard
            :book="activeBook"
            :window-days="selectedWindow"
            :suppress-offline-banner="true"
            @loaded="(rep) => { overrideAlpha = rep }"
          />
        </div>
      </div>
    </div>

    <!-- ── 页签 2：样本外与演化 ─────────────────────────────────────────── -->
    <div v-show="activeSubTab === 'oos'" class="rh-pane" data-testid="review-tab-oos">
      <div class="bento-pair" data-testid="bento-pair-wf-whatif">
        <div class="bento-pair__col">
          <WalkForwardCockpitCard
            :summary="walkForwardSummary"
            :monte-carlo="latestReport?.monteCarlo ?? null"
            :tasks="walkForwardTasks"
            :selected-task-id="selectedWfTaskId"
            :loading="wfLoading || loading"
            :offline="effectiveOffline"
            @select-task="onSelectWfTask"
            @open-panel="(id) => emit('open-panel', id)"
          />
        </div>
        <div class="bento-pair__col bento-pair__col--right">
          <WhatIfSandbox
            @inspect-symbol="(code) => emit('inspect-symbol', code)"
            @computed="(res) => { whatIfResult = res }"
          />
        </div>
      </div>

      <!-- 页签首次打开才请求；公开研究模式下接口关闭，不渲染 -->
      <FactorShadowCard v-if="shadowOpened && can('stock_signals')" />

      <LiveArenaBoard
        :book="activeBook"
        :window-days="selectedWindow"
        :suppress-offline-banner="true"
        @inspect-symbol="(code) => emit('inspect-symbol', code)"
        @loaded="(entries) => { arenaEntries = entries }"
      />
    </div>

    <!-- ── 页签 3：交易日志与回放 ───────────────────────────────────────── -->
    <div v-show="activeSubTab === 'journal'" class="rh-pane" data-testid="review-tab-journal">
      <ReviewJournal
        :book="activeBook"
        :window-days="selectedWindow"
        :suppress-offline-banner="true"
        @loaded="onJournalLoaded"
        @inspect-symbol="(code) => emit('inspect-symbol', code)"
      />
      <ReviewReplay
        :book="activeBook"
        :target-date="replayTargetDate || reviewDate"
        :frozen="frozen"
        :suppress-offline-banner="true"
        @inspect-symbol="(code) => emit('inspect-symbol', code)"
      />
    </div>
  </div>
</template>

<style scoped>
.rh-shell {
  display: grid;
  gap: 8px;
  min-width: 0;
}

.rh-error {
  min-width: 0;
}

/* ── 单行 nowrap 作用域工具栏 ──────────────────────────────────────────── */
.scope-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  min-height: 36px;
  height: 36px;
  padding: 0 12px;
  background: var(--nt-data-bg);
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-m);
  flex-wrap: nowrap;
  overflow-x: auto;
  scrollbar-width: none;
}

.scope-bar::-webkit-scrollbar {
  display: none;
}

.scope-bar__left {
  display: inline-flex;
  align-items: center;
  gap: 10px;
  min-width: 0;
  flex-wrap: nowrap;
  flex-shrink: 0;
}

.scope-bar__actions {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex-shrink: 0;
  white-space: nowrap;
}

.scope-bm {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  flex-shrink: 0;
}

.scope-bm :deep(select) {
  height: 24px;
  min-height: 24px;
  font-size: var(--nt-fs-micro);
}

.scope-select__k,
.scope-dates__k {
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
  white-space: nowrap;
}

.scope-dates {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  flex-shrink: 0;
}

.scope-dates__v {
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
  white-space: nowrap;
}

/* ── 唯一顶栏后端可达性条 ─────────────────────────────────────────────── */
.reach-banner {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 6px 12px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-inset, var(--nt-bg-0));
}

.reach-banner__info {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  flex-wrap: wrap;
}

.reach-banner__text {
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

/* ── 紧凑 4 标志机构准入门禁条 ─────────────────────────────────────────── */
.gate-strip {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 1px;
  background: var(--nt-border-1);
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-m);
  overflow: hidden;
}

@media (max-width: 820px) {
  .gate-strip {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}

.gate-item {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  min-height: 30px;
  padding: 4px 10px;
  background: var(--nt-bg-1);
}

.gate-item__k {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
  white-space: nowrap;
}

/* ── 3 渐进子页签栏 ────────────────────────────────────────────────────── */
.rh-tabs {
  background: var(--nt-bg-1);
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-m);
  padding: 0 8px;
}

.rh-tabs :deep(.nt-tabs) {
  border-bottom: 0;
}

.rh-pane {
  display: grid;
  gap: 10px;
  min-width: 0;
}

/* ── 顶部 5 卡盘后定稿 Bento ───────────────────────────────────────────── */
.top-bento {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 8px;
  align-items: stretch;
  min-width: 0;
}

@media (max-width: 1180px) {
  .top-bento {
    grid-template-columns: minmax(0, 1fr);
  }
}

.top-card {
  background: var(--nt-data-bg);
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-m);
}

.top-card--wide {
  grid-column: 1 / -1;
}

.card-subbar {
  display: flex;
  align-items: center;
  min-height: 28px;
  height: 28px;
  padding: 0 12px;
  border-bottom: 1px solid var(--nt-border-1);
  background: var(--nt-bg-0);
}

.top-card__body {
  display: grid;
  gap: 8px;
  padding: 10px 12px 12px;
  min-width: 0;
}

/* 1px 发丝线 4 槽 KPI 网格（替代盒套盒孤岛，每卡至多 1 枚 --nt-text-0） */
.kpi-4 {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 1px;
  background: var(--nt-border-1);
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  overflow: hidden;
  min-width: 0;
}

@media (max-width: 720px) {
  .kpi-4 {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}

.kpi-slot {
  display: grid;
  gap: 3px;
  padding: 8px 10px;
  background: var(--nt-data-inset, var(--nt-bg-0));
  min-width: 0;
}

.kpi-slot__k {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.kpi-slot__v {
  font-size: var(--nt-fs-title);
  line-height: 22px;
  font-weight: 600;
  color: var(--nt-text-1);
  white-space: nowrap;
}

/* 单卡唯一焦点大字走 --nt-text-0（≤24px） */
.kpi-slot--focal .kpi-slot__v {
  font-size: var(--nt-fs-num-lg);
  color: var(--nt-text-0);
}

.kpi-slot__v small {
  margin: 0 2px;
  font-family: var(--nt-font-sans);
  font-size: var(--nt-fs-micro);
  font-weight: 400;
  color: var(--nt-text-3);
}

.kpi-slot__s {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.card-tbl-wrap {
  overflow-x: auto;
  border-top: 1px solid var(--nt-border-1);
  margin: 0 -12px -12px;
}

.card-tbl th:first-child,
.card-tbl td:first-child {
  padding-left: 12px;
}

.card-tbl th:last-child,
.card-tbl td:last-child {
  padding-right: 12px;
}

.card-inset-row {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 8px 10px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-inset, var(--nt-bg-0));
  font-size: var(--nt-fs-caption);
  flex-wrap: wrap;
}

.promo {
  display: grid;
  gap: 8px;
  padding-top: 8px;
  border-top: 1px solid var(--nt-border-1);
}

.promo__head {
  display: flex;
  align-items: baseline;
  gap: 10px;
}

.promo__title {
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  color: var(--nt-text-2);
}

.promo__hint {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.promo__grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(108px, 1fr));
  gap: 10px;
}

.promo__cell {
  display: grid;
  gap: 4px;
  min-width: 0;
}

.promo__k {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.promo__cell strong {
  font-size: var(--nt-fs-title);
  line-height: 22px;
  font-weight: 500;
  color: var(--nt-text-1);
}

.promo__cell .nd-bar > i {
  background: var(--nt-up);
}

.promo__s {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.themes {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px;
  padding-top: 8px;
  border-top: 1px solid var(--nt-border-1);
}

.themes__k {
  margin-right: 4px;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.theme {
  display: inline-flex;
  align-items: baseline;
  gap: 6px;
  height: 22px;
  padding: 0 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-inset, var(--nt-bg-0));
  font-size: var(--nt-fs-caption);
  line-height: 20px;
  color: var(--nt-text-1);
}

.theme .nd-mono {
  color: var(--nt-text-3);
}

.review-split {
  display: grid;
  grid-template-columns: minmax(0, 1.5fr) minmax(0, 1fr);
  gap: 12px;
  align-items: start;
}

.review-split--single {
  grid-template-columns: minmax(0, 1fr);
}

@media (max-width: 960px) {
  .review-split {
    grid-template-columns: minmax(0, 1fr);
  }
}

.review-pre {
  margin: 0;
  max-height: 320px;
  overflow: auto;
  padding: 10px 14px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-inset, var(--nt-bg-0));
  font-family: var(--nt-font-mono);
  font-size: var(--nt-fs-caption);
  line-height: 20px;
  color: var(--nt-text-1);
  white-space: pre-wrap;
  word-break: break-word;
}

.review-pre h3,
.review-pre p {
  margin: 0;
  max-width: 72ch;
}

.review-pre h3 {
  font: 600 var(--nt-fs-body) / 1.35 var(--nt-font-sans);
  margin-bottom: 4px;
}

.review-pre h3:not(:first-child) {
  margin-top: 12px;
}

.kpi-slot__v :deep(.nt-missing-inline) {
  display: block;
  overflow: hidden;
  text-overflow: ellipsis;
}

.lessons {
  padding: 10px 12px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-inset, var(--nt-bg-0));
}

.lessons__title {
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  color: var(--nt-text-2);
}

.lessons__list {
  margin: 8px 0 0;
  padding: 0;
  list-style: none;
  display: grid;
  gap: 6px;
}

.lessons__list li {
  display: grid;
  grid-template-columns: 22px minmax(0, 1fr);
  gap: 8px;
  font-size: var(--nt-fs-body);
  line-height: 20px;
  color: var(--nt-text-1);
}

.lessons__list .nd-mono {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

/* ── 对称双栏 Bento 对 ─────────────────────────────────────────────────── */
.bento-pair {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-m);
  overflow: hidden;
  min-width: 0;
  background: var(--nt-bg-1);
}

.bento-pair__col {
  min-width: 0;
}

.bento-pair__col > :deep(*) {
  border-top: 0;
}

.bento-pair__col--right {
  border-left: 1px solid var(--nt-border-1);
}

@media (max-width: 1279px) {
  .bento-pair {
    grid-template-columns: minmax(0, 1fr);
  }

  .bento-pair__col--right {
    border-left: 0;
    border-top: 1px solid var(--nt-border-1);
  }
}

.up {
  color: var(--nt-up);
}

.down {
  color: var(--nt-down);
}

.accent {
  color: var(--nt-accent);
}

.t2 {
  color: var(--nt-text-2);
}

.t3 {
  color: var(--nt-text-3);
}
</style>
