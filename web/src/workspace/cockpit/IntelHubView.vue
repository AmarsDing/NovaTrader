<script setup lang="ts">
/**
 * ② 情报与追踪 · 机构级 3-Zone 事件驱动与席位生态情报终端（曜石 Obsidian）：
 * - 紧凑三栏 Bento 网格（minmax(300px, 1.05fr) minmax(380px, 1.35fr) minmax(300px, 1fr)，gap: 10px）：
 *   · 左栏：叙事线程冲击雷达（I(t) 排序、GPRA/GPRT、贝叶斯后验概率条、泄密预警、衰减微折线、一键校准）
 *         + 政策语义 Diff 引擎（左右对照新增 --nt-up / 删去 --nt-down 措辞 + Path Factor 鹰鸽Δ）；
 *   · 中栏：1–3 跳交互因果传导图谱（NtCausalGraph，1跳/2跳/3跳筛选 + 右键边人工覆写）
 *         + 龙虎榜四维席位生态画像表（机构专用/顶级游资/高频量化/拉萨天团，/api/market/lhb/seats）；
 *   · 右栏：历史事件 Event Study CAR 分布（NtCarBoxplot，N<3 小样本守卫）
 *         + 持仓事件冲击透视（HoldingShockCard）；
 * - 全面接入 offline-guard.ts：admin 离线时所有卡片瞬时收敛为结构化「暂无数据 · 离线」空态，
 *   指标严格显示 `—`（绝不伪造 0），零无限骨架屏；
 * - 切页「价格追踪与晨报」完整保留事件与价格 K 线锚点、和我有关、涨停题材、情报聚类、智脑晨报、热词、日历与席位追踪。
 */
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { getBriefing, runBriefing, type Briefing } from '@/api/brain'
import {
  analyzeEventImpact,
  calibrateEventImpact,
  getEventImpact,
  type EventIdType,
  getHoldingShock,
  listNarratives,
  listPolicyDiffs,
  overrideCausalEdge,
  queryCausalGraph,
  runPolicyDiff,
  seedCausalGraph,
  type CausalEdge,
  type CausalGraphResponse,
  type CausalNode,
  type EdgeOverrideRequest,
  type EventImpactProfile,
  type HoldingShockDriver,
  type HoldingShockItem,
  type HoldingShockReport,
  type NarrativeThread,
  type PolicyDiffRecord,
  type PolicyDiffRequest,
  type PropagationHit,
} from '@/api/causal'
import {
  CALENDAR_KIND_LABEL,
  getEventStudy,
  hotWords,
  lagMinutes,
  listCalendar,
  SOURCE_TIER_LABEL,
  timeline,
  type EventStudyStats as ParametricEventStudyStats,
  type HorizonCarStats as ParametricHorizonCarStats,
  type HotWord,
  type IntelItem,
} from '@/api/intel'
import { getBars, getRegRisk, getSeatStats, type Bar, type RegRisk, type SeatStatsReply } from '@/api/market'
import { listLhbSeatProfiles, type LhbSeatProfile, type LhbSeatTag } from '@/api/regime'
import SymbolName from '@/display/SymbolName.vue'
import { getImpactCalibration, getImpactToday, type CalibrationReport, type ImpactToday } from '@/api/impact'
import IntelCalendar from '@/workspace/cockpit/IntelCalendar.vue'
import IntelLimitThemes from '@/workspace/cockpit/IntelLimitThemes.vue'
import IntelMine from '@/workspace/cockpit/IntelMine.vue'
import IntelSeats from '@/workspace/cockpit/IntelSeats.vue'
import EventImpactDrawer from '@/workspace/cockpit/intel/EventImpactDrawer.vue'
import HoldingShockCard, { type HoldingMinefieldEntry } from '@/workspace/cockpit/intel/HoldingShockCard.vue'
import ImpactScorecard from '@/workspace/cockpit/intel/ImpactScorecard.vue'
import ImpactTargetsCard from '@/workspace/cockpit/intel/ImpactTargetsCard.vue'
import LhbSeatEcologyCard from '@/workspace/cockpit/intel/LhbSeatEcologyCard.vue'
import MarketImpactBar from '@/workspace/cockpit/intel/MarketImpactBar.vue'
import NarrativeRadarPanel from '@/workspace/cockpit/intel/NarrativeRadarPanel.vue'
import PolicySemanticDiffCard from '@/workspace/cockpit/intel/PolicySemanticDiffCard.vue'
import {
  detectEcologyTrapAlerts,
  formatSeatPremium,
  formatSeatWinRate,
  mergeLhbSeatsWithStats,
  seatDimensionOf,
  type UnifiedLhbSeatRow,
} from '@/workspace/cockpit/intel/lhb-seat-ecology'
import {
  buildRadarItems,
  CALIBRATION_PRESETS,
  resolvePrimaryPropagationSymbol,
  sortAndPartitionRadar,
  type CalibrationPresetKey,
  type NarrativeRadarItem,
  type RadarSortMode,
} from '@/workspace/cockpit/intel/narrative-metrics'
import { classifyPolicyDelta, derivePolicyDocTitle, extractPolicyLinkHints } from '@/workspace/cockpit/intel/policy-diff-metrics'
import { useAccountStore } from '@/stores/account'
import { useAiRequestStore } from '@/stores/ai-request'
import { useAuthStore } from '@/stores/auth'
import { useF10Store } from '@/stores/f10'
import { useSymbolStore } from '@/stores/symbol'
import { getShellBridge } from '@/ui/shell-bridge'
import NtAiLabel from '@/ui/NtAiLabel.vue'
import NtBadge from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtErrorGuide from '@/ui/NtErrorGuide.vue'
import NtHint from '@/ui/NtHint.vue'
import NtIcon from '@/ui/NtIcon.vue'
import NtInput from '@/ui/NtInput.vue'
import NtMissing from '@/ui/NtMissing.vue'
import NtModal from '@/ui/NtModal.vue'
import NtSegmented, { type SegmentOption } from '@/ui/NtSegmented.vue'
import NtSelect, { type SelectOption } from '@/ui/NtSelect.vue'
import { useToast } from '@/ui/useToast'
import NtCarBoxplot, { type CarHorizonKey, type CarStudyInput } from '@/viz/NtCarBoxplot.vue'
import NtCausalGraph, { type CausalHopLimit, type CausalPathSelection } from '@/viz/NtCausalGraph.vue'
import NtIntelPriceTrack from '@/viz/NtIntelPriceTrack.vue'
import NtSparkline from '@/viz/NtSparkline.vue'
import { clock, hotWordLabel, intelKindLabel, messageOf } from '@/utils/format'
import { useBackendReachability, type SettlementStatus } from '@/utils/offline-guard'
import { serverNow } from '@/utils/server-clock'
import { normalizeCode } from '@/utils/symbol'
import { formatDate, formatDateTime } from '@/utils/time'
import { rangeStart } from '@/view/panorama'

const emit = defineEmits<{
  (e: 'inspect-symbol', symbol: string): void
  (e: 'navigate', target: 'command' | 'intel' | 'autopilot' | 'pipeline' | 'review'): void
}>()

const WORKSPACE_MODES: SegmentOption[] = [
  { value: 'causal', label: '因果叙事台' },
  { value: 'track', label: '价格追踪与晨报' },
]

const PIT_OPTIONS: SelectOption[] = [
  { value: '', label: 'PIT 实时' },
  { value: '1', label: 'PIT T-1日' },
  { value: '7', label: 'PIT T-7日' },
  { value: '30', label: 'PIT T-30日' },
]

const SETTLE_TIMEOUT_MS = 900
const MINEFIELD_RE = /问询|关注函|监管函|立案|处罚|减持|解禁|质押|退市|警示|违规|停牌|预亏|下修/

const account = useAccountStore()
const auth = useAuthStore()
const f10 = useF10Store()
const symbolStore = useSymbolStore()
const aiRequest = useAiRequestStore()
const toast = useToast()
const reachability = useBackendReachability()

const primaryLimitRef = ref<InstanceType<typeof IntelLimitThemes> | null>(null)
const trackMineRef = ref<InstanceType<typeof IntelMine> | null>(null)
const trackLimitRef = ref<InstanceType<typeof IntelLimitThemes> | null>(null)
const trackCalRef = ref<InstanceType<typeof IntelCalendar> | null>(null)
const trackSeatRef = ref<InstanceType<typeof IntelSeats> | null>(null)
const unmountCtrl = new AbortController()

const activeMode = ref<'causal' | 'track'>('causal')
const codeInput = ref(symbolStore.code || '600519.SH')
const trackedCode = ref('')
const codeInvalid = ref(false)
const codeField = ref<InstanceType<typeof NtInput>>()
watch(codeInput, () => { codeInvalid.value = false }, { flush: 'sync' })

function validateSymbol(raw: string) {
  const code = normalizeCode(raw)
  codeInvalid.value = !/^\d{6}\.(SH|SZ|BJ)$/.test(code)
  if (!codeInvalid.value) return code
  codeField.value?.$el.querySelector('input')?.focus()
  return ''
}
const error = ref('')

/* ── 因果叙事台 + 四维席位生态状态（接入 offline-guard 瞬时收敛） ────────── */

const narratives = ref<NarrativeThread[]>([])
const profilesByKey = ref<Record<string, EventImpactProfile>>({})
const radarSort = ref<RadarSortMode>('impact')
const selectedRadarKey = ref('')
const radarStatus = ref<SettlementStatus>('idle')
const radarOfflineReason = ref('')
const calibratingKey = ref('')
const generatingKey = ref('')
const seedingGraph = ref(false)
const eventStudyByProfileId = ref<Record<number, ParametricEventStudyStats>>({})

const causalGraph = ref<CausalGraphResponse>({
  asOf: '',
  rootKey: '',
  nodes: [],
  edges: [],
  propagations: [],
})
const graphStatus = ref<SettlementStatus>('idle')
const graphOfflineReason = ref('')
const graphMaxHops = ref<CausalHopLimit>(1)
const graphIssue = ref('')
const graphRoot = ref('')
const graphOverview = ref(false)
const graphScopeMode = ref<'focus' | 'all'>('focus')
const selectedNodeKey = ref('')
const selectedGraphEdge = ref<CausalEdge | null>(null)
const selectedGraphPath = ref<CausalPathSelection | null>(null)
const selectedCarHorizon = ref<CarHorizonKey | null>(null)
const pitLookbackDays = ref<string>('')

const activeAsOfIso = computed<string | undefined>(() => {
  const days = Number(pitLookbackDays.value)
  if (!pitLookbackDays.value || !Number.isFinite(days) || days <= 0) return undefined
  return new Date(Date.now() - days * 86_400_000).toISOString()
})

const policyDiffs = ref<PolicyDiffRecord[]>([])
const policyStatus = ref<SettlementStatus>('idle')
const policyOfflineReason = ref('')
const policySubmitting = ref(false)

const holdingShock = ref<HoldingShockReport | null>(null)
const shockBook = ref('')

/* 影响因子引擎：今日五格、受影响的行业与持仓、预测成绩单、单条事件说明 */
const impactToday = ref<ImpactToday | null>(null)
const impactTodayLoading = ref(false)
const impactTodayError = ref('')
const impactCalibration = ref<CalibrationReport | null>(null)
const calibrationLoading = ref(false)
const calibrationError = ref('')
const explainOpen = ref(false)
const explainEvent = ref<{ id: number; title: string } | null>(null)
let impactSeq = 0
let calibrationSeq = 0
const shockStatus = ref<SettlementStatus>('idle')
const shockOfflineReason = ref('')
const minefieldBySymbol = ref<Record<string, HoldingMinefieldEntry>>({})
const minefieldStatus = ref<SettlementStatus>('idle')
const minefieldError = ref('')

const lhbSeats = ref<LhbSeatProfile[]>([])
const lhbSeatStats = ref<SeatStatsReply | null>(null)
const seatTagFilter = ref<LhbSeatTag | ''>('')
const seatStatus = ref<SettlementStatus>('idle')
const seatOfflineReason = ref('')

const unifiedLhbSeats = computed<UnifiedLhbSeatRow[]>(() =>
  mergeLhbSeatsWithStats(lhbSeats.value, lhbSeatStats.value),
)
const lhbTradeDate = computed(() => lhbSeatStats.value?.found ? lhbSeatStats.value.tradeDate : '')
const selectedSeat = ref<UnifiedLhbSeatRow | null>(null)
const seatDetailOpen = ref(false)
const seatSource = ref('')
function showSeat(seat: UnifiedLhbSeatRow, source: string) {
  selectedSeat.value = seat
  seatSource.value = source
  seatDetailOpen.value = true
}

const radarLoading = computed(() => radarStatus.value === 'loading')
const graphLoading = computed(() => graphStatus.value === 'loading')
const policyLoading = computed(() => policyStatus.value === 'loading')
const shockLoading = computed(() => shockStatus.value === 'loading')
const seatLoading = computed(() => seatStatus.value === 'loading')

const anyFeedLoading = computed(
  () => radarLoading.value || graphLoading.value || policyLoading.value || shockLoading.value || seatLoading.value,
)

interface FeedConnectivityItem {
  key: string
  label: string
  status: SettlementStatus
  reason: string
}

const offlineFeeds = computed<FeedConnectivityItem[]>(() => {
  const feeds: FeedConnectivityItem[] = [
    { key: 'radar', label: '叙事/CAR', status: radarStatus.value, reason: radarOfflineReason.value },
    { key: 'graph', label: '因果图谱', status: graphStatus.value, reason: graphOfflineReason.value },
    { key: 'policy', label: '政策Diff', status: policyStatus.value, reason: policyOfflineReason.value },
    { key: 'shock', label: '持仓冲击', status: shockStatus.value, reason: shockOfflineReason.value },
    { key: 'seat', label: '龙虎榜席位', status: seatStatus.value, reason: seatOfflineReason.value },
  ]
  return feeds.filter((f) => f.status === 'offline')
})

const anyPanelOffline = computed(() => offlineFeeds.value.length > 0)

const offlineSummaryText = computed(() => {
  const n = offlineFeeds.value.length
  if (n === 0) return ''
  if (n >= 5) return '后端离线 · 5/5 已收敛'
  const names = offlineFeeds.value
    .slice(0, 2)
    .map((f) => f.label)
    .join('·')
  return `后端离线 · ${n}/5 (${names}${n > 2 ? '等' : ''})`
})

const offlineSummaryTooltip = computed(() =>
  offlineFeeds.value.map((f) => `${f.label}: ${f.reason || '离线'}`).join('\n'),
)

const alertsModalOpen = ref(false)

/* ── 价格追踪与晨报状态（保留既有能力） ─────────────────────────────────── */

const briefing = ref<Briefing | null>(null)
const briefingRisks = computed(() => briefing.value?.risks.filter(r => r.trim()) ?? [])
const briefingReason = computed(() => {
  const reason = briefing.value?.reason.trim() ?? ''
  if (!briefing.value?.degraded || !reason) return reason
  if (/not configured|未配置/i.test(reason)) return '晨报模型尚未配置，暂时无法生成分析。'
  if (/timeout|timed out|超时/i.test(reason)) return '晨报模型响应超时，请稍后重试。'
  return /[a-z]{3,}/i.test(reason) ? '晨报模型暂不可用，请稍后重试。' : reason
})
const briefingBusy = ref(false)
const trackBusy = ref(false)
const trackStatus = ref<SettlementStatus>('idle')
const trackOfflineReason = ref('')
/** 情报、晨报请求失败（含离线）：空态写「没取到」，不写「暂无」。 */
const intelFailed = ref(false)
const briefingFailed = ref(false)
const bars = ref<Bar[]>([])
const intel = ref<IntelItem[]>([])
const intelSentiment = ref<number | null>(null)
const words = ref<HotWord[]>([])
const hotWordsStatus = ref<SettlementStatus>('idle')
let trackLoaded = false

