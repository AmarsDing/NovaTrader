<script setup lang="ts">
/**
 * 情报与追踪 ·「席位追踪」区块（统一 UnifiedLhbSeatRow 口径，Wave 2 Track C）：
 * - 与 LhbSeatEcologyCard 共用 lhb-seat-ecology.ts 四维画像 Schema、1日榜 vs 3日榜口径隔离、
 *   盘中强制「T-1 龙虎榜」交易日期戳、T+1/T+5 胜率、净买额与席位协同/陷阱信号；
 * - 接入 withOfflineSettlement() + AbortSignal 透传，离线 <1s 收敛并支持重试；
 * - 样本少于 30 标 `*` 提示「样本不足」。
 */
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { getSeatStats, type SeatStatsReply } from '@/api/market'
import SymbolName from '@/display/SymbolName.vue'
import NtBadge from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtHint from '@/ui/NtHint.vue'
import NtMissing from '@/ui/NtMissing.vue'
import NtSegmented, { type SegmentOption } from '@/ui/NtSegmented.vue'
import { compactAmount, pnlClass } from '@/utils/format'
import { withOfflineSettlement, type SettlementStatus } from '@/utils/offline-guard'
import { serverNow } from '@/utils/server-clock'
import { formatDateTime } from '@/utils/time'
import {
  adaptSeatStatsToUnified,
  evaluateSeatSynergy,
  evaluateSeatWarning,
  filterSeatsByScope,
  formatLhbDateStamp,
  formatSeatPremium,
  formatSeatWinRate,
  seatDimensionOf,
  shortSeatName,
  type LhbScope,
  type UnifiedLhbSeatRow,
} from '@/workspace/cockpit/intel/lhb-seat-ecology'

const SCOPE_OPTIONS: SegmentOption[] = [
  { value: '1d', label: '1日榜' },
  { value: '3d', label: '3日榜' },
]

const props = withDefaults(
  defineProps<{
    nowMs?: number
  }>(),
  {
    nowMs: undefined,
  },
)

const emit = defineEmits<{
  (e: 'inspect-symbol', symbol: string): void
  (e: 'select-seat', seat: UnifiedLhbSeatRow): void
}>()

const SETTLE_TIMEOUT_MS = 6500
const data = ref<SeatStatsReply | null>(null)
const status = ref<SettlementStatus>('loading')
const offlineReason = ref('')
const scope = ref<LhbScope>('1d')

let loadSeq = 0
let activeCtrl: AbortController | null = null

async function load(force = false): Promise<void> {
  const seq = ++loadSeq
  activeCtrl?.abort()
  const ctrl = new AbortController()
  activeCtrl = ctrl

  status.value = 'loading'
  offlineReason.value = ''

  const res = await withOfflineSettlement((signal) => getSeatStats('', 30, { signal }, true), {
    timeoutMs: SETTLE_TIMEOUT_MS,
    fastFailIfOffline: !force,
    signal: ctrl.signal,
  })
  if (seq !== loadSeq || ctrl.signal.aborted) return

  if (res.ok) {
    data.value = res.data
    status.value = 'ready'
    return
  }
  if (res.offline) {
    status.value = 'offline'
    offlineReason.value = res.reason
    return
  }
  status.value = 'error'
}

onMounted(() => {
  void load(false)
})

onBeforeUnmount(() => {
  activeCtrl?.abort()
  activeCtrl = null
})

defineExpose({ refresh: () => load(true) })

const unifiedRows = computed(() => adaptSeatStatsToUnified(data.value))
const scopedRows = computed(() =>
  [...filterSeatsByScope(unifiedRows.value, scope.value)]
    .sort((a, b) => (b.sampleCnt ?? 0) - (a.sampleCnt ?? 0))
    .slice(0, 12),
)

const dateStamp = computed(() => formatLhbDateStamp(data.value?.tradeDate, props.nowMs ?? serverNow()))
</script>

