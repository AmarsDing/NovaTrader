<script setup lang="ts">
/**
 * 5 态情绪周期绩效热力矩阵卡片（V2-3C）：
 * - 支持两种布局：
 *   1) 'card'（默认）：用于 ReviewHubView 下半区与 TcaCalibratorCard 组成对称双栏 Bento，
 *      顶部 3 项汇总 KPI + 5 行热力矩阵表（零截断、零横向溢出）；
 *   2) 'strip'：用于全宽内嵌场景（BacktestView / evolution.panel）的 5 列热力带。
 * - 严守「没取到 ≠ 0」：无样本状态严格显 — / NtMissing。
 */
import { computed } from 'vue'
import NtBadge from '@/ui/NtBadge.vue'
import NtHint from '@/ui/NtHint.vue'
import NtMissing from '@/ui/NtMissing.vue'
import { pnlClass, ratioPct } from '@/utils/format'
import type { RegimeMatrixCell } from './review-metrics'

const props = withDefaults(
  defineProps<{
    cells: RegimeMatrixCell[]
    layout?: 'card' | 'strip'
    offline?: boolean
    loading?: boolean
    compact?: boolean
    suppressOfflineBanner?: boolean
  }>(),
  {
    layout: 'card',
    offline: false,
    loading: false,
    compact: false,
    suppressOfflineBanner: false,
  },
)

const coveredCount = computed(
  () => props.cells.filter((c) => c.sample != null && c.sample > 0).length,
)

const totalSampleDays = computed<number | null>(() => {
  let sum = 0
  let any = false
  for (const c of props.cells) {
    if (c.sample != null && c.sample > 0) {
      sum += c.sample
      any = true
    }
  }
  return any ? sum : null
})

const bestRegime = computed<RegimeMatrixCell | null>(() => {
  const valid = props.cells.filter((c) => c.sample != null && c.sample > 0 && c.totalReturn != null)
  if (!valid.length) return null
  return [...valid].sort((a, b) => (b.totalReturn ?? -Infinity) - (a.totalReturn ?? -Infinity))[0]
})

const worstRegime = computed<RegimeMatrixCell | null>(() => {
  const valid = props.cells.filter((c) => c.sample != null && c.sample > 0 && c.totalReturn != null)
  if (!valid.length) return null
  return [...valid].sort((a, b) => (a.totalReturn ?? Infinity) - (b.totalReturn ?? Infinity))[0]
})

const maxAbsRet = computed(() => {
  let m = 0
  for (const c of props.cells) {
    if (c.totalReturn != null && Number.isFinite(c.totalReturn)) {
      m = Math.max(m, Math.abs(c.totalReturn))
    }
  }
  return m
})

function signedPct(v: number | null, digits = 2): string {
  if (v == null || !Number.isFinite(v)) return '—'
  return `${v > 0 ? '+' : ''}${ratioPct(v, digits)}`
}

function heatClass(cell: RegimeMatrixCell): string {
  if (cell.totalReturn == null || cell.sample == null || cell.sample <= 0) return 'heat--empty'
  const mag = Math.abs(cell.totalReturn)
  const level = mag >= 0.08 ? 3 : mag >= 0.03 ? 2 : 1
  return cell.totalReturn >= 0 ? `heat--up-${level}` : `heat--down-${level}`
}

function heatBarWidth(cell: RegimeMatrixCell): string {
  if (cell.totalReturn == null || maxAbsRet.value <= 1e-9) return '0%'
  const pct = (Math.abs(cell.totalReturn) / maxAbsRet.value) * 100
  return `${Math.max(8, Math.min(100, Math.round(pct)))}%`
}
</script>

