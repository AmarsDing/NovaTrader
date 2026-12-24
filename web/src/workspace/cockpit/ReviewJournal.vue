<script setup lang="ts">
/**
 * 复盘与绩效 ·「交易日志」带（Wave 2 升级）：
 * - 每行显式提供「回放」「决策快照」按钮 + NtContextMenu 右键菜单；
 * - 接入 TradeReplayModal（回合级 JournalTrip K 线 1m/5m/1d 回放）与 DecisionSnapshotModal；
 * - 分页（显示 X / N 笔 + 加载更多）、多维过滤（代码/策略/盈亏/标签/仅已平仓 NtSwitch）、结构化错因与纪律反思弹窗；
 * - 统一 34px nowrap `.nt-card-head` + 28px `.nt-card-subbar`。
 */
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { getJournal, saveTradeTags, TRADE_LABELS, type Journal, type JournalTrip } from '@/api/journal'
import SymbolName from '@/display/SymbolName.vue'
import NtBadge from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtContextMenu, { type NtContextMenuItem } from '@/ui/NtContextMenu.vue'
import NtHint from '@/ui/NtHint.vue'
import NtInput from '@/ui/NtInput.vue'
import NtMissing from '@/ui/NtMissing.vue'
import NtModal from '@/ui/NtModal.vue'
import NtSelect, { type SelectOption } from '@/ui/NtSelect.vue'
import NtSwitch from '@/ui/NtSwitch.vue'
import { useToast } from '@/ui/useToast'
import { useAuthStore } from '@/stores/auth'
import { useAccountStore } from '@/stores/account'
import { useF10Store } from '@/stores/f10'
import TradeReplayModal from '@/view/TradeReplayModal.vue'
import DecisionSnapshotModal, { type DecisionSnapshotSeed } from '@/workspace/cockpit/review/DecisionSnapshotModal.vue'
import {
  attributePnl,
  DIM_LABEL,
  DISCIPLINE_ITEMS,
  filterJournalTrips,
  groupKeyLabel,
  HOLD_LABEL,
  journalKpis,
  loadJournalReflection,
  MISTAKE_CATEGORIES,
  saveJournalReflection,
  SESSION_LABEL,
} from '@/view/journal-view'
import type { ReviewWindowDays } from '@/view/review-depth'
import { withOfflineSettlement } from '@/utils/offline-guard'
import { amount, messageOf, pnlClass, ratioPct, signed, strategyLabel } from '@/utils/format'
import { serverNow } from '@/utils/server-clock'
import { formatDate } from '@/utils/time'

const props = withDefaults(
  defineProps<{
    book?: 'SIM' | 'LIVE'
    windowDays?: ReviewWindowDays
    suppressOfflineBanner?: boolean
  }>(),
  {
    book: undefined,
    windowDays: 60,
    suppressOfflineBanner: false,
  },
)

const emit = defineEmits<{
  (e: 'loaded', journal: Journal): void
  (e: 'inspect-symbol', code: string): void
}>()

const account = useAccountStore()
const f10 = useF10Store()
const activeBook = computed<'SIM' | 'LIVE'>(() => props.book ?? (account.book === 'LIVE' ? 'LIVE' : 'SIM'))

const data = ref<Journal | null>(null)
const state = ref<'loading' | 'ok' | 'offline' | 'error'>('loading')
const err = ref('')
const dim = ref<'strategy' | 'session' | 'hold' | 'board' | 'label'>('strategy')
const auth = useAuthStore()
const toast = useToast()
let loadSeq = 0
let disposed = false

// 过滤与分页状态
const onlyClosed = ref(false)
const symbolQuery = ref('')
const strategyFilter = ref('')
const pnlSignFilter = ref<'all' | 'win' | 'loss'>('all')
const labelFilter = ref('')
const pageSize = ref(20)

