<script setup lang="ts">
/**
 * 作战航道 · 首行区（今日盈亏 + 今日交易链路 NtChainSpine）。
 * 严守「没取到 ≠ 0」：账户未核对时不渲染旧数字，缺失项统一以「—」呈现。
 */
import type { DayPnl } from '@/api/trade'
import NtChainSpine, { type ChainNode } from '@/display/NtChainSpine.vue'
import NtHint from '@/ui/NtHint.vue'
import { amount, pnlClass, signed } from '@/utils/format'

defineProps<{
  book: string
  accountOk: boolean
  heroLabel: string
  heroPnl: number | null
  realized: number | null
  unrealized: number | null
  equity: number | null
  cash: number | null
  daySplitOk: boolean
  daySplit: DayPnl | null
  spineNodes: ChainNode[]
  verdict: { tone: 'block' | 'ok'; label: string }
  gapWarnings: string[]
  gapBlockers: string[]
  asOfText: string
  focused?: boolean
}>()

const emit = defineEmits<{
  (e: 'select-node', id: string): void
}>()
</script>

<template>
  <div class="hero-row" :class="{ 'is-session-focus': focused }">
    <div class="hero">
      <div class="hero__label">
        <span>{{ heroLabel }}</span>
        <span class="nd-tag">{{ book === 'LIVE' ? '实盘账户' : '模拟账户' }}</span>
      </div>
      <div class="hero__value mono" :class="heroPnl != null ? pnlClass(heroPnl) : 'dim'">
        {{ signed(heroPnl) }}
      </div>
      <div v-if="daySplitOk && daySplit" class="hero__sub">
        <span>
          今日已实现
          <span class="mono" :class="pnlClass(daySplit.realized)">{{ signed(daySplit.realized) }}</span>
        </span>
        <span>
          今日浮动
          <span class="mono" :class="pnlClass(daySplit.floating)">{{ signed(daySplit.floating) }}</span>
        </span>
        <span>
          费用
          <span class="mono">{{ daySplit.fees != null ? amount(daySplit.fees) : '—' }}</span>
        </span>
        <NtHint
          text="今日盈亏 = 今日已实现 + 今日浮动 − 费用。已实现按卖出时均价成本计算；浮动取持仓日初标价至现价变动；日初权益未锁定时浮动显「—」。"
        />
      </div>
      <div v-else class="hero__sub">
        <span>累计已实现 <span class="mono">{{ accountOk ? signed(realized) : '—' }}</span></span>
        <span>持仓浮动 <span class="mono">{{ accountOk ? signed(unrealized) : '—' }}</span></span>
      </div>
      <div class="hero__sub">
        <span>权益 <span class="mono">{{ accountOk ? amount(equity) : '—' }}</span></span>
        <span>可用 <span class="mono">{{ accountOk ? amount(cash) : '—' }}</span></span>
        <span v-if="daySplitOk">累计已实现 <span class="mono">{{ signed(realized) }}</span></span>
      </div>
      <p v-if="!accountOk" class="hero__hint">账户待核对，不显示旧数字</p>
    </div>

    <NtChainSpine
      class="hero-row__spine"
      :nodes="spineNodes"
      :verdict="verdict"
      :warnings="gapWarnings"
      :blockers="gapBlockers"
      :as-of="asOfText"
      @select="(id) => emit('select-node', id)"
    />
  </div>
</template>

<style scoped>
.hero-row {
  display: grid;
  grid-template-columns: minmax(220px, 280px) minmax(0, 1fr);
  gap: 28px;
  padding: 16px var(--nt-gutter, 20px);
  transition: box-shadow var(--nt-transition);
}

.hero-row.is-session-focus {
  box-shadow: inset 3px 0 0 var(--nt-accent);
  background: color-mix(in srgb, var(--nt-accent) 3%, transparent);
}

.hero {
  min-width: 0;
}

.hero__label {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: var(--nt-fs-caption);
  line-height: 20px;
  color: var(--nt-text-2);
}

.hero__value {
  margin-top: 4px;
  font-family: var(--nt-font-display, var(--nt-font-sans));
  font-size: var(--nt-fs-display, 40px);
  line-height: 44px;
  font-weight: 600;
  letter-spacing: -0.03em;
  color: var(--nt-text-0);
  white-space: nowrap;
}

.hero__value.dim {
  color: var(--nt-text-3);
}

.hero__value.up {
  color: var(--nt-up);
}

.hero__value.down {
  color: var(--nt-down);
}

.hero__sub {
  margin-top: 8px;
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 4px 16px;
  font-size: var(--nt-fs-caption);
  line-height: 16px;
  color: var(--nt-text-3);
}

.hero__sub .mono {
  margin-left: 4px;
  color: var(--nt-text-2);
}

.hero__sub .up {
  color: var(--nt-up);
}

.hero__sub .down {
  color: var(--nt-down);
}

.hero__hint {
  margin: 8px 0 0;
  font-size: var(--nt-fs-micro);
  color: var(--nt-warn);
}

.hero-row__spine {
  min-width: 0;
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

@container deck-main (max-width: 760px) {
  .hero-row {
    grid-template-columns: minmax(0, 1fr);
    gap: 16px;
  }
}
</style>
