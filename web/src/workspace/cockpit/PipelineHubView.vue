<script setup lang="ts">
/**
 * ④ 数据管线中枢（V3 机构级 DataOps & 算力遥测驾驶舱）：
 * 1. 工具栏层级修复：「凭证与降级链」降为 ghost，主行动位唯一留给实时运维动作
 *    （离线时「重连探活」/ 在线时「补采日线」），头部严控在 --nt-card-head-h (34px)；
 * 2. 统一单条中枢级离线横幅（useBackendReachability + refreshAll），向拓扑与三张子卡透传 :hub-offline，
 *    彻底移除全部虚线离线框与重复重试按钮，代之以 1px solid var(--nt-border-0) 紧凑实线占位；
 * 3. 修复跨域健康聚合失真：按 (domain, source) 流粒度统计，暴露主备接管（failoverDomains），
 *    升级 src-tbl 展示「主备/优先级」「延迟/均值(SLA 超限高亮)」「连败/熔断」「配额」；
 * 4. 消除 PIT / 退市名称史 / 分区存储假绿徽章：定向查询 finance/announcement/security/adj_factor 工单，
 *    未接入底层审计接口时诚实标示「源活跃·未核验覆盖」或「池在线·未核分区」，并在 qual-tbl 暴露跨源比对差异列。
 */
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import {
  BACKFILL_DOMAINS,
  collectDomain,
  getQuality,
  getSourceCatalog,
  listSourceAvailability,
  listSources,
  type DataSource,
  type QualityIssue,
  type SourceAvailabilityReport,
  type SourceCatalog,
} from '@/api/datahub'
import {
  getOpsBrokerFiles,
  getOpsDb,
  getOpsNats,
  getOpsReadiness,
  type OpsBrokerFiles,
  type OpsDb,
  type OpsNats,
  type OpsReadiness,
} from '@/api/ops'
import { sourceStatus } from '@/display/source-rows'
import NtBadge, { type BadgeTone } from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtContextMenu, { type NtContextMenuItem } from '@/ui/NtContextMenu.vue'
import NtErrorGuide from '@/ui/NtErrorGuide.vue'
import NtHint from '@/ui/NtHint.vue'
import NtModal from '@/ui/NtModal.vue'
import { linkStatus, statusOf } from '@/ui/status-map'
import { useToast } from '@/ui/useToast'
import { downDomains, impactOf, impactUnion } from '@/view/impact-map'
import PipeBackfill from '@/workspace/cockpit/PipeBackfill.vue'
import PipeModelUsage from '@/workspace/cockpit/PipeModelUsage.vue'
import PipeTaskRuns from '@/workspace/cockpit/PipeTaskRuns.vue'
import NtPipelineTopology from '@/viz/NtPipelineTopology.vue'
import { useAuthStore } from '@/stores/auth'
import { clock, datahubDomainLabel, messageOf, ratioPct, strategyLabel } from '@/utils/format'
import { useBackendReachability, withOfflineSettlement } from '@/utils/offline-guard'
import { serverNow } from '@/utils/server-clock'
import { parseTime } from '@/utils/time'

const emit = defineEmits<{ (e: 'open-panel', panelId: string): void }>()

const router = useRouter()
const auth = useAuthStore()
const toast = useToast()
const reach = useBackendReachability()

const taskRunsRef = ref<InstanceType<typeof PipeTaskRuns> | null>(null)
const modelUsageRef = ref<InstanceType<typeof PipeModelUsage> | null>(null)
const pipeBackfillRef = ref<InstanceType<typeof PipeBackfill> | null>(null)

const catalog = ref<SourceCatalog | null>(null)
const sources = ref<DataSource[]>([])
const quality = ref<QualityIssue[]>([])
const pitQuality = ref<QualityIssue[]>([])
const secQuality = ref<QualityIssue[]>([])
const avail = ref<SourceAvailabilityReport | null>(null)
const readiness = ref<OpsReadiness | null>(null)
const opsDb = ref<OpsDb | null>(null)
const opsNats = ref<OpsNats | null>(null)
const brokerFiles = ref<OpsBrokerFiles | null>(null)

/** 显式实测回执旗标：「没取到 ≠ 0」的唯一硬门槛。未置 true 前严禁渲染任何 0 计数。 */
const sourcesLoaded = ref(false)
const qualityLoaded = ref(false)
const pitQualityLoaded = ref(false)
const secQualityLoaded = ref(false)
const readinessLoaded = ref(false)
const dbLoaded = ref(false)
const natsLoaded = ref(false)
const brokerFilesLoaded = ref(false)

const readinessOpen = ref(false)
const loading = ref(false)
const collecting = ref('')
const error = ref('')
const offlineReason = ref('')
const statusFilter = ref<'all' | 'issue' | 'live' | 'off'>('all')
const categoryFilter = ref<'all' | 'market' | 'intel' | 'flow_risk'>('all')
const sourceNameFilter = ref('')
const showAllSources = ref(false)
const nowMs = ref(serverNow())

/** 顶栏溢出操作菜单（保持 .pipe-head 严格 34px nowrap） */
const moreMenuOpen = ref(false)
const moreMenuX = ref(0)
const moreMenuY = ref(0)
const moreBtnRef = ref<HTMLElement | null>(null)

let activeCtrl: AbortController | null = null
let clockTimer: ReturnType<typeof setInterval> | null = null

const REALTIME_SLA_DOMAINS = new Set(['snapshot', 'quote', 'minute_bar', 'limit_pool', 'limit', 'sector_quote'])
const BACKFILL_DOMAIN_SET = new Set(BACKFILL_DOMAINS.map((d) => d.value))

const MARKET_DOMAINS = new Set([
  'security',
  'snapshot',
  'quote',
  'daily_bar',
  'adj_factor',
  'minute_bar',
  'limit_pool',
  'limit',
  'sector',
  'sector_quote',
])
const INTEL_DOMAINS = new Set([
  'news',
  'announcement',
  'flash',
  'report',
  'guba',
  'macro',
  'overseas',
  'finance',
  'hot_rank',
])

const SLA_LATENCY_ABS_MS = 2000

function rawDomainOf(s: DataSource): string {
  return String(s.domain || s.kind || '')
}

function domainOf(s: DataSource): string {
  return datahubDomainLabel(rawDomainOf(s))
}

function rawStateOf(s: DataSource): string {
  return String(s.status || '').toLowerCase()
}

function categoryOf(domain: string): 'market' | 'intel' | 'flow_risk' {
  if (MARKET_DOMAINS.has(domain)) return 'market'
  if (INTEL_DOMAINS.has(domain)) return 'intel'
  return 'flow_risk'
}

const isHubOffline = computed(() => !sourcesLoaded.value && (reach.isOffline.value || Boolean(offlineReason.value)))
const hubOfflineDetail = computed(() => offlineReason.value || reach.reason.value || '等待后端 admin / DataHub 响应')

interface FailoverDomainInfo {
  domain: string
  label: string
  primarySource: string
  primaryState: string
  servingSource: string
  servingPriority: number
}

/** 识别处于主备切换（failover）的数据域：P0 故障/半开而 P1+ 正在主用承接，避免跨域合并掩盖降级。 */
const failoverDomains = computed<FailoverDomainInfo[]>(() => {
  if (!sourcesLoaded.value) return []
  const byDomain = new Map<string, DataSource[]>()
  for (const s of sources.value) {
    if (!s.enabled) continue
    const dom = rawDomainOf(s)
    if (!dom) continue
    const list = byDomain.get(dom)
    if (list) list.push(s)
    else byDomain.set(dom, [s])
  }

  const out: FailoverDomainInfo[] = []
  for (const [domain, rows] of byDomain.entries()) {
    const sorted = [...rows].sort((a, b) => (a.priority ?? 99) - (b.priority ?? 99))
    const primary = sorted[0]
    if (!primary) continue
    const primaryDot = sourceStatus(primary)
    const primaryRaw = rawStateOf(primary)
    const primaryPriority = primary.priority ?? 0

    // 显式备源主用（active=true 且 priority > 0）或主源异常/半开而备源活跃
    const activeBackup = sorted.find(
      (r) => r.active === true && (r.priority ?? 0) > primaryPriority && sourceStatus(r) !== 'down',
    )
    const fallbackServing =
      activeBackup ??
      ((primaryDot === 'down' || primaryRaw === 'open' || primaryRaw === 'half_open')
        ? sorted.find((r, idx) => idx > 0 && (sourceStatus(r) === 'live' || sourceStatus(r) === 'ok' || r.active === true))
        : undefined)

    if (fallbackServing) {
      out.push({
        domain,
        label: datahubDomainLabel(domain),
        primarySource: primary.name,
        primaryState: primaryRaw || primaryDot,
        servingSource: fallbackServing.name,
        servingPriority: fallbackServing.priority ?? 1,
      })
    }
  }
  return out
})

/**
 * 严格按 (domain, source) 流粒度统计，并同步计算去重源维度健康：
 * - 任一源在任一域断路（down）即计入 sourceWithFault，杜绝 eastmoney 在 news 在线掩盖 daily_bar 熔断！
 */
