<script setup lang="ts">
import { computed, getCurrentInstance, onBeforeUnmount, onMounted, ref } from 'vue'
import { getActivePinia } from 'pinia'
import type { EChartsCoreOption } from 'echarts/core'
import {
  createTask,
  getReport,
  getTask,
  listStrategies,
  listTasks,
  listTrades,
  type BacktestReport,
  type BacktestTask,
  type BacktestTaskDetail,
  type BacktestTrade,
  type StrategyMeta,
} from '@/api/backtest'
import { getRegimeHistory, type RegimeSnapshot } from '@/api/regime'
import { useSymbolStore } from '@/stores/symbol'
import { CHART_TEXT_STYLE, useChartPalette } from '@/theme/tokens'
import NtBadge from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtErrorGuide from '@/ui/NtErrorGuide.vue'
import NtHint from '@/ui/NtHint.vue'
import NtInput from '@/ui/NtInput.vue'
import NtMissing from '@/ui/NtMissing.vue'
import NtModal from '@/ui/NtModal.vue'
import NtSegmented from '@/ui/NtSegmented.vue'
import NtSelect, { type SelectOption } from '@/ui/NtSelect.vue'
import { statusOf } from '@/ui/status-map'
import NtStatCard from '@/display/NtStatCard.vue'
import NtTable, { type NtTableColumn } from '@/ui/NtTable.vue'
import NtTrustBar from '@/display/NtTrustBar.vue'
import NtEChart from '@/viz/NtEChart.vue'
import NtEquityCurve, { type EquityRibbonPoint, type EquityTradePin } from '@/viz/NtEquityCurve.vue'
import InstitutionalMetricsStrip from '@/workspace/cockpit/review/InstitutionalMetricsStrip.vue'
import DecisionSnapshotModal, { type DecisionSnapshotSeed } from '@/workspace/cockpit/review/DecisionSnapshotModal.vue'
import {
  buildInstitutionalSnapshot,
  downloadMarkdownSnapshot,
  exportReviewPngSnapshot,
  type ReviewExportPayload,
} from '@/workspace/cockpit/review/review-metrics'
import ResearchJobs from './ResearchJobs.vue'
import TradeReplayModal from './TradeReplayModal.vue'
import { aggregateSymbolStats, classifyExitReasons, type ExitBucketStat, type SymbolStat } from './backtest-symbol-stats'
import { withOfflineSettlement } from '@/utils/offline-guard'
import { amount, messageOf, num, pick, pnlClass, price, ratioPct, signed, type RawRecord } from '@/utils/format'
import { formatDate } from '@/utils/time'
import { downloadCsv, type CsvSection } from '@/utils/csv'

const palette = useChartPalette()

const strategies = ref<StrategyMeta[]>([])
const tasks = ref<BacktestTask[]>([])
const report = ref<BacktestReport | null>(null)
const trades = ref<BacktestTrade[]>([])
const regimeHistory = ref<RegimeSnapshot[]>([])
const selected = ref<BacktestTask | null>(null)
/** 详情读口（W8b）：信任条判据+原始参数；自取失败 → null 全缺位灰显，不阻断报告本体。 */
const detail = ref<BacktestTaskDetail | null>(null)
const error = ref('')
const hint = ref('')
const loading = ref(false)
const offline = ref(false)
const offlineReason = ref('')
let openTaskSeq = 0
let loadSeq = 0
let compareSeq = 0
let disposed = false

const instance = getCurrentInstance()
const hasActivePinia = computed(() => Boolean(instance?.appContext.config.globalProperties.$pinia))

const form = ref({
  kind: 'single' as 'single' | 'walkforward',
  name: '',
  strategy: '',
  freq: '1d',
  start: '',
  end: '',
  cash: '',
  trainDays: '120',
  testDays: '40',
  purgeDays: '3',
  embargoDays: '2',
})

const kindOptions = [
  { value: 'single', label: '单次回测' },
  { value: 'walkforward', label: '滚动前推 WF' },
]

const freqOptions = [
  { value: '1d', label: '日线' },
  { value: '1m', label: '1 分钟' },
]

const strategySelectOptions = computed<SelectOption[]>(() =>
  strategies.value.map((s) => ({ value: s.name, label: s.title ? `${s.title} (${s.name})` : s.name })),
)

type TaskRow = BacktestTask & Record<string, unknown>
type TradeRow = Omit<BacktestTrade, 'decisionId' | 'signalId'> & { decisionId?: number | null; signalId?: number | null } & Record<string, unknown>
type SymbolRow = SymbolStat & Record<string, unknown>
type ExitRow = ExitBucketStat & Record<string, unknown>

const taskColumns: NtTableColumn<TaskRow>[] = [
  { key: 'compare', title: '对比', width: '56px' },
  { key: 'name', title: '名称', sortable: true },
  { key: 'kind', title: '类型', width: '74px', sortable: true },
  { key: 'strategy', title: '策略', sortable: true },
  { key: 'status', title: '状态' },
  { key: 'totalReturn', title: '收益', align: 'right', sortable: true },
  { key: 'maxDrawdown', title: '回撤', align: 'right', sortable: true },
  { key: 'winRate', title: '胜率', align: 'right', sortable: true },
  { key: 'actions', title: '', width: '70px' },
]
const tradeColumns: NtTableColumn<TradeRow>[] = [
  { key: 'time', title: '时间', mono: true, sortable: true },
  { key: 'symbol', title: '代码', kind: 'symbol', sortable: true },
  { key: 'side', title: '方向', sortable: true },
  { key: 'price', title: '价格', align: 'right', sortable: true },
  { key: 'quantity', title: '数量', align: 'right', sortable: true },
  { key: 'amount', title: '金额', align: 'right', sortable: true },
  { key: 'pnl', title: '盈亏', align: 'right', sortable: true },
  { key: 'reason', title: '理由' },
  { key: 'decisionId', title: 'AI 快照', width: '88px' },
  { key: 'replay', title: '', width: '64px' },
]
const symbolColumns: NtTableColumn<SymbolRow>[] = [
  { key: 'symbol', title: '证券', kind: 'symbol', sortable: true },
  { key: 'fills', title: '成交笔数', align: 'right', sortable: true },
  { key: 'buys', title: '买', align: 'right', sortable: true },
  { key: 'sells', title: '卖', align: 'right', sortable: true },
  { key: 'closedPnl', title: '合计盈亏', align: 'right', sortable: true },
  { key: 'winRate', title: '胜率', align: 'right', sortable: true },
  { key: 'avgPnl', title: '均盈亏', align: 'right', sortable: true },
]
const exitColumns: NtTableColumn<ExitRow>[] = [
  { key: 'bucket', title: '出场类型（文本归类）', sortable: true },
  { key: 'count', title: '出场笔数', align: 'right', sortable: true },
  { key: 'share', title: '占比', align: 'right', sortable: true },
  { key: 'winRate', title: '胜率', align: 'right', sortable: true },
  { key: 'closedPnl', title: '合计盈亏', align: 'right', sortable: true },
  { key: 'avgPnl', title: '均盈亏', align: 'right', sortable: true },
]

