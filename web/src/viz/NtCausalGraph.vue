<script setup lang="ts">
/**
 * 1–3 跳双时态因果传导图谱（曜石 Obsidian）：
 * - 按需引入 echarts/core GraphChart，零裸色，全部从 useChartPalette 取语义令牌；
 * - 边色编码传导极性：--nt-up 受益 / --nt-down 受损 / --nt-ai 外溢；边宽编码权重；
 * - 按画布高度限制各跳同时绘制的路径，选边时优先保留该路径；
 * - 点击节点/边派发 select-node / select-edge 与完整上下游路径 select-path；
 * - readonly=true 时禁用右键边改写动作，防止只读角色误触发覆写；
 * - 支持 height="100%" 弹性填充与 0x0 ResizeObserver rAF 守卫。
 * 纯展示/交互件（禁引 store/router）。
 */
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import * as echarts from 'echarts/core'
import { GraphChart } from 'echarts/charts'
import { TooltipComponent } from 'echarts/components'
import { CanvasRenderer } from 'echarts/renderers'
import type { CausalEdge, CausalNode, EdgeOverrideRequest, PropagationHit } from '@/api/causal'
import { CHART_TEXT_STYLE, useChartPalette } from '@/theme/tokens'
import { useVisualRendering } from '@/theme/visual-quality'
import NtContextMenu, { type NtContextMenuItem } from '@/ui/NtContextMenu.vue'
import NtEmpty from '@/ui/NtEmpty.vue'
import NtHint from '@/ui/NtHint.vue'
import NtSegmented, { type SegmentOption } from '@/ui/NtSegmented.vue'
import NtSkeleton from '@/ui/NtSkeleton.vue'

echarts.use([GraphChart, TooltipComponent, CanvasRenderer])

export type CausalHopLimit = 1 | 2 | 3

export interface CausalPathSelection {
  kind: 'node' | 'edge'
  node?: CausalNode
  edge?: CausalEdge
  hop?: number
  incomingEdges: CausalEdge[]
  outgoingEdges: CausalEdge[]
  pathKeys: string[]
}

const HOP_OPTIONS: SegmentOption[] = [
  { value: 1, label: '1跳' },
  { value: 2, label: '2跳' },
  { value: 3, label: '3跳' },
]

const props = withDefaults(
  defineProps<{
    nodes?: CausalNode[]
    edges?: CausalEdge[]
    propagations?: PropagationHit[]
    rootKey?: string
    selectedNodeKey?: string
    maxHops?: CausalHopLimit
    height?: string
    title?: string
    loading?: boolean
    disabledEdgeIds?: Array<number | string>
    /** 只读模式（如 viewer 角色）：禁用右键边的禁用/调权等写操作。 */
    readonly?: boolean
  }>(),
  {
    nodes: () => [],
    edges: () => [],
    propagations: () => [],
    rootKey: '',
    selectedNodeKey: '',
    maxHops: 3,
    height: '320px',
    title: '因果传导图谱',
    loading: false,
    disabledEdgeIds: () => [],
    readonly: false,
  },
)

const emit = defineEmits<{
  (e: 'select-node', node: CausalNode): void
  (e: 'select-edge', edge: CausalEdge): void
  (e: 'select-path', detail: CausalPathSelection): void
  (e: 'disable-edge', payload: { edge: CausalEdge; disabled: boolean }): void
  (e: 'adjust-weight', payload: { edge: CausalEdge; weight: number }): void
  (e: 'override-edge', payload: { edge: CausalEdge; patch: EdgeOverrideRequest }): void
  (e: 'update:maxHops', hops: CausalHopLimit): void
}>()

const chartEl = ref<HTMLDivElement | null>(null)
const palette = useChartPalette()
const visual = useVisualRendering(chartEl)

let chart: echarts.ECharts | null = null
let observer: ResizeObserver | null = null
let resizeRaf: number | null = null

const isFillHeight = computed(() => props.height === '100%')
const canvasHeight = ref(320)
const selectedEdge = ref<CausalEdge | null>(null)

const activeHops = ref<CausalHopLimit>(props.maxHops)
watch(
  () => props.maxHops,
  (val) => {
    activeHops.value = val
  },
)

function onHopChange(val: string | number) {
  const n = Number(val)
  const clamped: CausalHopLimit = n === 1 ? 1 : n === 2 ? 2 : 3
  activeHops.value = clamped
  emit('update:maxHops', clamped)
}

/* ---------- 节点与 1–3 跳自适应分层布局 ---------- */

