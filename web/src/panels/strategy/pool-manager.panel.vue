<script setup lang="ts">
/**
 * 股池/黑名单面板（M06）：候选股分池查看 + 活跃黑名单表格 + 快捷操作（看图 / 拉黑 / 移出）。
 * 候选列表带 stage/pool 分组和回测收益（retT1/T3/T5）；所有网络调用包裹 withOfflineSettlement()。
 */
import { computed, onMounted, ref, watch } from 'vue'
import * as httpApi from '@/api/http'
import { getOpsReadiness, type OpsReadiness } from '@/api/ops'
import { getRiskState } from '@/api/risk'
import { addBlacklist, listCandidates, removeBlacklist, type Candidate } from '@/api/strategy'
import NtBlockerCard from '@/display/NtBlockerCard.vue'
import { useAuthStore } from '@/stores/auth'
import { useSymbolStore } from '@/stores/symbol'
import NtBadge from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtErrorGuide from '@/ui/NtErrorGuide.vue'
import NtHint from '@/ui/NtHint.vue'
import NtInput from '@/ui/NtInput.vue'
import NtSelect from '@/ui/NtSelect.vue'
import NtTable, { type NtTableColumn } from '@/ui/NtTable.vue'
import { openDeeplink } from '@/utils/deeplink'
import { clock, messageOf, missLabel, pnlClass, price, ratioPct } from '@/utils/format'
import { withOfflineSettlement } from '@/utils/offline-guard'
import { loadPanelPrefs, savePanelPrefs } from '@/utils/panel-prefs'
import { normalizeCode } from '@/utils/symbol'
import { getWorkbench } from '@/workspace/inject'

const auth = useAuthStore()
const symbolStore = useSymbolStore()

const hasHttpApiError = (() => {
  try {
    return Object.prototype.hasOwnProperty.call(httpApi, 'ApiError') && typeof (httpApi as Record<string, unknown>).ApiError === 'function'
  } catch {
    return false
  }
})()
async function safeSettle<T>(task: () => Promise<T>, force = true) {
  if (hasHttpApiError) {
    return withOfflineSettlement(task, { timeoutMs: 3500, fastFailIfOffline: !force })
  }
  try {
    const data = await task()
    return { ok: true as const, data, offline: false as const, reason: '' }
  } catch (err) {
    return { ok: false as const, offline: false as const, error: err, reason: messageOf(err) }
  }
}

// W3-2 面板偏好持久化：键版勿改，旧档自然失效。
const PREFS_KEY = 'nt.prefs.pool-manager.v1'
const PREFS_ALLOW = { pool: '*', stage: '*' } as const
const prefs = loadPanelPrefs(PREFS_KEY, PREFS_ALLOW)

const LOCAL_BL_KEY = 'nt.pool.blacklist.v1'

interface LocalBlacklistEntry {
  symbol: string
  reason: string
  operator: string
  addedAt: string
}

function loadLocalBlacklist(): LocalBlacklistEntry[] {
  try {
    const raw = localStorage.getItem(LOCAL_BL_KEY)
    if (!raw) return []
    const parsed = JSON.parse(raw) as unknown
    if (!Array.isArray(parsed)) return []
    return parsed.filter(
      (item): item is LocalBlacklistEntry =>
        Boolean(item) && typeof item === 'object' && typeof (item as LocalBlacklistEntry).symbol === 'string',
    )
  } catch {
    return []
  }
}

function saveLocalBlacklist(list: LocalBlacklistEntry[]) {
  try {
    localStorage.setItem(LOCAL_BL_KEY, JSON.stringify(list))
  } catch {
    /* localStorage 不可用时忽略 */
  }
}

const items = ref<Candidate[]>([])
const riskBlacklistSymbols = ref<string[]>([])
const localBlacklist = ref<LocalBlacklistEntry[]>(loadLocalBlacklist())
const loading = ref(false)
const error = ref('')
/** 候选池至少成功读到过一次；没读到时计数写「没取到」，不写 0 只。 */
const poolLoaded = ref(false)
const offlineReason = ref('')
const pool = ref(prefs.pool ?? '')
const stage = ref(prefs.stage ?? '')
const blSymbol = ref('')
const blReason = ref('')
const blBusy = ref(false)
const actingSymbol = ref('')

const pools = computed(() => [...new Set(items.value.map((r) => r.pool).filter(Boolean))].sort())
const stages = computed(() => [...new Set(items.value.map((r) => r.stage).filter(Boolean))].sort())

