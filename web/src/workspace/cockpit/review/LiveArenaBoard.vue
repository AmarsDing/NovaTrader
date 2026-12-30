<script setup lang="ts">
/**
 * Live Arena 多策略 / 多模型实时赛马榜（W4-E）：
 * - 顶栏：策略/模型切换 + 刷新 + NtHint 口径收口（单行 38px）；
 * - 上区：多曲线 ECharts Mark-to-Market 净值赛跑图（useChartPalette 令牌，零裸色）；
 * - 中区：可排序 NtTable 赛马榜（总收益% / 最大回撤% / 夏普 / 胜率 / 独立观察进度条 / 最新决策）；
 * - 两级点击钻取：
 *   Level 1：点击任意赛马行 → 展开准入核查项 + 窗口后验 + 持仓/成交/信号决策明细；
 *   Level 2：点击任意 decision_id → 弹出 DecisionSnapshotModal 查历史 AI 研判快照。
 */
import { computed, getCurrentInstance, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import type { EChartsCoreOption } from 'echarts/core'
import {
  getArenaEntryDetail,
  getArenaLeaderboard,
  type ArenaCurvePoint,
  type ArenaDrillRecord,
  type ArenaEntry,
  type ArenaEntryDetail,
  type ArenaKind,
  type ArenaLeaderboard,
} from '@/api/arena'
import { useChartPalette, CHART_TEXT_STYLE } from '@/theme/tokens'
import NtBadge from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtEmpty from '@/ui/NtEmpty.vue'
import NtHint from '@/ui/NtHint.vue'
import NtMissing from '@/ui/NtMissing.vue'
import NtTable, { type NtTableColumn } from '@/ui/NtTable.vue'
import NtEChart from '@/viz/NtEChart.vue'
import { withOfflineSettlement } from '@/utils/offline-guard'
import { clock, pnlClass, price, ratioPct } from '@/utils/format'
import DecisionSnapshotModal, { type DecisionSnapshotSeed } from './DecisionSnapshotModal.vue'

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
  (e: 'inspect-symbol', code: string): void
  (e: 'loaded', entries: ArenaEntry[]): void
}>()

const palette = useChartPalette()
const instance = getCurrentInstance()
const canInspectSymbol = computed(() => Boolean(instance?.vnode.props?.onInspectSymbol))

const kind = ref<ArenaKind | ''>('')
const loading = ref(false)
const offline = ref(false)
const offlineReason = ref('')
const error = ref('')
const board = ref<ArenaLeaderboard | null>(null)

const curvesById = ref<Record<string, ArenaCurvePoint[]>>({})
const recordsById = ref<Record<string, ArenaDrillRecord[]>>({})
const selectedId = ref('')
const detailLoading = ref(false)
const detailError = ref('')
const detail = ref<ArenaEntryDetail | null>(null)
let boardSeq = 0
let detailSeq = 0
let disposed = false

const snapshotOpen = ref(false)
const snapshotSeed = ref<DecisionSnapshotSeed | null>(null)

type ArenaRow = ArenaEntry & {
  simPct: number | null
} & Record<string, unknown>

const columns: NtTableColumn<ArenaRow>[] = [
  { key: 'rank', title: '#', align: 'right', width: '44px', sortable: true },
  { key: 'title', title: '策略 / 模型', sortable: true },
  { key: 'kind', title: '类型', width: '76px', sortable: true },
  { key: 'totalReturn', title: '总收益%', align: 'right', sortable: true },
  { key: 'maxDrawdown', title: '最大回撤%', align: 'right', sortable: true },
  { key: 'sharpe', title: '夏普', align: 'right', sortable: true },
  { key: 'winRate', title: '胜率', align: 'right', sortable: true },
  { key: 'simPct', title: '独立观察进度', width: '188px', sortable: true },
  { key: 'latestDecisionId', title: 'AI 快照', width: '92px' },
]

type DrillRow = ArenaDrillRecord & { _rowKey: string } & Record<string, unknown>

