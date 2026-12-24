<script setup lang="ts">
/**
 * Walk-Forward 样本外滚动验证舱（2C-Hub-Review）：
 * - 消费 walkforward 回测任务/报告（WalkForwardResult）：
 *   1) 折间 IS vs OOS 收益率 / 夏普分组柱状对比图（NtEChart + useChartPalette，零裸色）；
 *   2) OOS 效率比（E_OOS / E_IS）+「样本外衰减」门禁徽标 + Purge/Embargo 隔离天；
 *   3) 拼接样本外权益曲线（NtEquityCurve）快速切换；
 *   4) 滚动参数稳定性与漂移表（各折最优参数、均值、变异系数 CV、稳定度标记）。
 * - 严守「没取到 ≠ 0」：无 Walk-Forward 运行记录时保持 4 槽 KPI 骨架与 NtMissing（—）。
 */
import { computed, ref } from 'vue'
import type { EChartsCoreOption } from 'echarts/core'
import type { BacktestTask } from '@/api/backtest'
import { CHART_TEXT_STYLE, useChartPalette } from '@/theme/tokens'
import NtBadge from '@/ui/NtBadge.vue'
import NtHint from '@/ui/NtHint.vue'
import NtMissing from '@/ui/NtMissing.vue'
import NtEChart from '@/viz/NtEChart.vue'
import NtEquityCurve from '@/viz/NtEquityCurve.vue'
import { pnlClass, ratioPct } from '@/utils/format'
import type { WalkForwardSummary } from './review-metrics'

const props = withDefaults(
  defineProps<{
    summary: WalkForwardSummary | null
    tasks?: BacktestTask[]
    selectedTaskId?: string
    loading?: boolean
    offline?: boolean
  }>(),
  {
    tasks: () => [],
    selectedTaskId: '',
    loading: false,
    offline: false,
  },
)

const emit = defineEmits<{
  (e: 'select-task', taskId: string): void
  (e: 'open-panel', panelId: string): void
}>()

const palette = useChartPalette()
const chartMode = ref<'return' | 'sharpe' | 'equity'>('return')

const gateBadge = computed(() => {
  if (!props.summary) return { label: '待运行', tone: 'neutral' as const }
  if (props.summary.hasOosDecay) return { label: '样本外衰减', tone: 'danger' as const }
  if (props.summary.sharpeEfficiencyRatio != null && props.summary.sharpeEfficiencyRatio >= 0.7) {
    return { label: '样本外稳健', tone: 'success' as const }
  }
  return { label: '样本外观察', tone: 'warn' as const }
})

const barOption = computed<EChartsCoreOption | null>(() => {
  const wf = props.summary
  if (!wf || !wf.windows.length || chartMode.value === 'equity') return null
  const p = palette.value
  const isRet = chartMode.value === 'return'
  const labels = wf.windows.map((w) => w.label)
  const isData = wf.windows.map((w) => {
    const v = isRet ? w.isReturn : w.isSharpe
    if (v == null || !Number.isFinite(v)) return null
    return isRet ? Number((v * 100).toFixed(2)) : Number(v.toFixed(2))
  })
  const oosData = wf.windows.map((w) => {
    const v = isRet ? w.oosReturn : w.oosSharpe
    if (v == null || !Number.isFinite(v)) return null
    return isRet ? Number((v * 100).toFixed(2)) : Number(v.toFixed(2))
  })

  return {
    animation: false,
    tooltip: {
      trigger: 'axis',
      axisPointer: { type: 'shadow' },
      valueFormatter: (val: unknown) => {
        if (val == null) return '—'
        const n = Number(val)
        return isRet ? `${n > 0 ? '+' : ''}${n.toFixed(2)}%` : n.toFixed(2)
      },
    },
    legend: {
      top: 0,
      left: 0,
      itemWidth: 10,
      itemHeight: 8,
      textStyle: { color: p.text2, fontSize: 11 },
      data: ['样本内 IS', '样本外 OOS'],
    },
    grid: { top: 28, right: 12, bottom: 24, left: 46 },
    xAxis: {
      type: 'category',
      data: labels,
      axisLine: { lineStyle: { color: p.border2 } },
      axisTick: { show: false },
      axisLabel: { ...CHART_TEXT_STYLE, color: p.text3, fontSize: 10 },
    },
    yAxis: {
      type: 'value',
      splitLine: { lineStyle: { color: p.border1 } },
      axisLabel: {
        ...CHART_TEXT_STYLE,
        color: p.text3,
        fontSize: 10,
        formatter: (v: number) => (isRet ? `${v > 0 ? '+' : ''}${v.toFixed(0)}%` : v.toFixed(1)),
      },
    },
    series: [
      {
        name: '样本内 IS',
        type: 'bar',
        barMaxWidth: 18,
        itemStyle: { color: p.accent2, borderRadius: [2, 2, 0, 0] },
        data: isData,
      },
      {
        name: '样本外 OOS',
        type: 'bar',
        barMaxWidth: 18,
        itemStyle: { color: p.accent, borderRadius: [2, 2, 0, 0] },
        data: oosData,
      },
    ],
  }
})

