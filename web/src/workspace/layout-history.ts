/**
 * G6 布局撤销/重做栈（dockview 序列化快照，容量 20）：
 * - 程序化整版切换（桌面包 / 预设 / 重置默认）前立即调用 recordLayout；
 * - 手动拖拽/关闭面板走 scheduleLayoutMutation（800ms 防抖合批）：
 *   把拖拽/关闭「之前」的稳定快照压栈，避免拖拽中间帧塞满栈，同时让 Ctrl+Z 真正撤销误关面板；
 * - 若用户在 800ms 防抖尚未到期前立刻按下 Ctrl+Z，undoLayout 会先冲刷挂起快照，零等待恢复。
 * 纯模块无 DOM 副作用（调用方决定套用），可单测。
 */
const CAPACITY = 20

/** 手动拖拽/关闭面板合并入栈防抖窗口（毫秒）。 */
export const MUTATION_DEBOUNCE_MS = 800

let undoStack: unknown[] = []
let redoStack: unknown[] = []

let committedSnapshot: unknown = null
let committedFingerprint = ''
let pendingBeforeSnapshot: unknown = null
let pendingNextSnapshot: unknown = null
let debounceTimer: ReturnType<typeof setTimeout> | null = null

function cloneSnapshot<T>(value: T): T {
  if (value == null || typeof value !== 'object') return value
  try {
    return JSON.parse(JSON.stringify(value)) as T
  } catch {
    return value
  }
}

function fingerprintOf(value: unknown): string {
  if (value == null) return ''
  try {
    return JSON.stringify(value)
  } catch {
    return String(value)
  }
}

/** 取消尚未落栈的手势防抖定时器。 */
export function cancelLayoutMutation(): void {
  if (debounceTimer !== null) {
    clearTimeout(debounceTimer)
    debounceTimer = null
  }
  pendingBeforeSnapshot = null
  pendingNextSnapshot = null
}

/** 同步当前稳定基线快照（启动加载 / 程序化切桌 / Undo / Redo 完成后调用）。 */
export function syncCommittedLayout(snapshot: unknown): void {
  cancelLayoutMutation()
  if (snapshot == null) {
    committedSnapshot = null
    committedFingerprint = ''
    return
  }
  committedSnapshot = cloneSnapshot(snapshot)
  committedFingerprint = fingerprintOf(committedSnapshot)
}

/** 立即提交挂起的手势变更：仅当终态与基线确实不同才把「变更前快照」压入撤销栈。 */
export function flushLayoutMutation(): boolean {
  if (debounceTimer !== null) {
    clearTimeout(debounceTimer)
    debounceTimer = null
  }
  const before = pendingBeforeSnapshot
  const next = pendingNextSnapshot
  pendingBeforeSnapshot = null
  pendingNextSnapshot = null
  if (next == null) return false
  const nextFp = fingerprintOf(next)
  const changed = before != null && nextFp !== committedFingerprint
  if (changed) {
    pushUndo(before)
  }
  committedSnapshot = cloneSnapshot(next)
  committedFingerprint = nextFp
  return changed
}

/**
 * 捕获用户手动拖拽 / 调整分栏 / 关闭面板引发的布局变更（默认 800ms 防抖）。
 * 首帧锁住变更前快照，连续拖拽期间持续重置计时器，静置 800ms 后合批入栈一次。
 */
export function scheduleLayoutMutation(nextSnapshot: unknown, debounceMs = MUTATION_DEBOUNCE_MS): void {
  if (nextSnapshot == null) return
  if (committedSnapshot == null) {
    syncCommittedLayout(nextSnapshot)
    return
  }
  if (pendingBeforeSnapshot == null) {
    pendingBeforeSnapshot = cloneSnapshot(committedSnapshot)
  }
  pendingNextSnapshot = cloneSnapshot(nextSnapshot)
  if (debounceTimer !== null) clearTimeout(debounceTimer)
  debounceTimer = setTimeout(() => {
    flushLayoutMutation()
  }, Math.max(0, debounceMs))
}

function pushUndo(snapshot: unknown): void {
  undoStack.push(cloneSnapshot(snapshot))
  if (undoStack.length > CAPACITY) undoStack.shift()
  redoStack = []
}

/** 程序化切换前调用：压入当前快照；任何新切换清空重做栈（经典编辑器语义）。 */
export function recordLayout(current: unknown): void {
  cancelLayoutMutation()
  if (current == null) return
  pushUndo(current)
}

/** 撤销：先冲刷挂起的手势变更（避免误关后 800ms 内按 Ctrl+Z 失效），再弹出上一版。 */
export function undoLayout(current: unknown): unknown | null {
  if (pendingBeforeSnapshot != null) {
    if (pendingNextSnapshot == null && current != null) {
      pendingNextSnapshot = cloneSnapshot(current)
    }
    flushLayoutMutation()
  }
  const prev = undoStack.pop()
  if (prev === undefined) return null
  if (current != null) redoStack.push(cloneSnapshot(current))
  committedSnapshot = cloneSnapshot(prev)
  committedFingerprint = fingerprintOf(prev)
  return prev
}

/** 重做：current 回撤销栈，弹出并返回要套用的下一版；无可重做返回 null。 */
export function redoLayout(current: unknown): unknown | null {
  cancelLayoutMutation()
  const next = redoStack.pop()
  if (next === undefined) return null
  if (current != null) undoStack.push(cloneSnapshot(current))
  committedSnapshot = cloneSnapshot(next)
  committedFingerprint = fingerprintOf(next)
  return next
}

export function historySizes(): { undo: number; redo: number } {
  return { undo: undoStack.length, redo: redoStack.length }
}

/** 测试与账号切换时重置。 */
export function resetHistory(): void {
  cancelLayoutMutation()
  undoStack = []
  redoStack = []
  committedSnapshot = null
  committedFingerprint = ''
}
