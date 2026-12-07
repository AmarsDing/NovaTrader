<script setup lang="ts">
/**
 * 紧凑 5 道风控硬闸门灯带（V2）：
 * 取代旧版挤占 70% 下单区高度的巨型阻塞卡片；每道闸门 1 枚状态灯，点击展开精确规则原因与跳转入口。
 */
import { computed, ref } from 'vue'

export interface RiskGateLamp {
  id: string
  name: string
  status: 'ok' | 'warn' | 'block' | 'unknown'
  detail: string
  panel?: string
}

const props = defineProps<{
  gates: RiskGateLamp[]
}>()

const emit = defineEmits<{ (e: 'inspect', panel: string): void }>()

const activeId = ref('')

const activeGate = computed<RiskGateLamp | null>(() => {
  if (activeId.value) return props.gates.find((g) => g.id === activeId.value) ?? null
  return props.gates.find((g) => g.status === 'block') ?? props.gates.find((g) => g.status === 'warn') ?? props.gates[0] ?? null
})

function glyph(status: RiskGateLamp['status']): string {
  if (status === 'ok') return '✓'
  if (status === 'block') return '✕'
  if (status === 'warn') return '!'
  return '—'
}
</script>

<template>
  <div class="gate-box">
    <div class="gate-head">
      <span class="gate-title">5 道风控硬闸门</span>
      <span class="gate-hint">点灯位查阈值</span>
    </div>

    <div class="gate-grid">
      <button
        v-for="gate in gates"
        :key="gate.id"
        type="button"
        class="lamp"
        :class="[`lamp--${gate.status}`, { active: activeGate?.id === gate.id }]"
        @click="activeId = gate.id"
      >
        <span class="lamp__glyph mono">{{ glyph(gate.status) }}</span>
        <span class="lamp__name">{{ gate.name }}</span>
      </button>
    </div>

    <div v-if="activeGate" class="gate-detail">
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
  padding: 12px 12px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-bg);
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

.gate-grid {
  display: grid;
  grid-template-columns: repeat(5, minmax(0, 1fr));
  gap: 8px;
}

.lamp {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 2px;
  padding: 8px 4px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-inset);
  color: var(--nt-text-2);
  font: inherit;
  cursor: pointer;
  transition: border-color var(--nt-transition), background var(--nt-transition);
}

.lamp.active {
  background: var(--nt-bg-3);
}

.lamp--ok {
  border-color: var(--nt-success);
}

.lamp--ok .lamp__glyph {
  color: var(--nt-success);
}

.lamp--warn {
  border-color: var(--nt-warn);
}

.lamp--warn .lamp__glyph {
  color: var(--nt-warn);
}

.lamp--block {
  border-color: var(--nt-danger);
}

.lamp--block .lamp__glyph {
  color: var(--nt-danger);
}

.lamp--unknown .lamp__glyph {
  color: var(--nt-text-3);
}

.lamp__glyph {
  font-size: var(--nt-fs-body);
  font-weight: 700;
  line-height: 1.1;
}

.lamp__name {
  font-size: var(--nt-fs-micro);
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
  padding-top: 8px;
  border-top: 1px solid var(--nt-border-1);
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
}

.gate-detail__text strong {
  color: var(--nt-text-1);
}

.gate-link {
  flex-shrink: 0;
  padding: 2px 8px;
  border-radius: var(--nt-radius-pill);
  border: 1px solid var(--nt-accent-border);
  background: var(--nt-accent-soft);
  color: var(--nt-accent);
  font: inherit;
  font-size: var(--nt-fs-micro);
  cursor: pointer;
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}
</style>