const visibleFolds = computed(() => (props.summary?.windows ?? []).slice(0, 6))

function signedPct(v: number | null | undefined, digits = 2): string {
  if (v == null || !Number.isFinite(v)) return '—'
  return `${v > 0 ? '+' : ''}${ratioPct(v, digits)}`
}

function fmtParam(v: number | null): string {
  if (v == null || !Number.isFinite(v)) return '—'
  return Number.isInteger(v) ? String(v) : v.toFixed(2)
}

function onTaskChange(ev: Event) {
  const val = (ev.target as HTMLSelectElement).value
  if (val) emit('select-task', val)
}
</script>

<template>
  <section class="wf" aria-label="Walk-Forward 样本外滚动验证">
    <header class="wf__head">
      <div class="wf__title-group">
        <h2 class="wf__title">Walk-Forward 样本外验证</h2>
        <NtHint
          text="滚动前推验证（Train → Purge+Embargo 隔离 → OOS Test）：对比各折样本内/外收益与夏普，监测 OOS 效率比（E_OOS / E_IS）与参数漂移变异系数 CV，命中「样本外衰减」立即亮红灯。"
        />
        <NtBadge :tone="gateBadge.tone" data-testid="wf-gate-badge">{{ gateBadge.label }}</NtBadge>
        <NtBadge v-if="offline && !summary" tone="warn">离线待同步</NtBadge>
      </div>

      <div class="wf__tools">
        <select
          v-if="tasks.length > 1"
          class="wf__select mono"
          :value="selectedTaskId"
          aria-label="选择 Walk-Forward 任务"
          @change="onTaskChange"
        >
          <option v-for="t in tasks" :key="t.id" :value="t.id">
            {{ t.name || t.strategy }} (#{{ t.id }})
          </option>
        </select>
        <div class="nd-seg" role="group" aria-label="图表口径">
          <button type="button" class="nd-seg__btn" :aria-pressed="chartMode === 'return'" @click="chartMode = 'return'">收益</button>
          <button type="button" class="nd-seg__btn" :aria-pressed="chartMode === 'sharpe'" @click="chartMode = 'sharpe'">夏普</button>
          <button
            type="button"
            class="nd-seg__btn"
            :disabled="!summary?.stitchedEquity.length"
            :aria-pressed="chartMode === 'equity'"
            @click="chartMode = 'equity'"
          >
            OOS 曲线
          </button>
        </div>
      </div>
    </header>

    <div class="wf__body">
      <!-- 4 槽核心 KPI 始终占位，严守「没取到 ≠ 0」 -->
      <div class="wf__kpis">
        <div class="wf__kpi">
          <span class="wf__k">OOS 效率比 (E_OOS / E_IS)</span>
          <span
            class="wf__v mono"
            :class="
              summary?.sharpeEfficiencyRatio == null
                ? ''
                : summary.sharpeEfficiencyRatio >= 0.7
                  ? 'wf-ok'
                  : summary.sharpeEfficiencyRatio >= 0.5
                    ? 'wf-warn'
                    : 'wf-bad'
            "
          >
            <template v-if="summary?.sharpeEfficiencyRatio != null">{{ ratioPct(summary.sharpeEfficiencyRatio, 1) }}</template>
            <NtMissing v-else label="—" :reason="offline ? '离线待同步' : '需正 IS 夏普的滚动前推任务'" />
          </span>
        </div>

        <div class="wf__kpi">
          <span class="wf__k">合并 OOS 收益</span>
          <span class="wf__v mono" :class="pnlClass(summary?.combinedReturn ?? null)">
            <template v-if="summary?.combinedReturn != null">{{ signedPct(summary.combinedReturn, 2) }}</template>
            <NtMissing v-else label="—" :reason="offline ? '离线待同步' : '暂无样本外运行'" />
          </span>
        </div>

        <div class="wf__kpi">
          <span class="wf__k">合并 OOS 夏普 / DSR</span>
          <span class="wf__v mono">
            <template v-if="summary?.combinedSharpe != null">
              {{ summary.combinedSharpe.toFixed(2) }}
              <small>/ {{ summary.stitchedDsr != null ? ratioPct(summary.stitchedDsr, 0) : '—' }}</small>
            </template>
            <NtMissing v-else label="—" :reason="offline ? '离线待同步' : '暂无样本外夏普'" />
          </span>
        </div>

        <div class="wf__kpi">
          <span class="wf__k">滚动折数 / 隔离窗</span>
          <span class="wf__v mono">
            <template v-if="summary">
              {{ summary.windows.length }} 折
              <small>· P{{ summary.purgeDays ?? '—' }}/E{{ summary.embargoDays ?? '—' }}</small>
            </template>
            <NtMissing v-else label="—" :reason="offline ? '离线待同步' : '未运行 Walk-Forward'" />
          </span>
        </div>
      </div>

      <!-- 折间对比图 / 拼接 OOS 曲线 -->
      <div class="wf__chart-box">
        <NtEquityCurve
          v-if="chartMode === 'equity' && summary?.stitchedEquity.length"
          :points="summary.stitchedEquity"
          height="196px"
        />
        <NtEChart v-else-if="barOption" :option="barOption" height="196px" />
        <div v-else class="wf__empty">
          <NtMissing label="—" :reason="offline ? '离线待同步' : '尚无 Walk-Forward 滚动验证报告'" />
          <span class="wf__empty-txt">
            {{
              loading
                ? '正在拉取最新 Walk-Forward 报告…'
                : offline
                  ? '后端离线，恢复连接后自动加载最新滚动前推报告'
                  : '尚未检测到已完成的 Walk-Forward 滚动前推任务'
            }}
          </span>
          <button type="button" class="nd-link" @click="emit('open-panel', 'backtest')">前往回测与进化</button>
        </div>
      </div>

      <!-- 门禁标记条 -->
      <div v-if="summary?.flags.length" class="wf__flags">
        <NtBadge
          v-for="(flag, i) in summary.flags"
          :key="i"
          :tone="flag.includes('衰减') || flag.includes('过拟合') ? 'danger' : 'warn'"
        >
          {{ flag }}
        </NtBadge>
      </div>

      <!-- 参数稳定性表 -->
      <div class="wf__param-box">
        <header class="wf__subhead">
          <span class="wf__subtitle">滚动参数稳定性矩阵</span>
          <span class="wf__subhint mono">CV ≤ 25% 为稳定 · 严防过拟合漂移</span>
        </header>
        <div v-if="summary?.paramStability.length" class="wf__scroll">
          <table class="wf__tbl" aria-label="Walk-Forward 参数稳定性表">
            <thead>
              <tr>
                <th scope="col">参数</th>
                <th v-for="w in visibleFolds" :key="w.fold" scope="col" class="r mono">F{{ w.fold }}</th>
                <th scope="col" class="r">均值</th>
                <th scope="col" class="r">变异系数 CV</th>
                <th scope="col" class="r">判定</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="row in summary.paramStability" :key="row.name">
                <td class="mono wf__pname">{{ row.name }}</td>
                <td v-for="(val, idx) in row.values.slice(0, visibleFolds.length)" :key="idx" class="r mono t2">
                  {{ fmtParam(val) }}
                </td>
                <td class="r mono">{{ fmtParam(row.mean) }}</td>
                <td class="r mono">
                  <template v-if="row.cv != null">{{ ratioPct(row.cv, 1) }}</template>
                  <NtMissing v-else label="—" reason="折数不足" />
                </td>
                <td class="r">
                  <NtBadge v-if="row.stable === true" tone="success">稳定</NtBadge>
                  <NtBadge v-else-if="row.stable === false" tone="warn">漂移</NtBadge>
                  <NtMissing v-else label="—" reason="单折不判" />
                </td>
              </tr>
            </tbody>
          </table>
        </div>
        <div v-else class="wf__param-empty">
          <NtMissing label="—" :reason="offline ? '离线待同步' : '无滚动参数记录'" />
          <span class="t3">完成多折 Walk-Forward 搜索后自动对比每折最优参数分布</span>
        </div>
      </div>
    </div>
  </section>
</template>

<style scoped>
.wf {
  min-width: 0;
  border-top: 1px solid var(--nt-border-1);
}

.wf__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  min-height: 36px;
  padding: 4px var(--nt-gutter, 20px);
  border-bottom: 1px solid var(--nt-border-0);
  flex-wrap: wrap;
}

