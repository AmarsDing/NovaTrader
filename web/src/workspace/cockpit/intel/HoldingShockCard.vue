<script setup lang="ts">
/**
 * 持仓事件冲击透视卡（Holding Event Shock X-Ray，曜石 Obsidian）：
 * - 展示当前持仓/关注池暴露在活跃叙事下的方向极性、衰减冲击分与核心驱动事件；
 * - 未暴露标的自动折叠在紧凑切换条下，保持零视觉噪音；
 * - 支持一键联动 K 线追踪、F10 全景与智脑事件推演。
 */
import { computed, ref } from 'vue'
import type { HoldingShockDriver, HoldingShockItem, HoldingShockReport } from '@/api/causal'
import SymbolName from '@/display/SymbolName.vue'
import NtBadge, { type BadgeTone } from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtEmpty from '@/ui/NtEmpty.vue'
import NtHint from '@/ui/NtHint.vue'
import NtIcon from '@/ui/NtIcon.vue'
import NtMissing from '@/ui/NtMissing.vue'
import NtSegmented, { type SegmentOption } from '@/ui/NtSegmented.vue'
import NtSkeleton from '@/ui/NtSkeleton.vue'
import { compactAmount } from '@/utils/format'

const BOOK_OPTIONS: SegmentOption[] = [
  { value: '', label: '全部' },
  { value: 'sim', label: '模拟' },
  { value: 'live', label: '实盘' },
]

const props = withDefaults(
  defineProps<{
    report: HoldingShockReport | null
    book?: string
    loading?: boolean
    offline?: boolean
    offlineReason?: string
  }>(),
  {
    book: '',
    loading: false,
    offline: false,
    offlineReason: '',
  },
)

const emit = defineEmits<{
  (e: 'update:book', book: string): void
  (e: 'refresh'): void
  (e: 'retry'): void
  (e: 'inspect-symbol', symbol: string): void
  (e: 'open-f10', symbol: string): void
  (e: 'ask-ai', item: HoldingShockItem): void
  (e: 'select-driver', driver: HoldingShockDriver): void
}>()

const showUnexposed = ref(false)

const sortedItems = computed(() => {
  const list = props.report?.items ?? []
  return [...list].sort((a, b) => {
    const sa = a.netShockScore !== null && Number.isFinite(a.netShockScore) ? Math.abs(a.netShockScore) : -1
    const sb = b.netShockScore !== null && Number.isFinite(b.netShockScore) ? Math.abs(b.netShockScore) : -1
    return sb - sa
  })
})

const exposedItems = computed(() =>
  sortedItems.value.filter((it) => it.shockLabel !== 'unexposed' && (it.drivers.length > 0 || it.netShockScore !== null)),
)

const unexposedItems = computed(() =>
  sortedItems.value.filter((it) => it.shockLabel === 'unexposed' || (it.drivers.length === 0 && it.netShockScore === null)),
)

const maxAbsShock = computed(() =>
  Math.max(
    20,
    ...exposedItems.value.map((it) =>
      it.netShockScore !== null && Number.isFinite(it.netShockScore) ? Math.abs(it.netShockScore) : 0,
    ),
  ),
)

/** 组合总市值（仅累加有效正值，用于计算市值加权冲击贡献）。 */
const totalPortfolioMv = computed(() => {
  let sum = 0
  for (const it of props.report?.items ?? []) {
    if (it.marketValue !== null && Number.isFinite(it.marketValue) && it.marketValue > 0) {
      sum += it.marketValue
    }
  }
  return sum
})

function mvWeightOf(item: HoldingShockItem): number | null {
  if (totalPortfolioMv.value <= 0) return null
  if (item.marketValue === null || !Number.isFinite(item.marketValue) || item.marketValue <= 0) return null
  return item.marketValue / totalPortfolioMv.value
}

