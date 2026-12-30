<script setup lang="ts">
/**
 * 情报终端面板（Dockview / 专家工作台 · 曜石 Obsidian）：
 * - 消息流升级为 NtTable 虚拟滚动高密度表 + NtContextMenu 右键菜单（打开 K 线 / 问智脑 / 一键人工校准事件）；
 * - 单行工具栏内联筛选与显性操作入口（核心操作不只藏在右键菜单）；
 * - 严守「没取到 ≠ 0」数据纪律（NtMissing）、零裸色、32–40px 紧凑标题栏。
 */
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { calibrateEventImpact } from '@/api/causal'
import { hotWords, lagMinutes, SOURCE_TIER_LABEL, timeline, type HotWord, type IntelItem } from '@/api/intel'
import { listSectors, type SectorRow } from '@/api/market'
import SymbolName from '@/display/SymbolName.vue'
import { useAiRequestStore } from '@/stores/ai-request'
import { useAuthStore } from '@/stores/auth'
import { useF10Store } from '@/stores/f10'
import { usePanelLinkGroup, useSymbolStore } from '@/stores/symbol'
import NtBadge from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtContextMenu, { type NtContextMenuItem } from '@/ui/NtContextMenu.vue'
import NtEmpty from '@/ui/NtEmpty.vue'
import NtErrorGuide from '@/ui/NtErrorGuide.vue'
import NtFreshness from '@/ui/NtFreshness.vue'
import NtHint from '@/ui/NtHint.vue'
import NtInput from '@/ui/NtInput.vue'
import NtMissing from '@/ui/NtMissing.vue'
import NtSelect from '@/ui/NtSelect.vue'
import NtTable, { type NtTableColumn } from '@/ui/NtTable.vue'
import { useToast } from '@/ui/useToast'
import {
  CALIBRATION_PRESETS,
  type CalibrationPresetKey,
} from '@/workspace/cockpit/intel/narrative-metrics'
import { getWorkbench } from '@/workspace/inject'
import { consumePanelParams, onPanelParams } from '@/workspace/panel-bus'
import {
  clock,
  compactAmount,
  hotWordLabel,
  intelKindLabel,
  intText,
  messageOf,
  pnlClass,
  ppText,
  ratioPct,
} from '@/utils/format'
import { useBackendReachability } from '@/utils/offline-guard'
import { normalizeCode } from '@/utils/symbol'

interface IntelTableRow extends Record<string, unknown> {
  rowKey: string
  id: string
  time: string
  tier: string
  title: string
  source: string
  kind: string
  importance: number | null
  sentiment: number | null
  url?: string
  firstTime?: string
  firstSource?: string
  raw: IntelItem
}

const rootEl = ref<HTMLElement | null>(null)
const panelId = ref('intel')
const symbol = ref('')
const symbolStore = useSymbolStore()
const panelLink = usePanelLinkGroup(panelId)
const aiRequest = useAiRequestStore()
const auth = useAuthStore()
const f10 = useF10Store()
const toast = useToast()
const reachability = useBackendReachability()

function syncPanelIdFromDom() {
  const host = rootEl.value?.closest<HTMLElement>('[data-nt-panel-id]')
  const detected = host?.dataset.ntPanelId?.trim()
  if (detected && detected !== panelId.value) panelId.value = detected
}

/** 跟随 FDC3 联动组标的切换（isSelfEcho 回声抑制，forceSelfRefetch: false）。 */
watch(
  () => panelLink.symbol.value,
  (next) => {
    if (!next || panelLink.group.value === 'unlinked' || panelLink.isSelfEcho.value) return
    if (next !== symbol.value.trim()) {
      void loadNews(next, false)
    }
  },
)

const items = ref<IntelItem[]>([])
const words = ref<HotWord[]>([])
const sectors = ref<SectorRow[]>([])
const sentiment = ref<number | null>(null)
const error = ref('')
const loading = ref(false)
const streamOffline = ref(false)
const sideOffline = ref(false)
const offlineReason = ref('')
const highlight = ref('')
const selectedKey = ref<string>('')
const calibratingId = ref<string>('')

