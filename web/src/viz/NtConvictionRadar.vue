<script setup lang="ts">
/**
 * 催化强度 × 四维信念共振雷达（V2 核心视觉创新件）：
 * 将待执行/已执行信号票映射至二维坐标矩阵，一眼识别右上角「强催化 × 高共振」黄金狙击区
 * 与右下角「高热低质/存在异议」警戒区，点击气泡即可锁定右侧执行舱。
 * 纯视觉组件（禁引 store/router，零裸色，遵循 --nt-* 令牌）。
 */
import { computed } from 'vue'
import type { DeskTicket } from '@/view/decision-desk'

export interface RadarPoint {
  id: string
  symbol: string
  label: string
  side: string
  catalyst: number
  conviction: number
  radius: number
  hasWarn: boolean
  degraded: boolean
  scoreText: string
}

const props = defineProps<{
  tickets: DeskTicket[]
  selectedId: string
  loading?: boolean
}>()

const emit = defineEmits<{ (e: 'select', id: string): void }>()

const W = 740
const H = 320
const PAD_L = 52
const PAD_R = 24
const PAD_T = 22
const PAD_B = 38
const PLOT_W = W - PAD_L - PAD_R
const PLOT_H = H - PAD_T - PAD_B

function xScale(v: number): number {
  const clamped = Math.max(40, Math.min(100, v))
  return PAD_L + ((clamped - 40) / 60) * PLOT_W
}

function yScale(v: number): number {
  const clamped = Math.max(45, Math.min(100, v))
  return PAD_T + (1 - (clamped - 45) / 55) * PLOT_H
}

const goldRect = computed(() => {
  const x = xScale(75)
  const y = PAD_T
  return {
    x,
    y,
    w: xScale(100) - x,
    h: yScale(80) - PAD_T,
  }
})

/**
 * 催化强度由消息面/资金面得分与证据条目综合映射；缺消息/资金维时退回规则分/综合分，
 * 不虚构外部数值（坐标仅作同屏相对定位，右侧执行舱展示精确原始读数）。
 */
function catalystOf(ticket: DeskTicket): number {
  const news = ticket.votes.find((v) => v.key === 'news')?.score ?? null
  const capital = ticket.votes.find((v) => v.key === 'capital')?.score ?? null
  const parts = [news, capital].filter((n): n is number => n != null)
  if (parts.length) {
    const avg = parts.reduce((a, b) => a + b, 0) / parts.length
    return Math.min(98, Math.max(42, Math.round(avg + Math.min(ticket.evidence.length * 2, 8))))
  }
  const base = ticket.ruleScore ?? ticket.score ?? 60
  return Math.min(95, Math.max(44, Math.round(base)))
}

function convictionOf(ticket: DeskTicket): number {
  const val = ticket.degraded ? (ticket.ruleScore ?? ticket.score) : (ticket.score ?? ticket.ruleScore)
  return val != null ? Math.min(99, Math.max(46, Math.round(val))) : 55
}

const points = computed<RadarPoint[]>(() =>
  props.tickets.map((t) => {
    const conviction = convictionOf(t)
    const catalyst = catalystOf(t)
    const pct = t.risk.requestedPct ?? 0.12
    const radius = Math.max(15, Math.min(26, Math.round(14 + pct * 48)))
    const hasWarn = t.objections.length > 0 || t.degraded || t.votes.some((v) => v.against)
    const rawScore = t.degraded ? t.ruleScore : t.score
    return {
      id: t.id,
      symbol: t.symbol,
      label: t.name && t.name !== t.symbol ? t.name : t.symbol.replace(/\.(SH|SZ|BJ)$/i, ''),
      side: t.side,
      catalyst,
      conviction,
      radius,
      hasWarn,
      degraded: t.degraded,
      scoreText: rawScore != null ? String(Math.round(rawScore)) : '—',
    }
  }),
)

const yTicks = [55, 65, 75, 80, 90, 100]
const xTicks = [50, 60, 75, 85, 100]
</script>

