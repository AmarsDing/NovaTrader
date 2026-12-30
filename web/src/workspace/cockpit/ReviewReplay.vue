<script setup lang="ts">
/**
 * 复盘与绩效 ·「盘中回放」（Wave 2 升级）：
 * - 响应 `targetDate` 外部跳转（由 ReviewPerformance 最大回撤谷底日跨链驱动）；
 * - 迁移原生 `<select>` / `<button>` 至 `NtSelect` / `NtButton`；
 * - 每条成交、封板与异动行显式提供「回放」「决策快照」按钮 + `NtContextMenu` 右键菜单；
 * - 接入 `TradeReplayModal`（默认 5m 日内回放，可切 1m / 5m / 1d）与 `DecisionSnapshotModal`。
 */
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import type { FrozenEmotion } from '@/api/brain'
import { getEmotionPath, getIntradayAlerts, getLadder, listLimits, type EmotionPathPoint, type IntradayAlert } from '@/api/market'
import { getJournal, type JournalTrip } from '@/api/journal'
import type { BacktestTrade } from '@/api/types/backtest'
import type { LimitBoard } from '@/api/types/market'
import SymbolName from '@/display/SymbolName.vue'
import NtBadge from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtContextMenu, { type NtContextMenuItem } from '@/ui/NtContextMenu.vue'
import NtHint from '@/ui/NtHint.vue'
import NtMissing from '@/ui/NtMissing.vue'
import NtSelect, { type SelectOption } from '@/ui/NtSelect.vue'
import { useAccountStore } from '@/stores/account'
import TradeReplayModal from '@/view/TradeReplayModal.vue'
import DecisionSnapshotModal, { type DecisionSnapshotSeed } from '@/workspace/cockpit/review/DecisionSnapshotModal.vue'
import { replayAt, replayTimes, tripsOnDay } from '@/view/replay'
import { withOfflineSettlement } from '@/utils/offline-guard'
import { clock, phaseName, ratioPct } from '@/utils/format'
import { formatMinute } from '@/utils/time'

const props = withDefaults(
  defineProps<{
    book?: 'SIM' | 'LIVE'
    targetDate?: string
    frozen?: FrozenEmotion | null
    suppressOfflineBanner?: boolean
  }>(),
  {
    book: undefined,
    targetDate: '',
    frozen: null,
    suppressOfflineBanner: false,
  },
)

const emit = defineEmits<{
  (e: 'inspect-symbol', code: string): void
}>()

const account = useAccountStore()
const activeBook = computed<'SIM' | 'LIVE'>(() => props.book ?? (account.book === 'LIVE' ? 'LIVE' : 'SIM'))

const day = ref('')
const days = ref<string[]>([])
const points = ref<EmotionPathPoint[]>([])
const boards = ref<LimitBoard[]>([])
const alerts = ref<IntradayAlert[]>([])
const trips = ref<JournalTrip[]>([])
const state = ref<'loading' | 'ok' | 'offline' | 'error'>('loading')
const offlineReason = ref('')
const partialError = ref('')
const boardsAvailable = ref(false)
const journalAvailable = ref(false)
const idx = ref(0)
const playing = ref(false)
let timer: ReturnType<typeof setInterval> | null = null
let loadSeq = 0
let disposed = false

// 回放弹窗与决策快照弹窗
const replayOpen = ref(false)
const replayTrades = ref<BacktestTrade[]>([])
const replayTrips = ref<JournalTrip[]>([])
const replayIndex = ref(0)
const snapshotOpen = ref(false)
const snapshotSeed = ref<DecisionSnapshotSeed | null>(null)

// 右键上下文菜单
const ctxOpen = ref(false)
const ctxX = ref(0)
const ctxY = ref(0)
const ctxTarget = ref<{ symbol: string; at: string; side?: string; reason?: string; trip?: JournalTrip } | null>(null)

const dayOptions = computed<SelectOption[]>(() => days.value.map((d) => ({ value: d, label: d })))

async function init(force = false) {
  const seq = ++loadSeq
  state.value = 'loading'
  offlineReason.value = ''
  const settled = await withOfflineSettlement(() => getLadder(10), {
    timeoutMs: 1200,
    fastFailIfOffline: !force,
  })
  if (disposed || seq !== loadSeq) return
  if (settled.ok) {
    const fetchedDays = settled.data.days.map((d) => d.tradeDate).filter(Boolean)
    if (props.targetDate && !fetchedDays.includes(props.targetDate)) {
      fetchedDays.unshift(props.targetDate)
    }
    days.value = fetchedDays
    if (!days.value.length) {
      day.value = ''
      points.value = []
      state.value = 'ok'
      return
    }
    const nextDay = props.targetDate || days.value[0]!
    if (day.value === nextDay) {
      await load(nextDay, force)
    } else {
      day.value = nextDay
    }
  } else if (settled.offline) {
    offlineReason.value = settled.reason
    state.value = 'offline'
  } else {
    offlineReason.value = settled.reason
    state.value = 'error'
  }
}