.wf__title-group {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  flex-wrap: wrap;
}

.wf__title {
  margin: 0;
  font-size: var(--nt-fs-panel);
  line-height: 1.3;
  font-weight: 600;
  color: var(--nt-text-1);
  white-space: nowrap;
}

.wf__tools {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex-shrink: 0;
}

.wf__select {
  height: 26px;
  max-width: 180px;
  padding: 0 8px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-0);
  color: var(--nt-text-1);
  font-size: var(--nt-fs-caption);
}

.wf__body {
  display: grid;
  gap: 10px;
  padding: 12px var(--nt-gutter, 20px) 16px;
}

.wf__kpis {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 8px;
}

@media (max-width: 720px) {
  .wf__kpis {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}

.wf__kpi {
  display: grid;
  gap: 4px;
  padding: 8px 10px;
  background: var(--nt-data-bg);
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-m);
  min-width: 0;
}

.wf__k {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.wf__v {
  font-size: var(--nt-fs-title);
  font-weight: 600;
  line-height: 22px;
  color: var(--nt-text-1);
  white-space: nowrap;
}

.wf__v small {
  font-size: var(--nt-fs-micro);
  font-weight: 400;
  color: var(--nt-text-3);
}

.wf-ok {
  color: var(--nt-success);
}

.wf-warn {
  color: var(--nt-warn);
}

.wf-bad {
  color: var(--nt-danger);
}

.wf__chart-box,
.wf__param-box {
  display: grid;
  gap: 8px;
  padding: 10px 12px;
  background: var(--nt-data-bg);
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-m);
  min-width: 0;
}

