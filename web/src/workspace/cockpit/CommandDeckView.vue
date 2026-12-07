<script setup lang="ts">
/**
 * ① 作战中枢（曜石 B3，2026-12-07 重排）：一张舱面，左主区 + 右随行执行舱，内部用发丝线分区。
 * - 首行：今日盈亏 + 今日链路（数据 → 研判 → 信号 → 风控 → 执行 → 复盘，NtChainSpine），回答「今天能不能做」；
 *   取代原「快速就绪引导」与「数据源离线」横幅，缺口清单收进链路结论的悬停提示。
 * - 情绪条（NtRegimeStrip）+ 主线板块。
 * - 信号队列：待执行 / 已执行 / 漏选三个页签，默认表格；雷达图与连板溢价作为视图切换保留。
 * - AI 域卡：结论前置盘中简报 + 数字三档核对可点击溯源芯片
 * - 右侧随行舱：多空博弈分裂条 + 规则定价 R 倍数标尺 + 5 道风控闸门灯 + 两段试算确认下单 / 转 L2 条件单
 * 100% 接真 store / 真 API，严格遵守「没取到 ≠ 0」与 Fail-Closed 风控纪律。
 */
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { getBriefing, type Briefing, type EvidenceItem } from '@/api/brain'
import { getConfigValues } from '@/api/config'
import { listSources, type DataSource } from '@/api/datahub'
import { listCandidates } from '@/api/strategy'
import type { Candidate } from '@/api/types/strategy'
import { createPlan } from '@/api/automation'
import { getLadder, getLimitPremium, getQuote, type LadderSummary, type PremiumSummary, type QuoteView } from '@/api/market'
import { getRiskReport, previewOrder, type PreviewReply, type RiskReport } from '@/api/risk'
import { cancelOrder, placeOrder } from '@/api/trade'
import NtDebateSplitBar from '@/display/NtDebateSplitBar.vue'
import NtPriceRuler from '@/display/NtPriceRuler.vue'
import NtChainSpine, { type ChainNode } from '@/display/NtChainSpine.vue'
import NtRegimeStrip from '@/display/NtRegimeStrip.vue'
import NtRiskGateStrip, { type RiskGateLamp } from '@/display/NtRiskGateStrip.vue'
import SymbolName from '@/display/SymbolName.vue'
import NtButton from '@/ui/NtButton.vue'
import NtErrorGuide from '@/ui/NtErrorGuide.vue'
import { useToast } from '@/ui/useToast'
import NtConvictionRadar from '@/viz/NtConvictionRadar.vue'
import { useAccountStore } from '@/stores/account'
import { useAdmissionStore } from '@/stores/admission'
import { useAuthStore } from '@/stores/auth'
import { askConfirm } from '@/stores/confirm'
import { useMarketStore } from '@/stores/market'
import { useRiskStore } from '@/stores/risk'
import { useSignalsStore } from '@/stores/signals'
import { useSymbolStore } from '@/stores/symbol'
import { useTradeStore } from '@/stores/trade'
import {
  buildGaps,
  buildMissed,
  buildTickets,
  countBlockedSources,
  laneRemainText,
  riskRewardOf,
  type DeskGap,
  type DeskTicket,
  type MissTicket,
} from '@/view/decision-desk'
import { pendingTradeKey, readPendingTrade } from '@/view/trade-draft'
import { amount, canCancelOrder, clock, messageOf, missLabel, orderStatusLabel, pnlClass, ppText, price, ratioPct, sideLabel, signed, strategyLabel } from '@/utils/format'
import { isValidOrderVolume, minBuyLot, roundBuyShares, volumeHint } from '@/utils/ashare-lot'
import { normalizeCode } from '@/utils/symbol'
import { serverNow } from '@/utils/server-clock'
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
const toast = useToast()

const loading = ref(false)
const error = ref('')
/** 信号队列视图：ledger=表格（默认）/ radar=雷达图 / ladder=连板与昨板溢价 */
const centerMode = ref<'radar' | 'ledger' | 'ladder'>('ledger')
const userPickedMode = ref(false)
const radarFilter = ref<'all' | 'gold' | 'buy' | 'warn'>('all')
const selectedId = ref('')
/** 手动执行模式：按下 B/S、点盘口价格、查行情或点持仓时显式脱离信号票选中，避免 list[0] 回退错标/错方向。 */
const manualMode = ref(false)
const focusDim = ref('')
const maxSinglePct = ref<number | null>(null)
const riskReport = ref<RiskReport | null>(null)
const briefing = ref<Briefing | null>(null)
const sources = ref<DataSource[]>([])
const ladder = ref<LadderSummary | null>(null)
const premium = ref<PremiumSummary | null>(null)
const activeEvidence = ref<EvidenceItem | null>(null)
const nowTick = ref(serverNow())
const lastLoadedAt = ref(0)
const candidates = ref<Candidate[]>([])
const sourcesFailed = ref(false)
const sourcesLoaded = ref(false)
/** 信号队列页签 */
const deckTab = ref<'pending' | 'executed' | 'missed'>('pending')
const userPickedTab = ref(false)
const queueEl = ref<HTMLElement | null>(null)
/** 漏选表最多显示的行数（漏斗一天可能几百条，全量看去「自动交易与风控」的漏斗归因） */
const MISSED_LIMIT = 50

/** 无活跃信号票时，右侧执行舱无缝切换为「任意标的快查与极速下单舱」 */
const manualCodeInput = ref(symbolStore.code || '600519.SH')
const manualSymbol = ref(symbolStore.code || '600519.SH')
const manualSide = ref<'buy' | 'sell'>('buy')
const manualQuote = ref<QuoteView | null>(null)
const manualQuoteBusy = ref(false)
let manualQuoteSeq = 0

/** 右侧下半舱：随行持仓 / 近期委托 / 今日成交 */
const portTab = ref<'positions' | 'orders' | 'fills'>('orders')
const cancelBusyId = ref('')

const orderForm = reactive({ price: '', volume: '100' })
const preview = ref<PreviewReply | null>(null)
const previewOrderId = ref('')
const previewIntentId = ref('')
const previewError = ref('')
const previewBusy = ref(false)
const submitBusy = ref(false)
const planBusy = ref(false)
const execFeedback = ref<{ tone: 'ok' | 'warn' | 'error'; text: string } | null>(null)

let refreshTimer: ReturnType<typeof setInterval> | null = null
let clockTimer: ReturnType<typeof setInterval> | null = null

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

const filteredTickets = computed<DeskTicket[]>(() => allTickets.value.filter(passFilter))
const pendingTickets = computed(() => allTickets.value.filter((t) => t.lane === 'pending'))
const executedTickets = computed(() => allTickets.value.filter((t) => t.lane === 'executed'))
const missed = computed<MissTicket[]>(() => buildMissed(candidates.value))
/** 当前页签下、经筛选后的信号票 */
const tabTickets = computed(() =>
  (deckTab.value === 'executed' ? executedTickets.value : pendingTickets.value).filter(passFilter),
)

function pickTab(tab: 'pending' | 'executed' | 'missed') {
  userPickedTab.value = true
  deckTab.value = tab
  if (tab === 'missed' && centerMode.value === 'radar') centerMode.value = 'ledger'
}

/** 有待执行先看待执行，否则已执行，再否则漏选；用户点过页签后不再自动跳 */
watch(
  () => [pendingTickets.value.length, executedTickets.value.length, missed.value.length] as const,
  ([p, e, m]) => {
    if (userPickedTab.value) return
    deckTab.value = p > 0 ? 'pending' : e > 0 ? 'executed' : m > 0 ? 'missed' : 'pending'
  },
  { immediate: true },
)

function scoreOf(t: DeskTicket): number | null {
  return t.degraded ? t.ruleScore : t.score
}

function ticketState(t: DeskTicket): { tone: 'accent' | 'warn' | 'ok' | 'up' | 'down' | ''; text: string } {
  if (t.lane === 'executed') {
    if (t.hasPnl && t.pnlPct != null) return { tone: t.pnlPct > 0 ? 'up' : t.pnlPct < 0 ? 'down' : '', text: `${t.pnlPct > 0 ? '+' : ''}${t.pnlPct.toFixed(2)}%` }
    return { tone: 'ok', text: t.closedNote || '已执行' }
  }
  if (t.objections.length > 0) return { tone: 'warn', text: '存在异议' }
  if (t.degraded) return { tone: 'warn', text: '规则分' }
  return { tone: 'accent', text: '待确认' }
}

const selected = computed<DeskTicket | null>(() => {
  if (manualMode.value) return null
  const list = allTickets.value
  return list.find((t) => t.id === selectedId.value) ?? list[0] ?? null
})

const buyLimit = computed(() => {
  const raw = risk.params['risk.max_daily_buys'] ?? risk.params['max_daily_buys']
  return raw == null || raw === '' ? null : String(raw)
})

const usedPct = computed<number | null>(() => {
  if (!account.accountOk || !account.equity || account.equity <= 0 || account.cash == null) return null
  return Math.max(0, Math.min(100, ((account.equity - account.cash) / account.equity) * 100))
})

const selectedPosition = computed(() => {
  if (!selected.value) return null
  return account.positions.find((p) => p.symbol === selected.value!.symbol) ?? null
})

const activeExecSymbol = computed(() => selected.value?.symbol || manualSymbol.value)
const activeExecSide = computed<'buy' | 'sell'>(() =>
  selected.value ? (selected.value.side === 'sell' ? 'sell' : 'buy') : manualSide.value,
)

const currentAnchorPrice = computed<number | null>(() => {
  if (selected.value) {
    if (selectedPosition.value?.lastPrice != null) return selectedPosition.value.lastPrice
    return selected.value.entry ?? selected.value.entryLow ?? null
  }
  if (manualQuote.value?.found && manualQuote.value.last > 0) return manualQuote.value.last
  return null
})