const drillColumns: NtTableColumn<DrillRow>[] = [
  { key: 'decidedAt', title: '时间', mono: true, sortable: true },
  { key: 'symbol', title: '标的', kind: 'symbol', sortable: true },
  { key: 'side', title: '方向', width: '68px' },
  { key: 'score', title: '评分', align: 'right', sortable: true },
  { key: 'refPrice', title: '参考价', align: 'right', sortable: true },
  { key: 'retT1', title: 'T+1', align: 'right', sortable: true },
  { key: 'retT5', title: 'T+5', align: 'right', sortable: true },
  { key: 'pnl', title: '盈亏', align: 'right', sortable: true },
  { key: 'decisionId', title: '决策快照', width: '96px' },
]

const rows = computed<ArenaRow[]>(() =>
  (board.value?.entries ?? []).filter((e) => !kind.value || e.kind === kind.value).map((e) => ({
    ...e,
    simPct: e.simAdmission.progressPct,
  })),
)

const drillRows = computed<DrillRow[]>(() =>
  (detail.value?.records ?? []).map((r, idx) => ({
    ...r,
    _rowKey: `${r.decisionId ?? 'n'}-${r.signalId ?? 's'}-${r.symbol}-${idx}`,
  })),
)

const chartOption = computed<EChartsCoreOption | null>(() => {
  const entries = rows.value.slice(0, 6)
  const validSeries: Array<{ name: string; kind: string; pts: Map<string, number> }> = []
  const dateSet = new Set<string>()

  for (const e of entries) {
    const curve = curvesById.value[e.id]
    if (!curve?.length) continue
    const map = new Map<string, number>()
    for (const pt of curve) {
      if (!pt.date) continue
      const val = pt.cumReturn != null ? pt.cumReturn * 100 : null
      if (val == null || !Number.isFinite(val)) continue
      dateSet.add(pt.date)
      map.set(pt.date, Number(val.toFixed(2)))
    }
    if (map.size > 0) {
      const source = e.kind === 'model' ? '影子信号' : '模拟盘'
      validSeries.push({ name: `${source} · ${e.title || e.name}`, kind: e.kind, pts: map })
    }
  }

  if (!validSeries.length || !dateSet.size) return null
  const dates = [...dateSet].sort()
  const p = palette.value
  const seriesColors = [p.accent, p.ai, p.up, p.success, p.warn, p.accent2]

  return {
    color: seriesColors,
    tooltip: {
      trigger: 'axis',
      valueFormatter: (val: unknown) => (val == null ? '—' : `${Number(val) > 0 ? '+' : ''}${Number(val).toFixed(2)}%`),
    },
    legend: {
      top: 0,
      left: 0,
      icon: 'roundRect',
      itemWidth: 10,
      itemHeight: 3,
      textStyle: { color: p.text2, fontSize: 11 },
    },
    grid: { left: 48, right: 16, top: 30, bottom: 24 },
    xAxis: {
      type: 'category',
      data: dates,
      boundaryGap: false,
      axisLine: { lineStyle: { color: p.border1 } },
      axisLabel: { ...CHART_TEXT_STYLE, formatter: (v: string) => v.slice(5) },
    },
    yAxis: {
      type: 'value',
      scale: true,
      splitLine: { lineStyle: { color: p.border1, type: 'dashed' } },
      axisLabel: {
        ...CHART_TEXT_STYLE,
        formatter: (v: number) => `${v > 0 ? '+' : ''}${v.toFixed(1)}%`,
      },
    },
    series: validSeries.map((s, idx) => ({
      name: s.name,
      type: 'line',
      smooth: false,
      showSymbol: dates.length <= 2,
      connectNulls: true,
      lineStyle: {
        width: s.kind === 'model' ? 2 : 1.75,
        type: s.kind === 'model' ? 'dashed' : 'solid',
      },
      data: dates.map((d) => (s.pts.has(d) ? s.pts.get(d)! : null)),
      markLine:
        idx === 0
          ? {
              silent: true,
              symbol: 'none',
              lineStyle: { color: p.border2, type: 'dotted' },
              data: [{ yAxis: 0 }],
            }
          : undefined,
    })),
  }
})

