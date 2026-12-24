<script setup lang="ts">
/**
 * ⑤ 复盘与绩效（2C-Hub-Review 机构级盘后归因与复盘工作站）：
 * - 顶带 40px 作用域工具栏：Book (SIM/LIVE) + 基准 (000300/000905/000852/399006) + 复盘日 + 窗口 (20D/60D/90D) + 导出 MD/PNG + 刷新；
 * - 单一顶栏后端可达性收敛带（useBackendReachability），彻底消除子卡重复离线框堆叠；
 * - 上半区全部统一为曜石 .nt-terminal-card Bento 卡片（36px 标题栏 + 4 槽固定 KPI 骨架 + NtMissing，严守「没取到 ≠ 空 / 0」）；
 * - 完整接入后端 fetchMetrics28()、listTasks()/getReport()/getTask()（Walk-Forward + 28 项深水指标 + 信任条）、
 *   WalkForwardCockpitCard + BrinsonAttributionCard 对称双栏、LiveArena、Override Alpha、What-If、TCA、Regime；
 * - 底部横贯 ReviewPerformance / ReviewJournal / ReviewReplay，全链路响应 SIM/LIVE 账本主权与请求去重。
 */
import { computed, onMounted, ref, watch } from 'vue'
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
  parseWalkForwardReport,
  type BenchmarkRelativeMetrics,
  type ReviewExportPayload,
  type WalkForwardSummary,
} from '@/workspace/cockpit/review/review-metrics'
import NtBadge from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtErrorGuide from '@/ui/NtErrorGuide.vue'
import NtHint from '@/ui/NtHint.vue'
import NtMissing from '@/ui/NtMissing.vue'
import { useToast } from '@/ui/useToast'
import { useAccountStore } from '@/stores/account'
import { useAuthStore } from '@/stores/auth'
import { useBackendReachability, withOfflineSettlement } from '@/utils/offline-guard'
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

const loading = ref(false)
const offline = ref(false)
const offlineReason = ref('')
const genBusy = ref(false)
const error = ref('')
const reviewDate = ref(formatDate(new Date()))
const reviewKind = ref<ReviewKind>('program')

const frozen = ref<FrozenEmotion | null>(null)
const review = ref<ProgramReview | null>(null)
const ladder = ref<LadderSummary | null>(null)
const premium = ref<PremiumSummary | null>(null)
const checks = ref<PredictionCheck[]>([])
const perf = ref<StrategyPerformance | null>(null)

// 机构级观测与归因数据源（各路独立降级，与子组件共享去重缓存）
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
let sliceSeq = 0
let wfSeq = 0

const effectiveOffline = computed(() => offline.value || reachability.isOffline.value)
const effectiveOfflineReason = computed(
  () => offlineReason.value || reachability.reason.value || '后端 admin 未连接，复盘指标均以 — 占位，绝不拿 0 顶替',
)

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

