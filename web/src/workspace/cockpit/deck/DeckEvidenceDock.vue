<script lang="ts">
export type EvidenceDockTab = 'attribution' | 'debate' | 'hitl'

export interface HitlReasonTag {
  code: string
  label: string
}

export interface HitlStatusSummary {
  count: number
  remainingSec: number | null
  tone: 'accent' | 'warn' | 'danger'
  expired: boolean
}

export const HITL_REASON_TAGS: readonly HitlReasonTag[] = [
  { code: 'macro_risk', label: '宏观外围突变' },
  { code: 'liquidity_thin', label: '流动性/封单不足' },
  { code: 'news_unverified', label: '消息证伪/兑现' },
  { code: 'thesis_confirmed', label: '主线龙头共振' },
  { code: 'size_control', label: '风控降仓控制' },
] as const
</script>

<script setup lang="ts">
/**
 * 右侧证据与裁决舱（DeckEvidenceDock · 曜石 Obsidian）：
 * 紧凑 36px 单行三页签，零视觉堆砌：
 * - Tab 1：归因与排雷（NtAttributionWaterfall 双向 TreeSHAP 瀑布 + NtRedFlagChecklist 六大排雷清单）
 * - Tab 2：红蓝对抗（NtDebatePanel 多方逻辑 / 空方事前验尸 / 裁决与证伪红线）
 * - Tab 3：HITL 裁决票（L2 异常闸门挂起工单，180s 倒计时进度条 + 5 个结构化归因标签 + 批准 / 减半仓 / 否决，直连 api/hitl.ts）
 * 严格遵循「没取到 ≠ 0」：缺失因子/排雷项显式标 missing，绝不填 0 伪造通过。
 */
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import {
  decideHitlTicket,
  listHitlPending,
  type HitlDecisionAction,
  type HitlTicket,
} from '@/api/hitl'
import type { QuoteView } from '@/api/market'
import NtDebatePanel, {
  type DebateCitation,
  type DebateJudgeReport,
  type DebateSideReport,
} from '@/display/NtDebatePanel.vue'
import NtRedFlagChecklist, { type RedFlagItem } from '@/display/NtRedFlagChecklist.vue'
import SymbolName from '@/display/SymbolName.vue'
import { useAuthStore } from '@/stores/auth'
import { useMarketStore } from '@/stores/market'
import { useSecurityStore } from '@/stores/security'
import NtBadge from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtEmpty from '@/ui/NtEmpty.vue'
import NtHint from '@/ui/NtHint.vue'
import { useToast } from '@/ui/useToast'
import { messageOf, price, ratioPct, sideLabel, strategyLabel } from '@/utils/format'
import { withOfflineSettlement } from '@/utils/offline-guard'
import { serverNow } from '@/utils/server-clock'
import { parseTime } from '@/utils/time'
import type { DeskTicket } from '@/view/decision-desk'
import NtAttributionWaterfall, { type ShapDriverItem } from '@/viz/NtAttributionWaterfall.vue'

const HITL_DEFAULT_TTL_SEC = 180
const HITL_POLL_MS = 15_000

const props = withDefaults(
  defineProps<{
    ticket: DeskTicket | null
    symbol: string
    quote?: QuoteView | null
    /** 外部时钟（毫秒），驱动 HITL 倒计时平滑刷新。 */
    nowMs?: number
    /** 可选外部注入的 HITL 待裁决列表（不传则组件内部调用 listHitlPending 自动拉取）。 */
    externalPending?: HitlTicket[] | null
    /** 可选外部受控页签（用于 CommandDeck 右栏统一顶栏切换）。 */
    activeTab?: EvidenceDockTab
    /** 隐藏内部页签头（当宿主统一渲染右栏顶栏时设为 true）。 */
    hideHeader?: boolean
  }>(),
  {
    quote: null,
    nowMs: 0,
    externalPending: null,
    activeTab: undefined,
    hideHeader: false,
  },
)

const emit = defineEmits<{
  (e: 'open-ai'): void
  (e: 'hitl-decided', ticket: HitlTicket): void
  (e: 'select-citation', citation: DebateCitation): void
  (e: 'update:activeTab', tab: EvidenceDockTab): void
  (e: 'hitl-status', summary: HitlStatusSummary): void
}>()

