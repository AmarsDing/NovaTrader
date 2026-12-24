<script setup lang="ts">
/**
 * 28 项机构级深水指标带（V2-3C + 2C-Hub-Review 升级）：
 * - 固定 5 列 × 2 行机构级指标矩阵（repeat(5, minmax(0, 1fr)), gap: 8px），告别拥挤单行截断；
 * - 修复 `.inst__head` 窄屏裁剪：改为 `min-height: 36px; flex-wrap: wrap`，附带 Metrics28 过闸统计（过/警/否）与分布高阶矩（偏度/超额峰度/换手/未来函数）；
 * - 严守「没取到 ≠ 0」：缺席指标展示 — 与缺失原因 tooltip，离线时零旋转加载挂起。
 */
import { computed, ref } from 'vue'
import NtBadge from '@/ui/NtBadge.vue'
import NtHint from '@/ui/NtHint.vue'
import NtMissing from '@/ui/NtMissing.vue'
import RegimeMatrixCard from './RegimeMatrixCard.vue'
import {
  formatMetricValue,
  metricToneClass,
  type InstitutionalMetricItem,
  type InstitutionalSnapshot,
  type MetricCategory,
} from './review-metrics'

const props = withDefaults(
  defineProps<{
    snapshot: InstitutionalSnapshot
    title?: string
    compact?: boolean
    loading?: boolean
    offline?: boolean
    showRegimeMatrix?: boolean
  }>(),
  {
    title: '28 项机构级指标',
    compact: false,
    loading: false,
    offline: false,
    showRegimeMatrix: true,
  },
)

type FilterTab = 'featured' | 'all' | MetricCategory
const activeTab = ref<FilterTab>('featured')

const visibleMetrics = computed<InstitutionalMetricItem[]>(() => {
  if (activeTab.value === 'featured') return props.snapshot.metrics.filter((m) => m.featured)
  if (activeTab.value === 'all') return props.snapshot.metrics
  return props.snapshot.metrics.filter((m) => m.category === activeTab.value)
})

const hasGateCounts = computed(() => {
  const ex = props.snapshot.extra
  return ex && (ex.passCount != null || ex.warnCount != null || ex.failCount != null)
})

const hasDistMeta = computed(() => {
  const ex = props.snapshot.extra
  return (
    ex &&
    (ex.skewness != null ||
      ex.excessKurtosis != null ||
      ex.turnover != null ||
      ex.lookaheadPass != null ||
      ex.preEventLeakage != null)
  )
})
</script>

<template>
  <section class="inst" :class="{ 'inst--compact': compact }" aria-label="28项机构级指标与Regime矩阵">
    <header class="inst__head">
      <div class="inst__title-group">
        <h2 class="inst__title">{{ title }}</h2>
        <NtHint
          text="覆盖 6 大支柱 28 项深水指标（DSR / PBO / RankIC / ICIR / Calmar / TUW / CVaR / TCA IS / MFE·MAE / Override Alpha）。严格遵循「没取到 ≠ 0」，无样本或离线项以 — 占位。"
        />
        <NtBadge tone="neutral">
          就绪 <span class="mono">{{ snapshot.availableCount }}/{{ snapshot.totalCount }}</span>
        </NtBadge>
        <template v-if="hasGateCounts">
          <NtBadge v-if="snapshot.extra.passCount" tone="success">
            过闸 <span class="mono">{{ snapshot.extra.passCount }}</span>
          </NtBadge>
          <NtBadge v-if="snapshot.extra.warnCount" tone="warn">
            警戒 <span class="mono">{{ snapshot.extra.warnCount }}</span>
          </NtBadge>
          <NtBadge v-if="snapshot.extra.failCount" tone="danger">
            未过 <span class="mono">{{ snapshot.extra.failCount }}</span>
          </NtBadge>
        </template>
        <NtBadge v-if="offline" tone="warn">离线待同步</NtBadge>
      </div>

      <div class="inst__tools">
        <div class="nd-seg" role="group" aria-label="指标分组筛选">
          <button type="button" class="nd-seg__btn" :aria-pressed="activeTab === 'featured'" @click="activeTab = 'featured'">核心 10 项</button>
          <button type="button" class="nd-seg__btn" :aria-pressed="activeTab === 'risk'" @click="activeTab = 'risk'">风险与尾部</button>
          <button type="button" class="nd-seg__btn" :aria-pressed="activeTab === 'alpha'" @click="activeTab = 'alpha'">因子 Alpha</button>
          <button type="button" class="nd-seg__btn" :aria-pressed="activeTab === 'execution'" @click="activeTab = 'execution'">TCA 与出场</button>
          <button type="button" class="nd-seg__btn" :aria-pressed="activeTab === 'hitl'" @click="activeTab = 'hitl'">人机协同</button>
          <button type="button" class="nd-seg__btn" :aria-pressed="activeTab === 'all'" @click="activeTab = 'all'">
            全部 {{ snapshot.totalCount }}
          </button>
        </div>
      </div>
    </header>

    <div class="inst__body">
      <div v-if="loading && !offline" class="inst__loading">正在聚合机构级指标…</div>

      <div class="bento-grid" data-testid="metrics-5x2-grid">
        <article
          v-for="item in visibleMetrics"
          :key="item.key"
          class="bento-card"
          :class="[metricToneClass(item), { 'bento-card--missing': item.value === null }]"
        >
          <header class="bento-card__top">
            <span class="bento-card__k" :title="item.label">{{ item.label }}</span>
            <NtHint :text="item.hint" />
          </header>
          <div class="bento-card__val mono">
            <template v-if="item.value !== null">{{ formatMetricValue(item) }}</template>
            <NtMissing v-else label="—" :reason="offline ? '离线待同步' : item.missingReason" />
          </div>
        </article>
      </div>

      <!-- 分布高阶矩与后端门禁补充条（保留偏度/超额峰度/换手/未来函数自检，零静默丢弃） -->
      <div v-if="hasDistMeta" class="inst__meta-strip mono">
        <span class="inst__meta-chip">
          <span class="inst__meta-k">偏度 Skew</span>
          <strong>{{ snapshot.extra.skewness != null ? snapshot.extra.skewness.toFixed(2) : '—' }}</strong>
        </span>
        <span class="inst__meta-chip">
          <span class="inst__meta-k">超额峰度 Kurt</span>
          <strong>{{ snapshot.extra.excessKurtosis != null ? snapshot.extra.excessKurtosis.toFixed(2) : '—' }}</strong>
        </span>
        <span class="inst__meta-chip">
          <span class="inst__meta-k">年化换手</span>
          <strong>{{ snapshot.extra.turnover != null ? `${snapshot.extra.turnover.toFixed(1)}x` : '—' }}</strong>
        </span>
        <span class="inst__meta-chip">
          <span class="inst__meta-k">未来函数自检</span>
          <strong
            :class="
              snapshot.extra.lookaheadPass === true
                ? 'tone-good'
                : snapshot.extra.lookaheadPass === false
                  ? 'tone-bad'
                  : ''
            "
          >
            {{ snapshot.extra.lookaheadPass === true ? 'PASS' : snapshot.extra.lookaheadPass === false ? 'FAIL' : '—' }}
          </strong>
        </span>
        <span v-if="snapshot.extra.preEventLeakage != null" class="inst__meta-chip">
          <span class="inst__meta-k">事件提前兑现</span>
          <strong>{{ `${(snapshot.extra.preEventLeakage * 100).toFixed(1)}%` }}</strong>
        </span>
      </div>

      <RegimeMatrixCard
        v-if="showRegimeMatrix"
        :cells="snapshot.regimeMatrix"
        layout="strip"
        :offline="offline"
      />
    </div>
  </section>