const summary = computed(() => {
  if (!sourcesLoaded.value) {
    return {
      streamTotal: null as number | null,
      streamEnabled: null as number | null,
      streamLive: null as number | null,
      streamDegraded: null as number | null,
      streamDown: null as number | null,
      sourceTotal: null as number | null,
      sourceHealthy: null as number | null,
      sourceFault: null as number | null,
    }
  }
  let streamEnabled = 0
  let streamLive = 0
  let streamDegraded = 0
  let streamDown = 0
  const bySource = new Map<string, ReturnType<typeof sourceStatus>[]>()

  for (const s of sources.value) {
    const st = sourceStatus(s)
    if (s.enabled) streamEnabled++
    if (st === 'live' || st === 'ok') streamLive++
    else if (st === 'stale') streamDegraded++
    else if (st === 'down') streamDown++

    const arr = bySource.get(s.name)
    if (arr) arr.push(st)
    else bySource.set(s.name, [st])
  }

  let sourceHealthy = 0
  let sourceFault = 0
  for (const states of bySource.values()) {
    const hasDown = states.some((st) => st === 'down')
    const hasLive = states.some((st) => st === 'live' || st === 'ok')
    const hasDegraded = states.some((st) => st === 'stale')
    if (hasDown) sourceFault++
    else if (hasLive && !hasDegraded) sourceHealthy++
  }

  return {
    streamTotal: sources.value.length,
    streamEnabled,
    streamLive,
    streamDegraded,
    streamDown,
    sourceTotal: bySource.size,
    sourceHealthy,
    sourceFault,
  }
})

const downList = computed(() =>
  sourcesLoaded.value ? downDomains(sources.value, (s) => sourceStatus(s) !== 'down') : [],
)
const impact = computed(() => impactUnion(downList.value))

function impactText(s: DataSource): string {
  const e = impactOf(rawDomainOf(s))
  if (!e) return ''
  const parts = [...e.templates.map(strategyLabel), ...e.blocks]
  if (e.brain) parts.push(`智脑${e.brain}`)
  return parts.join('、')
}

const filterCounts = computed(() => {
  if (!sourcesLoaded.value) {
    return {
      all: null as number | null,
      issue: null as number | null,
      live: null as number | null,
      off: null as number | null,
    }
  }
  let issue = 0
  let live = 0
  let off = 0
  for (const s of sources.value) {
    const st = sourceStatus(s)
    if (st === 'live' || st === 'ok') live++
    else if (st === 'down' || st === 'stale') issue++
    else off++
  }
  return { all: sources.value.length, issue, live, off }
})

const filteredSources = computed(() => {
  if (!sourcesLoaded.value) return []
  return sources.value.filter((s) => {
    const st = sourceStatus(s)
    if (statusFilter.value === 'live' && !(st === 'live' || st === 'ok')) return false
    if (statusFilter.value === 'issue' && !(st === 'down' || st === 'stale')) return false
    if (statusFilter.value === 'off' && st !== 'off') return false
    if (categoryFilter.value !== 'all' && categoryOf(rawDomainOf(s)) !== categoryFilter.value) return false
    if (sourceNameFilter.value && s.name !== sourceNameFilter.value) return false
    return true
  })
})

const visibleSources = computed(() =>
  showAllSources.value ? filteredSources.value : filteredSources.value.slice(0, 14),
)

function statusText(s: DataSource): string {
  if (!s.enabled) return '停用'
  const raw = rawStateOf(s)
  if (raw === 'open') return '熔断'
  if (raw === 'half_open') return '半开'
  if (raw === 'coverage_unknown') return '覆盖未核'
  const st = sourceStatus(s)
  return st === 'live' || st === 'ok' ? '在线' : st === 'stale' ? '滞后' : st === 'down' ? '异常' : '停用'
}

function statusTone(s: DataSource): string {
  const st = sourceStatus(s)
  return st === 'live' || st === 'ok'
    ? 'nd-state--ok'
    : st === 'stale'
      ? 'nd-state--warn'
      : st === 'down'
        ? 'nd-state--danger'
        : ''
}

function priorityLabel(s: DataSource): string {
  return s.priority != null ? `P${s.priority}` : '—'
}

function isBackupActive(s: DataSource): boolean {
  return s.active === true && (s.priority ?? 0) > 0
}

function latencySlaLevel(s: DataSource): 'none' | 'warn' | 'danger' {
  if (s.latencyMs == null || !Number.isFinite(s.latencyMs)) return 'none'
  if (s.latencyMs > SLA_LATENCY_ABS_MS) return 'danger'
  if (s.avgLatencyMs != null && s.avgLatencyMs > 0) {
    if (s.latencyMs > s.avgLatencyMs * 2) return 'danger'
    if (s.latencyMs > s.avgLatencyMs * 1.5) return 'warn'
  }
  return 'none'
}

function latencyPairText(s: DataSource): string {
  if (s.latencyMs == null && s.avgLatencyMs == null) return '—'
  const last = s.latencyMs != null ? `${Math.round(s.latencyMs)}` : '—'
  const avg = s.avgLatencyMs != null ? `${Math.round(s.avgLatencyMs)}` : '—'
  return `${last} / ${avg}ms`
}

function latencyTitle(s: DataSource): string {
  if (s.latencyMs == null && s.avgLatencyMs == null) return '延迟遥测未返回'
  const last = s.latencyMs != null ? `${Math.round(s.latencyMs)}ms` : '—'
  const avg = s.avgLatencyMs != null ? `${Math.round(s.avgLatencyMs)}ms` : '—'
  const ratio =
    s.latencyMs != null && s.avgLatencyMs != null && s.avgLatencyMs > 0
      ? `（${(s.latencyMs / s.avgLatencyMs).toFixed(1)}× 均值）`
      : ''
  const breach = latencySlaLevel(s) === 'danger' ? ' · SLA 超限' : latencySlaLevel(s) === 'warn' ? ' · 延迟抬升' : ''
  return `末次 ${last} / 均值 ${avg}${ratio}${breach}`
}

function localizeBreakerState(raw: string, enabled = true): { label: string; cls: string } {
  const norm = String(raw || '').toLowerCase()
  if (!enabled) return { label: linkStatus('off').text, cls: '' }
  if (norm === 'open') return { label: statusOf('notify.kind.breaker').text, cls: 'nd-tag--danger' }
  if (norm === 'half_open') return { label: statusOf('degraded.partial').text, cls: 'nd-tag--warn' }
  if (norm === 'coverage_unknown') return { label: statusOf('missing.unverified').text, cls: 'nd-tag--warn' }
  if (norm === 'unavailable' || norm.includes('error') || norm.includes('down')) {
    return { label: linkStatus('down').text, cls: 'nd-tag--danger' }
  }
  if (norm === 'closed' || norm === 'ok' || norm === 'live' || !norm) {
    return { label: linkStatus('ok').text, cls: '' }
  }
  return { label: statusOf('ops.unknown').text, cls: '' }
}

function breakerBadge(s: DataSource): { label: string; cls: string } {
  return localizeBreakerState(rawStateOf(s), s.enabled)
}

interface FreshnessLagInfo {
  tier: 'realtime' | 'intel' | 'batch'
  slaMs: number
  lagMs: number | null
  stale: boolean
  severity: 'none' | 'warn' | 'danger'
  badgeText: string
  title: string
}

/**
 * 域分级新鲜度 SLA（静默直到超线 quiet-until-stale）：
 * - realtime（快照/分钟线/涨停池/板块行情）<= 500ms
 * - intel（快讯/公告/新闻/研报/外围/宏观）<= 3s
 * - batch（日线/资金/财务/基础字典等）<= 15s
 * 严守「没取到 ≠ 0」：lastAt 缺失时 lagMs = null。
 */
function slaForDomain(domain: string): { tier: 'realtime' | 'intel' | 'batch'; slaMs: number; label: string } {
  if (REALTIME_SLA_DOMAINS.has(domain)) return { tier: 'realtime', slaMs: 500, label: '实时 ≤500ms' }
  if (INTEL_DOMAINS.has(domain)) return { tier: 'intel', slaMs: 3_000, label: '情报 ≤3s' }
  return { tier: 'batch', slaMs: 15_000, label: '批处理 ≤15s' }
}

function formatLagDuration(ms: number): string {
  if (ms < 1000) return `+${Math.round(ms)}ms`
  if (ms < 60_000) return `+${(ms / 1000).toFixed(1)}s`
  if (ms < 3_600_000) return `+${(ms / 60_000).toFixed(1)}m`
  return `+${(ms / 3_600_000).toFixed(1)}h`
}

function freshnessLagOf(s: DataSource): FreshnessLagInfo {
  const { tier, slaMs, label } = slaForDomain(rawDomainOf(s))
  if (!s.enabled || !s.lastAt) {
    return {
      tier,
      slaMs,
      lagMs: null,
      stale: false,
      severity: 'none',
      badgeText: '',
      title: !s.enabled ? '数据源已停用' : `尚无成功时间记录（SLA：${label}）`,
    }
  }
  const parsed = parseTime(s.lastAt)
  if (!parsed) {
    return { tier, slaMs, lagMs: null, stale: false, severity: 'none', badgeText: '', title: `时间格式不可解析（SLA：${label}）` }
  }
  const lagMs = Math.max(0, nowMs.value - parsed.getTime())
  const stale = lagMs > slaMs
  const severity: 'none' | 'warn' | 'danger' = !stale ? 'none' : lagMs > slaMs * 3 ? 'danger' : 'warn'
  return {
    tier,
    slaMs,
    lagMs,
    stale,
    severity,
    badgeText: stale ? formatLagDuration(lagMs) : '',
    title: stale
      ? `新鲜度滞后 ${formatLagDuration(lagMs)}（超 SLA：${label}）`
      : `新鲜度达标（SLA：${label}）`,
  }
}

const staleLagCount = computed(() =>
  sourcesLoaded.value ? sources.value.filter((s) => freshnessLagOf(s).stale).length : null,
)

function formatAgeMs(ms: number | null | undefined): string {
  if (ms == null || !Number.isFinite(ms) || ms < 0) return '—'
  if (ms < 1000) return `${Math.round(ms)}ms`
  if (ms < 60_000) return `${(ms / 1000).toFixed(1)}s`
  return `${(ms / 60_000).toFixed(1)}m`
}

