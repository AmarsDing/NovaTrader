<script setup lang="ts">
/**
 * ① 作战中枢（NovaTrader Next V2）：
 * 显式 Bento 非对称双栏（~64% 左侧主决策画布 + ~36% 右侧随行执行舱）。
 * - 顶层：市场情绪气候仪（NtRegimeRibbon）
 * - 主卡：催化强度 × 四维信念共振雷达（NtConvictionRadar）↔ 高密度金融账簿双模切换
 * - AI 域卡：结论前置盘中简报 + 数字三档核对可点击溯源芯片
 * - 右侧随行舱：多空博弈分裂条 + 规则定价 R 倍数标尺 + 5 道风控闸门灯 + 两段试算确认下单 / 转 L2 条件单
 * 100% 接真 store / 真 API，严格遵守「没取到 ≠ 0」与 Fail-Closed 风控纪律。
 */
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { getBriefing, type Briefing, type EvidenceItem } from '@/api/brain'
import { getConfigValues } from '@/api/config'
import { listSources, type DataSource } from '@/api/datahub'
import { createPlan } from '@/api/automation'
import { getLadder, getLimitPremium, getQuote, type LadderSummary, type PremiumSummary, type QuoteView } from '@/api/market'
import { getRiskReport, previewOrder, type PreviewReply, type RiskReport } from '@/api/risk'
import { cancelOrder, placeOrder } from '@/api/trade'
import NtDebateSplitBar from '@/display/NtDebateSplitBar.vue'
import NtPriceRuler from '@/display/NtPriceRuler.vue'
import NtRegimeRibbon from '@/display/NtRegimeRibbon.vue'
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
  buildTickets,
  countBlockedSources,
  laneRemainText,
  riskRewardOf,
  type DeskTicket,
} from '@/view/decision-desk'
import { pendingTradeKey, readPendingTrade } from '@/view/trade-draft'
import { canCancelOrder, clock, messageOf, orderStatusLabel, pnlClass, ppText, price, ratioPct, sideLabel, strategyLabel } from '@/utils/format'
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
const centerMode = ref<'radar' | 'ledger' | 'ladder'>('radar')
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

const filteredTickets = computed<DeskTicket[]>(() =>
  allTickets.value.filter((t) => {
    const score = t.degraded ? (t.ruleScore ?? 0) : (t.score ?? 0)
    if (radarFilter.value === 'gold') return score >= 80 && !t.degraded && t.objections.length === 0
    if (radarFilter.value === 'buy') return t.side === 'buy'
    if (radarFilter.value === 'warn') return t.objections.length > 0 || t.degraded || t.votes.some((v) => v.against)
    return true
  }),
)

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

watch(
  () => allTickets.value.length,
  (len) => {
    if (userPickedMode.value) return
    centerMode.value = len > 0 ? 'radar' : 'ladder'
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
  ])
  if (results[5].status === 'fulfilled') riskReport.value = results[5].value
  if (results[6].status === 'fulfilled') briefing.value = results[6].value
  if (results[7].status === 'fulfilled') sources.value = results[7].value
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