async function load(d: string, force = false) {
  if (!d) return
  const seq = ++loadSeq
  const book = activeBook.value
  stop()
  state.value = 'loading'
  offlineReason.value = ''
  const opts = { fastFailIfOffline: !force }
  const [p, b, a, j] = await Promise.all([
    withOfflineSettlement(() => getEmotionPath(d), opts),
    withOfflineSettlement(() => listLimits('UP', d), opts),
    withOfflineSettlement(() => getIntradayAlerts(d), opts),
    withOfflineSettlement(() => getJournal(book, d, d), opts),
  ])
  if (disposed || seq !== loadSeq) return
  points.value = p.ok && (!p.data.date || p.data.date === d) ? p.data.points : []
  boardsAvailable.value = b.ok
  journalAvailable.value = j.ok
  partialError.value = [
    !b.ok && `封板名单 · ${b.reason}`,
    !a.ok && `异动 · ${a.reason}`,
    !j.ok && `成交 · ${j.reason}`,
  ].filter(Boolean).join(' / ')
  boards.value = b.ok ? b.data : []
  alerts.value = a.ok ? a.data : []
  trips.value = j.ok ? tripsOnDay(j.data.trips, d) : []
  idx.value = Math.max(0, times.value.length - 1)
  if (p.ok && p.data.date && p.data.date !== d) {
    offlineReason.value = '情绪截面与回放日不一致'
    state.value = 'error'
  } else if (p.ok) {
    state.value = 'ok'
  } else if (p.offline) {
    offlineReason.value = p.reason
    state.value = 'offline'
  } else {
    offlineReason.value = p.reason
    state.value = 'error'
  }
}

void init(false)
watch(day, (d) => void load(d, true))
watch(activeBook, () => {
  if (day.value) void load(day.value, false)
})
watch(
  () => props.targetDate,
  (d) => {
    if (!d) return
    if (!days.value.includes(d)) days.value = [d, ...days.value]
    day.value = d
  },
)

const times = computed(() => replayTimes(points.value, day.value))
const now = computed(() => replayAt(times.value[idx.value] ?? '', points.value, boards.value, alerts.value, trips.value, day.value))
const snapshot = computed(() => now.value.point?.auction ? null : now.value.point)
const closeReport = computed(() => props.frozen?.date === day.value && formatMinute(now.value.time) >= '15:00' ? props.frozen : null)
const alertLabel = (kind: string) => kind === 'limit_up' ? '封板异动' : kind === 'break' ? '开板异动' : '急拉异动'
const replaySliderPct = computed(() => {
  const max = Math.max(1, times.value.length - 1)
  return `${Math.max(0, Math.min(100, (idx.value / max) * 100)).toFixed(1)}%`
})

function openIntradayReplay(symbol: string, at: string, side = '', reason = '', trip?: JournalTrip) {
  if (trip) {
    replayTrades.value = []
    replayTrips.value = [trip]
    replayIndex.value = 0
  } else {
    replayTrips.value = []
    replayTrades.value = [
      {
        seq: 1,
        symbol,
        side,
        time: at || day.value,
        price: null,
        quantity: null,
        amount: null,
        pnl: null,
        reason,
      },
    ]
    replayIndex.value = 0
  }
  replayOpen.value = true
}

function openDecisionSnap(symbol: string, at: string, side = '', reason = '', trip?: JournalTrip) {
  const parsedSig = trip?.signalId ? Number(trip.signalId) : NaN
  snapshotSeed.value = {
    decisionId: null,
    signalId: Number.isSafeInteger(parsedSig) && parsedSig > 0 ? parsedSig : null,
    symbol,
    side,
    decidedAt: at || day.value,
    refPrice: trip?.avgEntry ?? null,
    pnl: trip?.pnlPct ?? null,
    reason: reason || `盘中回放 ${day.value}`,
    status: trip?.status || 'intraday_event',
  }
  snapshotOpen.value = true
}

function findMatchingTrip(symbol: string): JournalTrip | undefined {
  return trips.value.find((tr) => tr.symbol === symbol)
}