function weightedContributionOf(item: HoldingShockItem): number | null {
  const w = mvWeightOf(item)
  if (w === null || item.netShockScore === null || !Number.isFinite(item.netShockScore)) return null
  return w * item.netShockScore
}

function driverTooltip(drv: HoldingShockDriver): string {
  const parts: string[] = [drv.eventTitle || drv.targetNodeName || '驱动事件']
  if (drv.decayedShock !== null && Number.isFinite(drv.decayedShock)) {
    parts.push(`衰减冲击 ${drv.decayedShock > 0 ? '+' : ''}${drv.decayedShock.toFixed(1)}`)
  }
  if (drv.credibilityTier) parts.push(`信源 ${drv.credibilityTier}`)
  if (drv.actOrThreat) parts.push(drv.actOrThreat)
  if (drv.matchType) parts.push(`匹配 ${drv.matchType}`)
  parts.push('点击联动叙事与因果图谱')
  return parts.join(' · ')
}

function polarityMeta(item: HoldingShockItem): { label: string; tone: BadgeTone } {
  const lbl = (item.shockLabel || '').toLowerCase()
  if (lbl === 'bullish' || (item.netShockScore !== null && item.netShockScore > 0.5)) {
    return { label: '利好暴露', tone: 'up' }
  }
  if (lbl === 'bearish' || (item.netShockScore !== null && item.netShockScore < -0.5)) {
    return { label: '利空冲击', tone: 'down' }
  }
  if (lbl === 'unexposed') return { label: '未暴露', tone: 'neutral' }
  return { label: '中性', tone: 'neutral' }
}

function formatShock(score: number | null | undefined): string | null {
  if (score === null || score === undefined || !Number.isFinite(score)) return null
  return `${score > 0 ? '+' : ''}${score.toFixed(1)}`
}

/** 居中零轴发散冲击条半宽百分比（0..50%）。 */
function shockHalfWidthPct(score: number | null | undefined): number {
  if (score === null || score === undefined || !Number.isFinite(score) || score === 0) return 0
  return Math.min(50, Math.max(4, Math.round((Math.abs(score) / maxAbsShock.value) * 50)))
}

function bookLabel(book: string): string {
  if (book === 'live') return '实盘'
  if (book === 'sim') return '模拟'
  return book || ''
}

function formatHop(hop: number | null | undefined): string {
  if (hop === null || hop === undefined || !Number.isFinite(hop)) return '—'
  if (hop === 0) return '直连'
  return `${hop}跳`
}
</script>

