<script setup lang="ts">
/**
 * 情报与追踪 ·「席位追踪」区块（业务深度方案第一期 D6，2026-12-07）：龙虎榜活跃席位近 60 个交易日的
 * 上榜次数与次日、5 日胜率和平均收益。全市场口径，按上榜次数排序，样本少于 30 标「样本不足」。
 */
import { computed, onMounted, ref } from 'vue'
import { getSeatStats, type SeatStatsReply } from '@/api/market'
import NtHint from '@/ui/NtHint.vue'
import { pnlClass, ratioPct } from '@/utils/format'

const data = ref<SeatStatsReply | null>(null)
const state = ref<'loading' | 'ok' | 'error'>('loading')

onMounted(async () => {
  try {
    data.value = await getSeatStats('', 30)
    state.value = 'ok'
  } catch {
    state.value = 'error'
  }
})

const rows = computed(() => [...(data.value?.rows ?? [])].sort((a, b) => b.sample - a.sample).slice(0, 12))
/** 席位名去掉公司后缀，留下能区分营业部的部分；完整名放在悬停提示里 */
function shortSeat(name: string): string {
  return name
    .replace(/证券股份有限公司|证券有限责任公司|证券有限公司/g, '证券')
    .replace(/股份有限公司|有限责任公司|有限公司/g, '')
    .replace(/证券营业部$/, '营业部')
}
function signedPct(v: number | null): string {
  return v == null ? '—' : `${v > 0 ? '+' : ''}${ratioPct(v, 1)}`
}
</script>

<template>
  <section class="nd-sec" aria-label="席位追踪">
    <header class="nd-sec__head">
      <h2 class="nd-sec__title">席位追踪</h2>
      <NtHint text="龙虎榜席位近 60 个交易日的表现：上榜次数，以及上榜股次日（T+1）和 5 日（T+5）的胜率与平均收益。全市场口径，不按个股拆分。样本少于 30 次只作参考。" />
      <span v-if="data?.tradeDate" class="nd-sec__hint nd-mono">截至 {{ data.tradeDate }}</span>
    </header>
    <p v-if="state === 'loading'" class="nd-blank">读取中</p>
    <p v-else-if="state === 'error'" class="nd-blank">席位统计没有返回。</p>
    <p v-else-if="!data?.found || !rows.length" class="nd-blank">这个交易日没有席位统计（龙虎榜为空或任务还没跑）。</p>
    <table v-else class="nd-tbl">
      <thead>
        <tr><th scope="col">席位</th><th scope="col" class="r">上榜</th><th scope="col" class="r">T+1 胜率</th><th scope="col" class="r">T+1 均</th><th scope="col" class="r">T+5 胜率</th></tr>
      </thead>
      <tbody>
        <tr v-for="r in rows" :key="r.seat">
          <td class="seat" :title="r.seat">{{ shortSeat(r.seat) }}</td>
          <td class="r nd-mono">{{ r.sample }}<span v-if="r.sample < 30" class="t3">*</span></td>
          <td class="r nd-mono">{{ ratioPct(r.winRateT1, 0) }}</td>
          <td class="r nd-mono" :class="pnlClass(r.avgRetT1)">{{ signedPct(r.avgRetT1) }}</td>
          <td class="r nd-mono">{{ r.sampleT5 ? ratioPct(r.winRateT5, 0) : '—' }}</td>
        </tr>
      </tbody>
    </table>
    <p v-if="rows.some((r) => r.sample < 30)" class="nd-blank foot">* 样本不足 30 次</p>
  </section>
</template>

<style scoped>
.seat {
  max-width: 180px;
  overflow: hidden;
  text-overflow: ellipsis;
}

.t3 {
  color: var(--nt-text-3);
}

.foot {
  padding-top: 4px;
}

.up {
  color: var(--nt-up);
}

.down {
  color: var(--nt-down);
}
</style>