function setCenterMode(mode: 'radar' | 'ledger' | 'ladder') {
  userPickedMode.value = true
  centerMode.value = mode
}

function pctFmt(ratio: number | null | undefined): string {
  if (ratio == null || !Number.isFinite(ratio)) return '—'
  const val = ratio * 100
  return `${val > 0 ? '+' : ''}${val.toFixed(2)}%`
}

async function loadManualQuote(rawCode?: string, enterManual = true) {
  const code = normalizeCode(rawCode ?? manualCodeInput.value) || manualCodeInput.value.trim()
  if (!code) return
  if (enterManual) manualMode.value = true
  const seq = ++manualQuoteSeq
  manualCodeInput.value = code
  manualSymbol.value = code
  symbolStore.setSymbol(code, 'command-deck')
  preview.value = null
  previewOrderId.value = ''
  previewIntentId.value = ''
  execFeedback.value = null
  manualQuoteBusy.value = true
  try {
    const q = await getQuote(code)
    if (seq !== manualQuoteSeq) return
    manualQuote.value = q
    if (!selected.value && q.found && q.last > 0) {
      orderForm.price = q.last.toFixed(2)
      orderForm.volume = String(minBuyLot(code))
    }
  } catch {
    if (seq === manualQuoteSeq) manualQuote.value = null
  } finally {
    if (seq === manualQuoteSeq) manualQuoteBusy.value = false
  }
}

function applySizeFraction(ratio: number) {
  const sym = activeExecSymbol.value
  const p = Number(orderForm.price)
  if (!sym || !Number.isFinite(p) || p <= 0) return
  if (activeExecSide.value === 'sell') {
    const pos = account.positions.find((x) => x.symbol === sym)
    const avail = pos?.available ?? 0
    if (avail <= 0) {
      execFeedback.value = { tone: 'warn', text: '该标的当前无可卖股数（可能受 T+1 冻结）。' }
      return
    }
    const shares = ratio >= 1 ? avail : roundBuyShares(sym, avail * ratio)
    if (shares <= 0) {
      execFeedback.value = { tone: 'warn', text: `按此档折算不足起卖股数（${volumeHint(sym, 'sell')}）。` }
      return
    }
    orderForm.volume = String(shares)
    return
  }
  const budget = (account.cash ?? 0) * ratio
  const shares = roundBuyShares(sym, budget / p)
  if (shares <= 0) {
    execFeedback.value = { tone: 'warn', text: `可用现金按此档折算不足起买股数（${volumeHint(sym, 'buy')}）。` }
    return
  }
  orderForm.volume = String(shares)
}

async function cancelOneOrder(orderId: string) {
  if (auth.isViewer() || cancelBusyId.value) return
  cancelBusyId.value = orderId
  try {
    await cancelOrder(orderId)
    toast.success('撤单请求已发送', orderId)
    void trade.refresh(account.book === 'LIVE' ? 'LIVE' : 'SIM')
  } catch (err) {
    toast.error('撤单失败', messageOf(err))
  } finally {
    cancelBusyId.value = ''
  }
}

const blockedSourceCount = computed(() => countBlockedSources(sources.value))

/* ── 今日链路：六个环节都按真状态取值，取不到写「—」并说原因 ───────────── */
const noTape = computed(
  () => !market.ready || market.up == null || market.down == null || (market.up === 0 && market.down === 0),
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
  const d = new Date(nowTick.value)
  return d.getHours() * 60 + d.getMinutes() >= 15 * 60 + 30
})

const spineNodes = computed<ChainNode[]>(() => {
  const total = sources.value.filter((row) => row.enabled).length
  const blocked = blockedSourceCount.value
  const data: ChainNode = sourcesFailed.value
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
  const brain: ChainNode = briefingMissing.value || !b
    ? { id: 'brain', en: 'Brain', cn: '研判', metric: '未生成', note: '08:30 定时生成', status: 'idle' }
    : b.degraded
      ? { id: 'brain', en: 'Brain', cn: '研判', metric: '降级', note: '走规则分', status: 'warn' }
      : b.stale
        ? { id: 'brain', en: 'Brain', cn: '研判', metric: '过期', note: '不是今天的', status: 'warn' }
        : { id: 'brain', en: 'Brain', cn: '研判', metric: '就绪', note: b.createdAt ? `晨报 ${clock(b.createdAt)} 生成` : '晨报已生成', status: 'ok' }

  const signal: ChainNode = !signalStore.ready
    ? { id: 'signal', en: 'Signal', cn: '信号', metric: '—', note: '信号待同步', status: 'idle' }
    : {
        id: 'signal',
        en: 'Signal',
        cn: '信号',
        metric: String(pendingTickets.value.length),
        unit: '待执行',
        note: `漏选 ${missed.value.length}`,
        status: allTickets.value.some((t) => t.degraded) ? 'warn' : 'ok',
      }

  const riskNode: ChainNode = !risk.ready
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

  const exec: ChainNode = !risk.ready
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
    pickTab('pending')
    centerMode.value = 'ledger'
    queueEl.value?.scrollIntoView({ block: 'start', behavior: 'smooth' })
  } else if (id === 'risk' || id === 'exec') emit('navigate', 'autopilot')
  else if (id === 'review') emit('navigate', 'review')
}

/* ── 今日盈亏（账户未核对时不显示旧数字） ─────────────────────────────── */
const heroPnl = computed(() => (account.accountOk ? (account.dayPnl ?? account.unrealized) : null))
const heroLabel = computed(() => (account.dayPnl != null ? '今日盈亏' : '浮动盈亏'))

/** 5 道紧凑风控硬闸门灯位：严守真状态，绝不伪造通过。 */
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
  const singleDetail = !t
    ? '选择标的查看单股仓位上限'
    : t.risk.note || '以风控两段试算实检为准'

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

  const isLiveBook = account.book === 'LIVE'
  const channelStatus: RiskGateLamp['status'] = isLiveBook
    ? admission.liveEnabled && admission.brokerConnected
      ? 'ok'
      : 'block'
    : 'warn'
  const channelDetail = isLiveBook
    ? admission.liveEnabled && admission.brokerConnected
      ? 'LIVE 实盘准入与东财文件单通道均已放行'
      : 'LIVE 实盘需满 20 日模拟准入且东财文件单通道在线'
    : `SIM 模拟撮合畅通（实盘准入累计 ${account.paperDays ?? '—'}/20 日）`

  return [
    { id: 'cap', name: '情绪仓位', status: capStatus, detail: capDetail, panel: 'market-board' },
    { id: 'single', name: '单股上限', status: singleStatus, detail: singleDetail, panel: 'risk-chain' },
    { id: 'buys', name: '日内买次', status: buyStatus, detail: buyDetail, panel: 'risk-chain' },
    { id: 'kill', name: '熔断状态', status: killStatus, detail: killDetail, panel: 'risk-chain' },
    { id: 'channel', name: '通道准入', status: channelStatus, detail: channelDetail, panel: 'trade' },
  ]
})

const orderWeightText = computed(() => {
  const p = Number(orderForm.price)
  const v = Number(orderForm.volume)
  if (!Number.isFinite(p) || p <= 0 || !Number.isFinite(v) || v <= 0 || !account.equity || account.equity <= 0) {
    return '—'
  }
  return `${(((p * v) / account.equity) * 100).toFixed(1)}%`
})

const canConfirmOrder = computed(() => {
  if (!activeExecSymbol.value || auth.isViewer() || submitBusy.value) return false
  if (!preview.value?.approved) return false
  if (risk.killActive || !risk.ready || !isLive()) return false
  if (account.book === 'LIVE' && !admission.liveEnabled) return false
  return true
})

watch(
  selected,
  (next) => {
    focusDim.value = ''
    preview.value = null
    previewOrderId.value = ''
    previewIntentId.value = ''
    previewError.value = ''
    execFeedback.value = null
    if (!next) return
    symbolStore.setSymbol(next.symbol, 'command-deck', next.name || undefined)
    const p = currentAnchorPrice.value ?? next.entry ?? next.entryLow
    orderForm.price = p != null && p > 0 ? p.toFixed(2) : ''
    if (p != null && p > 0 && account.cash != null && next.risk.requestedPct != null) {
      const targetNotional = (account.equity ?? account.cash) * next.risk.requestedPct
      const shares = Math.floor(targetNotional / p / 100) * 100
      orderForm.volume = shares >= 100 ? String(shares) : '100'
    } else {
      orderForm.volume = '100'
    }
  },
  { immediate: true },
)

watch([() => orderForm.price, () => orderForm.volume, manualSide], () => {
  preview.value = null
  previewOrderId.value = ''
  previewIntentId.value = ''
  previewError.value = ''
})

watch(
  () => symbolStore.code,
  (next) => {
    if (next && !selected.value && next !== manualSymbol.value) {
      void loadManualQuote(next)
    }
  },
)

/** 没有任何信号票也没有漏选时，默认给连板溢价看盘面；用户切过视图后不再自动换 */
watch(
  () => allTickets.value.length + missed.value.length,
  (len) => {
    if (userPickedMode.value) return
    centerMode.value = len > 0 ? 'ledger' : 'ladder'
  },
  { immediate: true },
)

function selectTicket(id: string) {
  manualMode.value = false
  selectedId.value = id
}

function toggleFocusDim(key: string) {
  focusDim.value = focusDim.value === key ? '' : key
}

