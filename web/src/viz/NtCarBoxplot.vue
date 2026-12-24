<script setup lang="ts">
/**
 * 历史事件研究（Event Study）T+1 / T+5 / T+20 CAR 分布箱线图（曜石 Obsidian）：
 * - 顶部 3 栏中位数/胜率 KPI 摘要带 + 下方 ECharts BoxplotChart 分布（含 min/max 须线与 0% 基准线）；
 * - 严守样本门禁与「没取到 ≠ 0」：当 sampleN < 3 或标记 insufficientSample 时，
 *   显式渲染「历史样本不足 (N<3)」实线内嵌守卫卡，绝不绘制误导性箱线图或伪造 0% 胜率；
 * - 支持 height="100%" 弹性填充与统计显著性 / 样本量徽标；
 * - 零裸色，全部从 useChartPalette 与 --nt-* 语义令牌读取。
 * 纯展示组件（禁引 store/router）。
 */
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import * as echarts from 'echarts/core'
import { BoxplotChart, ScatterChart } from 'echarts/charts'
import { GridComponent, MarkLineComponent, TooltipComponent } from 'echarts/components'
import { CanvasRenderer } from 'echarts/renderers'
import { CHART_TEXT_STYLE, colorWithAlpha, useChartPalette } from '@/theme/tokens'
import { useVisualRendering } from '@/theme/visual-quality'
import NtBadge, { type BadgeTone } from '@/ui/NtBadge.vue'
import NtHint from '@/ui/NtHint.vue'
import NtMissing from '@/ui/NtMissing.vue'
import NtSkeleton from '@/ui/NtSkeleton.vue'

echarts.use([BoxplotChart, ScatterChart, GridComponent, MarkLineComponent, TooltipComponent, CanvasRenderer])

export type CarHorizonKey = 't1' | 't5' | 't20'

export interface CarHorizonPoint {
  sampleN: number | null
  insufficientSample?: boolean
  min?: number | null
  p25: number | null
  median: number | null
  p75: number | null
  max?: number | null
  winRate: number | null
  outliers?: number[]
  pValue?: number | null
  tStat?: number | null
}

export interface CarStudyInput {
  sampleN: number | null
  insufficientSample?: boolean
  note?: string
  pValue?: number | null
  tStat?: number | null
  significant?: boolean
  t1: CarHorizonPoint
  t5: CarHorizonPoint
  t20: CarHorizonPoint
}

const HORIZONS: Array<{ key: CarHorizonKey; label: string }> = [
  { key: 't1', label: 'T+1' },
  { key: 't5', label: 'T+5' },
  { key: 't20', label: 'T+20' },
]

const props = withDefaults(
  defineProps<{
    study?: CarStudyInput | null
    title?: string
    height?: string
    loading?: boolean
    /** 'ratio': 小数比率（0.032 → +3.20%）；'pct': 已是百分点（3.2 → +3.20%）。 */
    valueFormat?: 'ratio' | 'pct'
    /** 胜率输入口径：'ratio'（0..1 → 0..100%）、'pct'（已是 0..100）、'auto'（默认兼容）。 */
    winRateFormat?: 'auto' | 'ratio' | 'pct'
  }>(),
  {
    study: null,
    title: '历史事件 CAR 分布',
    height: '220px',
    loading: false,
    valueFormat: 'ratio',
    winRateFormat: 'auto',
  },
)

const emit = defineEmits<{
  (e: 'select-horizon', horizon: CarHorizonKey): void
}>()

const chartEl = ref<HTMLDivElement | null>(null)
const palette = useChartPalette()
const visual = useVisualRendering(chartEl)

let chart: echarts.ECharts | null = null
let observer: ResizeObserver | null = null
let resizeRaf: number | null = null

const isFillHeight = computed(() => props.height === '100%')

function toPct(val: number | null | undefined): number | null {
  if (val === null || val === undefined || !Number.isFinite(val)) return null
  return props.valueFormat === 'ratio' ? val * 100 : val
}

function formatSignedPct(val: number | null | undefined): string | null {
  const pct = toPct(val)
  if (pct === null) return null
  const sign = pct > 0 ? '+' : ''
  return `${sign}${pct.toFixed(2)}%`
}

function escapeHtml(raw: unknown): string {
  return String(raw ?? '')
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;')
}

