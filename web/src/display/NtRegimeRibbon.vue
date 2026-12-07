<script setup lang="ts">
/**
 * 市场情绪气候仪（V2）：以 M02 规范五阶段（冰点 → 修复 → 升温 → 高潮 → 退潮）轨道
 * 直出「今日能不能做、建议仓位上限、涨跌广度与风控预算」。
 * 纯展示组件（禁引 store/router），严格遵循「没取到 ≠ 0」。
 */
import { computed } from 'vue'
import { SENTIMENT_STAGES, clock, phaseName, ratioPct } from '@/utils/format'

const props = defineProps<{
  phase: string
  positionScale: number | null
  up: number | null
  down: number | null
  brokenRate: number | null
  stale: boolean
  asOf: string
  ready: boolean
  buysToday: number | null
  buyLimit: string | null
  rejectedCount: number | null
  killActive: boolean
  usedPct: number | null
}>()

const noTape = computed(
  () => !props.ready || (props.up == null && props.down == null) || (props.up === 0 && props.down === 0),
)

const activeCode = computed(() => {
  if (noTape.value || !props.phase) return ''
  const upper = props.phase.toUpperCase()
  const hit = SENTIMENT_STAGES.find((s) => s.code === upper || s.label === props.phase)
  return hit?.code ?? ''
})

const breadthRatios = computed(() => {
  if (props.up == null || props.down == null) return { up: 0, down: 0 }
  const total = props.up + props.down
  if (total <= 0) return { up: 0, down: 0 }
  const upPct = Math.round((props.up / total) * 100)
  return { up: upPct, down: 100 - upPct }
})

const capText = computed(() => {
  if (props.positionScale == null) return '—'
  return `${Math.round(props.positionScale * 100)}%`
})

const pillText = computed(() => {
  if (noTape.value) return '无当日快照 · 谨慎观察'
  const label = phaseName(props.phase)
  return props.stale ? `${label} · 回退快照（陈旧）` : `${label}期 · 情绪驱动仓位`
})

const asOfLabel = computed(() => {
  if (!props.asOf) return '快照时点未知'
  return `快照 ${clock(props.asOf)}${props.stale ? ' · 陈旧' : ''}`
})
</script>

<template>
  <section class="regime-card" role="region" aria-label="市场情绪气候仪">
    <header class="regime-head">
      <div class="regime-title-group">
        <span class="regime-icon" aria-hidden="true">◎</span>
        <div>
          <div class="regime-title-row">
            <h2 class="regime-title">市场情绪气候仪</h2>
            <span class="regime-pill" :class="{ stale: noTape || stale }">{{ pillText }}</span>
          </div>
          <p class="regime-sub">情绪周期自动锚定仓位上限，避免逆周期情绪化追高</p>
        </div>
      </div>

      <div class="regime-meta">
        <span class="cap-readout">
          建议仓位上限
          <strong class="mono cap-num" :class="{ muted: positionScale == null }">{{ capText }}</strong>
          <template v-if="usedPct != null">
            <span class="used">（已用 {{ usedPct.toFixed(0) }}%）</span>
          </template>
        </span>
        <span class="asof mono">{{ asOfLabel }}</span>
      </div>
    </header>

    <div class="regime-body">
      <div class="orbital" role="list" aria-label="市场情绪五阶段">
        <div
          v-for="stage in SENTIMENT_STAGES"
          :key="stage.code"
          role="listitem"
          class="orbital__step"
          :class="{ active: activeCode === stage.code }"
        >
          <span class="orbital__label">{{ stage.label }}</span>
          <span class="orbital__scale mono">{{ Math.round(stage.scale * 100) }}%</span>
        </div>
      </div>

      <div class="tiles">
        <div class="tile">
          <span class="tile__label">涨跌广度</span>
          <div class="tile__val mono">
            <template v-if="up != null || down != null">
              <span class="up">▲{{ up ?? '—' }}</span>
              <span class="sep">/</span>
              <span class="down">▼{{ down ?? '—' }}</span>
            </template>
            <span v-else class="muted">— / —</span>
          </div>
          <div class="breadth-bar" aria-hidden="true">
            <span class="breadth-bar__up" :style="{ width: `${breadthRatios.up}%` }" />
            <span class="breadth-bar__dn" :style="{ width: `${breadthRatios.down}%` }" />
          </div>
        </div>

        <div class="tile">
          <span class="tile__label">炸板警戒</span>
          <div class="tile__val mono">{{ ready ? ratioPct(brokenRate) : '—' }}</div>
          <span class="tile__sub">{{ ready ? (stale ? '回退快照口径' : '全市场实时口径') : '快照未入库' }}</span>
        </div>

        <div class="tile">
          <span class="tile__label">日内风控预算</span>
          <div class="tile__val mono">买次 {{ buysToday ?? '—' }}/{{ buyLimit ?? '—' }}</div>
          <span class="tile__sub" :class="{ danger: killActive, ok: !killActive }">
            {{ killActive ? '急停已触发' : `拦截 ${rejectedCount ?? '—'} · 零熔断` }}
          </span>
        </div>
      </div>
    </div>
  </section>
