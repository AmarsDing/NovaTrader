<script setup lang="ts">
/**
 * 四层全天候资金策略矩阵 & 免税 ETF 轮动 / 底仓 T+0 & 14:52 国债逆回购面板（Wave 2 Track D）：
 * - 调用 fetchPortfolioMatrix()、fetchEtfRotation()、fetchIntradayT0()；
 * - 支持周度「风险平价 × 60日卡玛 × 低相关 × 拥挤度折价」一键重配（rebalanceMatrixWeights，单子策略硬上限 ≤35%）；
 * - 桥接重配与 ETF 轮动结果至 PortfolioPreview.vue 离散 A 股整手 / T+1 影子模拟（inline NtModal + @simulate-preview，零 Dock 弹出）；
 * - 支持 14:52–15:25 尾盘 GC001/R-001 逆回购干跑预览（previewCashRepoPlan）；
 * - 双层 34px .nt-card-head + 28px .nt-card-subbar，接入 offline-guard，严格遵守「没取到 ≠ 0」。
 */
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { getArenaLeaderboard, type ArenaEntry } from '@/api/arena'
import {
  fetchEtfRotation,
  fetchIntradayT0,
  fetchPortfolioMatrix,
  rebalanceMatrixWeights,
  type EtfEvalRow,
  type EtfRotationStatus,
  type IntradayT0Status,
  type LayerBudgetRow,
  type PortfolioMatrixSnapshot,
  type RebalanceMatrixResult,
  type RebalanceStrategyInput,
} from '@/api/deep'
import { previewCashRepoPlan } from '@/api/hitl'
import { getQuote } from '@/api/market'
import SymbolName from '@/display/SymbolName.vue'
import NtBadge, { type BadgeTone } from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtHint from '@/ui/NtHint.vue'
import NtMissing from '@/ui/NtMissing.vue'
import NtModal from '@/ui/NtModal.vue'
import { useToast } from '@/ui/useToast'
import { useAuthStore } from '@/stores/auth'
import { useRegimeStore } from '@/stores/regime'
import { asList, compactAmount, messageOf, num, pick, ratioPct, type RawRecord } from '@/utils/format'
import { withOfflineSettlement, type SettlementStatus } from '@/utils/offline-guard'
import PortfolioPreview from '@/view/PortfolioPreview.vue'
import type { MatrixRebalanceBridge } from '@/view/risk-scenario'

interface CanonicalLayerSpec {
  id: string
  shortName: string
  bandLabel: string
  bandMin: number
  bandMax: number
  addsOvernightBeta: boolean
}

const CANONICAL_LAYERS: CanonicalLayerSpec[] = [
  { id: 'core_multi_factor', shortName: '层A · 核心多因子', bandLabel: '45–55%', bandMin: 0.45, bandMax: 0.55, addsOvernightBeta: true },
  { id: 'satellite_short', shortName: '层B · 超短线卫星', bandLabel: '20–30%', bandMin: 0.2, bandMax: 0.3, addsOvernightBeta: true },
  { id: 'etf_rotation', shortName: '层C · 免税ETF轮动', bandLabel: '15–25%', bandMin: 0.15, bandMax: 0.25, addsOvernightBeta: true },
  { id: 'intraday_t0_cash_repo', shortName: '层D · T+0 & 逆回购', bandLabel: '零隔夜Beta', bandMin: 0, bandMax: 1, addsOvernightBeta: false },
]

interface RepoLegPreview {
  symbol: string
  grossRatePct: number | null
  netAnnualizedPct: number | null
  interestDays: number | null
  notionalCny: number | null
  estimatedNetProfit: number | null
}

interface CashRepoPreview {
  tradeDate: string
  dryRun: boolean
  skippedReason: string
  availableCash: number | null
  reserveBuffer: number | null
  deployableCash: number | null
  interestDays: number | null
  totalNotional: number | null
  totalNetProfit: number | null
  legs: RepoLegPreview[]
}

const props = withDefaults(
  defineProps<{
    book?: 'SIM' | 'LIVE' | string
    compactOffline?: boolean
  }>(),
  { book: 'SIM', compactOffline: false },
)

const emit = defineEmits<{
  (e: 'loaded', snapshot: PortfolioMatrixSnapshot): void
  (e: 'simulate-preview', bridge: MatrixRebalanceBridge): void
}>()

const auth = useAuthStore()
const regime = useRegimeStore()
const toast = useToast()

const status = ref<SettlementStatus>('idle')
const offlineReason = ref('')
const errorText = ref('')
const activeSubTab = ref<'etf' | 't0repo' | 'weights'>('etf')
const simModalOpen = ref(false)

const CASH_REPO_SKIP_LABELS: Record<string, string> = {
  outside_repo_window: '当前不在 14:52–15:25 尾盘国债逆回购窗口内',
  quotes_unavailable: '暂未获取到 204001.SH / 131810.SZ 实时逆回购利率报价',
  insufficient_idle_cash: '扣除预留缓冲后可用闲置现金不足 1,000 元最低出借门槛',
  cash_repo_disabled: '尾盘自动国债逆回购策略当前未启用',
  net_yield_below_threshold: '扣费后等效年化净收益率低于最低出借门槛',
  below_minimum_lot: '剩余可出借资金不足单笔最小申报单位',
  invalid_available_cash: '可用现金读数缺失或无效，暂不测算',
}

