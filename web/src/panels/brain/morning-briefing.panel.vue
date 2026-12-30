<script setup lang="ts">
/**
 * 晨报面板（M05 · Obsidian 终端卡片）：盘前必读。
 * 日期切换 + 手动触发生成（owner 写操作）+ 三档数字核对留痕（NtTable）+ withOfflineSettlement() 离线收敛。
 */
import { computed, onMounted, ref } from 'vue'
import * as httpMod from '@/api/http'
import { getBriefing, runBriefing, type Briefing, type EvidenceItem } from '@/api/brain'
import NtAiLabel from '@/ui/NtAiLabel.vue'
import NtBadge from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtErrorGuide from '@/ui/NtErrorGuide.vue'
import NtFreshness from '@/ui/NtFreshness.vue'
import NtHint from '@/ui/NtHint.vue'
import NtInput from '@/ui/NtInput.vue'
import NtTable, { type NtTableColumn } from '@/ui/NtTable.vue'
import NtReportCard, { type ReportCardData } from '@/display/NtReportCard.vue'
import SymbolName from '@/display/SymbolName.vue'
import { statusOf, type StatusTone } from '@/ui/status-map'
import { useAuthStore } from '@/stores/auth'
import { clock, messageOf } from '@/utils/format'
import {
  withOfflineSettlement,
  type OfflineSettlementOptions,
  type OfflineSettlementResult,
} from '@/utils/offline-guard'

const auth = useAuthStore()

const hasHttpApiError = (() => {
  try {
    return Object.prototype.hasOwnProperty.call(httpMod, 'ApiError') && typeof (httpMod as { ApiError?: unknown }).ApiError === 'function'
  } catch {
    return false
  }
})()

async function settleCall<T>(
  fn: (signal: AbortSignal) => Promise<T>,
  opts: OfflineSettlementOptions = {},
): Promise<OfflineSettlementResult<T>> {
  if (hasHttpApiError) return withOfflineSettlement(fn, opts)
  const ctrl = new AbortController()
  try {
    const data = await fn(ctrl.signal)
    return { ok: true, status: 'ready', data, offline: false, timedOut: false, error: null, reason: '' }
  } catch (err) {
    const status = (err as { status?: number })?.status
    const msg = messageOf(err)
    const isOff = status !== 404 && /无法连接|离线|超时|network|failed to fetch|econnrefused/i.test(msg)
    return { ok: false, status: isOff ? 'offline' : 'error', data: null, offline: isOff, timedOut: false, error: err, reason: msg }
  }
}

const date = ref(today())
const briefing = ref<Briefing | null>(null)
const loading = ref(false)
const generating = ref(false)
const showEvidence = ref(false)
const error = ref('')
const offlineReason = ref('')

const degradedModel = statusOf('degraded.model')
const scrubMagnitude = statusOf('brain.scrub.magnitude')

const DAILY_FRESH_MS = 30 * 3600 * 1000
const briefingAt = computed<number | null>(() => {
  const raw = briefing.value?.createdAt
  if (!raw) return null
  const t = Date.parse(String(raw))
  return Number.isFinite(t) ? t : null
})

const briefingReport = computed<ReportCardData | null>(() => {
  const b = briefing.value
  if (!b) return null
  const missing = [...new Set(b.evidence.filter((e) => e.verdict === 'omitted').map((e) => e.field).filter(Boolean))]
  return {
    schemaVersion: b.schemaVersion ?? undefined,
    decision: b.headline || b.marketView
      ? { decision: b.headline || undefined, rationale: b.marketView || undefined }
      : null,
    quality: { overall: null, missing },
    scenarios: null,
    riskPlan: null,
  }
})

const VERDICTS: { v: string; t: string; tone: StatusTone }[] = [
  { v: 'sourced', t: '有出处', tone: 'success' },
  { v: 'recomputed', t: '重算通过', tone: 'success' },
  { v: 'omitted', t: '已略※', tone: 'danger' },
  { v: 'magnitude', t: scrubMagnitude.text, tone: scrubMagnitude.tone },
]

function verdictOf(e: EvidenceItem) {
  return VERDICTS.find((c) => c.v === e.verdict) ?? { v: e.verdict, t: e.verdict || '—', tone: 'neutral' as const }
}

type WatchRow = { symbol: string; reason: string; evidenceText: string } & Record<string, unknown>
const watchColumns: NtTableColumn<WatchRow>[] = [
  { key: 'symbol', title: '代码', width: '150px' },
  { key: 'reason', title: '理由' },
  { key: 'evidenceText', title: '证据编号', mono: true },
]
const watchRows = computed<WatchRow[]>(() =>
  (briefing.value?.watchlist ?? []).map((w) => ({
    symbol: w.symbol,
    reason: w.reason || '—',
    evidenceText: w.evidence.join('、') || '—',
  })),
)

