<script setup lang="ts">
import { computed, onBeforeUnmount, ref, shallowRef } from 'vue'
import { listSignalHistory, type SignalItem } from '@/api/signals'
import NtButton from '@/ui/NtButton.vue'
import NtModal from '@/ui/NtModal.vue'
import NtSegmented from '@/ui/NtSegmented.vue'
import NtTable, { type NtTableColumn } from '@/ui/NtTable.vue'
import { sideLabel } from '@/utils/format'
import { serverNow } from '@/utils/server-clock'
import { formatDate, formatDateTime } from '@/utils/time'
import {
  effectiveTicketScore,
  matchesRadarFilter,
  riskRewardValue,
  sortDeskTickets,
  toDeskTicket,
  type DeskTicketSortKey,
  type RadarFilter,
} from '@/view/decision-desk'
import { rangeStart } from '@/view/panorama'

// 只读历史独立加载。不能合并进信号 store，也不向作战页发出选股或预填事件。
const open = ref(false)
const loading = ref(false)
const failed = ref(false)
const history = shallowRef<SignalItem[]>([])
const filter = ref<RadarFilter>('all')
const sort = ref<DeskTicketSortKey>('time')
const filters = [
  { value: 'all', label: '全部' },
  { value: 'gold', label: '黄金≥80' },
  { value: 'buy', label: '买入' },
  { value: 'warn', label: '异议/降级' },
]
const sorts = [
  { value: 'score', label: '分↓' },
  { value: 'time', label: '时↓' },
  { value: 'rr', label: 'R:R↓' },
]
const tickets = computed(() => history.value.map((s) => toDeskTicket(s)))
const rows = computed(() =>
  sortDeskTickets(tickets.value.filter((t) => matchesRadarFilter(t, filter.value)), sort.value, true)
    .map((t) => ({
      id: t.id,
      symbol: t.symbol,
      name: t.name || '—',
      time: formatDateTime(t.time) || '—',
      side: sideLabel(t.side),
      source: t.degraded ? '规则分' : '综合分',
      score: effectiveTicketScore(t)?.toFixed(2) ?? '—',
      rr: riskRewardValue(t)?.toFixed(2) ?? '—',
    })),
)
const columns = computed<NtTableColumn<(typeof rows.value)[number]>[]>(() => [
  { key: 'symbol', title: '代码', width: '106px', mono: true },
  { key: 'name', title: '名称' },
  { key: 'time', title: sort.value === 'time' ? '信号时间 ↓' : '信号时间', width: '178px', mono: true },
  { key: 'side', title: '方向', width: '64px' },
  { key: 'source', title: '口径', width: '76px' },
  { key: 'score', title: sort.value === 'score' ? '有效分 ↓' : '有效分', align: 'right', width: '86px' },
  { key: 'rr', title: sort.value === 'rr' ? 'R:R ↓' : 'R:R', align: 'right', width: '72px' },
])

let sequence = 0
function close() {
  ++sequence
  open.value = false
  history.value = []
}
onBeforeUnmount(close)

async function load() {
  const seq = ++sequence
  open.value = true
  failed.value = false
  loading.value = true
  history.value = []
  const end = formatDate(serverNow())
  const start = rangeStart(end, 29)
  const found = new Map<string, SignalItem>()
  try {
    let offset = 0
    while (seq === sequence) {
      const page = await listSignalHistory({ start, end, status: 'expired', limit: 500, offset })
      if (seq !== sequence) return
      const previous = found.size
      for (const s of page.items) {
        if (s.id && s.status.toLowerCase() === 'expired') found.set(s.id, s)
      }
      if (!page.hasMore) break
      if (previous === found.size) throw new Error('历史信号分页未推进')
      offset += page.items.length
    }
    if (seq === sequence) history.value = [...found.values()]
  } catch {
    if (seq === sequence) failed.value = true
  } finally {
    if (seq === sequence) loading.value = false
  }
}
</script>

<template>
  <NtButton variant="quiet" size="sm" class="history-open" aria-haspopup="dialog" @click="load">过期回看</NtButton>
  <NtModal :open="open" width="792px" title="已过期信号 · 近 30 日只读" @update:open="close">
    <div class="expired-signals">
      <div class="expired-signals__tools">
        <NtSegmented v-model="filter" size="sm" aria-label="历史筛选" :options="filters" />
        <NtSegmented v-model="sort" size="sm" aria-label="历史排序" :options="sorts" />
        <span class="mono" role="status" aria-live="polite">
          {{ loading ? '读取中' : failed ? '—' : rows.length + ' / ' + tickets.length + ' 条' }}
        </span>
        <NtButton size="sm" :loading="loading" @click="load">{{ failed ? '重试' : '刷新' }}</NtButton>
      </div>
      <div v-if="failed" role="alert">未能读取已过期信号，请检查连接后重试。</div>
      <NtTable
        v-else
        :key="filter + sort"
        :columns="columns"
        :rows="rows"
        :loading="loading"
        row-key="id"
        height="min(54vh, 460px)"
        dense
        :empty="tickets.length ? '当前筛选条件下无匹配信号' : '近 30 日没有已过期信号'"
      />
    </div>
  </NtModal>
</template>

<style scoped>
.history-open {
  flex-shrink: 0;
  white-space: nowrap;
}
.expired-signals {
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  gap: 12px;
}
.expired-signals__tools {
  display: flex;
  align-items: center;
  gap: 8px;
  white-space: nowrap;
  overflow-x: auto;
}
.expired-signals__tools .mono {
  margin-left: auto;
  color: var(--nt-text-2);
  font-size: var(--nt-fs-body);
}
.expired-signals :deep(.nt-table) {
  max-height: min(54vh, 460px);
  overflow: auto;
}
[role='alert'] {
  color: var(--nt-danger);
}
</style>
