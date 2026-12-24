<script setup lang="ts">
/**
 * 规则定价与 R 倍数水平标尺（V2.1 紧凑单带版）：
 * 把止损价 / 入场区间 / 现价锚 / 止盈价绘制在统一水平比例尺上，直观给出盈亏比与止损距。
 * 默认 compact 单带（~52px），确保执行舱下单按钮始终在 900px 首屏之上；传 :compact="false" 展开展开态。
 * 严格遵循「没取到 ≠ 0」：缺腿时显「—」且不虚构标尺位置。
 */
import { computed } from 'vue'
import { price } from '@/utils/format'

const props = withDefaults(
  defineProps<{
    entryLow: number | null
    entryHigh: number | null
    entry: number | null
    currentPrice: number | null
    stop: number | null
    take: number | null
    atr: number | null
    side: string
    /** 紧凑单带标尺（默认 true，~52px 高度）；传 false 切回完整三行卡片布局。 */
    compact?: boolean
  }>(),
  {
    compact: true,
  },
)

const anchor = computed(() => props.currentPrice ?? props.entry ?? props.entryLow ?? props.entryHigh)

const riskDist = computed(() => {
  if (anchor.value == null || props.stop == null) return null
  const d = Math.abs(anchor.value - props.stop)
  return d > 0 ? d : null
})

const rewardDist = computed(() => {
  if (anchor.value == null || props.take == null) return null
  const d = Math.abs(props.take - anchor.value)
  return d > 0 ? d : null
})

const rrRatio = computed(() => {
  if (riskDist.value == null || rewardDist.value == null) return null
  return rewardDist.value / riskDist.value
})

const stopPct = computed(() => {
  if (anchor.value == null || anchor.value <= 0 || riskDist.value == null) return null
  return (riskDist.value / anchor.value) * 100
})

const bounds = computed(() => {
  const vals = [props.stop, props.entryLow, props.entryHigh, anchor.value, props.take].filter(
    (v): v is number => v != null && Number.isFinite(v) && v > 0,
  )
  if (vals.length < 2) return null
  const min = Math.min(...vals)
  const max = Math.max(...vals)
  const pad = Math.max((max - min) * 0.14, min * 0.008)
  return { min: min - pad, max: max + pad }
})

function pctOf(val: number | null): number | null {
  if (val == null || !bounds.value) return null
  const span = bounds.value.max - bounds.value.min
  if (span <= 0) return 50
  return Math.max(4, Math.min(96, ((val - bounds.value.min) / span) * 100))
}

const stopPos = computed(() => pctOf(props.stop))
const takePos = computed(() => pctOf(props.take))
const curPos = computed(() => pctOf(anchor.value))
const band = computed(() => {
  const l = pctOf(props.entryLow)
  const h = pctOf(props.entryHigh)
  if (l == null || h == null) return null
  return { left: Math.min(l, h), width: Math.max(4, Math.abs(h - l)) }
})
</script>

<template>
  <div class="ruler-card" :class="{ 'ruler-card--compact': compact }">
    <div class="ruler-head">
      <template v-if="compact">
        <span class="ruler-inline mono">
          <span class="leg leg--stop">损 {{ price(stop) }}</span>
          <span class="leg__sep">·</span>
          <span class="leg leg--entry">入 {{ price(entryLow) }}–{{ price(entryHigh) }}</span>
          <span class="leg__sep">·</span>
          <span class="leg leg--take">盈 {{ price(take) }}</span>
        </span>
      </template>
      <span v-else class="ruler-title">规则定价与 R 倍数标尺</span>

      <span class="rr-pill mono" :class="{ warn: rrRatio != null && rrRatio < 1.5 }">
        盈亏比 {{ rrRatio != null ? `${rrRatio.toFixed(2)}R` : '—' }}
        <template v-if="stopPct != null && compact"> · -{{ stopPct.toFixed(1) }}%</template>
        <template v-else-if="atr != null"> · ATR {{ price(atr) }}</template>
      </span>
    </div>

    <div v-if="bounds" class="ruler-track-wrap" :class="{ 'ruler-track-wrap--compact': compact }">
      <div class="ruler-track" />
      <div
        v-if="band"
        class="ruler-band"
        :style="{ left: `${band.left}%`, width: `${band.width}%` }"
        :title="`规则入场区间 ${price(entryLow)}–${price(entryHigh)}`"
      />
      <div
        v-if="stopPos != null"
        class="pin pin--stop"
        :style="{ left: `${stopPos}%` }"
        :title="`止损价 ${price(stop)}`"
      >
        <span class="pin__bar" />
        <span v-if="!compact" class="pin__lbl mono">止损 {{ price(stop) }}</span>
      </div>
      <div
        v-if="curPos != null"
        class="pin pin--cur"
        :style="{ left: `${curPos}%` }"
        :title="`${currentPrice != null ? '现价' : '入场价'} ${price(anchor)}`"
      >
        <span v-if="!compact" class="pin__lbl mono">{{ currentPrice != null ? '现' : '入' }} {{ price(anchor) }}</span>
        <span class="pin__dot" />
      </div>
      <div
        v-if="takePos != null"
        class="pin pin--take"
        :style="{ left: `${takePos}%` }"
        :title="`止盈价 ${price(take)}`"
      >
        <span class="pin__bar" />
        <span v-if="!compact" class="pin__lbl mono">止盈 {{ price(take) }}</span>
      </div>
    </div>
    <p v-else class="ruler-empty">止损 / 止盈价位缺腿，暂不绘制比例标尺（没取到 ≠ 0）。</p>

    <div v-if="!compact" class="ruler-foot mono">
      <span>入场区 {{ price(entryLow) }}–{{ price(entryHigh) }}</span>
      <span>止损距 {{ stopPct != null ? `-${stopPct.toFixed(1)}%` : '—' }}</span>
    </div>
  </div>
