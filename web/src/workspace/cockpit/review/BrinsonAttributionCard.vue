<script setup lang="ts">
/**
 * Brinson-Fachler 行业归因与盘后全链路 P&L 归因瀑布卡（2C-Hub-Review）：
 * - 展示 Brinson-Fachler 四项汇总 KPI：主动超额（R_p - R_b）、配置效应（Allocation）、选股效应（Selection）、交互效应（Interaction）；
 * - 双向发散曜石归因瀑布（零轴居中，正向 --nt-up、负向 --nt-down，缺失项实线内嵌灰槽 + NtMissing），串联 Brinson → TCA 滑点/税费 → HITL 干预 Alpha → 净收益；
 * - 行业/板块拆解明细表（组合权重、基准权重、组合收益、配置 A、选股 S、交互 I、总贡献）。
 * - 严守「没取到 ≠ 0」：缺少基准行业权重时严格渲染 —（NtMissing），绝不填 0 伪造配置/选股收益。
 */
import { computed } from 'vue'
import NtBadge from '@/ui/NtBadge.vue'
import NtHint from '@/ui/NtHint.vue'
import NtMissing from '@/ui/NtMissing.vue'
import { pnlClass, ratioPct } from '@/utils/format'
import type {
  BenchmarkRelativeMetrics,
  BrinsonAttributionResult,
  PostTradeWaterfallStep,
} from './review-metrics'

const props = withDefaults(
  defineProps<{
    brinson: BrinsonAttributionResult
    waterfall: PostTradeWaterfallStep[]
    benchmark?: BenchmarkRelativeMetrics | null
    benchmarkLabel?: string
    loading?: boolean
    offline?: boolean
  }>(),
  {
    benchmark: null,
    benchmarkLabel: '沪深300',
    loading: false,
    offline: false,
  },
)

const activeSteps = computed(() =>
  props.waterfall.filter((s) => s.status === 'ok' && s.value != null && Number.isFinite(s.value)),
)

const maxAbsStep = computed(() => {
  const vals = activeSteps.value.map((s) => Math.abs(s.value ?? 0))
  const peak = vals.length ? Math.max(...vals) : 0
  return peak > 1e-6 ? peak : 0.01
})

function barWidth(v: number): string {
  const ratio = Math.min(1, Math.abs(v) / maxAbsStep.value)
  return `${Math.max(ratio > 0 ? 5 : 0, Math.round(ratio * 1000) / 10)}%`
}

function signedPct(v: number | null | undefined, digits = 2): string {
  if (v == null || !Number.isFinite(v)) return '—'
  return `${v > 0 ? '+' : ''}${ratioPct(v, digits)}`
}

const headlineActive = computed(() => props.brinson.activeReturn ?? props.benchmark?.excessAlpha ?? null)
</script>