const MIN_STEP_Y = 64
const HOP_STEP_X = 220

function nodeIdentity(node: CausalNode): string {
  return node.nodeKey || (node.id != null ? String(node.id) : node.name)
}

function edgeIdentity(edge: CausalEdge, index: number): string {
  if (edge.id != null) return String(edge.id)
  return `${edge.srcKey || edge.srcNodeId}->${edge.dstKey || edge.dstNodeId}#${index}`
}

function isEdgeDisabled(edge: CausalEdge): boolean {
  if (edge.validTo) return true
  if (edge.id != null && props.disabledEdgeIds.some((id) => String(id) === String(edge.id))) return true
  return false
}

function resolveEdgeEndpoints(edge: CausalEdge, idToKey: Map<string, string>): { src: string; dst: string } {
  const src = edge.srcKey || (edge.srcNodeId != null ? idToKey.get(String(edge.srcNodeId)) || String(edge.srcNodeId) : '')
  const dst = edge.dstKey || (edge.dstNodeId != null ? idToKey.get(String(edge.dstNodeId)) || String(edge.dstNodeId) : '')
  return { src, dst }
}

const graphData = computed(() => {
  const idToKey = new Map<string, string>()
  const keyToNode = new Map<string, CausalNode>()
  for (const n of props.nodes) {
    const key = nodeIdentity(n)
    if (!key) continue
    keyToNode.set(key, n)
    if (n.id != null) idToKey.set(String(n.id), key)
  }

  const propByKey = new Map<string, PropagationHit>()
  for (const hit of props.propagations) {
    const key = hit.targetKey || (hit.targetNodeId != null ? idToKey.get(String(hit.targetNodeId)) || String(hit.targetNodeId) : '')
    if (key) propByKey.set(key, hit)
  }

  const adj = new Map<string, string[]>()
  const inDegree = new Map<string, number>()
  for (const key of keyToNode.keys()) {
    adj.set(key, [])
    inDegree.set(key, 0)
  }

  const resolvedEdges = props.edges
    .map((edge, idx) => {
      const { src, dst } = resolveEdgeEndpoints(edge, idToKey)
      return { edge, idx, key: edgeIdentity(edge, idx), src, dst }
    })
    .filter((item) => item.src && item.dst && keyToNode.has(item.src) && keyToNode.has(item.dst))

  for (const item of resolvedEdges) {
    adj.get(item.src)?.push(item.dst)
    inDegree.set(item.dst, (inDegree.get(item.dst) ?? 0) + 1)
  }

  const hopMap = new Map<string, number>()
  const parentMap = new Map<string, string>()
  const queue: string[] = []
  if (props.rootKey && keyToNode.has(props.rootKey)) {
    hopMap.set(props.rootKey, 0)
    queue.push(props.rootKey)
  } else {
    for (const [key, deg] of inDegree.entries()) {
      if (deg === 0) {
        hopMap.set(key, 0)
        queue.push(key)
      }
    }
    if (!queue.length && keyToNode.size > 0) {
      const firstKey = keyToNode.keys().next().value
      if (firstKey) {
        hopMap.set(firstKey, 0)
        queue.push(firstKey)
      }
    }
  }

  while (queue.length) {
    const cur = queue.shift()!
    const curHop = hopMap.get(cur) ?? 0
    for (const nxt of adj.get(cur) ?? []) {
      if (!hopMap.has(nxt)) {
        hopMap.set(nxt, curHop + 1)
        parentMap.set(nxt, cur)
        queue.push(nxt)
      }
    }
  }

  for (const key of keyToNode.keys()) {
    if (!hopMap.has(key)) {
      const hitHop = propByKey.get(key)?.hopCount
      hopMap.set(key, hitHop != null && hitHop >= 0 ? hitHop : 1)
    }
  }

  const maxH = activeHops.value
  const visibleNodeKeys = new Set<string>()
  for (const [key, hop] of hopMap.entries()) {
    if (hop <= maxH) visibleNodeKeys.add(key)
  }

  const visibleNodes = [...visibleNodeKeys].map((key) => ({
    key,
    node: keyToNode.get(key)!,
    hop: hopMap.get(key) ?? 0,
    hit: propByKey.get(key) ?? null,
  }))

  const visibleEdges = resolvedEdges.filter((item) => visibleNodeKeys.has(item.src) && visibleNodeKeys.has(item.dst))

  return { visibleNodes, visibleEdges, hopMap, parentMap, idToKey }
})

