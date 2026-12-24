<script setup lang="ts">
/**
 * TreeSHAP 双向发散归因瀑布图（曜石 Obsidian）：
 * - 零轴居中，正向推多向右延展（--nt-up），负向拖累向左延展（--nt-down）；
 * - 按绝对贡献自动展示 Top 6 驱动因子，其余折叠进可展开的「其他」行；
 * - vetoPassed === false 时顶部高亮 Veto 红牌横幅，并压暗综合分与瀑布主体，杜绝高故事分掩盖硬否决；
 * - 缺失/降级数据源显式渲染实线内嵌灰槽（未覆盖/降级近似），严守「没取到 ≠ 0」；
 * - 底部提供「先验 + 归因 → 综合」对账条，并支持 embedded 扁平嵌套模式与 284px 窄舱自适应。
 * 纯展示组件（禁引 store/router）。
 */
import { computed, ref } from 'vue'
import NtBadge, { type BadgeTone } from '@/ui/NtBadge.vue'
import NtEmpty from '@/ui/NtEmpty.vue'
import NtHint from '@/ui/NtHint.vue'
import NtMissing from '@/ui/NtMissing.vue'
import NtSkeleton from '@/ui/NtSkeleton.vue'

export interface ShapDriverItem {
  key: string
  label: string
  /** TreeSHAP 贡献值（正值推多、负值拖累）；null 表示数据源缺失，严禁按 0 绘柱。 */
  contribution: number | null
  /** 原始特征可读值（如 "+3.2%"、"OFI -0.42"）。 */
  rawValue?: string | number | null
  /** 数据质量态：正常 / 降级近似 / 未覆盖缺失。 */
  status?: 'ok' | 'degraded' | 'missing'
  /** 缺失或降级说明，收敛至 NtHint。 */
  note?: string
  /** 来源分类（规则 / 微结构 / Kronos / 事件 / AI）。 */
  category?: string
}

const ROLE_META: Record<string, { label: string; tone: BadgeTone }> = {
  space_leader: { label: '空间龙', tone: 'up' },
  turnover_leader: { label: '换手龙', tone: 'accent' },
  core: { label: '趋势中军', tone: 'ai' },
  follower: { label: '跟风杂毛', tone: 'warn' },
}

const props = withDefaults(
  defineProps<{
    drivers?: ShapDriverItem[]
    vetoPassed?: boolean
    vetoReasons?: string[]
    baseScore?: number | null
    finalScore?: number | null
    /** 后端真实 TreeSHAP 概率口径别名（base_prob -> final_prob），优先于 baseScore/finalScore。 */
    baseProb?: number | null
    finalProb?: number | null
    /** 归因失效条件（后端 DriverAttribution.invalidation_cond）。 */
    invalidationCond?: string
    /** 'prob' 按概率口径（乘 100 显 pp / %）；'score' 按分值口径（原值显示）。 */
    scoreUnit?: 'prob' | 'score'
    roleTag?: string
    title?: string
    maxVisible?: number
    loading?: boolean
    /** 扁平嵌入模式：去除外层卡片边框与背景，避免窄舱嵌套多重边框。 */
    embedded?: boolean
  }>(),
  {
    drivers: () => [],
    vetoPassed: true,
    vetoReasons: () => [],
    baseScore: null,
    finalScore: null,
    baseProb: null,
    finalProb: null,
    invalidationCond: '',
    scoreUnit: 'prob',
    roleTag: '',
    title: 'TreeSHAP 归因瀑布',
    maxVisible: 6,
    loading: false,
    embedded: false,
  },
)

const emit = defineEmits<{
  (e: 'select-driver', driver: ShapDriverItem): void
}>()

const showFolded = ref(false)

const isVetoed = computed(() => props.vetoPassed === false)
const vetoCount = computed(() => (props.vetoReasons.length > 0 ? props.vetoReasons.length : isVetoed.value ? 1 : 0))

