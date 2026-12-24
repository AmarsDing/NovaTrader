<script setup lang="ts">
/**
 * NtFreshness（方案 §7.3，W1-T3 零 store 解耦）：面板头右上「数据新鲜度」徽注。
 * 合同：「{label} {相对年龄}」（超阈染 warn）/「断 · 最后 HH:mm:ss」（warn）/
 * 「{label} v{n}·已生效」（version 优先生效，但不掩盖 cut）/「{label} 时点未知」（text-3 弱化）。
 * 数据纪律：无时间证据绝不冒充 0s/当前时刻；未来时间钳到 0s（时钟微偏不算未知）。
 * 读秒优先消费 shell-bridge 的 getNowMs（宿主接入全局单例时钟）；未注册桥接时使用
 * shell-bridge 内置的共享单实例 1s 时钟，杜绝多实例重复 setInterval。
 */
import { computed, onBeforeUnmount, onMounted } from 'vue'
import { formatClock, formatDate, formatDateTime, formatMinute } from '@/utils/time'
import { getFallbackNowMs, getShellBridge, releaseFallbackClock, retainFallbackClock } from './shell-bridge'

const props = withDefaults(
  defineProps<{
    /** 类别名：行情 / 情报 / 配置… */
    label: string
    /** 数据时点（epoch 毫秒）；null/缺失 = 无时间证据。 */
    at?: number | null
    /** 新鲜度阈值（毫秒），年龄超过即染 warn。 */
    staleAfterMs?: number
    /** 链路已断：显「断 · 最后 HH:mm:ss」，优先级最高。 */
    cut?: boolean
    /** 配置类版本号：显「v{n}·已生效」，优先于年龄分支但不掩盖 cut。 */
    version?: string | number | null
    /** 可选显式当前时间戳（覆盖全局时钟）。 */
    nowMs?: number | null
  }>(),
  { at: null, staleAfterMs: 30000, cut: false, version: null, nowMs: null },
)

let retainedFallback = false

onMounted(() => {
  if (props.nowMs == null && !getShellBridge().getNowMs) {
    retainFallbackClock()
    retainedFallback = true
  }
})

onBeforeUnmount(() => {
  if (retainedFallback) {
    releaseFallbackClock()
    retainedFallback = false
  }
})

const now = computed(() => {
  if (typeof props.nowMs === 'number' && Number.isFinite(props.nowMs)) return props.nowMs
  const bridge = getShellBridge()
  if (bridge.getNowMs) return bridge.getNowMs()
  return getFallbackNowMs()
})

/** 合法时间证据：有限数值；其余一律视为缺失（数据纪律：没取到 ≠ 0）。 */
const atMs = computed(() => (typeof props.at === 'number' && Number.isFinite(props.at) ? props.at : null))

interface FreshView {
  label: string
  value: string
  tone: 'normal' | 'warn' | 'muted'
}

const view = computed<FreshView>(() => {
  const at = atMs.value
  if (props.cut) {
    return { label: '断 ·', value: at == null ? '时点未知' : `最后 ${formatClock(at)}`, tone: 'warn' }
  }
  if (props.version !== undefined && props.version !== null && props.version !== '') {
    return { label: props.label, value: `v${props.version}·已生效`, tone: 'muted' }
  }
  if (at == null) return { label: props.label, value: '时点未知', tone: 'muted' }
  const ageMs = Math.max(0, now.value - at)
  const ageSec = Math.floor(ageMs / 1000)
  let ageText: string
  if (ageSec < 60) ageText = `${ageSec}s`
  else if (ageSec < 3600) ageText = `${Math.floor(ageSec / 60)}min`
  else if (ageSec < 86400) ageText = `${Math.floor(ageSec / 3600)}h·${formatMinute(at)}`
  else ageText = `${Math.floor(ageSec / 86400)}d·${formatDate(at).slice(5)}`
  return { label: props.label, value: ageText, tone: ageMs > props.staleAfterMs ? 'warn' : 'normal' }
})

const titleText = computed(() => (atMs.value == null ? '' : formatDateTime(atMs.value)))
</script>

<template>
  <span
    class="nf"
    :class="{ 'nf--warn': view.tone === 'warn', 'nf--muted': view.tone === 'muted' }"
    :title="titleText"
  >
    <span class="nf__label">{{ view.label }}</span> <span class="nf__value">{{ view.value }}</span>
  </span>
</template>

<style scoped>
.nf {
  display: inline-flex;
  align-items: center;
  flex-shrink: 0;
  gap: 4px;
  font-size: var(--nt-fs-micro);
  line-height: 1.3;
  color: var(--nt-text-2);
  white-space: nowrap;
}

.nf--warn {
  color: var(--nt-warn);
}

.nf--muted {
  color: var(--nt-text-3);
}

.nf__value {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}
</style>
