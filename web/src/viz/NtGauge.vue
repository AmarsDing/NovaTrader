<script setup lang="ts">
import { computed } from 'vue'

export type GaugeTone = 'accent' | 'warn' | 'danger' | 'up' | 'down'

const props = withDefaults(
  defineProps<{
    value?: number | null
    min?: number
    max?: number
    label?: string
    unit?: string
    tone?: GaugeTone
    size?: number
  }>(),
  { value: null, min: 0, max: 100, label: '', unit: '', tone: 'accent', size: 120 },
)

const TONE_COLOR: Record<GaugeTone, string> = {
  accent: 'var(--nt-accent)',
  warn: 'var(--nt-warn)',
  danger: 'var(--nt-danger)',
  up: 'var(--nt-up)',
  down: 'var(--nt-down)',
}

// 半环（-220° 起扫 260°）
const START = -220
const SWEEP = 260

const hasValue = computed(() => typeof props.value === 'number' && Number.isFinite(props.value))

const ratio = computed<number | null>(() => {
  if (!hasValue.value) return null
  const v = props.value as number
  const span = props.max - props.min
  if (!Number.isFinite(span) || span === 0) return 0
  return Math.max(0, Math.min(1, (v - props.min) / span))
})

function polar(angleDeg: number, r: number): [number, number] {
  const rad = (angleDeg * Math.PI) / 180
  return [50 + Math.cos(rad) * r, 50 + Math.sin(rad) * r]
}

function arcPath(from: number, to: number, r: number): string {
  const [x1, y1] = polar(from, r)
  const [x2, y2] = polar(to, r)
  const large = to - from > 180 ? 1 : 0
  return `M ${x1.toFixed(2)} ${y1.toFixed(2)} A ${r} ${r} 0 ${large} 1 ${x2.toFixed(2)} ${y2.toFixed(2)}`
}

const trackPath = computed(() => arcPath(START, START + SWEEP, 38))
const barPath = computed<string | null>(() => {
  if (ratio.value === null) return null
  return arcPath(START, START + SWEEP * Math.max(0.004, ratio.value), 38)
})
const color = computed(() => (hasValue.value ? TONE_COLOR[props.tone] : 'var(--nt-text-3)'))
const displayText = computed(() => (hasValue.value ? `${props.value}${props.unit}` : '—'))
</script>

<template>
  <figure class="nt-gauge" :style="{ width: `${size}px` }">
    <svg viewBox="0 0 100 66" class="nt-gauge__svg">
      <path :d="trackPath" fill="none" stroke="var(--nt-bg-3)" stroke-width="7" stroke-linecap="round" />
      <path
        v-if="barPath"
        :d="barPath"
        class="nt-gauge__bar"
        fill="none"
        :stroke="color"
        stroke-width="7"
        stroke-linecap="round"
      />
    </svg>
    <figcaption class="nt-gauge__text">
      <b class="nt-gauge__value" :style="{ color }">{{ displayText }}</b>
      <span v-if="label" class="nt-gauge__label">{{ label }}</span>
    </figcaption>
  </figure>
</template>

<style scoped>
.nt-gauge {
  margin: 0;
  display: inline-flex;
  flex-direction: column;
  align-items: center;
}

.nt-gauge__svg {
  width: 100%;
}

.nt-gauge__text {
  display: flex;
  flex-direction: column;
  align-items: center;
  margin-top: -14px;
}

.nt-gauge__value {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  font-size: var(--nt-fs-num-lg); /* 收编自 17px 裸值（§5.3 num-lg 档，同值） */
  font-weight: 700;
}

.nt-gauge__label {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}
</style>
