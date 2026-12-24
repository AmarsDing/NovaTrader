<script lang="ts">
export type DeckChartFreq = 'ts' | '5m' | '1d'
</script>

<script setup lang="ts">
/**
 * 作战中枢 · 中央主图区（DeckChartWorkspace · 嵌入交互式 <NtKline>）：
 * - 34px 紧凑单行顶栏：标的现价/涨幅 + 分时 / 5m / 日K 切换 + Kronos 概率锥开关 + OFI/VPIN 假突破背离指示 + F10 / 智脑 / 全图快捷入口；
 * - 完整对接 getBars / getIndicators / getFactors('kronos') + createBarAggregator + 信号入场/止损/止盈线 + 持仓成本线；
 * - 全部拉数走 offline-guard.ts 的 withOfflineSettlement，后端 admin(:2001) 离线时立即收敛至结构化空态（零无限骨架屏）。
 */
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import type { SymbolMicrostructureReport } from '@/api/deep'
import { getBars, getFactors, getIndicators, type Bar, type MarketIndicator, type QuoteView } from '@/api/market'
import type { Position } from '@/api/trade'
import SymbolName from '@/display/SymbolName.vue'
import { useTradeStore } from '@/stores/trade'
import NtButton from '@/ui/NtButton.vue'
import NtHint from '@/ui/NtHint.vue'
import { apiFreqOf, barFetchLimit, createBarAggregator, type VwapPoint } from '@/utils/bar-resample'
import { canCancelOrder, pnlClass, ppText, price } from '@/utils/format'
import { withOfflineSettlement } from '@/utils/offline-guard'
import type { DeskTicket } from '@/view/decision-desk'
import { parseKronosFactorPoints } from '@/viz/kline/kronos-fan'
import NtKline, {
  type AdjustPriceLinePayload,
  type ChangePointMarker,
  type DivergenceBand,
  type InteractivePriceLine,
  type KronosForecast,
} from '@/viz/NtKline.vue'

const FREQ_OPTIONS: readonly { value: DeckChartFreq; label: string }[] = [
  { value: 'ts', label: '分时' },
  { value: '5m', label: '5m' },
  { value: '1d', label: '日K' },
] as const

const props = withDefaults(
  defineProps<{
    symbol: string
    quote: QuoteView | null
    ticket: DeskTicket | null
    position: Position | null
    microstructure: SymbolMicrostructureReport | null
    microstructureOffline?: boolean
    offline?: boolean
  }>(),
  {
    microstructureOffline: false,
    offline: false,
  },
)

const emit = defineEmits<{
  (e: 'open-f10', symbol: string): void
  (e: 'open-ai'): void
  (e: 'open-full-chart', symbol: string): void
}>()

const tradeStore = useTradeStore()

const chartFreq = ref<DeckChartFreq>('5m')
const kronosEnabled = ref(true)
const bars = ref<Bar[]>([])
const vwap = ref<VwapPoint[]>([])
const indicators = ref<MarketIndicator[]>([])
const kronosForecast = ref<KronosForecast | null>(null)
const chartLoading = ref(false)
const chartOffline = ref(false)
const chartReason = ref('')

let loadSeq = 0
let disposed = false
let activeController: AbortController | null = null

const isChartOffline = computed(() => props.offline || chartOffline.value)

const livePrice = computed<number | null>(() => {
  if (props.quote?.found && props.quote.symbol.toUpperCase() === props.symbol.toUpperCase() && props.quote.last > 0) {
    return props.quote.last
  }
  const lastBar = bars.value[bars.value.length - 1]
  if (lastBar?.close != null && lastBar.close > 0) return lastBar.close
  return null
})

const livePct = computed<number | null>(() => {
  if (props.quote?.found && props.quote.symbol.toUpperCase() === props.symbol.toUpperCase() && props.quote.prevClose > 0) {
    return props.quote.pctChg
  }
  return null
})

const chartPreClose = computed<number | null>(() => {
  if (
    props.quote?.found &&
    props.quote.symbol.toUpperCase() === props.symbol.toUpperCase() &&
    Number.isFinite(props.quote.prevClose) &&
    props.quote.prevClose > 0
  ) {
    return props.quote.prevClose
  }
  return null
})