function cashRepoSkipLabel(code: string): string {
  const key = (code || '').trim().toLowerCase()
  if (!key) return ''
  return CASH_REPO_SKIP_LABELS[key] || `暂未生成出借计划（${code}）`
}

const matrix = ref<PortfolioMatrixSnapshot | null>(null)
const etf = ref<EtfRotationStatus | null>(null)
const t0 = ref<IntradayT0Status | null>(null)
const arenaEntries = ref<ArenaEntry[]>([])
const repoPreview = ref<CashRepoPreview | null>(null)
const repoBusy = ref(false)
const rebalanceBusy = ref(false)
const rebalanced = ref<RebalanceMatrixResult | null>(null)

let ctrl: AbortController | null = null

function parseRepoPreview(raw: RawRecord): CashRepoPreview {
  return {
    tradeDate: pick<string>(raw, 'trade_date', 'tradeDate') || '',
    dryRun: raw.dry_run !== undefined ? Boolean(raw.dry_run) : true,
    skippedReason: pick<string>(raw, 'skipped_reason', 'skippedReason') || '',
    availableCash: num(pick(raw, 'available_cash', 'availableCash')),
    reserveBuffer: num(pick(raw, 'reserve_buffer', 'reserveBuffer')),
    deployableCash: num(pick(raw, 'deployable_cash', 'deployableCash')),
    interestDays: num(pick(raw, 'interest_days', 'interestDays')),
    totalNotional: num(pick(raw, 'total_notional', 'totalNotional')),
    totalNetProfit: num(pick(raw, 'total_net_profit', 'totalNetProfit')),
    legs: asList<RawRecord>(raw, 'legs').map((leg) => ({
      symbol: pick<string>(leg, 'symbol') || '',
      grossRatePct: num(pick(leg, 'gross_rate_pct', 'grossRatePct')),
      netAnnualizedPct: num(pick(leg, 'net_annualized_pct', 'netAnnualizedPct')),
      interestDays: num(pick(leg, 'interest_days', 'interestDays')),
      notionalCny: num(pick(leg, 'notional_cny', 'notionalCny')),
      estimatedNetProfit: num(pick(leg, 'estimated_net_cny', 'estimatedNetProfit')),
    })),
  }
}

const layerRows = computed(() => {
  const byId = new Map<string, LayerBudgetRow>()
  for (const row of matrix.value?.budget.layers ?? []) {
    byId.set(row.id, row)
  }
  return CANONICAL_LAYERS.map((spec) => {
    const live = byId.get(spec.id)
    const bandMin = live?.bandMin ?? spec.bandMin
    const bandMax = live?.bandMax ?? spec.bandMax
    const policy = live?.policyWeight ?? null
    const eff = live?.effectiveWeight ?? null
    const cny = live?.effectiveCny ?? null
    const delta = policy != null && eff != null ? eff - policy : null
    const inBand = eff != null && (!spec.addsOvernightBeta || (eff >= bandMin - 0.001 && eff <= bandMax + 0.001))
    return {
      ...spec,
      bandMin,
      bandMax,
      policy,
      eff,
      cny,
      delta,
      inBand,
      notes: live?.notes ?? [],
    }
  })
})

const topEtfRows = computed<EtfEvalRow[]>(() => {
  const rows = etf.value?.result?.rows ?? []
  if (!rows.length) return []
  const selected = rows.filter((r) => r.selected)
  if (selected.length) return selected.slice(0, 3)
  return [...rows]
    .filter((r) => !r.filtered && r.trendScore != null)
    .sort((a, b) => (b.trendScore ?? -Infinity) - (a.trendScore ?? -Infinity))
    .slice(0, 3)
})

const activeWeights = computed(() => rebalanced.value ?? matrix.value?.activeAllocation ?? null)

const bridgePayload = computed<MatrixRebalanceBridge>(() => {
  const etfLayerWeight =
    matrix.value?.budget.layers.find((l) => l.id === 'etf_rotation')?.effectiveWeight ?? null
  // 层权重没取到就不给标的目标：以前按 20% 猜，模拟调仓会算出一张凭空的单子。
  const symbolTargets = (etfLayerWeight == null ? [] : topEtfRows.value)
    .filter((r) => r.selected && r.targetWeight != null && r.targetWeight > 0)
    .map((r) => ({
      symbol: r.symbol,
      targetWeight: r.targetWeight! * (etfLayerWeight ?? 0),
      referencePrice: r.lastClose,
    }))
  return {
    asOf: activeWeights.value?.asOf || matrix.value?.asOf || '',
    book: props.book === 'LIVE' ? 'LIVE' : 'SIM',
    totalEquity: matrix.value?.budget.totalEquity ?? null,
    cashReserveCny: matrix.value?.budget.cashReserveCny ?? null,
    allocation: activeWeights.value,
    layers: matrix.value?.budget.layers ?? [],
    symbolTargets: symbolTargets.length ? symbolTargets : undefined,
  }
})