/* ── 雷达派生视图 ────────────────────────────────────────────────────────── */

const radarItems = computed<NarrativeRadarItem[]>(() => buildRadarItems(narratives.value, profilesByKey.value))

const selectedRadarItem = computed<NarrativeRadarItem | null>(() => {
  return radarItems.value.find((it) => it.key === selectedRadarKey.value) ?? null
})

const selectedProfile = computed<EventImpactProfile | null>(() => selectedRadarItem.value?.profile ?? null)

const activeEventStudy = computed<ParametricEventStudyStats | null>(() => {
  const prof = selectedProfile.value
  if (!prof) return null
  if (prof.id != null && eventStudyByProfileId.value[prof.id]) {
    return eventStudyByProfileId.value[prof.id]!
  }
  return prof.eventStudy ? (prof.eventStudy as ParametricEventStudyStats) : null
})

const carStudyForChart = computed<CarStudyInput | null>(() => {
  const st = activeEventStudy.value
  if (!st) return null
  return {
    sampleN: st.sampleN,
    insufficientSample: st.insufficientSample,
    note: st.note,
    pValue: st.t5?.pValue ?? st.t1?.pValue ?? st.t20?.pValue ?? null,
    tStat: st.t5?.tStat ?? st.t1?.tStat ?? st.t20?.tStat ?? null,
    significant: Boolean(st.t5?.significant || st.t1?.significant || st.t20?.significant),
    t1: st.t1,
    t5: st.t5,
    t20: st.t20,
  }
})

/** 聚合高风险告警：高泄密叙事 + 持仓冲击高危旗标 + 龙虎榜量化/拉萨陷阱 + 持仓监管异动/ST/公告排雷/7–30日日历，收敛为顶栏紧凑计数按钮 + 弹框（AGENTS §6 #19）。 */
interface DiagnosticAlert {
  id: string
  category: 'leakage' | 'holding' | 'seat' | 'regulatory' | 'minefield' | 'calendar'
  title: string
  detail: string
  targetKey?: string
  symbol?: string
  f10Tab?: 'quote' | 'announce'
  seatTag?: LhbSeatTag
}

const diagnosticAlerts = computed<DiagnosticAlert[]>(() => {
  const out: DiagnosticAlert[] = []
  for (const item of radarItems.value) {
    if (item.leakageHigh) {
      out.push({
        id: `leak-${item.key}`,
        category: 'leakage',
        title: item.title,
        detail: item.leakageWarning || `Priced-in ${item.pricedInPct ?? '—'}% · 警惕兑现/见光死`,
        targetKey: item.key,
      })
    }
  }
  for (const item of holdingShock.value?.items ?? []) {
    if (item.riskFlags.length > 0 || (item.netShockScore !== null && item.netShockScore <= -15)) {
      out.push({
        id: `hold-${item.book}-${item.symbol}`,
        category: 'holding',
        title: `${item.symbol} ${item.name || ''}`.trim(),
        detail:
          item.riskFlags.join(' · ') ||
          `净冲击 ${item.netShockScore !== null ? item.netShockScore.toFixed(1) : '—'}`,
        symbol: item.symbol,
      })
    }
  }
  for (const mf of Object.values(minefieldBySymbol.value)) {
    const reg = mf.regRisk
    if (reg && (reg.st || reg.status === 'near' || reg.status === 'abnormal' || reg.status === 'severe')) {
      const parts: string[] = []
      if (reg.st) parts.push('ST 风险警示')
      if (reg.dev3 != null && Number.isFinite(reg.dev3)) parts.push(`3日偏离 ${reg.dev3 > 0 ? '+' : ''}${reg.dev3.toFixed(1)}%`)
      if (reg.dev10 != null && Number.isFinite(reg.dev10)) parts.push(`10日偏离 ${reg.dev10 > 0 ? '+' : ''}${reg.dev10.toFixed(1)}%`)
      out.push({
        id: `reg-${mf.symbol}`,
        category: 'regulatory',
        title: `${mf.symbol} 监管异动监控`,
        detail: parts.join(' · ') || `状态 ${reg.status}`,
        symbol: mf.symbol,
        f10Tab: 'quote',
      })
    }
    for (const ann of mf.mineAnnouncements.slice(0, 2)) {
      out.push({
        id: `ann-${mf.symbol}-${ann.id || ann.title}`,
        category: 'minefield',
        title: `${mf.symbol} 公告排雷`,
        detail: ann.title,
        symbol: mf.symbol,
        f10Tab: 'announce',
      })
    }
    for (const ev of mf.calendarEvents.slice(0, 2)) {
      out.push({
        id: `cal-${mf.symbol}-${ev.id}`,
        category: 'calendar',
        title: `${mf.symbol} ${CALENDAR_KIND_LABEL[ev.kind] || ev.kind}`,
        detail: `${ev.date}（${ev.inDays === 0 ? '今日' : `${ev.inDays}天后`}）· ${ev.title}`,
        symbol: mf.symbol,
        f10Tab: 'quote',
      })
    }
  }
  if (seatStatus.value !== 'offline') {
    for (const trap of detectEcologyTrapAlerts(lhbSeats.value)) {
      out.push({
        id: trap.id,
        category: 'seat',
        title: trap.label,
        detail: trap.detail,
        seatTag: trap.tag,
      })
    }
  }
  return out
})

/** 将选中事件画像中的 propagations 补入因果图谱，并在聚焦模式下隔离无关断开种子根。 */
const effectiveGraph = computed<{
  nodes: CausalNode[]
  edges: CausalEdge[]
  propagations: PropagationHit[]
  rootKey: string
  hasIsolatedSeeds: boolean
}>(() => {
  const base = causalGraph.value
  const prof = !graphOverview.value && graphStatus.value === 'ready' && !graphIssue.value ? selectedProfile.value : null
  const nodeMap = new Map<string, CausalNode>()
  for (const n of base.nodes) {
    const k = n.nodeKey || (n.id != null ? String(n.id) : '')
    if (k) nodeMap.set(k, n)
  }

  const edgeMap = new Map<string, CausalEdge>()
  for (const e of base.edges) {
    const k = e.id != null ? `id:${e.id}` : `${e.srcKey}->${e.dstKey}:${e.relationType}`
    edgeMap.set(k, e)
  }

  const propagations = prof?.propagations.length ? prof.propagations : base.propagations
  let derivedRoot = ''
  const activeSeedKeys = new Set<string>()

  if (prof?.propagations.length) {
    for (const hit of prof.propagations) {
      if (hit.targetKey) {
        activeSeedKeys.add(hit.targetKey)
        if (!nodeMap.has(hit.targetKey)) {
          nodeMap.set(hit.targetKey, {
            id: hit.targetNodeId,
            nodeKey: hit.targetKey,
            nodeType: hit.targetType || 'sector',
            name: hit.targetName || hit.targetKey,
            aliases: [],
            validFrom: prof.createdAt || '',
            validTo: null,
          })
        }
      }
      for (const step of hit.causalPath) {
        if (!derivedRoot && step.srcKey) derivedRoot = step.srcKey
        if (step.srcKey) activeSeedKeys.add(step.srcKey)
        if (step.dstKey) activeSeedKeys.add(step.dstKey)
        if (step.srcKey && !nodeMap.has(step.srcKey)) {
          nodeMap.set(step.srcKey, {
            id: step.srcNodeId,
            nodeKey: step.srcKey,
            nodeType: 'macro',
            name: step.srcName || step.srcKey,
            aliases: [],
            validFrom: prof.createdAt || '',
            validTo: null,
          })
        }
        if (step.dstKey && !nodeMap.has(step.dstKey)) {
          nodeMap.set(step.dstKey, {
            id: step.dstNodeId,
            nodeKey: step.dstKey,
            nodeType: 'sector',
            name: step.dstName || step.dstKey,
            aliases: [],
            validFrom: prof.createdAt || '',
            validTo: null,
          })
        }
        const ek = step.edgeId != null ? `id:${step.edgeId}` : `${step.srcKey}->${step.dstKey}:${step.relationType}`
        if (step.srcKey && step.dstKey && !edgeMap.has(ek)) {
          edgeMap.set(ek, {
            id: step.edgeId,
            srcNodeId: step.srcNodeId,
            dstNodeId: step.dstNodeId,
            srcKey: step.srcKey,
            dstKey: step.dstKey,
            srcName: step.srcName || step.srcKey,
            dstName: step.dstName || step.dstKey,
            relationType: step.relationType,
            polarity: step.polarity,
            weight: step.weight,
            lagDays: step.lagDays,
            source: 'seed',
            confidence: null,
            validFrom: prof.createdAt || '',
            validTo: null,
            recordedAt: prof.updatedAt || '',
          })
        }
      }
    }
  }

  if (!derivedRoot) derivedRoot = base.rootKey

  const allNodes = [...nodeMap.values()]
  const allEdges = [...edgeMap.values()]

  // 聚焦子图模式：保留与选中事件传播路径连通的节点和边，剔除毫不相干的孤立种子根（避免混叠在 hop=0）
  if (activeSeedKeys.size > 0) {
    const idToKey = new Map<string, string>()
    for (const n of allNodes) {
      const k = n.nodeKey || (n.id != null ? String(n.id) : '')
      if (n.id != null && k) idToKey.set(String(n.id), k)
    }
    const adj = new Map<string, Set<string>>()
    for (const e of allEdges) {
      const s = e.srcKey || (e.srcNodeId != null ? idToKey.get(String(e.srcNodeId)) || '' : '')
      const d = e.dstKey || (e.dstNodeId != null ? idToKey.get(String(e.dstNodeId)) || '' : '')
      if (!s || !d) continue
      if (!adj.has(s)) adj.set(s, new Set())
      if (!adj.has(d)) adj.set(d, new Set())
      adj.get(s)!.add(d)
      adj.get(d)!.add(s)
    }
    const reachable = new Set<string>(activeSeedKeys)
    const queue = [...activeSeedKeys]
    while (queue.length) {
      const cur = queue.shift()!
      for (const nb of adj.get(cur) ?? []) {
        if (!reachable.has(nb)) {
          reachable.add(nb)
          queue.push(nb)
        }
      }
    }
    const hasIsolatedSeeds = allNodes.length > reachable.size
    if (graphScopeMode.value === 'focus' && hasIsolatedSeeds) {
      const focusedNodes = allNodes.filter((n) => reachable.has(n.nodeKey || (n.id != null ? String(n.id) : '')))
      const focusedEdges = allEdges.filter((e) => {
        const s = e.srcKey || (e.srcNodeId != null ? idToKey.get(String(e.srcNodeId)) || '' : '')
        const d = e.dstKey || (e.dstNodeId != null ? idToKey.get(String(e.dstNodeId)) || '' : '')
        return reachable.has(s) && reachable.has(d)
      })
      return {
        nodes: focusedNodes,
        edges: focusedEdges,
        propagations,
        rootKey: derivedRoot,
        hasIsolatedSeeds,
      }
    }
    return {
      nodes: allNodes,
      edges: allEdges,
      propagations,
      rootKey: derivedRoot,
      hasIsolatedSeeds,
    }
  }

  return {
    nodes: allNodes,
    edges: allEdges,
    propagations,
    rootKey: derivedRoot,
    hasIsolatedSeeds: false,
  }
})

const activeNarrativeTitle = computed(() => selectedRadarItem.value?.title || '')

function visibleAtCutoff(row: { createdAt: string; updatedAt: string }) {
  if (!activeAsOfIso.value) return true
  const cutoff = Date.parse(activeAsOfIso.value)
  return Date.parse(row.createdAt) <= cutoff && Date.parse(row.updatedAt) <= cutoff
}

/** 显式小数比率转带符号百分数（禁幅度猜测，严格遵守 0.数据纪律.md）。 */
function formatRatioPctSigned(val: number | null | undefined): string {
  if (val === null || val === undefined || !Number.isFinite(val)) return '—'
  const pct = val * 100
  return `${pct > 0 ? '+' : ''}${pct.toFixed(2)}%`
}

/** 显式小数比率胜率转百分数（0.75 -> 75%，禁幅度猜测）。 */
function formatWinPct(val: number | null | undefined): string {
  if (val === null || val === undefined || !Number.isFinite(val)) return '—'
  return `${(val * 100).toFixed(0)}%`
}

function formatPValue(val: number | null | undefined): string {
  if (val === null || val === undefined || !Number.isFinite(val)) return '—'
  if (val < 0.001) return '<0.001**'
  const stars = val < 0.01 ? '**' : val < 0.05 ? '*' : ''
  return `${val.toFixed(3)}${stars}`
}

function formatTStat(val: number | null | undefined): string {
  if (val === null || val === undefined || !Number.isFinite(val)) return '—'
  return `${val > 0 ? '+' : ''}${val.toFixed(2)}`
}

function formatCi95(low: number | null | undefined, high: number | null | undefined): string {
  if (
    low === null ||
    low === undefined ||
    !Number.isFinite(low) ||
    high === null ||
    high === undefined ||
    !Number.isFinite(high)
  ) {
    return '—'
  }
  return `[${formatRatioPctSigned(low)}, ${formatRatioPctSigned(high)}]`
}

