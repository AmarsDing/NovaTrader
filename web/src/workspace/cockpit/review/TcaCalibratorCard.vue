<script setup lang="ts">
/**
 * MFE/MAE 退出效率 & TCA 四维滑点校准卡（V2-3C）：
 * - 调用 GET /api/backtest/tca（fetchTcaCalibration），经 offline-guard 有界超时保护（<1.5s 收敛）；
 * - 展示 4 维 Implementation Shortfall 堆叠拆分（延迟成本 + 盘口滑点 + 漏单机会成本 + 双边税费，bps）；
 * - 展示 MFE / MAE / 退出效率 (ExitEff%) KPI，并在 ExitEff < 40% 时自动高亮「退出过早/回吐过重」诊断徽标；
 * - 展示三档流动性分桶校准表（ADV <2亿 / 2-10亿 / >10亿）对比实测与建议 SlippageTicks & VolumeCap；
 * - 严守「没取到 ≠ 0」与曜石 Obsidian 零裸色纪律。
 */
import { computed, onMounted, ref, watch } from 'vue'
import { fetchTcaCalibration, type LiquidityBucketTca, type TcaCalibrationReport } from '@/api/deep'
import NtBadge from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtHint from '@/ui/NtHint.vue'
import NtMissing from '@/ui/NtMissing.vue'
import { withOfflineSettlement } from '@/utils/offline-guard'
import { amount, ratioPct } from '@/utils/format'

const props = withDefaults(
  defineProps<{
    strategy?: string
    taskId?: number
    compact?: boolean
    suppressOfflineBanner?: boolean
  }>(),
  {
    strategy: '',
    taskId: undefined,
    compact: false,
    suppressOfflineBanner: false,
  },
)

const emit = defineEmits<{
  (e: 'loaded', report: TcaCalibrationReport): void
}>()

type TcaSource = 'all' | 'live' | 'sim'

const source = ref<TcaSource>('all')
const loading = ref(false)
const offline = ref(false)
const offlineReason = ref('')
const error = ref('')
const report = ref<TcaCalibrationReport | null>(null)
let reqSeq = 0

interface ShortfallLeg {
  key: 'delay' | 'slippage' | 'opportunity' | 'fees'
  label: string
  bps: number | null
  sharePct: number | null
  tone: 'accent' | 'warn' | 'danger' | 'info'
}

const shortfallLegs = computed<ShortfallLeg[]>(() => {
  const r = report.value
  const raw: Array<{ key: ShortfallLeg['key']; label: string; bps: number | null; tone: ShortfallLeg['tone'] }> = [
    { key: 'delay', label: '延迟成本', bps: r?.delayBps ?? null, tone: 'accent' },
    { key: 'slippage', label: '盘口滑点', bps: r?.slippageBps ?? null, tone: 'warn' },
    { key: 'opportunity', label: '漏单机会成本', bps: r?.opportunityBps ?? null, tone: 'danger' },
    { key: 'fees', label: '双边税费', bps: r?.feesBps ?? null, tone: 'info' },
  ]
  const absSum = raw.reduce((acc, item) => acc + (item.bps != null && Number.isFinite(item.bps) ? Math.abs(item.bps) : 0), 0)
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
  // 附带任何未归入标准三桶的额外桶，零截断
  incoming.forEach((b, i) => {
    if (!used.has(i)) {
      matched.push(mapBucketRow(b.bucket || `bucket-${i}`, b.label || b.bucket || `分桶 ${i + 1}`, b))
    }
  })
  return matched
})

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