function signedPct(v: number | null | undefined, digits = 2): string {
  if (v == null || !Number.isFinite(v)) return '—'
  return `${v > 0 ? '+' : ''}${ratioPct(v, digits)}`
}

function ddText(v: number | null | undefined): string {
  if (v == null || !Number.isFinite(v)) return '—'
  return `-${ratioPct(Math.abs(v), 2)}`
}

function simBarWidth(e: ArenaEntry): string {
  const pct = e.simAdmission.progressPct
  if (pct == null || !Number.isFinite(pct)) return '0%'
  return `${Math.max(0, Math.min(100, pct))}%`
}

function simTone(e: ArenaEntry): 'success' | 'accent' | 'warn' {
  if (e.simAdmission.ready) return 'success'
  if (e.simAdmission.blockers.length > 0 && (e.simAdmission.completedDays ?? 0) >= (e.simAdmission.requiredDays ?? 20)) return 'warn'
  return 'accent'
}

async function preloadCurves(entries: ArenaEntry[], seq: number, force = false) {
  // 与 chartOption.slice(0, 6) 严格对齐预加载 6 条曲线与钻取记录
  const targets = entries.slice(0, 6)
  const settled = await Promise.all(
    targets.map((e) =>
      withOfflineSettlement(() => getArenaEntryDetail(e.id, 30), {
        timeoutMs: 1200,
        fastFailIfOffline: !force,
      }),
    ),
  )
  if (disposed || seq !== boardSeq) return
  const nextCurves: Record<string, ArenaCurvePoint[]> = { ...curvesById.value }
  const nextRecords: Record<string, ArenaDrillRecord[]> = { ...recordsById.value }
  settled.forEach((res, idx) => {
    if (res.ok) {
      const id = targets[idx].id
      nextCurves[id] = res.data.curve
      nextRecords[id] = res.data.records
      if (selectedId.value === id) detail.value = res.data
    }
  })
  curvesById.value = nextCurves
  recordsById.value = nextRecords
}

async function loadBoard(force = false) {
  const seq = ++boardSeq
  loading.value = true
  error.value = ''
  const settled = await withOfflineSettlement(() => getArenaLeaderboard(kind.value), {
    timeoutMs: 8000,
    fastFailIfOffline: !force,
  })
  if (seq !== boardSeq) return
  if (settled.ok) {
    offline.value = false
    offlineReason.value = ''
    const data = settled.data
    board.value = data
    emit('loaded', data.entries)
    if (data.entries.length > 0) {
      if (!selectedId.value || !data.entries.some((e) => e.id === selectedId.value)) {
        selectedId.value = data.entries[0].id
      }
      await preloadCurves(data.entries, seq, force)
      if (seq === boardSeq && !detail.value && selectedId.value) {
        void loadDetail(selectedId.value, force)
      }
    } else {
      selectedId.value = ''
      detail.value = null
    }
    if (seq === boardSeq) loading.value = false
    return
  }
  loading.value = false
  if (settled.offline) {
    offline.value = true
    offlineReason.value = settled.reason
    return
  }
  offline.value = false
  error.value = settled.reason
}

async function loadDetail(id: string, force = false) {
  if (!id) return
  const seq = ++detailSeq
  selectedId.value = id
  detailLoading.value = true
  detailError.value = ''
  const settled = await withOfflineSettlement(() => getArenaEntryDetail(id, 60), {
    timeoutMs: 1200,
    fastFailIfOffline: !force,
  })
  if (disposed || seq !== detailSeq) return
  detailLoading.value = false
  if (settled.ok) {
    detail.value = settled.data
    curvesById.value = { ...curvesById.value, [id]: settled.data.curve }
    recordsById.value = { ...recordsById.value, [id]: settled.data.records }
    return
  }
  detailError.value = settled.offline ? '离线待同步' : settled.reason
}

function openDecisionFromRecord(rec: ArenaDrillRecord) {
  snapshotSeed.value = {
    decisionId: rec.decisionId,
    signalId: rec.signalId,
    symbol: rec.symbol,
    side: rec.side,
    decidedAt: rec.decidedAt,
    score: rec.score,
    refPrice: rec.refPrice,
    retT1: rec.retT1,
    retT3: rec.retT3,
    retT5: rec.retT5,
    pnl: rec.pnl,
    reason: rec.reason,
    status: rec.status,
  }
  snapshotOpen.value = true
}

