/**
 * 弹层焦点管理（W1-T3 统一 LIFO 栈重构）：
 * - 打开：记录触发元素并把焦点送进层内（首个可聚焦元素，缺省落到 dialog 本身 tabindex=-1）；
 * - Tab/Shift+Tab 在层内循环，背景不可经键盘进入；
 * - Esc 不再在捕获阶段截断关闭，而是按选项统一汇入 useOverlay LIFO 栈：
 *   - NtModal 自身已登记 useOverlay，传入 esc: false 避免重复入栈；
 *   - 独立调用方（MonitorView / 通知详情等）默认 esc: true，自动通过 pushOverlayEntry 接入同一 LIFO 栈，
 *     保证内层 NtContextMenu / NtTooltip / 叠层弹框永远先于外层关闭；
 * - 关闭：焦点归位到触发元素（支持多窗 ownerDocument）。
 */
import { onBeforeUnmount } from 'vue'
import { pushOverlayEntry, type ImperativeOverlayToken } from './useOverlay'

export const FOCUSABLE_SELECTOR = [
  'a[href]',
  'area[href]',
  'button:not([disabled])',
  'input:not([disabled]):not([type="hidden"])',
  'select:not([disabled])',
  'textarea:not([disabled])',
  'iframe',
  'audio[controls]',
  'video[controls]',
  '[contenteditable]:not([contenteditable="false"])',
  'details > summary:first-of-type',
  '[tabindex]:not([tabindex="-1"])',
].join(',')

export interface ModalFocusOptions {
  /** 打开后首选焦点元素；缺省取层内首个可聚焦元素。 */
  initial?: HTMLElement | null
  /** 子菜单或二次确认接管时，不从上层弹框抢回 Tab。 */
  isTop?: () => boolean
  /** 关闭后焦点归位元素；缺省为打开前的 ownerDocument.activeElement。 */
  fallback?: HTMLElement | null
  /** 是否经 useOverlay 栈响应 Esc；默认 true。已自持 useOverlay 的组件（如 NtModal）传 false。 */
  esc?: boolean
  /** 接入 useOverlay 栈时是否标记为阻断态模态；默认 true。 */
  blocking?: boolean
}

export function queryFocusableElements(root: HTMLElement): HTMLElement[] {
  const doc = root.ownerDocument || document
  return [...root.querySelectorAll<HTMLElement>(FOCUSABLE_SELECTOR)].filter((el) => {
    if (el.tabIndex < 0) return false
    if (el.hasAttribute('disabled') || el.getAttribute('aria-hidden') === 'true') return false
    const style = doc.defaultView?.getComputedStyle?.(el)
    if (style && (style.display === 'none' || style.visibility === 'hidden')) return false
    return el.offsetWidth > 0 || el.offsetHeight > 0 || el === doc.activeElement || el.getClientRects().length > 0
  })
}

export function createModalFocus() {
  let dialog: HTMLElement | null = null
  let hostDoc: Document | null = null
  let restoreEl: HTMLElement | null = null
  let keyHandler: ((event: KeyboardEvent) => void) | null = null
  let overlayToken: ImperativeOverlayToken | null = null

  function deactivate(restore = true) {
    if (keyHandler && hostDoc) hostDoc.removeEventListener('keydown', keyHandler, true)
    keyHandler = null
    overlayToken?.remove()
    overlayToken = null
    const doc = hostDoc
    dialog = null
    hostDoc = null
    if (restore && restoreEl?.isConnected) {
      const target = restoreEl
      const win = doc?.defaultView ?? (typeof window !== 'undefined' ? window : null)
      const schedule = win?.requestAnimationFrame?.bind(win) ?? ((cb: () => void) => setTimeout(cb, 0))
      schedule(() => target.focus({ preventScroll: true }))
    }
    restoreEl = null
  }

  function activate(next: HTMLElement | null, onClose: () => void, options: ModalFocusOptions = {}) {
    deactivate(false)
    if (!next || typeof document === 'undefined') return
    const doc = next.ownerDocument || document
    dialog = next
    hostDoc = doc
    restoreEl = options.fallback ?? ((doc.activeElement as HTMLElement | null) || null)
    const initial = options.initial ?? queryFocusableElements(next)[0] ?? next
    initial.focus({ preventScroll: true })

    if (options.esc ?? true) {
      overlayToken = pushOverlayEntry({
        onEsc: onClose,
        blocking: options.blocking ?? true,
        ownerDocument: doc,
      })
    }

    keyHandler = (event: KeyboardEvent) => {
      if (event.key !== 'Tab' || !dialog || event.defaultPrevented || options.isTop?.() === false) return
      const list = queryFocusableElements(dialog)
      if (!list.length) {
        event.preventDefault()
        dialog.focus({ preventScroll: true })
        return
      }
      const first = list[0]
      const last = list[list.length - 1]
      const active = doc.activeElement as HTMLElement | null
      if (event.shiftKey && (active === first || active === dialog || !dialog.contains(active))) {
        event.preventDefault()
        last.focus()
      } else if (!event.shiftKey && (active === last || !dialog.contains(active))) {
        event.preventDefault()
        first.focus()
      }
    }
    doc.addEventListener('keydown', keyHandler, true)
  }

  onBeforeUnmount(() => deactivate(false))

  return { activate, deactivate }
}
