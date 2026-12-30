<script setup lang="ts">
/**
 * 龙虎榜四维席位生态画像表（机构专用 / 顶级游资 / 高频量化席位 / 拉萨散户天团）：
 * - 统一 UnifiedLhbSeatRow 口径（融合 /api/market/lhb/seats 与 /api/market/seat-stats）：
 *   T+1/T+5 胜率、严格 1 日榜 vs 3 日榜口径隔离、盘中强制「T-1 龙虎榜」日期戳、净买额、席位协同标签与标的点击下钻；
 * - 顶部四维生态概览带（可一键点击按维度筛选），量化/拉萨陷阱统一收口至顶栏「预警 N」弹框（杜绝表上重复条）；
 * - 严守「没取到 ≠ 0」与离线瞬时收敛：后端离线时四维概览均显示 `—` 并呈现结构化离线态，零无限骨架屏。
 */
import { computed, ref } from 'vue'
import type { LhbSeatTag } from '@/api/regime'
import SymbolName from '@/display/SymbolName.vue'
import NtBadge from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtEmpty from '@/ui/NtEmpty.vue'
import NtHint from '@/ui/NtHint.vue'
import NtIcon from '@/ui/NtIcon.vue'
import NtMissing from '@/ui/NtMissing.vue'
import NtSegmented, { type SegmentOption } from '@/ui/NtSegmented.vue'
import NtSkeleton from '@/ui/NtSkeleton.vue'
import NtTable, { type NtTableColumn } from '@/ui/NtTable.vue'
import { compactAmount, pnlClass } from '@/utils/format'
import { serverNow } from '@/utils/server-clock'
import { formatDateTime } from '@/utils/time'
import {
  buildSeatQuadrantPoints,
  computeSeatExpectedEdge,
  evaluateSeatSynergy,
  evaluateSeatWarning,
  filterSeatsByScope,
  formatLhbDateStamp,
  formatSeatEdge,
  formatSeatPremium,
  formatSeatWinRate,
  normalizeRatio,
  normalizeSeatTag,
  seatDimensionOf,
  shortSeatName,
  summarizeSeatEcology,
  type LhbScope,
  type LhbSeatStockRef,
  type SeatExpectedEdge,
  type SeatQuadrantPoint,
  type SeatSynergyMeta,
  type UnifiedLhbSeatRow,
} from './lhb-seat-ecology'

const TAG_FILTER_OPTIONS: SegmentOption[] = [
  { value: '', label: '全部' },
  { value: 'institution', label: '机构' },
  { value: 'hot_money', label: '游资' },
  { value: 'quant', label: '量化' },
  { value: 'lasa', label: '拉萨' },
]

const SCOPE_OPTIONS: SegmentOption[] = [
  { value: '1d', label: '1日榜' },
  { value: '3d', label: '3日榜' },
]

interface SeatTableRow extends Record<string, unknown> {
  rowKey: string
  seatName: string
  shortName: string
  seatTag: string
  winRateT1: number | null
  winRateT5: number | null
  avgPremiumT1: number | null
  netBuyAmount: number | null
  expectedEdge: number | null
  edgeMeta: SeatExpectedEdge
  sampleCnt: number | null
  signalLabel: string
  synergy: SeatSynergyMeta | null
  recentSymbols: LhbSeatStockRef[]
  raw: UnifiedLhbSeatRow
}

const seatColumns: NtTableColumn<SeatTableRow>[] = [
  { key: 'shortName', title: '席位 / 四维属性', hideable: false },
  { key: 'winRateT1', title: 'T+1 胜率', align: 'right', width: '64px', mono: true, sortable: true },
  { key: 'winRateT5', title: 'T+5 胜率', align: 'right', width: '64px', mono: true, sortable: true },
  { key: 'avgPremiumT1', title: 'T+1 溢价', align: 'right', width: '68px', mono: true, sortable: true },
  { key: 'netBuyAmount', title: '净买额', align: 'right', width: '66px', mono: true, sortable: true },
  { key: 'expectedEdge', title: '期望边际', align: 'right', width: '74px', mono: true, sortable: true },
  { key: 'sampleCnt', title: '样本', align: 'right', width: '44px', mono: true, sortable: true },
  { key: 'signalLabel', title: '协同 / 信号', align: 'right', width: '96px' },
]