const topLagConsumers = computed(() => {
  if (!natsLoaded.value || !opsNats.value) return []
  return [...opsNats.value.consumers]
    .sort((a, b) => (b.lag ?? -1) - (a.lag ?? -1))
    .slice(0, 3)
})

const moreMenuItems = computed<NtContextMenuItem[]>(() => [
  {
    id: 'collect-sector',
    label: collecting.value === 'sector' ? '正在补采板块…' : '补采板块',
    disabled: isHubOffline.value || auth.isViewer() || Boolean(collecting.value),
    action: () => void runCollect('sector'),
  },
  {
    id: 'open-monitor',
    label: '实时画布 (/monitor)',
    action: () => void router.push('/monitor'),
  },
  {
    id: 'open-datasource-center',
    label: '凭证与降级链配置',
    action: () => emit('open-panel', 'datasource-center'),
  },
  { id: 'div-1', divider: true },
  {
    id: 'open-readiness',
    label: '查看就绪闸门明细',
    action: () => {
      readinessOpen.value = true
    },
  },
])

function toggleMoreMenu(event: MouseEvent) {
  if (moreMenuOpen.value) {
    moreMenuOpen.value = false
    return
  }
  const el = (event.currentTarget as HTMLElement | null) ?? moreBtnRef.value
  const rect = el?.getBoundingClientRect()
  moreMenuX.value = rect ? rect.right : event.clientX
  moreMenuY.value = rect ? rect.bottom + 4 : event.clientY + 4
  moreMenuOpen.value = true
}

function repairQualityIssue(q: QualityIssue) {
  if (auth.isViewer() || isHubOffline.value) return
  if (q.domain && BACKFILL_DOMAIN_SET.has(q.domain) && q.tradeDate) {
    void pipeBackfillRef.value?.repairGap({
      domain: q.domain,
      startDate: q.tradeDate,
      endDate: q.tradeDate,
      symbols: q.symbol ? [q.symbol] : [],
    })
    toast.success('已派发工单回补修复', `${datahubDomainLabel(q.domain)} · ${q.symbol || '全市场'} (${q.tradeDate})`)
    return
  }
  if (q.domain) {
    void runCollect(q.domain)
  }
}

function failureTitle(s: DataSource): string {
  const parts: string[] = []
  parts.push(`连续失败：${s.consecutiveFailures ?? '—'}`)
  if (s.status) parts.push(`状态：${s.status}`)
  if (s.lastFailureAt) parts.push(`最近失败：${clock(s.lastFailureAt)}`)
  if (s.lastError) parts.push(`原因：${s.lastError}`)
  return parts.join(' · ')
}

function quotaText(s: DataSource): { text: string; tone: string; title: string } {
  if (s.quotaUsed == null && s.quotaLimit == null) {
    return { text: '—', tone: '', title: '配额未上报或无配额上限' }
  }
  const used = s.quotaUsed != null ? Math.round(s.quotaUsed) : null
  const limit = s.quotaLimit != null ? Math.round(s.quotaLimit) : null
  if (used != null && limit != null && limit > 0) {
    const ratio = used / limit
    return {
      text: `${used}/${limit}`,
      tone: ratio >= 0.95 ? 'danger' : ratio >= 0.8 ? 'warn' : '',
      title: `配额已用 ${used} / 上限 ${limit}（${(ratio * 100).toFixed(1)}%）`,
    }
  }
  return {
    text: `${used ?? '—'}/${limit ?? '—'}`,
    tone: '',
    title: `配额已用 ${used ?? '—'} / 上限 ${limit ?? '—'}`,
  }
}

const availOf = computed(() => new Map((avail.value?.items ?? []).map((a) => [`${a.domain}|${a.source}`, a])))

function availText(s: DataSource): { text: string; title: string; tone: string } {
  const a = availOf.value.get(`${rawDomainOf(s)}|${s.name}`)
  if (!a || a.availability == null) {
    return { text: '—', title: avail.value ? '没有记录' : '可用率没有返回', tone: '' }
  }
  const partial =
    avail.value && a.since > avail.value.from ? `（记录从 ${clock(a.since)} ${a.since.slice(5, 10)} 开始）` : ''
  return {
    text: ratioPct(a.availability, 1),
    title: `近 7 日可用 ${ratioPct(a.availability, 1)}，中断 ${a.outages} 次${partial}`,
    tone: a.availability < 0.95 ? 'warn' : '',
  }
}

const interruptions = computed(() => (avail.value?.interruptions ?? []).slice(0, 4))

const readinessBadge = computed(() => {
  if (!readinessLoaded.value || !readiness.value) {
    return { label: '探针未知', tone: 'neutral' as BadgeTone }
  }
  const blockers = readiness.value.blockers.length
  if (blockers === 0) return { label: '闸门就绪', tone: 'success' as BadgeTone }
  const hasDanger = readiness.value.blockers.some((b) => b.severity === 'danger' || b.state === 'down')
  return { label: `闸门告警 ${blockers}`, tone: (hasDanger ? 'danger' : 'warn') as BadgeTone }
})

function gateTone(state: string): BadgeTone {
  if (state === 'ok') return 'success'
  if (state === 'warn') return 'warn'
  if (state === 'down') return 'danger'
  return 'neutral'
}

/**
 * PIT & market_data 分区诚实核验：
 * 严禁用「源在线」或「PG 连接池存活」冒充「完备/就绪」假绿徽章！
 * - 未接入底层分区/ann_date 空值率/退市名称史行数审计前，健康代理态诚实标为「源活跃·未核验覆盖」或「池在线·未核分区」（neutral/warn）；
 * - 定向查询 finance/announcement 与 security/adj_factor 质量工单，防止被 daily_bar/news 突发工单挤出窗口；
 * - 任一源呈 coverage_unknown 时显式降级为 warn（覆盖未核）。
 */
interface IntegrityPill {
  key: string
  label: string
  status: string
  tone: BadgeTone
  meta: string
  title: string
}

interface DomainProbe {
  health: 'unverified' | 'ok' | 'warn' | 'down'
  hasCoverageUnknown: boolean
  hasOfficialLive: boolean
}

function probeDomainGroup(domains: string[]): DomainProbe {
  if (!sourcesLoaded.value) {
    return { health: 'unverified', hasCoverageUnknown: false, hasOfficialLive: false }
  }
  const matched = sources.value.filter((s) => domains.includes(rawDomainOf(s)) && s.enabled)
  if (!matched.length) {
    return { health: 'unverified', hasCoverageUnknown: false, hasOfficialLive: false }
  }
  const states = matched.map((s) => sourceStatus(s))
  const hasCoverageUnknown = matched.some((s) => rawStateOf(s) === 'coverage_unknown')
  const hasOfficialLive = matched.some((s) => s.official === true && (sourceStatus(s) === 'live' || sourceStatus(s) === 'ok'))

  if (states.some((st) => st === 'live' || st === 'ok')) {
    const degraded = hasCoverageUnknown || states.some((st) => st === 'stale' || st === 'down')
    return { health: degraded ? 'warn' : 'ok', hasCoverageUnknown, hasOfficialLive }
  }
  if (states.some((st) => st === 'stale')) {
    return { health: 'warn', hasCoverageUnknown, hasOfficialLive }
  }
  return { health: 'down', hasCoverageUnknown, hasOfficialLive }
}

const integrityBadges = computed<IntegrityPill[]>(() => {
  const bar = probeDomainGroup(['daily_bar', 'minute_bar'])
  const dbPoolReady = dbLoaded.value && opsDb.value != null
  const poolPctText = opsDb.value?.pool?.usedPct != null ? `${Math.round(opsDb.value.pool.usedPct)}%` : '—'
  const dbMeta = dbPoolReady ? `${opsDb.value?.sizePretty || 'PG'} · 池 ${poolPctText}` : 'PG 分区 · —'

  let partStatus = '未核验'
  let partTone: BadgeTone = 'neutral'
  if (bar.health === 'down') {
    partStatus = '断路'
    partTone = 'danger'
  } else if (bar.hasCoverageUnknown) {
    partStatus = '覆盖未核'
    partTone = 'warn'
  } else if (bar.health === 'warn') {
    partStatus = '源滞后'
    partTone = 'warn'
  } else if (dbPoolReady && bar.health === 'ok') {
    // /api/ops/db 仅返回连接池与库体积，尚无 market_data 分区滞后审计，绝不假绿标「就绪」
    partStatus = '池在线·未核分区'
    partTone = 'neutral'
  } else if (dbPoolReady || bar.health === 'ok') {
    partStatus = '部分可见'
    partTone = 'warn'
  }

  const pit = probeDomainGroup(['finance', 'announcement'])
  const pitIssues = pitQualityLoaded.value ? pitQuality.value.length : null
  let pitStatus = '未核验'
  let pitTone: BadgeTone = 'neutral'
  if (pit.health === 'down') {
    pitStatus = '断路'
    pitTone = 'danger'
  } else if (pitIssues != null && pitIssues > 0) {
    pitStatus = `告警 ${pitIssues}`
    pitTone = pitQuality.value.some((q) => /high|critical|error/i.test(q.severity)) ? 'danger' : 'warn'
  } else if (pit.hasCoverageUnknown) {
    pitStatus = '覆盖未核'
    pitTone = 'warn'
  } else if (pit.health === 'warn') {
    pitStatus = '源滞后'
    pitTone = 'warn'
  } else if (pit.health === 'ok') {
    pitStatus = '源活跃·未核验覆盖'
    pitTone = pit.hasOfficialLive && pitQualityLoaded.value ? 'neutral' : 'warn'
  }

  const sec = probeDomainGroup(['security', 'adj_factor'])
  const secIssues = secQualityLoaded.value ? secQuality.value.length : null
  let secStatus = '未核验'
  let secTone: BadgeTone = 'neutral'
  if (sec.health === 'down') {
    secStatus = '断路'
    secTone = 'danger'
  } else if (secIssues != null && secIssues > 0) {
    secStatus = `告警 ${secIssues}`
    secTone = secQuality.value.some((q) => /high|critical|error/i.test(q.severity)) ? 'danger' : 'warn'
  } else if (sec.hasCoverageUnknown) {
    secStatus = '覆盖未核'
    secTone = 'warn'
  } else if (sec.health === 'warn') {
    secStatus = '源滞后'
    secTone = 'warn'
  } else if (sec.health === 'ok') {
    secStatus = '源活跃·未核验覆盖'
    secTone = sec.hasOfficialLive && secQualityLoaded.value ? 'neutral' : 'warn'
  }

  return [
    {
      key: 'partition',
      label: '分区存储',
      status: partStatus,
      tone: partTone,
      meta: dbMeta,
      title: '仅实测 PostgreSQL 连接池与行情源活性；market_data 原生分区滞后审计待后端接入，不伪报绿标',
    },
    {
      key: 'pit',
      label: 'PIT 公告日',
      status: pitStatus,
      tone: pitTone,
      meta: `ann_date · 定向工单 ${pitIssues == null ? '—' : pitIssues}`,
      title: '定向核验 finance/announcement 域工单与源活性；ann_date 空值率审计未接入前不伪报完备绿标',
    },
    {
      key: 'delisted',
      label: '退市名称史',
      status: secStatus,
      tone: secTone,
      meta: `名称史 · 定向工单 ${secIssues == null ? '—' : secIssues}`,
      title: '定向核验 security/adj_factor 域工单与源活性；stock_name_history 全市场覆盖率审计未接入前不伪报完备绿标',
    },
  ]
})