const setupSteps = computed(() => {
  const dataOk = sources.value.length > 0 && blockedSourceCount.value === 0
  const aiOk = Boolean(briefing.value && !briefing.value.degraded)
  const simOk = risk.ready && risk.mode !== 'L0'
  return [
    { id: 'data', done: dataOk, label: '① 接通行情数据源', hint: dataOk ? '数据源已在线' : `${blockedSourceCount.value || '待'} 源离线/待配`, action: () => emit('navigate', 'pipeline') },
    { id: 'ai', done: aiOk, label: '② 配置智脑大模型', hint: aiOk ? '模型研判就绪' : '未配则自动退回规则分', action: () => window.dispatchEvent(new CustomEvent('nt:open-config')) },
    { id: 'sim', done: simOk, label: '③ 启动模拟盘运行', hint: simOk ? `当前模式 ${risk.mode}` : '当前 L0 纯观察，点此切换 L1/L2', action: () => emit('navigate', 'autopilot') },
  ]
})
const showSetupGuide = computed(() => setupSteps.value.some((s) => !s.done))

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
  <div class="deck-grid">
    <!-- LEFT 64%: Regime + Hero Radar/Ledger + Executive Brief -->
    <div class="deck-main">
      <NtErrorGuide :error="error" retry="重新加载" :retry-loading="loading" @retry="loadAll" />

      <section v-if="showSetupGuide" class="setup-guide" aria-label="系统就绪三步引导">
        <span class="setup-guide__title">快速就绪引导</span>
        <div class="setup-guide__steps">
          <button
            v-for="step in setupSteps"
            :key="step.id"
            type="button"
            class="setup-step"
            :class="{ done: step.done }"
            @click="step.action()"
          >
            <span class="setup-step__mark">{{ step.done ? '✓' : '○' }}</span>
            <span>
              <strong>{{ step.label }}</strong>
              <small>{{ step.hint }}</small>
            </span>
          </button>
        </div>
      </section>

      <div v-if="blockedSourceCount > 0" class="gap-strip">
        <span>检测到 <strong>{{ blockedSourceCount }}</strong> 个数据源离线或断路，缺项保持「—」不编造。</span>
        <button type="button" class="gap-strip__btn" @click="emit('navigate', 'pipeline')">
          查看数据管线拓扑 →
        </button>
      </div>

      <NtRegimeRibbon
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
        :kill-active="risk.ready && risk.killActive"
        :used-pct="usedPct"
      />

      <section v-if="market.sectors.length" class="sector-strip" aria-label="主线板块热度">
        <span class="sector-strip__label">主线板块</span>
        <div class="sector-strip__list">
          <button
            v-for="sec in market.sectors.slice(0, 6)"
            :key="sec.name"
            type="button"
            class="sector-pill"
            @click="sec.leader ? emit('open-panel', 'market', { symbol: sec.leader }) : emit('navigate', 'intel')"
          >
            <span class="sector-pill__name">{{ sec.name }}</span>
            <strong class="mono" :class="pnlClass(sec.avgPct)">
              {{ sec.avgPct != null && sec.avgPct > 0 ? '+' : '' }}{{ ppText(sec.avgPct, 2) }}
            </strong>
          </button>
        </div>
      </section>

      <!-- HERO BENTO CARD: Catalyst × Conviction Radar ↔ Ledger -->
      <section class="hero-card">
        <header class="card-head">
          <div class="card-head__title">
            <span class="icon-seat" aria-hidden="true">◈</span>
            <div>
              <h2>催化强度 × 四维信念共振雷达</h2>
              <p>点击气泡或账簿行，右侧随行执行舱与 AI 智脑即时联动</p>
            </div>
          </div>

          <div class="chip-bar">
            <button
              type="button"
              class="chip"
              :class="{ active: radarFilter === 'all' }"
              @click="radarFilter = 'all'"
            >
              全部 ({{ allTickets.length }})
            </button>
            <button
              type="button"
              class="chip"
              :class="{ active: radarFilter === 'gold' }"
              @click="radarFilter = 'gold'"
            >
              ★ 黄金区
            </button>
            <button
              type="button"
              class="chip"
              :class="{ active: radarFilter === 'buy' }"
              @click="radarFilter = 'buy'"
            >
              买入
            </button>
            <button
              type="button"
              class="chip"
              :class="{ active: radarFilter === 'warn' }"
              @click="radarFilter = 'warn'"
            >
              ⚠ 异议/降级
            </button>
            <span class="chip-sep" aria-hidden="true">|</span>
            <button
              type="button"
              class="chip"
              :class="{ active: centerMode === 'radar' }"
              @click="setCenterMode('radar')"
            >
              雷达图
            </button>
            <button
              type="button"
              class="chip"
              :class="{ active: centerMode === 'ledger' }"
              @click="setCenterMode('ledger')"
            >
              高密度账簿
            </button>
            <button
              type="button"
              class="chip"
              :class="{ active: centerMode === 'ladder' }"
              @click="setCenterMode('ladder')"
            >
              连板与昨板溢价
            </button>
            <NtButton size="sm" :loading="loading" @click="loadAll">刷新</NtButton>
          </div>
        </header>

        <NtConvictionRadar
          v-if="centerMode === 'radar'"
          :tickets="filteredTickets"
          :selected-id="selected?.id ?? ''"
          :loading="loading"
          @select="selectTicket"
        />

        <div v-else-if="centerMode === 'ladder'" class="ladder-board">
          <div class="ladder-kpi-row">
            <div v-for="step in ladder?.total ?? []" :key="step.fromHeight" class="lad-pill">
              <span>{{ step.fromHeight }}→{{ step.fromHeight + 1 }}板晋级</span>
              <strong class="mono accent">{{ step.sample > 0 ? ratioPct(step.rate, 1) : '—' }}</strong>
              <small class="mono">{{ step.succeeded }}/{{ step.sample }}</small>
            </div>
            <div v-if="premium?.summary" class="lad-pill">
              <span>昨板开盘/收盘溢价</span>
              <strong class="mono" :class="pnlClass(premium.summary.openAvg)">
                {{ pctFmt(premium.summary.openAvg) }} / {{ premium.summary.hasClose ? pctFmt(premium.summary.closeAvg) : '—' }}
              </strong>
              <small class="mono">胜率 {{ premium.summary.hasClose ? ratioPct(premium.summary.closeWin, 0) : '—' }} · 再板 {{ premium.summary.limitAgain }}</small>
            </div>
            <button type="button" class="text-link lad-more" @click="emit('navigate', 'review')">
              完整盘后复盘 →
            </button>
          </div>

          <div v-if="premium?.rows.length" class="ledger-wrap">
            <table class="ledger-table">
              <thead>
                <tr>
                  <th>昨涨停标的（点击进右舱快查下单）</th>
                  <th class="r">连板</th>
                  <th class="r">开盘溢价</th>
                  <th class="r">最高溢价</th>
                  <th class="r">收盘溢价</th>
                  <th class="r">次日态</th>
                </tr>
              </thead>
              <tbody>
                <tr
                  v-for="r in premium.rows.slice(0, 8)"
                  :key="r.symbol"
                  class="ledger-row"
                  :class="{ active: !selected && manualSymbol === r.symbol }"
                  @click="loadManualQuote(r.symbol)"
                >
                  <td><SymbolName :code="r.symbol" mode="inline" :clickable="false" /></td>
                  <td class="r mono">{{ r.consecutive }}板</td>
                  <td class="r mono" :class="pnlClass(r.openPremium)">{{ pctFmt(r.openPremium) }}</td>
                  <td class="r mono" :class="pnlClass(r.highPremium)">{{ pctFmt(r.highPremium) }}</td>
                  <td class="r mono" :class="pnlClass(r.hasClose ? r.closePremium : null)">
                    {{ r.hasClose ? pctFmt(r.closePremium) : '—' }}
                  </td>
                  <td class="r">
                    <span class="status-tag" :class="r.limitAgain ? 'up' : ''">
                      {{ r.limitAgain ? '再涨停' : '非板' }}
                    </span>
                  </td>
                </tr>
              </tbody>
            </table>
          </div>
          <p v-else class="ledger-empty">暂无昨日涨停溢价与连板晋级数据。</p>
        </div>

        <div v-else class="ledger-wrap">
          <p v-if="!filteredTickets.length" class="ledger-empty">当前筛选下暂无信号票。</p>
          <table v-else class="ledger-table">
            <thead>
              <tr>
                <th>标的 / 策略</th>
                <th class="r">方向</th>
                <th class="r">评分</th>
                <th class="r">入场区间</th>
                <th class="r">盈亏比</th>
                <th class="r">状态</th>
              </tr>
            </thead>
            <tbody>
              <tr
                v-for="t in filteredTickets"
                :key="t.id"
                class="ledger-row"
                :class="{ active: selected?.id === t.id }"
                @click="selectTicket(t.id)"
              >
                <td>
                  <SymbolName :code="t.symbol" mode="inline" />
                  <span class="row-sub">{{ strategyLabel(t.strategy) }}</span>
                </td>
                <td class="r" :class="t.side === 'buy' ? 'up' : t.side === 'sell' ? 'down' : ''">
                  {{ sideLabel(t.side) }}
                </td>
                <td class="r mono">
                  {{ t.degraded ? `规则 ${t.ruleScore ?? '—'}` : (t.score ?? '—') }}
                </td>
                <td class="r mono">{{ price(t.entryLow) }}–{{ price(t.entryHigh) }}</td>
                <td class="r mono">{{ riskRewardOf(t) }}</td>
                <td class="r">
                  <span class="status-tag" :class="{ warn: t.objections.length > 0 || t.degraded }">
                    {{ t.lane === 'executed' ? (t.closedNote || '已执行') : laneRemainText(t.validUntil, nowTick) }}
                  </span>
                </td>
              </tr>
            </tbody>
          </table>
        </div>

        <footer class="card-foot">
          <div class="legend">
            <span><i class="dot dot--up" />买入信号</span>
            <span><i class="dot dot--down" />卖出 / 止盈</span>
            <span><i class="dot dot--warn" />存在异议 / 模型降级</span>
          </div>
          <span class="mono">确定性规则：电蓝 · AI 智脑：AI 紫 · 红涨绿跌</span>
        </footer>
      </section>

      <!-- AI DOMAIN BRIEF CARD -->
      <section class="ai-card">
        <header class="card-head">
          <div class="card-head__title">
            <span class="icon-seat icon-seat--ai" aria-hidden="true">✦</span>
            <div>
              <h2>智脑市场简报 · 结论前置</h2>
              <p>
                <template v-if="briefing?.createdAt">生成于 {{ clock(briefing.createdAt) }}</template>
                <template v-else>数字经三档核对（有出处 / 重算通过 / 略※）</template>
              </p>
            </div>
          </div>

          <div class="brief-actions">
            <span v-if="briefing?.degraded" class="audit-pill audit-pill--warn">模型降级</span>
            <span v-else-if="briefing" class="audit-pill">
              {{ briefing.omittedCount ? `略 ${briefing.omittedCount} 项无出处` : '三档核对通过' }}
            </span>
            <button type="button" class="text-link" @click="emit('navigate', 'intel')">
              完整情报与事件追踪 →
            </button>
          </div>
        </header>

        <div class="brief-body">
          <template v-if="briefing && (briefing.headline || briefing.marketView || briefing.news.length)">
            <p v-if="briefing.headline" class="brief-headline">{{ briefing.headline }}</p>
            <p v-if="briefing.marketView" class="brief-view">{{ briefing.marketView }}</p>
            <p v-else-if="briefing.reason" class="brief-reason">{{ briefing.reason }}</p>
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
                [E{{ idx + 1 }}·{{ verdictText(ev.verdict) }}] {{ ev.field || ev.span }}
              </button>
            </div>
            <div v-if="activeEvidence" class="cite-detail">
              <strong>{{ activeEvidence.field }}（{{ activeEvidence.span || '—' }}）</strong>
              <span>{{ activeEvidence.match || '无出处，正文已替换为「（略※）」' }}</span>
            </div>
          </template>
          <p v-else class="brief-empty">
            今日晨报尚未生成或模型未配置。可前往「情报与追踪」按需生成，或继续依据规则分与行情操作。
          </p>
        </div>
      </section>
    </div>

    <!-- RIGHT 36%: Dual-Mode Execution Cabin + Live Portfolio/Orders Card -->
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
                <button type="button" class="text-link" @click="emit('navigate', 'intel')">事件-价格轴</button>
                <button type="button" class="text-link text-link--ai" @click="emit('open-ai')">✦ 智脑追问</button>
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

        <!-- Manual Quick-Lookup & Order Ticket Mode when no signal ticket is active -->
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
              <button type="button" class="text-link" @click="emit('open-panel', 'market', { symbol: manualSymbol })">K线</button>
              <button type="button" class="text-link text-link--ai" @click="emit('open-ai')">✦智脑</button>
            </div>
          </div>
        </template>

        <NtRiskGateStrip :gates="riskGates" @inspect="(p) => emit('open-panel', p)" />

        <!-- Unified Two-Stage Safe Execution Bar -->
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

      <!-- Live Portfolio & Orders Watch Card (eliminates right-column dead space) -->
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
          <button type="button" class="text-link" @click="emit('open-panel', 'trade')">完整账本 →</button>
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
.setup-guide {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px 12px;
  padding: 8px 12px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-bg-1);
}