// 回放与决策快照弹窗
const replayOpen = ref(false)
const replayIndex = ref(0)
const snapshotOpen = ref(false)
const snapshotSeed = ref<DecisionSnapshotSeed | null>(null)

// 右键上下文菜单
const ctxOpen = ref(false)
const ctxX = ref(0)
const ctxY = ref(0)
const ctxTrip = ref<JournalTrip | null>(null)

// 结构化反思与标签弹窗
const tagTrip = ref<JournalTrip | null>(null)
const tagPick = ref<string[]>([])
const mistakePick = ref('')
const disciplinePick = ref<string[]>([])
const reflectionNote = ref('')
const tagBusy = ref(false)

function openTags(t: JournalTrip): void {
  if (auth.isViewer() || !t.key) return
  tagTrip.value = t
  tagPick.value = [...t.labels]
  const saved = loadJournalReflection(activeBook.value, t.key)
  mistakePick.value = saved?.mistake ?? (t.labels.find((l) => (MISTAKE_CATEGORIES as readonly string[]).includes(l)) || '')
  disciplinePick.value = saved?.disciplines ?? []
  reflectionNote.value = saved?.note ?? ''
}
function toggleTag(l: string): void {
  tagPick.value = tagPick.value.includes(l) ? tagPick.value.filter((x) => x !== l) : [...tagPick.value, l]
}
function toggleDiscipline(item: string): void {
  disciplinePick.value = disciplinePick.value.includes(item)
    ? disciplinePick.value.filter((x) => x !== item)
    : [...disciplinePick.value, item]
}
async function saveTags(): Promise<void> {
  const t = tagTrip.value
  if (!t || tagBusy.value) return
  tagBusy.value = true
  try {
    const mergedLabels = [...new Set([...tagPick.value, ...(mistakePick.value ? [mistakePick.value] : [])])]
    saveJournalReflection(activeBook.value, t.key, {
      mistake: mistakePick.value,
      disciplines: [...disciplinePick.value],
      note: reflectionNote.value.trim(),
      updatedAt: new Date().toISOString(),
    })
    await saveTradeTags(activeBook.value, t.key, mergedLabels, auth.operatorName)
    tagTrip.value = null
    toast.success('反思与标签已保存', t.symbol)
    await load(true)
  } catch (e) {
    toast.error('标签没有保存', messageOf(e))
  } finally {
    tagBusy.value = false
  }
}

async function load(force = false) {
  const seq = ++loadSeq
  const book = activeBook.value
  const end = formatDate(serverNow())
  const start = formatDate(new Date(serverNow() - props.windowDays * 86_400_000))
  state.value = 'loading'
  err.value = ''
  const settled = await withOfflineSettlement(() => getJournal(book, start, end), {
    timeoutMs: 1200,
    fastFailIfOffline: !force,
  })
  if (disposed || seq !== loadSeq) return
  if (settled.ok) {
    data.value = settled.data
    state.value = 'ok'
    emit('loaded', settled.data)
  } else if (settled.offline) {
    err.value = settled.reason
    state.value = 'offline'
  } else {
    err.value = settled.reason
    state.value = 'error'
  }
}

onMounted(() => void load(false))
onBeforeUnmount(() => {
  disposed = true
  loadSeq += 1
})
watch([activeBook, () => props.windowDays], () => {
  pageSize.value = 20
  void load(false)
})

const trips = computed(() => data.value?.trips ?? [])
const kpis = computed(() => journalKpis(trips.value))
const groups = computed(() => (data.value?.groups ?? []).filter((g) => g.dim === dim.value).sort((a, b) => b.trades - a.trades))
const attr = computed(() => attributePnl(trips.value))
const ex = computed(() => data.value?.execution ?? null)

const strategyOptions = computed<SelectOption[]>(() => {
  const set = new Set<string>()
  for (const t of trips.value) set.add(t.strategy || 'manual')
  return [
    { value: '', label: '全部策略' },
    ...[...set].map((s) => ({ value: s, label: s === 'manual' ? '手动交易' : strategyLabel(s) })),
  ]
})

