<script setup lang="ts" generic="T extends Record<string, unknown>">
/**
 * NtTable Pro（W1-T3 FINOS Perspective 级零回流高密度表格）：
 *  1) 固定列（pinned: 'left' | 'right'）：计算偏移量并附带边缘发丝阴影；
 *  2) CSS containment（行 layout style / 格 layout style paint）+ 领先沿 rAF 合并 300ms 仅背景闪烁
 *     + 300ms 冷静冷却窗，闪烁态前景切 var(--nt-text-0) 杜绝 bg-3 下 WCAG 对比度塌陷；
 *  3) 客户端单列/多列排序（Shift+Click 优先级角标）、NaN/空值恒排尾、可选内联列筛选；
 *  4) 内置 loading / skeletonRows（NtSkeleton）与 NtEmpty 富空态（默认路径 DOM 与基线 100% 兼容）；
 *  5) 作用域键盘导航（j/k/ArrowUp/ArrowDown/Home/End/PageUp/PageDown/Space/Enter/Shift+F10）+ 暴露 scrollToIndex()；
 *  6) 内置 kind: 'symbol' | 'sparkline' | 'progress' | 'bps' 单元格渲染器；
 *  7) 自动虚拟滚动（> 80 行）、动态 dense/全局密度重测、粘性右置列管理按钮与 localStorage 持久化。
 */
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import SymbolName, { type SymbolNameMode } from '@/display/SymbolName.vue'
import NtSparkline from '@/viz/NtSparkline.vue'
import NtContextMenu, { type NtContextMenuItem } from './NtContextMenu.vue'
import NtEmpty from './NtEmpty.vue'
import NtIcon from './NtIcon.vue'
import NtSkeleton from './NtSkeleton.vue'
import { useVirtualRows } from './useVirtualRows'

export interface NtTableColumn<T> {
  key: keyof T & string
  title: string
  align?: 'left' | 'right' | 'center'
  width?: string
  mono?: boolean
  /** 粘性固定列：'left' 固定左侧、'right' 固定右侧。 */
  pinned?: 'left' | 'right'
  /** 特殊列渲染：具名槽 cell-<key> 永远优先覆盖。 */
  kind?: 'symbol' | 'sparkline' | 'progress' | 'bps'
  /** SymbolName 渲染模式，缺省 'inline'；仅 kind='symbol' 时生效。 */
  symbolMode?: SymbolNameMode
  /** Sparkline 宽度 px，缺省 72；仅 kind='sparkline' 时生效。 */
  sparkWidth?: number
  /** Sparkline 高度 px，缺省 20；仅 kind='sparkline' 时生效。 */
  sparkHeight?: number
  /** Sparkline 是否面积填充，缺省 false。 */
  sparkFill?: boolean
  /** Sparkline 描边色令牌（默认按首末涨跌取 --nt-up / --nt-down / --nt-accent）。 */
  sparkStroke?: string | ((row: T) => string)
  /** progress 列上限（缺省 100，若传入 0-1 比率可设 1）。 */
  progressMax?: number
  /** bps 列小数位（缺省 1）。 */
  bpsPrecision?: number
  /** 单元格值变闪烁动画：'price' / 'diff'（300ms 语义红涨绿跌轻洗 + 300ms 冷静窗）。 */
  flash?: 'price' | 'diff'
  /** 是否允许在表头列显隐菜单中隐藏，默认 true（主标识列可设为 false）。 */
  hideable?: boolean
  /** 可排序：点击表头按 升序 → 降序 → 还原 循环。空值/NaN 恒排尾，不随方向翻转。 */
  sortable?: boolean
  /** 可内联筛选。 */
  filterable?: boolean
  /** 自定义比较函数；缺省按数值差 / 中文数字感知字典序自动推断。 */
  compare?: (a: T, b: T) => number
}

export type SortDir = '' | 'asc' | 'desc'
export interface SortRule {
  key: string
  dir: 'asc' | 'desc'
}

const AUTO_VIRTUAL_THRESHOLD = 80
const DEFAULT_VIRTUAL_HEIGHT = '420px'
const FLASH_DURATION_MS = 300
const FLASH_COOLDOWN_MS = 300
const DEFAULT_PINNED_WIDTH_PX = 120
const STORAGE_PREFIX = 'nt_table_cols:'

const props = withDefaults(
  defineProps<{
    columns: NtTableColumn<T>[]
    rows: T[]
    rowKey?: string
    empty?: string
    /** 富空态引导语；传值或传 emptyState/emptyAction 时渲染 NtEmpty。 */
    emptyHint?: string
    /** 富空态行动钮文案。 */
    emptyAction?: string
    /** 富空态分态（'empty' | 'missing'）。 */
    emptyState?: 'empty' | 'missing'
    /** 加载骨架态。 */
    loading?: boolean
    /** 骨架行数（loading=true 时生效）。 */
    skeletonRows?: number
    dense?: boolean
    clickable?: boolean
    /** 当前选中行键（对齐 rowKey / id / symbol），用于曜石选中行态。 */
    selectedKey?: string | number | null
    /** 显式开关虚拟滚动；省略时在 rows.length > 80 自动启用。 */
    virtual?: boolean
    /** 虚拟滚动容器高（如 '420px' / '100%'）；虚拟开启且未传时自动兜底 420px。 */
    height?: string
    /** 行高 px；缺省实测首行，再兜底 dense 22 / 常规 26。全局密度与 dense 切换会自动重测。 */
    rowHeight?: number
    /** 受控排序键；传入后排序状态由父级持有（配合 sortDir / sort-change）。 */
    sortKey?: string
    /** 受控排序方向。 */
    sortDir?: SortDir
    /** 启用 Shift+Click 多列排序并显示优先级角标。 */
    multiSort?: boolean
    /** 启用表头内联列筛选行（也可在单个 column 上设置 filterable: true）。 */
    filterable?: boolean
    /** 表格持久标识：传入后开启表头列显隐菜单并将隐藏列持久化到 localStorage。 */
    tableId?: string
    /** 显式开关表头列显隐菜单（缺省跟随 tableId 非空）。 */
    columnToggleable?: boolean
  }>(),
  {
    rowKey: '',
    empty: '暂无数据',
    emptyHint: '',
    emptyAction: '',
    emptyState: undefined,
    loading: false,
    skeletonRows: 5,
    dense: false,
    clickable: false,
    selectedKey: null,
    virtual: undefined,
    height: '',
    rowHeight: 0,
    sortKey: undefined,
    sortDir: undefined,
    multiSort: false,
    filterable: false,
    tableId: '',
    columnToggleable: undefined,
  },
)