function openDiscreteSimulation() {
  emit('simulate-preview', bridgePayload.value)
  simModalOpen.value = true
}

/** 构造周度重配真实策略输入：优先沿用 activeAllocation（保留非 inactive 的活跃态），缺失时由赛马榜真实指标补全，绝不编造参数 */
const rebalanceCandidates = computed<RebalanceStrategyInput[]>(() => {
  const existing = activeWeights.value?.weights ?? []
  if (existing.length > 0) {
    return existing.map((w) => ({
      strategy_id: w.strategyId,
      name: w.name,
      layer: w.layer,
      active: w.excludedReason !== 'inactive',
      annualized_vol: w.annualizedVol,
      calmar_60d: w.calmar60d,
      mean_pairwise_corr: w.meanCorr,
      crowding_discount: w.crowdingDiscount,
    }))
  }
  const fromArena: RebalanceStrategyInput[] = []
  for (const entry of arenaEntries.value) {
    if (!entry.id) continue
    const inferredVol =
      entry.annualReturn != null &&
      entry.sharpe != null &&
      Number.isFinite(entry.annualReturn) &&
      Number.isFinite(entry.sharpe) &&
      Math.abs(entry.sharpe) > 1e-6
        ? Math.abs(entry.annualReturn / entry.sharpe)
        : null
    const validVol = inferredVol != null && Number.isFinite(inferredVol) && inferredVol > 0 ? inferredVol : null
    if (validVol == null && entry.calmar == null) continue
    fromArena.push({
      strategy_id: entry.id,
      name: entry.title || entry.name || entry.id,
      active: true,
      annualized_vol: validVol,
      calmar_60d: entry.calmar,
    })
  }
  return fromArena
})

const canRebalance = computed(() => rebalanceCandidates.value.length > 0)
const rebalanceDisabledReason = computed(() => {
  if (auth.isViewer()) return '观察者无权执行周度重配'
  if (status.value === 'offline') return '后端离线，无法执行周度重配'
  if (!canRebalance.value) return '暂无已核验的策略波动率/卡玛样本，暂不可执行周度重配'
  return ''
})

const statusBadge = computed<{ label: string; tone: BadgeTone }>(() => {
  if (status.value === 'offline') return { label: '后端离线', tone: 'warn' }
  if (status.value === 'error') return { label: '取数异常', tone: 'danger' }
  if (!matrix.value) return { label: '待核对', tone: 'neutral' }
  if (matrix.value.dataStatus === 'verified' && matrix.value.budget.dataComplete) {
    return { label: '已核验', tone: 'neutral' }
  }
  return { label: '部分未核', tone: 'warn' }
})

const etfModeLabel = computed(() => {
  const mode = (etf.value?.result?.mode || matrix.value?.etfRotationMode || '').toLowerCase()
  if (mode === 'awaiting_market_data' || etf.value?.dataStatus === 'awaiting_market_data') return '待行情同步'
  if (!mode) return '—'
  if (etf.value?.result?.defenseMode || mode.includes('defen')) return '国债/黄金防御'
  if (mode.includes('offen') || mode.includes('momentum') || mode.includes('trend')) return '动量风险平价'
  return mode
})

function pctOrDash(v: number | null | undefined, digits = 1): string {
  if (v == null || !Number.isFinite(v)) return '—'
  return ratioPct(v, digits)
}

function signedPp(v: number | null | undefined): string {
  if (v == null || !Number.isFinite(v)) return '—'
  const sign = v > 0 ? '+' : ''
  return `${sign}${(v * 100).toFixed(1)}pp`
}

function barWidth(v: number | null): string {
  if (v == null || !Number.isFinite(v) || v <= 0) return '0%'
  return `${Math.min(100, Math.max(2, Math.round(v * 100)))}%`
}

async function load(forceRetry = false): Promise<void> {
  ctrl?.abort()
  ctrl = new AbortController()
  const signal = ctrl.signal

  status.value = 'loading'
  offlineReason.value = ''
  errorText.value = ''

  const settleOpts = { timeoutMs: 3500, fastFailIfOffline: !forceRetry, signal }
  const account = props.book === 'LIVE' ? 'LIVE' : 'SIM'

  const [mRes, eRes, tRes, arenaRes] = await Promise.all([
    withOfflineSettlement(
      (sig) => fetchPortfolioMatrix({ account, regime: regime.stage || undefined }, { signal: sig }),
      settleOpts,
    ),
    withOfflineSettlement((sig) => fetchEtfRotation({ signal: sig }), settleOpts),
    withOfflineSettlement((sig) => fetchIntradayT0({ account }, { signal: sig }), settleOpts),
    withOfflineSettlement(() => getArenaLeaderboard('strategy'), settleOpts),
  ])

  if (signal.aborted) return

  if (mRes.ok) {
    matrix.value = mRes.data
    if (mRes.data.activeAllocation) {
      rebalanced.value = mRes.data.activeAllocation
    }
    emit('loaded', mRes.data)
  } else {
    matrix.value = null
  }
  etf.value = eRes.ok ? eRes.data : null
  t0.value = tRes.ok ? tRes.data : null
  arenaEntries.value = arenaRes.ok ? arenaRes.data.entries : []

  if (mRes.ok || eRes.ok || tRes.ok) {
    status.value = 'ready'
    return
  }

  if (mRes.offline || eRes.offline || tRes.offline) {
    status.value = 'offline'
    offlineReason.value = mRes.reason || eRes.reason || tRes.reason
  } else {
    status.value = 'error'
    errorText.value = mRes.reason || eRes.reason || tRes.reason || '四层资金矩阵暂未返回'
  }
}