const props = withDefaults(
  defineProps<{
    items: UnifiedLhbSeatRow[]
    activeTag?: LhbSeatTag | ''
    scope?: LhbScope
    tradeDate?: string
    nowMs?: number
    loading?: boolean
    offline?: boolean
    /** 接口报错（非离线）。没有缓存时写「没取到」，不能写成「暂无」。 */
    failed?: boolean
    offlineReason?: string
  }>(),
  {
    activeTag: '',
    scope: '1d',
    tradeDate: '',
    nowMs: undefined,
    loading: false,
    offline: false,
    failed: false,
    offlineReason: '',
  },
)

const emit = defineEmits<{
  (e: 'update:activeTag', tag: LhbSeatTag | ''): void
  (e: 'update:scope', scope: LhbScope): void
  (e: 'inspect-symbol', symbol: string): void
  (e: 'select-seat', seat: UnifiedLhbSeatRow): void
  (e: 'refresh'): void
  (e: 'retry'): void
}>()

const viewMode = ref<'table' | 'quadrant'>('table')
const activeQuadrantKey = ref<string>('')
const localScope = ref<LhbScope>(props.scope)

const activeScope = computed<LhbScope>({
  get: () => localScope.value,
  set: (v) => {
    localScope.value = v
    emit('update:scope', v)
  },
})

const hasCachedData = computed(() => props.items.length > 0)
const isEmptyOffline = computed(() => props.offline && !hasCachedData.value)

const resolvedTradeDate = computed(() => {
  if (props.tradeDate) return props.tradeDate
  const fromItem = props.items.find((it) => it.tradeDate)?.tradeDate
  if (fromItem) return fromItem
  return ''
})
const profileUpdate = computed(() => props.items.map(row => formatDateTime(row.updatedAt)).sort().at(-1) || '')

const dateStamp = computed(() => formatLhbDateStamp(resolvedTradeDate.value, props.nowMs ?? serverNow()))

const scopedItems = computed(() => filterSeatsByScope(props.items, activeScope.value))

const dimensionSummaries = computed(() => summarizeSeatEcology(scopedItems.value, isEmptyOffline.value))

const filteredItems = computed(() => {
  if (!props.activeTag) return scopedItems.value
  return scopedItems.value.filter((it) => normalizeSeatTag(it.seatTag) === props.activeTag)
})

const tableRows = computed<SeatTableRow[]>(() =>
  filteredItems.value.map((seat, idx) => {
    const warn = evaluateSeatWarning(seat)
    const synergy = evaluateSeatSynergy(seat, scopedItems.value)
    const edgeMeta = computeSeatExpectedEdge(seat)
    return {
      rowKey: `${seat.seatName}-${idx}`,
      seatName: seat.seatName,
      shortName: shortSeatName(seat.seatName),
      seatTag: seat.seatTag,
      winRateT1: seat.winRateT1,
      winRateT5: seat.winRateT5 ?? null,
      avgPremiumT1: seat.avgPremiumT1,
      netBuyAmount: seat.netBuyAmount ?? null,
      expectedEdge: edgeMeta.shrunkEdge,
      edgeMeta,
      sampleCnt: seat.sampleCnt,
      signalLabel: warn?.label ?? synergy?.label ?? '',
      synergy,
      recentSymbols: seat.recentSymbols ?? [],
      raw: seat,
    }
  }),
)

const quadrantPoints = computed<SeatQuadrantPoint[]>(() => buildSeatQuadrantPoints(filteredItems.value))

