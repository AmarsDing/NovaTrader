<script setup lang="ts">
import { computed } from 'vue'
import NtEmpty from '@/ui/NtEmpty.vue'
import NtEChart from './NtEChart.vue'
import { useChartPalette } from '@/theme/tokens'
import type { EChartsCoreOption } from 'echarts/core'

/** 板块分布行：name 板块名（「未归属」「其他」为合成桶），count 持仓+候选落入次数。 */
export interface SectorDistRow {
  name: string
  count: number | null
}

const props = withDefaults(
  defineProps<{
    rows?: SectorDistRow[]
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
  const reversed = [...props.rows].reverse()
  return {
    animation: false,
    tooltip: {
      trigger: 'axis',
      axisPointer: { type: 'shadow' },
      formatter: (params: unknown) => {
        const list = Array.isArray(params) ? params : [params]
        const first = list[0] as { dataIndex?: number } | undefined
        const row = typeof first?.dataIndex === 'number' ? reversed[first.dataIndex] : undefined
        if (!row) return ''
        const valid = typeof row.count === 'number' && Number.isFinite(row.count)
        const valText = valid ? `${Math.round(row.count!)} 只` : '—'
        const valColor = !valid || row.count === 0 || row.name === '未归属' ? p.text3 : p.accent
        return `<div style="display:flex;justify-content:space-between;gap:12px;font-variant-numeric:tabular-nums"><span>${escapeHtml(row.name)}</span><strong style="color:${valColor}">${valText}</strong></div>`
      },
    },
    grid: { left: 72, right: 24, top: 16, bottom: 24 },
    xAxis: {
      type: 'value',
      minInterval: 1,
      axisLabel: { color: p.text3, fontSize: 10 },
      axisLine: { lineStyle: { color: p.border2 } },
      splitLine: { lineStyle: { color: p.border1 } },
    },
    yAxis: {
      type: 'category',
      // echarts category 轴首行在底部：反转让计数最高的板块显示在最上方
      data: reversed.map((row) => row.name),
      axisLabel: { color: p.text2, fontSize: 11 },
      axisLine: { lineStyle: { color: p.border2 } },
      splitLine: { lineStyle: { color: p.border1 } },
    },
    series: [
      {
        type: 'bar',
        // 分布计数无涨跌语义：统一主色，「未归属」/0/null 桶用弱化色提示，null 省略柱条
        data: reversed.map((row) => {
          const valid = typeof row.count === 'number' && Number.isFinite(row.count)
          if (!valid) return { value: null, itemStyle: { color: p.text3 } }
          return {
            value: row.count,
            itemStyle: {
              color: row.name === '未归属' || row.count === 0 ? p.text3 : p.accent,
            },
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
  <div v-else class="nt-sector-dist-empty" :style="{ minHeight: height }">
    <NtEmpty state="empty" title="暂无持仓与候选的板块归属数据" hint="存在持仓或候选标的且行业映射落库后在此展开" />
  </div>
</template>

<style scoped>
.nt-sector-dist-empty {
  display: flex;
  align-items: center;
  justify-content: center;
}
</style>