.setup-guide__title {
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  color: var(--nt-text-2);
  white-space: nowrap;
}

.setup-guide__steps {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  flex: 1;
}

.setup-step {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  padding: 4px 12px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-2);
  background: var(--nt-bg-2);
  color: var(--nt-text-1);
  font: inherit;
  font-size: var(--nt-fs-caption);
  text-align: left;
  cursor: pointer;
}

.setup-step:hover {
  border-color: var(--nt-accent);
}

.setup-step.done {
  border-color: color-mix(in srgb, var(--nt-success) 45%, var(--nt-border-1));
  color: var(--nt-text-2);
}

.setup-step strong {
  display: block;
  font-weight: 600;
}

.setup-step small {
  display: block;
  color: var(--nt-text-3);
  font-size: var(--nt-fs-micro);
}

.setup-step__mark {
  font-weight: 700;
  color: var(--nt-warn);
}

.setup-step.done .setup-step__mark {
  color: var(--nt-success);
}

.deck-grid {
  display: grid;
  grid-template-columns: minmax(0, 1.72fr) minmax(320px, 1fr);
  gap: 16px;
  align-items: start;
}

.deck-main {
  display: flex;
  flex-direction: column;
  gap: 12px;
  min-width: 0;
}

.deck-side {
  display: flex;
  flex-direction: column;
  gap: 12px;
  min-width: 0;
}