async function loadAll() {
  loading.value = true
  error.value = ''
  const book = account.book === 'LIVE' ? 'LIVE' : 'SIM'
  const results = await Promise.allSettled([
    signalStore.refresh(),
    account.refresh(),
    market.refresh(),
    risk.refresh(),
    admission.refresh(),
    getRiskReport(),
    getBriefing(''),
    listSources(),
    getConfigValues(),
    getLadder(5),
    getLimitPremium(5, 12),
    trade.refresh(book),
    listCandidates({ limit: 200 }),
  ])
  if (results[5].status === 'fulfilled') riskReport.value = results[5].value
  if (results[6].status === 'fulfilled') briefing.value = results[6].value
  if (results[7].status === 'fulfilled') {
    sources.value = results[7].value
    sourcesFailed.value = false
  } else {
    sourcesFailed.value = true
  }
  sourcesLoaded.value = true
  if (results[12].status === 'fulfilled') candidates.value = results[12].value
  if (results[8].status === 'fulfilled') {
    const parsed = Number(results[8].value['risk.max_single_pct'])
    maxSinglePct.value = Number.isFinite(parsed) && parsed > 0 ? parsed : null
  }
  if (results[9].status === 'fulfilled') ladder.value = results[9].value
  if (results[10].status === 'fulfilled') premium.value = results[10].value
  if (account.positions.length > 0) portTab.value = 'positions'
  const coreFailed = results.slice(0, 4).find((r) => r.status === 'rejected')
  if (coreFailed && coreFailed.status === 'rejected') {
    error.value = messageOf(coreFailed.reason)
  }
  if (!selected.value && !manualQuote.value) {
    void loadManualQuote(manualSymbol.value, false)
  }
  lastLoadedAt.value = serverNow()
  loading.value = false
}

async function runPreview() {
  const sym = activeExecSymbol.value
  const side = activeExecSide.value
  if (!sym) return
  const p = Number(orderForm.price)
  const v = Number(orderForm.volume)
  const pos = account.positions.find((x) => x.symbol === sym)
  if (!Number.isFinite(p) || p <= 0 || !isValidOrderVolume(sym, side, v, pos?.available ?? null)) {
    execFeedback.value = { tone: 'warn', text: `请先填写正限价，数量需满足${volumeHint(sym, side)}后再试算。` }
    return
  }
  previewBusy.value = true
  previewError.value = ''
  execFeedback.value = null
  const cid = `nt-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`
  const iid = typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function' ? crypto.randomUUID() : cid
  try {
    const res = await previewOrder({
      client_order_id: cid,
      account_type: account.book === 'LIVE' ? 'LIVE' : 'SIM',
      symbol: sym,
      side,
      price: p,
      volume: v,
      source: 'manual',
      operator: auth.operatorName,
    })
    preview.value = res
    previewOrderId.value = cid
    previewIntentId.value = iid
    if (res.approved) {
      const effVol = res.adjusted && res.volume != null && res.volume > 0 ? res.volume : v
      const adjText = res.adjusted && effVol !== v ? `（风控缩量至 ${effVol} 股）` : ''
      execFeedback.value = {
        tone: 'ok',
        text: `试算通过：${sym} ${sideLabel(side)} ${effVol} 股 @ ${p.toFixed(2)}${adjText}，已解锁确认下单。`,
      }
    } else {
      execFeedback.value = {
        tone: 'error',
        text: `风控拒绝：${res.reason || res.blockRule || '未通过试算（Fail-Closed）'}`,
      }
    }
  } catch (err) {
    preview.value = null
    previewOrderId.value = ''
    previewIntentId.value = ''
    previewError.value = messageOf(err)
    execFeedback.value = { tone: 'error', text: `试算失败：${previewError.value}` }
  } finally {
    previewBusy.value = false
  }
}

async function confirmAndPlace() {
  const t = selected.value
  const sym = activeExecSymbol.value
  const side = activeExecSide.value
  const pv = preview.value
  if (!sym || !pv || !canConfirmOrder.value) return
  const p = Number(orderForm.price)
  const rawVol = Number(orderForm.volume)
  const v = pv.adjusted && pv.volume != null && pv.volume > 0 ? pv.volume : rawVol
  const book = account.book === 'LIVE' ? 'LIVE' : 'SIM'
  const clientOrderId = previewOrderId.value || `nt-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`
  const intentId =
    previewIntentId.value ||
    (typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function' ? crypto.randomUUID() : clientOrderId)
  const draft = {
    clientOrderId,
    account: book,
    symbol: sym,
    side,
    price: p,
    volume: v,
    source: 'manual',
    signalId: t?.id || undefined,
    strategyVersion: t?.strategyVersionId || undefined,
    operator: auth.operatorName,
    intentId,
    referencePrice: currentAnchorPrice.value ?? undefined,
  }

  // 防重账本：与 TradeView 同口径，先检未核对原单，防止超时误点产生重复委托。
  const journalKey = pendingTradeKey(auth.operatorName)
  try {
    const existingPending = readPendingTrade(localStorage, journalKey)
    if (existingPending) {
      execFeedback.value = {
        tone: 'warn',
        text: `已有待核对委托（${existingPending.clientOrderId}），请先在交易面板核对原单后再提交新委托。`,
      }
      return
    }
  } catch (err) {
    execFeedback.value = { tone: 'error', text: messageOf(err) }
    return
  }

  // 实盘走 ConfirmSheet 30 秒倒计时（带试算金额/费用/缩量摘要），并在放行后二次防漂移复核。
  if (book === 'LIVE') {
    const decision = await askConfirm(
      {
        ...draft,
        previewAmount: pv.amount,
        previewFee: pv.fee,
        previewCashDelta: pv.cashDelta,
        previewAdjusted: pv.adjusted,
        previewVolume: pv.volume,
      },
      true,
    )
    if (decision !== 'ok') {
      execFeedback.value = { tone: 'warn', text: '实盘确认已作废，委托未提交。' }
      return
    }
    if (
      activeExecSymbol.value !== sym ||
      Number(orderForm.price) !== p ||
      Number(orderForm.volume) !== rawVol ||
      account.book !== 'LIVE' ||
      risk.killActive
    ) {
      execFeedback.value = { tone: 'warn', text: '确认期间标的、价格或风控状态已变化，请重新试算核对。' }
      return
    }
  }

  submitBusy.value = true
  let postStarted = false
  try {
    localStorage.setItem(journalKey, JSON.stringify(draft))
    postStarted = true
    const placed = await placeOrder(draft)
    if (placed.id !== draft.clientOrderId || !placed.status) {
      throw new Error('委托响应缺少对应编号或状态，请在交易面板核对原单')
    }
    localStorage.removeItem(journalKey)
    toast.success('委托已提交', `${sym} ${sideLabel(side)} ${v} 股 @ ${p.toFixed(2)}`)
    execFeedback.value = {
      tone: 'ok',
      text: `委托：${orderStatusLabel(placed.status)}${placed.reason ? ` · ${placed.reason}` : ''}（${book} · ${clientOrderId}）`,
    }
    preview.value = null
    previewOrderId.value = ''
    previewIntentId.value = ''
    void account.refresh()
    void trade.refresh(book)
  } catch (err) {
    const status = (err as { status?: number } | null)?.status
    if (postStarted && status != null && [400, 401, 403, 404, 422].includes(status)) {
      try {
        localStorage.removeItem(journalKey)
      } catch {
        /* 保留记录供人工核对 */
      }
    }
    const msg = messageOf(err)
    execFeedback.value = { tone: 'error', text: `下单失败：${msg}` }
    toast.error('下单未成功', msg)
  } finally {
    submitBusy.value = false
  }
}

async function sendToAutopilot() {
  const t = selected.value
  if (!t || auth.isViewer()) return
  const numericId = Number(t.id)
  if (!Number.isInteger(numericId) || numericId <= 0) {
    execFeedback.value = { tone: 'warn', text: '当前信号缺少数值信号编号，无法创建条件巡航计划。' }
    return
  }
  planBusy.value = true
  try {
    await createPlan(numericId, account.book === 'LIVE' ? 'LIVE' : 'SIM')
    toast.success('已加入自动巡航队列', `${t.symbol} 条件单已创建，可前往「自动交易与风控」授权`)
    execFeedback.value = { tone: 'ok', text: `${t.symbol} 已创建条件单草稿，请至「自动交易与风控」审阅授权。` }
  } catch (err) {
    execFeedback.value = { tone: 'error', text: `创建条件单失败：${messageOf(err)}` }
  } finally {
    planBusy.value = false
  }
}

function toggleEvidence(ev: EvidenceItem) {
  activeEvidence.value = activeEvidence.value?.field === ev.field && activeEvidence.value?.span === ev.span ? null : ev
}

function verdictText(v: string): string {
  if (v === 'sourced') return '有出处'
  if (v === 'recomputed') return '重算✓'
  if (v === 'omitted') return '已略※'
  return v || '—'
}


function onCockpitOrder(ev: Event) {
  const side = (ev as CustomEvent<{ side?: 'buy' | 'sell' }>).detail?.side
  if (side === 'buy' || side === 'sell') {
    manualMode.value = true
    selectedId.value = ''
    manualSide.value = side
    preview.value = null
    execFeedback.value = { tone: 'ok', text: `已切至${side === 'buy' ? '买入' : '卖出'}手动执行舱，请核对代码、价格与数量后试算提交` }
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
      if (code !== manualSymbol.value) {
        orderForm.volume = String(minBuyLot(code))
      }
      manualCodeInput.value = code
      manualSymbol.value = code
    }
  }
  if (detail.price != null && Number.isFinite(detail.price) && detail.price > 0) {
    orderForm.price = detail.price.toFixed(2)
  }
  preview.value = null
}

onMounted(() => {
  void loadAll()
  window.addEventListener('nt:cockpit-order', onCockpitOrder)
  window.addEventListener('nt:quick-price', onQuickPrice)
  refreshTimer = setInterval(() => {
    if (!document.hidden) void loadAll()
  }, 30_000)
  clockTimer = setInterval(() => {
    if (!document.hidden) nowTick.value = serverNow()
  }, 1000)
})

onBeforeUnmount(() => {
  window.removeEventListener('nt:cockpit-order', onCockpitOrder)
  window.removeEventListener('nt:quick-price', onQuickPrice)
  if (refreshTimer) clearInterval(refreshTimer)
  if (clockTimer) clearInterval(clockTimer)
})
</script>

