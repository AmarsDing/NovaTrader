<script setup lang="ts">
/**
 * 复盘与绩效 ·「我的绩效与策略研究」带（Wave 2 机构升级）：
 * - 统一 34px nowrap `.nt-card-head` + 28px `.nt-card-subbar`，全部 `.tbl-flush` 包裹 `overflow-x: auto`；
 * - 响应外部 `:book`（默认回落至 `account.book`）与 `:windowDays`；
 * - 账户净值最大回撤谷底日与逐日收益格支持点击发射 `select-trough-date`，直跳盘中回放定位该日现场；
 * - 严格遵循「没取到 ≠ 0」与单顶栏离线收敛。
 */
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { getPeriodReport, type PeriodReport, type ShadowStats } from '@/api/backtest'
import type { Bar } from '@/api/market'
import type { ScoreVsPnl } from '@/api/strategy'
import type { EquityPoint } from '@/api/types/backtest'
import { useAccountStore } from '@/stores/account'
import { selectEvolutionTab } from '@/panels/strategy/evolution-prefs'
import NtBadge from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtHint from '@/ui/NtHint.vue'
import NtMissing from '@/ui/NtMissing.vue'
import NtEquityCurve from '@/viz/NtEquityCurve.vue'
import NtMissFunnelHistory from '@/viz/NtMissFunnelHistory.vue'
import {
  benchmarkLabel,
  bucketsSpearman,
  fetchBenchmarkBarsDedup,
  fetchNavSeriesDedup,
  fetchScoreVsPnlDedup,
  fetchShadowStatsDedup,
  navStats,
  scoreBuckets,
  type BenchmarkCode,
  type ReviewBook,
  type ReviewWindowDays,
} from '@/view/review-depth'
import { computeBenchmarkRelative, type BenchmarkRelativeMetrics } from '@/workspace/cockpit/review/review-metrics'
import { withOfflineSettlement } from '@/utils/offline-guard'
import { pnlClass, ratioPct, strategyLabel } from '@/utils/format'
import { useMissFunnel } from '@/view/use-miss-funnel'

const missFunnel = useMissFunnel(10)

const props = withDefaults(
  defineProps<{
    book?: ReviewBook
    benchmark?: BenchmarkCode
    windowDays?: ReviewWindowDays
    suppressOfflineBanner?: boolean
  }>(),
  {
    book: undefined,
    benchmark: '000300.SH',
    windowDays: 90,
    suppressOfflineBanner: false,
  },
)

const emit = defineEmits<{
  (e: 'open-panel', id: string): void
  (e: 'benchmark-computed', metrics: BenchmarkRelativeMetrics): void
  (e: 'select-trough-date', date: string): void
}>()

function openEvolution(tab: 'shadow' | 'proposal') {
  selectEvolutionTab(tab)
  emit('open-panel', 'evolution')
}

const account = useAccountStore()
const activeBook = computed<ReviewBook>(() => props.book ?? (account.book === 'LIVE' ? 'LIVE' : 'SIM'))

type Cell<T> = { state: 'loading' | 'ok' | 'offline' | 'error'; data: T | null; msg?: string }
const nav = ref<Cell<{ date: string; equity: number | null }[]>>({ state: 'loading', data: null })
const benchBars = ref<Bar[]>([])
const score = ref<Cell<ScoreVsPnl>>({ state: 'loading', data: null })
const shadow = ref<Cell<ShadowStats>>({ state: 'loading', data: null })
const period = ref<Cell<PeriodReport>>({ state: 'loading', data: null })
const periodKind = ref<'week' | 'month'>('week')

let navSeq = 0
let benchSeq = 0
let scoreSeq = 0
let shadowSeq = 0
let periodSeq = 0
let disposed = false

async function loadNav(force = false) {
  const seq = ++navSeq
  const book = activeBook.value
  const win = props.windowDays
  nav.value = { state: 'loading', data: null }
  const settled = await withOfflineSettlement(() => fetchNavSeriesDedup(book, win, force), {
    timeoutMs: 1200,
    fastFailIfOffline: !force,
  })
  if (disposed || seq !== navSeq) return
  if (settled.ok) {
    nav.value = { state: 'ok', data: settled.data }
  } else if (settled.offline) {
    nav.value = { state: 'offline', data: null, msg: settled.reason }
  } else {
    nav.value = { state: 'error', data: null, msg: settled.reason }
  }
}