function buildPathTo(targetKey: string): string[] {
  const { parentMap } = graphData.value
  const path: string[] = []
  const seen = new Set<string>()
  let cur: string | undefined = targetKey
  while (cur && !seen.has(cur)) {
    seen.add(cur)
    path.unshift(cur)
    cur = parentMap.get(cur)
  }
  return path
}

function buildNodeSelection(node: CausalNode): CausalPathSelection {
  const { visibleEdges, hopMap } = graphData.value
  const key = nodeIdentity(node)
  return {
    kind: 'node',
    node,
    hop: hopMap.get(key),
    incomingEdges: visibleEdges.filter((item) => item.dst === key).map((item) => item.edge),
    outgoingEdges: visibleEdges.filter((item) => item.src === key).map((item) => item.edge),
    pathKeys: buildPathTo(key),
  }
}

function buildEdgeSelection(edge: CausalEdge): CausalPathSelection {
  const { visibleEdges, hopMap, idToKey } = graphData.value
  const { src, dst } = resolveEdgeEndpoints(edge, idToKey)
  const srcPath = src ? buildPathTo(src) : []
  const pathKeys = dst && srcPath[srcPath.length - 1] !== dst ? [...srcPath, dst] : srcPath
  return {
    kind: 'edge',
    edge,
    hop: dst ? hopMap.get(dst) : undefined,
    incomingEdges: src ? visibleEdges.filter((item) => item.dst === src).map((item) => item.edge) : [],
    outgoingEdges: dst ? visibleEdges.filter((item) => item.src === dst).map((item) => item.edge) : [],
    pathKeys,
  }
}

function escapeHtml(raw: unknown): string {
  return String(raw ?? '')
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;')
}

function edgePolarityKind(edge: CausalEdge): 'up' | 'down' | 'ai' {
  const rel = (edge.relationType || '').toLowerCase()
  if (rel.includes('spill') || rel.includes('proxy') || rel.includes('sympathy')) return 'ai'
  if (edge.polarity != null && edge.polarity > 0) return 'up'
  if (edge.polarity != null && edge.polarity < 0) return 'down'
  return 'ai'
}

// ECharts scales graph coordinates to fit, but labels keep their screen size.
// Reserve enough rows in real pixels and retain every edge in the picker.
const plotted = computed(() => {
  const { visibleNodes, visibleEdges, idToKey } = graphData.value
  const rows = Math.max(2, Math.floor(canvasHeight.value / 36))
  const chosen = new Set<string>()
  const byKey = new Map(visibleNodes.map((n) => [n.key, n]))
  const columns = new Map<number, string[]>()
  function include(key: string) {
    const node = byKey.get(key)
    if (!node || chosen.has(key)) return
    const col = columns.get(node.hop) ?? []
    if (col.length >= rows) return
    col.push(key)
    columns.set(node.hop, col)
    chosen.add(key)
  }
  if (selectedEdge.value) {
    const { src, dst } = resolveEdgeEndpoints(selectedEdge.value, idToKey)
    include(src)
    include(dst)
    buildPathTo(src).forEach(include)
  }
  if (props.selectedNodeKey) buildPathTo(props.selectedNodeKey).forEach(include)
  if (props.rootKey) include(props.rootKey)
  const ranked = [...visibleEdges].sort((a, b) => Math.abs(b.edge.weight ?? 0) - Math.abs(a.edge.weight ?? 0))
  for (let hop = 0; hop <= activeHops.value; hop++) {
    for (const { src, dst } of ranked) {
      if (byKey.get(src)?.hop !== hop) continue
      if (hop === 0) include(src)
      if (chosen.has(src)) include(dst)
    }
  }
  if (!chosen.size || !visibleEdges.length) visibleNodes.forEach(({ key }) => include(key))
  const nodes = visibleNodes.filter(({ key }) => chosen.has(key)).map((node) => {
    const col = columns.get(node.hop)!
    const y = (col.indexOf(node.key) - (col.length - 1) / 2) * MIN_STEP_Y
    return { ...node, pos: { x: node.hop * HOP_STEP_X, y } }
  })
  return { nodes, edges: visibleEdges.filter(({ src, dst }) => chosen.has(src) && chosen.has(dst)) }
})

