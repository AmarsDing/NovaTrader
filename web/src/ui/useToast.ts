/**
 * 应用内 toast（W1-T3 零 store 依赖）：
 * 经 shell-bridge.ts 派发与关闭通知，支持结构化回执元信息（symbol / account / actionLabel / onAction）。
 */
import {
  dismissFallbackToast,
  getShellBridge,
  pushFallbackToast,
  type ToastRecord,
} from './shell-bridge'

export type ToastMeta = Partial<Omit<ToastRecord, 'id' | 'kind' | 'title' | 'body'>>

export function useToast() {
  function dismiss(id: number) {
    const bridge = getShellBridge()
    if (bridge.dismissToast) bridge.dismissToast(id)
    else dismissFallbackToast(id)
  }

  function push(kind: ToastRecord['kind'], title: string, body = '', ttlMs = 4200, meta?: ToastMeta) {
    const bridge = getShellBridge()
    const id = bridge.pushToast
      ? bridge.pushToast(kind, title, body, meta)
      : pushFallbackToast(kind, title, body, meta)
    if (ttlMs > 0) setTimeout(() => dismiss(id), ttlMs)
    return id
  }

  return {
    push,
    dismiss,
    info: (title: string, body?: string, meta?: ToastMeta) => push('info', title, body, 4200, meta),
    success: (title: string, body?: string, meta?: ToastMeta) => push('success', title, body, 4200, meta),
    warn: (title: string, body?: string, meta?: ToastMeta) => push('warn', title, body, 6000, meta),
    error: (title: string, body?: string, meta?: ToastMeta) => push('error', title, body, 8000, meta),
  }
}