function resolveMonoFont(): string {
  if (typeof document === 'undefined') return CHART_TEXT_STYLE.fontFamily
  return getComputedStyle(document.documentElement).getPropertyValue('--nt-font-mono').trim() || CHART_TEXT_STYLE.fontFamily
}

function formatWinRate(val: number | null | undefined): string | null {
  if (val === null || val === undefined || !Number.isFinite(val)) return null
  const pct =
    props.winRateFormat === 'ratio'
      ? val * 100
      : props.winRateFormat === 'pct'
        ? val
        : val <= 1 && val >= 0
          ? val * 100
          : val
  return `${pct.toFixed(0)}%`
}

function horizonInsufficient(h: CarHorizonPoint | undefined): boolean {
  if (!h) return true
  if (h.insufficientSample) return true
  if (h.sampleN !== null && h.sampleN < 3) return true
  return h.median === null || h.p25 === null || h.p75 === null
}

const isOverallInsufficient = computed(() => {
  if (!props.study) return true
  if (props.study.insufficientSample) return true
  if (props.study.sampleN === null || props.study.sampleN < 3) return true
  return HORIZONS.every(({ key }) => horizonInsufficient(props.study?.[key]))
})

const significanceBadge = computed<{ label: string; tone: BadgeTone } | null>(() => {
  const st = props.study
  if (!st || isOverallInsufficient.value) return null
  const pVal =
    typeof st.pValue === 'number' && Number.isFinite(st.pValue)
      ? st.pValue
      : typeof st.t5?.pValue === 'number' && Number.isFinite(st.t5.pValue)
        ? st.t5.pValue
        : null
  if (pVal !== null) {
    const stars = pVal < 0.01 ? ' **' : pVal < 0.05 ? ' *' : ''
    const pText = pVal < 0.001 ? '<0.001' : pVal.toFixed(3)
    return {
      label: `p=${pText}${stars}`,
      tone: pVal < 0.05 ? 'up' : 'neutral',
    }
  }
  if (st.significant === true) {
    return { label: '统计显著', tone: 'up' }
  }
  if (typeof st.tStat === 'number' && Number.isFinite(st.tStat)) {
    const absT = Math.abs(st.tStat)
    return {
      label: `t=${st.tStat > 0 ? '+' : ''}${st.tStat.toFixed(2)}`,
      tone: absT >= 1.96 ? 'up' : 'neutral',
    }
  }
  return null
})

const kpiCards = computed(() =>
  HORIZONS.map(({ key, label }) => {
    const raw = props.study?.[key]
    const blocked = isOverallInsufficient.value || horizonInsufficient(raw)
    const medianPct = blocked ? null : toPct(raw?.median)
    return {
      key,
      label,
      blocked,
      sampleN: raw?.sampleN ?? null,
      medianNum: medianPct,
      medianText: blocked ? null : formatSignedPct(raw?.median),
      winRateText: blocked ? null : formatWinRate(raw?.winRate),
      iqrText:
        blocked || raw?.p25 == null || raw?.p75 == null
          ? null
          : `${formatSignedPct(raw.p25)} ~ ${formatSignedPct(raw.p75)}`,
    }
  }),
)