<template>
  <div class="deck">
    <!-- 左主区：今日盈亏 + 今日链路 → 情绪条 → 信号队列 → 智脑简报 -->
    <div class="deck-main">
      <div v-if="error" class="deck-error">
        <NtErrorGuide :error="error" retry="重新加载" :retry-loading="loading" @retry="loadAll" />
      </div>

      <div class="hero-row">
        <div class="hero">
          <div class="hero__label">
            {{ heroLabel }}
            <span class="nd-tag">{{ account.book === 'LIVE' ? '实盘账户' : '模拟账户' }}</span>
          </div>
          <div class="hero__value mono" :class="heroPnl != null ? pnlClass(heroPnl) : 'dim'">{{ signed(heroPnl) }}</div>
          <div class="hero__sub">
            <span>已实现 <span class="mono">{{ account.accountOk ? signed(account.realized) : '—' }}</span></span>
            <span>浮动 <span class="mono">{{ account.accountOk ? signed(account.unrealized) : '—' }}</span></span>
          </div>
          <div class="hero__sub">
            <span>权益 <span class="mono">{{ account.accountOk ? amount(account.equity) : '—' }}</span></span>
            <span>可用 <span class="mono">{{ account.accountOk ? amount(account.cash) : '—' }}</span></span>
          </div>
          <p v-if="!account.accountOk" class="hero__hint">账户待核对，不显示旧数字</p>
        </div>

        <NtChainSpine
          class="hero-row__spine"
          :nodes="spineNodes"
          :verdict="verdict"
          :warnings="gapWarnings"
          :blockers="gapBlockers"
          :as-of="asOfText"
          @select="onSpineSelect"
        />
      </div>

      <NtRegimeStrip
        class="row"
        :phase="market.phase"
        :position-scale="market.positionScale"
        :up="market.up"
        :down="market.down"
        :broken-rate="market.brokenRate"
        :stale="market.sentimentStale"
        :as-of="market.sentimentAsOf"
        :ready="market.ready"
        :buys-today="risk.buysToday"
        :buy-limit="buyLimit"
        :rejected-count="riskReport?.rejected ?? null"
        :used-pct="usedPct"
      />

      <div v-if="market.sectors.length" class="sector-row row" aria-label="主线板块">
        <span class="sector-row__label">主线板块</span>
        <div class="sector-row__list">
          <button
            v-for="sec in market.sectors.slice(0, 8)"
            :key="sec.name"
            type="button"
            class="sector-pill"
            :title="sec.leader ? `打开行情：${sec.leader}` : '去情报与追踪'"
            @click="sec.leader ? emit('open-panel', 'market', { symbol: sec.leader }) : emit('navigate', 'intel')"
          >
            <span class="sector-pill__name">{{ sec.name }}</span>
            <span class="mono" :class="pnlClass(sec.avgPct)">
              {{ sec.avgPct != null && sec.avgPct > 0 ? '+' : '' }}{{ ppText(sec.avgPct, 2) }}
            </span>
          </button>
        </div>
      </div>

      <!-- 信号队列：页签 + 筛选 + 视图切换在一行 -->
      <section ref="queueEl" class="nd-sec row" aria-label="信号队列">
        <header class="nd-sec__head">
          <h2 class="nd-sec__title">信号队列</h2>
          <div class="tabs" role="tablist" aria-label="信号状态">
            <button type="button" role="tab" class="tab" :aria-selected="deckTab === 'pending'" @click="pickTab('pending')">
              待执行<span class="mono">{{ signalStore.ready ? pendingTickets.length : '—' }}</span>
            </button>
            <button type="button" role="tab" class="tab" :aria-selected="deckTab === 'executed'" @click="pickTab('executed')">
              已执行<span class="mono">{{ signalStore.ready ? executedTickets.length : '—' }}</span>
            </button>
            <button type="button" role="tab" class="tab" :aria-selected="deckTab === 'missed'" @click="pickTab('missed')">
              漏选<span class="mono">{{ missed.length }}</span>
            </button>
          </div>

          <div class="nd-sec__meta">
            <div v-if="deckTab !== 'missed' && centerMode !== 'ladder'" class="nd-seg" role="group" aria-label="信号筛选">
              <button type="button" class="nd-seg__btn" :aria-pressed="radarFilter === 'all'" @click="radarFilter = 'all'">全部</button>
              <button type="button" class="nd-seg__btn" :aria-pressed="radarFilter === 'gold'" title="综合分 ≥ 80、模型在线、没有异议" @click="radarFilter = 'gold'">黄金区</button>
              <button type="button" class="nd-seg__btn" :aria-pressed="radarFilter === 'buy'" @click="radarFilter = 'buy'">买入</button>
              <button type="button" class="nd-seg__btn" :aria-pressed="radarFilter === 'warn'" title="存在异议或模型降级" @click="radarFilter = 'warn'">异议 / 降级</button>
            </div>
            <div class="nd-seg" role="group" aria-label="视图">
              <button type="button" class="nd-seg__btn" :aria-pressed="centerMode === 'ledger'" @click="setCenterMode('ledger')">表格</button>
              <button
                type="button"
                class="nd-seg__btn"
                :aria-pressed="centerMode === 'radar'"
                :disabled="deckTab === 'missed'"
                title="催化强度 × 四维信念雷达（漏选页签不适用）"
                @click="setCenterMode('radar')"
              >雷达</button>
              <button type="button" class="nd-seg__btn" :aria-pressed="centerMode === 'ladder'" @click="setCenterMode('ladder')">连板溢价</button>
            </div>
            <NtButton size="sm" :loading="loading" title="重新读取信号、行情、风控与账户" @click="loadAll">刷新</NtButton>
          </div>
        </header>

        <!-- 连板与昨板溢价 -->
        <div v-if="centerMode === 'ladder'" class="ladder-board">
          <div class="ladder-kpi-row">
            <div v-for="step in ladder?.total ?? []" :key="step.fromHeight" class="lad-kpi">
              <span class="lad-kpi__k">{{ step.fromHeight }} → {{ step.fromHeight + 1 }} 板晋级</span>
              <strong class="mono">{{ step.sample > 0 ? ratioPct(step.rate, 1) : '—' }}</strong>
              <small class="mono">{{ step.succeeded }}/{{ step.sample }}</small>
            </div>
            <div v-if="premium?.summary" class="lad-kpi">
              <span class="lad-kpi__k">昨板开盘 / 收盘溢价</span>
              <strong class="mono" :class="pnlClass(premium.summary.openAvg)">
                {{ pctFmt(premium.summary.openAvg) }} / {{ premium.summary.hasClose ? pctFmt(premium.summary.closeAvg) : '—' }}
              </strong>
              <small class="mono">胜率 {{ premium.summary.hasClose ? ratioPct(premium.summary.closeWin, 0) : '—' }} · 再板 {{ premium.summary.limitAgain }}</small>
            </div>
            <button type="button" class="nd-link lad-more" @click="emit('navigate', 'review')">完整盘后复盘</button>
          </div>

          <table v-if="premium?.rows.length" class="nd-tbl">
            <thead>
              <tr>
                <th scope="col">昨涨停标的</th>
                <th scope="col" class="r">连板</th>
                <th scope="col" class="r">开盘溢价</th>
                <th scope="col" class="r">最高溢价</th>
                <th scope="col" class="r">收盘溢价</th>
                <th scope="col" class="r">次日态</th>
              </tr>
            </thead>
            <tbody>
              <tr
                v-for="r in premium.rows.slice(0, 12)"
                :key="r.symbol"
                tabindex="0"
                :aria-selected="!selected && manualSymbol === r.symbol"
                title="在右侧执行舱快查并下单"
                @click="loadManualQuote(r.symbol)"
                @keydown.enter.prevent="loadManualQuote(r.symbol)"
              >
                <td><SymbolName :code="r.symbol" mode="inline" :clickable="false" /></td>
                <td class="r mono">{{ r.consecutive }} 板</td>
                <td class="r mono" :class="pnlClass(r.openPremium)">{{ pctFmt(r.openPremium) }}</td>
                <td class="r mono" :class="pnlClass(r.highPremium)">{{ pctFmt(r.highPremium) }}</td>
                <td class="r mono" :class="pnlClass(r.hasClose ? r.closePremium : null)">{{ r.hasClose ? pctFmt(r.closePremium) : '—' }}</td>
                <td class="r"><span class="state"><i class="state__dot" :class="r.limitAgain ? 'is-up' : ''" />{{ r.limitAgain ? '再涨停' : '非板' }}</span></td>
              </tr>
            </tbody>
          </table>
          <p v-else class="nd-blank">暂无昨日涨停溢价与连板晋级数据。</p>
        </div>

        <!-- 雷达图 -->
        <div v-else-if="centerMode === 'radar'" class="radar-wrap">
          <NtConvictionRadar
            :tickets="filteredTickets"
            :selected-id="selected?.id ?? ''"
            :loading="loading"
            @select="selectTicket"
          />
          <div class="legend">
            <span><i class="legend__dot is-up" />买入信号</span>
            <span><i class="legend__dot is-down" />卖出 / 止盈</span>
            <span><i class="legend__dot is-warn" />存在异议 / 模型降级</span>
          </div>
        </div>

        <!-- 漏选表 -->
        <template v-else-if="deckTab === 'missed'">
          <table v-if="missed.length" class="nd-tbl nd-tbl--2">
            <thead>
              <tr>
                <th scope="col">标的 / 策略模板</th>
                <th scope="col" class="r">规则分</th>
                <th scope="col" class="r">综合分</th>
                <th scope="col">没选上的原因</th>
              </tr>
            </thead>
            <tbody>
              <tr
                v-for="m in missed.slice(0, MISSED_LIMIT)"
                :key="m.symbol + m.strategy"
                tabindex="0"
                :aria-selected="!selected && manualSymbol === m.symbol"
                title="在右侧执行舱快查"
                @click="loadManualQuote(m.symbol)"
                @keydown.enter.prevent="loadManualQuote(m.symbol)"
              >
                <td>
                  <div class="sym">
                    <SymbolName :code="m.symbol" mode="inline" :clickable="false" />
                    <span class="sym__sub">{{ strategyLabel(m.strategy) }}</span>
                  </div>
                </td>
                <td class="r mono">{{ m.ruleScore ?? '—' }}</td>
                <td class="r mono">{{ m.finalScore ?? '—' }}</td>
                <td><span class="state"><i class="state__dot is-warn" />{{ missLabel(m.reason) }}</span></td>
              </tr>
            </tbody>
          </table>
          <p v-if="missed.length > MISSED_LIMIT" class="foot-note">
            共 {{ missed.length }} 条，按规则分显示前 {{ MISSED_LIMIT }} 条。
            <button type="button" class="nd-link" @click="emit('navigate', 'autopilot')">看漏选归因</button>
          </p>
          <p v-if="!missed.length" class="nd-blank">今天没有漏选记录。</p>
        </template>

        <!-- 信号表 -->
        <template v-else>
          <table v-if="tabTickets.length" class="nd-tbl nd-tbl--2">
            <thead>
              <tr>
                <th scope="col">时间</th>
                <th scope="col">标的 / 策略模板</th>
                <th scope="col">方向</th>
                <th scope="col">综合分</th>
                <th scope="col" class="r">入场区间</th>
                <th scope="col" class="r">止损</th>
                <th scope="col" class="r">止盈</th>
                <th scope="col" class="r">盈亏比</th>
                <th scope="col" class="r">{{ deckTab === 'executed' ? '了结' : '有效期' }}</th>
                <th scope="col">状态</th>
              </tr>
            </thead>
            <tbody>
              <tr
                v-for="t in tabTickets"
                :key="t.id"
                tabindex="0"
                :aria-selected="selected?.id === t.id"
                @click="selectTicket(t.id)"
                @keydown.enter.prevent="selectTicket(t.id)"
              >
                <td class="mono t3">{{ t.time ? clock(t.time) : '—' }}</td>
                <td>
                  <div class="sym">
                    <SymbolName :code="t.symbol" mode="inline" :clickable="false" />
                    <span class="sym__sub">{{ strategyLabel(t.strategy) }}</span>
                  </div>
                </td>
                <td>
                  <span class="side-tag" :class="t.side === 'buy' ? 'is-up' : t.side === 'sell' ? 'is-down' : ''">{{ sideLabel(t.side) }}</span>
                </td>
                <td>
                  <span class="score" :class="{ 'is-high': (scoreOf(t) ?? 0) >= 85 && !t.degraded }" :title="t.degraded ? '模型降级，显示规则分' : '综合分'">
                    <span class="mono">{{ scoreOf(t) ?? '—' }}</span>
                    <span class="score__bar"><i :style="{ width: `${Math.max(0, Math.min(100, scoreOf(t) ?? 0))}%` }" /></span>
                    <small v-if="t.degraded">规则</small>
                  </span>
                </td>
                <td class="r mono">{{ price(t.entryLow) }}<span class="t3"> – </span>{{ price(t.entryHigh) }}</td>
                <td class="r mono">{{ price(t.stop) }}</td>
                <td class="r mono">{{ price(t.take) }}</td>
                <td class="r mono">{{ riskRewardOf(t) }}</td>
                <td class="r mono t2">{{ t.lane === 'executed' ? (t.closedAt ? clock(t.closedAt) : '—') : laneRemainText(t.validUntil, nowTick) }}</td>
                <td>
                  <span class="state" :class="`is-${ticketState(t).tone}`">
                    <i class="state__dot" />{{ ticketState(t).text }}
                  </span>
                </td>
              </tr>
            </tbody>
          </table>
          <p v-else-if="!signalStore.ready" class="nd-blank">信号还没同步，稍等或点「刷新」。</p>
          <p v-else class="nd-blank">
            {{ radarFilter === 'all' ? (deckTab === 'executed' ? '今天还没有已执行的信号。' : '当前没有待执行信号。') : '当前筛选下没有信号。' }}
          </p>
        </template>
      </section>

      <!-- 智脑简报 -->
      <section class="nd-sec row" aria-label="智脑简报">
        <header class="nd-sec__head">
          <h2 class="nd-sec__title nd-sec__title--ai"><span aria-hidden="true">✦</span>智脑简报</h2>
          <span v-if="briefing?.createdAt" class="nd-sec__hint">生成于 <span class="mono">{{ clock(briefing.createdAt) }}</span></span>
          <div class="nd-sec__meta">
            <span v-if="briefing?.degraded" class="nd-tag nd-tag--warn">模型降级</span>
            <span v-else-if="briefing" class="nd-tag nd-tag--ai">
              {{ briefing.omittedCount ? `略 ${briefing.omittedCount} 项无出处` : '三档核对通过' }}
            </span>
            <button type="button" class="nd-link" @click="emit('navigate', 'intel')">情报与追踪</button>
          </div>
        </header>

        <div class="brief-body">
          <template v-if="briefing && (briefing.headline || briefing.marketView || briefing.news.length)">
            <p v-if="briefing.headline" class="brief-headline">{{ briefing.headline }}</p>
            <p v-if="briefing.marketView" class="brief-view">{{ briefing.marketView }}</p>
            <p v-else-if="briefing.reason" class="brief-view">{{ briefing.reason }}</p>
            <ul v-if="briefing.news.length && !briefing.marketView" class="brief-news">
              <li v-for="n in briefing.news.slice(0, 4)" :key="n.id || n.title">
                <span class="mono imp-tag">P{{ n.importance ?? '—' }}</span>
                <SymbolName v-if="n.symbol" :code="n.symbol" mode="inline" />
                <span class="news-title">{{ n.title }}</span>
              </li>
            </ul>
            <div v-if="briefing.evidence.length" class="cite-row">
              <button
                v-for="(ev, idx) in briefing.evidence.slice(0, 6)"
                :key="`${ev.field}-${idx}`"
                type="button"
                class="cite-chip"
                :class="{
                  warn: ev.verdict === 'omitted',
                  active: activeEvidence?.field === ev.field && activeEvidence?.span === ev.span,
                }"
                @click="toggleEvidence(ev)"
              >
                E{{ idx + 1 }} · {{ verdictText(ev.verdict) }} · {{ ev.field || ev.span }}
              </button>
            </div>
            <div v-if="activeEvidence" class="cite-detail">
              <strong>{{ activeEvidence.field }}（{{ activeEvidence.span || '—' }}）</strong>
              <span>{{ activeEvidence.match || '无出处，正文已替换为「（略※）」' }}</span>
            </div>
          </template>
          <p v-else class="nd-blank empty--inline">
            今日晨报还没生成或模型没配置。可以去「情报与追踪」手动生成，或者先按规则分和行情操作。
          </p>
        </div>
      </section>
    </div>

    <!-- 右侧随行执行舱：选中信号时看票，否则是任意标的快查；下方是随行账本 -->
    <div class="deck-side">
      <aside class="cabin-shell" aria-label="随行决策与执行舱">
        <template v-if="selected">
          <header class="cabin-head">
            <div class="cabin-head__left">
              <div class="cabin-title-row">
                <SymbolName :code="selected.symbol" mode="inline" />
                <span class="side-pill" :class="selected.side === 'buy' ? 'up' : 'down'">
                  {{ sideLabel(selected.side) }}
                </span>
              </div>
              <div class="cabin-meta mono">
                <span>{{ strategyLabel(selected.strategy) }}</span>
                <span>·</span>
                <span>{{ laneRemainText(selected.validUntil, nowTick) }}</span>
              </div>
            </div>

            <div class="cabin-head__right">
              <div class="hero-price mono">
                {{ currentAnchorPrice != null ? price(currentAnchorPrice) : '—' }}
              </div>
              <div class="score-sub mono">
                {{ selected.degraded ? `规则 ${selected.ruleScore ?? '—'}` : `四维 ${selected.score ?? '—'}` }}
              </div>
            </div>
          </header>

          <NtDebateSplitBar
            :votes="selected.votes"
            :objections="selected.objections"
            :degraded="selected.degraded"
            :focus-dim="focusDim"
            @point-dim="toggleFocusDim"
          />

          <NtPriceRuler
            :entry-low="selected.entryLow"
            :entry-high="selected.entryHigh"
            :entry="selected.entry"
            :current-price="selectedPosition?.lastPrice ?? null"
            :stop="selected.stop"
            :take="selected.take"
            :atr="selected.atr"
            :side="selected.side"
          />

          <div class="reasons-box">
            <div class="reasons-head">
              <span>研判依据与异议</span>
              <div class="reasons-links">
                <button type="button" class="nd-link" @click="emit('navigate', 'intel')">事件-价格轴</button>
                <button type="button" class="nd-link nd-link--ai" @click="emit('open-ai')">✦ 智脑追问</button>
              </div>
            </div>

            <ul v-if="selected.objections.length" class="obj-list">
              <li v-for="(obj, i) in selected.objections" :key="i">⚠ {{ obj }}</li>
            </ul>

            <ul v-if="selected.reasons.length" class="reason-list">
              <li v-for="(r, i) in selected.reasons.slice(0, 3)" :key="i">{{ r }}</li>
            </ul>
            <p v-else class="reason-empty">
              {{ selected.degraded ? '规则分：模型降级，无研判正文。' : '暂无文字研判，请以四维数值与风控试算为准。' }}
            </p>
          </div>
        </template>

        <!-- 没有选中信号时：任意标的快查与下单 -->
        <template v-else>
          <header class="cabin-head">
            <div class="cabin-head__left">
              <div class="cabin-title-row">
                <SymbolName :code="manualSymbol" mode="inline" />
                <span class="side-pill" :class="manualSide === 'buy' ? 'up' : 'down'">
                  快查 · {{ sideLabel(manualSide) }}
                </span>
              </div>
              <form class="quick-lookup" @submit.prevent="loadManualQuote()">
                <input v-model="manualCodeInput" type="text" class="quick-lookup__in mono" placeholder="输入代码如 600519" />
                <NtButton size="sm" :loading="manualQuoteBusy" @click="loadManualQuote()">查行情</NtButton>
              </form>
            </div>

            <div class="cabin-head__right">
              <div class="hero-price mono" :class="manualQuote?.found ? pnlClass(manualQuote.pctChg) : ''">
                {{ manualQuote?.found && manualQuote.last > 0 ? price(manualQuote.last) : '—' }}
              </div>
              <div class="score-sub mono" :class="manualQuote?.found ? pnlClass(manualQuote.pctChg) : ''">
                <template v-if="manualQuote?.found && manualQuote.prevClose > 0">
                  {{ manualQuote.pctChg > 0 ? '+' : '' }}{{ ppText(manualQuote.pctChg, 2) }}
                </template>
                <template v-else>无实时盘口</template>
              </div>
            </div>
          </header>

          <div v-if="manualQuote?.found" class="quote-mini mono">
            <span>涨停 <em class="up">{{ manualQuote.limitUp > 0 ? price(manualQuote.limitUp) : '—' }}</em></span>
            <span>跌停 <em class="down">{{ manualQuote.limitDown > 0 ? price(manualQuote.limitDown) : '—' }}</em></span>
            <span>换手 {{ manualQuote.turnoverRate > 0 ? `${manualQuote.turnoverRate.toFixed(2)}%` : '—' }}</span>
            <span>{{ manualQuote.source || '—' }}</span>
          </div>

          <div class="manual-controls">
            <div class="side-toggle">
              <button type="button" class="side-btn" :class="{ active: manualSide === 'buy', up: manualSide === 'buy' }" @click="manualSide = 'buy'">
                买入
              </button>
              <button type="button" class="side-btn" :class="{ active: manualSide === 'sell', down: manualSide === 'sell' }" @click="manualSide = 'sell'">
                卖出
              </button>
            </div>
            <div class="size-chips">
              <button type="button" class="sz-chip mono" @click="orderForm.volume = String(minBuyLot(manualSymbol))">{{ minBuyLot(manualSymbol) }}股</button>
              <button type="button" class="sz-chip mono" @click="applySizeFraction(0.25)">25%</button>
              <button type="button" class="sz-chip mono" @click="applySizeFraction(0.5)">50%</button>
              <button type="button" class="sz-chip mono" @click="applySizeFraction(1)">全仓</button>
              <button type="button" class="nd-link" @click="emit('open-panel', 'market', { symbol: manualSymbol })">K线</button>
              <button type="button" class="nd-link nd-link--ai" @click="emit('open-ai')">✦智脑</button>
            </div>
          </div>
        </template>

        <NtRiskGateStrip :gates="riskGates" @inspect="(p) => emit('open-panel', p)" />

        <!-- 两段式下单：先风控试算，通过后才能确认 -->
        <div class="exec-box">
          <div class="exec-inputs">
            <label class="exec-field">
              <span>限价 (元)</span>
              <input v-model="orderForm.price" type="number" step="0.01" class="mono" placeholder="0.00" />
            </label>
            <label class="exec-field">
              <span>数量 (股)</span>
              <input v-model="orderForm.volume" type="number" step="1" class="mono" :placeholder="String(minBuyLot(activeExecSymbol))" />
            </label>
            <div class="exec-field">
              <span>占权益</span>
              <strong class="mono accent">{{ orderWeightText }}</strong>
            </div>
          </div>

          <p v-if="execFeedback" class="exec-feedback" :class="`exec-feedback--${execFeedback.tone}`">
            {{ execFeedback.text }}
          </p>

          <div class="exec-actions">
            <button
              type="button"
              class="btn-trial"
              :disabled="previewBusy || auth.isViewer()"
              @click="runPreview"
            >
              {{ previewBusy ? '试算中…' : '① 风控试算' }}
            </button>
            <button
              type="button"
              class="btn-confirm"
              :class="activeExecSide === 'sell' ? 'sell' : 'buy'"
              :disabled="!canConfirmOrder"
              @click="confirmAndPlace"
            >
              {{ submitBusy ? '提交中…' : `② 确认${account.book === 'LIVE' ? '实盘' : '模拟'}${sideLabel(activeExecSide)}` }}
            </button>
            <button
              v-if="selected"
              type="button"
              class="btn-plan"
              :disabled="planBusy || auth.isViewer()"
              title="按规则价格生成条件巡航单草稿"
              @click="sendToAutopilot"
            >
              转L2
            </button>
          </div>
        </div>
      </aside>

      <!-- 随行账本：持仓 / 委托 / 成交 -->
      <section class="cabin-shell port-card" aria-label="随行持仓与当日委托">
        <header class="port-head">
          <div class="port-tabs">
            <button type="button" class="chip" :class="{ active: portTab === 'positions' }" @click="portTab = 'positions'">
              持仓 ({{ account.positions.length }})
            </button>
            <button type="button" class="chip" :class="{ active: portTab === 'orders' }" @click="portTab = 'orders'">
              委托 ({{ trade.orders.length }})
            </button>
            <button type="button" class="chip" :class="{ active: portTab === 'fills' }" @click="portTab = 'fills'">
              成交 ({{ trade.fills.length }})
            </button>
          </div>
          <button type="button" class="nd-link" @click="emit('open-panel', 'trade')">完整账本 →</button>
        </header>

        <template v-if="portTab === 'positions'">
          <div v-if="account.positions.length" class="port-list">
            <div
              v-for="pos in account.positions.slice(0, 6)"
              :key="pos.symbol"
              class="port-row click-row"
              role="button"
              tabindex="0"
              @click="manualSide = 'sell'; loadManualQuote(pos.symbol)"
              @keydown.enter.prevent="manualSide = 'sell'; loadManualQuote(pos.symbol)"
              @keydown.space.prevent="manualSide = 'sell'; loadManualQuote(pos.symbol)"
            >
              <div class="port-row__l">
                <SymbolName :code="pos.symbol" mode="inline" />
                <span class="mono port-sub">持 {{ pos.quantity ?? '—' }} / 可卖 {{ pos.available ?? '—' }}</span>
              </div>
              <div class="port-row__r mono">
                <strong>{{ price(pos.lastPrice) }}</strong>
                <span class="port-sub">成本 {{ price(pos.avgCost) }}</span>
              </div>
            </div>
          </div>
          <p v-else class="port-empty">当前 {{ account.book }} 账本空仓（可用资金 {{ account.cash != null ? `${(account.cash / 10000).toFixed(2)} 万` : '—' }}）。</p>
        </template>

        <template v-else-if="portTab === 'orders'">
          <div v-if="trade.orders.length" class="port-list">
            <div v-for="o in trade.orders.slice(0, 5)" :key="o.id" class="port-row">
              <div class="port-row__l">
                <div class="port-row__top">
                  <SymbolName :code="o.symbol" mode="inline" />
                  <span :class="o.side === 'buy' ? 'up' : 'down'">{{ sideLabel(o.side) }}</span>
                </div>
                <span class="mono port-sub">{{ price(o.price) }} × {{ o.volume ?? '—' }} · {{ orderStatusLabel(o.status) }}</span>
              </div>
              <div class="port-row__r">
                <NtButton
                  v-if="!auth.isViewer() && canCancelOrder(o.status)"
                  size="sm"
                  variant="quiet"
                  :loading="cancelBusyId === o.id"
                  @click="cancelOneOrder(o.id)"
                >
                  撤单
                </NtButton>
                <span v-else class="mono port-sub">{{ o.filled ?? 0 }} 成交</span>
              </div>
            </div>
          </div>
          <p v-else class="port-empty">当前 {{ account.book }} 账本暂无委托记录。</p>
        </template>

        <template v-else>
          <div v-if="trade.fills.length" class="port-list">
            <div v-for="f in trade.fills.slice(0, 5)" :key="f.id + f.time" class="port-row">
              <div class="port-row__l">
                <SymbolName :code="f.symbol" mode="inline" />
                <span class="mono port-sub">{{ clock(f.time) }}</span>
              </div>
              <div class="port-row__r mono">
                <strong :class="f.side === 'buy' ? 'up' : 'down'">{{ sideLabel(f.side) }} {{ price(f.price) }}</strong>
                <span class="port-sub">{{ f.qty ?? '—' }} 股</span>
              </div>
            </div>
          </div>
          <p v-else class="port-empty">今日暂无成交回报。</p>
        </template>
      </section>
    </div>
  </div>