/** 因果路径检视器（点击节点或边展开路径、累计权重、滞后天数及历史 CAR）。 */
const inspectedCausalPath = computed(() => {
  const pathSel = selectedGraphPath.value
  const edgeSel = selectedGraphEdge.value
  const nodeKey = selectedNodeKey.value
  if (!pathSel && !edgeSel && !nodeKey) return null

  const nodeLabelMap = new Map<string, string>()
  for (const n of effectiveGraph.value.nodes) {
    const k = n.nodeKey || (n.id != null ? String(n.id) : '')
    if (k) nodeLabelMap.set(k, n.name || k)
  }

  const hit =
    effectiveGraph.value.propagations.find((p) => nodeKey && p.targetKey === nodeKey) ??
    effectiveGraph.value.propagations.find(
      (p) =>
        edgeSel &&
        p.causalPath.some(
          (st) =>
            (edgeSel.id != null && st.edgeId === edgeSel.id) ||
            (st.srcKey === edgeSel.srcKey && st.dstKey === edgeSel.dstKey),
        ),
    ) ??
    null

  let chainText = ''
  let cumWeight: number | null = null
  let totalLag: number | null = null

  if (hit && hit.causalPath.length) {
    const names = [hit.causalPath[0]!.srcName || hit.causalPath[0]!.srcKey]
    let wProd = 1
    let hasW = false
    let lagSum = 0
    let hasLag = false
    for (const st of hit.causalPath) {
      names.push(st.dstName || st.dstKey)
      if (st.weight !== null && Number.isFinite(st.weight)) {
        wProd *= Math.abs(st.weight)
        hasW = true
      }
      if (st.lagDays !== null && Number.isFinite(st.lagDays)) {
        lagSum += st.lagDays
        hasLag = true
      }
    }
    chainText = names.join(' → ')
    cumWeight = hasW ? wProd : null
    totalLag = hasLag ? lagSum : null
  } else if (edgeSel) {
    chainText = `${edgeSel.srcName || edgeSel.srcKey} → ${edgeSel.dstName || edgeSel.dstKey}`
    cumWeight = edgeSel.weight !== null && Number.isFinite(edgeSel.weight) ? Math.abs(edgeSel.weight) : null
    totalLag = edgeSel.lagDays !== null && Number.isFinite(edgeSel.lagDays) ? edgeSel.lagDays : null
  } else if (pathSel?.pathKeys.length) {
    chainText = pathSel.pathKeys.map((k) => nodeLabelMap.get(k) || k).join(' → ')
    const inEdge = pathSel.incomingEdges[0] ?? pathSel.outgoingEdges[0]
    cumWeight = inEdge?.weight !== null && inEdge?.weight !== undefined && Number.isFinite(inEdge.weight) ? Math.abs(inEdge.weight) : null
    totalLag = inEdge?.lagDays !== null && inEdge?.lagDays !== undefined && Number.isFinite(inEdge.lagDays) ? inEdge.lagDays : null
  } else if (nodeKey) {
    chainText = nodeLabelMap.get(nodeKey) || nodeKey
  }

  const histBlocked = !hit || hit.insufficientSample
  const stockCode = nodeKey ? normalizeCode(nodeKey) : ''
  const isStock = Boolean(stockCode && /^\d{6}\.(SH|SZ|BJ)$/.test(stockCode))

  return {
    chainText,
    cumWeightText: cumWeight !== null ? cumWeight.toFixed(2) : '—',
    lagText: totalLag !== null ? `${totalLag}d` : '—',
    scoreText:
      hit?.propagatedScore !== null && hit?.propagatedScore !== undefined && Number.isFinite(hit.propagatedScore)
        ? `${hit.propagatedScore > 0 ? '+' : ''}${hit.propagatedScore.toFixed(1)}`
        : '—',
    carT1: histBlocked ? '—' : formatRatioPctSigned(hit?.histCarT1),
    carT5: histBlocked ? '—' : formatRatioPctSigned(hit?.histCarT5),
    carT20: histBlocked ? '—' : formatRatioPctSigned(hit?.histCarT20),
    winRate: histBlocked ? '—' : formatWinPct(hit?.histWinRate),
    hit,
    stockCode: isStock ? stockCode : '',
  }
})

/** 选中 CAR 窗口时的行内统计、参数显著性（t-stat / p-value / 95% CI）与盈亏非对称比 |P75/P25| 拆解。 */
const selectedHorizonSummary = computed(() => {
  const study = activeEventStudy.value
  if (!study) return null
  const key = selectedCarHorizon.value
  if (!key) return null
  const pt = study[key] as ParametricHorizonCarStats
  const label = key === 't1' ? 'T+1' : key === 't5' ? 'T+5' : 'T+20'
  const blocked = study.insufficientSample || pt.insufficientSample || (pt.sampleN !== null && pt.sampleN < 3)
  const iqrSpread =
    !blocked && pt.p75 !== null && pt.p25 !== null && Number.isFinite(pt.p75) && Number.isFinite(pt.p25)
      ? `${((pt.p75 - pt.p25) * 100).toFixed(2)}%`
      : '—'
  const asymmetry =
    !blocked &&
    pt.p75 !== null &&
    pt.p25 !== null &&
    Number.isFinite(pt.p75) &&
    Number.isFinite(pt.p25) &&
    Math.abs(pt.p25) > 1e-6
      ? `${Math.abs(pt.p75 / pt.p25).toFixed(2)}x`
      : '—'

  const nodeHit = inspectedCausalPath.value?.hit
  const nodeCarRaw =
    nodeHit && !nodeHit.insufficientSample
      ? key === 't1'
        ? nodeHit.histCarT1
        : key === 't5'
          ? nodeHit.histCarT5
          : nodeHit.histCarT20
      : null

  return {
    key,
    label,
    sampleN: pt.sampleN ?? study.sampleN,
    medianText: blocked ? '—' : formatRatioPctSigned(pt.median),
    winRateText: blocked ? '—' : formatWinPct(pt.winRate),
    iqrSpread,
    asymmetry,
    tStatText: blocked ? '—' : formatTStat(pt.tStat),
    pValueText: blocked ? '—' : formatPValue(pt.pValue),
    ci95Text: blocked ? '—' : formatCi95(pt.ci95Low, pt.ci95High),
    significant: !blocked && Boolean(pt.significant || (pt.pValue != null && pt.pValue < 0.05)),
    nodeCarText: nodeCarRaw !== null ? formatRatioPctSigned(nodeCarRaw) : null,
    nodeName: nodeHit?.targetName || '',
  }
})

/** 默认常显参数检验摘要条（T+5 为默认主观察窗；仅当存在真实 t-stat / p-value / 95% CI 时展示）。 */
const parametricSummary = computed(() => {
  const study = activeEventStudy.value
  if (!study || study.insufficientSample) return null
  const key: CarHorizonKey = selectedCarHorizon.value ?? 't5'
  const pt = study[key] as ParametricHorizonCarStats | undefined
  if (!pt || pt.insufficientSample || (pt.sampleN !== null && pt.sampleN < 3)) return null
  const hasAny =
    pt.tStat != null || pt.pValue != null || (pt.ci95Low != null && pt.ci95High != null)
  if (!hasAny) return null
  return {
    label: key === 't1' ? 'T+1' : key === 't5' ? 'T+5' : 'T+20',
    tStatText: formatTStat(pt.tStat),
    pValueText: formatPValue(pt.pValue),
    ci95Text: formatCi95(pt.ci95Low, pt.ci95High),
    significant: Boolean(pt.significant || (pt.pValue != null && pt.pValue < 0.05)),
  }
})

/* ── 数据加载与并发序守卫（统一接入 offline-guard 瞬时收敛） ─────────────── */

let radarSeq = 0
let graphSeq = 0
let policySeq = 0
let shockSeq = 0
let seatSeq = 0
let studySeq = 0
let minefieldSeq = 0
let trackSeq = 0

function profileBelongsToItem(profile: EventImpactProfile, item: NarrativeRadarItem): boolean {
  if (item.profileId != null && profile.id === item.profileId) return true
  if (item.clusterId != null && profile.clusterId === item.clusterId) return true
  if (item.threadId != null && profile.threadId != null) return profile.threadId === item.threadId
  if (item.threadKey && profile.narrative?.threadKey) return profile.narrative.threadKey === item.threadKey
  return false
}

function indexProfile(profile: EventImpactProfile, verifiedKey?: string) {
  if (!visibleAtCutoff(profile) || (profile.narrative && !visibleAtCutoff(profile.narrative))) return
  const next = { ...profilesByKey.value }
  if (verifiedKey) next[verifiedKey] = profile
  if (profile.narrative?.threadKey) next[profile.narrative.threadKey] = profile
  if (profile.threadId != null) next[`thread-${profile.threadId}`] = profile
  if (profile.id != null) next[`profile-${profile.id}`] = profile
  profilesByKey.value = next
}

/** 按当前选中事件画像 ID 拉取完整参数化事件研究统计（t-stat / p-value / 95% CI）。 */
async function loadEventStudyForProfile(profileId: number | null | undefined, force = false) {
  if (profileId == null || profileId <= 0) return
  if (!force && eventStudyByProfileId.value[profileId]) return
  if (typeof getEventStudy !== 'function') return
  const seq = ++studySeq
  const res = await reachability.settle(
    (signal) => getEventStudy(profileId, { asOf: activeAsOfIso.value, signal }),
    {
      timeoutMs: SETTLE_TIMEOUT_MS,
      fastFailIfOffline: !force,
      signal: unmountCtrl.signal,
    },
  )
  if (seq !== studySeq || unmountCtrl.signal.aborted) return
  if (res.ok && res.data) {
    eventStudyByProfileId.value = {
      ...eventStudyByProfileId.value,
      [profileId]: res.data,
    }
  }
}

/**
 * 扫描全部持仓标的的监管偏离（dev3/dev10 + ST）、问询/减持/解禁公告与未来 7–30 日日历事件，
 * 严格区分离线/接口异常与确实无雷。
 */
async function loadHoldingMinefields(force = false) {
  const heldSet = new Set<string>()
  for (const pos of account.positions) {
    const code = normalizeCode(pos.symbol)
    if (code) heldSet.add(code)
  }
  for (const item of holdingShock.value?.items ?? []) {
    const code = normalizeCode(item.symbol)
    if (code) heldSet.add(code)
  }
  const syms = [...heldSet].slice(0, 12)
  if (!syms.length) {
    minefieldBySymbol.value = {}
    minefieldStatus.value = 'ready'
    minefieldError.value = ''
    return
  }

  const seq = ++minefieldSeq
  minefieldStatus.value = 'loading'
  minefieldError.value = ''
  const todayStr = formatDate(serverNow())
  const endStr = rangeStart(todayStr, -30)

  const [calRes, regResults, tlResults] = await Promise.all([
    typeof listCalendar === 'function'
      ? reachability.settle(
          (signal) => listCalendar({ start: todayStr, end: endStr, signal }),
          { timeoutMs: SETTLE_TIMEOUT_MS, fastFailIfOffline: !force, signal: unmountCtrl.signal },
        )
      : Promise.resolve({ ok: true as const, status: 'ready' as const, data: [], offline: false as const, timedOut: false as const, error: null, reason: '' }),
    Promise.all(
      syms.map((sym) =>
        typeof getRegRisk === 'function'
          ? reachability.settle((signal) => getRegRisk(sym, { signal }), {
              timeoutMs: SETTLE_TIMEOUT_MS,
              fastFailIfOffline: !force,
              signal: unmountCtrl.signal,
            })
          : Promise.resolve({ ok: false as const, status: 'error' as const, data: null, offline: false, timedOut: false, error: null, reason: '' }),
      ),
    ),
    Promise.all(
      syms.map((sym) =>
        reachability.settle((signal) => timeline(sym, { limit: 15, signal }), {
          timeoutMs: SETTLE_TIMEOUT_MS,
          fastFailIfOffline: !force,
          signal: unmountCtrl.signal,
        }),
      ),
    ),
  ])

  if (seq !== minefieldSeq || unmountCtrl.signal.aborted) return

  const allFailed =
    !calRes.ok &&
    regResults.every((r) => !r.ok) &&
    tlResults.every((r) => !r.ok)

  if (allFailed) {
    const anyOffline = calRes.offline || regResults.some((r) => r.offline) || tlResults.some((r) => r.offline)
    minefieldStatus.value = anyOffline ? 'offline' : 'error'
    minefieldError.value = calRes.reason || regResults.find((r) => r.reason)?.reason || '排雷接口返回异常'
    return
  }

  const calEvents = calRes.ok ? calRes.data : []
  const nextMap: Record<string, HoldingMinefieldEntry> = {}

  syms.forEach((sym, idx) => {
    const regRes = regResults[idx]
    const regRisk: RegRisk | null = regRes?.ok ? regRes.data : null
    const tlRes = tlResults[idx]
    const mineAnnouncements = (tlRes?.ok ? tlRes.data.items : [])
      .filter((it) => {
        const evt = (it.eventType || '').toLowerCase()
        if (['holding_decrease', 'unlock', 'litigation', 'pledge', 'suspension'].includes(evt)) return true
        return MINEFIELD_RE.test(it.title || '')
      })
      .slice(0, 4)
      .map((it) => ({
        id: it.id,
        title: it.title,
        time: it.time,
        kind: it.kind,
      }))

    const calendarEvents = calEvents
      .filter((ev) => ev.symbol && normalizeCode(ev.symbol) === sym)
      .map((ev) => ({
        id: ev.id,
        date: ev.date,
        kind: ev.kind,
        title: ev.title,
        inDays: Math.round((Date.parse(ev.date) - Date.parse(todayStr)) / 86_400_000),
      }))
      .filter((ev) => ev.inDays >= 0 && ev.inDays <= 30)
      .sort((a, b) => a.inDays - b.inDays)

    nextMap[sym] = {
      symbol: sym,
      regRisk,
      mineAnnouncements,
      calendarEvents,
    }
  })

  minefieldBySymbol.value = nextMap
  const anyError =
    (!calRes.ok && !calRes.offline) ||
    regResults.some((r) => !r.ok && !r.offline && r.error != null) ||
    tlResults.some((r) => !r.ok && !r.offline && r.error != null)
  minefieldStatus.value = anyError ? 'error' : 'ready'
  minefieldError.value = anyError ? '部分排雷子源返回异常' : ''
}

/**
 * 仅按真实事件画像/事件簇编号水合（持仓驱动 drivers + 因果图谱 propagations + 叙事元数据上的显式画像编号），
 * 覆盖不在当前持仓中的头部可见叙事，同时严禁拿 NarrativeThread.id 去查 /events/{id}/impact。
 */
async function hydrateProfiles(shock: HoldingShockReport | null, graph?: CausalGraphResponse | null) {
  const seq = radarSeq
  // 画像号和簇号是两个序列，数值会撞，必须带着种类去查。
  const refs = new Map<string, { id: number; idType: EventIdType }>()
  const add = (raw: unknown, idType: EventIdType) => {
    const id = typeof raw === 'string' && /^\d+$/.test(raw) ? Number(raw) : raw
    if (typeof id !== 'number' || !Number.isSafeInteger(id) || id <= 0) return false
    refs.set(`${idType}:${id}`, { id, idType })
    return true
  }
  for (const item of shock?.items ?? []) {
    for (const d of item.drivers) add(d.profileId, 'profile')
  }
  for (const item of shock?.items ?? []) {
    for (const d of item.drivers) {
      if (d.profileId == null) add(d.clusterId, 'cluster')
    }
  }
  for (const hit of graph?.propagations ?? []) add(hit.profileId, 'profile')
  // 头部可见叙事若后端在扩展字段直接携带 profileId/clusterId，一并水合（绝不使用 thread.id）
  for (const t of narratives.value.slice(0, 12)) {
    if (!add(t.profileId, 'profile')) add(t.clusterId, 'cluster')
  }

  const targets = [...refs.values()].slice(0, 16)
  if (!targets.length) return
  const results = await Promise.all(
    targets.map(({ id, idType }) =>
      reachability.settle((signal) => getEventImpact(id, { asOf: activeAsOfIso.value, idType, signal }), {
        timeoutMs: 2500,
        fastFailIfOffline: true,
        signal: unmountCtrl.signal,
      }),
    ),
  )
  if (seq !== radarSeq || unmountCtrl.signal.aborted) return
  const next = { ...profilesByKey.value }
  for (const res of results) {
    if (!res.ok) continue
    const prof = res.data
    if (!visibleAtCutoff(prof) || (prof.narrative && !visibleAtCutoff(prof.narrative))) continue
    if (activeAsOfIso.value && !narratives.value.some((t) => t.id != null && t.id === prof.threadId)) continue
    if (prof.narrative?.threadKey) next[prof.narrative.threadKey] = prof
    if (prof.threadId != null) next[`thread-${prof.threadId}`] = prof
    if (prof.id != null) next[`profile-${prof.id}`] = prof
  }
  profilesByKey.value = next
}