</template>

<style scoped>
.regime-card {
  display: flex;
  flex-direction: column;
  gap: 12px;
  padding: 12px 16px;
  background: var(--nt-glass-sheen), var(--nt-data-bg);
  border: 1px solid var(--nt-glass-border);
  border-radius: var(--nt-radius-l);
  box-shadow: var(--nt-edge-light);
}

.regime-head {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 8px 16px;
}

.regime-title-group {
  display: flex;
  align-items: flex-start;
  gap: 12px;
  min-width: 0;
}

.regime-icon {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 32px;
  height: 32px;
  flex-shrink: 0;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-accent-border);
  background: var(--nt-accent-soft);
  color: var(--nt-accent);
  font-size: var(--nt-fs-num-lg);
  line-height: 1;
}

.regime-title-row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
}

.regime-title {
  margin: 0;
  font-size: var(--nt-fs-title);
  font-weight: 700;
  color: var(--nt-text-1);
}

.regime-pill {
  padding: 2px 8px;
  border-radius: var(--nt-radius-pill);
  border: 1px solid var(--nt-accent-border);
  background: var(--nt-accent-soft);
  color: var(--nt-accent);
  font-size: var(--nt-fs-caption);
  font-weight: 600;
}

.regime-pill.stale {
  border-color: var(--nt-warn);
  background: transparent;
  color: var(--nt-warn);
}

.regime-sub {
  margin: 2px 0 0;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.regime-meta {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: 8px 12px;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
}

.cap-num {
  margin-left: 4px;
  font-size: var(--nt-fs-num-lg);
  line-height: 1.15;
  letter-spacing: -0.02em;
  color: var(--nt-accent);
}

.cap-num.muted {
  color: var(--nt-text-3);
}

.used {
  color: var(--nt-text-3);
}

.asof {
  color: var(--nt-text-3);
}

.regime-body {
  display: grid;
  grid-template-columns: minmax(0, 1.05fr) minmax(0, 1fr);
  gap: 12px;
  align-items: stretch;
}

.orbital {
  display: grid;
  grid-template-columns: repeat(5, minmax(0, 1fr));
  gap: 8px;
}

.orbital__step {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 2px;
  padding: 8px 4px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-raised);
  color: var(--nt-text-2);
  transition: border-color var(--nt-transition), background var(--nt-transition);
}

.orbital__step.active {
  border-color: var(--nt-accent);
  background: linear-gradient(135deg, var(--nt-accent), var(--nt-accent-2));
  color: var(--nt-on-accent);
  font-weight: 700;
  box-shadow: var(--nt-glow-accent);
}

.orbital__label {
  font-size: var(--nt-fs-body);
  font-weight: 500;
}

.orbital__scale {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.orbital__step.active .orbital__scale {
  color: var(--nt-on-accent);
}

.tiles {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 8px;
}

.tile {
  display: flex;
  flex-direction: column;
  justify-content: space-between;
  gap: 4px;
  padding: 8px 12px;
  border-radius: var(--nt-radius-m);
  background: var(--nt-data-inset);
}

.tile__label {
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.tile__val {
  font-size: var(--nt-fs-panel);
  font-weight: 600;
  color: var(--nt-text-1);
}

.tile__sub {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.tile__sub.ok {
  color: var(--nt-success);
}

.tile__sub.danger {
  color: var(--nt-danger);
}

.up {
  color: var(--nt-up);
}

.down {
  color: var(--nt-down);
}

.sep,
.muted {
  color: var(--nt-text-3);
  margin: 0 2px;
}

.breadth-bar {
  display: flex;
  width: 100%;
  height: 5px;
  border-radius: var(--nt-radius-pill);
  overflow: hidden;
  background: var(--nt-bg-3);
}

.breadth-bar__up {
  background: var(--nt-up);
}

.breadth-bar__dn {
  background: var(--nt-down);
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

@media (max-width: 980px) {
  .regime-body {
    grid-template-columns: 1fr;
  }
}

@media (max-width: 600px) {
  .tiles {
    grid-template-columns: 1fr;
  }
}
</style>
