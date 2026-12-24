<script setup lang="ts">
/**
 * ① 作战中枢（V2 机构级三栏专业交易工作台 · 曜石 Obsidian）：
 * 1. 顶部单行机构遥测带（DeckTelemetryStrip，44–48px）：集成四时段焦点 + 6 节点今日链路（点击弹层展开详版/盈亏拆解/智脑晨报）+ 情绪 5 态 + 等宽 KPIs；
 * 2. 首屏三栏专业交易网格（grid-template-columns: minmax(280px, 1.05fr) minmax(440px, 1.7fr) minmax(340px, 1.15fr); gap: 10px）：
 *    - 左栏（DeckScannerColumn）：信号队列 / 竞价博弈(09:15–09:25) / 主线与位阶(四角色+传递熵)；
 *    - 中栏主战区：上 58% 嵌入式交互 <NtKline>（DeckChartWorkspace：分时/5m/日K + Kronos 概率锥 + OFI/VPIN 假突破背离 + F10/智脑）+ 下 42% 操作抽屉（DeckOpsDrawer：持仓与 30s 急跌三路定性 / 诚实收盘清点 / 计划对账 & BOCPD 变点）；
 *    - 右栏随行舱：DeckExecutionDock（固定几何 NtDepthBoard + OrderTicketCore mode="dock"）+ DeckEvidenceDock（归因与排雷 / 红蓝对抗 / HITL 裁决票）；
 * 3. 全链路接入 offline-guard.ts，后端 admin(:2001) 离线时立即收敛为清晰结构化空态（零无限骨架屏，严守「没取到 ≠ 0」）。
 */
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { createPlan } from '@/api/automation'
import { getBriefing, type Briefing } from '@/api/brain'
import { getConfigValues } from '@/api/config'
import { listSources, type DataSource } from '@/api/datahub'
import {
  fetchAuctionBoard,
  fetchMicrostructure,
  fetchSectorRoles,
  type CallAuctionBoardReport,
  type SectorRolesReport,
  type SymbolMicrostructureReport,
} from '@/api/deep'
import { getIntradayAlerts, getQuote, type IntradayAlert, type QuoteView } from '@/api/market'
import { getRiskReport, type RiskReport } from '@/api/risk'
import { listCandidates } from '@/api/strategy'
import { cancelOrder, getDayPnl, type DayPnl } from '@/api/trade'
import type { Candidate } from '@/api/types/strategy'
import type { ChainNode } from '@/display/NtChainSpine.vue'
import type { RiskGateLamp } from '@/display/NtRiskGateStrip.vue'
import { useAccountStore } from '@/stores/account'
import { useAdmissionStore } from '@/stores/admission'
import { useAuthStore } from '@/stores/auth'
import { useF10Store } from '@/stores/f10'
import { useMarketStore } from '@/stores/market'
import { useRiskStore } from '@/stores/risk'
import { useSignalsStore } from '@/stores/signals'
import { useSymbolStore } from '@/stores/symbol'
import { useTradeStore } from '@/stores/trade'
import { useToast } from '@/ui/useToast'
import { minBuyLot } from '@/utils/ashare-lot'
import { clock, messageOf } from '@/utils/format'
import { useBackendReachability, withOfflineSettlement } from '@/utils/offline-guard'
import { serverNow } from '@/utils/server-clock'
import { normalizeCode } from '@/utils/symbol'
import { formatDate, sessionOf, shanghaiParts } from '@/utils/time'
import {
  buildGaps,
  buildMissed,
  buildTickets,
  countBlockedSources,
  type DeskGap,
  type DeskTicket,
  type MissTicket,
} from '@/view/decision-desk'
import { buildHoldingRows } from '@/view/deck-pulse'
import DeckChartWorkspace from '@/workspace/cockpit/deck/DeckChartWorkspace.vue'
import DeckEvidenceDock, {
  type EvidenceDockTab,
  type HitlStatusSummary,
} from '@/workspace/cockpit/deck/DeckEvidenceDock.vue'
import DeckExecutionDock from '@/workspace/cockpit/deck/DeckExecutionDock.vue'
import DeckOpsDrawer, { type OpsDrawerTab } from '@/workspace/cockpit/deck/DeckOpsDrawer.vue'
import DeckScannerColumn, { type ScannerTab } from '@/workspace/cockpit/deck/DeckScannerColumn.vue'
import type { DeckFocusSession } from '@/workspace/cockpit/deck/DeckSessionFocusBar.vue'
import DeckTelemetryStrip from '@/workspace/cockpit/deck/DeckTelemetryStrip.vue'
import { isLive } from '@/ws/hub'

const emit = defineEmits<{
  (e: 'navigate', tab: 'command' | 'intel' | 'autopilot' | 'pipeline' | 'review'): void
  (e: 'open-panel', panelId: string, params?: Record<string, unknown>): void
  (e: 'open-ai'): void
}>()

const auth = useAuthStore()
const account = useAccountStore()
const admission = useAdmissionStore()
const market = useMarketStore()
const risk = useRiskStore()
const signalStore = useSignalsStore()
const symbolStore = useSymbolStore()
const trade = useTradeStore()
const f10 = useF10Store()
const toast = useToast()
const reachability = useBackendReachability()

/* ── 四时段焦点 + 三栏页签状态 ─────────────────────────────────────────── */
const sessionOverride = ref<DeckFocusSession | ''>('')
const nowTick = ref(serverNow())
const lastLoadedAt = ref(0)

const scannerTab = ref<ScannerTab>('signals')
const opsTab = ref<OpsDrawerTab>('holdings')
const rightTab = ref<'exec' | EvidenceDockTab>('exec')
const hitlStatus = ref<HitlStatusSummary>({ count: 0, remainingSec: null, tone: 'accent', expired: false })
const deckTab = ref<'pending' | 'executed' | 'missed'>('pending')
const userPickedTab = ref(false)
const radarFilter = ref<'all' | 'gold' | 'buy' | 'warn'>('all')
const selectedId = ref('')
const manualMode = ref(false)