async function runWeeklyRebalance(): Promise<void> {
  if (auth.isViewer() || rebalanceBusy.value) return
  const strategies = rebalanceCandidates.value
  if (!strategies.length) {
    toast.warn('暂无可重配策略指标', '当前尚未获取到带真实波动率/卡玛指标的策略样本，已拦截空重配请求。')
    return
  }
  rebalanceBusy.value = true
  try {
    const res = await withOfflineSettlement(
      (sig) => rebalanceMatrixWeights({ strategies, max_single_weight: 0.35 }, { signal: sig }),
      { timeoutMs: 5000, fastFailIfOffline: false },
    )
    if (res.ok) {
      rebalanced.value = res.data
      if (matrix.value) {
        matrix.value = { ...matrix.value, activeAllocation: res.data }
      }
      activeSubTab.value = 'weights'
      toast.success(
        '周度动态配权已演算',
        `合格策略 ${res.data.eligibleCount ?? '—'} 个 · 已配 ${pctOrDash(res.data.totalAllocatedWeight)}`,
      )
    } else if (res.offline) {
      status.value = 'offline'
      offlineReason.value = res.reason
      toast.warn('后端离线，暂无法执行周度重配', res.reason)
    } else {
      toast.error('周度重配失败', res.reason)
    }
  } catch (err) {
    toast.error('周度重配失败', messageOf(err))
  } finally {
    rebalanceBusy.value = false
  }
}

async function runCashRepoPreview(): Promise<void> {
  if (repoBusy.value) return
  repoBusy.value = true
  try {
    const [gcRes, r001Res] = await Promise.all([
      withOfflineSettlement(() => getQuote('204001.SH'), { timeoutMs: 2000, fastFailIfOffline: false }),
      withOfflineSettlement(() => getQuote('131810.SZ'), { timeoutMs: 2000, fastFailIfOffline: false }),
    ])
    const quotes: Record<string, number> = {}
    if (gcRes.ok && Number.isFinite(gcRes.data.last) && gcRes.data.last > 0) {
      quotes.gc001_rate_pct = gcRes.data.last
    }
    if (r001Res.ok && Number.isFinite(r001Res.data.last) && r001Res.data.last > 0) {
      quotes.r001_rate_pct = r001Res.data.last
    }

    const res = await withOfflineSettlement(
      () =>
        previewCashRepoPlan({
          account: props.book === 'LIVE' ? 'LIVE' : 'SIM',
          quotes: Object.keys(quotes).length ? quotes : undefined,
        }),
      { timeoutMs: 3500, fastFailIfOffline: false },
    )
    if (res.ok) {
      repoPreview.value = parseRepoPreview(res.data)
      activeSubTab.value = 't0repo'
      const skipMsg = cashRepoSkipLabel(repoPreview.value.skippedReason)
      toast.success('14:52 逆回购干跑已更新', skipMsg || 'GC001 / R-001 拆单已测算')
    } else if (res.offline) {
      offlineReason.value = res.reason
      toast.warn('后端离线，逆回购预览未返回', res.reason)
    } else {
      toast.error('逆回购干跑失败', res.reason)
    }
  } finally {
    repoBusy.value = false
  }
}

watch(
  () => props.book,
  () => {
    // 两个账本的配权、持仓互不相干，新数据到之前不留旧账本的。
    matrix.value = null
    rebalanced.value = null
    t0.value = null
    repoPreview.value = null
    void load(false)
  },
)

onMounted(() => {
  void load(false)
})

onBeforeUnmount(() => {
  ctrl?.abort()
  ctrl = null
})

defineExpose({ load })
</script>

