<script setup lang="ts">
import { computed } from 'vue'
import NtEmpty from '@/ui/NtEmpty.vue'
import NtEChart from './NtEChart.vue'
import { useChartPalette } from '@/theme/tokens'
import type { EChartsCoreOption } from 'echarts/core'

export interface SectorRow {
  name: string
  avgPct: number | null
}

const props = withDefaults(
  defineProps<{
    rows?: SectorRow[]
    height?: string
  }>(),
  { rows: () => [], height: '280px' },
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
  if (!props.rows.length) return null
  const p = palette.value
  return {
    animation: false,
    tooltip: {
      trigger: 'axis',
      axisPointer: { type: 'shadow' },
      formatter: (params: unknown) => {
        const list = Array.isArray(params) ? params : [params]
        const first = list[0] as { dataIndex?: number } | undefined
        const row = typeof first?.dataIndex === 'number' ? props.rows[first.dataIndex] : undefined
        if (!row) return ''
        const v = row.avgPct
        const valid = typeof v === 'number' && Number.isFinite(v)
        const valText = valid ? `${v > 0 ? '+' : ''}${v.toFixed(2)}%` : '—'
        const valColor = !valid || v === 0 ? p.text3 : v > 0 ? p.up : p.down
        return `<div style="display:flex;justify-content:space-between;gap:12px;font-variant-numeric:tabular-nums"><span>${escapeHtml(row.name)}</span><strong style="color:${valColor}">${valText}</strong></div>`
      },
    },
    grid: { left: 72, right: 16, top: 16, bottom: 24 },
    xAxis: {
      type: 'value',
      axisLabel: { color: p.text3, fontSize: 10 },
      axisLine: { lineStyle: { color: p.border2 } },
      splitLine: { lineStyle: { color: p.border1 } },
    },
    yAxis: {
      type: 'category',
      data: props.rows.map((row) => row.name),
      axisLabel: { color: p.text2, fontSize: 11 },
      axisLine: { lineStyle: { color: p.border2 } },
      splitLine: { lineStyle: { color: p.border1 } },
    },
    series: [
      {
        type: 'bar',
        data: props.rows.map((row) => {
          const v = row.avgPct
          const valid = typeof v === 'number' && Number.isFinite(v)
          // 严守「没取到 ≠ 0」：null 省略柱条不染涨色；0 染中性 text3；正红负绿
          if (!valid) return { value: null, itemStyle: { color: p.text3 } }
          return {
            value: v,
            itemStyle: { color: v > 0 ? p.up : v < 0 ? p.down : p.text3 },
          }
        }),
      },
    ],
    textStyle: { color: p.text2 },
  }
})
</script>

<template>
  <NtEChart v-if="option" :option="option" :height="height" />
  <div v-else class="nt-sector-empty" :style="{ minHeight: height }">
    <NtEmpty state="missing" title="板块数据未返回" hint="待板块行情快照就绪后在此展示涨跌幅对比" />
  </div>
</template>

<style scoped>
.nt-sector-empty {
  display: flex;
  align-items: center;
  justify-content: center;
}
</style>