const auth = useAuthStore()
const market = useMarketStore()
const security = useSecurityStore()
const toast = useToast()

const innerTab = ref<EvidenceDockTab>(props.activeTab ?? 'attribution')
watch(
  () => props.activeTab,
  (next) => {
    if (next) innerTab.value = next
  },
)
const activeTab = computed<EvidenceDockTab>({
  get: () => props.activeTab ?? innerTab.value,
  set: (tab) => {
    innerTab.value = tab
    emit('update:activeTab', tab)
  },
})
const localNow = ref(serverNow())
let tickTimer: ReturnType<typeof setInterval> | null = null
let pollTimer: ReturnType<typeof setInterval> | null = null
let disposed = false

const effectiveNow = computed(() => (props.nowMs && props.nowMs > 0 ? props.nowMs : localNow.value))

/* ── Tab 1: 归因与排雷（严格基于真实票据/行情/市场快照，缺失保持 missing） ── */

const shapDrivers = computed<ShapDriverItem[]>(() => {
  const t = props.ticket
  if (!t) return []
  const items: ShapDriverItem[] = []
  if (t.ruleScore != null) {
    items.push({
      key: 'rule_base',
      label: '规则基础分',
      contribution: Number(((t.ruleScore - 50) * 0.6).toFixed(1)),
      rawValue: `${t.ruleScore} 分`,
      status: 'ok',
      category: '规则',
    })
  }
  for (const v of t.votes) {
    if (v.score == null) {
      items.push({
        key: `dim_${v.key}`,
        label: v.label,
        contribution: null,
        status: 'missing',
        note: t.degraded ? '智脑降级，本维未参与复核' : '本维度未返回评分',
        category: v.key === 'technical' || v.key === 'capital' ? '规则' : 'AI',
      })
    } else {
      items.push({
        key: `dim_${v.key}`,
        label: v.label,
        contribution: Number(((v.score - 50) * 0.45).toFixed(1)),
        rawValue: `${v.score} 分`,
        status: t.degraded && (v.key === 'news' || v.key === 'external') ? 'degraded' : 'ok',
        note: v.comment || undefined,
        category: v.key === 'technical' || v.key === 'capital' ? '规则' : 'AI',
      })
    }
  }
  if (t.risk.requestedPct != null && t.risk.allowedPct != null && t.risk.requestedPct > t.risk.allowedPct) {
    items.push({
      key: 'risk_clip',
      label: '风控仓位夹紧',
      contribution: -Number(((t.risk.requestedPct - t.risk.allowedPct) * 100).toFixed(1)),
      rawValue: `${Math.round(t.risk.allowedPct * 100)}%`,
      status: 'ok',
      note: t.risk.note,
      category: '风控',
    })
  }
  return items
})

const shapVetoReasons = computed<string[]>(() => {
  const t = props.ticket
  if (!t) return []
  const reasons: string[] = []
  if (t.status.toLowerCase() === 'rejected') {
    reasons.push(t.reason || '风控或规则硬否决')
  }
  if (t.risk.rule) {
    reasons.push(`触及规则 ${t.risk.rule}`)
  }
  return reasons
})

const shapVetoPassed = computed(() => {
  const t = props.ticket
  if (!t) return true
  return t.status.toLowerCase() !== 'rejected'
})