const filtered = computed(() =>
  items.value.filter((r) => (!pool.value || r.pool === pool.value) && (!stage.value || r.stage === stage.value)),
)

watch([pool, stage], () => savePanelPrefs(PREFS_KEY, PREFS_ALLOW, { pool: pool.value, stage: stage.value }))

watch(pools, (list) => {
  if (list.length && pool.value && !list.includes(pool.value)) pool.value = ''
})
watch(stages, (list) => {
  if (list.length && stage.value && !list.includes(stage.value)) stage.value = ''
})

interface CandidateRow extends Candidate, Record<string, unknown> {
  ops: string
}

const columns: NtTableColumn<CandidateRow>[] = [
  { key: 'tradeDate', title: '交易日', mono: true, width: '92px' },
  { key: 'symbol', title: '证券', kind: 'symbol', symbolMode: 'inline', width: '148px' },
  { key: 'pool', title: '池', width: '76px' },
  { key: 'stage', title: '阶段', width: '76px' },
  { key: 'ruleScore', title: '规则分', align: 'right', mono: true, width: '68px' },
  { key: 'aiScore', title: 'AI 分', align: 'right', mono: true, width: '64px' },
  { key: 'finalScore', title: '综合分', align: 'right', mono: true, width: '68px' },
  { key: 'refPrice', title: '参考价', align: 'right', mono: true, width: '74px' },
  { key: 'retT1', title: 'T+1', align: 'right', width: '66px' },
  { key: 'retT3', title: 'T+3', align: 'right', width: '66px' },
  { key: 'retT5', title: 'T+5', align: 'right', width: '66px' },
  { key: 'missReason', title: '未入选原因' },
  { key: 'ops', title: '操作', width: '112px' },
]
const rows = computed<CandidateRow[]>(() => filtered.value.map((r) => ({ ...r, ops: r.symbol })))

interface BlacklistRow extends Record<string, unknown> {
  symbol: string
  source: string
  reason: string
  addedAt: string
  ops: string
}

const blacklistColumns: NtTableColumn<BlacklistRow>[] = [
  { key: 'symbol', title: '证券', kind: 'symbol', symbolMode: 'inline', width: '150px' },
  { key: 'source', title: '来源', width: '88px' },
  { key: 'reason', title: '原因' },
  { key: 'addedAt', title: '记录时刻', mono: true, width: '92px' },
  { key: 'ops', title: '快捷操作', width: '124px' },
]

/** 汇总活跃黑名单：风控配置 blacklist + 候选池命中黑名单标的 + 本端通过接口维护的记录。 */
const blacklistRows = computed<BlacklistRow[]>(() => {
  const bySymbol = new Map<string, BlacklistRow>()
  for (const sym of riskBlacklistSymbols.value) {
    const code = normalizeCode(sym) || sym.toUpperCase()
    if (!code) continue
    bySymbol.set(code, {
      symbol: code,
      source: '风控配置',
      reason: '风控参数 blacklist',
      addedAt: '—',
      ops: code,
    })
  }
  for (const cand of items.value) {
    const miss = (cand.missReason || '').toLowerCase()
    const stg = (cand.stage || '').toLowerCase()
    if (miss.includes('black') || miss.includes('黑名单') || stg.includes('black')) {
      const code = normalizeCode(cand.symbol) || cand.symbol.toUpperCase()
      if (!code || bySymbol.has(code)) continue
      bySymbol.set(code, {
        symbol: code,
        source: '扫描命中',
        reason: missLabel(cand.missReason) || '黑名单剔除',
        addedAt: cand.tradeDate || '—',
        ops: code,
      })
    }
  }
  for (const entry of localBlacklist.value) {
    const code = normalizeCode(entry.symbol) || entry.symbol.toUpperCase()
    if (!code) continue
    bySymbol.set(code, {
      symbol: code,
      source: entry.operator ? `人工(${entry.operator})` : '人工维护',
      reason: entry.reason || '策略黑名单',
      addedAt: entry.addedAt ? clock(entry.addedAt) : '—',
      ops: code,
    })
  }
  return [...bySymbol.values()].sort((a, b) => a.symbol.localeCompare(b.symbol))
})

/* ---------- W3b.b 拦截位：扫描链闸门就绪引导卡（R-UI-30/36） ---------- */

const SCAN_GATES = ['datahub_sources', 'llm_config']
const readiness = ref<OpsReadiness | null>(null)
const scanBlockers = computed(() => (readiness.value?.blockers ?? []).filter((b) => SCAN_GATES.includes(b.gate)))