.ladder-board {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.ladder-kpi-row {
  display: flex;
  flex-wrap: wrap;
  align-items: stretch;
  gap: 8px;
}

.lad-pill {
  display: flex;
  flex-direction: column;
  gap: 2px;
  padding: 8px 12px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-bg);
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.lad-pill strong {
  font-size: var(--nt-fs-body);
  color: var(--nt-text-1);
}

.lad-more {
  margin-left: auto;
  align-self: center;
}

.quick-lookup {
  margin-top: 8px;
  display: flex;
  align-items: center;
  gap: 8px;
}

.quick-lookup__in {
  max-width: 150px;
  min-height: 28px;
  padding: 4px 8px;
  font-size: var(--nt-fs-caption);
}

.quote-mini {
  display: flex;
  flex-wrap: wrap;
  justify-content: space-between;
  gap: 8px;
  padding: 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-bg);
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
}

.quote-mini em {
  font-style: normal;
  font-weight: 600;
}

.manual-controls {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}

.side-toggle {
  display: inline-flex;
  border: 1px solid var(--nt-border-2);
  border-radius: var(--nt-radius-s);
  overflow: hidden;
}

.side-btn {
  min-height: 26px;
  padding: 2px 12px;
  border: none;
  border-radius: 0;
  background: var(--nt-data-bg);
  color: var(--nt-text-2);
  font-size: var(--nt-fs-caption);
}