function openLatestDecision(entry: ArenaEntry) {
  if (entry.latestDecisionId == null) return
  // 优先匹配真实钻取记录填充完整元数据；缺失时绝不把 entry.kind 冒充交易方向 side
  const cached = recordsById.value[entry.id] ?? (detail.value?.entry.id === entry.id ? detail.value.records : [])
  const hit = cached.find((r) => r.decisionId === entry.latestDecisionId)
  if (hit) {
    openDecisionFromRecord(hit)
    return
  }
  snapshotSeed.value = {
    decisionId: entry.latestDecisionId,
    symbol: '',
    side: '',
    decidedAt: entry.updatedAt,
    reason: `来自 Live Arena · ${entry.title || entry.name} 最新决策关联`,
    status: entry.kind === 'model' ? 'model_decision' : 'strategy_decision',
  }
  snapshotOpen.value = true
}

watch([kind, () => props.book, () => props.windowDays], () => {
  detailSeq += 1
  selectedId.value = ''
  detail.value = null
  detailLoading.value = false
  detailError.value = ''
  void loadBoard(true)
})

onMounted(() => {
  void loadBoard()
})

onBeforeUnmount(() => {
  disposed = true
  boardSeq += 1
  detailSeq += 1
})
</script>

<template>
  <section class="arena" :class="{ 'arena--compact': props.compact }" aria-label="Live Arena 多策略多模型赛马榜">
    <header class="nt-card-head arena__head">
      <div class="nt-card-head__left">
        <h2 class="nt-card-head__title">Live Arena 赛马榜</h2>
        <NtHint
          text="观察天数按策略独立净值或已结算信号统计。收益、回撤、夏普与胜率来自最近的单策略回测。模型只统计有可成交收益的非降级影子信号，默认取最新五万条。实盘资格请查看交易准入。"
        />
        <NtBadge v-if="offline" tone="warn">离线待同步</NtBadge>
        <NtBadge v-else-if="board?.paperDays != null" tone="neutral">
          SIM <span class="mono">{{ board.paperDays }}/{{ board.requiredDays ?? 20 }}d</span>
        </NtBadge>
      </div>
      <div class="nt-card-head__actions">
        <NtButton size="sm" :loading="loading" @click="loadBoard(true)">刷新</NtButton>
      </div>
    </header>

    <div class="nt-card-subbar arena__subbar">
      <div class="nd-seg" role="group" aria-label="赛马维度筛选">
        <button type="button" class="nd-seg__btn" :aria-pressed="kind === ''" @click="kind = ''">全部</button>
        <button type="button" class="nd-seg__btn" :aria-pressed="kind === 'strategy'" @click="kind = 'strategy'">策略</button>
        <button type="button" class="nd-seg__btn" :aria-pressed="kind === 'model'" @click="kind = 'model'">AI 模型</button>
      </div>
      <span class="arena__scope-meta">
        <span v-if="kind !== 'model'">策略独立曲线</span>
        <span v-if="kind !== 'model'">策略指标 · 回测</span>
        <span v-if="kind !== 'strategy'">模型曲线与指标 · 影子信号</span>
      </span>
    </div>

    <div class="arena__body">
      <div v-if="error" class="arena__err" role="alert">
        <span>赛马榜未返回：{{ error }}</span>
        <NtButton size="sm" variant="quiet" @click="loadBoard(true)">重试</NtButton>
      </div>

      <!-- 多曲线 Mark-to-Market 净值赛跑图（离线零旋转加载，立即收敛结构化空态） -->
      <div class="arena__chart-box">
        <NtEChart v-if="chartOption" :option="chartOption" height="220px" />
        <div v-else-if="offline && !suppressOfflineBanner" class="nt-offline-state">
          <span class="nt-offline-state__badge">离线待同步</span>
          <span class="nt-offline-state__title">实时赛马净值曲线暂未同步（—）</span>
          <span class="nt-offline-state__meta">{{ offlineReason || '后端 admin 未连接，恢复后点击重试拉取多策略净值曲线' }}</span>
          <NtButton size="sm" variant="quiet" @click="loadBoard(true)">手动重试</NtButton>
        </div>
        <div v-else-if="offline" class="arena__chart-offline">
          <NtMissing label="—" reason="离线待同步" />
          <span class="t3">实时赛马净值曲线待后端同步</span>
        </div>
        <NtEmpty
          v-else
          state="empty"
          :title="loading ? '正在同步多策略净值曲线…' : '暂无可对比的净值曲线'"
          hint="当策略产生模拟盘净值或模型积累影子后验后，将自动绘制多曲线赛跑图"
        />
      </div>

      <!-- 可排序排行榜 NtTable -->
      <NtTable
        :columns="columns"
        :rows="rows"
        row-key="id"
        clickable
        dense
        :selected-key="selectedId"
        :empty="offline ? '离线待同步 — 后端恢复后点击右上角刷新同步赛马榜' : '暂无策略或模型参评记录'"
        @row-click="(row) => loadDetail(row.id, false)"
      >
        <template #cell-rank="{ row }">
          <span class="rank-pill" :class="{ 'rank-pill--top': row.rank != null && row.rank <= 3 }">{{ row.rank ?? '—' }}</span>
        </template>
        <template #cell-title="{ row }">
          <div class="entry-name">
            <span class="entry-name__t">{{ row.title || row.name }}</span>
            <span class="entry-name__s mono">{{ row.name }}</span>
          </div>
        </template>
        <template #cell-kind="{ row }">
          <NtBadge :tone="row.kind === 'model' ? 'ai' : 'accent'">{{ row.kind === 'model' ? 'AI 模型' : '策略' }}</NtBadge>
        </template>
        <template #cell-totalReturn="{ row }">
          <span v-if="row.totalReturn != null" :class="pnlClass(row.totalReturn)">{{ signedPct(row.totalReturn, 2) }}</span>
          <NtMissing v-else label="—" reason="尚无净值回报" />
        </template>
        <template #cell-maxDrawdown="{ row }">
          <span v-if="row.maxDrawdown != null" class="down">{{ ddText(row.maxDrawdown) }}</span>
          <NtMissing v-else label="—" reason="尚无回撤记录" />
        </template>
        <template #cell-sharpe="{ row }">
          <span v-if="row.sharpe != null">{{ row.sharpe.toFixed(2) }}</span>
          <NtMissing v-else label="—" reason="样本不足" />
        </template>
        <template #cell-winRate="{ row }">
          <span v-if="row.winRate != null">{{ ratioPct(row.winRate, 1) }}</span>
          <NtMissing v-else label="—" reason="无闭环胜率" />
        </template>
        <template #cell-simPct="{ row }">
          <div class="sim-prog" :title="row.simAdmission.blockers.join('；') || row.simAdmission.stage">
            <div class="sim-prog__track">
              <div class="sim-prog__fill" :class="`sim-prog__fill--${simTone(row)}`" :style="{ width: simBarWidth(row) }" />
            </div>
            <span class="sim-prog__txt mono">
              {{ row.simAdmission.completedDays ?? '—' }}/{{ row.simAdmission.requiredDays ?? 20 }}d
            </span>
          </div>
        </template>
        <template #cell-latestDecisionId="{ row }">
          <button
            v-if="row.latestDecisionId != null"
            type="button"
            class="dec-link mono"
            @click.stop="openLatestDecision(row)"
          >
            #{{ row.latestDecisionId }}
          </button>
          <span v-else class="t3">—</span>
        </template>
      </NtTable>

      <!-- Level 1 钻取详情区 -->
      <section v-if="selectedId" class="drill" aria-label="赛马条目钻取详情">
        <header class="drill__head">
          <div class="drill__title-group">
            <h3 class="drill__title">
              钻取明细 · {{ detail?.entry.title || selectedId }}
            </h3>
            <NtBadge v-if="detail?.entry.simAdmission.ready" tone="success" dot>观察天数已达标</NtBadge>
            <NtBadge v-else-if="detail?.entry.simAdmission.stage" tone="warn">{{ detail.entry.simAdmission.stage }}</NtBadge>
          </div>
          <span v-if="detailLoading" class="drill__hint">加载明细中…</span>
          <span v-else-if="detailError" class="drill__err" role="alert">{{ detailError }}</span>
        </header>

        <div v-if="detail" class="drill__content">
          <!-- 20 日 SIM 准入核查项 -->
          <div v-if="detail.admissionItems.length" class="adm-strip">
            <div
              v-for="item in detail.admissionItems"
              :key="item.code || item.label"
              class="adm-chip"
              :class="`adm-chip--${item.status}`"
              :title="item.detail || `${item.actual} / ${item.required}`"
            >
              <span class="mono">{{ item.status === 'pass' ? '✓' : item.status === 'fail' ? '✗' : '·' }}</span>
              <span>{{ item.label }}</span>
              <span v-if="item.actual" class="adm-chip__val mono">{{ item.actual }}</span>
            </div>
          </div>

          <!-- 窗口后验摘要（模型类条目） -->
          <div v-if="detail.horizonStats.length" class="horizon-strip">
            <div v-for="h in detail.horizonStats" :key="h.horizon" class="horizon-pill">
              <span class="horizon-pill__k">T+{{ h.horizon }}</span>
              <span class="horizon-pill__v mono" :class="pnlClass(h.avgReturn)">{{ signedPct(h.avgReturn, 2) }}</span>
              <span class="horizon-pill__s mono">胜率 {{ h.winRate != null ? ratioPct(h.winRate, 0) : '—' }} · n={{ h.sample ?? '—' }}</span>
            </div>
          </div>

          <!-- Level 2 持仓/成交/决策明细表 -->
          <NtTable
            :columns="drillColumns"
            :rows="drillRows"
            row-key="_rowKey"
            dense
            empty="该条目暂无可钻取的信号或成交明细"
          >
            <template #cell-decidedAt="{ row }">{{ row.decidedAt ? clock(row.decidedAt) : '—' }}</template>
            <template #cell-side="{ row }">
              <NtBadge :tone="row.side === 'buy' ? 'up' : row.side === 'sell' ? 'down' : 'neutral'">
                {{ row.side || '—' }}
              </NtBadge>
            </template>
            <template #cell-score="{ row }">{{ row.score != null ? row.score.toFixed(1) : '—' }}</template>
            <template #cell-refPrice="{ row }">{{ price(row.refPrice) }}</template>
            <template #cell-retT1="{ row }">
              <span :class="pnlClass(row.retT1)">{{ signedPct(row.retT1, 2) }}</span>
            </template>
            <template #cell-retT5="{ row }">
              <span :class="pnlClass(row.retT5)">{{ signedPct(row.retT5, 2) }}</span>
            </template>
            <template #cell-pnl="{ row }">
              <span :class="pnlClass(row.pnl)">{{ signedPct(row.pnl, 2) }}</span>
            </template>
            <template #cell-decisionId="{ row }">
              <button
                v-if="row.decisionId != null || row.signalId != null"
                type="button"
                class="dec-link mono"
                @click="openDecisionFromRecord(row)"
              >
                {{ row.decisionId != null ? `D#${row.decisionId}` : `S#${row.signalId}` }}
              </button>
              <span v-else class="t3">—</span>
            </template>
          </NtTable>
        </div>
      </section>
    </div>

    <DecisionSnapshotModal
      :open="snapshotOpen"
      :seed="snapshotSeed"
      :can-inspect="canInspectSymbol"
      @update:open="snapshotOpen = $event"
      @inspect-symbol="(code) => { snapshotOpen = false; emit('inspect-symbol', code) }"
    />
  </section>