const roleBadge = computed(() => {
  if (!props.roleTag) return null
  return ROLE_META[props.roleTag] ?? { label: props.roleTag, tone: 'neutral' as BadgeTone }
})

/** 有效数值驱动因子（排除 null 与显式 missing），按 |contribution| 降序。 */
const activeDrivers = computed<ShapDriverItem[]>(() =>
  props.drivers
    .filter((d) => d.status !== 'missing' && typeof d.contribution === 'number' && Number.isFinite(d.contribution))
    .sort((a, b) => Math.abs(b.contribution ?? 0) - Math.abs(a.contribution ?? 0)),
)

/** 缺失槽位：contribution 为 null 或 status === 'missing'，严禁按 0 绘制柱条。 */
const missingDrivers = computed<ShapDriverItem[]>(() =>
  props.drivers.filter(
    (d) => d.status === 'missing' || d.contribution === null || d.contribution === undefined || !Number.isFinite(d.contribution),
  ),
)

const topDrivers = computed(() => activeDrivers.value.slice(0, Math.max(1, props.maxVisible)))
const foldedDrivers = computed(() => activeDrivers.value.slice(Math.max(1, props.maxVisible)))

const foldedSum = computed<number | null>(() => {
  if (!foldedDrivers.value.length) return null
  return foldedDrivers.value.reduce((acc, item) => acc + (item.contribution ?? 0), 0)
})

const totalContribution = computed<number | null>(() => {
  if (!activeDrivers.value.length) return null
  return activeDrivers.value.reduce((acc, item) => acc + (item.contribution ?? 0), 0)
})

const effectiveBase = computed<number | null>(() => props.baseProb ?? props.baseScore ?? null)
const effectiveFinal = computed<number | null>(() => props.finalProb ?? props.finalScore ?? null)

const residual = computed<number | null>(() => {
  if (
    effectiveBase.value === null ||
    !Number.isFinite(effectiveBase.value) ||
    effectiveFinal.value === null ||
    !Number.isFinite(effectiveFinal.value) ||
    totalContribution.value === null
  ) {
    return null
  }
  const diff = effectiveFinal.value - (effectiveBase.value + totalContribution.value)
  const displayMag = props.scoreUnit === 'prob' ? Math.abs(diff * 100) : Math.abs(diff)
  return displayMag >= 0.05 ? diff : null
})

const maxAbs = computed(() => {
  const vals = topDrivers.value.map((d) => Math.abs(d.contribution ?? 0))
  if (foldedSum.value !== null) vals.push(Math.abs(foldedSum.value))
  if (showFolded.value) {
    for (const d of foldedDrivers.value) vals.push(Math.abs(d.contribution ?? 0))
  }
  const peak = vals.length ? Math.max(...vals) : 0
  return peak > 0 ? peak : 1
})

function barWidthPct(val: number): string {
  const ratio = Math.min(1, Math.abs(val) / maxAbs.value)
  return `${Math.max(ratio > 0 ? 4 : 0, Math.round(ratio * 1000) / 10)}%`
}

/** 固定口径缩放：prob 模式始终 ×100 + pp（杜绝 |val|<=1 阈值断崖），score 模式原值展示。 */
function formatContribution(val: number): string {
  const scaled = props.scoreUnit === 'prob' ? val * 100 : val
  const sign = scaled > 0 ? '+' : ''
  const unit = props.scoreUnit === 'prob' ? 'pp' : ''
  return `${sign}${scaled.toFixed(1)}${unit}`
}

function formatScore(val: number | null): string | null {
  if (val === null || val === undefined || !Number.isFinite(val)) return null
  if (props.scoreUnit === 'prob') {
    return `${(val * 100).toFixed(1)}%`
  }
  return val.toFixed(1)
}

const baseScoreText = computed(() => formatScore(effectiveBase.value))
const finalScoreText = computed(() => formatScore(effectiveFinal.value))
const totalContributionText = computed(() =>
  totalContribution.value !== null ? formatContribution(totalContribution.value) : null,
)
const residualText = computed(() => (residual.value !== null ? formatContribution(residual.value) : null))
</script>

