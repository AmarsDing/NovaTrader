<script setup lang="ts">
/**
 * 多源数据采集与降级链拓扑图（V2 曜石终端精校 + 真实健康探针）：
 * - 全量展示所有数据源与全部数据域（无硬截断，移除 336px 高度裁切），兼容 DataSource.domain 与 DataSource.kind；
 * - 边按实时运行态动态着色：主用 serving（--nt-accent）/ 备用 standby（--nt-border-2）/
 *   熔断 tripped（--nt-danger 虚线）/ 半开 half_open（--nt-warn）；
 * - 复用 @/view/impact-map 的 IMPACT_MAP 推导域→消费引擎映射，杜绝与业务影响面表漂移；
 * - 支持 hubOffline 紧凑离线模式，移除虚线离线框；
 * - 决策消费层（market / brain / risk）严格对接 /api/ops/readiness 真实探针，
 *   离线或探针缺席时诚实标注 'unknown'（「没取到 ≠ 0」）。
 * 纯视觉组件（禁引 store / router）。
 */
import { computed, ref } from 'vue'
import type { DataSource, SourceCatalog } from '@/api/datahub'
import type { OpsReadiness, ReadinessGate } from '@/api/ops'
import { sourceStatus } from '@/display/source-rows'
import { datahubDomainLabel } from '@/utils/format'
import { IMPACT_MAP, type ImpactEntry } from '@/view/impact-map'

const props = withDefaults(
  defineProps<{
    catalog: SourceCatalog | null
    sources: DataSource[]
    /** 真实 /api/ops/readiness 探针快照；未传入或接口离线时消费引擎诚实显 unknown。 */
    readiness?: OpsReadiness | null
    /** 后端离线标记（由宿主传入），用于立即呈现结构化离线态而非空白。 */
    offline?: boolean
    /** 紧凑型中心离线模式（与 offline 等价触发，并以紧凑条呈现，无虚线大框）。 */
    hubOffline?: boolean
    offlineReason?: string
  }>(),
  { readiness: null, offline: false, hubOffline: false, offlineReason: '' },
)

type NodeStatus = 'ok' | 'warn' | 'down' | 'off' | 'unknown'
type EdgeState = 'serving' | 'standby' | 'tripped' | 'half_open'
type StatusFilter = 'all' | 'ok' | 'issue' | 'off'
type DomainGroup = 'all' | 'market' | 'intel' | 'flow_risk'

interface TopoNode {
  id: string
  label: string
  status: NodeStatus
  statusText: string
  why?: string
  y: number
}

interface TopoEdge {
  fromId: string
  toId: string
  x1: number
  y1: number
  x2: number
  y2: number
  active: boolean
  state: EdgeState
}

const isOffline = computed(() => Boolean(props.offline || props.hubOffline))

const statusFilter = ref<StatusFilter>('all')
const domainGroup = ref<DomainGroup>('all')
const zoom = ref(1)
const focusKey = ref('')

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

const IMPACT_BY_DOMAIN = new Map<string, ImpactEntry>(IMPACT_MAP.map((entry) => [entry.domain, entry]))

const DOMAIN_IMPACT_ALIAS: Record<string, string> = {
  quote: 'snapshot',
  limit: 'limit_pool',
}

/** 从 IMPACT_MAP 统一推导数据域消费引擎，消除重复维护的静态映射表。 */
function consumersForDomain(domain: string): string[] {
  const entry = IMPACT_BY_DOMAIN.get(domain) ?? IMPACT_BY_DOMAIN.get(DOMAIN_IMPACT_ALIAS[domain] ?? '')
  if (!entry) return ['brain']
  const targets: string[] = []
  const hasMarket =
    entry.templates.length > 0 ||
    entry.blocks.some(
      (b) =>
        b.includes('作战中枢') ||
        b.includes('个股全景') ||
        b.includes('盘面') ||
        b.includes('天梯') ||
        b.includes('主线板块') ||
        b.includes('全部页面'),
    )
  const hasBrain =
    Boolean(entry.brain) || entry.blocks.some((b) => b.includes('智脑') || b.includes('情报与追踪'))
  const hasRisk = entry.blocks.some(
    (b) => b.includes('风控') || b.includes('监管风险') || b.includes('执行舱'),
  )
  if (hasMarket) targets.push('market')
  if (hasBrain) targets.push('brain')
  if (hasRisk) targets.push('risk')
  return targets.length ? targets : ['brain']
}

