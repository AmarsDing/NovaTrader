<script setup lang="ts">
/**
 * 个股全景 · 我的：当前账本里这只票的持仓、今日委托与成交、近 60 天交易日志。
 * - 全量使用 normalizeCode（sameSymbol）比对，避免裸六位与全码漏匹配；
 * - 3 位小数 price(val, code) 适配 ETF/可转债；
 * - 支持在途委托一键撤单与持仓快捷加/减仓预填（严守 autoExecute: false，绝不自动报单）。
 */
import { computed, ref, watch } from 'vue'
import { getJournal, type JournalTrip } from '@/api/journal'
import { useAccountStore } from '@/stores/account'
import { useAuthStore } from '@/stores/auth'
import { useF10Store } from '@/stores/f10'
import { useSignalsStore } from '@/stores/signals'
import { useSymbolStore } from '@/stores/symbol'
import { useTradeStore } from '@/stores/trade'
import NtButton from '@/ui/NtButton.vue'
import { useToast } from '@/ui/useToast'
import { buildHoldingRows } from '@/view/deck-pulse'
import { sameSymbol } from '@/view/panorama'
import {
  canCancelOrder,
  clock,
  messageOf,
  orderStatusLabel,
  pnlClass,
  price,
  ratioPct,
  sideLabel,
  signed,
} from '@/utils/format'
import { withOfflineSettlement } from '@/utils/offline-guard'
import { normalizeCode } from '@/utils/symbol'

const props = defineProps<{ code: string }>()
const account = useAccountStore()
const auth = useAuthStore()
const trade = useTradeStore()
const signals = useSignalsStore()
const symbolStore = useSymbolStore()
const f10 = useF10Store()
const toast = useToast()

const normCode = computed(() => normalizeCode(props.code))

const holding = computed(() => {
  const pos = account.positions.filter((p) => sameSymbol(p.symbol, normCode.value))
  const plans = signals.items.map((s) => ({
    symbol: normalizeCode(s.symbol),
    side: s.side,
    stop: s.stop,
    take: s.take,
    time: s.time,
  }))
  const normalizedPos = pos.map((p) => ({ ...p, symbol: normalizeCode(p.symbol) }))
  return buildHoldingRows(normalizedPos, plans)[0] ?? null
})
const orders = computed(() => trade.orders.filter((o) => sameSymbol(o.symbol, normCode.value)))
const fills = computed(() => trade.fills.filter((f) => sameSymbol(f.symbol, normCode.value)))

const cancelingId = ref('')

async function onCancel(orderId: string, orderPrice: number | null) {
  if (auth.isViewer() || !orderId || cancelingId.value) return
  cancelingId.value = orderId
  try {
    await trade.cancel(account.book || 'SIM', orderId)
    toast.success('已发起撤单', `${normCode.value} @ ${price(orderPrice, normCode.value)}`)
  } catch (err) {
    toast.error('撤单失败', messageOf(err))
  } finally {
    cancelingId.value = ''
  }
}

function prefillFromHolding(side: 'buy' | 'sell') {
  const sym = normCode.value
  if (!sym) return
  symbolStore.setSymbol(sym, 'pano-mine')
  const refPrice = holding.value?.lastPrice ?? holding.value?.avgCost ?? undefined
  const detail = {
    symbol: sym,
    side,
    price: refPrice,
    entryPrice: refPrice ?? null,
    stopLoss: holding.value?.stop ?? null,
    takeProfit: holding.value?.take ?? null,
    triggerTrial: true,
    readOnlyPrefill: true,
    autoExecute: false as const,
    source: 'pano-mine',
  }
  window.dispatchEvent(new CustomEvent('nt:quick-price', { detail }))
  window.dispatchEvent(new CustomEvent('nt:prefill-order-trial', { detail }))
  toast.info(side === 'sell' ? '已预填减仓试算' : '已预填加仓试算', `${sym}（仅预填，绝不自动报单）`)
  f10.close()
}