const reconcileDiffCount = computed(() =>
  qualityLoaded.value ? quality.value.filter((q) => Boolean(q.otherSource)).length : null,
)

function severityTone(sev: string): BadgeTone {
  const s = (sev || '').toLowerCase()
  if (s === 'high' || s === 'critical' || s === 'error') return 'danger'
  if (s === 'medium' || s === 'warn') return 'warn'
  return 'neutral'
}

function dedupeIssues(list: QualityIssue[]): QualityIssue[] {
  const seen = new Set<string>()
  const out: QualityIssue[] = []
  for (const item of list) {
    const k = item.id || `${item.domain}|${item.checkName}|${item.symbol}|${item.tradeDate}|${item.source}`
    if (seen.has(k)) continue
    seen.add(k)
    out.push(item)
  }
  return out
}

async function loadAll(force = false) {
  activeCtrl?.abort()
  activeCtrl = new AbortController()
  loading.value = true
  error.value = ''
  offlineReason.value = ''

  const opts = {
    timeoutMs: 3200,
    fastFailIfOffline: !force,
    signal: activeCtrl.signal,
  }

  const [
    catRes,
    srcRes,
    qualRes,
    finQualRes,
    annQualRes,
    secQualRes,
    adjQualRes,
    availRes,
    readyRes,
    dbRes,
    natsRes,
    brokerRes,
  ] = await Promise.all([
    withOfflineSettlement(() => getSourceCatalog(), opts),
    withOfflineSettlement(() => listSources(), opts),
    withOfflineSettlement(() => getQuality({ limit: 20 }), opts),
    withOfflineSettlement(() => getQuality({ domain: 'finance', limit: 10 }), opts),
    withOfflineSettlement(() => getQuality({ domain: 'announcement', limit: 10 }), opts),
    withOfflineSettlement(() => getQuality({ domain: 'security', limit: 10 }), opts),
    withOfflineSettlement(() => getQuality({ domain: 'adj_factor', limit: 10 }), opts),
    withOfflineSettlement(() => listSourceAvailability(7), opts),
    withOfflineSettlement(() => getOpsReadiness(), opts),
    withOfflineSettlement(() => getOpsDb(), opts),
    withOfflineSettlement(() => getOpsNats(), opts),
    withOfflineSettlement(() => getOpsBrokerFiles(), opts),
  ])

  if (opts.signal.aborted) return
  loading.value = false
  nowMs.value = serverNow()

  catalog.value = catRes.ok ? catRes.data : null

  if (srcRes.ok) {
    sources.value = srcRes.data
    sourcesLoaded.value = true
  } else {
    sources.value = []
    sourcesLoaded.value = false
  }

  if (qualRes.ok) {
    quality.value = qualRes.data
    qualityLoaded.value = true
  } else {
    quality.value = []
    qualityLoaded.value = false
  }

  if (finQualRes.ok && annQualRes.ok) {
    pitQuality.value = dedupeIssues([...finQualRes.data, ...annQualRes.data])
    pitQualityLoaded.value = true
  } else {
    pitQuality.value = []
    pitQualityLoaded.value = false
  }

  if (secQualRes.ok && adjQualRes.ok) {
    secQuality.value = dedupeIssues([...secQualRes.data, ...adjQualRes.data])
    secQualityLoaded.value = true
  } else {
    secQuality.value = []
    secQualityLoaded.value = false
  }

  avail.value = availRes.ok ? availRes.data : null

  if (readyRes.ok) {
    readiness.value = readyRes.data
    readinessLoaded.value = true
  } else {
    readiness.value = null
    readinessLoaded.value = false
  }

  if (dbRes.ok) {
    opsDb.value = dbRes.data
    dbLoaded.value = true
  } else {
    opsDb.value = null
    dbLoaded.value = false
  }

  if (natsRes.ok) {
    opsNats.value = natsRes.data
    natsLoaded.value = true
  } else {
    opsNats.value = null
    natsLoaded.value = false
  }

  if (brokerRes.ok) {
    brokerFiles.value = brokerRes.data
    brokerFilesLoaded.value = true
  } else {
    brokerFiles.value = null
    brokerFilesLoaded.value = false
  }

  if (!srcRes.ok) {
    if (srcRes.offline) {
      offlineReason.value = srcRes.reason
    } else {
      error.value = messageOf(srcRes.error)
    }
  } else if (!catRes.ok && !catRes.offline) {
    error.value = messageOf(catRes.error)
  }
}

async function refreshAll() {
  await Promise.all([
    loadAll(true),
    taskRunsRef.value?.reload(true),
    modelUsageRef.value?.reload(true),
    pipeBackfillRef.value?.reload(true),
  ])
}

async function runCollect(domain: string) {
  if (auth.isViewer() || isHubOffline.value || collecting.value) return
  collecting.value = domain
  try {
    const res = await withOfflineSettlement(() => collectDomain(domain), {
      timeoutMs: 5000,
      fastFailIfOffline: false,
    })
    if (!res.ok) {
      toast.error('触发采集失败', res.offline ? res.reason : messageOf(res.error))
      return
    }
    toast.success('已触发按域采集', `域：${datahubDomainLabel(domain)}`)
    await loadAll(true)
  } finally {
    collecting.value = ''
  }
}

onMounted(() => {
  void loadAll(false)
  clockTimer = setInterval(() => {
    if (!document.hidden) nowMs.value = serverNow()
  }, 5000)
})

onBeforeUnmount(() => {
  activeCtrl?.abort()
  activeCtrl = null
  if (clockTimer) {
    clearInterval(clockTimer)
    clockTimer = null
  }
})
</script>

