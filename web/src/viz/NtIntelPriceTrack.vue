<script setup lang="ts">
/**
 * 事件-价格共振追踪轴（V2 创新件）：
 * 将个股真实行情序列（Bar[]）与多源情报条目（IntelItem[]）叠绘在同一时间坐标系上，
 * 点击情报锚点即可查看事件发出时刻与后续价格走势的量化对照。
 * 纯视觉组件（禁引 store/router，没取到 ≠ 0）。
 */
import { computed, ref, watch } from 'vue'
import type { IntelItem } from '@/api/intel'
import type { Bar } from '@/api/market'
import { clock, intelKindLabel, price } from '@/utils/format'

const props = defineProps<{
  symbol: string
  bars: Bar[]
  intel: IntelItem[]
  loading?: boolean
}>()

const W = 700
const H = 220
const PAD_L = 74
const PAD_R = 22
const PAD_T = 30
const PAD_B = 28
const PLOT_W = W - PAD_L - PAD_R
const PLOT_H = H - PAD_T - PAD_B

interface MappedAnchor {
  index: number
  tag: string
  barIdx: number
  item: IntelItem
  eventPrice: number
  latestDeltaPct: number | null
  nextBarDeltaPct: number | null
}

type ValidBar = Omit<Bar, 'close'> & { close: number }

const sortedBars = computed<ValidBar[]>(() =>
  [...props.bars]
    .filter((b): b is ValidBar => b.close != null && Number.isFinite(b.close) && b.close > 0)
    .sort((a, b) => Date.parse(a.time) - Date.parse(b.time))
    .slice(-40),
)

const priceBounds = computed(() => {
  if (!sortedBars.value.length) return null
  const closes = sortedBars.value.map((b) => b.close)
  const min = Math.min(...closes)
  const max = Math.max(...closes)
  const span = Math.max(max - min, min * 0.01)
  return { min: min - span * 0.12, max: max + span * 0.14 }
})

function xAt(idx: number): number {
  const n = sortedBars.value.length
  if (n <= 1) return PAD_L + PLOT_W / 2
  return PAD_L + (idx / (n - 1)) * PLOT_W
}

function yAt(val: number): number {
  if (!priceBounds.value) return PAD_T + PLOT_H / 2
  const span = priceBounds.value.max - priceBounds.value.min
  if (span <= 0) return PAD_T + PLOT_H / 2
  return PAD_T + (1 - (val - priceBounds.value.min) / span) * PLOT_H
}

const linePath = computed(() => {
  if (!sortedBars.value.length) return ''
  return sortedBars.value.map((b, i) => `${i === 0 ? 'M' : 'L'} ${xAt(i).toFixed(1)} ${yAt(b.close).toFixed(1)}`).join(' ')
})

const areaPath = computed(() => {
  if (!sortedBars.value.length || !linePath.value) return ''
  const lastX = xAt(sortedBars.value.length - 1).toFixed(1)
  const firstX = xAt(0).toFixed(1)
  const bottomY = (H - PAD_B).toFixed(1)
  return `${linePath.value} L ${lastX} ${bottomY} L ${firstX} ${bottomY} Z`
})

const isUp = computed(() => {
  const list = sortedBars.value
  if (list.length < 2) return true
  return list[list.length - 1].close >= list[0].close
})

/** 把最多 8 条高优情报按时间戳锚定到最近的 bar 节点上。 */
const anchors = computed<MappedAnchor[]>(() => {
  const list = sortedBars.value
  if (!list.length || !props.intel.length) return []
  const barTimes = list.map((b) => Date.parse(b.time))
  const latest = list[list.length - 1].close
  const picked = [...props.intel]
    .sort((a, b) => (b.importance ?? 0) - (a.importance ?? 0) || Date.parse(b.time) - Date.parse(a.time))
    .slice(0, 8)
    .sort((a, b) => Date.parse(a.time) - Date.parse(b.time))

  return picked.map((item, idx) => {
    const t = Date.parse(item.time)
    let best = list.length - 1
    if (Number.isFinite(t)) {
      let minDiff = Infinity
      barTimes.forEach((bt, bi) => {
        if (!Number.isFinite(bt)) return
        const diff = Math.abs(bt - t)
        if (diff < minDiff) {
          minDiff = diff
          best = bi
        }
      })
    } else {
      best = Math.min(list.length - 1, Math.round((idx / Math.max(1, picked.length - 1)) * (list.length - 1)))
    }
    const evClose = list[best].close
    const nextClose = best + 1 < list.length ? list[best + 1].close : null
    return {
      index: idx,
      tag: `E${idx + 1}`,
      barIdx: best,
      item,
      eventPrice: evClose,
      latestDeltaPct: evClose > 0 ? ((latest - evClose) / evClose) * 100 : null,
      nextBarDeltaPct: evClose > 0 && nextClose != null ? ((nextClose - evClose) / evClose) * 100 : null,
    }
  })
})