function openRowContext(ev: MouseEvent, symbol: string, at: string, side = '', reason = '', trip?: JournalTrip) {
  ev.preventDefault()
  ctxTarget.value = { symbol, at, side, reason, trip }
  ctxX.value = ev.clientX
  ctxY.value = ev.clientY
  ctxOpen.value = true
}

const ctxItems = computed<NtContextMenuItem[]>(() => {
  const t = ctxTarget.value
  if (!t) return []
  return [
    {
      id: 'replay',
      label: '日内 K 线回放 (5m / 1m / 1d)',
      action: () => openIntradayReplay(t.symbol, t.at, t.side, t.reason, t.trip),
    },
    {
      id: 'snapshot',
      label: '查看决策快照',
      action: () => openDecisionSnap(t.symbol, t.at, t.side, t.reason, t.trip),
    },
    { id: 'div', divider: true },
    {
      id: 'inspect',
      label: '快查盘口与风控',
      action: () => emit('inspect-symbol', t.symbol),
    },
  ]
})

function stop() {
  playing.value = false
  if (timer) clearInterval(timer)
  timer = null
}
function play() {
  if (playing.value) {
    stop()
    return
  }
  if (idx.value >= times.value.length - 1) idx.value = 0
  playing.value = true
  timer = setInterval(() => {
    if (idx.value >= times.value.length - 1) stop()
    else idx.value++
  }, 700)
}
onBeforeUnmount(() => {
  disposed = true
  loadSeq += 1
  stop()
})
</script>