const intelColumns: NtTableColumn<IntelTableRow>[] = [
  { key: 'time', title: '时间', width: '76px', mono: true, sortable: true },
  { key: 'tier', title: '信源', width: '88px', sortable: true },
  { key: 'title', title: '情报标题', hideable: false },
  { key: 'kind', title: '类别', width: '80px', sortable: true },
  { key: 'importance', title: '重要度', align: 'right', width: '80px', mono: true, sortable: true },
  { key: 'sentiment', title: '情感', align: 'right', width: '92px', mono: true, sortable: true },
]

const sectorColumns: NtTableColumn<SectorRow>[] = [
  { key: 'name', title: '板块' },
  { key: 'avgPct', title: '涨跌', align: 'right', mono: true, sortable: true },
  { key: 'upLimitCount', title: '涨停数', align: 'right', mono: true, sortable: true },
  { key: 'advanceRatio', title: '上涨占比', align: 'right', mono: true, sortable: true },
  { key: 'amount', title: '成交额', align: 'right', mono: true, sortable: true },
  { key: 'overseas', title: '外围脉冲', align: 'right', mono: true, sortable: true },
  { key: 'leader', title: '龙头' },
  { key: 'leaderReason', title: '龙头逻辑' },
]

const minImportance = ref('')
const tierFilter = ref('')

const importanceOptions = [
  { value: '', label: '全部重要度' },
  { value: '3', label: '重要度 ≥3' },
  { value: '4', label: '只看重要 ≥4' },
]

const tierOptions = [
  { value: '', label: '全部信源' },
  { value: 'A', label: '法定披露 (A)' },
  { value: 'B', label: '媒体研报 (B)' },
  { value: 'C', label: '快讯社交 (C)' },
]

const filteredItems = computed(() =>
  items.value.filter((it) => {
    if (minImportance.value && (it.importance ?? 0) < Number(minImportance.value)) return false
    if (tierFilter.value && (it.tier || '').toUpperCase() !== tierFilter.value) return false
    return true
  }),
)

const tableRows = computed<IntelTableRow[]>(() =>
  filteredItems.value.map((it, idx) => ({
    rowKey: it.id || `${it.time}-${idx}-${it.title.slice(0, 12)}`,
    id: it.id,
    time: it.time,
    tier: it.tier || '',
    title: it.title,
    source: it.source,
    kind: it.kind,
    importance: it.importance,
    sentiment: it.sentiment,
    url: it.url,
    firstTime: it.firstTime,
    firstSource: it.firstSource,
    raw: it,
  })),
)

const selectedRow = computed<IntelTableRow | null>(() => {
  if (!selectedKey.value) return null
  return tableRows.value.find((r) => r.rowKey === selectedKey.value) ?? null
})

const intelFreshAt = computed(() => {
  let best: number | null = null
  for (const item of items.value) {
    const t = Date.parse(item.time)
    if (Number.isFinite(t) && (best === null || t > best)) best = t
  }
  return best
})

function activeSymbol(): string {
  return normalizeCode(symbol.value) || symbol.value.trim() || symbolStore.code || ''
}

async function loadNews(codeOverride?: string, force = false) {
  const code = (codeOverride ?? symbol.value).trim()
  if (!code) {
    error.value = '请输入代码后再读时间线'
    return
  }
  symbol.value = code
  if (codeOverride === undefined || codeOverride !== '') highlight.value = ''
  loading.value = true
  error.value = ''
  streamOffline.value = false
  const res = await reachability.settle(() => timeline(code), {
    timeoutMs: 3200,
    fastFailIfOffline: !force,
  })
  loading.value = false
  if (res.ok) {
    items.value = res.data.items
    sentiment.value = res.data.sentiment
    if (highlight.value) {
      const hit = tableRows.value.find((r) => r.id === highlight.value)
      if (hit) selectedKey.value = hit.rowKey
    }
    return
  }
  items.value = []
  sentiment.value = null
  if (res.offline) {
    streamOffline.value = true
    offlineReason.value = res.reason
    return
  }
  error.value = messageOf(res.error)
}