<template>
  <div class="pipe-hub">
    <!-- 统一中枢级连接态横幅：收敛原 5 处冗余虚线离线框，唯一重试入口 -->
    <div v-if="isHubOffline" class="pipe-offline-banner" role="status" aria-label="后端离线横幅">
      <div class="pipe-offline-banner__left">
        <NtBadge tone="warn" dot>后端离线</NtBadge>
        <span class="pipe-offline-banner__title">DataHub / Admin 暂不可达 · 所有未回执指标严格显示 —（绝不以 0 顶替）</span>
        <span class="pipe-offline-banner__reason nt-tabular">{{ hubOfflineDetail }}</span>
      </div>
      <NtButton size="sm" variant="ghost" :loading="loading" @click="refreshAll">刷新全部面板</NtButton>
    </div>

    <div v-if="error" class="pipe-err">
      <NtErrorGuide :error="error" context="数据管线中枢" retry="重试" :retry-loading="loading" @retry="refreshAll" />
    </div>

    <!-- ROW 1：全宽紧凑 · KPI 脉冲带 + 交互式全量拓扑画布 -->
    <section class="nt-terminal-card" aria-label="数据管线中枢与链路拓扑">
      <header class="nt-card-head pipe-head">
        <div class="nt-card-head__left">
          <h2 class="nt-card-head__title">数据管线中枢</h2>
          <NtHint text="外部数据源 → DataHub 全量域降级链 → 决策与执行消费层。按 (域, 源) 流粒度追踪熔断与主备切换，严守「没取到 ≠ 0」纪律。" />
          <button
            type="button"
            class="ready-btn"
            title="查看 /api/ops/readiness 各闸门实测状态"
            @click="readinessOpen = true"
          >
            <NtBadge :tone="readinessBadge.tone" dot>{{ readinessBadge.label }}</NtBadge>
          </button>
          <NtBadge v-if="sourcesLoaded && failoverDomains.length" tone="warn" dot>
            主备接管 {{ failoverDomains.length }} 域
          </NtBadge>
        </div>
        <div class="nt-card-head__actions pipe-head__actions">
          <NtButton
            v-if="isHubOffline"
            size="sm"
            variant="primary"
            :loading="loading"
            title="重新探测后端并拉取全量管线状态"
            @click="refreshAll"
          >
            重连探活
          </NtButton>
          <NtButton
            v-else-if="!auth.isViewer()"
            size="sm"
            variant="primary"
            :loading="collecting === 'daily_bar'"
            title="按域触发日线补采"
            @click="runCollect('daily_bar')"
          >
            补采日线
          </NtButton>
          <NtButton v-if="!isHubOffline" size="sm" variant="quiet" :loading="loading" @click="refreshAll">刷新</NtButton>
          <span ref="moreBtnRef" class="pipe-more-anchor">
            <NtButton
              size="sm"
              variant="ghost"
              aria-label="更多管线操作"
              :aria-expanded="moreMenuOpen"
              @click="toggleMoreMenu"
            >
              ⋯
            </NtButton>
          </span>
          <NtContextMenu
            :open="moreMenuOpen"
            :x="moreMenuX"
            :y="moreMenuY"
            :items="moreMenuItems"
            :ignore-outside="moreBtnRef"
            aria-label="数据管线更多操作"
            @update:open="moreMenuOpen = $event"
          />
        </div>
      </header>

      <!-- 5 格机构级诚实 KPI 条（按 域×源 流粒度统计，未取到严格显 —） -->
      <div class="pipe-kpis">
        <div class="pipe-kpi">
          <span class="pipe-kpi__k">在线数据流 (域×源)</span>
          <span class="pipe-kpi__v nt-tabular">
            <template v-if="sourcesLoaded">{{ summary.streamLive }}<small>/ {{ summary.streamEnabled }}</small></template>
            <template v-else>—<small>/ —</small></template>
          </span>
          <span class="pipe-kpi__s">
            {{ sourcesLoaded ? `全健源 ${summary.sourceHealthy}/${summary.sourceTotal} · 共 ${summary.streamTotal} 流` : 'DataHub 未返回' }}
          </span>
        </div>

        <div class="pipe-kpi">
          <span class="pipe-kpi__k">熔断 / 故障流</span>
          <span class="pipe-kpi__v nt-tabular" :class="{ danger: sourcesLoaded && (summary.streamDown ?? 0) > 0 }">
            {{ sourcesLoaded ? summary.streamDown : '—' }}
          </span>
          <span class="pipe-kpi__s">
            {{ sourcesLoaded ? `涉及 ${summary.sourceFault} 源（含局部域熔断）` : '未核验 · 不以 0 顶替' }}
          </span>
        </div>

        <div class="pipe-kpi">
          <span class="pipe-kpi__k">主备切换 / 降级流</span>
          <span
            class="pipe-kpi__v nt-tabular"
            :class="{ warn: sourcesLoaded && (failoverDomains.length > 0 || (summary.streamDegraded ?? 0) > 0) }"
          >
            {{ sourcesLoaded ? failoverDomains.length : '—' }}<small>域</small>
          </span>
          <span class="pipe-kpi__s">
            {{ sourcesLoaded ? `滞后/半开/未核覆盖 ${summary.streamDegraded} 流` : '未核验 · 域级降级链' }}
          </span>
        </div>

        <div class="pipe-kpi">
          <span class="pipe-kpi__k">断流影响面</span>
          <span class="pipe-kpi__v nt-tabular" :class="{ danger: sourcesLoaded && downList.length > 0 }">
            {{ sourcesLoaded ? downList.length : '—' }}<small>个数据域</small>
          </span>
          <span class="pipe-kpi__s">
            <template v-if="!sourcesLoaded">目录未返回</template>
            <template v-else-if="downList.length">存在无可用源数据域</template>
            <template v-else-if="failoverDomains.length">备源接管 {{ failoverDomains.length }} 域，无完全断流</template>
            <template v-else>各启用域均有活源</template>
          </span>
        </div>

        <div class="pipe-kpi">
          <span class="pipe-kpi__k">数据质量工单</span>
          <span class="pipe-kpi__v nt-tabular" :class="{ warn: qualityLoaded && quality.length > 0 }">
            {{ qualityLoaded ? quality.length : '—' }}<small>条</small>
          </span>
          <span class="pipe-kpi__s">
            {{ qualityLoaded ? `含跨源比对差异 ${reconcileDiffCount} 条` : '工单接口未返回' }}
          </span>
        </div>
      </div>

      <!-- NATS 消费者积压 & 文件单网关 (MiniQMT / 东财) 真实遥测条 -->
      <div class="pipe-infra-strip" aria-label="NATS 总线与文件单网关遥测">
        <div class="pipe-infra-cell" data-testid="nats-telemetry">
          <span class="pipe-infra-cell__k">NATS 总线</span>
          <NtBadge
            :tone="!natsLoaded ? 'neutral' : opsNats?.connected ? ((opsNats.lagTotal ?? 0) > 0 ? 'warn' : 'success') : 'danger'"
            dot
          >
            {{ !natsLoaded ? '未核验' : opsNats?.connected ? '已连通' : '已断开' }}
          </NtBadge>
          <span class="pipe-infra-cell__v nt-tabular">
            积压 {{ natsLoaded && opsNats?.lagTotal != null ? opsNats.lagTotal : '—' }} · 待确认
            {{ natsLoaded && opsNats?.pendingTotal != null ? opsNats.pendingTotal : '—' }}
          </span>
          <span v-if="topLagConsumers.length" class="pipe-infra-cell__sub nt-tabular">
            <span v-for="c in topLagConsumers" :key="c.durable" class="pipe-consumer-chip">
              {{ c.durable }}:{{ c.lag ?? '—' }}<template v-if="c.oldestPendingAgeMs != null && c.oldestPendingAgeMs >= 0"> ({{ formatAgeMs(c.oldestPendingAgeMs) }})</template>
            </span>
          </span>
        </div>

        <div class="pipe-infra-cell" data-testid="broker-files-telemetry">
          <span class="pipe-infra-cell__k">文件单网关 (MiniQMT/东财)</span>
          <NtBadge
            :tone="!brokerFilesLoaded ? 'neutral' : brokerFiles?.available ? ((brokerFiles.leftover ?? 0) > 0 ? 'warn' : 'success') : 'neutral'"
            dot
          >
            {{ !brokerFilesLoaded ? '未核验' : brokerFiles?.available ? '目录在线' : '未启用' }}
          </NtBadge>
          <span class="pipe-infra-cell__v nt-tabular">
            待写 {{ brokerFilesLoaded && brokerFiles?.available && brokerFiles.pending != null ? brokerFiles.pending : '—' }} · 已写
            {{ brokerFilesLoaded && brokerFiles?.available && brokerFiles.written != null ? brokerFiles.written : '—' }} · 已消费
            {{ brokerFilesLoaded && brokerFiles?.available && brokerFiles.consumed != null ? brokerFiles.consumed : '—' }} · 滞留
            <b :class="{ warn: brokerFilesLoaded && brokerFiles?.available && (brokerFiles.leftover ?? 0) > 0 }">
              {{ brokerFilesLoaded && brokerFiles?.available && brokerFiles.leftover != null ? brokerFiles.leftover : '—' }}
            </b>
          </span>
          <span v-if="brokerFilesLoaded && brokerFiles?.lastOk" class="pipe-infra-cell__sub nt-tabular">
            最近成功 {{ clock(brokerFiles.lastOk) }}
          </span>
          <NtHint v-if="brokerFilesLoaded && brokerFiles?.note" :text="brokerFiles.note" />
        </div>
      </div>

      <div class="pipe-topo">
        <NtPipelineTopology
          :catalog="catalog"
          :sources="sources"
          :readiness="readiness"
          :offline="isHubOffline"
          :hub-offline="isHubOffline"
          :offline-reason="hubOfflineDetail"
          :collect-disabled="auth.isViewer() || !!collecting"
          @collect-domain="runCollect"
        >
          <template #inspector="{ node: selectedTopoNode, close, collect }">
            <div class="pipe-topo-actions" role="region" aria-live="polite" aria-label="拓扑选中节点操作">
              <span class="pipe-topo-actions__lbl">
                <NtBadge :tone="selectedTopoNode.status === 'ok' ? 'success' : selectedTopoNode.status === 'down' ? 'danger' : selectedTopoNode.status === 'warn' ? 'warn' : 'neutral'" dot>
                  {{ selectedTopoNode.statusText }}
                </NtBadge>
                <strong>{{ selectedTopoNode.label }}</strong>
                <span v-if="selectedTopoNode.why" class="t2">{{ selectedTopoNode.why }}</span>
              </span>
              <div class="pipe-topo-actions__btns">
                <NtButton
                  v-if="selectedTopoNode.kind === 'domain'"
                  size="sm"
                  variant="primary"
                  :loading="collecting === selectedTopoNode.id"
                  :disabled="isHubOffline || auth.isViewer() || !!collecting"
                  @click="collect(selectedTopoNode.id, true)"
                >
                  补采该域
                </NtButton>
                <NtButton
                  v-if="selectedTopoNode.kind === 'source'"
                  size="sm"
                  variant="ghost"
                  @click="sourceNameFilter = sourceNameFilter === selectedTopoNode.id ? '' : selectedTopoNode.id"
                >
                  {{ sourceNameFilter === selectedTopoNode.id ? '取消筛选源' : '筛选该源' }}
                </NtButton>
                <NtButton
                  v-if="selectedTopoNode.kind === 'domain' || selectedTopoNode.kind === 'source'"
                  size="sm"
                  variant="ghost"
                  @click="emit('open-panel', 'datasource-center')"
                >
                  配置源
                </NtButton>
                <NtButton
                  v-if="selectedTopoNode.kind === 'engine'"
                  size="sm"
                  variant="ghost"
                  @click="readinessOpen = true"
                >
                  查看就绪闸门
                </NtButton>
                <NtButton size="sm" variant="quiet" @click="close">关闭</NtButton>
              </div>
            </div>
          </template>
        </NtPipelineTopology>
      </div>
    </section>

    <!-- ROW 2：两栏 1.3fr : 1fr · 左=数据源状态矩阵 | 右=影响面+PIT/分区健康度 + 调度与到达 -->
    <div class="pipe-row-2">
      <!-- ROW 2 LEFT: 数据源状态矩阵 -->
      <section class="nt-terminal-card" aria-label="数据源状态矩阵">
        <header class="nt-card-head src-head">
          <div class="nt-card-head__left">
            <h2 class="nt-card-head__title">数据源状态矩阵</h2>
            <NtHint text="逐域逐源运行态明细：主备优先级（P0/P1 + 主用标识）、状态（已中文化）、末次/均值延迟（>2× 均值或 >2s 高亮）、连败/熔断、配额与分级新鲜度（实时≤500ms / 情报≤3s / 批处理≤15s，超线才告警）。" />
            <NtBadge v-if="sourcesLoaded && (staleLagCount ?? 0) > 0" tone="warn" dot>
              滞后 {{ staleLagCount }} 流
            </NtBadge>
          </div>
          <div class="nt-card-head__actions">
            <span class="nt-card-head__meta">
              {{ sourcesLoaded ? `${visibleSources.length}/${filteredSources.length}` : '—/—' }}
            </span>
            <button
              v-if="sourceNameFilter"
              type="button"
              class="nd-link"
              @click="sourceNameFilter = ''"
            >
              清除源筛选({{ sourceNameFilter }})
            </button>
            <button
              v-if="sourcesLoaded && filteredSources.length > 14"
              type="button"
              class="nd-link"
              @click="showAllSources = !showAllSources"
            >
              {{ showAllSources ? '收起' : '全部' }}
            </button>
          </div>
        </header>
        <div class="nt-card-subbar src-subbar">
          <div class="nd-seg" role="group" aria-label="按状态筛选">
            <button type="button" class="nd-seg__btn" :aria-pressed="statusFilter === 'all'" @click="statusFilter = 'all'">
              全部<span class="nd-mono">{{ sourcesLoaded ? filterCounts.all : '—' }}</span>
            </button>
            <button type="button" class="nd-seg__btn" :aria-pressed="statusFilter === 'issue'" @click="statusFilter = 'issue'">
              异常<span class="nd-mono">{{ sourcesLoaded ? filterCounts.issue : '—' }}</span>
            </button>
            <button type="button" class="nd-seg__btn" :aria-pressed="statusFilter === 'live'" @click="statusFilter = 'live'">
              在线<span class="nd-mono">{{ sourcesLoaded ? filterCounts.live : '—' }}</span>
            </button>
            <button type="button" class="nd-seg__btn" :aria-pressed="statusFilter === 'off'" @click="statusFilter = 'off'">
              停用<span class="nd-mono">{{ sourcesLoaded ? filterCounts.off : '—' }}</span>
            </button>
          </div>
          <div class="nd-seg" role="group" aria-label="按类别筛选">
            <button type="button" class="nd-seg__btn" :aria-pressed="categoryFilter === 'all'" @click="categoryFilter = 'all'">全类</button>
            <button type="button" class="nd-seg__btn" :aria-pressed="categoryFilter === 'market'" @click="categoryFilter = 'market'">行情</button>
            <button type="button" class="nd-seg__btn" :aria-pressed="categoryFilter === 'intel'" @click="categoryFilter = 'intel'">情报</button>
            <button type="button" class="nd-seg__btn" :aria-pressed="categoryFilter === 'flow_risk'" @click="categoryFilter = 'flow_risk'">资金</button>
          </div>
        </div>

        <div class="src-body">
          <div v-if="!sourcesLoaded" class="hub-inline-placeholder" :class="{ 'is-offline': isHubOffline }" role="status">
            <span class="hub-inline-placeholder__dot" aria-hidden="true" />
            <span class="nd-mono">— / —</span>
            <span>等待连接 · 数据源状态矩阵暂不可核验</span>
          </div>

          <div v-else-if="!visibleSources.length" class="src-empty">
            当前筛选条件下无匹配数据源。
          </div>

          <div v-else class="src-scroll" tabindex="0" role="region" aria-label="数据源状态，可横向滚动">
            <table class="nd-tbl src-tbl">
              <thead>
                <tr>
                  <th scope="col">数据源</th>
                  <th scope="col">数据域</th>
                  <th scope="col">主备/优先级</th>
                  <th scope="col">状态</th>
                  <th scope="col" class="r">延迟/均值</th>
                  <th scope="col">连败/熔断</th>
                  <th scope="col" class="r">配额</th>
                  <th scope="col" class="r">成功率</th>
                  <th scope="col" class="r">7 日可用</th>
                  <th scope="col" class="r">最近成功</th>
                </tr>
              </thead>
              <tbody>
                <tr
                  v-for="s in visibleSources"
                  :key="s.id || `${s.name}-${rawDomainOf(s)}`"
                  :class="{ 'src-row--failover': isBackupActive(s) }"
                >
                  <td class="name" :title="impactText(s) ? `依赖：${impactText(s)}` : s.name">{{ s.name }}</td>
                  <td class="t2">{{ domainOf(s) }}</td>
                  <td>
                    <span class="src-prio nd-mono">{{ priorityLabel(s) }}</span>
                    <span
                      v-if="s.active"
                      class="nd-tag src-active-tag"
                      :class="isBackupActive(s) ? 'nd-tag--warn' : 'nd-tag--accent'"
                    >
                      {{ isBackupActive(s) ? '备源主用' : '主用' }}
                    </span>
                  </td>
                  <td><span class="nd-state" :class="statusTone(s)">{{ statusText(s) }}</span></td>
                  <td
                    class="r nd-mono"
                    :class="
                      latencySlaLevel(s) === 'danger'
                        ? 'danger sla-strong'
                        : latencySlaLevel(s) === 'warn'
                          ? 'warn sla-strong'
                          : ''
                    "
                    :title="latencyTitle(s)"
                  >
                    {{ latencyPairText(s) }}
                  </td>
                  <td :title="failureTitle(s)">
                    <span
                      class="nd-mono src-cf"
                      :class="
                        (s.consecutiveFailures ?? 0) >= 3
                          ? 'danger sla-strong'
                          : (s.consecutiveFailures ?? 0) >= 1
                            ? 'warn'
                            : 't2'
                      "
                    >
                      {{ s.consecutiveFailures != null ? s.consecutiveFailures : '—' }}
                    </span>
                    <span class="nd-tag src-brk-tag nd-mono" :class="breakerBadge(s).cls">
                      {{ breakerBadge(s).label }}
                    </span>
                  </td>
                  <td class="r nd-mono" :class="quotaText(s).tone" :title="quotaText(s).title">
                    {{ quotaText(s).text }}
                  </td>
                  <td class="r nd-mono">{{ ratioPct(s.successRate, 1) }}</td>
                  <td class="r nd-mono" :class="availText(s).tone" :title="availText(s).title">{{ availText(s).text }}</td>
                  <td class="r nd-mono t2" :title="freshnessLagOf(s).title">
                    <span>{{ s.lastAt ? clock(s.lastAt) : '—' }}</span>
                    <span
                      v-if="freshnessLagOf(s).stale"
                      class="nd-tag src-lag-tag nd-mono"
                      :class="freshnessLagOf(s).severity === 'danger' ? 'nd-tag--danger' : 'nd-tag--warn'"
                    >
                      {{ freshnessLagOf(s).badgeText }}
                    </span>
                  </td>
                </tr>
              </tbody>
            </table>
          </div>
        </div>
      </section>

      <!-- ROW 2 RIGHT: 影响面 + PIT/分区健康度 + 调度与到达 -->
      <div class="pipe-stack">
        <section class="nt-terminal-card pit-card" aria-label="影响面与 PIT 分区健康度">
          <header class="nt-card-head">
            <div class="nt-card-head__left">
              <h2 class="nt-card-head__title">影响面 · PIT / 分区健康度</h2>
              <NtHint text="某数据域全部启用源均熔断时判为断流；主源故障由备源接管时高亮主备切换；三枚完整性徽章严格区分「已核验」与「源活跃·未核验覆盖」，杜绝假绿。" />
            </div>
            <div class="nt-card-head__actions">
              <span class="nt-card-head__meta">
                断开 {{ sourcesLoaded ? `${downList.length} 个数据域` : '— 个数据域' }}
              </span>
            </div>
          </header>

          <div class="pit-body">
            <!-- PIT & 分区完整性三核徽章（严禁未核验假绿） -->
            <div class="pit-grid">
              <div v-for="b in integrityBadges" :key="b.key" class="pit-item" :title="b.title">
                <div class="pit-item__top">
                  <span class="pit-item__lbl">{{ b.label }}</span>
                  <NtBadge :tone="b.tone" dot>{{ b.status }}</NtBadge>
                </div>
                <span class="pit-item__meta nt-tabular">{{ b.meta }}</span>
              </div>
            </div>

            <!-- 主备切换实时告警块（P0 故障 -> P1+ 接管） -->
            <div v-if="sourcesLoaded && failoverDomains.length" class="impact impact--failover" aria-label="主备切换数据域">
              <div v-for="f in failoverDomains" :key="f.domain" class="impact__row">
                <span class="impact__k">主备切换</span>
                <span class="impact__v">
                  <span class="nd-tag nd-tag--warn">{{ f.label }}</span>
                  <span class="nd-mono t2">
                    P0 {{ f.primarySource }} ({{ localizeBreakerState(f.primaryState, true).label }}) → P{{ f.servingPriority }} {{ f.servingSource }} 主用
                  </span>
                </span>
              </div>
            </div>

            <!-- 影响面结论 -->
            <div v-if="!sourcesLoaded" class="hub-inline-placeholder hub-inline-placeholder--flush" :class="{ 'is-offline': isHubOffline }">
              <span class="hub-inline-placeholder__dot" aria-hidden="true" />
              <span class="nd-mono">— 个数据域</span>
              <span>等待连接 · 数据源目录未返回，暂无法核验断流影响面</span>
            </div>
            <div v-else-if="!downList.length" class="pit-ok">
              <span class="nd-state nd-state--ok">
                {{ failoverDomains.length ? `各启用域均有活源（含 ${failoverDomains.length} 域由备源接管），暂无完全断流。` : '全部已启用数据域均至少存在 1 个可用源，模板与区块无断流影响。' }}
              </span>
            </div>
            <div v-else class="impact">
              <div class="impact__row">
                <span class="impact__k">断开数据域</span>
                <span class="impact__v">
                  <span v-for="d in downList" :key="d" class="nd-tag nd-tag--danger">{{ datahubDomainLabel(d) }}</span>
                </span>
              </div>
              <div class="impact__row">
                <span class="impact__k">受影响模板</span>
                <span class="impact__v">
                  <template v-if="impact.templates.length">
                    <span v-for="t in impact.templates" :key="t" class="nd-tag nd-tag--warn">{{ strategyLabel(t) }}</span>
                  </template>
                  <span v-else class="t2">无</span>
                </span>
              </div>
              <div class="impact__row">
                <span class="impact__k">缺失区块</span>
                <span class="impact__v t2">{{ impact.blocks.join('、') || '无' }}</span>
              </div>
              <div v-if="impact.brain.length" class="impact__row">
                <span class="impact__k">智脑维度</span>
                <span class="impact__v t2">{{ impact.brain.join('、') }}</span>
              </div>
            </div>

            <!-- 近 7 日主源中断摘录 -->
            <div v-if="interruptions.length" class="impact impact--int">
              <div v-for="o in interruptions" :key="o.domain + o.source + o.at" class="impact__row">
                <span class="impact__k">主源中断</span>
                <span class="impact__v t2">
                  <span class="nd-tag" :class="o.backAt ? '' : 'nd-tag--danger'">{{ o.backAt ? '已恢复' : '中断中' }}</span>
                  {{ datahubDomainLabel(o.domain) }} · {{ o.source }}
                  <span class="nd-mono">{{ o.at.slice(5, 10) }} {{ clock(o.at) }}<template v-if="o.backAt"> → {{ clock(o.backAt) }}</template></span>
                </span>
              </div>
            </div>
          </div>
        </section>

        <PipeTaskRuns ref="taskRunsRef" :hub-offline="isHubOffline" :offline-reason="hubOfflineDetail" />
      </div>
    </div>

    <!-- ROW 3：两栏 1fr : 1fr · 左=数据回补 | 右=数据质量工单 + 大模型 & Kronos 算力用量 -->
    <div class="pipe-row-3">
      <PipeBackfill
        ref="pipeBackfillRef"
        :hub-offline="isHubOffline"
        :offline-reason="hubOfflineDetail"
        @completed="refreshAll"
      />

      <div class="pipe-stack">
        <section class="nt-terminal-card" aria-label="数据质量工单">
          <header class="nt-card-head">
            <div class="nt-card-head__left">
              <h2 class="nt-card-head__title">数据质量工单</h2>
              <NtHint text="最近 20 条跨源比对差异、缺数、过期或 PIT 异常工单，显式列出标的、交易日、检查项与对照源，支持一键触发回补/补采修复；离线时诚实显 — 条。" />
            </div>
            <div class="nt-card-head__actions">
              <span class="nt-card-head__meta">{{ qualityLoaded ? `${quality.length} 条` : '— 条' }}</span>
            </div>
          </header>

          <div class="qual-body">
            <div v-if="!qualityLoaded" class="hub-inline-placeholder" :class="{ 'is-offline': isHubOffline }" role="status">
              <span class="hub-inline-placeholder__dot" aria-hidden="true" />
              <span class="nd-mono">— 条</span>
              <span>等待连接 · 数据质量工单暂不可核验</span>
            </div>

            <div v-else-if="!quality.length" class="qual-empty">
              <span class="nd-state nd-state--ok">最近 20 条窗口无未闭环数据质量工单（已核验）。</span>
            </div>

            <div v-else class="qual-scroll">
              <table class="nd-tbl qual-tbl">
                <thead>
                  <tr>
                    <th scope="col">数据域</th>
                    <th scope="col">检查项</th>
                    <th scope="col">标的 / 日期</th>
                    <th scope="col">严重度</th>
                    <th scope="col">源 / 对照源</th>
                    <th scope="col">问题描述</th>
                    <th scope="col" class="r">命中</th>
                    <th scope="col" class="r">操作</th>
                  </tr>
                </thead>
                <tbody>
                  <tr v-for="q in quality.slice(0, 20)" :key="q.id || `${q.domain}-${q.symbol}-${q.checkName}-${q.tradeDate}`">
                    <td class="t2">{{ datahubDomainLabel(q.domain) }}</td>
                    <td class="nd-mono qual-check">{{ q.checkName || '—' }}</td>
                    <td class="nd-mono t2">
                      <span>{{ q.symbol || '—' }}</span>
                      <span v-if="q.tradeDate" class="qual-date"> {{ q.tradeDate }}</span>
                    </td>
                    <td><NtBadge :tone="severityTone(q.severity)">{{ q.severity || '—' }}</NtBadge></td>
                    <td class="nd-mono">
                      <span>{{ q.source || '—' }}</span>
                      <span v-if="q.otherSource" class="nd-tag nd-tag--warn qual-diff-tag" :title="`跨源比对对照源：${q.otherSource}`">
                        ↔ {{ q.otherSource }}
                      </span>
                    </td>
                    <td class="wrap">{{ q.message || '—' }}</td>
                    <td class="r nd-mono">{{ q.hits ?? '—' }}</td>
                    <td class="r">
                      <NtButton
                        size="sm"
                        variant="quiet"
                        :disabled="auth.isViewer() || isHubOffline || !q.domain"
                        @click="repairQualityIssue(q)"
                      >
                        修复
                      </NtButton>
                    </td>
                  </tr>
                </tbody>
              </table>
            </div>
          </div>
        </section>

        <PipeModelUsage
          ref="modelUsageRef"
          :hub-offline="isHubOffline"
          :offline-reason="hubOfflineDetail"
          @open-panel="(id) => emit('open-panel', id)"
        />
      </div>
    </div>

    <!-- 就绪闸门详情弹框（收敛批量状态，AGENTS §6 #19） -->
    <NtModal
      :open="readinessOpen"
      title="运行就绪探针（/api/ops/readiness）"
      width="600px"
      @update:open="readinessOpen = $event"
    >
      <div v-if="readinessLoaded && readiness" class="gate-list">
        <p class="gate-asof nt-tabular">探针时刻：{{ readiness.asOf ? clock(readiness.asOf) : '—' }}</p>
        <div v-for="g in readiness.gates" :key="g.gate" class="gate-row">
          <NtBadge :tone="gateTone(g.state)" dot>{{ g.state }}</NtBadge>
          <span class="gate-row__name nt-tabular">{{ g.gate }}</span>
          <span class="gate-row__why">{{ g.why || '正常' }}</span>
          <span v-if="g.progress" class="gate-row__prog nt-tabular">{{ g.progress.done }}/{{ g.progress.total }}</span>
        </div>
      </div>
      <p v-else class="gate-empty">
        尚未从 /api/ops/readiness 获取到闸门快照，拓扑中的消费引擎状态诚实显示为「未知（—）」。
      </p>
    </NtModal>
  </div>