const execDockRef = ref<InstanceType<typeof DeckExecutionDock> | null>(null)
const chartWsRef = ref<InstanceType<typeof DeckChartWorkspace> | null>(null)

const evidenceTab = computed<EvidenceDockTab>(() =>
  rightTab.value === 'exec' ? 'attribution' : rightTab.value,
)

function formatHitlBadgeTime(sec: number | null): string {
  if (sec == null) return ''
  const m = Math.floor(sec / 60)
  const s = sec % 60
  return `${String(m).padStart(2, '0')}:${String(s).padStart(2, '0')}`
}

function onHitlStatus(summary: HitlStatusSummary) {
  hitlStatus.value = summary
}

function onFocusSession(session: DeckFocusSession) {
  if (session === 'auction') {
    scannerTab.value = 'auction'
    void loadAuctionBoard(false)
  } else if (session === 'post') {
    opsTab.value = 'closeout'
  } else if (session === 'intraday') {
    scannerTab.value = 'signals'
    opsTab.value = 'holdings'
  } else if (session === 'pre') {
    scannerTab.value = 'sectors'
    opsTab.value = 'plan'
    void loadSectorRoles(false)
  }
}

/* ── 后台基础与 V2 深度状态 ─────────────────────────────────────────────── */
const loading = ref(false)
const maxSinglePct = ref<number | null>(null)
const riskReport = ref<RiskReport | null>(null)
const briefing = ref<Briefing | null>(null)
const sources = ref<DataSource[]>([])
const sourcesFailed = ref(false)
const sourcesLoaded = ref(false)
const candidates = ref<Candidate[]>([])
const candidatesReady = ref(false)
const alerts = ref<IntradayAlert[]>([])
const alertsReady = ref(false)

const auctionReport = ref<CallAuctionBoardReport | null>(null)
const auctionLoading = ref(false)
const auctionOffline = ref(false)
const auctionError = ref('')

const sectorRoles = ref<SectorRolesReport | null>(null)
const sectorRolesLoading = ref(false)
const sectorRolesOffline = ref(false)
const sectorRolesError = ref('')

const microstructure = ref<SymbolMicrostructureReport | null>(null)
const microstructureOffline = ref(false)

const manualCodeInput = ref(symbolStore.code || '600519.SH')
const manualSymbol = ref(symbolStore.code || '600519.SH')
const manualSide = ref<'buy' | 'sell'>('buy')
/** 记录用户或急跌诊断显式预填过数量的标的，防止异步 quote 返回时被 minBuyLot 覆盖。 */
const explicitVolumeSymbol = ref('')
const manualQuote = ref<QuoteView | null>(null)
const manualQuoteBusy = ref(false)
const cancelBusyId = ref('')
const planBusy = ref(false)

let manualQuoteSeq = 0
let microSeq = 0
let disposed = false
let refreshTimer: ReturnType<typeof setInterval> | null = null
let clockTimer: ReturnType<typeof setInterval> | null = null

/* ── 信号、持仓与选中标的联动 ──────────────────────────────────────────── */
const allTickets = computed<DeskTicket[]>(() => {
  const built = buildTickets(signalStore.ready ? signalStore.items : [], maxSinglePct.value)
  return [...built.pending, ...built.executed]
})

function passFilter(t: DeskTicket): boolean {
  const score = t.degraded ? (t.ruleScore ?? 0) : (t.score ?? 0)
  if (radarFilter.value === 'gold') return score >= 80 && !t.degraded && t.objections.length === 0
  if (radarFilter.value === 'buy') return t.side === 'buy'
  if (radarFilter.value === 'warn') return t.objections.length > 0 || t.degraded || t.votes.some((v) => v.against)
  return true
}

const pendingTickets = computed(() => allTickets.value.filter((t) => t.lane === 'pending'))
const executedTickets = computed(() => allTickets.value.filter((t) => t.lane === 'executed'))
const missed = computed<MissTicket[]>(() => buildMissed(candidates.value))
const tabTickets = computed(() =>
  (deckTab.value === 'executed' ? executedTickets.value : pendingTickets.value).filter(passFilter),
)

const closeoutSignalCounts = computed(() => {
  const items = signalStore.items
  const executed = items.filter((s) => ['done', 'closed', 'executing'].includes(s.status)).length
  const expired = items.filter((s) => ['expired', 'cancelled', 'rejected'].includes(s.status)).length
  return { total: items.length, executed, expired }
})

const holdingRows = computed(() =>
  buildHoldingRows(
    account.positions,
    allTickets.value.map((t) => ({ symbol: t.symbol, side: t.side, stop: t.stop, take: t.take, time: t.time })),
  ),
)

function pickDeckTab(tab: 'pending' | 'executed' | 'missed') {
  userPickedTab.value = true
  deckTab.value = tab
}

watch(
  () => [pendingTickets.value.length, executedTickets.value.length, missed.value.length] as const,
  ([p, e, m]) => {
    if (userPickedTab.value) return
    deckTab.value = p > 0 ? 'pending' : e > 0 ? 'executed' : m > 0 ? 'missed' : 'pending'
  },
  { immediate: true },
)

const selected = computed<DeskTicket | null>(() => {
  if (manualMode.value) return null
  const list = allTickets.value
  return list.find((t) => t.id === selectedId.value) ?? list[0] ?? null
})

const activeSymbol = computed(() => selected.value?.symbol || manualSymbol.value)
const activeBook = computed<'SIM' | 'LIVE'>(() => (account.book === 'LIVE' ? 'LIVE' : 'SIM'))

const activePosition = computed(() => {
  const sym = activeSymbol.value.toUpperCase()
  if (!sym) return null
  return account.positions.find((p) => p.symbol.toUpperCase() === sym) ?? null
})

const selectedPosition = computed(() => {
  if (!selected.value) return null
  return account.positions.find((p) => p.symbol.toUpperCase() === selected.value!.symbol.toUpperCase()) ?? null
})

