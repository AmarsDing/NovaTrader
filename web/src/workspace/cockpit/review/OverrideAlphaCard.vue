<script setup lang="ts">
/**
 * Override Alpha 人机干预归因四象限卡片（W4-E）：
 * 消费 GET /api/trade/hitl/override-alpha（源于 human_override_log），
 * 展示四象限归因：
 *  - Q1 有效否决 (Human Veto Alpha / goodVeto)
 *  - Q2 错失牛股 (Missed Gain / missedWinner)
 *  - Q3 人机双赢 (Dual-Win / goodApprove)
 *  - Q4 放行失误 (Unblocked Loss / badApprove)
 * 以及按归因码排行与明细记录，严格遵循「没取到 ≠ 0」。
 */
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { getOverrideAlpha, type OverrideAlphaReport, type OverrideLogEntry } from '@/api/hitl'
import NtBadge from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtHint from '@/ui/NtHint.vue'
import NtMissing from '@/ui/NtMissing.vue'
import NtTable, { type NtTableColumn } from '@/ui/NtTable.vue'
import { withOfflineSettlement } from '@/utils/offline-guard'
import InterventionLedger from './InterventionLedger.vue'
import { clock, pnlClass, ratioPct } from '@/utils/format'

const props = withDefaults(
  defineProps<{
    book?: 'SIM' | 'LIVE'
    windowDays?: number
    compact?: boolean
    suppressOfflineBanner?: boolean
  }>(),
  { book: 'SIM', windowDays: 90, compact: false, suppressOfflineBanner: false },
)

const emit = defineEmits<{
  (e: 'loaded', report: OverrideAlphaReport): void
}>()

const targetType = ref<'' | 'signal' | 'event' | 'knob'>('')
const reportLimit = 50
const loading = ref(false)
const offline = ref(false)
const offlineReason = ref('')
const error = ref('')
const report = ref<OverrideAlphaReport | null>(null)
const showLog = ref(false)
let loadSeq = 0
let disposed = false

interface QuadrantSpec {
  key: 'goodVeto' | 'missedWinner' | 'goodApprove' | 'badApprove'
  title: string
  subtitle: string
  tone: 'success' | 'warn' | 'accent' | 'danger'
  count: number | null
  share: number | null
}

const evaluatedTotal = computed<number | null>(() => {
  const q = report.value?.quadrants
  if (!q) return null
  const vals = [q.goodVeto, q.missedWinner, q.goodApprove, q.badApprove]
  if (vals.every((v) => v == null)) return null
  return vals.reduce<number>((acc, v) => acc + (v ?? 0), 0)
})

const quadrants = computed<QuadrantSpec[]>(() => {
  const q = report.value?.quadrants
  const total = evaluatedTotal.value
  const shareOf = (v: number | null): number | null => (v != null && total != null && total > 0 ? v / total : null)
  return [
    {
      key: 'goodVeto',
      title: '有效否决 · Veto Alpha',
      subtitle: '否决后机器原单亏损',
      tone: 'success',
      count: q?.goodVeto ?? null,
      share: shareOf(q?.goodVeto ?? null),
    },
    {
      key: 'missedWinner',
      title: '错失牛股 · Missed Gain',
      subtitle: '否决后机器原单上涨',
      tone: 'warn',
      count: q?.missedWinner ?? null,
      share: shareOf(q?.missedWinner ?? null),
    },
    {
      key: 'goodApprove',
      title: '人机双赢 · Dual-Win',
      subtitle: '人工放行且后续盈利',
      tone: 'accent',
      count: q?.goodApprove ?? null,
      share: shareOf(q?.goodApprove ?? null),
    },
    {
      key: 'badApprove',
      title: '放行失误 · Unblocked Loss',
      subtitle: '人工放行后触发亏损',
      tone: 'danger',
      count: q?.badApprove ?? null,
      share: shareOf(q?.badApprove ?? null),
    },
  ]
})

type OverrideRow = OverrideLogEntry & { _rowKey: string } & Record<string, unknown>
const logColumns: NtTableColumn<OverrideRow>[] = [
  { key: 'createdAt', title: '时间', mono: true },
  { key: 'targetId', title: '对象', mono: true },
  { key: 'action', title: '动作' },
  { key: 'reasonCode', title: '归因码' },
  { key: 'shadowPnlT5', title: '影子 T+5', align: 'right' },
  { key: 'actualPnlT5', title: '实际 T+5', align: 'right' },
  { key: 'overrideAlphaT5', title: 'Override α', align: 'right' },
]

