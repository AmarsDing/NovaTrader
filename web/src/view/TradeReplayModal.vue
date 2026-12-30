<script setup lang="ts">
/**
 * 交易回放弹窗（TSP TradeKlineModal / useListNav 移植 + Wave 2 回合级日内 K 线回放升级）：
 * - 同时支持 BacktestTrade（逐笔成交）与 JournalTrip（回合级交易）双模式（向后兼容）；
 * - 头部：证券标识（不可点）+ 方向/状态徽章 + 1m / 5m / 1d 频率切换 + NavPager（◀ n/total ▶）；
 * - 回合模式：开/平仓标记、入场/出场/SL/TP 参考线（缺失显 NtMissing）、MFE/MAE 极值与退出效率标注；
 * - 键盘：Esc 由 NtModal 关（useOverlay 栈顶派发），←/→ 沿同序导航链切笔，切笔不关窗；
 * - 窗口缓存：按 symbol|freq|start|end 缓存，getBars 经 withOfflineSettlement 护航，在途请求按序列号作废。
 */
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { getBars, type Bar } from '@/api/market'
import type { BacktestTrade } from '@/api/types/backtest'
import type { JournalTrip } from '@/api/journal'
import NtBadge from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtEmpty from '@/ui/NtEmpty.vue'
import NtMissing from '@/ui/NtMissing.vue'
import NtModal from '@/ui/NtModal.vue'
import NtSegmented from '@/ui/NtSegmented.vue'
import SymbolName from '@/display/SymbolName.vue'
import NtKline, { type KlineLevel, type KlineMarker } from '@/viz/NtKline.vue'
import { PALETTE } from '@/theme/tokens'
import { withOfflineSettlement } from '@/utils/offline-guard'
import { apiFreqOf, resampleBars } from '@/utils/bar-resample'
import { amount, clock, pnlClass, price, ratioPct, signed } from '@/utils/format'
import { formatDate } from '@/utils/time'
import {
  buildTradeNavItems,
  journalTripLevels,
  journalTripMarkers,
  journalTripWindow,
  navStep,
  tradeCostLines,
  tradeMarkers,
  tradeSideShort,
  tradeWindow,
  type JournalReplayRefs,
  type ReplayFreq,
} from './backtest-replay'

const props = withDefaults(
  defineProps<{
    open: boolean
    /** 同序导航链（回测逐笔交易明细表默认序）。 */
    trades?: BacktestTrade[]
    /** 可选回合级交易导航链（来自 ReviewJournal / ReviewReplay）。 */
    trips?: JournalTrip[]
    /** 打开时定位的链位。 */
    index?: number
    /** 初始 K 线频率（1m / 5m / 1d）。 */
    initialFreq?: ReplayFreq
    /** 可选止损/止盈参考位映射（按 trip.key 或全局单笔传入，缺省不画线）。 */
    tripRefs?: Record<string, JournalReplayRefs>
  }>(),
  {
    trades: () => [],
    trips: () => [],
    index: 0,
    initialFreq: '1d',
    tripRefs: () => ({}),
  },
)

const emit = defineEmits<{
  (e: 'update:open', value: boolean): void
  (e: 'update:index', value: number): void
}>()

const freqOptions = [
  { value: '1m', label: '1m' },
  { value: '5m', label: '5m' },
  { value: '1d', label: '1d' },
]

const freq = ref<ReplayFreq>(props.initialFreq)
const isTripMode = computed(() => props.trips.length > 0 && props.trades.length === 0)

const navItems = computed(() => buildTradeNavItems(props.trades))
const totalCount = computed(() => (isTripMode.value ? props.trips.length : navItems.value.length))
const cursor = ref(0)
const currentTrade = computed<BacktestTrade | null>(() => (isTripMode.value ? null : navItems.value[cursor.value] ?? null))
const currentTrip = computed<JournalTrip | null>(() => (isTripMode.value ? props.trips[cursor.value] ?? null : null))
const currentSymbol = computed(() => (isTripMode.value ? currentTrip.value?.symbol ?? '' : currentTrade.value?.symbol ?? ''))

const currentRefs = computed<JournalReplayRefs>(() => {
  const t = currentTrip.value
  if (!t || !t.key) return {}
  return props.tripRefs[t.key] ?? {}
})