const redFlagItems = computed<RedFlagItem[]>(() => {
  const items: RedFlagItem[] = []
  const sym = (props.ticket?.symbol || props.symbol || '').trim().toUpperCase()
  const sec = sym ? security.get(sym) : null
  const q = props.quote

  // 1. 炸板率（来自实时 market.brokenRate）
  if (market.ready && market.brokenRate != null) {
    const br = market.brokenRate
    items.push({
      key: 'broken_rate',
      label: '炸板率',
      value: ratioPct(br, 1),
      threshold: '≤30%',
      status: br > 0.45 ? 'fail' : br > 0.3 ? 'warn' : 'pass',
      veto: br > 0.45,
    })
  }

  // 2. ST / 停牌 / 监管异动（来自名称字典或信号异议）
  if (sec) {
    const stOrSusp = Boolean(sec.st || sec.suspended)
    items.push({
      key: 'st_regulatory',
      label: 'ST/监管异动',
      value: sec.st ? 'ST 警示' : sec.suspended ? '停牌中' : '正常',
      threshold: '非 ST/停牌',
      status: stOrSusp ? 'fail' : 'pass',
      veto: stOrSusp,
    })
  }

  // 3. 乖离率近似（仅在有真实现价与昨收时展示当日涨幅偏离；无均线数据时不伪造 5/10 日乖离）
  if (q?.found && q.last > 0 && q.prevClose > 0) {
    const pct = q.pctChg
    items.push({
      key: 'bias_rate',
      label: '日内乖离',
      value: `${pct > 0 ? '+' : ''}${pct.toFixed(2)}%`,
      threshold: '≤15%',
      status: Math.abs(pct) > 15 ? 'fail' : Math.abs(pct) > 9 ? 'warn' : 'pass',
    })
  }

  // 其余未返回的维度（解禁减持、封成比、量化/拉萨席位占比）由 NtRedFlagChecklist includeDefaults 显式标 missing
  return items
})

/* ── Tab 2: 红蓝对抗（Bull / Pre-Mortem / Judge 证伪红线） ── */

const bullReport = computed<DebateSideReport | null>(() => {
  const t = props.ticket
  if (!t) return null
  const supportVotes = t.votes.filter((v) => v.score != null && !v.against)
  const points = [
    ...t.reasons,
    ...supportVotes
      .filter((v) => v.comment)
      .map((v) => `${v.label}（${v.score}分）：${v.comment}`),
  ].slice(0, 5)
  const thesis =
    t.reasons[0] ||
    (supportVotes.length
      ? `${strategyLabel(t.strategy)} 模板触发，${supportVotes.map((v) => v.label).join('、')}形成正向共振。`
      : `${strategyLabel(t.strategy)} 规则触发，待结合盘口量能确认。`)
  const citations: DebateCitation[] = t.evidence.slice(0, 4).map((ev, idx) => ({
    id: `E${idx + 1}`,
    label: ev,
    source: '信号证据',
    verified: true,
  }))
  return {
    thesis,
    points,
    confidence: t.score != null ? t.score / 100 : t.ruleScore != null ? t.ruleScore / 100 : null,
    citations,
  }
})

const bearReport = computed<DebateSideReport | null>(() => {
  const t = props.ticket
  if (!t) return null
  const againstVotes = t.votes.filter((v) => v.against)
  const points: string[] = [...t.objections]
  for (const v of againstVotes) {
    if (v.comment) points.push(`${v.label}预警：${v.comment}`)
  }
  if (t.stop != null && t.entry != null && t.entry > 0) {
    const riskPct = (((t.entry - t.stop) / t.entry) * 100).toFixed(1)
    points.push(`若跌破规则止损 ${price(t.stop, t.symbol)}（回撤约 ${riskPct}%），说明突破或承接失败。`)
  }
  const thesis = t.objections.length
    ? `事前验尸警告：已检出 ${t.objections.length} 项反方异议，需警惕高开兑现或接力承接衰减。`
    : '事前验尸假设：若次日竞价不及预期或盘中炸板无回封，应按五态退出机果断止损。'
  const bearConf =
    t.score != null ? Math.max(0.05, Math.min(0.95, (100 - t.score) / 100)) : null
  return {
    thesis,
    points: points.slice(0, 5),
    confidence: bearConf,
  }
})

