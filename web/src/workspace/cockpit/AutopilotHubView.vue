<script setup lang="ts">
/**
 * ③ 自动交易与风控 · AutopilotHub Pro（Wave 2 Track D 治理重构）：
 * - 消除 >2000px 9 卡纵向过载：固定紧凑治理顶带 (.ap-band) + 3 组渐进子页签（0ms 瞬切）：
 *   1)「风控与情景」：AutoRiskChain (R01–R19) + ExtremePlaybooksCard (PB1–PB6) + AutoStress
 *   2)「条件单与退出」：条件单（W3c NtPreflightChecklist + Owner RBAC + 中文 status-map）+ 执行审计 + AutoExitRules + 黑名单管理
 *   3)「生命周期与准入」：PortfolioMatrixCard (桥接离散整手/T+1模拟) + StrategyLifecycleCard + 漏选归因
 * - 关键安全修复：
 *   * L2/L3 自主档位升级必须经显式 NtModal 二次确认；未满足 20 日 SIM/成熟度准入闸门时强制锁定 L3（与 NtRegimeRibbon 一致）；
 *   * 条件单授权严格走 Fail-Closed W3c NtPreflightChecklist（getOpsReadiness）+ Owner RBAC + 中文词表；
 *   * 顶带内联「待裁决 N」HITL 滑出裁决弹窗 + KillSwitchBar + PaperAdmission 弹窗（零 Dock 弹出）；
 *   * 区分 Amber「暂停新开 · 持仓续管」与 Rose-Magenta KillSwitch L0，并透出只读 blockedBuySymbols + /api/strategy/blacklist 维护；
 * - 响应式 20 日准入格 repeat(20, minmax(4px, 1fr))，paperDays === null 时全中性填充（严守 没取到 ≠ 0）。
 */
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { authorizePlan, listIntents, listPlans, type ExecutionIntent, type PlanRecord } from '@/api/automation'
import type { PlaybookPosture, PortfolioMatrixSnapshot } from '@/api/deep'
import { decideHitlTicket, type AutonomyLevel, type HitlDecisionAction, type HitlTicket } from '@/api/hitl'
import { getQuote } from '@/api/market'
import { getOpsReadiness, type ReadinessGate } from '@/api/ops'
import {
  getRejectRecords,
  getRejectTrend,
  getRiskLimits,
  type RejectRecordItem,
  type RejectTrend,
  type RiskLimitItem,
} from '@/api/risk'
import {
  addBlacklist,
  getMissFunnel,
  listCandidates,
  removeBlacklist,
  type MissFunnelDayItem,
} from '@/api/strategy'
import { cancelOrder, getChannelStatus, listOrders, type ChannelStatus, type Order } from '@/api/trade'
import NtPreflightChecklist, { type PreflightItem } from '@/display/NtPreflightChecklist.vue'
import SymbolName from '@/display/SymbolName.vue'
import { useAccountStore } from '@/stores/account'
import { useAdmissionStore } from '@/stores/admission'
import { useAuthStore } from '@/stores/auth'
import { useRegimeStore } from '@/stores/regime'
import { useRiskStore } from '@/stores/risk'
import { useSecurityStore } from '@/stores/security'
import { useSignalsStore } from '@/stores/signals'
import NtBadge from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtErrorGuide from '@/ui/NtErrorGuide.vue'
import NtHint from '@/ui/NtHint.vue'
import NtInput from '@/ui/NtInput.vue'
import NtModal from '@/ui/NtModal.vue'
import NtTooltip from '@/ui/NtTooltip.vue'
import { planStatusEntry } from '@/ui/status-map'
import { useToast } from '@/ui/useToast'
import { formatDateTime } from '@/utils/time'
import { openDeeplink } from '@/utils/deeplink'
import { canCancelOrder, clock, messageOf, missLabel, orderStatusLabel, price, ratioPct, sideLabel } from '@/utils/format'
import {
  WRITE_SETTLEMENT_TIMEOUT_MS,
  useBackendReachability,
  withOfflineSettlement,
  writeFailureText,
} from '@/utils/offline-guard'
import { blockingGaps, gateItems, PLAN_AUTH_GATES } from '@/utils/preflight'
import { buildMissed, groupMissed, PAPER_DAYS_REQUIRED } from '@/view/decision-desk'
import LiveChannelNotice from '@/widgets/LiveChannelNotice.vue'
import PaperAdmission from '@/view/PaperAdmission.vue'
import {
  admissionDots,
  buildStress,
  computePortfolioTailRisk,
  pendingExposure,
  planDistance,
} from '@/view/risk-scenario'
import KillSwitchBar from '@/widgets/KillSwitchBar.vue'
import AutoExitRules from '@/workspace/cockpit/AutoExitRules.vue'
import OpenHaltBar from '@/workspace/cockpit/autopilot/OpenHaltBar.vue'
import AutoRiskChain from '@/workspace/cockpit/AutoRiskChain.vue'
import AutoStress from '@/workspace/cockpit/AutoStress.vue'
import ExtremePlaybooksCard from '@/workspace/cockpit/autopilot/ExtremePlaybooksCard.vue'
import PortfolioMatrixCard from '@/workspace/cockpit/autopilot/PortfolioMatrixCard.vue'
import StrategyLifecycleCard from '@/workspace/cockpit/autopilot/StrategyLifecycleCard.vue'

interface AutonomyTierSpec {
  code: AutonomyLevel
  rank: number
  title: string
  desc: string
}

const MODES: readonly AutonomyTierSpec[] = [
  {
    code: 'L0',
    rank: 0,
    title: '观察镜像',
    desc: '只采集数据、产出评分与影子单，不下任何真实或模拟委托。',
  },
  {
    code: 'L1',
    rank: 1,
    title: '领航确认',
    desc: 'SIM 全自动；LIVE 每笔走 30s 人工确认后经 R01–R19 风控执行。',
  },
  {
    code: 'L2',
    rank: 2,
    title: '护栏半自动',
    desc: '需连续 20 真实交易日 SIM 准入；常态一致信号自动执行，命中 5 大例外闸门挂起裁决。',
  },
  {
    code: 'L3',
    rank: 3,
    title: '监督全自动',
    desc: '仅限成熟低相关策略（多因子基石/ETF轮动/尾盘逆回购），须满足 20 日准入门禁，由宏观仓位旋钮+行业禁买+KillSwitch 顶层管控。',
  },
] as const

const TIER_RANK: Record<AutonomyLevel, number> = { L0: 0, L1: 1, L2: 2, L3: 3 }

const AUTONOMY_HINT =
  '唯一 L0–L3 安全递进分级（与顶栏 NtRegimeRibbon 实时同步）：L0 观察镜像仅产信号与影子单；L1 领航确认每笔人工确认；L2 护栏半自动与 L3 监督全自动升级须显式二次确认，未达 20 个真实交易日 SIM 准入自动锁定 L3（实盘同时锁定 L2），所有委托均须经 R01–R19 确定性风控链。'

const HITL_REASONS = [
  { code: 'manual_confirm', label: '核验基本面与盘口后放行' },
  { code: 'reduce_volatility', label: '波动偏大减半执行' },
  { code: 'macro_risk_veto', label: '宏观或情绪偏弱否决' },
  { code: 'microstructure_trap', label: '盘口异常或诱多否决' },
] as const

const emit = defineEmits<{ (e: 'open-panel', panelId: string, params?: Record<string, unknown>): void }>()

const auth = useAuthStore()
const account = useAccountStore()
const admission = useAdmissionStore()
const risk = useRiskStore()
const regime = useRegimeStore()
const signals = useSignalsStore()
const security = useSecurityStore()
const toast = useToast()
const reachability = useBackendReachability()

/** 3 组渐进子页签（0ms 瞬切） */
const activeHubTab = ref<'risk' | 'plans' | 'lifecycle'>('risk')

const loading = ref(false)
const offlineBanner = ref(false)
const offlineReason = ref('')
const modeBusy = ref(false)
const planBusyId = ref('')
const error = ref('')
const plans = ref<PlanRecord[]>([])
const planFilter = ref<'all' | 'active' | 'revoked'>('all')
const intents = ref<ExecutionIntent[]>([])
const orders = ref<Order[]>([])
const auditTab = ref<'orders' | 'intents'>('orders')
const showAllOrders = ref(false)
const showAllIntents = ref(false)
const cancelBusyId = ref('')
const channels = ref<ChannelStatus[]>([])
const missedCount = ref<number | null>(null)
const missedGroups = ref<ReturnType<typeof groupMissed>>([])
const missWindowLabel = ref('今日')
/** 各清单的读取失败原因；空串 = 读到了。没读到时不许写「没有」。 */
const listErrors = ref({ plans: '', orders: '', intents: '', missed: '', channels: '' })
const historyFunnelDays = ref<MissFunnelDayItem[]>([])
const limits = ref<RiskLimitItem[]>([])
const limitsReady = ref(false)
const rejects = ref<RejectRecordItem[]>([])
const rejectsReady = ref(false)
const rejectTrend = ref<RejectTrend | null>(null)
const playbookPosture = ref<PlaybookPosture | null>(null)
const matrixAnnualVol = ref<number | null>(null)
const planQuotes = ref<Record<string, number | null>>({})

/* ── 内联治理弹窗（零 Dock 弹出） ───────────────────────────────────────── */
const hitlModalOpen = ref(false)
const hitlBusyId = ref('')
const hitlReasonCode = ref<string>(HITL_REASONS[0].code)
const hitlNote = ref('')
const admissionModalOpen = ref(false)

/* ── L2/L3 升级显式确认模态 ─────────────────────────────────────────────── */
const modeConfirmOpen = ref(false)
const pendingTargetLevel = ref<AutonomyLevel | null>(null)

/* ── W3c 条件单授权 Fail-Closed 前置检查模态（匹配 ConditionalPlans.vue） ─── */
const canManageOwner = computed(() => auth.user?.role === 'owner')
const planAuthOpen = ref(false)
const planAuthBusy = ref(false)
const planAuthError = ref('')
const planAuthTarget = ref<{ plan: PlanRecord; mode: 'sim_auto' | 'sim_confirm'; title: string } | null>(null)
const planAuthGates = ref<ReadinessGate[]>([])
const planAuthGatesBusy = ref(false)
let planAuthFetchSeq = 0