/* ── 离线守卫加载器：行情 / 微结构 / 竞价博弈 / 主线位阶 / 日盈拆解 ──────── */

async function loadQuoteFor(rawCode?: string, enterManual = true) {
  const code = normalizeCode(rawCode ?? manualCodeInput.value) || manualCodeInput.value.trim()
  if (!code) return
  if (enterManual) {
    manualMode.value = true
    if (explicitVolumeSymbol.value && explicitVolumeSymbol.value !== code.toUpperCase()) {
      explicitVolumeSymbol.value = ''
    }
  }
  const seq = ++manualQuoteSeq
  manualCodeInput.value = code
  manualSymbol.value = code
  symbolStore.setSymbol(code, 'command-deck')
  manualQuoteBusy.value = true
  const res = await withOfflineSettlement(() => getQuote(code), { timeoutMs: 3000 })
  if (disposed || seq !== manualQuoteSeq) return
  manualQuoteBusy.value = false
  if (res.ok) {
    manualQuote.value = res.data
    if (!selected.value && res.data.found && res.data.last > 0) {
      const keepExistingVolume =
        manualSide.value === 'sell' || explicitVolumeSymbol.value === code.toUpperCase()
      execDockRef.value?.prefill({
        symbol: code,
        side: manualSide.value,
        price: res.data.last,
        ...(keepExistingVolume ? {} : { volume: minBuyLot(code) }),
      })
    }
  } else {
    manualQuote.value = null
  }
}

async function loadMicrostructureFor(symbol: string, forceRetry = false) {
  const clean = symbol.trim()
  if (!clean) {
    microstructure.value = null
    return
  }
  const seq = ++microSeq
  const res = await withOfflineSettlement(
    (sig) => fetchMicrostructure(clean, {}, { signal: sig }),
    { timeoutMs: 3200, fastFailIfOffline: !forceRetry },
  )
  if (disposed || seq !== microSeq) return
  if (res.ok) {
    microstructure.value = res.data
    microstructureOffline.value = false
  } else {
    microstructure.value = null
    microstructureOffline.value = res.offline
  }
}

async function loadAuctionBoard(forceRetry = false) {
  auctionLoading.value = true
  auctionError.value = ''
  const res = await withOfflineSettlement(
    (sig) => fetchAuctionBoard({ top: 24 }, { signal: sig }),
    { timeoutMs: 3200, fastFailIfOffline: !forceRetry },
  )
  if (disposed) return
  auctionLoading.value = false
  if (res.ok) {
    auctionReport.value = res.data
    auctionOffline.value = false
  } else {
    auctionReport.value = null
    auctionOffline.value = res.offline
    auctionError.value = res.reason
  }
}

async function loadSectorRoles(forceRetry = false) {
  sectorRolesLoading.value = true
  sectorRolesError.value = ''
  const res = await withOfflineSettlement(
    (sig) => fetchSectorRoles({ top: 8 }, { signal: sig }),
    { timeoutMs: 3200, fastFailIfOffline: !forceRetry },
  )
  if (disposed) return
  sectorRolesLoading.value = false
  if (res.ok) {
    sectorRoles.value = res.data
    sectorRolesOffline.value = false
  } else {
    sectorRoles.value = null
    sectorRolesOffline.value = res.offline
    sectorRolesError.value = res.reason
  }
}

watch(
  activeSymbol,
  (sym) => {
    if (!sym) return
    symbolStore.setSymbol(sym, 'command-deck', selected.value?.name || undefined)
    void loadQuoteFor(sym, false)
    void loadMicrostructureFor(sym, false)
  },
  { immediate: true },
)

watch(
  () => symbolStore.code,
  (next) => {
    if (next && !selected.value && next !== manualSymbol.value) {
      void loadQuoteFor(next, true)
    }
  },
)

watch(scannerTab, (tab) => {
  if (tab === 'auction' && !auctionReport.value && !auctionLoading.value) {
    void loadAuctionBoard(false)
  } else if (tab === 'sectors' && !sectorRoles.value && !sectorRolesLoading.value) {
    void loadSectorRoles(false)
  }
})

function selectTicket(id: string) {
  explicitVolumeSymbol.value = ''
  manualMode.value = false
  selectedId.value = id
}

function selectSymbol(symbol: string) {
  explicitVolumeSymbol.value = ''
  void loadQuoteFor(symbol, true)
}

function pickHolding(symbol: string) {
  explicitVolumeSymbol.value = ''
  manualSide.value = 'sell'
  void loadQuoteFor(symbol, true)
}

function onPrefillSell(payload: { symbol: string; shares: number | null }) {
  const code = normalizeCode(payload.symbol) || payload.symbol
  explicitVolumeSymbol.value = code.toUpperCase()
  manualMode.value = true
  selectedId.value = ''
  manualSide.value = 'sell'
  manualCodeInput.value = code
  manualSymbol.value = code
  rightTab.value = 'exec'
  execDockRef.value?.prefill({
    symbol: code,
    side: 'sell',
    volume: payload.shares != null && payload.shares > 0 ? payload.shares : undefined,
  })
}

/* ── 今日链路 + 风控闸门 + 当日盈亏拆分 ─────────────────────────────────── */
const buyLimit = computed(() => {
  const raw = risk.params['risk.max_daily_buys'] ?? risk.params['max_daily_buys']
  return raw == null || raw === '' ? null : String(raw)
})

const usedPct = computed<number | null>(() => {
  if (!account.accountOk || !account.equity || account.equity <= 0 || account.cash == null) return null
  return Math.max(0, Math.min(100, ((account.equity - account.cash) / account.equity) * 100))
})

const blockedSourceCount = computed(() => countBlockedSources(sources.value))
const noTape = computed(
  () =>
    reachability.isOffline.value ||
    !market.ready ||
    market.up == null ||
    market.down == null ||
    (market.up === 0 && market.down === 0),
)
const briefingMissing = computed(
  () => !briefing.value || (!briefing.value.headline && !briefing.value.marketView && briefing.value.news.length === 0),
)