const chartOption = computed<echarts.EChartsCoreOption | null>(() => {
  const { nodes: visibleNodes, edges: visibleEdges } = plotted.value
  if (!visibleNodes.length) return null
  const p = palette.value

  const data = visibleNodes.map(({ key, node, hop, hit, pos }) => {
    const isRoot = hop === 0 || (props.rootKey && key === props.rootKey)
    const isSelected = Boolean(props.selectedNodeKey && props.selectedNodeKey === key)
    const dir = hit?.direction ?? null
    const borderColor = isSelected
      ? p.accent
      : isRoot
        ? p.ai
        : dir != null && dir > 0
          ? p.up
          : dir != null && dir < 0
            ? p.down
            : p.border2
    return {
      id: key,
      name: node.name || key,
      x: pos.x,
      y: pos.y,
      symbol: 'roundRect',
      symbolSize: [80, 24],
      rawNode: node,
      hop,
      propagatedScore: hit?.propagatedScore ?? null,
      itemStyle: {
        color: p.bg2,
        borderColor,
        borderWidth: isSelected || isRoot ? 2 : 1.5,
      },
      label: {
        show: true,
        position: 'inside',
        width: 72,
        overflow: 'truncate',
        color: isSelected ? p.text0 : p.text1,
        fontSize: 11,
        fontFamily: CHART_TEXT_STYLE.fontFamily,
      },
    }
  })

  const links = visibleEdges.map(({ edge, src, dst, key }) => {
    const kind = edgePolarityKind(edge)
    const disabled = isEdgeDisabled(edge)
    const baseColor = disabled ? p.border2 : kind === 'up' ? p.up : kind === 'down' ? p.down : p.ai
    const weight = edge.weight != null && Number.isFinite(edge.weight) ? Math.abs(edge.weight) : 0.45
    const width = Math.max(1.5, Math.min(5, 1.2 + weight * 3.8))
    return {
      id: key,
      source: src,
      target: dst,
      value: edge.weight,
      rawEdge: edge,
      lineStyle: {
        color: baseColor,
        width,
        opacity: disabled ? 0.38 : 0.85,
        type: disabled ? 'dashed' : 'solid',
        curveness: 0.14,
      },
      label: { show: false },
    }
  })

  const monoFont =
    typeof document === 'undefined'
      ? CHART_TEXT_STYLE.fontFamily
      : getComputedStyle(document.documentElement).getPropertyValue('--nt-font-mono').trim() || CHART_TEXT_STYLE.fontFamily

  return {
    backgroundColor: 'transparent',
    tooltip: {
      trigger: 'item',
      confine: true,
      backgroundColor: p.bg2,
      borderColor: p.border1,
      borderWidth: 1,
      padding: [6, 10],
      extraCssText: 'font-variant-numeric: tabular-nums;',
      textStyle: { color: p.text1, fontSize: 12, fontFamily: monoFont },
      formatter: (params: unknown) => {
        const item = params as {
          dataType?: string
          data?: {
            rawNode?: CausalNode
            rawEdge?: CausalEdge
            hop?: number
            propagatedScore?: number | null
          }
        }
        if (item.dataType === 'edge' && item.data?.rawEdge) {
          const e = item.data.rawEdge
          const pol = e.polarity != null ? (e.polarity > 0 ? '受益 (+)' : e.polarity < 0 ? '受损 (-)' : '外溢') : '外溢'
          const w = e.weight != null ? e.weight.toFixed(2) : '—'
          const lag = e.lagDays != null ? `${e.lagDays}d` : '—'
          const state = isEdgeDisabled(e) ? ' · 已禁用' : ''
          const srcLabel = escapeHtml(e.srcName || e.srcKey)
          const dstLabel = escapeHtml(e.dstName || e.dstKey)
          const actionHint = props.readonly ? '只读视图' : '右键可禁用或调权'
          return `${srcLabel} → ${dstLabel}<br/>${escapeHtml(e.relationType)} · 极性：${pol} · 权重：${w} · 滞后：${lag}${state}<br/>${actionHint}`
        }
        if (item.dataType === 'node' && item.data?.rawNode) {
          const n = item.data.rawNode
          const hop = item.data.hop ?? 0
          const score = item.data.propagatedScore != null ? item.data.propagatedScore.toFixed(2) : '—'
          return `${escapeHtml(n.name)} (${escapeHtml(n.nodeType || '节点')})<br/>跳数：T+${hop} 跳 · 传导分：${score}`
        }
        return ''
      },
    },
    series: [
      {
        type: 'graph',
        left: 48,
        right: 48,
        top: 18,
        bottom: 18,
        layout: 'none',
        roam: true,
        draggable: false,
        edgeSymbol: ['none', 'arrow'],
        edgeSymbolSize: [4, 8],
        emphasis: {
          focus: 'adjacency',
          lineStyle: { width: 4 },
        },
        data,
        links,
      },
    ],
  }
})