/* ── 标的黑名单维护（复用既有 /api/strategy/blacklist） ─────────────────── */
const blSymbol = ref('')
const blSymbolError = computed(() =>
  blSymbol.value.trim() && !/^\d{6}\.(SH|SZ|BJ)$/i.test(blSymbol.value.trim())
    ? '请输入六位代码和市场后缀，如 600519.SH、000001.SZ 或 920001.BJ'
    : '',
)
const blReason = ref('')
const blBusy = ref(false)
const managedBlacklist = ref<string[]>([])

const matrixRef = ref<InstanceType<typeof PortfolioMatrixCard> | null>(null)
const playbooksRef = ref<InstanceType<typeof ExtremePlaybooksCard> | null>(null)
const lifecycleRef = ref<InstanceType<typeof StrategyLifecycleCard> | null>(null)
const exitRulesRef = ref<InstanceType<typeof AutoExitRules> | null>(null)

let ctrl: AbortController | null = null
let disposed = false

/** 统一主权档位：优先 useRegimeStore（顶栏双脉冲同源），回退已核对的 risk.mode */
const currentLevel = computed<AutonomyLevel | null>(() => {
  if (regime.autonomyLevel) return regime.autonomyLevel
  if (risk.ready && ['L0', 'L1', 'L2', 'L3'].includes(risk.mode)) {
    return risk.mode as AutonomyLevel
  }
  return null
})

const paperDays = computed<number | null>(() => account.paperDays ?? admission.report?.consecutive_days ?? null)
const simGateMet = computed(() => admission.liveEnabled || (paperDays.value != null && paperDays.value >= PAPER_DAYS_REQUIRED))
const killLocked = computed(() => risk.killActive)
const l2Locked = computed(() => account.book === 'LIVE' && !simGateMet.value)
/** 严格一致性：成熟度 / 20 日 SIM 准入门禁未满足时锁定 L3（与 NtRegimeRibbon 保持一致） */
const l3Locked = computed(() => !simGateMet.value)
const admissionPct = computed<number | null>(() => {
  if (paperDays.value == null) return null
  return Math.round(Math.max(0, Math.min(1, paperDays.value / PAPER_DAYS_REQUIRED)) * 100)
})
const isOffline = computed(() => offlineBanner.value || reachability.isOffline.value)

/** 暂停新开（Amber）与急停 KillSwitch（Rose-Magenta）严格区分 */
const haltNewOpensActive = computed(() => Boolean(playbookPosture.value?.haltNewOpens || account.openHalted))
const blockedBuySymbols = computed(() => playbookPosture.value?.blockedBuySymbols ?? [])

function isTierLocked(code: AutonomyLevel): boolean {
  if (code !== 'L0' && killLocked.value) return true
  if (code === 'L2' && l2Locked.value) return true
  if (code === 'L3' && l3Locked.value) return true
  return false
}

function isKillLockOnTier(code: AutonomyLevel): boolean {
  return code !== 'L0' && killLocked.value
}

function tierLockLabel(code: AutonomyLevel): string {
  if (isKillLockOnTier(code)) return '急停'
  if (code === 'L2' || code === 'L3') return `${paperDays.value ?? '—'}/${PAPER_DAYS_REQUIRED}日`
  return '锁'
}

function tierLockReason(code: AutonomyLevel): string {
  if (code !== 'L0' && killLocked.value) {
    return '急停（KillSwitch）已触发，仅允许维持 L0 观察镜像，请先人工复位急停。'
  }
  if (code === 'L2' && l2Locked.value) {
    return `实盘需连续完成 ${PAPER_DAYS_REQUIRED} 个交易日 SIM 准入后方可开启 L2 护栏半自动。`
  }
  if (code === 'L3' && l3Locked.value) {
    return `需满足连续 ${PAPER_DAYS_REQUIRED} 个交易日 SIM 准入与成熟度门禁后方可解锁 L3 监督全自动。`
  }
  return ''
}

/** 20 日响应式格点：paperDays === null 时全中性填充（严守 没取到 ≠ 0） */
const admissionDotSlots = computed(() => {
  const known = paperDays.value == null ? [] : admissionDots(admission.report?.days ?? [], PAPER_DAYS_REQUIRED)
  const pad = Math.max(0, PAPER_DAYS_REQUIRED - known.length)
  return [
    ...known.map((d) => ({ key: d.day, status: d.status, hint: d.hint })),
    ...Array.from({ length: pad }, (_, idx) => ({
      key: `pad-${idx}`,
      status: 'neutral',
      hint: paperDays.value == null ? '准入天数未核验（没取到 ≠ 0）' : '尚无该日准入证据',
    })),
  ]
})

const dailyLossLimit = computed(() => {
  const it = limits.value.find((x) => x.key === 'risk.daily_loss_pct')
  return it && it.limit != null && it.limit > 0 ? it.limit : null
})

const activeSimAutoBuyPlans = computed(() =>
  plans.value.filter(
    (rec) =>
      rec.state !== 'revoked' &&
      rec.mode === 'sim_auto' &&
      rec.plan.side === 'buy' &&
      !distanceOf(rec).expired,
  ),
)

const pending = computed(() =>
  pendingExposure(
    [
      ...signals.items
        .filter((x) => ['pending', 'risk_checking', 'approved'].includes(x.status))
        .map((x) => ({ side: x.side, positionPct: x.positionPct })),
      ...activeSimAutoBuyPlans.value.map((rec) => ({
        side: rec.plan.side,
        notional: rec.plan.max_notional > 0 ? rec.plan.max_notional : null,
      })),
    ],
    account.equity,
    limits.value.find((x) => x.key === 'risk.max_total_pct'),
  ),
)

const stress = computed(() =>
  buildStress(account.positions, account.equity, dailyLossLimit.value),
)

const sectorMap = computed<Record<string, string | undefined>>(() => {
  const map: Record<string, string | undefined> = {}
  for (const p of account.positions) {
    const ind = security.get(p.symbol)?.industry
    if (ind) map[p.symbol] = ind
  }
  return map
})

const tailRisk = computed(() => {
  if (isOffline.value || !account.positionsOk) return null
  return computePortfolioTailRisk(account.positions, account.equity, dailyLossLimit.value, {
    annualVol: matrixAnnualVol.value,
  })
})

const maxGroupCount = computed(() => Math.max(1, ...missedGroups.value.map((g) => g.count)))

const activePlans = computed(() => plans.value.filter((p) => ['armed', 'active', 'authorized'].includes(p.state)))
const activePlanCount = computed(() => activePlans.value.length)
const revokedPlanCount = computed(() => plans.value.filter((p) => p.state === 'revoked').length)
const filteredPlans = computed(() => {
  if (planFilter.value === 'active') return activePlans.value
  if (planFilter.value === 'revoked') return plans.value.filter((p) => p.state === 'revoked')
  return plans.value
})
function historicalReason(reason: string) {
  return reason?.replace(/当前模式/g, '当时模式') || '—'
}

const visibleOrders = computed(() => (showAllOrders.value ? orders.value : orders.value.slice(0, 10)))

/* ── 中文词表映射（彻底清除原始英文枚举） ───────────────────────────────── */
const PLAN_STATE_FALLBACK: Record<string, string> = {
  authorized: '等待条件',
  executed: '已形成原订单',
  revoked: '已撤权',
  superseded: '旧版本',
  blocked: '已阻断',
}

const PLAN_MODE_LABELS: Record<string, string> = {
  sim_auto: 'SIM 自动',
  sim_confirm: '逐次确认',
  revoke: '已撤权',
  draft: '草稿',
}

const INTENT_STATE_LABELS: Record<string, string> = {
  claimed: '已认领',
  submitted: '已提交',
  filled: '已成交',
  cancelled: '已撤单',
  rejected: '已拒绝',
  failed: '执行失败',
  unknown: '待核对',
}

function planStateLabel(state: string): string {
  return planStatusEntry(state)?.text ?? PLAN_STATE_FALLBACK[(state || '').toLowerCase()] ?? '待核对'
}

function planModeLabel(mode: string): string {
  return PLAN_MODE_LABELS[(mode || '').toLowerCase()] ?? '草稿'
}

function intentStateLabel(state: string): string {
  return INTENT_STATE_LABELS[(state || '').toLowerCase()] ?? '待核对'
}

function channelStatusLabel(status: string): string {
  const st = (status || '').toLowerCase()
  if (['ok', 'online', 'connected', 'ready', 'healthy'].some((k) => st.includes(k))) return '在线'
  if (['down', 'error', 'fail', 'offline', 'disconnected'].some((k) => st.includes(k))) return '离线'
  if (['degraded', 'warn', 'stale'].some((k) => st.includes(k))) return '降级'
  return '待核'
}

function distanceOf(rec: PlanRecord) {
  return planDistance(rec.plan, planQuotes.value[rec.plan.symbol] ?? null)
}

function signedPct(v: number | null): string {
  return v == null ? '—' : `${v > 0 ? '+' : ''}${ratioPct(v, 1)}`
}

function planTone(rec: PlanRecord): string {
  if (rec.state === 'revoked') return ''
  if (rec.mode === 'sim_auto') return 'nd-state--accent'
  return 'nd-state--warn'
}

function channelLampClass(status: string): string {
  const st = (status || '').toLowerCase()
  if (['ok', 'online', 'connected', 'ready', 'healthy'].some((k) => st.includes(k))) return 'is-ok'
  if (['down', 'error', 'fail', 'offline', 'disconnected'].some((k) => st.includes(k))) return 'is-danger'
  return 'is-warn'
}

function onPlaybookPosture(next: PlaybookPosture | null) {
  playbookPosture.value = next
}

function onMatrixLoaded(snapshot: PortfolioMatrixSnapshot) {
  const weights = snapshot.activeAllocation?.weights ?? []
  let wSum = 0
  let volAcc = 0
  for (const w of weights) {
    if (w.eligible && w.finalWeight != null && w.finalWeight > 0 && w.annualizedVol != null && w.annualizedVol > 0) {
      wSum += w.finalWeight
      volAcc += w.finalWeight * w.annualizedVol
    }
  }
  matrixAnnualVol.value = wSum > 0 ? volAcc / wSum : null
}

