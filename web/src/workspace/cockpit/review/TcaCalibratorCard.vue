<script setup lang="ts">
/**
 * MFE/MAE 退出效率 & TCA 四维滑点校准卡（Wave 2 真实 Live TCA + 即时校准 + sim/match.go Diff 预览）：
 * - 接入真实 `fetchTcaCalibration()` + `fetchLiveTca()`（Perold 4-Way IS）+ `runTcaCalibration()` + `computeMetrics28()`；
 * - 统一 34px nowrap `.nt-card-head` + 28px `.nt-card-subbar`；
 * - 全部图表与指示灯严格使用合法语义令牌（`--nt-accent-2` 等），零裸色；
 * - 展示三档流动性分桶置信度（confidence）与只读 `sim/match.go` 参数 Diff 预览（autoExecute: false）；
 * - 严守「没取到 ≠ 0」与有界超时离线收敛。
 */
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import * as deepApi from '@/api/deep'
import type {
  LiquidityBucketTca,
  LiveTcaSummary,
  Metrics28Report,
  TcaCalibrationReport,
} from '@/api/deep'
import NtBadge, { type BadgeTone } from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtHint from '@/ui/NtHint.vue'
import NtMissing from '@/ui/NtMissing.vue'
import { useToast } from '@/ui/useToast'
import { withOfflineSettlement } from '@/utils/offline-guard'
import { amount, ratioPct } from '@/utils/format'

const props = withDefaults(
  defineProps<{
    strategy?: string
    taskId?: number
    book?: 'SIM' | 'LIVE'
    windowDays?: number
    compact?: boolean
    suppressOfflineBanner?: boolean
  }>(),
  {
    strategy: '',
    taskId: undefined,
    book: 'SIM',
    windowDays: 90,
    compact: false,
    suppressOfflineBanner: false,
  },
)

const emit = defineEmits<{
  (e: 'loaded', report: TcaCalibrationReport): void
  (e: 'metrics28-updated', report: Metrics28Report): void
}>()

const toast = useToast()

type TcaSource = 'all' | 'live' | 'sim'

const source = ref<TcaSource>('all')
// /trade/tca/live 是实时统计，实际账本只由 account 决定。「全部」的附加遥测跟随工作区账本。
const telemetryBook = computed(() => source.value === 'all' ? props.book : source.value === 'live' ? 'LIVE' : 'SIM')
const loading = ref(false)
const calibrating = ref(false)
const offline = ref(false)
const offlineReason = ref('')
const error = ref('')
const report = ref<TcaCalibrationReport | null>(null)
const liveTca = ref<LiveTcaSummary | null>(null)
const showDiff = ref(false)
let reqSeq = 0
let disposed = false

interface ShortfallLeg {
  key: 'delay' | 'slippage' | 'opportunity' | 'fees'
  label: string
  bps: number | null
  sharePct: number | null
  tone: 'accent' | 'warn' | 'danger' | 'secondary'
}

const activeDelayBps = computed(() =>
  source.value === 'live' && liveTca.value?.delayBps != null ? liveTca.value.delayBps : report.value?.delayBps ?? null,
)
const activeSlippageBps = computed(() =>
  source.value === 'live' && liveTca.value?.arrivalSlippageBps != null
    ? liveTca.value.arrivalSlippageBps
    : report.value?.slippageBps ?? null,
)
const activeOpportunityBps = computed(() =>
  source.value === 'live' && liveTca.value?.opportunityBps != null
    ? liveTca.value.opportunityBps
    : report.value?.opportunityBps ?? null,
)
const activeFeesBps = computed(() =>
  source.value === 'live' && liveTca.value?.explicitFeeBps != null
    ? liveTca.value.explicitFeeBps
    : report.value?.feesBps ?? null,
)
const activeTotalIsBps = computed(() =>
  source.value === 'live' && liveTca.value?.totalIsBps != null
    ? liveTca.value.totalIsBps
    : report.value?.totalIsBps ?? null,
)
const activeFillRate = computed(() =>
  source.value === 'live' && liveTca.value?.fillRate != null
    ? liveTca.value.fillRate
    : report.value?.fillRate ?? null,
)