const selectedAnchorIdx = ref(0)
// 只移动标签，价格点与事件收益始终按真实 bar 定位。右侧预留后续所有标签的宽度。
const labelX = computed(() => {
  const step = 40
  let prev = PAD_L - step
  return anchors.value.map((a, i, all) => {
    const right = W - PAD_R - (all.length - i - 1) * step
    prev = Math.min(right, Math.max(prev + step, xAt(a.barIdx)))
    return prev
  })
})
const points = computed(() => [...new Map(anchors.value.map(a => [a.barIdx, a])).values()])
watch(() => props.symbol, () => { selectedAnchorIdx.value = 0 })
watch(anchors, (next) => {
  if (selectedAnchorIdx.value >= next.length) selectedAnchorIdx.value = 0
})

const selectedAnchor = computed(() => anchors.value[selectedAnchorIdx.value] ?? null)

function shortTime(raw: string): string {
  if (!raw) return ''
  if (/^\d{4}-\d{2}-\d{2}$/.test(raw)) return raw.slice(5)
  const c = clock(raw)
  return c === '—' ? raw.slice(5, 10) : c.slice(0, 5)
}

function fmtDelta(v: number | null): string {
  if (v == null) return '—'
  return `${v > 0 ? '+' : ''}${v.toFixed(2)}%`
}
</script>

<template>
  <div class="track-wrap">
    <div v-if="!sortedBars.length" class="track-empty">
      <p class="track-empty__title">{{ loading ? '正在加载行情与情报时间轴…' : '暂无该证券 K 线序列' }}</p>
      <p class="track-empty__sub">选择或输入证券代码并确保行情源入库后，情报节点将自动叠入价格走势轴。</p>
    </div>

    <template v-else>
      <div class="svg-box">
        <svg :viewBox="`0 0 ${W} ${H}`" class="track-svg" role="group" :aria-label="`${symbol} 事件价格共振追踪轴`">
          <!-- Baseline -->
          <line
            :x1="PAD_L"
            :y1="yAt(sortedBars[0].close)"
            :x2="W - PAD_R"
            :y2="yAt(sortedBars[0].close)"
            class="base-line"
          />
          <text :x="PAD_L - 6" :y="yAt(sortedBars[0].close) + 4" text-anchor="end" class="tick mono">
            {{ price(sortedBars[0].close) }}
          </text>

          <!-- X Labels -->
          <template v-for="(b, i) in sortedBars" :key="b.time + i">
            <text
              v-if="i === 0 || i === sortedBars.length - 1 || i === Math.floor(sortedBars.length / 2)"
              :x="xAt(i)"
              :y="H - 7"
              text-anchor="middle"
              class="tick mono"
            >
              {{ shortTime(b.time) }}
            </text>
          </template>

          <path :d="areaPath" class="curve-area" :class="isUp ? 'up' : 'down'" />
          <path :d="linePath" class="curve-line" :class="isUp ? 'up' : 'down'" />

          <!-- Intel Anchors -->
          <g aria-hidden="true" pointer-events="none">
            <g v-for="a in points" :key="a.barIdx" :class="{ selected: a.barIdx === selectedAnchor?.barIdx }">
              <line :x1="xAt(a.barIdx)" :y1="PAD_T" :x2="xAt(a.barIdx)" :y2="H - PAD_B" class="anchor__stem" />
              <circle :cx="xAt(a.barIdx)" :cy="yAt(a.eventPrice)" :r="a.barIdx === selectedAnchor?.barIdx ? 6.5 : 4.8" class="anchor__dot" />
            </g>
            <line
v-if="selectedAnchor" :x1="labelX[selectedAnchorIdx]" :y1="PAD_T"
              :x2="xAt(selectedAnchor.barIdx)" :y2="yAt(selectedAnchor.eventPrice)" class="anchor__leader" />
          </g>
          <g
            v-for="a in anchors"
            :key="a.tag"
            class="anchor"
            :class="{ selected: a.index === selectedAnchorIdx, high: (a.item.importance ?? 0) >= 4 }"
            tabindex="0"
            role="button"
            :aria-pressed="a.index === selectedAnchorIdx"
            :aria-label="`${a.tag} ${a.item.title}`"
            @click="selectedAnchorIdx = a.index"
            @keydown.enter.prevent="selectedAnchorIdx = a.index"
            @keydown.space.prevent="selectedAnchorIdx = a.index"
          >
            <rect :x="labelX[a.index] - 16" :y="PAD_T - 20" width="32" height="19" rx="9.5" class="anchor__pill" />
            <text :x="labelX[a.index]" :y="PAD_T - 6" text-anchor="middle" class="anchor__lbl mono">{{ a.tag }}</text>
          </g>
        </svg>
      </div>

      <div v-if="selectedAnchor" class="anchor-card" aria-live="polite">
        <div class="anchor-card__main">
          <div class="anchor-card__head">
            <span class="tag mono">{{ selectedAnchor.tag }}</span>
            <span class="kind">{{ intelKindLabel(selectedAnchor.item.kind) }}</span>
            <span class="meta mono">{{ selectedAnchor.item.source || '未知来源' }} · {{ selectedAnchor.item.time || '—' }}</span>
          </div>
          <p class="anchor-card__title">{{ selectedAnchor.item.title }}</p>
        </div>

        <div class="anchor-card__stat">
          <span class="lbl">事件后下一周期</span>
          <strong class="mono" :class="(selectedAnchor.nextBarDeltaPct ?? 0) >= 0 ? 'up' : 'down'">
            {{ fmtDelta(selectedAnchor.nextBarDeltaPct) }}
          </strong>
        </div>

        <div class="anchor-card__stat">
          <span class="lbl">事件至今累计</span>
          <strong class="mono" :class="(selectedAnchor.latestDeltaPct ?? 0) >= 0 ? 'up' : 'down'">
            {{ fmtDelta(selectedAnchor.latestDeltaPct) }}
          </strong>
        </div>
      </div>
      <p v-else class="track-note">该证券当前区间暂无可叠加的情报节点。</p>
    </template>
  </div>