/* ── 交互式价位线：入场 / 止损 / 止盈 / 持仓成本 / 活动挂单（语义色 + 拖拽改价预填） ─ */
const interactivePriceLines = computed<InteractivePriceLine[]>(() => {
  const code = props.symbol.trim().toUpperCase()
  if (!code) return []
  const out: InteractivePriceLine[] = []

  const t = props.ticket
  if (t && t.symbol.toUpperCase() === code) {
    if (t.entry != null && Number.isFinite(t.entry) && t.entry > 0) {
      out.push({
        id: `ticket-entry-${t.id}`,
        refId: t.id,
        kind: 'order',
        price: t.entry,
        title: '入场',
        draggable: true,
        lineStyle: 'dashed',
        symbol: code,
      })
    }
    if (t.stop != null && Number.isFinite(t.stop) && t.stop > 0) {
      out.push({
        id: `ticket-stop-${t.id}`,
        refId: t.id,
        kind: 'stop_loss',
        price: t.stop,
        title: '止损',
        draggable: true,
        lineStyle: 'dotted',
        symbol: code,
      })
    }
    if (t.take != null && Number.isFinite(t.take) && t.take > 0) {
      out.push({
        id: `ticket-take-${t.id}`,
        refId: t.id,
        kind: 'take_profit',
        price: t.take,
        title: '止盈',
        draggable: true,
        lineStyle: 'dashed',
        symbol: code,
      })
    }
  }

  const pos = props.position
  if (pos && pos.symbol.toUpperCase() === code && pos.avgCost != null && Number.isFinite(pos.avgCost) && pos.avgCost > 0) {
    out.push({
      id: `pos-cost-${code}`,
      kind: 'cost',
      price: pos.avgCost,
      title: '持仓成本',
      draggable: false,
      lineStyle: 'solid',
      symbol: code,
    })
  }

  for (const ord of tradeStore.orders) {
    if (ord.symbol.toUpperCase() !== code || !canCancelOrder(ord.status)) continue
    if (ord.price == null || !Number.isFinite(ord.price) || ord.price <= 0) continue
    out.push({
      id: `order-${ord.id}`,
      refId: ord.id,
      kind: 'order',
      price: ord.price,
      title: `${ord.side === 'sell' ? '卖挂' : '买挂'}${ord.volume ? ` ${ord.volume}` : ''}`,
      draggable: true,
      lineStyle: 'solid',
      symbol: code,
    })
  }

  return out
})

const costLine = computed<{ price: number; title?: string } | null>(() => {
  const pos = props.position
  if (!pos || pos.symbol.toUpperCase() !== props.symbol.toUpperCase()) return null
  if (pos.avgCost == null || pos.avgCost <= 0) return null
  return { price: pos.avgCost, title: '持仓成本' }
})

/** 拖拽止损/止盈/挂单线松手：仅派发事件预填 M08 执行舱试算，绝不自动提交。 */
function onAdjustPriceLine(payload: AdjustPriceLinePayload) {
  const code = (payload.symbol || props.symbol.trim()).toUpperCase()
  if (!code || !Number.isFinite(payload.newPrice) || payload.newPrice <= 0) return
  const side: 'buy' | 'sell' | undefined =
    payload.kind === 'stop_loss' || payload.kind === 'take_profit' ? 'sell' : undefined
  window.dispatchEvent(
    new CustomEvent('nt:quick-price', {
      detail: { symbol: code, price: payload.newPrice, side },
    }),
  )
  window.dispatchEvent(new CustomEvent('nt:adjust-price-line', { detail: { ...payload, symbol: code } }))
}

/* ── 微结构 OFI/VPIN 假突破背离指示 + BOCPD 变点叠加 ──────────────────── */
const fakeBreakoutDetected = computed(() => Boolean(props.microstructure?.fakeBreakout?.detected))