const shortfallLegs = computed<ShortfallLeg[]>(() => {
  const raw: Array<{ key: ShortfallLeg['key']; label: string; bps: number | null; tone: ShortfallLeg['tone'] }> = [
    { key: 'delay', label: '延迟成本', bps: activeDelayBps.value, tone: 'accent' },
    { key: 'slippage', label: '盘口滑点', bps: activeSlippageBps.value, tone: 'warn' },
    { key: 'opportunity', label: '漏单机会成本', bps: activeOpportunityBps.value, tone: 'danger' },
    { key: 'fees', label: '双边税费', bps: activeFeesBps.value, tone: 'secondary' },
  ]
  const absSum = raw.reduce(
    (acc, item) => acc + (item.bps != null && Number.isFinite(item.bps) ? Math.abs(item.bps) : 0),
    0,
  )
  return raw.map((item) => ({
    ...item,
    sharePct:
      item.bps != null && Number.isFinite(item.bps) && absSum > 1e-9
        ? (Math.abs(item.bps) / absSum) * 100
        : null,
  }))
})

const hasStackedBar = computed(() => shortfallLegs.value.some((l) => l.sharePct != null && l.sharePct > 0))

const effectiveExitEff = computed<number | null>(() => {
  const ex = report.value?.excursion
  if (!ex) return null
  return ex.avgExitEfficiency ?? ex.medianExitEfficiency ?? null
})

const exitEffLow = computed(() => effectiveExitEff.value !== null && effectiveExitEff.value < 0.4)

const exitEffToneClass = computed(() => {
  const v = effectiveExitEff.value
  if (v === null) return ''
  if (v < 0.4) return 'tca-danger'
  if (v < 0.55) return 'tca-warn'
  return 'tca-success'
})

const diagnosticBadges = computed<Array<{ text: string; tone: 'danger' | 'warn' | 'accent' }>>(() => {
  const list: Array<{ text: string; tone: 'danger' | 'warn' | 'accent' }> = []
  if (exitEffLow.value) {
    list.push({ text: '退出过早/回吐过重', tone: 'danger' })
  }
  const seen = new Set<string>(list.map((b) => b.text))
  const rawTags = [
    ...(report.value?.excursion.diagnosticTags ?? []),
    ...(report.value?.diagnosticTags ?? []),
  ]
  for (const tag of rawTags) {
    const clean = tag.trim()
    if (!clean || seen.has(clean)) continue
    seen.add(clean)
    const isWarn = /过早|回吐|滑点|偏高|衰减|leak|slip|giveback/i.test(clean)
    list.push({ text: clean, tone: isWarn ? 'warn' : 'accent' })
  }
  return list.slice(0, 4)
})

interface NormalizedBucketRow {
  key: string
  label: string
  fillCount: number | null
  totalIsBps: number | null
  actualTicks: number | null
  simTicks: number | null
  deltaTicks: number | null
  actualVolCap: number | null
  simVolCap: number | null
  deltaVolCap: number | null
  limitFill: string
  calibrated: boolean
  confidence: string
  rationale: string
}

const CANONICAL_BUCKETS: ReadonlyArray<{ key: string; label: string; match: RegExp }> = [
  { key: 'adv_lt_2e8', label: 'ADV < 2亿', match: /(small|adv_lt_2e8|lt[_-]?2|<\s*2|低流|微盘|小盘|2亿以下)/i },
  { key: 'adv_2e8_10e8', label: '2-10亿', match: /(mid|adv_2e8_10e8|2e8[_-]?10e8|2\s*[-_]\s*10|中流|中盘)/i },
  { key: 'adv_gt_10e8', label: '> 10亿', match: /(large|adv_gt_10e8|gt[_-]?10|>\s*10|高流|大盘|10亿以上)/i },
]

function mapBucketRow(key: string, label: string, src?: LiquidityBucketTca): NormalizedBucketRow {
  const rec = src?.recommendation
  return {
    key,
    label: src?.label || label,
    fillCount: src?.fillCount ?? null,
    totalIsBps: src?.totalIsBps ?? null,
    actualTicks: rec?.empiricalMeanTicks ?? null,
    simTicks: rec?.recommendedSlippageTicks ?? null,
    deltaTicks: rec?.deltaSlippageTicks ?? null,
    actualVolCap: rec?.empiricalParticipation ?? null,
    simVolCap: rec?.recommendedVolumeCap ?? null,
    deltaVolCap: rec?.deltaVolumeCap ?? null,
    limitFill: rec?.recommendedLimitFill || '',
    calibrated: Boolean(rec?.calibrated),
    confidence: rec?.confidence || '',
    rationale: rec?.rationale || '',
  }
}