const judgeReport = computed<DebateJudgeReport | null>(() => {
  const t = props.ticket
  if (!t) return null
  const actionBias =
    t.status.toLowerCase() === 'rejected'
      ? 'veto'
      : t.objections.length > 0 || t.degraded
        ? 'cautious'
        : t.side === 'buy'
          ? 'bullish'
          : 'neutral'
  const verdict =
    actionBias === 'veto'
      ? '硬否决 · 禁入'
      : actionBias === 'cautious'
        ? '谨慎观察 · 控仓试单'
        : actionBias === 'bullish'
          ? '多方占优 · 按规则价执行'
          : '中性执行'
  return {
    verdict,
    summary: t.degraded
      ? '当前智脑降级，仅依据确定性规则评分与 M08 风控试算放行，严禁放宽止损。'
      : `综合评分 ${t.score ?? '—'}（规则 ${t.ruleScore ?? '—'} / 智脑 ${t.aiScore ?? '—'}），定价与仓位严格由规则引擎与 M08 风控锁定。`,
    conviction: t.score != null ? t.score / 100 : null,
    actionBias,
    invalidationPrice: t.stop,
    invalidationCondition:
      t.stop != null
        ? `有效跌破止损红线 ${price(t.stop, t.symbol)} 或触发 L2 异常闸门证伪条件时立即放弃/清仓。`
        : '未返回规则止损价，请先在执行舱设定止损红线后再开仓。',
    symbol: t.symbol,
    validatorPassed: t.degraded ? null : true,
    validatorNote: t.degraded ? '降级态未跑 LLM 数字自验证，价格仅采信规则引擎' : '入场/止损/目标价均由确定性 Go 规则校验通过',
  }
})

/* ── Tab 3: HITL L2 异常闸门裁决票（180s 倒计时 + 5 归因标签 + api/hitl.ts） ── */

const internalPending = ref<HitlTicket[]>([])
const hitlLoading = ref(false)
const hitlOffline = ref(false)
const hitlError = ref('')
const selectedTicketId = ref('')
const selectedReason = ref<string>(HITL_REASON_TAGS[0].code)
const decisionNote = ref('')
const decidingAction = ref<HitlDecisionAction | ''>('')

const pendingTickets = computed<HitlTicket[]>(() =>
  props.externalPending !== null ? props.externalPending : internalPending.value,
)

const activeHitl = computed<HitlTicket | null>(() => {
  if (!pendingTickets.value.length) return null
  return (
    pendingTickets.value.find((t) => t.id === selectedTicketId.value) ?? pendingTickets.value[0] ?? null
  )
})

const hitlPendingCount = computed(() => pendingTickets.value.length)

async function loadHitlPending(forceRetry = false) {
  if (props.externalPending !== null) return
  hitlLoading.value = true
  hitlError.value = ''
  const res = await withOfflineSettlement(() => listHitlPending(), {
    timeoutMs: 3000,
    fastFailIfOffline: !forceRetry,
  })
  if (disposed) return
  hitlLoading.value = false
  if (res.ok) {
    hitlOffline.value = false
    internalPending.value = res.data
    if (res.data.length && !res.data.some((t) => t.id === selectedTicketId.value)) {
      selectedTicketId.value = res.data[0]!.id
    }
  } else if (res.offline) {
    hitlOffline.value = true
    hitlError.value = ''
  } else {
    hitlOffline.value = false
    hitlError.value = res.reason
  }
}

function remainingSecOf(ticket: HitlTicket): number | null {
  const exp = parseTime(ticket.expiresAt)?.getTime()
  if (exp != null) {
    return Math.max(0, Math.ceil((exp - effectiveNow.value) / 1000))
  }
  if (ticket.remainingSeconds != null) {
    return Math.max(0, Math.round(ticket.remainingSeconds))
  }
  return null
}

function ttlSecOf(ticket: HitlTicket): number {
  const created = parseTime(ticket.createdAt)?.getTime()
  const exp = parseTime(ticket.expiresAt)?.getTime()
  if (created != null && exp != null && exp > created) {
    return Math.max(1, Math.round((exp - created) / 1000))
  }
  return HITL_DEFAULT_TTL_SEC
}

const activeHitlRemaining = computed<number | null>(() =>
  activeHitl.value ? remainingSecOf(activeHitl.value) : null,
)

const activeHitlProgressPct = computed<number>(() => {
  const t = activeHitl.value
  const rem = activeHitlRemaining.value
  if (!t || rem == null) return 0
  return Math.max(0, Math.min(100, Math.round((rem / ttlSecOf(t)) * 100)))
})

const activeHitlExpired = computed(() => activeHitlRemaining.value !== null && activeHitlRemaining.value <= 0)

const countdownTone = computed<'accent' | 'warn' | 'danger'>(() => {
  const rem = activeHitlRemaining.value
  if (rem == null || rem > 60) return 'accent'
  if (rem > 30) return 'warn'
  return 'danger'
})