const logRows = computed<OverrideRow[]>(() =>
  (report.value?.entries ?? []).map((e, idx) => ({
    ...e,
    _rowKey: `${e.id ?? idx}-${e.targetId}`,
  })),
)

function signedPct(v: number | null | undefined, digits = 2): string {
  if (v == null || !Number.isFinite(v)) return '—'
  return `${v > 0 ? '+' : ''}${ratioPct(v, digits)}`
}

async function load(force = false) {
  const seq = ++loadSeq
  loading.value = true
  error.value = ''
  const settled = await withOfflineSettlement(
    () => getOverrideAlpha({ targetType: targetType.value || undefined, limit: reportLimit }),
    { timeoutMs: 1200, fastFailIfOffline: !force },
  )
  if (disposed || seq !== loadSeq) return
  loading.value = false
  if (settled.ok) {
    offline.value = false
    offlineReason.value = ''
    report.value = settled.data
    emit('loaded', settled.data)
    return
  }
  if (settled.offline) {
    offline.value = true
    offlineReason.value = settled.reason
    return
  }
  offline.value = false
  error.value = settled.reason
}

watch([targetType, () => props.book, () => props.windowDays], () => {
  void load(false)
})

onMounted(() => {
  void load(false)
})

onBeforeUnmount(() => {
  disposed = true
  loadSeq += 1
})
</script>