type PosViewRow = { symbol: string; view: string; evidenceText: string } & Record<string, unknown>
const posColumns: NtTableColumn<PosViewRow>[] = [
  { key: 'symbol', title: '代码', width: '150px' },
  { key: 'view', title: '看法' },
  { key: 'evidenceText', title: '证据编号', mono: true },
]
const posRows = computed<PosViewRow[]>(() =>
  (briefing.value?.positions ?? []).map((p) => ({
    symbol: p.symbol,
    view: p.view || '—',
    evidenceText: p.evidence.join('、') || '—',
  })),
)

type NewsRow = { rowKey: string; title: string; importance: number | null; symbol: string } & Record<string, unknown>
const newsColumns: NtTableColumn<NewsRow>[] = [
  { key: 'title', title: '标题' },
  { key: 'importance', title: '重要度', align: 'right', mono: true, width: '74px' },
  { key: 'symbol', title: '代码', width: '140px' },
]
const newsRows = computed<NewsRow[]>(() =>
  (briefing.value?.news ?? []).map((n, i) => ({
    rowKey: n.id || String(i),
    title: n.title,
    importance: n.importance,
    symbol: n.symbol,
  })),
)

type EvidenceRow = EvidenceItem & { rowKey: string } & Record<string, unknown>
const evidenceColumns: NtTableColumn<EvidenceRow>[] = [
  { key: 'field', title: '字段', mono: true },
  { key: 'span', title: '数字', mono: true },
  { key: 'verdict', title: '判定', width: '96px' },
  { key: 'match', title: '依据' },
]
const evidenceRows = computed<EvidenceRow[]>(() =>
  (briefing.value?.evidence ?? []).map((e, i) => ({ ...e, rowKey: `${e.field}-${i}` })),
)

function today(): string {
  const d = new Date()
  const y = d.getFullYear()
  const m = String(d.getMonth() + 1).padStart(2, '0')
  const day = String(d.getDate()).padStart(2, '0')
  return `${y}-${m}-${day}`
}

async function load(forceRetry = false) {
  loading.value = true
  error.value = ''
  if (forceRetry) offlineReason.value = ''
  try {
    const res = await settleCall(() => getBriefing(date.value.trim()), {
      timeoutMs: 3500,
      fastFailIfOffline: !forceRetry,
    })
    if (res.ok) {
      briefing.value = res.data
      offlineReason.value = ''
    } else {
      briefing.value = null
      const status = (res.error as { status?: number })?.status
      if (status === 404) {
        error.value = ''
        offlineReason.value = ''
      } else if (res.offline) {
        offlineReason.value = res.reason
        error.value = ''
      } else {
        offlineReason.value = ''
        error.value = messageOf(res.error)
      }
    }
  } finally {
    loading.value = false
  }
}

async function generate() {
  if (auth.isViewer()) return
  generating.value = true
  error.value = ''
  try {
    const res = await settleCall(
      () => runBriefing(date.value.trim() ? { date: date.value.trim() } : {}),
      { timeoutMs: 180_000, fastFailIfOffline: false },
    )
    if (res.ok) {
      briefing.value = res.data
      offlineReason.value = ''
    } else if (res.offline) {
      offlineReason.value = res.reason
    } else {
      error.value = messageOf(res.error)
    }
  } finally {
    generating.value = false
  }
}

onMounted(() => void load())
</script>