<template>
  <section class="shock" aria-label="持仓事件冲击透视">
    <header class="shock__head">
      <div class="shock__title-wrap">
        <h2 class="shock__title">持仓事件冲击透视</h2>
        <NtHint
          text="扫描活跃叙事与 1–3 跳因果传导路径对当前持仓/关注标的的净冲击分与方向极性（红=利好、绿=利空），自动标出泄密或 T4 小作文风险旗标。"
        />
        <NtBadge v-if="offline && report" tone="warn" dot>离线缓存</NtBadge>
        <NtBadge v-else-if="offline" tone="warn" dot>离线</NtBadge>
      </div>

      <div class="shock__tools">
        <NtSegmented
          :model-value="book"
          :options="BOOK_OPTIONS"
          size="sm"
          @update:model-value="emit('update:book', String($event))"
        />
        <NtButton
          size="sm"
          variant="quiet"
          aria-label="刷新持仓冲击"
          title="刷新持仓冲击"
          :loading="loading && !offline"
          @click="emit('refresh')"
        >
          <NtIcon name="refresh" :size="14" />
        </NtButton>
      </div>
    </header>

    <div class="shock__summary mono">
      <div class="shock__stat">
        <span class="shock__stat-k">暴露标的</span>
        <strong class="shock__stat-v">
          <template v-if="report && report.exposedHoldingCount !== null && report.holdingCount !== null">
            {{ report.exposedHoldingCount }} / {{ report.holdingCount }}
          </template>
          <NtMissing v-else label="—" />
        </strong>
      </div>
      <div class="shock__stat">
        <span class="shock__stat-k">组合净冲击</span>
        <strong
          class="shock__stat-v"
          :class="{
            'is-up': report && report.portfolioNetShock !== null && report.portfolioNetShock > 0,
            'is-down': report && report.portfolioNetShock !== null && report.portfolioNetShock < 0,
          }"
        >
          <template v-if="report && formatShock(report.portfolioNetShock) !== null">
            {{ formatShock(report.portfolioNetShock) }}
          </template>
          <NtMissing v-else label="—" />
        </strong>
      </div>
    </div>

    <div v-if="offline && !report" class="shock__offline-slot" role="status">
      <span class="shock__offline-title">暂无数据 · 离线</span>
      <span class="shock__offline-meta">{{ offlineReason || '后端离线，持仓事件冲击透视已收敛 · 暴露标的 —' }}</span>
    </div>

    <div v-else-if="loading && !report" class="shock__loading">
      <NtSkeleton :rows="4" />
    </div>

    <NtEmpty
      v-else-if="!report || !report.items.length"
      state="empty"
      title="暂无持仓冲击暴露"
      hint="当前账户尚无持仓记录，或暂无活跃叙事命中持仓标的。"
    />

    <div v-else class="shock__body">
      <ul v-if="exposedItems.length" class="shock__list">
        <li v-for="item in exposedItems" :key="`${item.book}-${item.symbol}`" class="shock__row">
          <div class="shock__row-top">
            <div class="shock__sym">
              <SymbolName :code="item.symbol" mode="inline" @click="emit('inspect-symbol', item.symbol)" />
              <NtBadge v-if="bookLabel(item.book)" tone="neutral">{{ bookLabel(item.book) }}</NtBadge>
              <NtBadge :tone="polarityMeta(item).tone">{{ polarityMeta(item).label }}</NtBadge>
            </div>

            <div class="shock__val mono">
              <span
                class="shock__score"
                :class="{
                  'is-up': item.netShockScore !== null && item.netShockScore > 0,
                  'is-down': item.netShockScore !== null && item.netShockScore < 0,
                }"
              >
                <template v-if="formatShock(item.netShockScore) !== null">
                  {{ formatShock(item.netShockScore) }}
                </template>
                <NtMissing v-else label="—" />
              </span>
              <span
                v-if="weightedContributionOf(item) !== null"
                class="shock__contrib"
                :class="{
                  'is-up': weightedContributionOf(item)! > 0,
                  'is-down': weightedContributionOf(item)! < 0,
                }"
                :title="`市值权重 ${((mvWeightOf(item) ?? 0) * 100).toFixed(1)}% · 加权冲击贡献 ${formatShock(weightedContributionOf(item))}`"
              >
                贡献 {{ formatShock(weightedContributionOf(item)) }}
              </span>
              <span v-if="item.marketValue !== null" class="shock__mv">
                {{ compactAmount(item.marketValue) }}
              </span>
            </div>
          </div>

          <div class="shock__meter" aria-label="零轴发散事件冲击条">
            <span class="shock__meter-zero" aria-hidden="true" />
            <i
              v-if="item.netShockScore !== null && item.netShockScore < 0"
              class="shock__meter-bar shock__meter-bar--left"
              :style="{ width: `${shockHalfWidthPct(item.netShockScore)}%` }"
            />
            <i
              v-else-if="item.netShockScore !== null && item.netShockScore > 0"
              class="shock__meter-bar shock__meter-bar--right"
              :style="{ width: `${shockHalfWidthPct(item.netShockScore)}%` }"
            />
          </div>

          <div v-if="item.drivers.length || item.riskFlags.length" class="shock__drivers">
            <button
              v-for="(drv, idx) in item.drivers.slice(0, 2)"
              :key="`${item.symbol}-drv-${idx}`"
              type="button"
              class="shock__driver"
              :title="driverTooltip(drv)"
              @click="emit('select-driver', drv)"
            >
              <span class="shock__driver-hop mono">{{ formatHop(drv.hopCount) }}</span>
              <span class="shock__driver-title">{{ drv.eventTitle || drv.targetNodeName }}</span>
              <NtBadge v-if="drv.leakageWarning" tone="danger">泄密</NtBadge>
              <NtBadge v-if="!drv.autoBuyAllowed" tone="warn">禁自动买</NtBadge>
            </button>

            <NtBadge v-for="flag in item.riskFlags.slice(0, 2)" :key="flag" tone="danger">
              {{ flag }}
            </NtBadge>
          </div>

          <div class="shock__acts">
            <button type="button" class="shock__act" @click="emit('inspect-symbol', item.symbol)">K线</button>
            <button type="button" class="shock__act" @click="emit('open-f10', item.symbol)">全景</button>
            <button type="button" class="shock__act shock__act--ai" @click="emit('ask-ai', item)">问智脑</button>
          </div>
        </li>
      </ul>

      <p v-else class="shock__calm">当前持仓未命中高强度活跃叙事冲击。</p>

      <div v-if="unexposedItems.length" class="shock__unexposed">
        <button
          type="button"
          class="shock__fold-btn"
          :aria-expanded="showUnexposed"
          @click="showUnexposed = !showUnexposed"
        >
          <span>
            未暴露持仓 <span class="mono">{{ unexposedItems.length }}</span> 只
          </span>
          <span class="shock__fold-act">{{ showUnexposed ? '收起' : '查看' }}</span>
        </button>

        <div v-if="showUnexposed" class="shock__unexposed-list">
          <button
            v-for="item in unexposedItems"
            :key="`unexp-${item.book}-${item.symbol}`"
            type="button"
            class="shock__chip"
            @click="emit('inspect-symbol', item.symbol)"
          >
            <span class="mono">{{ item.symbol }}</span>
            <span>{{ item.name || '' }}</span>
          </button>
        </div>
      </div>
    </div>
  </section>