<template>
  <!-- 全宽 5 列热力带模式（内嵌 BacktestView / evolution.panel） -->
  <div v-if="layout === 'strip'" class="regime-wrap">
    <header class="regime-head">
      <span class="regime-head__title">5 态情绪周期绩效热力矩阵</span>
      <NtHint text="按内盘 5 态情绪周期（冰点/修复/发酵/高潮/退潮）拆分区间收益、均日收益、胜率与夏普；某状态无交易样本时显 —，不填 0。" />
      <NtBadge v-if="offline && coveredCount === 0" tone="warn">离线待同步</NtBadge>
    </header>
    <div class="regime-grid">
      <div v-for="cell in cells" :key="cell.stage" class="regime-cell" :class="heatClass(cell)">
        <div class="regime-cell__top">
          <span class="regime-cell__stage">{{ cell.label }}</span>
          <span class="regime-cell__n mono">n={{ cell.sample ?? '—' }}</span>
        </div>
        <div class="regime-cell__ret mono" :class="pnlClass(cell.totalReturn)">
          <template v-if="cell.totalReturn != null">{{ signedPct(cell.totalReturn) }}</template>
          <NtMissing v-else label="—" reason="该周期无样本" />
        </div>
        <div class="regime-cell__meta mono">
          <span>胜率 {{ cell.winRate != null ? ratioPct(cell.winRate, 0) : '—' }}</span>
          <span>SR {{ cell.sharpe != null ? cell.sharpe.toFixed(2) : '—' }}</span>
        </div>
      </div>
    </div>
  </div>

  <!-- 独立机构 Bento 卡片模式（ReviewHubView 下半区与 TcaCalibratorCard 对称并排） -->
  <section v-else class="rm" :class="{ 'rm--compact': compact }" aria-label="5 态 Regime 热力矩阵">
    <header class="rm__head">
      <div class="rm__title-group">
        <h2 class="rm__title">5 态 Regime 热力矩阵</h2>
        <NtHint text="按内盘 5 态情绪周期（冰点 Ice / 修复 Recover / 发酵 Warm / 高潮 Hot / 退潮 Fade）对齐策略净值，拆分区间收益、日均收益、胜率、夏普与最大回撤；无样本严格显 —。" />
        <NtBadge v-if="offline && coveredCount === 0" tone="warn">离线待同步</NtBadge>
        <NtBadge v-else tone="neutral">
          覆盖 <span class="mono">{{ coveredCount }}/5</span>
        </NtBadge>
      </div>
      <div class="rm__meta mono">
        样本 <strong class="rm__meta-v">{{ totalSampleDays != null ? `${totalSampleDays}日` : '—' }}</strong>
      </div>
    </header>

    <div class="rm__body">
      <div class="rm__kpis">
        <div class="rm__kpi">
          <span class="rm__k">最强适配周期</span>
          <span class="rm__v mono" :class="pnlClass(bestRegime?.totalReturn ?? null)">
            <template v-if="bestRegime">{{ bestRegime.label.split(' ')[0] }} {{ signedPct(bestRegime.totalReturn, 1) }}</template>
            <NtMissing v-else label="—" reason="尚无周期样本" />
          </span>
        </div>
        <div class="rm__kpi">
          <span class="rm__k">最弱回撤周期</span>
          <span class="rm__v mono" :class="pnlClass(worstRegime?.totalReturn ?? null)">
            <template v-if="worstRegime">{{ worstRegime.label.split(' ')[0] }} {{ signedPct(worstRegime.totalReturn, 1) }}</template>
            <NtMissing v-else label="—" reason="尚无周期样本" />
          </span>
        </div>
        <div class="rm__kpi">
          <span class="rm__k">有效样本总日</span>
          <span class="rm__v mono">
            <template v-if="totalSampleDays != null">{{ totalSampleDays }} 日</template>
            <NtMissing v-else label="—" reason="待净值对齐" />
          </span>
        </div>
      </div>

      <div class="rm__matrix">
        <table class="rm-tbl" aria-label="5 态情绪周期绩效表">
          <thead>
            <tr>
              <th scope="col">情绪周期</th>
              <th scope="col" class="r">样本</th>
              <th scope="col" class="r">区间收益</th>
              <th scope="col" class="r">均日</th>
              <th scope="col" class="r">胜率</th>
              <th scope="col" class="r">夏普</th>
              <th scope="col" class="r">回撤</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="cell in cells" :key="cell.stage" class="rm-row" :class="heatClass(cell)">
              <td>
                <span class="rm-stage">{{ cell.label }}</span>
              </td>
              <td class="r mono t2">{{ cell.sample ?? '—' }}</td>
              <td class="r mono">
                <div class="rm-ret">
                  <span class="rm-ret__num" :class="pnlClass(cell.totalReturn)">
                    <template v-if="cell.totalReturn != null">{{ signedPct(cell.totalReturn, 2) }}</template>
                    <NtMissing v-else label="—" reason="无样本" />
                  </span>
                  <span class="rm-ret__bar">
                    <i
                      v-if="cell.totalReturn != null"
                      :class="cell.totalReturn >= 0 ? 'rm-ret__fill--up' : 'rm-ret__fill--down'"
                      :style="{ width: heatBarWidth(cell) }"
                    />
                  </span>
                </div>
              </td>
              <td class="r mono" :class="pnlClass(cell.avgReturn)">
                {{ cell.avgReturn != null ? signedPct(cell.avgReturn, 2) : '—' }}
              </td>
              <td class="r mono">{{ cell.winRate != null ? ratioPct(cell.winRate, 0) : '—' }}</td>
              <td class="r mono">{{ cell.sharpe != null ? cell.sharpe.toFixed(2) : '—' }}</td>
              <td class="r mono down">
                {{ cell.maxDrawdown != null ? `-${ratioPct(Math.abs(cell.maxDrawdown), 1)}` : '—' }}
              </td>
            </tr>
          </tbody>
        </table>
      </div>

      <div v-if="offline && coveredCount === 0 && !suppressOfflineBanner" class="nt-offline-state rm__offline">
        <span class="nt-offline-state__badge">离线待同步</span>
        <span class="nt-offline-state__meta">后端离线，5 态 Regime 历史与净值对齐将在连接恢复后自动计算</span>
      </div>
    </div>
  </section>
</template>

<style scoped>
/* ── 全宽热力带模式（strip） ────────────────────────────────────────── */
.regime-wrap {
  display: grid;
  gap: 8px;
}

.regime-head {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}

.regime-head__title {
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  color: var(--nt-text-2);
}