<template>
  <section
    class="nt-shap"
    :class="{ 'is-vetoed': isVetoed, 'is-embedded': embedded }"
    aria-label="TreeSHAP 归因瀑布"
  >
    <header class="nt-shap__head">
      <div class="nt-shap__title-wrap">
        <h3 class="nt-shap__title">{{ title }}</h3>
        <NtHint
          text="双向 TreeSHAP 因子拆解：零轴向右为正向推力，向左为负向拖累；默认展示 Top 6 并折叠其余项。命中 Veto 风险红线时强制压暗综合分；数据源缺失以灰槽呈现，绝不填 0。"
        />
        <NtBadge v-if="roleBadge" :tone="roleBadge.tone">{{ roleBadge.label }}</NtBadge>
      </div>

      <div class="nt-shap__scores mono">
        <span class="nt-shap__score-item">
          <span class="nt-shap__score-label">先验</span>
          <span v-if="baseScoreText !== null">{{ baseScoreText }}</span>
          <NtMissing v-else label="—" reason="未产出" />
        </span>
        <span class="nt-shap__arrow" aria-hidden="true">→</span>
        <span class="nt-shap__score-item nt-shap__score-item--final" :class="{ 'is-dimmed': isVetoed }">
          <span class="nt-shap__score-label">综合</span>
          <strong v-if="finalScoreText !== null">{{ finalScoreText }}</strong>
          <NtMissing v-else label="—" reason="未产出" />
        </span>
      </div>
    </header>

    <div v-if="isVetoed" class="nt-shap__veto" role="alert">
      <div class="nt-shap__veto-head">
        <span class="nt-shap__veto-tag">VETO 红牌</span>
        <strong class="nt-shap__veto-title">已否决 · 触发 {{ vetoCount }} 项风险红线</strong>
      </div>
      <div v-if="vetoReasons.length" class="nt-shap__veto-list">
        <NtBadge v-for="(reason, idx) in vetoReasons" :key="idx" tone="danger">{{ reason }}</NtBadge>
      </div>
    </div>

    <div v-if="loading" class="nt-shap__loading">
      <NtSkeleton :rows="4" />
    </div>

    <NtEmpty
      v-else-if="!drivers.length"
      state="missing"
      title="暂无 TreeSHAP 归因明细"
      hint="待快轨策略完成截面归因后在此展示各因子正负贡献。"
    />

    <div v-else class="nt-shap__body" :class="{ 'is-dimmed': isVetoed }">
      <div class="nt-shap__axis-head mono" aria-hidden="true">
        <span class="nt-shap__axis-label">因子</span>
        <span class="nt-shap__axis-track">
          <span class="nt-shap__axis-neg">← 负向</span>
          <span class="nt-shap__axis-zero">0</span>
          <span class="nt-shap__axis-pos">正向 →</span>
        </span>
        <span class="nt-shap__axis-val">贡献</span>
      </div>

      <ul class="nt-shap__list" role="list">
        <li v-for="item in topDrivers" :key="item.key" class="nt-shap__row-wrap">
          <div class="nt-shap__row-shell" :class="{ 'is-degraded': item.status === 'degraded' }">
            <button
              type="button"
              class="nt-shap__row"
              @click="emit('select-driver', item)"
            >
              <span class="nt-shap__name-cell">
                <span class="nt-shap__name" :title="item.label">{{ item.label }}</span>
                <span v-if="item.rawValue !== undefined && item.rawValue !== null && item.rawValue !== ''" class="nt-shap__raw mono">
                  {{ item.rawValue }}
                </span>
                <NtBadge v-if="item.status === 'degraded'" tone="warn">降级近似</NtBadge>
              </span>

              <span class="nt-shap__track" aria-hidden="true">
                <span class="nt-shap__half nt-shap__half--neg">
                  <i
                    v-if="(item.contribution ?? 0) < 0"
                    class="nt-shap__bar nt-shap__bar--neg"
                    :class="{ 'nt-shap__bar--degraded': item.status === 'degraded' }"
                    :style="{ width: barWidthPct(item.contribution ?? 0) }"
                  />
                </span>
                <span class="nt-shap__zero-line" />
                <span class="nt-shap__half nt-shap__half--pos">
                  <i
                    v-if="(item.contribution ?? 0) > 0"
                    class="nt-shap__bar nt-shap__bar--pos"
                    :class="{ 'nt-shap__bar--degraded': item.status === 'degraded' }"
                    :style="{ width: barWidthPct(item.contribution ?? 0) }"
                  />
                </span>
              </span>

              <span
                class="nt-shap__val mono"
                :class="{
                  'is-pos': (item.contribution ?? 0) > 0,
                  'is-neg': (item.contribution ?? 0) < 0,
                }"
              >
                {{ formatContribution(item.contribution ?? 0) }}
              </span>
            </button>
            <NtHint v-if="item.note" :text="item.note" class="nt-shap__row-hint" />
          </div>
        </li>

        <li v-if="foldedDrivers.length && foldedSum !== null" class="nt-shap__row-wrap">
          <button
            type="button"
            class="nt-shap__row nt-shap__row--other"
            :aria-expanded="showFolded"
            @click="showFolded = !showFolded"
          >
            <span class="nt-shap__name-cell">
              <span class="nt-shap__name">其他 ({{ foldedDrivers.length }} 项)</span>
              <span class="nt-shap__toggle">{{ showFolded ? '收起' : '展开' }}</span>
            </span>

            <span class="nt-shap__track" aria-hidden="true">
              <span class="nt-shap__half nt-shap__half--neg">
                <i
                  v-if="foldedSum < 0"
                  class="nt-shap__bar nt-shap__bar--neg nt-shap__bar--muted"
                  :style="{ width: barWidthPct(foldedSum) }"
                />
              </span>
              <span class="nt-shap__zero-line" />
              <span class="nt-shap__half nt-shap__half--pos">
                <i
                  v-if="foldedSum > 0"
                  class="nt-shap__bar nt-shap__bar--pos nt-shap__bar--muted"
                  :style="{ width: barWidthPct(foldedSum) }"
                />
              </span>
            </span>

            <span
              class="nt-shap__val mono"
              :class="{ 'is-pos': foldedSum > 0, 'is-neg': foldedSum < 0 }"
            >
              {{ formatContribution(foldedSum) }}
            </span>
          </button>

          <ul v-if="showFolded" class="nt-shap__sublist" role="list">
            <li v-for="sub in foldedDrivers" :key="sub.key">
              <button type="button" class="nt-shap__row nt-shap__row--sub" @click="emit('select-driver', sub)">
                <span class="nt-shap__name-cell">
                  <span class="nt-shap__name">{{ sub.label }}</span>
                  <NtBadge v-if="sub.status === 'degraded'" tone="warn">降级近似</NtBadge>
                </span>
                <span class="nt-shap__track" aria-hidden="true">
                  <span class="nt-shap__half nt-shap__half--neg">
                    <i
                      v-if="(sub.contribution ?? 0) < 0"
                      class="nt-shap__bar nt-shap__bar--neg nt-shap__bar--muted"
                      :style="{ width: barWidthPct(sub.contribution ?? 0) }"
                    />
                  </span>
                  <span class="nt-shap__zero-line" />
                  <span class="nt-shap__half nt-shap__half--pos">
                    <i
                      v-if="(sub.contribution ?? 0) > 0"
                      class="nt-shap__bar nt-shap__bar--pos nt-shap__bar--muted"
                      :style="{ width: barWidthPct(sub.contribution ?? 0) }"
                    />
                  </span>
                </span>
                <span
                  class="nt-shap__val mono"
                  :class="{ 'is-pos': (sub.contribution ?? 0) > 0, 'is-neg': (sub.contribution ?? 0) < 0 }"
                >
                  {{ formatContribution(sub.contribution ?? 0) }}
                </span>
              </button>
            </li>
          </ul>
        </li>
      </ul>

      <div v-if="missingDrivers.length" class="nt-shap__missing-section" aria-label="缺失或降级数据源">
        <div v-for="slot in missingDrivers" :key="slot.key" class="nt-shap__missing-slot">
          <span class="nt-shap__missing-name">
            {{ slot.label }}
            <NtHint v-if="slot.note" :text="slot.note" />
          </span>
          <span class="nt-shap__missing-track" aria-hidden="true">
            <span class="nt-shap__missing-tag">未覆盖/降级近似</span>
          </span>
          <span class="nt-shap__missing-val mono">
            <NtMissing label="—" :reason="slot.note || '未覆盖'" />
          </span>
        </div>
      </div>

      <footer class="nt-shap__reconcile mono" aria-label="归因对账">
        <span class="nt-shap__rec-item">
          <span class="nt-shap__rec-k">先验</span>
          <span>{{ baseScoreText ?? '—' }}</span>
        </span>
        <span class="nt-shap__rec-op" aria-hidden="true">+</span>
        <span class="nt-shap__rec-item">
          <span class="nt-shap__rec-k">归因</span>
          <span
            :class="{
              'is-pos': totalContribution !== null && totalContribution > 0,
              'is-neg': totalContribution !== null && totalContribution < 0,
            }"
          >
            {{ totalContributionText ?? '—' }}
          </span>
        </span>
        <span class="nt-shap__rec-op" aria-hidden="true">→</span>
        <span class="nt-shap__rec-item nt-shap__rec-item--final">
          <span class="nt-shap__rec-k">综合</span>
          <strong>{{ finalScoreText ?? '—' }}</strong>
        </span>
        <span v-if="residualText !== null" class="nt-shap__rec-residual" title="代理特征归因与综合分之间的残差">
          残差 {{ residualText }}
        </span>
        <span v-if="invalidationCond" class="nt-shap__rec-invalid">
          失效条件：{{ invalidationCond }}
        </span>
      </footer>
    </div>
  </section>