</template>

<style scoped>
.shock {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 8px 12px 10px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-bg);
  min-width: 0;
  min-height: 0;
  height: 100%;
  overflow: hidden;
}

.shock__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  min-height: 32px;
  height: var(--nt-card-head-h, 34px);
  max-height: 36px;
  padding-bottom: 6px;
  border-bottom: 1px solid var(--nt-border-0);
  flex-wrap: nowrap;
  flex-shrink: 0;
}

.shock__title-wrap {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  white-space: nowrap;
}

.shock__title {
  margin: 0;
  font-size: var(--nt-fs-panel);
  font-weight: 600;
  line-height: 1.35;
  color: var(--nt-text-1);
  white-space: nowrap;
}

.shock__tools {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex-wrap: nowrap;
  flex-shrink: 0;
}

.shock__summary {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 6px;
  flex-shrink: 0;
}

.shock__stat {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 8px;
  padding: 6px 10px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
}

.shock__stat-k {
  font-family: var(--nt-font-sans);
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.shock__stat-v {
  font-size: var(--nt-fs-panel);
  font-weight: 600;
  color: var(--nt-text-1);
}

.shock__offline-slot {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 6px;
  flex: 1 1 auto;
  min-height: 0;
  padding: 14px 12px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
  text-align: center;
}

.shock__offline-title {
  font-size: var(--nt-fs-body);
  font-weight: 600;
  color: var(--nt-text-2);
}

.shock__offline-meta {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  max-width: 38ch;
}

.shock__loading {
  padding: 8px 0;
}

.shock__body {
  display: flex;
  flex-direction: column;
  gap: 8px;
  flex: 1 1 0;
  min-height: 0;
  overflow-y: auto;
  padding-right: 2px;
}

.shock__list {
  margin: 0;
  padding: 0;
  list-style: none;
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.shock__row {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 8px 12px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
}

.shock__row-top {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}

.shock__sym {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  min-width: 0;
  flex-wrap: wrap;
}

.shock__val {
  display: inline-flex;
  align-items: baseline;
  gap: 8px;
  flex-shrink: 0;
}

.shock__score {
  font-size: var(--nt-fs-panel);
  font-weight: 600;
  color: var(--nt-text-1);
}

.shock__contrib {
  padding: 1px 5px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-bg-2);
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
  white-space: nowrap;
}

.shock__mv {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.is-up {
  color: var(--nt-up);
}

.is-down {
  color: var(--nt-down);
}

.shock__meter {
  position: relative;
  height: 5px;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-bg-2);
  overflow: hidden;
}

.shock__meter-zero {
  position: absolute;
  left: 50%;
  top: 0;
  bottom: 0;
  width: 1px;
  background: var(--nt-border-2);
}

.shock__meter-bar {
  position: absolute;
  top: 0;
  bottom: 0;
  border-radius: var(--nt-radius-pill);
}

.shock__meter-bar--left {
  right: 50%;
  background: var(--nt-down);
}

.shock__meter-bar--right {
  left: 50%;
  background: var(--nt-up);
}

.shock__drivers {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 4px;
}

.shock__driver {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  max-width: 100%;
  padding: 4px 8px;
  border: 1px solid var(--nt-border-0);
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-2);
  font-family: var(--nt-font-sans);
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
  cursor: pointer;
  transition:
    border-color var(--nt-dur-1, 120ms) var(--nt-ease, ease),
    color var(--nt-dur-1, 120ms) var(--nt-ease, ease);
}

