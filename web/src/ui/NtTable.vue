<script setup lang="ts" generic="T extends Record<string, unknown>">
/**
 * NtTable Pro（曜石 Obsidian 高密度专业表格）：
 *  1) 客户端列排序：列定义 `sortable`（可 `compare` 自定义），升序 → 降序 → 还原；空值恒排尾。
 *  2) 自动虚拟滚动：行数 > 80 自动启用虚拟窗口（useVirtualRows），同时完整保留显式 `virtual` 开关。
 *  3) 单元格数值跳变闪烁：列定义 `flash: 'price' | 'diff'`，300ms 语义 --nt-up/--nt-down 轻洗，
 *     data-motion="reduced" / eco 档自动抑制。
 *  4) 内嵌微折线列：列定义 `kind: 'sparkline'` 渲染内联 NtSparkline。
 *  5) 专业桌面交互：外发 `row-dblclick` / `row-contextmenu`、选中行高亮（selectedKey）、
 *     以及按 `tableId` 持久化至 localStorage 的表头列显隐菜单（NtContextMenu）。
 * 兼容性纪律：所有新增 props 可选；≤80 行且无 sortable/tableId 的默认路径 DOM 与基线一致；零裸色。
 */
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import SymbolName, { type SymbolNameMode } from '@/display/SymbolName.vue'
import NtSparkline from '@/viz/NtSparkline.vue'
import NtContextMenu, { type NtContextMenuItem } from './NtContextMenu.vue'
import NtIcon from './NtIcon.vue'
import { useVirtualRows } from './useVirtualRows'

export interface NtTableColumn<T> {
  key: keyof T & string
  title: string
  align?: 'left' | 'right' | 'center'
  width?: string
  mono?: boolean
  /** 特殊列渲染：'symbol' 交给 SymbolName，'sparkline' 交给内联 NtSparkline；具名槽优先覆盖。 */
  kind?: 'symbol' | 'sparkline'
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
  /** 单元格值变闪烁动画：'price' / 'diff'（300ms 语义红涨绿跌轻洗）。 */
  flash?: 'price' | 'diff'
  /** 是否允许在表头列显隐菜单中隐藏，默认 true（主标识列可设为 false）。 */
  hideable?: boolean
  /** 可排序：点击表头按 升序 → 降序 → 还原 循环。空值（null/''）恒排尾，不随方向翻转。 */
  sortable?: boolean
  /** 自定义比较函数；缺省按数值差 / 中文数字感知字典序自动推断。 */
  compare?: (a: T, b: T) => number
}

type SortDir = '' | 'asc' | 'desc'

const AUTO_VIRTUAL_THRESHOLD = 80
const DEFAULT_VIRTUAL_HEIGHT = '420px'
const FLASH_DURATION_MS = 300
const STORAGE_PREFIX = 'nt_table_cols:'

const props = withDefaults(
  defineProps<{
    columns: NtTableColumn<T>[]
    rows: T[]
    rowKey?: string
    empty?: string
    dense?: boolean
    clickable?: boolean
    /** 当前选中行键（对齐 rowKey / id / symbol），用于曜石选中行态。 */
    selectedKey?: string | number | null
    /** 显式开关虚拟滚动；省略时在 rows.length > 80 自动启用。 */
    virtual?: boolean
    /** 虚拟滚动容器高（如 '420px' / '100%'）；虚拟开启且未传时自动兜底 420px。 */
    height?: string
    /** 行高 px；缺省实测首行，再兜底 dense 22 / 常规 26。全局密度档切换会自动重测。 */
    rowHeight?: number
    /** 受控排序键；传入后排序状态由父级持有（配合 sortDir / sort-change）。 */
    sortKey?: string
    /** 受控排序方向。 */
    sortDir?: SortDir
    /** 表格持久标识：传入后开启表头列显隐菜单并将隐藏列持久化到 localStorage。 */
    tableId?: string
    /** 显式开关表头列显隐菜单（缺省跟随 tableId 非空）。 */
    columnToggleable?: boolean
  }>(),
  {
    rowKey: '',
    empty: '暂无数据',
    dense: false,
    clickable: false,
    selectedKey: null,
    virtual: undefined,
    height: '',
    rowHeight: 0,
    sortKey: undefined,
    sortDir: undefined,
    tableId: '',
    columnToggleable: undefined,
  },
)

