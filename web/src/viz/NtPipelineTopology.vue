<script setup lang="ts">
/**
 * 多源数据采集与降级链拓扑图（V2 创新件）：
 * 以 3 列流向图（外部数据源 → DataHub 域降级链 → 决策消费引擎）直出主备健康与切换路径，
 * 替代传统多页签表格与遮挡按钮的告警弹窗。纯视觉组件（禁引 store/router）。
 */
import { computed } from 'vue'
import type { DataSource, SourceCatalog } from '@/api/datahub'
import { sourceStatus } from '@/display/source-rows'
import { datahubDomainLabel } from '@/utils/format'

const props = defineProps<{
  catalog: SourceCatalog | null
  sources: DataSource[]
}>()

interface TopoNode {
  id: string
  label: string
  status: 'ok' | 'warn' | 'down' | 'off'
  y: number
}

interface TopoEdge {
  x1: number
  y1: number
  x2: number
  y2: number
  active: boolean
}

function aggStatus(name: string): 'ok' | 'warn' | 'down' | 'off' {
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

const sourceNodes = computed<TopoNode[]>(() => {
  const names = props.catalog?.sources.length
    ? props.catalog.sources.slice(0, 6).map((s) => s.id)
    : [...new Set(props.sources.map((s) => s.name))].slice(0, 6)
  return names.map((id, idx) => ({
    id,
    label: id,
    status: aggStatus(id),
    y: 28 + idx * 46,
  }))
})

const domainNodes = computed<TopoNode[]>(() => {
  const list = props.catalog?.domains.length
    ? props.catalog.domains.slice(0, 5)
    : [...new Set(props.sources.map((s) => s.domain).filter((d): d is string => typeof d === 'string' && d.length > 0))]
        .slice(0, 5)
        .map((name) => ({
          name,
          defaultChain: props.sources.filter((s) => s.domain === name).map((s) => s.name),
          candidates: [] as string[],
        }))

  return list.map((d, idx) => {
    const chain = d.defaultChain
    const okCount = chain.filter((src) => ['ok', 'warn'].includes(aggStatus(src))).length
    const status: TopoNode['status'] = !chain.length ? 'off' : okCount > 0 ? (okCount < chain.length ? 'warn' : 'ok') : 'down'
    return {
      id: d.name,
      label: datahubDomainLabel(d.name),
      status,
      y: 36 + idx * 54,
    }
  })
})

const engineNodes = computed<TopoNode[]>(() => [
  { id: 'market', label: '市场情绪气候仪 (market)', status: 'ok', y: 58 },
  { id: 'brain', label: '四维智脑与简报核对 (brain)', status: 'ok', y: 142 },
  { id: 'risk', label: '风控试算与自动执行 (risk/trade)', status: 'ok', y: 226 },
])

const COL_X = [20, 336, 654]
const NODE_W = 226

const srcToDomEdges = computed<TopoEdge[]>(() => {
  const edges: TopoEdge[] = []
  const domMap = new Map(domainNodes.value.map((d) => [d.id, d]))
  const srcMap = new Map(sourceNodes.value.map((s) => [s.id, s]))

  const chains = props.catalog?.domains ?? []
  for (const d of chains) {
    const dn = domMap.get(d.name)
    if (!dn) continue
    for (const srcId of d.defaultChain) {
      const sn = srcMap.get(srcId)
      if (!sn) continue
      edges.push({
        x1: COL_X[0] + NODE_W,
        y1: sn.y + 18,
        x2: COL_X[1],
        y2: dn.y + 18,
        active: sn.status === 'ok' || sn.status === 'warn',
      })
    }
  }
  return edges
})

const DOMAIN_CONSUMERS: Record<string, string[]> = {
  security: ['market', 'risk'],
  snapshot: ['market', 'risk'],
  quote: ['market', 'risk'],
  daily_bar: ['market', 'brain', 'risk'],
  adj_factor: ['market', 'risk'],
  minute_bar: ['market', 'risk'],
  limit_pool: ['market', 'brain'],
  limit: ['market', 'brain'],
  sector: ['market', 'brain'],
  sector_quote: ['market'],
  money_flow: ['market', 'brain'],
  lhb: ['brain'],
  news: ['brain'],
  announcement: ['brain'],
  flash: ['brain'],
  report: ['brain'],
  guba: ['brain'],
  macro: ['brain'],
  overseas: ['brain'],
  finance: ['brain'],
  hot_rank: ['brain'],
  margin: ['risk'],
  margin_mkt: ['market'],
  block_trade: ['brain'],
  unlock: ['risk'],
}

const domToEngEdges = computed<TopoEdge[]>(() => {
  const edges: TopoEdge[] = []
  const engMap = new Map(engineNodes.value.map((e) => [e.id, e]))
  domainNodes.value.forEach((dn) => {
    const targets = DOMAIN_CONSUMERS[dn.id] ?? ['brain']
    for (const tid of targets) {
      const target = engMap.get(tid)
      if (!target) continue
      edges.push({
        x1: COL_X[1] + NODE_W,
        y1: dn.y + 18,
        x2: COL_X[2],
        y2: target.y + 20,
        active: dn.status === 'ok' || dn.status === 'warn',
      })
    }
  })
  return edges
})

function curve(e: TopoEdge): string {
  const mx = (e.x1 + e.x2) / 2
  return `M ${e.x1} ${e.y1} C ${mx} ${e.y1}, ${mx} ${e.y2}, ${e.x2} ${e.y2}`
}

const svgHeight = computed(() => Math.max(305, sourceNodes.value.length * 46 + 40))
</script>

<template>
  <div class="topo-wrap">
    <p v-if="!sourceNodes.length" class="topo-empty">数据源目录与运行态暂未返回，拓扑画布等待连接 DataHub。</p>
    <svg v-else :viewBox="`0 0 910 ${svgHeight}`" class="topo-svg" role="img" aria-label="数据源与域降级链拓扑">
      <text :x="COL_X[0]" y="16" class="col-title">1. 外部数据源 / 边车</text>
      <text :x="COL_X[1]" y="16" class="col-title">2. DataHub 域降级链</text>
      <text :x="COL_X[2]" y="16" class="col-title">3. 决策与执行消费层</text>

      <path
        v-for="(e, i) in srcToDomEdges"
        :key="`sd-${i}`"
        :d="curve(e)"
        class="edge"
        :class="{ active: e.active }"
      />
      <path
        v-for="(e, i) in domToEngEdges"
        :key="`de-${i}`"
        :d="curve(e)"
        class="edge edge--eng"
        :class="{ active: e.active }"
      />

      <g v-for="n in sourceNodes" :key="`s-${n.id}`" class="node" :class="`node--${n.status}`">
        <rect :x="COL_X[0]" :y="n.y" :width="NODE_W" height="36" rx="8" class="node__box" />
        <circle :cx="COL_X[0] + 13" :cy="n.y + 18" r="4" class="node__dot" />
        <text :x="COL_X[0] + 24" :y="n.y + 22" class="node__lbl mono">{{ n.label }}</text>
      </g>

      <g v-for="n in domainNodes" :key="`d-${n.id}`" class="node" :class="`node--${n.status}`">
        <rect :x="COL_X[1]" :y="n.y" :width="NODE_W" height="36" rx="8" class="node__box" />
        <circle :cx="COL_X[1] + 13" :cy="n.y + 18" r="4" class="node__dot" />
        <text :x="COL_X[1] + 24" :y="n.y + 22" class="node__lbl">{{ n.label }}</text>
      </g>

      <g v-for="n in engineNodes" :key="`e-${n.id}`" class="node node--engine">
        <rect :x="COL_X[2]" :y="n.y" :width="NODE_W + 10" height="40" rx="8" class="node__box" />
        <text :x="COL_X[2] + 12" :y="n.y + 24" class="node__lbl">{{ n.label }}</text>
      </g>
    </svg>
  </div>
</template>

<style scoped>
/* 曜石 B4：拓扑直接放在舱面里，不再套一层卡片；画布最宽按 viewBox 的 1.15 倍，避免宽屏下字和线被放大 */
.topo-wrap {
  width: 100%;
  overflow-x: auto;
}

.topo-svg {
  display: block;
  width: 100%;
  max-width: 1040px;
  min-width: 580px;
  height: auto;
  margin: 0 auto;
  user-select: none;
}

.topo-empty {
  margin: 0;
  padding: 28px 12px;
  text-align: center;
  color: var(--nt-text-3);
  font-size: var(--nt-fs-caption);
}

.col-title {
  fill: var(--nt-text-3);
  font-size: var(--nt-fs-caption);
  font-weight: 600;
}

.edge {
  fill: none;
  stroke: var(--nt-border-2);
  stroke-width: 1;
  stroke-dasharray: 3 5;
}

.edge.active {
  stroke: var(--nt-accent);
  stroke-width: 1.2;
  stroke-dasharray: none;
  opacity: 0.7;
}

.edge--eng.active {
  stroke: var(--nt-border-2);
  stroke-width: 1;
  opacity: 1;
}

/* 节点：状态主要看圆点，描边只在异常时用语义色，正常节点保持安静 */
.node__box {
  fill: var(--nt-bg-2);
  stroke: var(--nt-border-1);
  stroke-width: 1;
}

.node--ok .node__box {
  stroke: var(--nt-border-2);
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

.node--engine .node__box {
  fill: var(--nt-bg-2);
  stroke: var(--nt-accent-border);
}

.node__lbl {
  fill: var(--nt-text-1);
  font-size: var(--nt-fs-caption);
}

.node--engine .node__lbl {
  fill: var(--nt-text-1);
  font-weight: 500;
}

.mono {
  font-family: var(--nt-font-mono);
}
</style>