const microPill = computed<{ tone: 'danger' | 'warn' | 'ok' | 'neutral'; text: string; title: string }>(() => {
  const ms = props.microstructure
  if (props.offline || props.microstructureOffline || !ms || !ms.found) {
    return {
      tone: 'neutral',
      text: 'OFI/VPIN —',
      title: '微结构 OFI/VPIN 数据暂未连接或无样本',
    }
  }
  if (ms.fakeBreakout.detected) {
    const conf = ms.fakeBreakout.confidence != null ? ` ${Math.round(ms.fakeBreakout.confidence * 100)}%` : ''
    return {
      tone: 'danger',
      text: `假突破背离${conf}`,
      title: ms.fakeBreakout.reasons.join('；') || '检测到价格新高与 OFI/VPIN 负背离',
    }
  }
  const ofi = ms.ofiWobi.available && ms.ofiWobi.ofi != null ? ms.ofiWobi.ofi.toFixed(2) : '—'
  const vpinP = ms.vpin.available && ms.vpin.percentileRank != null ? `P${Math.round(ms.vpin.percentileRank * 100)}` : '—'
  const highVpin = ms.vpin.available && ms.vpin.percentileRank != null && ms.vpin.percentileRank >= 0.9
  const negOfi = ms.ofiWobi.available && ms.ofiWobi.ofi != null && ms.ofiWobi.ofi < 0
  return {
    tone: highVpin ? 'warn' : negOfi ? 'warn' : 'ok',
    text: `OFI ${ofi} · VPIN ${vpinP}`,
    title: ms.degraded
      ? `降级微结构近似（${ms.degradeReasons.join('；') || '无 L2 五档'}）`
      : '实时高频订单流失衡 OFI 与毒性流 VPIN 分位',
  }
})

const bocpdMarkers = computed<ChangePointMarker[]>(() => {
  const ms = props.microstructure
  const lastBar = bars.value[bars.value.length - 1]
  if (!ms || !ms.found || !ms.bocpd.available || !lastBar) return []
  const prob = ms.bocpd.changePointProb
  if (prob == null || prob < 0.5) return []
  return [
    {
      id: `bocpd-${ms.symbol}`,
      time: lastBar.time,
      probability: prob,
      label: 'BOCPD',
      severity: prob >= 0.8 ? 'danger' : 'warn',
    },
  ]
})

const divergenceBands = computed<DivergenceBand[]>(() => {
  const ms = props.microstructure
  const lastBar = bars.value[bars.value.length - 1]
  if (!ms || !ms.found || !lastBar) return []
  const isVpinHigh = ms.vpin.available && ms.vpin.percentileRank != null && ms.vpin.percentileRank >= 0.9
  const isOfiNeg = ms.ofiWobi.available && ms.ofiWobi.ofi != null && ms.ofiWobi.ofi < 0
  if (!ms.fakeBreakout.detected && !isVpinHigh) return []
  const reason: DivergenceBand['reason'] =
    ms.fakeBreakout.detected || (isVpinHigh && isOfiNeg)
      ? 'both'
      : isVpinHigh
        ? 'vpin_extreme'
        : 'ofi_negative'
  const startBar = bars.value[Math.max(0, bars.value.length - 3)] ?? lastBar
  return [
    {
      id: `div-${ms.symbol}`,
      fromTime: startBar.time,
      toTime: lastBar.time,
      reason,
      tone: ms.fakeBreakout.detected ? 'danger' : 'warn',
      label: ms.fakeBreakout.detected ? '假突破背离' : 'VPIN>90%',
    },
  ]
})

/* ── 离线守卫加载 K 线 / 指标 / Kronos 概率锥 ─────────────────────────── */
async function loadKronos(code: string, signal: AbortSignal) {
  if (!kronosEnabled.value || !code) {
    kronosForecast.value = null
    return
  }
  const res = await withOfflineSettlement(() => getFactors(code, 'kronos'), { timeoutMs: 2500, signal })
  if (disposed || code !== props.symbol.trim()) return
  if (!res.ok) {
    kronosForecast.value = null
    return
  }
  const first = res.data.find((r) => r.symbol.toUpperCase() === code.toUpperCase()) ?? res.data[0]
  if (!first || !first.values.length) {
    kronosForecast.value = null
    return
  }
  const kv: Record<string, number | null> = {}
  for (const item of first.values) kv[item.name] = item.value
  const upsideProb = kv.kronos_up_prob ?? kv.upside_prob ?? null
  const volatilityAmp = kv.kronos_vol_amp ?? kv.volatility_amp ?? null
  const points = parseKronosFactorPoints(first.values)
  const rawSamples = kv.kronos_samples ?? kv.samples
  const samples = rawSamples != null && Number.isFinite(rawSamples) && rawSamples > 0 ? Math.round(rawSamples) : 30
  const rawAnchor = kv.kronos_anchor_price ?? kv.anchor_price ?? null
  const anchorPrice = rawAnchor != null && Number.isFinite(rawAnchor) && rawAnchor > 0 ? rawAnchor : null
  if (!points.length && upsideProb == null && volatilityAmp == null) {
    kronosForecast.value = null
    return
  }
  kronosForecast.value = {
    points,
    upsideProb,
    volatilityAmp,
    samples,
    model: 'Kronos',
    anchorPrice,
  }
}