const gaps = computed<DeskGap[]>(() => {
  const list = buildGaps({
    sourcesFailed: sourcesFailed.value,
    sourcesEmpty: sourcesLoaded.value && !sourcesFailed.value && sources.value.length === 0,
    sourcesBlocked: blockedSourceCount.value,
    noTape: noTape.value,
    briefingMissing: briefingMissing.value,
    briefingStale: !!briefing.value?.stale,
    anyDegraded: allTickets.value.some((t) => t.degraded),
    paperDays: account.paperDays,
    killActive: risk.ready && risk.killActive,
    live: isLive(),
  })
  if (risk.ready && risk.mode === 'L0') {
    list.push({ id: 'l0', level: 'warn', text: '自动驾驶在 L0：只看不下单', panel: 'risk-chain' })
  }
  return list
})

const gapBlockers = computed(() => gaps.value.filter((g) => g.level === 'block').map((g) => g.text))
const gapWarnings = computed(() => gaps.value.filter((g) => g.level !== 'block').map((g) => g.text))
const verdict = computed(() =>
  gapBlockers.value.length > 0
    ? { tone: 'block' as const, label: `阻断 ${gapBlockers.value.length}` }
    : { tone: 'ok' as const, label: '可以交易' },
)

const MODE_TEXT: Record<string, string> = { L0: '只观察', L1: '人工确认', L2: '条件巡航', L3: '自动实盘' }
const afterClose = computed(() => {
  const parts = shanghaiParts(nowTick.value)
  return parts ? parts.hour * 60 + parts.minute >= 15 * 60 + 30 : false
})

const spineNodes = computed<ChainNode[]>(() => {
  const total = sources.value.filter((row) => row.enabled).length
  const blocked = blockedSourceCount.value
  const data: ChainNode = sourcesFailed.value || reachability.isOffline.value
    ? { id: 'data', en: 'Data', cn: '数据', metric: '—', note: '数据源服务没有应答', status: 'block' }
    : !sourcesLoaded.value
      ? { id: 'data', en: 'Data', cn: '数据', metric: '—', note: '正在读取数据源', status: 'idle' }
      : {
          id: 'data',
          en: 'Data',
          cn: '数据',
          metric: String(Math.max(0, total - blocked)),
          unit: `/ ${total} 源`,
          note: noTape.value
            ? '快照未入库'
            : blocked > 0
              ? `${blocked} 源离线`
              : total === 0
                ? '未登记数据源'
                : '全部在线',
          status: noTape.value ? 'block' : blocked > 0 || total === 0 ? 'warn' : 'ok',
        }

  const b = briefing.value
  const brain: ChainNode =
    briefingMissing.value || !b
      ? { id: 'brain', en: 'Brain', cn: '研判', metric: '未生成', note: '08:30 定时生成', status: 'idle' }
      : b.degraded
        ? { id: 'brain', en: 'Brain', cn: '研判', metric: '降级', note: '走规则分', status: 'warn' }
        : b.stale
          ? { id: 'brain', en: 'Brain', cn: '研判', metric: '过期', note: '不是今天的', status: 'warn' }
          : {
              id: 'brain',
              en: 'Brain',
              cn: '研判',
              metric: '就绪',
              note: b.createdAt ? `晨报 ${clock(b.createdAt)} 生成` : '晨报已生成',
              status: 'ok',
            }

  const signal: ChainNode = !signalStore.ready || reachability.isOffline.value
    ? { id: 'signal', en: 'Signal', cn: '信号', metric: '—', note: '信号待同步', status: 'idle' }
    : {
        id: 'signal',
        en: 'Signal',
        cn: '信号',
        metric: String(pendingTickets.value.length),
        unit: '待执行',
        note: `漏选 ${candidatesReady.value ? missed.value.length : '—'}`,
        status: allTickets.value.some((t) => t.degraded) ? 'warn' : 'ok',
      }

  const riskNode: ChainNode = !risk.ready || reachability.isOffline.value
    ? { id: 'risk', en: 'Risk', cn: '风控', metric: '—', note: '风控状态未核对', status: 'idle' }
    : risk.killActive
      ? { id: 'risk', en: 'Risk', cn: '风控', metric: '急停', note: 'Kill 已触发', status: 'block' }
      : {
          id: 'risk',
          en: 'Risk',
          cn: '风控',
          metric: riskReport.value?.rejected != null ? String(riskReport.value.rejected) : '—',
          unit: '次拦截',
          note: `买入 ${risk.buysToday ?? '—'} / ${buyLimit.value ?? '—'} 次`,
          status: 'ok',
        }

  const exec: ChainNode = !risk.ready || reachability.isOffline.value
    ? { id: 'exec', en: 'Exec', cn: '执行', metric: '—', note: '执行模式未核对', status: 'idle' }
    : {
        id: 'exec',
        en: 'Exec',
        cn: '执行',
        metric: risk.mode || '—',
        unit: MODE_TEXT[risk.mode] ?? '',
        note: account.accountOk ? `持仓 ${account.positions.length} · 成交 ${trade.fills.length}` : '账户待核对',
        status: risk.mode === 'L0' ? 'warn' : account.accountOk ? 'ok' : 'idle',
      }

  const review: ChainNode = {
    id: 'review',
    en: 'Review',
    cn: '复盘',
    metric: '—',
    note: afterClose.value ? '已收盘' : '15:30 后定稿',
    status: afterClose.value ? 'ok' : 'idle',
  }
  return [data, brain, signal, riskNode, exec, review]
})

const asOfText = computed(() => (lastLoadedAt.value ? clock(lastLoadedAt.value) : ''))

function onSpineSelect(id: string) {
  if (id === 'data') emit('navigate', 'pipeline')
  else if (id === 'brain') {
    if (briefing.value?.degraded) window.dispatchEvent(new CustomEvent('nt:open-config'))
    else emit('navigate', 'intel')
  } else if (id === 'signal') {
    scannerTab.value = 'signals'
    pickDeckTab('pending')
  } else if (id === 'risk' || id === 'exec') emit('navigate', 'autopilot')
  else if (id === 'review') emit('navigate', 'review')
}

