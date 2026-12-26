<script setup lang="ts">
/**
 * 作战中枢 ·「时段版面」（业务深度方案第一期 D7，2026-12-07）：按交易时段在首屏换一块主内容，其余区块不动。
 * - 盘前 / 集合竞价：竞价雷达——竞价总额、竞价涨停家数、昨日涨停股的竞价平均涨幅、竞价抢筹前列；
 * - 盘中：不额外占版面（盘面温度、主线与异动、信号队列已经覆盖）；
 * - 收盘后：收盘清点——今日成交、委托结果、信号执行情况、已实现盈亏，并给复盘入口。
 * 第二期 N-04：盘前显示今日计划，收盘后显示计划对账并可写下一交易日计划（DeckDayPlan）。
 * 默认按服务器时间自动切换，可以手动固定到某个时段（只在本次打开内有效）。
 */
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { getAuction, type AuctionSummary } from '@/api/market'
import SymbolName from '@/display/SymbolName.vue'
import DeckDayPlan from '@/workspace/cockpit/DeckDayPlan.vue'
import NtHint from '@/ui/NtHint.vue'
import { useAccountStore } from '@/stores/account'
import { useSignalsStore } from '@/stores/signals'
import { useTradeStore } from '@/stores/trade'
import { amount, compactAmount, pnlClass, ratioPct, signed } from '@/utils/format'
import { serverNow } from '@/utils/server-clock'
import { sessionOf, SESSION_TEXT, type MarketSession } from '@/utils/time'

defineProps<{
  /** 情绪分时里的昨日涨停股竞价平均涨幅（%）与样本 */
  prevTierAuctionPct: number | null
  prevTierAuctionSample: number
  missedCount: number
}>()
const emit = defineEmits<{ (e: 'pick', symbol: string): void; (e: 'navigate', tab: 'review'): void }>()

type View = 'auto' | 'pre' | 'live' | 'post'
const view = ref<View>('auto')
const session = ref<MarketSession>(sessionOf(serverNow()))
let clock: ReturnType<typeof setInterval> | null = null

const effective = computed<'pre' | 'live' | 'post'>(() => {
  if (view.value !== 'auto') return view.value
  if (session.value === 'pre' || session.value === 'auction') return 'pre'
  if (session.value === 'closed') return serverHour() >= 15 ? 'post' : 'pre'
  return 'live'
})

function serverHour(): number {
  const parts = new Intl.DateTimeFormat('en-GB', { timeZone: 'Asia/Shanghai', hour: '2-digit', hour12: false }).formatToParts(new Date(serverNow()))
  return Number(parts.find((p) => p.type === 'hour')?.value ?? 0)
}

/* ── 竞价雷达 ── */
const auction = ref<AuctionSummary | null>(null)
const auctionState = ref<'idle' | 'loading' | 'ok' | 'error'>('idle')
let auctionTimer: ReturnType<typeof setInterval> | null = null

async function loadAuction() {
  if (auctionState.value === 'idle') auctionState.value = 'loading'
  try {
    auction.value = await getAuction(12)
    auctionState.value = 'ok'
  } catch {
    auctionState.value = 'error'
  }
}

watch(
  effective,
  (v) => {
    if (auctionTimer) clearInterval(auctionTimer)
    auctionTimer = null
    if (v === 'pre') {
      void loadAuction()
      // 集合竞价期间 15 秒刷新一次
      if (session.value === 'auction') auctionTimer = setInterval(() => void loadAuction(), 15_000)
    }
  },
  { immediate: true },
)

onMounted(() => {
  clock = setInterval(() => {
    session.value = sessionOf(serverNow())
  }, 30_000)
})
onBeforeUnmount(() => {
  if (clock) clearInterval(clock)
  if (auctionTimer) clearInterval(auctionTimer)
})