const availableDates = computed<string[]>(() => {
  const set = new Set<string>()
  if (premium.value?.tradeDate) set.add(premium.value.tradeDate)
  for (const d of premium.value?.days ?? []) if (d.tradeDate) set.add(d.tradeDate)
  for (const d of ladder.value?.days ?? []) if (d.tradeDate) set.add(d.tradeDate)
  for (const c of checks.value) if (c.checkDate) set.add(c.checkDate)
  return [...set].sort().reverse().slice(0, 7)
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

function onJournalLoaded(journal: Journal) {
  journalTrips.value = journal.trips
}

function onBenchmarkComputed(metrics: BenchmarkRelativeMetrics) {
  benchmarkMetrics.value = metrics
}

function buildExportPayload(): ReviewExportPayload {
  return {
    date: reviewDate.value,
    book: activeBook.value,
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

function exportPng() {
  const ok = exportReviewPngSnapshot(buildExportPayload())
  if (ok) toast.success('已导出复盘 PNG 快照', `日期：${reviewDate.value}`)
  else toast.error('导出 PNG 失败', '当前环境不支持 Canvas 图像导出')
}

async function loadDateSlices(day: string, kind: ReviewKind = reviewKind.value, force = false): Promise<number> {
  const seq = ++sliceSeq
  const opts = { timeoutMs: 1200, fastFailIfOffline: !force }
  const [frozRes, revRes] = await Promise.all([
    withOfflineSettlement(() => getFrozenEmotion(day), opts),
    withOfflineSettlement(() => getProgramReview(day, kind), opts),
  ])
  if (seq !== sliceSeq) return seq
  frozen.value = frozRes.ok ? frozRes.data : null
  review.value = revRes.ok ? revRes.data : null
  if (frozRes.ok || revRes.ok) {
    offline.value = false
    offlineReason.value = ''
  } else if (frozRes.offline && revRes.offline) {
    offline.value = true
    offlineReason.value = frozRes.reason || revRes.reason
  }
  return seq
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
  if (seq !== wfSeq) return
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

async function loadInstitutionalExtras(seq: number, force = false) {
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
  if (seq !== loadAllSeq) return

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

    const primaryTask =
      completed.find((t) => t.kind === 'single') ?? completed[0] ?? null
    const wfTask = wfList[0] ?? null

    const followUps: Promise<unknown>[] = []
    if (primaryTask) {
      followUps.push(
        Promise.all([
          withOfflineSettlement(() => getReport(primaryTask.id), opts),
          withOfflineSettlement(() => getTask(primaryTask.id), opts),
          withOfflineSettlement(() => request(`/api/backtest/tasks/${encodeURIComponent(primaryTask.id)}/report`), opts),
        ]).then(([repRes, taskDetRes, rawRes]) => {
          if (seq !== loadAllSeq) return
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
  loading.value = true
  error.value = ''
  if (force) clearReviewDedupCache()
  const opts = { timeoutMs: 1200, fastFailIfOffline: !force }

  const extrasPromise = loadInstitutionalExtras(seq, force)
  const primaryPromise = Promise.all([
    withOfflineSettlement(() => getLadder(5), opts),
    withOfflineSettlement(() => getLimitPremium(5, 16), opts),
    withOfflineSettlement(() => listPredictionChecks(10), opts),
    withOfflineSettlement(() => getStrategyPerformance(20), opts),
  ])

  const [primaryRes] = await Promise.allSettled([primaryPromise])
  if (seq !== loadAllSeq) return

  if (primaryRes.status === 'fulfilled') {
    const [ladRes, premRes, chkRes, perfRes] = primaryRes.value
    if (ladRes.ok) ladder.value = ladRes.data
    if (premRes.ok) premium.value = premRes.data
    if (chkRes.ok) checks.value = chkRes.data
    if (perfRes.ok) perf.value = perfRes.data

    const anyOnline = ladRes.ok || premRes.ok || chkRes.ok || perfRes.ok
    const allOffline = !anyOnline && ladRes.offline && premRes.offline && chkRes.offline && perfRes.offline
    if (allOffline) {
      offline.value = true
      offlineReason.value = ladRes.reason || premRes.reason
      await Promise.allSettled([extrasPromise])
      if (seq === loadAllSeq) loading.value = false
      return
    }
    if (anyOnline) {
      offline.value = false
      offlineReason.value = ''
    }
  }

  // 非交易日（如周末）自动定位到最近一个有行情/复盘定稿的交易日，避免首屏落空 404。
  const targetDay =
    explicitDate ||
    (availableDates.value.includes(reviewDate.value) ? reviewDate.value : availableDates.value[0] || reviewDate.value)
  reviewDate.value = targetDay

  await Promise.allSettled([loadDateSlices(targetDay, reviewKind.value, force), extrasPromise])
  if (seq === loadAllSeq) loading.value = false
}

async function switchDate(day: string) {
  if (!day || day === reviewDate.value) return
  reviewDate.value = day
  loading.value = true
  const expectedSeq = await loadDateSlices(day, reviewKind.value, false)
  if (expectedSeq === sliceSeq) loading.value = false
}

async function switchKind(kind: ReviewKind) {
  if (reviewKind.value === kind) return
  reviewKind.value = kind
  const seq = ++sliceSeq
  loading.value = true
  const settled = await withOfflineSettlement(() => getProgramReview(reviewDate.value, kind), {
    timeoutMs: 1200,
  })
  if (seq !== sliceSeq) return
  review.value = settled.ok ? settled.data : null
  if (settled.offline) {
    offline.value = true
    offlineReason.value = settled.reason
  }
  loading.value = false
}

async function triggerAIReview() {
  if (auth.isViewer() || genBusy.value) return
  genBusy.value = true
  error.value = ''
  try {
    const kind = reviewKind.value === 'ai_week' ? 'ai_week' : 'ai'
    review.value = await generateAIReview(reviewDate.value, kind)
    reviewKind.value = kind
    toast.success('AI 复盘已生成', `日期：${reviewDate.value}`)
  } catch (err) {
    error.value = messageOf(err)
  } finally {
    genBusy.value = false
  }
}

// 响应账本（SIM/LIVE）与观察窗口切换，自动刷新净值与体制对齐数据
watch([activeBook, selectedWindow], () => {
  const seq = loadAllSeq
  void loadInstitutionalExtras(seq, false)
})

onMounted(() => void loadAll())
</script>

<template>
  <div class="rh-shell">
    <div v-if="error" class="rh-error">
      <NtErrorGuide :error="error" retry="重新加载" :retry-loading="loading" @retry="loadAll(reviewDate, true)" />
    </div>

    <!-- 1. 40px 统一机构作用域工具栏（Book / 基准 / 复盘日 / 窗口 / 导出 / 刷新） -->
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

        <label class="scope-select">
          <span class="scope-select__k">基准</span>
          <select v-model="selectedBenchmark" class="scope-select__ctrl nd-mono" aria-label="选择对比基准指数">
            <option v-for="bm in BENCHMARK_OPTIONS" :key="bm.code" :value="bm.code">
              {{ bm.short }} {{ bm.label }}
            </option>
          </select>
        </label>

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
        <NtButton size="sm" variant="quiet" title="一键导出 Markdown 复盘快照" @click="exportMarkdown">导出 MD</NtButton>
        <NtButton size="sm" variant="quiet" title="一键导出曜石 PNG 复盘快照" @click="exportPng">导出 PNG</NtButton>
        <button type="button" class="nd-link" @click="emit('open-panel', 'emotion-review')">完整复盘面板</button>
        <NtButton size="sm" :loading="loading" @click="loadAll(reviewDate, true)">
          {{ effectiveOffline ? '手动重试' : '刷新' }}
        </NtButton>
      </div>
    </header>

    <!-- 2. 唯一顶栏后端可达性收敛带（彻底取代子卡 9 处堆叠离线框） -->
    <div v-if="effectiveOffline" class="reach-banner" role="status" data-testid="review-unified-offline-banner">
      <div class="reach-banner__info">
        <NtBadge tone="warn">离线待同步</NtBadge>
        <span class="reach-banner__text nd-mono">{{ effectiveOfflineReason }}</span>
      </div>
      <NtButton size="sm" variant="quiet" :loading="loading" @click="loadAll(reviewDate, true)">手动重试</NtButton>
    </div>

    <!-- 3. 上半区统一曜石 Bento 卡片（2 列对称网格，彻底消灭裸文本 .nd-blank） -->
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
            <NtHint text="收盘定稿严格遵循「没取到 ≠ 空」：离线或无存档日保留 4 槽固定结构并以 — 占位，绝不混写空态文案。" />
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
                <NtMissing v-else label="—" :reason="effectiveOffline ? '离线待同步' : '当日无存档'" />
              </span>
            </div>
            <div class="kpi-slot">
              <span class="kpi-slot__k">封板率</span>
              <span class="kpi-slot__v nd-mono">
                <template v-if="frozen?.sealRate != null">{{ sealRateFmt(frozen.sealRate) }}</template>
                <NtMissing v-else label="—" :reason="effectiveOffline ? '离线待同步' : '当日无存档'" />
              </span>
              <span class="kpi-slot__s nd-mono">炸板 {{ frozen?.brokenCount ?? '—' }} 家</span>
            </div>
            <div class="kpi-slot">
              <span class="kpi-slot__k">空间最高板</span>
              <span class="kpi-slot__v nd-mono accent">
                <template v-if="frozen?.maxHeight != null">{{ frozen.maxHeight }}<small>板</small></template>
                <NtMissing v-else label="—" :reason="effectiveOffline ? '离线待同步' : '当日无存档'" />
              </span>
            </div>
            <div class="kpi-slot">
              <span class="kpi-slot__k">一封 / 回封 / 早盘封</span>
              <span class="kpi-slot__v nd-mono">
                <template v-if="sealQuality.oneSeal != null || sealQuality.reSeal != null || sealQuality.morningSeal != null">
                  {{ sealQuality.oneSeal ?? '—' }} / {{ sealQuality.reSeal ?? '—' }} / {{ sealQuality.morningSeal ?? '—' }}
                </template>
                <NtMissing v-else label="—" :reason="effectiveOffline ? '离线待同步' : '当日无存档'" />
              </span>
            </div>
          </div>

          <div v-if="ladder?.total.length" class="promo">
            <div class="promo__head">
              <span class="promo__title">连板晋级率</span>
              <span class="promo__hint">近 5 个交易日</span>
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
            <span class="nt-card-head__meta">{{ premium?.tradeDate || '—' }}</span>
            <NtBadge v-if="effectiveOffline && !premium" tone="warn">离线待同步</NtBadge>
          </div>
          <div class="nt-card-head__actions">
            <span v-if="premium?.summary" class="nt-card-head__meta">
              样本 {{ premium.summary.sample }} · 再板 <span class="up">{{ premium.summary.limitAgain }}</span>
            </span>
          </div>
        </header>

        <div class="top-card__body">
          <div class="kpi-4">
            <div class="kpi-slot">
              <span class="kpi-slot__k">开盘溢价</span>
              <span class="kpi-slot__v nd-mono" :class="pnlClass(premium?.summary?.openAvg ?? null)">
                <template v-if="premium?.summary?.openAvg != null">{{ pctFmt(premium.summary.openAvg) }}</template>
                <NtMissing v-else label="—" :reason="effectiveOffline ? '离线待同步' : '当日无存档'" />
              </span>
            </div>
            <div class="kpi-slot">
              <span class="kpi-slot__k">最高溢价</span>
              <span class="kpi-slot__v nd-mono" :class="pnlClass(premium?.summary?.highAvg ?? null)">
                <template v-if="premium?.summary?.highAvg != null">{{ pctFmt(premium.summary.highAvg) }}</template>
                <NtMissing v-else label="—" :reason="effectiveOffline ? '离线待同步' : '当日无存档'" />
              </span>
            </div>
            <div class="kpi-slot">
              <span class="kpi-slot__k">收盘溢价</span>
              <span
                class="kpi-slot__v nd-mono"
                :class="pnlClass(premium?.summary?.hasClose ? premium.summary.closeAvg : null)"
              >
                <template v-if="premium?.summary?.hasClose">{{ pctFmt(premium.summary.closeAvg) }}</template>
                <NtMissing v-else label="—" :reason="effectiveOffline ? '离线待同步' : '尚未收盘或无存档'" />
              </span>
            </div>
            <div class="kpi-slot">
              <span class="kpi-slot__k">收盘红盘率</span>
              <span class="kpi-slot__v nd-mono">
                <template v-if="premium?.summary?.hasClose">{{ ratioPct(premium.summary.closeWin, 1) }}</template>
                <NtMissing v-else label="—" :reason="effectiveOffline ? '离线待同步' : '尚未收盘或无存档'" />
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
                  <td class="r nd-mono" :class="pnlClass(r.openPremium)">{{ pctFmt(r.openPremium) }}</td>
                  <td class="r nd-mono" :class="pnlClass(r.highPremium)">{{ pctFmt(r.highPremium) }}</td>
                  <td class="r nd-mono" :class="pnlClass(r.hasClose ? r.closePremium : null)">
                    {{ r.hasClose ? pctFmt(r.closePremium) : '—' }}
                  </td>
                  <td>
                    <span class="nd-state" :class="r.limitAgain ? 'nd-state--accent' : ''">
                      {{ r.limitAgain ? '再涨停' : '非板' }}
                    </span>
                  </td>
                </tr>
              </tbody>
            </table>
          </div>
          <div v-else class="card-inset-row">
            <NtMissing label="—" :reason="effectiveOffline ? '离线待同步' : '当日无存档'" />
            <span class="t3">{{ effectiveOffline ? '离线待同步，昨涨停溢价明细恢复后自动填充' : '当日无昨日涨停溢价明细存档' }}</span>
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
            <div class="kpi-slot">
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
                    {{ c.candidateCount != null ? c.candidateCount : c.missing.length ? `缺${c.missing.join('/')}` : '—' }}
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
            <span class="t3">{{ effectiveOffline ? '离线待同步，恢复连接后加载候选池次日验证对账' : '暂无候选池次日验证存档' }}</span>
          </div>
        </div>
      </section>

      <!-- 卡片 D：策略绩效 -->
      <section class="nt-terminal-card top-card" aria-label="策略绩效">
        <header class="nt-card-head">
          <div class="nt-card-head__left">
            <h2 class="nt-card-head__title">策略绩效</h2>
            <span class="nt-card-head__meta">{{ activeBook }} · 近 20 笔已闭环</span>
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
            <div class="kpi-slot">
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

      <!-- 卡片 E：复盘报告（全宽曜石 Bento 卡片） -->
      <section class="nt-terminal-card top-card top-card--wide" aria-label="复盘报告">
        <header class="nt-card-head">
          <div class="nt-card-head__left">
            <h2 class="nt-card-head__title" :class="{ 'nd-sec__title--ai': reviewKind !== 'program' }">
              <span v-if="reviewKind !== 'program'" aria-hidden="true">✦</span>复盘报告
            </h2>
            <span class="nt-card-head__meta">{{ reviewDate }}</span>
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
            <NtBadge v-if="effectiveOffline && !review?.content" tone="warn">离线待同步</NtBadge>
          </div>
          <div class="nt-card-head__actions">
            <NtButton v-if="!auth.isViewer()" size="sm" :loading="genBusy" @click="triggerAIReview">生成 AI 复盘</NtButton>
          </div>
        </header>

        <div class="top-card__body">
          <div v-if="review?.content" class="review-split" :class="{ 'review-split--single': !review.lessons.length }">
            <pre class="review-pre">{{ review.content }}</pre>
            <div v-if="review.lessons.length" class="lessons">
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
            <NtMissing label="—" :reason="effectiveOffline ? '离线待同步' : '当日无存档'" />
            <span class="t3">
              {{
                effectiveOffline
                  ? '离线待同步，复盘报告待后端连接恢复后读取'
                  : `${reviewDate} 暂无「${reviewKind === 'program' ? '程序版' : reviewKind === 'ai' ? 'AI 日复盘' : 'AI 周报'}」存档`
              }}
            </span>
          </div>
        </div>
      </section>
    </div>

    <!-- 4. 机构级深度归因工作站带 -->
    <div class="nd-deck review-pro-band">
      <InstitutionalMetricsStrip
        :snapshot="institutionalSnapshot"
        :loading="loading"
        :offline="effectiveOffline"
        :show-regime-matrix="false"
      />

      <LiveArenaBoard
        :suppress-offline-banner="true"
        @inspect-symbol="(code) => emit('inspect-symbol', code)"
        @loaded="(entries) => { arenaEntries = entries }"
      />

      <!-- 新增对称双栏 Bento 对 0：Walk-Forward 样本外验证 | Brinson-Fachler 行业归因与盘后瀑布 -->
      <div class="bento-pair" data-testid="bento-pair-wf-brinson">
        <div class="bento-pair__col">
          <WalkForwardCockpitCard
            :summary="walkForwardSummary"
            :tasks="walkForwardTasks"
            :selected-task-id="selectedWfTaskId"
            :loading="wfLoading || loading"
            :offline="effectiveOffline"
            @select-task="onSelectWfTask"
            @open-panel="(id) => emit('open-panel', id)"
          />
        </div>
        <div class="bento-pair__col bento-pair__col--right">
          <BrinsonAttributionCard
            :brinson="brinsonAttribution"
            :waterfall="postTradeWaterfall"
            :benchmark="benchmarkMetrics"
            :benchmark-label="currentBenchmarkLabel"
            :loading="loading"
            :offline="effectiveOffline"
          />
        </div>
      </div>

      <!-- 对称双栏 Bento 对 1：Override Alpha 四象限 | What-If 压力沙盘 -->
      <div class="bento-pair" data-testid="bento-pair-hitl">
        <div class="bento-pair__col">
          <OverrideAlphaCard
            :suppress-offline-banner="true"
            @loaded="(rep) => { overrideAlpha = rep }"
          />
        </div>
        <div class="bento-pair__col bento-pair__col--right">
          <WhatIfSandbox
            @inspect-symbol="(code) => emit('inspect-symbol', code)"
            @computed="(res) => { whatIfResult = res }"
          />
        </div>
      </div>

      <!-- 对称双栏 Bento 对 2：TCA & MFE/MAE 校准 | 5 态 Regime 热力矩阵 -->
      <div class="bento-pair" data-testid="bento-pair-tca-regime">
        <div class="bento-pair__col">
          <TcaCalibratorCard
            :suppress-offline-banner="true"
            @loaded="(rep) => { tcaReport = rep }"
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

      <!-- 5. 底部横贯：账户净值与基准归因 / 交易日志 / 盘中回放 -->
      <div class="perf-band">
        <ReviewPerformance
          :benchmark="selectedBenchmark"
          :window-days="selectedWindow"
          :suppress-offline-banner="true"
          @open-panel="(id) => emit('open-panel', id)"
          @benchmark-computed="onBenchmarkComputed"
        />
        <ReviewJournal
          :window-days="selectedWindow"
          :suppress-offline-banner="true"
          @loaded="onJournalLoaded"
        />
        <ReviewReplay
          :suppress-offline-banner="true"
          @inspect-symbol="(code) => emit('inspect-symbol', code)"
        />
      </div>
    </div>
  </div>
</template>

<style scoped>
.rh-shell {
  display: grid;
  gap: 10px;
  min-width: 0;
}

.rh-error {
  min-width: 0;
}

/* ── 40px 统一作用域工具栏 ─────────────────────────────────────────────── */
.scope-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px 12px;
  min-height: 40px;
  padding: 4px 12px;
  background: var(--nt-data-bg);
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-m);
  flex-wrap: wrap;
}

.scope-bar__left {
  display: inline-flex;
  align-items: center;
  gap: 10px;
  min-width: 0;
  flex-wrap: wrap;
}

.scope-bar__actions {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex-shrink: 0;
  white-space: nowrap;
}

.scope-select {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}

.scope-select__k,
.scope-dates__k {
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
  white-space: nowrap;
}

.scope-select__ctrl {
  height: 26px;
  padding: 0 8px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-0);
  color: var(--nt-text-1);
  font-size: var(--nt-fs-caption);
}

.scope-dates {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
  overflow-x: auto;
}

.scope-dates__v {
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
}

/* ── 唯一顶栏后端可达性条 ─────────────────────────────────────────────── */
.reach-banner {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 8px 12px;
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

/* ── 上半区统一曜石 Bento 2 列网格 ─────────────────────────────────────── */
.top-bento {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 10px;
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

.top-card__body {
  display: grid;
  gap: 10px;
  padding: 10px 12px 12px;
  min-width: 0;
}

.kpi-4 {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 8px;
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
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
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
  font-size: var(--nt-fs-num-lg);
  line-height: 22px;
  font-weight: 600;
  color: var(--nt-text-0);
  white-space: nowrap;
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
  border-top: 1px solid var(--nt-border-0);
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
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset, var(--nt-bg-0));
  font-size: var(--nt-fs-caption);
  flex-wrap: wrap;
}

/* ── 连板晋级率 / 题材 / 复盘报告 ──────────────────────────────────────── */
.promo {
  display: grid;
  gap: 8px;
  padding-top: 8px;
  border-top: 1px solid var(--nt-border-0);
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
  border-top: 1px solid var(--nt-border-0);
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
  border: 1px solid var(--nt-border-0);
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
  max-height: 360px;
  overflow: auto;
  padding: 10px 14px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset, var(--nt-bg-0));
  font-family: var(--nt-font-mono);
  font-size: var(--nt-fs-caption);
  line-height: 20px;
  color: var(--nt-text-1);
  white-space: pre-wrap;
  word-break: break-word;
}

.lessons {
  padding: 10px 12px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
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

/* ── 机构深度复盘带 ────────────────────────────────────────────────────── */
.review-pro-band {
  min-width: 0;
}

.bento-pair {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  min-width: 0;
}

.bento-pair__col {
  min-width: 0;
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
  }
}

.perf-band {
  min-width: 0;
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