function selectDefaultRadarKey() {
  if (!radarItems.value.length) return
  if (selectedRadarKey.value && radarItems.value.some((it) => it.key === selectedRadarKey.value)) return
  const { primary } = sortAndPartitionRadar(radarItems.value, radarSort.value)
  selectedRadarKey.value = primary[0]?.key ?? radarItems.value[0]!.key
}

async function fetchNarrativesList(seq: number, force = false): Promise<boolean> {
  radarStatus.value = 'loading'
  radarOfflineReason.value = ''
  const res = await reachability.settle(
    (signal) =>
      listNarratives(
        activeAsOfIso.value ? { limit: 40, asOf: activeAsOfIso.value, signal } : { limit: 40, signal },
      ),
    {
      timeoutMs: SETTLE_TIMEOUT_MS,
      fastFailIfOffline: !force,
      signal: unmountCtrl.signal,
    },
  )
  if (seq !== radarSeq) return false
  if (res.ok) {
    narratives.value = res.data.narratives.filter(visibleAtCutoff)
    return true
  }
  if (res.offline) {
    radarStatus.value = 'offline'
    radarOfflineReason.value = res.reason
    return false
  }
  radarStatus.value = 'error'
  error.value = messageOf(res.error)
  return false
}

async function loadNarrativesAndProfiles(force = false) {
  const seq = ++radarSeq
  const ok = await fetchNarrativesList(seq, force)
  if (!ok || seq !== radarSeq) return
  await hydrateProfiles(holdingShock.value, causalGraph.value)
  if (seq !== radarSeq) return
  selectDefaultRadarKey()
  radarStatus.value = 'ready'
  if (selectedProfile.value?.id != null) {
    void loadEventStudyForProfile(selectedProfile.value.id, force)
  }
}

function clearGraph() {
  ++graphSeq
  clearGraphInspection()
  graphRoot.value = ''
  graphIssue.value = ''
  causalGraph.value = { asOf: '', rootKey: '', nodes: [], edges: [], propagations: [] }
}

function clearRadarSelection() {
  selectedRadarKey.value = ''
  selectedCarHorizon.value = null
  clearGraph()
  graphStatus.value = 'ready'
  graphIssue.value = '当前筛选没有匹配叙事'
}

function showGraphOverview() {
  graphOverview.value = true
  void loadCausalGraph(undefined, true)
}

async function loadCausalGraph(root?: string, force = false) {
  clearGraph()
  graphRoot.value = root || ''
  const seq = ++graphSeq
  graphStatus.value = 'loading'
  graphOfflineReason.value = ''
  const query: Parameters<typeof queryCausalGraph>[0] = {
    root: root || undefined,
    maxHops: graphMaxHops.value,
    limit: 120,
  }
  if (activeAsOfIso.value) query.asOf = activeAsOfIso.value
  const res = await reachability.settle((signal) => queryCausalGraph({ ...query, signal }), {
    timeoutMs: SETTLE_TIMEOUT_MS,
    fastFailIfOffline: !force,
    signal: unmountCtrl.signal,
  })
  if (seq !== graphSeq) return
  if (res.ok) {
    if (root && !res.data.nodes.length) graphIssue.value = '该叙事暂无有效传导节点'
    else if (activeAsOfIso.value && !res.data.nodes.length) graphIssue.value = '该时点暂无可见节点'
    else causalGraph.value = res.data
    graphStatus.value = 'ready'
    return
  }
  if (res.offline) {
    graphStatus.value = 'offline'
    graphOfflineReason.value = res.reason
    return
  }
  const missing = root && (res.error as { status?: number })?.status === 404
  graphStatus.value = missing ? 'ready' : 'error'
  graphIssue.value = missing ? '该叙事暂无有效传导节点' : messageOf(res.error)
}

async function onSeedCausalGraph() {
  if (auth.isViewer() || seedingGraph.value) return
  seedingGraph.value = true
  try {
    const res = await reachability.settle((signal) => seedCausalGraph({ signal }), {
      timeoutMs: 3000,
      fastFailIfOffline: false,
      signal: unmountCtrl.signal,
    })
    if (res.ok) {
      toast.success(
        '种子因果图谱已初始化',
        `节点 ${res.data.nodesUpserted ?? '—'} · 边 ${res.data.edgesUpserted ?? '—'}`,
      )
      await loadCausalGraph(undefined, true)
    } else {
      toast.error('初始化种子图谱失败', res.reason)
    }
  } finally {
    seedingGraph.value = false
  }
}

async function loadPolicyDiffs(force = false) {
  const seq = ++policySeq
  policyStatus.value = 'loading'
  policyOfflineReason.value = ''
  const res = await reachability.settle((signal) => listPolicyDiffs(12, { signal }), {
    timeoutMs: SETTLE_TIMEOUT_MS,
    fastFailIfOffline: !force,
    signal: unmountCtrl.signal,
  })
  if (seq !== policySeq) return
  if (res.ok) {
    policyDiffs.value = res.data.diffs
    policyStatus.value = 'ready'
    return
  }
  if (res.offline) {
    policyStatus.value = 'offline'
    policyOfflineReason.value = res.reason
    return
  }
  policyStatus.value = 'error'
}

async function loadHoldingShock(bookOverride?: string, force = false) {
  const seq = ++shockSeq
  const targetBook = (bookOverride ?? shockBook.value) || undefined
  const switchedBook = bookOverride !== undefined && holdingShock.value !== null && bookOverride !== holdingShock.value.book
  shockStatus.value = 'loading'
  shockOfflineReason.value = ''
  const req: Parameters<typeof getHoldingShock>[0] = {
    book: targetBook,
    lookbackHours: 72,
  }
  if (activeAsOfIso.value) req.asOf = activeAsOfIso.value
  const res = await reachability.settle((signal) => getHoldingShock({ ...req, signal }), {
    timeoutMs: SETTLE_TIMEOUT_MS,
    fastFailIfOffline: !force,
    signal: unmountCtrl.signal,
  })
  if (seq !== shockSeq) return
  if (res.ok) {
    holdingShock.value = res.data
    shockStatus.value = 'ready'
    if (!activeAsOfIso.value) void loadHoldingMinefields(force)
    return
  }
  // 瞬态离线时保留已有缓存数据（避免重连瞬间清空持仓与事件水合）；仅切换账本且失败时清空旧账本缓存
  if (switchedBook) {
    holdingShock.value = null
  }
  if (res.offline) {
    shockStatus.value = 'offline'
    shockOfflineReason.value = res.reason
    return
  }
  shockStatus.value = 'error'
}

async function loadLhbSeats(force = false) {
  const seq = ++seatSeq
  seatStatus.value = 'loading'
  seatOfflineReason.value = ''
  // 全量拉取四维席位并在客户端按 seatTagFilter 过滤，同步并行拉取 60 日 T+5 席位统计以统一口径
  const [res, statsRes] = await Promise.all([
    reachability.settle(
      () =>
        listLhbSeatProfiles({
          limit: 120,
        }),
      {
        timeoutMs: SETTLE_TIMEOUT_MS,
        fastFailIfOffline: !force,
        signal: unmountCtrl.signal,
      },
    ),
    typeof getSeatStats === 'function'
      ? reachability.settle((signal) => getSeatStats('', 50, { signal }), {
          timeoutMs: SETTLE_TIMEOUT_MS,
          fastFailIfOffline: !force,
          signal: unmountCtrl.signal,
        })
      : Promise.resolve({ ok: false as const, status: 'error' as const, data: null, offline: false, timedOut: false, error: null, reason: '' }),
  ])
  if (seq !== seatSeq) return
  if (res.ok) {
    lhbSeatStats.value = statsRes.ok && statsRes.data.found ? statsRes.data : null
    lhbSeats.value = res.data.items
    seatStatus.value = 'ready'
    return
  }
  if (res.offline) {
    seatStatus.value = 'offline'
    seatOfflineReason.value = res.reason
    return
  }
  seatStatus.value = 'error'
}

async function loadImpactToday(force = false) {
  const seq = ++impactSeq
  impactTodayLoading.value = true
  const res = await reachability.settle(
    (signal) => getImpactToday({ book: shockBook.value, asOf: activeAsOfIso.value || undefined, signal }),
    { timeoutMs: SETTLE_TIMEOUT_MS, fastFailIfOffline: !force, signal: unmountCtrl.signal },
  )
  if (seq !== impactSeq) return
  impactTodayLoading.value = false
  if (res.ok) {
    impactToday.value = res.data
    impactTodayError.value = ''
    return
  }
  // 保留上一次的结果，界面标「旧数据」
  impactTodayError.value = res.offline ? res.reason : '接口返回错误'
}

async function loadImpactCalibration(force = false) {
  const seq = ++calibrationSeq
  calibrationLoading.value = true
  const res = await reachability.settle((signal) => getImpactCalibration({ signal }), {
    timeoutMs: SETTLE_TIMEOUT_MS,
    fastFailIfOffline: !force,
    signal: unmountCtrl.signal,
  })
  if (seq !== calibrationSeq) return
  calibrationLoading.value = false
  if (res.ok) {
    impactCalibration.value = res.data
    calibrationError.value = ''
    return
  }
  calibrationError.value = res.offline ? res.reason : '接口返回错误'
}

function explainImpact(profileId: number | null | undefined, title = '') {
  if (profileId == null) return
  explainEvent.value = { id: profileId, title }
  explainOpen.value = true
}

function onExplainInspect(symbol: string) {
  explainOpen.value = false
  inspectSymbolInTrack(symbol)
}

async function refreshCausalWorkbench(force = false) {
  error.value = ''
  const seq = ++radarSeq
  void loadImpactToday(force)
  void loadImpactCalibration(force)
  // 全部 5 路请求并行起飞（立置 radarStatus='loading'，杜绝先闪空态再加载瀑布）
  const [narrativesRes] = await Promise.allSettled([
    fetchNarrativesList(seq, force),
    loadHoldingShock(undefined, force),
    loadCausalGraph(undefined, force),
    loadPolicyDiffs(force),
    loadLhbSeats(force),
  ])
  if (seq !== radarSeq) return
  if (narrativesRes.status === 'fulfilled' && narrativesRes.value) {
    await hydrateProfiles(holdingShock.value, causalGraph.value)
    if (seq !== radarSeq) return
    selectDefaultRadarKey()
    radarStatus.value = 'ready'
    if (selectedProfile.value?.id != null) {
      void loadEventStudyForProfile(selectedProfile.value.id, force)
    }
  }
  if (force) {
    void primaryLimitRef.value?.refresh?.()
  }
}

/* ── 因果工作台交互回调 ──────────────────────────────────────────────────── */

async function onSelectRadarItem(item: NarrativeRadarItem) {
  clearGraph()
  const seq = graphSeq
  graphStatus.value = 'loading'
  graphOverview.value = false
  graphScopeMode.value = 'focus'
  selectedRadarKey.value = item.key
  selectedNodeKey.value = ''
  selectedGraphEdge.value = null
  selectedGraphPath.value = null
  selectedCarHorizon.value = null
  const targetId = item.profileId ?? item.clusterId
  const idType: EventIdType = item.profileId != null ? 'profile' : 'cluster'
  if (!item.profile && targetId != null && targetId > 0) {
    const res = await reachability.settle((signal) => getEventImpact(targetId, { asOf: activeAsOfIso.value, idType, signal }), {
      timeoutMs: 2500,
      fastFailIfOffline: true,
      signal: unmountCtrl.signal,
    })
    // 防快速切换竞态：若用户已点选其他叙事，忽略过期响应
    if (seq !== graphSeq || selectedRadarKey.value !== item.key) return
    if (res.ok && profileBelongsToItem(res.data, item)) {
      indexProfile(res.data, item.key)
    }
  }
  if (selectedRadarKey.value !== item.key) return
  if (selectedProfile.value?.id != null) {
    void loadEventStudyForProfile(selectedProfile.value.id)
  }
  const rootHint = selectedProfile.value?.propagations.find((hit) => hit.causalPath[0]?.srcKey)?.causalPath[0]?.srcKey
  if (rootHint) {
    await loadCausalGraph(rootHint)
  } else {
    graphStatus.value = 'ready'
    graphIssue.value = '该叙事暂无有效传导节点'
  }
}

/** 按需懒生成 9 维事件画像与因果传导路径（仅由用户显式触发，绝不误用于非法校准）。 */
async function onGenerateNarrativeProfile(item: NarrativeRadarItem) {
  if (activeAsOfIso.value || auth.isViewer() || generatingKey.value) return
  generatingKey.value = item.key
  try {
    const res = await reachability.settle(
      (signal) =>
        analyzeEventImpact(
          {
            title: item.title,
            thread_key: item.threadKey || undefined,
            cluster_id: item.clusterId != null && item.clusterId > 0 ? item.clusterId : undefined,
          },
          { signal },
        ),
      {
        timeoutMs: 4000,
        fastFailIfOffline: false,
        signal: unmountCtrl.signal,
      },
    )
    if (!res.ok) {
      toast.error('事件画像生成失败', res.reason)
      return
    }
    if (activeAsOfIso.value) return
    indexProfile(res.data, item.key)
    selectedRadarKey.value = item.key
    toast.success('事件画像已生成', item.title)
    if (res.data.id != null) {
      void loadEventStudyForProfile(res.data.id, true)
    }
    await onSelectRadarItem({ ...item, profile: res.data })
  } finally {
    generatingKey.value = ''
  }
}

async function onCalibrateNarrative(payload: { item: NarrativeRadarItem; preset: CalibrationPresetKey }) {
  if (activeAsOfIso.value || auth.isViewer()) return
  const { item, preset } = payload
  const presetSpec = CALIBRATION_PRESETS[preset]
  let targetId = item.profileId != null && item.profileId > 0 ? item.profileId : null
  let idType: EventIdType = 'profile'
  const validClusterId = item.clusterId != null && item.clusterId > 0 ? item.clusterId : null
  if (targetId === null && validClusterId === null) {
    toast.warn('当前叙事尚无事件画像编号', '仅已入库事件簇（含画像/事件编号）支持人工校准。')
    return
  }
  calibratingKey.value = item.key
  try {
    if (targetId === null && validClusterId !== null) {
      const created = await analyzeEventImpact({
        cluster_id: validClusterId,
        title: item.title,
        thread_key: item.threadKey || undefined,
      })
      indexProfile(created, profileBelongsToItem(created, item) ? item.key : undefined)
      targetId = created.id ?? created.clusterId ?? validClusterId
      if (created.id == null) idType = 'cluster'
    }
    const updated = await calibrateEventImpact(targetId!, presetSpec.buildRequest(auth.operatorName), { idType })
    indexProfile(updated, profileBelongsToItem(updated, item) ? item.key : undefined)
    toast.success(`已校准：${presetSpec.shortLabel}`, item.title)
    void loadHoldingShock()
  } catch (err) {
    toast.error('校准失败', messageOf(err))
  } finally {
    calibratingKey.value = ''
  }
}