const bucketRows = computed<NormalizedBucketRow[]>(() => {
  const incoming = report.value?.buckets ?? []
  if (!incoming.length) {
    return CANONICAL_BUCKETS.map((spec) => mapBucketRow(spec.key, spec.label))
  }
  const used = new Set<number>()
  const matched: NormalizedBucketRow[] = CANONICAL_BUCKETS.map((spec) => {
    const idx = incoming.findIndex(
      (b, i) => !used.has(i) && (spec.match.test(b.bucket) || spec.match.test(b.label)),
    )
    if (idx >= 0) {
      used.add(idx)
      return mapBucketRow(incoming[idx].bucket || spec.key, spec.label, incoming[idx])
    }
    return mapBucketRow(spec.key, spec.label)
  })
  incoming.forEach((b, i) => {
    if (!used.has(i)) {
      matched.push(mapBucketRow(b.bucket || `bucket-${i}`, b.label || b.bucket || `分桶 ${i + 1}`, b))
    }
  })
  return matched
})

// 模拟成交也能计算 IS，是否完成校准以各分桶的独立证据为准。
const calibrationBadge = computed<{ text: string; tone: BadgeTone } | null>(() => {
  if (offline.value) return { text: '离线待同步', tone: 'warn' }
  if (!report.value) return null
  if (report.value.degraded) return { text: '样本缺省', tone: 'warn' }
  const rows = bucketRows.value
  const count = rows.filter((row) => row.calibrated).length
  if (count === rows.length && count > 0) return { text: '已校准', tone: 'success' }
  if (count > 0) return { text: '部分校准', tone: 'warn' }
  if (rows.some((row) => row.confidence === 'sim_only_not_evidence')) {
    return { text: report.value.source === 'sim' ? '仅模拟' : '待实盘样本', tone: 'warn' }
  }
  return { text: '待样本', tone: 'neutral' }
})

/** 生成只读 sim/match.go 参数校准 Diff 预览（永不自动写文件）。 */
const simMatchDiffText = computed(() => {
  const calibrated = bucketRows.value.filter((b) => b.simTicks != null || b.simVolCap != null)
  if (!calibrated.length) return ''
  const lines = [
    '// sim/match.go · LiquidityBucketRule 建议校准 Diff（只读预览，需人工审阅后应用）',
    `// strategy=${props.strategy || 'default'} task_id=${props.taskId ?? 'latest'} source=${source.value} book=${telemetryBook.value}`,
  ]
  for (const row of calibrated) {
    lines.push(`@@ bucket: ${row.key} (${row.label}) [confidence=${row.confidence || 'unknown'}] @@`)
    if (row.actualTicks != null || row.simTicks != null) {
      lines.push(`- SlippageTicks: ${row.actualTicks != null ? row.actualTicks.toFixed(2) : '—'}`)
      lines.push(`+ SlippageTicks: ${row.simTicks != null ? row.simTicks.toFixed(2) : '—'} // Δ ${row.deltaTicks != null ? `${row.deltaTicks > 0 ? '+' : ''}${row.deltaTicks.toFixed(2)}` : '—'}`)
    }
    if (row.actualVolCap != null || row.simVolCap != null) {
      lines.push(`- VolumeCap:     ${row.actualVolCap != null ? (row.actualVolCap * 100).toFixed(2) + '%' : '—'}`)
      lines.push(`+ VolumeCap:     ${row.simVolCap != null ? (row.simVolCap * 100).toFixed(2) + '%' : '—'}`)
    }
    if (row.limitFill) {
      lines.push(`+ LimitFillMode: "${row.limitFill}"`)
    }
  }
  return lines.join('\n')
})

function confidenceLabel(conf: string): { text: string; tone: 'success' | 'warn' | 'neutral' } {
  const c = conf.trim().toLowerCase()
  if (c === 'high') return { text: '高置信', tone: 'success' }
  if (c === 'medium') return { text: '中置信', tone: 'warn' }
  if (c === 'low') return { text: '低置信', tone: 'neutral' }
  return { text: '—', tone: 'neutral' }
}

const isPnlBasis = computed(() => (report.value?.excursion.basis || '').trim().toLowerCase() === 'pnl')

function fmtBps(v: number | null): string {
  if (v == null || !Number.isFinite(v)) return '—'
  return `${v.toFixed(1)} bps`
}

function fmtSignedPct(v: number | null, digits = 2): string {
  if (v == null || !Number.isFinite(v)) return '—'
  return `${v > 0 ? '+' : ''}${(v * 100).toFixed(digits)}%`
}

function fmtSignedCny(v: number | null): string {
  if (v == null || !Number.isFinite(v)) return '—'
  if (v > 0) return `+¥${amount(v)}`
  if (v < 0) return `-¥${amount(Math.abs(v))}`
  return `¥${amount(0)}`
}

function fmtExcursionValue(v: number | null): string {
  if (v == null || !Number.isFinite(v)) return '—'
  return isPnlBasis.value ? fmtSignedCny(v) : fmtSignedPct(v, 2)
}