const emit = defineEmits<{
  (e: 'row-click', row: T): void
  (e: 'row-dblclick', row: T, event: MouseEvent): void
  (e: 'row-contextmenu', row: T, event: MouseEvent): void
  (e: 'sort-change', key: string, dir: SortDir): void
  (e: 'columns-change', visibleKeys: string[]): void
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
  // 至少保底一列可见，防止空表头
  return filtered.length > 0 ? filtered : props.columns.slice(0, 1)
})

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

/* ---------- 排序（借法 FreqUI TradeList 列头排序） ---------- */

const innerKey = ref('')
const innerDir = ref<SortDir>('')
const effKey = computed(() => (props.sortKey !== undefined ? props.sortKey : innerKey.value))
const effDir = computed<SortDir>(() => (props.sortKey !== undefined ? (props.sortDir ?? '') : innerDir.value))

function cycleDir(d: SortDir): SortDir {
  return d === '' ? 'asc' : d === 'asc' ? 'desc' : ''
}

function onHeaderClick(col: NtTableColumn<T>) {
  if (!col.sortable) return
  const next: SortDir = effKey.value === col.key ? cycleDir(effDir.value) : 'asc'
  if (props.sortKey === undefined) {
    innerKey.value = next === '' ? '' : col.key
    innerDir.value = next
  }
  emit('sort-change', col.key, next)
}

function ariaSort(col: NtTableColumn<T>): 'ascending' | 'descending' | 'none' | undefined {
  if (!col.sortable) return undefined
  if (effKey.value !== col.key || !effDir.value) return 'none'
  return effDir.value === 'asc' ? 'ascending' : 'descending'
}

function sortIcon(col: NtTableColumn<T>): string {
  if (effKey.value !== col.key || !effDir.value) return '↕'
  return effDir.value === 'asc' ? '▲' : '▼'
}

const collator = new Intl.Collator('zh-Hans-CN', { numeric: true })
const isBlank = (v: unknown): boolean => v == null || v === ''
function defaultCompare(a: unknown, b: unknown): number {
  if (typeof a === 'number' && typeof b === 'number') return a - b
  return collator.compare(String(a), String(b))
}

/** 排序不改原数组；空值恒排尾（数据纪律：未知不混入首尾两端）；同值保持原序（索引决胜）。 */
const sortedRows = computed<T[]>(() => {
  const dir = effDir.value
  if (!dir) return props.rows
  const col = props.columns.find((c) => c.key === effKey.value)
  if (!col) return props.rows
  const cmp = (a: T, b: T): number => {
    const av = a[col.key]
    const bv = b[col.key]
    const ab = isBlank(av)
    const bb = isBlank(bv)
    if (ab && bb) return 0
    if (ab) return 1
    if (bb) return -1
    const base = col.compare ? col.compare(a, b) : defaultCompare(av, bv)
    return dir === 'desc' ? -base : base
  }
  return props.rows
    .map((row, i) => ({ row, i }))
    .sort((x, y) => cmp(x.row, y.row) || x.i - y.i)
    .map((p) => p.row)
})

/* ---------- 虚拟滚动（> 80 行自动开启，同时保留显式 virtual 开关） ---------- */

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

const { window: win, onScroll } = useVirtualRows({
  enabled: virtualOn,
  total: totalRows,
  rowHeight: effRowHeight,
  viewportRef: tableRef,
})