</template>

<style scoped>
.nt-shap {
  display: flex;
  flex-direction: column;
  gap: 8px;
  min-width: 0;
  padding: 12px 14px;
  border-radius: var(--nt-radius-l);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-bg);
}

.nt-shap.is-embedded {
  padding: 0;
  border: none;
  border-radius: 0;
  background: transparent;
}

.nt-shap.is-vetoed {
  border-color: color-mix(in srgb, var(--nt-danger) 55%, var(--nt-border-1));
}

.nt-shap__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px 8px;
  min-height: 28px;
  padding-bottom: 8px;
  border-bottom: 1px solid var(--nt-border-0);
  flex-wrap: wrap;
}

.nt-shap__title-wrap {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
  flex-wrap: wrap;
}

.nt-shap__title {
  margin: 0;
  font-size: var(--nt-fs-panel);
  font-weight: 600;
  line-height: 1.35;
  color: var(--nt-text-1);
  white-space: nowrap;
}

.nt-shap__scores {
  display: inline-flex;
  align-items: baseline;
  gap: 6px;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
  white-space: nowrap;
  flex-shrink: 0;
}

.nt-shap__score-item {
  display: inline-flex;
  align-items: baseline;
  gap: 4px;
}

.nt-shap__score-label {
  font-family: var(--nt-font-sans);
  color: var(--nt-text-3);
}