function fmtGivebackValue(v: number | null): string {
  if (v == null || !Number.isFinite(v)) return '—'
  return isPnlBasis.value ? `¥${amount(v)}` : ratioPct(v, 1)
}

function fmtTicks(v: number | null): string {
  if (v == null || !Number.isFinite(v)) return '—'
  return `${v.toFixed(1)}t`
}

function fmtVolCap(v: number | null): string {
  if (v == null || !Number.isFinite(v)) return '—'
  return `${(v * 100).toFixed(1)}%`
}

function fmtDeltaTicks(v: number | null): string {
  if (v == null || !Number.isFinite(v) || Math.abs(v) < 0.05) return ''
  return `${v > 0 ? '+' : ''}${v.toFixed(1)}`
}

function safeDeepFn<K extends keyof typeof deepApi>(key: K): ((typeof deepApi)[K]) | null {
  try {
    const fn = deepApi[key]
    return typeof fn === 'function' ? fn : null
  } catch {
    return null
  }
}

async function load(force = false) {
  const seq = ++reqSeq
  const account = telemetryBook.value
  loading.value = true
  error.value = ''
  const opts = { timeoutMs: 1200, fastFailIfOffline: !force }
  const tcaFn = safeDeepFn('fetchTcaCalibration')
  const liveFn = safeDeepFn('fetchLiveTca')
  const tcaPromise = tcaFn
    ? withOfflineSettlement(
        (signal) =>
          tcaFn(
            {
              strategy: props.strategy || undefined,
              taskId: props.taskId,
              source: source.value,
            },
            { signal },
          ),
        opts,
      )
    : Promise.resolve({ ok: false as const, offline: false, reason: 'fetchTcaCalibration unavailable' })
  const livePromise = liveFn
    ? withOfflineSettlement(
        (signal) => liveFn({ account }, { signal }),
        opts,
      )
    : Promise.resolve(null)

  const [settled, liveSettled] = await Promise.all([tcaPromise, livePromise])
  if (disposed || seq !== reqSeq) return
  loading.value = false

  liveTca.value = liveSettled?.ok && liveSettled.data.account === account ? liveSettled.data : null
  if (liveSettled?.ok && !liveTca.value) {
    error.value = '实时统计账本不匹配'
  }
  if (settled.ok) {
    offline.value = false
    offlineReason.value = ''
    if (settled.data.source !== source.value) {
      report.value = null
      error.value = '校准数据来源不匹配'
      return
    }
    report.value = settled.data
    emit('loaded', settled.data)
    return
  }
  if (settled.offline) {
    offline.value = true
    offlineReason.value = settled.reason
    return
  }
  offline.value = false
  error.value = settled.reason
}

async function triggerCalibration() {
  if (calibrating.value) return
  calibrating.value = true
  error.value = ''
  const seq = ++reqSeq
  try {
    const payload: Record<string, unknown> = {
      strategy: props.strategy || undefined,
      task_id: props.taskId,
      source: source.value,
      account: telemetryBook.value,
      window_days: props.windowDays,
    }
    const runCalFn = safeDeepFn('runTcaCalibration')
    if (runCalFn) {
      const calRes = await withOfflineSettlement((signal) => runCalFn(payload, { signal }), {
        timeoutMs: 2500,
      })
      if (disposed || seq !== reqSeq) return
      if (calRes.ok) {
        if (calRes.data.source !== source.value) {
          error.value = '校准数据来源不匹配'
          return
        }
        report.value = calRes.data
        offline.value = false
        emit('loaded', calRes.data)
        const status = calibrationBadge.value
        const total = `总 IS ${fmtBps(calRes.data.totalIsBps)}`
        if (status?.tone === 'success') toast.success('TCA 即时校准完成', total)
        else toast.info(`TCA · ${status?.text ?? '待样本'}`, total)
      } else {
        error.value = calRes.offline ? '后端离线，无法执行即时校准' : calRes.reason
      }
    }
    const compM28Fn = safeDeepFn('computeMetrics28')
    if (compM28Fn) {
      const m28Res = await withOfflineSettlement((signal) => compM28Fn(payload, { signal }), {
        timeoutMs: 2500,
      })
      if (!disposed && seq === reqSeq && m28Res.ok) {
        emit('metrics28-updated', m28Res.data)
      }
    }
  } finally {
    if (!disposed) calibrating.value = false
  }
}