</template>

<style scoped>
.arena {
  min-width: 0;
  border-top: 1px solid var(--nt-border-1);
}

.arena--compact {
  border-top: 0;
}

.arena__head {
  flex-wrap: nowrap;
}

.arena__subbar {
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

.arena__scope-meta {
  display: flex;
  gap: 12px;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
}

.arena__body {
  display: grid;
  gap: 12px;
  padding: 12px var(--nt-gutter, 20px) 16px;
}

.arena--compact .arena__body {
  padding: 12px 0 4px;
}

.arena__err {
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

.arena__chart-box {
  padding: 10px 12px;
  background: var(--nt-data-bg);
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-m);
}

.arena__chart-offline {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 8px;
  min-height: 76px;
  padding: 10px 12px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-data-inset, var(--nt-bg-0));
  border: 1px solid var(--nt-border-0);
  font-size: var(--nt-fs-caption);
}

.rank-pill {
  display: inline-grid;
  place-items: center;
  min-width: 20px;
  height: 20px;
  padding: 0 4px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-2);
  color: var(--nt-text-2);
  font-size: var(--nt-fs-micro);
}

.rank-pill--top {
  background: var(--nt-accent-soft);
  color: var(--nt-accent);
  font-weight: 600;
}

.entry-name {
  display: inline-flex;
  align-items: baseline;
  gap: 8px;
}