<template>
  <section class="replay" aria-label="盘中回放">
    <header class="nt-card-head">
      <div class="nt-card-head__left">
        <h2 class="nt-card-head__title">盘中回放</h2>
        <NtHint text="盘中截面取自当时的情绪采样。名单累计统计截至该时刻有首封记录的标的，含已炸板。全市场收盘结果以复盘日定稿为准。" />
        <NtBadge v-if="state === 'ok'" tone="neutral">{{ now.point?.auction ? '竞价' : '盘中采样' }}</NtBadge>
        <NtBadge v-if="state === 'ok' && snapshot?.stale" tone="warn">截面已过期</NtBadge>
        <NtBadge v-if="state === 'offline'" tone="warn">离线待同步</NtBadge>
      </div>
      <div class="nt-card-head__actions">
        <span class="nt-card-head__meta">{{ activeBook === 'LIVE' ? '实盘' : '模拟' }}</span>
        <div class="day-select">
          <NtSelect v-model="day" :options="dayOptions" aria-label="回放交易日" />
        </div>
      </div>
    </header>

    <div class="replay__body">
      <p v-if="state === 'loading'" class="muted" aria-live="polite">盘中情绪截面同步中…</p>
      <div v-else-if="state === 'offline' || state === 'error'" class="replay-empty" role="alert">
        <span>盘中回放查询失败 · {{ offlineReason }}</span>
        <NtButton size="sm" variant="quiet" @click="day ? load(day, true) : init(true)">重试回放</NtButton>
      </div>
      <div v-else-if="!times.length" class="replay-empty">
        <NtMissing label="—" reason="无情绪截面存档" />
        <span class="t3">该交易日暂无 5 分钟情绪截面，无法回放</span>
      </div>
      <template v-else>
        <div v-if="partialError" class="replay-empty" role="alert">
          <span>部分记录查询失败 · {{ partialError }}</span>
          <NtButton size="sm" variant="quiet" @click="load(day, true)">重试回放</NtButton>
        </div>
        <div class="bar">
          <NtButton size="sm" variant="quiet" :aria-label="playing ? '暂停' : '播放'" @click="play">{{ playing ? '暂停' : '播放' }}</NtButton>
          <input
            v-model.number="idx"
            type="range"
            min="0"
            :max="Math.max(0, times.length - 1)"
            step="1"
            class="nt-slider replay-slider"
            :style="{ '--nt-slider-pct': replaySliderPct }"
            aria-label="回放时刻"
            @input="stop"
          />
          <span class="mono clock" aria-live="polite">{{ formatMinute(now.time) || clock(now.time) }}</span>
        </div>

        <div class="grid">
          <dl class="kv">
            <div><dt>情绪阶段</dt><dd>{{ now.point?.auction ? '集合竞价' : phaseName(snapshot?.phase) }}</dd></div>
            <div><dt>截面涨停 / 跌停</dt><dd class="mono"><span class="up">{{ snapshot?.up ?? '—' }}</span> / <span class="down">{{ snapshot?.down ?? '—' }}</span></dd></div>
            <div><dt>截面炸板</dt><dd class="mono">{{ snapshot?.broken ?? '—' }}<template v-if="snapshot">（{{ ratioPct(snapshot.brokenRate, 0) }}）</template></dd></div>
            <div><dt>截面最高板</dt><dd class="mono">{{ snapshot?.maxHeight ?? '—' }}</dd></div>
            <template v-if="closeReport">
              <div><dt>定稿涨停 / 跌停</dt><dd class="mono">{{ closeReport.upCount ?? '—' }} / {{ closeReport.downCount ?? '—' }}</dd></div>
              <div><dt>定稿炸板 / 最高板</dt><dd class="mono">{{ closeReport.brokenCount ?? '—' }} / {{ closeReport.maxHeight ?? '—' }}</dd></div>
            </template>
            <div><dt>我的成交 ({{ activeBook }})</dt><dd class="mono">{{ journalAvailable ? now.trades.length : '—' }} 笔</dd></div>
          </dl>

          <div class="col">
            <span class="col__t">曾封板 {{ boardsAvailable ? now.sealed.length : '—' }} 只（含已炸板）</span>
            <ul class="list">
              <li
                v-for="s in now.sealed.slice(0, 10)"
                :key="s.symbol"
                class="list__item"
                :class="{ broken: s.brokenNow }"
                tabindex="0"
                title="点击快查盘口与风控，右键更多操作"
                @click="emit('inspect-symbol', s.symbol)"
                @keydown.enter.prevent="emit('inspect-symbol', s.symbol)"
                @contextmenu="openRowContext($event, s.symbol, s.at, 'buy', `${s.height ? s.height + '板' : '封板'}`)"
              >
                <span class="mono t3">{{ formatMinute(s.at) }}</span>
                <SymbolName :code="s.symbol" mode="inline" :clickable="false" />
                <span class="mono t3">{{ s.height ? `${s.height}板` : '' }}{{ s.brokenNow ? ' 已炸' : '' }}</span>
                <span class="item-acts" @click.stop>
                  <NtButton size="sm" variant="quiet" data-testid="replay-row-kline-btn" @click="openIntradayReplay(s.symbol, s.at, 'buy', `${s.height || 1}板封板`)">回放</NtButton>
                  <NtButton size="sm" variant="quiet" data-testid="replay-row-snapshot-btn" @click="openDecisionSnap(s.symbol, s.at, 'buy', `${s.height || 1}板封板`)">决策快照</NtButton>
                </span>
              </li>
            </ul>
          </div>

          <div class="col">
            <span class="col__t">异动与我的成交</span>
            <ul class="list">
              <li
                v-for="t in now.trades.slice(0, 4)"
                :key="t.symbol + t.at + t.kind"
                class="list__item mine"
                tabindex="0"
                title="点击快查盘口与风控，右键更多操作"
                @click="emit('inspect-symbol', t.symbol)"
                @keydown.enter.prevent="emit('inspect-symbol', t.symbol)"
                @contextmenu="openRowContext($event, t.symbol, t.at, t.kind === 'open' ? 'buy' : 'sell', t.kind === 'open' ? '盘中买入' : '盘中卖出', findMatchingTrip(t.symbol))"
              >
                <span class="mono t3">{{ formatMinute(t.at) }}</span>
                <SymbolName :code="t.symbol" mode="inline" :clickable="false" />
                <span class="nd-tag nd-tag--accent">{{ t.kind === 'open' ? '我买入' : `我卖出 ${ratioPct(t.pnlPct, 1)}` }}</span>
                <span class="item-acts" @click.stop>
                  <NtButton size="sm" variant="quiet" data-testid="replay-row-kline-btn" @click="openIntradayReplay(t.symbol, t.at, t.kind === 'open' ? 'buy' : 'sell', t.kind === 'open' ? '盘中买入' : '盘中卖出', findMatchingTrip(t.symbol))">回放</NtButton>
                  <NtButton size="sm" variant="quiet" data-testid="replay-row-snapshot-btn" @click="openDecisionSnap(t.symbol, t.at, t.kind === 'open' ? 'buy' : 'sell', t.kind === 'open' ? '盘中买入' : '盘中卖出', findMatchingTrip(t.symbol))">决策快照</NtButton>
                </span>
              </li>
              <li
                v-for="a in now.alerts.slice(0, 8)"
                :key="a.symbol + a.time + a.kind"
                class="list__item"
                tabindex="0"
                title="点击快查盘口与风控，右键更多操作"
                @click="emit('inspect-symbol', a.symbol)"
                @keydown.enter.prevent="emit('inspect-symbol', a.symbol)"
                @contextmenu="openRowContext($event, a.symbol, a.time, '', a.kind === 'limit_up' ? '封板异动' : a.kind === 'break' ? '开板异动' : '急拉异动')"
              >
                <span class="mono t3">{{ formatMinute(a.time) }}</span>
                <SymbolName :code="a.symbol" mode="inline" :clickable="false" />
                <span class="mono t3">{{ a.kind === 'limit_up' ? '封板' : a.kind === 'break' ? '开板' : '急拉' }} {{ a.pct != null ? `${a.pct.toFixed(1)}%` : '' }}</span>
                <span class="item-acts" @click.stop>
                  <NtButton size="sm" variant="quiet" data-testid="replay-row-kline-btn" @click="openIntradayReplay(a.symbol, a.time, '', alertLabel(a.kind))">回放</NtButton>
                  <NtButton size="sm" variant="quiet" data-testid="replay-row-snapshot-btn" @click="openDecisionSnap(a.symbol, a.time, '', alertLabel(a.kind))">决策快照</NtButton>
                </span>
              </li>
            </ul>
          </div>
        </div>
      </template>
    </div>

    <NtContextMenu
      v-model:open="ctxOpen"
      :x="ctxX"
      :y="ctxY"
      :items="ctxItems"
      aria-label="盘中回放行操作"
    />

    <TradeReplayModal
      :open="replayOpen"
      :trades="replayTrades"
      :trips="replayTrips"
      :index="replayIndex"
      initial-freq="5m"
      @update:open="replayOpen = $event"
      @update:index="replayIndex = $event"
    />

    <DecisionSnapshotModal
      :open="snapshotOpen"
      :seed="snapshotSeed"
      @update:open="snapshotOpen = $event"
      @inspect-symbol="(code) => { snapshotOpen = false; emit('inspect-symbol', code) }"
    />
  </section>