<template>
  <section class="oa" :class="{ 'oa--compact': props.compact }" aria-label="Override Alpha 人机干预四象限">
    <header class="nt-card-head oa__head">
      <div class="nt-card-head__left">
        <h2 class="nt-card-head__title">Override Alpha 四象限</h2>
        <NtHint
          text="基于 human_override_log 与影子原决策对照，量化人工干预的超额贡献：有效否决（成功避坑）、错失牛股（过度保守）、人机双赢（协同共振）、放行失误（护栏漏网）。未满 T+5 评估期计入待评估，不填 0。"
        />
        <NtBadge v-if="offline" tone="warn">离线待同步</NtBadge>
        <NtBadge v-else-if="report?.evaluatedSamples != null" tone="neutral">
          已评估 <span class="mono">{{ report.evaluatedSamples }}</span>
        </NtBadge>
      </div>
      <div class="nt-card-head__actions">
        <NtButton size="sm" :loading="loading" @click="load(true)">刷新</NtButton>
      </div>
    </header>

    <div class="nt-card-subbar oa__subbar">
      <div class="nd-seg" role="group" aria-label="干预对象筛选">
        <button type="button" class="nd-seg__btn" :aria-pressed="targetType === ''" @click="targetType = ''">全部</button>
        <button type="button" class="nd-seg__btn" :aria-pressed="targetType === 'signal'" @click="targetType = 'signal'">信号</button>
        <button type="button" class="nd-seg__btn" :aria-pressed="targetType === 'event'" @click="targetType = 'event'">事件</button>
        <button type="button" class="nd-seg__btn" :aria-pressed="targetType === 'knob'" @click="targetType = 'knob'">旋钮</button>
      </div>
      <span class="oa__scope-meta mono">全账本 · 最近 {{ reportLimit }} 条</span>
    </div>

    <InterventionLedger :book="props.book" />

    <div class="oa__body">
      <div v-if="error" class="oa__err" role="alert">
        <span>归因报表未返回：{{ error }}</span>
        <NtButton size="sm" variant="quiet" @click="load(true)">重试</NtButton>
      </div>

      <div v-if="offline && !suppressOfflineBanner" class="nt-offline-state oa__offline">
        <div class="oa__offline-row">
          <span class="nt-offline-state__badge">离线待同步</span>
          <span class="nt-offline-state__meta">{{ offlineReason || '后端 admin 未连接，四象限计数暂显示 —' }}</span>
        </div>
        <NtButton size="sm" variant="quiet" @click="load(true)">手动重试</NtButton>
      </div>

      <!-- 顶部摘要 KPI 行 -->
      <div class="oa__kpis">
        <div class="oa__kpi">
          <span class="oa__k">总干预 / 待评估</span>
          <span class="oa__v mono">
            {{ report?.totalOverrides ?? '—' }}
            <small>/ {{ report?.pendingSamples ?? '—' }}</small>
          </span>
        </div>
        <div class="oa__kpi">
          <span class="oa__k">T+5 均值 Alpha</span>
          <span class="oa__v mono" :class="pnlClass(report?.meanOverrideAlphaT5 ?? null)">
            <template v-if="report?.meanOverrideAlphaT5 != null">{{ signedPct(report.meanOverrideAlphaT5, 2) }}</template>
            <NtMissing v-else label="—" reason="待 T+5 后验" />
          </span>
        </div>
        <div class="oa__kpi">
          <span class="oa__k">T+5 累计 Alpha</span>
          <span class="oa__v mono" :class="pnlClass(report?.cumulativeAlphaT5 ?? null)">
            <template v-if="report?.cumulativeAlphaT5 != null">{{ signedPct(report.cumulativeAlphaT5, 2) }}</template>
            <NtMissing v-else label="—" reason="待 T+5 后验" />
          </span>
        </div>
        <div class="oa__kpi">
          <span class="oa__k">人工干预胜率</span>
          <span class="oa__v mono">
            <template v-if="report?.winRateT5 != null">{{ ratioPct(report.winRateT5, 1) }}</template>
            <NtMissing v-else label="—" reason="无已评估样本" />
          </span>
        </div>
      </div>

      <!-- 2x2 四象限 Bento 矩阵 -->
      <div class="quad-grid">
        <article v-for="q in quadrants" :key="q.key" class="quad" :class="`quad--${q.tone}`">
          <div class="quad__top">
            <span class="quad__title">{{ q.title }}</span>
            <span class="quad__share mono">{{ q.share != null ? ratioPct(q.share, 0) : '—' }}</span>
          </div>
          <div class="quad__num mono">
            <template v-if="q.count != null">{{ q.count }}<small>次</small></template>
            <NtMissing v-else label="—" reason="无评估样本" />
          </div>
          <div class="quad__bar">
            <i :style="{ width: q.share != null ? `${Math.max(4, Math.round(q.share * 100))}%` : '0%' }" />
          </div>
          <span class="quad__sub">{{ q.subtitle }}</span>
        </article>
      </div>

      <!-- 归因码紧凑条 -->
      <div v-if="report?.byReasonCode.length" class="reasons">
        <div class="reasons__head">
          <span class="reasons__k">按归因码拆解</span>
          <button type="button" class="nd-link" @click="showLog = !showLog">
            {{ showLog ? '收起干预明细' : `查看明细 (${report.entries.length})` }}
          </button>
        </div>
        <div class="reasons__list">
          <div v-for="r in report.byReasonCode.slice(0, 6)" :key="r.reasonCode" class="reason-pill">
            <span class="reason-pill__code">{{ r.reasonCode || '未标注' }}</span>
            <span class="reason-pill__n mono">{{ r.count ?? '—' }}次</span>
            <span class="reason-pill__a mono" :class="pnlClass(r.meanAlphaT5)">{{ signedPct(r.meanAlphaT5, 2) }}</span>
          </div>
        </div>
      </div>
      <div v-else-if="report?.entries.length" class="reasons__head">
        <span class="reasons__k">干预留痕</span>
        <button type="button" class="nd-link" @click="showLog = !showLog">
          {{ showLog ? '收起干预明细' : `查看明细 (${report.entries.length})` }}
        </button>
      </div>

      <NtTable
        v-if="showLog"
        :columns="logColumns"
        :rows="logRows"
        row-key="_rowKey"
        dense
        empty="暂无人工干预日志"
      >
        <template #cell-createdAt="{ row }">{{ row.createdAt ? clock(row.createdAt) : '—' }}</template>
        <template #cell-action="{ row }">
          <NtBadge :tone="row.action === 'veto' ? 'warn' : row.action === 'approve' ? 'success' : 'neutral'">
            {{ row.action || '—' }}
          </NtBadge>
        </template>
        <template #cell-shadowPnlT5="{ row }">
          <span :class="pnlClass(row.shadowPnlT5)">{{ signedPct(row.shadowPnlT5, 2) }}</span>
        </template>
        <template #cell-actualPnlT5="{ row }">
          <span :class="pnlClass(row.actualPnlT5)">{{ signedPct(row.actualPnlT5, 2) }}</span>
        </template>
        <template #cell-overrideAlphaT5="{ row }">
          <span :class="pnlClass(row.overrideAlphaT5)">{{ signedPct(row.overrideAlphaT5, 2) }}</span>
        </template>
      </NtTable>
    </div>
  </section>