async function onOverrideGraphEdge(payload: { edge: CausalEdge; patch: EdgeOverrideRequest }) {
  if (activeAsOfIso.value || auth.isViewer()) {
    toast.warn('只读权限无法修改因果边')
    return
  }
  const seq = graphSeq
  const { edge, patch } = payload
  if (edge.id == null) {
    toast.warn('当前传导边缺少持久编号，无法覆写')
    return
  }
  try {
    const updated = await overrideCausalEdge(edge.id, {
      ...patch,
      actor: auth.operatorName || undefined,
    })
    if (seq !== graphSeq) return
    const exists = causalGraph.value.edges.some((e) => e.id === updated.id)
    const nextEdges = exists
      ? causalGraph.value.edges.map((e) => (e.id === updated.id ? updated : e))
      : [...causalGraph.value.edges, updated]
    causalGraph.value = {
      ...causalGraph.value,
      edges: nextEdges,
    }
    const actionText = patch.disable === true ? '已禁用传导边' : patch.disable === false ? '已重新启用传导边' : `已调整权重至 ${updated.weight?.toFixed(2) ?? '—'}`
    toast.success(actionText, `${edge.srcName || edge.srcKey} → ${edge.dstName || edge.dstKey}`)
    void loadHoldingShock()
  } catch (err) {
    toast.error('图谱边覆写失败', messageOf(err))
  }
}

function onSelectGraphNode(node: CausalNode) {
  selectedNodeKey.value = node.nodeKey || (node.id != null ? String(node.id) : '')
  selectedGraphEdge.value = null
  const code = normalizeCode(node.nodeKey)
  if (code && /^\d{6}\.(SH|SZ|BJ)$/.test(code)) {
    codeInput.value = code
    symbolStore.setSymbol(code, 'intel-hub')
  }
}

function onSelectGraphEdge(edge: CausalEdge) {
  selectedGraphEdge.value = edge
  if (edge.dstKey) selectedNodeKey.value = edge.dstKey
}

function onSelectGraphPath(detail: CausalPathSelection) {
  selectedGraphPath.value = detail
  if (detail.kind === 'node' && detail.node) {
    selectedNodeKey.value = detail.node.nodeKey || (detail.node.id != null ? String(detail.node.id) : '')
    selectedGraphEdge.value = null
  } else if (detail.kind === 'edge' && detail.edge) {
    selectedGraphEdge.value = detail.edge
    if (detail.edge.dstKey) selectedNodeKey.value = detail.edge.dstKey
  }
}

function clearGraphInspection() {
  selectedNodeKey.value = ''
  selectedGraphEdge.value = null
  selectedGraphPath.value = null
}

function onSelectCarHorizon(horizon: CarHorizonKey) {
  selectedCarHorizon.value = selectedCarHorizon.value === horizon ? null : horizon
}

function onPitChange(val: string | number) {
  pitLookbackDays.value = String(val ?? '')
  ++studySeq
  ++minefieldSeq
  selectedRadarKey.value = ''
  selectedCarHorizon.value = null
  narratives.value = []
  profilesByKey.value = {}
  eventStudyByProfileId.value = {}
  holdingShock.value = null
  minefieldBySymbol.value = {}
  minefieldStatus.value = 'idle'
  impactToday.value = null
  explainOpen.value = false
  graphOverview.value = false
  graphScopeMode.value = 'focus'
  void refreshCausalWorkbench(true)
}

async function onSelectShockDriver(driver: HoldingShockDriver) {
  activeMode.value = 'causal'
  const match =
    radarItems.value.find(
      (it) =>
        (driver.profileId != null && it.profileId === driver.profileId) ||
        (driver.clusterId != null && it.clusterId === driver.clusterId) ||
        (driver.eventTitle && it.title === driver.eventTitle) ||
        (driver.taxonomyCode && it.taxonomyCode === driver.taxonomyCode),
    ) ?? null
  if (match) {
    await onSelectRadarItem(match)
  } else if (driver.profileId != null && driver.profileId > 0) {
    const res = await reachability.settle(() => getEventImpact(driver.profileId!, { asOf: activeAsOfIso.value, idType: 'profile' }), {
      timeoutMs: 2500,
      fastFailIfOffline: true,
    })
    if (res.ok) {
      indexProfile(res.data)
      const created = radarItems.value.find((it) => it.profileId === res.data.id)
      if (created) await onSelectRadarItem(created)
    }
  }
  if (driver.targetNodeName) {
    const node = effectiveGraph.value.nodes.find(
      (n) => n.name === driver.targetNodeName || n.nodeKey === driver.targetNodeName,
    )
    if (node) onSelectGraphNode(node)
  }
}

function onHopLimitChange(hops: CausalHopLimit) {
  graphMaxHops.value = hops
  void loadCausalGraph(graphRoot.value || undefined)
}

async function onRunPolicyDiff(req: PolicyDiffRequest) {
  if (auth.isViewer()) return
  policySubmitting.value = true
  try {
    const created = await runPolicyDiff(req)
    policyDiffs.value = [created, ...policyDiffs.value]
    toast.success('政策语义比对已完成', `新增 ${created.addedPhrases.length} · 删去 ${created.removedPhrases.length}`)
  } catch (err) {
    toast.error('政策比对失败', messageOf(err))
  } finally {
    policySubmitting.value = false
  }
}

function onBookChange(book: string) {
  shockBook.value = book
  void loadHoldingShock(book)
  void loadImpactToday()
}

function onSeatTagChange(tag: LhbSeatTag | '') {
  seatTagFilter.value = tag
}

function drillToCommand(symbol: string) {
  const code = validateSymbol(symbol)
  if (!code) return
  codeInput.value = code
  symbolStore.setSymbol(code, 'intel-hub')
  emit('inspect-symbol', code)
  emit('navigate', 'command')
  getShellBridge().openSymbol?.(code, { source: 'intel-hub' })
}

function stageToCommand(payload: { symbol: string; side?: 'buy' | 'sell'; price?: number | null; autoExecute?: false }) {
  const code = normalizeCode(payload.symbol) || payload.symbol
  if (!code) return
  codeInput.value = code
  symbolStore.setSymbol(code, 'intel-hub')
  emit('inspect-symbol', code)
  emit('navigate', 'command')
  getShellBridge().openSymbol?.(code, { source: 'intel-hub' })
  void nextTick(() => {
    window.dispatchEvent(
      new CustomEvent('nt:cockpit-order', {
        detail: {
          side: payload.side ?? 'buy',
          symbol: code,
          price: payload.price ?? undefined,
          autoExecute: false,
        },
      }),
    )
  })
}

function inspectSymbolInTrack(symbol: string) {
  const code = validateSymbol(symbol)
  if (!code) return
  codeInput.value = code
  activeMode.value = 'track'
  if (trackLoaded) void loadTrack(code)
  else ensureTrackData()
}

function openF10(symbol: string, tab: 'quote' | 'announce' = 'quote') {
  const code = validateSymbol(symbol)
  if (!code) return
  f10.openFor(code, tab)
}

/** 将选中传播标的（而非无关默认 codeInput）传入智脑事件推演上下文（autoExecute: false）。 */
function askAiAboutNarrative(item: NarrativeRadarItem) {
  const nodeCode = selectedNodeKey.value ? normalizeCode(selectedNodeKey.value) : ''
  const selectedStock = nodeCode && /^\d{6}\.(SH|SZ|BJ)$/.test(nodeCode) ? nodeCode : ''
  const propagatedStock = resolvePrimaryPropagationSymbol(item)
  const targetSymbol = selectedStock || propagatedStock
  const targets = (item.profile?.propagations ?? [])
    .slice(0, 3)
    .map((p) => p.targetName || p.targetKey)
    .filter(Boolean)
  const context = targets.length ? `${item.title}（传导目标：${targets.join('、')}）` : item.title
  aiRequest.ask('event', targetSymbol, context)
}

/** 政策语义 Diff 联动叙事雷达与因果传导图谱。 */
function onLinkPolicyToCausal(diff: PolicyDiffRecord) {
  const { rootHint, keywords } = extractPolicyLinkHints(diff)
  const matchedNarrative =
    radarItems.value.find((it) => {
      const hay = `${it.title} ${it.taxonomyCode}`.toLowerCase()
      return keywords.some((kw) => hay.includes(kw.toLowerCase()))
    }) ??
    radarItems.value.find((it) => /^(MACRO|POLICY)/i.test(it.taxonomyCode)) ??
    null

  if (matchedNarrative) {
    void onSelectRadarItem(matchedNarrative)
  }
  if (rootHint) {
    void loadCausalGraph(rootHint)
  }
  toast.info('已联动叙事与因果图谱', derivePolicyDocTitle(diff))
}

/** 将政策通稿语义 Diff 交给智脑深度解读（仅解读，绝不自动交易）。 */
function askAiAboutPolicyDiff(diff: PolicyDiffRecord) {
  const title = derivePolicyDocTitle(diff)
  const deltaMeta = classifyPolicyDelta(diff.hawkishDovishDelta)
  const parts = [title]
  if (deltaMeta) parts.push(`立场变化：${deltaMeta.text}`)
  if (diff.addedPhrases.length) parts.push(`新增：${diff.addedPhrases.slice(0, 4).join('、')}`)
  if (diff.removedPhrases.length) parts.push(`删去：${diff.removedPhrases.slice(0, 4).join('、')}`)
  if (diff.pathSurpriseNote) parts.push(diff.pathSurpriseNote)
  aiRequest.ask('event', '', parts.join('；'))
}

function askAiAboutHolding(item: HoldingShockItem) {
  const drvText = item.drivers
    .slice(0, 2)
    .map((d) => d.eventTitle)
    .filter(Boolean)
    .join('；')
  aiRequest.ask('event', item.symbol, drvText || `${item.symbol} 持仓事件冲击 ${item.netShockScore ?? '—'}`)
}

function handleDiagnosticClick(alert: DiagnosticAlert) {
  alertsModalOpen.value = false
  if (alert.targetKey) {
    const hit = radarItems.value.find((it) => it.key === alert.targetKey)
    if (hit) {
      activeMode.value = 'causal'
      void onSelectRadarItem(hit)
    }
  } else if (alert.f10Tab && alert.symbol) {
    openF10(alert.symbol, alert.f10Tab)
  } else if (alert.symbol) {
    inspectSymbolInTrack(alert.symbol)
  } else if (alert.seatTag) {
    activeMode.value = 'causal'
    onSeatTagChange(alert.seatTag)
  }
}

function diagnosticCategoryLabel(cat: DiagnosticAlert['category']): string {
  switch (cat) {
    case 'leakage':
      return '泄密预警'
    case 'seat':
      return '席位陷阱'
    case 'regulatory':
      return '监管异动'
    case 'minefield':
      return '公告排雷'
    case 'calendar':
      return '近30日日历'
    default:
      return '持仓冲击'
  }
}

function diagnosticCategoryTone(cat: DiagnosticAlert['category']): 'danger' | 'warn' {
  return cat === 'leakage' || cat === 'seat' || cat === 'regulatory' || cat === 'minefield' ? 'danger' : 'warn'
}

/* ── 价格追踪与晨报逻辑（完整保留） ─────────────────────────────────────── */

interface IntelClusterGroup {
  kind: string
  label: string
  items: IntelItem[]
  avgSentiment: number | null
}

const clusters = computed<IntelClusterGroup[]>(() => {
  const map = new Map<string, IntelItem[]>()
  for (const item of intel.value) {
    const key = (item.kind || 'general').toLowerCase()
    const bucket = map.get(key)
    if (bucket) bucket.push(item)
    else map.set(key, [item])
  }
  return [...map.entries()]
    .map(([kind, list]) => {
      const sents = list.map((x) => x.sentiment).filter((n): n is number => n != null)
      const avg = sents.length ? sents.reduce((a, b) => a + b, 0) / sents.length : null
      return { kind, label: intelKindLabel(kind), items: list, avgSentiment: avg }
    })
    .sort((a, b) => b.items.length - a.items.length)
})

const topWords = computed(() => words.value.slice(0, 10))
function wordValue(w: HotWord): number | null {
  return w.score != null ? w.score : (w.count ?? null)
}
const wordMax = computed(() => Math.max(1, ...topWords.value.map((w) => wordValue(w) ?? 0)))
const WORD_BUCKETS = 6
const prevEmpty = computed(() => topWords.value.every((w) => !w.prevCount))
function wordTrend(w: HotWord): { text: string; tone: string } | null {
  if (w.count == null || w.prevCount == null || prevEmpty.value) return null
  if (w.prevCount === 0) return w.count > 0 ? { text: '新', tone: 'nd-tag--warn' } : null
  const r = w.count / w.prevCount
  if (r >= 1.5) return { text: `×${r.toFixed(1)}`, tone: 'nd-tag--up' }
  if (r <= 0.67) return { text: '降温', tone: '' }
  return null
}
function tierTone(tier: string | undefined): string {
  return tier === 'A' ? 'nd-tag--accent' : ''
}
function verdictLabel(v: string): string {
  if (v === 'sourced') return '有出处'
  if (v === 'recomputed') return '重算通过'
  if (v === 'omitted') return '已略※'
  return v || '—'
}

async function loadBriefing(force = false) {
  const res = await reachability.settle(() => getBriefing(''), {
    timeoutMs: SETTLE_TIMEOUT_MS,
    fastFailIfOffline: !force,
    signal: unmountCtrl.signal,
  })
  if (unmountCtrl.signal.aborted) return
  briefing.value = res.ok ? res.data : null
  briefingFailed.value = !res.ok
}

async function generateBriefing() {
  if (auth.isViewer()) return
  briefingBusy.value = true
  error.value = ''
  try {
    briefing.value = await runBriefing({})
    briefingFailed.value = false
  } catch (err) {
    error.value = messageOf(err)
  } finally {
    briefingBusy.value = false
  }
}

async function loadTrack(rawCode?: string, force = false) {
  const code = validateSymbol(rawCode ?? codeInput.value)
  if (!code) return
  const seq = ++trackSeq
  codeInput.value = code
  trackBusy.value = true
  trackStatus.value = 'loading'
  trackOfflineReason.value = ''
  error.value = ''
  const [barRes, tlRes] = await Promise.all([
    reachability.settle((signal) => getBars(code, '1d', { limit: 40 }, { signal }), {
      timeoutMs: SETTLE_TIMEOUT_MS,
      fastFailIfOffline: !force,
      signal: unmountCtrl.signal,
    }),
    reachability.settle((signal) => timeline(code, { signal }), {
      timeoutMs: SETTLE_TIMEOUT_MS,
      fastFailIfOffline: !force,
      signal: unmountCtrl.signal,
    }),
  ])
  if (seq !== trackSeq || unmountCtrl.signal.aborted) return
  trackedCode.value = code
  bars.value = barRes.ok ? barRes.data : []
  intelFailed.value = !tlRes.ok
  if (tlRes.ok) {
    intel.value = tlRes.data.items
    intelSentiment.value = tlRes.data.sentiment
  } else {
    intel.value = []
    intelSentiment.value = null
  }
  if (!barRes.ok && !tlRes.ok) {
    if (barRes.offline || tlRes.offline) {
      trackStatus.value = 'offline'
      trackOfflineReason.value = barRes.reason || tlRes.reason
    } else {
      trackStatus.value = 'error'
      error.value = '未能读取该证券的行情与情报，请核对代码后重试。'
    }
  } else {
    trackStatus.value = 'ready'
    if (codeInput.value === code && !codeInvalid.value) symbolStore.setSymbol(code, 'intel-hub')
  }
  trackBusy.value = false
}

