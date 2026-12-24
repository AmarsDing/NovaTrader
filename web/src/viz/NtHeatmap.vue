<script setup lang="ts">
import { computed } from 'vue'
import NtEmpty from '@/ui/NtEmpty.vue'
import NtEChart from './NtEChart.vue'
import { useChartPalette } from '@/theme/tokens'
import type { EChartsCoreOption } from 'echarts/core'

export interface HeatCell {
  x: string
  y: string
  value: number | null
}

const props = withDefaults(
  defineProps<{
    cells?: HeatCell[]
    xLabels?: string[]
    yLabels?: string[]
    height?: string
  }>(),
  { cells: () => [], xLabels: () => [], yLabels: () => [], height: '240px' },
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

const option = computed<EChartsCoreOption | null>(() => {
  if (!props.cells.length || !props.xLabels.length || !props.yLabels.length) return null
  const p = palette.value
  const xs = props.xLabels
  const ys = props.yLabels
  const data = props.cells.map((cell) => {
    const val = typeof cell.value === 'number' && Number.isFinite(cell.value) ? cell.value : null
    return [xs.indexOf(cell.x), ys.indexOf(cell.y), val]
  })
  const values = props.cells
    .map((c) => c.value)
    .filter((v): v is number => typeof v === 'number' && Number.isFinite(v))
  const maxAbs = values.length ? Math.max(...values.map((v) => Math.abs(v))) : 0
  const vmax = maxAbs > 0 ? Number(maxAbs.toFixed(2)) : 1
  return {
    animation: false,
    grid: { top: 8, right: 12, bottom: 32, left: 56, containLabel: true },
    tooltip: {
      position: 'top',
      formatter: (params: unknown) => {
        const item = params as { value?: [number, number, number | null] }
        const v = item.value
        if (!Array.isArray(v)) return ''
        const xl = xs[v[0]] ?? ''
        const yl = ys[v[1]] ?? ''
        const num = v[2]
        const valid = typeof num === 'number' && Number.isFinite(num)
        const numText = valid ? `${num > 0 ? '+' : ''}${num.toFixed(2)}` : '—'
        const numColor = !valid || num === 0 ? p.text3 : num > 0 ? p.up : p.down
        return `<div style="font-variant-numeric:tabular-nums"><div style="color:${p.text2};margin-bottom:2px">${escapeHtml(yl)} · ${escapeHtml(xl)}</div><strong style="color:${numColor}">${numText}</strong></div>`
      },
    },
    xAxis: {
      type: 'category',
      data: xs,
      axisLabel: { color: p.text3, fontSize: 10 },
      axisLine: { show: false },
      axisTick: { show: false },
    },
    yAxis: {
      type: 'category',
      data: ys,
      axisLabel: { color: p.text3, fontSize: 10 },
      axisLine: { show: false },
      axisTick: { show: false },
    },
    visualMap: {
      show: true,
      orient: 'horizontal',
      left: 'center',
      bottom: 0,
      itemWidth: 10,
      itemHeight: 88,
      min: -vmax,
      max: vmax,
      precision: 1,
      text: [`+${vmax}`, `-${vmax}`],
      textStyle: { color: p.text3, fontSize: 10 },
      inRange: { color: [p.down, p.bg1, p.up] },
    },
    series: [
      {
        type: 'heatmap',
        data,
        label: { show: false },
        itemStyle: { borderColor: p.bg0, borderWidth: 1 },
      },
    ],
  }
})
</script>

<template>
  <NtEChart v-if="option" :option="option" :height="height" />
  <div v-else class="nt-heatmap-empty" :style="{ minHeight: height }">
    <NtEmpty state="empty" title="暂无热力数据" hint="待维度矩阵数据返回后在此展示对称色阶热力图" />
  </div>
</template>

<style scoped>
.nt-heatmap-empty {
  display: flex;
  align-items: center;
  justify-content: center;
}
</style>