async function loadSide(force = false) {
  sideOffline.value = false
  const [wordRes, sectorRes] = await Promise.all([
    reachability.settle(() => hotWords(), { timeoutMs: 3200, fastFailIfOffline: !force }),
    reachability.settle(() => listSectors(12), { timeoutMs: 3200, fastFailIfOffline: !force }),
  ])
  if (wordRes.ok) words.value = wordRes.data
  if (sectorRes.ok) sectors.value = sectorRes.data
  if (!wordRes.ok && !sectorRes.ok) {
    if (wordRes.offline || sectorRes.offline) {
      sideOffline.value = true
      offlineReason.value = wordRes.reason || sectorRes.reason
    } else if (!error.value) {
      error.value = messageOf(wordRes.error)
    }
  }
}

async function refreshQuiet() {
  if (reachability.isOffline.value) return
  const [wordRes, sectorRes] = await Promise.all([
    reachability.settle(() => hotWords(), { timeoutMs: 2500 }),
    reachability.settle(() => listSectors(12), { timeoutMs: 2500 }),
  ])
  if (wordRes.ok) words.value = wordRes.data
  if (sectorRes.ok) sectors.value = sectorRes.data
  const code = symbol.value.trim()
  if (!code) return
  const res = await reachability.settle(() => timeline(code), { timeoutMs: 2500 })
  if (res.ok) {
    items.value = res.data.items
    sentiment.value = res.data.sentiment
  }
}

function wordClickable(word: HotWord): boolean {
  return word.type === 'stock'
}

function openMarket(code: string) {
  const norm = normalizeCode(code) || code
  if (!norm) return
  panelLink.broadcast(norm)
  const wb = getWorkbench()
  if (wb) wb.openPanel('market', { symbol: norm })
  else f10.openFor(norm, 'quote')
}

function askCopilot(row: IntelTableRow) {
  aiRequest.ask('event', activeSymbol(), row.title)
}

function openExternalUrl(url: string) {
  window.open(url, '_blank', 'noopener')
}

function validEventIdOf(row: IntelTableRow | null): number | null {
  if (!row) return null
  const n = Number(row.id)
  return Number.isInteger(n) && n > 0 ? n : null
}

async function calibrateRow(row: IntelTableRow, preset: CalibrationPresetKey) {
  if (auth.isViewer()) return
  const targetId = validEventIdOf(row)
  if (targetId === null) {
    toast.warn('当前消息缺少事件编号', '仅已入库事件（含正整数编号）支持人工校准。')
    return
  }
  const spec = CALIBRATION_PRESETS[preset]
  calibratingId.value = row.rowKey
  try {
    await calibrateEventImpact(targetId, spec.buildRequest(auth.operatorName), { idType: 'news' })
    toast.success(`事件已校准：${spec.shortLabel}`, row.title)
  } catch (err) {
    toast.error('事件校准失败', messageOf(err))
  } finally {
    calibratingId.value = ''
  }
}

/* ── NtContextMenu 表格行右键菜单 ─────────────────────────────────────────── */

const ctxOpen = ref(false)
const ctxX = ref(0)
const ctxY = ref(0)
const ctxRow = ref<IntelTableRow | null>(null)

function onRowClick(row: IntelTableRow) {
  selectedKey.value = row.rowKey
}

function onRowDblClick(row: IntelTableRow) {
  selectedKey.value = row.rowKey
  const code = activeSymbol()
  if (code) openMarket(code)
}

function onRowContextMenu(row: IntelTableRow, event: MouseEvent) {
  selectedKey.value = row.rowKey
  ctxRow.value = row
  ctxX.value = event.clientX
  ctxY.value = event.clientY
  ctxOpen.value = true
}

function openToolbarCalibrateMenu(event: MouseEvent) {
  if (!selectedRow.value) return
  const rect = (event.currentTarget as HTMLElement | null)?.getBoundingClientRect()
  ctxRow.value = selectedRow.value
  ctxX.value = rect ? rect.right : event.clientX
  ctxY.value = rect ? rect.bottom + 4 : event.clientY
  ctxOpen.value = true
}