/* 这只票近 60 天的交易日志 */
const trips = ref<JournalTrip[]>([])
const tripState = ref<'loading' | 'ok' | 'error'>('loading')
let tripSeq = 0

watch(
  () => props.code,
  async (code) => {
    if (!code) return
    const my = ++tripSeq
    tripState.value = 'loading'
    const book = account.book === 'LIVE' ? 'LIVE' : 'SIM'
    const settled = await withOfflineSettlement(() => getJournal(book), { fastFailIfOffline: false })
    if (my !== tripSeq) return
    if (settled.ok) {
      trips.value = settled.data.trips.filter((t) => sameSymbol(t.symbol, code))
      tripState.value = 'ok'
    } else {
      trips.value = []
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
      <h3 class="pano-sec__t">
        持仓
        <span class="pano-meta">{{ account.book === 'LIVE' ? '实盘账户' : '模拟账户' }}</span>
        <span v-if="holding && !auth.isViewer()" class="mine-acts">
          <NtButton size="sm" variant="ghost" @click="prefillFromHolding('buy')">预填加仓</NtButton>
          <NtButton
            size="sm"
            variant="ghost"
            :disabled="(holding.available ?? 0) <= 0"
            @click="prefillFromHolding('sell')"
          >
            预填减仓
          </NtButton>
        </span>
      </h3>
      <p v-if="!account.positionsOk" class="pano-muted">持仓还没核对</p>
      <p v-else-if="!holding" class="pano-muted">当前没有持有这只票</p>
      <dl v-else class="pano-kv">
        <div><dt>持有 / 可卖</dt><dd>{{ holding.quantity ?? '—' }} / {{ holding.available ?? '—' }}</dd></div>
        <div><dt>成本</dt><dd>{{ price(holding.avgCost, code) }}</dd></div>
        <div><dt>现价</dt><dd>{{ price(holding.lastPrice, code) }}</dd></div>
        <div><dt>浮动盈亏</dt><dd :class="pnlClass(holding.pnl)">{{ signed(holding.pnl) }}（{{ ratioPct(holding.pnlPct, 1) }}）</dd></div>
        <div><dt>止损</dt><dd :class="holding.stopHit ? 'danger' : ''">{{ price(holding.stop, code) }}<template v-if="holding.stopHit"> 已跌破</template></dd></div>
        <div><dt>止盈</dt><dd>{{ price(holding.take, code) }}</dd></div>
      </dl>
    </section>

    <section class="pano-sec">
      <h3 class="pano-sec__t">今日委托</h3>
      <p v-if="!orders.length" class="pano-muted">今天没有这只票的委托</p>
      <table v-else class="pano-tbl">
        <thead>
          <tr><th>方向</th><th class="r">价格</th><th class="r">数量</th><th class="r">成交</th><th>状态</th><th>原因</th><th class="r">操作</th></tr>
        </thead>
        <tbody>
          <tr v-for="o in orders" :key="o.id">
            <td :class="o.side === 'buy' ? 'up' : 'down'">{{ sideLabel(o.side) }}</td>
            <td class="r pano-mono">{{ price(o.price, code) }}</td>
            <td class="r pano-mono">{{ o.volume ?? '—' }}</td>
            <td class="r pano-mono">{{ o.filled ?? 0 }}</td>
            <td>{{ orderStatusLabel(o.status) }}</td>
            <td class="wrap">{{ o.reason || '—' }}</td>
            <td class="r">
              <NtButton
                v-if="canCancelOrder(o.status) && !auth.isViewer()"
                size="sm"
                variant="quiet"
                :loading="cancelingId === o.id"
                @click="onCancel(o.id, o.price)"
              >
                撤单
              </NtButton>
              <span v-else class="pano-muted">—</span>
            </td>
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
            <td class="r pano-mono">{{ price(f.price, code) }}</td>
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
            <td class="r pano-mono">{{ price(t.avgEntry, code) }}</td>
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
.mine-acts {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}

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