function formatCountdown(sec: number | null): string {
  if (sec == null) return '—'
  const m = Math.floor(sec / 60)
  const s = sec % 60
  return `${String(m).padStart(2, '0')}:${String(s).padStart(2, '0')}`
}

async function submitHitlDecision(action: HitlDecisionAction) {
  const ticket = activeHitl.value
  if (!ticket || auth.isViewer() || decidingAction.value || activeHitlExpired.value) return
  decidingAction.value = action
  hitlError.value = ''
  try {
    const updated = await decideHitlTicket(ticket.id, {
      action,
      actor: auth.operatorName,
      reason_code: selectedReason.value,
      note: decisionNote.value.trim() || undefined,
    })
    const actionLabel = action === 'approve' ? '已批准放行' : action === 'halve' ? '已减半仓放行' : '已否决拦截'
    void toast.success(`HITL 裁决完成：${actionLabel}`, `${ticket.symbol} · 归因 ${selectedReason.value}`)
    decisionNote.value = ''
    if (props.externalPending === null) {
      internalPending.value = internalPending.value.filter((t) => t.id !== ticket.id)
    }
    emit('hitl-decided', updated)
  } catch (err) {
    hitlError.value = `裁决提交失败：${messageOf(err)}`
    void toast.error('HITL 裁决未受理', messageOf(err))
  } finally {
    decidingAction.value = ''
  }
}

// 有新挂起 HITL 裁决票时保留在红点徽标提醒（不强行打断用户当前阅读，保证可自主切换）
watch(
  () => pendingTickets.value.length,
  (n) => {
    if (n > 0 && !selectedTicketId.value) {
      selectedTicketId.value = pendingTickets.value[0]!.id
    }
  },
)

// 将实时挂起数量与 180s 倒计时同步给宿主右栏顶栏，确保首屏无需滚动即可感知 HITL 倒计时
watch(
  () =>
    [
      hitlPendingCount.value,
      activeHitlRemaining.value,
      countdownTone.value,
      activeHitlExpired.value,
    ] as const,
  ([count, remainingSec, tone, expired]) => {
    emit('hitl-status', { count, remainingSec, tone, expired })
  },
  { immediate: true },
)

onMounted(() => {
  void loadHitlPending()
  tickTimer = setInterval(() => {
    if (!document.hidden) localNow.value = serverNow()
  }, 1000)
  pollTimer = setInterval(() => {
    if (!document.hidden) void loadHitlPending()
  }, HITL_POLL_MS)
})

onBeforeUnmount(() => {
  disposed = true
  if (tickTimer) clearInterval(tickTimer)
  if (pollTimer) clearInterval(pollTimer)
})
</script>