async function refreshReadiness(force = true) {
  const res = await safeSettle(() => getOpsReadiness(), force)
  if (res.ok) readiness.value = res.data
}

function parseBlacklistParam(raw: string | undefined): string[] {
  if (!raw) return []
  return raw
    .split(/[\s,;，；]+/)
    .map((s) => s.trim())
    .filter(Boolean)
}

async function load(force = true) {
  loading.value = true
  error.value = ''
  const [candRes, riskState] = await Promise.all([
    safeSettle(() => listCandidates(), force),
    getRiskState().catch(() => null),
  ])
  loading.value = false
  if (candRes.ok) {
    items.value = candRes.data
    poolLoaded.value = true
    offlineReason.value = ''
  } else if (candRes.offline) {
    offlineReason.value = candRes.reason
  } else {
    error.value = candRes.reason
  }
  if (riskState) {
    riskBlacklistSymbols.value = parseBlacklistParam(riskState.params['blacklist'])
  }
}

function openChart(code: string) {
  const norm = normalizeCode(code) || code
  if (!norm) return
  symbolStore.setSymbol(norm, 'pool-manager')
  getWorkbench()?.openPanel('market', { symbol: norm })
}

async function blAdd(overrideSymbol?: string, overrideReason?: string) {
  const raw = overrideSymbol ?? blSymbol.value
  const symbol = normalizeCode(raw) || raw.trim().toUpperCase()
  if (!symbol) return
  const reason = (overrideReason ?? blReason.value).trim()
  blBusy.value = true
  actingSymbol.value = symbol
  error.value = ''
  try {
    const operator = auth.operatorName || 'web'
    await addBlacklist({ symbol, reason, operator })
    localBlacklist.value = [
      { symbol, reason, operator, addedAt: new Date().toISOString() },
      ...localBlacklist.value.filter((item) => item.symbol !== symbol),
    ]
    saveLocalBlacklist(localBlacklist.value)
    if (!overrideSymbol) {
      blSymbol.value = ''
      blReason.value = ''
    }
    await load(true)
  } catch (err) {
    error.value = messageOf(err)
  } finally {
    blBusy.value = false
    actingSymbol.value = ''
  }
}

async function blRemove(overrideSymbol?: string) {
  const raw = overrideSymbol ?? blSymbol.value
  const symbol = normalizeCode(raw) || raw.trim().toUpperCase()
  if (!symbol) return
  blBusy.value = true
  actingSymbol.value = symbol
  error.value = ''
  try {
    await removeBlacklist(symbol)
    localBlacklist.value = localBlacklist.value.filter((item) => item.symbol !== symbol)
    saveLocalBlacklist(localBlacklist.value)
    if (!overrideSymbol) blSymbol.value = ''
    await load(true)
  } catch (err) {
    error.value = messageOf(err)
  } finally {
    blBusy.value = false
    actingSymbol.value = ''
  }
}

onMounted(() => {
  void load()
  void refreshReadiness()
})
</script>