<template>
  <section class="pm nt-terminal-card" aria-label="四层全天候资金策略矩阵">
    <header class="nt-card-head">
      <div class="nt-card-head__left">
        <h2 class="nt-card-head__title">四层全天候资金矩阵</h2>
        <NtHint
          text="A 股全天候复利组合预算：层A 核心多因子（45–55%）+ 层B 超短线卫星（20–30%）+ 层C 免印花税 ETF 轮动（15–25%）+ 层D 底仓 T+0（14:40 必平）与 14:52–15:25 GC001/R-001 逆回购（零新增隔夜 Beta）。周度按「风险平价 × 60日卡玛 × 低相关 × 拥挤度折价」重配，单子策略硬上限 ≤35%，支持一键桥接离散整手 / T+1 影子模拟。"
        />
        <NtBadge :tone="statusBadge.tone">{{ statusBadge.label }}</NtBadge>
      </div>
      <div class="nt-card-head__actions">
        <NtButton
          size="sm"
          variant="quiet"
          :disabled="status === 'offline' || !matrix"
          @click="openDiscreteSimulation"
        >
          整手 T+1 模拟
        </NtButton>
        <NtButton
          size="sm"
          variant="quiet"
          :loading="rebalanceBusy"
          :disabled="auth.isViewer() || status === 'offline' || !canRebalance"
          :disabled-reason="rebalanceDisabledReason"
          @click="runWeeklyRebalance"
        >
          周度重配
        </NtButton>
        <NtButton size="sm" variant="quiet" :loading="status === 'loading'" @click="load(true)">刷新</NtButton>
      </div>
    </header>

    <!-- 28px 副栏：子视图切换 + 模式提示 -->
    <div class="nt-card-subbar pm__subbar">
      <div class="nd-seg" role="tablist" aria-label="矩阵子模块">
        <button
          type="button"
          role="tab"
          class="nd-seg__btn"
          :aria-selected="activeSubTab === 'etf'"
          @click="activeSubTab = 'etf'"
        >
          免税 ETF Top-3
        </button>
        <button
          type="button"
          role="tab"
          class="nd-seg__btn"
          :aria-selected="activeSubTab === 't0repo'"
          @click="activeSubTab = 't0repo'"
        >
          底仓 T+0 &amp; 14:52 逆回购
        </button>
        <button
          type="button"
          role="tab"
          class="nd-seg__btn"
          :aria-selected="activeSubTab === 'weights'"
          @click="activeSubTab = 'weights'"
        >
          周度重配<span class="nd-mono">{{ activeWeights?.eligibleCount ?? '—' }}</span>
        </button>
      </div>

      <div class="pm__sub-meta">
        <NtBadge v-if="activeSubTab === 'etf'" :tone="etf?.result?.defenseMode ? 'warn' : 'neutral'">
          {{ etfModeLabel }}
        </NtBadge>
        <NtButton
          v-else-if="activeSubTab === 't0repo'"
          size="sm"
          variant="quiet"
          :loading="repoBusy"
          @click="runCashRepoPreview"
        >
          逆回购干跑
        </NtButton>
        <span v-else class="nt-tabular t3 pm__cap-note">单策略 ≤ 35%</span>
      </div>
    </div>

    <div class="pm__body">
      <div v-if="status === 'offline' && compactOffline" class="pm__offline-inline" role="status" aria-live="polite">
        <span class="t2">四层资金矩阵与 ETF / T+0 实时状态未连接（均按 — 处理）</span>
        <span class="nt-tabular t3">有效上限 — · 预留比例 — · T+0 — · 逆回购 —</span>
      </div>

      <div v-else-if="status === 'offline'" class="nt-offline-state" role="status" aria-live="polite">
        <span class="nt-offline-state__badge">离线 · 没取到 ≠ 0</span>
        <span class="nt-offline-state__title">四层资金矩阵与 ETF / T+0 实时状态未连接</span>
        <span class="nt-offline-state__meta">{{ offlineReason || '后端服务不可达' }}</span>
        <NtButton size="sm" @click="load(true)">重试连接</NtButton>
      </div>

      <template v-else>
        <div v-if="status === 'error'" class="pm__err" role="alert">
          <span>{{ errorText }}</span>
          <NtButton size="sm" variant="quiet" @click="load(true)">重试</NtButton>
        </div>

        <!-- 4 格顶部预算 KPI（tabular-nums 等宽） -->
        <div class="pm__kpis">
          <div class="pm__kpi">
            <span class="pm__k">有效风险上限</span>
            <strong class="pm__v nt-tabular">{{ pctOrDash(matrix?.budget.effectiveRiskCap, 0) }}</strong>
          </div>
          <div class="pm__kpi">
            <span class="pm__k">总权益 / 预留比例</span>
            <strong class="pm__v nt-tabular">
              {{ compactAmount(matrix?.budget.totalEquity) }}
              <small class="t3">{{ pctOrDash(matrix?.budget.cashReserveWeight, 0) }}</small>
            </strong>
          </div>
          <div class="pm__kpi">
            <span class="pm__k">底仓 T+0 上限</span>
            <strong class="pm__v nt-tabular">{{ compactAmount(matrix?.budget.t0OverlayCapCny) }}</strong>
          </div>
          <div class="pm__kpi">
            <span class="pm__k">14:52 逆回购可用</span>
            <strong class="pm__v nt-tabular">{{ compactAmount(matrix?.budget.cashRepoDeployableCny) }}</strong>
          </div>
        </div>

        <!-- 四层目标带宽 vs 实际有效权重矩阵 -->
        <div class="pm__table-wrap">
          <table class="nd-tbl pm__tbl">
            <thead>
              <tr>
                <th scope="col">资产层</th>
                <th scope="col" class="r">目标带</th>
                <th scope="col" class="r">策略目标</th>
                <th scope="col" class="r">实际有效</th>
                <th scope="col" class="pm__bar-th">配权对比</th>
                <th scope="col" class="r">有效金额</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="row in layerRows" :key="row.id">
                <td class="pm__layer-name">
                  <span>{{ row.shortName }}</span>
                  <NtBadge v-if="!row.addsOvernightBeta" tone="accent">0β</NtBadge>
                </td>
                <td class="r nt-tabular t3">{{ row.bandLabel }}</td>
                <td class="r nt-tabular t2">{{ pctOrDash(row.policy, 1) }}</td>
                <td class="r nt-tabular" :class="row.eff != null && !row.inBand ? 'warn' : ''">
                  {{ pctOrDash(row.eff, 1) }}
                </td>
                <td class="pm__bar-cell">
                  <div
                    class="pm__meter"
                    :title="row.delta != null ? `相对目标 ${signedPp(row.delta)}` : '实盘/模拟配权未核对'"
                  >
                    <span
                      v-if="row.addsOvernightBeta"
                      class="pm__band"
                      :style="{
                        left: `${Math.round(row.bandMin * 100)}%`,
                        width: `${Math.max(4, Math.round((row.bandMax - row.bandMin) * 100))}%`,
                      }"
                    />
                    <i
                      class="pm__fill"
                      :class="!row.addsOvernightBeta ? 'is-accent' : row.inBand ? 'is-ok' : 'is-warn'"
                      :style="{ width: barWidth(row.eff) }"
                    />
                  </div>
                </td>
                <td class="r nt-tabular">{{ compactAmount(row.cny) }}</td>
              </tr>
            </tbody>
          </table>
        </div>

        <!-- 子视图内容 -->
        <div class="pm__sub">
          <!-- 子视图 1：免税 ETF Top-3 轮动 -->
          <div v-if="activeSubTab === 'etf'" class="pm__panel">
            <div v-if="topEtfRows.length" class="pm__etf-grid">
              <article v-for="(item, idx) in topEtfRows" :key="item.symbol" class="pm__etf-tile">
                <div class="pm__etf-top">
                  <span class="pm__rank nt-tabular">#{{ idx + 1 }}</span>
                  <span v-if="item.name" class="pm__etf-ident">
                    <strong class="pm__etf-name">{{ item.name }}</strong>
                    <span class="nt-tabular t3">{{ item.symbol.replace(/\.(SH|SZ|BJ)$/i, '') }}</span>
                  </span>
                  <SymbolName v-else :code="item.symbol" mode="inline" :clickable="false" />
                  <NtBadge v-if="item.isT0" tone="accent">T+0</NtBadge>
                  <NtBadge v-if="item.stampDutyFree" tone="success">免税</NtBadge>
                </div>
                <div class="pm__etf-nums nt-tabular">
                  <span>
                    <small class="t3">趋势分</small>
                    <strong :class="item.trendScore != null && item.trendScore > 0 ? 'up' : ''">
                      {{ item.trendScore != null ? item.trendScore.toFixed(2) : '—' }}
                    </strong>
                  </span>
                  <span>
                    <small class="t3">目标权</small>
                    <strong>{{ pctOrDash(item.targetWeight, 1) }}</strong>
                  </span>
                  <span>
                    <small class="t3">MA20</small>
                    <strong :class="item.aboveMa20 === true ? 'up' : item.aboveMa20 === false ? 'down' : 't3'">
                      {{ item.aboveMa20 === true ? '站上' : item.aboveMa20 === false ? '破位' : '—' }}
                    </strong>
                  </span>
                </div>
              </article>
            </div>
            <div v-else class="pm__empty-row">
              <span>免税 ETF 9 标的轮动池：</span>
              <NtMissing
                label="—"
                :reason="etf?.dataStatus === 'awaiting_market_data' ? '待行情同步' : '暂无入选标的'"
              />
              <span v-if="etf?.result?.moneyEtfWeight != null" class="nt-tabular t2">
                · 货币 ETF 兜底 {{ pctOrDash(etf.result.moneyEtfWeight, 1) }}
              </span>
            </div>
          </div>

          <!-- 子视图 2：底仓 T+0 & 14:52 GC001/R-001 逆回购 -->
          <div v-else-if="activeSubTab === 't0repo'" class="pm__panel pm__t0repo">
            <div class="pm__strip">
              <div class="pm__strip-item">
                <span class="t3">14:40 强平门禁</span>
                <NtBadge :tone="t0 ? (t0.forceFlatActive ? 'warn' : 'neutral') : 'neutral'">
                  {{ t0 ? (t0.forceFlatActive ? '强平窗口生效' : '日内监控中') : '—' }}
                </NtBadge>
              </div>
              <div class="pm__strip-item">
                <span class="t3">合格底仓 / 在途腿</span>
                <strong class="nt-tabular">
                  {{ t0?.eligibleCount ?? '—' }} / {{ t0?.openLegsCount ?? '—' }}
                </strong>
              </div>
              <div class="pm__strip-item">
                <span class="t3">今日回转笔数</span>
                <strong class="nt-tabular">{{ t0?.totalRoundTripsToday ?? '—' }}</strong>
              </div>
              <div class="pm__strip-item">
                <span class="t3">新增隔夜 Beta</span>
                <strong class="nt-tabular">
                  {{ t0?.overnightBetaAdded != null ? t0.overnightBetaAdded.toFixed(2) : '—' }}
                </strong>
              </div>
            </div>

            <div class="pm__repo-box">
              <div class="pm__repo-head">
                <span class="pm__repo-title">14:52–15:25 GC001 / R-001 尾盘国债逆回购预览</span>
                <span class="nt-tabular t3">
                  可用 {{ compactAmount(repoPreview?.deployableCash ?? matrix?.budget.cashRepoDeployableCny) }}
                  <template v-if="repoPreview?.interestDays != null">
                    · 计息 {{ repoPreview.interestDays }} 天
                  </template>
                </span>
              </div>

              <div v-if="repoPreview?.legs.length" class="pm__repo-legs">
                <div v-for="leg in repoPreview.legs" :key="leg.symbol" class="pm__repo-leg nt-tabular">
                  <span class="pm__repo-sym">{{ leg.symbol }}</span>
                  <span>本金 {{ compactAmount(leg.notionalCny) }}</span>
                  <span class="up">净年化 {{ leg.netAnnualizedPct != null ? `${leg.netAnnualizedPct.toFixed(2)}%` : '—' }}</span>
                  <span class="t2">预计净息 {{ leg.estimatedNetProfit != null ? `¥${leg.estimatedNetProfit.toFixed(2)}` : '—' }}</span>
                </div>
              </div>
              <p v-else class="pm__repo-note">
                <template v-if="repoPreview?.skippedReason">{{ cashRepoSkipLabel(repoPreview.skippedReason) }}</template>
                <template v-else>点击「逆回购干跑」按当前可用现金、实时 GC001/R-001 报价与计息天数试算 204001.SH（10万整倍）/ 131810.SZ（1千整倍）出借单。</template>
              </p>
            </div>
          </div>

          <!-- 子视图 3：周度 Risk-Parity × Calmar 重配明细 -->
          <div v-else class="pm__panel">
            <table v-if="activeWeights?.weights.length" class="nd-tbl pm__tbl">
              <thead>
                <tr>
                  <th scope="col">子策略</th>
                  <th scope="col" class="r">年化波</th>
                  <th scope="col" class="r">60日Calmar</th>
                  <th scope="col" class="r">拥挤折价</th>
                  <th scope="col" class="r">终配权</th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="w in activeWeights.weights.slice(0, 6)" :key="w.strategyId">
                  <td>
                    <span>{{ w.name || w.strategyId }}</span>
                    <NtBadge v-if="w.capped" tone="warn">封顶35%</NtBadge>
                    <NtBadge v-else-if="!w.eligible" tone="neutral">排除</NtBadge>
                  </td>
                  <td class="r nt-tabular">{{ pctOrDash(w.annualizedVol, 1) }}</td>
                  <td class="r nt-tabular">{{ w.calmar60d != null ? w.calmar60d.toFixed(2) : '—' }}</td>
                  <td class="r nt-tabular">{{ w.crowdingDiscount != null ? `×${w.crowdingDiscount.toFixed(2)}` : '—' }}</td>
                  <td class="r nt-tabular">{{ pctOrDash(w.finalWeight, 1) }}</td>
                </tr>
              </tbody>
            </table>
            <div v-else class="pm__empty-row">
              <span v-if="canRebalance">已就绪 {{ rebalanceCandidates.length }} 条策略指标，点击右上角「周度重配」按 Risk-Parity × 60日Calmar 演算配权。</span>
              <span v-else>尚无已核验的策略波动率/卡玛样本，待赛马榜或矩阵回传实测指标后开放周度重配。</span>
            </div>
          </div>
        </div>
      </template>
    </div>

    <!-- 离散整手 / T+1 影子模拟桥接弹窗（零 Dock 弹出，autoExecute: false） -->
    <NtModal v-model:open="simModalOpen" title="矩阵重配 → 离散 A 股整手 / T+1 影子模拟" width="760px">
      <PortfolioPreview :matrix-bridge="bridgePayload" />
      <template #footer>
        <NtButton size="sm" variant="quiet" @click="simModalOpen = false">关闭</NtButton>
      </template>
    </NtModal>
  </section>