async function loadChart(forceRetry = false) {
  const code = props.symbol.trim()
  if (!code) {
    bars.value = []
    vwap.value = []
    indicators.value = []
    return
  }
  activeController?.abort()
  const ctrl = new AbortController()
  activeController = ctrl
  const seq = ++loadSeq
  const freqAt = chartFreq.value

  chartLoading.value = true
  chartReason.value = ''

  const settlementOpts = {
    timeoutMs: 3500,
    fastFailIfOffline: !forceRetry,
    signal: ctrl.signal,
  }

  const [barRes, indRes] = await Promise.all([
    withOfflineSettlement(
      () => getBars(code, apiFreqOf(freqAt), { limit: barFetchLimit(freqAt) }),
      settlementOpts,
    ),
    freqAt === '1d'
      ? withOfflineSettlement(() => getIndicators(code), settlementOpts)
      : Promise.resolve({
          ok: true as const,
          status: 'ready' as const,
          data: [] as MarketIndicator[],
          offline: false as const,
          timedOut: false as const,
          error: null,
          reason: '',
        }),
  ])

  if (disposed || seq !== loadSeq || ctrl.signal.aborted) return

  if (barRes.ok) {
    chartOffline.value = false
    const agg = createBarAggregator(freqAt)
    const seeded = agg.seed(barRes.data)
    bars.value = seeded.bars
    vwap.value = seeded.vwap
    indicators.value = indRes.ok ? indRes.data : []
  } else {
    bars.value = []
    vwap.value = []
    indicators.value = []
    chartOffline.value = barRes.offline
    chartReason.value = barRes.reason
  }

  chartLoading.value = false

  if (barRes.ok && kronosEnabled.value) {
    void loadKronos(code, ctrl.signal)
  } else if (!barRes.ok) {
    kronosForecast.value = null
  }
}

function setKronosEnabled(next: boolean) {
  kronosEnabled.value = next
  if (next && !isChartOffline.value && props.symbol.trim()) {
    const ctrl = activeController ?? new AbortController()
    void loadKronos(props.symbol.trim(), ctrl.signal)
  } else if (!next) {
    kronosForecast.value = null
  }
}

function toggleKronos() {
  setKronosEnabled(!kronosEnabled.value)
}

watch(
  () => [props.symbol, chartFreq.value] as const,
  () => {
    void loadChart(false)
  },
  { immediate: true },
)

watch(
  () => props.offline,
  (isNowOffline, wasOffline) => {
    if (wasOffline && !isNowOffline) {
      void loadChart(true)
    }
  },
)

defineExpose({
  refresh: () => loadChart(true),
})

onBeforeUnmount(() => {
  disposed = true
  activeController?.abort()
})
</script>

