<script setup lang="ts">
/**
 * 紧凑 5 道风控硬闸门灯带（V3 + W1-T3 精修）：
 * - 紧凑态按钮显式 min-height: 0，避免全局 button 32px 膨胀；
 * - 激活态（.active）保留 warn / block / ok 的原语义底色与边界，不回落成中性灰；
 * - 仅硬阻断（block）时自动展开精确规则原因与一键处理入口（Fail-Closed）。
 */
import { computed, ref } from 'vue'

export interface RiskGateLamp {
  id: string
  name: string
  status: 'ok' | 'warn' | 'block' | 'unknown'
  detail: string
  panel?: string
}

const COMPACT_LABELS: Record<string, string> = {
  cap: '情绪',
  single: '单股',
  buys: '买次',
  kill: '熔断',
  channel: '准入',
  情绪仓位: '情绪',
  单股上限: '单股',
  日内买次: '买次',
  熔断状态: '熔断',
  通道准入: '准入',
}

const props = withDefaults(
  defineProps<{
    gates: RiskGateLamp[]
    /** 紧凑单行药丸灯带（默认 true，适配 CommandDeck 900px 首屏不裁剪；传 false 还原 5 格大瓷砖布局）。 */
    compact?: boolean
  }>(),
  {
    compact: true,
  },
)

const emit = defineEmits<{ (e: 'inspect', panel: string): void }>()

const activeId = ref('')
const userToggled = ref<boolean | null>(null)

const blockGate = computed<RiskGateLamp | null>(
  () => props.gates.find((g) => g.status === 'block') ?? null,
)

const priorityGate = computed<RiskGateLamp | null>(
  () => blockGate.value ?? props.gates.find((g) => g.status === 'warn') ?? null,
)

const activeGate = computed<RiskGateLamp | null>(() => {
  if (activeId.value) return props.gates.find((g) => g.id === activeId.value) ?? null
  return priorityGate.value ?? props.gates[0] ?? null
})

/** 紧凑态：仅硬阻断（block）自动展开，全绿/未知/预警默认折叠；点击任意灯位可展开/收起。 */
const detailVisible = computed(() => {
  if (!activeGate.value) return false
  if (!props.compact) return true
  if (userToggled.value !== null) return userToggled.value
  return blockGate.value !== null
})

function onGateClick(gate: RiskGateLamp) {
  if (props.compact && activeGate.value?.id === gate.id && detailVisible.value) {
    userToggled.value = false
    return
  }
  activeId.value = gate.id
  userToggled.value = true
}

function lampLabel(gate: RiskGateLamp): string {
  if (!props.compact) return gate.name
  return COMPACT_LABELS[gate.id] ?? COMPACT_LABELS[gate.name] ?? gate.name
}

function glyph(status: RiskGateLamp['status']): string {
  if (status === 'ok') return '✓'
  if (status === 'block') return '✕'
  if (status === 'warn') return '!'
  return '—'
}
</script>

<template>
  <div class="gate-box" :class="{ 'gate-box--compact': compact }">
    <div v-if="!compact" class="gate-head">
      <span class="gate-title">5 道风控硬闸门</span>
      <span class="gate-hint">点灯位查阈值</span>
    </div>

    <div class="gate-strip" :class="{ 'gate-grid': !compact }">
      <span v-if="compact" class="gate-strip__tag" title="5 道风控硬闸门（点灯位展开详情）">风控</span>
      <div class="gate-pills" :class="{ 'gate-pills--grid': !compact }">
        <button
          v-for="gate in gates"
          :key="gate.id"
          type="button"
          class="lamp"
          :class="[`lamp--${gate.status}`, { active: detailVisible && activeGate?.id === gate.id }]"
          :title="`${gate.name}：${gate.detail}`"
          :aria-label="`${gate.name}：${gate.detail}`"
          :aria-expanded="detailVisible && activeGate?.id === gate.id"
          @click="onGateClick(gate)"
        >
          <span class="lamp__glyph mono">{{ glyph(gate.status) }}</span>
          <span class="lamp__name">{{ lampLabel(gate) }}</span>
        </button>
      </div>
    </div>

    <div v-if="detailVisible && activeGate" class="gate-detail">
      <span class="gate-detail__text">
        <strong>{{ activeGate.name }}：</strong>{{ activeGate.detail }}
      </span>
      <button
        v-if="activeGate.panel"
        type="button"
        class="gate-link"
        @click="emit('inspect', activeGate.panel)"
      >
        处理 →
      </button>
    </div>
  </div>
</template>

<style scoped>
.gate-box {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 8px 12px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-bg);
}

.gate-box--compact {
  gap: 4px;
  padding: 4px 8px;
}

.gate-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  font-size: var(--nt-fs-caption);
}