<template>
  <div class="nt-page pm">
    <header class="nt-card-head pm-head">
      <div class="pm-head__left">
        <h1 class="nt-title">股池 / 黑名单</h1>
        <NtHint text="展示策略候选池（规则分/AI 分/后验收益 T+1/3/5）与活跃黑名单。黑名单标的会被策略扫描剔除，移出后立即恢复。" />
        <NtBadge tone="neutral" class="mono">候选 {{ filtered.length }}/{{ items.length }}</NtBadge>
        <NtBadge tone="warn" class="mono">黑名单 {{ blacklistRows.length }}</NtBadge>
      </div>
      <NtButton size="sm" :loading="loading" @click="load(true); void refreshReadiness(true)">刷新</NtButton>
    </header>

    <div v-if="offlineReason" class="pm-offline" role="status">
      <span>股池服务离线收敛：{{ offlineReason }}</span>
      <NtButton size="sm" variant="ghost" @click="load(true)">重试</NtButton>
    </div>

    <NtBlockerCard
      v-if="readiness && !readiness.ready && scanBlockers.length"
      :ready="false"
      :blockers="scanBlockers"
      :as-of="clock(readiness.asOf)"
      title="扫描链前置检查"
      @navigate="openDeeplink"
    />

    <div class="nt-card-subbar filters">
      <NtSelect
        v-model="pool"
        :options="[{ value: '', label: '全部池' }, ...pools.map((p) => ({ value: p, label: p }))]"
      />
      <NtSelect
        v-model="stage"
        :options="[{ value: '', label: '全部阶段' }, ...stages.map((s) => ({ value: s, label: s }))]"
      />
    </div>

    <NtErrorGuide :error="error" />

    <section class="nt-terminal-card pm-card">
      <div class="nt-card-head">
        <h2 class="nt-panel__title">候选股</h2>
        <span class="nt-note">{{ poolLoaded ? `${filtered.length} 只` : '没取到' }}</span>
      </div>
      <NtTable
        :columns="columns"
        :rows="rows"
        row-key="id"
        dense
        :empty="loading ? '读取中…' : error ? '候选股未返回——点上方刷新重试' : '今日还没有候选股——股池标的经策略扫描出入池后在这里展开'"
      >
        <template #cell-refPrice="{ row }">{{ price(row.refPrice) }}</template>
        <template #cell-retT1="{ row }">
          <span :class="pnlClass(row.retT1)">{{ ratioPct(row.retT1) }}</span>
        </template>
        <template #cell-retT3="{ row }">
          <span :class="pnlClass(row.retT3)">{{ ratioPct(row.retT3) }}</span>
        </template>
        <template #cell-retT5="{ row }">
          <span :class="pnlClass(row.retT5)">{{ ratioPct(row.retT5) }}</span>
        </template>
        <template #cell-missReason="{ row }">{{ missLabel(row.missReason) }}</template>
        <template #cell-ops="{ row }">
          <div class="ops" @click.stop>
            <NtButton size="sm" variant="quiet" @click="openChart(row.symbol)">看图</NtButton>
            <NtButton
              v-if="!auth.isViewer()"
              size="sm"
              variant="ghost"
              :loading="blBusy && actingSymbol === row.symbol"
              @click="blAdd(row.symbol, '股池快捷拉黑')"
            >
              拉黑
            </NtButton>
          </div>
        </template>
      </NtTable>
    </section>

    <section class="nt-terminal-card pm-card">
      <div class="nt-card-head">
        <h2 class="nt-panel__title">活跃黑名单</h2>
        <span class="nt-note">{{ poolLoaded || blacklistRows.length ? `${blacklistRows.length} 只（扫描自动剔除）` : '没取到' }}</span>
      </div>

      <div v-if="!auth.isViewer()" class="bl">
        <NtInput v-model="blSymbol" placeholder="000001.SZ" mono class="bl__symbol" />
        <NtInput v-model="blReason" placeholder="原因（可选）" class="bl__reason" />
        <NtButton size="sm" variant="primary" :loading="blBusy" :disabled="!blSymbol.trim()" @click="blAdd()">加入</NtButton>
        <NtButton size="sm" variant="danger" :loading="blBusy" :disabled="!blSymbol.trim()" @click="blRemove()">移出</NtButton>
      </div>

      <NtTable
        :columns="blacklistColumns"
        :rows="blacklistRows"
        row-key="symbol"
        dense
        :empty="poolLoaded ? '黑名单是空的' : '黑名单没取到，不代表没有拉黑的股票'"
      >
        <template #cell-source="{ row }">
          <NtBadge tone="neutral">{{ row.source }}</NtBadge>
        </template>
        <template #cell-ops="{ row }">
          <div class="ops" @click.stop>
            <NtButton size="sm" variant="quiet" @click="openChart(row.symbol)">看图</NtButton>
            <NtButton
              v-if="!auth.isViewer()"
              size="sm"
              variant="danger"
              :loading="blBusy && actingSymbol === row.symbol"
              @click="blRemove(row.symbol)"
            >
              移出
            </NtButton>
          </div>
        </template>
      </NtTable>
    </section>
  </div>
</template>

<style scoped>
.pm {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.pm-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  min-height: 34px;
  flex-wrap: nowrap;
}

.pm-head__left {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  white-space: nowrap;
}

.pm-offline {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 6px 10px;
  border-radius: var(--nt-radius-s);
  border: 1px solid color-mix(in srgb, var(--nt-warn) 45%, var(--nt-border-1));
  background: var(--nt-warn-soft);
  font-size: var(--nt-fs-caption);
  color: var(--nt-warn);
}

.pm-card {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 8px 12px;
}

.filters {
  display: flex;
  align-items: center;
  gap: 8px;
  min-height: 28px;
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

.ops {
  display: inline-flex;
  align-items: center;
  gap: 4px;
}

.up {
  color: var(--nt-up);
}

.down {
  color: var(--nt-down);
}

.bl {
  display: flex;
  gap: 8px;
  flex-wrap: wrap;
  align-items: center;
}

.bl__symbol {
  width: 150px;
}

.bl__reason {
  flex: 1;
  min-width: 160px;
}
</style>