</template>

<style scoped>
.oa {
  min-width: 0;
  border-top: 1px solid var(--nt-border-1);
}

.oa--compact {
  border-top: 0;
}

.oa__head {
  flex-wrap: nowrap;
}

.oa__subbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  min-height: 28px;
  height: 28px;
  padding: 0 12px;
  border-bottom: 1px solid var(--nt-border-1);
  background: var(--nt-bg-0);
}

.oa__scope-meta {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.oa__body {
  display: grid;
  gap: 10px;
  padding: 12px;
}

.oa--compact .oa__body {
  padding: 12px 0 4px;
}

.oa__err {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 8px 12px;
  border-radius: var(--nt-radius-m);
  border: 1px solid color-mix(in srgb, var(--nt-danger) 40%, transparent);
  background: var(--nt-danger-soft);
  color: var(--nt-danger);
  font-size: var(--nt-fs-caption);
}

.oa__offline {
  flex-direction: row;
  justify-content: space-between;
  padding: 8px 12px;
  text-align: left;
}

.oa__offline-row {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  flex-wrap: wrap;
}

.oa__kpis {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 8px;
}

@media (max-width: 720px) {
  .oa__kpis {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}

.oa__kpi {
  display: grid;
  gap: 4px;
  padding: 8px 10px;
  background: var(--nt-data-bg);
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-m);
}

.oa__k {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.oa__v {
  font-size: var(--nt-fs-title);
  font-weight: 500;
  color: var(--nt-text-1);
}

.oa__v small {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.quad-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 8px;
}

.quad {
  display: grid;
  gap: 6px;
  padding: 12px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-bg);
}

.quad--success {
  background: color-mix(in srgb, var(--nt-success) 7%, var(--nt-data-bg));
  border-color: color-mix(in srgb, var(--nt-success) 32%, var(--nt-border-1));
}

.quad--warn {
  background: color-mix(in srgb, var(--nt-warn) 7%, var(--nt-data-bg));
  border-color: color-mix(in srgb, var(--nt-warn) 32%, var(--nt-border-1));
}

.quad--accent {
  background: color-mix(in srgb, var(--nt-accent) 7%, var(--nt-data-bg));
  border-color: color-mix(in srgb, var(--nt-accent) 32%, var(--nt-border-1));
}

.quad--danger {
  background: color-mix(in srgb, var(--nt-danger) 7%, var(--nt-data-bg));
  border-color: color-mix(in srgb, var(--nt-danger) 32%, var(--nt-border-1));
}

.quad__top {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
}

.quad__title {
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  color: var(--nt-text-1);
}

.quad__share {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
}

.quad__num {
  font-size: var(--nt-fs-num-lg);
  line-height: 24px;
  font-weight: 600;
  color: var(--nt-text-1);
}

.quad__num small {
  margin-left: 2px;
  font-size: var(--nt-fs-micro);
  font-weight: 400;
  color: var(--nt-text-3);
}

.quad--success .quad__num {
  color: var(--nt-success);
}

.quad--warn .quad__num {
  color: var(--nt-warn);
}

.quad--accent .quad__num {
  color: var(--nt-accent);
}

.quad--danger .quad__num {
  color: var(--nt-danger);
}

.quad__bar {
  height: 4px;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-bg-0);
  overflow: hidden;
}

.quad__bar > i {
  display: block;
  height: 100%;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-text-3);
}

.quad--success .quad__bar > i {
  background: var(--nt-success);
}

.quad--warn .quad__bar > i {
  background: var(--nt-warn);
}

.quad--accent .quad__bar > i {
  background: var(--nt-accent);
}

.quad--danger .quad__bar > i {
  background: var(--nt-danger);
}

.quad__sub {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.reasons {
  display: grid;
  gap: 8px;
}

.reasons__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}

.reasons__k {
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  color: var(--nt-text-2);
}

.reasons__list {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}

.reason-pill {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  padding: 4px 10px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-bg);
  font-size: var(--nt-fs-micro);
}

.reason-pill__code {
  color: var(--nt-text-1);
  font-weight: 500;
}

.reason-pill__n {
  color: var(--nt-text-3);
}

.reason-pill__a {
  font-weight: 600;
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