const bars = ref<Bar[]>([])
/** 四态 + badtime：成交时间不可解析是成交数据问题，不得误报成「窗口内无 K 线」（评审 P1-1）。 */
const state = ref<'idle' | 'loading' | 'ready' | 'missing' | 'empty' | 'badtime'>('idle')
const errorText = ref('')
const boundary = ref('')
let boundaryTimer: ReturnType<typeof setTimeout> | null = null
let disposed = false

const colors = computed(() => ({
  up: PALETTE.up,
  down: PALETTE.down,
  neutral: PALETTE.text3,
  warn: PALETTE.warn,
  accent: PALETTE.accent,
}))

const win = computed(() => {
  if (isTripMode.value) {
    return currentTrip.value ? journalTripWindow(currentTrip.value, freq.value) : null
  }
  const c = currentTrade.value
  if (!c) return null
  const day = formatDate(c.time)
  if (!day) return null
  if (freq.value === '1m') return tradeWindow(day, 0, 0)
  if (freq.value === '5m') return tradeWindow(day, 1, 1)
  return tradeWindow(day)
})

const markers = computed<KlineMarker[]>(() => {
  if (isTripMode.value) {
    return currentTrip.value ? journalTripMarkers(currentTrip.value, colors.value, freq.value) : []
  }
  const c = currentTrade.value
  const w = win.value
  if (!c || !w) return []
  return tradeMarkers(props.trades, { symbol: c.symbol, start: w.start, end: w.end, colors: colors.value })
})

const levels = computed<KlineLevel[]>(() => {
  if (isTripMode.value) {
    return currentTrip.value ? journalTripLevels(currentTrip.value, colors.value, currentRefs.value) : []
  }
  return currentTrade.value ? tradeCostLines(currentTrade.value, colors.value) : []
})

const sideLabel = computed(() => {
  if (isTripMode.value) {
    return currentTrip.value?.status === 'open' ? '持仓中' : '回合闭环'
  }
  const side = currentTrade.value?.side
  return tradeSideShort(side || '') === '·' ? '方向未知' : tradeSideShort(side || '')
})
const sideClass = computed(() => {
  if (isTripMode.value) {
    return pnlClass(currentTrip.value?.pnl ?? null)
  }
  const side = currentTrade.value?.side
  return side === 'buy' ? 'up' : side === 'sell' ? 'down' : ''
})

function pct(v: number | null | undefined, d = 2): string {
  if (v == null || !Number.isFinite(v)) return '—'
  return `${v > 0 ? '+' : ''}${ratioPct(v, d)}`
}

/* ---------- 取数（窗口缓存 + 在途作废 + offline-guard） ---------- */

const cache = new Map<string, { start: string; end: string; rows: Bar[] }>()
let inflightKey = ''
let loadSeq = 0

function show(rows: Bar[]) {
  bars.value = rows
  state.value = rows.length ? 'ready' : 'empty'
}

async function syncBars() {
  const sym = currentSymbol.value
  const period = freq.value
  const w = win.value
  const key = `${sym}|${period}|${w?.start}|${w?.end}`
  if (inflightKey === key) return
  const seq = ++loadSeq
  inflightKey = ''
  if (!sym) {
    bars.value = []
    state.value = 'empty'
    return
  }
  if (!w) {
    bars.value = []
    state.value = 'badtime'
    return
  }
  const cacheKey = `${sym}|${period}`
  const hit = cache.get(cacheKey)
  if (hit && hit.start <= w.start && hit.end >= w.end) {
    show(hit.rows)
    return
  }
  inflightKey = key
  bars.value = []
  errorText.value = ''
  state.value = 'loading'
  try {
    const limit = period === '1d' ? 400 : isTripMode.value ? 10000 : period === '5m' ? 960 : 480
    const settled = await withOfflineSettlement(
      (signal) => getBars(sym, apiFreqOf(period), { start: w.start, end: w.end, limit }, { signal }),
      { fastFailIfOffline: false },
    )
    if (disposed || seq !== loadSeq) return
    if (settled.ok) {
      const rows = resampleBars(settled.data, period).bars
      if (rows.length) cache.set(cacheKey, { start: w.start, end: w.end, rows })
      show(rows)
    } else {
      bars.value = []
      state.value = 'missing'
      errorText.value = settled.reason
    }
  } finally {
    if (seq === loadSeq) inflightKey = ''
  }
}