async function loadAll(forceRetry = false) {
  ctrl?.abort()
  ctrl = new AbortController()
  const signal = ctrl.signal

  loading.value = true
  error.value = ''
  const settleOpts = { timeoutMs: 3500, fastFailIfOffline: !forceRetry, signal }
  const book = account.book === 'LIVE' ? 'LIVE' : 'SIM'

  if (forceRetry) {
    await reachability.probe(true)
    if (signal.aborted) return
  }

  const [
    planRes,
    candRes,
    chanRes,
    funnelRes,
    intentRes,
    orderRes,
    limRes,
    trendRes,
    recRes,
  ] = await Promise.all([
    withOfflineSettlement(() => listPlans(book), settleOpts),
    withOfflineSettlement(() => listCandidates(), settleOpts),
    withOfflineSettlement(() => getChannelStatus(), settleOpts),
    withOfflineSettlement(() => getMissFunnel(7), settleOpts),
    withOfflineSettlement(() => listIntents(book), settleOpts),
    withOfflineSettlement(() => listOrders(book), settleOpts),
    withOfflineSettlement(() => getRiskLimits(book), settleOpts),
    withOfflineSettlement(() => getRejectTrend('', 7), settleOpts),
    withOfflineSettlement(() => getRejectRecords({ days: 1, limit: 200, accountType: book }), settleOpts),
  ])

  if (signal.aborted) return

  const coreResults = [planRes, candRes, chanRes, funnelRes, intentRes, orderRes, limRes, trendRes, recRes]
  const anyOk = coreResults.some((r) => r.ok)
  const firstOffline = coreResults.find((r) => !r.ok && r.offline)

  if (!anyOk && firstOffline) {
    offlineBanner.value = true
    offlineReason.value = firstOffline.reason
  } else {
    offlineBanner.value = false
    offlineReason.value = ''
    await Promise.allSettled([
      risk.refresh(),
      regime.refreshAutonomy(),
      admission.refresh(),
      account.refresh(),
      signals.ready ? Promise.resolve() : signals.refresh(),
    ])
    if (signal.aborted) return
  }

  plans.value = planRes.ok ? planRes.data : []
  intents.value = intentRes.ok ? intentRes.data : []
  orders.value = orderRes.ok ? orderRes.data : []
  historyFunnelDays.value = funnelRes.ok ? funnelRes.data : []
  channels.value = chanRes.ok ? chanRes.data : []

  listErrors.value = {
    plans: planRes.ok ? '' : planRes.reason,
    orders: orderRes.ok ? '' : orderRes.reason,
    intents: intentRes.ok ? '' : intentRes.reason,
    channels: chanRes.ok ? '' : chanRes.reason,
    missed: candRes.ok || funnelRes.ok ? '' : candRes.reason,
  }

  limits.value = limRes.ok ? limRes.data : []
  limitsReady.value = limRes.ok
  rejectTrend.value = trendRes.ok ? trendRes.data : null
  rejects.value = recRes.ok ? recRes.data.items : []
  rejectsReady.value = recRes.ok

  const todayMissed = candRes.ok ? buildMissed(candRes.data) : []
  if (todayMissed.length) {
    missWindowLabel.value = '今日'
    missedCount.value = todayMissed.length
    missedGroups.value = groupMissed(todayMissed)
  } else if (historyFunnelDays.value.length) {
    const agg = new Map<string, number>()
    let total = 0
    for (const day of historyFunnelDays.value) {
      for (const item of day.reasons) {
        agg.set(item.reason, (agg.get(item.reason) ?? 0) + item.count)
        total += item.count
      }
    }
    missWindowLabel.value = `近 ${historyFunnelDays.value.length} 交易日累计`
    missedCount.value = total
    missedGroups.value = [...agg.entries()]
      .sort((a, b) => b[1] - a[1])
      .map(([reason, count]) => ({
        reason,
        label: missLabel(reason),
        count,
        rows: [],
      }))
  } else {
    missWindowLabel.value = '今日'
    missedCount.value = candRes.ok || funnelRes.ok ? 0 : null
    missedGroups.value = []
  }

  const syms = [...new Set(plans.value.filter((p) => p.state !== 'revoked').map((p) => p.plan.symbol))].slice(0, 10)
  if (syms.length && !offlineBanner.value) {
    const quotes = await Promise.all(
      syms.map((sym) => withOfflineSettlement(() => getQuote(sym), { timeoutMs: 2500, signal })),
    )
    if (signal.aborted) return
    const next: Record<string, number | null> = {}
    syms.forEach((sym, i) => {
      const q = quotes[i]
      next[sym] = q && q.ok && q.data.last > 0 ? q.data.last : null
    })
    planQuotes.value = next
  } else {
    planQuotes.value = {}
  }

  loading.value = false
}

async function refreshEverything(forceRetry = true) {
  await Promise.all([
    loadAll(forceRetry),
    matrixRef.value?.load(forceRetry),
    playbooksRef.value?.load(forceRetry),
    lifecycleRef.value?.load(forceRetry),
    exitRulesRef.value?.load(forceRetry),
  ])
}

/* ── L0–L3 档位切换（升级至 L2/L3 强制显式 NtModal 确认） ────────────────── */
function requestSelectMode(level: AutonomyLevel) {
  if (auth.isViewer() || modeBusy.value || currentLevel.value === level) return
  if (isTierLocked(level)) {
    toast.warn(`${level} 档位已锁定`, tierLockReason(level))
    return
  }
  const curRank = currentLevel.value ? TIER_RANK[currentLevel.value] : -1
  const targetRank = TIER_RANK[level]
  if ((level === 'L2' || level === 'L3') && targetRank > curRank) {
    pendingTargetLevel.value = level
    modeConfirmOpen.value = true
    return
  }
  void executeModeSwitch(level)
}

async function confirmModeUpgrade() {
  const target = pendingTargetLevel.value
  if (!target) return
  modeConfirmOpen.value = false
  pendingTargetLevel.value = null
  await executeModeSwitch(target)
}

async function executeModeSwitch(level: AutonomyLevel) {
  if (auth.isViewer() || modeBusy.value || currentLevel.value === level) return
  if (isTierLocked(level)) {
    toast.warn(`${level} 档位已锁定`, tierLockReason(level))
    return
  }
  modeBusy.value = true
  error.value = ''
  try {
    await risk.switchMode({ mode: level, operator: auth.operatorName })
  } catch (err) {
    const msg = messageOf(err)
    error.value = msg
    toast.error(`风控引擎拒绝切换至 ${level}`, msg)
    modeBusy.value = false
    return
  }

  try {
    await regime.setAutonomyLevel(level, {
      actor: auth.operatorName,
      reasonCode: 'autopilot_hub_switch',
    })
    toast.success('自动驾驶档位已同步', `当前档位：${level} · ${MODES.find((m) => m.code === level)?.title ?? ''}`)
  } catch (err) {
    const msg = messageOf(err)
    error.value = `风控模式已切至 ${level}，但协同配置同步失败：${msg}`
    toast.warn('协同配置未同步', msg)
  } finally {
    modeBusy.value = false
  }
}

/* ── W3c 条件单授权（Fail-Closed NtPreflightChecklist + Owner RBAC） ─────── */
const planAuthItems = computed<PreflightItem[]>(() => gateItems(planAuthGates.value, PLAN_AUTH_GATES))
const planAuthBlockText = computed(() => {
  if (!canManageOwner.value) return '仅 owner 角色可授权条件单计划'
  if (!auth.operatorName) return '操作人身份缺失，不能留痕授权'
  if (planAuthGatesBusy.value) return '就绪口核验中，稍候'
  const gaps = blockingGaps(planAuthItems.value)
  if (gaps.length) return gaps.map((i) => `${i.label}${i.why ? `：${i.why}` : ''}`).join('；')
  return ''
})

function openPlanAuth(rec: PlanRecord, mode: 'sim_auto' | 'sim_confirm') {
  if (!canManageOwner.value || !auth.operatorName || planBusyId.value) return
  planAuthError.value = ''
  planAuthTarget.value = {
    plan: rec,
    mode,
    title: mode === 'sim_auto' ? '授权 SIM 条件自动' : '授权逐次确认',
  }
  planAuthOpen.value = true
  planAuthGates.value = []
  planAuthGatesBusy.value = true
  const seq = ++planAuthFetchSeq
  void withOfflineSettlement(() => getOpsReadiness(), { timeoutMs: 3500, fastFailIfOffline: false })
    .then((res) => {
      if (seq === planAuthFetchSeq && !disposed && res.ok) {
        planAuthGates.value = res.data.gates
      }
    })
    .finally(() => {
      if (seq === planAuthFetchSeq) planAuthGatesBusy.value = false
    })
}

async function confirmPlanAuth() {
  const t = planAuthTarget.value
  if (!t || planAuthBlockText.value || planAuthBusy.value) return
  planAuthBusy.value = true
  planAuthError.value = ''
  try {
    const res = await withOfflineSettlement(
      () => authorizePlan(t.plan, t.mode, auth.operatorName),
      { timeoutMs: WRITE_SETTLEMENT_TIMEOUT_MS, fastFailIfOffline: false },
    )
    if (res.ok) {
      planAuthOpen.value = false
      toast.success('计划授权已更新', `${t.plan.plan.symbol} → ${planModeLabel(t.mode)}`)
      await loadAll(false)
    } else {
      planAuthError.value = writeFailureText(res)
    }
  } catch (err) {
    planAuthError.value = messageOf(err)
  } finally {
    planAuthBusy.value = false
  }
}

function onPreflightNavigate(link: string) {
  planAuthOpen.value = false
  openDeeplink(link)
}

async function revokePlan(rec: PlanRecord) {
  if (!canManageOwner.value || planBusyId.value) return
  planBusyId.value = rec.plan.plan_id
  error.value = ''
  try {
    const res = await withOfflineSettlement(
      () => authorizePlan(rec, 'revoke', auth.operatorName),
      { timeoutMs: WRITE_SETTLEMENT_TIMEOUT_MS, fastFailIfOffline: false },
    )
    if (res.ok) {
      toast.success('条件单已撤权', rec.plan.symbol)
      await loadAll(false)
    } else {
      error.value = writeFailureText(res)
    }
  } catch (err) {
    error.value = messageOf(err)
  } finally {
    planBusyId.value = ''
  }
}