const chartOption = computed<echarts.EChartsCoreOption | null>(() => {
  if (isOverallInsufficient.value || !props.study) return null
  const p = palette.value

  const boxData = HORIZONS.map(({ key }) => {
    const h = props.study![key]
    if (horizonInsufficient(h)) return null
    const p25 = toPct(h.p25)!
    const median = toPct(h.median)!
    const p75 = toPct(h.p75)!
    // 严守「没取到 ≠ 伪造数值」：未提供 min/max 时收敛为 IQR 盒体 [p25, p75]，不虚构须线边界。
    const minVal = toPct(h.min)
    const maxVal = toPct(h.max)
    const low = minVal !== null ? Math.min(minVal, p25) : p25
    const high = maxVal !== null ? Math.max(maxVal, p75) : p75
    const toneColor = median > 0 ? p.up : median < 0 ? p.down : p.accent
    return {
      value: [
        Number(low.toFixed(2)),
        Number(p25.toFixed(2)),
        Number(median.toFixed(2)),
        Number(p75.toFixed(2)),
        Number(high.toFixed(2)),
      ],
      hasMin: minVal !== null,
      hasMax: maxVal !== null,
      itemStyle: {
        color: colorWithAlpha(toneColor, 0.2),
        borderColor: toneColor,
        borderWidth: 1.6,
      },
    }
  })

  const outliers: Array<[number, number]> = []
  HORIZONS.forEach(({ key }, idx) => {
    const h = props.study![key]
    if (horizonInsufficient(h) || !h.outliers?.length) return
    for (const ov of h.outliers) {
      const pct = toPct(ov)
      if (pct !== null) outliers.push([idx, Number(pct.toFixed(2))])
    }
  })

  const monoFont = resolveMonoFont()

  return {
    backgroundColor: 'transparent',
    grid: { left: 48, right: 16, top: 18, bottom: 26 },
    tooltip: {
      trigger: 'item',
      confine: true,
      backgroundColor: p.bg2,
      borderColor: p.border1,
      borderWidth: 1,
      padding: [6, 10],
      extraCssText: 'font-variant-numeric: tabular-nums;',
      textStyle: { color: p.text1, fontSize: 12, fontFamily: monoFont },
      formatter: (params: unknown) => {
        const item = params as {
          name?: string
          value?: number[]
          seriesType?: string
          data?: { hasMin?: boolean; hasMax?: boolean }
        }
        if (item.seriesType === 'scatter' && Array.isArray(item.value)) {
          const hLabel = escapeHtml(HORIZONS[item.value[0]]?.label ?? '')
          return `<div style="font-variant-numeric:tabular-nums">${hLabel} 离群值：${item.value[1] > 0 ? '+' : ''}${item.value[1].toFixed(2)}%</div>`
        }
        const v = item.value
        if (!Array.isArray(v) || v.length < 5) return ''
        const offset = v.length === 6 ? 1 : 0
        const fmt = (n: number) => `${n > 0 ? '+' : ''}${n.toFixed(2)}%`
        const highText = item.data?.hasMax ? fmt(v[offset + 4]) : '—'
        const lowText = item.data?.hasMin ? fmt(v[offset]) : '—'
        return `<div style="font-variant-numeric:tabular-nums"><div style="font-weight:600;margin-bottom:2px">${escapeHtml(item.name)}</div>上须：${highText}<br/>P75：${fmt(v[offset + 3])}<br/>中位数：${fmt(v[offset + 2])}<br/>P25：${fmt(v[offset + 1])}<br/>下须：${lowText}</div>`
      },
    },
    xAxis: {
      type: 'category',
      data: HORIZONS.map((h) => h.label),
      axisLabel: { color: p.text2, fontSize: 11, fontFamily: CHART_TEXT_STYLE.fontFamily },
      axisLine: { lineStyle: { color: p.border1 } },
      axisTick: { show: false },
    },
    yAxis: {
      type: 'value',
      axisLabel: {
        color: p.text3,
        fontSize: 10,
        fontFamily: CHART_TEXT_STYLE.fontFamily,
        formatter: (v: number) => `${v > 0 ? '+' : ''}${v}%`,
      },
      splitLine: { lineStyle: { color: p.border1, type: 'dashed' } },
    },
    series: [
      {
        name: 'CAR',
        type: 'boxplot',
        boxWidth: [18, 36],
        data: boxData,
        markLine: {
          silent: true,
          symbol: 'none',
          lineStyle: { color: p.border2, type: 'dashed', width: 1.2 },
          label: {
            show: true,
            position: 'insideEndTop',
            formatter: '0%',
            color: p.text3,
            fontSize: 10,
            fontFamily: CHART_TEXT_STYLE.fontFamily,
          },
          data: [{ yAxis: 0 }],
        },
      },
      ...(outliers.length
        ? [
            {
              name: '离群点',
              type: 'scatter',
              symbolSize: 6,
              itemStyle: { color: p.warn },
              data: outliers,
            },
          ]
        : []),
    ],
  }
})

let mountedEl: HTMLDivElement | null = null

function renderChart() {
  if (!chart) return
  if (!chartOption.value) {
    chart.clear()
    return
  }
  const allowMotion = visual.value.visible && !visual.value.reducedMotion
  chart.setOption({ ...chartOption.value, animation: allowMotion }, true)
}