function measureRow() {
  const tr = tableRef.value?.querySelector('tbody tr:not(.nt-table__spacer)')
  const h = tr?.getBoundingClientRect().height ?? 0
  if (h > 0) measuredRowH.value = Math.round(h)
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
      densityObserver = new MutationObserver(() => void nextTick(measureRow))
      densityObserver.observe(document.documentElement, { attributes: true, attributeFilter: ['data-density'] })
    }
  },
  { immediate: true },
)

watch(totalRows, (n, prev) => {
  if (virtualOn.value && measuredRowH.value === 0 && prev === 0 && n > 0) {
    void nextTick(measureRow)
  }
})

const visibleRows = computed<T[]>(() => {
  if (!virtualOn.value) return sortedRows.value
  return sortedRows.value.slice(win.value.start, win.value.end)
})

/* ---------- 单元格数值变化闪烁（flash: 'price' | 'diff'） ---------- */

const flashCols = computed(() => props.columns.filter((c) => c.flash === 'price' || c.flash === 'diff'))
const prevCellNums = new Map<string, number>()
const flashTimers = new Map<string, ReturnType<typeof setTimeout>>()
const activeFlash = ref<Record<string, 'up' | 'down'>>({})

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
}

function triggerCellFlash(cellId: string, dir: 'up' | 'down') {
  const existing = flashTimers.get(cellId)
  if (existing !== undefined) clearTimeout(existing)
  activeFlash.value = { ...activeFlash.value, [cellId]: dir }
  const timer = setTimeout(() => {
    flashTimers.delete(cellId)
    if (cellId in activeFlash.value) {
      const next = { ...activeFlash.value }
      delete next[cellId]
      activeFlash.value = next
    }
  }, FLASH_DURATION_MS)
  flashTimers.set(cellId, timer)
}

function keyOf(row: T, index: number): string {
  const record = row as Record<string, unknown>
  if (props.rowKey) return String(record[props.rowKey] ?? index)
  return String(record.id ?? record.symbol ?? index)
}