</template>

<style scoped>
.pipe-hub {
  display: flex;
  flex-direction: column;
  gap: 10px;
  min-width: 0;
}

/* ── Unified Hub-Level Offline Reachability Banner ─────────────────────── */
.pipe-offline-banner {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  padding: 7px 12px;
  border: 1px solid var(--nt-border-1);
  border-left: 2px solid var(--nt-warn);
  border-radius: var(--nt-radius-m);
  background: var(--nt-data-inset);
}

.pipe-offline-banner__left {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px 10px;
  min-width: 0;
}

.pipe-offline-banner__title {
  font-size: var(--nt-fs-caption);
  font-weight: 500;
  color: var(--nt-text-1);
}

.pipe-offline-banner__reason {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

/* ── Crisp Solid Hairline Inline Placeholders (Zero Dashed Boxes) ──────── */
.hub-inline-placeholder {
  margin: 8px 12px;
  padding: 7px 10px;
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px 8px;
  border: 1px solid var(--nt-border-0);
  border-radius: var(--nt-radius-s);
  background: var(--nt-data-inset);
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.hub-inline-placeholder--flush {
  margin: 0;
}

.hub-inline-placeholder.is-offline {
  border-left: 2px solid var(--nt-warn);
}

.hub-inline-placeholder__dot {
  width: 6px;
  height: 6px;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-border-2);
  flex-shrink: 0;
}

.hub-inline-placeholder.is-offline .hub-inline-placeholder__dot {
  background: var(--nt-warn);
}

.pipe-err {
  min-width: 0;
}

.pipe-head {
  flex-wrap: nowrap;
  height: var(--nt-card-head-h, 34px);
  overflow: hidden;
}

.pipe-head__actions {
  gap: 6px;
  flex-wrap: nowrap;
}

.pipe-more-anchor {
  display: inline-flex;
}

.pipe-infra-strip {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  border-bottom: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
}

.pipe-infra-cell {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px 8px;
  padding: 6px 12px;
  min-width: 0;
  font-size: var(--nt-fs-micro);
}

.pipe-infra-cell + .pipe-infra-cell {
  border-left: 1px solid var(--nt-border-0);
}

.pipe-infra-cell__k {
  font-weight: 600;
  color: var(--nt-text-2);
  white-space: nowrap;
}

.pipe-infra-cell__v {
  color: var(--nt-text-1);
}

.pipe-infra-cell__sub {
  display: inline-flex;
  flex-wrap: wrap;
  gap: 4px;
  color: var(--nt-text-3);
}

.pipe-consumer-chip {
  padding: 0 5px;
  border: 1px solid var(--nt-border-0);
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-1);
  color: var(--nt-text-2);
}