async function cancelOneOrder(orderId: string) {
  if (auth.isViewer() || cancelBusyId.value) return
  cancelBusyId.value = orderId
  error.value = ''
  try {
    const res = await withOfflineSettlement(() => cancelOrder(orderId), {
      timeoutMs: WRITE_SETTLEMENT_TIMEOUT_MS,
      fastFailIfOffline: false,
    })
    if (res.ok) {
      toast.success('撤单请求已发送', orderId)
      await loadAll(false)
    } else {
      error.value = writeFailureText(res)
    }
  } catch (err) {
    error.value = messageOf(err)
  } finally {
    cancelBusyId.value = ''
  }
}

/* ── 内联 HITL 待裁决工单处置 ───────────────────────────────────────────── */
async function decideTicket(ticket: HitlTicket, action: HitlDecisionAction) {
  if (!canManageOwner.value || hitlBusyId.value) return
  hitlBusyId.value = ticket.id
  try {
    const res = await withOfflineSettlement(
      () =>
        decideHitlTicket(ticket.id, {
          action,
          actor: auth.operatorName,
          reason_code: hitlReasonCode.value,
          note: hitlNote.value.trim() || undefined,
        }),
      { timeoutMs: WRITE_SETTLEMENT_TIMEOUT_MS, fastFailIfOffline: false },
    )
    if (res.ok) {
      const label = action === 'approve' ? '已放行' : action === 'halve' ? '已减半放行' : '已否决'
      toast.success(`HITL 裁决${label}`, `${ticket.symbol} · ${ticket.id}`)
      hitlNote.value = ''
      await regime.refreshAutonomy()
    } else {
      toast.error(res.offline ? '裁决结果未知' : '裁决没有提交成功', writeFailureText(res))
    }
  } finally {
    hitlBusyId.value = ''
  }
}

/* ── 黑名单快速管理（仅复用既有 /api/strategy/blacklist） ────────────────── */
async function submitBlacklistAdd() {
  const sym = blSymbol.value.trim().toUpperCase()
  if (!sym || blSymbolError.value || !canManageOwner.value || blBusy.value) return
  blBusy.value = true
  try {
    const res = await withOfflineSettlement(
      () => addBlacklist({ symbol: sym, reason: blReason.value.trim() || '人工禁买', operator: auth.operatorName }),
      { timeoutMs: WRITE_SETTLEMENT_TIMEOUT_MS, fastFailIfOffline: false },
    )
    if (res.ok) {
      if (!managedBlacklist.value.includes(sym)) managedBlacklist.value = [sym, ...managedBlacklist.value]
      blSymbol.value = ''
      blReason.value = ''
      toast.success('已加入策略黑名单', sym)
    } else {
      toast.error(res.offline ? '加入黑名单结果未知' : '加入黑名单失败', writeFailureText(res))
    }
  } finally {
    blBusy.value = false
  }
}

async function submitBlacklistRemove(sym: string) {
  if (!sym || !canManageOwner.value || blBusy.value) return
  blBusy.value = true
  try {
    const res = await withOfflineSettlement(() => removeBlacklist(sym), {
      timeoutMs: WRITE_SETTLEMENT_TIMEOUT_MS,
      fastFailIfOffline: false,
    })
    if (res.ok) {
      managedBlacklist.value = managedBlacklist.value.filter((s) => s !== sym)
      toast.success('已移出策略黑名单', sym)
    } else {
      toast.error(res.offline ? '移出黑名单结果未知' : '移出黑名单失败', writeFailureText(res))
    }
  } finally {
    blBusy.value = false
  }
}

const pendingUpgradeSpec = computed(() =>
  pendingTargetLevel.value ? MODES.find((m) => m.code === pendingTargetLevel.value) ?? null : null,
)

watch(
  () => account.book,
  () => {
    void loadAll(false)
  },
)

onMounted(() => {
  void loadAll(false)
})

onBeforeUnmount(() => {
  disposed = true
  ctrl?.abort()
  ctrl = null
})
</script>