async function loadBenchmark(force = false) {
  const seq = ++benchSeq
  benchBars.value = []
  const code = props.benchmark
  const win = props.windowDays
  const settled = await withOfflineSettlement(() => fetchBenchmarkBarsDedup(code, win, force), {
    timeoutMs: 1200,
    fastFailIfOffline: !force,
  })
  if (disposed || seq !== benchSeq) return
  benchBars.value = settled.ok ? settled.data : []
}

async function loadPeriod(force = false) {
  const seq = ++periodSeq
  period.value = { state: 'loading', data: null }
  const settled = await withOfflineSettlement(() => getPeriodReport(periodKind.value), {
    timeoutMs: 1200,
    fastFailIfOffline: !force,
  })
  if (disposed || seq !== periodSeq) return
  if (settled.ok) {
    period.value = { state: 'ok', data: settled.data }
  } else if (settled.offline) {
    period.value = { state: 'offline', data: null, msg: settled.reason }
  } else {
    period.value = { state: 'error', data: null, msg: settled.reason }
  }
}

async function loadScore(force = false) {
  const seq = ++scoreSeq
  score.value = { state: 'loading', data: null }
  const settled = await withOfflineSettlement(() => fetchScoreVsPnlDedup(200, force), {
    timeoutMs: 1200,
    fastFailIfOffline: !force,
  })
  if (disposed || seq !== scoreSeq) return
  if (settled.ok) {
    score.value = { state: 'ok', data: settled.data }
  } else if (settled.offline) {
    score.value = { state: 'offline', data: null, msg: settled.reason }
  } else {
    score.value = { state: 'error', data: null, msg: settled.reason }
  }
}

async function loadShadow(force = false) {
  const seq = ++shadowSeq
  shadow.value = { state: 'loading', data: null }
  const settled = await withOfflineSettlement(() => fetchShadowStatsDedup(force), {
    timeoutMs: 1200,
    fastFailIfOffline: !force,
  })
  if (disposed || seq !== shadowSeq) return
  if (settled.ok) {
    shadow.value = { state: 'ok', data: settled.data }
  } else if (settled.offline) {
    shadow.value = { state: 'offline', data: null, msg: settled.reason }
  } else {
    shadow.value = { state: 'error', data: null, msg: settled.reason }
  }
}

onMounted(() => {
  void loadNav(false)
  void loadBenchmark(false)
  void loadPeriod(false)
  void loadScore(false)
  void loadShadow(false)
})

onBeforeUnmount(() => {
  disposed = true
  navSeq += 1
  benchSeq += 1
  scoreSeq += 1
  shadowSeq += 1
  periodSeq += 1
})

watch(periodKind, () => void loadPeriod(true))
watch([activeBook, () => props.windowDays], () => {
  void loadNav(false)
  void loadBenchmark(false)
})
watch(() => props.benchmark, () => void loadBenchmark(false))

const stats = computed(() => navStats(nav.value.data ?? []))
const bmMetrics = computed<BenchmarkRelativeMetrics>(() =>
  computeBenchmarkRelative(stats.value.days, benchBars.value, props.benchmark),
)

watch(
  bmMetrics,
  (val) => {
    emit('benchmark-computed', val)
  },
  { immediate: true },
)

const curve = computed<EquityPoint[]>(() => bmMetrics.value.alignedCurve)
const calendar = computed(() => stats.value.days.slice(-40))
const buckets = computed(() => scoreBuckets(score.value.data?.points ?? []))
const spearman = computed(() => bucketsSpearman(buckets.value, { excludeThin: true }))
const mono = computed(() => spearman.value.monotonic)

const activePeriodBook = computed(() => {
  const books = period.value.data?.books ?? []
  const want = activeBook.value === 'LIVE' ? 'live' : 'paper'
  return books.find((b) => b.book.toLowerCase() === want) ?? null
})
const pendingProposals = computed(() =>
  (period.value.data?.proposals ?? []).filter((p) => p.status === 'pending' || p.status === 'proposed'),
)