const quadrantScale = computed(() => {
  const maxAbsPrem = Math.max(
    4,
    ...quadrantPoints.value.map((p) => Math.abs(p.avgPremiumPct) * 1.2),
  )
  const maxSample = Math.max(
    10,
    ...quadrantPoints.value.map((p) => (p.sampleCnt !== null && Number.isFinite(p.sampleCnt) ? p.sampleCnt : 0)),
  )
  return { maxAbsPrem, maxSample }
})

const QUAD_W = 360
const QUAD_H = 152
const QUAD_PAD_X = 28
const QUAD_PAD_Y = 16

function quadX(winRatePct: number): number {
  const clamped = Math.max(0, Math.min(100, winRatePct))
  return QUAD_PAD_X + (clamped / 100) * (QUAD_W - QUAD_PAD_X * 2)
}

function quadY(avgPremiumPct: number): number {
  const maxP = quadrantScale.value.maxAbsPrem
  const ratio = Math.max(-1, Math.min(1, avgPremiumPct / maxP))
  return QUAD_H / 2 - ratio * (QUAD_H / 2 - QUAD_PAD_Y)
}

function quadRadius(sampleCnt: number | null): number {
  if (sampleCnt === null || !Number.isFinite(sampleCnt) || sampleCnt <= 0) return 4.5
  const norm = Math.sqrt(sampleCnt / quadrantScale.value.maxSample)
  return Number((4 + norm * 7).toFixed(1))
}

const activeQuadrantPoint = computed<SeatQuadrantPoint | null>(() => {
  if (!quadrantPoints.value.length) return null
  return quadrantPoints.value.find((p) => p.rowKey === activeQuadrantKey.value) ?? quadrantPoints.value[0] ?? null
})

function edgeTooltip(meta: SeatExpectedEdge): string {
  const raw = formatSeatEdge(meta.rawEdge) ?? '—'
  const shrunk = formatSeatEdge(meta.shrunkEdge) ?? '—'
  if (meta.shrinkageWeight !== null) {
    return `E[R_T+1] 原始 ${raw} · EB收缩 ${shrunk} (置信权重 ${(meta.shrinkageWeight * 100).toFixed(0)}%)`
  }
  return `E[R_T+1] = 胜率 × 溢价 = ${raw}`
}

function onTagSelect(val: string | number) {
  const norm = normalizeSeatTag(String(val))
  emit('update:activeTag', norm)
}

function toggleDimensionCard(tag: LhbSeatTag) {
  emit('update:activeTag', props.activeTag === tag ? '' : tag)
}

function winRateClass(val: number | null): string {
  const ratio = normalizeRatio(val)
  if (ratio === null) return ''
  if (ratio >= 0.55) return 'is-up'
  if (ratio < 0.45) return 'is-down'
  return ''
}
</script>

