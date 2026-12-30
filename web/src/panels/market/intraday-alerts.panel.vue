<script setup lang="ts">
/**
 * 盘中异动流（M02 P0-4 · Obsidian 终端卡片）：急拉（3min ≥1.5%）/ 封板 / 开板，同类 5min 去重，竞价落定清零。
 * REST 回填经 withOfflineSettlement() 离线收敛，WS alert/move 帧实时前置；
 * 点击行经 usePanelLinkGroup() 广播标的（含 sourcePanelId 回声抑制）。
 */
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { getIntradayAlerts, type IntradayAlert, type IntradayAlertKind } from '@/api/market'
import SymbolName from '@/display/SymbolName.vue'
import { usePanelLinkGroup } from '@/stores/symbol'
import NtBadge from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtErrorGuide from '@/ui/NtErrorGuide.vue'
import NtFreshness from '@/ui/NtFreshness.vue'
import NtHint from '@/ui/NtHint.vue'
import NtIcon from '@/ui/NtIcon.vue'
import NtTable, { type NtTableColumn } from '@/ui/NtTable.vue'
import { statusOf, type StatusTone } from '@/ui/status-map'
import { clock, messageOf } from '@/utils/format'
import { withOfflineSettlement } from '@/utils/offline-guard'
import { loadPanelPrefs, savePanelPrefs } from '@/utils/panel-prefs'
import { dataFrame } from '@/ws/data-frame'
import { onPush, subscribe, type WsPushMessage } from '@/ws/hub'

const PCT_CHOICES = [
  { v: 0, t: '全部' },
  { v: 1.5, t: '≥1.5%' },
  { v: 3, t: '≥3%' },
  { v: 5, t: '≥5%' },
]
const KINDS: { k: IntradayAlertKind; t: string; tone: StatusTone }[] = [
  { k: 'surge', t: statusOf('move.surge').text, tone: statusOf('move.surge').tone },
  { k: 'limit_up', t: statusOf('move.limit_up').text, tone: statusOf('move.limit_up').tone },
  { k: 'break', t: statusOf('move.break').text, tone: statusOf('move.break').tone },
]
const PUSH_RELOAD_MIN_INTERVAL_MS = 15000
const MAX_ROWS = 300
const PREFS_KEY = 'nt.prefs.intraday-alerts.v1'
const PREFS_ALLOW = {
  minPct: ['0', '1.5', '3', '5'],
  scope: ['all', 'watch'],
  kind_surge: ['on', 'off'],
  kind_limit_up: ['on', 'off'],
  kind_break: ['on', 'off'],
} as const
const savedPrefs = loadPanelPrefs(PREFS_KEY, PREFS_ALLOW)

const pageEl = ref<HTMLElement | null>(null)
const panelId = ref('intraday-alerts')
const panelLink = usePanelLinkGroup(panelId)
const selectedSymbol = ref('')

watch(
  panelLink.symbol,
  (sym) => {
    if (panelLink.isSelfEcho.value) return
    if (sym) selectedSymbol.value = sym
  },
  { immediate: true },
)

const rows = ref<IntradayAlert[]>([])
const seen = new Set<string>()
const loading = ref(false)
const liveCount = ref(0)
const error = ref('')
const offlineReason = ref('')
const minPct = ref(savedPrefs.minPct !== undefined ? Number(savedPrefs.minPct) : 0)
const watchOnly = ref(savedPrefs.scope === 'watch')
const kindOn = ref<Record<IntradayAlertKind, boolean>>({
  surge: savedPrefs.kind_surge !== 'off',
  limit_up: savedPrefs.kind_limit_up !== 'off',
  break: savedPrefs.kind_break !== 'off',
})

interface AlertTableRow extends IntradayAlert, Record<string, unknown> {
  rowKey: string
}

const columns: NtTableColumn<AlertTableRow>[] = [
  { key: 'time', title: '时间', width: '74px', mono: true, sortable: true },
  { key: 'symbol', title: '证券', kind: 'symbol', symbolMode: 'inline', width: '150px', hideable: false },
  { key: 'kind', title: '类别', width: '76px', sortable: true },
  { key: 'pct', title: '幅度', align: 'right', mono: true, sortable: true, width: '84px' },
  { key: 'price', title: '现价', align: 'right', mono: true, sortable: true, width: '80px' },
]

const shown = computed<AlertTableRow[]>(() =>
  rows.value
    .filter((r) => kindOn.value[r.kind])
    .slice(0, 200)
    .map((r) => ({ ...r, rowKey: `${r.symbol}-${r.kind}-${r.time}` })),
)

const emptyMessage = computed(() => {
  if (loading.value) return '读取中…'
  if (error.value) return '异动读取失败，请重试'
  if (rows.value.length) return '当前类别筛选下无异动'
  if (watchOnly.value) return '当前筛选下候选股无异动，可关闭「只看候选」查看全市场'
  if (minPct.value > 0) return '当前幅度下无异动，可切换至「全部」'
  return '当日暂无异动记录'
})