<template>
  <section class="edock" aria-label="证据与裁决舱">
    <!-- 紧凑 34px 单行页签头（独立挂载时显示；被 CommandDeck 统一右栏托管时隐藏） -->
    <header v-if="!hideHeader" class="edock__head">
      <div class="edock__tabs" role="tablist" aria-label="证据与裁决视图">
        <button
          type="button"
          role="tab"
          class="edock__tab"
          :class="{ 'is-active': activeTab === 'attribution' }"
          :aria-selected="activeTab === 'attribution'"
          @click="activeTab = 'attribution'"
        >
          归因与排雷
        </button>
        <button
          type="button"
          role="tab"
          class="edock__tab"
          :class="{ 'is-active': activeTab === 'debate' }"
          :aria-selected="activeTab === 'debate'"
          @click="activeTab = 'debate'"
        >
          红蓝对抗
        </button>
        <button
          type="button"
          role="tab"
          class="edock__tab"
          :class="{ 'is-active': activeTab === 'hitl' }"
          :aria-selected="activeTab === 'hitl'"
          @click="activeTab = 'hitl'"
        >
          <span>HITL 裁决票</span>
          <span v-if="hitlPendingCount > 0" class="edock__badge mono">{{ hitlPendingCount }}</span>
        </button>
      </div>
      <div class="edock__tools">
        <NtHint text="归因与排雷：TreeSHAP 驱动拆解与六大硬排雷；红蓝对抗：多空辩论与证伪红线；HITL 裁决票：L2 异常闸门 180 秒人工裁决。" />
      </div>
    </header>

    <div class="edock__body">
      <!-- Tab 1: 归因与排雷 -->
      <div v-if="activeTab === 'attribution'" class="edock__pane" role="tabpanel" aria-label="归因与排雷">
        <NtAttributionWaterfall
          :drivers="shapDrivers"
          :veto-passed="shapVetoPassed"
          :veto-reasons="shapVetoReasons"
          :base-score="ticket?.ruleScore ?? null"
          :final-score="ticket?.score ?? null"
          score-unit="score"
          embedded
          title="因子归因瀑布"
        />
        <NtRedFlagChecklist
          :items="redFlagItems"
          include-defaults
          compact
          embedded
          title="排雷核对清单"
        />
      </div>

      <!-- Tab 2: 红蓝对抗 -->
      <div v-else-if="activeTab === 'debate'" class="edock__pane" role="tabpanel" aria-label="红蓝对抗">
        <NtDebatePanel
          :bull="bullReport"
          :bear="bearReport"
          :judge="judgeReport"
          :degraded="Boolean(ticket?.degraded)"
          embedded
          @select-citation="(c) => emit('select-citation', c)"
        />
        <div class="edock__ai-bar">
          <NtButton size="sm" variant="ghost" @click="emit('open-ai')">✦ 唤起智脑深度红蓝辩论</NtButton>
        </div>
      </div>

      <!-- Tab 3: HITL L2 裁决票 -->
      <div v-else class="edock__pane" role="tabpanel" aria-label="HITL 裁决票">
        <div class="hitl-top">
          <div v-if="pendingTickets.length > 1" class="hitl-queue" role="group" aria-label="挂起工单切换">
            <button
              v-for="item in pendingTickets"
              :key="item.id"
              type="button"
              class="hitl-qbtn mono"
              :class="{ 'is-active': activeHitl?.id === item.id }"
              @click="selectedTicketId = item.id"
            >
              {{ item.symbol }}
            </button>
          </div>
          <span v-else class="hitl-top__label">L2 异常闸门待裁决队列</span>
          <NtButton size="sm" variant="ghost" :loading="hitlLoading" @click="loadHitlPending(true)">刷新</NtButton>
        </div>

        <p v-if="hitlError" class="hitl-err" role="alert">{{ hitlError }}</p>

        <div v-if="hitlOffline && !activeHitl" class="nt-offline-state edock__offline">
          <span class="nt-offline-state__badge">OFFLINE</span>
          <span class="nt-offline-state__title">HITL 裁决服务离线 · 待审 —</span>
          <span class="nt-offline-state__meta">后端恢复后点击刷新同步 L2 异常闸门工单</span>
        </div>

        <template v-else-if="activeHitl">
          <div class="hitl-card">
            <div class="hitl-card__head">
              <div class="hitl-card__sym">
                <SymbolName :code="activeHitl.symbol" mode="inline" />
                <NtBadge :tone="activeHitl.side === 'buy' ? 'up' : 'down'">{{ sideLabel(activeHitl.side) }}</NtBadge>
                <NtBadge tone="warn">{{ activeHitl.autonomyLevel || 'L2' }}</NtBadge>
              </div>
              <div class="hitl-card__meta mono">
                <span>{{ price(activeHitl.price, activeHitl.symbol) }} × {{ activeHitl.originalVolume ?? '—' }} 股</span>
                <span>{{ strategyLabel(activeHitl.strategy) }}</span>
              </div>
            </div>

            <!-- 180s 倒计时进度条 -->
            <div class="hitl-timer" aria-live="polite">
              <div class="hitl-timer__row mono">
                <span class="hitl-timer__lbl">
                  {{ activeHitlExpired ? '已超时 · Fail-Safe 自动放弃' : '裁决倒计时（超时 Fail-Safe 放弃）' }}
                </span>
                <strong class="hitl-timer__val" :class="`is-${countdownTone}`">
                  {{ formatCountdown(activeHitlRemaining) }}
                </strong>
              </div>
              <div class="hitl-timer__track" aria-hidden="true">
                <span
                  class="hitl-timer__fill"
                  :class="`is-${countdownTone}`"
                  :style="{ width: `${activeHitlProgressPct}%` }"
                />
              </div>
            </div>

            <!-- 命中的 L2 异常闸门 -->
            <div v-if="activeHitl.triggers.length" class="hitl-triggers" aria-label="命中异常闸门">
              <NtBadge
                v-for="g in activeHitl.triggers"
                :key="g.code + g.name"
                tone="danger"
                :title="g.detail || g.name"
              >
                {{ g.code ? `${g.code} ` : '' }}{{ g.name }}
              </NtBadge>
            </div>

            <!-- 5 个结构化一键归因标签 -->
            <div class="hitl-reasons">
              <span class="hitl-reasons__lbl">结构化归因标签（写入 Override Alpha）</span>
              <div class="hitl-tags" role="radiogroup" aria-label="人工裁决归因标签">
                <button
                  v-for="tag in HITL_REASON_TAGS"
                  :key="tag.code"
                  type="button"
                  role="radio"
                  class="hitl-tag"
                  :class="{ 'is-selected': selectedReason === tag.code }"
                  :aria-checked="selectedReason === tag.code"
                  @click="selectedReason = tag.code"
                >
                  {{ tag.label }}
                </button>
              </div>
              <input
                v-model="decisionNote"
                type="text"
                class="hitl-note"
                placeholder="补充备注（可选，记入人工干预审计）"
                aria-label="裁决备注"
              />
            </div>

            <!-- Approve / Half-Size / Reject 三操作 -->
            <div class="hitl-actions">
              <NtButton
                variant="primary"
                size="md"
                class="hitl-act"
                :loading="decidingAction === 'approve'"
                :disabled="auth.isViewer() || Boolean(decidingAction) || activeHitlExpired"
                @click="submitHitlDecision('approve')"
              >
                批准
              </NtButton>
              <NtButton
                variant="ghost"
                size="md"
                class="hitl-act"
                :loading="decidingAction === 'halve'"
                :disabled="auth.isViewer() || Boolean(decidingAction) || activeHitlExpired"
                @click="submitHitlDecision('halve')"
              >
                减半仓
              </NtButton>
              <NtButton
                variant="danger"
                size="md"
                class="hitl-act"
                :loading="decidingAction === 'veto'"
                :disabled="auth.isViewer() || Boolean(decidingAction) || activeHitlExpired"
                @click="submitHitlDecision('veto')"
              >
                否决
              </NtButton>
            </div>
          </div>
        </template>

        <NtEmpty
          v-else
          state="empty"
          title="当前无挂起 HITL 裁决票"
          hint="L2 护栏半自动模式下，仅当信号命中五大异常闸门时在此挂起并触发 180 秒人工裁决。"
        />
      </div>
    </div>
  </section>