function scheduleResize() {
  if (resizeRaf !== null && typeof cancelAnimationFrame === 'function') {
    cancelAnimationFrame(resizeRaf)
  }
  const run = () => {
    resizeRaf = null
    if (!chart || !mountedEl) return
    if (mountedEl.clientWidth > 0 && mountedEl.clientHeight > 0) {
      chart.resize()
    }
  }
  if (typeof requestAnimationFrame === 'function') {
    resizeRaf = requestAnimationFrame(run)
  } else {
    run()
  }
}

function disposeChart() {
  if (resizeRaf !== null && typeof cancelAnimationFrame === 'function') {
    cancelAnimationFrame(resizeRaf)
    resizeRaf = null
  }
  observer?.disconnect()
  observer = null
  chart?.dispose()
  chart = null
  mountedEl = null
}

function initChart(el: HTMLDivElement) {
  chart = echarts.init(el, null, { renderer: 'canvas' })
  mountedEl = el
  chart.on('click', (params: unknown) => {
    const idx = (params as { dataIndex?: number }).dataIndex
    if (typeof idx === 'number' && HORIZONS[idx]) {
      emit('select-horizon', HORIZONS[idx].key)
    }
  })
  renderChart()
  observer = new ResizeObserver(scheduleResize)
  observer.observe(el)
}

function syncChart() {
  const el = chartEl.value
  const opt = chartOption.value
  if (!el || !opt) {
    if (chart) disposeChart()
    return
  }
  if (chart && mountedEl !== el) {
    disposeChart()
  }
  if (!chart) {
    initChart(el)
  } else {
    renderChart()
  }
}

onMounted(syncChart)
watch([chartEl, chartOption], syncChart, { flush: 'post' })

watch(palette, () => {
  renderChart()
})

watch(visual, () => {
  if (!chart || !chartOption.value) return
  const allowMotion = visual.value.visible && !visual.value.reducedMotion
  // Merge-only motion toggle so interactive state is preserved
  chart.setOption({ animation: allowMotion })
  if (!allowMotion) {
    const zr = chart.getZr?.()
    zr?.storage?.getDisplayList?.().forEach((item) => item.stopAnimation?.(undefined, true))
    zr?.refreshImmediately?.()
  }
})

onBeforeUnmount(() => {
  disposeChart()
})
</script>

<template>
  <section class="nt-car" :class="{ 'is-fill-height': isFillHeight }" aria-label="历史事件 CAR 分布">
    <header class="nt-car__head">
      <div class="nt-car__title-wrap">
        <h3 class="nt-car__title">{{ title }}</h3>
        <NtHint
          text="基于 pgvector 召回相似历史事件计算 T+1 / T+5 / T+20 累计超额收益（CAR）四分位分布与胜率。样本量 N<3 时强制拦截，杜绝小样本错觉。"
        />
      </div>

      <div class="nt-car__meta mono">
        <NtBadge v-if="significanceBadge" :tone="significanceBadge.tone">
          {{ significanceBadge.label }}
        </NtBadge>
        <NtBadge v-if="study && study.sampleN !== null" :tone="isOverallInsufficient ? 'warn' : 'accent'">
          样本 N={{ study.sampleN }}
        </NtBadge>
        <NtMissing v-else label="—" reason="样本未返回" />
      </div>
    </header>

    <div class="nt-car__kpi-strip" role="list" aria-label="各周期中位数与胜率">
      <div v-for="card in kpiCards" :key="card.key" role="listitem" class="nt-car__kpi-item">
        <button
          type="button"
          class="nt-car__kpi"
          @click="emit('select-horizon', card.key)"
        >
          <div class="nt-car__kpi-top">
            <span class="nt-car__kpi-label mono">{{ card.label }}</span>
            <span class="nt-car__kpi-win mono">
              胜率
              <template v-if="card.winRateText !== null">{{ card.winRateText }}</template>
              <NtMissing v-else label="—" />
            </span>
          </div>

          <div
            class="nt-car__kpi-med mono"
            :class="{
              'is-up': card.medianNum !== null && card.medianNum > 0,
              'is-down': card.medianNum !== null && card.medianNum < 0,
            }"
          >
            <template v-if="card.medianText !== null">{{ card.medianText }}</template>
            <NtMissing v-else label="—" :reason="card.blocked ? '样本不足' : '未返回'" />
          </div>

          <div class="nt-car__kpi-iqr mono">
            <template v-if="card.iqrText">{{ card.iqrText }}</template>
            <span v-else class="nt-car__kpi-muted">{{ card.blocked ? 'N<3 暂不统计' : '—' }}</span>
          </div>
        </button>
      </div>
    </div>

    <div v-if="loading" class="nt-car__loading">
      <NtSkeleton :rows="4" />
    </div>

    <div v-else-if="isOverallInsufficient" class="nt-car__guard" role="status">
      <div class="nt-car__guard-badge">
        <NtBadge tone="warn">小样本守卫</NtBadge>
        <strong class="nt-car__guard-title">历史样本不足 (N&lt;3)</strong>
      </div>
      <p class="nt-car__guard-note">
        {{ study?.note || '当前相似事件历史样本少于 3 条，暂不绘制箱线图，避免误导性分布推断。' }}
      </p>
    </div>

    <div v-else class="nt-car__stage">
      <div ref="chartEl" class="nt-car__canvas" :style="isFillHeight ? undefined : { height }" />
    </div>
  </section>
