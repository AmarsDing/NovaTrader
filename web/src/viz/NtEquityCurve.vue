<script setup lang="ts">
import { computed } from 'vue'
import NtEmpty from '@/ui/NtEmpty.vue'
import NtEChart from './NtEChart.vue'
import { CHART_TEXT_STYLE, colorWithAlpha, useChartPalette } from '@/theme/tokens'
import type { EquityPoint } from '@/api/backtest'
import type { EChartsCoreOption } from 'echarts/core'

export type EquityScaleMode = 'auto' | 'nav' | 'absolute'

export interface EquityRibbonPoint {
  day: string
  rollingSharpe?: number | null
  regime?: string | null
}

export interface EquityTradePin {
  id: string
  day: string
  symbol?: string
  side: 'buy' | 'sell'
  price?: number | null
  pnlPct?: number | null
  label?: string
}

const props = withDefaults(
  defineProps<{
    points?: EquityPoint[]
    height?: string
    /** 坐标尺度：'nav'（净值基准 1.000）、'absolute'（绝对资金）、'auto'（默认自动识别）。 */
    scaleMode?: EquityScaleMode
    /** 可选第三同步副图数据（Rolling 60D Sharpe / Regime 标签）。 */
    ribbon?: EquityRibbonPoint[]
    /** 若未传外部 ribbon，开启后可按日收益序列客户端自动计算 Rolling 60D Sharpe。 */
    showRollingSharpe?: boolean
    /** 可点击成交图钉（叠加在权益主图上，点击触发 select-trade）。 */
    tradePins?: EquityTradePin[]
  }>(),
  {
    points: () => [],
    height: '300px',
    scaleMode: 'auto',
    ribbon: () => [],
    showRollingSharpe: false,
    tradePins: () => [],
  },
)

const emit = defineEmits<{
  (e: 'select-trade', trade: EquityTradePin): void
}>()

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

function resolveMonoFont(): string {
  if (typeof document === 'undefined') return CHART_TEXT_STYLE.fontFamily
  return getComputedStyle(document.documentElement).getPropertyValue('--nt-font-mono').trim() || CHART_TEXT_STYLE.fontFamily
}

/** 统一回撤为水下负百分点（null 保持 null，严守「没取到 ≠ 0」）。 */
function toUnderwaterPct(v: number | null): number | null {
  if (!isFiniteNum(v)) return null
  if (v === 0) return 0
  return -Number((Math.abs(v) * 100).toFixed(2))
}

/** 从权益序列计算 Rolling 60D 年化夏普（窗口不足或方差为 0 返回 null，不编造 0）。 */
function computeRollingSharpe60(equities: (number | null)[]): (number | null)[] {
  const n = equities.length
  const out: (number | null)[] = new Array(n).fill(null)
  const rets: (number | null)[] = new Array(n).fill(null)
  for (let i = 1; i < n; i += 1) {
    const prev = equities[i - 1]
    const cur = equities[i]
    if (isFiniteNum(prev) && isFiniteNum(cur) && prev > 0) {
      rets[i] = (cur - prev) / prev
    }
  }
  const win = 60
  for (let i = win; i < n; i += 1) {
    const sample: number[] = []
    for (let j = i - win + 1; j <= i; j += 1) {
      const r = rets[j]
      if (isFiniteNum(r)) sample.push(r)
    }
    if (sample.length < Math.min(20, win)) continue
    const mean = sample.reduce((a, b) => a + b, 0) / sample.length
    const variance = sample.reduce((acc, r) => acc + (r - mean) * (r - mean), 0) / sample.length
    const std = Math.sqrt(variance)
    if (std > 1e-12) {
      out[i] = Number(((mean / std) * Math.sqrt(252)).toFixed(2))
    }
  }
  return out
}