function domainOfSource(s: DataSource): string {
  return String(s.domain || s.kind || '')
}

function domainGroupOf(domain: string): DomainGroup {
  if (MARKET_DOMAINS.has(domain)) return 'market'
  if (INTEL_DOMAINS.has(domain)) return 'intel'
  return 'flow_risk'
}

function statusLabelOf(s: NodeStatus): string {
  switch (s) {
    case 'ok':
      return '正常'
    case 'warn':
      return '预警'
    case 'down':
      return '异常'
    case 'off':
      return '未启用'
    default:
      return '未知'
  }
}

function aggStatus(name: string): NodeStatus {
  if (!props.sources.length) return 'unknown'
  const rows = props.sources.filter((r) => r.name === name)
  if (!rows.length) return 'off'
  const states = rows.map((r) => sourceStatus(r))
  if (states.some((s) => s === 'live' || s === 'ok')) {
    return states.some((s) => s === 'down' || s === 'stale') ? 'warn' : 'ok'
  }
  if (states.some((s) => s === 'stale')) return 'warn'
  if (states.some((s) => s === 'down')) return 'down'
  return 'off'
}

function matchesStatusFilter(st: NodeStatus): boolean {
  if (statusFilter.value === 'all') return true
  if (statusFilter.value === 'ok') return st === 'ok'
  if (statusFilter.value === 'issue') return st === 'warn' || st === 'down' || st === 'unknown'
  return st === 'off'
}

const allSourceIds = computed<string[]>(() => {
  const fromCatalog = props.catalog?.sources.map((s) => s.id) ?? []
  const fromRuntime = props.sources.map((s) => s.name)
  return [...new Set([...fromCatalog, ...fromRuntime])].filter(Boolean)
})

const allDomainEntries = computed(() => {
  if (props.catalog?.domains.length) return props.catalog.domains
  const names = [...new Set(props.sources.map(domainOfSource).filter(Boolean))]
  return names.map((name) => ({
    name,
    defaultChain: [...new Set(props.sources.filter((s) => domainOfSource(s) === name).map((s) => s.name))],
    candidates: [] as string[],
  }))
})

const ROW_STEP_SRC = 36
const ROW_STEP_DOM = 36
const NODE_H = 28
const ENG_H = 38

const sourceNodes = computed<TopoNode[]>(() => {
  const filtered = allSourceIds.value.filter((id) => matchesStatusFilter(aggStatus(id)))
  return filtered.map((id, idx) => {
    const st = aggStatus(id)
    return {
      id,
      label: id,
      status: st,
      statusText: statusLabelOf(st),
      y: 28 + idx * ROW_STEP_SRC,
    }
  })
})

function domainChainStatus(chain: string[]): NodeStatus {
  if (!chain.length) return 'off'
  if (!props.sources.length) return 'unknown'
  const states = chain.map((src) => aggStatus(src))
  if (states.every((st) => st === 'off')) return 'off'
  const activeStates = states.filter((st) => st !== 'off')
  if (!activeStates.length) return 'off'
  if (activeStates.every((st) => st === 'unknown')) return 'unknown'
  const okCount = activeStates.filter((st) => st === 'ok').length
  const warnCount = activeStates.filter((st) => st === 'warn').length
  const downCount = activeStates.filter((st) => st === 'down').length
  const unknownCount = activeStates.filter((st) => st === 'unknown').length
  if (okCount > 0) {
    return warnCount > 0 || downCount > 0 || unknownCount > 0 ? 'warn' : 'ok'
  }
  if (warnCount > 0) return 'warn'
  if (downCount > 0) return 'down'
  return 'unknown'
}