.regime-grid {
  display: grid;
  grid-template-columns: repeat(5, minmax(0, 1fr));
  gap: 8px;
}

@media (max-width: 960px) {
  .regime-grid {
    grid-template-columns: repeat(auto-fit, minmax(150px, 1fr));
  }
}

.regime-cell {
  display: grid;
  gap: 6px;
  padding: 10px 12px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-bg);
}

.regime-cell__top {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
}

.regime-cell__stage {
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  color: var(--nt-text-1);
}

.regime-cell__n {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.regime-cell__ret {
  font-size: var(--nt-fs-title);
  font-weight: 600;
  line-height: 22px;
}

.regime-cell__meta {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

/* ── 独立 Bento 卡片模式（card） ────────────────────────────────────── */
.rm {
  min-width: 0;
  border-top: 1px solid var(--nt-border-1);
}

.rm--compact {
  border-top: 0;
}

.rm__head {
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

.rm__title-group {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
}

.rm__title {
  margin: 0;
  font-size: var(--nt-fs-panel);
  line-height: 1.3;
  font-weight: 600;
  color: var(--nt-text-1);
  white-space: nowrap;
}

.rm__meta {
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
  white-space: nowrap;
  flex-shrink: 0;
}

.rm__meta-v {
  color: var(--nt-text-1);
  font-weight: 600;
}

.rm__body {
  display: grid;
  gap: 10px;
  padding: 12px var(--nt-gutter, 20px) 16px;
}

.rm__kpis {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 8px;
}

.rm__kpi {
  display: grid;
  gap: 4px;
  padding: 8px 10px;
  background: var(--nt-data-bg);
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-m);
  min-width: 0;
}

.rm__k {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  white-space: nowrap;
}

.rm__v {
  font-size: var(--nt-fs-title);
  font-weight: 600;
  line-height: 22px;
  color: var(--nt-text-1);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.rm__matrix {
  background: var(--nt-data-bg);
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-m);
  overflow-x: auto;
}

.rm-tbl {
  width: 100%;
  border-collapse: collapse;
  font-size: var(--nt-fs-caption);
}

.rm-tbl th,
.rm-tbl td {
  padding: 8px 10px;
  border-bottom: 1px solid var(--nt-row-border, var(--nt-border-0));
  white-space: nowrap;
}

.rm-tbl th {
  font-weight: 500;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  text-align: left;
  background: var(--nt-th-bg, var(--nt-bg-1));
  border-bottom: 1px solid var(--nt-th-border, var(--nt-border-1));
}

.rm-tbl tbody tr:last-child td {
  border-bottom: 0;
}

.rm-tbl .r {
  text-align: right;
}

.rm-stage {
  font-weight: 600;
  color: var(--nt-text-1);
}

.rm-ret {
  display: inline-flex;
  align-items: center;
  justify-content: flex-end;
  gap: 8px;
}

.rm-ret__num {
  font-weight: 600;
}

.rm-ret__bar {
  display: inline-block;
  width: 44px;
  height: 5px;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-bg-0);
  overflow: hidden;
  vertical-align: middle;
}

.rm-ret__bar > i {
  display: block;
  height: 100%;
  border-radius: var(--nt-radius-pill);
}

.rm-ret__fill--up {
  background: var(--nt-up);
}

.rm-ret__fill--down {
  background: var(--nt-down);
}

.rm__offline {
  flex-direction: row;
  justify-content: flex-start;
  padding: 8px 12px;
  text-align: left;
}

/* ── 共享热力色阶（语义 token + color-mix，零裸色） ─────────────────── */
.heat--empty {
  background: var(--nt-data-inset, var(--nt-bg-0));
}

.heat--up-1 {
  background: color-mix(in srgb, var(--nt-up) 8%, var(--nt-data-bg));
  border-color: color-mix(in srgb, var(--nt-up) 25%, var(--nt-border-1));
}

.heat--up-2 {
  background: color-mix(in srgb, var(--nt-up) 14%, var(--nt-data-bg));
  border-color: color-mix(in srgb, var(--nt-up) 40%, var(--nt-border-1));
}

.heat--up-3 {
  background: color-mix(in srgb, var(--nt-up) 20%, var(--nt-data-bg));
  border-color: color-mix(in srgb, var(--nt-up) 55%, var(--nt-border-1));
}

.heat--down-1 {
  background: color-mix(in srgb, var(--nt-down) 8%, var(--nt-data-bg));
  border-color: color-mix(in srgb, var(--nt-down) 25%, var(--nt-border-1));
}

.heat--down-2 {
  background: color-mix(in srgb, var(--nt-down) 14%, var(--nt-data-bg));
  border-color: color-mix(in srgb, var(--nt-down) 40%, var(--nt-border-1));
}

.heat--down-3 {
  background: color-mix(in srgb, var(--nt-down) 20%, var(--nt-data-bg));
  border-color: color-mix(in srgb, var(--nt-down) 55%, var(--nt-border-1));
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

.t2 {
  color: var(--nt-text-2);
}

.up {
  color: var(--nt-up);
}

.down {
  color: var(--nt-down);
}
</style>