</template>

<style scoped>
.ruler-card {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 12px 12px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-bg);
}

.ruler-card--compact {
  gap: 5px;
  padding: 6px 10px;
}

.ruler-head {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 4px 8px;
  font-size: var(--nt-fs-caption);
}

.ruler-title {
  font-weight: 600;
  color: var(--nt-text-1);
}

.ruler-inline {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  min-width: 0;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.leg--stop {
  color: var(--nt-down);
}

.leg--entry {
  color: var(--nt-text-2);
}

.leg--take {
  color: var(--nt-up);
}

.leg__sep {
  color: var(--nt-text-3);
}

.rr-pill {
  padding: 1px 7px;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-accent-soft);
  border: 1px solid var(--nt-accent-border);
  color: var(--nt-accent);
  font-size: var(--nt-fs-micro);
  font-weight: 600;
  white-space: nowrap;
}

.rr-pill.warn {
  border-color: var(--nt-warn);
  color: var(--nt-warn);
  background: transparent;
}

.ruler-track-wrap {
  position: relative;
  height: 50px;
  margin-top: 2px;
  user-select: none;
}

.ruler-track-wrap--compact {
  height: 16px;
  margin-top: 0;
}

.ruler-track {
  position: absolute;
  left: 0;
  right: 0;
  top: 22px;
  height: 6px;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-bg-3);
}

.ruler-track-wrap--compact .ruler-track {
  top: 6px;
  height: 4px;
}

.ruler-band {
  position: absolute;
  top: 18px;
  height: 14px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-accent-hover);
  border: 1px solid var(--nt-accent-border);
}

.ruler-track-wrap--compact .ruler-band {
  top: 3px;
  height: 10px;
}

.pin {
  position: absolute;
  transform: translateX(-50%);
  display: flex;
  flex-direction: column;
  align-items: center;
  white-space: nowrap;
}

.pin--stop {
  top: 15px;
  color: var(--nt-down);
}

.pin--take {
  top: 15px;
  color: var(--nt-up);
}

.pin--cur {
  top: 0;
  color: var(--nt-text-0);
}

.ruler-track-wrap--compact .pin--stop,
.ruler-track-wrap--compact .pin--take {
  top: 2px;
}

.ruler-track-wrap--compact .pin--cur {
  top: 3px;
}

.pin__bar {
  width: 4px;
  height: 18px;
  border-radius: var(--nt-radius-pill);
  background: currentColor;
}

.ruler-track-wrap--compact .pin__bar {
  width: 3px;
  height: 12px;
}

.pin__dot {
  width: 10px;
  height: 10px;
  margin-top: 2px;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-accent);
  box-shadow: var(--nt-glow-accent);
}

.ruler-track-wrap--compact .pin__dot {
  width: 10px;
  height: 10px;
  margin-top: 0;
}

.pin__lbl {
  font-size: var(--nt-fs-micro);
  margin-top: 2px;
}

.ruler-empty {
  margin: 0;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.ruler-foot {
  display: flex;
  justify-content: space-between;
  gap: 8px;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}
</style>