</template>

<style scoped>
.replay {
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-m);
  background: var(--nt-bg-1);
  overflow: hidden;
}

.replay__body {
  padding: 12px;
}

.day-select {
  min-width: 112px;
}

.day-select :deep(select) {
  height: 24px;
  min-height: 24px;
  font-size: var(--nt-fs-micro);
}

.bar {
  display: flex;
  align-items: center;
  gap: 12px;
}

.replay-slider {
  flex: 1;
}

.replay-offline {
  flex-direction: row;
  justify-content: space-between;
  padding: 8px 12px;
  text-align: left;
}

.replay-offline__info {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.replay-empty {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 10px 12px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-data-inset, var(--nt-bg-0));
  border: 1px solid var(--nt-border-1);
  font-size: var(--nt-fs-caption);
}

.clock {
  min-width: 48px;
  font-size: var(--nt-fs-num-lg);
  color: var(--nt-text-1);
}

.grid {
  display: grid;
  grid-template-columns: minmax(0, 0.7fr) minmax(0, 1.1fr) minmax(0, 1.2fr);
  gap: 16px;
  margin-top: 12px;
}

.kv {
  display: grid;
  align-content: start;
  gap: 8px;
  margin: 0;
}

.kv > div {
  display: flex;
  justify-content: space-between;
  font-size: var(--nt-fs-caption);
}

.kv dt {
  color: var(--nt-text-3);
}

.kv dd {
  margin: 0;
}

.col__t {
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  color: var(--nt-text-2);
}

.list {
  display: grid;
  gap: 2px;
  margin: 8px 0 0;
  padding: 0;
  list-style: none;
  font-size: var(--nt-fs-caption);
}

.list__item {
  display: grid;
  grid-template-columns: 40px minmax(0, 1fr) auto auto;
  gap: 6px;
  align-items: center;
  padding: 3px 6px;
  border-radius: var(--nt-radius-s);
  cursor: pointer;
  transition: background var(--nt-transition);
}

.list__item:hover {
  background: var(--nt-bg-2);
}

.list__item:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: -1px;
}

.list__item.broken {
  color: var(--nt-text-3);
  filter: saturate(0.6);
}

.item-acts {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  flex-shrink: 0;
}

.muted {
  margin: 0;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

.t3 {
  color: var(--nt-text-3);
}

.up {
  color: var(--nt-up);
}

.down {
  color: var(--nt-down);
}

@media (max-width: 1279px) {
  .grid {
    grid-template-columns: minmax(0, 1fr);
  }
}

:global(:root[data-motion='reduced']) .list__item,
:global(:root[data-visual-quality='eco']) .list__item {
  transition: none;
}
</style>