const emit = defineEmits<{
  (e: 'row-click', row: T): void
  (e: 'row-dblclick', row: T, event: MouseEvent): void
  (e: 'row-contextmenu', row: T, event: MouseEvent): void
  (e: 'row-focus', row: T, index: number): void
  (e: 'update:selectedKey', key: string | number): void
  (e: 'sort-change', key: string, dir: SortDir): void
  (e: 'multi-sort-change', rules: SortRule[]): void
  (e: 'columns-change', visibleKeys: string[]): void
  (e: 'empty-action'): void
}>()

/* ---------- 列显隐持久化（按 tableId 存隐藏列，新版本新增列默认可见） ---------- */

const canToggleColumns = computed(() =>
  props.columnToggleable !== undefined ? props.columnToggleable : props.tableId !== '',
)

const hiddenKeys = ref<Set<string>>(new Set())

function loadHiddenCols(id: string): Set<string> {
  if (!id || typeof localStorage === 'undefined') return new Set()
  try {
    const raw = localStorage.getItem(`${STORAGE_PREFIX}${id}`)
    if (!raw) return new Set()
    const parsed = JSON.parse(raw)
    if (Array.isArray(parsed)) {
      return new Set(parsed.filter((k): k is string => typeof k === 'string'))
    }
  } catch {
    // 忽略损坏存储
  }
  return new Set()
}

function saveHiddenCols(id: string, keys: Set<string>) {
  if (!id || typeof localStorage === 'undefined') return
  try {
    if (keys.size === 0) localStorage.removeItem(`${STORAGE_PREFIX}${id}`)
    else localStorage.setItem(`${STORAGE_PREFIX}${id}`, JSON.stringify([...keys]))
  } catch {
    // 忽略存储写入限制
  }
}

watch(
  () => props.tableId,
  (id) => {
    hiddenKeys.value = loadHiddenCols(id)
  },
  { immediate: true },
)

const visibleColumns = computed<NtTableColumn<T>[]>(() => {
  if (!canToggleColumns.value || hiddenKeys.value.size === 0) return props.columns
  const filtered = props.columns.filter((col) => col.hideable === false || !hiddenKeys.value.has(col.key))
  return filtered.length > 0 ? filtered : props.columns.slice(0, 1)
})

/* ---------- 固定列偏移计算（pinned: 'left' | 'right'） ---------- */

function parseColPx(width?: string): number {
  if (!width) return DEFAULT_PINNED_WIDTH_PX
  const m = /^(\d+(?:\.\d+)?)px$/i.exec(width.trim())
  return m ? Number(m[1]) : DEFAULT_PINNED_WIDTH_PX
}

interface PinMeta {
  side: 'left' | 'right'
  offsetPx: number
  isEdge: boolean
}

const pinMetaMap = computed<Record<string, PinMeta>>(() => {
  const out: Record<string, PinMeta> = {}
  const cols = visibleColumns.value
  let leftAcc = 0
  let lastLeftKey = ''
  for (const col of cols) {
    if (col.pinned === 'left') {
      out[col.key] = { side: 'left', offsetPx: leftAcc, isEdge: false }
      leftAcc += parseColPx(col.width)
      lastLeftKey = col.key
    }
  }
  if (lastLeftKey && out[lastLeftKey]) out[lastLeftKey].isEdge = true

  let rightAcc = 0
  let firstRightKey = ''
  for (let i = cols.length - 1; i >= 0; i -= 1) {
    const col = cols[i]
    if (col.pinned === 'right') {
      out[col.key] = { side: 'right', offsetPx: rightAcc, isEdge: false }
      rightAcc += parseColPx(col.width)
      firstRightKey = col.key
    }
  }
  if (firstRightKey && out[firstRightKey]) out[firstRightKey].isEdge = true
  return out
})

function pinStyle(col: NtTableColumn<T>): Record<string, string> {
  const meta = pinMetaMap.value[col.key]
  if (!meta) return {}
  return meta.side === 'left' ? { left: `${meta.offsetPx}px` } : { right: `${meta.offsetPx}px` }
}

function pinClasses(col: NtTableColumn<T>): Record<string, boolean> {
  const meta = pinMetaMap.value[col.key]
  if (!meta) return {}
  return {
    'nt-table__pin': true,
    'nt-table__pin--left': meta.side === 'left',
    'nt-table__pin--right': meta.side === 'right',
    'nt-table__pin--left-edge': meta.side === 'left' && meta.isEdge,
    'nt-table__pin--right-edge': meta.side === 'right' && meta.isEdge,
  }
}

/* ---------- 表头列显隐菜单 ---------- */

const colMenuOpen = ref(false)
const colMenuX = ref(0)
const colMenuY = ref(0)
const colBtnRef = ref<HTMLElement | null>(null)

function toggleColumnVisibility(key: string) {
  const col = props.columns.find((c) => c.key === key)
  if (!col || col.hideable === false) return
  const next = new Set(hiddenKeys.value)
  if (next.has(key)) {
    next.delete(key)
  } else {
    if (visibleColumns.value.length <= 1) return
    next.add(key)
  }
  hiddenKeys.value = next
  saveHiddenCols(props.tableId, next)
  emit(
    'columns-change',
    visibleColumns.value.map((c) => c.key),
  )
}

function resetColumns() {
  hiddenKeys.value = new Set()
  saveHiddenCols(props.tableId, hiddenKeys.value)
  emit(
    'columns-change',
    visibleColumns.value.map((c) => c.key),
  )
  colMenuOpen.value = false
}

const colMenuItems = computed<NtContextMenuItem[]>(() => {
  const visSet = new Set(visibleColumns.value.map((c) => c.key))
  const items: NtContextMenuItem[] = props.columns.map((col) => {
    const isVis = visSet.has(col.key)
    const locked = col.hideable === false || (isVis && visibleColumns.value.length <= 1)
    return {
      id: `col-${col.key}`,
      label: col.title,
      checked: isVis,
      disabled: locked,
      action: () => toggleColumnVisibility(col.key),
    }
  })
  if (hiddenKeys.value.size > 0) {
    items.push({ id: 'col-div', divider: true })
    items.push({
      id: 'col-reset',
      label: '恢复全部列',
      icon: 'refresh',
      action: resetColumns,
    })
  }
  return items
})