/* ---------- NtContextMenu 传导边右键菜单 ---------- */

const menuOpen = ref(false)
const menuX = ref(0)
const menuY = ref(0)
const menuEdge = ref<CausalEdge | null>(null)

const activeInspectorEdge = computed<CausalEdge | null>(() => {
  if (!selectedEdge.value) return null
  const sel = selectedEdge.value
  const match = graphData.value.visibleEdges.find(
    (item) => (sel.id != null && item.edge.id === sel.id) || (item.src === sel.srcKey && item.dst === sel.dstKey),
  )
  return match?.edge ?? null
})

watch(() => props.nodes, () => {
  if (!activeInspectorEdge.value) selectedEdge.value = null
  closeContextMenu()
})

function onInspectorSelectEdge(event: Event) {
  const target = event.target as HTMLSelectElement | null
  const key = target?.value ?? ''
  if (!key) {
    selectedEdge.value = null
    return
  }
  const found = graphData.value.visibleEdges.find((item) => item.key === key)
  if (found) {
    selectedEdge.value = found.edge
    emit('select-edge', found.edge)
    emit('select-path', buildEdgeSelection(found.edge))
  }
}

function closeContextMenu() {
  menuOpen.value = false
  menuEdge.value = null
}

function openEdgeContextMenu(edge: CausalEdge, clientX: number, clientY: number) {
  if (props.readonly) {
    closeContextMenu()
    return
  }
  menuEdge.value = edge
  menuX.value = clientX
  menuY.value = clientY
  menuOpen.value = true
}

watch(
  () => props.readonly,
  (ro) => {
    if (ro) closeContextMenu()
  },
)

function clampWeight(val: number): number {
  return Math.max(0.05, Math.min(1, Math.round(val * 100) / 100))
}

function onToggleDisableEdge(edge: CausalEdge) {
  if (props.readonly) return
  const nextDisabled = !isEdgeDisabled(edge)
  emit('disable-edge', { edge, disabled: nextDisabled })
  emit('override-edge', {
    edge,
    patch: { disable: nextDisabled, reason_code: nextDisabled ? 'graph_edge_disable' : 'graph_edge_enable' },
  })
}

function onApplyWeight(edge: CausalEdge, weight: number) {
  if (props.readonly) return
  const clamped = clampWeight(weight)
  emit('adjust-weight', { edge, weight: clamped })
  emit('override-edge', {
    edge,
    patch: { weight: clamped, reason_code: 'graph_edge_weight_adjust' },
  })
}

const contextMenuItems = computed<NtContextMenuItem[]>(() => {
  if (props.readonly) return []
  const edge = menuEdge.value
  if (!edge) return []
  const disabled = isEdgeDisabled(edge)
  const hasWeight = edge.weight != null && Number.isFinite(edge.weight)
  const baseW = hasWeight ? edge.weight! : 0.5
  const upW = clampWeight(baseW + 0.15)
  const dnW = clampWeight(baseW - 0.15)
  const title = `${edge.srcName || edge.srcKey} → ${edge.dstName || edge.dstKey}`

  return [
    {
      id: 'edge-header',
      label: title,
      shortcut: hasWeight ? `w=${edge.weight!.toFixed(2)}` : 'w=—',
      disabled: true,
    },
    { id: 'div-head', divider: true },
    {
      id: 'toggle-disable',
      label: disabled ? '重新启用此传导边' : '禁用此传导边',
      icon: disabled ? 'check' : 'close',
      danger: !disabled,
      action: () => onToggleDisableEdge(edge),
    },
    { id: 'div-weight', divider: true },
    {
      id: 'weight-up',
      label: '调高权重 (+0.15)',
      icon: 'up',
      shortcut: upW.toFixed(2),
      disabled: hasWeight && edge.weight! >= 1,
      action: () => onApplyWeight(edge, upW),
    },
    {
      id: 'weight-down',
      label: '调低权重 (-0.15)',
      icon: 'down',
      shortcut: dnW.toFixed(2),
      disabled: hasWeight && edge.weight! <= 0.05,
      action: () => onApplyWeight(edge, dnW),
    },
    { id: 'div-presets', divider: true },
    {
      id: 'weight-090',
      label: '设为高权重',
      shortcut: '0.90',
      checked: hasWeight && Math.abs(edge.weight! - 0.9) < 0.04,
      action: () => onApplyWeight(edge, 0.9),
    },
    {
      id: 'weight-060',
      label: '设为中权重',
      shortcut: '0.60',
      checked: hasWeight && Math.abs(edge.weight! - 0.6) < 0.04,
      action: () => onApplyWeight(edge, 0.6),
    },
    {
      id: 'weight-030',
      label: '设为低权重',
      shortcut: '0.30',
      checked: hasWeight && Math.abs(edge.weight! - 0.3) < 0.04,
      action: () => onApplyWeight(edge, 0.3),
    },
  ]
})

