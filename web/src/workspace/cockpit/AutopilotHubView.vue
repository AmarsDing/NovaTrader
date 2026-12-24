<script setup lang="ts">
/**
 * ③ 自动交易与风控 · AutopilotHub Pro（Wave 2 机构级自治治理与压力测试控制室）：
 * - 统一单条顶部精简离线栏 + compactOffline 下沉，彻底消除 10x 重复虚线离线框与空鬼影网格；
 * - 顶带 .ap-band 压缩为 76–84px 单排指挥治理条（L0–L3 仪表切换器含激活光轨/LED与 KillSwitch/SIM 锁定态 + 20日SIM进度 + 多通道灯）；
 * - Bento 重排：AutoRiskChain (R01–R17 + 五大硬护栏) 与 PortfolioMatrixCard 首屏并排坐落 900px 折线之上；
 * - 联动 VaR/CVaR + HHI 集中度 + 多机制交互压力测试 + PB3 单票停牌空间 + 条件单状态过滤与委托展开。
 */
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { authorizePlan, listIntents, listPlans, type ExecutionIntent, type PlanRecord } from '@/api/automation'
import type { PlaybookPosture, PortfolioMatrixSnapshot } from '@/api/deep'
import type { AutonomyLevel } from '@/api/hitl'
import { getQuote } from '@/api/market'
import {
  getRejectRecords,
  getRejectTrend,
  getRiskLimits,
  type RejectRecordItem,
  type RejectTrend,
  type RiskLimitItem,
} from '@/api/risk'
import { getMissFunnel, listCandidates, type MissFunnelDayItem } from '@/api/strategy'
import { cancelOrder, getChannelStatus, listOrders, type ChannelStatus, type Order } from '@/api/trade'
import SymbolName from '@/display/SymbolName.vue'
import { useAccountStore } from '@/stores/account'
import { useAdmissionStore } from '@/stores/admission'
import { useAuthStore } from '@/stores/auth'
import { useRegimeStore } from '@/stores/regime'
import { useRiskStore } from '@/stores/risk'
import { useSignalsStore } from '@/stores/signals'
import NtBadge from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtErrorGuide from '@/ui/NtErrorGuide.vue'
import NtHint from '@/ui/NtHint.vue'
import NtTooltip from '@/ui/NtTooltip.vue'
import { useToast } from '@/ui/useToast'
import { canCancelOrder, messageOf, missLabel, orderStatusLabel, price, ratioPct, sideLabel } from '@/utils/format'
import { useBackendReachability, withOfflineSettlement } from '@/utils/offline-guard'
import { buildMissed, groupMissed, PAPER_DAYS_REQUIRED } from '@/view/decision-desk'
import {
  admissionDots,
  buildStress,
  computePortfolioTailRisk,
  pendingExposure,
  planDistance,
} from '@/view/risk-scenario'
import AutoExitRules from '@/workspace/cockpit/AutoExitRules.vue'
import AutoRiskChain from '@/workspace/cockpit/AutoRiskChain.vue'
import AutoStress from '@/workspace/cockpit/AutoStress.vue'
import ExtremePlaybooksCard from '@/workspace/cockpit/autopilot/ExtremePlaybooksCard.vue'
import PortfolioMatrixCard from '@/workspace/cockpit/autopilot/PortfolioMatrixCard.vue'
import StrategyLifecycleCard from '@/workspace/cockpit/autopilot/StrategyLifecycleCard.vue'

interface AutonomyTierSpec {
  code: AutonomyLevel
  title: string
  desc: string
  requiresLiveGate?: boolean
}