<template>
  <section class="lhb-card" aria-label="龙虎榜四维席位生态画像表">
    <header class="lhb-card__head nt-card-head">
      <div class="lhb-card__title-wrap">
        <h2 class="lhb-card__title">龙虎榜四维席位生态</h2>
        <NtHint
          :text="`累计画像按样本数取前 120 个席位，不代表当日上榜数。画像最近更新 ${profileUpdate || '—'}。T+5 来自交易日统计快照，按席位匹配。未标明榜期的画像归入 1 日榜。`"
        />
        <NtBadge
          v-if="resolvedTradeDate"
          :tone="dateStamp.isTMinusOne ? 'warn' : 'neutral'"
          class="lhb-date-stamp mono"
          :title="dateStamp.tooltip"
        >
          {{ dateStamp.text }}
        </NtBadge>
        <NtBadge v-if="offline && hasCachedData" tone="warn" dot>离线缓存</NtBadge>
        <NtBadge v-else-if="offline" tone="warn" dot>离线</NtBadge>
      </div>

      <div class="lhb-card__tools">
        <NtSegmented
          :model-value="activeScope"
          :options="SCOPE_OPTIONS"
          size="sm"
          @update:model-value="activeScope = $event === '3d' ? '3d' : '1d'"
        />
        <button
          type="button"
          class="lhb-view-toggle"
          :aria-pressed="viewMode === 'quadrant'"
          :title="viewMode === 'table' ? '切换至四象限席位生态散点视图' : '切换至席位明细表'"
          @click="viewMode = viewMode === 'table' ? 'quadrant' : 'table'"
        >
          {{ viewMode === 'table' ? '四象限' : '明细表' }}
        </button>
        <NtButton
          size="sm"
          variant="quiet"
          aria-label="刷新席位生态"
          title="刷新席位生态"
          :loading="loading && !offline"
          @click="emit('refresh')"
        >
          <NtIcon name="refresh" :size="14" />
        </NtButton>
      </div>
    </header>

    <div class="lhb-card__subbar nt-card-subbar">
      <NtSegmented
        :model-value="activeTag"
        :options="TAG_FILTER_OPTIONS"
        size="sm"
        @update:model-value="onTagSelect"
      />
      <span class="lhb-scope-note mono">累计画像</span>
      <span v-if="items.length" class="lhb-card__cnt mono">{{ filteredItems.length }}</span>
    </div>

    <!-- 四维席位生态概览带（严格没取到 != 0：离线或无样本显示 —） -->
    <div class="lhb-dims" role="list" aria-label="四维席位生态概览">
      <button
        v-for="dim in dimensionSummaries"
        :key="dim.meta.tag"
        type="button"
        role="listitem"
        class="lhb-dim"
        :class="{
          'is-active': activeTag === dim.meta.tag,
          'is-trap': dim.meta.isTrapDimension && dim.seatCount !== null && dim.seatCount > 0,
        }"
        @click="toggleDimensionCard(dim.meta.tag)"
      >
        <div class="lhb-dim__top">
          <span class="lhb-dim__name">{{ dim.meta.label }}</span>
          <NtBadge :tone="dim.meta.tone" class="mono">
            <template v-if="dim.seatCount !== null">{{ dim.seatCount }}</template>
            <template v-else>—</template>
          </NtBadge>
        </div>
        <div class="lhb-dim__vals mono">
          <span class="lhb-dim__metric" title="T+1 胜率">
            <span class="lhb-dim__k">胜</span>
            <strong :class="winRateClass(dim.avgWinRateT1)">
              <template v-if="formatSeatWinRate(dim.avgWinRateT1) !== null">
                {{ formatSeatWinRate(dim.avgWinRateT1) }}
              </template>
              <NtMissing v-else label="—" />
            </strong>
          </span>
          <span class="lhb-dim__metric" title="T+1 平均溢价">
            <span class="lhb-dim__k">溢</span>
            <strong :class="pnlClass(dim.avgPremiumT1)">
              <template v-if="formatSeatPremium(dim.avgPremiumT1) !== null">
                {{ formatSeatPremium(dim.avgPremiumT1) }}
              </template>
              <NtMissing v-else label="—" />
            </strong>
          </span>
        </div>
      </button>
    </div>

    <!-- 离线态立即收敛（仅在无缓存数据时显示细线空位；有缓存时保留缓存 + 头部离线缓存徽标） -->
    <div v-if="isEmptyOffline" class="lhb-card__offline-slot" role="status">
      <span class="lhb-card__offline-title">暂无数据 · 离线</span>
      <span class="lhb-card__offline-meta">{{ offlineReason || '后端服务离线，龙虎榜席位画像暂不可达 · T+1 胜率 —' }}</span>
    </div>

    <div v-else-if="loading && !items.length" class="lhb-card__loading">
      <NtSkeleton :rows="4" />
    </div>

    <NtEmpty
      v-else-if="failed && !items.length"
      state="missing"
      title="龙虎榜席位没取到"
      hint="接口返回错误，不代表今天没有上榜席位。"
      action="重试"
      @action="emit('refresh')"
    />

    <NtEmpty
      v-else-if="!tableRows.length"
      state="empty"
      :title="activeScope === '3d' ? '当前 3 日龙虎榜口径暂无席位记录' : items.length ? '当前席位维度暂无上榜记录' : '暂无龙虎榜四维席位画像'"
      :hint="activeScope === '3d' ? '1日榜与3日榜严格隔离，可切回「1日榜」查看常规日榜席位。' : items.length ? '切换上方「全部」查看其余三类资金席位。' : '盘后龙虎榜入库后将自动更新机构、游资、量化与拉萨席位画像。'"
    />

    <!-- 4-Quadrant Seat Ecology Scatter View -->
    <div v-else-if="viewMode === 'quadrant'" class="lhb-quad" aria-label="席位生态四象限视图">
      <div v-if="!quadrantPoints.length" class="lhb-card__offline-slot">
        <span class="lhb-card__offline-title">当前维度暂无完整胜率与溢价坐标</span>
      </div>
      <template v-else>
        <svg class="lhb-quad__svg" :viewBox="`0 0 ${QUAD_W} ${QUAD_H}`" role="img" aria-label="T+1胜率与溢价四象限散点图">
          <!-- Crosshair axes: x = 50% winRate, y = 0% avgPremium -->
          <line class="lhb-quad__axis" :x1="quadX(50)" :y1="QUAD_PAD_Y" :x2="quadX(50)" :y2="QUAD_H - QUAD_PAD_Y" />
          <line class="lhb-quad__axis" :x1="QUAD_PAD_X" :y1="QUAD_H / 2" :x2="QUAD_W - QUAD_PAD_X" :y2="QUAD_H / 2" />

          <text class="lhb-quad__lbl lhb-quad__lbl--up" :x="QUAD_W - QUAD_PAD_X" :y="QUAD_PAD_Y + 9" text-anchor="end">高胜正溢</text>
          <text class="lhb-quad__lbl lhb-quad__lbl--warn" :x="QUAD_PAD_X + 2" :y="QUAD_PAD_Y + 9" text-anchor="start">高波博弈</text>
          <text class="lhb-quad__lbl lhb-quad__lbl--accent" :x="QUAD_W - QUAD_PAD_X" :y="QUAD_H - QUAD_PAD_Y - 3" text-anchor="end">脉冲兑现</text>
          <text class="lhb-quad__lbl lhb-quad__lbl--danger" :x="QUAD_PAD_X + 2" :y="QUAD_H - QUAD_PAD_Y - 3" text-anchor="start">核按钮区</text>

          <g v-for="pt in quadrantPoints" :key="pt.rowKey">
            <circle
              class="lhb-quad__dot"
              :class="[
                `lhb-quad__dot--${pt.quadrant}`,
                { 'is-active': activeQuadrantPoint?.rowKey === pt.rowKey },
              ]"
              :cx="quadX(pt.winRatePct)"
              :cy="quadY(pt.avgPremiumPct)"
              :r="quadRadius(pt.sampleCnt)"
              tabindex="0"
              @mouseenter="activeQuadrantKey = pt.rowKey"
              @click="activeQuadrantKey = pt.rowKey"
              @focus="activeQuadrantKey = pt.rowKey"
            >
              <title>{{ pt.seatName }} · 胜率 {{ pt.winRatePct.toFixed(0) }}% · 溢价 {{ formatSeatPremium(pt.avgPremiumPct / 100) }}</title>
            </circle>
          </g>
        </svg>

        <div v-if="activeQuadrantPoint" class="lhb-quad__readout mono">
          <span class="lhb-quad__name" :title="activeQuadrantPoint.seatName">{{ activeQuadrantPoint.shortName }}</span>
          <span>胜 {{ activeQuadrantPoint.winRatePct.toFixed(0) }}%</span>
          <span :class="pnlClass(activeQuadrantPoint.avgPremiumPct)">
            溢 {{ formatSeatPremium(activeQuadrantPoint.avgPremiumPct / 100) ?? '—' }}
          </span>
          <span :class="pnlClass(activeQuadrantPoint.edge.shrunkEdge)">
            E[R] {{ formatSeatEdge(activeQuadrantPoint.edge.shrunkEdge) ?? '—' }}
          </span>
          <span>N={{ activeQuadrantPoint.sampleCnt ?? '—' }}</span>
        </div>
      </template>
    </div>

    <div v-else class="lhb-card__table-wrap">
      <NtTable
        :columns="seatColumns"
        :rows="tableRows"
        row-key="rowKey"
        table-id="intel-hub-lhb-seats"
        dense
        empty="暂无席位数据"
      >
        <template #cell-shortName="{ row }">
          <div class="seat-name-cell" :title="row.seatName">
            <NtBadge :tone="seatDimensionOf(row.seatTag).tone" class="seat-tag-pill">
              {{ seatDimensionOf(row.seatTag).shortLabel }}
            </NtBadge>
            <button type="button" class="seat-name-btn" @click="emit('select-seat', row.raw)">
              <span class="seat-name-text">{{ row.shortName }}</span>
            </button>
            <span v-if="row.recentSymbols.length" class="seat-syms">
              <button
                v-for="symRef in row.recentSymbols.slice(0, 2)"
                :key="symRef.symbol"
                type="button"
                class="seat-sym-chip"
                :title="`下钻查看 ${symRef.symbol}`"
                @click.stop="emit('inspect-symbol', symRef.symbol)"
              >
                <SymbolName :code="symRef.symbol" :name="symRef.name" mode="compact" :clickable="false" />
              </button>
            </span>
          </div>
        </template>

        <template #cell-winRateT1="{ value }">
          <span v-if="formatSeatWinRate(value as number | null) !== null" class="mono" :class="winRateClass(value as number | null)">
            {{ formatSeatWinRate(value as number | null) }}
          </span>
          <NtMissing v-else label="—" reason="样本不足或未返回" />
        </template>

        <template #cell-winRateT5="{ value }">
          <span v-if="formatSeatWinRate(value as number | null) !== null" class="mono" :class="winRateClass(value as number | null)">
            {{ formatSeatWinRate(value as number | null) }}
          </span>
          <NtMissing v-else label="—" reason="T+5 样本未返回" />
        </template>

        <template #cell-avgPremiumT1="{ value }">
          <span v-if="formatSeatPremium(value as number | null) !== null" class="mono" :class="pnlClass(value)">
            {{ formatSeatPremium(value as number | null) }}
          </span>
          <NtMissing v-else label="—" reason="样本不足或未返回" />
        </template>

        <template #cell-netBuyAmount="{ value }">
          <span
            v-if="typeof value === 'number' && Number.isFinite(value)"
            class="mono"
            :class="pnlClass(value)"
          >
            {{ value > 0 ? '+' : '' }}{{ compactAmount(value) }}
          </span>
          <NtMissing v-else label="—" reason="净买额未返回" />
        </template>

        <template #cell-expectedEdge="{ row }">
          <span
            v-if="formatSeatEdge(row.expectedEdge) !== null"
            class="lhb-edge mono"
            :class="pnlClass(row.expectedEdge)"
            :title="edgeTooltip(row.edgeMeta)"
          >
            <span>{{ formatSeatEdge(row.expectedEdge) }}</span>
            <span v-if="row.edgeMeta.smallSample" class="lhb-eb-tag" title="小样本经验贝叶斯收缩">EB</span>
          </span>
          <NtMissing v-else label="—" reason="胜率或溢价缺失" />
        </template>

        <template #cell-sampleCnt="{ value }">
          <span v-if="typeof value === 'number' && Number.isFinite(value)" class="mono lhb-sample">
            {{ value }}<span v-if="value < 10" class="lhb-sample-warn" title="小样本 (<10)">*</span>
          </span>
          <NtMissing v-else label="—" />
        </template>

        <template #cell-signalLabel="{ row }">
          <span class="seat-signal-cell">
            <NtBadge
              v-if="evaluateSeatWarning(row.raw)"
              :tone="evaluateSeatWarning(row.raw)!.tone"
              :title="evaluateSeatWarning(row.raw)!.reason"
            >
              {{ evaluateSeatWarning(row.raw)!.label }}
            </NtBadge>
            <NtBadge
              v-if="row.synergy"
              :tone="row.synergy.tone"
              :title="row.synergy.reason"
            >
              {{ row.synergy.label }}
            </NtBadge>
            <NtMissing v-if="!evaluateSeatWarning(row.raw) && !row.synergy" label="—" />
          </span>
        </template>
      </NtTable>
    </div>
  </section>