const contextMenuItems = computed<NtContextMenuItem[]>(() => {
  const row = ctxRow.value
  if (!row) return []
  const code = activeSymbol()
  const calDisabled = auth.isViewer() || calibratingId.value === row.rowKey || validEventIdOf(row) === null
  const list: NtContextMenuItem[] = [
    {
      id: 'open-kline',
      label: code ? `打开 K 线 (${code})` : '打开 K 线',
      icon: 'chart',
      shortcut: 'DblClick',
      disabled: !code,
      action: () => code && openMarket(code),
    },
    {
      id: 'ask-copilot',
      label: '问智脑 · 事件推演',
      icon: 'brain',
      action: () => askCopilot(row),
    },
    {
      id: 'open-f10',
      label: '打开个股全景',
      icon: 'expand',
      shortcut: 'F10',
      disabled: !code,
      action: () => code && f10.openFor(code, 'quote'),
    },
    { id: 'div-cal', divider: true },
    {
      id: 'cal-priced-in',
      label: `校准：${CALIBRATION_PRESETS.priced_in.shortLabel}`,
      icon: 'check',
      disabled: calDisabled,
      action: () => void calibrateRow(row, 'priced_in'),
    },
    {
      id: 'cal-rumor',
      label: `校准：${CALIBRATION_PRESETS.rumor.shortLabel} (T4)`,
      icon: 'warning',
      danger: true,
      disabled: calDisabled,
      action: () => void calibrateRow(row, 'rumor'),
    },
    {
      id: 'cal-red-alert',
      label: `校准：${CALIBRATION_PRESETS.red_alert.shortLabel}`,
      icon: 'signal',
      danger: true,
      disabled: calDisabled,
      action: () => void calibrateRow(row, 'red_alert'),
    },
  ]
  if (row.url) {
    list.push({ id: 'div-url', divider: true })
    list.push({
      id: 'open-url',
      label: '打开公告 / 原文外链',
      icon: 'link',
      action: () => openExternalUrl(row.url!),
    })
  }
  return list
})

function applyPanelParams(params: Record<string, unknown>) {
  const code = typeof params.symbol === 'string' ? normalizeCode(params.symbol) : ''
  if (!code) return
  highlight.value = typeof params.highlight === 'string' ? params.highlight : ''
  panelLink.broadcast(code)
  void loadNews(code)
}

const offPanelParams = onPanelParams('intel', applyPanelParams)

const QUIET_POLL_MS = 30_000
let pollTimer: ReturnType<typeof setInterval> | undefined

onMounted(() => {
  syncPanelIdFromDom()
  window.addEventListener('nt:panel-id-assigned', syncPanelIdFromDom)
  void loadSide()
  const params = consumePanelParams('intel')
  if (params) applyPanelParams(params)
  pollTimer = setInterval(() => {
    if (document.hidden) return
    void refreshQuiet()
  }, QUIET_POLL_MS)
})

onBeforeUnmount(() => {
  if (pollTimer) clearInterval(pollTimer)
  window.removeEventListener('nt:panel-id-assigned', syncPanelIdFromDom)
  offPanelParams()
})
</script>