.gate-title {
  font-size: var(--nt-fs-panel);
  font-weight: 600;
  line-height: 1.35;
  color: var(--nt-text-1);
}

.gate-hint {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.gate-strip {
  display: flex;
  align-items: center;
  gap: 4px;
  min-width: 0;
}

.gate-strip.gate-grid {
  display: block;
}

.gate-strip__tag {
  flex-shrink: 0;
  font-size: var(--nt-fs-micro);
  font-weight: 600;
  color: var(--nt-text-3);
  white-space: nowrap;
}

.gate-pills {
  display: flex;
  align-items: center;
  gap: 4px;
  min-width: 0;
  flex: 1 1 auto;
  overflow: hidden;
}

.gate-pills--grid {
  display: grid;
  grid-template-columns: repeat(5, minmax(0, 1fr));
  gap: 8px;
  overflow: visible;
}

.lamp {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 2px;
  flex: 1 1 0;
  min-width: 0;
  min-height: 0;
  height: 22px;
  padding: 0 4px;
  border-radius: var(--nt-radius-pill);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-inset);
  color: var(--nt-text-2);
  font: inherit;
  white-space: nowrap;
  cursor: pointer;
  transition:
    border-color var(--nt-transition),
    background var(--nt-transition),
    box-shadow var(--nt-transition);
}

.gate-pills--grid .lamp {
  display: flex;
  flex-direction: column;
  height: auto;
  min-height: 0;
  gap: 2px;
  padding: 8px 4px;
  border-radius: var(--nt-radius-s);
}

.lamp:hover {
  background: var(--nt-bg-2);
}

.lamp.active {
  background: var(--nt-bg-3);
  color: var(--nt-text-0);
  box-shadow: inset 0 0 0 1px var(--nt-border-2);
}

.lamp:focus-visible {
  outline: none;
  box-shadow: 0 0 0 2px var(--nt-focus-ring);
}

.lamp--ok {
  border-color: color-mix(in srgb, var(--nt-success) 55%, var(--nt-border-1));
}

.lamp--ok.active {
  background: color-mix(in srgb, var(--nt-success) 14%, var(--nt-bg-2));
  border-color: var(--nt-success);
  box-shadow: inset 0 0 0 1px color-mix(in srgb, var(--nt-success) 50%, transparent);
}

.lamp--ok .lamp__glyph {
  color: var(--nt-success);
}

.lamp--warn {
  border-color: var(--nt-warn);
  background: var(--nt-warn-soft);
}

.lamp--warn:hover,
.lamp--warn.active {
  background: color-mix(in srgb, var(--nt-warn) 20%, var(--nt-bg-2));
  border-color: var(--nt-warn);
  box-shadow: inset 0 0 0 1px color-mix(in srgb, var(--nt-warn) 55%, transparent);
}

.lamp--warn .lamp__glyph {
  color: var(--nt-warn);
}

.lamp--block {
  border-color: var(--nt-danger);
  background: var(--nt-danger-soft);
}

.lamp--block:hover,
.lamp--block.active {
  background: color-mix(in srgb, var(--nt-danger) 20%, var(--nt-bg-2));
  border-color: var(--nt-danger);
  box-shadow: inset 0 0 0 1px color-mix(in srgb, var(--nt-danger) 60%, transparent);
}

.lamp--block .lamp__glyph {
  color: var(--nt-danger);
}

.lamp--unknown .lamp__glyph {
  color: var(--nt-text-3);
}

.lamp__glyph {
  flex-shrink: 0;
  font-size: var(--nt-fs-micro);
  font-weight: 700;
  line-height: 1;
}

.gate-pills--grid .lamp__glyph {
  font-size: var(--nt-fs-body);
  line-height: 1.1;
}

.lamp__name {
  font-size: var(--nt-fs-micro);
  line-height: 1;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
  max-width: 100%;
}

.gate-detail {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding-top: 4px;
  border-top: 1px solid var(--nt-border-0);
  font-size: var(--nt-fs-micro);
  line-height: 1.3;
  color: var(--nt-text-2);
}

.gate-detail__text {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.gate-detail__text strong {
  color: var(--nt-text-1);
}

.gate-link {
  flex-shrink: 0;
  min-height: 0;
  height: 20px;
  padding: 0 8px;
  border-radius: var(--nt-radius-pill);
  border: 1px solid var(--nt-accent-border);
  background: var(--nt-accent-soft);
  color: var(--nt-accent);
  font: inherit;
  font-size: var(--nt-fs-micro);
  line-height: 1;
  white-space: nowrap;
  cursor: pointer;
}

.gate-link:focus-visible {
  outline: none;
  box-shadow: 0 0 0 2px var(--nt-focus-ring);
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}
</style>
