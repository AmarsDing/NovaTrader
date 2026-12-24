<script setup lang="ts">
/**
 * 个股全景 · 盘面：报价、五档（含己方挂单标注与一键撤单）、封板质量、监管风险（N-06）、多周期分时/5m/日K图。
 * 数据：getQuote / getBars / getIndicators / listLimits（今日涨停池按代码过滤）。没取到的显示「—」。
 */
import { computed, ref, watch } from 'vue'
import { getBars, getIndicators, getQuote, listLimits, type QuoteView } from '@/api/market'
import type { Bar, LimitBoard, MarketIndicator } from '@/api/types/market'
import { useAccountStore } from '@/stores/account'
import { useAuthStore } from '@/stores/auth'
import { useTradeStore } from '@/stores/trade'
import NtHint from '@/ui/NtHint.vue'
import { useToast } from '@/ui/useToast'
import NtDepthBoard, { type DepthActiveOrder } from '@/viz/NtDepthBoard.vue'
import NtKline from '@/viz/NtKline.vue'
import PanoRegRisk from '@/workspace/panorama/PanoRegRisk.vue'
import { sealOf } from '@/view/panorama'
import { apiFreqOf, barFetchLimit, resampleBars, type VwapPoint } from '@/utils/bar-resample'
import { canCancelOrder, clock, compactAmount, messageOf, pnlClass, price } from '@/utils/format'
import { formatDate } from '@/utils/time'
import { serverNow } from '@/utils/server-clock'

type PanoChartFreq = 'ts' | '5m' | '1d'

const FREQ_OPTIONS: readonly { value: PanoChartFreq; label: string }[] = [
  { value: 'ts', label: '分时' },
  { value: '5m', label: '5m' },
  { value: '1d', label: '日K' },
] as const

const props = defineProps<{ code: string }>()
const emit = defineEmits<{ (e: 'pick-price', price: number, side: 'buy' | 'sell'): void }>()

const auth = useAuthStore()
const account = useAccountStore()
const trade = useTradeStore()
const toast = useToast()

const chartFreq = ref<PanoChartFreq>('1d')
const quote = ref<QuoteView | null>(null)
const quoteState = ref<'loading' | 'ok' | 'error'>('loading')
const bars = ref<Bar[]>([])
const vwap = ref<VwapPoint[]>([])
const indicators = ref<MarketIndicator[]>([])
const chartState = ref<'loading' | 'ok' | 'error'>('loading')
const boards = ref<LimitBoard[]>([])
/** 今天还没有涨停池（盘前、非交易日）时回看最近一根日线那天，并标出日期 */
const boardsDate = ref('')
let seq = 0
let chartSeq = 0

async function loadChart(code: string, freq: PanoChartFreq): Promise<Bar[]> {
  const my = ++chartSeq
  chartState.value = 'loading'
  const limit = freq === '1d' ? 60 : barFetchLimit(freq)
  const [bRes, indRes] = await Promise.allSettled([
    getBars(code, apiFreqOf(freq), { limit }),
    freq === '1d' ? getIndicators(code) : Promise.resolve<MarketIndicator[]>([]),
  ])
  if (my !== chartSeq) return []
  if (bRes.status === 'fulfilled') {
    const resampled = resampleBars(bRes.value, freq)
    bars.value = resampled.bars
    vwap.value = resampled.vwap
    chartState.value = 'ok'
  } else {
    bars.value = []
    vwap.value = []
    chartState.value = 'error'
  }
  indicators.value = indRes.status === 'fulfilled' ? indRes.value : []
  return bars.value
}

async function load(code: string) {
  const my = ++seq
  quoteState.value = 'loading'
  const [q, chartBars, l] = await Promise.allSettled([
    getQuote(code),
    loadChart(code, chartFreq.value),
    listLimits('UP'),
  ])
  if (my !== seq) return
  if (q.status === 'fulfilled') {
    quote.value = q.value
    quoteState.value = 'ok'
  } else {
    quote.value = null
    quoteState.value = 'error'
  }
  boards.value = l.status === 'fulfilled' ? l.value : []
  boardsDate.value = ''
  const loadedBars = chartBars.status === 'fulfilled' ? chartBars.value : []
  const lastBar = loadedBars[loadedBars.length - 1]
  const lastDay = lastBar ? formatDate(lastBar.time) : (quote.value?.asOf ? formatDate(quote.value.asOf) : '')
  if (l.status === 'fulfilled' && !l.value.length && lastDay && lastDay !== formatDate(serverNow())) {
    try {
      const prev = await listLimits('UP', lastDay)
      if (my !== seq) return
      boards.value = prev
      boardsDate.value = lastDay
    } catch {
      /* 回看失败就按今天的空池显示 */
    }
  }
}