</template>

<style scoped>
.lhb-card {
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

.lhb-card__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  min-height: 32px;
  height: var(--nt-card-head-h, 34px);
  max-height: 34px;
  padding: 0 0 6px;
  background: transparent;
  border-bottom: 1px solid var(--nt-border-0);
  flex-wrap: nowrap;
  flex-shrink: 0;
}

.lhb-card__subbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  min-height: 28px;
  height: 28px;
  flex-wrap: nowrap;
  flex-shrink: 0;
}

.lhb-scope-note {
  margin-left: auto;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.lhb-date-stamp {
  flex-shrink: 0;
}

.lhb-card__title-wrap {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
  white-space: nowrap;
}

.lhb-card__title {
  margin: 0;
  font-size: var(--nt-fs-panel);
  font-weight: 600;
  line-height: 1.3;
  color: var(--nt-text-1);
  white-space: nowrap;
}

.lhb-card__cnt {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-width: 18px;
  height: 18px;
  padding: 0 6px;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-bg-2);
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
}

.lhb-card__tools {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  flex-wrap: nowrap;
  flex-shrink: 0;
}

.lhb-view-toggle {
  height: 24px;
  padding: 0 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-inset);
  color: var(--nt-text-2);
  font-family: var(--nt-font-sans);
  font-size: var(--nt-fs-micro);
  font-weight: 500;
  white-space: nowrap;
  cursor: pointer;
}

