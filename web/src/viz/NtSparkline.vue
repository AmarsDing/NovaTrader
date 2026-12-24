<script setup lang="ts">
import { computed } from 'vue'

const props = withDefaults(
  defineProps<{
    values: (number | null)[]
    width?: number
    height?: number
    stroke?: string
    fill?: boolean
  }>(),
  { width: 96, height: 28, stroke: 'var(--nt-accent)', fill: false },
)

interface SparkSegment {
  points: string
  area: string
}

interface SparkDot {
  x: number
  y: number
}

const geometry = computed<{ validCount: number; segments: SparkSegment[]; dots: SparkDot[] }>(() => {
  const nums = props.values.filter((v): v is number => typeof v === 'number' && Number.isFinite(v))
  if (nums.length < 2) return { validCount: nums.length, segments: [], dots: [] }
  const min = Math.min(...nums)
  const max = Math.max(...nums)
  const isFlat = max === min
  const range = isFlat ? 1 : max - min
  const denom = Math.max(1, props.values.length - 1)

  const segments: SparkSegment[] = []
  const dots: SparkDot[] = []
  let current: { x: number; y: number }[] = []

  const flush = () => {
    if (current.length >= 2) {
      const pts = current.map((pt) => `${pt.x.toFixed(1)},${pt.y.toFixed(1)}`).join(' ')
      const firstX = current[0].x.toFixed(1)
      const lastX = current[current.length - 1].x.toFixed(1)
      segments.push({
        points: pts,
        area: `${firstX},${props.height} ${pts} ${lastX},${props.height}`,
      })
    } else if (current.length === 1) {
      dots.push(current[0])
    }
    current = []
  }

  for (let i = 0; i < props.values.length; i += 1) {
    const v = props.values[i]
    if (typeof v !== 'number' || !Number.isFinite(v)) {
      flush()
      continue
    }
    const x = (i / denom) * props.width
    const y = isFlat ? props.height / 2 : props.height - ((v - min) / range) * (props.height - 2) - 1
    current.push({ x, y })
  }
  flush()

  return { validCount: nums.length, segments, dots }
})

const hasChart = computed(() => geometry.value.validCount >= 2)
</script>

<template>
  <!-- 数据不足两点：显态占位（直觉5 数据缺失先设计），断线/全 null 不留空白装没事 -->
  <span v-if="!hasChart" class="nt-spark__empty" :style="{ width: `${width}px`, height: `${height}px` }">无数据</span>
  <svg
    v-else
    class="nt-spark"
    :viewBox="`0 0 ${width} ${height}`"
    preserveAspectRatio="none"
    :width="width"
    :height="height"
    aria-hidden="true"
  >
    <template v-for="(seg, idx) in geometry.segments" :key="`seg-${idx}`">
      <polygon v-if="fill" :points="seg.area" :fill="stroke" opacity="0.14" />
      <polyline :points="seg.points" fill="none" :stroke="stroke" stroke-width="1.4" />
    </template>
    <circle
      v-for="(dot, idx) in geometry.dots"
      :key="`dot-${idx}`"
      :cx="dot.x.toFixed(1)"
      :cy="dot.y.toFixed(1)"
      r="1.4"
      :fill="stroke"
    />
  </svg>
</template>

<style scoped>
.nt-spark {
  display: block;
  overflow: visible;
}

.nt-spark__empty {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}
</style>