<template>
  <section class="br" aria-label="Brinson 归因与盘后 P&L 瀑布">
    <header class="br__head">
      <div class="br__title-group">
        <h2 class="br__title">Brinson 归因与盘后瀑布</h2>
        <NtHint
          text="Brinson-Fachler (BHB) 主动归因：配置 A_i=(w_p-w_b)(r_b-R_b)、选股 S_i=w_b(r_p-r_b)、交互 I_i=(w_p-w_b)(r_p-r_b)，叠加执行 TCA 滑点税费与 HITL 干预 Alpha。缺基准行业成分权重时严格显 —，绝不假造 0。"
        />
        <NtBadge tone="neutral">vs {{ benchmarkLabel }}</NtBadge>
        <NtBadge v-if="offline && !brinson.available" tone="warn">离线待同步</NtBadge>
        <NtBadge v-else-if="brinson.hasBenchmarkWeights" tone="success">完整 BHB</NtBadge>
        <NtBadge v-else-if="brinson.available" tone="warn">缺基准行业权重</NtBadge>
      </div>
      <span v-if="benchmark?.informationRatio != null" class="br__meta mono">
        IR <strong>{{ benchmark.informationRatio.toFixed(2) }}</strong>
      </span>
    </header>

    <div class="br__body">
      <!-- 4 槽 Brinson KPI 始终占位 -->
      <div class="br__kpis">
        <div class="br__kpi">
          <span class="br__k">主动超额 (R_p - R_b)</span>
          <span class="br__v mono" :class="pnlClass(headlineActive)">
            <template v-if="headlineActive != null">{{ signedPct(headlineActive, 2) }}</template>
            <NtMissing v-else label="—" :reason="offline ? '离线待同步' : '需组合与基准收益对齐'" />
          </span>
        </div>
        <div class="br__kpi">
          <span class="br__k">配置效应 Allocation</span>
          <span class="br__v mono" :class="pnlClass(brinson.totalAllocation)">
            <template v-if="brinson.totalAllocation != null">{{ signedPct(brinson.totalAllocation, 2) }}</template>
            <NtMissing v-else label="—" :reason="brinson.missingReason || '缺基准行业权重'" />
          </span>
        </div>
        <div class="br__kpi">
          <span class="br__k">选股效应 Selection</span>
          <span class="br__v mono" :class="pnlClass(brinson.totalSelection)">
            <template v-if="brinson.totalSelection != null">{{ signedPct(brinson.totalSelection, 2) }}</template>
            <NtMissing v-else label="—" :reason="brinson.missingReason || '缺基准行业收益'" />
          </span>
        </div>
        <div class="br__kpi">
          <span class="br__k">交互效应 Interaction</span>
          <span class="br__v mono" :class="pnlClass(brinson.totalInteraction)">
            <template v-if="brinson.totalInteraction != null">{{ signedPct(brinson.totalInteraction, 2) }}</template>
            <NtMissing v-else label="—" :reason="brinson.missingReason || '缺基准行业权重'" />
          </span>
        </div>
      </div>

      <!-- 双向发散盘后 P&L 归因瀑布 -->
      <div class="br__wf-box">
        <header class="br__subhead">
          <span class="br__subtitle">盘后全链路 P&amp;L 归因瀑布</span>
          <span class="br__axis-note mono">← 负向拖累 | 0 | 正向贡献 →</span>
        </header>

        <ul class="wf-list" role="list">
          <li
            v-for="step in waterfall"
            :key="step.key"
            class="wf-row"
            :class="{
              'wf-row--net': step.category === 'net',
              'wf-row--missing': step.status === 'missing',
            }"
            :title="step.note"
          >
            <span class="wf-row__label">{{ step.label }}</span>

            <span v-if="step.status === 'ok' && step.value != null" class="wf-row__track" aria-hidden="true">
              <span class="wf-row__half wf-row__half--neg">
                <i
                  v-if="step.value < 0"
                  class="wf-row__bar wf-row__bar--neg"
                  :class="{ 'wf-row__bar--cost': step.category === 'execution' }"
                  :style="{ width: barWidth(step.value) }"
                />
              </span>
              <span class="wf-row__zero" />
              <span class="wf-row__half wf-row__half--pos">
                <i
                  v-if="step.value > 0"
                  class="wf-row__bar wf-row__bar--pos"
                  :style="{ width: barWidth(step.value) }"
                />
              </span>
            </span>
            <span v-else class="wf-row__missing-slot">
              <span class="wf-row__missing-tag">{{ offline ? '离线待同步' : step.note }}</span>
            </span>

            <span class="wf-row__val mono" :class="pnlClass(step.value)">
              <template v-if="step.value != null">{{ signedPct(step.value, 2) }}</template>
              <NtMissing v-else label="—" :reason="offline ? '离线待同步' : step.note" />
            </span>
          </li>
        </ul>
      </div>

      <!-- 行业/板块拆解表 -->
      <div class="br__sector-box">
        <header class="br__subhead">
          <span class="br__subtitle">板块 / 行业归因明细</span>
          <span class="br__subhint mono">
            {{ brinson.sectors.length ? `${brinson.sectors.length} 个板块` : '待交易日志聚合' }}
          </span>
        </header>
        <div v-if="brinson.sectors.length" class="br__scroll">
          <table class="br__tbl" aria-label="Brinson 行业归因明细表">
            <thead>
              <tr>
                <th scope="col">板块 / 行业</th>
                <th scope="col" class="r">组合权重</th>
                <th scope="col" class="r">基准权重</th>
                <th scope="col" class="r">组合收益</th>
                <th scope="col" class="r">配置 A</th>
                <th scope="col" class="r">选股 S</th>
                <th scope="col" class="r">交互 I</th>
                <th scope="col" class="r">总贡献</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="row in brinson.sectors.slice(0, 8)" :key="row.sector">
                <td class="br__sec-name">
                  <span>{{ row.sector }}</span>
                  <small v-if="row.tradeCount != null && row.tradeCount > 0" class="mono t3">{{ row.tradeCount }}笔</small>
                </td>
                <td class="r mono">
                  <template v-if="row.portfolioWeight != null">{{ ratioPct(row.portfolioWeight, 1) }}</template>
                  <NtMissing v-else label="—" />
                </td>
                <td class="r mono t2">
                  <template v-if="row.benchmarkWeight != null">{{ ratioPct(row.benchmarkWeight, 1) }}</template>
                  <NtMissing v-else label="—" reason="缺基准权重" />
                </td>
                <td class="r mono" :class="pnlClass(row.portfolioReturn)">
                  <template v-if="row.portfolioReturn != null">{{ signedPct(row.portfolioReturn, 2) }}</template>
                  <NtMissing v-else label="—" />
                </td>
                <td class="r mono" :class="pnlClass(row.allocation)">
                  <template v-if="row.allocation != null">{{ signedPct(row.allocation, 2) }}</template>
                  <NtMissing v-else label="—" reason="缺基准行业数据" />
                </td>
                <td class="r mono" :class="pnlClass(row.selection)">
                  <template v-if="row.selection != null">{{ signedPct(row.selection, 2) }}</template>
                  <NtMissing v-else label="—" reason="缺基准行业数据" />
                </td>
                <td class="r mono" :class="pnlClass(row.interaction)">
                  <template v-if="row.interaction != null">{{ signedPct(row.interaction, 2) }}</template>
                  <NtMissing v-else label="—" reason="缺基准行业数据" />
                </td>
                <td class="r mono" :class="pnlClass(row.totalActive)">
                  <template v-if="row.totalActive != null">{{ signedPct(row.totalActive, 2) }}</template>
                  <NtMissing v-else label="—" />
                </td>
              </tr>
            </tbody>
          </table>
        </div>
        <div v-else class="br__empty-row">
          <NtMissing label="—" :reason="offline ? '离线待同步' : brinson.missingReason" />
          <span class="t3">{{ offline ? '后端离线，恢复连接后按交易日志板块自动归因' : brinson.missingReason }}</span>
        </div>
      </div>
    </div>
  </section>