watch(() => props.code, (c) => c && void load(c), { immediate: true })
watch(chartFreq, (freq) => {
  if (props.code) void loadChart(props.code, freq)
})

const seal = computed(() => sealOf(boards.value, props.code))
const q = computed(() => quote.value)

const activeDepthOrders = computed<DepthActiveOrder[]>(() => {
  const sym = props.code.toUpperCase()
  const out: DepthActiveOrder[] = []
  for (const o of trade.orders) {
    if ((o.symbol || '').toUpperCase() !== sym) continue
    if (!canCancelOrder(o.status)) continue
    if (o.price == null || !Number.isFinite(o.price) || o.price <= 0) continue
    const side: 'buy' | 'sell' = (o.side || '').toLowerCase() === 'sell' ? 'sell' : 'buy'
    out.push({
      id: o.id,
      side,
      price: o.price,
      qty: o.volume,
      status: o.status,
    })
  }
  return out
})

async function onCancelOrder(order: DepthActiveOrder) {
  if (auth.isViewer() || !order.id) return
  try {
    await trade.cancel(account.book || 'SIM', order.id)
    toast.success('已发起撤单', `${props.code} @ ${price(order.price, props.code)}`)
  } catch (err) {
    toast.error('撤单失败', messageOf(err))
  }
}

function v(n: number | null | undefined): number | null {
  return n == null || !Number.isFinite(n) || n === 0 ? null : n
}
</script>