function onHeaderContextMenu(event: MouseEvent) {
  if (!canToggleColumns.value) return
  event.preventDefault()
  colMenuX.value = event.clientX
  colMenuY.value = event.clientY
  colMenuOpen.value = true
}

function onColTriggerClick(event: MouseEvent) {
  if (!canToggleColumns.value) return
  const rect = (event.currentTarget as HTMLElement | null)?.getBoundingClientRect()
  colMenuX.value = rect ? rect.right : event.clientX
  colMenuY.value = rect ? rect.bottom + 4 : event.clientY
  colMenuOpen.value = !colMenuOpen.value
}

/* ---------- 可选内联列筛选 ---------- */

const showFilterRow = computed(() => props.filterable || visibleColumns.value.some((c) => c.filterable))
const colFilters = ref<Record<string, string>>({})

function setColFilter(key: string, val: string) {
  const trimmed = val.trim()
  if (!trimmed) {
    if (key in colFilters.value) {
      const next = { ...colFilters.value }
      delete next[key]
      colFilters.value = next
    }
    return
  }
  colFilters.value = { ...colFilters.value, [key]: val }
}

const filteredRows = computed<T[]>(() => {
  const entries = Object.entries(colFilters.value).filter(([, q]) => q.trim() !== '')
  if (!entries.length) return props.rows
  return props.rows.filter((row) =>
    entries.every(([key, rawQuery]) => {
      const val = row[key]
      if (val == null) return false
      return String(val).toLowerCase().includes(rawQuery.trim().toLowerCase())
    }),
  )
})

/* ---------- 单列 / Shift+Click 多列排序（NaN 安全，空值恒排尾） ---------- */

const innerKey = ref('')
const innerDir = ref<SortDir>('')
const sortChain = ref<SortRule[]>([])

const activeSortRules = computed<SortRule[]>(() => {
  if (props.sortKey !== undefined) {
    return props.sortKey && props.sortDir ? [{ key: props.sortKey, dir: props.sortDir }] : []
  }
  if (props.multiSort && sortChain.value.length > 0) return sortChain.value
  return innerKey.value && innerDir.value ? [{ key: innerKey.value, dir: innerDir.value }] : []
})

function ruleFor(col: NtTableColumn<T>): { dir: SortDir; priority: number } {
  const idx = activeSortRules.value.findIndex((r) => r.key === col.key)
  if (idx < 0) return { dir: '', priority: 0 }
  return { dir: activeSortRules.value[idx].dir, priority: idx + 1 }
}

function cycleDir(d: SortDir): SortDir {
  return d === '' ? 'asc' : d === 'asc' ? 'desc' : ''
}

function onHeaderClick(col: NtTableColumn<T>, event?: MouseEvent | KeyboardEvent) {
  if (!col.sortable) return
  const isShift = Boolean(event?.shiftKey)
  if (props.multiSort && isShift && props.sortKey === undefined) {
    const existingIdx = sortChain.value.findIndex((r) => r.key === col.key)
    const nextChain = [...sortChain.value]
    let nextDir: SortDir = 'asc'
    if (existingIdx < 0) {
      nextChain.push({ key: col.key, dir: 'asc' })
    } else {
      nextDir = cycleDir(nextChain[existingIdx].dir)
      if (nextDir === '') nextChain.splice(existingIdx, 1)
      else nextChain[existingIdx] = { key: col.key, dir: nextDir }
    }
    sortChain.value = nextChain
    innerKey.value = nextChain[0]?.key ?? ''
    innerDir.value = nextChain[0]?.dir ?? ''
    emit('sort-change', col.key, nextDir)
    emit('multi-sort-change', nextChain)
    return
  }

  const current = ruleFor(col)
  const next: SortDir = current.dir ? cycleDir(current.dir) : 'asc'
  if (props.sortKey === undefined) {
    innerKey.value = next === '' ? '' : col.key
    innerDir.value = next
    sortChain.value = next === '' ? [] : [{ key: col.key, dir: next }]
  }
  emit('sort-change', col.key, next)
  if (props.multiSort) emit('multi-sort-change', next === '' ? [] : [{ key: col.key, dir: next }])
}

function ariaSort(col: NtTableColumn<T>): 'ascending' | 'descending' | 'none' | undefined {
  if (!col.sortable) return undefined
  const { dir } = ruleFor(col)
  if (!dir) return 'none'
  return dir === 'asc' ? 'ascending' : 'descending'
}

function sortIcon(col: NtTableColumn<T>): string {
  const { dir } = ruleFor(col)
  if (!dir) return '↕'
  return dir === 'asc' ? '▲' : '▼'
}

const collator = new Intl.Collator('zh-Hans-CN', { numeric: true })
const isBlank = (v: unknown): boolean => v == null || v === '' || (typeof v === 'number' && Number.isNaN(v))

function defaultCompare(a: unknown, b: unknown): number {
  if (typeof a === 'number' && typeof b === 'number') {
    if (!Number.isFinite(a) && !Number.isFinite(b)) return 0
    if (!Number.isFinite(a)) return 1
    if (!Number.isFinite(b)) return -1
    return a - b
  }
  return collator.compare(String(a), String(b))
}

/** 排序不改原数组；空值/NaN 恒排尾；支持多列级联与稳定原序决胜。 */
const sortedRows = computed<T[]>(() => {
  const rules = activeSortRules.value
  const src = filteredRows.value
  if (!rules.length) return src
  const resolvedRules = rules
    .map((r) => ({ dir: r.dir, col: props.columns.find((c) => c.key === r.key) }))
    .filter((r): r is { dir: 'asc' | 'desc'; col: NtTableColumn<T> } => Boolean(r.col))
  if (!resolvedRules.length) return src

  const cmp = (a: T, b: T): number => {
    for (const { col, dir } of resolvedRules) {
      const av = a[col.key]
      const bv = b[col.key]
      const ab = isBlank(av)
      const bb = isBlank(bv)
      if (ab && bb) continue
      if (ab) return 1
      if (bb) return -1
      const raw = col.compare ? col.compare(a, b) : defaultCompare(av, bv)
      const base = Number.isNaN(raw) ? 0 : raw
      if (base !== 0) return dir === 'desc' ? -base : base
    }
    return 0
  }

  return src
    .map((row, i) => ({ row, i }))
    .sort((x, y) => cmp(x.row, y.row) || x.i - y.i)
    .map((p) => p.row)
})