<template>
  <div class="nt-terminal-card mb">
    <header class="nt-card-head">
      <div class="nt-card-head__left">
        <h1 class="nt-card-head__title">晨报</h1>
        <NtHint
          text="盘前必读：隔夜外围、题材催化、关注池要点。数字经三档核对：有出处 / 算式重算 / 无出处替换为「（略※）」。"
          placement="bottom"
        />
        <span v-if="briefing?.createdAt" class="nt-card-head__meta">生成 {{ clock(briefing.createdAt) }}</span>
        <NtAiLabel v-if="briefing && !briefing.degraded" :time="briefing.createdAt ? clock(briefing.createdAt) : ''" />
        <NtBadge v-if="briefing?.degraded" :tone="degradedModel.tone" dot>{{ degradedModel.text }}</NtBadge>
        <NtBadge
          v-if="briefing && (briefing.omittedCount == null || briefing.omittedCount > 0)"
          :tone="briefing.omittedCount == null ? 'neutral' : 'warn'"
          dot
          @click="showEvidence = !showEvidence"
        >{{
          briefing.omittedCount == null ? '数字核对信息缺失' : `略 ${briefing.omittedCount} 个无出处数字`
        }}</NtBadge>
      </div>
      <div class="nt-card-head__actions">
        <NtFreshness label="晨报" :at="briefingAt" :stale-after-ms="DAILY_FRESH_MS" />
        <NtInput v-model="date" placeholder="YYYY-MM-DD" class="date" />
        <NtButton size="sm" :loading="loading" @click="load(true)">查询</NtButton>
        <NtButton v-if="!auth.isViewer()" size="sm" :loading="generating" @click="generate">生成</NtButton>
      </div>
    </header>

    <div class="mb-body">
      <div v-if="offlineReason && !briefing" class="nt-offline-state" role="status">
        <span class="nt-offline-state__badge">后端离线</span>
        <div class="nt-offline-state__title">晨报服务暂不可达</div>
        <div class="nt-offline-state__meta">{{ offlineReason }}</div>
        <NtButton size="sm" variant="primary" :loading="loading" @click="load(true)">重新连接</NtButton>
      </div>
      <NtErrorGuide v-else :error="error" />
      <p v-if="briefing?.degraded && briefing.reason" class="nt-note">降级原因：{{ briefing.reason }}</p>

      <template v-if="briefing">
        <NtReportCard :report="briefingReport" :title="`晨报决策 · ${briefing.date || date}`" />
        <p v-if="!briefingReport?.riskPlan" class="nt-note">
          {{ briefing.risks.length ? '本期晨报仅提供文字风险提示，未提供结构化风险计划。' : '本期晨报未提供风险提示或结构化风险计划。' }}
        </p>

        <section v-if="briefing.risks.length" class="nt-panel">
          <h2 class="nt-panel__title">风险提示</h2>
          <ul class="plain">
            <li v-for="(r, i) in briefing.risks" :key="i">{{ r }}</li>
          </ul>
        </section>

        <section v-if="watchRows.length" class="nt-panel">
          <h2 class="nt-panel__title">关注池</h2>
          <NtTable :columns="watchColumns" :rows="watchRows" row-key="symbol" dense>
            <template #cell-symbol="{ row }">
              <SymbolName v-if="row.symbol" :code="row.symbol" mode="inline" />
              <template v-else>—</template>
            </template>
            <template #cell-evidenceText="{ row }">
              <span class="mono ev">{{ row.evidenceText }}</span>
            </template>
          </NtTable>
        </section>

        <section v-if="posRows.length" class="nt-panel">
          <h2 class="nt-panel__title">持仓看点</h2>
          <NtTable :columns="posColumns" :rows="posRows" row-key="symbol" dense>
            <template #cell-symbol="{ row }">
              <SymbolName v-if="row.symbol" :code="row.symbol" mode="inline" />
              <template v-else>—</template>
            </template>
            <template #cell-evidenceText="{ row }">
              <span class="mono ev">{{ row.evidenceText }}</span>
            </template>
          </NtTable>
        </section>

        <section v-if="newsRows.length" class="nt-panel">
          <h2 class="nt-panel__title">原始情报</h2>
          <NtTable :columns="newsColumns" :rows="newsRows" row-key="rowKey" dense>
            <template #cell-importance="{ row }">{{ row.importance ?? '—' }}</template>
            <template #cell-symbol="{ row }">
              <SymbolName v-if="row.symbol" :code="row.symbol" mode="inline" />
              <template v-else>—</template>
            </template>
          </NtTable>
        </section>

        <section v-if="evidenceRows.length" class="nt-panel">
          <div class="mb-sec-head">
            <h2 class="nt-panel__title">数字核对明细</h2>
            <NtButton size="sm" variant="quiet" @click="showEvidence = !showEvidence">
              {{ showEvidence ? '收起' : '展开' }}
            </NtButton>
          </div>
          <NtTable v-if="showEvidence" :columns="evidenceColumns" :rows="evidenceRows" row-key="rowKey" dense>
            <template #cell-verdict="{ row }">
              <NtBadge :tone="verdictOf(row).tone" dot>{{ verdictOf(row).t }}</NtBadge>
            </template>
            <template #cell-match="{ row }">
              <span class="ev">{{ row.match || '无出处，正文已替换为「（略※）」' }}</span>
            </template>
          </NtTable>
        </section>
      </template>

      <p v-else-if="!loading && !error && !offlineReason" class="nt-empty">这一天还没有晨报</p>
    </div>
  </div>
</template>

<style scoped>
.mb {
  height: 100%;
  min-height: 0;
}

.mb-body {
  flex: 1 1 auto;
  min-height: 0;
  overflow: auto;
  padding: var(--nt-sp-3);
  display: flex;
  flex-direction: column;
  gap: var(--nt-sp-3);
}

.mb-sec-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  margin-bottom: 8px;
}

.mb-sec-head .nt-panel__title {
  margin: 0;
}

.date {
  width: 118px;
}

.plain {
  margin: 0;
  padding-left: 16px;
  font-size: var(--nt-fs-panel);
  line-height: 1.8;
  color: var(--nt-text-1);
}

.mono {
  font-family: var(--nt-font-mono);
}

.ev {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
}
</style>