const domainNodes = computed<TopoNode[]>(() => {
  const list = allDomainEntries.value
    .filter((d) => domainGroup.value === 'all' || domainGroupOf(d.name) === domainGroup.value)
    .map((d) => {
      const status = domainChainStatus(d.defaultChain)
      return {
        id: d.name,
        label: datahubDomainLabel(d.name),
        status,
        statusText: statusLabelOf(status),
      }
    })
    .filter((d) => matchesStatusFilter(d.status))

  return list.map((d, idx) => ({
    ...d,
    y: 28 + idx * ROW_STEP_DOM,
  }))
})

/** 将 /api/ops/readiness 的多道闸门合并为单节点真实健康态（fail-closed：down > unknown > warn > ok）。 */
function probeEngineHealth(gateNames: string[], requiredGateNames: string[]): { status: NodeStatus; why: string } {
  const gates = props.readiness?.gates
  if (!gates || !gates.length) {
    return { status: 'unknown', why: '未接入 /api/ops/readiness 健康探针（按未知处理，不伪造正常）' }
  }
  const byName = new Map<string, ReadinessGate>(gates.map((g) => [g.gate, g]))
  const matched = gateNames.map((name) => byName.get(name)).filter((g): g is ReadinessGate => Boolean(g))
  const missingReq = requiredGateNames.filter((name) => !byName.has(name))
  if (!matched.length || missingReq.length === requiredGateNames.length) {
    return { status: 'unknown', why: `就绪探针缺少对应闸门（${requiredGateNames.join(' / ')}）` }
  }
  const rank: Record<ReadinessGate['state'], number> = { down: 4, unknown: 3, warn: 2, ok: 1 }
  let worst: ReadinessGate['state'] = 'ok'
  const reasons: string[] = []
  for (const g of matched) {
    if (rank[g.state] > rank[worst]) worst = g.state
    if (g.state !== 'ok' && g.why) reasons.push(`${g.gate}: ${g.why}`)
  }
  if (missingReq.length > 0 && rank.unknown > rank[worst]) {
    worst = 'unknown'
    reasons.push(`缺少闸门: ${missingReq.join(', ')}`)
  }
  return {
    status: worst,
    why: reasons.join('；') || '所有关联就绪闸门通过',
  }
}

const contentHeight = computed(() => {
  const srcH = sourceNodes.value.length * ROW_STEP_SRC + 40
  const domH = domainNodes.value.length * ROW_STEP_DOM + 40
  const engH = 3 * 64 + 60
  return Math.max(220, srcH, domH, engH)
})

const engineNodes = computed<TopoNode[]>(() => {
  const h = contentHeight.value
  const step = Math.min(84, Math.max(54, Math.floor((h - 76) / 3)))
  const startY = Math.max(36, Math.floor((h - step * 2 - ENG_H) / 2))

  const marketHealth = probeEngineHealth(['datahub_sources', 'config'], ['datahub_sources'])
  const brainHealth = probeEngineHealth(['llm_config'], ['llm_config'])
  const riskHealth = probeEngineHealth(
    ['risk_engine', 'risk_killswitch', 'risk_config', 'broker_gw', 'sim_admission'],
    ['risk_engine', 'risk_killswitch'],
  )

  return [
    {
      id: 'market',
      label: '市场情绪气候 (market)',
      status: marketHealth.status,
      statusText: statusLabelOf(marketHealth.status),
      why: marketHealth.why,
      y: startY,
    },
    {
      id: 'brain',
      label: '四维智脑研判 (brain)',
      status: brainHealth.status,
      statusText: statusLabelOf(brainHealth.status),
      why: brainHealth.why,
      y: startY + step,
    },
    {
      id: 'risk',
      label: '风控试算与执行 (risk)',
      status: riskHealth.status,
      statusText: statusLabelOf(riskHealth.status),
      why: riskHealth.why,
      y: startY + step * 2,
    },
  ]
})

const COL_X = [16, 336, 656]
const NODE_W = 224
const ENG_W = 288