.nt-shap__score-item--final strong {
  font-size: var(--nt-fs-panel);
  color: var(--nt-text-0);
}

.nt-shap__score-item--final.is-dimmed {
  opacity: 0.42;
  text-decoration: line-through;
}

.nt-shap__arrow {
  color: var(--nt-text-3);
}

.nt-shap__veto {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 8px 12px;
  border-radius: var(--nt-radius-m);
  border: 1px solid color-mix(in srgb, var(--nt-danger) 55%, transparent);
  background: var(--nt-danger-soft);
}

.nt-shap__veto-head {
  display: flex;
  align-items: center;
  gap: 8px;
  min-height: 24px;
  flex-wrap: wrap;
}

.nt-shap__veto-tag {
  padding: 2px 6px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-danger);
  color: var(--nt-on-danger);
  font-size: var(--nt-fs-micro);
  font-weight: 700;
  letter-spacing: 0.04em;
  white-space: nowrap;
}

.nt-shap__veto-title {
  font-size: var(--nt-fs-body);
  font-weight: 600;
  color: var(--nt-danger);
}

.nt-shap__veto-list {
  display: flex;
  flex-wrap: wrap;
  gap: 4px;
}

.nt-shap__loading {
  padding: 8px 0;
}

.nt-shap__body {
  display: flex;
  flex-direction: column;
  gap: 4px;
  min-width: 0;
  transition: opacity var(--nt-transition);
}

