<script setup lang="ts">
/** 事件 → 行业 → 个股。实线为有本地历史数据支持的传导，虚线为专家假设。 */
import type { ImpactChain } from '@/api/impact'
import EvidenceTag from './EvidenceTag.vue'
import { dirClass, dirMark, dirWord, fmtRange } from './impact-text'

defineProps<{ chain: ImpactChain }>()
const emit = defineEmits<{ (e: 'inspect-symbol', symbol: string): void }>()

const ROLE: Record<string, string> = { holding: '你持有', leader: '领涨', core: '中军', direct: '被点名' }
</script>

<template>
  <div class="ecv">
    <div class="ecv__root">
      <span class="ecv__k">事件</span>
      <strong>{{ chain.title || '（无标题）' }}</strong>
      <span v-if="chain.assessment?.mechanism" class="ecv__why">{{ chain.assessment.mechanism }}</span>
    </div>
    <ul class="ecv__branches">
      <li v-if="chain.stocks.length" class="ecv__branch is-solid">
        <span class="ecv__node">直接点名</span>
        <span class="ecv__stocks">
          <button v-for="s in chain.stocks" :key="s.symbol" type="button" class="ecv__stock" :class="{ 'is-held': s.role === 'holding' }" @click="emit('inspect-symbol', s.symbol)">
            {{ s.name }}<small>{{ ROLE[s.role] ?? '' }}</small>
          </button>
        </span>
      </li>
      <li v-for="s in chain.sectors" :key="s.code" class="ecv__branch" :class="s.verified ? 'is-solid' : 'is-dashed'">
        <span class="ecv__node" :title="s.path">
          <span :class="dirClass(s.direction)" :aria-label="dirWord(s.direction)">{{ dirMark(s.direction) }}</span>
          {{ s.name }}
          <EvidenceTag :bp="s.remaining?.meanBp ?? null" :range="fmtRange(s.remaining?.predLo80, s.remaining?.predHi80)" />
        </span>
        <span class="ecv__stocks">
          <button v-for="x in s.stocks" :key="x.symbol" type="button" class="ecv__stock" :class="{ 'is-held': x.role === 'holding' }" @click="emit('inspect-symbol', x.symbol)">
            {{ x.name }}<small>{{ ROLE[x.role] ?? '' }}</small>
          </button>
          <span v-if="!s.stocks.length" class="ecv__none">没有你的持仓，也没有近期龙头记录</span>
        </span>
      </li>
    </ul>
    <p v-if="!chain.stocks.length && !chain.sectors.length" class="ecv__none">没有推出受影响的行业或个股。</p>
    <p v-else class="ecv__legend"><i class="is-solid" aria-hidden="true" />有历史数据支持<i class="is-dashed" aria-hidden="true" />专家假设<template v-if="chain.hidden">；另有 {{ chain.hidden }} 个行业影响更弱，未列出</template></p>
  </div>
</template>

<style scoped>
.ecv {
  display: flex;
  flex-direction: column;
  gap: 6px;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-1);
}

.ecv__root {
  display: flex;
  flex-direction: column;
  gap: 2px;
  padding: 8px 10px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-inset);
}

.ecv__k,
.ecv__why,
.ecv__none,
.ecv__legend {
  color: var(--nt-text-2);
  font-size: var(--nt-fs-micro);
}

.ecv__branches {
  margin: 0 0 0 14px;
  padding: 0;
  list-style: none;
}

/* 左侧竖线 + 横向短线连成树枝；最后一枝的竖线只画到自己。 */
.ecv__branch {
  --line: 1px solid var(--nt-text-3);
  position: relative;
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 4px 12px;
  padding: 6px 0 6px 22px;
}

.ecv__branch.is-dashed {
  --line: 1px dashed var(--nt-text-3);
}

.ecv__branch::before {
  position: absolute;
  top: 0;
  bottom: 0;
  left: 0;
  border-left: 1px solid var(--nt-border-2);
  content: '';
}

.ecv__branch:last-child::before {
  bottom: calc(100% - 20px);
}

.ecv__branch::after {
  position: absolute;
  top: 20px;
  left: 0;
  width: 16px;
  border-top: var(--line);
  content: '';
}

.ecv__node {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-width: 190px;
  min-height: 28px;
  font-weight: 600;
}

.ecv__stocks {
  display: inline-flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px;
}

.ecv__stock {
  display: inline-flex;
  align-items: baseline;
  gap: 4px;
  min-height: 24px;
  padding: 2px 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-bg-2);
  color: var(--nt-text-1);
  font-family: var(--nt-font-sans);
  font-size: var(--nt-fs-caption);
  cursor: pointer;
}

.ecv__stock small {
  color: var(--nt-text-2);
  font-size: var(--nt-fs-micro);
}

.ecv__stock.is-held {
  border-color: var(--nt-accent-border);
}

.ecv__stock:hover {
  border-color: var(--nt-accent);
}

.ecv__stock:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 1px;
}

.ecv__legend {
  display: flex;
  align-items: center;
  gap: 6px;
  margin: 0;
}

.ecv__legend i {
  width: 18px;
  border-top: 1px solid var(--nt-text-3);
}

.ecv__legend i.is-dashed {
  margin-left: 8px;
  border-top-style: dashed;
}

.is-up {
  color: var(--nt-up);
}

.is-down {
  color: var(--nt-down);
}
</style>