/* ---------- 导航 ---------- */

function flashBoundary(text: string) {
  boundary.value = text
  if (boundaryTimer) clearTimeout(boundaryTimer)
  boundaryTimer = setTimeout(() => {
    boundary.value = ''
  }, 1600)
}

function step(delta: number) {
  const next = navStep(cursor.value, delta, totalCount.value)
  if (next == null) {
    flashBoundary(delta < 0 ? '已是第一笔' : '已是最后一笔')
    return
  }
  cursor.value = next
  emit('update:index', next)
}

function onWindowKey(event: KeyboardEvent) {
  if (!props.open) return
  if (event.key === 'ArrowLeft') {
    event.preventDefault()
    step(-1)
  } else if (event.key === 'ArrowRight') {
    event.preventDefault()
    step(1)
  }
}

onMounted(() => window.addEventListener('keydown', onWindowKey))
onBeforeUnmount(() => {
  disposed = true
  window.removeEventListener('keydown', onWindowKey)
  if (boundaryTimer) clearTimeout(boundaryTimer)
})

watch(
  () => props.open,
  (open) => {
    if (!open) {
      loadSeq += 1
      inflightKey = ''
      return
    }
    boundary.value = ''
    freq.value = props.initialFreq
    const max = Math.max(0, totalCount.value - 1)
    cursor.value = Math.min(Math.max(0, props.index), max)
    void syncBars()
  },
  { immediate: true },
)

watch([cursor, freq], () => {
  if (!props.open) return
  boundary.value = ''
  void syncBars()
})

defineExpose({ step, freq })
</script>