/* ---------- 虚拟滚动（> 80 行自动开启，同时保留显式 virtual 开关 + scrollToIndex） ---------- */

const tableRef = ref<HTMLElement | null>(null)
const measuredRowH = ref(0)
const effRowHeight = computed(() => props.rowHeight || measuredRowH.value || (props.dense ? 22 : 26))
const totalRows = computed(() => sortedRows.value.length)
const autoVirtual = computed(() => props.virtual === undefined && totalRows.value > AUTO_VIRTUAL_THRESHOLD)
const virtualOn = computed(() => {
  if (props.virtual === false) return false
  if (props.virtual === true) return props.height !== '' || totalRows.value > AUTO_VIRTUAL_THRESHOLD
  return autoVirtual.value
})
const containerHeight = computed(() => {
  if (!virtualOn.value) return undefined
  return props.height || DEFAULT_VIRTUAL_HEIGHT
})

const { window: win, onScroll, scrollToIndex: virtualScrollToIndex } = useVirtualRows({
  enabled: virtualOn,
  total: totalRows,
  rowHeight: effRowHeight,
  viewportRef: tableRef,
  onViewportResize: measureRow,
})

function measureRow() {
  // 空态和骨架行远高于数据行，不能参与虚拟窗口的行高测量。
  if (!virtualOn.value || props.rowHeight) return
  const tr = tableRef.value?.querySelector('tbody tr[data-row-index]')
  const h = tr?.getBoundingClientRect().height ?? 0
  if (h > 0) measuredRowH.value = h
}

let densityObserver: MutationObserver | null = null

function teardownDensityObserver() {
  densityObserver?.disconnect()
  densityObserver = null
}

watch(
  virtualOn,
  (on) => {
    teardownDensityObserver()
    if (!on) return
    void nextTick(measureRow)
    if (typeof MutationObserver !== 'undefined' && typeof document !== 'undefined') {
      densityObserver = new MutationObserver(() => {
        measuredRowH.value = 0
        void nextTick(measureRow)
      })
      densityObserver.observe(document.documentElement, { attributes: true, attributeFilter: ['data-density'] })
    }
  },
  { immediate: true },
)

watch(
  () => props.dense,
  () => {
    measuredRowH.value = 0
    if (virtualOn.value) void nextTick(measureRow)
  },
)

watch(
  () => !props.loading && totalRows.value > 0,
  (ready) => {
    if (ready && virtualOn.value) void nextTick(measureRow)
  },
)

const visibleRows = computed<T[]>(() => {
  if (!virtualOn.value) return sortedRows.value
  return sortedRows.value.slice(win.value.start, win.value.end)
})

function scrollToIndex(index: number, align: 'auto' | 'start' | 'center' | 'end' = 'auto') {
  if (virtualOn.value) {
    virtualScrollToIndex(index, align)
    return
  }
  const rowsEl = tableRef.value?.querySelectorAll<HTMLElement>('tbody tr:not(.nt-table__spacer)')
  const target = rowsEl?.[Math.max(0, Math.min((rowsEl?.length ?? 1) - 1, index))]
  target?.scrollIntoView?.({ block: align === 'start' ? 'start' : align === 'end' ? 'end' : 'nearest' })
}

/* ---------- 领先沿 rAF 合并 300ms 仅背景闪烁 + 300ms 冷静冷却窗（零 deep watch 抖动） ---------- */

const flashCols = computed(() => props.columns.filter((c) => c.flash === 'price' || c.flash === 'diff'))
const prevCellNums = new Map<string, number>()
const cooldownUntil = new Map<string, number>()
const flashTimers = new Map<string, ReturnType<typeof setTimeout>>()
const pendingFlashes = new Map<string, 'up' | 'down'>()
const activeFlash = ref<Record<string, 'up' | 'down'>>({})
let flashRafId: number | null = null

function isMotionReduced(): boolean {
  if (typeof document === 'undefined') return false
  const root = document.documentElement
  return root.getAttribute('data-motion') === 'reduced' || root.getAttribute('data-visual-quality') === 'eco'
}

function toFiniteNumber(value: unknown): number | null {
  if (value === null || value === undefined || value === '') return null
  const n = typeof value === 'number' ? value : Number(value)
  return Number.isFinite(n) ? n : null
}

function clearAllFlashTimers() {
  flashTimers.forEach((id) => clearTimeout(id))
  flashTimers.clear()
  if (flashRafId !== null && typeof cancelAnimationFrame === 'function') {
    cancelAnimationFrame(flashRafId)
  }
  flashRafId = null
  pendingFlashes.clear()
}

function applyFlashBatch(batch: Map<string, 'up' | 'down'>) {
  if (!batch.size) return
  const now = Date.now()
  const next = { ...activeFlash.value }
  let mutated = false

  batch.forEach((dir, cellId) => {
    const existing = flashTimers.get(cellId)
    if (existing !== undefined) clearTimeout(existing)
    next[cellId] = dir
    mutated = true
    cooldownUntil.set(cellId, now + FLASH_DURATION_MS + FLASH_COOLDOWN_MS)
    const timer = setTimeout(() => {
      flashTimers.delete(cellId)
      if (cellId in activeFlash.value) {
        const cleaned = { ...activeFlash.value }
        delete cleaned[cellId]
        activeFlash.value = cleaned
      }
    }, FLASH_DURATION_MS)
    flashTimers.set(cellId, timer)
  })

  if (mutated) activeFlash.value = next
}