/* ---------- ECharts 挂载与事件接线 ---------- */

let mountedEl: HTMLDivElement | null = null

function renderChart() {
  if (!chart) return
  if (!chartOption.value) {
    chart.clear()
    return
  }
  const allowMotion = visual.value.visible && !visual.value.reducedMotion
  chart.setOption({ ...chartOption.value, animation: allowMotion }, true)
}

function bindChartEvents(instance: echarts.ECharts) {
  instance.on('click', (params: unknown) => {
    const p = params as { dataType?: string; data?: { rawNode?: CausalNode; rawEdge?: CausalEdge } }
    if (p.dataType === 'node' && p.data?.rawNode) {
      selectedEdge.value = null
      closeContextMenu()
      emit('select-node', p.data.rawNode)
      emit('select-path', buildNodeSelection(p.data.rawNode))
    } else if (p.dataType === 'edge' && p.data?.rawEdge) {
      selectedEdge.value = p.data.rawEdge
      emit('select-edge', p.data.rawEdge)
      emit('select-path', buildEdgeSelection(p.data.rawEdge))
    }
  })

  instance.on('contextmenu', (params: unknown) => {
    const p = params as {
      dataType?: string
      data?: { rawEdge?: CausalEdge }
      event?: { event?: MouseEvent }
    }
    const native = p.event?.event
    native?.preventDefault?.()
    if (!props.readonly && p.dataType === 'edge' && p.data?.rawEdge) {
      openEdgeContextMenu(p.data.rawEdge, native?.clientX ?? 40, native?.clientY ?? 40)
    } else {
      closeContextMenu()
    }
  })
}

function scheduleResize() {
  if (resizeRaf !== null && typeof cancelAnimationFrame === 'function') {
    cancelAnimationFrame(resizeRaf)
  }
  const run = () => {
    resizeRaf = null
    if (!chart || !mountedEl) return
    if (mountedEl.clientWidth > 0 && mountedEl.clientHeight > 0) {
      canvasHeight.value = mountedEl.clientHeight
      chart.resize()
    }
  }
  if (typeof requestAnimationFrame === 'function') {
    resizeRaf = requestAnimationFrame(run)
  } else {
    run()
  }
}

function disposeChart() {
  if (resizeRaf !== null && typeof cancelAnimationFrame === 'function') {
    cancelAnimationFrame(resizeRaf)
    resizeRaf = null
  }
  observer?.disconnect()
  observer = null
  chart?.dispose()
  chart = null
  mountedEl = null
}

function initChart(el: HTMLDivElement) {
  chart = echarts.init(el, null, { renderer: 'canvas' })
  mountedEl = el
  if (el.clientHeight > 0) canvasHeight.value = el.clientHeight
  bindChartEvents(chart)
  renderChart()
  observer = new ResizeObserver(scheduleResize)
  observer.observe(el)
}

function syncChart() {
  const el = chartEl.value
  const opt = chartOption.value
  if (!el || !opt) {
    if (chart) disposeChart()
    return
  }
  if (chart && mountedEl !== el) {
    disposeChart()
  }
  if (!chart) {
    initChart(el)
  } else {
    renderChart()
  }
}

onMounted(syncChart)
watch([chartEl, chartOption], syncChart, { flush: 'post' })

watch(palette, () => {
  renderChart()
})

watch(visual, () => {
  if (!chart || !chartOption.value) return
  const allowMotion = visual.value.visible && !visual.value.reducedMotion
  // Merge-only motion toggle so roam zoom/pan state is preserved
  chart.setOption({ animation: allowMotion })
  if (!allowMotion) {
    const zr = chart.getZr?.()
    zr?.storage?.getDisplayList?.().forEach((item) => item.stopAnimation?.(undefined, true))
    zr?.refreshImmediately?.()
  }
})

onBeforeUnmount(() => {
  closeContextMenu()
  disposeChart()
})

defineExpose({ openEdgeContextMenu, closeContextMenu })
</script>