const pnlOptions: SelectOption[] = [
  { value: 'all', label: '全部盈亏' },
  { value: 'win', label: '盈利笔' },
  { value: 'loss', label: '亏损笔' },
]

const labelOptions: SelectOption[] = [
  { value: '', label: '全部标签' },
  ...TRADE_LABELS.map((l) => ({ value: l, label: l })),
]

const filteredTrips = computed(() =>
  filterJournalTrips(trips.value, {
    onlyClosed: onlyClosed.value,
    symbolQuery: symbolQuery.value,
    strategy: strategyFilter.value,
    pnlSign: pnlSignFilter.value,
    label: labelFilter.value,
  }),
)

const shown = computed(() => filteredTrips.value.slice(0, pageSize.value))
const hasMore = computed(() => shown.value.length < filteredTrips.value.length)

function openReplayForTrip(t: JournalTrip) {
  const idx = filteredTrips.value.indexOf(t)
  replayIndex.value = idx >= 0 ? idx : 0
  replayOpen.value = true
}

function openSnapshotForTrip(t: JournalTrip) {
  const parsedSig = Number(t.signalId)
  snapshotSeed.value = {
    decisionId: null,
    signalId: Number.isSafeInteger(parsedSig) && parsedSig > 0 ? parsedSig : null,
    symbol: t.symbol,
    side: t.status === 'open' ? 'buy' : 'sell',
    decidedAt: t.openAt,
    refPrice: t.avgEntry,
    pnl: t.pnlPct,
    reason: t.labels.length ? `标签：${t.labels.join(' / ')}` : t.strategy ? `策略：${strategyLabel(t.strategy)}` : '手动交易记录',
    status: t.status,
  }
  snapshotOpen.value = true
}

function openRowContextMenu(ev: MouseEvent, t: JournalTrip) {
  ev.preventDefault()
  ctxTrip.value = t
  ctxX.value = ev.clientX
  ctxY.value = ev.clientY
  ctxOpen.value = true
}

const ctxItems = computed<NtContextMenuItem[]>(() => {
  const t = ctxTrip.value
  if (!t) return []
  return [
    {
      id: 'replay',
      label: 'K 线回放 (1m / 5m / 1d)',
      action: () => openReplayForTrip(t),
    },
    {
      id: 'snapshot',
      label: '查看决策快照',
      action: () => openSnapshotForTrip(t),
    },
    {
      id: 'reflect',
      label: '结构化反思与标签',
      disabled: auth.isViewer() || !t.key,
      action: () => openTags(t),
    },
    { id: 'div', divider: true },
    {
      id: 'f10',
      label: '打开 F10 详情',
      action: () => f10.openFor(t.symbol, 'mine'),
    },
  ]
})

function pct(v: number | null, d = 1): string {
  return v == null ? '—' : `${v > 0 ? '+' : ''}${ratioPct(v, d)}`
}
function day(s: string): string {
  return s ? formatDate(s).slice(5) : '—'
}
function delayText(sec: number | null): string {
  if (sec == null) return '—'
  if (Math.abs(sec) < 120) return `${Math.round(sec)} 秒`
  return `${(sec / 60).toFixed(1)} 分`
}
</script>