<template>
  <section class="nd-sec" aria-label="席位追踪">
    <header class="nd-sec__head nt-card-head">
      <h2 class="nd-sec__title">席位追踪</h2>
      <NtHint :text="`按上榜原因区分单日和连续三日榜。各榜按近 60 个交易日上榜次数取前 12 席，净买额按同一窗口累计。因果台统计累计画像。查询时间 ${formatDateTime(data?.asOf) || '—'}。`" />
      <NtBadge v-if="data?.found && scopedRows.length" :tone="dateStamp.isTMinusOne ? 'warn' : 'neutral'" class="nd-mono" :title="dateStamp.tooltip">
        {{ dateStamp.text }}
      </NtBadge>
      <div class="nd-sec__meta">
        <NtSegmented
          :model-value="scope"
          :options="SCOPE_OPTIONS"
          size="sm"
          @update:model-value="scope = $event === '3d' ? '3d' : '1d'"
        />
      </div>
    </header>

    <div v-if="status === 'loading'" class="nd-blank">读取中</div>
    <div v-else-if="status === 'offline'" class="nd-blank seat-state" role="status">
      <span>暂无数据 · 离线（{{ offlineReason || '后端不可达' }}）</span>
      <NtButton size="sm" variant="quiet" @click="load(true)">重试</NtButton>
    </div>
    <div v-else-if="status === 'error'" class="nd-blank seat-state" role="alert">
      <span>席位统计没有返回。</span>
      <NtButton size="sm" variant="quiet" @click="load(true)">重试</NtButton>
    </div>
    <p v-else-if="scope === '3d' && !scopedRows.length" class="nd-blank" role="status">
      交易日快照未提供独立的 3 日榜统计。
    </p>
    <p v-else-if="!data?.found || !scopedRows.length" class="nd-blank" role="status">
      <span class="nd-mono">{{ data?.tradeDate || '—' }}</span> 暂无席位统计快照。因果台展示累计画像，不能据此判断当日是否有席位上榜。
    </p>
    <table v-else class="nd-tbl">
      <thead>
        <tr>
          <th scope="col">席位 / 生态</th>
          <th scope="col" class="r">上榜</th>
          <th scope="col" class="r">T+1 胜率</th>
          <th scope="col" class="r">T+1 均</th>
          <th scope="col" class="r">T+5 胜率</th>
          <th scope="col" class="r">净买额</th>
          <th scope="col" class="r">信号</th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="r in scopedRows" :key="r.seatName">
          <td class="seat" :title="r.seatName">
            <div class="seat-wrap">
              <NtBadge :tone="seatDimensionOf(r.seatTag).tone">{{ seatDimensionOf(r.seatTag).shortLabel }}</NtBadge>
              <button type="button" class="seat-btn" @click="emit('select-seat', r)">{{ shortSeatName(r.seatName) }}</button>
              <button
                v-for="refItem in (r.recentSymbols ?? []).slice(0, 1)"
                :key="refItem.symbol"
                type="button"
                class="seat-sym"
                @click="emit('inspect-symbol', refItem.symbol)"
              >
                <SymbolName :code="refItem.symbol" :name="refItem.name" mode="compact" :clickable="false" />
              </button>
            </div>
          </td>
          <td class="r nd-mono">
            {{ r.sampleCnt ?? '—' }}<span v-if="r.sampleCnt != null && r.sampleCnt < 30" class="t3">*</span>
          </td>
          <td class="r nd-mono">{{ formatSeatWinRate(r.winRateT1) ?? '—' }}</td>
          <td class="r nd-mono" :class="pnlClass(r.avgPremiumT1)">{{ formatSeatPremium(r.avgPremiumT1) ?? '—' }}</td>
          <td class="r nd-mono">{{ formatSeatWinRate(r.winRateT5) ?? '—' }}</td>
          <td class="r nd-mono" :class="pnlClass(r.netBuyAmount)">
            <template v-if="r.netBuyAmount != null">{{ r.netBuyAmount > 0 ? '+' : '' }}{{ compactAmount(r.netBuyAmount) }}</template>
            <NtMissing v-else label="—" />
          </td>
          <td class="r">
            <NtBadge
              v-if="evaluateSeatWarning(r)"
              :tone="evaluateSeatWarning(r)!.tone"
              :title="evaluateSeatWarning(r)!.reason"
            >
              {{ evaluateSeatWarning(r)!.label }}
            </NtBadge>
            <NtBadge
              v-else-if="evaluateSeatSynergy(r, scopedRows)"
              :tone="evaluateSeatSynergy(r, scopedRows)!.tone"
              :title="evaluateSeatSynergy(r, scopedRows)!.reason"
            >
              {{ evaluateSeatSynergy(r, scopedRows)!.label }}
            </NtBadge>
            <NtMissing v-else label="—" />
          </td>
        </tr>
      </tbody>
    </table>
    <p v-if="scopedRows.some((r) => r.sampleCnt != null && r.sampleCnt < 30)" class="nd-blank foot">* 样本不足 30 次</p>
  </section>
</template>

<style scoped>
.seat {
  max-width: 220px;
}

.seat-wrap {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  max-width: 100%;
  min-width: 0;
}

.seat-btn {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  padding: 0;
  border: 0;
  background: none;
  color: var(--nt-text-1);
  font: inherit;
  cursor: pointer;
}

.seat-btn:hover {
  color: var(--nt-accent);
  text-decoration: underline;
}

.seat-sym {
  height: 18px;
  padding: 0 5px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-bg-2);
  color: var(--nt-accent);
  font-size: var(--nt-fs-micro);
  cursor: pointer;
}

.seat-state {
  display: flex;
  align-items: center;
  gap: 8px;
}

.t3 {
  color: var(--nt-text-3);
}

.foot {
  padding-top: 4px;
}

.up {
  color: var(--nt-up);
}

.down {
  color: var(--nt-down);
}
</style>
