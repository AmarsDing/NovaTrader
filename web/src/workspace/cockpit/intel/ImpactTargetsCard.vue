<script setup lang="ts">
/** 今天受影响的行业与持仓。有实测幅度的排前面；需要动手的持仓排前面。 */
import type { ImpactEventRef, ImpactHolding, ImpactSector, ImpactToday } from '@/api/impact'
import NtBadge from '@/ui/NtBadge.vue'
import NtHint from '@/ui/NtHint.vue'
import EvidenceTag from './EvidenceTag.vue'
import { actionText, actionTone, dirClass, dirMark, dirWord, fmtRange, hasMagnitude, pct } from './impact-text'

defineProps<{ today: ImpactToday }>()
const emit = defineEmits<{ (e: 'select-event', ev: ImpactEventRef): void; (e: 'inspect-symbol', symbol: string): void }>()

const EXPOSURE_LABEL: Record<string, string> = {
  us_revenue: '对美收入',
  overseas_revenue: '海外收入',
  crude_cost: '原油成本',
  gold_revenue: '黄金收入',
  copper_cost: '铜成本',
  coal_cost: '煤炭成本',
  usd_debt: '美元负债',
}

function sectorTitle(s: ImpactSector): string {
  const ev = s.events[0]
  return [ev?.title, ev?.path, s.verified ? '传导方向有历史数据支持' : '传导方向为专家假设'].filter(Boolean).join('\n')
}

function holdingTitle(h: ImpactHolding): string {
  return h.impact?.decision?.reasons.join('；') ?? ''
}
</script>

<template>
  <section class="itc" aria-label="受影响的行业与持仓">
    <div class="itc__col">
      <header class="itc__head">
        <h3 class="itc__title">受影响的行业</h3>
        <NtHint text="由仍在生效的政策、地缘、商品与产业消息沿传导图推出。有历史样本的行业给出相对沪深 300 的预计幅度；其余只有专家假设的方向。" />
      </header>
      <p v-if="!today.sectors.length" class="itc__empty">目前没有消息指向具体行业。</p>
      <ul v-else class="itc__list">
        <li v-for="s in today.sectors" :key="s.key">
          <button type="button" class="itc__item" :title="sectorTitle(s)" :disabled="!s.events.length" @click="s.events[0] && emit('select-event', s.events[0])">
            <span :class="dirClass(s.direction)">{{ dirMark(s.direction) }}</span>
            <span class="itc__name">{{ s.name }}</span>
            <span class="itc__word">{{ dirWord(s.direction) }}</span>
            <EvidenceTag :bp="hasMagnitude(s.estimate, s.grade) ? s.estimate.meanBp : null" :grade="s.grade" :range="fmtRange(s.estimate?.predLo80, s.estimate?.predHi80)" />
          </button>
        </li>
      </ul>
    </div>

    <div class="itc__col">
      <header class="itc__head">
        <h3 class="itc__title">受影响的持仓</h3>
        <NtHint text="只给提示和建议，不会自动下单。硬风险（立案、退市等）优先于一切利好。" />
      </header>
      <p v-if="!today.holdings.length" class="itc__empty">你的持仓目前没有被点名，也不在受影响的行业里。</p>
      <ul v-else class="itc__list itc__list--hold">
        <li v-for="h in today.holdings" :key="h.symbol" class="itc__hold">
          <button type="button" class="itc__item" :title="h.symbol" @click="emit('inspect-symbol', h.symbol)">
            <span :class="dirClass(h.direction)">{{ dirMark(h.direction) }}</span>
            <span class="itc__name">{{ h.name }}</span>
            <EvidenceTag :bp="h.impact?.estimate?.meanBp ?? null" :range="fmtRange(h.impact?.estimate?.predLo80, h.impact?.estimate?.predHi80)" />
            <NtBadge :tone="actionTone(h.impact?.decision)" :title="holdingTitle(h)">{{ actionText(h.impact?.decision) }}</NtBadge>
          </button>
          <button v-if="h.events[0]" type="button" class="itc__why" :title="h.events[0].title" @click="emit('select-event', h.events[0])">
            {{ h.events[0].title || '查看原因' }}
          </button>
          <span v-for="e in h.exposures.slice(0, 2)" :key="e.type" class="itc__word" :title="e.source">
            {{ EXPOSURE_LABEL[e.type] ?? e.type }} {{ pct(e.value) }}
          </span>
        </li>
      </ul>
    </div>
  </section>
</template>

<style scoped>
.itc {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 16px;
  padding: 8px 12px 10px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-bg);
  min-width: 0;
  max-height: 264px;
}

.itc__col {
  display: flex;
  flex-direction: column;
  gap: 6px;
  min-width: 0;
  min-height: 0;
}

.itc__head {
  display: flex;
  align-items: center;
  gap: 8px;
  min-height: 26px;
  border-bottom: 1px solid var(--nt-border-0);
}

.itc__title {
  margin: 0;
  font-size: var(--nt-fs-body);
  font-weight: 600;
  color: var(--nt-text-1);
}

.itc__empty {
  margin: 0;
  padding: 10px 0;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
}

.itc__list {
  display: flex;
  flex-direction: column;
  gap: 2px;
  margin: 0;
  padding: 0;
  overflow-y: auto;
  list-style: none;
}

.itc__item {
  display: flex;
  align-items: center;
  gap: 8px;
  width: 100%;
  min-height: 28px;
  padding: 2px 6px;
  border: 0;
  border-radius: var(--nt-radius-s);
  background: none;
  color: var(--nt-text-1);
  font-family: var(--nt-font-sans);
  font-size: var(--nt-fs-caption);
  text-align: left;
  cursor: pointer;
}

.itc__item:disabled {
  cursor: default;
}

.itc__item:hover:not(:disabled) {
  background: var(--nt-row-hover);
}

.itc__item:focus-visible,
.itc__why:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 1px;
}

.itc__name {
  flex: 1 1 auto;
  min-width: 0;
  overflow: hidden;
  font-weight: 600;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.itc__word {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
  white-space: nowrap;
}

.itc__hold {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 0 10px;
  padding-bottom: 4px;
}

.itc__why {
  max-width: 100%;
  padding: 0 0 0 26px;
  border: 0;
  background: none;
  overflow: hidden;
  color: var(--nt-text-2);
  font-family: var(--nt-font-sans);
  font-size: var(--nt-fs-micro);
  text-align: left;
  text-overflow: ellipsis;
  white-space: nowrap;
  cursor: pointer;
}

.itc__why:hover {
  color: var(--nt-accent);
}

.is-up {
  color: var(--nt-up);
}

.is-down {
  color: var(--nt-down);
}

@media (max-width: 860px) {
  .itc {
    grid-template-columns: minmax(0, 1fr);
    max-height: none;
  }
}
</style>