.shock__driver:hover {
  border-color: var(--nt-accent-border);
  color: var(--nt-text-0);
}

.shock__driver:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.shock__driver-hop {
  color: var(--nt-accent);
  font-weight: 600;
}

.shock__driver-title {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  max-width: 220px;
}

.shock__acts {
  display: flex;
  justify-content: flex-end;
  gap: 12px;
}

.shock__act {
  padding: 0;
  border: 0;
  background: none;
  color: var(--nt-accent);
  font-family: var(--nt-font-sans);
  font-size: var(--nt-fs-micro);
  cursor: pointer;
}

.shock__act--ai {
  color: var(--nt-ai);
}

.shock__act:hover {
  text-decoration: underline;
}

.shock__act:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
  border-radius: var(--nt-radius-s);
}

.shock__calm {
  margin: 0;
  padding: 12px;
  border-radius: var(--nt-radius-m);
  background: var(--nt-data-inset);
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.shock__unexposed {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.shock__fold-btn {
  display: flex;
  align-items: center;
  justify-content: space-between;
  width: 100%;
  height: 28px;
  padding: 0 8px;
  border: 1px solid var(--nt-border-0);
  border-radius: var(--nt-radius-s);
  background: var(--nt-data-inset);
  color: var(--nt-text-3);
  font-family: var(--nt-font-sans);
  font-size: var(--nt-fs-caption);
  cursor: pointer;
}

.shock__fold-btn:hover {
  color: var(--nt-text-1);
  background: var(--nt-bg-2);
}

.shock__fold-btn:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.shock__fold-act {
  color: var(--nt-accent);
  font-size: var(--nt-fs-micro);
}

.shock__unexposed-list {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}

.shock__chip {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 24px;
  padding: 0 8px;
  border: 1px solid var(--nt-border-0);
  border-radius: var(--nt-radius-s);
  background: var(--nt-data-inset);
  color: var(--nt-text-2);
  font-size: var(--nt-fs-micro);
  cursor: pointer;
}

.shock__chip:hover {
  border-color: var(--nt-accent-border);
  color: var(--nt-text-1);
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}
</style>