</template>

<style scoped>
.pm__subbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--nt-sp-2);
  height: 28px;
  min-height: 28px;
  padding: 0 var(--nt-sp-3);
  border-bottom: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
}

.pm__body {
  display: flex;
  flex-direction: column;
  gap: var(--nt-sp-2);
  padding: var(--nt-sp-3);
  min-width: 0;
}

.pm__offline-inline {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--nt-sp-2);
  flex-wrap: wrap;
  padding: 6px 10px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
  font-size: var(--nt-fs-micro);
}

.pm__err {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--nt-sp-2);
  padding: var(--nt-sp-2) var(--nt-sp-3);
  border-radius: var(--nt-radius-m);
  border: 1px solid color-mix(in srgb, var(--nt-danger) 40%, transparent);
  background: var(--nt-danger-soft);
  color: var(--nt-danger);
  font-size: var(--nt-fs-caption);
}

.pm__kpis {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: var(--nt-sp-2);
}

.pm__kpi {
  display: flex;
  flex-direction: column;
  gap: 2px;
  padding: var(--nt-sp-2) 10px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-bg);
  min-width: 0;
}

.pm__k {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.pm__v {
  font-size: var(--nt-fs-panel);
  font-weight: 600;
  color: var(--nt-text-1);
  white-space: nowrap;
}

.pm__v small {
  margin-left: 4px;
  font-size: var(--nt-fs-micro);
  font-weight: 400;
}

.pm__table-wrap {
  border: 1px solid var(--nt-border-0);
  border-radius: var(--nt-radius-m);
  background: var(--nt-data-bg);
  overflow-x: auto;
}

.pm__tbl th:first-child,
.pm__tbl td:first-child {
  padding-left: 12px;
}

.pm__tbl th:last-child,
.pm__tbl td:last-child {
  padding-right: 12px;
}

.pm__tbl td {
  height: 34px;
  font-size: var(--nt-fs-caption);
}

.pm__layer-name {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}

.pm__bar-th,
.pm__bar-cell {
  width: 112px;
}

.pm__meter {
  position: relative;
  height: 6px;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-bg-3);
  overflow: hidden;
}