.side-btn.active {
  background: var(--nt-bg-3);
  font-weight: 700;
}

.size-chips {
  display: flex;
  align-items: center;
  gap: 8px;
}

.sz-chip {
  min-height: 24px;
  padding: 2px 8px;
  border-radius: var(--nt-radius-pill);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-bg);
  color: var(--nt-text-2);
  font-size: var(--nt-fs-micro);
}

.sz-chip:hover {
  border-color: var(--nt-accent);
  color: var(--nt-accent);
}

.port-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}

.port-tabs {
  display: flex;
  gap: 4px;
}

.port-list {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.port-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 8px 12px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-bg);
  font-size: var(--nt-fs-caption);
}

.port-row.click-row {
  cursor: pointer;
}

.port-row.click-row:hover {
  border-color: var(--nt-accent);
}

.port-row.click-row:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.port-row__l,
.port-row__r {
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.port-row__r {
  text-align: right;
}

.port-row__top {
  display: flex;
  align-items: center;
  gap: 8px;
}

.port-sub {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.port-empty {
  margin: 0;
  padding: 12px;
  text-align: center;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-bg);
  color: var(--nt-text-3);
  font-size: var(--nt-fs-caption);
}

.gap-strip {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 8px 12px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-warn);
  background: var(--nt-data-bg);
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-1);
}

