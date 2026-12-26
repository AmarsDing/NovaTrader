<script setup lang="ts">
/** 个股影子评分：最近一次收盘打分排在第几档。只供参考，不拦截、不改变选股和下单。 */
import { computed, ref, watch } from 'vue'
import { getStockShadow, type StockShadow } from '@/api/factor-shadow'
import NtBadge from '@/ui/NtBadge.vue'
import NtHint from '@/ui/NtHint.vue'
import { withOfflineSettlement } from '@/utils/offline-guard'
import { can } from '@/utils/product'
import { normalizeCode } from '@/utils/symbol'

const props = defineProps<{ code: string }>()

const item = ref<StockShadow | null>(null)
const state = ref<'loading' | 'ok' | 'error'>('loading')
const open = ref(false)
let seq = 0

watch(
  () => props.code,
  async (code) => {
    if (!code || !can('stock_signals')) return
    const my = ++seq
    state.value = 'loading'
    item.value = null
    const r = await withOfflineSettlement((signal) => getStockShadow(normalizeCode(code), { signal }), { fastFailIfOffline: false })
    if (my !== seq) return
    if (r.ok) item.value = r.data
    state.value = r.ok ? 'ok' : 'error'
  },
  { immediate: true },
)

const contrib = computed(() => [...(item.value?.contrib ?? [])].sort((a, b) => (a.value ?? 0) - (b.value ?? 0)))
const signed = (v: number | null): string => (v == null ? '—' : `${v > 0 ? '+' : ''}${v.toFixed(2)}`)
</script>

<template>
  <section v-if="can('stock_signals')" class="pano-sec" data-testid="stock-factor-shadow">
    <h3 class="pano-sec__t">
      影子评分
      <NtHint :text="`日线多因子方案每天收盘后给全市场打分，只做记录。${item?.headline ?? ''}成绩见「复盘与绩效 · 样本外与演化」。`" />
      <span v-if="item?.day" class="pano-meta">{{ item.day }} 收盘</span>
    </h3>
    <p v-if="state === 'loading'" class="pano-muted">读取中</p>
    <p v-else-if="state === 'error'" class="pano-muted">影子评分没有返回</p>
    <template v-else-if="item">
      <p class="pfs__line">
        <NtBadge v-if="item.status === 'ok'" :tone="item.lowest ? 'warn' : 'neutral'">第 {{ item.bucket ?? '—' }} / {{ item.buckets ?? '—' }} 档</NtBadge>
        <span>{{ item.text }}</span>
        <button v-if="contrib.length" type="button" class="nd-link" :aria-expanded="open" @click="open = !open">{{ open ? '收起' : '看各因子贡献' }}</button>
      </p>
      <table v-if="open && contrib.length" class="pano-tbl">
        <thead>
          <tr><th>因子</th><th class="r">对分数的贡献</th></tr>
        </thead>
        <tbody>
          <tr v-for="c in contrib" :key="c.key">
            <td>{{ c.label || c.key }}</td>
            <td class="r pano-mono">{{ signed(c.value) }}</td>
          </tr>
        </tbody>
      </table>
    </template>
  </section>
</template>

<style scoped>
.pfs__line {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  margin: 0;
}
</style>