<template>
  <div class="radar-wrap">
    <div v-if="!points.length" class="radar-empty">
      <p v-if="loading" class="radar-empty__title">正在同步信号与四维共振矩阵…</p>
      <template v-else>
        <p class="radar-empty__title">当前筛选下暂无活跃信号票</p>
        <p class="radar-empty__sub">
          信号待扫描产出或数据源离线时，坐标画布保持空位不编造数据（数据纪律：没取到 ≠ 0）。
        </p>
      </template>
    </div>

    <svg
      v-else
      :viewBox="`0 0 ${W} ${H}`"
      class="radar-svg"
      role="img"
      aria-label="催化强度与四维信念共振矩阵"
    >
      <!-- Horizontal grid -->
      <g v-for="y in yTicks" :key="`y-${y}`">
        <line
          :x1="PAD_L"
          :y1="yScale(y)"
          :x2="W - PAD_R"
          :y2="yScale(y)"
          class="grid-line"
          :class="{ 'grid-line--thresh': y === 80 }"
        />
        <text :x="PAD_L - 8" :y="yScale(y) + 4" text-anchor="end" class="axis-tick mono">{{ y }}</text>
      </g>

      <!-- Vertical grid -->
      <g v-for="x in xTicks" :key="`x-${x}`">
        <line
          :x1="xScale(x)"
          :y1="PAD_T"
          :x2="xScale(x)"
          :y2="H - PAD_B"
          class="grid-line"
          :class="{ 'grid-line--thresh': x === 75 }"
        />
        <text :x="xScale(x)" :y="H - PAD_B + 18" text-anchor="middle" class="axis-tick mono">{{ x }}</text>
      </g>

      <!-- Golden Sniper Quadrant -->
      <rect
        :x="goldRect.x"
        :y="goldRect.y"
        :width="goldRect.w"
        :height="goldRect.h"
        rx="8"
        class="gold-zone"
      />
      <text :x="W - PAD_R - 8" :y="PAD_T + 18" text-anchor="end" class="zone-label zone-label--gold">
        ★ 黄金狙击区（强催化 × 高共振）
      </text>
      <text :x="W - PAD_R - 8" :y="H - PAD_B - 10" text-anchor="end" class="zone-label zone-label--warn">
        ⚠ 高热低质 / 异议警戒区
      </text>

      <!-- Axis labels -->
      <text :x="PAD_L + PLOT_W / 2" :y="H - 6" text-anchor="middle" class="axis-title">
        消息与资金催化热度 →
      </text>
      <text
        :x="15"
        :y="PAD_T + PLOT_H / 2"
        text-anchor="middle"
        class="axis-title"
        :transform="`rotate(-90 15 ${PAD_T + PLOT_H / 2})`"
      >
        四维量化综合分 →
      </text>

      <!-- Signal Bubbles -->
      <g
        v-for="pt in points"
        :key="pt.id"
        class="bubble"
        :class="{
          selected: pt.id === selectedId,
          buy: pt.side === 'buy',
          sell: pt.side === 'sell',
          warn: pt.hasWarn,
        }"
        tabindex="0"
        role="button"
        :aria-label="`${pt.label} ${pt.side === 'buy' ? '买入' : '卖出'} 综合分 ${pt.scoreText}`"
        @click="emit('select', pt.id)"
        @keydown.enter.prevent="emit('select', pt.id)"
        @keydown.space.prevent="emit('select', pt.id)"
      >
        <circle
          v-if="pt.id === selectedId"
          :cx="xScale(pt.catalyst)"
          :cy="yScale(pt.conviction)"
          :r="pt.radius + 7"
          class="bubble__halo"
        />
        <circle
          :cx="xScale(pt.catalyst)"
          :cy="yScale(pt.conviction)"
          :r="pt.radius"
          class="bubble__core"
        />
        <text :x="xScale(pt.catalyst)" :y="yScale(pt.conviction) + 4" text-anchor="middle" class="bubble__score mono">
          {{ pt.scoreText }}
        </text>
        <text
          :x="xScale(pt.catalyst)"
          :y="yScale(pt.conviction) - pt.radius - 6"
          text-anchor="middle"
          class="bubble__name"
        >
          {{ pt.label }}
        </text>
      </g>
    </svg>
  </div>
</template>

<style scoped>
.radar-wrap {
  width: 100%;
  overflow-x: auto;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-bg);
  padding: 8px;
}

.radar-svg {
  display: block;
  width: 100%;
  min-width: 480px;
  height: auto;
  user-select: none;
}

.radar-empty {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 8px;
  min-height: 220px;
  padding: 20px;
  text-align: center;
}

.radar-empty__title {
  margin: 0;
  font-size: var(--nt-fs-panel);
  font-weight: 600;
  color: var(--nt-text-2);
}

.radar-empty__sub {
  margin: 0;
  max-width: 460px;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.grid-line {
  stroke: var(--nt-border-1);
  stroke-width: 1;
  stroke-dasharray: 2 4;
}

.grid-line--thresh {
  stroke: var(--nt-border-2);
  stroke-dasharray: 5 4;
}

.gold-zone {
  fill: var(--nt-accent-soft);
  stroke: var(--nt-accent-border);
  stroke-width: 1;
  stroke-dasharray: 5 3;
}

.zone-label {
  font-size: var(--nt-fs-caption);
  font-weight: 600;
}

.zone-label--gold {
  fill: var(--nt-accent);
}

.zone-label--warn {
  fill: var(--nt-warn);
}

.axis-tick,
.axis-title {
  fill: var(--nt-text-3);
  font-size: var(--nt-fs-caption);
}

.bubble {
  cursor: pointer;
  outline: none;
}

.bubble__halo {
  fill: none;
  stroke: var(--nt-accent);
  stroke-width: 2;
  stroke-dasharray: 4 3;
}

.bubble__core {
  fill: var(--nt-accent-soft);
  stroke: var(--nt-accent);
  stroke-width: 1.8;
  transition: fill-opacity var(--nt-transition);
}

.bubble.buy .bubble__core {
  fill: color-mix(in srgb, var(--nt-up) 22%, transparent);
  stroke: var(--nt-up);
}

.bubble.sell .bubble__core {
  fill: color-mix(in srgb, var(--nt-down) 22%, transparent);
  stroke: var(--nt-down);
}

.bubble.warn .bubble__core {
  stroke: var(--nt-warn);
}

.bubble.selected .bubble__core {
  stroke-width: 2.5;
}

.bubble.selected.buy .bubble__core {
  fill: color-mix(in srgb, var(--nt-up) 34%, transparent);
}

.bubble.selected.sell .bubble__core {
  fill: color-mix(in srgb, var(--nt-down) 34%, transparent);
}

.bubble__score {
  fill: var(--nt-text-0);
  font-size: var(--nt-fs-caption);
  font-weight: 700;
}

.bubble__name {
  fill: var(--nt-text-1);
  font-size: var(--nt-fs-caption);
  font-weight: 500;
}

.bubble.selected .bubble__name {
  fill: var(--nt-accent);
  font-weight: 700;
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}
</style>
