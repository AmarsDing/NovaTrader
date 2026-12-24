/**
 * UI / Display 层与外壳层（stores / workspace / api）之间的纯接口桥接器（W1-T3）。
 *
 * 架构纪律（CLAUDE.md §6）：
 * - 本文件位于 ui/ 层，严禁 import @/stores/*、@/router/*、pinia、vue-router、@/workspace/* 或运行时 @/api/*；
 * - 宿主外壳（如 WorkbenchView）启动时调用 registerShellBridge(...) 注入真实 store/路由/API 能力；
 * - 未注册桥接时（如独立单测或 /dev/gallery），内置响应式本地 fallback toast 与共享单实例 1s 时钟，
 *   确保所有 ui/ 与 display/ 组件可零依赖独立挂载与测试。
 */
import { ref, shallowRef } from 'vue'
import { serverNow } from '@/utils/server-clock'

export interface ToastRecord {
  id: number
  kind: 'info' | 'success' | 'warn' | 'error'
  title: string
  body?: string
  symbol?: string
  account?: string
  actionLabel?: string
  onAction?: () => void
}

export interface SymbolSummary {
  code: string
  name: string
  hasName: boolean
  board?: string
  industry?: string
  peTtm?: number | null
  pb?: number | null
  circMv?: number | null
  totalMv?: number | null
  isSt?: boolean
}

export interface HoverContextAnnouncement {
  title: string
  time?: string
  kind?: string
  id?: string
  source?: string
  url?: string
}

export interface HoverContextPayload {
  announcements?: HoverContextAnnouncement[]
  regRisk?: { status?: string; dev10?: number | null; dev3?: number | null }
  quote?: { last?: number | null; pctChg?: number | null }
}

export interface ShellBridge {
  getNowMs?: () => number
  getToasts?: () => ToastRecord[]
  pushToast?: (
    kind: ToastRecord['kind'],
    title: string,
    body?: string,
    meta?: Partial<Omit<ToastRecord, 'id' | 'kind' | 'title' | 'body'>>,
  ) => number
  dismissToast?: (id: number) => void
  resolveSymbol?: (code: string) => SymbolSummary
  ensureSymbols?: (codes: string[]) => void
  openSymbol?: (code: string, opts?: { source?: string; panelId?: string; f10?: boolean }) => void
  openPanel?: (panelId: string, params?: Record<string, unknown>) => void
  fetchSymbolHoverContext?: (code: string) => Promise<HoverContextPayload | null>
  fetchIndexSnapshot?: () => Promise<unknown>
  fetchSignalEvents?: (signalId: string) => Promise<unknown>
}

const bridgeRef = shallowRef<ShellBridge>({})

export function registerShellBridge(partial: Partial<ShellBridge>): void {
  bridgeRef.value = { ...bridgeRef.value, ...partial }
}

export function getShellBridge(): ShellBridge {
  return bridgeRef.value
}

/* ---------- 本地响应式 Fallback Toast 队列（独立运行/单测兜底） ---------- */

const fallbackToasts = ref<ToastRecord[]>([])
let fallbackToastSeq = 0

export function getFallbackToasts(): ToastRecord[] {
  return fallbackToasts.value
}

export function pushFallbackToast(
  kind: ToastRecord['kind'],
  title: string,
  body = '',
  meta?: Partial<Omit<ToastRecord, 'id' | 'kind' | 'title' | 'body'>>,
): number {
  const id = ++fallbackToastSeq
  fallbackToasts.value = [
    ...fallbackToasts.value,
    {
      id,
      kind,
      title,
      body: body || undefined,
      ...(meta ?? {}),
    },
  ]
  return id
}

export function dismissFallbackToast(id: number): void {
  if (!fallbackToasts.value.some((item) => item.id === id)) return
  fallbackToasts.value = fallbackToasts.value.filter((item) => item.id !== id)
}

/* ---------- 共享单实例 Fallback 1s 时钟（多 NtFreshness 共享唯一定时器） ---------- */

const fallbackNow = ref<number>(serverNow())
let clockRefs = 0
let clockTimer: ReturnType<typeof setInterval> | null = null

export function retainFallbackClock(): void {
  clockRefs += 1
  fallbackNow.value = serverNow()
  if (clockTimer === null) {
    clockTimer = setInterval(() => {
      fallbackNow.value = serverNow()
    }, 1000)
  }
}

export function releaseFallbackClock(): void {
  clockRefs = Math.max(0, clockRefs - 1)
  if (clockRefs === 0 && clockTimer !== null) {
    clearInterval(clockTimer)
    clockTimer = null
  }
}

export function getFallbackNowMs(): number {
  const tick = fallbackNow.value
  return clockRefs > 0 ? tick : serverNow()
}

/** 仅用于单测清理：清空已注册桥接、重置 fallback 队列并停止 fallback 定时器。 */
export function resetShellBridge(): void {
  bridgeRef.value = {}
  fallbackToasts.value = []
  fallbackToastSeq = 0
  clockRefs = 0
  if (clockTimer !== null) {
    clearInterval(clockTimer)
    clockTimer = null
  }
  fallbackNow.value = serverNow()
}