</template>

<style scoped>
.inst {
  min-width: 0;
  border-top: 1px solid var(--nt-border-1);
}

.inst--compact {
  border-top: 0;
}

.inst__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px 12px;
  min-height: 36px;
  padding: 4px var(--nt-gutter, 20px);
  border-bottom: 1px solid var(--nt-border-0);
  flex-wrap: wrap;
}

.inst--compact .inst__head {
  padding: 4px 0;
}

.inst__title-group {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  flex-wrap: wrap;
}

.inst__title {
  margin: 0;
  font-size: var(--nt-fs-panel);
  line-height: 1.3;
  font-weight: 600;
  color: var(--nt-text-1);
  white-space: nowrap;
}

.inst__tools {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  max-width: 100%;
  overflow-x: auto;
  flex-shrink: 1;
}

.inst__body {
  display: grid;
  gap: 12px;
  padding: 12px var(--nt-gutter, 20px) 16px;
}

.inst--compact .inst__body {
  padding: 12px 0 4px;
}

.inst__loading {
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

/* 精准 5 列 × 2 行（核心 10 项）机构矩阵：1440px 视口下单卡约 250px，零标签截断 */
.bento-grid {
  display: grid;
  grid-template-columns: repeat(5, minmax(0, 1fr));
  gap: 8px;
}

@media (max-width: 1120px) {
  .bento-grid {
    grid-template-columns: repeat(3, minmax(0, 1fr));
  }
}

@media (max-width: 720px) {
  .bento-grid {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}

.bento-card {
  display: flex;
  flex-direction: column;
  justify-content: space-between;
  gap: 8px;
  min-width: 0;
  min-height: 68px;
  padding: 10px 12px;
  background: var(--nt-data-bg);
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-m);
  transition: border-color var(--nt-dur-1, 120ms) var(--nt-ease, ease);
}

.bento-card:hover {
  border-color: var(--nt-border-2);
}

.bento-card--missing {
  background: var(--nt-data-inset, var(--nt-bg-0));
}

.bento-card.tone-good {
  border-color: color-mix(in srgb, var(--nt-success) 38%, var(--nt-border-1));
}

.bento-card.tone-warn {
  border-color: color-mix(in srgb, var(--nt-warn) 38%, var(--nt-border-1));
}

.bento-card.tone-bad {
  border-color: color-mix(in srgb, var(--nt-danger) 42%, var(--nt-border-1));
}

.bento-card__top {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
  min-width: 0;
}

.bento-card__k {
  font-size: var(--nt-fs-caption);
  font-weight: 500;
  line-height: 1.3;
  color: var(--nt-text-2);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.bento-card__val {
  font-size: var(--nt-fs-num-lg);
  line-height: 24px;
  font-weight: 600;
  color: var(--nt-text-0);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.bento-card--missing .bento-card__val {
  color: var(--nt-text-3);
}

.bento-card.tone-good .bento-card__val,
.tone-good {
  color: var(--nt-success);
}

.bento-card.tone-warn .bento-card__val,
.tone-warn {
  color: var(--nt-warn);
}

.bento-card.tone-bad .bento-card__val,
.tone-bad {
  color: var(--nt-danger);
}

.inst__meta-strip {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  padding: 6px 10px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset, var(--nt-bg-0));
  font-size: var(--nt-fs-caption);
}

.inst__meta-chip {
  display: inline-flex;
  align-items: baseline;
  gap: 6px;
  padding-right: 10px;
  border-right: 1px solid var(--nt-border-0);
  color: var(--nt-text-1);
}

.inst__meta-chip:last-child {
  border-right: 0;
  padding-right: 0;
}

.inst__meta-k {
  font-family: var(--nt-font-sans);
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}
</style>
