<script setup lang="ts">
/**
 * 规则定价与 R 倍数水平标尺（V2 创新件）：
 * 把止损价 / 入场区间 / 现价锚 / 止盈价绘制在统一水平比例尺上，直观给出盈亏比与止损距。
 * 严格遵循「没取到 ≠ 0」：缺腿时显「—」且不虚构标尺位置。
 */
import { computed } from 'vue'
import { price } from '@/utils/format'

const props = defineProps<{
  entryLow: number | null
  entryHigh: number | null
  entry: number | null
  currentPrice: number | null
  stop: number | null
  take: number | null
  atr: number | null
  side: string
}>()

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
  <div class="ruler-card">
    <div class="ruler-head">
      <span class="ruler-title">规则定价与 R 倍数标尺</span>
      <span class="rr-pill mono" :class="{ warn: rrRatio != null && rrRatio < 1.5 }">
        盈亏比 {{ rrRatio != null ? `${rrRatio.toFixed(2)}R` : '—' }}
        <template v-if="atr != null"> · ATR {{ price(atr) }}</template>
      </span>
    </div>

    <div v-if="bounds" class="ruler-track-wrap">
      <div class="ruler-track" />
      <div
        v-if="band"
        class="ruler-band"
        :style="{ left: `${band.left}%`, width: `${band.width}%` }"
        title="规则入场区间"
      />
      <div v-if="stopPos != null" class="pin pin--stop" :style="{ left: `${stopPos}%` }">
        <span class="pin__bar" />
        <span class="pin__lbl mono">止损 {{ price(stop) }}</span>
      </div>
      <div v-if="curPos != null" class="pin pin--cur" :style="{ left: `${curPos}%` }">
        <span class="pin__lbl mono">{{ currentPrice != null ? '现' : '入' }} {{ price(anchor) }}</span>
        <span class="pin__dot" />
      </div>
      <div v-if="takePos != null" class="pin pin--take" :style="{ left: `${takePos}%` }">
        <span class="pin__bar" />
        <span class="pin__lbl mono">止盈 {{ price(take) }}</span>
      </div>
    </div>
    <p v-else class="ruler-empty">止损 / 止盈价位缺腿，暂不绘制比例标尺（没取到 ≠ 0）。</p>

    <div class="ruler-foot mono">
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

.ruler-head {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  font-size: var(--nt-fs-caption);
}

.ruler-title {
  font-weight: 600;
  color: var(--nt-text-1);
}

.rr-pill {
  padding: 1px 8px;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-accent-soft);
  border: 1px solid var(--nt-accent-border);
  color: var(--nt-accent);
  font-weight: 600;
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

.ruler-track {
  position: absolute;
  left: 0;
  right: 0;
  top: 22px;
  height: 6px;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-bg-3);
}

.ruler-band {
  position: absolute;
  top: 18px;
  height: 14px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-accent-hover);
  border: 1px solid var(--nt-accent-border);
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

.pin__bar {
  width: 4px;
  height: 18px;
  border-radius: var(--nt-radius-pill);
  background: currentColor;
}

.pin__dot {
  width: 10px;
  height: 10px;
  margin-top: 2px;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-accent);
  box-shadow: var(--nt-glow-accent);
}

.pin__lbl {
  font-size: var(--nt-fs-micro);
  margin-top: 2px;
}

.ruler-empty {
  margin: 0;
  font-size: var(--nt-fs-caption);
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