</template>

<style scoped>
/* ── 一张舱面：左主区 + 右随行执行舱，内部发丝线分区（曜石 B3） ─────────────── */
.deck {
  display: grid;
  grid-template-columns: minmax(0, 1fr) clamp(380px, 28%, 520px);
  align-items: start;
  min-width: 0;
  background: var(--nt-stage-light, none), var(--nt-bg-1);
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-l);
  box-shadow: var(--nt-edge-light);
}

.deck-main {
  min-width: 0;
  container: deck-main / inline-size;
}

.deck-main > .row {
  border-top: 1px solid var(--nt-border-1);
}

.deck-error {
  padding: 12px var(--nt-gutter, 20px) 0;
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

.accent {
  color: var(--nt-accent);
}

.t2 {
  color: var(--nt-text-2);
}

.t3 {
  color: var(--nt-text-3);
}

/* ── 首行：今日盈亏 + 今日链路 ─────────────────────────────────────────────── */
.hero-row {
  display: grid;
  grid-template-columns: minmax(220px, 280px) minmax(0, 1fr);
  gap: 32px;
  padding: 20px var(--nt-gutter, 20px);
}

.hero {
  min-width: 0;
}

.hero__label {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: var(--nt-fs-caption);
  line-height: 20px;
  color: var(--nt-text-2);
}

.hero__value {
  margin-top: 4px;
  font-family: var(--nt-font-display, var(--nt-font-sans));
  font-size: var(--nt-fs-display, 40px);
  line-height: 44px;
  font-weight: 600;
  letter-spacing: -0.03em;
  color: var(--nt-text-0);
  white-space: nowrap;
}

.hero__value.dim {
  color: var(--nt-text-3);
}

.hero__sub {
  margin-top: 8px;
  display: flex;
  flex-wrap: wrap;
  gap: 4px 16px;
  font-size: var(--nt-fs-caption);
  line-height: 16px;
  color: var(--nt-text-3);
}

.hero__sub .mono {
  margin-left: 4px;
  color: var(--nt-text-2);
}

.hero__hint {
  margin: 8px 0 0;
  font-size: var(--nt-fs-micro);
  color: var(--nt-warn);
}

.hero-row__spine {
  min-width: 0;
}

/* ── 主线板块 ─────────────────────────────────────────────────────────────── */
.sector-row {
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 8px var(--nt-gutter, 20px);
  min-width: 0;
}

.sector-row__label {
  flex: none;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.sector-row__list {
  display: flex;
  gap: 8px;
  min-width: 0;
  overflow-x: auto;
  scrollbar-width: none;
}

.sector-pill {
  flex: none;
  display: inline-flex;
  align-items: baseline;
  gap: 8px;
  height: 28px;
  padding: 0 8px;
  border: 0;
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-2);
  color: var(--nt-text-1);
  font: inherit;
  font-size: var(--nt-fs-caption);
  line-height: 28px;
  cursor: pointer;
  transition: background var(--nt-transition);
}

.sector-pill:hover {
  background: var(--nt-bg-3);
}

.sector-pill:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.sector-pill__name {
  font-weight: 500;
}

.tabs {
  display: flex;
  align-self: stretch;
  gap: 4px;
}

.tab {
  position: relative;
  display: inline-flex;
  align-items: center;
  gap: 8px;
  padding: 0 8px;
  border: 0;
  background: none;
  color: var(--nt-text-3);
  font: inherit;
  font-size: var(--nt-fs-body);
  font-weight: 500;
  white-space: nowrap;
  cursor: pointer;
  transition: color var(--nt-transition);
}

.tab .mono {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.tab:hover {
  color: var(--nt-text-1);
}

.tab[aria-selected='true'] {
  color: var(--nt-text-1);
}

.tab[aria-selected='true']::after {
  content: '';
  position: absolute;
  left: 8px;
  right: 8px;
  bottom: -4px;
  height: 2px;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-accent);
}

.tab:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
  border-radius: var(--nt-radius-s);
}