<template>
  <section class="journal" aria-label="交易日志">
    <header class="nt-card-head">
      <div class="nt-card-head__left">
        <h2 class="nt-card-head__title">交易日志</h2>
        <NtHint text="把成交配对成回合（开仓到清仓）。每行支持直接点击「回放」打开 1m/5m/1d K 线现场、「决策快照」查阅 4D/M08 上下文，或右键唤起菜单。" />
        <NtBadge v-if="state === 'offline'" tone="warn">离线待同步</NtBadge>
      </div>
      <div class="nt-card-head__actions">
        <span class="nt-card-head__meta">
          <template v-if="data">{{ data.start }} ~ {{ data.end }} · </template>
          {{ activeBook === 'LIVE' ? '实盘' : '模拟' }} · {{ windowDays }}D
        </span>
        <NtButton size="sm" variant="quiet" @click="load(true)">刷新</NtButton>
      </div>
    </header>

    <div v-if="state === 'loading'" class="journal__body">
      <p class="muted" aria-live="polite">交易日志同步中…</p>
    </div>
    <div v-else-if="state === 'offline'" class="journal__body">
      <div v-if="!suppressOfflineBanner" class="nt-offline-state journal-offline">
        <div class="journal-offline__info">
          <span class="nt-offline-state__badge">离线待同步</span>
          <span class="nt-offline-state__meta">交易日志 —（{{ err || '后端 admin 未连接' }}）</span>
        </div>
        <NtButton size="sm" variant="quiet" @click="load(true)">手动重试</NtButton>
      </div>
      <div v-else class="journal-empty">
        <NtMissing label="—" reason="离线待同步" />
        <span class="t3">交易日志与收益拆分待后端同步</span>
      </div>
    </div>
    <div v-else-if="state === 'error'" class="journal__body">
      <p class="muted">交易日志没有返回：{{ err }}</p>
    </div>
    <div v-else-if="!trips.length" class="journal__body">
      <div class="journal-empty">
        <NtMissing label="—" :reason="`近 ${windowDays} 日无闭环或持仓成交`" />
        <span class="t3">{{ activeBook === 'LIVE' ? '实盘' : '模拟' }}账本近 {{ windowDays }} 日暂无成交记录</span>
      </div>
    </div>
    <template v-else>
      <div class="nd-kpis">
        <div class="nd-kpi"><div class="nd-kpi__k">已平仓 / 持仓中</div><div class="nd-kpi__v">{{ kpis.closed }} / {{ kpis.open }}</div></div>
        <div class="nd-kpi"><div class="nd-kpi__k">胜率</div><div class="nd-kpi__v">{{ ratioPct(kpis.winRate, 0) }}</div><div class="nd-kpi__s">{{ kpis.closed < 30 ? '样本不足' : `${kpis.closed} 笔` }}</div></div>
        <div class="nd-kpi"><div class="nd-kpi__k">期望值（每笔）</div><div class="nd-kpi__v" :class="pnlClass(kpis.expectancy)">{{ pct(kpis.expectancy, 2) }}</div><div class="nd-kpi__s">合计 {{ signed(kpis.totalPnl) }}</div></div>
        <div class="nd-kpi"><div class="nd-kpi__k">平均风险倍数</div><div class="nd-kpi__v">{{ kpis.avgR != null ? `${kpis.avgR.toFixed(2)}R` : '—' }}</div><div class="nd-kpi__s">{{ kpis.rCount }} 笔有止损</div></div>
        <div class="nd-kpi"><div class="nd-kpi__k">平均退出效率</div><div class="nd-kpi__v">{{ ratioPct(kpis.avgExitEff, 0) }}</div><div class="nd-kpi__s">拿不住 {{ kpis.gaveBack }} · 过山车 {{ kpis.roundTrip }}</div></div>
      </div>

      <div class="journal__grid">
        <div class="journal__col">
          <div class="sub-head">
            <span class="sub-head__t">维度报表</span>
            <div class="nd-seg" role="group" aria-label="维度">
              <button v-for="(label, k) in DIM_LABEL" :key="k" type="button" class="nd-seg__btn" :aria-pressed="dim === k" @click="dim = k as typeof dim">{{ label }}</button>
            </div>
          </div>
          <div class="scroll">
            <table v-if="groups.length" class="nd-tbl">
              <thead><tr><th scope="col">{{ DIM_LABEL[dim] }}</th><th scope="col" class="r">笔数</th><th scope="col" class="r">胜率</th><th scope="col" class="r">期望值</th><th scope="col" class="r">平均 R</th><th scope="col" class="r">合计盈亏</th></tr></thead>
              <tbody>
                <tr v-for="g in groups" :key="g.key">
                  <td>{{ groupKeyLabel(g.dim, g.key) }}</td>
                  <td class="r nd-mono">{{ g.trades }}<span v-if="g.trades < 30" class="t3">*</span></td>
                  <td class="r nd-mono">{{ ratioPct(g.winRate, 0) }}</td>
                  <td class="r nd-mono" :class="pnlClass(g.expectancy)">{{ pct(g.expectancy, 2) }}</td>
                  <td class="r nd-mono">{{ g.avgR != null ? g.avgR.toFixed(2) : '—' }}</td>
                  <td class="r nd-mono" :class="pnlClass(g.totalPnl)">{{ signed(g.totalPnl) }}</td>
                </tr>
              </tbody>
            </table>
            <p v-else class="journal__note">还没有已平仓的交易。</p>
          </div>
          <p v-if="groups.some((g) => g.trades < 30)" class="journal__note">* 样本不足 30 笔，只作参考</p>
        </div>

        <div class="journal__col">
          <div class="sub-head">
            <span class="sub-head__t">收益拆分</span>
            <NtHint text="已平仓交易的净盈亏拆成四块：选股与择时、执行滑点、费用、手动交易（含异常 slippage <= -1 归入手动）。四块相加等于净盈亏。" />
          </div>
          <dl class="attr">
            <div><dt>选股与择时</dt><dd class="nd-mono" :class="pnlClass(attr.signal)">{{ signed(attr.signal) }}</dd></div>
            <div><dt>执行滑点</dt><dd class="nd-mono" :class="pnlClass(attr.slippage)">{{ signed(attr.slippage) }}</dd></div>
            <div><dt>费用</dt><dd class="nd-mono">{{ signed(attr.fees) }}</dd></div>
            <div><dt>手动交易</dt><dd class="nd-mono" :class="pnlClass(attr.manual)">{{ signed(attr.manual) }}</dd></div>
            <div class="attr__total"><dt>净盈亏（{{ attr.trades }} 笔）</dt><dd class="nd-mono" :class="pnlClass(attr.net)">{{ signed(attr.net) }}</dd></div>
          </dl>

          <div class="sub-head sub-head--gap">
            <span class="sub-head__t">执行质量</span>
            <NtHint text="只统计关联到信号的交易：买入均价相对信号入场价的偏离（正数是买贵了），以及从信号生成到首笔成交的时间。" />
          </div>
          <dl v-if="ex && ex.trades" class="attr">
            <div><dt>平均滑点</dt><dd class="nd-mono" :class="ex.avgSlippage != null && ex.avgSlippage > 0 ? 'warn' : ''">{{ pct(ex.avgSlippage, 2) }}</dd></div>
            <div><dt>最大滑点</dt><dd class="nd-mono">{{ pct(ex.maxSlippage, 2) }}</dd></div>
            <div><dt>买贵了的笔数</dt><dd class="nd-mono">{{ ex.worseThanSignal }} / {{ ex.trades }}</dd></div>
            <div><dt>信号到成交</dt><dd class="nd-mono">{{ delayText(ex.avgDelaySec) }}</dd></div>
          </dl>
          <p v-else class="journal__note">没有关联到信号的交易。</p>
        </div>
      </div>

      <!-- 逐笔筛选与分页工具条 -->
      <div class="nt-card-subbar journal__filters">
        <span class="sub-head__t">逐笔回合</span>
        <span class="journal__count mono" data-testid="journal-pagination-count">
          显示 {{ shown.length }} / {{ filteredTrips.length }} 笔
        </span>
        <div class="journal__filter-ctrls">
          <div class="journal__search">
            <NtInput v-model="symbolQuery" type="search" placeholder="代码筛选…" mono />
          </div>
          <div class="journal__select">
            <NtSelect v-model="strategyFilter" :options="strategyOptions" aria-label="按策略筛选" />
          </div>
          <div class="journal__select">
            <NtSelect v-model="pnlSignFilter" :options="pnlOptions" aria-label="按盈亏筛选" />
          </div>
          <div class="journal__select">
            <NtSelect v-model="labelFilter" :options="labelOptions" aria-label="按标签筛选" />
          </div>
          <NtSwitch v-model="onlyClosed" label="仅已平仓" />
        </div>
      </div>

      <div class="scroll">
        <table class="nd-tbl nd-tbl--2">
          <thead>
            <tr>
              <th scope="col">标的 / 模板</th>
              <th scope="col">开 / 平</th>
              <th scope="col" class="r">持有</th>
              <th scope="col" class="r">盈亏</th>
              <th scope="col" class="r">最大浮盈</th>
              <th scope="col" class="r">最大浮亏</th>
              <th scope="col" class="r">R</th>
              <th scope="col" class="r">退出效率</th>
              <th scope="col" class="r">滑点</th>
              <th scope="col">标签与反思</th>
              <th scope="col" class="r">操作</th>
            </tr>
          </thead>
          <tbody>
            <tr
              v-for="(t, i) in shown"
              :key="t.symbol + t.openAt + i"
              tabindex="0"
              @click="f10.openFor(t.symbol, 'mine')"
              @keydown.enter.prevent="f10.openFor(t.symbol, 'mine')"
              @contextmenu="openRowContextMenu($event, t)"
            >
              <td>
                <div class="sym">
                  <SymbolName :code="t.symbol" mode="inline" :clickable="false" />
                  <span class="sym__sub">{{ t.strategy ? strategyLabel(t.strategy) : '手动' }}</span>
                </div>
              </td>
              <td class="nd-mono t2">{{ day(t.openAt) }} → {{ t.status === 'open' ? '持仓中' : day(t.closeAt) }}</td>
              <td class="r nd-mono">{{ t.holdDays != null ? `${t.holdDays} 日` : '—' }}</td>
              <td class="r nd-mono" :class="pnlClass(t.pnl)">{{ t.pnl != null ? `${pct(t.pnlPct)}` : '—' }}<small v-if="t.pnl != null" class="t3 amt">{{ amount(t.pnl) }}</small></td>
              <td class="r nd-mono up">{{ pct(t.mfe) }}<span v-if="t.approx && t.mfe != null" class="t3">≈</span></td>
              <td class="r nd-mono down">{{ pct(t.mae) }}</td>
              <td class="r nd-mono">{{ t.r != null ? t.r.toFixed(2) : '—' }}</td>
              <td class="r nd-mono">{{ ratioPct(t.exitEff, 0) }}</td>
              <td class="r nd-mono" :class="t.slippage != null && t.slippage > 0 ? 'warn' : ''">{{ pct(t.slippage, 2) }}</td>
              <td class="t3 tags">
                {{ SESSION_LABEL[t.session] || t.session }} · {{ HOLD_LABEL[t.holdBand] || t.holdBand }}
                <span v-for="l in t.labels" :key="l" class="nd-tag nd-tag--warn">{{ l }}</span>
                <button v-if="!auth.isViewer() && t.key" type="button" class="nd-link tag-btn" :aria-label="`给 ${t.symbol} 写反思与标签`" @click.stop="openTags(t)" @keydown.enter.stop>反思</button>
              </td>
              <td class="r row-actions" @click.stop>
                <NtButton size="sm" variant="quiet" data-testid="journal-replay-btn" @click="openReplayForTrip(t)">回放</NtButton>
                <NtButton size="sm" variant="quiet" data-testid="journal-snapshot-btn" @click="openSnapshotForTrip(t)">决策快照</NtButton>
              </td>
            </tr>
          </tbody>
        </table>
      </div>

      <div v-if="hasMore" class="journal__pager">
        <NtButton size="sm" variant="quiet" @click="pageSize += 20">加载更多（+20 笔）</NtButton>
        <NtButton size="sm" variant="quiet" @click="pageSize = filteredTrips.length">展开全部 {{ filteredTrips.length }} 笔</NtButton>
      </div>
    </template>

    <!-- 右键菜单 -->
    <NtContextMenu
      v-model:open="ctxOpen"
      :x="ctxX"
      :y="ctxY"
      :items="ctxItems"
      aria-label="交易日志行操作"
    />

    <!-- 回合级 K 线回放弹窗 -->
    <TradeReplayModal
      :open="replayOpen"
      :trips="filteredTrips"
      :index="replayIndex"
      initial-freq="1d"
      @update:open="replayOpen = $event"
      @update:index="replayIndex = $event"
    />

    <!-- AI 决策快照弹窗 -->
    <DecisionSnapshotModal
      :open="snapshotOpen"
      :seed="snapshotSeed"
      @update:open="snapshotOpen = $event"
      @inspect-symbol="(code) => { snapshotOpen = false; emit('inspect-symbol', code) }"
    />

    <!-- 结构化反思与标签弹窗 -->
    <NtModal :open="tagTrip != null" title="交易反思与标签" width="560px" @update:open="(v) => { if (!v) tagTrip = null }">
      <div v-if="tagTrip" class="reflect">
        <p class="tag-modal__sub nd-mono">{{ tagTrip.symbol }} · {{ day(tagTrip.openAt) }} → {{ tagTrip.status === 'open' ? '持仓中' : day(tagTrip.closeAt) }}</p>

        <div class="reflect__sec">
          <span class="reflect__k">错因分类（单选）</span>
          <div class="nd-seg tag-modal__chips" role="group" aria-label="错因分类">
            <button
              v-for="m in MISTAKE_CATEGORIES"
              :key="m"
              type="button"
              class="nd-seg__btn"
              :aria-pressed="mistakePick === m"
              @click="mistakePick = mistakePick === m ? '' : m"
            >
              {{ m }}
            </button>
          </div>
        </div>

        <div class="reflect__sec">
          <span class="reflect__k">执行纪律复核（多选）</span>
          <div class="nd-seg tag-modal__chips" role="group" aria-label="执行纪律">
            <button
              v-for="d in DISCIPLINE_ITEMS"
              :key="d"
              type="button"
              class="nd-seg__btn"
              :aria-pressed="disciplinePick.includes(d)"
              @click="toggleDiscipline(d)"
            >
              {{ d }}
            </button>
          </div>
        </div>

        <div class="reflect__sec">
          <span class="reflect__k">人工标签（同步至后端）</span>
          <div class="nd-seg tag-modal__chips" role="group" aria-label="人工标签">
            <button v-for="l in TRADE_LABELS" :key="l" type="button" class="nd-seg__btn" :aria-pressed="tagPick.includes(l)" @click="toggleTag(l)">{{ l }}</button>
          </div>
        </div>

        <label class="reflect__sec">
          <span class="reflect__k">复盘反思记录</span>
          <textarea
            v-model="reflectionNote"
            class="reflect__ta"
            rows="3"
            placeholder="记录入场逻辑偏差、情绪波动或改进方案…"
          />
        </label>
      </div>
      <template #footer>
        <NtButton size="sm" variant="quiet" @click="tagTrip = null">取消</NtButton>
        <NtButton size="sm" variant="primary" :loading="tagBusy" @click="saveTags">保存</NtButton>
      </template>
    </NtModal>
  </section>
