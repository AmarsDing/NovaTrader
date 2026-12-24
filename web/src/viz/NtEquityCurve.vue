<script setup lang="ts">
import { computed } from 'vue'
import NtEmpty from '@/ui/NtEmpty.vue'
import NtEChart from './NtEChart.vue'
import { CHART_TEXT_STYLE, colorWithAlpha, useChartPalette } from '@/theme/tokens'
import type { EquityPoint } from '@/api/backtest'
import type { EChartsCoreOption } from 'echarts/core'

const props = withDefaults(
  defineProps<{
    points?: EquityPoint[]
    height?: string
  }>(),
  { points: () => [], height: '300px' },
)

const palette = useChartPalette()

function escapeHtml(raw: unknown): string {
  return String(raw ?? '')
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;')
}

function isFiniteNum(v: unknown): v is number {
  return typeof v === 'number' && Number.isFinite(v)
}

/** 统一回撤为水下负百分点（null 保持 null，严守「没取到 ≠ 0」）。 */
function toUnderwaterPct(v: number | null): number | null {
  if (!isFiniteNum(v)) return null
  if (v === 0) return 0
  return -Number((Math.abs(v) * 100).toFixed(2))
}

const option = computed<EChartsCoreOption | null>(() => {
  if (!props.points.length) return null
  const p = palette.value
  const days = props.points.map((pt) => pt.day)
  const equityVals = props.points.map((pt) => (isFiniteNum(pt.equity) ? pt.equity : null))
  const benchVals = props.points.map((pt) => (isFiniteNum(pt.benchmark) ? pt.benchmark : null))
  const hasBenchmark = benchVals.some((v) => v !== null)
  const drawdownPct = props.points.map((pt) => toUnderwaterPct(pt.drawdown))
  const hasDrawdown = drawdownPct.some((v) => v !== null)

  const firstEquity = equityVals.find((v): v is number => v !== null) ?? null
  const isNavScale = firstEquity !== null && firstEquity >= 0.05 && firstEquity <= 20

  // 定位最大回撤点（仅当存在严格负回撤时标注 MaxDD markPoint）。
  let maxDdIndex = -1
  let maxDdValue = 0
  drawdownPct.forEach((v, idx) => {
    if (v !== null && v < maxDdValue) {
      maxDdValue = v
      maxDdIndex = idx
    }
  })

  const navMarkLine = isNavScale
    ? {
        silent: true,
        symbol: 'none',
        lineStyle: { color: p.border2, type: 'dashed', width: 1 },
        label: {
          show: true,
          position: 'insideEndTop',
          formatter: '1.000',
          color: p.text3,
          fontSize: 10,
          fontFamily: CHART_TEXT_STYLE.fontFamily,
        },
        data: [{ yAxis: 1 }],
      }
    : undefined

  const legendData = ['策略权益', ...(hasBenchmark ? ['基准'] : []), ...(hasDrawdown ? ['水下回撤'] : [])]

  const tooltipFormatter = (params: unknown): string => {
    const list = Array.isArray(params) ? params : [params]
    const first = list[0] as { dataIndex?: number } | undefined
    const idx = typeof first?.dataIndex === 'number' ? first.dataIndex : -1
    const pt = idx >= 0 ? props.points[idx] : undefined
    if (!pt) return ''

    const eqText = isFiniteNum(pt.equity) ? pt.equity.toFixed(3) : '—'
    const bmText = isFiniteNum(pt.benchmark) ? pt.benchmark.toFixed(3) : '—'

    let alphaText = '—'
    let alphaColor = p.text2
    if (isFiniteNum(pt.equity) && isFiniteNum(pt.benchmark)) {
      const alphaPct = isNavScale
        ? (pt.equity - pt.benchmark) * 100
        : pt.benchmark !== 0
          ? ((pt.equity - pt.benchmark) / Math.abs(pt.benchmark)) * 100
          : null
      if (alphaPct !== null && Number.isFinite(alphaPct)) {
        alphaText = `${alphaPct > 0 ? '+' : ''}${alphaPct.toFixed(2)}%`
        alphaColor = alphaPct > 0 ? p.up : alphaPct < 0 ? p.down : p.text2
      }
    }

    const ddVal = drawdownPct[idx] ?? null
    const ddText = ddVal !== null ? `${ddVal.toFixed(2)}%` : '—'

    const rows = [
      `<div style="font-weight:600;color:${p.text0};margin-bottom:4px">${escapeHtml(pt.day)}</div>`,
      `<div style="display:flex;justify-content:space-between;gap:14px"><span style="color:${p.accent}">策略净值</span><span style="color:${p.text0};font-weight:600">${eqText}</span></div>`,
    ]
    if (hasBenchmark) {
      rows.push(
        `<div style="display:flex;justify-content:space-between;gap:14px"><span style="color:${p.text3}">基准</span><span style="color:${p.text1}">${bmText}</span></div>`,
        `<div style="display:flex;justify-content:space-between;gap:14px"><span style="color:${p.text2}">超额 Alpha</span><span style="color:${alphaColor};font-weight:600">${alphaText}</span></div>`,
      )
    }
    if (hasDrawdown) {
      rows.push(
        `<div style="display:flex;justify-content:space-between;gap:14px"><span style="color:${p.danger}">水下回撤</span><span style="color:${ddVal !== null && ddVal < 0 ? p.danger : p.text2};font-weight:600">${ddText}</span></div>`,
      )
    }
    return rows.join('')
  }

  const baseSeries: Record<string, unknown>[] = [
    {
      name: '策略权益',
      type: 'line',
      xAxisIndex: 0,
      yAxisIndex: 0,
      showSymbol: false,
      data: equityVals,
      lineStyle: { width: 1.6, color: p.accent },
      itemStyle: { color: p.accent },
      areaStyle: { color: colorWithAlpha(p.accent, 0.1) },
      ...(navMarkLine ? { markLine: navMarkLine } : {}),
    },
    {
      name: '基准',
      type: 'line',
      xAxisIndex: 0,
      yAxisIndex: 0,
      showSymbol: false,
      data: benchVals,
      lineStyle: { width: 1.2, color: p.text3, type: 'dashed' },
      itemStyle: { color: p.text3 },
    },
  ]

  if (!hasDrawdown) {
    return {
      animation: false,
      grid: { top: 24, right: 16, bottom: 24, left: 54 },
      tooltip: {
        trigger: 'axis',
        formatter: tooltipFormatter,
      },
      legend: { top: 0, data: legendData, textStyle: { color: p.text3, fontSize: 11 }, itemWidth: 14 },
      dataZoom: [{ type: 'inside', xAxisIndex: [0] }],
      xAxis: {
        type: 'category',
        data: days,
        axisLine: { lineStyle: { color: p.border2 } },
        axisTick: { show: false },
        axisLabel: { color: p.text3, fontSize: 10, fontFamily: CHART_TEXT_STYLE.fontFamily },
      },
      yAxis: {
        type: 'value',
        scale: true,
        splitLine: { lineStyle: { color: p.border1 } },
        axisLabel: {
          color: p.text3,
          fontSize: 10,
          fontFamily: CHART_TEXT_STYLE.fontFamily,
          formatter: (v: number) => (isNavScale ? v.toFixed(2) : String(v)),
        },
      },
      series: baseSeries,
    }
  }

  const ddSeries: Record<string, unknown> = {
    name: '水下回撤',
    type: 'line',
    xAxisIndex: 1,
    yAxisIndex: 1,
    showSymbol: false,
    data: drawdownPct,
    lineStyle: { width: 1.2, color: p.danger },
    itemStyle: { color: p.danger },
    areaStyle: { color: colorWithAlpha(p.danger, 0.22) },
    ...(maxDdIndex >= 0
      ? {
          markPoint: {
            symbol: 'pin',
            symbolSize: 28,
            itemStyle: { color: p.danger, borderColor: p.bg2, borderWidth: 1 },
            label: {
              color: p.text0,
              fontSize: 9,
              fontFamily: CHART_TEXT_STYLE.fontFamily,
              formatter: () => `${maxDdValue.toFixed(1)}%`,
            },
            data: [{ name: 'MaxDD', coord: [days[maxDdIndex]!, maxDdValue], value: maxDdValue }],
          },
        }
      : {}),
  }

  return {
    animation: false,
    axisPointer: { link: [{ xAxisIndex: 'all' }] },
    grid: [
      { top: 24, right: 16, left: 54, height: '54%' },
      { top: '70%', right: 16, left: 54, height: '22%' },
    ],
    tooltip: {
      trigger: 'axis',
      formatter: tooltipFormatter,
    },
    legend: { top: 0, data: legendData, textStyle: { color: p.text3, fontSize: 11 }, itemWidth: 14 },
    dataZoom: [{ type: 'inside', xAxisIndex: [0, 1] }],
    xAxis: [
      {
        type: 'category',
        gridIndex: 0,
        data: days,
        axisLine: { lineStyle: { color: p.border2 } },
        axisTick: { show: false },
        axisLabel: { show: false },
      },
      {
        type: 'category',
        gridIndex: 1,
        data: days,
        axisLine: { lineStyle: { color: p.border2 } },
        axisTick: { show: false },
        axisLabel: { color: p.text3, fontSize: 10, fontFamily: CHART_TEXT_STYLE.fontFamily },
      },
    ],
    yAxis: [
      {
        type: 'value',
        gridIndex: 0,
        scale: true,
        splitLine: { lineStyle: { color: p.border1 } },
        axisLabel: {
          color: p.text3,
          fontSize: 10,
          fontFamily: CHART_TEXT_STYLE.fontFamily,
          formatter: (v: number) => (isNavScale ? v.toFixed(2) : String(v)),
        },
      },
      {
        type: 'value',
        gridIndex: 1,
        max: 0,
        splitNumber: 2,
        splitLine: { lineStyle: { color: p.border1, type: 'dashed' } },
        axisLabel: {
          color: p.text3,
          fontSize: 10,
          fontFamily: CHART_TEXT_STYLE.fontFamily,
          formatter: (v: number) => `${v.toFixed(0)}%`,
        },
      },
    ],
    series: [...baseSeries, ddSeries],
  }
})
</script>

<template>
  <NtEChart v-if="option" :option="option" :height="height" />
  <NtEmpty
    v-else
    state="missing"
    title="报告未返回权益序列"
    hint="回测或账本产出净值序列后将在此展示策略与基准曲线"
  />
</template>