.lhb-view-toggle:hover {
  border-color: var(--nt-accent-border);
  color: var(--nt-accent);
}

.lhb-view-toggle[aria-pressed='true'] {
  border-color: var(--nt-accent-border);
  background: var(--nt-accent-soft);
  color: var(--nt-accent);
}

.lhb-view-toggle:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.lhb-dims {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 6px;
  flex-shrink: 0;
}

.lhb-dim {
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: 6px 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
  text-align: left;
  cursor: pointer;
  min-width: 0;
  transition:
    border-color var(--nt-dur-1, 120ms) var(--nt-ease, ease),
    background-color var(--nt-dur-1, 120ms) var(--nt-ease, ease);
}

.lhb-dim:hover {
  background: var(--nt-bg-2);
  border-color: var(--nt-border-2);
}

.lhb-dim.is-active {
  background: var(--nt-bg-3);
  border-color: var(--nt-accent-border);
}

.lhb-dim.is-trap {
  border-color: color-mix(in srgb, var(--nt-warn) 35%, var(--nt-border-0));
}

.lhb-dim:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.lhb-dim__top {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 4px;
  min-width: 0;
}

.lhb-dim__name {
  font-size: var(--nt-fs-micro);
  font-weight: 500;
  color: var(--nt-text-2);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.lhb-dim__vals {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 4px;
  font-size: var(--nt-fs-micro);
}

.lhb-dim__metric {
  display: inline-flex;
  align-items: baseline;
  gap: 2px;
  min-width: 0;
}

.lhb-dim__k {
  font-family: var(--nt-font-sans);
  color: var(--nt-text-3);
}

.lhb-dim__metric strong {
  font-weight: 600;
  color: var(--nt-text-1);
}

.lhb-traps {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  flex-shrink: 0;
}

.lhb-card__offline-slot {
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

.lhb-card__offline-title {
  font-size: var(--nt-fs-body);
  font-weight: 600;
  color: var(--nt-text-2);
}

.lhb-card__offline-meta {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  max-width: 40ch;
}

.lhb-card__loading {
  padding: 6px 0;
}

.lhb-card__table-wrap {
  flex: 1 1 0;
  min-height: 0;
  overflow-y: auto;
}

.lhb-quad {
  display: flex;
  flex-direction: column;
  gap: 6px;
  flex: 1 1 0;
  min-height: 0;
}

.lhb-quad__svg {
  width: 100%;
  flex: 1 1 0;
  min-height: 0;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
}

.lhb-quad__axis {
  stroke: var(--nt-border-2);
  stroke-width: 1;
}

.lhb-quad__lbl {
  font-size: var(--nt-fs-micro);
  font-family: var(--nt-font-sans);
  fill: var(--nt-text-3);
}

.lhb-quad__lbl--up {
  fill: var(--nt-up);
}

.lhb-quad__lbl--warn {
  fill: var(--nt-warn);
}

.lhb-quad__lbl--accent {
  fill: var(--nt-accent);
}

.lhb-quad__lbl--danger {
  fill: var(--nt-danger);
}

.lhb-quad__dot {
  cursor: pointer;
  fill-opacity: 0.72;
  stroke-width: 1.4;
}

.lhb-quad__dot--alpha {
  fill: var(--nt-up);
  stroke: var(--nt-up);
}

.lhb-quad__dot--speculative {
  fill: var(--nt-warn);
  stroke: var(--nt-warn);
}

.lhb-quad__dot--defensive {
  fill: var(--nt-accent);
  stroke: var(--nt-accent);
}

.lhb-quad__dot--trap {
  fill: var(--nt-danger);
  stroke: var(--nt-danger);
}

.lhb-quad__dot.is-active {
  fill-opacity: 1;
  stroke: var(--nt-text-0);
  stroke-width: 2;
}

.lhb-quad__readout {
  display: flex;
  align-items: center;
  gap: 8px;
  height: 24px;
  padding: 0 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
  flex-shrink: 0;
  min-width: 0;
}

.lhb-quad__name {
  flex: 1 1 auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--nt-text-1);
  font-family: var(--nt-font-sans);
  font-weight: 500;
}

.lhb-edge {
  display: inline-flex;
  align-items: center;
  justify-content: flex-end;
  gap: 3px;
}

.lhb-eb-tag {
  display: inline-flex;
  align-items: center;
  height: 14px;
  padding: 0 3px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-warn);
  background: var(--nt-bg-2);
  color: var(--nt-warn);
  font-size: var(--nt-fs-micro);
  line-height: 1;
}