</template>

<style scoped>
.journal {
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-m);
  background: var(--nt-bg-1);
  overflow: hidden;
}

.journal__body {
  padding: 12px;
}

.journal-offline {
  flex-direction: row;
  justify-content: space-between;
  padding: 8px 12px;
  text-align: left;
}

.journal-offline__info {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.journal-empty {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 10px 12px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-data-inset, var(--nt-bg-0));
  border: 1px solid var(--nt-border-1);
  font-size: var(--nt-fs-caption);
}

.muted,
.journal__note {
  margin: 0;
  padding: 8px 12px;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.tag-btn {
  margin-left: 4px;
}

.reflect {
  display: grid;
  gap: 12px;
}

.reflect__sec {
  display: grid;
  gap: 6px;
}

.reflect__k {
  font-size: var(--nt-fs-micro);
  font-weight: 600;
  color: var(--nt-text-2);
}

.reflect__ta {
  width: 100%;
  box-sizing: border-box;
  padding: 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-bg-0);
  color: var(--nt-text-1);
  font-family: var(--nt-font-sans);
  font-size: var(--nt-fs-body);
  resize: vertical;
}

.reflect__ta:focus-visible {
  outline: none;
  border-color: var(--nt-accent);
  box-shadow: 0 0 0 2px var(--nt-focus-ring);
}