.gap-strip__btn {
  padding: 2px 12px;
  border-radius: var(--nt-radius-pill);
  border: 1px solid var(--nt-warn);
  background: transparent;
  color: var(--nt-warn);
  font: inherit;
  cursor: pointer;
}

.sector-strip {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  padding: 8px 12px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-bg);
}

.sector-strip__label {
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
  font-weight: 600;
}

.sector-strip__list {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}

.sector-pill {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  padding: 4px 8px;
  border-radius: var(--nt-radius-pill);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-inset);
  color: var(--nt-text-1);
  font: inherit;
  font-size: var(--nt-fs-caption);
  cursor: pointer;
  transition: border-color var(--nt-transition);
}

.sector-pill:hover {
  border-color: var(--nt-accent);
}

.sector-pill__name {
  color: var(--nt-text-2);
}

.hero-card {
  display: flex;
  flex-direction: column;
  gap: 12px;
  padding: 16px;
  background:
    radial-gradient(circle at 0% 0%, var(--nt-accent-soft), transparent 32%),
    var(--nt-glass-sheen),
    var(--nt-data-bg);
  border: 1px solid var(--nt-accent-border);
  border-radius: var(--nt-radius-l);
  box-shadow: var(--nt-edge-light), var(--nt-glow-soft);
}

.ai-card {
  display: flex;
  flex-direction: column;
  gap: 12px;
  padding: 16px;
  background:
    radial-gradient(circle at 0% 0%, var(--nt-ai-soft), transparent 32%),
    var(--nt-glass-sheen),
    var(--nt-data-bg);
  border: 1px solid var(--nt-ai-border);
  border-radius: var(--nt-radius-l);
  box-shadow: var(--nt-edge-light);
}

.card-head {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 8px 12px;
}

.card-head__title {
  display: flex;
  align-items: flex-start;
  gap: 12px;
}

.card-head__title h2 {
  margin: 0;
  font-size: var(--nt-fs-title);
  font-weight: 700;
  color: var(--nt-text-1);
}

.card-head__title p {
  margin: 2px 0 0;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.icon-seat {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 32px;
  height: 32px;
  flex-shrink: 0;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-accent-border);
  background: var(--nt-accent-soft);
  color: var(--nt-accent);
  font-size: var(--nt-fs-num-lg);
  line-height: 1;
}

.icon-seat--ai {
  border-color: var(--nt-ai-border);
  background: var(--nt-ai-soft);
  color: var(--nt-ai);
}

.chip-bar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
}

.chip {
  padding: 4px 12px;
  border-radius: var(--nt-radius-pill);
  border: 1px solid var(--nt-border-1);
  background: transparent;
  color: var(--nt-text-2);
  font: inherit;
  font-size: var(--nt-fs-caption);
  cursor: pointer;
  transition:
    color var(--nt-transition),
    background var(--nt-transition),
    border-color var(--nt-transition);
}

.chip:hover {
  border-color: var(--nt-border-2);
  color: var(--nt-text-1);
}

.chip.active {
  border-color: var(--nt-accent);
  background: var(--nt-accent-soft);
  color: var(--nt-accent);
}

.chip-sep {
  color: var(--nt-border-2);
}

.ledger-wrap {
  width: 100%;
  overflow-x: auto;
  border-radius: var(--nt-radius-m);
  background: var(--nt-data-inset);
}

.ledger-empty {
  margin: 0;
  padding: 28px;
  text-align: center;
  color: var(--nt-text-3);
  font-size: var(--nt-fs-caption);
}

.ledger-table {
  width: 100%;
  border-collapse: collapse;
  font-size: var(--nt-fs-body);
}