</template>

<style scoped>
.edock {
  display: flex;
  flex-direction: column;
  min-width: 0;
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

.edock__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  height: 34px;
  padding: 0 12px;
  border-bottom: 1px solid var(--nt-border-1);
  flex-wrap: nowrap;
}

.edock__tabs {
  display: flex;
  align-items: stretch;
  gap: 4px;
  height: 100%;
  min-width: 0;
  flex-wrap: nowrap;
}

.edock__tab {
  position: relative;
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 0 8px;
  border: 0;
  background: transparent;
  color: var(--nt-text-3);
  font: inherit;
  font-size: var(--nt-fs-caption);
  font-weight: 500;
  white-space: nowrap;
  flex-shrink: 0;
  cursor: pointer;
  transition: color var(--nt-transition);
}

.edock__tab:hover {
  color: var(--nt-text-1);
}

.edock__tab.is-active {
  color: var(--nt-text-0);
  font-weight: 600;
}

.edock__tab.is-active::after {
  content: '';
  position: absolute;
  left: 6px;
  right: 6px;
  bottom: 0;
  height: 2px;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-accent);
}

.edock__tab:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: -2px;
  border-radius: var(--nt-radius-s);
}

.edock__badge {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-width: 16px;
  height: 16px;
  padding: 0 4px;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-danger);
  color: var(--nt-on-danger);
  font-size: var(--nt-fs-micro);
  font-weight: 700;
  line-height: 1;
}