<template>
  <div ref="rootEl" class="nt-page intel-view" @contextmenu.prevent>
    <!-- 紧凑单行页头 + 工具栏（AGENTS §6 #19/#20/#21） -->
    <header class="iv-head">
      <div class="iv-head__left">
        <h1 class="nt-title">情报</h1>
        <NtHint
          text="虚拟滚动高密度消息流：双击行打开 K 线，右键行呼出上下文菜单（打开 K 线 / 问智脑 / 一键事件校准）。情感口径 -1（利空）至 +1（利好）。"
        />
        <NtFreshness label="情报" :at="intelFreshAt" />
        <NtBadge
          v-if="sentiment != null"
          :tone="sentiment > 0.15 ? 'up' : sentiment < -0.15 ? 'down' : 'neutral'"
          class="mono"
        >
          情感 {{ sentiment > 0 ? '+' : '' }}{{ sentiment.toFixed(2) }}
        </NtBadge>
      </div>

      <form class="iv-toolbar" @submit.prevent="loadNews(undefined, true)">
        <NtInput v-model="symbol" placeholder="600519.SH" mono aria-label="证券代码" class="iv-code-input" />
        <NtButton size="sm" variant="primary" :loading="loading" @click="loadNews(undefined, true)">时间线</NtButton>
        <NtSelect v-model="minImportance" :options="importanceOptions" class="iv-sel" aria-label="重要度筛选" />
        <NtSelect v-model="tierFilter" :options="tierOptions" class="iv-sel" aria-label="信源分层筛选" />
      </form>
    </header>

    <NtErrorGuide v-if="error" :error="error" />

    <div class="iv-split">
      <!-- 主栏：NtTable 虚拟滚动消息流 -->
      <section class="nt-panel iv-stream-panel" aria-label="消息流">
        <header class="iv-panel-head">
          <div class="iv-panel-head__left">
            <h2 class="iv-panel-title">消息流</h2>
            <span v-if="items.length" class="iv-count mono">{{ tableRows.length }} / {{ items.length }}</span>
          </div>

          <div class="iv-panel-head__acts">
            <NtButton
              size="sm"
              variant="quiet"
              :disabled="!activeSymbol()"
              @click="openMarket(activeSymbol())"
            >
              K线
            </NtButton>
            <NtButton
              size="sm"
              variant="quiet"
              :disabled="!selectedRow"
              @click="selectedRow && askCopilot(selectedRow)"
            >
              问智脑
            </NtButton>
            <NtButton
              size="sm"
              variant="quiet"
              :disabled="!selectedRow || auth.isViewer() || validEventIdOf(selectedRow) === null"
              @click="openToolbarCalibrateMenu($event)"
            >
              校准
            </NtButton>
          </div>
        </header>

        <NtTable
          :columns="intelColumns"
          :rows="tableRows"
          row-key="rowKey"
          table-id="intel-view-stream"
          :virtual="true"
          height="460px"
          dense
          clickable
          :selected-key="selectedKey"
          empty="输入代码读取时间线，或点击右侧个股热词快速加载。"
          @row-click="onRowClick"
          @row-dblclick="onRowDblClick"
          @row-contextmenu="onRowContextMenu"
        >
          <template #empty>
            <div v-if="streamOffline" class="nt-offline-state iv-offline" role="status">
              <span class="nt-offline-state__badge">离线</span>
              <span class="nt-offline-state__title">暂无数据 · 离线</span>
              <span class="nt-offline-state__meta">{{ offlineReason || '后端情报服务离线，时间线暂不可达 · 情感 —' }}</span>
              <NtButton size="sm" variant="quiet" @click="loadNews(undefined, true)">重新连接</NtButton>
            </div>
            <NtEmpty
              v-else
              state="empty"
              :title="items.length ? '当前筛选下没有消息' : '还没有这条时间线'"
              :hint="items.length ? '放宽重要度或信源筛选条件即可查看全部消息。' : '在上方输入股票代码或点击右侧个股热词加载。'"
            />
          </template>

          <template #cell-time="{ value }">
            <span class="mono iv-time">{{ clock(value) || '—' }}</span>
          </template>

          <template #cell-tier="{ row }">
            <NtBadge v-if="row.tier" :tone="row.tier === 'A' ? 'accent' : 'neutral'">
              {{ SOURCE_TIER_LABEL[row.tier] || row.tier }}
            </NtBadge>
            <NtMissing v-else label="—" />
          </template>

          <template #cell-title="{ row }">
            <div class="iv-title-cell" :class="{ 'is-hit': highlight && row.id === highlight }">
              <span class="iv-title-text" :title="row.title">{{ row.title }}</span>
              <NtBadge
                v-if="lagMinutes(row.raw) != null"
                tone="neutral"
                :title="`首发 ${clock(row.firstTime)} · ${row.firstSource || '未知'}`"
              >
                晚{{ lagMinutes(row.raw) }}m
              </NtBadge>
              <NtBadge v-else-if="row.firstTime" tone="success">首发</NtBadge>
              <span v-if="row.source" class="iv-src">{{ row.source }}</span>
              <button
                v-if="row.url"
                type="button"
                class="iv-ext"
                @click.stop="openExternalUrl(row.url)"
              >
                原文
              </button>
            </div>
          </template>

          <template #cell-kind="{ value }">
            <span class="iv-kind">{{ value ? intelKindLabel(String(value)) : '—' }}</span>
          </template>

          <template #cell-importance="{ value }">
            <NtBadge v-if="typeof value === 'number' && value >= 4" tone="warn" class="mono">P{{ value }}</NtBadge>
            <span v-else-if="typeof value === 'number'" class="mono iv-muted">P{{ value }}</span>
            <NtMissing v-else label="—" />
          </template>

          <template #cell-sentiment="{ value }">
            <span v-if="typeof value === 'number'" class="mono" :class="pnlClass(value)">
              {{ value > 0 ? '+' : '' }}{{ value.toFixed(2) }}
            </span>
            <NtMissing v-else label="—" />
          </template>
        </NtTable>
      </section>

      <!-- 侧栏：热词 + 板块 / 外围 -->
      <div class="iv-side">
        <section class="nt-panel" aria-label="热词">
          <header class="iv-panel-head">
            <h2 class="iv-panel-title">热词</h2>
            <NtBadge v-if="sideOffline && !words.length" tone="warn" dot>离线</NtBadge>
            <span v-else class="iv-count mono">{{ words.length }}</span>
          </header>
          <div v-if="sideOffline && !words.length" class="nt-offline-state iv-offline" role="status">
            <span class="nt-offline-state__badge">离线</span>
            <span class="nt-offline-state__title">暂无数据 · 离线</span>
            <span class="nt-offline-state__meta">{{ offlineReason || '后端离线 · 热词读数 —' }}</span>
            <NtButton size="sm" variant="quiet" @click="loadSide(true)">重试</NtButton>
          </div>
          <p v-else-if="!words.length" class="nt-empty">热词未返回。</p>
          <ul v-else class="iv-words">
            <li v-for="word in words" :key="word.type + word.target" class="iv-words__row">
              <SymbolName v-if="wordClickable(word)" :code="word.target" @click="loadNews(word.target, true)" />
              <span v-else class="iv-words__label">{{ hotWordLabel(word.target, word.type) }}</span>
              <strong class="mono iv-words__val">{{ word.score ?? word.count ?? '—' }}</strong>
            </li>
          </ul>
        </section>

        <section class="nt-panel" aria-label="板块与外围脉冲">
          <header class="iv-panel-head">
            <h2 class="iv-panel-title">板块 / 外围</h2>
            <NtBadge v-if="sideOffline && !sectors.length" tone="warn" dot>离线</NtBadge>
            <span v-else-if="sectors[0]?.asOf" class="iv-count mono">{{ clock(sectors[0].asOf) }}</span>
          </header>
          <NtTable :columns="sectorColumns" :rows="sectors" row-key="name" dense empty="板块未返回">
            <template #empty>
              <div v-if="sideOffline" class="nt-offline-state iv-offline" role="status">
                <span class="nt-offline-state__badge">离线</span>
                <span class="nt-offline-state__title">暂无数据 · 离线</span>
                <span class="nt-offline-state__meta">{{ offlineReason || '后端离线 · 板块脉冲 —' }}</span>
                <NtButton size="sm" variant="quiet" @click="loadSide(true)">重试</NtButton>
              </div>
              <p v-else class="nt-empty">板块未返回</p>
            </template>
            <template #cell-avgPct="{ value }">
              <span :class="pnlClass(value)">{{ ppText(value) }}</span>
            </template>
            <template #cell-upLimitCount="{ value }">{{ intText(value) }}</template>
            <template #cell-advanceRatio="{ value }">{{ ratioPct(value, 0) }}</template>
            <template #cell-amount="{ value }">{{ compactAmount(value) }}</template>
            <template #cell-overseas="{ value }">
              <span :class="pnlClass(value)">{{ ppText(value) }}</span>
            </template>
            <template #cell-leader="{ value }">
              <SymbolName v-if="value" :code="String(value)" @click="openMarket(String(value))" />
              <NtMissing v-else label="—" />
            </template>
          </NtTable>
        </section>
      </div>
    </div>

    <NtContextMenu
      v-model:open="ctxOpen"
      :x="ctxX"
      :y="ctxY"
      :items="contextMenuItems"
      aria-label="情报行右键菜单"
      @close="ctxRow = null"
    />
  </div>