<template>
  <section
    class="nt-causal"
    :class="{ 'is-fill-height': isFillHeight }"
    aria-label="因果传导图谱"
    @contextmenu.prevent
  >
    <header class="nt-causal__head">
      <div class="nt-causal__title-wrap">
        <h3 class="nt-causal__title">{{ title }}</h3>
        <NtHint
          :text="
            readonly
              ? '展示事件 1–3 跳因果传导路径：红边=受益、绿边=受损、紫边=外溢，线宽对应权重。点击节点或边查看传导路径（只读视图）。'
              : '展示事件 1–3 跳因果传导路径：红边=受益、绿边=受损、紫边=外溢，线宽对应权重。点击节点下钻详情，右键传导边可禁用或人工调权。'
          "
        />
      </div>

      <div class="nt-causal__toolbar">
        <span class="nt-causal__legend" aria-label="传导极性图例">
          <span class="nt-causal__key"><i class="dot dot--up" />受益</span>
          <span class="nt-causal__key"><i class="dot dot--down" />受损</span>
          <span class="nt-causal__key"><i class="dot dot--ai" />外溢</span>
        </span>
        <NtSegmented :model-value="activeHops" :options="HOP_OPTIONS" size="sm" @update:model-value="onHopChange" />
      </div>
    </header>

    <div v-if="loading" class="nt-causal__loading">
      <NtSkeleton :rows="5" />
    </div>

    <NtEmpty
      v-else-if="!nodes.length"
      state="empty"
      title="暂无因果传导图谱"
      hint="选择宏观或事件源节点后将展开 1–3 跳传导关系。"
    />

    <div v-else class="nt-causal__stage">
      <div ref="chartEl" class="nt-causal__canvas" :style="isFillHeight ? undefined : { height }" />

      <!-- 可见传导边检视与改写栏（镜像右键菜单全部动作，绝不把唯一入口隐藏在右键内） -->
      <div v-if="graphData.visibleEdges.length" class="graph-inspector" aria-label="传导边权重与启停控制">
        <label class="graph-inspector__picker">
          <span class="graph-inspector__label mono" title="图中边数 / 可选边数，优先显示高权重路径">传导边 {{ plotted.edges.length }}/{{ graphData.visibleEdges.length }}</span>
          <select
            class="graph-inspector__select mono"
            aria-label="选择传导边"
            :value="
              activeInspectorEdge
                ? graphData.visibleEdges.find(
                    (it) =>
                      (activeInspectorEdge!.id != null && it.edge.id === activeInspectorEdge!.id) ||
                      (it.src === activeInspectorEdge!.srcKey && it.dst === activeInspectorEdge!.dstKey),
                  )?.key ?? ''
                : ''
            "
            @change="onInspectorSelectEdge"
          >
            <option value="">点击图上连线或选择…</option>
            <option v-for="it in graphData.visibleEdges" :key="it.key" :value="it.key">
              {{ it.edge.srcName || it.edge.srcKey }} → {{ it.edge.dstName || it.edge.dstKey }}
              ({{ it.edge.weight != null ? it.edge.weight.toFixed(2) : '—' }})
            </option>
          </select>
        </label>

        <template v-if="activeInspectorEdge">
          <span class="graph-inspector__meta mono">
            w={{ activeInspectorEdge.weight != null ? activeInspectorEdge.weight.toFixed(2) : '—' }}
          </span>
          <div v-if="!readonly" class="graph-inspector__actions">
            <button
              type="button"
              class="graph-inspector__btn"
              :class="{ 'is-danger': !isEdgeDisabled(activeInspectorEdge) }"
              @click="onToggleDisableEdge(activeInspectorEdge)"
            >
              {{ isEdgeDisabled(activeInspectorEdge) ? '重新启用' : '禁用边' }}
            </button>
            <button
              type="button"
              class="graph-inspector__btn mono"
              :disabled="activeInspectorEdge.weight != null && activeInspectorEdge.weight <= 0.05"
              @click="onApplyWeight(activeInspectorEdge, (activeInspectorEdge.weight ?? 0.5) - 0.15)"
            >
              -0.15
            </button>
            <button
              type="button"
              class="graph-inspector__btn mono"
              :disabled="activeInspectorEdge.weight != null && activeInspectorEdge.weight >= 1"
              @click="onApplyWeight(activeInspectorEdge, (activeInspectorEdge.weight ?? 0.5) + 0.15)"
            >
              +0.15
            </button>
            <button
              type="button"
              class="graph-inspector__btn mono"
              @click="onApplyWeight(activeInspectorEdge, 0.3)"
            >
              0.30
            </button>
            <button
              type="button"
              class="graph-inspector__btn mono"
              @click="onApplyWeight(activeInspectorEdge, 0.6)"
            >
              0.60
            </button>
            <button
              type="button"
              class="graph-inspector__btn mono"
              @click="onApplyWeight(activeInspectorEdge, 0.9)"
            >
              0.90
            </button>
          </div>
        </template>
      </div>
    </div>

    <NtContextMenu
      v-if="!readonly"
      v-model:open="menuOpen"
      :x="menuX"
      :y="menuY"
      :items="contextMenuItems"
      aria-label="传导边右键菜单"
      @close="menuEdge = null"
    />
  </section>