const bmName = computed(() => benchmarkLabel(props.benchmark))

function signedPct(v: number | null, d = 1): string {
  return v == null || !Number.isFinite(v) ? '—' : `${v > 0 ? '+' : ''}${ratioPct(v, d)}`
}
function cellTone(ret: number | null): string {
  if (ret == null || ret === 0) return ''
  const a = Math.min(1, Math.abs(ret) / 0.02)
  return ret > 0 ? `up-${a > 0.66 ? 3 : a > 0.33 ? 2 : 1}` : `down-${a > 0.66 ? 3 : a > 0.33 ? 2 : 1}`
}
function jumpToReplayDate(date: string) {
  if (!date) return
  emit('select-trough-date', date)
}
</script>

<template>
  <div class="perf">
    <!-- 1 账户净值与基准归因 -->
    <section class="perf__cell" aria-label="账户净值">
      <header class="nt-card-head">
        <div class="nt-card-head__left">
          <h2 class="nt-card-head__title">账户净值与基准归因</h2>
          <NtHint text="严格按当前账本（SIM / LIVE）与所选窗口导出逐日收盘净值，同轴叠加基准指数与水下回撤，点击最大回撤谷底日或日历方块可直跳盘中回放。" />
          <NtBadge v-if="nav.state === 'offline'" tone="warn">离线待同步</NtBadge>
        </div>
        <div class="nt-card-head__actions">
          <span class="nt-card-head__meta">{{ activeBook === 'LIVE' ? '实盘' : '模拟' }} · {{ windowDays }}D · vs {{ bmName }}</span>
        </div>
      </header>
      <div class="perf__body">
        <div v-if="nav.state === 'offline' && !suppressOfflineBanner" class="nt-offline-state perf-offline">
          <div class="perf-offline__info">
            <span class="nt-offline-state__badge">离线待同步</span>
            <span class="nt-offline-state__meta">账户净值 —（{{ nav.msg || '后端 admin 未连接' }}）</span>
          </div>
          <NtButton size="sm" variant="quiet" @click="loadNav(true)">手动重试</NtButton>
        </div>

        <div class="perf-kpis">
          <div class="perf-kpi perf-kpi--focal">
            <span class="perf-kpi__k">区间收益</span>
            <span class="perf-kpi__v mono" :class="pnlClass(stats.ret)">
              <template v-if="stats.ret != null">{{ signedPct(stats.ret, 2) }}</template>
              <NtMissing v-else label="—" :reason="nav.state === 'offline' ? '离线待同步' : activeBook === 'LIVE' ? '实盘净值未导出' : '净值不足两日'" />
            </span>
          </div>
          <div class="perf-kpi">
            <span class="perf-kpi__k">最大回撤</span>
            <span class="perf-kpi__v mono down">
              <template v-if="stats.maxDrawdown != null">-{{ ratioPct(stats.maxDrawdown, 2) }}</template>
              <NtMissing v-else label="—" :reason="nav.state === 'offline' ? '离线待同步' : '样本不足'" />
            </span>
            <button
              v-if="stats.troughDate"
              type="button"
              class="trough-link mono"
              data-testid="trough-date-btn"
              title="点击定位到盘中回放该交易日"
              @click="jumpToReplayDate(stats.troughDate)"
            >
              谷底 {{ stats.troughDate }} ↗
            </button>
          </div>
          <div class="perf-kpi">
            <span class="perf-kpi__k">超额 Alpha ({{ bmName }})</span>
            <span class="perf-kpi__v mono" :class="pnlClass(bmMetrics.excessAlpha)">
              <template v-if="bmMetrics.excessAlpha != null">{{ signedPct(bmMetrics.excessAlpha, 2) }}</template>
              <NtMissing v-else label="—" reason="待对齐基准日线" />
            </span>
          </div>
          <div class="perf-kpi">
            <span class="perf-kpi__k">连涨 / 连跌 · 涨/跌日</span>
            <span class="perf-kpi__v mono">
              <template v-if="stats.days.length >= 2">{{ stats.winStreak }}/{{ stats.lossStreak }}<small>日</small> · {{ stats.upDays }}/{{ stats.downDays }}</template>
              <NtMissing v-else label="—" :reason="nav.state === 'offline' ? '离线待同步' : '样本不足'" />
            </span>
          </div>
        </div>

        <div class="bm-strip mono" aria-label="基准相对风险收益指标">
          <span class="bm-chip">
            <span class="bm-chip__k">IR</span>
            <strong>
              <template v-if="bmMetrics.informationRatio != null">{{ bmMetrics.informationRatio.toFixed(2) }}</template>
              <NtMissing v-else label="—" reason="需 ≥5 个对齐交易日" />
            </strong>
          </span>
          <span class="bm-chip">
            <span class="bm-chip__k">TE</span>
            <strong>
              <template v-if="bmMetrics.trackingError != null">{{ ratioPct(bmMetrics.trackingError, 1) }}</template>
              <NtMissing v-else label="—" reason="需 ≥5 个对齐交易日" />
            </strong>
          </span>
          <span class="bm-chip">
            <span class="bm-chip__k">Beta</span>
            <strong>
              <template v-if="bmMetrics.beta != null">{{ bmMetrics.beta.toFixed(2) }}</template>
              <NtMissing v-else label="—" reason="需 ≥5 个对齐交易日" />
            </strong>
          </span>
          <span class="bm-chip">
            <span class="bm-chip__k">上行捕获</span>
            <strong>
              <template v-if="bmMetrics.upCapture != null">{{ ratioPct(bmMetrics.upCapture, 0) }}</template>
              <NtMissing v-else label="—" reason="无基准上涨对齐日" />
            </strong>
          </span>
          <span class="bm-chip">
            <span class="bm-chip__k">下行捕获</span>
            <strong>
              <template v-if="bmMetrics.downCapture != null">{{ ratioPct(bmMetrics.downCapture, 0) }}</template>
              <NtMissing v-else label="—" reason="无基准下跌对齐日" />
            </strong>
          </span>
        </div>

        <p v-if="nav.state === 'loading'" class="muted" aria-live="polite">净值同步中…</p>
        <p v-else-if="nav.state === 'error'" class="muted">净值没有返回{{ nav.msg ? `：${nav.msg}` : '' }}</p>
        <template v-else-if="stats.days.length >= 2">
          <NtEquityCurve :points="curve" height="216px" />
          <ol class="cal" aria-label="逐日收益（点击可跳转盘中回放）">
            <li
              v-for="d in calendar"
              :key="d.date"
              :class="[cellTone(d.ret), { 'cal--trough': d.date === stats.troughDate }]"
              :title="`${d.date}：${signedPct(d.ret, 2)}（点击定位盘中回放）`"
              role="button"
              tabindex="0"
              @click="jumpToReplayDate(d.date)"
              @keydown.enter.prevent="jumpToReplayDate(d.date)"
            />
          </ol>
        </template>
        <div v-else class="inset-note">
          <NtMissing label="—" :reason="nav.state === 'offline' ? '离线待同步' : activeBook === 'LIVE' ? '实盘账本暂无逐日净值导出' : '净值记录不足两天'" />
          <span class="t3">
            {{
              nav.state === 'offline'
                ? '后端离线，恢复连接后自动同步账户净值与水下回撤曲线'
                : activeBook === 'LIVE'
                  ? '实盘账本暂无逐日净值导出（严守 SIM / LIVE 账本隔离，绝不混用模拟净值）'
                  : '净值记录不足两天，积累两个交易日后自动绘制净值与基准曲线'
            }}
          </span>
        </div>
      </div>
    </section>

    <!-- 2 评分区分度 -->
    <section class="perf__cell" aria-label="评分区分度">
      <header class="nt-card-head">
        <div class="nt-card-head__left">
          <h2 class="nt-card-head__title">评分有没有区分度</h2>
          <NtHint text="最近 200 笔有后验的信号，按综合分分档后检验实际收益。单调性严格剔除样本 <30 的薄桶后执行 Spearman 秩相关检验。" />
          <NtBadge v-if="score.state === 'offline'" tone="warn">离线待同步</NtBadge>
          <NtBadge v-else-if="mono === true" tone="success">单调有效</NtBadge>
          <NtBadge v-else-if="mono === false" tone="danger">区分不足</NtBadge>
        </div>
        <div class="nt-card-head__actions">
          <span v-if="score.data" class="nt-card-head__meta">
            ρ {{ spearman.rho != null ? spearman.rho.toFixed(2) : '—' }} · {{ score.data.sample }}笔
          </span>
        </div>
      </header>
      <div class="perf__body">
        <p v-if="score.state === 'loading'" class="muted" aria-live="polite">评分后验同步中…</p>
        <div v-else-if="score.state === 'offline' && !suppressOfflineBanner" class="nt-offline-state perf-offline">
          <div class="perf-offline__info">
            <span class="nt-offline-state__badge">离线待同步</span>
            <span class="nt-offline-state__meta">评分分档后验 —</span>
          </div>
          <NtButton size="sm" variant="quiet" @click="loadScore(true)">手动重试</NtButton>
        </div>
        <div v-else-if="score.state === 'offline'" class="inset-note">
          <NtMissing label="—" reason="离线待同步" />
          <span class="t3">评分分档后验待后端同步</span>
        </div>
        <p v-else-if="score.state === 'error'" class="muted">评分后验没有返回</p>
        <div v-else-if="!buckets.length" class="inset-note">
          <NtMissing label="—" reason="暂无后验样本" />
          <span class="t3">还没有带后验收益的信号样本</span>
        </div>
        <template v-else>
          <div class="tbl-scroll">
            <table class="nd-tbl tbl-flush">
              <thead>
                <tr><th scope="col">分档</th><th scope="col" class="r">样本</th><th scope="col" class="r">平均收益</th><th scope="col" class="r">胜率</th></tr>
              </thead>
              <tbody>
                <tr v-for="b in buckets" :key="b.label">
                  <td>{{ b.label }}</td>
                  <td class="r nd-mono">{{ b.n }}<span v-if="b.thin" class="nd-tag nd-tag--warn tag-s">样本不足</span></td>
                  <td class="r nd-mono" :class="pnlClass(b.avgReturn)">{{ signedPct(b.avgReturn, 2) }}</td>
                  <td class="r nd-mono">{{ ratioPct(b.winRate, 0) }}</td>
                </tr>
              </tbody>
            </table>
          </div>
          <p class="verdict">
            <template v-if="mono === true">
              非薄分档（n≥30，{{ spearman.validCount }} 档）Spearman ρ={{ spearman.rho?.toFixed(2) }}，高分档单调跑赢低分档。
            </template>
            <template v-else-if="mono === false">
              非薄分档（n≥30，{{ spearman.validCount }} 档）Spearman ρ={{ spearman.rho?.toFixed(2) }}，存在倒挂或区分度不足，建议复查评分权重。
            </template>
            <template v-else>
              剔除 {{ spearman.excludedThin }} 个样本 &lt;30 薄桶后，有效分档不足两档，暂不作单调性结论。
            </template>
          </p>
        </template>
      </div>
    </section>

    <!-- 3 错过的机会 -->
    <section class="perf__cell" aria-label="错过的机会">
      <header class="nt-card-head">
        <div class="nt-card-head__left">
          <h2 class="nt-card-head__title">错过的机会</h2>
          <NtHint text="上图：近 10 日候选数与没入选数。下表：影子仓（策略生成了信号但没有实际下单）在 T+1、T+3、T+5 的后验收益。" />
          <NtBadge v-if="shadow.state === 'offline'" tone="warn">离线待同步</NtBadge>
        </div>
        <div class="nt-card-head__actions">
          <button type="button" class="nd-link" @click="openEvolution('shadow')">影子进化</button>
        </div>
      </header>
      <div class="perf__body">
        <NtMissFunnelHistory v-if="shadow.state === 'ok'" :days="10" :items="missFunnel.items.value" :loading="missFunnel.loading.value" :error="missFunnel.error.value" height="160px" />
        <p v-if="shadow.state === 'loading'" class="muted" aria-live="polite">影子仓后验同步中…</p>
        <div v-else-if="shadow.state === 'offline' && !suppressOfflineBanner" class="nt-offline-state perf-offline">
          <div class="perf-offline__info">
            <span class="nt-offline-state__badge">离线待同步</span>
            <span class="nt-offline-state__meta">漏选漏斗与影子仓后验 —</span>
          </div>
          <NtButton size="sm" variant="quiet" @click="loadShadow(true)">手动重试</NtButton>
        </div>
        <div v-else-if="shadow.state === 'offline'" class="inset-note">
          <NtMissing label="—" reason="离线待同步" />
          <span class="t3">漏选漏斗与影子仓后验待后端同步</span>
        </div>
        <p v-else-if="shadow.state === 'error'" class="muted">影子仓后验没有返回</p>
        <div v-else-if="shadow.data?.horizons.length" class="tbl-scroll shadow">
          <table class="nd-tbl tbl-flush">
            <thead><tr><th scope="col">影子仓</th><th scope="col" class="r">样本</th><th scope="col" class="r">平均收益</th><th scope="col" class="r">胜率</th></tr></thead>
            <tbody>
              <tr v-for="h in shadow.data.horizons" :key="h.horizon">
                <td>T+{{ h.horizon }}</td>
                <td class="r nd-mono">{{ h.count ?? '—' }}</td>
                <td class="r nd-mono" :class="pnlClass(h.avgReturn)">{{ signedPct(h.avgReturn, 2) }}</td>
                <td class="r nd-mono">{{ ratioPct(h.winRate, 0) }}</td>
              </tr>
            </tbody>
          </table>
        </div>
        <div v-else class="inset-note">
          <NtMissing label="—" reason="影子仓无样本" />
          <span class="t3">影子仓还没有 T+1 / T+3 / T+5 后验样本</span>
        </div>
      </div>
    </section>

    <!-- 4 周报 / 月报 -->
    <section class="perf__cell" aria-label="周报月报">
      <header class="nt-card-head">
        <div class="nt-card-head__left">
          <h2 class="nt-card-head__title">{{ periodKind === 'week' ? '周报' : '月报' }}</h2>
          <span v-if="period.data?.start" class="nt-card-head__meta">{{ period.data.start }} ~ {{ period.data.end }}</span>
          <NtBadge v-if="period.state === 'offline'" tone="warn">离线待同步</NtBadge>
        </div>
        <div class="nt-card-head__actions">
          <div class="nd-seg" role="group" aria-label="周期">
            <button type="button" class="nd-seg__btn" :aria-pressed="periodKind === 'week'" @click="periodKind = 'week'">本周</button>
            <button type="button" class="nd-seg__btn" :aria-pressed="periodKind === 'month'" @click="periodKind = 'month'">本月</button>
          </div>
        </div>
      </header>
      <div class="perf__body">
        <p v-if="period.state === 'loading'" class="muted" aria-live="polite">周期报告同步中…</p>
        <div v-else-if="period.state === 'offline' && !suppressOfflineBanner" class="nt-offline-state perf-offline">
          <div class="perf-offline__info">
            <span class="nt-offline-state__badge">离线待同步</span>
            <span class="nt-offline-state__meta">周报 / 月报 —</span>
          </div>
          <NtButton size="sm" variant="quiet" @click="loadPeriod(true)">手动重试</NtButton>
        </div>
        <div v-else-if="period.state === 'offline' || period.state === 'error'" class="inset-note" role="alert">
          <span>{{ periodKind === 'week' ? '周报' : '月报' }}查询失败 · {{ period.msg }}</span>
          <NtButton size="sm" variant="quiet" @click="loadPeriod(true)">重试查询</NtButton>
        </div>
        <template v-else-if="period.data">
          <div class="perf-kpis">
            <div class="perf-kpi perf-kpi--focal">
              <span class="perf-kpi__k">期间收益 ({{ activeBook }})</span>
              <span class="perf-kpi__v mono" :class="pnlClass(activePeriodBook?.ret ?? null)">
                <template v-if="activePeriodBook?.ret != null">{{ signedPct(activePeriodBook.ret, 2) }}</template>
                <NtMissing v-else label="—" :reason="`${activeBook} 账本期间无净值`" />
              </span>
              <span class="perf-kpi__s mono">{{ activePeriodBook ? `记录 ${activePeriodBook.days} 天` : '—' }}</span>
            </div>
            <div class="perf-kpi">
              <span class="perf-kpi__k">期间回撤</span>
              <span class="perf-kpi__v mono down">
                <template v-if="activePeriodBook?.maxDrawdown != null">-{{ ratioPct(Math.abs(activePeriodBook.maxDrawdown), 2) }}</template>
                <NtMissing v-else label="—" />
              </span>
            </div>
            <div class="perf-kpi">
              <span class="perf-kpi__k">回测任务</span>
              <span class="perf-kpi__v mono">{{ period.data.tasks.length }}</span>
            </div>
            <div class="perf-kpi">
              <span class="perf-kpi__k">待审提案</span>
              <span class="perf-kpi__v mono" :class="pendingProposals.length ? 'warn' : ''">{{ pendingProposals.length }}</span>
            </div>
          </div>
          <div v-if="period.data.introspections.length" class="tbl-scroll">
            <table class="nd-tbl tbl-flush">
              <thead><tr><th scope="col">自省日</th><th scope="col" class="r">样本</th><th scope="col" class="r">胜率</th><th scope="col" class="r">平均收益</th><th scope="col" class="r">漏选</th></tr></thead>
              <tbody>
                <tr v-for="d in period.data.introspections.slice(0, 6)" :key="d.day">
                  <td class="nd-mono">{{ d.day }}<span v-if="d.triggered" class="nd-tag nd-tag--warn tag-s">触发调整</span></td>
                  <td class="r nd-mono">{{ d.sampleCount }}</td>
                  <td class="r nd-mono">{{ ratioPct(d.winRate, 0) }}</td>
                  <td class="r nd-mono" :class="pnlClass(d.avgReturn)">{{ signedPct(d.avgReturn, 2) }}</td>
                  <td class="r nd-mono">{{ d.missedCount }}</td>
                </tr>
              </tbody>
            </table>
          </div>
          <ul v-if="period.data.tasks.length" class="tasks">
            <li v-for="t in period.data.tasks.slice(0, 4)" :key="t.id">
              <span>{{ t.name || strategyLabel(t.strategy) }}</span>
              <span class="nd-mono" :class="pnlClass(t.totalReturn)">{{ signedPct(t.totalReturn, 1) }}</span>
              <span class="nd-mono t3">回撤 {{ ratioPct(t.maxDrawdown, 1) }} · 夏普 {{ t.sharpe != null ? t.sharpe.toFixed(2) : '—' }}</span>
            </li>
          </ul>
          <p class="links">
            <button type="button" class="nd-link" @click="emit('open-panel', 'backtest')">回测</button>
            <button type="button" class="nd-link" @click="openEvolution('proposal')">进化提案</button>
          </p>
        </template>
      </div>
    </section>
  </div>