/** 依据单条源×域实时断路器与主备态判定边运行状态。 */
function resolveSrcEdgeState(srcId: string, domainId: string, isPrimaryCandidate: boolean, fallbackStatus: NodeStatus): EdgeState {
  const exact = props.sources.filter((r) => r.name === srcId && domainOfSource(r) === domainId)
  const rows = exact.length ? exact : props.sources.filter((r) => r.name === srcId)
  if (!rows.length) {
    if (fallbackStatus === 'down') return 'tripped'
    if (fallbackStatus === 'warn') return 'half_open'
    return 'standby'
  }
  const rawStates = rows.map((r) => String(r.status || '').toLowerCase())
  const dotStates = rows.map((r) => sourceStatus(r))

  if (
    rawStates.some((s) => s === 'open' || s === 'unavailable' || s.includes('down') || s.includes('error')) ||
    dotStates.every((d) => d === 'down')
  ) {
    return 'tripped'
  }
  if (rawStates.some((s) => s === 'half_open')) {
    return 'half_open'
  }
  if (!rows.some((r) => r.enabled)) {
    return 'standby'
  }
  if (rows.some((r) => r.active === true && r.enabled)) {
    return 'serving'
  }
  if (isPrimaryCandidate) {
    return 'serving'
  }
  return 'standby'
}

const srcToDomEdges = computed<TopoEdge[]>(() => {
  const edges: TopoEdge[] = []
  const domMap = new Map(domainNodes.value.map((d) => [d.id, d]))
  const srcMap = new Map(sourceNodes.value.map((s) => [s.id, s]))

  for (const d of allDomainEntries.value) {
    const dn = domMap.get(d.name)
    if (!dn) continue
    // 同域若无显式 active 标记，首个已启用且未熔断/未半开的源视为主用 serving，其余备用源为 standby。
    const hasExplicitActive = props.sources.some((r) => domainOfSource(r) === d.name && r.active === true)
    let assignedPrimary = false
    for (const srcId of d.defaultChain) {
      const sn = srcMap.get(srcId)
      if (!sn) continue
      const isPrimaryCandidate = !hasExplicitActive && !assignedPrimary && (sn.status === 'ok' || sn.status === 'warn')
      const state = resolveSrcEdgeState(srcId, dn.id, isPrimaryCandidate, sn.status)
      if (state === 'serving') assignedPrimary = true
      edges.push({
        fromId: `s:${sn.id}`,
        toId: `d:${dn.id}`,
        x1: COL_X[0] + NODE_W,
        y1: sn.y + NODE_H / 2,
        x2: COL_X[1],
        y2: dn.y + NODE_H / 2,
        active: state === 'serving',
        state,
      })
    }
  }
  return edges
})

function resolveDomEngEdgeState(domStatus: NodeStatus, engStatus: NodeStatus): EdgeState {
  if (domStatus === 'down' || engStatus === 'down') return 'tripped'
  if (domStatus === 'warn' || engStatus === 'warn') return 'half_open'
  if (domStatus === 'ok' && engStatus === 'ok') return 'serving'
  return 'standby'
}

const domToEngEdges = computed<TopoEdge[]>(() => {
  const edges: TopoEdge[] = []
  const engMap = new Map(engineNodes.value.map((e) => [e.id, e]))
  domainNodes.value.forEach((dn) => {
    const targets = consumersForDomain(dn.id)
    for (const tid of targets) {
      const target = engMap.get(tid)
      if (!target) continue
      const state = resolveDomEngEdgeState(dn.status, target.status)
      edges.push({
        fromId: `d:${dn.id}`,
        toId: `e:${target.id}`,
        x1: COL_X[1] + NODE_W,
        y1: dn.y + NODE_H / 2,
        x2: COL_X[2],
        y2: target.y + ENG_H / 2,
        active: state === 'serving',
        state,
      })
    }
  })
  return edges
})

function toggleFocus(key: string) {
  focusKey.value = focusKey.value === key ? '' : key
}

const connectedKeys = computed<Set<string>>(() => {
  if (!focusKey.value) return new Set()
  const set = new Set<string>([focusKey.value])
  for (const e of srcToDomEdges.value) {
    if (e.fromId === focusKey.value || e.toId === focusKey.value) {
      set.add(e.fromId)
      set.add(e.toId)
    }
  }
  for (const e of domToEngEdges.value) {
    if (set.has(e.fromId) || e.toId === focusKey.value) {
      set.add(e.fromId)
      set.add(e.toId)
    }
  }
  return set
})

