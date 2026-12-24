<script setup lang="ts">
/**
 * 复盘与绩效 ·「盘中回放」（2C-Hub-Review 升级）：
 * - 响应 `account.book`（SIM / LIVE）自动重拉当日成交记录（带单调序号防乱序）；
 * - 已封板股票、我的成交、异动流水均支持点击 / Enter 发射 `inspect-symbol` 联动作战中枢快查盘口；
 * - 支持 `suppressOfflineBanner` 单顶栏离线收敛，绝不堆叠重复离线框。
 */
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { getEmotionPath, getIntradayAlerts, getLadder, listLimits, type EmotionPathPoint, type IntradayAlert } from '@/api/market'
import { getJournal, type JournalTrip } from '@/api/journal'
import type { LimitBoard } from '@/api/types/market'
import SymbolName from '@/display/SymbolName.vue'
import NtBadge from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtHint from '@/ui/NtHint.vue'
import NtMissing from '@/ui/NtMissing.vue'
import { useAccountStore } from '@/stores/account'
import { replayAt, replayTimes, tripsOnDay } from '@/view/replay'
import { withOfflineSettlement } from '@/utils/offline-guard'
import { clock, phaseName, ratioPct } from '@/utils/format'
import { formatMinute } from '@/utils/time'

withDefaults(
  defineProps<{
    suppressOfflineBanner?: boolean
  }>(),
  {
    suppressOfflineBanner: false,
  },
)

const emit = defineEmits<{
  (e: 'inspect-symbol', code: string): void
}>()

const account = useAccountStore()
const activeBook = computed<'SIM' | 'LIVE'>(() => (account.book === 'LIVE' ? 'LIVE' : 'SIM'))

const day = ref('')
const days = ref<string[]>([])
const points = ref<EmotionPathPoint[]>([])
const boards = ref<LimitBoard[]>([])
const alerts = ref<IntradayAlert[]>([])
const trips = ref<JournalTrip[]>([])
const state = ref<'loading' | 'ok' | 'offline' | 'error'>('loading')
const offlineReason = ref('')
const idx = ref(0)
const playing = ref(false)
let timer: ReturnType<typeof setInterval> | null = null
let loadSeq = 0