</template>

<style scoped>
.perf {
  display: grid;
  grid-template-columns: minmax(0, 1fr) minmax(0, 1fr);
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-m);
  overflow: hidden;
  background: var(--nt-bg-1);
}

.perf__cell {
  min-width: 0;
  border-top: 1px solid var(--nt-border-1);
}

.perf__cell:nth-child(1),
.perf__cell:nth-child(2) {
  border-top: 0;
}

.perf__cell:nth-child(even) {
  border-left: 1px solid var(--nt-border-1);
}

.perf__body {
  padding: 12px;
  min-width: 0;
}

.muted {
  margin: 4px 0 0;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.perf-offline {
  flex-direction: row;
  justify-content: space-between;
  margin-bottom: 10px;
  padding: 8px 12px;
  text-align: left;
}

.perf-offline__info {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.perf-kpis {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 1px;
  margin-bottom: 10px;
  background: var(--nt-border-1);
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  overflow: hidden;
}

@media (max-width: 820px) {
  .perf-kpis {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}

.perf-kpi {
  display: grid;
  gap: 4px;
  padding: 8px 10px;
  background: var(--nt-data-bg);
  min-width: 0;
}

.perf-kpi__k {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.perf-kpi__v {
  font-size: var(--nt-fs-title);
  font-weight: 600;
  line-height: 22px;
  color: var(--nt-text-1);
  white-space: nowrap;
}

.perf-kpi--focal .perf-kpi__v {
  font-size: var(--nt-fs-num-lg);
  color: var(--nt-text-0);
}

.perf-kpi__v small {
  font-size: var(--nt-fs-micro);
  font-weight: 400;
  color: var(--nt-text-3);
}

.perf-kpi__s {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.trough-link {
  justify-self: start;
  padding: 0;
  border: 0;
  background: transparent;
  color: var(--nt-accent);
  font-size: var(--nt-fs-micro);
  cursor: pointer;
  text-decoration: underline;
  text-underline-offset: 2px;
}

.trough-link:hover {
  color: var(--nt-text-0);
}

.trough-link:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
  border-radius: var(--nt-radius-s);
}

.bm-strip {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px 12px;
  margin-bottom: 10px;
  padding: 6px 10px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-inset, var(--nt-bg-0));
  font-size: var(--nt-fs-caption);
}

.bm-chip {
  display: inline-flex;
  align-items: baseline;
  gap: 5px;
  color: var(--nt-text-1);
}

.bm-chip__k {
  font-family: var(--nt-font-sans);
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.inset-note {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 10px 12px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-data-inset, var(--nt-bg-0));
  border: 1px solid var(--nt-border-1);
  font-size: var(--nt-fs-caption);
}

.tbl-scroll {
  overflow-x: auto;
  min-width: 0;
}

.tbl-flush {
  width: 100%;
}

.cal {
  display: flex;
  flex-wrap: wrap;
  gap: 3px;
  margin: 8px 0 0;
  padding: 0;
  list-style: none;
}

.cal li {
  width: 12px;
  height: 12px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-3);
  cursor: pointer;
}

.cal li:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 1px;
}

.cal li.cal--trough {
  box-shadow: 0 0 0 1px var(--nt-danger);
}

.cal li.up-1 {
  background: color-mix(in srgb, var(--nt-up) 35%, var(--nt-bg-2));
}

.cal li.up-2 {
  background: color-mix(in srgb, var(--nt-up) 65%, var(--nt-bg-2));
}

.cal li.up-3 {
  background: var(--nt-up);
}

.cal li.down-1 {
  background: color-mix(in srgb, var(--nt-down) 35%, var(--nt-bg-2));
}

.cal li.down-2 {
  background: color-mix(in srgb, var(--nt-down) 65%, var(--nt-bg-2));
}

.cal li.down-3 {
  background: var(--nt-down);
}

.tag-s {
  margin-left: 4px;
  height: 16px;
  padding: 0 4px;
}

.verdict {
  margin: 10px 0 0;
  font-size: var(--nt-fs-caption);
  line-height: 1.5;
  color: var(--nt-text-2);
}

.shadow {
  margin-top: 8px;
}

.tasks {
  display: grid;
  gap: 4px;
  margin: 12px 0 0;
  padding: 0;
  list-style: none;
  font-size: var(--nt-fs-caption);
}

.tasks li {
  display: grid;
  grid-template-columns: minmax(0, 1fr) auto auto;
  gap: 12px;
}

.links {
  display: flex;
  gap: 16px;
  margin: 12px 0 0;
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

.t3 {
  color: var(--nt-text-3);
}

.warn {
  color: var(--nt-warn);
}

.up {
  color: var(--nt-up);
}

.down {
  color: var(--nt-down);
}

@media (max-width: 1279px) {
  .perf {
    grid-template-columns: minmax(0, 1fr);
  }

  .perf__cell:nth-child(2) {
    border-top: 1px solid var(--nt-border-1);
  }

  .perf__cell:nth-child(even) {
    border-left: 0;
  }
}
</style>