.seat-name-cell {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
  max-width: 100%;
}

.seat-tag-pill {
  flex-shrink: 0;
}

.seat-name-btn {
  display: inline-flex;
  align-items: center;
  min-width: 0;
  padding: 0;
  border: 0;
  background: none;
  color: var(--nt-text-1);
  font: inherit;
  cursor: pointer;
}

.seat-name-btn:hover .seat-name-text {
  color: var(--nt-accent);
  text-decoration: underline;
}

.seat-name-text {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--nt-text-1);
}

.seat-syms {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  flex-shrink: 0;
}

.seat-sym-chip {
  height: 18px;
  padding: 0 5px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-bg-2);
  color: var(--nt-accent);
  font-family: var(--nt-font-sans);
  font-size: var(--nt-fs-micro);
  cursor: pointer;
}

.seat-sym-chip:hover {
  border-color: var(--nt-accent-border);
  background: var(--nt-accent-soft);
}

.seat-signal-cell {
  display: inline-flex;
  align-items: center;
  justify-content: flex-end;
  gap: 4px;
  flex-wrap: nowrap;
}

.lhb-sample {
  color: var(--nt-text-2);
}

.lhb-sample-warn {
  color: var(--nt-warn);
  margin-left: 1px;
}

.is-up,
.up {
  color: var(--nt-up);
}

.is-down,
.down {
  color: var(--nt-down);
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}
</style>