.entry-name__t {
  color: var(--nt-text-1);
  font-weight: 500;
}

.entry-name__s {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.sim-prog {
  display: flex;
  align-items: center;
  gap: 8px;
}

.sim-prog__track {
  flex: 1;
  height: 6px;
  min-width: 72px;
  background: var(--nt-bg-0);
  border: 1px solid var(--nt-border-0);
  border-radius: var(--nt-radius-pill);
  overflow: hidden;
}

.sim-prog__fill {
  height: 100%;
  border-radius: var(--nt-radius-pill);
  transition: width var(--nt-dur-2, 200ms) var(--nt-ease, ease);
}

.sim-prog__fill--success {
  background: var(--nt-success);
}

.sim-prog__fill--accent {
  background: var(--nt-accent);
}

.sim-prog__fill--warn {
  background: var(--nt-warn);
}

.sim-prog__txt {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
  white-space: nowrap;
}

.dec-link {
  display: inline-flex;
  align-items: center;
  height: 22px;
  padding: 0 8px;
  border: 1px solid var(--nt-ai-border);
  border-radius: var(--nt-radius-s);
  background: var(--nt-ai-soft);
  color: var(--nt-ai);
  font-size: var(--nt-fs-micro);
  cursor: pointer;
  white-space: nowrap;
  transition: filter var(--nt-dur-1, 120ms) var(--nt-ease, ease);
}

.dec-link:hover {
  filter: brightness(1.12);
}

.dec-link:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.drill {
  display: grid;
  gap: 8px;
  padding: 12px;
  background: var(--nt-data-inset, var(--nt-bg-0));
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-m);
}