function isEdgeDimmed(e: TopoEdge): boolean {
  if (!focusKey.value) return false
  return !(connectedKeys.value.has(e.fromId) && connectedKeys.value.has(e.toId))
}

function isNodeDimmed(key: string): boolean {
  if (!focusKey.value) return false
  return !connectedKeys.value.has(key)
}

function curve(e: TopoEdge): string {
  const mx = (e.x1 + e.x2) / 2
  return `M ${e.x1} ${e.y1} C ${mx} ${e.y1}, ${mx} ${e.y2}, ${e.x2} ${e.y2}`
}

function adjustZoom(delta: number) {
  zoom.value = Math.round(Math.min(1.4, Math.max(0.7, zoom.value + delta)) * 100) / 100
}

function resetView() {
  zoom.value = 1
  statusFilter.value = 'all'
  domainGroup.value = 'all'
  focusKey.value = ''
}

const svgWidthPx = computed(() => Math.round(960 * zoom.value))
const svgHeightPx = computed(() => Math.round(contentHeight.value * zoom.value))
</script>

<template>
  <div class="topo-root" :class="{ 'is-hub-offline': isOffline && !allSourceIds.length }">
    <!-- 紧凑单行筛选与缩放工具栏 -->
    <div class="topo-bar">
      <div class="topo-bar__left">
        <div class="nd-seg" role="group" aria-label="拓扑状态筛选">
          <button type="button" class="nd-seg__btn" :disabled="!allSourceIds.length" :aria-pressed="statusFilter === 'all'" @click="statusFilter = 'all'">全部</button>
          <button type="button" class="nd-seg__btn" :disabled="!allSourceIds.length" :aria-pressed="statusFilter === 'ok'" @click="statusFilter = 'ok'">在线</button>
          <button type="button" class="nd-seg__btn" :disabled="!allSourceIds.length" :aria-pressed="statusFilter === 'issue'" @click="statusFilter = 'issue'">异常·滞后</button>
          <button type="button" class="nd-seg__btn" :disabled="!allSourceIds.length" :aria-pressed="statusFilter === 'off'" @click="statusFilter = 'off'">未启用</button>
        </div>
        <div class="nd-seg" role="group" aria-label="数据域分组">
          <button type="button" class="nd-seg__btn" :disabled="!allSourceIds.length" :aria-pressed="domainGroup === 'all'" @click="domainGroup = 'all'">全部域</button>
          <button type="button" class="nd-seg__btn" :disabled="!allSourceIds.length" :aria-pressed="domainGroup === 'market'" @click="domainGroup = 'market'">行情</button>
          <button type="button" class="nd-seg__btn" :disabled="!allSourceIds.length" :aria-pressed="domainGroup === 'intel'" @click="domainGroup = 'intel'">情报</button>
          <button type="button" class="nd-seg__btn" :disabled="!allSourceIds.length" :aria-pressed="domainGroup === 'flow_risk'" @click="domainGroup = 'flow_risk'">资金·风控</button>
        </div>
        <span class="topo-count mono">
          <template v-if="allSourceIds.length">
            源 {{ sourceNodes.length }}/{{ allSourceIds.length }} · 域 {{ domainNodes.length }}/{{ allDomainEntries.length }}
          </template>
          <template v-else>源 —/— · 域 —/—</template>
        </span>
      </div>

      <div class="topo-bar__right">
        <span class="topo-legend" aria-hidden="true">
          <i class="lg lg--serving" />主用
          <i class="lg lg--standby" />备用
          <i class="lg lg--warn" />半开
          <i class="lg lg--down" />熔断
          <i class="lg lg--unknown" />未知
        </span>
        <button v-if="focusKey" type="button" class="topo-ctl" @click="focusKey = ''">取消聚焦</button>
        <button type="button" class="topo-ctl mono" :disabled="!allSourceIds.length" aria-label="缩小拓扑" @click="adjustZoom(-0.15)">−</button>
        <span class="topo-zoom mono">{{ Math.round(zoom * 100) }}%</span>
        <button type="button" class="topo-ctl mono" :disabled="!allSourceIds.length" aria-label="放大拓扑" @click="adjustZoom(0.15)">+</button>
        <button type="button" class="topo-ctl" :disabled="!allSourceIds.length" @click="resetView">重置</button>
      </div>
    </div>

    <div class="topo-wrap" :class="{ 'topo-wrap--compact-offline': isOffline && !allSourceIds.length }">
      <div v-if="!allSourceIds.length" class="topo-empty-state" :class="{ 'is-compact': isOffline }" role="status">
        <span class="topo-empty-state__badge mono">{{ isOffline ? 'DATAHUB OFFLINE' : 'AWAITING CATALOG' }}</span>
        <span class="topo-empty-state__title">
          {{ isOffline ? 'DataHub 离线，全量链路拓扑暂不可核验' : '数据源目录与运行态暂未返回，等待连接 DataHub' }}
        </span>
        <span class="topo-empty-state__meta">
          {{ offlineReason || '消费层健康态保持未知（—），严禁伪造在线节点' }}
        </span>
      </div>

      <p v-else-if="!sourceNodes.length && !domainNodes.length" class="topo-empty">当前筛选条件下没有匹配的源或数据域。</p>

      <svg
        v-else
        :viewBox="`0 0 960 ${contentHeight}`"
        :style="{ width: `${svgWidthPx}px`, height: `${svgHeightPx}px` }"
        class="topo-svg"
        role="img"
        aria-label="数据源与域降级链全量拓扑"
      >
        <text :x="COL_X[0]" y="16" class="col-title">1. 外部数据源 / 边车 ({{ sourceNodes.length }})</text>
        <text :x="COL_X[1]" y="16" class="col-title">2. DataHub 域降级链 ({{ domainNodes.length }})</text>
        <text :x="COL_X[2]" y="16" class="col-title">3. 决策与执行消费层（实测就绪）</text>

        <path
          v-for="(e, i) in srcToDomEdges"
          :key="`sd-${i}`"
          :d="curve(e)"
          class="edge"
          :class="[`edge--${e.state}`, { active: e.active, dimmed: isEdgeDimmed(e) }]"
          :data-edge-state="e.state"
        />
        <path
          v-for="(e, i) in domToEngEdges"
          :key="`de-${i}`"
          :d="curve(e)"
          class="edge edge--eng"
          :class="[`edge--${e.state}`, { active: e.active, dimmed: isEdgeDimmed(e) }]"
          :data-edge-state="e.state"
        />

        <g
          v-for="n in sourceNodes"
          :key="`s-${n.id}`"
          class="node node--interactive"
          :class="[`node--${n.status}`, { dimmed: isNodeDimmed(`s:${n.id}`), focused: focusKey === `s:${n.id}` }]"
          tabindex="0"
          role="button"
          :aria-pressed="focusKey === `s:${n.id}`"
          :aria-label="`数据源 ${n.label}，状态 ${n.statusText}`"
          @click="toggleFocus(`s:${n.id}`)"
          @keydown.enter.prevent="toggleFocus(`s:${n.id}`)"
          @keydown.space.prevent="toggleFocus(`s:${n.id}`)"
        >
          <title>{{ n.label }} · {{ n.statusText }}</title>
          <rect :x="COL_X[0]" :y="n.y" :width="NODE_W" :height="NODE_H" rx="6" class="node__box" />
          <circle :cx="COL_X[0] + 12" :cy="n.y + NODE_H / 2" r="3.5" class="node__dot" />
          <text :x="COL_X[0] + 22" :y="n.y + 18" class="node__lbl mono">{{ n.label }}</text>
          <text :x="COL_X[0] + NODE_W - 8" :y="n.y + 18" text-anchor="end" class="node__status mono">{{ n.statusText }}</text>
        </g>

        <g
          v-for="n in domainNodes"
          :key="`d-${n.id}`"
          class="node node--interactive"
          :class="[`node--${n.status}`, { dimmed: isNodeDimmed(`d:${n.id}`), focused: focusKey === `d:${n.id}` }]"
          tabindex="0"
          role="button"
          :aria-pressed="focusKey === `d:${n.id}`"
          :aria-label="`数据域 ${n.label}，状态 ${n.statusText}`"
          @click="toggleFocus(`d:${n.id}`)"
          @keydown.enter.prevent="toggleFocus(`d:${n.id}`)"
          @keydown.space.prevent="toggleFocus(`d:${n.id}`)"
        >
          <title>{{ n.label }} ({{ n.id }}) · {{ n.statusText }}</title>
          <rect :x="COL_X[1]" :y="n.y" :width="NODE_W" :height="NODE_H" rx="6" class="node__box" />
          <circle :cx="COL_X[1] + 12" :cy="n.y + NODE_H / 2" r="3.5" class="node__dot" />
          <text :x="COL_X[1] + 22" :y="n.y + 18" class="node__lbl">{{ n.label }}</text>
          <text :x="COL_X[1] + NODE_W - 8" :y="n.y + 18" text-anchor="end" class="node__status mono">{{ n.statusText }}</text>
        </g>

        <g
          v-for="n in engineNodes"
          :key="`e-${n.id}`"
          class="node node--engine node--interactive"
          :class="[`node--${n.status}`, { dimmed: isNodeDimmed(`e:${n.id}`), focused: focusKey === `e:${n.id}` }]"
          :data-engine-status="n.status"
          tabindex="0"
          role="button"
          :aria-pressed="focusKey === `e:${n.id}`"
          :aria-label="`${n.label}，状态 ${n.statusText}`"
          @click="toggleFocus(`e:${n.id}`)"
          @keydown.enter.prevent="toggleFocus(`e:${n.id}`)"
          @keydown.space.prevent="toggleFocus(`e:${n.id}`)"
        >
          <title>{{ n.label }} · {{ n.statusText }}{{ n.why ? `（${n.why}）` : '' }}</title>
          <rect :x="COL_X[2]" :y="n.y" :width="ENG_W" :height="ENG_H" rx="6" class="node__box" />
          <circle :cx="COL_X[2] + 13" :cy="n.y + ENG_H / 2" r="3.5" class="node__dot" />
          <text :x="COL_X[2] + 24" :y="n.y + 23" class="node__lbl">{{ n.label }}</text>
          <text :x="COL_X[2] + ENG_W - 10" :y="n.y + 23" text-anchor="end" class="node__status mono">{{ n.statusText }}</text>
        </g>
      </svg>
    </div>
  </div>