.pm__band {
  position: absolute;
  top: 0;
  bottom: 0;
  background: color-mix(in srgb, var(--nt-text-3) 26%, transparent);
}

.pm__fill {
  position: relative;
  display: block;
  height: 100%;
  border-radius: inherit;
  background: var(--nt-text-3);
}

.pm__fill.is-ok {
  background: var(--nt-text-2);
}

.pm__fill.is-warn {
  background: var(--nt-warn);
}

.pm__fill.is-accent {
  background: var(--nt-accent);
}

.pm__sub {
  display: flex;
  flex-direction: column;
  gap: var(--nt-sp-2);
}

.pm__sub-meta {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}

.pm__cap-note {
  font-size: var(--nt-fs-micro);
}

.pm__panel {
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-bg);
  padding: 10px 12px;
}

.pm__etf-grid {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: var(--nt-sp-2);
}

.pm__etf-tile {
  display: flex;
  flex-direction: column;
  gap: 6px;
  padding: 8px 10px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
  min-width: 0;
}

.pm__etf-top {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}

.pm__rank {
  font-size: var(--nt-fs-micro);
  font-weight: 600;
  color: var(--nt-accent);
}

.pm__etf-ident {
  display: inline-flex;
  align-items: baseline;
  gap: 4px;
  min-width: 0;
}