async function copyDiff() {
  if (!simMatchDiffText.value || typeof navigator === 'undefined' || !navigator.clipboard) return
  try {
    await navigator.clipboard.writeText(simMatchDiffText.value)
    toast.success('已复制 sim/match.go Diff', '请人工审阅后再应用')
  } catch {
    toast.error('复制失败', '当前环境不支持剪贴板写入')
  }
}

watch([source, () => props.strategy, () => props.taskId, () => props.book, () => props.windowDays], () => {
  liveTca.value = null
  report.value = null
  void load(false)
})

onMounted(() => {
  void load(false)
})

onBeforeUnmount(() => {
  disposed = true
  reqSeq += 1
})
</script>

<template>
  <section class="tca" :class="{ 'tca--compact': compact }" aria-label="MFE/MAE 退出效率与 TCA 四维滑点校准">
    <header class="nt-card-head tca__head">
      <div class="nt-card-head__left">
        <h2 class="nt-card-head__title">TCA &amp; MFE/MAE 校准</h2>
        <NtHint
          text="Perold 四维 Implementation Shortfall 实现缺口（延迟 + 盘口滑点 + 漏单机会成本 + 双边税费）与逐笔 MFE/MAE 退出效率归因，支持实盘 Live TCA 遥测与 sim/match.go 撮合参数 Diff 预览（只读不自动改写）。"
        />
        <NtBadge v-if="calibrationBadge" :tone="calibrationBadge.tone" role="status" aria-live="polite">
          {{ calibrationBadge.text }}
        </NtBadge>
      </div>
      <div class="nt-card-head__actions">
        <NtButton size="sm" variant="quiet" :loading="calibrating" @click="triggerCalibration">重算校准</NtButton>
        <NtButton size="sm" :loading="loading" @click="load(true)">刷新</NtButton>
      </div>
    </header>

    <div class="nt-card-subbar tca__subbar">
      <div class="nd-seg" role="group" aria-label="TCA 数据源筛选">
        <button type="button" class="nd-seg__btn" :aria-pressed="source === 'all'" @click="source = 'all'">全部</button>
        <button type="button" class="nd-seg__btn" :aria-pressed="source === 'live'" @click="source = 'live'">实盘</button>
        <button type="button" class="nd-seg__btn" :aria-pressed="source === 'sim'" @click="source = 'sim'">模拟</button>
      </div>
      <span v-if="liveTca && liveTca.validOrders != null" class="tca__live-meta mono" data-testid="live-tca-strip">
        {{ liveTca.account }} Perold · {{ liveTca.validOrders }}/{{ liveTca.totalOrders ?? '—' }}单 · VWAP滑点 {{ fmtBps(liveTca.avgVwapSlippageBps) }} · 参与率 {{ liveTca.avgParticipationRate != null ? ratioPct(liveTca.avgParticipationRate, 1) : '—' }}
      </span>
    </div>

    <div class="tca__body">
      <div v-if="error" class="tca__err" role="alert">
        <span>TCA 校准未返回：{{ error }}</span>
        <NtButton size="sm" variant="quiet" @click="load(true)">重试</NtButton>
      </div>

      <div v-if="offline && !suppressOfflineBanner" class="nt-offline-state tca__offline">
        <div class="tca__offline-row">
          <span class="nt-offline-state__badge">离线待同步</span>
          <span class="nt-offline-state__meta">{{ offlineReason || '后端 admin 未连接，TCA 与滑点参数暂显示 —' }}</span>
        </div>
        <NtButton size="sm" variant="quiet" @click="load(true)">手动重试</NtButton>
      </div>

      <!-- 1. 四维 Implementation Shortfall 堆叠拆分（bps） -->
      <div class="is-box">
        <header class="is-box__top">
          <div class="is-box__title-wrap">
            <span class="is-box__title">4 维实现缺口 (Perold IS)</span>
            <NtHint text="总实现缺口 IS = 延迟成本 + 盘口滑点 + 漏单机会成本 + 双边税费（单位 bps，1 bps = 0.01%）。" />
          </div>
          <div class="is-box__totals mono">
            <span class="is-box__total-k">总 IS</span>
            <strong class="is-box__total-v">
              <template v-if="activeTotalIsBps != null">{{ fmtBps(activeTotalIsBps) }}</template>
              <NtMissing v-else label="—" reason="待成交归因" />
            </strong>
            <span class="is-box__sep">·</span>
            <span class="is-box__total-k">成交率</span>
            <strong class="is-box__fill">
              {{ activeFillRate != null ? ratioPct(activeFillRate, 1) : '—' }}
            </strong>
          </div>
        </header>

        <div class="is-stack" role="img" aria-label="四维实现缺口占比堆叠条">
          <template v-if="hasStackedBar">
            <div
              v-for="leg in shortfallLegs"
              :key="leg.key"
              class="is-stack__seg"
              :class="`is-stack__seg--${leg.tone}`"
              :style="{ width: `${Math.max(0, leg.sharePct ?? 0)}%` }"
              :title="`${leg.label}: ${fmtBps(leg.bps)}`"
            />
          </template>
          <div v-else class="is-stack__empty" />
        </div>

        <div class="is-legs">
          <div v-for="leg in shortfallLegs" :key="leg.key" class="is-leg">
            <span class="is-leg__k">
              <i class="is-dot" :class="`is-dot--${leg.tone}`" aria-hidden="true" />
              {{ leg.label }}
            </span>
            <span class="is-leg__v mono">
              <template v-if="leg.bps != null">{{ fmtBps(leg.bps) }}</template>
              <NtMissing v-else label="—" />
            </span>
            <span class="is-leg__share mono">
              {{ leg.sharePct != null ? `${leg.sharePct.toFixed(0)}%` : '—' }}
            </span>
          </div>
        </div>
      </div>

      <!-- 2. MFE / MAE / 退出效率 (ExitEff%) KPIs + 自动诊断徽标 -->
      <div class="excursion-box">
        <header class="excursion-box__top">
          <div class="excursion-box__title-wrap">
            <span class="excursion-box__title">MFE / MAE 与退出效率</span>
            <span class="excursion-box__sample mono">
              n={{ report?.excursion.sampleCount ?? '—' }}<template v-if="report?.excursion.basis"> · {{ isPnlBasis ? '金额 ¥' : '收益率 %' }}</template>
            </span>
          </div>
          <div v-if="diagnosticBadges.length" class="excursion-box__diag">
            <NtBadge
              v-for="b in diagnosticBadges"
              :key="b.text"
              :tone="b.tone"
              data-testid="tca-diag-badge"
            >
              {{ b.text }}
            </NtBadge>
          </div>
        </header>

        <div class="excursion-kpis">
          <div class="ex-kpi">
            <span class="ex-kpi__k">平均 MFE</span>
            <span class="ex-kpi__v mono up">
              <template v-if="report?.excursion.avgMfe != null">{{ fmtExcursionValue(report.excursion.avgMfe) }}</template>
              <NtMissing v-else label="—" reason="需逐笔游程" />
            </span>
          </div>
          <div class="ex-kpi">
            <span class="ex-kpi__k">平均 MAE</span>
            <span class="ex-kpi__v mono down">
              <template v-if="report?.excursion.avgMae != null">{{ fmtExcursionValue(report.excursion.avgMae) }}</template>
              <NtMissing v-else label="—" reason="需逐笔游程" />
            </span>
          </div>
          <div class="ex-kpi" :class="{ 'ex-kpi--alert': exitEffLow }">
            <span class="ex-kpi__k">退出效率 ExitEff</span>
            <span class="ex-kpi__v mono" :class="exitEffToneClass">
              <template v-if="effectiveExitEff != null">{{ ratioPct(effectiveExitEff, 1) }}</template>
              <NtMissing v-else label="—" reason="无闭环退出" />
            </span>
          </div>
          <div class="ex-kpi">
            <span class="ex-kpi__k">回吐 / Edge</span>
            <span class="ex-kpi__v mono">
              <template v-if="report?.excursion.avgGiveback != null || report?.excursion.edgeRatio != null">
                {{ fmtGivebackValue(report?.excursion.avgGiveback ?? null) }}
                <small>/ {{ report?.excursion.edgeRatio != null ? report.excursion.edgeRatio.toFixed(2) : '—' }}</small>
              </template>
              <NtMissing v-else label="—" />
            </span>
          </div>
        </div>
      </div>

      <!-- 3. 流动性分桶校准表（ADV <2亿 / 2-10亿 / >10亿 + 置信度 + sim/match.go Diff 预览） -->
      <div class="bucket-box">
        <header class="bucket-box__top">
          <div class="is-box__title-wrap">
            <span class="bucket-box__title">流动性分桶撮合校准 (sim/match.go)</span>
            <NtHint text="按日均成交额（ADV <2亿 / 2-10亿 / >10亿）对比实测均值与建议模拟参数 SlippageTicks 与 VolumeCap，附置信度评级与只读 Diff 预览。" />
          </div>
          <button
            v-if="simMatchDiffText"
            type="button"
            class="nd-link"
            data-testid="tca-diff-toggle"
            @click="showDiff = !showDiff"
          >
            {{ showDiff ? '收起 Diff 预览' : 'sim/match.go Diff 预览' }}
          </button>
        </header>
        <div class="bucket-scroll">
          <table class="bucket-tbl" aria-label="流动性分桶滑点与量比校准表">
            <thead>
              <tr>
                <th scope="col">流动性分桶</th>
                <th scope="col" class="r">总 IS</th>
                <th scope="col" class="r">SlippageTicks (实/拟)</th>
                <th scope="col" class="r">VolumeCap (实/拟)</th>
                <th scope="col" class="r">置信度</th>
                <th scope="col" class="r">状态</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="row in bucketRows" :key="row.key" :title="row.rationale || undefined">
                <td>
                  <span class="bucket-name">{{ row.label }}</span>
                  <span class="bucket-n mono">n={{ row.fillCount ?? '—' }}</span>
                </td>
                <td class="r mono">{{ fmtBps(row.totalIsBps) }}</td>
                <td class="r mono">
                  <span>{{ fmtTicks(row.actualTicks) }}</span>
                  <span class="sep">/</span>
                  <strong class="sim-val">{{ fmtTicks(row.simTicks) }}</strong>
                  <em v-if="fmtDeltaTicks(row.deltaTicks)" class="delta" :class="(row.deltaTicks ?? 0) > 0 ? 'tca-warn' : 'tca-success'">
                    {{ fmtDeltaTicks(row.deltaTicks) }}
                  </em>
                </td>
                <td class="r mono">
                  <span>{{ fmtVolCap(row.actualVolCap) }}</span>
                  <span class="sep">/</span>
                  <strong class="sim-val">{{ fmtVolCap(row.simVolCap) }}</strong>
                </td>
                <td class="r">
                  <NtBadge v-if="row.confidence" :tone="confidenceLabel(row.confidence).tone">
                    {{ confidenceLabel(row.confidence).text }}
                  </NtBadge>
                  <NtMissing v-else label="—" reason="样本不足" />
                </td>
                <td class="r">
                  <NtBadge :tone="row.calibrated ? 'success' : 'neutral'">
                    {{ row.calibrated ? '已校准' : '待样本' }}
                  </NtBadge>
                </td>
              </tr>
            </tbody>
          </table>
        </div>

        <div v-if="showDiff && simMatchDiffText" class="diff-box" data-testid="tca-diff-preview">
          <header class="diff-box__head">
            <span class="diff-box__title mono">sim/match.go · 只读参数 Diff 预览</span>
            <NtButton size="sm" variant="quiet" @click="copyDiff">复制 Diff</NtButton>
          </header>
          <pre class="diff-box__pre">{{ simMatchDiffText }}</pre>
        </div>
      </div>
    </div>
  </section>