</template>

<style scoped>
.nt-causal {
  position: relative;
  display: flex;
  flex-direction: column;
  gap: 8px;
  min-width: 0;
  padding: 12px 16px;
  border-radius: var(--nt-radius-l);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-bg);
}

.nt-causal.is-fill-height {
  height: 100%;
  min-height: 0;
}

.nt-causal__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  min-height: 32px;
  padding-bottom: 8px;
  border-bottom: 1px solid var(--nt-border-0);
  flex-wrap: wrap;
}

.nt-causal__title-wrap {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  white-space: nowrap;
}

.nt-causal__title {
  margin: 0;
  font-size: var(--nt-fs-panel);
  font-weight: 600;
  line-height: 1.35;
  color: var(--nt-text-1);
  white-space: nowrap;
}

.nt-causal__toolbar {
  display: inline-flex;
  align-items: center;
  gap: 12px;
  flex-wrap: nowrap;
  flex-shrink: 0;
}

.nt-causal__legend {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  white-space: nowrap;
}

.nt-causal__key {
  display: inline-flex;
  align-items: center;
  gap: 4px;
}

.dot {
  display: inline-block;
  width: 8px;
  height: 2px;
  border-radius: var(--nt-radius-pill);
}

.dot--up {
  background: var(--nt-up);
}

.dot--down {
  background: var(--nt-down);
}

.dot--ai {
  background: var(--nt-ai);
}

.nt-causal__loading {
  padding: 8px 0;
}

.nt-causal__stage {
  display: flex;
  flex-direction: column;
  flex: 1;
  min-height: 0;
  border-radius: var(--nt-radius-m);
  background: var(--nt-data-inset);
  overflow: hidden;
}

.nt-causal__canvas {
  width: 100%;
}

.nt-causal.is-fill-height .nt-causal__canvas {
  flex: 1;
  min-height: 0;
}

.graph-inspector {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px 8px;
  padding: 6px 8px;
  border-top: 1px solid var(--nt-border-0);
  background: var(--nt-bg-1);
  font-size: var(--nt-fs-micro);
}

.graph-inspector__picker {
  display: inline-flex;
  flex: 1 1 240px;
  align-items: center;
  gap: 6px;
  min-width: 0;
}

.graph-inspector__label {
  color: var(--nt-text-3);
  white-space: nowrap;
}

.graph-inspector__select {
  height: 24px;
  min-height: 0;
  flex: 1;
  min-width: 0;
  width: 0;
  padding: 0 6px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-bg-0);
  color: var(--nt-text-1);
  font-size: var(--nt-fs-micro);
}

.graph-inspector__select:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 4px;
}

.graph-inspector__meta {
  color: var(--nt-text-2);
  white-space: nowrap;
}

.graph-inspector__actions {
  display: inline-flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 4px;
  margin-left: auto;
}

.graph-inspector__btn {
  height: 24px;
  min-height: 0;
  padding: 0 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-bg-2);
  color: var(--nt-text-1);
  font-size: var(--nt-fs-micro);
  white-space: nowrap;
  cursor: pointer;
}

.graph-inspector__btn:hover:not(:disabled) {
  border-color: var(--nt-border-2);
  background: var(--nt-bg-3);
}

.graph-inspector__btn.is-danger {
  color: var(--nt-danger);
  border-color: color-mix(in srgb, var(--nt-danger) 45%, var(--nt-border-1));
}

.graph-inspector__btn.is-danger:hover:not(:disabled) {
  background: var(--nt-danger-soft);
}

.graph-inspector__btn:disabled {
  opacity: 0.4;
  cursor: not-allowed;
}

.graph-inspector__btn:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 4px;
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}
</style>