.sym {
  display: flex;
  flex-direction: column;
  gap: 0;
  min-width: 0;
}

.sym__sub {
  font-size: var(--nt-fs-micro);
  line-height: 16px;
  color: var(--nt-text-3);
}

.side-tag {
  display: inline-flex;
  align-items: center;
  height: 20px;
  padding: 0 8px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-2);
  color: var(--nt-text-2);
  font-size: var(--nt-fs-micro);
  font-weight: 500;
}

.side-tag.is-up {
  color: var(--nt-up);
  background: var(--nt-up-soft);
}

.side-tag.is-down {
  color: var(--nt-down);
  background: var(--nt-down-soft);
}

.score {
  display: inline-flex;
  align-items: center;
  gap: 8px;
}

.score .mono {
  min-width: 20px;
  text-align: right;
}

.score__bar {
  width: 40px;
  height: 4px;
  overflow: hidden;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-bg-3);
}

.score__bar i {
  display: block;
  height: 100%;
  border-radius: inherit;
  background: var(--nt-text-3);
}

.score.is-high .mono {
  color: var(--nt-text-0);
}

.score.is-high .score__bar i {
  background: var(--nt-accent);
}

.score small {
  font-size: var(--nt-fs-micro);
  color: var(--nt-warn);
}

.state {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  color: var(--nt-text-2);
  white-space: nowrap;
}