.nt-shap__body.is-dimmed {
  opacity: 0.48;
}

.nt-shap__axis-head {
  display: grid;
  grid-template-columns: minmax(84px, 1fr) minmax(88px, 1.4fr) 54px;
  align-items: center;
  gap: 6px;
  padding: 0 6px 4px;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.nt-shap__axis-track {
  display: grid;
  grid-template-columns: 1fr auto 1fr;
  align-items: center;
  gap: 2px;
  min-width: 0;
}

.nt-shap__axis-neg {
  text-align: right;
  white-space: nowrap;
}

.nt-shap__axis-zero {
  text-align: center;
  color: var(--nt-text-2);
}

.nt-shap__axis-pos {
  text-align: left;
  white-space: nowrap;
}

.nt-shap__axis-val {
  text-align: right;
}

.nt-shap__list,
.nt-shap__sublist {
  margin: 0;
  padding: 0;
  list-style: none;
  display: flex;
  flex-direction: column;
  gap: 4px;
  min-width: 0;
}

.nt-shap__sublist {
  margin-top: 4px;
  padding-left: 10px;
  border-left: 1px solid var(--nt-border-1);
}

.nt-shap__row-wrap {
  min-width: 0;
}

.nt-shap__row-shell {
  display: flex;
  align-items: center;
  gap: 2px;
  min-width: 0;
  border-radius: var(--nt-radius-s);
  background: var(--nt-data-inset);
}

.nt-shap__row-hint {
  margin-right: 4px;
  flex-shrink: 0;
}

.nt-shap__row {
  display: grid;
  grid-template-columns: minmax(84px, 1fr) minmax(88px, 1.4fr) 54px;
  align-items: center;
  gap: 6px;
  flex: 1;
  min-width: 0;
  width: 100%;
  min-height: 28px;
  padding: 4px 6px;
  border: 1px solid transparent;
  border-radius: var(--nt-radius-s);
  background: transparent;
  color: var(--nt-text-1);
  font: inherit;
  text-align: left;
  cursor: pointer;
  transition:
    background var(--nt-transition),
    border-color var(--nt-transition);
}

.nt-shap__row:hover {
  background: var(--nt-bg-2);
  border-color: var(--nt-border-1);
}

.nt-shap__row:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.nt-shap__row--other {
  background: var(--nt-bg-1);
  border-color: var(--nt-border-0);
}

.nt-shap__row--sub {
  min-height: 26px;
  background: var(--nt-data-inset);
}

.nt-shap__name-cell {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  min-width: 0;
  overflow: hidden;
}

.nt-shap__name {
  font-size: var(--nt-fs-caption);
  font-weight: 500;
  color: var(--nt-text-1);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.nt-shap__raw {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  white-space: nowrap;
  flex-shrink: 0;
}

.nt-shap__toggle {
  font-size: var(--nt-fs-micro);
  color: var(--nt-accent);
  white-space: nowrap;
  flex-shrink: 0;
}

.nt-shap__track {
  display: grid;
  grid-template-columns: 1fr 1px 1fr;
  align-items: center;
  height: 16px;
  min-width: 0;
}

.nt-shap__half {
  display: flex;
  align-items: center;
  height: 100%;
  min-width: 0;
}

.nt-shap__half--neg {
  justify-content: flex-end;
  padding-right: 2px;
}

.nt-shap__half--pos {
  justify-content: flex-start;
  padding-left: 2px;
}

.nt-shap__zero-line {
  width: 1px;
  height: 16px;
  background: var(--nt-border-2);
}

.nt-shap__bar {
  display: block;
  height: 10px;
  transition: width var(--nt-transition);
}

.nt-shap__bar--pos {
  border-radius: 0 var(--nt-radius-s) var(--nt-radius-s) 0;
  background: var(--nt-up);
}

.nt-shap__bar--neg {
  border-radius: var(--nt-radius-s) 0 0 var(--nt-radius-s);
  background: var(--nt-down);
}

.nt-shap__bar--muted {
  opacity: 0.65;
}

.nt-shap__bar--degraded {
  background-image: repeating-linear-gradient(
    -45deg,
    transparent,
    transparent 3px,
    var(--nt-bg-0) 3px,
    var(--nt-bg-0) 5px
  );
  opacity: 0.78;
}

.nt-shap__val {
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  text-align: right;
  white-space: nowrap;
  color: var(--nt-text-2);
}

.nt-shap__val.is-pos,
.nt-shap__rec-item .is-pos {
  color: var(--nt-up);
}

.nt-shap__val.is-neg,
.nt-shap__rec-item .is-neg {
  color: var(--nt-down);
}

.nt-shap__missing-section {
  display: flex;
  flex-direction: column;
  gap: 4px;
  margin-top: 4px;
  padding-top: 6px;
  border-top: 1px solid var(--nt-border-0);
}

.nt-shap__missing-slot {
  display: grid;
  grid-template-columns: minmax(84px, 1fr) minmax(88px, 1.4fr) 54px;
  align-items: center;
  gap: 6px;
  min-height: 26px;
  padding: 4px 6px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
}

.nt-shap__missing-name {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  min-width: 0;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.nt-shap__missing-track {
  display: flex;
  align-items: center;
  justify-content: center;
  height: 16px;
  min-width: 0;
}

.nt-shap__missing-tag {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.nt-shap__missing-val {
  display: flex;
  justify-content: flex-end;
}

.nt-shap__reconcile {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 4px 6px;
  margin-top: 4px;
  padding: 6px 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
}

.nt-shap__rec-item {
  display: inline-flex;
  align-items: baseline;
  gap: 4px;
  white-space: nowrap;
}

.nt-shap__rec-k {
  font-family: var(--nt-font-sans);
  color: var(--nt-text-3);
}

.nt-shap__rec-op {
  color: var(--nt-text-3);
}

.nt-shap__rec-item--final strong {
  color: var(--nt-text-0);
}

.nt-shap__rec-residual {
  margin-left: auto;
  padding: 1px 6px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-2);
  color: var(--nt-text-3);
  white-space: nowrap;
}

.nt-shap__rec-invalid {
  flex-basis: 100%;
  font-family: var(--nt-font-sans);
  color: var(--nt-warn);
  font-size: var(--nt-fs-micro);
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

:global(:root[data-motion='reduced']) .nt-shap__body,
:global(:root[data-visual-quality='eco']) .nt-shap__body,
:global(:root[data-motion='reduced']) .nt-shap__bar,
:global(:root[data-visual-quality='eco']) .nt-shap__bar,
:global(:root[data-motion='reduced']) .nt-shap__row,
:global(:root[data-visual-quality='eco']) .nt-shap__row {
  transition: none;
}
</style>
