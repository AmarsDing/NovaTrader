<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, watch, type PropType } from 'vue'
import * as echarts from 'echarts/core'
import { BarChart, HeatmapChart, LineChart, ScatterChart } from 'echarts/charts'
import {
  DataZoomComponent,
  GridComponent,
  LegendComponent,
  MarkAreaComponent,
  MarkLineComponent,
  MarkPointComponent,
  TooltipComponent,
  VisualMapComponent,
  type TooltipComponentOption,
} from 'echarts/components'
import { CanvasRenderer } from 'echarts/renderers'
import { CHART_TEXT_STYLE, useChartPalette, type Palette } from '@/theme/tokens'
import { useVisualRendering } from '@/theme/visual-quality'

echarts.use([
  LineChart,
  BarChart,
  HeatmapChart,
  // 情绪分时的竞价散点与阶段切换竖线（此前散点未注册，控制台报错且竞价点不显示）
  ScatterChart,
  DataZoomComponent,
  MarkLineComponent,
  MarkPointComponent,
  MarkAreaComponent,
  TooltipComponent,
  GridComponent,
  LegendComponent,
  VisualMapComponent,
  CanvasRenderer,
])

const props = defineProps({
  option: { type: Object as PropType<echarts.EChartsCoreOption | null>, default: null },
  height: { type: String, default: '240px' },
})

const el = ref<HTMLDivElement | null>(null)
const palette = useChartPalette()
const visual = useVisualRendering(el)
let chart: echarts.ECharts | null = null
let observer: ResizeObserver | null = null
let resizeRaf: number | null = null

type MotionSeries = { id?: string | number; animation?: boolean; [key: string]: unknown }

function motionOption(includeData: boolean) {
  const allowed = visual.value.visible && !visual.value.reducedMotion
  const rootAnimation = typeof props.option?.animation === 'boolean' ? props.option.animation : true
  const raw = props.option?.series as MotionSeries | MotionSeries[] | undefined
  const series = raw == null ? undefined : (Array.isArray(raw) ? raw : [raw]).map((item) => ({
    ...(includeData ? item : item.id == null ? {} : { id: item.id }),
    animation: allowed && (item.animation ?? rootAnimation),
  }))
  return { animation: allowed && rootAnimation, ...(series ? { series } : {}) }
}

function buildTooltipTheme(p: Palette) {
  const fontFamily = CHART_TEXT_STYLE.fontFamily
  return {
    confine: true,
    backgroundColor: p.bg2,
    borderColor: p.border2,
    borderWidth: 1,
    padding: [6, 10],
    textStyle: { color: p.text1, fontSize: 12, fontFamily },
    axisPointer: {
      type: 'cross' as const,
      lineStyle: { color: p.border2, type: 'dashed' as const, width: 1 },
      crossStyle: { color: p.border2, type: 'dashed' as const, width: 1 },
      label: {
        backgroundColor: p.bg3,
        color: p.text0,
        borderColor: p.border2,
        borderWidth: 1,
        fontSize: 10,
        fontFamily,
      },
    },
  }
}

function mergeTooltipItem(item: TooltipComponentOption | undefined, p: Palette) {
  const base = buildTooltipTheme(p)
  if (!item) return base
  const mergedAxisPointer = item.axisPointer
    ? {
        ...base.axisPointer,
        ...item.axisPointer,
        lineStyle: { ...base.axisPointer.lineStyle, ...item.axisPointer.lineStyle },
        crossStyle: { ...base.axisPointer.crossStyle, ...item.axisPointer.crossStyle },
        label: { ...base.axisPointer.label, ...item.axisPointer.label },
      }
    : base.axisPointer
  return {
    ...base,
    ...item,
    textStyle: { ...base.textStyle, ...item.textStyle },
    axisPointer: mergedAxisPointer,
  }
}

function render() {
  if (!chart) return
  if (!props.option) {
    chart.clear()
    return
  }
  const p = palette.value
  const tooltip = props.option.tooltip as TooltipComponentOption | TooltipComponentOption[] | undefined
  chart.setOption({
    backgroundColor: 'transparent',
    color: [p.accent, p.accent2, p.warn, p.info, p.success, p.danger],
    ...props.option,
    ...motionOption(true),
    textStyle: { color: p.text2, fontFamily: CHART_TEXT_STYLE.fontFamily, ...props.option.textStyle },
    tooltip: Array.isArray(tooltip)
      ? tooltip.map((item) => mergeTooltipItem(item, p))
      : mergeTooltipItem(tooltip, p),
  }, true)
}

function scheduleResize() {
  if (resizeRaf !== null && typeof cancelAnimationFrame === 'function') {
    cancelAnimationFrame(resizeRaf)
  }
  const run = () => {
    resizeRaf = null
    if (!chart || !el.value) return
    if (el.value.clientWidth > 0 && el.value.clientHeight > 0) {
      chart.resize()
    }
  }
  if (typeof requestAnimationFrame === 'function') {
    resizeRaf = requestAnimationFrame(run)
  } else {
    run()
  }
}

onMounted(() => {
  if (!el.value) return
  chart = echarts.init(el.value, null, { renderer: 'canvas' })
  render()
  observer = new ResizeObserver(scheduleResize)
  observer.observe(el.value)
})

watch(() => props.option, render)
watch(palette, render)
watch(visual, () => {
  if (!chart || !props.option) return
  // Merge only motion flags; leave the rest of the option (and ECharts' interaction state) untouched.
  chart.setOption(motionOption(false))
  if (visual.value.reducedMotion || !visual.value.visible) {
    const renderer = chart.getZr?.()
    renderer?.storage.getDisplayList().forEach((item) => item.stopAnimation(undefined, true))
    renderer?.refreshImmediately()
  }
})

onBeforeUnmount(() => {
  if (resizeRaf !== null && typeof cancelAnimationFrame === 'function') {
    cancelAnimationFrame(resizeRaf)
    resizeRaf = null
  }
  observer?.disconnect()
  observer = null
  chart?.dispose()
  chart = null
})
</script>

<template>
  <div ref="el" class="nt-echart" :style="{ height }" />
</template>

<style scoped>
.nt-echart {
  width: 100%;
}
</style>
