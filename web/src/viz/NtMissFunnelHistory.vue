<script setup lang="ts">
import { computed } from 'vue'
import NtEmpty from '@/ui/NtEmpty.vue'
import NtSkeleton from '@/ui/NtSkeleton.vue'
import NtEChart from './NtEChart.vue'
import { useChartPalette } from '@/theme/tokens'
import type { MissFunnelDayItem } from '@/api/strategy'
import { missLabel } from '@/utils/format'
import type { EChartsCoreOption } from 'echarts/core'

/** BE-12 候选未入选漏斗历史看板：近 N 日「候选 vs 未入选」柱图 + 最近一日未入选原因 Top。
 * 纯视觉展示件（零 @/api 运行时依赖，由宿主容器拉数后通过 items / loading / error 传入）。 */
const props = withDefaults(
  defineProps<{
    items?: MissFunnelDayItem[]
    loading?: boolean
    error?: string
    days?: number
    height?: string
  }>(),
  {
    items: () => [],
    loading: false,
    error: '',
    days: 7,
    height: '220px',
  },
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

const rows = computed<MissFunnelDayItem[]>(() => {
  if (!props.items.length) return []
  return props.days > 0 ? props.items.slice(-props.days) : props.items
})

const option = computed<EChartsCoreOption | null>(() => {
  if (!rows.value.length) return null
  const p = palette.value
  return {
    animation: false,
    tooltip: {
      trigger: 'axis',
      axisPointer: { type: 'shadow' },
      formatter: (params: unknown) => {
        const list = Array.isArray(params) ? params : [params]
        const first = list[0] as { dataIndex?: number } | undefined
        const row = typeof first?.dataIndex === 'number' ? rows.value[first.dataIndex] : undefined
        if (!row) return ''
        const totalTxt = typeof row.total === 'number' && Number.isFinite(row.total) ? String(row.total) : '—'
        const missedTxt = typeof row.missed === 'number' && Number.isFinite(row.missed) ? String(row.missed) : '—'
        return [
          `<div style="font-weight:600;margin-bottom:4px">${escapeHtml(row.tradeDate)}</div>`,
          `<div style="display:flex;justify-content:space-between;gap:12px"><span style="color:${p.accent}">候选</span><strong>${totalTxt}</strong></div>`,
          `<div style="display:flex;justify-content:space-between;gap:12px"><span style="color:${p.down}">未入选</span><strong>${missedTxt}</strong></div>`,
        ].join('')
      },
    },
    legend: {
      data: ['候选', '未入选'],
      textStyle: { color: p.text2, fontSize: 11 },
      top: 0,
    },
    grid: { left: 44, right: 16, top: 28, bottom: 24 },
    xAxis: {
      type: 'category',
      data: rows.value.map((d) => d.tradeDate.slice(5)),
      axisLabel: { color: p.text3, fontSize: 11 },
      axisLine: { lineStyle: { color: p.border2 } },
    },
    yAxis: {
      type: 'value',
      minInterval: 1,
      axisLabel: { color: p.text3, fontSize: 11 },
      splitLine: { lineStyle: { color: p.border1 } },
    },
    series: [
      {
        name: '候选',
        type: 'bar',
        data: rows.value.map((d) => (typeof d.total === 'number' && Number.isFinite(d.total) ? d.total : null)),
        itemStyle: { color: p.accent },
      },
      {
        name: '未入选',
        type: 'bar',
        data: rows.value.map((d) => (typeof d.missed === 'number' && Number.isFinite(d.missed) ? d.missed : null)),
        itemStyle: { color: p.down },
      },
    ],
    textStyle: { color: p.text2 },
  }
})

/** 最近一个有数据日的未入选原因（取窗口最后一天）。 */
const latestReasons = computed(() => {
  const last = rows.value[rows.value.length - 1]
  return last ? last.reasons.filter((r) => r.count > 0).slice(0, 5) : []
})

const latestDate = computed(() => rows.value[rows.value.length - 1]?.tradeDate ?? '')
</script>

<template>
  <div class="miss-history">
    <NtEmpty
      v-if="error"
      state="missing"
      title="漏斗历史暂不可用"
      :hint="error"
    />
    <NtSkeleton v-else-if="loading && !rows.length" :rows="4" />
    <template v-else>
      <NtEChart v-if="option" :option="option" :height="height" />
      <NtEmpty
        v-else
        state="empty"
        title="近几日没有候选漏斗数据"
        hint="待策略扫描落盘候选与过滤记录后在此展示趋势"
      />
      <div v-if="latestReasons.length" class="reasons">
        <span class="reasons-label">{{ latestDate }} 未入选原因：</span>
        <span v-for="r in latestReasons" :key="r.reason" class="reason-tag mono">
          {{ missLabel(r.reason) }} ×{{ r.count }}
        </span>
      </div>
    </template>
  </div>
</template>

<style scoped>
.reasons {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  align-items: center;
  margin-top: 8px;
  font-size: var(--nt-fs-caption);
}

.reasons-label {
  color: var(--nt-text-3);
}

.reason-tag {
  color: var(--nt-text-2);
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  padding: 0 8px;
  background: var(--nt-bg-1);
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}
</style>