const heroPnl = computed(() => (account.accountOk ? (account.dayPnl ?? account.unrealized) : null))
const heroLabel = computed(() => (account.dayPnl != null ? '今日盈亏' : '浮动盈亏'))

const daySplit = ref<DayPnl | null>(null)
const daySplitBook = ref('')
let daySplitSeq = 0

async function loadDaySplit(forceRetry = false): Promise<void> {
  const book = activeBook.value
  const my = ++daySplitSeq
  const res = await withOfflineSettlement(() => getDayPnl(book), {
    timeoutMs: 3000,
    fastFailIfOffline: !forceRetry,
  })
  if (disposed || my !== daySplitSeq) return
  if (res.ok) {
    daySplit.value = res.data
    daySplitBook.value = book
  } else {
    daySplit.value = null
  }
}

const daySplitOk = computed(() => account.accountOk && daySplit.value != null && daySplitBook.value === activeBook.value)
const todayQtyOf = computed(() => {
  const m = new Map<string, number>()
  if (!daySplitOk.value) return m
  for (const p of daySplit.value!.positions) if (p.todayQty) m.set(p.symbol, p.todayQty)
  return m
})

watch(
  () => trade.fills.length,
  (n, o) => {
    if (n !== o) void loadDaySplit(false)
  },
)

const riskGates = computed<RiskGateLamp[]>(() => {
  const t = selected.value
  const capMax = market.positionScale != null ? Math.round(market.positionScale * 100) : null
  const capStatus: RiskGateLamp['status'] =
    capMax == null || usedPct.value == null ? 'unknown' : usedPct.value <= capMax ? 'ok' : 'warn'
  const capDetail =
    capMax == null
      ? '情绪快照未返回仓位系数，按保守口径核对'
      : `当前情绪建议上限 ${capMax}%，账户已用 ${usedPct.value != null ? `${usedPct.value.toFixed(1)}%` : '—'}`

  const singleStatus: RiskGateLamp['status'] = !t
    ? 'unknown'
    : t.risk.rule
      ? 'warn'
      : t.risk.requestedPct != null && t.risk.allowedPct != null
        ? t.risk.requestedPct <= t.risk.allowedPct
          ? 'ok'
          : 'warn'
        : 'unknown'
  const singleDetail = !t ? '选择标的查看单股仓位上限' : t.risk.note || '以风控两段试算实检为准'

  const maxBuys = Number(buyLimit.value)
  const buysOk =
    risk.buysToday != null && Number.isFinite(maxBuys) && maxBuys > 0 ? risk.buysToday < maxBuys : null
  const buyStatus: RiskGateLamp['status'] = buysOk == null ? 'unknown' : buysOk ? 'ok' : 'block'
  const buyDetail = `今日已买 ${risk.buysToday ?? '—'} 次 / 上限 ${buyLimit.value ?? '—'} 次`

  const killStatus: RiskGateLamp['status'] = !risk.ready ? 'unknown' : risk.killActive ? 'block' : 'ok'
  const killDetail = !risk.ready
    ? '风控状态未核对，提交保持 Fail-Closed'
    : risk.killActive
      ? `Kill Switch 已触发：${risk.killReason || '人工或规则熔断'}`
      : `模式 ${risk.mode || '—'} · 熔断器待命中`

  const isLiveBook = activeBook.value === 'LIVE'
  const channelStatus: RiskGateLamp['status'] = isLiveBook
    ? admission.liveEnabled && admission.brokerConnected
      ? 'ok'
      : 'block'
    : 'warn'
  const channelDetail = isLiveBook
    ? admission.liveEnabled && admission.brokerConnected
      ? 'LIVE 实盘准入与实盘通道均已放行'
      : 'LIVE 实盘需满 20 日模拟准入且实盘通道在线'
    : `SIM 模拟撮合畅通（实盘准入累计 ${account.paperDays ?? '—'}/20 日）`

  return [
    { id: 'cap', name: '情绪仓位', status: capStatus, detail: capDetail, panel: 'market-board' },
    { id: 'single', name: '单股上限', status: singleStatus, detail: singleDetail, panel: 'risk-chain' },
    { id: 'buys', name: '日内买次', status: buyStatus, detail: buyDetail, panel: 'risk-chain' },
    { id: 'kill', name: '熔断状态', status: killStatus, detail: killDetail, panel: 'risk-chain' },
    { id: 'channel', name: '通道准入', status: channelStatus, detail: channelDetail, panel: 'trade' },
  ]
})

/* ── 撤单与转 L2 条件单 ────────────────────────────────────────────────── */
async function cancelOneOrder(orderId: string) {
  if (auth.isViewer() || cancelBusyId.value) return
  cancelBusyId.value = orderId
  try {
    await cancelOrder(orderId)
    void toast.success('撤单请求已发送', orderId)
    void trade.refresh(activeBook.value)
  } catch (err) {
    void toast.error('撤单失败', messageOf(err))
  } finally {
    cancelBusyId.value = ''
  }
}

async function sendToAutopilot() {
  const t = selected.value
  if (!t || auth.isViewer()) return
  const numericId = Number(t.id)
  if (!Number.isInteger(numericId) || numericId <= 0) {
    void toast.warn('无法创建条件单', '当前信号缺少数值信号编号')
    return
  }
  planBusy.value = true
  try {
    await createPlan(numericId, activeBook.value)
    void toast.success('已加入自动巡航队列', `${t.symbol} 条件单已创建，可前往「自动交易与风控」授权`)
  } catch (err) {
    void toast.error('创建条件单失败', messageOf(err))
  } finally {
    planBusy.value = false
  }
}