.ledger-table th {
  padding: 8px 12px;
  text-align: left;
  font-size: var(--nt-fs-caption);
  font-weight: 500;
  color: var(--nt-text-3);
  border-bottom: 1px solid var(--nt-border-1);
}

.ledger-table th.r,
.ledger-table td.r {
  text-align: right;
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

.ledger-row {
  border-left: 2px solid transparent;
  border-bottom: 1px solid var(--nt-border-1);
  cursor: pointer;
  transition: background var(--nt-transition);
}

.ledger-row:hover {
  background: var(--nt-bg-2);
}

.ledger-row.active {
  border-left-color: var(--nt-accent);
  background: var(--nt-bg-3);
}

.ledger-row td {
  padding: 8px 12px;
}

.row-sub {
  margin-left: 8px;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.status-tag {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
}

.status-tag.warn {
  color: var(--nt-warn);
}

.card-foot {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.legend {
  display: flex;
  flex-wrap: wrap;
  gap: 12px;
}

.legend span {
  display: inline-flex;
  align-items: center;
  gap: 4px;
}

.dot {
  display: inline-block;
  width: 8px;
  height: 8px;
  border-radius: var(--nt-radius-pill);
}

.dot--up {
  background: var(--nt-up);
}

.dot--down {
  background: var(--nt-down);
}

.dot--warn {
  border: 2px solid var(--nt-warn);
}

.brief-actions {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 12px;
}

.audit-pill {
  padding: 2px 8px;
  border-radius: var(--nt-radius-pill);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-raised);
  color: var(--nt-success);
  font-size: var(--nt-fs-micro);
}

.audit-pill--warn {
  color: var(--nt-warn);
  border-color: var(--nt-warn);
}

.brief-body {
  padding: 12px;
  border-radius: var(--nt-radius-m);
  background: var(--nt-data-inset);
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.brief-headline {
  margin: 0;
  font-size: var(--nt-fs-panel);
  font-weight: 600;
  color: var(--nt-text-1);
}

.brief-view,
.brief-empty {
  margin: 0;
  max-width: 72ch;
  font-size: var(--nt-fs-body);
  color: var(--nt-text-2);
  line-height: 1.6;
  text-wrap: pretty;
}

.brief-reason {
  margin: 0;
  font-size: var(--nt-fs-caption);
  color: var(--nt-warn);
}

.brief-news {
  list-style: none;
  margin: 4px 0 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.brief-news li {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-1);
}

.imp-tag {
  padding: 0 4px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-warn);
  color: var(--nt-warn);
  font-size: var(--nt-fs-micro);
  flex-shrink: 0;
}

.news-title {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.cite-row {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  margin-top: 4px;
}

.cite-chip {
  padding: 2px 8px;
  border-radius: var(--nt-radius-pill);
  border: 1px solid var(--nt-border-2);
  background: var(--nt-data-raised);
  color: var(--nt-text-1);
  font: inherit;
  font-size: var(--nt-fs-micro);
  cursor: pointer;
}

.cite-chip.warn {
  border-color: var(--nt-warn);
  color: var(--nt-warn);
}

.cite-chip.active,
.cite-chip:hover {
  border-color: var(--nt-accent);
  color: var(--nt-accent);
}

.cite-detail {
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: 8px 12px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-accent-border);
  background: var(--nt-data-inset);
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
}

.cite-detail strong {
  color: var(--nt-text-1);
}

/* Right Execution Cabin */
.cabin-shell {
  display: flex;
  flex-direction: column;
  gap: 12px;
  padding: 16px;
  background: var(--nt-glass-sheen), var(--nt-data-bg);
  border: 1px solid var(--nt-glass-border);
  border-radius: var(--nt-radius-l);
  box-shadow: var(--nt-edge-light);
}

.cabin-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 8px;
  padding-bottom: 12px;
  border-bottom: 1px solid var(--nt-border-1);
}

.cabin-title-row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
}

.side-pill {
  padding: 1px 8px;
  border-radius: var(--nt-radius-pill);
  font-size: var(--nt-fs-micro);
  font-weight: 600;
  border: 1px solid currentColor;
}