async function loadHotWords(force = false) {
  hotWordsStatus.value = 'loading'
  const res = await reachability.settle((signal) => hotWords(WORD_BUCKETS, { signal }), {
    timeoutMs: SETTLE_TIMEOUT_MS,
    fastFailIfOffline: !force,
    signal: unmountCtrl.signal,
  })
  if (unmountCtrl.signal.aborted) return
  if (res.ok) {
    words.value = res.data
    hotWordsStatus.value = 'ready'
    return
  }
  words.value = []
  hotWordsStatus.value = res.offline ? 'offline' : 'error'
}

function refreshTrackWorkbench(force = true) {
  trackLoaded = true
  void loadBriefing(force)
  void loadHotWords(force)
  void loadTrack(codeInput.value, force)
  void trackMineRef.value?.refresh?.()
  void trackLimitRef.value?.refresh?.()
  void trackCalRef.value?.refresh?.()
  void trackSeatRef.value?.refresh?.()
}

function ensureTrackData() {
  if (trackLoaded) return
  trackLoaded = true
  void loadBriefing(false)
  void loadHotWords(false)
  void loadTrack(codeInput.value, false)
}

watch(activeMode, (mode) => {
  if (mode === 'track') ensureTrackData()
})

watch(
  () => symbolStore.code,
  (next) => {
    if (next && next !== codeInput.value) {
      codeInput.value = next
      if (activeMode.value === 'track') void loadTrack(next)
    }
  },
)

onMounted(() => {
  void refreshCausalWorkbench()
})

onBeforeUnmount(() => {
  unmountCtrl.abort()
})
</script>