function scheduleFlashBatch(batch: Map<string, 'up' | 'down'>) {
  if (!batch.size) return
  if (flashRafId === null) {
    // 领先沿立即渲染首帧批次，并开启单帧 rAF 合并窗抑制高频 tick 风暴回流
    applyFlashBatch(batch)
    if (typeof requestAnimationFrame === 'function') {
      flashRafId = requestAnimationFrame(() => {
        flashRafId = null
        if (pendingFlashes.size > 0) {
          const queued = new Map(pendingFlashes)
          pendingFlashes.clear()
          applyFlashBatch(queued)
        }
      })
    }
  } else {
    batch.forEach((dir, cellId) => pendingFlashes.set(cellId, dir))
  }
}

function keyOf(row: T, index: number): string {
  const record = row as Record<string, unknown>
  if (props.rowKey && record[props.rowKey] != null && record[props.rowKey] !== '') {
    return String(record[props.rowKey])
  }
  if (record.id != null && record.id !== '') return String(record.id)
  if (record.symbol != null && record.symbol !== '') return String(record.symbol)
  if (record.code != null && record.code !== '') return String(record.code)
  return String(index)
}

/** 仅提取 flash 列的轻量快照，彻底避免 watch(..., { deep: true }) 遍历 sparkline 与嵌套对象。 */
const flashSnapshot = computed(() => {
  const fCols = flashCols.value
  if (!fCols.length) return null
  const src = visibleRows.value
  const baseIdx = virtualOn.value ? win.value.start : 0
  const snap: Array<{ cellId: string; val: number | null }> = []
  for (let i = 0; i < src.length; i += 1) {
    const row = src[i]
    const rKey = keyOf(row, baseIdx + i)
    for (const col of fCols) {
      snap.push({ cellId: `${rKey}::${col.key}`, val: toFiniteNumber(row[col.key]) })
    }
  }
  return snap
})

let flashSeeded = false
watch(
  flashSnapshot,
  (snap) => {
    if (!snap) {
      prevCellNums.clear()
      cooldownUntil.clear()
      flashSeeded = false
      return
    }
    const reduced = isMotionReduced()
    const now = Date.now()
    const seen = new Set<string>()
    const batch = new Map<string, 'up' | 'down'>()

    for (const item of snap) {
      seen.add(item.cellId)
      if (item.val === null) continue
      const prevVal = prevCellNums.get(item.cellId)
      prevCellNums.set(item.cellId, item.val)
      if (flashSeeded && !reduced && prevVal !== undefined && item.val !== prevVal) {
        const cool = cooldownUntil.get(item.cellId) ?? 0
        if (now >= cool) {
          batch.set(item.cellId, item.val > prevVal ? 'up' : 'down')
        }
      }
    }

    if (!virtualOn.value) {
      for (const key of prevCellNums.keys()) {
        if (!seen.has(key)) {
          prevCellNums.delete(key)
          cooldownUntil.delete(key)
        }
      }
    }
    if (batch.size > 0) scheduleFlashBatch(batch)
    flashSeeded = true
  },
  { immediate: true },
)

onBeforeUnmount(() => {
  teardownDensityObserver()
  clearAllFlashTimers()
})

function cellFlashClass(row: T, rowIndex: number, col: NtTableColumn<T>): string | undefined {
  if (!col.flash) return undefined
  const dir = activeFlash.value[`${keyOf(row, rowIndex)}::${col.key}`]
  if (!dir) return undefined
  return dir === 'up' ? 'nt-table__cell--flash-up' : 'nt-table__cell--flash-down'
}

/* ---------- 特殊列渲染辅助：sparkline / progress / bps ---------- */

function toSparkValues(value: unknown): (number | null)[] {
  if (!Array.isArray(value)) return []
  return value.map((item) => toFiniteNumber(item))
}

function sparkStrokeOf(col: NtTableColumn<T>, row: T): string {
  if (typeof col.sparkStroke === 'function') return col.sparkStroke(row)
  if (typeof col.sparkStroke === 'string' && col.sparkStroke) return col.sparkStroke
  const nums = toSparkValues(row[col.key]).filter((v): v is number => v !== null)
  if (nums.length >= 2) {
    const first = nums[0]
    const last = nums[nums.length - 1]
    if (last > first) return 'var(--nt-up)'
    if (last < first) return 'var(--nt-down)'
  }
  return 'var(--nt-accent)'
}

function progressPct(col: NtTableColumn<T>, value: unknown): number | null {
  const n = toFiniteNumber(value)
  if (n === null) return null
  const max = col.progressMax && col.progressMax > 0 ? col.progressMax : 100
  return Math.max(0, Math.min(100, (n / max) * 100))
}

function formatBps(col: NtTableColumn<T>, value: unknown): { text: string; cls: string } {
  const n = toFiniteNumber(value)
  if (n === null) return { text: '—', cls: '' }
  const digits = col.bpsPrecision ?? 1
  const sign = n > 0 ? '+' : ''
  return {
    text: `${sign}${n.toFixed(digits)} bps`,
    cls: n > 0 ? 'nt-table__bps--up' : n < 0 ? 'nt-table__bps--down' : '',
  }
}

/* ---------- 行交互与作用域键盘导航 ---------- */

const focusedIndex = ref(-1)

function isSelected(row: T, index: number): boolean {
  if (props.selectedKey === null || props.selectedKey === undefined || props.selectedKey === '') return false
  return keyOf(row, index) === String(props.selectedKey)
}

function resolveCurrentIndex(): number {
  if (focusedIndex.value >= 0 && focusedIndex.value < sortedRows.value.length) return focusedIndex.value
  if (props.selectedKey !== null && props.selectedKey !== undefined && props.selectedKey !== '') {
    const sel = String(props.selectedKey)
    const idx = sortedRows.value.findIndex((r, i) => keyOf(r, i) === sel)
    if (idx >= 0) return idx
  }
  return -1
}

function focusRowByIndex(idx: number) {
  const list = sortedRows.value
  if (!list.length) return
  const clamped = Math.max(0, Math.min(list.length - 1, idx))
  focusedIndex.value = clamped
  const row = list[clamped]
  const rk = keyOf(row, clamped)
  scrollToIndex(clamped, 'auto')
  emit('row-focus', row, clamped)
  emit('update:selectedKey', rk)
  void nextTick(() => {
    const tr = tableRef.value?.querySelector<HTMLElement>(`tbody tr[data-row-index="${clamped}"]`)
    tr?.focus({ preventScroll: true })
  })
}