const latestAt = computed<number | null>(() => {
  let best = NaN
  for (const r of rows.value) {
    const t = Date.parse(r.time || '')
    if (Number.isFinite(t)) best = Number.isNaN(best) ? t : Math.max(best, t)
  }
  return Number.isNaN(best) ? null : best
})

function key(r: { symbol: string; kind: string; time: string }): string {
  return `${r.symbol}|${r.kind}|${r.time}`
}

function today(): string {
  const d = new Date()
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`
}

let loadSequence = 0
let disposed = false
let activeAbort: AbortController | null = null

async function load(forceRetry = false) {
  activeAbort?.abort()
  const ctrl = new AbortController()
  activeAbort = ctrl
  const sequence = ++loadSequence
  loading.value = true
  error.value = ''
  if (forceRetry) offlineReason.value = ''

  const res = await withOfflineSettlement(() => getIntradayAlerts(today(), minPct.value, watchOnly.value), {
    timeoutMs: 3500,
    fastFailIfOffline: !forceRetry,
    signal: ctrl.signal,
  })
  if (disposed || sequence !== loadSequence) return

  if (!res.ok) {
    if (res.offline) {
      offlineReason.value = res.reason
      error.value = ''
    } else {
      offlineReason.value = ''
      error.value = messageOf(res.error)
    }
    loading.value = false
    return
  }

  offlineReason.value = ''
  seen.clear()
  const merged: IntradayAlert[] = []
  for (const r of res.data) {
    const k = key(r)
    if (seen.has(k)) continue
    seen.add(k)
    merged.push(r)
  }
  rows.value = merged.slice(0, MAX_ROWS)
  loading.value = false
}

function onRowClick(row: AlertTableRow) {
  if (!row.symbol) return
  selectedSymbol.value = row.symbol
  panelLink.broadcast(row.symbol, row.name || undefined, { forceSelfRefetch: false })
}

function onPushMessage(msg: WsPushMessage) {
  if (msg.topic !== 'alert' || msg.event !== 'move') return
  liveCount.value++
  if (watchOnly.value) {
    dataFrame.scheduleThrottled('intraday-alerts', PUSH_RELOAD_MIN_INTERVAL_MS, () => {
      if (!disposed) void load()
    })
    return
  }
  const d = (msg.data ?? {}) as Record<string, unknown>
  const kind = String(d.kind ?? '')
  if (kind !== 'surge' && kind !== 'limit_up' && kind !== 'break') return
  const pct = typeof d.pct === 'number' ? d.pct : null
  if (minPct.value > 0 && (pct == null || pct < minPct.value)) return
  const row: IntradayAlert = {
    symbol: String(d.symbol ?? ''),
    name: String(d.name ?? ''),
    kind,
    time: String(d.time ?? ''),
    pct,
    price: typeof d.price === 'number' ? d.price : null,
  }
  const k = key(row)
  if (seen.has(k)) return
  seen.add(k)
  rows.value = [row, ...rows.value].slice(0, MAX_ROWS)
}

function syncPanelIdFromDom() {
  const host = pageEl.value?.closest<HTMLElement>('[data-nt-panel-id]')
  const detected = host?.dataset.ntPanelId?.trim()
  if (detected && detected !== panelId.value) panelId.value = detected
}

let offPush: (() => void) | undefined
let unsubscribe: (() => void) | undefined

onMounted(() => {
  syncPanelIdFromDom()
  window.addEventListener('nt:panel-id-assigned', syncPanelIdFromDom)
  void load()
  unsubscribe = subscribe('alert')
  offPush = onPush(onPushMessage)
})

onBeforeUnmount(() => {
  disposed = true
  loadSequence++
  activeAbort?.abort()
  activeAbort = null
  window.removeEventListener('nt:panel-id-assigned', syncPanelIdFromDom)
  offPush?.()
  unsubscribe?.()
})

watch([minPct, watchOnly], () => {
  void load()
})

watch(
  [minPct, watchOnly, kindOn],
  () =>
    savePanelPrefs(PREFS_KEY, PREFS_ALLOW, {
      minPct: String(minPct.value),
      scope: watchOnly.value ? 'watch' : 'all',
      kind_surge: kindOn.value.surge ? 'on' : 'off',
      kind_limit_up: kindOn.value.limit_up ? 'on' : 'off',
      kind_break: kindOn.value.break ? 'on' : 'off',
    }),
  { deep: true },
)
</script>

<template>
  <div ref="pageEl" class="nt-terminal-card ia">
    <header class="nt-card-head">
      <div class="nt-card-head__left">
        <h1 class="nt-card-head__title">异动流</h1>
        <NtHint text="急拉 ≥1.5%/3min · 封板 / 开板实时流，同类 5min 去重，竞价落定清零；点击行同步联动组标的。" placement="bottom" />
        <NtBadge v-if="liveCount" tone="warn" dot>{{ liveCount }} 条实时</NtBadge>
      </div>
      <div class="nt-card-head__actions">
        <NtFreshness label="异动" :at="latestAt" />
        <NtButton size="sm" variant="quiet" :loading="loading" @click="load(true)">刷新</NtButton>
      </div>
    </header>

    <div class="nt-card-subbar ia-subbar" role="region" aria-label="异动筛选条件">
      <div class="chips" role="group" aria-label="幅度筛选">
        <button
          v-for="c in PCT_CHOICES"
          :key="c.v"
          type="button"
          :class="{ on: minPct === c.v }"
          @click="minPct = c.v"
        >
          {{ c.t }}
        </button>
      </div>
      <div class="chips" role="group" aria-label="类别筛选">
        <button
          v-for="c in KINDS"
          :key="c.k"
          type="button"
          :class="{ on: kindOn[c.k] }"
          @click="kindOn[c.k] = !kindOn[c.k]"
        >
          {{ c.t }}
        </button>
      </div>
      <button type="button" class="watch" :class="{ on: watchOnly }" @click="watchOnly = !watchOnly">只看候选</button>
    </div>

    <div class="ia-body">
      <div v-if="offlineReason && !rows.length" class="ia-offline-wrap">
        <div class="nt-offline-state" role="status" aria-live="polite">
          <span class="nt-offline-state__badge">
            <NtIcon name="warning" :size="12" />
            <span>后端离线</span>
          </span>
          <div class="nt-offline-state__title">异动流服务暂不可达</div>
          <div class="nt-offline-state__meta">{{ offlineReason }} · 缺失读数以 — 表达</div>
          <NtButton size="sm" variant="primary" :loading="loading" @click="load(true)">重新连接</NtButton>
        </div>
      </div>

      <template v-else>
        <NtErrorGuide v-if="error" :error="error" />
        <NtTable
          class="ia-table"
          :columns="columns"
          :rows="shown"
          row-key="rowKey"
          dense
          virtual
          clickable
          height="100%"
          :empty="emptyMessage"
          @row-click="onRowClick"
        >
          <template #cell-time="{ row }">
            <span class="mono t3">{{ clock(row.time) || '—' }}</span>
          </template>
          <template #cell-symbol="{ row }">
            <SymbolName v-if="row.symbol" :code="row.symbol" mode="inline" :clickable="false" />
            <template v-else>—</template>
          </template>
          <template #cell-kind="{ row }">
            <NtBadge :tone="KINDS.find((c) => c.k === row.kind)?.tone ?? 'neutral'" dot>
              {{ KINDS.find((c) => c.k === row.kind)?.t ?? row.kind }}
            </NtBadge>
          </template>
          <template #cell-pct="{ row }">
            <span :class="row.pct != null && row.pct > 0 ? 'up' : row.pct != null && row.pct < 0 ? 'down' : 't3'">
              {{ row.pct == null ? '—' : `${row.pct >= 0 ? '+' : ''}${row.pct.toFixed(2)}%` }}
            </span>
          </template>
          <template #cell-price="{ row }">
            <span class="mono">{{ row.price == null ? '—' : row.price.toFixed(2) }}</span>
          </template>
        </NtTable>
      </template>
    </div>
  </div>
</template>

<style scoped>
.ia {
  height: 100%;
  min-height: 0;
}

.ia-subbar {
  display: flex;
  align-items: center;
  gap: var(--nt-sp-2);
  height: 28px;
  min-height: 28px;
  padding: 0 var(--nt-sp-3);
  background: var(--nt-data-bg);
  border-bottom: 1px solid var(--nt-border-1);
  overflow-x: auto;
  scrollbar-width: none;
  flex-shrink: 0;
}

.ia-subbar::-webkit-scrollbar {
  display: none;
}

.chips {
  display: inline-flex;
  align-items: center;
  gap: 2px;
  padding: 2px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-0);
  flex-shrink: 0;
}

.chips button {
  height: 18px;
  min-height: 0;
  padding: 0 6px;
  border: 0;
  border-radius: var(--nt-radius-s);
  background: transparent;
  color: var(--nt-text-2);
  font-size: var(--nt-fs-micro);
  line-height: 1;
  white-space: nowrap;
  cursor: pointer;
}

.chips button.on {
  background: var(--nt-accent-soft);
  color: var(--nt-accent);
  font-weight: 600;
}

.watch {
  height: 22px;
  min-height: 0;
  padding: 0 8px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  background: transparent;
  color: var(--nt-text-2);
  font-size: var(--nt-fs-micro);
  line-height: 1;
  white-space: nowrap;
  cursor: pointer;
  flex-shrink: 0;
}

.watch.on {
  border-color: var(--nt-accent);
  background: var(--nt-accent-soft);
  color: var(--nt-accent);
  font-weight: 600;
}

.ia-body {
  flex: 1 1 auto;
  min-height: 0;
  display: flex;
  flex-direction: column;
  overflow: hidden;
  background: var(--nt-data-bg);
}

.ia-table {
  flex: 1 1 auto;
  min-height: 0;
  border: 0;
  border-radius: 0;
}

.ia-offline-wrap {
  flex: 1 1 auto;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: var(--nt-sp-4);
}

.up {
  color: var(--nt-up);
}

.down {
  color: var(--nt-down);
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

.t3 {
  color: var(--nt-text-3);
}
</style>