<template>
  <section class="nt-terminal-card chart-ws" aria-label="嵌入式专业行情主图">
    <!-- 34px 紧凑单行图头（严格控制在 ≤440px，1280px/1440px 零溢出与零截断） -->
    <header class="nt-card-head chart-ws__head">
      <div class="chart-ws__left">
        <div class="chart-ws__sym">
          <SymbolName v-if="symbol" :code="symbol" mode="inline" :clickable="false" />
          <span v-else class="chart-ws__empty-sym">—</span>
        </div>

        <div class="chart-ws__price mono">
          <strong :class="livePct != null ? pnlClass(livePct) : ''">
            {{ livePrice != null ? price(livePrice, symbol) : '—' }}
          </strong>
          <span v-if="livePct != null" class="chart-ws__pct" :class="pnlClass(livePct)">
            {{ livePct > 0 ? '+' : '' }}{{ ppText(livePct, 2) }}
          </span>
        </div>

        <div class="chart-ws__freqs" role="tablist" aria-label="图表周期">
          <button
            v-for="opt in FREQ_OPTIONS"
            :key="opt.value"
            type="button"
            role="tab"
            class="freq-btn"
            :class="{ 'is-active': chartFreq === opt.value }"
            :aria-selected="chartFreq === opt.value"
            @click="chartFreq = opt.value"
          >
            {{ opt.label }}
          </button>
        </div>
      </div>

      <div class="chart-ws__right">
        <!-- 快捷动作：F10 / 智脑 / 全图 -->
        <button
          type="button"
          class="act-btn"
          title="打开 A 股个股 F10 基本面与盘口抽屉"
          @click="emit('open-f10', symbol)"
        >
          F10
        </button>
        <button
          type="button"
          class="act-btn act-btn--ai"
          title="唤起随行智脑深度研判当前标的"
          @click="emit('open-ai')"
        >
          ✦智脑
        </button>
        <button
          type="button"
          class="act-btn"
          title="在多屏 Dockview 打开完整行情面板"
          @click="emit('open-full-chart', symbol)"
        >
          全图
        </button>
        <NtHint text="嵌入式 NtKline 主图：支持分时/5m/日K、Kronos 概率锥、OFI/VPIN 假突破背离高亮带、BOCPD 变点竖线及信号入场/止损/止盈参考线。" />
      </div>
    </header>

    <!-- 26px 紧凑叠加层遥测条：单一 Kronos 概率锥开关 + OFI/VPIN 微结构指示（消除 NtKline 重复按钮） -->
    <div class="chart-ws__subbar" role="toolbar" aria-label="概率锥与微结构叠加状态">
      <button
        type="button"
        class="kronos-btn"
        :class="{ 'is-active': kronosEnabled }"
        :aria-pressed="kronosEnabled"
        title="切换 Kronos 蒙特卡洛 P10–P90 概率扇形锥叠加"
        @click="toggleKronos"
      >
        <span aria-hidden="true">✦</span>
        <span>Kronos 概率锥</span>
      </button>

      <span
        class="micro-pill mono"
        :class="`is-${microPill.tone}`"
        :title="microPill.title"
        :role="fakeBreakoutDetected ? 'alert' : 'status'"
      >
        <i v-if="fakeBreakoutDetected" class="micro-pill__dot" aria-hidden="true" />
        {{ microPill.text }}
      </span>

      <span
        v-if="microstructure?.found && microstructure.bocpd.available && microstructure.bocpd.changePointProb != null"
        class="micro-pill mono"
        :class="microstructure.bocpd.changePointProb >= 0.7 ? 'is-danger' : 'is-warn'"
        title="BOCPD 贝叶斯在线变点后验概率"
      >
        BOCPD {{ Math.round(microstructure.bocpd.changePointProb * 100) }}%
      </span>
    </div>

    <!-- 主图画布（离线立即收敛至结构化空态，零无限骨架屏） -->
    <div class="chart-ws__canvas">
      <div v-if="isChartOffline && !bars.length" class="nt-offline-state chart-ws__offline">
        <span class="nt-offline-state__badge">OFFLINE</span>
        <span class="nt-offline-state__title">{{ symbol || '—' }} 行情 K 线离线 · 价格 —</span>
        <span class="nt-offline-state__meta">{{ chartReason || '后端 admin(:2001) 未连接，已停止等待' }}</span>
        <NtButton size="sm" :loading="chartLoading" @click="loadChart(true)">重试加载</NtButton>
      </div>

      <NtKline
        v-else
        :bars="bars"
        :indicators="indicators"
        :vwap="vwap"
        :mode="chartFreq === 'ts' ? 'timeshare' : 'kline'"
        :freq="chartFreq === 'ts' ? '1m' : chartFreq"
        :symbol="symbol"
        :pre-close="chartPreClose"
        :watermark="symbol"
        :interactive-lines="interactivePriceLines"
        :cost="costLine"
        :kronos="kronosForecast"
        :kronos-enabled="kronosEnabled"
        :change-points="bocpdMarkers"
        :divergence-bands="divergenceBands"
        :show-toolbar="false"
        height="100%"
        @toggle-kronos="setKronosEnabled"
        @adjust-price-line="onAdjustPriceLine"
      />
    </div>
  </section>
</template>

<style scoped>
.chart-ws {
  min-height: 0;
  height: 100%;
  background: var(--nt-bg-1);
}

.chart-ws__head {
  padding: 0 10px;
  gap: 6px;
  min-width: 0;
}

.chart-ws__subbar {
  display: flex;
  align-items: center;
  gap: 6px;
  min-height: 26px;
  padding: 2px 10px;
  border-bottom: 1px solid var(--nt-border-0);
  background: var(--nt-data-bg);
  flex-shrink: 0;
  flex-wrap: wrap;
}