<template>
  <div class="pano-root">
    <section class="pano-sec">
      <h3 class="pano-sec__t">
        报价
        <span v-if="q?.asOf" class="pano-meta pano-mono">{{ q.source === '1d' ? `最近日线 ${formatDate(q.asOf)}` : `快照 ${clock(q.asOf)}` }}</span>
      </h3>
      <p v-if="quoteState === 'loading'" class="pano-muted">读取中</p>
      <p v-else-if="quoteState === 'error' || !q" class="pano-muted">报价没有返回</p>
      <template v-else>
        <div class="px">
          <strong class="pano-mono px__last" :class="pnlClass(q.pctChg)">{{ price(v(q.last)) }}</strong>
          <span class="pano-mono" :class="pnlClass(q.pctChg)">{{ q.chg > 0 ? '+' : '' }}{{ price(q.chg) }} {{ q.pctChg > 0 ? '+' : '' }}{{ q.pctChg.toFixed(2) }}%</span>
          <span v-if="q.tradeStatus === 'SUSPEND'" class="nd-tag nd-tag--warn">停牌</span>
        </div>
        <dl class="pano-kv">
          <div><dt>今开</dt><dd>{{ price(v(q.open)) }}</dd></div>
          <div><dt>最高</dt><dd>{{ price(v(q.high)) }}</dd></div>
          <div><dt>最低</dt><dd>{{ price(v(q.low)) }}</dd></div>
          <div><dt>昨收</dt><dd>{{ price(v(q.prevClose)) }}</dd></div>
          <div><dt>成交额</dt><dd>{{ compactAmount(v(q.amount)) }}</dd></div>
          <div><dt>换手</dt><dd>{{ v(q.turnoverRate) != null ? `${q.turnoverRate.toFixed(2)}%` : '—' }}</dd></div>
          <div><dt>量比</dt><dd>{{ q.volumeRatio != null ? q.volumeRatio.toFixed(2) : '—' }}</dd></div>
          <div><dt>振幅</dt><dd>{{ v(q.amplitude) != null ? `${q.amplitude.toFixed(2)}%` : '—' }}</dd></div>
          <div><dt>涨停 / 跌停</dt><dd>{{ q.noLimit ? '不设涨跌幅' : `${price(v(q.limitUp))} / ${price(v(q.limitDown))}` }}</dd></div>
          <div><dt>52 周高 / 低</dt><dd>{{ price(q.high52w) }} / {{ price(q.low52w) }}</dd></div>
        </dl>
      </template>
    </section>

    <section class="pano-sec">
      <h3 class="pano-sec__t">
        封板
        <NtHint text="涨停池里这只票的记录：首次封板、最后封板、开板次数、封单金额。不在涨停池里表示当天没有涨停。盘前和非交易日回看最近一个交易日。" />
        <span v-if="boardsDate" class="nd-tag">{{ boardsDate }}</span>
      </h3>
      <dl v-if="seal" class="pano-kv">
        <div><dt>状态</dt><dd :class="seal.status === 'broken' ? 'warn' : 'up'">{{ seal.status === 'broken' ? '炸板' : '封住' }}<template v-if="seal.consecutive"> · {{ seal.consecutive }} 板</template></dd></div>
        <div><dt>首封</dt><dd>{{ clock(seal.firstSealAt) || '—' }}</dd></div>
        <div><dt>最后封板</dt><dd>{{ clock(seal.lastSealAt) || '—' }}</dd></div>
        <div><dt>开板次数</dt><dd>{{ seal.openCount ?? '—' }}</dd></div>
        <div><dt>封单额</dt><dd>{{ compactAmount(seal.sealAmount) }}</dd></div>
        <div v-if="seal.lastBreakAt"><dt>最后开板</dt><dd>{{ clock(seal.lastBreakAt) }}</dd></div>
      </dl>
      <p v-else class="pano-muted">{{ boardsDate ? `${boardsDate} 不在涨停池里` : '今天不在涨停池里' }}</p>
    </section>

    <PanoRegRisk :code="code" />

    <div class="pano-grid2 pano-sec">
      <div>
        <h3 class="pano-sec__t">
          五档
          <NtHint text="点一档价格带到下单条；盘口价位同步显示己方在途挂单并支持一键撤单。" />
          <span v-if="activeDepthOrders.length" class="pano-meta pano-mono">挂单 {{ activeDepthOrders.length }}</span>
        </h3>
        <NtDepthBoard
          :asks="q?.ask ?? []"
          :bids="q?.bid ?? []"
          :last-price="q ? v(q.last) : null"
          :pre-close="q ? v(q.prevClose) : null"
          :symbol="code"
          :active-orders="activeDepthOrders"
          side-labels
          pickable
          @pick-price="(p, s) => emit('pick-price', p, s)"
          @cancel-order="onCancelOrder"
        />
      </div>
      <div>
        <h3 class="pano-sec__t">
          <span>走势</span>
          <div class="freq-pills" role="radiogroup" aria-label="图表周期切换">
            <button
              v-for="opt in FREQ_OPTIONS"
              :key="opt.value"
              type="button"
              role="radio"
              class="freq-pill"
              :class="{ 'is-active': chartFreq === opt.value }"
              :aria-checked="chartFreq === opt.value"
              @click="chartFreq = opt.value"
            >
              {{ opt.label }}
            </button>
          </div>
        </h3>
        <p v-if="chartState === 'loading' && !bars.length" class="pano-empty-inset">K 线读取中…</p>
        <NtKline
          v-else-if="bars.length"
          :bars="bars"
          :vwap="vwap"
          :indicators="chartFreq === '1d' ? indicators : []"
          :symbol="code"
          :mode="chartFreq === 'ts' ? 'timeshare' : 'kline'"
          :freq="chartFreq === 'ts' ? '1m' : chartFreq"
          height="248px"
        />
        <p v-else class="pano-empty-inset">该周期暂无 K 线数据</p>
      </div>
    </div>
  </div>
</template>

<style scoped>
.px {
  display: flex;
  align-items: baseline;
  gap: 12px;
  margin-bottom: 12px;
}

.px__last {
  font-size: var(--nt-fs-num-lg);
  font-weight: 600;
}

.up {
  color: var(--nt-up);
}

.down {
  color: var(--nt-down);
}

.warn {
  color: var(--nt-warn);
}

.freq-pills {
  margin-left: auto;
  display: inline-flex;
  align-items: center;
  gap: 2px;
  padding: 2px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-inset);
}

.freq-pill {
  min-height: 20px;
  padding: 0 7px;
  border: none;
  border-radius: var(--nt-radius-s);
  background: transparent;
  color: var(--nt-text-3);
  font: 500 var(--nt-fs-micro)/1 var(--nt-font-sans);
  cursor: pointer;
  transition:
    background var(--nt-transition),
    color var(--nt-transition);
}

.freq-pill:hover {
  color: var(--nt-text-1);
}

.freq-pill.is-active {
  background: var(--nt-bg-2);
  color: var(--nt-accent);
  font-weight: 600;
}

.freq-pill:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}
</style>