</template>

<style scoped>
.tca {
  min-width: 0;
  border-top: 1px solid var(--nt-border-1);
  background: var(--nt-bg-1);
}

.tca--compact {
  border-top: 0;
}

.tca__head {
  flex-wrap: nowrap;
}

.tca__subbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  min-height: 28px;
  height: 28px;
  padding: 0 12px;
  border-bottom: 1px solid var(--nt-border-1);
  background: var(--nt-bg-0);
  overflow-x: auto;
  scrollbar-width: none;
}

.tca__subbar::-webkit-scrollbar {
  display: none;
}

.tca__live-meta {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
  white-space: nowrap;
}

.tca__body {
  display: grid;
  gap: 10px;
  padding: 12px;
}

.tca--compact .tca__body {
  padding: 8px 0 4px;
}

.tca__err {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 8px 12px;
  border-radius: var(--nt-radius-s);
  border: 1px solid color-mix(in srgb, var(--nt-danger) 40%, transparent);
  background: var(--nt-danger-soft);
  color: var(--nt-danger);
  font-size: var(--nt-fs-caption);
}

.tca__offline {
  flex-direction: row;
  justify-content: space-between;
  padding: 8px 12px;
  text-align: left;
}

.tca__offline-row {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  flex-wrap: wrap;
}