.drill__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  min-height: 28px;
}

.drill__title-group {
  display: inline-flex;
  align-items: center;
  gap: 8px;
}

.drill__title {
  margin: 0;
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  color: var(--nt-text-1);
}

.drill__hint {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.drill__err {
  font-size: var(--nt-fs-micro);
  color: var(--nt-danger);
}

.drill__content {
  display: grid;
  gap: 8px;
}

.adm-strip {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}

.adm-chip {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 3px 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-bg);
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
}

.adm-chip--pass {
  border-color: color-mix(in srgb, var(--nt-success) 35%, transparent);
  color: var(--nt-success);
}

.adm-chip--fail {
  border-color: color-mix(in srgb, var(--nt-danger) 40%, transparent);
  color: var(--nt-danger);
}

.adm-chip__val {
  color: var(--nt-text-3);
}

.horizon-strip {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}

.horizon-pill {
  display: inline-flex;
  align-items: baseline;
  gap: 8px;
  padding: 6px 10px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-bg);
}

.horizon-pill__k {
  font-size: var(--nt-fs-micro);
  font-weight: 600;
  color: var(--nt-text-2);
}

.horizon-pill__v {
  font-size: var(--nt-fs-body);
  font-weight: 600;
}

.horizon-pill__s {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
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

.t3 {
  color: var(--nt-text-3);
}

:global(:root[data-motion='reduced']) .sim-prog__fill,
:global(:root[data-visual-quality='eco']) .sim-prog__fill {
  transition: none;
}
</style>