const MODES: readonly AutonomyTierSpec[] = [
  {
    code: 'L0',
    title: '观察镜像',
    desc: '只采集数据、产出评分与影子单，不下任何真实或模拟委托。',
  },
  {
    code: 'L1',
    title: '领航确认',
    desc: 'SIM 全自动；LIVE 每笔走 30s 人工确认后经 R01–R17 风控执行。',
  },
  {
    code: 'L2',
    title: '护栏半自动',
    desc: '需连续 20 真实交易日 SIM 准入；常态一致信号自动执行，命中 5 大例外闸门挂起裁决。',
  },
  {
    code: 'L3',
    title: '监督全自动',
    desc: '仅限成熟低相关策略（多因子基石/ETF轮动/尾盘逆回购），由宏观仓位旋钮+行业禁买+KillSwitch 顶层管控。',
    requiresLiveGate: true,
  },
] as const

const AUTONOMY_HINT =
  '唯一 L0–L3 安全递进分级（与顶栏双脉冲带实时同步）：L0 观察镜像仅产信号与影子单；L1 领航确认每笔人工确认；L2 护栏半自动须通过连续 20 个真实交易日模拟盘准入，白名单一致信号直通 R01–R17，命中 5 大例外闸门则挂起裁决（超时 Fail-Safe 放弃）；L3 监督全自动仅对成熟低相关策略开放，实盘未满 20 日准入自动锁定，大模型与 Kronos 永不直接下单。'

const emit = defineEmits<{ (e: 'open-panel', panelId: string, params?: Record<string, unknown>): void }>()

const auth = useAuthStore()
const account = useAccountStore()
const admission = useAdmissionStore()
const risk = useRiskStore()
const regime = useRegimeStore()
const signals = useSignalsStore()
const toast = useToast()
const reachability = useBackendReachability()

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
const historyFunnelDays = ref<MissFunnelDayItem[]>([])
const limits = ref<RiskLimitItem[]>([])
const limitsReady = ref(false)
const rejects = ref<RejectRecordItem[]>([])
const rejectsReady = ref(false)
const rejectTrend = ref<RejectTrend | null>(null)
const playbookPosture = ref<PlaybookPosture | null>(null)
const matrixAnnualVol = ref<number | null>(null)
/** 条件单标的的现价，用来算离触发还有多远 */
const planQuotes = ref<Record<string, number | null>>({})

const matrixRef = ref<InstanceType<typeof PortfolioMatrixCard> | null>(null)
const playbooksRef = ref<InstanceType<typeof ExtremePlaybooksCard> | null>(null)
const lifecycleRef = ref<InstanceType<typeof StrategyLifecycleCard> | null>(null)
const exitRulesRef = ref<InstanceType<typeof AutoExitRules> | null>(null)

let ctrl: AbortController | null = null

/** 统一主权档位：优先 useRegimeStore（顶栏双脉冲同源），回退已核对的 risk.mode */
const currentLevel = computed<AutonomyLevel | null>(() => {
  if (regime.autonomyLevel) return regime.autonomyLevel
  if (risk.ready && ['L0', 'L1', 'L2', 'L3'].includes(risk.mode)) {
    return risk.mode as AutonomyLevel
  }
  return null
})

const paperDays = computed(() => account.paperDays ?? admission.report?.consecutive_days ?? null)
const simGateMet = computed(() => admission.liveEnabled || (paperDays.value != null && paperDays.value >= PAPER_DAYS_REQUIRED))
const killLocked = computed(() => risk.killActive)
const l2Locked = computed(() => account.book === 'LIVE' && !simGateMet.value)
const l3Locked = computed(() => account.book === 'LIVE' && !simGateMet.value)
const admissionPct = computed(() => {
  const days = paperDays.value ?? 0
  return Math.round(Math.max(0, Math.min(1, days / PAPER_DAYS_REQUIRED)) * 100)
})
const isOffline = computed(() => offlineBanner.value || reachability.isOffline.value)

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
    return `实盘需连续完成 ${PAPER_DAYS_REQUIRED} 个交易日 SIM 准入且限成熟低相关策略方可解锁 L3 监督全自动。`
  }
  return ''
}