.tag-modal__sub {
  margin: 0;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
}

.tag-modal__chips {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  height: auto;
}

.journal__grid {
  display: grid;
  grid-template-columns: minmax(0, 1.4fr) minmax(0, 1fr);
  border-top: 1px solid var(--nt-border-1);
}

.journal__col {
  min-width: 0;
}

.journal__col + .journal__col {
  border-left: 1px solid var(--nt-border-1);
}

.sub-head {
  display: flex;
  align-items: center;
  gap: 8px;
  min-height: 32px;
  padding: 4px 12px;
}

.sub-head--gap {
  margin-top: 8px;
}

.sub-head__t {
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  color: var(--nt-text-2);
  white-space: nowrap;
}

.sub-head .nd-seg {
  margin-left: auto;
}

.journal__filters {
  display: flex;
  align-items: center;
  gap: 8px;
  min-height: 36px;
  padding: 4px 12px;
  border-top: 1px solid var(--nt-border-1);
  border-bottom: 1px solid var(--nt-border-1);
  background: var(--nt-bg-0);
  flex-wrap: wrap;
}

.journal__count {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  white-space: nowrap;
}

.journal__filter-ctrls {
  margin-left: auto;
  display: inline-flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}

.journal__search {
  width: 120px;
}

.journal__select {
  min-width: 96px;
}

