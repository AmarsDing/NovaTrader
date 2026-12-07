<script setup lang="ts">
/**
 * 市场情绪条（曜石 B3）：情绪周期五阶段 + 涨跌停 / 封板 / 涨跌家数 / 仓位上限 / 今日风控，一行读完。
 * 取代 NtRegimeRibbon 在作战中枢的位置（那个组件仍保留给其他视图）。
 * 纯展示组件（禁引 store/router），严格遵循「没取到 ≠ 0」：没有当日快照时整条写「—」并说明。
 */
import { computed } from 'vue'
import { SENTIMENT_STAGES, clock, phaseName } from '@/utils/format'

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
  usedPct: number | null
}>()

const noTape = computed(
  () => !props.ready || (props.up == null && props.down == null) || (props.up === 0 && props.down === 0),
)

const activeIndex = computed(() => {
  if (noTape.value || !props.phase) return -1
  const upper = props.phase.toUpperCase()
  return SENTIMENT_STAGES.findIndex((s) => s.code === upper || s.label === props.phase)
})

const phaseText = computed(() => {
  if (noTape.value) return '无当日快照'
  const label = phaseName(props.phase)
  return label === '—' ? '—' : `${label}期`
})

const capText = computed(() => (props.positionScale == null ? '—' : `${Math.round(props.positionScale * 100)}`))
const usedText = computed(() => (props.usedPct == null ? '—' : `${props.usedPct.toFixed(1)}%`))

const breadth = computed(() => {
  if (noTape.value || props.up == null || props.down == null) return null
  const total = props.up + props.down
  if (total <= 0) return null
  return { up: props.up, down: props.down }
})

const brokenText = computed(() =>
  noTape.value || props.brokenRate == null ? '—' : `${(props.brokenRate * 100).toFixed(1)}`,
)

const asOfText = computed(() => {
  if (!props.asOf) return '快照时点未知'
  return `快照 ${clock(props.asOf)}${props.stale ? ' · 陈旧' : ''}`
})
</script>

<template>
  <section class="regime" aria-label="市场情绪">
    <div class="cell cell--cycle">
      <div class="k">情绪周期</div>
      <div class="cycle-head">
        <strong :class="{ dim: noTape }">{{ phaseText }}</strong>
        <span class="k">仓位系数 <span class="mono t2">{{ positionScale == null ? '—' : positionScale.toFixed(2) }}</span></span>
      </div>
      <div class="cycle" role="img" :aria-label="noTape ? '没有当日情绪快照' : `情绪周期当前在${phaseText}`">
        <span
          v-for="(stage, index) in SENTIMENT_STAGES"
          :key="stage.code"
          class="cycle__seg"
          :class="{ past: activeIndex >= 0 && index < activeIndex, now: index === activeIndex }"
        >{{ stage.label }}</span>
      </div>
    </div>

    <div class="cell">
      <div class="k">涨跌家数</div>
      <div class="v">
        <template v-if="breadth">
          <span class="up">{{ breadth.up.toLocaleString('en-US') }}</span><small>:</small>
          <span class="down">{{ breadth.down.toLocaleString('en-US') }}</span>
        </template>
        <template v-else>—</template>
      </div>
      <div
        v-if="breadth"
        class="breadth"
        role="img"
        :aria-label="`上涨 ${breadth.up} 家，下跌 ${breadth.down} 家`"
        :style="{ '--u': breadth.up, '--d': breadth.down }"
      >
        <i class="b-up" /><i class="b-down" />
      </div>
      <div v-else class="s">{{ noTape ? '全市场快照未入库' : '涨跌家数未返回' }}</div>
    </div>

    <div class="cell">
      <div class="k">炸板率</div>
      <div class="v">{{ brokenText }}<small v-if="brokenText !== '—'">%</small></div>
      <div class="s">{{ asOfText }}</div>
    </div>

    <div class="cell">
      <div class="k">建议仓位上限</div>
      <div class="v accent">{{ capText }}<small v-if="capText !== '—'">%</small></div>
      <div class="s">已用 <span class="mono">{{ usedText }}</span></div>
    </div>

    <div class="cell">
      <div class="k">今日风控</div>
      <div class="v">
        买入 {{ buysToday ?? '—' }}<small>/ {{ buyLimit ?? '—' }}</small>
      </div>
      <div class="s">拦截 <span class="mono">{{ rejectedCount ?? '—' }}</span> 次</div>
    </div>
  </section>
