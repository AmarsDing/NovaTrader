/**
 * 统一 LIFO 弹层 z 栈与 Esc 调度链（W1-T3）：
 * - open() 同 handle 先去重再入栈（杜绝重入孤儿与 zIndex 通胀），zIndex 80 起每层 +10；
 * - 统一 window 冒泡 Esc 调度：按 LIFO 栈顶派发，内层菜单/Tooltip/叠层 Modal 永远先于外层 Modal 关闭；
 * - 支持 blocking / consumeOnly（用于不可 Esc 关闭的强制模态，如 ConfirmSheet / L4 AlertCenter，
 *   消费 Esc 阻止穿透至底层但不关闭自身）；
 * - 支持多窗 popout（按 ownerDocument.defaultView 自动绑定对应窗口的 keydown 监听）；
 * - 组件作用域销毁自动出栈。
 */
import { onScopeDispose, ref, type Ref } from 'vue'

export interface OverlayOptions {
  /** 是否属于阻断背景快捷键的模态层（供 hasBlockingModal 查询）。 */
  blocking?: boolean
  /**
   * 仅消费 Esc 而不触发 onEsc（如 closable=false 的强确认弹层 / L4 急停锁）：
   * 设为 true 或返回 true 的函数时，栈顶消费 Esc 阻止泄漏至下层。
   */
  consumeOnly?: boolean | (() => boolean)
  /** 多屏 popout 场景下的宿主文档；缺省取当前 window。 */
  ownerDocument?: Document | null
}

interface OverlayEntry {
  id: number
  onEsc?: () => void
  blocking: boolean
  consumeOnly?: boolean | (() => boolean)
}

const stack: OverlayEntry[] = []
let seq = 0
const boundWindows = new WeakSet<Window>()

function handleEscape(event: KeyboardEvent) {
  if (event.key !== 'Escape' || event.defaultPrevented) return
  const top = stack[stack.length - 1]
  if (!top) return
  event.preventDefault()
  const consumeOnly = typeof top.consumeOnly === 'function' ? top.consumeOnly() : Boolean(top.consumeOnly)
  if (!consumeOnly) {
    top.onEsc?.()
  }
}

function ensureBound(doc?: Document | null) {
  const win = doc?.defaultView ?? (typeof window !== 'undefined' ? window : null)
  if (!win || boundWindows.has(win)) return
  boundWindows.add(win)
  win.addEventListener('keydown', handleEscape)
}

export interface OverlayHandle {
  visible: Ref<boolean>
  zIndex: Ref<number>
  open: (opts?: { ownerDocument?: Document | null }) => void
  close: () => void
  isTop: () => boolean
  isTopModal: () => boolean
}

export interface ImperativeOverlayToken {
  id: number
  zIndex: number
  isTop: () => boolean
  remove: () => void
}

/** 供命令式工具（如 modal-focus.ts）接入同一 LIFO 栈，杜绝捕获阶段 Esc 抢跑。 */
export function pushOverlayEntry(opts: {
  onEsc?: () => void
  blocking?: boolean
  consumeOnly?: boolean | (() => boolean)
  ownerDocument?: Document | null
}): ImperativeOverlayToken {
  ensureBound(opts.ownerDocument)
  const id = ++seq
  stack.push({
    id,
    onEsc: opts.onEsc,
    blocking: Boolean(opts.blocking),
    consumeOnly: opts.consumeOnly,
  })
  const zIndex = 80 + stack.length * 10
  return {
    id,
    zIndex,
    isTop: () => stack.length > 0 && stack[stack.length - 1].id === id,
    remove: () => {
      const index = stack.findIndex((entry) => entry.id === id)
      if (index >= 0) stack.splice(index, 1)
    },
  }
}

/** 当前栈内是否存在阻断型模态层（供全局快捷键与图表 Esc 守卫判定）。 */
export function hasBlockingModal(): boolean {
  return stack.some((entry) => entry.blocking)
}

/** 当前栈内是否存在任意打开的弹层。 */
export function hasOpenOverlay(): boolean {
  return stack.length > 0
}

export function useOverlay(onEsc?: () => void, options: OverlayOptions = {}): OverlayHandle {
  ensureBound(options.ownerDocument)
  const visible = ref(false)
  const zIndex = ref(80)
  let id = 0

  function open(openOpts?: { ownerDocument?: Document | null }) {
    ensureBound(openOpts?.ownerDocument ?? options.ownerDocument)
    close()
    id = ++seq
    stack.push({
      id,
      onEsc,
      blocking: Boolean(options.blocking),
      consumeOnly: options.consumeOnly,
    })
    visible.value = true
    zIndex.value = 80 + stack.length * 10
  }

  function close() {
    const index = stack.findIndex((entry) => entry.id === id)
    if (index >= 0) stack.splice(index, 1)
    visible.value = false
  }

  function isTop(): boolean {
    return id > 0 && stack.length > 0 && stack[stack.length - 1].id === id
  }

  // 提示浮层可先消费 Escape，但不接管父窗口的 Tab 循环。
  function isTopModal(): boolean {
    for (let i = stack.length - 1; i >= 0; i--) {
      if (stack[i].blocking) return stack[i].id === id
    }
    return isTop()
  }

  onScopeDispose(() => {
    const index = stack.findIndex((entry) => entry.id === id)
    if (index >= 0) stack.splice(index, 1)
  })

  return { visible, zIndex, open, close, isTop, isTopModal }
}