/* ── 全量离线守卫加载（零无限骨架屏） ──────────────────────────────────── */
async function loadAll(forceRetry = false) {
  loading.value = true
  const book = activeBook.value
  const today = formatDate(serverNow())

  // 先做 <1.2s 快速探活；离线时立即收敛全部面板，避免 N 路请求各自挂起等待
  const online = await reachability.probe(forceRetry)
  if (disposed) return
  if (!online) {
    sourcesFailed.value = true
    sourcesLoaded.value = true
    candidatesReady.value = false
    alertsReady.value = false
    auctionOffline.value = true
    sectorRolesOffline.value = true
    microstructureOffline.value = true
    loading.value = false
    return
  }

  const settleOpts = { timeoutMs: 3500, fastFailIfOffline: !forceRetry }

  const [
    _sig,
    _acc,
    _mkt,
    _rsk,
    _adm,
    _trd,
    riskRepRes,
    briefRes,
    srcRes,
    cfgRes,
    candRes,
    alertRes,
  ] = await Promise.all([
    withOfflineSettlement(() => signalStore.refresh(), settleOpts),
    withOfflineSettlement(() => account.refresh(), settleOpts),
    withOfflineSettlement(() => market.refresh(), settleOpts),
    withOfflineSettlement(() => risk.refresh(), settleOpts),
    withOfflineSettlement(() => admission.refresh(), settleOpts),
    withOfflineSettlement(() => trade.refresh(book), settleOpts),
    withOfflineSettlement(() => getRiskReport(), settleOpts),
    withOfflineSettlement(() => getBriefing(''), settleOpts),
    withOfflineSettlement(() => listSources(), settleOpts),
    withOfflineSettlement(() => getConfigValues(), settleOpts),
    withOfflineSettlement(() => listCandidates({ limit: 200 }), settleOpts),
    withOfflineSettlement(() => getIntradayAlerts(today), settleOpts),
  ])

  if (disposed) return

  if (riskRepRes.ok) riskReport.value = riskRepRes.data
  if (briefRes.ok) briefing.value = briefRes.data
  if (srcRes.ok) {
    sources.value = srcRes.data
    sourcesFailed.value = false
  } else {
    sourcesFailed.value = true
  }
  sourcesLoaded.value = true

  if (cfgRes.ok) {
    const parsed = Number(cfgRes.data['risk.max_single_pct'])
    maxSinglePct.value = Number.isFinite(parsed) && parsed > 0 ? parsed : null
  }
  if (candRes.ok) {
    candidates.value = candRes.data
    candidatesReady.value = true
  } else {
    candidatesReady.value = false
  }
  if (alertRes.ok) {
    alerts.value = alertRes.data
    alertsReady.value = true
  } else {
    alertsReady.value = false
  }

  void loadDaySplit(forceRetry)
  if (forceRetry) void chartWsRef.value?.refresh()
  if (scannerTab.value === 'auction') void loadAuctionBoard(forceRetry)
  if (scannerTab.value === 'sectors') void loadSectorRoles(forceRetry)
  if (activeSymbol.value) void loadMicrostructureFor(activeSymbol.value, forceRetry)

  lastLoadedAt.value = serverNow()
  loading.value = false
}

function onRefreshScanner(tab: ScannerTab) {
  if (tab === 'signals') void loadAll(true)
  else if (tab === 'auction') void loadAuctionBoard(true)
  else void loadSectorRoles(true)
}

/* ── 全局快捷键与盘口事件监听 ──────────────────────────────────────────── */
function onCockpitOrder(ev: Event) {
  const side = (ev as CustomEvent<{ side?: 'buy' | 'sell' }>).detail?.side
  if (side === 'buy' || side === 'sell') {
    manualMode.value = true
    selectedId.value = ''
    manualSide.value = side
    rightTab.value = 'exec'
    execDockRef.value?.prefill({ side })
  }
}

function onQuickPrice(ev: Event) {
  const detail = (ev as CustomEvent<{ symbol?: string; price?: number; side?: 'buy' | 'sell' }>).detail
  if (!detail) return
  manualMode.value = true
  selectedId.value = ''
  if (detail.side === 'buy' || detail.side === 'sell') manualSide.value = detail.side
  if (detail.symbol) {
    const code = normalizeCode(detail.symbol)
    if (code) {
      manualCodeInput.value = code
      manualSymbol.value = code
    }
  }
  rightTab.value = 'exec'
  execDockRef.value?.prefill({
    symbol: detail.symbol ? normalizeCode(detail.symbol) || detail.symbol : undefined,
    side: detail.side,
    price: detail.price ?? undefined,
    volume: detail.symbol ? minBuyLot(detail.symbol) : undefined,
  })
}

onMounted(() => {
  // 集合竞价时段自动聚焦竞价博弈页签
  if (sessionOf(serverNow()) === 'auction') {
    scannerTab.value = 'auction'
  }
  void loadAll(false)
  window.addEventListener('nt:cockpit-order', onCockpitOrder)
  window.addEventListener('nt:quick-price', onQuickPrice)
  refreshTimer = setInterval(() => {
    if (!document.hidden) void loadAll(false)
  }, 30_000)
  clockTimer = setInterval(() => {
    if (!document.hidden) nowTick.value = serverNow()
  }, 1000)
})

onBeforeUnmount(() => {
  disposed = true
  window.removeEventListener('nt:cockpit-order', onCockpitOrder)
  window.removeEventListener('nt:quick-price', onQuickPrice)
  if (refreshTimer) clearInterval(refreshTimer)
  if (clockTimer) clearInterval(clockTimer)
})
</script>