function onTableKeydown(event: KeyboardEvent) {
  if (event.isComposing || !sortedRows.value.length) return
  const target = event.target as HTMLElement | null
  if (target && (target.tagName === 'INPUT' || target.tagName === 'TEXTAREA' || target.tagName === 'SELECT' || target.isContentEditable)) {
    return
  }
  // 焦点在表头排序单元时保留 Enter/Space 给表头
  if (target?.tagName === 'TH' && (event.key === 'Enter' || event.key === ' ')) return

  const cur = resolveCurrentIndex()
  const maxIdx = sortedRows.value.length - 1
  const pageStep = Math.max(1, Math.floor((tableRef.value?.clientHeight || 260) / effRowHeight.value))

  if (event.key === 'ArrowDown' || event.key === 'j') {
    event.preventDefault()
    focusRowByIndex(cur < 0 ? 0 : Math.min(maxIdx, cur + 1))
  } else if (event.key === 'ArrowUp' || event.key === 'k') {
    event.preventDefault()
    focusRowByIndex(cur <= 0 ? 0 : cur - 1)
  } else if (event.key === 'Home') {
    event.preventDefault()
    focusRowByIndex(0)
  } else if (event.key === 'End') {
    event.preventDefault()
    focusRowByIndex(maxIdx)
  } else if (event.key === 'PageDown') {
    event.preventDefault()
    focusRowByIndex(cur < 0 ? Math.min(maxIdx, pageStep) : Math.min(maxIdx, cur + pageStep))
  } else if (event.key === 'PageUp') {
    event.preventDefault()
    focusRowByIndex(cur < 0 ? 0 : Math.max(0, cur - pageStep))
  } else if (event.key === 'F10' && event.shiftKey) {
    const idx = cur >= 0 ? cur : 0
    const row = sortedRows.value[idx]
    if (!row) return
    event.preventDefault()
    const tr = tableRef.value?.querySelector<HTMLElement>(`tbody tr[data-row-index="${idx}"]`)
    const rect = tr?.getBoundingClientRect()
    const synth = new MouseEvent('contextmenu', {
      bubbles: true,
      cancelable: true,
      clientX: rect ? Math.round(rect.left + Math.min(rect.width / 2, 120)) : 80,
      clientY: rect ? Math.round(rect.top + rect.height / 2) : 80,
    })
    emit('row-contextmenu', row, synth)
  }
}

function onRow(row: T, index: number) {
  focusedIndex.value = index
  emit('row-click', row)
}

function onRowDblClick(row: T, event: MouseEvent) {
  emit('row-dblclick', row, event)
}

function onRowContextMenu(row: T, event: MouseEvent) {
  event.preventDefault()
  emit('row-contextmenu', row, event)
}

const useRichEmpty = computed(() => Boolean(props.emptyState || props.emptyHint || props.emptyAction))

defineExpose({
  scrollToIndex,
})
</script>

<template>
  <div
    ref="tableRef"
    class="nt-table"
    :class="{
      'nt-table--dense': dense,
      'nt-table--virtual': virtualOn,
      'nt-table--col-toggle': canToggleColumns,
    }"
    :style="containerHeight ? { height: containerHeight } : undefined"
    @scroll.passive="virtualOn && onScroll($event)"
    @keydown="onTableKeydown"
  >
    <button
      v-if="canToggleColumns"
      ref="colBtnRef"
      type="button"
      class="nt-table__col-btn"
      aria-label="自定义显示列"
      title="右键表头或点击管理显示列"
      @click="onColTriggerClick"
    >
      <NtIcon name="menu" :size="12" />
    </button>
    <table>
      <thead @contextmenu="onHeaderContextMenu">
        <tr>
          <th
            v-for="col in visibleColumns"
            :key="col.key"
            :style="[{ width: col.width, textAlign: col.align || 'left' }, pinStyle(col)]"
            :class="[
              { mono: col.mono || col.align === 'right', 'nt-table__th--sort': col.sortable },
              pinClasses(col),
            ]"
            :aria-sort="ariaSort(col)"
            :tabindex="col.sortable ? 0 : undefined"
            @click="onHeaderClick(col, $event)"
            @keydown.enter.prevent="onHeaderClick(col, $event)"
            @keydown.space.prevent="onHeaderClick(col, $event)"
          >
            {{ col.title }}
            <span
              v-if="col.sortable"
              class="nt-table__sort"
              :class="{ 'nt-table__sort--on': ruleFor(col).dir !== '' }"
              aria-hidden="true"
            >{{ sortIcon(col) }}<sup v-if="multiSort && activeSortRules.length > 1 && ruleFor(col).priority > 0" class="nt-table__sort-idx">{{ ruleFor(col).priority }}</sup></span>
          </th>
        </tr>
        <tr v-if="showFilterRow" class="nt-table__filter-row">
          <th
            v-for="col in visibleColumns"
            :key="`flt-${col.key}`"
            class="nt-table__filter-cell"
            :style="pinStyle(col)"
            :class="pinClasses(col)"
          >
            <input
              v-if="filterable || col.filterable"
              type="search"
              class="nt-table__filter-input"
              :value="colFilters[col.key] ?? ''"
              :placeholder="`筛选 ${col.title}`"
              :aria-label="`筛选 ${col.title}`"
              @input="setColFilter(col.key, ($event.target as HTMLInputElement).value)"
            />
          </th>
        </tr>
      </thead>
      <tbody>
        <tr v-if="loading" class="nt-table__loading-row">
          <td :colspan="visibleColumns.length" class="nt-table__loading">
            <NtSkeleton kind="table" :rows="skeletonRows" />
          </td>
        </tr>
        <tr v-else-if="!visibleRows.length">
          <td :colspan="visibleColumns.length" class="nt-table__empty">
            <slot name="empty">
              <NtEmpty
                v-if="useRichEmpty"
                :state="emptyState ?? 'empty'"
                :title="empty"
                :hint="emptyHint"
                :action="emptyAction"
                @action="emit('empty-action')"
              />
              <template v-else>{{ empty }}</template>
            </slot>
          </td>
        </tr>
        <template v-else>
          <tr v-if="virtualOn && win.padTop > 0" class="nt-table__spacer" aria-hidden="true">
            <td :colspan="visibleColumns.length" :style="{ height: `${win.padTop}px` }"></td>
          </tr>
          <tr
            v-for="(row, index) in visibleRows"
            :key="keyOf(row, virtualOn ? win.start + index : index)"
            :data-row-index="virtualOn ? win.start + index : index"
            :class="{
              'nt-table__row--click': clickable,
              'nt-table__row--selected': isSelected(row, virtualOn ? win.start + index : index),
            }"
            :aria-selected="isSelected(row, virtualOn ? win.start + index : index) ? 'true' : undefined"
            :tabindex="clickable ? 0 : undefined"
            @click="clickable && onRow(row, virtualOn ? win.start + index : index)"
            @dblclick="onRowDblClick(row, $event)"
            @contextmenu="onRowContextMenu(row, $event)"
            @keydown.enter.self.prevent="clickable && onRow(row, virtualOn ? win.start + index : index)"
            @keydown.space.self.prevent="clickable && onRow(row, virtualOn ? win.start + index : index)"
          >
            <td
              v-for="col in visibleColumns"
              :key="col.key"
              :style="[{ textAlign: col.align || 'left' }, pinStyle(col)]"
              :class="[
                {
                  mono: col.mono || col.align === 'right' || col.kind === 'bps' || col.kind === 'progress' || typeof row[col.key] === 'number',
                  'nt-table__cell--spark': col.kind === 'sparkline',
                  'nt-table__cell--progress': col.kind === 'progress',
                },
                pinClasses(col),
                cellFlashClass(row, virtualOn ? win.start + index : index, col),
              ]"
            >
              <slot :name="`cell-${col.key}`" :row="row" :value="row[col.key]">
                <SymbolName
                  v-if="col.kind === 'symbol'"
                  :code="row[col.key] == null ? '' : String(row[col.key])"
                  :mode="col.symbolMode"
                />
                <NtSparkline
                  v-else-if="col.kind === 'sparkline'"
                  :values="toSparkValues(row[col.key])"
                  :width="col.sparkWidth ?? 72"
                  :height="col.sparkHeight ?? 20"
                  :fill="col.sparkFill ?? false"
                  :stroke="sparkStrokeOf(col, row)"
                />
                <span v-else-if="col.kind === 'progress'" class="nt-table__prog">
                  <template v-if="progressPct(col, row[col.key]) !== null">
                    <span class="nt-table__prog-track" aria-hidden="true">
                      <i class="nt-table__prog-fill" :style="{ width: `${progressPct(col, row[col.key])}%` }" />
                    </span>
                    <span class="nt-table__prog-val mono">{{ Math.round(progressPct(col, row[col.key])!) }}%</span>
                  </template>
                  <template v-else>—</template>
                </span>
                <span v-else-if="col.kind === 'bps'" class="nt-table__bps mono" :class="formatBps(col, row[col.key]).cls">
                  {{ formatBps(col, row[col.key]).text }}
                </span>
                <template v-else>{{ row[col.key] == null || row[col.key] === '' ? '—' : row[col.key] }}</template>
              </slot>
            </td>
          </tr>
          <tr v-if="virtualOn && win.padBottom > 0" class="nt-table__spacer" aria-hidden="true">
            <td :colspan="visibleColumns.length" :style="{ height: `${win.padBottom}px` }"></td>
          </tr>
        </template>
      </tbody>
    </table>

    <NtContextMenu
      v-if="canToggleColumns"
      v-model:open="colMenuOpen"
      :x="colMenuX"
      :y="colMenuY"
      :items="colMenuItems"
      :ignore-outside="colBtnRef"
      aria-label="表头列显隐设置"
      keep-open-on-select
    />
  </div>