function extractDecisionFromReason(reason: string): number | null {
  const m = /(?:decision_id|decisionId|D#)\s*[=:#]?\s*(\d+)/i.exec(reason || '')
  if (!m) return null
  const id = Number(m[1])
  return Number.isSafeInteger(id) && id > 0 ? id : null
}

const enrichedTrades = computed<TradeRow[]>(() =>
  trades.value.map((t) => {
    const rawAny = t as unknown as RawRecord
    const decisionId = num(pick(rawAny, 'decisionId', 'decision_id')) ?? extractDecisionFromReason(t.reason)
    const signalId = num(pick(rawAny, 'signalId', 'signal_id'))
    return {
      ...t,
      decisionId,
      signalId,
    }
  }),
)

const institutionalSnapshot = computed(() =>
  buildInstitutionalSnapshot({
    report: report.value,
    trustBar: detail.value?.trustBar ?? null,
    regimeHistory: regimeHistory.value,
  }),
)

/** Step ④：NtEquityCurve 第 3 副图（Rolling 60D Sharpe / Regime）与可点击成交图钉 */
const equityRibbon = computed<EquityRibbonPoint[]>(() => {
  const byDay = new Map<string, string>()
  for (const snap of regimeHistory.value) {
    const d = (snap.asOf || '').slice(0, 10)
    if (d && snap.stage) byDay.set(d, snap.stage)
  }
  return (report.value?.equity ?? []).map((pt) => ({
    day: pt.day,
    regime: byDay.get(pt.day) ?? null,
  }))
})

const equityTradePins = computed<EquityTradePin[]>(() =>
  enrichedTrades.value
    .map((t, idx): EquityTradePin | null => {
      const day = formatDate(t.time)
      // 除权入账、摘牌结清不是场内买卖，不画成「买入」点。
      if (!day || (t.side !== 'buy' && t.side !== 'sell')) return null
      return {
        id: String(idx),
        day,
        symbol: t.symbol,
        side: t.side,
        price: t.price,
        label: `${t.symbol} #${t.seq ?? idx + 1}`,
      }
    })
    .filter((p): p is EquityTradePin => p !== null)
    .slice(0, 120),
)

function onSelectEquityTradePin(pin: EquityTradePin) {
  const idx = Number(pin.id)
  if (Number.isInteger(idx) && idx >= 0 && idx < trades.value.length) {
    replayReturn = document.activeElement as HTMLElement | null
    replayIndex.value = idx
    replayOpen.value = true
  }
}

/* ---------- 2–4 组回测运行对比抽屉 ---------- */

const compareIds = ref<string[]>([])
const compareOpen = ref(false)
const compareLoading = ref(false)
const compareError = ref('')
const compareRuns = ref<Array<{ task: BacktestTask; report: BacktestReport | null }>>([])

function toggleCompare(id: string) {
  if (compareIds.value.includes(id)) {
    compareIds.value = compareIds.value.filter((x) => x !== id)
    return
  }
  if (compareIds.value.length >= 4) return
  compareIds.value = [...compareIds.value, id]
}

async function openCompareDrawer() {
  if (compareIds.value.length < 2) return
  const seq = ++compareSeq
  compareOpen.value = true
  compareLoading.value = true
  compareError.value = ''
  const selectedTasks = compareIds.value
    .map((id) => tasks.value.find((t) => t.id === id))
    .filter((t): t is BacktestTask => Boolean(t))

  const settled = await Promise.all(
    selectedTasks.map((t) =>
      withOfflineSettlement(() => getReport(t.id), { timeoutMs: 2500 }).then((res) => ({
        task: t,
        report: res.ok ? res.data : null,
      })),
    ),
  )
  if (disposed || seq !== compareSeq) return
  compareRuns.value = settled
  compareLoading.value = false
  if (settled.every((r) => !r.report)) {
    compareError.value = '未能读取所选任务的回测报告'
  }
}

const compareChartOption = computed<EChartsCoreOption | null>(() => {
  const runs = compareRuns.value.filter((r) => r.report && r.report.equity.length >= 2)
  if (!runs.length) return null
  const dateSet = new Set<string>()
  const seriesData = runs.map((r) => {
    const pts = r.report!.equity
    const base = pts.find((pt) => pt.equity != null && pt.equity > 0)?.equity ?? null
    const map = new Map<string, number>()
    if (base != null) {
      for (const pt of pts) {
        if (pt.day && pt.equity != null && Number.isFinite(pt.equity)) {
          dateSet.add(pt.day)
          map.set(pt.day, Number(((pt.equity / base - 1) * 100).toFixed(2)))
        }
      }
    }
    return { name: r.task.name || r.task.id, map }
  })
  const dates = [...dateSet].sort()
  if (!dates.length) return null
  const p = palette.value
  return {
    animation: false,
    color: [p.accent, p.ai, p.up, p.success],
    tooltip: {
      trigger: 'axis',
      valueFormatter: (v: unknown) => (v == null ? '—' : `${Number(v) > 0 ? '+' : ''}${Number(v).toFixed(2)}%`),
    },
    legend: { top: 0, left: 0, textStyle: { color: p.text2, fontSize: 11 } },
    grid: { top: 28, right: 16, bottom: 24, left: 48 },
    xAxis: {
      type: 'category',
      data: dates,
      axisLine: { lineStyle: { color: p.border2 } },
      axisLabel: { ...CHART_TEXT_STYLE, color: p.text3, fontSize: 11 },
    },
    yAxis: {
      type: 'value',
      splitLine: { lineStyle: { color: p.border1 } },
      axisLabel: {
        ...CHART_TEXT_STYLE,
        color: p.text3,
        fontSize: 11,
        formatter: (v: number) => `${v > 0 ? '+' : ''}${v.toFixed(0)}%`,
      },
    },
    series: seriesData.map((s) => ({
      name: s.name,
      type: 'line',
      showSymbol: false,
      connectNulls: true,
      lineStyle: { width: 1.75 },
      data: dates.map((d) => (s.map.has(d) ? s.map.get(d)! : null)),
    })),
  }
})

/** 批次 A6：运行中任务的进度条文本 */
function progressText(row: BacktestTask): string {
  return row.progress == null ? '' : ratioPct(row.progress, 0)
}
function isActiveTask(row: BacktestTask): boolean {
  return ['pending', 'queued', 'running'].includes(String(row.status || '').toLowerCase())
}

function taskStatus(row: BacktestTask): string {
  const labels: Record<string, string> = {
    pending: '排队',
    queued: '排队',
    running: '运行中',
    done: '完成',
    success: '完成',
    succeeded: '完成',
    failed: '失败',
    cancelled: '已取消',
    canceled: '已取消',
  }
  const label = labels[String(row.status || '').toLowerCase()] || row.status || '—'
  const message = row.message && row.message !== label ? row.message : ''
  return [label, message].filter(Boolean).join(' · ')
}

const hasActive = computed(() => tasks.value.some(isActiveTask))
let timer: ReturnType<typeof setInterval> | null = null

const rangeText = computed(() => {
  const task = selected.value
  if (!task) return ''
  return task.start && task.end ? `${task.start} ~ ${task.end}` : '区间未返回'
})
const sampleText = computed(() => (trades.value.length ? `${trades.value.length} 笔成交样本` : '暂无成交样本'))

const words = { undeclared: statusOf('missing.undeclared').text }

function assumptionAt(i: number): string {
  return report.value?.assumptions?.[i - 1] ?? ''
}

const configText = computed(() => {
  const cfg = detail.value?.config
  return cfg && Object.keys(cfg).length > 0 ? JSON.stringify(cfg, null, 2) : ''
})

const symbolStats = computed<SymbolStat[]>(() => aggregateSymbolStats(trades.value))
const exitStats = computed<ExitBucketStat[]>(() => classifyExitReasons(trades.value))

/* ---------- Step ⑤ 交易明细：逐笔 / 分标的 / 出场分布 + 回放 + decision_id ---------- */

const tradesTabOptions = [
  { value: 'fills', label: '逐笔' },
  { value: 'symbols', label: '分标的' },
  { value: 'exits', label: '出场分布' },
]
const tradesTab = ref<'fills' | 'symbols' | 'exits'>('fills')
const replayOpen = ref(false)
const replayIndex = ref(0)
const tradesStep = ref<HTMLElement | null>(null)
let replayReturn: HTMLElement | null = null

const snapshotOpen = ref(false)
const snapshotSeed = ref<DecisionSnapshotSeed | null>(null)

function inspectSnapshotSymbol(code: string) {
  snapshotOpen.value = false
  if (code && getActivePinia()) {
    useSymbolStore().setSymbol(code, 'backtest-snapshot')
  }
}

function openDecisionSnapshot(row: TradeRow) {
  if (row.decisionId == null && row.signalId == null) return
  snapshotSeed.value = {
    decisionId: row.decisionId ?? null,
    signalId: row.signalId ?? null,
    symbol: row.symbol,
    side: row.side,
    decidedAt: row.time,
    refPrice: row.price,
    pnl: row.pnl,
    reason: row.reason,
    status: 'backtest_fill',
  }
  snapshotOpen.value = true
}

function openReplay(row: TradeRow, event?: MouseEvent) {
  const idx = enrichedTrades.value.indexOf(row)
  if (idx < 0) return
  replayReturn = (event?.currentTarget as HTMLElement | null) ?? (document.activeElement as HTMLElement | null)
  replayIndex.value = idx
  replayOpen.value = true
}

function openSymbolReplay(row: SymbolRow) {
  if (row.lastIndex < 0) return
  replayReturn = document.activeElement as HTMLElement | null
  replayIndex.value = row.lastIndex
  replayOpen.value = true
}

function onReplayToggle(open: boolean) {
  replayOpen.value = open
  if (open) return
  const target = replayReturn
  replayReturn = null
  if (target && document.contains(target) && target.tabIndex >= 0) {
    target.focus()
    return
  }
  tradesStep.value?.focus()
}

function buildSnapshotPayload(): ReviewExportPayload {
  const task = selected.value
  return {
    date: task?.end || task?.start || 'backtest',
    title: `回测报告 · ${task?.name || task?.id || ''}`,
    institutional: institutionalSnapshot.value,
  }
}

function exportMdSnapshot() {
  if (!selected.value) return
  const safe = (selected.value.name || selected.value.id).replace(/[\\/:*?"<>|]/g, '_')
  downloadMarkdownSnapshot(buildSnapshotPayload(), `${safe || '回测快照'}.md`)
}

function exportPngSnapshot() {
  if (!selected.value) return
  const safe = (selected.value.name || selected.value.id).replace(/[\\/:*?"<>|]/g, '_')
  exportReviewPngSnapshot(buildSnapshotPayload(), `${safe || '回测快照'}.png`)
}

function exportCsv() {
  const task = selected.value
  if (!task) return
  const safe = (s: string) => s.replace(/[\\/:*?"<>|]/g, '_')
  const rep = report.value
  const sections: CsvSection[] = [
    rep
      ? {
          title: '概要',
          header: ['指标', '值'],
          rows: [
            ['任务', task.name || task.id],
            ['策略', `${task.strategy} · ${task.freq}`],
            ['区间', rangeText.value],
            ['总收益', ratioPct(rep.metrics.totalReturn)],
            ['年化', ratioPct(rep.metrics.annualReturn)],
            ['最大回撤', ratioPct(rep.metrics.maxDrawdown)],
            ['胜率', ratioPct(rep.metrics.winRate)],
            ['盈亏比', rep.metrics.profitFactor != null ? rep.metrics.profitFactor.toFixed(2) : null],
            ['夏普', rep.metrics.sharpe],
            ['回合', rep.metrics.rounds],
            ['成交样本', trades.value.length],
          ],
        }
      : { title: '概要', header: ['说明'], rows: [['报告未返回']] },
  ]
  const CAP = 5000
  const list = trades.value.length > CAP ? trades.value.slice(0, CAP) : trades.value
  sections.push({
    title: trades.value.length > CAP ? `明细（已按 ${CAP} 行截断）` : '明细',
    header: ['时间', '代码', '方向', '价格', '数量', '金额', '盈亏', '理由'],
    rows: list.map((t) => [t.time, t.symbol, t.side, t.price, t.quantity, t.amount, t.pnl, t.reason]),
  })
  sections.push({
    title: '分标的',
    header: ['代码', '成交笔数', '买', '卖', '合计盈亏', '胜率', '均盈亏'],
    rows: symbolStats.value.map((s) => [s.symbol, s.fills, s.buys, s.sells, s.closedPnl, s.winRate, s.avgPnl]),
  })
  downloadCsv(`${safe(task.name || task.id) || '回测报告'}.csv`, sections)
}

function signedPct(v: number | null | undefined, digits = 2): string {
  if (v == null || !Number.isFinite(v)) return '—'
  return `${v > 0 ? '+' : ''}${ratioPct(v, digits)}`
}

function ddPct(v: number | null | undefined, digits = 2): string {
  if (v == null || !Number.isFinite(v)) return '—'
  return `-${ratioPct(Math.abs(v), digits)}`
}

async function load(force = false) {
  const seq = ++loadSeq
  loading.value = true
  error.value = ''
  const opts = { timeoutMs: 1200, fastFailIfOffline: !force }
  try {
    const [listRes, namesRes] = await Promise.all([
      withOfflineSettlement(() => listTasks(), opts),
      withOfflineSettlement(() => listStrategies(), opts),
    ])
    if (disposed || seq !== loadSeq) return
    if (listRes.ok) tasks.value = listRes.data
    if (namesRes.ok) {
      strategies.value = namesRes.data
      if (!form.value.strategy && namesRes.data[0]) form.value.strategy = namesRes.data[0].name
    }
    if (listRes.ok || namesRes.ok) {
      offline.value = false
      offlineReason.value = ''
    } else if (listRes.offline && namesRes.offline) {
      offline.value = true
      offlineReason.value = listRes.reason || namesRes.reason
    } else {
      offline.value = false
      error.value = !listRes.ok ? listRes.reason : !namesRes.ok ? namesRes.reason : ''
    }
  } finally {
    if (!disposed && seq === loadSeq) loading.value = false
  }
}

async function create() {
  hint.value = ''
  error.value = ''
  if (!form.value.strategy || !form.value.start || !form.value.end) {
    error.value = '请填写策略、开始和结束日期'
    return
  }
  const config: Record<string, unknown> = {
    strategy: form.value.strategy,
    freq: form.value.freq,
    start: form.value.start,
    end: form.value.end,
  }
  if (form.value.cash) config.initial_cash = Number(form.value.cash)
  const walkForward = form.value.kind === 'walkforward'
  let search
  if (walkForward) {
    const { trainDays, testDays, purgeDays, embargoDays } = form.value
    if (![trainDays, testDays].every((v) => Number.isSafeInteger(Number(v)) && Number(v) > 0)) {
      error.value = '训练窗和测试窗天数须为正整数'
      return
    }
    if (![purgeDays, embargoDays].every((v) => v.trim() && Number.isSafeInteger(Number(v)) && Number(v) >= 0)) {
      error.value = '隔离和禁入天数须为非负整数'
      return
    }
    // 窗口属于 SearchConfig。内置策略的全量网格超过服务端上限，按引擎种子抽样。
    search = {
      method: 'random',
      train_days: Number(trainDays),
      test_days: Number(testDays),
      purge_days: Number(purgeDays),
      embargo_days: Number(embargoDays),
    }
  }
  try {
    await createTask({
      kind: form.value.kind,
      name: form.value.name || `${walkForward ? 'WF ' : ''}${form.value.strategy} ${form.value.start}`,
      config,
      ...(search && { search }),
    })
    if (disposed) return
    hint.value = walkForward ? 'Walk-Forward 滚动前推任务已提交' : '任务已提交'
    await load()
  } catch (err) {
    if (!disposed) error.value = messageOf(err)
  }
}

async function openTask(task: TaskRow) {
  const seq = ++openTaskSeq
  selected.value = task
  report.value = null
  trades.value = []
  detail.value = null
  error.value = ''
  try {
    const [rep, rows, det] = await Promise.all([
      getReport(task.id),
      listTrades(task.id),
      getTask(task.id).catch(() => null),
    ])
    if (disposed || seq !== openTaskSeq) return
    report.value = rep
    trades.value = rows
    detail.value = det
  } catch (err) {
    if (!disposed && seq === openTaskSeq) error.value = messageOf(err)
  }
}

onMounted(() => {
  void load(false).then(() => {
    if (disposed || offline.value) return
    void getRegimeHistory({ days: 180 })
      .then((res) => {
        if (!disposed) regimeHistory.value = res.items
      })
      .catch(() => null)
  })
  timer = setInterval(() => {
    if (!disposed && hasActive.value) void load(false)
  }, 5000)
})

onBeforeUnmount(() => {
  disposed = true
  loadSeq += 1
  openTaskSeq += 1
  compareSeq += 1
  if (timer) clearInterval(timer)
})
</script>

<template>
  <div class="nt-page">
    <header class="nt-head bt-head">
      <div class="bt-head__left">
        <h1 class="nt-title">回测</h1>
        <NtHint text="支持单次回测与 Walk-Forward 滚动前推，内置 2–4 组运行对比、Monte Carlo 分位数、60D 夏普/Regime 三图同步、成交图钉直跳回放与出场分布归类。" />
        <span v-if="hasActive" class="active-hint" aria-live="polite">有任务运行中 · 5s 自动刷新</span>
      </div>
      <div class="bt-head__actions">
        <NtButton
          size="sm"
          variant="quiet"
          :disabled="compareIds.length < 2"
          data-testid="bt-compare-btn"
          @click="openCompareDrawer"
        >
          对比选中 ({{ compareIds.length }}/4)
        </NtButton>
        <NtButton size="sm" :loading="loading" @click="load(true)">{{ offline ? '手动重试' : '刷新' }}</NtButton>
      </div>
    </header>

    <div v-if="offline" class="nt-offline-state bt-offline" role="status" aria-live="polite">
      <div class="bt-offline__info">
        <span class="nt-offline-state__badge">离线待同步</span>
        <span class="nt-offline-state__meta">{{ offlineReason || '后端 admin 未连接，回测任务列表暂显示 —' }}</span>
      </div>
      <NtButton size="sm" variant="quiet" :loading="loading" @click="load(true)">手动重试</NtButton>
    </div>

    <form class="nt-form nt-panel" @submit.prevent="create">
      <div class="bt-kind-bar">
        <NtSegmented v-model="form.kind" :options="kindOptions" size="sm" aria-label="回测任务类型" />
      </div>
      <label><span>名称</span><NtInput v-model="form.name" /></label>
      <NtSelect
        v-if="strategySelectOptions.length"
        v-model="form.strategy"
        label="策略"
        :options="strategySelectOptions"
      />
      <label v-else><span>策略</span><NtInput v-model="form.strategy" placeholder="breakout_ref" mono /></label>
      <NtSelect v-model="form.freq" label="周期" :options="freqOptions" />
      <label><span>开始</span><NtInput v-model="form.start" placeholder="YYYY-MM-DD" mono /></label>
      <label><span>结束</span><NtInput v-model="form.end" placeholder="YYYY-MM-DD" mono /></label>
      <label><span>初始资金</span><NtInput v-model="form.cash" type="number" placeholder="默认" mono /></label>
      <template v-if="form.kind === 'walkforward'">
        <label><span>训练窗 (日)</span><NtInput v-model="form.trainDays" type="number" placeholder="120" mono /></label>
        <label><span>测试窗 (日)</span><NtInput v-model="form.testDays" type="number" placeholder="40" mono /></label>
        <label><span>Purge 隔离天</span><NtInput v-model="form.purgeDays" type="number" placeholder="3" mono /></label>
        <label><span>Embargo 禁入天</span><NtInput v-model="form.embargoDays" type="number" placeholder="2" mono /></label>
      </template>
      <NtButton variant="primary" @click="create">
        {{ form.kind === 'walkforward' ? '建立 WF 任务' : '建立任务' }}
      </NtButton>
    </form>
    <NtErrorGuide :error="error" />
    <p v-if="hint" class="nt-note" aria-live="polite">{{ hint }}</p>
    <ResearchJobs v-if="!offline && !loading" />

    <NtTable
      :columns="taskColumns"
      :rows="tasks as TaskRow[]"
      row-key="id"
      :empty="offline ? '离线待同步 — 后端恢复后点击右上角重试同步回测任务' : loading ? '同步回测任务中…' : '还没有回测任务——先用上方表单建一个，收益 / 回撤 / 胜率和每笔成交都会在这里展开'"
    >
      <template #cell-compare="{ row }">
        <NtButton
          size="sm"
          :variant="compareIds.includes(row.id) ? 'primary' : 'quiet'"
          :disabled="!compareIds.includes(row.id) && compareIds.length >= 4"
          :aria-pressed="compareIds.includes(row.id)"
          @click.stop="toggleCompare(row.id)"
        >
          {{ compareIds.includes(row.id) ? '已选' : '选' }}
        </NtButton>
      </template>
      <template #cell-name="{ row }">{{ row.name || row.id }}</template>
      <template #cell-kind="{ row }">
        <NtBadge :tone="row.kind.toLowerCase().includes('walk') ? 'ai' : 'neutral'">
          {{ row.kind.toLowerCase().includes('walk') ? 'WF' : '单次' }}
        </NtBadge>
      </template>
      <template #cell-strategy="{ row }">{{ row.strategy }} · {{ row.freq }}</template>
      <template #cell-status="{ row }">
        <span>{{ taskStatus(row) }}</span>
        <span v-if="isActiveTask(row) && row.progress != null" class="task-progress">
          <i class="task-progress__track"><i class="task-progress__bar" :style="{ width: `${Math.min(100, Math.max(0, row.progress * 100))}%` }"></i></i>
          <em>{{ progressText(row) }}</em>
        </span>
      </template>
      <template #cell-totalReturn="{ value }">{{ ratioPct(value) }}</template>
      <template #cell-maxDrawdown="{ value }">{{ ratioPct(value) }}</template>
      <template #cell-winRate="{ value }">{{ ratioPct(value) }}</template>
      <template #cell-actions="{ row }">
        <NtButton size="sm" @click="openTask(row)">报告</NtButton>
      </template>
    </NtTable>

    <section v-if="selected" class="nt-panel">
      <div class="report-head">
        <h2 class="nt-panel__title">报告 · {{ selected.name || selected.id }}</h2>
        <div class="report-head__actions">
          <NtButton size="sm" variant="quiet" @click="exportMdSnapshot">导出 MD</NtButton>
          <NtButton size="sm" variant="quiet" @click="exportPngSnapshot">导出 PNG</NtButton>
          <NtButton size="sm" @click="exportCsv">导出 CSV</NtButton>
        </div>
      </div>

      <!-- W8b 结果页六步重排：步骤序固定（结论→信任条→假设→曲线→交易明细→原始参数），缺步灰显不蒸发（R-UI-23） -->
      <section class="bt-step" data-step="conclusion">
        <h3 class="bt-step__title">① 结论</h3>
        <div v-if="report" class="nt-cards report">
          <NtStatCard label="总收益" :value="ratioPct(report.metrics.totalReturn)" :sub="rangeText" />
          <NtStatCard label="年化" :value="ratioPct(report.metrics.annualReturn)" :sub="rangeText" />
          <NtStatCard label="最大回撤" :value="ratioPct(report.metrics.maxDrawdown)" />
          <NtStatCard label="胜率" :value="ratioPct(report.metrics.winRate)" :sub="sampleText" />
          <NtStatCard
            label="盈亏比"
            :value="report.metrics.profitFactor != null ? report.metrics.profitFactor.toFixed(2) : '—'"
            sub="总盈利 / 总亏损"
          />
          <NtStatCard label="夏普" :value="report.metrics.sharpe?.toFixed(2) ?? '—'" sub="按区间成交与净值" />
          <NtStatCard label="回合" :value="report.metrics.rounds != null ? String(report.metrics.rounds) : '—'" :sub="sampleText" />
        </div>
        <NtMissing v-else label="报告未返回" />
        <p v-for="(line, index) in report?.warnings || []" :key="index" class="nt-note">{{ line }}</p>
      </section>

      <!-- W4-E 机构级 28 项指标与 5 态 Regime 热力矩阵（独立于六步 data-step 锁序） -->
      <div class="bt-inst">
        <InstitutionalMetricsStrip :snapshot="institutionalSnapshot" :offline="offline" compact />
      </div>

      <section class="bt-step" data-step="trust">
        <NtTrustBar :bar="detail?.trustBar ?? null" title="② 信任条" />

        <!-- Step ② 真实 Monte Carlo 重采样分位数与尾部风险 -->
        <div v-if="report?.monteCarlo" class="bt-mc" data-testid="bt-monte-carlo">
          <header class="bt-mc__head">
            <span class="bt-mc__title">Monte Carlo 重采样分位数</span>
            <span class="bt-mc__meta mono">
              {{ report.monteCarlo.runs ?? '—' }} 次 · 块长 {{ report.monteCarlo.block ?? '—' }} · {{ report.monteCarlo.method || 'Politis-Romano' }}
            </span>
          </header>
          <div class="bt-mc__grid">
            <div class="bt-mc__cell">
              <span class="bt-mc__k">收益 P5 / P50 / P95</span>
              <span class="bt-mc__v mono">
                <em :class="pnlClass(report.monteCarlo.returnP5)">{{ signedPct(report.monteCarlo.returnP5, 1) }}</em>
                <small>/</small>
                <em :class="pnlClass(report.monteCarlo.returnP50)">{{ signedPct(report.monteCarlo.returnP50, 1) }}</em>
                <small>/</small>
                <em :class="pnlClass(report.monteCarlo.returnP95)">{{ signedPct(report.monteCarlo.returnP95, 1) }}</em>
              </span>
            </div>
            <div class="bt-mc__cell">
              <span class="bt-mc__k">回撤 CVaR 95%</span>
              <span class="bt-mc__v mono down">{{ ddPct(report.monteCarlo.drawdownCVaR95, 2) }}</span>
            </div>
            <div class="bt-mc__cell">
              <span class="bt-mc__k">亏损概率 LossProb</span>
              <span class="bt-mc__v mono">{{ report.monteCarlo.lossProb != null ? ratioPct(report.monteCarlo.lossProb, 1) : '—' }}</span>
            </div>
            <div class="bt-mc__cell">
              <span class="bt-mc__k">
                破阈概率 DDBreach<template v-if="report.monteCarlo.ddThreshold != null"> (&gt;{{ ratioPct(Math.abs(report.monteCarlo.ddThreshold), 0) }})</template>
              </span>
              <span class="bt-mc__v mono">{{ report.monteCarlo.ddBreach != null ? ratioPct(report.monteCarlo.ddBreach, 1) : '—' }}</span>
            </div>
          </div>
        </div>
        <p v-else-if="report" class="bt-mc__absent mono">Monte Carlo 重采样分位数：报告未下发（—）</p>
      </section>

      <section class="bt-step" data-step="assumptions">
        <h3 class="bt-step__title">③ 假设</h3>
        <div class="bt-assume__grid">
          <div v-for="i in 8" :key="i" class="bt-assume__cell" :data-slot="`assume-${i}`">
            <span v-if="assumptionAt(i)" class="bt-assume__text">{{ assumptionAt(i) }}</span>
            <NtMissing v-else :label="words.undeclared" />
          </div>
        </div>
      </section>

      <section class="bt-step" data-step="curve">
        <div class="bt-step__bar">
          <h3 class="bt-step__title">④ 净值曲线（含水下回撤 + 60D 夏普/Regime + 成交图钉）</h3>
          <span class="bt-step__hint mono">点击图上成交图钉直跳 K 线回放</span>
        </div>
        <NtEquityCurve
          v-if="report"
          :points="report.equity"
          :ribbon="equityRibbon"
          :show-rolling-sharpe="true"
          :trade-pins="equityTradePins"
          height="320px"
          @select-trade="onSelectEquityTradePin"
        />
        <NtMissing v-else label="曲线未返回" />
      </section>

      <section ref="tradesStep" class="bt-step" data-step="trades" tabindex="-1">
        <div class="bt-step__bar">
          <h3 class="bt-step__title">⑤ 交易明细</h3>
          <NtSegmented v-model="tradesTab" :options="tradesTabOptions" size="sm" />
        </div>
        <NtTable
          v-if="tradesTab === 'fills'"
          :columns="tradeColumns"
          :rows="enrichedTrades"
          :row-key="'seq'"
          clickable
          empty="该区间无成交——策略未触发任何交易"
          @row-click="openReplay"
        >
          <template #cell-price="{ value }">{{ price(value) }}</template>
          <template #cell-amount="{ value }">{{ amount(value) }}</template>
          <template #cell-pnl="{ value }">{{ signed(value) }}</template>
          <template #cell-decisionId="{ row }">
            <button
              v-if="row.decisionId != null || row.signalId != null"
              type="button"
              class="dec-chip mono"
              @click.stop="openDecisionSnapshot(row)"
            >
              {{ row.decisionId != null ? `D#${row.decisionId}` : `S#${row.signalId}` }}
            </button>
            <span v-else class="t3">—</span>
          </template>
          <template #cell-replay="{ row }">
            <NtButton size="sm" variant="quiet" @click.stop="openReplay(row, $event)">回放</NtButton>
          </template>
        </NtTable>
        <NtTable
          v-else-if="tradesTab === 'symbols'"
          :columns="symbolColumns"
          :rows="symbolStats as SymbolRow[]"
          row-key="symbol"
          clickable
          empty="该区间无成交——无法聚合分标的统计"
          @row-click="openSymbolReplay"
        >
          <template #cell-closedPnl="{ value }">{{ signed(value) }}</template>
          <template #cell-winRate="{ value }">{{ ratioPct(value) }}</template>
          <template #cell-avgPnl="{ value }">{{ signed(value) }}</template>
        </NtTable>
        <div v-else class="bt-exits" data-testid="bt-exit-dist">
          <p class="bt-exits__note">
            说明：基于成交理由文本的启发式归类（非结构化枚举）；无法匹配止损/止盈/时间/风控关键词的记录显式归入「未归类」。
          </p>
          <NtTable
            :columns="exitColumns"
            :rows="exitStats as ExitRow[]"
            row-key="bucket"
            empty="该区间无出场成交记录——无法统计出场分布"
          >
            <template #cell-share="{ value }">{{ ratioPct(value, 1) }}</template>
            <template #cell-winRate="{ value }">{{ ratioPct(value, 1) }}</template>
            <template #cell-closedPnl="{ value }">{{ signed(value) }}</template>
            <template #cell-avgPnl="{ value }">{{ signed(value) }}</template>
          </NtTable>
        </div>
      </section>

      <section class="bt-step" data-step="params">
        <h3 class="bt-step__title">⑥ 原始参数</h3>
        <pre v-if="configText" class="bt-params">{{ configText }}</pre>
        <NtMissing v-else :label="words.undeclared" />
      </section>
    </section>

    <!-- 2–4 组回测运行对比弹窗 -->
    <NtModal
      :open="compareOpen"
      width="980px"
      title="回测运行对比 (2–4 组)"
      @update:open="compareOpen = $event"
    >
      <div class="cmp" data-testid="bt-compare-drawer">
        <p v-if="compareLoading" class="bt-mc__absent" aria-live="polite">正在加载所选回测报告…</p>
        <p v-else-if="compareError" class="cmp__err" role="alert">{{ compareError }}</p>
        <template v-else-if="compareRuns.length">
          <div v-if="compareChartOption" class="cmp__chart">
            <NtEChart :option="compareChartOption" height="220px" />
          </div>
          <div class="cmp__scroll">
            <table class="cmp__tbl" aria-label="回测对比指标表">
              <thead>
                <tr>
                  <th scope="col">指标</th>
                  <th v-for="run in compareRuns" :key="run.task.id" scope="col" class="r">
                    {{ run.task.name || run.task.id }}
                  </th>
                </tr>
              </thead>
              <tbody>
                <tr>
                  <td>策略 / 周期</td>
                  <td v-for="run in compareRuns" :key="run.task.id" class="r mono">{{ run.task.strategy }} · {{ run.task.freq }}</td>
                </tr>
                <tr>
                  <td>总收益</td>
                  <td v-for="run in compareRuns" :key="run.task.id" class="r mono" :class="pnlClass(run.report?.metrics.totalReturn ?? run.task.totalReturn)">
                    {{ signedPct(run.report?.metrics.totalReturn ?? run.task.totalReturn) }}
                  </td>
                </tr>
                <tr>
                  <td>年化收益</td>
                  <td v-for="run in compareRuns" :key="run.task.id" class="r mono" :class="pnlClass(run.report?.metrics.annualReturn ?? null)">
                    {{ signedPct(run.report?.metrics.annualReturn) }}
                  </td>
                </tr>
                <tr>
                  <td>最大回撤</td>
                  <td v-for="run in compareRuns" :key="run.task.id" class="r mono down">
                    {{ ddPct(run.report?.metrics.maxDrawdown ?? run.task.maxDrawdown) }}
                  </td>
                </tr>
                <tr>
                  <td>夏普比率</td>
                  <td v-for="run in compareRuns" :key="run.task.id" class="r mono">
                    {{ run.report?.metrics.sharpe != null ? run.report.metrics.sharpe.toFixed(2) : '—' }}
                  </td>
                </tr>
                <tr>
                  <td>胜率 / 盈亏比</td>
                  <td v-for="run in compareRuns" :key="run.task.id" class="r mono">
                    {{ ratioPct(run.report?.metrics.winRate ?? run.task.winRate, 1) }}
                    /
                    {{ run.report?.metrics.profitFactor != null ? run.report.metrics.profitFactor.toFixed(2) : '—' }}
                  </td>
                </tr>
                <tr>
                  <td>MC P50 / CVaR95</td>
                  <td v-for="run in compareRuns" :key="run.task.id" class="r mono">
                    {{ signedPct(run.report?.monteCarlo?.returnP50, 1) }}
                    /
                    {{ ddPct(run.report?.monteCarlo?.drawdownCVaR95, 1) }}
                  </td>
                </tr>
              </tbody>
            </table>
          </div>
        </template>
      </div>
    </NtModal>

    <!-- B1：交易回放弹窗 -->
    <TradeReplayModal
      :open="replayOpen"
      :trades="trades"
      :index="replayIndex"
      @update:open="onReplayToggle"
      @update:index="replayIndex = $event"
    />

    <!-- W4-E：历史 decision_id AI 决策快照钻取弹窗 -->
    <DecisionSnapshotModal
      :open="snapshotOpen"
      :seed="snapshotSeed"
      :can-inspect="hasActivePinia"
      @update:open="snapshotOpen = $event"
      @inspect-symbol="inspectSnapshotSymbol"
    />
  </div>
</template>

<style scoped>
.bt-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  min-height: 36px;
  flex-wrap: nowrap;
}

.bt-head__left {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
}

.bt-head__actions {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex-shrink: 0;
}

.bt-kind-bar {
  display: flex;
  align-items: center;
  align-self: end;
}

.report {
  margin-bottom: 0;
}

.report-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  min-height: 36px;
  flex-wrap: nowrap;
}

.report-head__actions {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex-shrink: 0;
}

.bt-inst {
  margin-top: 12px;
}

.bt-offline {
  flex-direction: row;
  justify-content: space-between;
  padding: 8px 12px;
  text-align: left;
}

.bt-offline__info {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.bt-step__bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
}

.bt-step__hint {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.bt-step:focus {
  outline: none;
}

.bt-step:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.bt-step {
  display: flex;
  flex-direction: column;
  gap: 8px;
  margin-top: 12px;
}

.bt-step__title {
  margin: 0;
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  color: var(--nt-text-2);
}

.bt-mc {
  display: grid;
  gap: 8px;
  padding: 10px 12px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-bg);
}

.bt-mc__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  flex-wrap: wrap;
}

.bt-mc__title {
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  color: var(--nt-text-2);
}

.bt-mc__meta,
.bt-mc__absent {
  margin: 0;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.bt-mc__grid {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 1px;
  background: var(--nt-border-1);
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  overflow: hidden;
}

@media (max-width: 720px) {
  .bt-mc__grid {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}

.bt-mc__cell {
  display: grid;
  gap: 4px;
  padding: 8px 10px;
  background: var(--nt-data-inset, var(--nt-bg-0));
}

.bt-mc__k {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.bt-mc__v {
  font-size: var(--nt-fs-body);
  font-weight: 600;
  color: var(--nt-text-1);
}

.bt-mc__v em {
  font-style: normal;
}

.bt-mc__v small {
  margin: 0 2px;
  color: var(--nt-text-3);
}

.bt-assume__grid {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 8px;
}

@media (max-width: 1024px) {
  .bt-assume__grid {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}

@media (max-width: 600px) {
  .bt-assume__grid {
    grid-template-columns: minmax(0, 1fr);
  }
}

.bt-assume__cell {
  min-width: 0;
  padding: 8px;
  background: var(--nt-bg-2, var(--nt-bg-1));
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
}

.bt-assume__text {
  font-size: var(--nt-fs-micro);
  line-height: 1.5;
  color: var(--nt-text-2);
}

.bt-exits {
  display: grid;
  gap: 8px;
}

.bt-exits__note {
  margin: 0;
  padding: 6px 10px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-inset, var(--nt-bg-0));
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.bt-params {
  margin: 0;
  max-height: 180px;
  overflow: auto;
  padding: 8px 12px;
  font-family: var(--nt-font-mono);
  font-size: var(--nt-fs-micro);
  line-height: 1.5;
  color: var(--nt-text-2);
  background: var(--nt-bg-2, var(--nt-bg-1));
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  white-space: pre-wrap;
  word-break: break-all;
}

.cmp {
  display: grid;
  gap: 12px;
}

.cmp__err {
  margin: 0;
  font-size: var(--nt-fs-caption);
  color: var(--nt-danger);
}

.cmp__chart {
  padding: 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-bg);
}

.cmp__scroll {
  overflow-x: auto;
}

.cmp__tbl {
  width: 100%;
  border-collapse: collapse;
  font-size: var(--nt-fs-caption);
}

.cmp__tbl th,
.cmp__tbl td {
  padding: 6px 10px;
  border-bottom: 1px solid var(--nt-border-1);
  white-space: nowrap;
}

.cmp__tbl th {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  text-align: left;
  border-bottom: 1px solid var(--nt-border-2);
}

.cmp__tbl .r {
  text-align: right;
}

.active-hint {
  font-size: var(--nt-fs-caption);
  color: var(--nt-accent);
  white-space: nowrap;
}

.task-progress {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  margin-left: 8px;
}

.task-progress__track {
  display: inline-block;
  width: 72px;
  height: 3px;
  background: var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  overflow: hidden;
}

.task-progress__bar {
  display: block;
  height: 100%;
  background: var(--nt-accent);
}

.task-progress em {
  font-style: normal;
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.dec-chip {
  display: inline-flex;
  align-items: center;
  height: 22px;
  padding: 0 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-ai-border);
  background: var(--nt-ai-soft);
  color: var(--nt-ai);
  font-size: var(--nt-fs-micro);
  cursor: pointer;
  white-space: nowrap;
}

.dec-chip:hover {
  filter: brightness(1.12);
}

.dec-chip:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

.up {
  color: var(--nt-up);
}

.down {
  color: var(--nt-down);
}

.t3 {
  color: var(--nt-text-3);
}
</style>