<template>
  <div class="deck-terminal">
    <!-- 顶部 44–48px 单行机构遥测条 -->
    <DeckTelemetryStrip
      v-model:override="sessionOverride"
      :now-ms="nowTick"
      :as-of="asOfText"
      :book="activeBook"
      :account-ok="account.accountOk"
      :hero-label="heroLabel"
      :hero-pnl="heroPnl"
      :realized="account.realized"
      :unrealized="account.unrealized"
      :equity="account.equity"
      :cash="account.cash"
      :day-split-ok="daySplitOk"
      :day-split="daySplit"
      :spine-nodes="spineNodes"
      :verdict="verdict"
      :gap-warnings="gapWarnings"
      :gap-blockers="gapBlockers"
      :phase="market.phase"
      :position-scale="market.positionScale"
      :up="market.up"
      :down="market.down"
      :broken-rate="market.brokenRate"
      :market-ready="market.ready"
      :market-stale="market.sentimentStale"
      :briefing="briefing"
      :offline="reachability.isOffline.value"
      :offline-reason="reachability.reason.value"
      :loading="loading"
      @focus-session="onFocusSession"
      @select-node="onSpineSelect"
      @open-intel="emit('navigate', 'intel')"
      @refresh="loadAll(true)"
    />

    <!-- 首屏三栏专业交易网格 -->
    <div class="deck-grid">
      <!-- 左栏：实时可执行扫描器（信号队列 / 竞价博弈 / 主线与位阶） -->
      <div class="deck-col deck-col--left">
        <DeckScannerColumn
          v-model:active-tab="scannerTab"
          :deck-tab="deckTab"
          :radar-filter="radarFilter"
          :signal-ready="signalStore.ready"
          :candidates-ready="candidatesReady"
          :pending-count="pendingTickets.length"
          :executed-count="executedTickets.length"
          :tab-tickets="tabTickets"
          :missed="missed"
          :selected-id="selected?.id ?? ''"
          :active-symbol="activeSymbol"
          :now-tick="nowTick"
          :auction-report="auctionReport"
          :auction-loading="auctionLoading"
          :auction-offline="reachability.isOffline.value || auctionOffline"
          :auction-error="auctionError"
          :sector-roles="sectorRoles"
          :sector-roles-loading="sectorRolesLoading"
          :sector-roles-offline="reachability.isOffline.value || sectorRolesOffline"
          :sector-roles-error="sectorRolesError"
          :fallback-sectors="market.sectors"
          :offline="reachability.isOffline.value"
          :loading="loading"
          @pick-deck-tab="pickDeckTab"
          @set-filter="(f) => (radarFilter = f)"
          @select-ticket="selectTicket"
          @select-symbol="selectSymbol"
          @refresh-scanner="onRefreshScanner"
        />
      </div>

      <!-- 中栏主战区：上 58% 嵌入式 NtKline 主图 + 下 42% 运营诊断抽屉 -->
      <div class="deck-col deck-col--center">
        <div class="center-chart">
          <DeckChartWorkspace
            ref="chartWsRef"
            :symbol="activeSymbol"
            :quote="manualQuote"
            :ticket="selected"
            :position="activePosition"
            :microstructure="microstructure"
            :microstructure-offline="microstructureOffline"
            :offline="reachability.isOffline.value"
            @open-f10="(s) => f10.openFor(s, 'quote')"
            @open-ai="emit('open-ai')"
            @open-full-chart="(s) => emit('open-panel', 'market', { symbol: s })"
          />
        </div>

        <div class="center-ops">
          <DeckOpsDrawer
            v-model:active-tab="opsTab"
            :book="activeBook"
            :active-symbol="activeSymbol"
            :account-ok="account.accountOk"
            :positions-ok="account.positionsOk"
            :trade-ready="trade.ready && trade.book === activeBook"
            :signal-ready="signalStore.ready"
            :candidates-ready="candidatesReady"
            :realized="account.realized"
            :unrealized="account.unrealized"
            :cash="account.cash"
            :holding-rows="holdingRows"
            :today-qty-of="todayQtyOf"
            :orders="trade.orders"
            :fills="trade.fills"
            :signals-total="closeoutSignalCounts.total"
            :signals-executed="closeoutSignalCounts.executed"
            :signals-expired="closeoutSignalCounts.expired"
            :missed-count="missed.length"
            :is-viewer="auth.isViewer()"
            :cancel-busy-id="cancelBusyId"
            :microstructure="microstructure"
            :microstructure-offline="microstructureOffline"
            :alerts="alerts"
            :alerts-ready="alertsReady"
            :offline="reachability.isOffline.value"
            @pick-holding="pickHolding"
            @prefill-sell="onPrefillSell"
            @cancel-order="cancelOneOrder"
            @open-f10="(s) => f10.openFor(s, 'quote')"
            @open-review="emit('navigate', 'review')"
            @open-trade="emit('open-panel', 'trade')"
          />
        </div>
      </div>

      <!-- 右栏：统一机构执行与证据工作舱（下单执行 | 归因排雷 | 红蓝对抗 | HITL(N · 倒计时) 首屏零裁剪） -->
      <div class="deck-col deck-col--right nt-terminal-card">
        <header class="nt-card-head right-head">
          <div class="right-tabs" role="tablist" aria-label="右栏执行与证据切换">
            <button
              type="button"
              role="tab"
              class="right-tab"
              :class="{ 'is-active': rightTab === 'exec' }"
              :aria-selected="rightTab === 'exec'"
              @click="rightTab = 'exec'"
            >
              下单执行
            </button>
            <button
              type="button"
              role="tab"
              class="right-tab"
              :class="{ 'is-active': rightTab === 'attribution' }"
              :aria-selected="rightTab === 'attribution'"
              @click="rightTab = 'attribution'"
            >
              归因排雷
            </button>
            <button
              type="button"
              role="tab"
              class="right-tab"
              :class="{ 'is-active': rightTab === 'debate' }"
              :aria-selected="rightTab === 'debate'"
              @click="rightTab = 'debate'"
            >
              红蓝对抗
            </button>
            <button
              type="button"
              role="tab"
              class="right-tab right-tab--hitl"
              :class="{
                'is-active': rightTab === 'hitl',
                'has-pending': hitlStatus.count > 0,
              }"
              :aria-selected="rightTab === 'hitl'"
              :title="hitlStatus.count > 0 ? `有 ${hitlStatus.count} 笔 L2 异常闸门挂起待裁决` : 'HITL 裁决队列'"
              @click="rightTab = 'hitl'"
            >
              <span>HITL</span>
              <span v-if="hitlStatus.count > 0" class="right-hitl-cnt mono">({{ hitlStatus.count }})</span>
              <span
                v-if="hitlStatus.count > 0 && hitlStatus.remainingSec != null"
                class="right-hitl-ttl mono"
                :class="`is-${hitlStatus.expired ? 'danger' : hitlStatus.tone}`"
              >
                {{ hitlStatus.expired ? '超时' : formatHitlBadgeTime(hitlStatus.remainingSec) }}
              </span>
            </button>
          </div>
        </header>

        <div class="right-scroll">
          <DeckExecutionDock
            v-show="rightTab === 'exec'"
            ref="execDockRef"
            :selected="selected"
            :selected-position="selectedPosition"
            :book="activeBook"
            :manual-code-input="manualCodeInput"
            :manual-symbol="manualSymbol"
            :manual-side="manualSide"
            :manual-quote="manualQuote"
            :manual-quote-busy="manualQuoteBusy"
            :active-orders="trade.orders"
            :risk-gates="riskGates"
            :now-tick="nowTick"
            :plan-busy="planBusy"
            @update:manual-code-input="(v) => (manualCodeInput = v)"
            @update:manual-side="(s) => (manualSide = s)"
            @lookup="loadQuoteFor(undefined, true)"
            @cancel-order="cancelOneOrder"
            @open-panel="(p, params) => emit('open-panel', p, params)"
            @open-ai="emit('open-ai')"
            @plan-request="sendToAutopilot"
            @quote-loaded="(q) => { if (q) manualQuote = q }"
          />

          <DeckEvidenceDock
            v-show="rightTab !== 'exec'"
            :active-tab="evidenceTab"
            hide-header
            :ticket="selected"
            :symbol="activeSymbol"
            :quote="manualQuote"
            :now-ms="nowTick"
            @update:active-tab="(tab) => (rightTab = tab)"
            @hitl-status="onHitlStatus"
            @open-ai="emit('open-ai')"
            @hitl-decided="() => void trade.refresh(activeBook)"
          />
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.deck-terminal {
  container-type: inline-size;
  display: flex;
  flex-direction: column;
  gap: 8px;
  min-width: 0;
  width: 100%;
  height: calc(100dvh - var(--nt-topbar-h, 44px) - 32px - var(--nt-footer-h, 26px) - 16px);
  min-height: 580px;
}