</template>

<style scoped>
.regime {
  display: grid;
  grid-template-columns: minmax(240px, 1.6fr) repeat(4, minmax(112px, 1fr));
  min-width: 0;
}

.cell {
  min-width: 0;
  padding: 16px 20px;
}

.cell + .cell {
  border-left: 1px solid var(--nt-border-0);
}

.k {
  font-size: var(--nt-fs-caption);
  line-height: 16px;
  color: var(--nt-text-3);
  white-space: nowrap;
}

.v {
  margin-top: 4px;
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  font-size: var(--nt-fs-num-lg);
  line-height: 24px;
  font-weight: 500;
  letter-spacing: -0.02em;
  color: var(--nt-text-1);
  white-space: nowrap;
}

.v small {
  margin: 0 2px;
  font-family: var(--nt-font-sans);
  font-size: var(--nt-fs-caption);
  font-weight: 400;
  letter-spacing: 0;
  color: var(--nt-text-3);
}

.v.accent {
  color: var(--nt-accent);
}

.s {
  margin-top: 4px;
  font-size: var(--nt-fs-micro);
  line-height: 16px;
  color: var(--nt-text-3);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

.t2 {
  color: var(--nt-text-2);
}

.up {
  color: var(--nt-up);
}

.down {
  color: var(--nt-down);
}

.cycle-head {
  margin-top: 4px;
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 12px;
  white-space: nowrap;
}

.cycle-head strong {
  font-size: var(--nt-fs-panel);
  line-height: 24px;
  font-weight: 600;
  color: var(--nt-text-1);
}

.cycle-head strong.dim {
  color: var(--nt-text-3);
}

.cycle {
  margin-top: 8px;
  display: grid;
  grid-template-columns: repeat(5, minmax(0, 1fr));
  gap: 4px;
}

.cycle__seg {
  display: flex;
  flex-direction: column;
  gap: 8px;
  font-size: var(--nt-fs-micro);
  line-height: 16px;
  color: var(--nt-text-3);
  white-space: nowrap;
}

.cycle__seg::before {
  content: '';
  height: 4px;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-bg-3);
}

.cycle__seg.past::before {
  background: var(--nt-text-3);
}

.cycle__seg.now {
  color: var(--nt-text-1);
  font-weight: 600;
}

.cycle__seg.now::before {
  background: var(--nt-accent);
  box-shadow: var(--nt-glow-accent);
}

.breadth {
  margin-top: 12px;
  display: flex;
  gap: 2px;
  height: 4px;
}

.breadth i {
  border-radius: var(--nt-radius-pill);
}

.b-up {
  flex: var(--u);
  background: var(--nt-up);
}

.b-down {
  flex: var(--d);
  background: var(--nt-down);
}

@container deck-main (max-width: 880px) {
  .regime {
    grid-template-columns: repeat(4, minmax(0, 1fr));
  }

  .cell--cycle {
    grid-column: 1 / -1;
    border-bottom: 1px solid var(--nt-border-0);
  }

  .cell:nth-child(2) {
    border-left: 0;
  }
}

@container deck-main (max-width: 520px) {
  .regime {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }

  .cell:nth-child(4) {
    border-left: 0;
  }

  .cell:nth-child(n + 4) {
    border-top: 1px solid var(--nt-border-0);
  }
}
</style>
