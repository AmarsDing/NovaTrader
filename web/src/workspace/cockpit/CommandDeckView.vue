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
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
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
import {
  getIntradayAlerts,
  getLadder,
  getLimitPremium,
  getQuote,
  type IntradayAlert,
  type LadderSummary,
  type PremiumSummary,
  type QuoteView,
} from '@/api/market'
import { getRiskReport, previewOrder, type PreviewReply, type RiskReport } from '@/api/risk'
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
import { clock, messageOf, num } from '@/utils/format'
import { useBackendReachability, withOfflineSettlement } from '@/utils/offline-guard'
import { serverNow } from '@/utils/server-clock'
import { normalizeCode } from '@/utils/symbol'
import { formatDate, shanghaiParts } from '@/utils/time'
import {
  buildGaps,
  buildMissed,
  buildTickets,
  countBlockedSources,
  matchesRadarFilter,
  resolveAutoSession,
  type DeskGap,
  type DeskTicket,
  type LiveQuoteHint,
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
import DeckScannerColumn, { type ScannerTab, type StageBuyPayload } from '@/workspace/cockpit/deck/DeckScannerColumn.vue'
import type { DeckFocusSession } from '@/workspace/cockpit/deck/DeckSessionFocusBar.vue'
import DeckTelemetryStrip from '@/workspace/cockpit/deck/DeckTelemetryStrip.vue'
import { isLive, onPush, subscribe, type WsPushMessage } from '@/ws/hub'

const COMMAND_DECK_PANEL_ID = 'command-deck'

const props = withDefaults(
  defineProps<{
    /** 工作台模式（用于链路节点等模式感知路由，缺省 cockpit） */
    workspaceMode?: 'cockpit' | 'dock'
  }>(),
  {
    workspaceMode: 'cockpit',
  },
)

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

const execDockRef = ref<
  | (InstanceType<typeof DeckExecutionDock> & {
      triggerManualTrial?: () => Promise<void> | void
    })
  | null
>(null)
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

/**
 * 统一四时段焦点编排（mount、时段胶囊点选与「自动」重置共用同一路径）。
 */
function applySessionFocus(session: DeckFocusSession) {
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
const ladder = ref<LadderSummary | null>(null)
const premium = ref<PremiumSummary | null>(null)
const sources = ref<DataSource[]>([])
const sourcesFailed = ref(false)
const sourcesLoaded = ref(false)
const candidates = ref<Candidate[]>([])
const candidatesReady = ref(false)
const alerts = ref<IntradayAlert[]>([])
const alertsReady = ref(false)

/** 扫描器信号队列标的实时行情映射（WS 推送 + 有界批拉共同维护）。 */
const liveQuotes = ref<Record<string, LiveQuoteHint & { at: number }>>({})
/** 由 nt:prefill-order-trial 预填的参考三价与只读试算结果（绝不自动下单）。 */
const trialPlan = ref<{ symbol: string; entry: number | null; stop: number | null; take: number | null } | null>(null)
const trialDryPreview = ref<PreviewReply | null>(null)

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
/** 价格由持仓卖出、AI 行动卡、图表拖线等明确给出的标的：现价回来后不许改写。 */
const explicitPriceSymbol = ref('')
/** 等着用现价填下单票的标的；填过一次即清，定时刷新不再碰用户已改的价和量。 */
let ticketFillFor = ''

function clearExplicit() {
  explicitVolumeSymbol.value = ''
  explicitPriceSymbol.value = ''
}
const manualQuote = ref<QuoteView | null>(null)
const manualQuoteBusy = ref(false)
const lookupError = ref('')
const cancelBusyId = ref('')
const planBusy = ref(false)

let manualQuoteSeq = 0
let microSeq = 0
let queuedQuoteSeq = 0
let disposed = false
let refreshTimer: ReturnType<typeof setInterval> | null = null
let clockTimer: ReturnType<typeof setInterval> | null = null
let unsubMarketWs: (() => void) | null = null
let unsubSignalWs: (() => void) | null = null
let unsubWsPush: (() => void) | null = null

/* ── 信号、持仓与选中标的联动 ──────────────────────────────────────────── */
const allTickets = computed<DeskTicket[]>(() => {
  const built = buildTickets(signalStore.ready ? signalStore.items : [], maxSinglePct.value)
  return [...built.pending, ...built.executed]
})

const pendingTickets = computed(() => allTickets.value.filter((t) => t.lane === 'pending'))
const executedTickets = computed(() => allTickets.value.filter((t) => t.lane === 'executed'))
const missed = computed<MissTicket[]>(() => buildMissed(candidates.value))
const tabTickets = computed(() =>
  (deckTab.value === 'executed' ? executedTickets.value : pendingTickets.value).filter((t) => matchesRadarFilter(t, radarFilter.value)),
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

function recordLiveQuote(symbol: string, last: number | null, pctChg?: number | null) {
  const key = normalizeCode(symbol) || symbol.trim().toUpperCase()
  if (!key || last == null || !Number.isFinite(last) || last <= 0) return
  liveQuotes.value = {
    ...liveQuotes.value,
    [key.toUpperCase()]: { last, pctChg: pctChg ?? null, at: serverNow() },
  }
}

function editLookup(value: string) {
  manualCodeInput.value = value
  lookupError.value = ''
  if (normalizeCode(value) === manualSymbol.value && manualSymbol.value) return
  // 编辑期间撤销旧草稿与未完成请求，待快查确认后再向图表、订阅和全局选股广播。
  ++manualQuoteSeq
  ++microSeq
  manualQuoteBusy.value = false
  manualMode.value = true
  manualSymbol.value = ''
  manualQuote.value = null
  microstructure.value = null
  ticketFillFor = ''
  clearExplicit()
}

async function loadQuoteFor(rawCode?: string, enterManual = true, broadcast = true, fillTicket = true) {
  const code = normalizeCode(rawCode ?? manualCodeInput.value)
  const lookup = rawCode === undefined
  if (!/^\d{6}\.(SH|SZ|BJ)$/.test(code)) {
    if (lookup) lookupError.value = '请输入有效的六位证券代码，如 600519 或 000001.SZ'
    return
  }
  lookupError.value = ''
  if (fillTicket) ticketFillFor = code.toUpperCase()
  if (enterManual) {
    manualMode.value = true
    if (explicitVolumeSymbol.value && explicitVolumeSymbol.value !== code.toUpperCase()) {
      explicitVolumeSymbol.value = ''
    }
    if (explicitPriceSymbol.value && explicitPriceSymbol.value !== code.toUpperCase()) {
      explicitPriceSymbol.value = ''
    }
  }
  const seq = ++manualQuoteSeq
  manualCodeInput.value = code
  if (!lookup) manualSymbol.value = code
  if (!lookup && broadcast && symbolStore.code !== code) {
    symbolStore.setSymbol(code, COMMAND_DECK_PANEL_ID, undefined, false)
  }
  manualQuoteBusy.value = true
  const res = await withOfflineSettlement(() => getQuote(code), { timeoutMs: 3000 })
  if (disposed || seq !== manualQuoteSeq) return
  manualQuoteBusy.value = false
  if (lookup) {
    if (!res.ok || !res.data.found || res.data.symbol.toUpperCase() !== code) {
      editLookup('')
      manualCodeInput.value = code
      lookupError.value = res.ok ? `未查到 ${code} 的行情，请核对代码` : '行情查询失败，请重试'
      return
    }
    manualSymbol.value = code
  }
  if (res.ok) {
    manualQuote.value = res.data
    if (res.data.found && res.data.last > 0) {
      recordLiveQuote(code, res.data.last, res.data.prevClose > 0 ? res.data.pctChg : null)
    }
    if (ticketFillFor === code.toUpperCase() && !selected.value && res.data.found && res.data.last > 0) {
      ticketFillFor = ''
      const keepExistingVolume =
        manualSide.value === 'sell' || explicitVolumeSymbol.value === code.toUpperCase()
      const keepExistingPrice = explicitPriceSymbol.value === code.toUpperCase()
      if (!keepExistingPrice || !keepExistingVolume) {
        execDockRef.value?.prefill({
          symbol: code,
          side: manualSide.value,
          ...(keepExistingPrice ? {} : { price: res.data.last }),
          ...(keepExistingVolume ? {} : { volume: minBuyLot(code) }),
        })
      }
    }
  } else {
    manualQuote.value = null
  }
}

/** 批量补齐扫描器队列标的实时现价（有界并发 6 路 + 15s 缓存，严格走 withOfflineSettlement）。 */
async function loadQueuedQuotes(forceRetry = false) {
  if (reachability.isOffline.value && !forceRetry) return
  const now = serverNow()
  const unique: string[] = []
  const seen = new Set<string>()
  for (const t of [...pendingTickets.value, ...executedTickets.value.slice(0, 8)]) {
    const code = normalizeCode(t.symbol) || t.symbol.trim().toUpperCase()
    if (!code || seen.has(code)) continue
    seen.add(code)
    const cached = liveQuotes.value[code]
    if (!forceRetry && cached && now - cached.at < 15_000) continue
    unique.push(code)
    if (unique.length >= 24) break
  }
  if (!unique.length) return
  const seq = ++queuedQuoteSeq
  const CHUNK = 6
  for (let i = 0; i < unique.length; i += CHUNK) {
    if (disposed || seq !== queuedQuoteSeq) return
    const slice = unique.slice(i, i + CHUNK)
    const results = await Promise.all(
      slice.map((sym) =>
        withOfflineSettlement(() => getQuote(sym), {
          timeoutMs: 2500,
          fastFailIfOffline: !forceRetry,
        }).then((res) => ({ sym, res })),
      ),
    )
    if (disposed || seq !== queuedQuoteSeq) return
    const patch: Record<string, LiveQuoteHint & { at: number }> = {}
    let dirty = false
    for (const { sym, res } of results) {
      if (res.ok && res.data.found && res.data.last > 0) {
        patch[sym.toUpperCase()] = {
          last: res.data.last,
          pctChg: res.data.prevClose > 0 ? res.data.pctChg : null,
          at: serverNow(),
        }
        dirty = true
      }
    }
    if (dirty) {
      liveQuotes.value = { ...liveQuotes.value, ...patch }
    }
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
    if (symbolStore.code !== sym) {
      symbolStore.setSymbol(sym, COMMAND_DECK_PANEL_ID, selected.value?.name || undefined, false)
    }
    // 旧标的的盘口微结构不能挂在新标的名下等回包。
    microstructure.value = null
    if (!manualQuote.value?.found || manualQuote.value.symbol.toUpperCase() !== sym) {
      void loadQuoteFor(sym, false, false)
    }
    void loadMicrostructureFor(sym, false)
  },
  { immediate: true },
)

/**
 * 监听全局 symbolStore.code + switchedAt：
 * - 外部跳转（Lane 2 / CommandPalette / F10 / AI 等）干净切入 manualMode 并同步主图与执行舱，避免卡死在旧信号上；
 * - 本面板自身发出的切换（sourcePanelId === 'command-deck' && !forceSelfRefetch）走回声抑制，不重复自刷。
 */
watch(
  () => [symbolStore.code, symbolStore.switchedAt] as const,
  ([next]) => {
    if (!next) return
    const lastSrc = symbolStore.lastSource?.global
    const isSelf =
      (lastSrc?.sourcePanelId === COMMAND_DECK_PANEL_ID || symbolStore.source === COMMAND_DECK_PANEL_ID) &&
      !lastSrc?.forceSelfRefetch
    if (isSelf) return
    clearExplicit()
    manualMode.value = true
    selectedId.value = ''
    manualSide.value = 'buy'
    void loadQuoteFor(next, true, false)
  },
)

/* ── 窄域 WebSocket 订阅（W1-T2：market 按 [activeSymbol, ...queuedSymbols] 收窄 + signal） ── */
const wsMarketSymbols = computed<string[]>(() => {
  const out: string[] = []
  const seen = new Set<string>()
  const pushSym = (raw: string | undefined) => {
    if (!raw) return
    const code = normalizeCode(raw) || raw.trim().toUpperCase()
    if (!code || seen.has(code)) return
    seen.add(code)
    out.push(code)
  }
  pushSym(activeSymbol.value)
  for (const t of pendingTickets.value) {
    pushSym(t.symbol)
    if (out.length >= 32) break
  }
  for (const t of executedTickets.value.slice(0, 10)) {
    if (out.length >= 32) break
    pushSym(t.symbol)
  }
  return out
})

function syncMarketWsSubscription() {
  if (disposed || typeof subscribe !== 'function') return
  unsubMarketWs?.()
  const symbols = wsMarketSymbols.value
  unsubMarketWs = subscribe('market', symbols.length ? { symbols } : undefined)
}

watch(
  () => wsMarketSymbols.value.join(','),
  () => {
    if (!disposed) syncMarketWsSubscription()
  },
)

function onWsPush(msg: WsPushMessage) {
  if (disposed) return
  if (msg.topic === 'market' && msg.data && typeof msg.data === 'object') {
    const rec = msg.data as Record<string, unknown>
    const rawSym = String(rec.symbol ?? rec.code ?? '')
    const code = normalizeCode(rawSym) || rawSym.trim().toUpperCase()
    const last = num(rec.last ?? rec.price ?? rec.close)
    const pct = num(rec.pctChg ?? rec.pct_chg)
    if (code && last != null && last > 0) {
      recordLiveQuote(code, last, pct)
      if (manualQuote.value && manualQuote.value.symbol.toUpperCase() === code.toUpperCase()) {
        manualQuote.value = {
          ...manualQuote.value,
          last,
          ...(pct != null ? { pctChg: pct } : {}),
          found: true,
        }
      }
    }
  } else if (msg.topic === 'signal') {
    void signalStore.refresh()
  }
}

watch(scannerTab, (tab) => {
  if (tab === 'auction' && !auctionReport.value && !auctionLoading.value) {
    void loadAuctionBoard(false)
  } else if (tab === 'sectors' && !sectorRoles.value && !sectorRolesLoading.value) {
    void loadSectorRoles(false)
  }
})

function selectTicket(id: string) {
  clearExplicit()
  manualMode.value = false
  selectedId.value = id
}

/**
 * 选中任意标的（竞价博弈 / 主线龙头 / 晨报催化 / 漏选等）：
 * 默认将 manualSide 重置为 'buy'，彻底杜绝查看持仓后残留 'sell' 引发的误卖风险。
 */
function selectSymbol(symbol: string, side: 'buy' | 'sell' = 'buy') {
  clearExplicit()
  manualSide.value = side
  void loadQuoteFor(symbol, true)
}

/** 扫描器看多行一键预填买单（严格 autoExecute: false，仅预填执行舱试算）。 */
function onStageBuy(payload: StageBuyPayload) {
  const code = normalizeCode(payload.symbol) || payload.symbol.trim().toUpperCase()
  if (!code) return
  rightTab.value = 'exec'
  if (payload.ticketId) {
    selectTicket(payload.ticketId)
    void nextTick(() => {
      execDockRef.value?.prefill({
        symbol: code,
        side: 'buy',
        ...(payload.price != null && payload.price > 0 ? { price: payload.price } : {}),
        preserveSignal: true,
      })
    })
    return
  }
  clearExplicit()
  if (payload.price != null && payload.price > 0) explicitPriceSymbol.value = code.toUpperCase()
  manualMode.value = true
  selectedId.value = ''
  manualSide.value = 'buy'
  manualCodeInput.value = code
  manualSymbol.value = code
  execDockRef.value?.prefill({
    symbol: code,
    side: 'buy',
    ...(payload.price != null && payload.price > 0 ? { price: payload.price } : {}),
    volume: minBuyLot(code),
  })
  void loadQuoteFor(code, true)
}

function onAskTicket(ticket: DeskTicket) {
  selectTicket(ticket.id)
  emit('open-ai')
}

function pickHolding(symbol: string) {
  clearExplicit()
  manualSide.value = 'sell'
  void loadQuoteFor(symbol, true)
}

function onPrefillSell(payload: { symbol: string; shares: number | null; price?: number | null }) {
  const code = normalizeCode(payload.symbol) || payload.symbol
  explicitVolumeSymbol.value = code.toUpperCase()
  explicitPriceSymbol.value = payload.price != null && payload.price > 0 ? code.toUpperCase() : ''
  manualMode.value = true
  selectedId.value = ''
  manualSide.value = 'sell'
  manualCodeInput.value = code
  manualSymbol.value = code
  rightTab.value = 'exec'
  execDockRef.value?.prefill({
    symbol: code,
    side: 'sell',
    ...(payload.price != null && payload.price > 0 ? { price: payload.price } : {}),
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
  if (lastLoadedAt.value && !risk.ready) {
    list.push({ id: 'risk-unread', level: 'block', text: '风控状态没读到，下单会被拦住', panel: 'risk-chain' })
  }
  if (account.openHalted) {
    list.push({
      id: 'open-halted',
      level: 'block',
      text: `账户已停止开新仓${account.haltReason ? `：${account.haltReason}` : ''}`,
      panel: 'risk-chain',
    })
  }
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
    : { tone: 'ok' as const, label: !lastLoadedAt.value ? '待核验' : gapWarnings.value.length ? '有提醒' : '未见阻断' },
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
        note: account.accountOk ? `持仓 ${account.positions.length} · 今日成交 ${trade.todayFills.length}` : '账户待核对',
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
  if (id === 'data') {
    if (props.workspaceMode === 'dock') emit('open-panel', 'datasource-health')
    else emit('navigate', 'pipeline')
  } else if (id === 'brain') {
    // 模式感知路由：Cockpit 切至「情报与追踪」航道，Dock 打开 intel 面板（不再被降级态劫持至配置中心）
    if (props.workspaceMode === 'dock') emit('open-panel', 'intel')
    else emit('navigate', 'intel')
  } else if (id === 'signal') {
    scannerTab.value = 'signals'
    pickDeckTab('pending')
  } else if (id === 'risk' || id === 'exec') {
    if (props.workspaceMode === 'dock') emit('open-panel', id === 'risk' ? 'risk-chain' : 'trade')
    else emit('navigate', 'autopilot')
  } else if (id === 'review') {
    if (props.workspaceMode === 'dock') emit('open-panel', 'review')
    else emit('navigate', 'review')
  }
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
  // 列表有条数上限，满了以后长度不变；看最新一笔才知道有没有新成交。
  () => `${trade.fills.length}|${trade.fills[0]?.id ?? ''}|${trade.fills[0]?.time ?? ''}`,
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
  const cap = maxSinglePct.value
  const singleDetail = !activeSymbol.value
    ? '选择标的查看单股仓位上限'
    : `${activeSymbol.value} · ${cap == null ? '单股上限未读取' : `单股上限 ${Number((cap * 100).toFixed(2))}%`} · ${t?.risk.note || '以风控试算为准'}`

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
    ladderRes,
    premiumRes,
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
    typeof getLadder === 'function'
      ? withOfflineSettlement(() => getLadder(5), settleOpts)
      : Promise.resolve({ ok: false as const, status: 'error' as const, data: null, offline: false as const, timedOut: false as const, error: null, reason: '' }),
    typeof getLimitPremium === 'function'
      ? withOfflineSettlement(() => getLimitPremium(5, 50), settleOpts)
      : Promise.resolve({ ok: false as const, status: 'error' as const, data: null, offline: false as const, timedOut: false as const, error: null, reason: '' }),
  ])

  if (disposed) return

  if (riskRepRes.ok) riskReport.value = riskRepRes.data
  if (briefRes.ok) briefing.value = briefRes.data
  if (ladderRes.ok) ladder.value = ladderRes.data
  if (premiumRes.ok) premium.value = premiumRes.data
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
  void loadQueuedQuotes(forceRetry)
  if (forceRetry) {
    if (activeSymbol.value) void loadQuoteFor(activeSymbol.value, false, false, false)
    void chartWsRef.value?.refresh()
  }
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
interface PrefillOrderTrialDetail {
  symbol?: string
  side?: 'buy' | 'sell'
  price?: number | null
  entryPrice?: number | null
  stopLoss?: number | null
  takeProfit?: number | null
  qty?: number | null
  volume?: number | null
  preserveSignal?: boolean
  signalContext?: import('@/view/trade-draft').SignalDraftContext | null
  triggerTrial?: boolean
  readOnlyPrefill?: boolean
  autoExecute?: boolean
  source?: string
}

function positiveNum(v: unknown): number | null {
  const n = num(v)
  return n != null && n > 0 ? n : null
}

function onCockpitOrder(ev: Event) {
  const detail = (
    ev as CustomEvent<{
      side?: 'buy' | 'sell'
      symbol?: string
      price?: number | null
      qty?: number | null
      volume?: number | null
    }>
  ).detail
  const side = detail?.side
  if (side === 'buy' || side === 'sell') {
    manualMode.value = true
    selectedId.value = ''
    manualSide.value = side
    rightTab.value = 'exec'
    const code = detail?.symbol ? normalizeCode(detail.symbol) || detail.symbol : undefined
    if (code) {
      manualCodeInput.value = code
      manualSymbol.value = code
    }
    const px = positiveNum(detail?.price)
    const qty = positiveNum(detail?.volume) ?? positiveNum(detail?.qty)
    if (code && qty != null) explicitVolumeSymbol.value = code.toUpperCase()
    if (code && px != null) explicitPriceSymbol.value = code.toUpperCase()
    execDockRef.value?.prefill({
      ...(code ? { symbol: code } : {}),
      side,
      ...(px != null ? { price: px } : {}),
      ...(qty != null ? { volume: qty } : {}),
    })
  }
}

function onQuickPrice(ev: Event) {
  const detail = (ev as CustomEvent<PrefillOrderTrialDetail>).detail
  if (!detail) return
  // 若事件附带 triggerTrial / readOnlyPrefill，紧随其后的 nt:prefill-order-trial 会完整承接（避免双重预填）
  if (detail.triggerTrial || detail.readOnlyPrefill) return
  const code = detail.symbol ? normalizeCode(detail.symbol) || detail.symbol : ''
  const px = positiveNum(detail.price)
  const explicitVol = positiveNum(detail.volume) ?? positiveNum(detail.qty)
  rightTab.value = 'exec'

  // 图表信号入场线拖拽（preserveSignal: true）：保留当前选中信号与 signalContext，不切入 manualMode
  if (
    detail.preserveSignal &&
    selected.value &&
    (!code || selected.value.symbol.toUpperCase() === code.toUpperCase())
  ) {
    execDockRef.value?.prefill({
      symbol: code || selected.value.symbol,
      side: detail.side ?? (selected.value.side === 'sell' ? 'sell' : 'buy'),
      ...(px != null ? { price: px } : {}),
      ...(explicitVol != null ? { volume: explicitVol } : {}),
      preserveSignal: true,
      ...(detail.signalContext !== undefined ? { signalContext: detail.signalContext } : {}),
    })
    return
  }

  manualMode.value = true
  selectedId.value = ''
  if (detail.side === 'buy' || detail.side === 'sell') manualSide.value = detail.side
  if (code) {
    manualCodeInput.value = code
    manualSymbol.value = code
    if (explicitVol != null) explicitVolumeSymbol.value = code.toUpperCase()
    if (px != null) explicitPriceSymbol.value = code.toUpperCase()
  }
  execDockRef.value?.prefill({
    symbol: code || undefined,
    side: detail.side,
    price: px ?? undefined,
    volume: explicitVol ?? (code ? minBuyLot(code) : undefined),
  })
}

/**
 * 监听全站 nt:prefill-order-trial 事件（AI 行动卡 / F10 抽屉 / 命令面板）：
 * 填充入场/止损/止盈参考位并触发 M08 只读风控试算，严禁自动落单（autoExecute 恒为 false）。
 */
async function onPrefillOrderTrial(ev: Event) {
  const detail = (ev as CustomEvent<PrefillOrderTrialDetail>).detail
  if (!detail) return
  const code = detail.symbol ? normalizeCode(detail.symbol) || detail.symbol.trim().toUpperCase() : activeSymbol.value
  const side: 'buy' | 'sell' = detail.side === 'sell' ? 'sell' : 'buy'
  const entryPx = positiveNum(detail.entryPrice) ?? positiveNum(detail.price)
  const stopPx = positiveNum(detail.stopLoss)
  const takePx = positiveNum(detail.takeProfit)
  const explicitVol = positiveNum(detail.volume) ?? positiveNum(detail.qty)
  const effVol = explicitVol ?? (code ? minBuyLot(code) : null)

  manualMode.value = true
  selectedId.value = ''
  manualSide.value = side
  rightTab.value = 'exec'
  if (code) {
    manualCodeInput.value = code
    manualSymbol.value = code
    if (explicitVol != null) explicitVolumeSymbol.value = code.toUpperCase()
    if (entryPx != null) explicitPriceSymbol.value = code.toUpperCase()
  }

  trialPlan.value = { symbol: code, entry: entryPx, stop: stopPx, take: takePx }
  trialDryPreview.value = null

  const patch: Record<string, unknown> = {
    symbol: code || undefined,
    side,
    price: entryPx ?? undefined,
    volume: effVol ?? undefined,
    ...(stopPx != null ? { stopLoss: stopPx } : {}),
    ...(takePx != null ? { takeProfit: takePx } : {}),
  }
  execDockRef.value?.prefill(patch as Parameters<NonNullable<typeof execDockRef.value>['prefill']>[0])

  if (detail.triggerTrial === false) return

  await nextTick()
  if (disposed) return

  // 若执行舱暴露了显式试算方法则直接驱动，否则触发只读 M08 previewOrder 干跑试算（绝不提交真实委托）
  if (typeof execDockRef.value?.triggerManualTrial === 'function') {
    await execDockRef.value.triggerManualTrial()
    return
  }

  const pxForTrial = entryPx ?? (manualQuote.value?.found && manualQuote.value.last > 0 ? manualQuote.value.last : null)
  if (code && pxForTrial != null && effVol != null && effVol > 0 && typeof previewOrder === 'function') {
    const res = await withOfflineSettlement(
      () =>
        previewOrder({
          client_order_id: `trial-${Date.now()}`,
          account_type: activeBook.value,
          symbol: code,
          side,
          price: pxForTrial,
          volume: effVol,
          price_type: 'limit',
          source: 'manual',
          operator: auth.operatorName,
        }),
      { timeoutMs: 3000, fastFailIfOffline: true },
    )
    if (!disposed && res.ok) {
      trialDryPreview.value = res.data
    }
  }
}

onMounted(() => {
  // 统一四时段焦点编排（mount / 胶囊 / 自动重置共享同一函数）
  applySessionFocus(sessionOverride.value || resolveAutoSession(serverNow()))
  void loadAll(false)

  // 窄域 WS 订阅：market 按当前活跃+队列标的收窄，signal 增量监听
  syncMarketWsSubscription()
  if (typeof subscribe === 'function') unsubSignalWs = subscribe('signal')
  if (typeof onPush === 'function') unsubWsPush = onPush(onWsPush)

  window.addEventListener('nt:cockpit-order', onCockpitOrder)
  window.addEventListener('nt:quick-price', onQuickPrice)
  window.addEventListener('nt:prefill-order-trial', onPrefillOrderTrial)
  // 30s 盘中兜底刷新：同步刷新全局数据 + 活跃行情/盘口 + 嵌入式主图 + 队列行情
  refreshTimer = setInterval(() => {
    if (document.hidden) return
    void loadAll(false)
    if (activeSymbol.value) {
      void loadQuoteFor(activeSymbol.value, false, false, false)
    }
    void chartWsRef.value?.refresh()
    void loadQueuedQuotes(false)
  }, 30_000)
  clockTimer = setInterval(() => {
    if (!document.hidden) nowTick.value = serverNow()
  }, 1000)
})

onBeforeUnmount(() => {
  disposed = true
  unsubMarketWs?.()
  unsubSignalWs?.()
  unsubWsPush?.()
  window.removeEventListener('nt:cockpit-order', onCockpitOrder)
  window.removeEventListener('nt:quick-price', onQuickPrice)
  window.removeEventListener('nt:prefill-order-trial', onPrefillOrderTrial)
  if (refreshTimer) clearInterval(refreshTimer)
  if (clockTimer) clearInterval(clockTimer)
})
</script>

<template>
  <div class="deck-terminal" data-nt-panel-id="command-deck">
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
      :ladder="ladder"
      :premium="premium"
      :offline="reachability.isOffline.value"
      :offline-reason="reachability.reason.value"
      :loading="loading"
      @focus-session="applySessionFocus"
      @select-node="onSpineSelect"
      @select-symbol="selectSymbol"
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
          :live-quotes="liveQuotes"
          :phase="market.phase"
          :book="activeBook"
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
          @stage-buy="onStageBuy"
          @ask-ticket="onAskTicket"
          @open-chart="(s) => emit('open-panel', 'market', { symbol: s })"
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
              :title="hitlStatus.count > 0 ? `有 ${hitlStatus.count} 笔委托因异常停下来等你裁决（HITL）` : '没有等你裁决的委托（HITL）'"
              @click="rightTab = 'hitl'"
            >
              <span>待裁决</span>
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
            :lookup-error="lookupError"
            :active-orders="trade.orders"
            :risk-gates="riskGates"
            :now-tick="nowTick"
            :plan-busy="planBusy"
            @update:manual-code-input="editLookup"
            @update:manual-side="(s) => (manualSide = s)"
            @lookup="loadQuoteFor(undefined, true)"
            @cancel-order="cancelOneOrder"
            @open-panel="(p, params) => emit('open-panel', p, params)"
            @open-ai="emit('open-ai')"
            @plan-request="sendToAutopilot"
            @quote-loaded="(q) => { if (q?.symbol.toUpperCase() === activeSymbol) manualQuote = q }"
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

/* 1366 屏打开智脑抽屉后舱面约 920px 宽：以前下单舱被排到 K 线和持仓下面，要滚 660px 才看得到。
   这一档让下单舱紧跟在信号队列下面，与 K 线同屏。336px 是下单舱自己的最小宽度。 */
@container (min-width: 880px) and (max-width: 1120px) {
  .deck-grid {
    grid-template-columns: minmax(336px, 1fr) minmax(0, 1.6fr);
    grid-template-rows: auto 1fr;
    align-items: start;
  }

  .deck-col--left {
    grid-area: 1 / 1;
    max-height: 340px;
  }

  .deck-col--right {
    grid-area: 2 / 1;
  }

  .deck-col--center {
    grid-area: 1 / 2 / span 2;
    position: sticky;
    top: 0;
  }
}

@container (max-width: 760px) {
  .deck-grid {
    grid-template-columns: minmax(0, 1fr);
  }
}
</style>