</template>

<style scoped>
.nt-table {
  position: relative;
  width: 100%;
  overflow: auto;
  border: 1px solid var(--nt-table-border, var(--nt-border-1));
  border-radius: var(--nt-radius-m);
  background: var(--nt-data-bg);
}

.nt-table--virtual {
  display: block;
  overflow-anchor: none;
}

.nt-table__col-btn {
  position: sticky;
  top: 3px;
  right: 4px;
  float: right;
  z-index: 6;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 20px;
  height: 20px;
  min-width: 0;
  min-height: 0;
  margin-right: 4px;
  margin-bottom: -20px;
  padding: 0;
  color: var(--nt-text-3);
  background: var(--nt-th-bg, var(--nt-bg-1));
  border: 1px solid transparent;
  border-radius: var(--nt-radius-s);
  cursor: pointer;
  transition:
    color var(--nt-dur-1, 120ms) var(--nt-ease, ease),
    background-color var(--nt-dur-1, 120ms) var(--nt-ease, ease),
    border-color var(--nt-dur-1, 120ms) var(--nt-ease, ease);
}

.nt-table__col-btn:hover {
  color: var(--nt-text-1);
  background: var(--nt-bg-2);
  border-color: var(--nt-border-1);
}

.nt-table__col-btn:focus-visible {
  outline: none;
  border-color: var(--nt-accent);
  box-shadow: 0 0 0 2px var(--nt-focus-ring);
}

.nt-table table {
  width: 100%;
  border-collapse: collapse;
  font-size: var(--nt-fs-body);
  font-variant-numeric: tabular-nums;
}

.nt-table th {
  position: sticky;
  top: 0;
  z-index: 2;
  padding: var(--nt-cell-pad);
  height: var(--nt-row-h);
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  font-variant-numeric: tabular-nums;
  color: var(--nt-text-2);
  background: var(--nt-th-bg, var(--nt-bg-1));
  border-bottom: 1px solid var(--nt-border-1);
  box-shadow: 0 1px 0 var(--nt-border-1);
  text-align: left;
  white-space: nowrap;
}

.nt-table--dense th,
.nt-table--dense td {
  height: 22px;
  padding: 2px 6px;
  font-size: var(--nt-fs-caption);
}

.nt-table--col-toggle th:last-child {
  padding-right: 28px;
}

/* 粘性固定列（pinned: 'left' | 'right'） */
.nt-table th.nt-table__pin {
  z-index: 4;
}

.nt-table td.nt-table__pin {
  position: sticky;
  z-index: 1;
  background: var(--nt-data-bg);
}

.nt-table .nt-table__pin--left-edge {
  box-shadow: inset -1px 0 0 var(--nt-border-1), 4px 0 8px -4px var(--nt-scrim);
}