</template>

<style scoped>
.br {
  min-width: 0;
  border-top: 1px solid var(--nt-border-1);
}

.br__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  min-height: 36px;
  padding: 4px var(--nt-gutter, 20px);
  border-bottom: 1px solid var(--nt-border-0);
  flex-wrap: wrap;
}

.br__title-group {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  flex-wrap: wrap;
}

.br__title {
  margin: 0;
  font-size: var(--nt-fs-panel);
  line-height: 1.3;
  font-weight: 600;
  color: var(--nt-text-1);
  white-space: nowrap;
}

.br__meta {
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
  white-space: nowrap;
}

.br__meta strong {
  color: var(--nt-text-1);
}

.br__body {
  display: grid;
  gap: 10px;
  padding: 12px var(--nt-gutter, 20px) 16px;
}

.br__kpis {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 8px;
}

@media (max-width: 720px) {
  .br__kpis {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}

.br__kpi {
  display: grid;
  gap: 4px;
  padding: 8px 10px;
  background: var(--nt-data-bg);
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-m);
  min-width: 0;
}

.br__k {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.br__v {
  font-size: var(--nt-fs-title);
  font-weight: 600;
  line-height: 22px;
  color: var(--nt-text-1);
  white-space: nowrap;
}

.br__wf-box,
.br__sector-box {
  display: grid;
  gap: 8px;
  padding: 10px 12px;
  background: var(--nt-data-bg);
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-m);
  min-width: 0;
}

.br__subhead {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  flex-wrap: wrap;
}

.br__subtitle {
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  color: var(--nt-text-2);
}

.br__axis-note,
.br__subhint {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.wf-list {
  display: grid;
  gap: 4px;
  margin: 0;
  padding: 0;
  list-style: none;
}

.wf-row {
  display: grid;
  grid-template-columns: minmax(112px, 1.1fr) minmax(96px, 1.5fr) 68px;
  align-items: center;
  gap: 8px;
  min-height: 26px;
  padding: 3px 8px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-data-inset, var(--nt-bg-0));
  border: 1px solid var(--nt-border-0);
}

.wf-row--net {
  background: var(--nt-bg-2);
  border-color: var(--nt-border-1);
  font-weight: 600;
}

.wf-row__label {
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-1);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.wf-row--missing .wf-row__label {
  color: var(--nt-text-3);
}

.wf-row__track {
  display: grid;
  grid-template-columns: 1fr 1px 1fr;
  align-items: center;
  height: 14px;
  min-width: 0;
}

.wf-row__half {
  display: flex;
  align-items: center;
  height: 100%;
  min-width: 0;
}

.wf-row__half--neg {
  justify-content: flex-end;
  padding-right: 2px;
}

.wf-row__half--pos {
  justify-content: flex-start;
  padding-left: 2px;
}

.wf-row__zero {
  width: 1px;
  height: 14px;
  background: var(--nt-border-2);
}

.wf-row__bar {
  display: block;
  height: 8px;
  transition: width var(--nt-transition);
}

.wf-row__bar--pos {
  border-radius: 0 var(--nt-radius-s) var(--nt-radius-s) 0;
  background: var(--nt-up);
}

.wf-row__bar--neg {
  border-radius: var(--nt-radius-s) 0 0 var(--nt-radius-s);
  background: var(--nt-down);
}

.wf-row__bar--cost {
  background: var(--nt-warn);
}

.wf-row__missing-slot {
  display: flex;
  align-items: center;
  justify-content: center;
  min-width: 0;
}

.wf-row__missing-tag {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.wf-row__val {
  text-align: right;
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  white-space: nowrap;
}

.br__scroll {
  overflow-x: auto;
}

.br__tbl {
  width: 100%;
  border-collapse: collapse;
  font-size: var(--nt-fs-caption);
}

.br__tbl th,
.br__tbl td {
  padding: 6px 8px;
  border-bottom: 1px solid var(--nt-border-0);
  white-space: nowrap;
}

.br__tbl th {
  font-size: var(--nt-fs-micro);
  font-weight: 500;
  color: var(--nt-text-3);
  text-align: left;
  border-bottom: 1px solid var(--nt-border-1);
}

.br__tbl tbody tr:last-child td {
  border-bottom: 0;
}

.br__tbl .r {
  text-align: right;
}

.br__sec-name {
  display: inline-flex;
  align-items: baseline;
  gap: 6px;
  color: var(--nt-text-1);
  font-weight: 500;
}

.br__empty-row {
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