.wf__empty {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 6px;
  min-height: 120px;
  padding: 12px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-data-inset, var(--nt-bg-0));
  border: 1px solid var(--nt-border-0);
  text-align: center;
}

.wf__empty-txt {
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.wf__flags {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}

.wf__subhead {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  flex-wrap: wrap;
}

.wf__subtitle {
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  color: var(--nt-text-2);
}

.wf__subhint {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.wf__scroll {
  overflow-x: auto;
}

.wf__tbl {
  width: 100%;
  border-collapse: collapse;
  font-size: var(--nt-fs-caption);
}

.wf__tbl th,
.wf__tbl td {
  padding: 6px 8px;
  border-bottom: 1px solid var(--nt-border-0);
  white-space: nowrap;
}

.wf__tbl th {
  font-size: var(--nt-fs-micro);
  font-weight: 500;
  color: var(--nt-text-3);
  text-align: left;
  border-bottom: 1px solid var(--nt-border-1);
}

.wf__tbl tbody tr:last-child td {
  border-bottom: 0;
}

.wf__tbl .r {
  text-align: right;
}

.wf__pname {
  color: var(--nt-text-1);
  font-weight: 500;
}

.wf__param-empty {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 8px 10px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-data-inset, var(--nt-bg-0));
  border: 1px solid var(--nt-border-0);
  font-size: var(--nt-fs-caption);
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

.t2 {
  color: var(--nt-text-2);
}

.t3 {
  color: var(--nt-text-3);
}

.up {
  color: var(--nt-up);
}

.down {
  color: var(--nt-down);
}
</style>
