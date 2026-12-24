<script setup lang="ts">
/**
 * 个股全景 · 我的：当前账本里这只票的持仓、今日委托与成交，叠加信号里的止损止盈。
 * 逐笔交易的历史指标（最大浮盈、最大浮亏、退出效率）在第二期交易日志上线后补到这里。
 */
import { computed, ref, watch } from 'vue'
import { getJournal, type JournalTrip } from '@/api/journal'
import { useAccountStore } from '@/stores/account'
import { useSignalsStore } from '@/stores/signals'
import { useTradeStore } from '@/stores/trade'
import { buildHoldingRows } from '@/view/deck-pulse'
import { clock, orderStatusLabel, pnlClass, price, ratioPct, sideLabel, signed } from '@/utils/format'

const props = defineProps<{ code: string }>()
const account = useAccountStore()
const trade = useTradeStore()
const signals = useSignalsStore()

const holding = computed(() => {
  const pos = account.positions.filter((p) => p.symbol === props.code)
  const plans = signals.items.map((s) => ({ symbol: s.symbol, side: s.side, stop: s.stop, take: s.take, time: s.time }))
  return buildHoldingRows(pos, plans)[0] ?? null
})
const orders = computed(() => trade.orders.filter((o) => o.symbol === props.code))
const fills = computed(() => trade.fills.filter((f) => f.symbol === props.code))

/* 这只票近 60 天的交易日志（业务深度方案第二期 N-01） */
const trips = ref<JournalTrip[]>([])
const tripState = ref<'loading' | 'ok' | 'error'>('loading')
watch(
  () => props.code,
  async (code) => {
    tripState.value = 'loading'
    try {
      const j = await getJournal(account.book === 'LIVE' ? 'LIVE' : 'SIM')
      trips.value = j.trips.filter((t) => t.symbol === code)
      tripState.value = 'ok'
    } catch {
      tripState.value = 'error'
    }
  },
  { immediate: true },
)
function pct(v: number | null): string {
  return v == null ? '—' : `${v > 0 ? '+' : ''}${ratioPct(v, 1)}`
}
</script>

<template>
  <div class="pano-root">
    <section class="pano-sec">
      <h3 class="pano-sec__t">持仓<span class="pano-meta">{{ account.book === 'LIVE' ? '实盘账户' : '模拟账户' }}</span></h3>
      <p v-if="!account.positionsOk" class="pano-muted">持仓还没核对</p>
      <p v-else-if="!holding" class="pano-muted">当前没有持有这只票</p>
      <dl v-else class="pano-kv">
        <div><dt>持有 / 可卖</dt><dd>{{ holding.quantity ?? '—' }} / {{ holding.available ?? '—' }}</dd></div>
        <div><dt>成本</dt><dd>{{ price(holding.avgCost) }}</dd></div>
        <div><dt>现价</dt><dd>{{ price(holding.lastPrice) }}</dd></div>
        <div><dt>浮动盈亏</dt><dd :class="pnlClass(holding.pnl)">{{ signed(holding.pnl) }}（{{ ratioPct(holding.pnlPct, 1) }}）</dd></div>
        <div><dt>止损</dt><dd :class="holding.stopHit ? 'danger' : ''">{{ price(holding.stop) }}<template v-if="holding.stopHit"> 已跌破</template></dd></div>
        <div><dt>止盈</dt><dd>{{ price(holding.take) }}</dd></div>
      </dl>
    </section>

    <section class="pano-sec">
      <h3 class="pano-sec__t">今日委托</h3>
      <p v-if="!orders.length" class="pano-muted">今天没有这只票的委托</p>
      <table v-else class="pano-tbl">
        <thead><tr><th>方向</th><th class="r">价格</th><th class="r">数量</th><th class="r">成交</th><th>状态</th><th>原因</th></tr></thead>
        <tbody>
          <tr v-for="o in orders" :key="o.id">
            <td :class="o.side === 'buy' ? 'up' : 'down'">{{ sideLabel(o.side) }}</td>
            <td class="r pano-mono">{{ price(o.price) }}</td>
            <td class="r pano-mono">{{ o.volume ?? '—' }}</td>
            <td class="r pano-mono">{{ o.filled ?? 0 }}</td>
            <td>{{ orderStatusLabel(o.status) }}</td>
            <td class="wrap">{{ o.reason || '—' }}</td>
          </tr>
        </tbody>
      </table>
    </section>

    <section class="pano-sec">
      <h3 class="pano-sec__t">今日成交</h3>
      <p v-if="!fills.length" class="pano-muted">今天没有这只票的成交</p>
      <table v-else class="pano-tbl">
        <thead><tr><th>时间</th><th>方向</th><th class="r">价格</th><th class="r">数量</th><th class="r">金额</th></tr></thead>
        <tbody>
          <tr v-for="f in fills" :key="f.id + f.time">
            <td class="pano-mono">{{ clock(f.time) }}</td>
            <td :class="f.side === 'buy' ? 'up' : 'down'">{{ sideLabel(f.side) }}</td>
            <td class="r pano-mono">{{ price(f.price) }}</td>
            <td class="r pano-mono">{{ f.qty ?? '—' }}</td>
            <td class="r pano-mono">{{ price(f.amount) }}</td>
          </tr>
        </tbody>
      </table>
    </section>

    <section class="pano-sec">
      <h3 class="pano-sec__t">我在这只票上的交易<span class="pano-meta">近 60 天</span></h3>
      <p v-if="tripState === 'loading'" class="pano-muted">读取中</p>
      <p v-else-if="tripState === 'error'" class="pano-muted">交易日志没有返回</p>
      <p v-else-if="!trips.length" class="pano-muted">近 60 天没有交易过这只票</p>
      <table v-else class="pano-tbl">
        <thead><tr><th>开仓</th><th>平仓</th><th class="r">买入均价</th><th class="r">盈亏</th><th class="r">最大浮盈</th><th class="r">最大浮亏</th><th class="r">退出效率</th></tr></thead>
        <tbody>
          <tr v-for="t in trips" :key="t.openAt">
            <td class="pano-mono">{{ t.openAt.slice(0, 10) }}</td>
            <td class="pano-mono">{{ t.status === 'open' ? '持仓中' : t.closeAt.slice(0, 10) }}</td>
            <td class="r pano-mono">{{ price(t.avgEntry) }}</td>
            <td class="r pano-mono" :class="pnlClass(t.pnl)">{{ pct(t.pnlPct) }}</td>
            <td class="r pano-mono up">{{ pct(t.mfe) }}</td>
            <td class="r pano-mono down">{{ pct(t.mae) }}</td>
            <td class="r pano-mono">{{ ratioPct(t.exitEff, 0) }}</td>
          </tr>
        </tbody>
      </table>
    </section>
  </div>
</template>

<style scoped>
.up {
  color: var(--nt-up);
}

.down {
  color: var(--nt-down);
}

.danger {
  color: var(--nt-danger);
}
</style>