async function load(force = false) {
  const seq = ++reqSeq
  loading.value = true
  error.value = ''
  const settled = await withOfflineSettlement(
    (signal) =>
      fetchTcaCalibration(
        {
          strategy: props.strategy || undefined,
          taskId: props.taskId,
          source: source.value,
        },
        { signal },
      ),
    {
      timeoutMs: 1200,
      fastFailIfOffline: !force,
    },
  )
  if (seq !== reqSeq) return
  loading.value = false
  if (settled.ok) {
    offline.value = false
    offlineReason.value = ''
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

watch([source, () => props.strategy, () => props.taskId], () => {
  void load(false)
})

onMounted(() => {
  void load(false)
})
</script>

<template>
  <section class="tca" :class="{ 'tca--compact': compact }" aria-label="MFE/MAE 退出效率与 TCA 四维滑点校准">
    <header class="tca__head">
      <div class="tca__title-group">
        <h2 class="tca__title">TCA & MFE/MAE 校准</h2>
        <NtHint
          text="四维 Implementation Shortfall 实现缺口（延迟 + 盘口滑点 + 漏单机会成本 + 双边税费）与逐笔 MFE/MAE 退出效率归因，并按 ADV 流动性三档回写校准 sim/match.go 撮合参数。退出效率 <40% 自动标记「退出过早/回吐过重」。"
        />
        <NtBadge v-if="offline" tone="warn">离线待同步</NtBadge>
        <NtBadge v-else-if="report?.degraded" tone="warn">样本缺省</NtBadge>
        <NtBadge v-else-if="report && report.totalIsBps != null" tone="success">已校准</NtBadge>
      </div>

      <div class="tca__tools">
        <div class="nd-seg" role="group" aria-label="TCA 数据源筛选">
          <button type="button" class="nd-seg__btn" :aria-pressed="source === 'all'" @click="source = 'all'">全部</button>
          <button type="button" class="nd-seg__btn" :aria-pressed="source === 'live'" @click="source = 'live'">实盘</button>
          <button type="button" class="nd-seg__btn" :aria-pressed="source === 'sim'" @click="source = 'sim'">模拟</button>
        </div>
        <NtButton size="sm" :loading="loading" @click="load(true)">刷新</NtButton>
      </div>
    </header>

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
            <span class="is-box__title">4 维实现缺口 (Implementation Shortfall)</span>
            <NtHint text="总实现缺口 IS = 延迟成本 + 盘口滑点 + 漏单机会成本 + 双边税费（单位 bps，1 bps = 0.01%）。" />
          </div>
          <div class="is-box__totals mono">
            <span class="is-box__total-k">总 IS</span>
            <strong class="is-box__total-v">
              <template v-if="report?.totalIsBps != null">{{ fmtBps(report.totalIsBps) }}</template>
              <NtMissing v-else label="—" reason="待成交归因" />
            </strong>
            <span class="is-box__sep">·</span>
            <span class="is-box__total-k">成交率</span>
            <strong class="is-box__fill">
              {{ report?.fillRate != null ? ratioPct(report.fillRate, 1) : '—' }}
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

      <!-- 3. 流动性分桶校准表（ADV <2亿 / 2-10亿 / >10亿） -->
      <div class="bucket-box">
        <header class="bucket-box__top">
          <span class="bucket-box__title">流动性分桶撮合校准 (sim/match.go)</span>
          <NtHint text="按日均成交额（ADV <2亿 / 2-10亿 / >10亿）对比实测均值与建议模拟参数 SlippageTicks 与 VolumeCap，自动回写消除实盘与回测滑点漂移。" />
        </header>
        <div class="bucket-scroll">
          <table class="bucket-tbl" aria-label="流动性分桶滑点与量比校准表">
            <thead>
              <tr>
                <th scope="col">流动性分桶</th>
                <th scope="col" class="r">总 IS</th>
                <th scope="col" class="r">SlippageTicks (实/拟)</th>
                <th scope="col" class="r">VolumeCap (实/拟)</th>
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
                  <NtBadge :tone="row.calibrated ? 'success' : 'neutral'">
                    {{ row.calibrated ? '已校准' : '待样本' }}
                  </NtBadge>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </div>
    </div>
  </section>
</template>

<style scoped>
.tca {
  min-width: 0;
  border-top: 1px solid var(--nt-border-1);
}

.tca--compact {
  border-top: 0;
}

.tca__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  min-height: 36px;
  height: 36px;
  padding: 0 var(--nt-gutter, 20px);
  border-bottom: 1px solid var(--nt-border-0);
  flex-wrap: nowrap;
}

.tca--compact .tca__head {
  padding: 0;
}

.tca__title-group {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
}

.tca__title {
  margin: 0;
  font-size: var(--nt-fs-panel);
  line-height: 1.3;
  font-weight: 600;
  color: var(--nt-text-1);
  white-space: nowrap;
}

.tca__tools {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex-shrink: 0;
  white-space: nowrap;
}

.tca__body {
  display: grid;
  gap: 10px;
  padding: 12px var(--nt-gutter, 20px) 16px;
}

.tca--compact .tca__body {
  padding: 12px 0 4px;
}

.tca__err {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 8px 12px;
  border-radius: var(--nt-radius-m);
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
  border-radius: var(--nt-radius-m);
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

.is-box__total-v {
  color: var(--nt-text-0);
  font-size: var(--nt-fs-body);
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
  border: 1px solid var(--nt-border-0);
  gap: 1px;
}

.is-stack__seg {
  height: 100%;
  min-width: 2px;
  transition: width var(--nt-dur-2, 200ms) var(--nt-ease, ease);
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

.is-stack__seg--info {
  background: var(--nt-info);
}

.is-stack__empty {
  width: 100%;
  height: 100%;
  background: var(--nt-bg-2);
}

.is-legs {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 8px;
}

@media (max-width: 720px) {
  .is-legs {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}

.is-leg {
  display: grid;
  gap: 2px;
  padding: 6px 8px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-data-inset, var(--nt-bg-0));
  border: 1px solid var(--nt-border-0);
}

.is-leg__k {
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

.is-dot--info {
  background: var(--nt-info);
}

.is-leg__v {
  font-size: var(--nt-fs-body);
  font-weight: 600;
  color: var(--nt-text-1);
}

.is-leg__share {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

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

.excursion-kpis {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 8px;
}

@media (max-width: 720px) {
  .excursion-kpis {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}

.ex-kpi {
  display: grid;
  gap: 4px;
  padding: 8px 10px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-data-inset, var(--nt-bg-0));
  border: 1px solid var(--nt-border-0);
}

.ex-kpi--alert {
  border-color: color-mix(in srgb, var(--nt-danger) 50%, var(--nt-border-1));
  background: color-mix(in srgb, var(--nt-danger) 8%, var(--nt-data-bg));
}

.ex-kpi__k {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  white-space: nowrap;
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
  border-bottom: 1px solid var(--nt-row-border, var(--nt-border-0));
  white-space: nowrap;
}

.bucket-tbl th {
  font-weight: 500;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  text-align: left;
  border-bottom: 1px solid var(--nt-th-border, var(--nt-border-1));
}

.bucket-tbl tbody tr:last-child td {
  border-bottom: 0;
}

.bucket-tbl tbody tr:hover td {
  background: var(--nt-row-hover, var(--nt-bg-2));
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
  margin-left: 4px;
  font-style: normal;
  font-size: var(--nt-fs-micro);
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

.tca-danger {
  color: var(--nt-danger);
}

.tca-warn {
  color: var(--nt-warn);
}

.tca-success {
  color: var(--nt-success);
}
</style>