</template>

<style scoped>
.intel-view {
  gap: 12px;
}

.iv-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  min-height: 36px;
  flex-wrap: nowrap;
}

.iv-head__left {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  white-space: nowrap;
}

.iv-toolbar {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex-wrap: nowrap;
  flex-shrink: 0;
}

.iv-toolbar :deep(.nt-btn) {
  white-space: nowrap;
  flex-shrink: 0;
}

.iv-code-input {
  width: 132px;
}

.iv-code-input :deep(input) {
  height: 28px;
  min-height: 28px;
}

.iv-sel :deep(select) {
  height: 28px;
  min-height: 28px;
  min-width: 108px;
  font-size: var(--nt-fs-caption);
}

.iv-split {
  display: grid;
  grid-template-columns: minmax(0, 2.3fr) minmax(300px, 1fr);
  gap: 12px;
  align-items: start;
}

@media (max-width: 1120px) {
  .iv-split {
    grid-template-columns: minmax(0, 1fr);
  }
}

.iv-side {
  display: flex;
  flex-direction: column;
  gap: 12px;
  min-width: 0;
}

.iv-stream-panel {
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.iv-stream-panel :deep(.nt-table table) {
  table-layout: fixed;
  width: 100%;
  min-width: 664px;
}

.iv-panel-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  min-height: 32px;
  max-height: 40px;
  padding-bottom: 8px;
  border-bottom: 1px solid var(--nt-border-0);
  flex-wrap: nowrap;
}