</template>

<style scoped>
.nt-car {
  display: flex;
  flex-direction: column;
  gap: 8px;
  min-width: 0;
  padding: 12px 16px;
  border-radius: var(--nt-radius-l);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-bg);
}

.nt-car.is-fill-height {
  height: 100%;
  min-height: 0;
}

.nt-car__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  min-height: 32px;
  padding-bottom: 8px;
  border-bottom: 1px solid var(--nt-border-0);
  flex-wrap: wrap;
}

.nt-car__title-wrap {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  white-space: nowrap;
}

.nt-car__title {
  margin: 0;
  font-size: var(--nt-fs-panel);
  font-weight: 600;
  line-height: 1.35;
  color: var(--nt-text-1);
  white-space: nowrap;
}

.nt-car__meta {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  flex-shrink: 0;
}

.nt-car__kpi-strip {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 8px;
}

.nt-car__kpi-item {
  min-width: 0;
  display: flex;
}

.nt-car__kpi {
  display: flex;
  flex-direction: column;
  width: 100%;
  gap: 4px;
  padding: 8px 12px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
  color: var(--nt-text-1);
  text-align: left;
  cursor: pointer;
  transition:
    border-color var(--nt-transition),
    background var(--nt-transition);
}

.nt-car__kpi:hover {
  border-color: var(--nt-border-2);
  background: var(--nt-bg-2);
}

.nt-car__kpi:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.nt-car__kpi-top {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 4px;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.nt-car__kpi-label {
  font-weight: 600;
  color: var(--nt-text-2);
}

.nt-car__kpi-med {
  font-size: var(--nt-fs-num-lg);
  font-weight: 600;
  line-height: 1.2;
  color: var(--nt-text-1);
}

.nt-car__kpi-med.is-up {
  color: var(--nt-up);
}

.nt-car__kpi-med.is-down {
  color: var(--nt-down);
}

.nt-car__kpi-iqr {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.nt-car__kpi-muted {
  color: var(--nt-text-3);
}

.nt-car__loading {
  padding: 8px 0;
}

.nt-car__guard {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  justify-content: center;
  flex: 1;
  gap: 8px;
  min-height: 124px;
  padding: 14px 16px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
}

.nt-car__guard-badge {
  display: inline-flex;
  align-items: center;
  gap: 8px;
}

.nt-car__guard-title {
  font-size: var(--nt-fs-panel);
  font-weight: 600;
  color: var(--nt-warn);
}

.nt-car__guard-note {
  margin: 0;
  font-size: var(--nt-fs-caption);
  line-height: 1.45;
  color: var(--nt-text-2);
  max-width: 72ch;
}

.nt-car__stage {
  display: flex;
  flex-direction: column;
  flex: 1;
  min-height: 0;
  border-radius: var(--nt-radius-m);
  background: var(--nt-data-inset);
  overflow: hidden;
}

.nt-car__canvas {
  width: 100%;
}

.nt-car.is-fill-height .nt-car__canvas {
  flex: 1;
  min-height: 140px;
  height: 100%;
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}
</style>