<template>
  <NtModal :open="open" width="940px" title="交易 K 线回放" @update:open="emit('update:open', $event)">
    <div class="rp">
      <header class="rp__head">
        <div class="rp__id">
          <SymbolName v-if="currentSymbol" :code="currentSymbol" mode="inline" :clickable="false" />
          <span class="rp__side" :class="sideClass">{{ sideLabel }}</span>
          <NtBadge v-if="isTripMode && currentTrip?.approx" tone="warn">日线近似 MFE/MAE</NtBadge>
        </div>
        <div class="rp__controls">
          <NtSegmented v-model="freq" :options="freqOptions" size="sm" aria-label="K 线回放周期" />
          <div class="rp__nav">
            <span v-if="boundary" class="rp__boundary" aria-live="polite">{{ boundary }}</span>
            <NtButton size="sm" variant="quiet" aria-label="上一笔" @click="step(-1)">◀ 上一笔</NtButton>
            <span class="rp__counter" aria-live="polite">{{ totalCount > 0 ? cursor + 1 : 0 }} / {{ totalCount }}</span>
            <NtButton size="sm" variant="quiet" aria-label="下一笔" @click="step(1)">下一笔 ▶</NtButton>
          </div>
        </div>
      </header>

      <!-- 回合模式摘要行（JournalTrip） -->
      <div v-if="isTripMode && currentTrip" class="rp__summary rp__summary--trip">
        <span>开仓 <em>{{ clock(currentTrip.openAt) || currentTrip.openAt || '—' }}</em></span>
        <span>平仓 <em>{{ currentTrip.status === 'open' ? '持仓中' : clock(currentTrip.closeAt) || currentTrip.closeAt || '—' }}</em></span>
        <span>入场均价 <em>{{ price(currentTrip.avgEntry) }}</em></span>
        <span>
          出场均价
          <em v-if="currentTrip.avgExit != null">{{ price(currentTrip.avgExit) }}</em>
          <NtMissing v-else label="—" reason="尚未平仓" />
        </span>
        <span>
          止损 SL
          <em v-if="currentRefs.stopLoss != null">{{ price(currentRefs.stopLoss) }}</em>
          <NtMissing v-else label="—" reason="未记录止损参考价" />
        </span>
        <span>
          止盈 TP
          <em v-if="currentRefs.takeProfit != null">{{ price(currentRefs.takeProfit) }}</em>
          <NtMissing v-else label="—" reason="未记录止盈参考价" />
        </span>
        <span>盈亏 <em :class="pnlClass(currentTrip.pnl)">{{ pct(currentTrip.pnlPct) }}</em></span>
        <span>
          MFE
          <em v-if="currentTrip.mfe != null" class="up">{{ pct(currentTrip.mfe) }}{{ currentTrip.approx ? '≈' : '' }}</em>
          <NtMissing v-else label="—" reason="无游程极值" />
        </span>
        <span>
          MAE
          <em v-if="currentTrip.mae != null" class="down">{{ pct(currentTrip.mae) }}{{ currentTrip.approx ? '≈' : '' }}</em>
          <NtMissing v-else label="—" reason="无游程极值" />
        </span>
        <span>R <em>{{ currentTrip.r != null ? `${currentTrip.r.toFixed(2)}R` : '—' }}</em></span>
        <span>退出效率 <em>{{ currentTrip.exitEff != null ? ratioPct(currentTrip.exitEff, 0) : '—' }}</em></span>
        <span>滑点 <em>{{ currentTrip.slippage != null ? pct(currentTrip.slippage) : '—' }}</em></span>
      </div>

      <!-- 逐笔模式摘要行（BacktestTrade） -->
      <p v-else-if="currentTrade" class="rp__summary">
        <span>时间 <em>{{ clock(currentTrade.time) }}</em></span>
        <span>价格 <em>{{ price(currentTrade.price) }}</em></span>
        <span>数量 <em>{{ amount(currentTrade.quantity) }}</em></span>
        <span>金额 <em>{{ amount(currentTrade.amount) }}</em></span>
        <span>盈亏 <em :class="sideClass">{{ signed(currentTrade.pnl) }}</em></span>
        <span v-if="currentTrade.reason" class="rp__reason" :title="currentTrade.reason">理由 <em>{{ currentTrade.reason }}</em></span>
      </p>

      <div class="rp__chart">
        <NtKline
          v-if="state === 'ready'"
          :bars="bars"
          :markers="markers"
          :levels="levels"
          :watermark="currentSymbol"
          :symbol="currentSymbol"
          :freq="freq"
          height="360px"
        />
        <NtEmpty v-else-if="state === 'badtime'" state="missing" title="成交时间不可解析" hint="该笔成交的时间字段无法解析，无法定位 K 线窗口还原现场" />
        <div v-else-if="state === 'missing'" role="alert">
          <NtEmpty state="missing" title="行情查询失败" :hint="errorText" />
          <NtButton size="sm" variant="quiet" @click="syncBars">重试行情</NtButton>
        </div>
        <NtEmpty v-else-if="state === 'empty'" state="empty" title="窗口内无 K 线" :hint="`该交易日前后没有 ${freq} 周期数据，可切换 1d / 5m / 1m 周期查看`" />
        <NtEmpty v-else state="loading" :title="`正在读取 ${freq} K 线…`" />
      </div>
    </div>
  </NtModal>
</template>

<style scoped>
.rp {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.rp__head {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}

.rp__id {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
}

.rp__controls {
  display: inline-flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
}

.rp__side {
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  padding: 1px 8px;
  border-radius: var(--nt-radius-s);
  color: var(--nt-text-2);
  background: var(--nt-bg-3);
}

.rp__side.up {
  color: var(--nt-up);
}

.rp__side.down {
  color: var(--nt-down);
}

.rp__nav {
  display: inline-flex;
  align-items: center;
  gap: 8px;
}

.rp__boundary {
  font-size: var(--nt-fs-caption);
  color: var(--nt-warn);
}

.rp__counter {
  min-width: 52px;
  text-align: center;
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
}

.rp__summary {
  display: flex;
  flex-wrap: wrap;
  gap: 4px 16px;
  margin: 0;
  padding: 8px 12px;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
  background: var(--nt-bg-2);
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
}

.rp__summary em {
  font-style: normal;
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  color: var(--nt-text-1);
}

.rp__summary em.up {
  color: var(--nt-up);
}

.rp__summary em.down {
  color: var(--nt-down);
}

.rp__reason {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.rp__chart {
  padding: 4px;
  background: var(--nt-data-bg);
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-m);
}
</style>