<template>
  <div class="ap-shell">
    <div v-if="error" class="ap-err">
      <NtErrorGuide :error="error" retry="重试" :retry-loading="loading" @retry="refreshEverything(true)" />
    </div>

    <!-- 唯一统一精简离线状态条（管辖全部子卡，零重复虚线离线墙） -->
    <OpenHaltBar />

    <div v-if="isOffline" class="ap-offline-bar" role="status" aria-live="polite">
      <div class="ap-offline-bar__left">
        <NtBadge tone="warn" dot>后端离线</NtBadge>
        <span class="ap-offline-bar__msg">
          {{ offlineReason || reachability.reason.value || '后端服务不可达，全部未核对指标已安全收敛为 —（没取到 ≠ 0）。' }}
        </span>
      </div>
      <NtButton size="sm" :loading="loading" @click="refreshEverything(true)">重试连接</NtButton>
    </div>

    <!-- 固定紧凑治理顶带：L0–L3 自主档位 / 20日 SIM 准入 / 网关 + 内联待裁决 + KillSwitch -->
    <div class="ap-band-sticky">
      <div class="ap-band">
        <section class="ap-band__cell ap-band__cell--modes" aria-label="自动驾驶档位">
          <div class="ap-band__head">
            <div class="ap-band__title-wrap">
              <h2 class="ap-band__title">L0–L3 自主档位</h2>
              <NtHint :text="AUTONOMY_HINT" />
              <NtBadge v-if="killLocked" tone="danger" dot>急停锁 L0</NtBadge>
              <NtBadge v-else-if="haltNewOpensActive" tone="warn" dot>暂停新开 · 持仓续管</NtBadge>
              <NtBadge v-else-if="l3Locked" tone="warn">L3 准入锁</NtBadge>
              <NtBadge v-else-if="currentLevel === 'L3'" tone="accent">L3 监督生效</NtBadge>
            </div>
            <div class="ap-band__triggers">
              <span class="ap-band__meta nt-tabular t3">
                宏观上限 {{ regime.macroMaxPos != null ? ratioPct(regime.macroMaxPos, 0) : '—' }}
              </span>
              <button
                type="button"
                class="ap-hitl-pill nt-tabular"
                :class="{ 'is-hot': regime.pendingCount > 0 }"
                @click="hitlModalOpen = true"
              >
                待裁决 {{ regime.pendingOk ? regime.pendingCount : '—' }}
              </button>
              <KillSwitchBar />
            </div>
          </div>

          <div class="modes" role="group" aria-label="切换 L0 至 L3 自动驾驶档位">
            <button
              v-for="m in MODES"
              :key="m.code"
              type="button"
              class="mode"
              :class="{
                'is-l3-locked': isTierLocked(m.code),
                'is-kill-locked': isKillLockOnTier(m.code),
              }"
              :aria-pressed="currentLevel === m.code"
              :disabled="auth.isViewer() || modeBusy || isTierLocked(m.code)"
              :title="isTierLocked(m.code) ? tierLockReason(m.code) : m.desc"
              @click="requestSelectMode(m.code)"
            >
              <span class="mode__top">
                <span class="mode__ident">
                  <i class="mode__led" aria-hidden="true" />
                  <strong class="nt-tabular">{{ m.code }}</strong>
                </span>
                <span v-if="isTierLocked(m.code)" class="mode__lock nt-tabular">
                  {{ tierLockLabel(m.code) }}
                </span>
              </span>
              <span class="mode__name">{{ m.title }}</span>
            </button>
          </div>
        </section>

        <section class="ap-band__cell ap-band__cell--admit" aria-label="模拟盘准入">
          <div class="ap-band__head">
            <div class="ap-band__title-wrap">
              <h2 class="ap-band__title">20日 SIM 准入</h2>
              <NtHint text="实盘四级爬坡第一门禁：连续 20 个真实交易日模拟盘无对账差错、无风控越界、含完整收盘证明，方可放行实盘总闸与 L2/L3 权限。" />
              <NtBadge :tone="admission.liveEnabled ? 'success' : 'warn'">
                实盘{{ admission.liveEnabled ? '已放行' : '锁定' }}
              </NtBadge>
            </div>
            <button type="button" class="nd-link" @click="admissionModalOpen = true">核验</button>
          </div>

          <div class="admit-inline">
            <span class="admit__big nt-tabular">{{ paperDays ?? '—' }}<small class="admit__unit">/{{ PAPER_DAYS_REQUIRED }}日</small></span>
            <div
              class="nd-bar admit__bar"
              :class="{ 'is-neutral': admissionPct == null }"
              role="img"
              :aria-label="`已达标 ${paperDays ?? '未知'} 日，共需 ${PAPER_DAYS_REQUIRED} 日`"
            >
              <i :style="{ width: admissionPct != null ? `${admissionPct}%` : '0%' }" />
            </div>
            <span class="nt-tabular admit__pct t2">{{ admissionPct != null ? `${admissionPct}%` : '—' }}</span>
          </div>

          <ol class="admit__dots" aria-label="最近 20 个交易日准入证据">
            <li v-for="d in admissionDotSlots" :key="d.key">
              <NtTooltip :text="d.hint">
                <span class="admit__dot" :class="`is-${d.status}`" tabindex="0" :aria-label="d.hint" />
              </NtTooltip>
            </li>
          </ol>
        </section>

        <section class="ap-band__cell ap-band__cell--chan" aria-label="执行通道">
          <div class="ap-band__head">
            <div class="ap-band__title-wrap">
              <h2 class="ap-band__title">执行网关</h2>
              <NtHint text="模拟盘始终可用。MiniQMT 与文件单实盘通道默认停用：个人投资者不在券商外部接入的客户范围内，机构客户须声明客户类型并取得券商书面确认后由部署者启用。启用后所有实盘委托仍要过价格笼子与 R01–R19 风控。" />
              <NtBadge :tone="admission.brokerConnected ? 'neutral' : 'warn'">
                柜台{{ admission.brokerConnected ? '已连接' : '未连接' }}
              </NtBadge>
            </div>
            <div class="ap-band__links">
              <span class="nt-tabular t3">{{ account.book || '—' }}</span>
              <NtButton size="sm" variant="quiet" :loading="loading" @click="refreshEverything(true)">刷新</NtButton>
            </div>
          </div>

          <div class="chan-row">
            <ul v-if="channels.length" class="chan">
              <li v-for="c in channels" :key="c.channel" class="chan__pill" :title="`${c.channel}: ${c.status}`">
                <i class="chan__lamp" :class="channelLampClass(c.status)" aria-hidden="true" />
                <span class="chan__name">{{ c.channel }}</span>
                <span class="nt-tabular chan__st">{{ channelStatusLabel(c.status) }}</span>
              </li>
            </ul>
            <span v-else class="ap-band__muted">
              {{ isOffline ? '通道灯：—（离线）' : listErrors.channels ? '通道状态没读到' : '无活跃柜台（不影响 SIM）' }}
            </span>
            <span v-if="blockedBuySymbols.length" class="ap-blocked-pill nt-tabular" :title="`剧本禁买标的：${blockedBuySymbols.join('、')}`">
              禁买 {{ blockedBuySymbols.length }}
            </span>
          </div>
          <LiveChannelNotice />
        </section>
      </div>

      <!-- 3 组渐进子页签栏（0ms 瞬切，消除 >2000px 纵向过载） -->
      <nav class="ap-tabs" role="tablist" aria-label="自动交易治理分区">
        <button
          type="button"
          role="tab"
          class="ap-tab"
          :aria-selected="activeHubTab === 'risk'"
          @click="activeHubTab = 'risk'"
        >
          风控与情景
          <span v-if="rejectsReady && rejects.length" class="ap-tab__cnt nt-tabular">{{ rejects.length }}</span>
        </button>
        <button
          type="button"
          role="tab"
          class="ap-tab"
          :aria-selected="activeHubTab === 'plans'"
          @click="activeHubTab = 'plans'"
        >
          条件单与退出
          <span class="ap-tab__cnt nt-tabular">{{ isOffline ? '—' : activePlanCount }}</span>
        </button>
        <button
          type="button"
          role="tab"
          class="ap-tab"
          :aria-selected="activeHubTab === 'lifecycle'"
          @click="activeHubTab = 'lifecycle'"
        >
          生命周期与准入
        </button>

        <div v-if="blockedBuySymbols.length" class="ap-tabs__telemetry nt-tabular">
          <span class="t3">剧本禁买：</span>
          <span v-for="sym in blockedBuySymbols.slice(0, 4)" :key="sym" class="ap-sym-pill">{{ sym }}</span>
          <span v-if="blockedBuySymbols.length > 4" class="t3">+{{ blockedBuySymbols.length - 4 }}</span>
        </div>
      </nav>
    </div>

    <!-- 子页签 1：风控与情景（~1–1.5 屏，1440×900 一次扫视） -->
    <div v-if="activeHubTab === 'risk'" class="ap-bento">
      <div class="ap-col">
        <AutoRiskChain
          :limits="limits"
          :limits-ready="limitsReady"
          :rejects="rejects"
          :rejects-ready="rejectsReady"
          :trend="rejectTrend"
          :pending="pending"
          :offline="isOffline"
          :compact-offline="true"
          :playbook-posture="playbookPosture"
          :crisis-tier="playbookPosture?.activeCrisisTier ?? null"
          :risk-params="risk.params"
          :tail-risk="tailRisk"
          :daily-loss-limit="dailyLossLimit"
          :positions="account.positions"
          :equity="account.equity"
          :sector-map="sectorMap"
          @open-panel="(id) => emit('open-panel', id)"
        />
      </div>

      <div class="ap-col">
        <ExtremePlaybooksCard
          ref="playbooksRef"
          :book="account.book"
          :compact-offline="true"
          @posture="onPlaybookPosture"
        />

        <AutoStress
          :stress="stress"
          :positions="account.positions"
          :equity="account.equity"
          :daily-loss-limit="dailyLossLimit"
          :positions-ok="account.positionsOk"
          :offline="isOffline"
          :compact-offline="true"
          :pending-buy-notional="pending.addValue"
          :pending-buy-count="pending.count"
          :tail-risk="tailRisk"
          :sector-map="sectorMap"
          @open-exit-rules="activeHubTab = 'plans'"
        />
      </div>
    </div>

    <!-- 子页签 2：条件单与退出（W3c 授权前置 + SIM 卖出条件 + 执行审计 + 策略黑名单） -->
    <div v-else-if="activeHubTab === 'plans'" class="ap-bento">
      <div class="ap-col">
        <section class="nt-terminal-card" aria-label="条件单">
          <header class="nt-card-head">
            <div class="nt-card-head__left">
              <h2 class="nt-card-head__title">条件单</h2>
              <NtHint text="由规则生成的条件单，每张绑定快照版本与失效条件；授权前核验系统就绪状态与属主权限，触发后经 R01–R19 风控链提交。" />
              <NtBadge v-if="isOffline" tone="warn">离线</NtBadge>
            </div>
            <div class="nt-card-head__actions">
              <NtButton size="sm" variant="quiet" :loading="loading" @click="loadAll(true)">刷新</NtButton>
            </div>
          </header>

          <div class="nt-card-subbar ap-subbar">
            <div class="nd-seg" role="tablist" aria-label="条件单状态过滤">
              <button
                type="button"
                role="tab"
                class="nd-seg__btn"
                :aria-selected="planFilter === 'all'"
                @click="planFilter = 'all'"
              >
                全部<span class="nd-mono">{{ isOffline ? '—' : plans.length }}</span>
              </button>
              <button
                type="button"
                role="tab"
                class="nd-seg__btn"
                :aria-selected="planFilter === 'active'"
                @click="planFilter = 'active'"
              >
                待触发<span class="nd-mono">{{ isOffline ? '—' : activePlanCount }}</span>
              </button>
              <button
                type="button"
                role="tab"
                class="nd-seg__btn"
                :aria-selected="planFilter === 'revoked'"
                @click="planFilter = 'revoked'"
              >
                已撤权<span class="nd-mono">{{ isOffline ? '—' : revokedPlanCount }}</span>
              </button>
            </div>
            <span class="nt-tabular t3 ap-subbar__meta">
              {{ canManageOwner ? '属主授权前须核验' : '只读（需属主权限）' }}
            </span>
          </div>

          <div class="card-pad">
            <div v-if="isOffline && !plans.length" class="ap-offline-inline" role="status">
              <span class="t2">条件单列表未返回（均按 — 处理）</span>
              <span class="nt-tabular t3">{{ account.book || '—' }} · —</span>
            </div>
            <div v-else-if="filteredPlans.length" class="tbl-wrap">
              <table class="nd-tbl dense-tbl">
                <thead>
                  <tr>
                    <th scope="col">标的 / 计划</th>
                    <th scope="col">方向</th>
                    <th scope="col" class="r">入场区间</th>
                    <th scope="col" class="r">止损 / 止盈</th>
                    <th scope="col" class="r">现价 / 距触发</th>
                    <th scope="col">状态</th>
                    <th scope="col" class="r">操作</th>
                  </tr>
                </thead>
                <tbody>
                  <tr
                    v-for="rec in filteredPlans"
                    :key="rec.plan.plan_id"
                    :title="rec.plan.summary || rec.reason || '规则生成条件单'"
                  >
                    <td>
                      <div class="sym">
                        <SymbolName :code="rec.plan.symbol" mode="inline" />
                        <span class="nt-tabular sym__sub">{{ rec.plan.plan_id }}</span>
                      </div>
                    </td>
                    <td>
                      <span class="nd-tag" :class="rec.plan.side === 'buy' ? 'nd-tag--up' : 'nd-tag--down'">
                        {{ sideLabel(rec.plan.side) }}
                      </span>
                    </td>
                    <td class="r nt-tabular">{{ price(rec.plan.entry_low) }}–{{ price(rec.plan.entry_high) }}</td>
                    <td class="r nt-tabular">{{ price(rec.plan.stop_loss) }} / {{ price(rec.plan.take_profit) }}</td>
                    <td class="r nt-tabular">
                      <span>{{ price(distanceOf(rec).last) }}</span>
                      <span class="t3"> · </span>
                      <span v-if="distanceOf(rec).expired" class="t3">过期</span>
                      <span v-else-if="distanceOf(rec).inZone" class="nd-tag nd-tag--accent">区间内</span>
                      <span
                        v-else
                        :title="distanceOf(rec).toStop != null ? `距止损 ${signedPct(distanceOf(rec).toStop)}` : ''"
                      >
                        {{ signedPct(distanceOf(rec).toEntry) }}
                      </span>
                    </td>
                    <td>
                      <span class="nd-state" :class="planTone(rec)">
                        {{ planStateLabel(rec.state) }} · {{ planModeLabel(rec.mode) }}
                      </span>
                    </td>
                    <td class="r">
                      <span class="acts">
                        <NtButton
                          v-if="canManageOwner && rec.mode !== 'sim_auto' && rec.plan.account_type === 'SIM'"
                          size="sm"
                          :loading="planBusyId === rec.plan.plan_id"
                          @click="openPlanAuth(rec, 'sim_auto')"
                        >
                          授权
                        </NtButton>
                        <NtButton
                          v-if="canManageOwner && rec.state !== 'revoked'"
                          size="sm"
                          variant="quiet"
                          :loading="planBusyId === rec.plan.plan_id"
                          @click="void revokePlan(rec)"
                        >
                          撤权
                        </NtButton>
                        <span v-if="!canManageOwner" class="t3">—</span>
                      </span>
                    </td>
                  </tr>
                </tbody>
              </table>
            </div>
            <p v-else-if="listErrors.plans" class="card-blank" role="alert">条件单没读到：{{ listErrors.plans }}</p>
            <p v-else class="card-blank" role="status">
              <template v-if="planFilter === 'revoked'">暂无已撤权的条件单。</template>
              <template v-else-if="planFilter === 'active'">暂无待触发的条件单。</template>
              <template v-else>暂无条件单。在「作战中枢」选中信号后点「转 L2」创建。</template>
            </p>
          </div>
        </section>

        <section class="nt-terminal-card" aria-label="委托与执行意图">
          <header class="nt-card-head">
            <div class="nt-card-head__left">
              <h2 class="nt-card-head__title">执行审计</h2>
              <NtHint text="幂等执行审计：同一业务意图（client_order_id + business_key）最多执行一次，支持活动委托一键撤单。" />
              <NtBadge v-if="isOffline" tone="warn">离线</NtBadge>
            </div>
            <div class="nt-card-head__actions">
              <NtButton size="sm" variant="quiet" :loading="loading" @click="loadAll(true)">刷新</NtButton>
            </div>
          </header>

          <div class="nt-card-subbar ap-subbar">
            <div class="nd-seg" role="tablist" aria-label="审计类型">
              <button
                type="button"
                role="tab"
                class="nd-seg__btn"
                :aria-selected="auditTab === 'orders'"
                @click="auditTab = 'orders'"
              >
                近期委托<span class="nd-mono">{{ isOffline ? '—' : orders.length }}</span>
              </button>
              <button
                type="button"
                role="tab"
                class="nd-seg__btn"
                :aria-selected="auditTab === 'intents'"
                @click="auditTab = 'intents'"
              >
                执行意图<span class="nd-mono">{{ isOffline ? '—' : intents.length }}</span>
              </button>
            </div>
            <span class="nt-tabular t3 ap-subbar__meta">{{ account.book || '—' }} 独立账本</span>
          </div>

          <div class="card-pad">
            <div v-if="isOffline && !orders.length && !intents.length" class="ap-offline-inline" role="status">
              <span class="t2">委托与执行意图审计暂不可用（均按 — 处理）</span>
              <span class="nt-tabular t3">委托 — · 意图 —</span>
            </div>

            <template v-else-if="auditTab === 'orders'">
              <div v-if="orders.length" class="tbl-wrap">
                <table class="nd-tbl dense-tbl">
                  <thead>
                    <tr>
                      <th scope="col">标的</th>
                      <th scope="col">方向</th>
                      <th scope="col" class="r">价格</th>
                      <th scope="col" class="r">数量 / 成交</th>
                      <th scope="col">状态</th>
                      <th scope="col">说明</th>
                      <th scope="col" class="r">操作</th>
                    </tr>
                  </thead>
                  <tbody>
                    <tr v-for="o in visibleOrders" :key="o.id">
                      <td><SymbolName :code="o.symbol" mode="inline" /></td>
                      <td>
                        <span class="nd-tag" :class="o.side === 'buy' ? 'nd-tag--up' : 'nd-tag--down'">
                          {{ sideLabel(o.side) }}
                        </span>
                      </td>
                      <td class="r nt-tabular">{{ price(o.price) }}</td>
                      <td class="r nt-tabular">{{ o.volume ?? '—' }} / {{ o.filled ?? '—' }}</td>
                      <td><span class="nd-state">{{ orderStatusLabel(o.status) }}</span></td>
                      <td class="reason" :title="historicalReason(o.reason)">
                        <div class="nt-tabular">{{ formatDateTime(o.createdAt) || '委托时间未返回' }}</div>
                        {{ historicalReason(o.reason) }}
                      </td>
                      <td class="r">
                        <NtButton
                          v-if="!auth.isViewer() && canCancelOrder(o.status)"
                          size="sm"
                          variant="quiet"
                          :loading="cancelBusyId === o.id"
                          @click="cancelOneOrder(o.id)"
                        >
                          撤单
                        </NtButton>
                        <span v-else class="t3">—</span>
                      </td>
                    </tr>
                  </tbody>
                </table>
              </div>
              <p v-if="orders.length > 10" class="more">
                <button type="button" class="nd-link" @click="showAllOrders = !showAllOrders">
                  {{ showAllOrders ? '收起到 10 条' : `展开全部 ${orders.length} 条` }}
                </button>
              </p>
              <p v-else-if="listErrors.orders" class="card-blank" role="alert">委托没读到：{{ listErrors.orders }}</p>
              <p v-else-if="!orders.length" class="card-blank">当前账本无委托记录。</p>
            </template>

            <template v-else>
              <div v-if="intents.length" class="tbl-wrap">
                <table class="nd-tbl dense-tbl">
                  <thead>
                    <tr>
                      <th scope="col">委托编号</th>
                      <th scope="col">计划</th>
                      <th scope="col">状态</th>
                      <th scope="col">说明</th>
                    </tr>
                  </thead>
                  <tbody>
                    <tr
                      v-for="it in showAllIntents ? intents : intents.slice(0, 8)"
                      :key="it.client_order_id + it.business_key"
                    >
                      <td class="nt-tabular">{{ it.client_order_id.slice(0, 18) }}</td>
                      <td class="nt-tabular">{{ it.plan_id || '手动单' }}</td>
                      <td><span class="nd-state">{{ intentStateLabel(it.state) }}</span></td>
                      <td class="reason" :title="historicalReason(it.reason)">{{ historicalReason(it.reason) }}</td>
                    </tr>
                  </tbody>
                </table>
              </div>
              <p v-if="intents.length > 8" class="more">
                <button type="button" class="nd-link" @click="showAllIntents = !showAllIntents">
                  {{ showAllIntents ? '收起到 8 条' : `展开全部 ${intents.length} 条` }}
                </button>
              </p>
              <p v-else-if="listErrors.intents" class="card-blank" role="alert">执行意图没读到：{{ listErrors.intents }}</p>
              <p v-else-if="!intents.length" class="card-blank">无执行意图记录。</p>
            </template>
          </div>
        </section>
      </div>

      <div class="ap-col">
        <AutoExitRules ref="exitRulesRef" :compact-offline="true" />

        <!-- 策略黑名单与剧本禁买遥测（复用既有 /api/strategy/blacklist） -->
        <section class="nt-terminal-card" aria-label="标的黑名单与禁买遥测">
          <header class="nt-card-head">
            <div class="nt-card-head__left">
              <h2 class="nt-card-head__title">标的黑名单 &amp; 剧本禁买</h2>
              <NtHint text="只读展示 PB1–PB6 剧本自动触发的禁买标的与账户暂停新开状态，并支持通过既有 /api/strategy/blacklist 接口增删人工禁买标的。" />
              <NtBadge v-if="haltNewOpensActive" tone="warn" dot>暂停新开 · 持仓续管</NtBadge>
            </div>
          </header>
          <div class="card-pad ap-bl">
            <div class="ap-bl__telemetry">
              <span class="t3">剧本禁买（只读）：</span>
              <template v-if="blockedBuySymbols.length">
                <span v-for="sym in blockedBuySymbols" :key="sym" class="ap-sym-pill nt-tabular">{{ sym }}</span>
              </template>
              <span v-else class="t3">{{ isOffline ? '—（离线）' : '无剧本禁买标的' }}</span>
            </div>

            <form v-if="canManageOwner && !isOffline" class="ap-bl__form" @submit.prevent="submitBlacklistAdd">
              <NtInput
                v-model="blSymbol"
                placeholder="标的代码如 600519.SH"
                mono
                aria-label="黑名单代码"
                :invalid="!!blSymbolError"
                :hint="blSymbolError"
              />
              <NtInput v-model="blReason" placeholder="禁买原因（可选）" aria-label="禁买原因" />
              <NtButton type="submit" size="sm" :loading="blBusy" :disabled="!blSymbol.trim() || !!blSymbolError">加黑名单</NtButton>
            </form>

            <div v-if="managedBlacklist.length" class="ap-bl__managed">
              <span class="t3">本次已维护黑名单：</span>
              <span v-for="sym in managedBlacklist" :key="sym" class="ap-sym-pill nt-tabular">
                {{ sym }}
                <button
                  v-if="canManageOwner"
                  type="button"
                  class="ap-sym-pill__x"
                  aria-label="移出黑名单"
                  @click="void submitBlacklistRemove(sym)"
                >
                  ×
                </button>
              </span>
            </div>
          </div>
        </section>
      </div>
    </div>

    <!-- 子页签 3：生命周期与准入（资金矩阵 + 7阶段生命周期 + 漏选归因） -->
    <div v-else class="ap-bento">
      <div class="ap-col">
        <PortfolioMatrixCard
          ref="matrixRef"
          :book="account.book"
          :compact-offline="true"
          @loaded="onMatrixLoaded"
        />

        <section class="nt-terminal-card" aria-label="漏选归因">
          <header class="nt-card-head">
            <div class="nt-card-head__left">
              <h2 class="nt-card-head__title">漏选归因</h2>
              <NtHint text="聚合候选池被规则或风控剔除的主要原因；当日无记录时回退近 7 个交易日漏斗，点击标的直达信号中枢核查。" />
              <span class="nt-card-head__meta">
                {{ missWindowLabel }} · {{ missedCount ?? '—' }} 只
              </span>
              <NtBadge v-if="isOffline" tone="warn">离线</NtBadge>
            </div>
            <div class="nt-card-head__actions">
              <button type="button" class="nd-link" @click="emit('open-panel', 'signals')">信号中枢</button>
            </div>
          </header>

          <div class="card-pad">
            <div v-if="isOffline && !missedGroups.length" class="ap-offline-inline" role="status">
              <span class="t2">漏选归因漏斗未返回（均按 — 处理）</span>
              <span class="nt-tabular t3">{{ missWindowLabel }} · —</span>
            </div>
            <ul v-else-if="missedGroups.length" class="miss">
              <li v-for="g in missedGroups" :key="g.reason" class="miss__row">
                <div class="miss__top">
                  <span class="miss__label">{{ g.label }}</span>
                  <span class="nt-tabular miss__count">{{ g.count }} 只</span>
                </div>
                <div class="nd-bar miss__bar">
                  <i :style="{ width: `${Math.max(4, Math.round((g.count / maxGroupCount) * 100))}%` }" />
                </div>
                <div v-if="g.rows.length" class="miss__samples">
                  <button
                    v-for="row in g.rows.slice(0, 4)"
                    :key="row.symbol + row.strategy"
                    type="button"
                    class="sample"
                    :title="`规则分 ${row.ruleScore ?? '—'}，打开信号中枢核查`"
                    @click="emit('open-panel', 'signals', { symbol: row.symbol })"
                  >
                    <SymbolName :code="row.symbol" mode="inline" :clickable="false" />
                    <span class="nt-tabular">{{ row.ruleScore ?? '—' }}</span>
                  </button>
                </div>
              </li>
            </ul>
            <p v-else-if="listErrors.missed" class="card-blank" role="alert">漏选归因没读到：{{ listErrors.missed }}</p>
            <p v-else class="card-blank">当前无漏选归因记录。</p>
          </div>
        </section>
      </div>
      <div class="ap-col">
        <StrategyLifecycleCard ref="lifecycleRef" :compact-offline="true" />
      </div>
    </div>

    <!-- 模态 1：L2 / L3 自主档位升级显式确认 -->
    <NtModal
      v-model:open="modeConfirmOpen"
      :title="`确认升级自主档位至 ${pendingTargetLevel || ''}`"
      width="460px"
    >
      <div v-if="pendingUpgradeSpec" class="ap-modal-body">
        <p class="ap-modal-lead">
          即将把自主档位从 <strong class="nt-tabular">{{ currentLevel || '未知' }}</strong> 切换至
          <strong class="nt-tabular">{{ pendingUpgradeSpec.code }} · {{ pendingUpgradeSpec.title }}</strong>。
        </p>
        <p class="ap-modal-note">{{ pendingUpgradeSpec.desc }}</p>
        <div class="ap-modal-facts nt-tabular">
          <span>账本：{{ account.book || '—' }}</span>
          <span>SIM 准入：{{ paperDays ?? '—' }}/{{ PAPER_DAYS_REQUIRED }} 日</span>
          <span>操作人：{{ auth.operatorName || '—' }}</span>
        </div>
        <p class="ap-modal-note">
          切换后将按顺序同步至 Go 风控引擎（R01–R19）与人机协同顶栏（NtRegimeRibbon）；若风控引擎拒绝则中止同步以防止状态分裂。
        </p>
      </div>
      <template #footer>
        <NtButton size="sm" variant="quiet" @click="modeConfirmOpen = false">取消</NtButton>
        <NtButton size="sm" variant="primary" :loading="modeBusy" @click="void confirmModeUpgrade()">
          确认切换至 {{ pendingTargetLevel }}
        </NtButton>
      </template>
    </NtModal>

    <!-- 模态 2：W3c 条件单授权 Fail-Closed 前置检查 -->
    <NtModal v-model:open="planAuthOpen" :title="planAuthTarget?.title || '条件单计划授权'" width="520px">
      <p class="ap-modal-note">
        「必需」项未就位不能提交（Fail-Closed）；数据源/模型为提示项，断了会空跑但不伤现状仓位。
      </p>
      <NtPreflightChecklist :items="planAuthItems" title="计划授权前置检查" @navigate="onPreflightNavigate" />
      <NtErrorGuide :error="planAuthError" />
      <template #footer>
        <NtButton variant="quiet" size="sm" @click="planAuthOpen = false">先不授权</NtButton>
        <NtButton
          size="sm"
          variant="primary"
          :loading="planAuthBusy"
          :disabled="!!planAuthBlockText"
          :disabled-reason="planAuthBlockText"
          @click="void confirmPlanAuth()"
        >
          确认授权
        </NtButton>
      </template>
    </NtModal>

    <!-- 模态 3：内联 HITL 待裁决工单队列（零 Dock 弹出） -->
    <NtModal v-model:open="hitlModalOpen" :title="`HITL 待裁决队列（${regime.pendingCount}）`" width="640px">
      <div class="ap-modal-body">
        <div class="ap-hitl-controls">
          <label class="ap-hitl-field">
            <span class="t3">裁决归因码</span>
            <select v-model="hitlReasonCode">
              <option v-for="r in HITL_REASONS" :key="r.code" :value="r.code">{{ r.label }}</option>
            </select>
          </label>
          <NtInput v-model="hitlNote" placeholder="可选备注（写入审计）" aria-label="裁决备注" />
        </div>

        <div v-if="regime.pendingTickets.length" class="ap-hitl-list">
          <article v-for="tk in regime.pendingTickets" :key="tk.id" class="ap-hitl-card">
            <div class="ap-hitl-card__top">
              <SymbolName :code="tk.symbol" mode="inline" :clickable="false" />
              <span class="nd-tag" :class="tk.side === 'buy' ? 'nd-tag--up' : 'nd-tag--down'">
                {{ sideLabel(tk.side) }}
              </span>
              <span class="nt-tabular t2">{{ price(tk.price) }} × {{ tk.originalVolume ?? '—' }} 股</span>
              <span class="nt-tabular t3 ap-hitl-card__ttl">
                剩余 {{ tk.remainingSeconds != null ? `${Math.round(tk.remainingSeconds)}s` : '—' }} · {{ clock(tk.createdAt) }}
              </span>
            </div>
            <div v-if="tk.triggers.length" class="ap-hitl-gates">
              <span v-for="g in tk.triggers" :key="g.code" class="ap-sym-pill">
                {{ g.name || g.code }}<template v-if="g.detail">：{{ g.detail }}</template>
              </span>
            </div>
            <div class="ap-hitl-actions">
              <NtButton
                size="sm"
                variant="primary"
                :disabled="!canManageOwner || Boolean(hitlBusyId)"
                :loading="hitlBusyId === tk.id"
                @click="void decideTicket(tk, 'approve')"
              >
                放行
              </NtButton>
              <NtButton
                size="sm"
                variant="quiet"
                :disabled="!canManageOwner || Boolean(hitlBusyId)"
                :loading="hitlBusyId === tk.id"
                @click="void decideTicket(tk, 'halve')"
              >
                减半执行
              </NtButton>
              <NtButton
                size="sm"
                variant="danger"
                :disabled="!canManageOwner || Boolean(hitlBusyId)"
                :loading="hitlBusyId === tk.id"
                @click="void decideTicket(tk, 'veto')"
              >
                否决
              </NtButton>
            </div>
          </article>
        </div>
        <p v-else-if="!regime.pendingOk" class="card-blank" role="alert">待裁决工单没读到，请刷新重试；不代表没有工单。</p>
        <p v-else class="card-blank">当前无挂起等待人工裁决的 L2 异常工单（超时自动 Fail-Safe 放弃）。</p>
      </div>
      <template #footer>
        <NtButton size="sm" variant="quiet" @click="hitlModalOpen = false">关闭</NtButton>
      </template>
    </NtModal>

    <!-- 模态 4：内联 20 日 SIM 准入核验（零 Dock 弹出） -->
    <NtModal v-model:open="admissionModalOpen" title="20 日 SIM 准入核验与实盘总闸" width="700px">
      <LiveChannelNotice />
      <PaperAdmission />
      <template #footer>
        <NtButton size="sm" variant="quiet" @click="admissionModalOpen = false">关闭</NtButton>
      </template>
    </NtModal>
  </div>