.pipe-topo-actions {
  margin-top: 8px;
  padding: 6px 10px;
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 8px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  background: var(--nt-data-inset);
  font-size: var(--nt-fs-caption);
}

.pipe-topo-actions__lbl {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
  min-width: 0;
  color: var(--nt-text-1);
}

.pipe-topo-actions__btns {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-shrink: 0;
}

.src-subbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  height: 28px;
  padding: 0 12px;
  border-bottom: 1px solid var(--nt-border-0);
  background: var(--nt-bg-1);
  overflow-x: auto;
}

.src-lag-tag {
  margin-left: 5px;
  height: 18px;
  padding: 0 5px;
}

.ready-btn {
  padding: 0;
  border: 0;
  background: none;
  cursor: pointer;
  flex-shrink: 0;
}

.ready-btn:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
  border-radius: var(--nt-radius-s);
}

/* ── Row 1: 5-cell compact institutional KPI bar ────────────────────────── */
.pipe-kpis {
  display: grid;
  grid-template-columns: repeat(5, minmax(0, 1fr));
  border-bottom: 1px solid var(--nt-border-0);
  background: var(--nt-bg-1);
}

.pipe-kpi {
  display: grid;
  gap: 2px;
  padding: 8px 14px 10px;
  min-width: 0;
}