</template>

<style scoped>
.topo-root {
  display: grid;
  gap: 8px;
  min-width: 0;
}

.topo-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  min-height: 28px;
  flex-wrap: nowrap;
  overflow-x: auto;
}

.topo-bar__left {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex-shrink: 0;
}

.topo-bar__right {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  flex-shrink: 0;
}

.topo-legend {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  margin-right: 4px;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  white-space: nowrap;
}

.lg {
  display: inline-block;
  width: 6px;
  height: 6px;
  border-radius: var(--nt-radius-pill);
  margin-left: 4px;
}

.lg--serving {
  background: var(--nt-accent);
}

.lg--standby {
  background: var(--nt-border-2);
}

.lg--warn {
  background: var(--nt-warn);
}

.lg--down {
  background: var(--nt-danger);
}

.lg--unknown {
  border: 1px solid var(--nt-text-3);
  background: transparent;
}

.topo-count {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  white-space: nowrap;
}

.topo-zoom {
  min-width: 36px;
  text-align: center;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
}

.topo-ctl {
  height: 24px;
  min-width: 24px;
  padding: 0 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-bg-2);
  color: var(--nt-text-2);
  font-size: var(--nt-fs-micro);
  white-space: nowrap;
  cursor: pointer;
  transition:
    background var(--nt-dur-1, 120ms) var(--nt-ease, ease),
    color var(--nt-dur-1, 120ms) var(--nt-ease, ease);
}