.pm__etf-name {
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-1);
}

.pm__etf-nums {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 4px;
  font-size: var(--nt-fs-micro);
}

.pm__etf-nums span {
  display: flex;
  flex-direction: column;
  gap: 1px;
}

.pm__etf-nums strong {
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-1);
}

.pm__t0repo {
  display: flex;
  flex-direction: column;
  gap: var(--nt-sp-2);
}

.pm__strip {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: var(--nt-sp-2);
}

.pm__strip-item {
  display: flex;
  flex-direction: column;
  gap: 2px;
  font-size: var(--nt-fs-micro);
}

.pm__strip-item strong {
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-1);
}

.pm__repo-box {
  display: flex;
  flex-direction: column;
  gap: 6px;
  padding-top: var(--nt-sp-2);
  border-top: 1px solid var(--nt-border-0);
}

.pm__repo-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--nt-sp-2);
  flex-wrap: wrap;
  font-size: var(--nt-fs-micro);
}

.pm__repo-title {
  font-weight: 600;
  color: var(--nt-text-1);
}

.pm__repo-legs {
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.pm__repo-leg {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 4px 8px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-data-inset);
  font-size: var(--nt-fs-micro);
}

.pm__repo-sym {
  font-weight: 600;
  color: var(--nt-accent);
}

.pm__repo-note,
.pm__empty-row {
  margin: 0;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.up {
  color: var(--nt-up);
}

.down {
  color: var(--nt-down);
}

.warn {
  color: var(--nt-warn);
}

.t2 {
  color: var(--nt-text-2);
}

.t3 {
  color: var(--nt-text-3);
}

@container nd-pane (max-width: 560px) {
  .pm__kpis,
  .pm__strip {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }

  .pm__etf-grid {
    grid-template-columns: minmax(0, 1fr);
  }
}
</style>