.chart-ws__left {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
  flex: 1 1 auto;
  overflow-x: auto;
  scrollbar-width: none;
}

.chart-ws__left::-webkit-scrollbar {
  display: none;
}

.chart-ws__sym {
  font-size: var(--nt-fs-body);
  font-weight: 600;
  color: var(--nt-text-0);
  white-space: nowrap;
  min-width: 0;
  flex-shrink: 1;
  overflow: hidden;
  text-overflow: ellipsis;
}

.chart-ws__empty-sym {
  color: var(--nt-text-3);
}

.chart-ws__price {
  display: inline-flex;
  align-items: baseline;
  gap: 5px;
  font-size: var(--nt-fs-body);
  white-space: nowrap;
  flex-shrink: 0;
}

.chart-ws__price strong {
  color: var(--nt-text-0);
  font-weight: 700;
}

.chart-ws__pct {
  font-size: var(--nt-fs-micro);
  font-weight: 600;
}

.chart-ws__freqs {
  display: inline-flex;
  align-items: center;
  gap: 2px;
  padding: 2px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-0);
  border: 1px solid var(--nt-border-0);
  flex-shrink: 0;
}

.freq-btn {
  height: 20px;
  padding: 0 7px;
  border: 0;
  border-radius: var(--nt-radius-s);
  background: transparent;
  color: var(--nt-text-3);
  font: inherit;
  font-size: var(--nt-fs-micro);
  font-weight: 500;
  white-space: nowrap;
  cursor: pointer;
}

.freq-btn:hover {
  color: var(--nt-text-1);
}

.freq-btn.is-active {
  background: var(--nt-bg-3);
  color: var(--nt-accent);
  font-weight: 600;
}

.chart-ws__right {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  flex-shrink: 0;
  white-space: nowrap;
}

.kronos-btn {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  height: 22px;
  padding: 0 7px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-0);
  color: var(--nt-text-3);
  font: inherit;
  font-size: var(--nt-fs-micro);
  font-weight: 600;
  cursor: pointer;
}

.kronos-btn.is-active {
  border-color: var(--nt-ai-border);
  background: var(--nt-ai-soft);
  color: var(--nt-ai);
}

.micro-pill {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 22px;
  padding: 0 7px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-bg-0);
  color: var(--nt-text-3);
  font-size: var(--nt-fs-micro);
  font-weight: 500;
}

.micro-pill.is-ok {
  color: var(--nt-success);
  border-color: color-mix(in srgb, var(--nt-success) 32%, var(--nt-border-0));
  background: var(--nt-success-soft);
}

.micro-pill.is-warn {
  color: var(--nt-warn);
  border-color: color-mix(in srgb, var(--nt-warn) 38%, var(--nt-border-0));
  background: var(--nt-warn-soft);
}

.micro-pill.is-danger {
  color: var(--nt-danger);
  border-color: color-mix(in srgb, var(--nt-danger) 50%, var(--nt-border-0));
  background: var(--nt-danger-soft);
  font-weight: 600;
}

.micro-pill__dot {
  width: 6px;
  height: 6px;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-danger);
}

.act-btn {
  height: 22px;
  padding: 0 6px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-2);
  color: var(--nt-text-2);
  font: inherit;
  font-size: var(--nt-fs-micro);
  font-weight: 500;
  cursor: pointer;
}

.act-btn:hover {
  color: var(--nt-text-0);
  border-color: var(--nt-border-2);
}

.act-btn--ai {
  color: var(--nt-ai);
  border-color: var(--nt-ai-border);
  background: var(--nt-ai-soft);
}

.freq-btn:focus-visible,
.kronos-btn:focus-visible,
.act-btn:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 1px;
}

.chart-ws__canvas {
  position: relative;
  flex: 1 1 auto;
  min-height: 260px;
  background: var(--nt-data-bg);
  overflow: hidden;
}

.chart-ws__offline {
  position: absolute;
  inset: 0;
  border: 0;
  border-radius: 0;
  background-color: var(--nt-data-bg);
  background-image:
    linear-gradient(to right, var(--nt-border-0) 1px, transparent 1px),
    linear-gradient(to bottom, var(--nt-border-0) 1px, transparent 1px);
  background-size: 48px 36px;
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

.up {
  color: var(--nt-up);
}

.down {
  color: var(--nt-down);
}
</style>