.nt-table .nt-table__pin--right-edge {
  box-shadow: inset 1px 0 0 var(--nt-border-1), -4px 0 8px -4px var(--nt-scrim);
}

.nt-table th.nt-table__pin--left-edge {
  box-shadow: 0 1px 0 var(--nt-border-1), inset -1px 0 0 var(--nt-border-1), 4px 0 8px -4px var(--nt-scrim);
}

.nt-table th.nt-table__pin--right-edge {
  box-shadow: 0 1px 0 var(--nt-border-1), inset 1px 0 0 var(--nt-border-1), -4px 0 8px -4px var(--nt-scrim);
}

.nt-table th.nt-table__th--sort {
  cursor: pointer;
  user-select: none;
  transition:
    color var(--nt-dur-1, 120ms) var(--nt-ease, ease),
    background-color var(--nt-dur-1, 120ms) var(--nt-ease, ease);
}

.nt-table th.nt-table__th--sort:hover {
  color: var(--nt-text-0);
  background: var(--nt-bg-2);
}

.nt-table th.nt-table__th--sort:focus-visible {
  outline: none;
  box-shadow: inset 0 0 0 2px var(--nt-focus-ring);
}

.nt-table__sort {
  margin-left: 4px;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  opacity: 0.85;
  transition:
    color var(--nt-dur-1, 120ms) var(--nt-ease, ease),
    opacity var(--nt-dur-1, 120ms) var(--nt-ease, ease);
}

.nt-table th.nt-table__th--sort:hover .nt-table__sort {
  opacity: 1;
}

.nt-table__sort--on {
  color: var(--nt-accent);
  opacity: 1;
}

.nt-table__sort-idx {
  margin-left: 2px;
  font-family: var(--nt-font-mono);
  font-size: var(--nt-fs-micro);
  color: var(--nt-accent);
}

.nt-table__filter-cell {
  top: var(--nt-row-h);
  height: auto;
  padding: 4px 6px;
  background: var(--nt-data-inset);
}

.nt-table__filter-input {
  width: 100%;
  min-width: 48px;
  height: 22px;
  min-height: 0;
  padding: 0 6px;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-1);
  background: var(--nt-field-bg, var(--nt-bg-0));
  border: 1px solid var(--nt-field-border, var(--nt-border-1));
  border-radius: var(--nt-radius-s);
}

.nt-table__filter-input:focus {
  outline: none;
  border-color: var(--nt-accent);
  box-shadow: 0 0 0 2px var(--nt-focus-ring);
}

/* CSS containment 隔离行与单元格重排重绘 */
.nt-table tbody tr {
  contain: layout style;
}

.nt-table td {
  contain: layout style paint;
  padding: var(--nt-cell-pad);
  height: var(--nt-row-h);
  font-variant-numeric: tabular-nums;
  color: var(--nt-text-1);
  border-bottom: 1px solid var(--nt-row-border, var(--nt-border-0));
  white-space: nowrap;
  transition: background-color var(--nt-dur-1, 120ms) var(--nt-ease, ease);
}

.nt-table td.nt-table__cell--spark {
  padding-top: 2px;
  padding-bottom: 2px;
  vertical-align: middle;
}

.nt-table tbody tr:last-child td {
  border-bottom: none;
}

.nt-table tbody tr:hover td {
  background: var(--nt-row-hover, var(--nt-bg-2));
}

.nt-table tbody tr.nt-table__row--selected td {
  color: var(--nt-text-0);
  background: color-mix(in srgb, var(--nt-accent) 9%, var(--nt-bg-2));
}

.nt-table tbody tr.nt-table__row--selected:hover td {
  background: color-mix(in srgb, var(--nt-accent) 13%, var(--nt-bg-2));
}

.nt-table tbody tr.nt-table__row--selected td:first-child {
  box-shadow: inset 2px 0 0 var(--nt-accent);
}

.nt-table tbody tr.nt-table__spacer:hover td,
.nt-table tbody tr.nt-table__loading-row:hover td,
.nt-table tbody tr:has(> .nt-table__empty):hover td {
  background: transparent;
}

.nt-table tbody tr.nt-table__spacer td {
  padding: 0;
  border-bottom: none;
}

.nt-table__row--click {
  cursor: pointer;
}

.nt-table__row--click:focus-visible {
  outline: none;
  box-shadow: inset 0 0 0 2px var(--nt-focus-ring);
}

/* 300ms 仅背景闪烁；峰值期间前景切 --nt-text-0 防止 bg-3 上同色相文字对比度塌陷（WCAG AA） */
.nt-table tbody tr td.nt-table__cell--flash-up {
  color: var(--nt-text-0);
  animation: nt-table-flash-up 300ms var(--nt-ease, ease-out);
}

.nt-table tbody tr td.nt-table__cell--flash-down {
  color: var(--nt-text-0);
  animation: nt-table-flash-down 300ms var(--nt-ease, ease-out);
}

@keyframes nt-table-flash-up {
  0% {
    background-color: color-mix(in srgb, var(--nt-up) 18%, transparent);
  }
  100% {
    background-color: transparent;
  }
}

@keyframes nt-table-flash-down {
  0% {
    background-color: color-mix(in srgb, var(--nt-down) 18%, transparent);
  }
  100% {
    background-color: transparent;
  }
}

:global(:root[data-motion='reduced']) .nt-table__cell--flash-up,
:global(:root[data-motion='reduced']) .nt-table__cell--flash-down,
:global(:root[data-visual-quality='eco']) .nt-table__cell--flash-up,
:global(:root[data-visual-quality='eco']) .nt-table__cell--flash-down {
  animation: none;
}

.nt-table__prog {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  min-width: 72px;
}

.nt-table__prog-track {
  flex: 1 1 48px;
  height: 4px;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-bg-3);
  overflow: hidden;
}

.nt-table__prog-fill {
  display: block;
  height: 100%;
  border-radius: inherit;
  background: var(--nt-accent);
}

.nt-table__prog-val {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
}

.nt-table__bps--up {
  color: var(--nt-up);
}

.nt-table__bps--down {
  color: var(--nt-down);
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

.nt-table tbody td.nt-table__empty {
  padding: 16px;
  text-align: center;
  color: var(--nt-text-3);
}

.nt-table tbody td.nt-table__loading {
  padding: 8px 12px;
}
</style>