<template>
  <div class="intel-hub">
    <!-- 顶部单行内联工作台工具栏（AGENTS §6 #19/#21） -->
    <header class="hub-bar" aria-label="情报工作台工具栏">
      <div class="hub-bar__left">
        <NtSegmented
          :model-value="activeMode"
          :options="WORKSPACE_MODES"
          size="sm"
          @update:model-value="activeMode = $event === 'track' ? 'track' : 'causal'"
        />
        <NtHint
          text="三栏高密度事件驱动与席位生态终端：左栏叙事冲击雷达与政策语义 Diff，中栏 1–3 跳因果传导图谱与龙虎榜四维席位生态，右栏历史事件 CAR 箱线图与持仓冲击透视；切换「价格追踪与晨报」可查看个股 K 线事件锚点与每日智脑晨报。"
        />
        <div v-if="activeMode === 'causal' && anyPanelOffline" class="hub-conn" role="status">
          <NtBadge tone="warn" dot :title="offlineSummaryTooltip">
            {{ offlineSummaryText }}
          </NtBadge>
          <NtButton
            size="sm"
            variant="quiet"
            class="hub-reconnect-btn"
            :loading="anyFeedLoading"
            @click="refreshCausalWorkbench(true)"
          >
            全部重连
          </NtButton>
        </div>
        <NtSelect
          v-if="activeMode === 'causal'"
          :model-value="pitLookbackDays"
          :options="PIT_OPTIONS"
          class="hub-pit-select"
          aria-label="双时态 PIT 视点"
          @update:model-value="onPitChange"
        />
      </div>

      <div class="hub-bar__right">
        <button
          v-if="diagnosticAlerts.length"
          type="button"
          class="hub-alert-btn"
          :aria-label="`查看 ${diagnosticAlerts.length} 条情报风险预警`"
          @click="alertsModalOpen = true"
        >
          <NtIcon name="warning" :size="14" />
          <span>预警</span>
          <span class="mono">{{ diagnosticAlerts.length }}</span>
        </button>

        <form class="hub-code-form" @submit.prevent="inspectSymbolInTrack(codeInput)">
          <NtInput ref="codeField" v-model="codeInput" :invalid="codeInvalid" placeholder="600519.SH" mono aria-label="证券代码" />
          <NtButton size="sm" variant="primary" :loading="trackBusy" @click="inspectSymbolInTrack(codeInput)">
            追踪
          </NtButton>
          <NtButton size="sm" variant="quiet" @click="drillToCommand(codeInput)">作战</NtButton>
          <NtButton size="sm" variant="quiet" @click="openF10(codeInput)">全景</NtButton>
          <NtButton
            size="sm"
            variant="quiet"
            :aria-label="activeMode === 'causal' ? '刷新因果情报工作台' : '刷新价格追踪与晨报'"
            :title="activeMode === 'causal' ? '刷新因果情报工作台' : '刷新价格追踪与晨报'"
            :loading="activeMode === 'causal' ? (radarLoading || graphLoading || shockLoading || seatLoading) : trackBusy"
            @click="activeMode === 'causal' ? refreshCausalWorkbench(true) : refreshTrackWorkbench(true)"
          >
            <NtIcon name="refresh" :size="14" />
          </NtButton>
        </form>
      </div>
    </header>

    <div v-if="codeInvalid" class="hub-error" role="alert">请输入六位证券代码，例如 600519 或 600519.SH。</div>
    <div v-else-if="error" class="hub-error" role="alert">
      <NtErrorGuide :error="error" />
    </div>

    <!-- 主模式：三栏高密度 Bento 事件驱动与席位生态终端 + A股连板梯队/炸板池主雷达 -->
    <template v-if="activeMode === 'causal'">
      <!-- 先回答「今天什么在影响市场、影响到我什么」，再给图谱与明细 -->
      <MarketImpactBar
        :today="impactToday"
        :loading="impactTodayLoading"
        :error="impactTodayError"
        @refresh="loadImpactToday(true)"
        @select-event="explainImpact($event.profileId, $event.title)"
      />
      <div class="impact-row">
        <ImpactTargetsCard
          v-if="impactToday"
          :today="impactToday"
          @select-event="explainImpact($event.profileId, $event.title)"
          @inspect-symbol="inspectSymbolInTrack"
        />
        <ImpactScorecard :report="impactCalibration" :loading="calibrationLoading" :error="calibrationError" @retry="loadImpactCalibration(true)" />
      </div>

      <div class="bento-grid" aria-label="三栏因果情报与席位生态工作台">
        <!-- 左栏：上 叙事线程冲击雷达 / 下 政策语义 Diff 引擎 -->
        <div class="bento-col bento-col--left">
          <NarrativeRadarPanel
            :items="radarItems"
            :selected-key="selectedRadarItem?.key || ''"
            :sort-mode="radarSort"
            :loading="radarLoading"
            :offline="radarStatus === 'offline'"
            :failed="radarStatus === 'error'"
            :offline-reason="radarOfflineReason"
            :calibrating-key="calibratingKey"
            :generating-key="generatingKey"
            :readonly="auth.isViewer() || !!activeAsOfIso"
            @select="onSelectRadarItem"
            @clear-selection="clearRadarSelection"
            @update:sort-mode="radarSort = $event"
            @calibrate="onCalibrateNarrative"
            @generate-profile="onGenerateNarrativeProfile"
            @ask-ai="askAiAboutNarrative"
            @explain="explainImpact($event.profile?.id ?? $event.profileId, $event.title)"
            @refresh="loadNarrativesAndProfiles(true)"
            @retry="refreshCausalWorkbench(true)"
          />

          <PolicySemanticDiffCard
            :diffs="policyDiffs"
            :loading="policyLoading"
            :offline="policyStatus === 'offline'"
            :failed="policyStatus === 'error'"
            :offline-reason="policyOfflineReason"
            :submitting="policySubmitting"
            :readonly="auth.isViewer()"
            @run-diff="onRunPolicyDiff"
            @link-causal="onLinkPolicyToCausal"
            @ask-ai="askAiAboutPolicyDiff"
            @retry="refreshCausalWorkbench(true)"
          />
        </div>

        <!-- 中栏：上 1–3 跳因果传导图谱 / 下 龙虎榜四维席位生态画像表 -->
        <div class="bento-col bento-col--center">
          <div class="bento-slot bento-slot--graph">
            <section
              v-if="graphStatus === 'offline' && !effectiveGraph.nodes.length"
              class="offline-panel"
              aria-label="因果传导图谱"
            >
              <header class="offline-panel__head nt-card-head">
                <div class="offline-panel__title-wrap">
                  <h2 class="offline-panel__title">因果传导图谱</h2>
                  <NtHint text="展示事件 1–3 跳因果传导路径：红边=受益、绿边=受损、紫边=外溢。右键边支持人工覆写。" />
                  <NtBadge tone="warn" dot>离线</NtBadge>
                </div>
                <span class="offline-panel__meta mono">节点 — · 边 — · {{ graphMaxHops }}跳</span>
              </header>
              <div class="bento-offline-slot offline-panel__body" role="status">
                <span class="bento-offline-slot__title">暂无数据 · 离线</span>
                <span class="bento-offline-slot__meta">{{ graphOfflineReason || '后端因果图谱服务离线，无法拉取 1–3 跳传导拓扑' }}</span>
              </div>
            </section>

            <section
              v-else-if="graphIssue || (graphStatus === 'ready' && !effectiveGraph.nodes.length)"
              class="offline-panel"
              aria-label="因果传导图谱空态"
            >
              <header class="offline-panel__head nt-card-head">
                <div class="offline-panel__title-wrap">
                  <h2 class="offline-panel__title">因果传导图谱</h2>
                  <NtHint text="展示事件 1–3 跳因果传导路径：红边=受益、绿边=受损、紫边=外溢。尚未写入种子节点时可一键初始化。" />
                </div>
                <span class="offline-panel__meta mono">0 节点 · {{ graphMaxHops }}跳</span>
              </header>
              <div v-if="graphIssue" class="bento-offline-slot offline-panel__body" :role="graphStatus === 'error' ? 'alert' : 'status'">
                <span class="bento-offline-slot__title">{{ graphIssue }}</span>
                <span v-if="activeNarrativeTitle && !graphOverview" class="graph-focus-strip" :title="activeNarrativeTitle">
                  <span class="graph-focus-strip__v">{{ activeNarrativeTitle }}</span>
                </span>
                <NtButton v-if="graphStatus === 'error'" size="sm" @click="loadCausalGraph(graphRoot, true)">重试</NtButton>
                <NtButton v-if="!graphOverview && activeNarrativeTitle" size="sm" @click="showGraphOverview">查看全图</NtButton>
              </div>
              <div v-else class="bento-offline-slot offline-panel__body" role="status">
                <span class="bento-offline-slot__title">因果传导图谱尚未初始化</span>
                <span class="bento-offline-slot__meta">点击下方按钮写入 A 股宏观/板块/龙头种子因果拓扑，即可展开 1–3 跳传导推演。</span>
                <NtButton
                  v-if="!auth.isViewer()"
                  size="sm"
                  variant="primary"
                  class="seed-graph-btn"
                  :loading="seedingGraph"
                  @click="onSeedCausalGraph"
                >
                  初始化种子图谱
                </NtButton>
              </div>
            </section>

            <div v-else class="graph-shell">
              <NtCausalGraph
                class="bento-viz"
                title="因果传导图谱"
                :nodes="effectiveGraph.nodes"
                :edges="effectiveGraph.edges"
                :propagations="effectiveGraph.propagations"
                :root-key="effectiveGraph.rootKey"
                :selected-node-key="selectedNodeKey"
                :max-hops="graphMaxHops"
                :readonly="auth.isViewer() || !!activeAsOfIso"
                :loading="graphLoading && !effectiveGraph.nodes.length"
                height="100%"
                @select-node="onSelectGraphNode"
                @select-edge="onSelectGraphEdge"
                @select-path="onSelectGraphPath"
                @override-edge="onOverrideGraphEdge"
                @update:max-hops="onHopLimitChange"
              />
              <div
                v-if="activeNarrativeTitle || effectiveGraph.hasIsolatedSeeds || graphStatus === 'offline'"
                class="graph-focus-strip"
                :title="graphOverview ? '全量图谱' : activeNarrativeTitle"
              >
                <span class="graph-focus-strip__k">{{ graphOverview || (!graphRoot && !selectedProfile?.propagations.length) ? '全量图谱' : '当前焦点' }}</span>
                <span class="graph-focus-strip__v">{{ graphOverview ? '种子传导图谱' : activeNarrativeTitle || '种子传导图谱' }}</span>
                <NtBadge v-if="graphStatus === 'offline'" tone="warn" dot>离线缓存</NtBadge>
                <button
                  v-if="effectiveGraph.hasIsolatedSeeds"
                  type="button"
                  class="graph-scope-btn"
                  @click="graphScopeMode = graphScopeMode === 'focus' ? 'all' : 'focus'"
                >
                  {{ graphScopeMode === 'focus' ? '全量图谱' : '聚焦子图' }}
                </button>
              </div>
              <div v-if="inspectedCausalPath" class="graph-inspector mono" role="region" aria-label="因果路径检视器">
                <span class="graph-inspector__chain" :title="inspectedCausalPath.chainText">
                  {{ inspectedCausalPath.chainText }}
                </span>
                <span class="graph-inspector__kv">权 {{ inspectedCausalPath.cumWeightText }}</span>
                <span class="graph-inspector__kv">滞 {{ inspectedCausalPath.lagText }}</span>
                <span class="graph-inspector__kv">T1 {{ inspectedCausalPath.carT1 }}</span>
                <span class="graph-inspector__kv">T5 {{ inspectedCausalPath.carT5 }}</span>
                <span class="graph-inspector__kv">T20 {{ inspectedCausalPath.carT20 }}</span>
                <button
                  v-if="inspectedCausalPath.stockCode"
                  type="button"
                  class="graph-inspector__act"
                  @click="drillToCommand(inspectedCausalPath.stockCode)"
                >
                  作战
                </button>
                <button
                  v-if="inspectedCausalPath.stockCode"
                  type="button"
                  class="graph-inspector__act"
                  @click="inspectSymbolInTrack(inspectedCausalPath.stockCode)"
                >
                  K线
                </button>
                <button
                  type="button"
                  class="graph-inspector__close"
                  aria-label="关闭路径检视"
                  @click="clearGraphInspection"
                >
                  ×
                </button>
              </div>
            </div>
          </div>

          <LhbSeatEcologyCard
            :items="unifiedLhbSeats"
            :active-tag="seatTagFilter"
            :trade-date="lhbTradeDate"
            :loading="seatLoading"
            :offline="seatStatus === 'offline'"
            :failed="seatStatus === 'error'"
            :offline-reason="seatOfflineReason"
            @update:active-tag="onSeatTagChange"
            @select-seat="showSeat($event, '累计席位画像')"
            @inspect-symbol="drillToCommand"
            @refresh="loadLhbSeats(true)"
            @retry="refreshCausalWorkbench(true)"
          />
        </div>

        <!-- 右栏：上 历史事件 CAR 分布 / 下 持仓事件冲击透视 -->
        <div class="bento-col bento-col--right">
          <div class="bento-slot bento-slot--car">
            <section
              v-if="radarStatus === 'offline' && !selectedProfile"
              class="offline-panel"
              aria-label="历史事件 CAR 分布"
            >
              <header class="offline-panel__head nt-card-head">
                <div class="offline-panel__title-wrap">
                  <h2 class="offline-panel__title">历史事件 CAR 分布</h2>
                  <NtHint text="基于 pgvector 召回相似历史事件计算 T+1 / T+5 / T+20 累计超额收益分布与胜率，样本 N<3 强制守卫。" />
                  <NtBadge tone="warn" dot>离线</NtBadge>
                </div>
                <span class="offline-panel__meta mono">样本 N=—</span>
              </header>
              <div class="car-offline-kpis mono">
                <div class="car-offline-kpi"><span>T+1</span><strong><NtMissing label="—" /></strong></div>
                <div class="car-offline-kpi"><span>T+5</span><strong><NtMissing label="—" /></strong></div>
                <div class="car-offline-kpi"><span>T+20</span><strong><NtMissing label="—" /></strong></div>
              </div>
              <div class="bento-offline-slot offline-panel__body" role="status">
                <span class="bento-offline-slot__title">暂无数据 · 离线</span>
                <span class="bento-offline-slot__meta">{{ radarOfflineReason || '后端事件研究服务离线 · 胜率 —' }}</span>
              </div>
            </section>

            <div v-else class="car-shell">
              <NtCarBoxplot
                class="bento-viz"
                :study="carStudyForChart"
                title="历史事件 CAR 分布"
                height="100%"
                :loading="radarLoading && !selectedProfile"
                @select-horizon="onSelectCarHorizon"
              />
              <div
                v-if="selectedHorizonSummary || parametricSummary || radarStatus === 'offline'"
                class="car-horizon-strip mono"
                role="region"
                aria-label="CAR 窗口细项与参数显著性"
              >
                <template v-if="selectedHorizonSummary">
                  <span class="car-horizon-strip__tag">{{ selectedHorizonSummary.label }}</span>
                  <span>N={{ selectedHorizonSummary.sampleN ?? '—' }}</span>
                  <span>IQR {{ selectedHorizonSummary.iqrSpread }}</span>
                  <span>胜 {{ selectedHorizonSummary.winRateText }}</span>
                  <span title="盈亏非对称比 |P75 / P25|">非对称 {{ selectedHorizonSummary.asymmetry }}</span>
                  <span v-if="selectedHorizonSummary.tStatText !== '—'">t={{ selectedHorizonSummary.tStatText }}</span>
                  <span v-if="selectedHorizonSummary.pValueText !== '—'" :class="{ 'is-sig': selectedHorizonSummary.significant }">
                    p={{ selectedHorizonSummary.pValueText }}
                  </span>
                  <span v-if="selectedHorizonSummary.ci95Text !== '—'">95%CI {{ selectedHorizonSummary.ci95Text }}</span>
                  <span v-if="selectedHorizonSummary.nodeCarText" class="car-horizon-strip__node">
                    {{ selectedHorizonSummary.nodeName }} {{ selectedHorizonSummary.nodeCarText }}
                  </span>
                  <button
                    type="button"
                    class="graph-inspector__close"
                    aria-label="收起窗口细项"
                    @click="selectedCarHorizon = null"
                  >
                    ×
                  </button>
                </template>
                <template v-else-if="parametricSummary">
                  <span class="car-horizon-strip__tag">{{ parametricSummary.label }} 参数检验</span>
                  <span>t={{ parametricSummary.tStatText }}</span>
                  <span :class="{ 'is-sig': parametricSummary.significant }">p={{ parametricSummary.pValueText }}</span>
                  <span>95%CI {{ parametricSummary.ci95Text }}</span>
                </template>
                <NtBadge v-if="radarStatus === 'offline'" tone="warn" dot>离线缓存</NtBadge>
              </div>
            </div>
          </div>

          <HoldingShockCard
            :report="holdingShock"
            :book="shockBook"
            :loading="shockLoading"
            :offline="shockStatus === 'offline'"
            :failed="shockStatus === 'error'"
            :offline-reason="shockOfflineReason"
            :minefield-by-symbol="minefieldBySymbol"
            :minefield-status="minefieldStatus"
            :minefield-error="minefieldError"
            @update:book="onBookChange"
            @refresh="loadHoldingShock(undefined, true)"
            @retry="refreshCausalWorkbench(true)"
            @inspect-symbol="inspectSymbolInTrack"
            @drill-command="drillToCommand"
            @open-f10="openF10"
            @ask-ai="askAiAboutHolding"
            @select-driver="onSelectShockDriver"
            @explain="explainImpact($event.profileId, $event.eventTitle)"
          />
        </div>
      </div>

      <!-- 主雷达内置 A 股连板梯队 / 炸板池 / 跌停池 / 涨停题材生态带 -->
      <IntelLimitThemes
        ref="primaryLimitRef"
        default-tab="ladder"
        compact
        @inspect-symbol="drillToCommand"
        @stage-order="stageToCommand"
        @open-f10="openF10"
      />
    </template>

    <!-- 扩展模式：事件与价格 K 线锚点 + 智脑晨报 + 热词 + 日历 + 席位 -->
    <div v-else class="nd-deck nd-deck--split">
      <div class="nd-pane">
        <section class="nd-sec" aria-label="事件与价格">
          <header class="nd-sec__head">
            <h2 class="nd-sec__title">事件与价格</h2>
            <NtHint text="把多源情报锚点叠加到真实 K 线走势上，观察事件落地后量价与资金响应。" />
            <span v-if="intelSentiment != null" class="nd-sec__hint">
              综合情感 <span class="nd-mono">{{ intelSentiment.toFixed(2) }}</span>
            </span>
            <NtBadge v-if="trackStatus === 'offline'" tone="warn" dot>离线</NtBadge>
          </header>
          <div v-if="trackStatus === 'offline' && !bars.length" class="nd-blank track-offline" role="status">
            <span>暂无数据 · 离线（{{ trackOfflineReason || '后端不可达' }}）</span>
            <NtButton size="sm" variant="quiet" @click="loadTrack(codeInput, true)">重试</NtButton>
          </div>
          <div v-else class="track">
            <NtIntelPriceTrack :symbol="trackedCode" :bars="bars" :intel="intel" :loading="trackBusy" />
          </div>
        </section>

        <IntelMine ref="trackMineRef" @inspect-symbol="drillToCommand" @open-f10="openF10" />
        <IntelLimitThemes ref="trackLimitRef" default-tab="themes" @inspect-symbol="drillToCommand" @stage-order="stageToCommand" @open-f10="openF10" />

        <section class="nd-sec" aria-label="情报聚类">
          <header class="nd-sec__head">
            <h2 class="nd-sec__title">情报聚类</h2>
            <span class="nd-sec__hint">
              <span class="nd-mono">{{ trackedCode || '—' }}</span> · 共 <span class="nd-mono">{{ intel.length }}</span> 条
            </span>
          </header>
          <template v-if="clusters.length">
            <div v-for="g in clusters" :key="g.kind" class="cluster">
              <div class="cluster__head">
                <strong>{{ g.label }}</strong>
                <span class="nd-mono cluster__meta">
                  {{ g.items.length }} 条
                  <template v-if="g.avgSentiment != null">
                    · 情感
                    <span :class="g.avgSentiment > 0 ? 'up' : g.avgSentiment < 0 ? 'down' : ''">
                      {{ g.avgSentiment > 0 ? '+' : '' }}{{ g.avgSentiment.toFixed(2) }}
                    </span>
                  </template>
                </span>
              </div>
              <ul class="nd-list">
                <li v-for="it in g.items.slice(0, 4)" :key="it.id || it.title" class="nd-list__row">
                  <span class="nd-mono it-time">{{ clock(it.time) }}</span>
                  <span class="it-title">{{ it.title }}</span>
                  <span v-if="it.tier" class="nd-tag" :class="tierTone(it.tier)">
                    {{ SOURCE_TIER_LABEL[it.tier] || it.tier }}
                  </span>
                  <span
                    v-if="lagMinutes(it) != null"
                    class="nd-tag"
                    :title="`首发 ${clock(it.firstTime)} · ${it.firstSource || '来源未知'}`"
                  >
                    晚 {{ lagMinutes(it) }} 分
                  </span>
                  <span v-else-if="it.firstTime" class="nd-tag nd-tag--ok">首发</span>
                  <span class="it-src">{{ it.source || '—' }}</span>
                </li>
              </ul>
            </div>
          </template>
          <p v-else-if="intelFailed" class="nd-blank">这只证券的情报没取到，不代表没有相关消息；稍后刷新重试。</p>
          <p v-else class="nd-blank">当前证券暂无聚类情报记录。</p>
        </section>
      </div>

      <aside class="nd-pane" aria-label="智脑晨报">
        <section class="nd-sec">
          <header class="nd-sec__head">
            <h2 class="nd-sec__title nd-sec__title--ai"><span aria-hidden="true">✦</span>智脑晨报</h2>
            <span v-if="briefing" class="nd-sec__hint nd-mono">
              {{ briefing.date || '今日' }}<template v-if="briefing.createdAt"> · {{ clock(briefing.createdAt) }}</template>
            </span>
            <div class="nd-sec__meta">
              <NtAiLabel v-if="briefing && !briefing.degraded" />
              <span v-if="briefing?.degraded" class="nd-tag nd-tag--warn">模型降级</span>
              <NtButton v-if="!auth.isViewer()" size="sm" :loading="briefingBusy" @click="generateBriefing">
                生成今日简报
              </NtButton>
            </div>
          </header>
          <div v-if="briefing && (briefing.headline || briefing.marketView || briefing.reason)" class="nd-sec__body brief">
            <p v-if="briefing.headline" class="brief__headline">{{ briefing.headline }}</p>
            <p v-if="briefing.marketView" class="brief__view">{{ briefing.marketView }}</p>
            <p v-if="briefingReason" class="brief__reason">{{ briefingReason }}</p>
          </div>
          <p v-else-if="briefingFailed" class="nd-blank">晨报没取到，不代表今天没有生成；稍后刷新重试。</p>
          <p v-else class="nd-blank">今日暂无晨报（模型未配置，或还没到 08:30 定时生成）。</p>
        </section>

        <section v-if="briefingRisks.length" class="nd-sec" aria-label="风险提示">
          <header class="nd-sec__head"><h2 class="nd-sec__title">风险提示</h2></header>
          <ol class="numbered">
            <li v-for="(r, idx) in briefingRisks" :key="idx">
              <span class="nd-mono">{{ String(idx + 1).padStart(2, '0') }}</span>
              <span>{{ r }}</span>
            </li>
          </ol>
        </section>

        <section v-if="briefing?.watchlist.length" class="nd-sec" aria-label="关注池线索">
          <header class="nd-sec__head">
            <h2 class="nd-sec__title">关注池线索</h2>
            <NtHint text="点击任意关注标的，在左侧 K 线与情报聚类中加载追踪。" />
          </header>
          <ul class="nd-list">
            <li
              v-for="w in briefing.watchlist"
              :key="w.symbol"
              class="nd-list__row lead"
              role="button"
              tabindex="0"
              @click="loadTrack(w.symbol)"
              @keydown.enter.prevent="loadTrack(w.symbol)"
              @keydown.space.prevent="loadTrack(w.symbol)"
            >
              <SymbolName v-if="w.symbol" :code="w.symbol" mode="inline" :clickable="false" />
              <span class="lead__text">{{ w.reason || '—' }}</span>
            </li>
          </ul>
        </section>

        <section v-if="briefing?.positions.length" class="nd-sec" aria-label="持仓看点">
          <header class="nd-sec__head"><h2 class="nd-sec__title">持仓看点</h2></header>
          <ul class="nd-list">
            <li
              v-for="p in briefing.positions"
              :key="p.symbol"
              class="nd-list__row lead"
              role="button"
              tabindex="0"
              @click="loadTrack(p.symbol)"
              @keydown.enter.prevent="loadTrack(p.symbol)"
              @keydown.space.prevent="loadTrack(p.symbol)"
            >
              <SymbolName v-if="p.symbol" :code="p.symbol" mode="inline" :clickable="false" />
              <span class="lead__text">{{ p.view || '—' }}</span>
            </li>
          </ul>
        </section>

        <section v-if="briefing?.news.length" class="nd-sec" aria-label="高优情报">
          <header class="nd-sec__head">
            <h2 class="nd-sec__title">高优情报</h2>
            <span class="nd-sec__hint nd-mono">{{ briefing.news.length }} 条</span>
          </header>
          <ul class="nd-list">
            <li v-for="n in briefing.news.slice(0, 12)" :key="n.id || n.title" class="nd-list__row">
              <span class="nd-tag">P{{ n.importance ?? '—' }}</span>
              <button v-if="n.symbol" type="button" class="sym-link" @click="loadTrack(n.symbol)">
                <SymbolName :code="n.symbol" mode="inline" :clickable="false" />
              </button>
              <span class="it-title">{{ n.title }}</span>
            </li>
          </ul>
        </section>

        <section v-if="briefing?.evidence.length" class="nd-sec" aria-label="数字核对留痕">
          <header class="nd-sec__head">
            <h2 class="nd-sec__title">数字核对</h2>
            <NtHint text="晨报引用的全部数字逐条留痕：有出处、重算通过，或无出处已自动替换为「略※」。" />
          </header>
          <ul class="nd-list">
            <li v-for="(e, i) in briefing.evidence" :key="`${e.field}-${i}`" class="nd-list__row audit">
              <span
                class="nd-tag"
                :class="e.verdict === 'omitted' ? '' : e.verdict === 'recomputed' ? 'nd-tag--accent' : 'nd-tag--ok'"
              >
                {{ verdictLabel(e.verdict) }}
              </span>
              <span class="audit__body">
                <span class="nd-mono audit__field">E{{ i + 1 }} · {{ e.field || '指标' }} · {{ e.span || '—' }}</span>
                <span class="audit__desc">{{ e.match || '无出处，正文已替换为「（略※）」' }}</span>
              </span>
            </li>
          </ul>
        </section>

        <section class="nd-sec" aria-label="全市场热词">
          <header class="nd-sec__head">
            <h2 class="nd-sec__title">热词</h2>
            <NtHint text="近 2 小时出现的事件簇数排名。曲线把 2 小时分成 6 段（每段 20 分钟），由早到晚；×1.8 表示较前 2 小时升温，「新」表示首次出现。" />
          </header>
          <ul v-if="topWords.length" class="words">
            <li v-for="(w, i) in topWords" :key="w.type + w.target" class="words__row">
              <span class="nd-mono words__rank">{{ i + 1 }}</span>
              <span class="words__name">
                <button v-if="w.type === 'stock'" type="button" class="sym-link" @click="loadTrack(w.target)">
                  <SymbolName :code="w.target" mode="inline" :clickable="false" />
                </button>
                <template v-else>{{ hotWordLabel(w.target, w.type) }}</template>
              </span>
              <NtSparkline
                v-if="w.series.length >= 2"
                class="words__spark"
                :values="w.series"
                :width="64"
                :height="20"
                :stroke="i < 2 ? 'var(--nt-ai)' : 'var(--nt-text-3)'"
              />
              <span v-else class="nd-bar words__bar" :class="{ hot: i < 2 }">
                <i :style="{ width: `${Math.round(((wordValue(w) ?? 0) / wordMax) * 100)}%` }" />
              </span>
              <span class="words__trend">
                <span v-if="wordTrend(w)" class="nd-tag" :class="wordTrend(w)!.tone">{{ wordTrend(w)!.text }}</span>
              </span>
              <span class="nd-mono words__val">{{ wordValue(w) != null ? Math.round(wordValue(w) as number) : '—' }}</span>
            </li>
          </ul>
          <p v-else-if="hotWordsStatus === 'offline'" class="nd-blank">热词离线暂不可达。</p>
          <p v-else class="nd-blank">热词还没返回。</p>
        </section>

        <IntelCalendar ref="trackCalRef" @pick="loadTrack" />
        <IntelSeats ref="trackSeatRef" @inspect-symbol="drillToCommand" @select-seat="showSeat($event, '交易日统计快照')" />
      </aside>
    </div>

    <EventImpactDrawer
      v-model:open="explainOpen"
      :event-id="explainEvent?.id ?? null"
      :title="explainEvent?.title ?? ''"
      :as-of="activeAsOfIso || ''"
      @inspect-symbol="onExplainInspect"
    />

    <!-- 紧凑预警列表弹框（统一收敛泄密预警、持仓冲击、席位陷阱、监管异动、公告排雷与近30日日历） -->
    <NtModal v-model:open="seatDetailOpen" title="席位详情" width="480px">
      <div v-if="selectedSeat" class="seat-detail">
        <strong>{{ selectedSeat.seatName }}</strong>
        <span>{{ seatSource }} · {{ seatDimensionOf(selectedSeat.seatTag).label }} · {{ selectedSeat.scope === '3d' ? '3日榜' : '1日榜' }}</span>
        <span class="mono">更新 {{ formatDateTime(selectedSeat.updatedAt) || '—' }}</span>
        <span class="mono">T+1 样本 {{ selectedSeat.sampleCnt ?? '—' }} · 胜率 {{ formatSeatWinRate(selectedSeat.winRateT1) ?? '—' }} · 平均溢价 {{ formatSeatPremium(selectedSeat.avgPremiumT1) ?? '—' }}</span>
        <span class="mono">T+5 样本 {{ selectedSeat.sampleT5 ?? '—' }} · 胜率 {{ formatSeatWinRate(selectedSeat.winRateT5) ?? '—' }} · 平均收益 {{ formatSeatPremium(selectedSeat.avgRetT5) ?? '—' }}</span>
        <span v-if="selectedSeat.sampleT5 == null">暂无匹配的 T+5 统计。</span>
      </div>
    </NtModal>
    <NtModal v-model:open="alertsModalOpen" title="情报与持仓风险预警" width="560px">
      <ul class="diag-list">
        <li v-for="a in diagnosticAlerts" :key="a.id" class="diag-item">
          <div class="diag-item__head">
            <NtBadge :tone="diagnosticCategoryTone(a.category)">
              {{ diagnosticCategoryLabel(a.category) }}
            </NtBadge>
            <strong class="diag-item__title">{{ a.title }}</strong>
            <NtButton size="sm" variant="quiet" @click="handleDiagnosticClick(a)">定位</NtButton>
          </div>
          <p class="diag-item__detail">{{ a.detail }}</p>
        </li>
      </ul>
    </NtModal>
  </div>