.is-box,
.excursion-box,
.bucket-box {
  display: grid;
  gap: 8px;
  padding: 10px 12px;
  background: var(--nt-data-bg);
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  min-width: 0;
}

.is-box__top,
.excursion-box__top,
.bucket-box__top {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  flex-wrap: wrap;
}

.is-box__title-wrap,
.excursion-box__title-wrap {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}

.is-box__title,
.excursion-box__title,
.bucket-box__title {
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  color: var(--nt-text-2);
}

.is-box__totals {
  display: inline-flex;
  align-items: baseline;
  gap: 6px;
  font-size: var(--nt-fs-caption);
}

.is-box__total-k {
  color: var(--nt-text-3);
  font-family: var(--nt-font-sans);
}

/* 单卡唯一焦点大字走 --nt-text-0 */
.is-box__total-v {
  color: var(--nt-text-0);
  font-size: var(--nt-fs-num-lg);
  font-weight: 600;
}

.is-box__fill {
  color: var(--nt-text-1);
  font-weight: 600;
}

.is-box__sep {
  color: var(--nt-text-3);
}

.is-stack {
  display: flex;
  height: 8px;
  width: 100%;
  border-radius: var(--nt-radius-pill);
  overflow: hidden;
  background: var(--nt-bg-0);
  border: 1px solid var(--nt-border-1);
  gap: 1px;
}