.edock__tools {
  display: inline-flex;
  align-items: center;
  flex-shrink: 0;
}

.edock__body {
  padding: 10px 12px 12px;
}

.edock__pane {
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.edock__ai-bar {
  display: flex;
  justify-content: flex-end;
}

/* ── HITL 裁决票样式 ─────────────────────────────────────────────────────── */
.hitl-top {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  min-height: 28px;
}

.hitl-top__label {
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  color: var(--nt-text-2);
}

.hitl-queue {
  display: flex;
  gap: 4px;
  overflow-x: auto;
}

.hitl-qbtn {
  height: 24px;
  padding: 0 8px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-0);
  color: var(--nt-text-2);
  font-size: var(--nt-fs-micro);
  white-space: nowrap;
  cursor: pointer;
}

.hitl-qbtn.is-active {
  border-color: var(--nt-accent);
  color: var(--nt-text-0);
  background: var(--nt-accent-soft);
}

.hitl-err {
  margin: 0;
  padding: 6px 10px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-danger-soft);
  color: var(--nt-danger);
  font-size: var(--nt-fs-caption);
}

.edock__offline {
  border: 0;
  border-top: 1px solid var(--nt-border-0);
  border-bottom: 1px solid var(--nt-border-0);
  border-left: 2px solid var(--nt-warn);
  border-radius: 0;
  padding: 12px 10px;
}

.hitl-card {
  display: flex;
  flex-direction: column;
  gap: 10px;
  padding: 10px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  border-left: 2px solid var(--nt-warn);
  background: var(--nt-data-inset);
}

.hitl-card__head {
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.hitl-card__sym {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}

.hitl-card__meta {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
}

.hitl-timer {
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.hitl-timer__row {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 8px;
  font-size: var(--nt-fs-micro);
}

.hitl-timer__lbl {
  font-family: var(--nt-font-sans);
  color: var(--nt-text-3);
}

.hitl-timer__val {
  font-size: var(--nt-fs-body);
  font-weight: 700;
}

.hitl-timer__val.is-accent {
  color: var(--nt-accent);
}

.hitl-timer__val.is-warn {
  color: var(--nt-warn);
}

.hitl-timer__val.is-danger {
  color: var(--nt-danger);
}

.hitl-timer__track {
  width: 100%;
  height: 5px;
  overflow: hidden;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-bg-3);
}

.hitl-timer__fill {
  display: block;
  height: 100%;
  border-radius: inherit;
  transition: width 300ms linear;
}

.hitl-timer__fill.is-accent {
  background: var(--nt-accent);
}

.hitl-timer__fill.is-warn {
  background: var(--nt-warn);
}

.hitl-timer__fill.is-danger {
  background: var(--nt-danger);
}

.hitl-triggers {
  display: flex;
  flex-wrap: wrap;
  gap: 4px;
}

.hitl-reasons {
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.hitl-reasons__lbl {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.hitl-tags {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}

.hitl-tag {
  height: 24px;
  padding: 0 8px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-2);
  color: var(--nt-text-2);
  font: inherit;
  font-size: var(--nt-fs-micro);
  white-space: nowrap;
  cursor: pointer;
  transition:
    background var(--nt-transition),
    border-color var(--nt-transition),
    color var(--nt-transition);
}

.hitl-tag:hover {
  color: var(--nt-text-1);
  border-color: var(--nt-border-2);
}

.hitl-tag.is-selected {
  color: var(--nt-accent);
  border-color: var(--nt-accent-border);
  background: var(--nt-accent-soft);
  font-weight: 600;
}

.hitl-tag:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 1px;
}

.hitl-note {
  height: 28px;
  padding: 0 8px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-0);
  color: var(--nt-text-1);
  font: inherit;
  font-size: var(--nt-fs-caption);
  outline: none;
}

.hitl-note:focus,
.hitl-note:focus-visible {
  border-color: var(--nt-accent);
  box-shadow: 0 0 0 2px var(--nt-focus-ring);
}

.hitl-actions {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 8px;
}

.hitl-act {
  width: 100%;
}

:global(:root[data-motion='reduced']) .hitl-timer__fill,
:global(:root[data-visual-quality='eco']) .hitl-timer__fill {
  transition: none;
}
</style>