.cabin-meta {
  margin-top: 4px;
  display: flex;
  gap: 8px;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.cabin-head__right {
  text-align: right;
}

.hero-price {
  font-size: var(--nt-fs-hero);
  font-weight: 700;
  color: var(--nt-text-0);
  line-height: 1.15;
  letter-spacing: -0.02em;
}

.score-sub {
  margin-top: 2px;
  font-size: var(--nt-fs-caption);
  color: var(--nt-accent);
  font-weight: 600;
}

.reasons-box {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.reasons-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
  font-weight: 600;
}

.reasons-links {
  display: flex;
  gap: 12px;
}

.text-link {
  padding: 0;
  border: none;
  background: none;
  color: var(--nt-accent);
  font: inherit;
  font-size: var(--nt-fs-caption);
  cursor: pointer;
}

.text-link:hover {
  text-decoration: underline;
}

.text-link--ai {
  color: var(--nt-ai);
}

.obj-list,
.reason-list {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 4px;
  font-size: var(--nt-fs-caption);
}

.obj-list li {
  padding: 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-warn);
  background: var(--nt-data-inset);
  color: var(--nt-warn);
}

.reason-list li {
  padding: 8px 12px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-data-inset);
  color: var(--nt-text-1);
}

.reason-empty {
  margin: 0;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.exec-box {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.exec-inputs {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 8px;
}

.exec-field {
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-inset);
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.exec-field input {
  width: 100%;
  border: none;
  outline: none;
  background: transparent;
  color: var(--nt-text-1);
  font-size: var(--nt-fs-panel);
  font-weight: 700;
}

.exec-field strong {
  font-size: var(--nt-fs-panel);
}

.accent {
  color: var(--nt-accent);
}

.exec-feedback {
  margin: 0;
  padding: 8px 12px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-inset);
  font-size: var(--nt-fs-caption);
}

.exec-feedback--ok {
  border-color: var(--nt-success);
  color: var(--nt-success);
}

.exec-feedback--warn {
  border-color: var(--nt-warn);
  color: var(--nt-warn);
}

.exec-feedback--error {
  border-color: var(--nt-danger);
  color: var(--nt-danger);
}

.exec-actions {
  display: flex;
  gap: 8px;
}

.btn-trial,
.btn-confirm,
.btn-plan {
  min-height: 44px;
  padding: 8px 16px;
  border-radius: var(--nt-radius-m);
  font: inherit;
  font-size: var(--nt-fs-body);
  font-weight: 600;
  cursor: pointer;
  transition: opacity var(--nt-transition), border-color var(--nt-transition);
}

.btn-trial {
  flex: 1;
  border: 1px solid var(--nt-accent);
  background: var(--nt-accent-soft);
  color: var(--nt-accent);
}

.btn-confirm {
  flex: 1.2;
  border: 1px solid transparent;
}

.btn-confirm.buy {
  background: var(--nt-up);
  color: var(--nt-on-danger);
}

.btn-confirm.sell {
  background: var(--nt-down);
  color: var(--nt-on-success);
}

.btn-plan {
  border: 1px solid var(--nt-border-2);
  background: var(--nt-data-raised);
  color: var(--nt-text-2);
}

.btn-trial:disabled,
.btn-confirm:disabled,
.btn-plan:disabled {
  opacity: 0.45;
  cursor: not-allowed;
}

.cabin-empty {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 8px;
  padding: 16px 8px;
}

.cabin-empty__title {
  margin: 0;
  font-size: var(--nt-fs-title);
  font-weight: 700;
  color: var(--nt-text-1);
}

.cabin-empty__sub {
  margin: 0;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
  line-height: 1.6;
}

.cabin-empty__sub code {
  padding: 1px 4px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-2);
  background: var(--nt-data-inset);
  color: var(--nt-accent);
  font-family: var(--nt-font-mono);
}

.cabin-empty__btns {
  display: flex;
  gap: 8px;
  margin-top: 4px;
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

@media (max-width: 1120px) {
  .deck-grid {
    grid-template-columns: 1fr;
  }
}
</style>