</template>

<style scoped>
.ap-shell {
  display: flex;
  flex-direction: column;
  gap: var(--nt-sp-2);
  min-width: 0;
}

.ap-err {
  min-width: 0;
}

.ap-offline-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--nt-sp-2);
  min-height: 34px;
  padding: 4px var(--nt-sp-3);
  border-radius: var(--nt-radius-m);
  border: 1px solid color-mix(in srgb, var(--nt-warn) 44%, var(--nt-border-1));
  background: var(--nt-warn-soft);
}

.ap-offline-bar__left {
  display: flex;
  align-items: center;
  gap: var(--nt-sp-2);
  min-width: 0;
}

.ap-offline-bar__msg {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-1);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.ap-offline-inline {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--nt-sp-2);
  flex-wrap: wrap;
  padding: 6px 10px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
  font-size: var(--nt-fs-micro);
}

/* 固定紧凑治理顶带 + 3 组子页签 */
.ap-band-sticky {
  position: sticky;
  top: 0;
  z-index: 4;
  display: flex;
  flex-direction: column;
  gap: var(--nt-sp-2);
  background: var(--nt-bg-0);
  padding-bottom: 2px;
}

.ap-band {
  display: grid;
  grid-template-columns: minmax(0, 1.95fr) minmax(0, 1.05fr) minmax(0, 1fr);
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-bg-1);
  overflow: hidden;
}