.state__dot {
  flex: none;
  width: 6px;
  height: 6px;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-text-3);
}

.state.is-accent .state__dot,
.state__dot.is-accent {
  background: var(--nt-accent);
}

.state.is-warn .state__dot,
.state__dot.is-warn {
  background: var(--nt-warn);
}

.state.is-ok .state__dot {
  background: var(--nt-success);
}

.state.is-up,
.state.is-up .state__dot,
.state__dot.is-up {
  color: var(--nt-up);
  background: none;
}

.state__dot.is-up,
.state.is-up .state__dot {
  background: var(--nt-up);
}

.state.is-down {
  color: var(--nt-down);
}

.state.is-down .state__dot {
  background: var(--nt-down);
}

.empty--inline {
  padding: 0;
}

.foot-note {
  margin: 0;
  padding: 12px var(--nt-gutter, 20px);
  display: flex;
  align-items: center;
  gap: 12px;
  border-top: 1px solid var(--nt-border-0);
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

/* ── 连板与昨板溢价 ───────────────────────────────────────────────────────── */
.ladder-kpi-row {
  display: flex;
  flex-wrap: wrap;
  align-items: flex-end;
  gap: 12px 32px;
  padding: 12px var(--nt-gutter, 20px) 16px;
  border-top: 1px solid var(--nt-border-0);
}

.lad-kpi {
  display: flex;
  flex-direction: column;
  gap: 0;
}

.lad-kpi__k {
  font-size: var(--nt-fs-caption);
  line-height: 16px;
  color: var(--nt-text-3);
}

.lad-kpi strong {
  margin-top: 4px;
  font-size: var(--nt-fs-num-lg);
  line-height: 24px;
  font-weight: 500;
  color: var(--nt-text-1);
}

.lad-kpi small {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.lad-more {
  margin-left: auto;
}

/* ── 雷达 ─────────────────────────────────────────────────────────────────── */
.radar-wrap {
  padding: 0 var(--nt-gutter, 20px) 16px;
  border-top: 1px solid var(--nt-border-0);
}

.legend {
  display: flex;
  flex-wrap: wrap;
  gap: 8px 16px;
  padding-top: 12px;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.legend span {
  display: inline-flex;
  align-items: center;
  gap: 8px;
}

.legend__dot {
  width: 8px;
  height: 8px;
  border-radius: var(--nt-radius-pill);
}

.legend__dot.is-up {
  background: var(--nt-up);
}

.legend__dot.is-down {
  background: var(--nt-down);
}

.legend__dot.is-warn {
  background: none;
  box-shadow: inset 0 0 0 2px var(--nt-warn);
}

/* ── 智脑简报 ─────────────────────────────────────────────────────────────── */
.brief-body {
  padding: 4px var(--nt-gutter, 20px) 20px;
}

.brief-headline {
  margin: 0;
  max-width: 72ch;
  font-size: var(--nt-fs-num-lg);
  line-height: 28px;
  font-weight: 600;
  color: var(--nt-text-1);
  text-wrap: balance;
}

.brief-view {
  margin: 8px 0 0;
  max-width: 72ch;
  font-size: var(--nt-fs-body);
  line-height: 20px;
  color: var(--nt-text-2);
  text-wrap: pretty;
}

.brief-news {
  margin: 12px 0 0;
  padding: 0;
  list-style: none;
  display: grid;
  gap: 8px;
}

.brief-news li {
  display: flex;
  align-items: baseline;
  gap: 8px;
  min-width: 0;
  font-size: var(--nt-fs-body);
  color: var(--nt-text-1);
}

.imp-tag {
  flex: none;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.news-title {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.cite-row {
  margin-top: 12px;
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}

.cite-chip {
  height: 24px;
  padding: 0 8px;
  border: 0;
  border-radius: var(--nt-radius-s);
  background: var(--nt-ai-soft);
  color: var(--nt-ai);
  font-family: var(--nt-font-mono);
  font-size: var(--nt-fs-micro);
  cursor: pointer;
}

.cite-chip.warn {
  background: var(--nt-bg-2);
  color: var(--nt-text-3);
}

.cite-chip.active,
.cite-chip:hover {
  box-shadow: inset 0 0 0 1px currentColor;
}

.cite-chip:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.cite-detail {
  margin-top: 8px;
  display: grid;
  gap: 4px;
  padding: 8px 12px;
  border-radius: var(--nt-radius-m);
  background: var(--nt-bg-0);
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
}

.cite-detail strong {
  font-weight: 500;
  color: var(--nt-text-1);
}

/* ── 右侧随行执行舱：粘在视口内，主操作永远看得见 ─────────────────────────── */
.deck-side {
  position: sticky;
  top: 0;
  align-self: start;
  min-width: 0;
  max-height: calc(100dvh - 128px);
  overflow-y: auto;
  border-left: 1px solid var(--nt-border-1);
}

.cabin-shell {
  display: flex;
  flex-direction: column;
  gap: 16px;
  padding: 16px var(--nt-gutter, 20px);
}

.cabin-shell + .cabin-shell {
  border-top: 1px solid var(--nt-border-1);
}

.cabin-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 16px;
}

.cabin-head__left {
  flex: 1 1 auto;
  display: grid;
  gap: 8px;
  min-width: 0;
}

.cabin-title-row {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  font-size: var(--nt-fs-title);
  font-weight: 600;
  color: var(--nt-text-1);
}

.side-pill {
  flex: none;
  display: inline-flex;
  align-items: center;
  height: 20px;
  padding: 0 8px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-2);
  color: var(--nt-text-2);
  font-size: var(--nt-fs-micro);
  font-weight: 500;
}

.side-pill.up {
  color: var(--nt-up);
  background: var(--nt-up-soft);
}

.side-pill.down {
  color: var(--nt-down);
  background: var(--nt-down-soft);
}

.cabin-meta {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.cabin-head__right {
  flex: none;
  text-align: right;
}

.hero-price {
  font-family: var(--nt-font-display, var(--nt-font-sans));
  font-variant-numeric: tabular-nums;
  font-size: var(--nt-fs-hero);
  line-height: 32px;
  font-weight: 600;
  letter-spacing: -0.02em;
  color: var(--nt-text-0);
}

.hero-price.up {
  color: var(--nt-up);
}

.hero-price.down {
  color: var(--nt-down);
}

.score-sub {
  margin-top: 4px;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.quick-lookup {
  display: flex;
  align-items: center;
  gap: 8px;
}

.quick-lookup :deep(.nt-btn) {
  flex-shrink: 0;
  white-space: nowrap;
}

.quick-lookup__in {
  flex: 1 1 auto;
  width: 0;
  min-width: 96px;
  max-width: 160px;
  height: var(--nt-ctl-h, 32px);
  padding: 0 12px;
  border: 0;
  border-radius: var(--nt-radius-m);
  background: var(--nt-bg-0);
  box-shadow: inset 0 0 0 1px var(--nt-border-1);
  color: var(--nt-text-1);
  font-size: var(--nt-fs-body);
  outline: none;
}

.quick-lookup__in:focus {
  box-shadow: inset 0 0 0 1px var(--nt-accent);
}

.quote-mini {
  display: grid;
  grid-template-columns: repeat(4, auto);
  justify-content: space-between;
  gap: 8px 16px;
  padding: 8px 12px;
  border-radius: var(--nt-radius-m);
  background: var(--nt-bg-0);
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.quote-mini em {
  font-style: normal;
}

.manual-controls {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 8px 12px;
}

.side-toggle {
  display: flex;
  gap: 2px;
  padding: 2px;
  border-radius: var(--nt-radius-m);
  background: var(--nt-bg-0);
  box-shadow: inset 0 0 0 1px var(--nt-border-0);
}

.side-btn {
  height: 28px;
  padding: 0 16px;
  border: 0;
  border-radius: var(--nt-radius-s);
  background: none;
  color: var(--nt-text-3);
  font: inherit;
  font-size: var(--nt-fs-body);
  font-weight: 500;
  cursor: pointer;
}

.side-btn.active {
  background: var(--nt-bg-2);
  color: var(--nt-text-1);
}

.side-btn.active.up {
  color: var(--nt-up);
  background: var(--nt-up-soft);
}

.side-btn.active.down {
  color: var(--nt-down);
  background: var(--nt-down-soft);
}

.size-chips {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
}

.sz-chip {
  height: 24px;
  padding: 0 8px;
  border: 0;
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-2);
  color: var(--nt-text-2);
  font-size: var(--nt-fs-caption);
  cursor: pointer;
}

.sz-chip:hover {
  background: var(--nt-bg-3);
  color: var(--nt-text-1);
}

.side-btn:focus-visible,
.sz-chip:focus-visible,
.chip:focus-visible,
.btn-trial:focus-visible,
.btn-confirm:focus-visible,
.btn-plan:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.reasons-box {
  display: grid;
  gap: 8px;
}

.reasons-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  color: var(--nt-text-2);
}

.reasons-links {
  display: flex;
  gap: 12px;
}

.obj-list,
.reason-list {
  margin: 0;
  padding: 0;
  list-style: none;
  display: grid;
  gap: 8px;
}

.obj-list li,
.reason-list li {
  font-size: var(--nt-fs-caption);
  line-height: 20px;
  color: var(--nt-text-2);
  text-wrap: pretty;
}

.obj-list li {
  color: var(--nt-warn);
}

.reason-empty {
  margin: 0;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

/* 下单区粘在执行舱底部：执行舱内容再长，试算与确认按钮也一直看得见 */
.exec-box {
  position: sticky;
  bottom: 0;
  z-index: 1;
  display: grid;
  gap: 12px;
  margin: 0 calc(-1 * var(--nt-gutter, 20px)) -16px;
  padding: 16px var(--nt-gutter, 20px);
  border-top: 1px solid var(--nt-border-1);
  background: var(--nt-bg-1);
}

.exec-inputs {
  display: grid;
  grid-template-columns: minmax(0, 1fr) minmax(0, 1fr) minmax(72px, 0.6fr);
  gap: 12px;
}

.exec-field {
  display: grid;
  gap: 4px;
  min-width: 0;
}

.exec-field > span {
  font-size: var(--nt-fs-caption);
  line-height: 16px;
  color: var(--nt-text-3);
}

.exec-field input {
  width: 100%;
  min-width: 0;
  height: 36px;
  padding: 0 12px;
  border: 0;
  border-radius: var(--nt-radius-m);
  background: var(--nt-bg-0);
  box-shadow: inset 0 0 0 1px var(--nt-border-1);
  color: var(--nt-text-1);
  font-size: var(--nt-fs-panel);
  outline: none;
  transition: box-shadow var(--nt-transition);
}

.exec-field input:focus {
  box-shadow: inset 0 0 0 1px var(--nt-accent);
}

.exec-field strong {
  height: 36px;
  display: flex;
  align-items: center;
  font-size: var(--nt-fs-panel);
  font-weight: 500;
}

.exec-feedback {
  margin: 0;
  padding: 8px 12px;
  border-radius: var(--nt-radius-m);
  font-size: var(--nt-fs-caption);
  line-height: 20px;
  text-wrap: pretty;
}

.exec-feedback--ok {
  color: var(--nt-success);
  background: var(--nt-success-soft);
}

.exec-feedback--warn {
  color: var(--nt-warn);
  background: var(--nt-warn-soft);
}

.exec-feedback--error {
  color: var(--nt-danger);
  background: var(--nt-danger-soft);
}

.exec-actions {
  display: flex;
  gap: 8px;
}

.btn-trial,
.btn-confirm,
.btn-plan {
  height: var(--nt-ctl-h-lg, 44px);
  padding: 0 16px;
  border: 0;
  border-radius: var(--nt-radius-m);
  font: inherit;
  font-size: var(--nt-fs-panel);
  font-weight: 600;
  white-space: nowrap;
  cursor: pointer;
  transition:
    background var(--nt-transition),
    color var(--nt-transition),
    transform var(--nt-dur-1, 120ms) var(--nt-ease, ease-out);
}

.btn-trial:active:not(:disabled),
.btn-confirm:active:not(:disabled) {
  transform: scale(0.98);
}

/* 第一步：次操作 */
.btn-trial {
  flex: 1 1 0;
  background: var(--nt-bg-2);
  color: var(--nt-text-1);
  box-shadow: inset 0 0 0 1px var(--nt-border-2);
}

.btn-trial:hover:not(:disabled) {
  background: var(--nt-bg-3);
}

/* 第二步：实色主操作（方向写在文字里，红绿只表示涨跌） */
.btn-confirm {
  flex: 1.4 1 0;
  background: var(--nt-accent);
  color: var(--nt-on-accent);
}

.btn-confirm:hover:not(:disabled) {
  background: color-mix(in oklab, var(--nt-accent) 88%, var(--nt-text-0));
}

.btn-plan {
  flex: none;
  padding: 0 12px;
  background: none;
  color: var(--nt-text-2);
  box-shadow: inset 0 0 0 1px var(--nt-border-1);
}

.btn-plan:hover:not(:disabled) {
  color: var(--nt-text-1);
  background: var(--nt-bg-2);
}

.btn-trial:disabled,
.btn-confirm:disabled,
.btn-plan:disabled {
  background: var(--nt-bg-2);
  color: var(--nt-text-3);
  box-shadow: none;
  cursor: not-allowed;
}

/* ── 随行账本 ─────────────────────────────────────────────────────────────── */
.port-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
}

.port-tabs {
  display: flex;
  gap: 2px;
  padding: 2px;
  border-radius: var(--nt-radius-m);
  background: var(--nt-bg-0);
  box-shadow: inset 0 0 0 1px var(--nt-border-0);
}

.chip {
  height: 24px;
  padding: 0 8px;
  border: 0;
  border-radius: var(--nt-radius-s);
  background: none;
  color: var(--nt-text-3);
  font: inherit;
  font-size: var(--nt-fs-caption);
  white-space: nowrap;
  cursor: pointer;
}

.chip:hover {
  color: var(--nt-text-1);
}

.chip.active {
  background: var(--nt-bg-2);
  color: var(--nt-text-1);
}

.port-list {
  display: grid;
  margin: 0 -8px;
}

.port-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  min-height: 48px;
  padding: 4px 8px;
  border-radius: var(--nt-radius-s);
}

.port-row + .port-row {
  box-shadow: inset 0 1px 0 var(--nt-border-0);
}

.port-row.click-row {
  cursor: pointer;
}

.port-row.click-row:hover {
  background: var(--nt-bg-2);
}

.port-row.click-row:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: -2px;
}

.port-row__l {
  display: grid;
  gap: 0;
  min-width: 0;
}

.port-row__top {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: var(--nt-fs-body);
}

.port-row__r {
  flex: none;
  display: grid;
  justify-items: end;
  gap: 0;
  font-size: var(--nt-fs-body);
}

.port-row__r strong {
  font-weight: 500;
  color: var(--nt-text-1);
}

.port-sub {
  font-size: var(--nt-fs-micro);
  line-height: 16px;
  color: var(--nt-text-3);
}

.port-empty {
  margin: 0;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

/* ── 响应式：窄主区收单列；视口不够两栏时执行舱落到下方 ─────────────────── */
@container deck-main (max-width: 760px) {
  .hero-row {
    grid-template-columns: minmax(0, 1fr);
    gap: 20px;
  }

  .nd-sec__head {
    flex-wrap: wrap;
  }
}

@media (max-width: 1279px) {
  .deck {
    grid-template-columns: minmax(0, 1fr);
  }

  .deck-side {
    position: static;
    max-height: none;
    overflow: visible;
    border-left: 0;
    border-top: 1px solid var(--nt-border-1);
  }
}
</style>
