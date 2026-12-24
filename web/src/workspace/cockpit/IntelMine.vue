<script setup lang="ts">
/**
 * 情报与追踪 ·「和我有关」区块（业务深度方案第一期 D6，2026-12-07）：持仓与关注池里每只票的最新情报，
 * 按时间倒序合成一条流，每条可直接看个股全景或问智脑。最多取 8 只票、每只最近 6 条。
 * 「加关注」写的是本机的关注池租约（owner = desk），与「自选扫描」面板同一口径。
 */
import { computed, onMounted, ref } from 'vue'
import { timeline } from '@/api/intel'
import type { IntelItem } from '@/api/types/intel'
import { getWatchlist } from '@/api/market'
import SymbolName from '@/display/SymbolName.vue'
import NtHint from '@/ui/NtHint.vue'
import { useAccountStore } from '@/stores/account'
import { useAiRequestStore } from '@/stores/ai-request'
import { useF10Store } from '@/stores/f10'
import { clock, intelKindLabel } from '@/utils/format'
import { formatDate } from '@/utils/time'

const account = useAccountStore()
const ai = useAiRequestStore()
const f10 = useF10Store()

interface Row extends IntelItem {
  symbol: string
  holding: boolean
}

const rows = ref<Row[]>([])
const watch = ref<string[]>([])
const state = ref<'loading' | 'ok' | 'error'>('loading')
const only = ref<'all' | 'holding' | 'watch'>('all')
const MAX_SYMBOLS = 8

async function load() {
  state.value = 'loading'
  let watchSyms: string[]
  try {
    const leases = await getWatchlist()
    watchSyms = [...new Set(leases.flatMap((l) => l.symbols))]
  } catch {
    watchSyms = []
  }
  watch.value = watchSyms
  const holdings = account.positions.map((p) => p.symbol)
  const syms = [...new Set([...holdings, ...watchSyms])].slice(0, MAX_SYMBOLS)
  if (!syms.length) {
    rows.value = []
    state.value = 'ok'
    return
  }
  const res = await Promise.allSettled(syms.map((s) => timeline(s)))
  const out: Row[] = []
  res.forEach((r, i) => {
    if (r.status !== 'fulfilled') return
    for (const it of r.value.items.slice(0, 6)) out.push({ ...it, symbol: syms[i]!, holding: holdings.includes(syms[i]!) })
  })
  rows.value = out.sort((a, b) => String(b.time).localeCompare(String(a.time)))
  state.value = res.every((r) => r.status === 'rejected') ? 'error' : 'ok'
}

onMounted(load)

const shown = computed(() => rows.value.filter((r) => (only.value === 'all' ? true : only.value === 'holding' ? r.holding : !r.holding)).slice(0, 20))
const today = formatDate(new Date())
function when(t: string): string {
  return formatDate(t) === today ? clock(t) : formatDate(t).slice(5)
}
function tone(s: number | null): string {
  if (s == null) return ''
  return s > 0.2 ? 'nd-tag--up' : s < -0.2 ? 'nd-tag--down' : ''
}
</script>

<template>
  <section class="nd-sec" aria-label="和我有关">
    <header class="nd-sec__head">
      <h2 class="nd-sec__title">和我有关</h2>
      <NtHint text="持仓和关注池里的票最近的情报，按时间倒序。最多取 8 只票，每只最近 6 条。情绪偏多标红、偏空标绿。点「全景」看这只票的盘面、资金、基本面。" />
      <span class="nd-sec__hint">持仓 {{ account.positions.length }} · 关注 {{ watch.length }}</span>
      <button type="button" class="nd-link nd-link--ai" @click="ai.ask('mine', '', [...new Set(rows.map((r) => r.symbol))].join('、'))">让智脑汇总</button>
      <div class="nd-sec__meta">
        <div class="nd-seg" role="group" aria-label="范围">
          <button type="button" class="nd-seg__btn" :aria-pressed="only === 'all'" @click="only = 'all'">全部</button>
          <button type="button" class="nd-seg__btn" :aria-pressed="only === 'holding'" @click="only = 'holding'">持仓</button>
          <button type="button" class="nd-seg__btn" :aria-pressed="only === 'watch'" @click="only = 'watch'">关注</button>
        </div>
        <button type="button" class="nd-link" @click="load">刷新</button>
      </div>
    </header>
    <p v-if="state === 'loading'" class="nd-blank">读取中</p>
    <p v-else-if="state === 'error'" class="nd-blank">情报没有返回。</p>
    <p v-else-if="!rows.length" class="nd-blank">持仓和关注池里的票最近没有情报（或者还没有持仓与关注）。</p>
    <table v-else class="nd-tbl">
      <thead>
        <tr><th scope="col">时间</th><th scope="col">标的</th><th scope="col">情报</th><th scope="col">类别</th><th scope="col" class="r">操作</th></tr>
      </thead>
      <tbody>
        <tr v-for="r in shown" :key="r.symbol + (r.id || r.time + r.title)">
          <td class="nd-mono t3">{{ when(r.time) }}</td>
          <td>
            <SymbolName :code="r.symbol" mode="inline" :clickable="false" />
            <span v-if="r.holding" class="nd-tag nd-tag--accent tag-s">持仓</span>
          </td>
          <td class="wrap">
            <span v-if="r.importance != null && r.importance >= 4" class="nd-tag nd-tag--warn tag-s">P{{ r.importance }}</span>
            {{ r.title }}
          </td>
          <td><span class="nd-tag" :class="tone(r.sentiment)">{{ intelKindLabel(r.kind) }}</span></td>
          <td class="r">
            <span class="acts">
              <button type="button" class="nd-link" @click="f10.openFor(r.symbol, 'quote')">全景</button>
              <button type="button" class="nd-link nd-link--ai" title="事件推演：这条消息可能影响谁" @click="ai.ask('event', r.symbol, r.title)">推演</button>
            </span>
          </td>
        </tr>
      </tbody>
    </table>
  </section>
</template>

<style scoped>
.t3 {
  color: var(--nt-text-3);
}

.tag-s {
  height: 16px;
  margin-left: 4px;
  padding: 0 4px;
}

.acts {
  display: inline-flex;
  gap: 12px;
}
</style>