.ap-band__cell {
  min-width: 0;
  display: flex;
  flex-direction: column;
  justify-content: center;
  gap: 6px;
  padding: 8px 12px;
}

.ap-band__cell + .ap-band__cell {
  border-left: 1px solid var(--nt-border-1);
}

.ap-band__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--nt-sp-2);
  min-height: 22px;
}

.ap-band__title-wrap {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
}

.ap-band__title {
  margin: 0;
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  line-height: 1.25;
  color: var(--nt-text-1);
  white-space: nowrap;
}

.ap-band__triggers {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  flex-shrink: 0;
}

.ap-band__meta {
  font-size: var(--nt-fs-micro);
  white-space: nowrap;
}

.ap-hitl-pill {
  height: 22px;
  padding: 0 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-bg);
  color: var(--nt-text-2);
  font: inherit;
  font-size: var(--nt-fs-micro);
  cursor: pointer;
}

.ap-hitl-pill:hover {
  border-color: var(--nt-border-2);
  color: var(--nt-text-1);
}

.ap-hitl-pill.is-hot {
  border-color: color-mix(in srgb, var(--nt-warn) 50%, var(--nt-border-1));
  background: var(--nt-warn-soft);
  color: var(--nt-warn);
  font-weight: 600;
}

.ap-band__muted {
  margin: 0;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.ap-band__links {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: var(--nt-fs-micro);
  flex-shrink: 0;
}

/* 3 组渐进子页签栏（0ms 瞬切） */
.ap-tabs {
  display: flex;
  align-items: center;
  gap: 4px;
  height: 32px;
  padding: 0 8px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-bg-1);
}

.ap-tab {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  height: 24px;
  padding: 0 10px;
  border: 1px solid transparent;
  border-radius: var(--nt-radius-s);
  background: transparent;
  color: var(--nt-text-2);
  font: inherit;
  font-size: var(--nt-fs-caption);
  cursor: pointer;
  white-space: nowrap;
}

.ap-tab:hover {
  color: var(--nt-text-1);
  background: var(--nt-bg-2);
}

.ap-tab[aria-selected='true'] {
  background: var(--nt-bg-3);
  border-color: var(--nt-border-2);
  color: var(--nt-text-1);
  font-weight: 600;
}

.ap-tab__cnt {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.ap-tabs__telemetry {
  margin-left: auto;
  display: inline-flex;
  align-items: center;
  gap: 4px;
  font-size: var(--nt-fs-micro);
  overflow: hidden;
}

.ap-sym-pill {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  padding: 1px 6px;
  border-radius: var(--nt-radius-s);
  border: 1px solid color-mix(in srgb, var(--nt-warn) 40%, var(--nt-border-0));
  background: var(--nt-warn-soft);
  color: var(--nt-warn);
  font-size: var(--nt-fs-micro);
}

.ap-sym-pill__x {
  padding: 0 2px;
  border: 0;
  background: transparent;
  color: inherit;
  cursor: pointer;
}

.ap-blocked-pill {
  padding: 1px 6px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-warn-soft);
  color: var(--nt-warn);
  font-size: var(--nt-fs-micro);
  flex-shrink: 0;
}