.journal__search :deep(.nt-input__box),
.journal__select :deep(select) {
  height: 24px;
  min-height: 24px;
  font-size: var(--nt-fs-micro);
}

.attr {
  display: grid;
  gap: 4px;
  margin: 0;
  padding: 0 12px 8px;
}

.attr > div {
  display: flex;
  justify-content: space-between;
  gap: 12px;
  font-size: var(--nt-fs-caption);
}

.attr dt {
  color: var(--nt-text-3);
}

.attr dd {
  margin: 0;
}

.attr__total {
  margin-top: 4px;
  padding-top: 4px;
  border-top: 1px solid var(--nt-border-1);
}

.scroll {
  overflow-x: auto;
}

.sym {
  display: grid;
  gap: 2px;
}

.sym__sub {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.tags {
  font-size: var(--nt-fs-micro);
}

.row-actions {
  display: inline-flex;
  align-items: center;
  justify-content: flex-end;
  gap: 4px;
  white-space: nowrap;
}

.journal__pager {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 8px;
  padding: 8px 12px;
  border-top: 1px solid var(--nt-border-1);
  background: var(--nt-bg-0);
}

.amt {
  margin-left: 6px;
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

.t2 {
  color: var(--nt-text-2);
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

.warn {
  color: var(--nt-warn);
}

@media (max-width: 1279px) {
  .journal__grid {
    grid-template-columns: minmax(0, 1fr);
  }

  .journal__col + .journal__col {
    border-left: 0;
    border-top: 1px solid var(--nt-border-1);
  }
}
</style>