/* 首屏三栏专业交易网格（flex 自适应填满 1440×900 视口，零外层溢出） */
.deck-grid {
  flex: 1 1 auto;
  height: 100%;
  min-height: 0;
  display: grid;
  grid-template-columns: minmax(276px, 1.02fr) minmax(430px, 1.73fr) minmax(336px, 1.15fr);
  gap: 8px;
  align-items: stretch;
  min-width: 0;
}

.deck-col {
  min-width: 0;
  min-height: 0;
  display: flex;
  flex-direction: column;
}

.deck-col--center {
  gap: 8px;
}

.center-chart {
  flex: 58 1 0;
  min-height: 300px;
  display: flex;
  flex-direction: column;
}

.center-ops {
  flex: 42 1 0;
  min-height: 220px;
  display: flex;
  flex-direction: column;
}

.deck-col--right {
  background: var(--nt-bg-1);
}

.right-head {
  padding: 0 6px;
}

.right-tabs {
  display: flex;
  align-items: stretch;
  gap: 2px;
  width: 100%;
  height: 100%;
  min-width: 0;
  overflow-x: auto;
  scrollbar-width: none;
}

.right-tabs::-webkit-scrollbar {
  display: none;
}

.right-tab {
  position: relative;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 3px;
  padding: 0 7px;
  border: 0;
  background: transparent;
  color: var(--nt-text-3);
  font: inherit;
  font-size: var(--nt-fs-caption);
  font-weight: 500;
  white-space: nowrap;
  flex-shrink: 0;
  cursor: pointer;
  transition: color var(--nt-dur-1) var(--nt-ease);
}

.right-tab:hover {
  color: var(--nt-text-1);
}

.right-tab.is-active {
  color: var(--nt-text-0);
  font-weight: 600;
}

.right-tab.is-active::after {
  content: '';
  position: absolute;
  left: 5px;
  right: 5px;
  bottom: 0;
  height: 2px;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-accent);
}

.right-tab:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: -2px;
  border-radius: var(--nt-radius-s);
}

.right-tab--hitl {
  margin-left: auto;
}

.right-tab--hitl.has-pending {
  color: var(--nt-text-1);
}

.right-hitl-cnt {
  color: var(--nt-danger);
  font-size: var(--nt-fs-micro);
  font-weight: 700;
}

.right-hitl-ttl {
  padding: 1px 5px;
  border-radius: var(--nt-radius-pill);
  font-size: var(--nt-fs-micro);
  font-weight: 700;
  line-height: 1.2;
}

.right-hitl-ttl.is-accent {
  background: var(--nt-accent-soft);
  color: var(--nt-accent);
}

.right-hitl-ttl.is-warn {
  background: var(--nt-warn-soft);
  color: var(--nt-warn);
}

.right-hitl-ttl.is-danger {
  background: var(--nt-danger-soft);
  color: var(--nt-danger);
}

.right-scroll {
  flex: 1 1 auto;
  min-height: 0;
  overflow-y: auto;
  overflow-x: hidden;
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

@container (max-width: 1120px) {
  .deck-terminal {
    height: auto;
    min-height: 0;
  }

  .deck-grid {
    grid-template-columns: minmax(276px, 1fr) minmax(0, 1.6fr);
    height: auto;
    min-height: 0;
  }

  .deck-col--left {
    max-height: 520px;
  }

  .center-chart {
    min-height: 380px;
  }

  .center-ops {
    min-height: 280px;
  }

  .deck-col--right {
    grid-column: 1 / -1;
  }

  .right-scroll {
    overflow: visible;
  }
}

@container (max-width: 760px) {
  .deck-grid {
    grid-template-columns: minmax(0, 1fr);
  }
}
</style>