/* ── 收盘清点 ── */
const account = useAccountStore()
const trade = useTradeStore()
const signals = useSignalsStore()
const closeout = computed(() => {
  const fills = trade.todayFills
  const buys = fills.filter((f) => f.side === 'buy')
  const sells = fills.filter((f) => f.side === 'sell')
  const sum = (xs: typeof fills) => xs.reduce((s, f) => s + (f.amount ?? (f.price ?? 0) * (f.qty ?? 0)), 0)
  const orders = trade.todayOrders
  const rejected = orders.filter((o) => /reject|拒/i.test(o.status)).length
  const items = signals.items
  const executed = items.filter((s) => ['done', 'closed', 'executing'].includes(s.status)).length
  const expired = items.filter((s) => ['expired', 'cancelled', 'rejected'].includes(s.status)).length
  return { buys: buys.length, sells: sells.length, buyAmt: sum(buys), sellAmt: sum(sells), orders: orders.length, rejected, signals: items.length, executed, expired }
})

const VIEW_LABEL: Record<Exclude<View, 'auto'>, string> = { pre: '盘前竞价', live: '盘中', post: '收盘清点' }
</script>

<template>
  <section v-if="effective !== 'live' || view !== 'auto'" class="nd-sec session" :aria-label="VIEW_LABEL[effective]">
    <header class="nd-sec__head">
      <h2 class="nd-sec__title">{{ VIEW_LABEL[effective] }}</h2>
      <NtHint text="按交易时段换首屏内容：盘前与集合竞价看竞价雷达，收盘后看收盘清点，盘中不额外占版面。默认按服务器时间自动切换，可手动固定。" />
      <span class="nd-sec__hint">现在 {{ SESSION_TEXT[session] }}</span>
      <div class="nd-sec__meta">
        <div class="nd-seg" role="group" aria-label="时段版面">
          <button type="button" class="nd-seg__btn" :aria-pressed="view === 'auto'" @click="view = 'auto'">自动</button>
          <button type="button" class="nd-seg__btn" :aria-pressed="view === 'pre'" @click="view = 'pre'">竞价</button>
          <button type="button" class="nd-seg__btn" :aria-pressed="view === 'live'" @click="view = 'live'">盘中</button>
          <button type="button" class="nd-seg__btn" :aria-pressed="view === 'post'" @click="view = 'post'">收盘</button>
        </div>
      </div>
    </header>

    <!-- 竞价雷达 -->
    <div v-if="effective === 'pre'" class="nd-sec__body">
      <p v-if="auctionState === 'loading'" class="muted">读取中</p>
      <p v-else-if="auctionState === 'error'" class="muted">竞价截面没有返回</p>
      <template v-else-if="auction">
        <div class="nd-kpis kpis">
          <div class="nd-kpi">
            <div class="nd-kpi__k">竞价日</div>
            <div class="nd-kpi__v">{{ auction.tradeDate || '—' }}</div>
            <div class="nd-kpi__s">{{ auction.found ? '09:25 截面已落库' : '今天还没有竞价截面' }}</div>
          </div>
          <div class="nd-kpi">
            <div class="nd-kpi__k">竞价成交额</div>
            <div class="nd-kpi__v">{{ auction.found ? compactAmount(auction.totalAmount) : '—' }}</div>
          </div>
          <div class="nd-kpi">
            <div class="nd-kpi__k">竞价涨停</div>
            <div class="nd-kpi__v">{{ auction.found ? auction.limitUpCount : '—' }}<small v-if="auction.found">家</small></div>
          </div>
          <div class="nd-kpi">
            <div class="nd-kpi__k">昨日涨停股竞价均涨幅</div>
            <div class="nd-kpi__v" :class="pnlClass(prevTierAuctionPct)">{{ prevTierAuctionPct != null ? `${prevTierAuctionPct > 0 ? '+' : ''}${prevTierAuctionPct.toFixed(2)}%` : '—' }}</div>
            <div class="nd-kpi__s">{{ prevTierAuctionSample ? `${prevTierAuctionSample} 只` : '没有样本' }}</div>
          </div>
        </div>
        <table v-if="auction.found && (auction.limitUps.length || auction.topRush.length)" class="nd-tbl">
          <thead>
            <tr>
              <th scope="col">竞价抢筹</th>
              <th scope="col" class="r">竞价涨幅</th>
              <th scope="col" class="r">竞价额</th>
              <th scope="col" class="r">量比</th>
              <th scope="col" class="r">换手</th>
              <th scope="col">状态</th>
            </tr>
          </thead>
          <tbody>
            <tr
              v-for="r in [...auction.limitUps, ...auction.topRush].slice(0, 10)"
              :key="r.symbol"
              tabindex="0"
              @click="emit('pick', r.symbol)"
              @keydown.enter.prevent="emit('pick', r.symbol)"
            >
              <td><SymbolName :code="r.symbol" mode="inline" :clickable="false" /></td>
              <td class="r nd-mono" :class="pnlClass(r.auctionPct)">{{ r.auctionPct != null ? `${r.auctionPct > 0 ? '+' : ''}${r.auctionPct.toFixed(2)}%` : '—' }}</td>
              <td class="r nd-mono">{{ compactAmount(r.auctionAmount) }}</td>
              <td class="r nd-mono">{{ r.auctionVolRatio != null ? r.auctionVolRatio.toFixed(1) : '—' }}</td>
              <td class="r nd-mono">{{ r.auctionTurnover != null ? `${r.auctionTurnover.toFixed(2)}%` : '—' }}</td>
              <td><span v-if="r.auctionLimitUp" class="nd-tag nd-tag--up">竞价涨停</span></td>
            </tr>
          </tbody>
        </table>
        <p v-else class="muted">{{ auction.found ? '没有竞价抢筹记录。' : '09:25 之后这里显示竞价抢筹与竞价涨停。' }}</p>
      </template>
      <DeckDayPlan mode="pre" @pick="(s) => emit('pick', s)" />
    </div>

    <!-- 收盘清点 -->
    <div v-else-if="effective === 'post'" class="nd-sec__body">
      <div class="nd-kpis kpis">
        <div class="nd-kpi">
          <div class="nd-kpi__k">今日成交</div>
          <div class="nd-kpi__v">{{ closeout.buys }} / {{ closeout.sells }}<small>买 / 卖</small></div>
          <div class="nd-kpi__s">买 {{ amount(closeout.buyAmt) }} · 卖 {{ amount(closeout.sellAmt) }}</div>
        </div>
        <div class="nd-kpi">
          <div class="nd-kpi__k">委托</div>
          <div class="nd-kpi__v">{{ closeout.orders }}</div>
          <div class="nd-kpi__s">被拒 {{ closeout.rejected }}</div>
        </div>
        <div class="nd-kpi">
          <div class="nd-kpi__k">信号执行</div>
          <div class="nd-kpi__v">{{ closeout.executed }} / {{ closeout.signals }}</div>
          <div class="nd-kpi__s">过期或取消 {{ closeout.expired }} · 漏选 {{ missedCount }}</div>
        </div>
        <div class="nd-kpi">
          <div class="nd-kpi__k">已实现盈亏</div>
          <div class="nd-kpi__v" :class="pnlClass(account.realized)">{{ account.accountOk ? signed(account.realized) : '—' }}</div>
          <div class="nd-kpi__s">浮动 {{ account.accountOk ? signed(account.unrealized) : '—' }}</div>
        </div>
      </div>
      <p class="muted">
        信号执行率 {{ closeout.signals ? ratioPct(closeout.executed / closeout.signals, 0) : '—' }}。
        <button type="button" class="nd-link" @click="emit('navigate', 'review')">去复盘</button>
      </p>
      <DeckDayPlan mode="post" @pick="(s) => emit('pick', s)" />
    </div>

    <div v-else class="nd-sec__body">
      <p class="muted">盘中看下方的盘面温度、主线与异动和信号队列。</p>
    </div>
  </section>
</template>

<style scoped>
.kpis {
  margin: 0 calc(-1 * var(--nt-gutter, 20px)) 8px;
}

.muted {
  margin: 8px 0 0;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.plan-note {
  margin-top: 12px;
}

.up {
  color: var(--nt-up);
}

.down {
  color: var(--nt-down);
}
</style>