.pipe-kpi + .pipe-kpi {
  border-left: 1px solid var(--nt-border-0);
}

.pipe-kpi__k {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.pipe-kpi__v {
  font-size: var(--nt-fs-num-lg);
  line-height: 24px;
  font-weight: 600;
  letter-spacing: -0.02em;
  color: var(--nt-text-0);
  white-space: nowrap;
}

.pipe-kpi__v small {
  margin-left: 3px;
  font-family: var(--nt-font-sans);
  font-size: var(--nt-fs-caption);
  font-weight: 400;
  color: var(--nt-text-3);
}

.pipe-kpi__v.warn {
  color: var(--nt-warn);
}

.pipe-kpi__v.danger {
  color: var(--nt-danger);
}

.pipe-kpi__s {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.pipe-topo {
  padding: 8px 12px 10px;
  background: var(--nt-bg-1);
}

/* ── Row 2 & Row 3: Tight 2-Col Ops Grids ───────────────────────────────── */
.pipe-row-2 {
  display: grid;
  grid-template-columns: minmax(0, 1.3fr) minmax(0, 1fr);
  gap: 10px;
  align-items: start;
  min-width: 0;
}

.pipe-row-3 {
  display: grid;
  grid-template-columns: minmax(0, 1fr) minmax(0, 1fr);
  gap: 10px;
  align-items: start;
  min-width: 0;
}

.pipe-stack {
  display: flex;
  flex-direction: column;
  gap: 10px;
  min-width: 0;
}

/* ── Source Matrix Card ─────────────────────────────────────────────────── */
.src-head {
  flex-wrap: nowrap;
  height: var(--nt-card-head-h, 34px);
  overflow: hidden;
}

.src-body {
  background: var(--nt-data-bg);
}

.src-empty {
  padding: 16px 12px;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.src-scroll {
  max-height: 410px;
  overflow: auto;
}

.src-tbl th {
  position: sticky;
  top: 0;
  z-index: 1;
  background: var(--nt-bg-1);
  height: 28px;
  padding: 0 7px;
  font-size: var(--nt-fs-micro);
}

.src-tbl td {
  height: 30px;
  padding: 0 7px;
  font-size: var(--nt-fs-caption);
}

.src-tbl th:first-child,
.src-tbl td:first-child {
  padding-left: 12px;
}

.src-tbl th:last-child,
.src-tbl td:last-child,
.qual-tbl th:last-child,
.qual-tbl td:last-child {
  position: sticky;
  right: 0;
  padding-right: 12px;
  border-left: 1px solid var(--nt-border-1);
  background: var(--nt-data-bg);
  white-space: nowrap;
}

.src-tbl th:last-child,
.qual-tbl th:last-child {
  z-index: 2;
  background: var(--nt-bg-1);
}

.src-scroll:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: -2px;
}

.src-row--failover td:first-child {
  box-shadow: inset 2px 0 0 var(--nt-warn);
}

.src-prio {
  color: var(--nt-text-2);
  font-size: var(--nt-fs-micro);
}

.src-active-tag {
  margin-left: 5px;
  height: 18px;
  padding: 0 5px;
}

.src-cf {
  display: inline-block;
  min-width: 14px;
}

.src-brk-tag {
  margin-left: 5px;
  height: 18px;
  padding: 0 5px;
}

.sla-strong {
  font-weight: 600;
}

.name {
  font-weight: 500;
}

/* ── Impact + PIT/Partition Integrity Card ──────────────────────────────── */
.pit-card {
  container: pit-card / inline-size;
}

.pit-body {
  padding: 10px 12px 12px;
  display: grid;
  gap: 8px;
  background: var(--nt-data-bg);
}

.pit-grid {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 6px;
}

.pit-item {
  display: grid;
  gap: 4px;
  padding: 6px 8px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-1);
  min-width: 0;
}

.pit-item__top {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 4px;
  min-width: 0;
}

.pit-item__lbl {
  font-size: var(--nt-fs-micro);
  font-weight: 600;
  color: var(--nt-text-2);
  white-space: nowrap;
  flex-shrink: 0;
}

.pit-item__top :deep(.nt-badge) {
  padding: 1px 6px;
  font-size: var(--nt-fs-micro);
  line-height: 16px;
  flex-shrink: 0;
}

.pit-item__meta {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

@container pit-card (max-width: 440px) {
  .pit-grid {
    grid-template-columns: minmax(0, 1fr);
  }
}

.pit-ok {
  padding: 7px 10px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-bg-1);
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
}

.impact {
  display: grid;
  border: 1px solid var(--nt-border-0);
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-1);
  padding: 0 10px;
}

.impact--failover {
  border-left: 2px solid var(--nt-warn);
}

.impact__row {
  display: grid;
  grid-template-columns: 82px minmax(0, 1fr);
  gap: 8px;
  align-items: center;
  min-height: 28px;
  padding: 4px 0;
  border-top: 1px solid var(--nt-border-0);
  font-size: var(--nt-fs-caption);
}

.impact__row:first-child {
  border-top: 0;
}

.impact__k {
  color: var(--nt-text-3);
  white-space: nowrap;
}

.impact__v {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 4px 6px;
  line-height: 1.4;
}

/* ── Quality Issues Card ────────────────────────────────────────────────── */
.qual-body {
  background: var(--nt-data-bg);
}

.qual-empty {
  padding: 12px;
  font-size: var(--nt-fs-caption);
}

.qual-scroll {
  max-height: 210px;
  overflow: auto;
  container-type: inline-size;
}

.qual-tbl th {
  position: sticky;
  top: 0;
  z-index: 1;
  background: var(--nt-bg-1);
  height: 28px;
  padding: 0 7px;
  font-size: var(--nt-fs-micro);
}

.qual-tbl td {
  height: 30px;
  padding: 0 7px;
  font-size: var(--nt-fs-caption);
}

.qual-tbl th:first-child,
.qual-tbl td:first-child {
  padding-left: 12px;
}

/* 窄卡片收紧列间距，给命中次数和固定操作列留出完整宽度。 */
@container (max-width: 660px) {
  .qual-tbl th:not(:first-child, :last-child),
  .qual-tbl td:not(:first-child, :last-child) {
    padding-inline: 4px;
  }

  .qual-tbl td.wrap {
    min-width: 112px;
    overflow-wrap: anywhere;
  }
}

.qual-check {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-1);
}

.qual-date {
  display: block;
  white-space: nowrap;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.qual-diff-tag {
  margin-left: 5px;
  height: 18px;
  padding: 0 5px;
}

/* ── Readiness Modal ────────────────────────────────────────────────────── */
.gate-list {
  display: grid;
  gap: 8px;
}

.gate-asof {
  margin: 0;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.gate-row {
  display: grid;
  grid-template-columns: 82px 136px minmax(0, 1fr) auto;
  align-items: center;
  gap: 8px;
  padding: 8px 10px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-bg);
  font-size: var(--nt-fs-caption);
}

.gate-row__name {
  color: var(--nt-text-1);
  font-weight: 500;
}

.gate-row__why {
  color: var(--nt-text-2);
}

.gate-row__prog {
  color: var(--nt-accent);
  font-size: var(--nt-fs-micro);
}

.gate-empty {
  margin: 0;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.warn {
  color: var(--nt-warn);
}

.danger {
  color: var(--nt-danger);
}

.t2 {
  color: var(--nt-text-2);
}

@media (max-width: 1180px) {
  .pipe-kpis {
    grid-template-columns: repeat(auto-fit, minmax(150px, 1fr));
  }

  .pipe-infra-strip,
  .pipe-row-2,
  .pipe-row-3 {
    grid-template-columns: minmax(0, 1fr);
  }

  .pipe-infra-cell + .pipe-infra-cell {
    border-left: 0;
    border-top: 1px solid var(--nt-border-0);
  }
}

@media (max-width: 720px) {
  .pit-grid {
    grid-template-columns: minmax(0, 1fr);
  }
}
</style>