const dailyLossLimit = computed(() => {
  const it = limits.value.find((x) => x.key === 'risk.daily_loss_pct')
  return it && it.limit > 0 ? it.limit : null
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

const tailRisk = computed(() => {
  if (isOffline.value || !account.positionsOk) return null
  return computePortfolioTailRisk(account.positions, account.equity, dailyLossLimit.value, {
    annualVol: matrixAnnualVol.value,
  })
})

const dots = computed(() => admissionDots(admission.report?.days ?? []))
const maxGroupCount = computed(() => Math.max(1, ...missedGroups.value.map((g) => g.count)))

const activePlanCount = computed(() => plans.value.filter((p) => p.state !== 'revoked').length)
const revokedPlanCount = computed(() => plans.value.filter((p) => p.state === 'revoked').length)
const filteredPlans = computed(() => {
  if (planFilter.value === 'active') return plans.value.filter((p) => p.state !== 'revoked')
  if (planFilter.value === 'revoked') return plans.value.filter((p) => p.state === 'revoked')
  return plans.value
})
const visibleOrders = computed(() => (showAllOrders.value ? orders.value : orders.value.slice(0, 10)))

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
    // 仅在核心探测确认后端可达后刷新吞错型 Store，绝不经 withOfflineSettlement 包装避免误写全局 online 态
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

async function selectMode(level: AutonomyLevel) {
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

async function toggleAuth(rec: PlanRecord, mode: 'sim_auto' | 'sim_confirm' | 'revoke') {
  if (auth.isViewer() || planBusyId.value) return
  planBusyId.value = rec.plan.plan_id
  error.value = ''
  try {
    await authorizePlan(rec, mode, auth.operatorName)
    toast.success('计划状态已更新', `${rec.plan.symbol} → ${mode}`)
    await loadAll(false)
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
    await cancelOrder(orderId)
    toast.success('撤单请求已发送', orderId)
    await loadAll(false)
  } catch (err) {
    error.value = messageOf(err)
  } finally {
    cancelBusyId.value = ''
  }
}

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
    <div v-if="isOffline" class="ap-offline-bar" role="status" aria-live="polite">
      <div class="ap-offline-bar__left">
        <NtBadge tone="warn" dot>后端离线</NtBadge>
        <span class="ap-offline-bar__msg">
          {{ offlineReason || reachability.reason.value || '后端服务不可达，全部未核对指标已安全收敛为 —（没取到 ≠ 0）。' }}
        </span>
      </div>
      <NtButton size="sm" :loading="loading" @click="refreshEverything(true)">重试连接</NtButton>
    </div>

    <!-- 76–84px 单排机构指挥治理条：L0–L3 档位仪表 / 20日SIM准入进度 / 多通道执行灯 -->
    <div class="ap-band">
      <section class="ap-band__cell ap-band__cell--modes" aria-label="自动驾驶档位">
        <div class="ap-band__head">
          <div class="ap-band__title-wrap">
            <h2 class="ap-band__title">L0–L3 自主档位</h2>
            <NtHint :text="AUTONOMY_HINT" />
            <NtBadge v-if="killLocked" tone="danger" dot>急停锁 L0</NtBadge>
            <NtBadge v-else-if="l3Locked" tone="warn">L3 成熟度锁</NtBadge>
            <NtBadge v-else-if="currentLevel === 'L3'" tone="accent">L3 监督生效</NtBadge>
          </div>
          <span class="ap-band__meta nt-tabular t3">
            宏观上限 {{ regime.macroMaxPos != null ? ratioPct(regime.macroMaxPos, 0) : '—' }}
            · 待裁决 {{ regime.autonomy != null ? regime.pendingCount : '—' }}
          </span>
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
            @click="selectMode(m.code)"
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
            <NtHint text="实盘四级爬坡第一门禁：连续 20 个真实交易日模拟盘无对账差错、无合规越界、含完整收盘证明，方可放行实盘总闸与 L2/L3 实盘权限。" />
            <NtBadge :tone="admission.liveEnabled ? 'success' : 'warn'">
              实盘{{ admission.liveEnabled ? '已放行' : '锁定' }}
            </NtBadge>
          </div>
          <button type="button" class="nd-link" @click="emit('open-panel', 'trade')">核验</button>
        </div>

        <div class="admit-inline">
          <span class="admit__big nt-tabular">{{ paperDays ?? '—' }}<small class="admit__unit">/{{ PAPER_DAYS_REQUIRED }}日</small></span>
          <div
            class="nd-bar admit__bar"
            role="img"
            :aria-label="`已达标 ${paperDays ?? '未知'} 日，共需 ${PAPER_DAYS_REQUIRED} 日`"
          >
            <i :style="{ width: `${admissionPct}%` }" />
          </div>
          <span class="nt-tabular admit__pct t2">{{ paperDays != null ? `${admissionPct}%` : '—' }}</span>
        </div>

        <ol v-if="dots.length" class="admit__dots" aria-label="最近交易日准入证据">
          <li v-for="d in dots" :key="d.day">
            <NtTooltip :text="d.hint">
              <span class="admit__dot" :class="`is-${d.status}`" tabindex="0" :aria-label="d.hint" />
            </NtTooltip>
          </li>
        </ol>
        <span v-else class="ap-band__muted nt-tabular">逐日证据：—（{{ isOffline ? '后端离线' : '待同步' }}）</span>
      </section>

      <section class="ap-band__cell ap-band__cell--chan" aria-label="执行通道">
        <div class="ap-band__head">
          <div class="ap-band__title-wrap">
            <h2 class="ap-band__title">执行网关</h2>
            <NtHint text="支持 MiniQMT（xtquant 主通道，含 5s 三方对账与异步回报）与东财量化终端 CSV 文件单（备通道）。所有实盘委托必须经 Go EMS 价格笼子钳位与 R01–R17 风控。" />
            <NtBadge :tone="admission.brokerConnected ? 'success' : 'warn'">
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
              <span class="nt-tabular chan__st">{{ c.status }}</span>
            </li>
          </ul>
          <span v-else class="ap-band__muted">
            {{ isOffline ? '通道灯：—（离线）' : '无活跃柜台（不影响 SIM）' }}
          </span>
          <button type="button" class="nd-link chan-row__link" @click="emit('open-panel', 'risk-chain')">规则</button>
        </div>
      </section>
    </div>

    <!-- 均衡双栏机构 Bento：AutoRiskChain (R01-R17) 与 PortfolioMatrixCard 首屏并排坐落 900px 折线之上 -->
    <div class="ap-bento">
      <!-- 左栏：R01-R17 风控链 -> 情景压力测试 & VaR -> 卖出条件 -> 执行审计 -->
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
          @open-panel="(id) => emit('open-panel', id)"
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
        />

        <AutoExitRules ref="exitRulesRef" :compact-offline="true" />

        <section class="nt-terminal-card" aria-label="委托与执行意图">
          <header class="nt-card-head">
            <div class="nt-card-head__left">
              <h2 class="nt-card-head__title">执行审计</h2>
              <NtHint text="幂等执行审计：同一业务意图（client_order_id + business_key）最多执行一次，支持活动委托一键撤单。" />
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
              <NtBadge v-if="isOffline" tone="warn">离线</NtBadge>
            </div>
            <div class="nt-card-head__actions">
              <NtButton size="sm" variant="quiet" :loading="loading" @click="loadAll(true)">刷新</NtButton>
            </div>
          </header>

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
                      <td class="reason" :title="o.reason || ''">{{ o.reason || '—' }}</td>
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
                      <td><span class="nd-state nt-tabular">{{ it.state }}</span></td>
                      <td class="reason" :title="it.reason || ''">{{ it.reason || '—' }}</td>
                    </tr>
                  </tbody>
                </table>
              </div>
              <p v-if="intents.length > 8" class="more">
                <button type="button" class="nd-link" @click="showAllIntents = !showAllIntents">
                  {{ showAllIntents ? '收起到 8 条' : `展开全部 ${intents.length} 条` }}
                </button>
              </p>
              <p v-else-if="!intents.length" class="card-blank">无执行意图记录。</p>
            </template>
          </div>
        </section>
      </div>

      <!-- 右栏：四层资金矩阵 -> 6 大极端剧本 -> 7 阶段生命周期 -> 条件单 -> 漏选归因 -->
      <div class="ap-col">
        <PortfolioMatrixCard
          ref="matrixRef"
          :book="account.book"
          :compact-offline="true"
          @loaded="onMatrixLoaded"
        />

        <ExtremePlaybooksCard
          ref="playbooksRef"
          :book="account.book"
          :compact-offline="true"
          @posture="onPlaybookPosture"
        />

        <StrategyLifecycleCard ref="lifecycleRef" :compact-offline="true" />

        <section class="nt-terminal-card" aria-label="条件单">
          <header class="nt-card-head">
            <div class="nt-card-head__left">
              <h2 class="nt-card-head__title">条件单</h2>
              <NtHint text="由规则生成的条件单，每张绑定快照版本与失效条件；L2 巡航授权后进入触发区间自动经风控链提交。" />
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
              <NtBadge v-if="isOffline" tone="warn">离线</NtBadge>
            </div>
            <div class="nt-card-head__actions">
              <NtButton size="sm" variant="quiet" :loading="loading" @click="loadAll(true)">刷新</NtButton>
            </div>
          </header>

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
                      <span class="nd-state nt-tabular" :class="planTone(rec)">
                        {{ rec.state }} · {{ rec.mode || 'draft' }}
                      </span>
                    </td>
                    <td class="r">
                      <span class="acts">
                        <NtButton
                          v-if="!auth.isViewer() && rec.mode !== 'sim_auto'"
                          size="sm"
                          :loading="planBusyId === rec.plan.plan_id"
                          @click="toggleAuth(rec, 'sim_auto')"
                        >
                          授权
                        </NtButton>
                        <NtButton
                          v-if="!auth.isViewer() && rec.state !== 'revoked'"
                          size="sm"
                          variant="quiet"
                          :loading="planBusyId === rec.plan.plan_id"
                          @click="toggleAuth(rec, 'revoke')"
                        >
                          撤权
                        </NtButton>
                      </span>
                    </td>
                  </tr>
                </tbody>
              </table>
            </div>
            <p v-else class="card-blank">
              {{ plans.length ? '当前筛选状态下无条件单。' : '没有活跃条件单。在「作战中枢」选中信号后点「转 L2」创建。' }}
            </p>
          </div>
        </section>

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
            <p v-else class="card-blank">当前无漏选归因记录。</p>
          </div>
        </section>
      </div>
    </div>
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

/* 76–84px 单排机构指挥治理条 */
.ap-band {
  display: grid;
  grid-template-columns: minmax(0, 1.9fr) minmax(0, 1.05fr) minmax(0, 1.05fr);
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
  min-height: 20px;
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

.ap-band__meta {
  font-size: var(--nt-fs-micro);
  white-space: nowrap;
  flex-shrink: 0;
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
  transition: background-color var(--nt-dur-1) var(--nt-ease), border-color var(--nt-dur-1) var(--nt-ease), box-shadow var(--nt-dur-1) var(--nt-ease);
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

/* 20日 SIM 准入锁（--nt-warn-soft / --nt-warn） */
.mode.is-l3-locked {
  background: var(--nt-warn-soft);
  border-color: color-mix(in srgb, var(--nt-warn) 44%, var(--nt-border-1));
}

.mode.is-l3-locked .mode__led {
  background: var(--nt-warn);
}

/* KillSwitch 急停锁（--nt-danger-soft / --nt-danger） */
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

/* 20日 SIM 准入行内条 */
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

.admit__pct {
  font-size: var(--nt-fs-micro);
  flex-shrink: 0;
}

.admit__dots {
  display: flex;
  flex-wrap: nowrap;
  overflow: hidden;
  gap: 3px;
  margin: 0;
  padding: 0;
  list-style: none;
}

.admit__dot {
  display: block;
  width: 8px;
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

.chan-row__link {
  flex-shrink: 0;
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

.sample:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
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