let flashSeeded = false
watch(
  [() => props.rows, flashCols],
  ([rows, fCols]) => {
    if (!fCols.length) {
      prevCellNums.clear()
      flashSeeded = false
      return
    }
    const reduced = isMotionReduced()
    const seen = new Set<string>()
    rows.forEach((row, idx) => {
      const rKey = keyOf(row, idx)
      for (const col of fCols) {
        const cellId = `${rKey}::${col.key}`
        seen.add(cellId)
        const nextVal = toFiniteNumber(row[col.key])
        if (nextVal === null) continue
        const prevVal = prevCellNums.get(cellId)
        prevCellNums.set(cellId, nextVal)
        if (flashSeeded && !reduced && prevVal !== undefined && nextVal !== prevVal) {
          triggerCellFlash(cellId, nextVal > prevVal ? 'up' : 'down')
        }
      }
    })
    for (const key of prevCellNums.keys()) {
      if (!seen.has(key)) prevCellNums.delete(key)
    }
    flashSeeded = true
  },
  { immediate: true, deep: true },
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

/* ---------- 内联 Sparkline 辅助 ---------- */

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

/* ---------- 行交互 ---------- */

function isSelected(row: T, index: number): boolean {
  if (props.selectedKey === null || props.selectedKey === undefined || props.selectedKey === '') return false
  return keyOf(row, index) === String(props.selectedKey)
}

function onRow(row: T) {
  emit('row-click', row)
}

function onRowDblClick(row: T, event: MouseEvent) {
  emit('row-dblclick', row, event)
}

function onRowContextMenu(row: T, event: MouseEvent) {
  event.preventDefault()
  emit('row-contextmenu', row, event)
}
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
            :style="{ width: col.width, textAlign: col.align || 'left' }"
            :class="{ mono: col.mono || col.align === 'right', 'nt-table__th--sort': col.sortable }"
            :aria-sort="ariaSort(col)"
            :tabindex="col.sortable ? 0 : undefined"
            @click="onHeaderClick(col)"
            @keydown.enter.prevent="onHeaderClick(col)"
            @keydown.space.prevent="onHeaderClick(col)"
          >
            {{ col.title }}
            <span
              v-if="col.sortable"
              class="nt-table__sort"
              :class="{ 'nt-table__sort--on': effKey === col.key && effDir !== '' }"
              aria-hidden="true"
            >{{ sortIcon(col) }}</span>
          </th>
        </tr>
      </thead>
      <tbody>
        <tr v-if="!visibleRows.length">
          <!-- 空态富化预留：named slot 供消费方传「图标+一句话+动作」（B3 NtEmpty 落位即插）；
               默认渲染与原「一句灰字」逐像素一致（'table' golden 不晃）。 -->
          <td :colspan="visibleColumns.length" class="nt-table__empty"><slot name="empty">{{ empty }}</slot></td>
        </tr>
        <tr v-if="virtualOn && win.padTop > 0" class="nt-table__spacer" aria-hidden="true">
          <td :colspan="visibleColumns.length" :style="{ height: `${win.padTop}px` }"></td>
        </tr>
        <tr
          v-for="(row, index) in visibleRows"
          :key="keyOf(row, virtualOn ? win.start + index : index)"
          :class="{
            'nt-table__row--click': clickable,
            'nt-table__row--selected': isSelected(row, virtualOn ? win.start + index : index),
          }"
          :aria-selected="isSelected(row, virtualOn ? win.start + index : index) ? 'true' : undefined"
          :tabindex="clickable ? 0 : undefined"
          @click="clickable && onRow(row)"
          @dblclick="onRowDblClick(row, $event)"
          @contextmenu="onRowContextMenu(row, $event)"
          @keydown.enter.self.prevent="clickable && onRow(row)"
          @keydown.space.self.prevent="clickable && onRow(row)"
        >
          <td
            v-for="col in visibleColumns"
            :key="col.key"
            :style="{ textAlign: col.align || 'left' }"
            :class="[
              {
                mono: col.mono || col.align === 'right' || typeof row[col.key] === 'number',
                'nt-table__cell--spark': col.kind === 'sparkline',
              },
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
              <template v-else>{{ row[col.key] == null || row[col.key] === '' ? '—' : row[col.key] }}</template>
            </slot>
          </td>
        </tr>
        <tr v-if="virtualOn && win.padBottom > 0" class="nt-table__spacer" aria-hidden="true">
          <td :colspan="visibleColumns.length" :style="{ height: `${win.padBottom}px` }"></td>
        </tr>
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
}

.nt-table__col-btn {
  position: sticky;
  top: 3px;
  float: right;
  z-index: 3;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 20px;
  height: 20px;
  margin-right: 4px;
  margin-bottom: -20px;
  padding: 0;
  color: var(--nt-text-3);
  background: var(--nt-th-bg, var(--nt-bg-1));
  border: 1px solid transparent;
  border-radius: var(--nt-radius-s);
  cursor: pointer;
  transition: color var(--nt-dur-1, 120ms) var(--nt-ease, ease),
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
  opacity: 0.55;
  transition:
    color var(--nt-dur-1, 120ms) var(--nt-ease, ease),
    opacity var(--nt-dur-1, 120ms) var(--nt-ease, ease);
}

.nt-table th.nt-table__th--sort:hover .nt-table__sort {
  opacity: 0.9;
}

.nt-table__sort--on {
  color: var(--nt-accent);
  opacity: 1;
}

.nt-table td {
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

.nt-table__cell--flash-up {
  animation: nt-table-flash-up 300ms var(--nt-ease, ease-out);
}

.nt-table__cell--flash-down {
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

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

.nt-table tbody td.nt-table__empty {
  padding: 16px;
  text-align: center;
  color: var(--nt-text-3);
}
</style>