.iv-panel-head__left,
.iv-panel-head__acts {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex-wrap: nowrap;
}

.iv-panel-title {
  margin: 0;
  font-size: var(--nt-fs-panel);
  font-weight: 600;
  line-height: 1.35;
  color: var(--nt-text-1);
  white-space: nowrap;
}

.iv-count {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.iv-time {
  color: var(--nt-text-3);
  font-size: var(--nt-fs-caption);
}

.iv-title-cell {
  display: inline-flex;
  width: 100%;
  align-items: center;
  gap: 8px;
  max-width: 100%;
  min-width: 0;
}

.iv-title-cell.is-hit {
  padding-left: 8px;
  border-left: 2px solid var(--nt-accent);
}

.iv-title-text {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  max-width: 420px;
  color: var(--nt-text-1);
}

.iv-src {
  max-width: 9em;
  overflow: hidden;
  text-overflow: ellipsis;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  white-space: nowrap;
}

.iv-kind {
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
}

.iv-muted {
  color: var(--nt-text-3);
}

.iv-ext {
  padding: 0;
  border: 0;
  background: none;
  color: var(--nt-accent);
  font-family: var(--nt-font-sans);
  font-size: var(--nt-fs-micro);
  cursor: pointer;
  white-space: nowrap;
}

.iv-ext:hover {
  text-decoration: underline;
}

.iv-words {
  list-style: none;
  margin: 8px 0 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.iv-words__row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  height: 28px;
  padding: 0 4px;
  border-bottom: 1px solid var(--nt-border-0);
  font-size: var(--nt-fs-body);
}

.iv-words__row:last-child {
  border-bottom: none;
}

.iv-words__label {
  color: var(--nt-text-1);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.iv-words__val {
  color: var(--nt-text-2);
  font-size: var(--nt-fs-caption);
}

.iv-offline {
  margin-top: 6px;
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}
</style>