/* L0–L3 四档仪表切换器 */
.modes {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 6px;
}

.mode {
  position: relative;
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 1px;
  min-width: 0;
  padding: 5px 8px;
  border: 1px solid var(--nt-border-0);
  border-radius: var(--nt-radius-s);
  background: var(--nt-data-bg);
  color: var(--nt-text-2);
  font: inherit;
  text-align: left;
  cursor: pointer;
}

.mode__top {
  width: 100%;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 4px;
}

.mode__ident {
  display: inline-flex;
  align-items: center;
  gap: 5px;
}

.mode__led {
  width: 6px;
  height: 6px;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-border-2);
  flex-shrink: 0;
}

.mode strong {
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  color: var(--nt-text-1);
}

.mode__lock {
  padding: 0 4px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-warn-soft);
  color: var(--nt-warn);
  font-size: var(--nt-fs-micro);
  line-height: 15px;
}

.mode__name {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
  max-width: 100%;
}

.mode:hover:not(:disabled) {
  background: var(--nt-bg-2);
  border-color: var(--nt-border-2);
}

.mode[aria-pressed='true'] {
  background: var(--nt-accent-soft);
  border-color: var(--nt-accent-border);
  box-shadow: inset 2px 0 0 var(--nt-accent), var(--nt-glow-active);
  color: var(--nt-text-1);
}

.mode[aria-pressed='true'] .mode__led {
  background: var(--nt-accent);
  box-shadow: 0 0 6px var(--nt-pulse-glow);
}

.mode[aria-pressed='true'] strong {
  color: var(--nt-accent);
}

.mode[aria-pressed='true'] .mode__name {
  color: var(--nt-text-1);
}

.mode.is-l3-locked {
  background: var(--nt-warn-soft);
  border-color: color-mix(in srgb, var(--nt-warn) 44%, var(--nt-border-1));
}

.mode.is-l3-locked .mode__led {
  background: var(--nt-warn);
}

.mode.is-l3-locked.is-kill-locked {
  background: var(--nt-danger-soft);
  border-color: color-mix(in srgb, var(--nt-danger) 50%, var(--nt-border-1));
}

.mode.is-l3-locked.is-kill-locked .mode__led {
  background: var(--nt-danger);
}

.mode.is-l3-locked.is-kill-locked .mode__lock {
  background: var(--nt-danger-soft);
  color: var(--nt-danger);
}

.mode:disabled {
  opacity: 0.72;
  cursor: not-allowed;
}

.mode:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

/* 20日 SIM 准入响应式格点（repeat(20, minmax(4px, 1fr))） */
.admit-inline {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
}

.admit__big {
  font-size: var(--nt-fs-panel);
  line-height: 18px;
  font-weight: 600;
  color: var(--nt-text-0);
  white-space: nowrap;
}

.admit__unit {
  font-size: var(--nt-fs-micro);
  font-weight: 400;
  color: var(--nt-text-3);
}

.admit__bar {
  flex: 1 1 auto;
  height: 5px;
  min-width: 48px;
}

.admit__bar > i {
  background: var(--nt-success);
}

.admit__bar.is-neutral > i {
  background: var(--nt-bg-3);
}

.admit__pct {
  font-size: var(--nt-fs-micro);
  flex-shrink: 0;
}

.admit__dots {
  display: grid;
  grid-template-columns: repeat(20, minmax(4px, 1fr));
  gap: 3px;
  margin: 0;
  padding: 0;
  list-style: none;
}

.admit__dot {
  display: block;
  width: 100%;
  height: 8px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-3);
}

.admit__dot.is-qualified {
  background: var(--nt-success);
}

.admit__dot.is-running {
  background: var(--nt-accent);
}

.admit__dot.is-incomplete {
  background: var(--nt-warn);
}

.admit__dot.is-neutral {
  background: var(--nt-bg-3);
}

.admit__dot:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

/* 多通道执行灯 */
.chan-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--nt-sp-2);
  min-width: 0;
}

.chan {
  margin: 0;
  padding: 0;
  list-style: none;
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  min-width: 0;
}

.chan__pill {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  padding: 3px 7px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-bg);
  font-size: var(--nt-fs-micro);
}

.chan__lamp {
  width: 6px;
  height: 6px;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-border-2);
  flex-shrink: 0;
}

.chan__lamp.is-ok {
  background: var(--nt-success);
}

.chan__lamp.is-warn {
  background: var(--nt-warn);
}

.chan__lamp.is-danger {
  background: var(--nt-danger);
}

.chan__name {
  color: var(--nt-text-1);
  font-weight: 500;
}

.chan__st {
  color: var(--nt-text-3);
}

/* 均衡双栏 Bento 网格 */
.ap-bento {
  display: grid;
  grid-template-columns: minmax(0, 1.08fr) minmax(0, 1fr);
  gap: var(--nt-sp-3);
  align-items: start;
  min-width: 0;
}

.ap-col {
  display: flex;
  flex-direction: column;
  gap: var(--nt-sp-3);
  min-width: 0;
  container: nd-pane / inline-size;
}

.ap-subbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--nt-sp-2);
  height: 28px;
  min-height: 28px;
  padding: 0 var(--nt-sp-3);
  border-bottom: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
}

.ap-subbar__meta {
  font-size: var(--nt-fs-micro);
}

.card-pad {
  padding: var(--nt-sp-3);
  min-width: 0;
}

.tbl-wrap {
  border: 1px solid var(--nt-border-0);
  border-radius: var(--nt-radius-m);
  background: var(--nt-data-bg);
  overflow-x: auto;
}

.dense-tbl th:first-child,
.dense-tbl td:first-child {
  padding-left: 12px;
}

.dense-tbl th:last-child,
.dense-tbl td:last-child {
  padding-right: 12px;
}

.dense-tbl td {
  height: 34px;
  font-size: var(--nt-fs-caption);
}

.card-blank {
  margin: 0;
  padding: var(--nt-sp-2) 4px;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.sym {
  display: flex;
  flex-direction: column;
  gap: 0;
}

.sym__sub {
  font-size: var(--nt-fs-micro);
  line-height: 14px;
  color: var(--nt-text-3);
}

.acts {
  display: inline-flex;
  gap: 6px;
}

.reason {
  max-width: 240px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.more {
  margin: var(--nt-sp-2) 0 0;
}

.ap-bl {
  display: flex;
  flex-direction: column;
  gap: var(--nt-sp-2);
}

.ap-bl__telemetry,
.ap-bl__managed {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
  font-size: var(--nt-fs-micro);
}

.ap-bl__form {
  display: grid;
  grid-template-columns: minmax(0, 1fr) minmax(0, 1.2fr) auto;
  gap: var(--nt-sp-2);
  align-items: start;
}

.miss {
  margin: 0;
  padding: 0;
  list-style: none;
  display: flex;
  flex-direction: column;
  gap: var(--nt-sp-2);
}

.miss__row {
  display: grid;
  gap: 6px;
  padding: var(--nt-sp-2) 10px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-bg);
}

.miss__top {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: var(--nt-sp-2);
}

.miss__label {
  font-size: var(--nt-fs-caption);
  font-weight: 500;
  color: var(--nt-text-1);
}

.miss__count {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
}

.miss__bar > i {
  background: var(--nt-text-3);
}

.miss__row:first-child .miss__bar > i {
  background: var(--nt-warn);
}

.miss__samples {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}

.sample {
  display: inline-flex;
  align-items: baseline;
  gap: 6px;
  height: 22px;
  padding: 0 8px;
  border: 1px solid var(--nt-border-0);
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-2);
  color: var(--nt-text-1);
  font: inherit;
  font-size: var(--nt-fs-micro);
  line-height: 20px;
  cursor: pointer;
}

.sample .nt-tabular {
  color: var(--nt-text-3);
}

.sample:hover {
  background: var(--nt-bg-3);
}

/* 治理模态内容 */
.ap-modal-body {
  display: flex;
  flex-direction: column;
  gap: var(--nt-sp-2);
}

.ap-modal-lead {
  margin: 0;
  font-size: var(--nt-fs-body);
  color: var(--nt-text-1);
}

.ap-modal-note {
  margin: 0;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
  line-height: 1.5;
}

.ap-modal-facts {
  display: flex;
  flex-wrap: wrap;
  gap: 12px;
  padding: 6px 10px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-data-inset);
  border: 1px solid var(--nt-border-0);
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-1);
}

.ap-hitl-controls {
  display: grid;
  grid-template-columns: minmax(0, 1fr) minmax(0, 1fr);
  gap: var(--nt-sp-2);
  align-items: end;
}

.ap-hitl-field {
  display: flex;
  flex-direction: column;
  gap: 4px;
  font-size: var(--nt-fs-micro);
}

.ap-hitl-list {
  display: flex;
  flex-direction: column;
  gap: var(--nt-sp-2);
}

.ap-hitl-card {
  display: flex;
  flex-direction: column;
  gap: 6px;
  padding: 10px 12px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-bg);
}

.ap-hitl-card__top {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  font-size: var(--nt-fs-caption);
}

.ap-hitl-card__ttl {
  margin-left: auto;
  font-size: var(--nt-fs-micro);
}

.ap-hitl-gates {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}

.ap-hitl-actions {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: 8px;
}

.t2 {
  color: var(--nt-text-2);
}

.t3 {
  color: var(--nt-text-3);
}

@media (max-width: 1279px) {
  .ap-band {
    grid-template-columns: minmax(0, 1fr) minmax(0, 1fr);
  }

  .ap-band__cell--modes {
    grid-column: 1 / -1;
    border-bottom: 1px solid var(--nt-border-1);
  }

  .ap-band__cell:nth-child(2) {
    border-left: 0;
  }

  .ap-bento {
    grid-template-columns: minmax(0, 1fr);
  }
}

@media (max-width: 879px) {
  .ap-band {
    grid-template-columns: minmax(0, 1fr);
  }

  .ap-band__cell + .ap-band__cell {
    border-left: 0;
    border-top: 1px solid var(--nt-border-1);
  }

  .modes {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}
</style>