</template>

<style scoped>
.intel-hub {
  display: flex;
  flex-direction: column;
  gap: 10px;
  min-width: 0;
  min-height: calc(100vh - 144px);
  min-height: calc(100dvh - 144px);
}

.hub-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  min-height: 36px;
  max-height: 40px;
  padding: 4px 12px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-bg-1);
  flex-wrap: nowrap;
  overflow-x: auto;
  scrollbar-width: none;
  flex-shrink: 0;
}

.hub-bar::-webkit-scrollbar {
  display: none;
}

.hub-bar__left,
.hub-bar__right {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex-wrap: nowrap;
  min-width: 0;
}

.hub-bar__right {
  flex-shrink: 0;
}

.hub-conn {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  flex-shrink: 0;
}

.hub-pit-select {
  max-width: 108px;
  min-width: 0;
  flex-shrink: 0;
}

.hub-alert-btn {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 28px;
  padding: 0 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid color-mix(in srgb, var(--nt-danger) 45%, transparent);
  background: var(--nt-danger-soft);
  color: var(--nt-danger);
  font-family: var(--nt-font-sans);
  font-size: var(--nt-fs-caption);
  font-weight: 500;
  white-space: nowrap;
  flex-shrink: 0;
  cursor: pointer;
}

.hub-alert-btn:hover {
  border-color: var(--nt-danger);
}

.hub-alert-btn:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.hub-code-form {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex-wrap: nowrap;
}

.hub-code-form :deep(.nt-input),
.hub-code-form :deep(input) {
  width: 136px;
  height: 28px;
  min-height: 28px;
}

.hub-code-form :deep(.nt-btn) {
  white-space: nowrap;
  flex-shrink: 0;
}

.seat-detail {
  display: grid;
  gap: 12px;
  overflow-wrap: anywhere;
}

.hub-error {
  min-width: 0;
}

/* 紧凑 3-Column Bento 机构情报终端网格（同步双行基线，在线与离线三栏严丝合缝对齐） */
.impact-row {
  display: grid;
  grid-template-columns: minmax(0, 2.2fr) minmax(280px, 1fr);
  gap: 10px;
  flex-shrink: 0;
}

.impact-row > :only-child {
  grid-column: 1 / -1;
}

@media (max-width: 1080px) {
  .impact-row {
    grid-template-columns: minmax(0, 1fr);
  }
}

.bento-grid {
  --intel-row1-h: clamp(310px, 44vh, 380px);
  --intel-row2-h: minmax(280px, 1fr);
  display: grid;
  grid-template-columns: minmax(300px, 1.05fr) minmax(380px, 1.35fr) minmax(300px, 1fr);
  gap: 10px;
  align-items: stretch;
  flex: 1 1 auto;
  min-height: 640px;
  min-width: 0;
}

.bento-col {
  display: grid;
  grid-template-rows: var(--intel-row1-h) var(--intel-row2-h);
  gap: 10px;
  min-width: 0;
  min-height: 0;
}

.bento-slot {
  display: flex;
  flex-direction: column;
  min-width: 0;
  min-height: 0;
  height: 100%;
  overflow: hidden;
}

.bento-slot--graph,
.bento-slot--car {
  flex: 1 1 0;
}

.graph-shell,
.car-shell {
  display: flex;
  flex-direction: column;
  gap: 6px;
  min-width: 0;
  min-height: 0;
  height: 100%;
}

.bento-viz {
  flex: 1 1 0;
  min-height: 0;
}

/* Row-1 Bento 卡片壳体像素级对齐：统一 NtCausalGraph & NtCarBoxplot 与 NarrativeRadarPanel 的 8px 12px 10px 内边距、--nt-radius-m 圆角与 34px nowrap 顶栏 */
.bento-viz.nt-causal,
.bento-viz.nt-car {
  padding: 8px 12px 10px;
  border-radius: var(--nt-radius-m);
  gap: 8px;
}

.bento-viz :deep(.nt-causal__head),
.bento-viz :deep(.nt-car__head) {
  min-height: 32px;
  height: var(--nt-card-head-h, 34px);
  max-height: 34px;
  padding: 0 0 6px;
  flex-wrap: nowrap;
  flex-shrink: 0;
}

.is-sig {
  color: var(--nt-up);
  font-weight: 600;
}

.sym-link {
  display: inline-flex;
  align-items: center;
  padding: 0;
  border: 0;
  background: none;
  color: var(--nt-text-1);
  font: inherit;
  cursor: pointer;
}

.sym-link:hover {
  color: var(--nt-accent);
}

.track-offline {
  display: flex;
  align-items: center;
  gap: 8px;
}

.seed-graph-btn {
  margin-top: 4px;
}

.graph-focus-strip {
  display: flex;
  align-items: center;
  gap: 6px;
  height: 24px;
  padding: 0 10px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  background: var(--nt-data-inset);
  font-size: var(--nt-fs-micro);
  min-width: 0;
  flex-shrink: 0;
}

.graph-focus-strip__k {
  color: var(--nt-text-3);
  white-space: nowrap;
  flex-shrink: 0;
}

.graph-focus-strip__v {
  flex: 1 1 auto;
  color: var(--nt-text-2);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  min-width: 0;
}

.graph-scope-btn {
  height: 18px;
  padding: 0 6px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-bg-2);
  color: var(--nt-accent);
  font-family: var(--nt-font-sans);
  font-size: var(--nt-fs-micro);
  white-space: nowrap;
  cursor: pointer;
  flex-shrink: 0;
}

.graph-scope-btn:hover {
  border-color: var(--nt-accent-border);
}

.graph-inspector,
.car-horizon-strip {
  display: flex;
  align-items: center;
  gap: 8px;
  min-height: 24px;
  padding: 2px 10px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-inset);
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
  flex-shrink: 0;
  min-width: 0;
  overflow: hidden;
}

.graph-inspector__chain {
  flex: 1 1 auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--nt-text-1);
  font-family: var(--nt-font-sans);
  font-weight: 500;
}

.graph-inspector__kv {
  white-space: nowrap;
  flex-shrink: 0;
}

.graph-inspector__act {
  padding: 0 4px;
  border: 0;
  background: none;
  color: var(--nt-accent);
  font-family: var(--nt-font-sans);
  font-size: var(--nt-fs-micro);
  cursor: pointer;
  flex-shrink: 0;
}

.graph-inspector__act:hover {
  text-decoration: underline;
}

.graph-inspector__close {
  margin-left: auto;
  padding: 0 4px;
  border: 0;
  background: none;
  color: var(--nt-text-3);
  font-size: var(--nt-fs-body);
  line-height: 1;
  cursor: pointer;
  flex-shrink: 0;
}

.graph-inspector__close:hover {
  color: var(--nt-text-1);
}

.car-horizon-strip__tag {
  padding: 1px 5px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-accent-border);
  background: var(--nt-accent-soft);
  color: var(--nt-accent);
  font-weight: 600;
  flex-shrink: 0;
}

.car-horizon-strip__node {
  color: var(--nt-ai);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

/* 离线结构化图谱/CAR 替身面板（实线细框，零虚线盒，对齐 34px 卡片标题基线） */
.offline-panel {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 8px 12px 10px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-bg);
  flex: 1 1 auto;
  height: 100%;
  min-width: 0;
  min-height: 0;
}

.offline-panel__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  min-height: 32px;
  height: var(--nt-card-head-h, 34px);
  max-height: 34px;
  padding: 0 0 6px;
  background: transparent;
  border-bottom: 1px solid var(--nt-border-0);
  flex-wrap: nowrap;
  flex-shrink: 0;
}

.offline-panel__title-wrap {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
  white-space: nowrap;
}

.offline-panel__title {
  margin: 0;
  font-size: var(--nt-fs-panel);
  font-weight: 600;
  line-height: 1.3;
  color: var(--nt-text-1);
  white-space: nowrap;
}

.offline-panel__meta {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  white-space: nowrap;
  flex-shrink: 0;
}

.bento-offline-slot {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 6px;
  padding: 14px 12px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
  text-align: center;
}

.bento-offline-slot__title {
  font-size: var(--nt-fs-body);
  font-weight: 600;
  color: var(--nt-text-2);
}

.bento-offline-slot__meta {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  max-width: 40ch;
}

.offline-panel__body {
  flex: 1 1 auto;
  min-height: 0;
}

.car-offline-kpis {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 6px;
  flex-shrink: 0;
}

.car-offline-kpi {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  padding: 6px 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.car-offline-kpi strong {
  color: var(--nt-text-1);
}

@media (max-width: 1220px) {
  .bento-grid {
    grid-template-columns: repeat(2, minmax(300px, 1fr));
  }

  .bento-col--right {
    grid-column: 1 / -1;
    grid-template-columns: repeat(2, minmax(300px, 1fr));
    grid-template-rows: minmax(300px, auto);
  }
}

@media (max-width: 860px) {
  .bento-grid {
    grid-template-columns: minmax(0, 1fr);
  }

  .bento-col--right {
    grid-column: auto;
    grid-template-columns: minmax(0, 1fr);
    grid-template-rows: auto auto;
  }
}

.diag-list {
  margin: 0;
  padding: 0;
  list-style: none;
  display: flex;
  flex-direction: column;
  gap: 8px;
  max-height: 360px;
  overflow-y: auto;
}

.diag-item {
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: 8px 12px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
}

.diag-item__head {
  display: flex;
  align-items: center;
  gap: 8px;
}

.diag-item__title {
  flex: 1;
  min-width: 0;
  font-size: var(--nt-fs-body);
  font-weight: 600;
  color: var(--nt-text-1);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.diag-item__detail {
  margin: 0;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

/* ── 保留「价格追踪与晨报」切页样式 ──────────────────────────────────────── */
.up {
  color: var(--nt-up);
}

.down {
  color: var(--nt-down);
}

.track {
  padding: 0 var(--nt-gutter, 20px) 16px;
}

.cluster + .cluster {
  border-top: 1px solid var(--nt-border-0);
}

.cluster__head {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 12px;
  padding: 12px var(--nt-gutter, 20px) 8px;
}

.cluster__head strong {
  font-size: var(--nt-fs-body);
  font-weight: 600;
  color: var(--nt-text-1);
}

.cluster__meta {
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.cluster .nd-list__row {
  padding-top: 8px;
  padding-bottom: 8px;
}

.it-time {
  flex: none;
  width: 48px;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.it-title {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.it-src {
  flex: none;
  max-width: 160px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.brief__headline {
  margin: 0;
  max-width: 72ch;
  font-size: var(--nt-fs-num-lg);
  line-height: 28px;
  font-weight: 600;
  color: var(--nt-text-1);
  text-wrap: balance;
}

.brief__view,
.brief__reason {
  margin: 8px 0 0;
  max-width: 72ch;
  font-size: var(--nt-fs-body);
  line-height: 20px;
  color: var(--nt-text-2);
  text-wrap: pretty;
}

.numbered {
  margin: 0;
  padding: 0 var(--nt-gutter, 20px) 16px;
  list-style: none;
  display: grid;
  gap: 8px;
}

.numbered li {
  display: grid;
  grid-template-columns: 24px minmax(0, 1fr);
  gap: 8px;
  font-size: var(--nt-fs-body);
  line-height: 20px;
  color: var(--nt-text-1);
  text-wrap: pretty;
}

.numbered .nd-mono {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.lead {
  flex-direction: column;
  gap: 4px;
}

.lead__text {
  font-size: var(--nt-fs-caption);
  line-height: 20px;
  color: var(--nt-text-2);
  text-wrap: pretty;
}

.audit__body {
  display: grid;
  gap: 4px;
  min-width: 0;
}

.audit__field {
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
}

.audit__desc {
  font-size: var(--nt-fs-caption);
  line-height: 20px;
  color: var(--nt-text-3);
  text-wrap: pretty;
}

.words {
  margin: 0;
  padding: 0 var(--nt-gutter, 20px) 16px;
  list-style: none;
}

.words__row {
  display: grid;
  grid-template-columns: 16px minmax(0, 1fr) 64px 48px 32px;
  align-items: center;
  gap: 12px;
  height: 32px;
  border-top: 1px solid var(--nt-border-0);
  font-size: var(--nt-fs-caption);
}

.words__rank {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.words__name {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--nt-text-1);
}

.words__bar > i {
  background: var(--nt-text-3);
}

.words__bar.hot > i {
  background: var(--nt-ai);
}

.words__trend {
  display: flex;
  justify-content: flex-end;
}

.words__val {
  text-align: right;
  color: var(--nt-text-2);
}
</style>