.topo-ctl:hover:not(:disabled) {
  color: var(--nt-text-1);
  background: var(--nt-bg-3);
  border-color: var(--nt-border-2);
}

.topo-ctl:disabled {
  opacity: 0.42;
  cursor: not-allowed;
}

.topo-ctl:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.topo-wrap {
  width: 100%;
  overflow-x: auto;
  overflow-y: visible;
  border: 1px solid var(--nt-border-0);
  border-radius: var(--nt-radius-s);
  background: var(--nt-data-bg);
  padding: 8px;
}

.topo-wrap--compact-offline {
  padding: 6px 10px;
}

.topo-empty-state {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 4px;
  padding: 12px 14px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
}

.topo-empty-state.is-compact {
  flex-direction: row;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px 12px;
  padding: 8px 12px;
}

.topo-empty-state__badge {
  padding: 2px 6px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-bg-2);
  color: var(--nt-warn);
  font-size: var(--nt-fs-micro);
  font-weight: 600;
  white-space: nowrap;
}

.topo-empty-state__title {
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  color: var(--nt-text-1);
}

.topo-empty-state__meta {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.topo-svg {
  display: block;
  min-width: 580px;
  margin: 0 auto;
  user-select: none;
}

.topo-empty {
  margin: 0;
  padding: 20px 12px;
  text-align: center;
  color: var(--nt-text-3);
  font-size: var(--nt-fs-caption);
}

.col-title {
  fill: var(--nt-text-3);
  font-size: var(--nt-fs-micro);
  font-weight: 600;
}

.edge {
  fill: none;
  stroke: var(--nt-border-2);
  stroke-width: 1;
  transition: opacity var(--nt-dur-1, 120ms) var(--nt-ease, ease);
}

.edge--serving,
.edge.active {
  stroke: var(--nt-accent);
  stroke-width: 1.35;
  stroke-dasharray: none;
  opacity: 0.82;
}

.edge--standby {
  stroke: var(--nt-border-2);
  stroke-width: 1;
  stroke-dasharray: none;
  opacity: 0.65;
}

.edge--half_open {
  stroke: var(--nt-warn);
  stroke-width: 1.25;
  stroke-dasharray: 5 3;
  opacity: 0.88;
}

.edge--tripped {
  stroke: var(--nt-danger);
  stroke-width: 1.25;
  stroke-dasharray: 4 3;
  opacity: 0.88;
}

.edge.dimmed,
.node.dimmed {
  opacity: 0.18;
}

.node--interactive {
  cursor: pointer;
}

.node--interactive:focus {
  outline: none;
}

.node--interactive:focus-visible .node__box {
  stroke: var(--nt-accent);
  stroke-width: 2;
}

:global(:root[data-motion='reduced']) .edge,
:global(:root[data-visual-quality='eco']) .edge {
  transition: none;
}

.node__box {
  fill: var(--nt-bg-2);
  stroke: var(--nt-border-1);
  stroke-width: 1;
}

.node.focused .node__box {
  stroke: var(--nt-accent);
  stroke-width: 1.5;
  fill: var(--nt-bg-3);
}

.node--ok .node__box {
  stroke: color-mix(in srgb, var(--nt-success) 38%, var(--nt-border-1));
}

.node--ok .node__dot {
  fill: var(--nt-success);
}

.node--warn .node__box {
  stroke: color-mix(in srgb, var(--nt-warn) 55%, transparent);
}

.node--warn .node__dot {
  fill: var(--nt-warn);
}

.node--down .node__box {
  stroke: color-mix(in srgb, var(--nt-danger) 65%, transparent);
}

.node--down .node__dot {
  fill: var(--nt-danger);
}

.node--off .node__dot {
  fill: var(--nt-text-3);
}

.node--unknown .node__box {
  stroke: var(--nt-border-2);
  stroke-dasharray: 4 3;
}

.node--unknown .node__dot {
  fill: none;
  stroke: var(--nt-text-3);
  stroke-width: 1.5;
}

.node--engine.node--ok .node__box {
  stroke: color-mix(in srgb, var(--nt-success) 50%, transparent);
}

.node__lbl {
  fill: var(--nt-text-1);
  font-size: var(--nt-fs-caption);
}

.node--engine .node__lbl {
  font-weight: 500;
}

.node__status {
  fill: var(--nt-text-3);
  font-size: var(--nt-fs-micro);
}

.node--ok .node__status {
  fill: var(--nt-success);
}

.node--warn .node__status {
  fill: var(--nt-warn);
}

.node--down .node__status {
  fill: var(--nt-danger);
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}
</style>