.is-stack__seg {
  height: 100%;
  min-width: 2px;
  transition: width var(--nt-transition);
}

.is-stack__seg--accent {
  background: var(--nt-accent);
}

.is-stack__seg--warn {
  background: var(--nt-warn);
}

.is-stack__seg--danger {
  background: var(--nt-danger);
}

.is-stack__seg--secondary {
  background: var(--nt-accent-2);
}

.is-stack__empty {
  width: 100%;
  height: 100%;
  background: var(--nt-bg-2);
}

.is-legs,
.excursion-kpis {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 1px;
  background: var(--nt-border-1);
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  overflow: hidden;
}

@media (max-width: 720px) {
  .is-legs,
  .excursion-kpis {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}

.is-leg,
.ex-kpi {
  display: grid;
  gap: 3px;
  padding: 6px 8px;
  background: var(--nt-data-inset, var(--nt-bg-0));
}

.is-leg__k,
.ex-kpi__k {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  white-space: nowrap;
}

.is-dot {
  width: 6px;
  height: 6px;
  border-radius: var(--nt-radius-pill);
  flex-shrink: 0;
}

.is-dot--accent {
  background: var(--nt-accent);
}

.is-dot--warn {
  background: var(--nt-warn);
}

.is-dot--danger {
  background: var(--nt-danger);
}

.is-dot--secondary {
  background: var(--nt-accent-2);
}

.is-leg__v {
  font-size: var(--nt-fs-body);
  font-weight: 600;
  color: var(--nt-text-1);
}

.is-leg__share,
.excursion-box__sample {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.excursion-box__diag {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}

.ex-kpi--alert {
  background: color-mix(in srgb, var(--nt-danger) 10%, var(--nt-data-bg));
}

.ex-kpi__v {
  font-size: var(--nt-fs-title);
  font-weight: 600;
  line-height: 22px;
  color: var(--nt-text-1);
}

.ex-kpi__v small {
  font-size: var(--nt-fs-micro);
  font-weight: 400;
  color: var(--nt-text-3);
}

.bucket-scroll {
  overflow-x: auto;
}

.bucket-tbl {
  width: 100%;
  border-collapse: collapse;
  font-size: var(--nt-fs-caption);
}

.bucket-tbl th,
.bucket-tbl td {
  padding: 6px 8px;
  border-bottom: 1px solid var(--nt-border-1);
  white-space: nowrap;
}

.bucket-tbl th {
  font-weight: 500;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  text-align: left;
  border-bottom: 1px solid var(--nt-border-2);
}

.bucket-tbl tbody tr:last-child td {
  border-bottom: 0;
}

.bucket-tbl .r {
  text-align: right;
}

.bucket-name {
  font-weight: 600;
  color: var(--nt-text-1);
  margin-right: 6px;
}

.bucket-n {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.sep {
  margin: 0 3px;
  color: var(--nt-text-3);
}

.sim-val {
  color: var(--nt-accent);
  font-weight: 600;
}

.delta {
  font-style: normal;
  margin-left: 4px;
  font-size: var(--nt-fs-micro);
}

.diff-box {
  display: grid;
  gap: 6px;
  padding: 8px 10px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-bg-0);
}

.diff-box__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}

.diff-box__title {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
}

.diff-box__pre {
  margin: 0;
  max-height: 180px;
  overflow: auto;
  font-family: var(--nt-font-mono);
  font-size: var(--nt-fs-micro);
  line-height: 1.5;
  color: var(--nt-text-1);
  white-space: pre;
}

.tca-success {
  color: var(--nt-success);
}

.tca-warn {
  color: var(--nt-warn);
}

.tca-danger {
  color: var(--nt-danger);
}

.up {
  color: var(--nt-up);
}

.down {
  color: var(--nt-down);
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

:global(:root[data-motion='reduced']) .is-stack__seg,
:global(:root[data-visual-quality='eco']) .is-stack__seg {
  transition: none;
}
</style>