async function init(force = false) {
  const seq = ++loadSeq
  state.value = 'loading'
  offlineReason.value = ''
  const settled = await withOfflineSettlement(() => getLadder(10), {
    timeoutMs: 1200,
    fastFailIfOffline: !force,
  })
  if (seq !== loadSeq) return
  if (settled.ok) {
    days.value = settled.data.days.map((d) => d.tradeDate).filter(Boolean)
    if (!days.value.length) {
      day.value = ''
      points.value = []
      state.value = 'ok'
      return
    }
    const nextDay = days.value[0]!
    if (day.value === nextDay) {
      await load(nextDay, force)
    } else {
      day.value = nextDay
    }
  } else if (settled.offline) {
    offlineReason.value = settled.reason
    state.value = 'offline'
  } else {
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
  const opts = { timeoutMs: 1200, fastFailIfOffline: !force }
  const [p, b, a, j] = await Promise.all([
    withOfflineSettlement(() => getEmotionPath(d), opts),
    withOfflineSettlement(() => listLimits('UP', d), opts),
    withOfflineSettlement(() => getIntradayAlerts(d), opts),
    withOfflineSettlement(() => getJournal(book, d, d), opts),
  ])
  if (seq !== loadSeq) return
  points.value = p.ok ? p.data.points : []
  boards.value = b.ok ? b.data : []
  alerts.value = a.ok ? a.data : []
  trips.value = j.ok ? tripsOnDay(j.data.trips, d) : []
  idx.value = Math.max(0, times.value.length - 1)
  if (p.ok) {
    state.value = 'ok'
  } else if (p.offline) {
    offlineReason.value = p.reason
    state.value = 'offline'
  } else {
    state.value = 'error'
  }
}

void init(false)
watch(day, (d) => void load(d, false))
watch(activeBook, () => {
  if (day.value) void load(day.value, false)
})

const times = computed(() => replayTimes(points.value, day.value))
const now = computed(() => replayAt(times.value[idx.value] ?? '', points.value, boards.value, alerts.value, trips.value, day.value))
const replaySliderPct = computed(() => {
  const max = Math.max(1, times.value.length - 1)
  return `${Math.max(0, Math.min(100, (idx.value / max) * 100)).toFixed(1)}%`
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
onBeforeUnmount(stop)
</script>

<template>
  <section class="nd-sec replay" aria-label="盘中回放">
    <header class="nd-sec__head">
      <h2 class="nd-sec__title">盘中回放</h2>
      <NtHint text="选一个交易日，拖动时间轴或点播放，按 5 分钟情绪截面重放：当时的涨停、跌停、炸板与情绪阶段，到那一刻已封板的股票，最近的异动，以及自己的开平仓。点击任意标的行可快查盘口。" />
      <span class="nd-sec__hint nd-mono">{{ activeBook === 'LIVE' ? '实盘' : '模拟' }}</span>
      <div class="nd-sec__meta">
        <NtBadge v-if="state === 'offline'" tone="warn">离线待同步</NtBadge>
        <label class="day">
          <span class="sr">交易日</span>
          <select v-model="day" aria-label="回放交易日">
            <option v-for="d in days" :key="d" :value="d">{{ d }}</option>
          </select>
        </label>
      </div>
    </header>
    <div class="nd-sec__body">
      <p v-if="state === 'loading'" class="muted">盘中情绪截面同步中…</p>
      <div v-else-if="state === 'offline' && !suppressOfflineBanner" class="nt-offline-state replay-offline">
        <div class="replay-offline__info">
          <span class="nt-offline-state__badge">离线待同步</span>
          <span class="nt-offline-state__meta">盘中情绪截面回放 —（{{ offlineReason || '后端 admin 未连接' }}）</span>
        </div>
        <NtButton size="sm" variant="quiet" @click="day ? load(day, true) : init(true)">手动重试</NtButton>
      </div>
      <div v-else-if="state === 'offline'" class="replay-empty">
        <NtMissing label="—" reason="离线待同步" />
        <span class="t3">盘中 5 分钟情绪截面回放待后端同步</span>
      </div>
      <p v-else-if="state === 'error'" class="muted">这天的情绪分时没有返回。</p>
      <div v-else-if="!times.length" class="replay-empty">
        <NtMissing label="—" reason="无情绪截面存档" />
        <span class="t3">该交易日暂无 5 分钟情绪截面，无法回放</span>
      </div>
      <template v-else>
        <div class="bar">
          <button type="button" class="play" :aria-label="playing ? '暂停' : '播放'" @click="play">{{ playing ? '暂停' : '播放' }}</button>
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
          <span class="mono clock">{{ formatMinute(now.time) || clock(now.time) }}</span>
        </div>

        <div class="grid">
          <dl class="kv">
            <div><dt>情绪阶段</dt><dd>{{ phaseName(now.point?.phase) }}</dd></div>
            <div><dt>涨停 / 跌停</dt><dd class="mono"><span class="up">{{ now.point?.up ?? '—' }}</span> / <span class="down">{{ now.point?.down ?? '—' }}</span></dd></div>
            <div><dt>炸板</dt><dd class="mono">{{ now.point?.broken ?? '—' }}（{{ ratioPct(now.point?.brokenRate ?? null, 0) }}）</dd></div>
            <div><dt>最高板</dt><dd class="mono">{{ now.point?.maxHeight || '—' }}</dd></div>
            <div><dt>我的成交 ({{ activeBook }})</dt><dd class="mono">{{ now.trades.length }} 笔</dd></div>
          </dl>

          <div class="col">
            <span class="col__t">已封板 {{ now.sealed.length }} 只</span>
            <ul class="list">
              <li
                v-for="s in now.sealed.slice(0, 10)"
                :key="s.symbol"
                class="list__item"
                :class="{ broken: s.brokenNow }"
                tabindex="0"
                title="点击快查盘口与风控"
                @click="emit('inspect-symbol', s.symbol)"
                @keydown.enter.prevent="emit('inspect-symbol', s.symbol)"
              >
                <span class="mono t3">{{ formatMinute(s.at) }}</span>
                <SymbolName :code="s.symbol" mode="inline" :clickable="false" />
                <span class="mono t3">{{ s.height ? `${s.height}板` : '' }}{{ s.brokenNow ? ' 已炸' : '' }}</span>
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
                title="点击快查盘口与风控"
                @click="emit('inspect-symbol', t.symbol)"
                @keydown.enter.prevent="emit('inspect-symbol', t.symbol)"
              >
                <span class="mono t3">{{ formatMinute(t.at) }}</span>
                <SymbolName :code="t.symbol" mode="inline" :clickable="false" />
                <span class="nd-tag nd-tag--accent">{{ t.kind === 'open' ? '我买入' : `我卖出 ${ratioPct(t.pnlPct, 1)}` }}</span>
              </li>
              <li
                v-for="a in now.alerts.slice(0, 8)"
                :key="a.symbol + a.time + a.kind"
                class="list__item"
                tabindex="0"
                title="点击快查盘口与风控"
                @click="emit('inspect-symbol', a.symbol)"
                @keydown.enter.prevent="emit('inspect-symbol', a.symbol)"
              >
                <span class="mono t3">{{ formatMinute(a.time) }}</span>
                <SymbolName :code="a.symbol" mode="inline" :clickable="false" />
                <span class="mono t3">{{ a.kind === 'limit_up' ? '封板' : a.kind === 'break' ? '开板' : '急拉' }} {{ a.pct != null ? `${a.pct.toFixed(1)}%` : '' }}</span>
              </li>
            </ul>
          </div>
        </div>
      </template>
    </div>
  </section>
</template>

<style scoped>
.replay {
  border-top: 1px solid var(--nt-border-1);
}

.day select {
  height: 28px;
  padding: 0 8px;
  border: 0;
  border-radius: var(--nt-ctl-radius, var(--nt-radius-s));
  background: var(--nt-field-bg, var(--nt-bg-0));
  box-shadow: inset 0 0 0 1px var(--nt-field-border, var(--nt-border-1));
  color: var(--nt-text-1);
  font: inherit;
  font-size: var(--nt-fs-caption);
}

.bar {
  display: flex;
  align-items: center;
  gap: 12px;
}

.play {
  min-width: 56px;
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
  border: 1px solid var(--nt-border-0);
  font-size: var(--nt-fs-caption);
}

.clock {
  min-width: 48px;
  font-size: var(--nt-fs-num-lg);
  color: var(--nt-text-1);
}

.grid {
  display: grid;
  grid-template-columns: minmax(0, 0.8fr) minmax(0, 1fr) minmax(0, 1.2fr);
  gap: 24px;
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
  grid-template-columns: 40px minmax(0, 1fr) auto;
  gap: 8px;
  align-items: baseline;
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
  opacity: 0.55;
}

.muted {
  margin: 0;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.sr {
  position: absolute;
  width: 1px;
  height: 1px;
  overflow: hidden;
  clip: rect(0 0 0 0);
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
</style>