</template>

<style scoped>
.track-wrap {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

/* 曜石 B4：图直接放在舱面里，不再套卡片；限制最大高度，宽屏下坐标字不会被放大 */
.svg-box {
  width: 100%;
  overflow-x: auto;
}

.track-svg {
  display: block;
  width: 100%;
  min-width: 460px;
  height: auto;
  max-height: 320px;
  user-select: none;
}

.track-empty {
  padding: 32px 16px;
  text-align: center;
  border-radius: var(--nt-radius-m);
  background: var(--nt-bg-0);
}

.track-empty__title {
  margin: 0;
  font-size: var(--nt-fs-panel);
  color: var(--nt-text-2);
}

.track-empty__sub,
.track-note {
  margin: 4px 0 0;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.base-line {
  stroke: var(--nt-border-2);
  stroke-dasharray: 4 4;
}

.tick {
  fill: var(--nt-text-3);
  font-size: var(--nt-fs-caption);
}

.curve-line {
  fill: none;
  stroke-width: 2;
}

.curve-line.up {
  stroke: var(--nt-up);
}

.curve-line.down {
  stroke: var(--nt-down);
}

.curve-area.up {
  fill: color-mix(in srgb, var(--nt-up) 10%, transparent);
}

.curve-area.down {
  fill: color-mix(in srgb, var(--nt-down) 10%, transparent);
}

.anchor {
  cursor: pointer;
  outline: none;
}

.anchor:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 4px;
}

.anchor:focus-visible .anchor__pill {
  stroke: var(--nt-accent);
  stroke-width: 2.2;
}

.anchor__leader {
  stroke: var(--nt-accent);
  stroke-width: 1.5;
}

.anchor__stem {
  stroke: var(--nt-accent);
  stroke-dasharray: 3 3;
  stroke-opacity: 0.45;
}

.selected .anchor__stem {
  stroke-opacity: 0.95;
}

.anchor__dot {
  fill: var(--nt-accent);
  stroke: var(--nt-bg-0);
  stroke-width: 2;
}

.anchor:hover .anchor__pill {
  stroke-width: 2;
}

.anchor__pill {
  fill: var(--nt-bg-2);
  stroke: var(--nt-accent);
  stroke-width: 1.2;
}

.anchor.high .anchor__pill {
  stroke: var(--nt-ai);
}

.anchor.selected .anchor__pill {
  fill: var(--nt-accent);
}

.anchor.selected.high .anchor__pill {
  fill: var(--nt-ai);
}

.anchor__lbl {
  fill: var(--nt-text-0);
  font-size: var(--nt-fs-caption);
  font-weight: 700;
}

.anchor.selected .anchor__lbl {
  fill: var(--nt-on-accent);
}

.anchor-card {
  display: grid;
  grid-template-columns: minmax(0, 1fr) auto auto;
  gap: 12px;
  align-items: center;
  padding: 12px 12px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-bg);
}

.anchor-card__head {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  font-size: var(--nt-fs-caption);
}

.tag {
  padding: 1px 8px;
  border-radius: var(--nt-radius-pill);
  border: 1px solid var(--nt-accent-border);
  background: var(--nt-accent-soft);
  color: var(--nt-accent);
  font-weight: 700;
}

.kind {
  color: var(--nt-ai);
  font-weight: 600;
}

.meta {
  color: var(--nt-text-3);
}

.anchor-card__title {
  margin: 4px 0 0;
  font-size: var(--nt-fs-body);
  color: var(--nt-text-1);
}

.anchor-card__stat {
  display: flex;
  flex-direction: column;
  align-items: flex-end;
  gap: 2px;
}

.lbl {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.up {
  color: var(--nt-up);
}

.down {
  color: var(--nt-down);
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

@media (max-width: 640px) {
  .anchor-card {
    grid-template-columns: 1fr 1fr;
  }
  .anchor-card__main {
    grid-column: 1 / -1;
  }
}
</style>