const option = computed<EChartsCoreOption | null>(() => {
  if (!props.points.length) return null
  const p = palette.value
  const monoFont = resolveMonoFont()
  const days = props.points.map((pt) => pt.day)
  const equityVals = props.points.map((pt) => (isFiniteNum(pt.equity) ? pt.equity : null))
  const benchVals = props.points.map((pt) => (isFiniteNum(pt.benchmark) ? pt.benchmark : null))
  const hasBenchmark = benchVals.some((v) => v !== null)
  const drawdownPct = props.points.map((pt) => toUnderwaterPct(pt.drawdown))
  const hasDrawdown = drawdownPct.some((v) => v !== null)

  const firstEquity = equityVals.find((v): v is number => v !== null && v > 0) ?? null
  const firstBench = benchVals.find((v): v is number => v !== null && v > 0) ?? null
  const isNavScale =
    props.scaleMode === 'nav'
      ? true
      : props.scaleMode === 'absolute'
        ? false
        : firstEquity !== null && firstEquity >= 0.05 && firstEquity <= 20

  // 第三同步副图（Rolling 60D Sharpe / Regime）
  const ribbonByDay = new Map<string, EquityRibbonPoint>()
  for (const item of props.ribbon) {
    ribbonByDay.set(item.day, item)
  }
  const externalSharpe = days.map((d) => {
    const v = ribbonByDay.get(d)?.rollingSharpe
    return isFiniteNum(v) ? Number(v.toFixed(2)) : null
  })
  const hasExternalSharpe = externalSharpe.some((v) => v !== null)
  const sharpeVals = hasExternalSharpe
    ? externalSharpe
    : props.showRollingSharpe
      ? computeRollingSharpe60(equityVals)
      : days.map(() => null)
  const regimeByIdx = days.map((d) => ribbonByDay.get(d)?.regime ?? null)
  const hasRibbon = sharpeVals.some((v) => v !== null) || regimeByIdx.some((r) => Boolean(r))

  // 交易图钉点列（与权益主图按交易日锚定）
  const dayToIdx = new Map<string, number>()
  days.forEach((d, idx) => dayToIdx.set(d, idx))
  const tradePinPoints = props.tradePins
    .map((pin) => {
      const idx = dayToIdx.get(pin.day)
      if (idx === undefined) return null
      const eq = equityVals[idx]
      if (!isFiniteNum(eq)) return null
      return {
        value: [pin.day, eq],
        tradePin: pin,
        symbol: pin.side === 'buy' ? 'triangle' : 'pin',
        symbolSize: 11,
        itemStyle: {
          color: pin.side === 'buy' ? p.up : p.down,
          borderColor: p.bg1,
          borderWidth: 1,
        },
      }
    })
    .filter((pt): pt is NonNullable<typeof pt> => pt !== null)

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
          fontSize: 11,
          fontFamily: monoFont,
        },
        data: [{ yAxis: 1 }],
      }
    : undefined

  const legendData = [
    '策略权益',
    ...(hasBenchmark ? ['基准'] : []),
    ...(hasDrawdown ? ['水下回撤'] : []),
    ...(hasRibbon ? ['60D夏普'] : []),
    ...(tradePinPoints.length ? ['成交点'] : []),
  ]

  const tooltipFormatter = (params: unknown): string => {
    const list = Array.isArray(params) ? params : [params]
    const first = list[0] as { dataIndex?: number; data?: { tradePin?: EquityTradePin } } | undefined
    const pinHit = list.find(
      (item) => Boolean((item as { data?: { tradePin?: EquityTradePin } })?.data?.tradePin),
    ) as { data?: { tradePin?: EquityTradePin } } | undefined
    const idx =
      typeof first?.dataIndex === 'number'
        ? first.dataIndex
        : pinHit?.data?.tradePin
          ? (dayToIdx.get(pinHit.data.tradePin.day) ?? -1)
          : -1
    const pt = idx >= 0 ? props.points[idx] : undefined
    if (!pt) return ''

    const eqText = isFiniteNum(pt.equity) ? (isNavScale ? pt.equity.toFixed(3) : pt.equity.toFixed(2)) : '—'
    const bmText = isFiniteNum(pt.benchmark) ? (isNavScale ? pt.benchmark.toFixed(3) : pt.benchmark.toFixed(2)) : '—'

    // 累计收益差（策略累计收益率 - 基准累计收益率），杜绝不同量纲下的原始比值失真
    let alphaText = '—'
    let alphaColor = p.text2
    if (
      isFiniteNum(pt.equity) &&
      isFiniteNum(pt.benchmark) &&
      firstEquity !== null &&
      firstBench !== null
    ) {
      const stratCumRetPct = (pt.equity / firstEquity - 1) * 100
      const benchCumRetPct = (pt.benchmark / firstBench - 1) * 100
      const alphaPct = stratCumRetPct - benchCumRetPct
      if (Number.isFinite(alphaPct)) {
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
    if (hasRibbon) {
      const shVal = sharpeVals[idx] ?? null
      const regVal = regimeByIdx[idx] ?? null
      rows.push(
        `<div style="display:flex;justify-content:space-between;gap:14px"><span style="color:${p.ai}">60D夏普</span><span style="color:${p.text1}">${shVal !== null ? shVal.toFixed(2) : '—'}</span></div>`,
      )
      if (regVal) {
        rows.push(
          `<div style="display:flex;justify-content:space-between;gap:14px"><span style="color:${p.text3}">气候阶段</span><span style="color:${p.warn}">${escapeHtml(regVal)}</span></div>`,
        )
      }
    }
    if (pinHit?.data?.tradePin) {
      const tp = pinHit.data.tradePin
      const sideLabel = tp.side === 'buy' ? '买入' : '卖出'
      const sideColor = tp.side === 'buy' ? p.up : p.down
      const extra = tp.label || tp.symbol || ''
      rows.push(
        `<div style="margin-top:4px;padding-top:4px;border-top:1px solid ${p.border1};color:${sideColor}">● ${sideLabel}${extra ? ` ${escapeHtml(extra)}` : ''} (点击回放)</div>`,
      )
    }
    return `<div style="font-family:${monoFont};font-variant-numeric:tabular-nums">${rows.join('')}</div>`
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

  if (tradePinPoints.length) {
    baseSeries.push({
      name: '成交点',
      type: 'scatter',
      xAxisIndex: 0,
      yAxisIndex: 0,
      z: 6,
      data: tradePinPoints,
    })
  }

  // 单图：无回撤且无第 3 副图
  if (!hasDrawdown && !hasRibbon) {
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
        axisLabel: { color: p.text3, fontSize: 11, fontFamily: monoFont },
      },
      yAxis: {
        type: 'value',
        scale: true,
        splitLine: { lineStyle: { color: p.border1 } },
        axisLabel: {
          color: p.text3,
          fontSize: 11,
          fontFamily: monoFont,
          formatter: (v: number) => (isNavScale ? v.toFixed(2) : String(v)),
        },
      },
      series: baseSeries,
    }
  }

  const makeDdSeries = (axisIdx: number): Record<string, unknown> => ({
    name: '水下回撤',
    type: 'line',
    xAxisIndex: axisIdx,
    yAxisIndex: axisIdx,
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
              fontSize: 11,
              fontFamily: monoFont,
              formatter: () => `${maxDdValue.toFixed(1)}%`,
            },
            data: [{ name: 'MaxDD', coord: [days[maxDdIndex]!, maxDdValue], value: maxDdValue }],
          },
        }
      : {}),
  })

  const makeRibbonSeries = (axisIdx: number): Record<string, unknown> => ({
    name: '60D夏普',
    type: 'line',
    xAxisIndex: axisIdx,
    yAxisIndex: axisIdx,
    showSymbol: false,
    data: sharpeVals,
    lineStyle: { width: 1.2, color: p.ai },
    itemStyle: { color: p.ai },
    areaStyle: { color: colorWithAlpha(p.ai, 0.14) },
    markLine: {
      silent: true,
      symbol: 'none',
      lineStyle: { color: p.border2, type: 'dotted', width: 1 },
      label: { show: false },
      data: [{ yAxis: 0 }],
    },
  })

  // 双图：保留原有 54% 净值 + 22% 回撤布局（或净值 + 60D 夏普）
  if (!hasRibbon || !hasDrawdown) {
    const secondSeries = hasDrawdown ? makeDdSeries(1) : makeRibbonSeries(1)
    const secondYAxis = hasDrawdown
      ? {
          type: 'value',
          gridIndex: 1,
          max: 0,
          splitNumber: 2,
          splitLine: { lineStyle: { color: p.border1, type: 'dashed' } },
          axisLabel: {
            color: p.text3,
            fontSize: 11,
            fontFamily: monoFont,
            formatter: (v: number) => `${v.toFixed(0)}%`,
          },
        }
      : {
          type: 'value',
          gridIndex: 1,
          splitNumber: 2,
          splitLine: { lineStyle: { color: p.border1, type: 'dashed' } },
          axisLabel: {
            color: p.text3,
            fontSize: 11,
            fontFamily: monoFont,
            formatter: (v: number) => v.toFixed(1),
          },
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
          axisLabel: { color: p.text3, fontSize: 11, fontFamily: monoFont },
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
            fontSize: 11,
            fontFamily: monoFont,
            formatter: (v: number) => (isNavScale ? v.toFixed(2) : String(v)),
          },
        },
        secondYAxis,
      ],
      series: [...baseSeries, secondSeries],
    }
  }

  // 三图同步：主图权益（46%）+ 水下回撤（18%）+ Rolling 60D Sharpe/Regime 带（18%）
  return {
    animation: false,
    axisPointer: { link: [{ xAxisIndex: 'all' }] },
    grid: [
      { top: 24, right: 16, left: 54, height: '44%' },
      { top: '57%', right: 16, left: 54, height: '16%' },
      { top: '77%', right: 16, left: 54, height: '16%' },
    ],
    tooltip: {
      trigger: 'axis',
      formatter: tooltipFormatter,
    },
    legend: { top: 0, data: legendData, textStyle: { color: p.text3, fontSize: 11 }, itemWidth: 14 },
    dataZoom: [{ type: 'inside', xAxisIndex: [0, 1, 2] }],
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
        axisLabel: { show: false },
      },
      {
        type: 'category',
        gridIndex: 2,
        data: days,
        axisLine: { lineStyle: { color: p.border2 } },
        axisTick: { show: false },
        axisLabel: { color: p.text3, fontSize: 11, fontFamily: monoFont },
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
          fontSize: 11,
          fontFamily: monoFont,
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
          fontSize: 11,
          fontFamily: monoFont,
          formatter: (v: number) => `${v.toFixed(0)}%`,
        },
      },
      {
        type: 'value',
        gridIndex: 2,
        splitNumber: 2,
        splitLine: { lineStyle: { color: p.border1, type: 'dashed' } },
        axisLabel: {
          color: p.text3,
          fontSize: 11,
          fontFamily: monoFont,
          formatter: (v: number) => v.toFixed(1),
        },
      },
    ],
    series: [...baseSeries, makeDdSeries(1), makeRibbonSeries(2)],
  }
})

function onChartClick(params: unknown) {
  const item = params as { data?: { tradePin?: EquityTradePin } }
  if (item?.data?.tradePin) {
    emit('select-trade', item.data.tradePin)
  }
}
</script>

<template>
  <NtEChart v-if="option" :option="option" :height="height" @chart-click="onChartClick" />
  <NtEmpty
    v-else
    state="missing"
    title="报告未返回权益序列"
    hint="回测或账本产出净值序列后将在此展示策略与基准曲线"
  />
</template>
