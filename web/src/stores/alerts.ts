/**
 * 通知中心（M10）+ 应用内 toast 桥 + L4 极端告警（含 Kill Switch）帧队列。
 * toast 由 WS push / 操作结果驱动；P2 的 NtToast 组件消费 toasts；
 * L4 队列接收所有较新的 WS killswitch/breaker/reject_rate/order_unknown 帧，绝不静默丢弃。
 */
import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import { listMessages, type NotifyMessage } from '@/api/notify'
import { publishUnreadBaseline } from '@/stores/notify-sync'
import { quiet } from '@/utils/async'
import { createRefreshQueue } from '@/utils/refresh-queue'
import { serverNow } from '@/utils/server-clock'

export interface ToastItem {
  id: number
  kind: 'info' | 'success' | 'warn' | 'error'
  title: string
  body: string
  at: number
  /** P2：同因连发计数（bumpToast 累加）；首条无该字段，消费侧按 1 读。 */
  count?: number
  /** 可选结构化回执元数据：关联标的/账户与可点击操作（例如「查看委托 ›」） */
  symbol?: string
  account?: string
  actionLabel?: string
  onAction?: () => void
}

export interface PushToastOptions {
  symbol?: string
  account?: string
  actionLabel?: string
  onAction?: () => void
}

export type L4AlertKind = 'killswitch' | 'breaker' | 'reject_rate' | 'order_unknown'

export interface L4AlertFrame {
  id: number
  kind: L4AlertKind
  source: string
  account: string
  symbol: string
  title: string
  body: string
  reason: string
  at: string
  seq: number | null
  acknowledged: boolean
  fingerprint: string
}

export interface WsAlertFrameInput {
  topic: string
  data: unknown
  seq?: number | null
}

let toastSeq = 0
let l4Seq = 0

/** G3：应用内 toast 栈硬上限，高频告警时挤掉最旧，防屏幕右上一片糊。 */
export const MAX_TOASTS = 5

const MAX_L4_HISTORY = 50

/** 归一 L4 极端告警类型（兼容后端 killswitch / kill-switch / kill_switch）。 */
export function normalizeL4Kind(raw: string): L4AlertKind | null {
  const key = raw.trim().toLowerCase().replace(/-/g, '_')
  if (key === 'killswitch' || key === 'kill_switch') return 'killswitch'
  if (key === 'breaker' || key === 'reject_rate' || key === 'order_unknown') return key
  return null
}

function l4TitleOf(kind: L4AlertKind): string {
  switch (kind) {
    case 'killswitch':
      return 'Kill Switch 已触发'
    case 'breaker':
      return '熔断已锁存'
    case 'reject_rate':
      return '拦截率预警'
    case 'order_unknown':
      return '委托状态未知'
  }
}

function readStr(record: Record<string, unknown>, ...keys: string[]): string {
  for (const k of keys) {
    const v = record[k]
    if (typeof v === 'string' && v.trim()) return v.trim()
  }
  return ''
}

export const useAlertsStore = defineStore('alerts', () => {
  const messages = ref<NotifyMessage[]>([])
  const loading = ref(false)
  const ready = ref(false)
  const toasts = ref<ToastItem[]>([])
  const l4Queue = ref<L4AlertFrame[]>([])

  const unreadCount = computed(() => messages.value.filter((m) => !m.read).length)
  const activeL4 = computed<L4AlertFrame | null>(() => l4Queue.value.find((item) => !item.acknowledged) ?? null)
  const unacknowledgedL4Count = computed<number>(() => l4Queue.value.filter((item) => !item.acknowledged).length)

  const refresh = createRefreshQueue(async () => {
    loading.value = true
    try {
      const list = await quiet(() => listMessages({ limit: 100 }))
      if (list) {
        messages.value = list
        /* 批次 A5：服务端未读回种 StatusBar 角标基线（notify.unread 单源，推送增量在其上累加；
           通过 notify-sync 零环桥解耦 alerts ↔ notify，避免拉入 utils/notify → alerts → stores/notify → ws/hub 环）。 */
        publishUnreadBaseline(list.filter((m) => !m.read).length)
      }
      ready.value = list != null
      return ready.value
    } finally {
      loading.value = false
    }
  })

  function pushToast(kind: ToastItem['kind'], title: string, body = '', meta?: PushToastOptions): number {
    const id = ++toastSeq
    /* P2-10：toast 时刻与底栏时段钟同走服务端钟（未校准回退本地）。 */
    const item: ToastItem = {
      id,
      kind,
      title,
      body,
      at: serverNow(),
      ...(meta?.symbol ? { symbol: meta.symbol } : {}),
      ...(meta?.account ? { account: meta.account } : {}),
      ...(meta?.actionLabel ? { actionLabel: meta.actionLabel } : {}),
      ...(meta?.onAction ? { onAction: meta.onAction } : {}),
    }
    toasts.value.push(item)
    if (toasts.value.length > MAX_TOASTS) toasts.value.splice(0, toasts.value.length - MAX_TOASTS)
    return id
  }

  function dismissToast(id: number) {
    toasts.value = toasts.value.filter((t) => t.id !== id)
  }

  /**
   * 接入 WS `alert` 主题的 L4 极端告警帧（含 killswitch）：
   * - 修复旧版直接丢弃 killswitch WS 帧的问题：即使当前已处于 killActive 或已确认过前一条，
   *   只要收到更新的 seq / 时间戳 / 原因 / 来源，就必须入队，绝不静默丢弃；
   * - killswitch 帧若显式携带 `active: false`（解除急停回执），不作为触发入队，而是释放旧 killswitch 锁定；
   * - 仅对完全一致的重复帧（同 seq 或同 fingerprint）做幂等去重。
   */
  function ingestWsAlertFrame(msg: WsAlertFrameInput): L4AlertFrame | null {
    if (msg.topic !== 'alert' || !msg.data || typeof msg.data !== 'object') return null
    const record = msg.data as Record<string, unknown>
    const kind = normalizeL4Kind(readStr(record, 'kind', 'type'))
    if (!kind) return null

    // killswitch 显式解除帧：不触发新 L4 警报
    if (kind === 'killswitch' && record.active === false) {
      return null
    }

    const level = readStr(record, 'level', 'severity', 'priority').toLowerCase()
    if (level && level !== 'critical' && level !== 'fatal') return null

    const account = readStr(record, 'account_type', 'accountType', 'account')
    const source = readStr(record, 'source') || 'risk'
    const symbol = readStr(record, 'symbol', 'code')
    const reason = readStr(record, 'reason', 'message', 'body') || '触发风控极端预警'
    const title = readStr(record, 'title', 'subject') || l4TitleOf(kind)
    const at = readStr(record, 'at', 'time') || new Date(serverNow()).toISOString()
    const seq = typeof msg.seq === 'number' && Number.isSafeInteger(msg.seq) ? msg.seq : null
    const fingerprint = [kind, source, account, symbol, reason, at, seq ?? ''].join('|')

    // 仅幂等去重完全相同的帧；绝不因为已有同 kind 的旧帧就丢弃新帧。
    if (
      l4Queue.value.some(
        (existing) => (seq != null && existing.seq === seq) || existing.fingerprint === fingerprint,
      )
    ) {
      return null
    }

    const frame: L4AlertFrame = {
      id: ++l4Seq,
      kind,
      source: account ? `${source} · ${account}` : source,
      account,
      symbol,
      title,
      body: reason,
      reason,
      at,
      seq,
      acknowledged: false,
      fingerprint,
    }
    l4Queue.value.push(frame)

    // 保留所有未确认帧；仅裁剪超出上限的已确认历史帧。
    if (l4Queue.value.length > MAX_L4_HISTORY) {
      const idx = l4Queue.value.findIndex((item) => item.acknowledged)
      if (idx >= 0) l4Queue.value.splice(idx, 1)
    }
    return frame
  }

  function acknowledgeL4(id: number): boolean {
    const item = l4Queue.value.find((f) => f.id === id)
    if (!item || item.acknowledged) return false
    item.acknowledged = true
    return true
  }

  function dismissL4(id: number): void {
    l4Queue.value = l4Queue.value.filter((f) => f.id !== id)
  }

  function clearL4(kind?: L4AlertKind): void {
    if (!kind) {
      l4Queue.value = []
      return
    }
    l4Queue.value = l4Queue.value.filter((f) => f.kind !== kind)
  }

  return {
    messages,
    loading,
    ready,
    toasts,
    unreadCount,
    l4Queue,
    activeL4,
    unacknowledgedL4Count,
    refresh,
    pushToast,
    dismissToast,
    ingestWsAlertFrame,
    acknowledgeL4,
    dismissL4,
    clearL4,
  }
})

/**
 * P2：同因 toast 计数命中（bump）——新帧与前条同因时不新增条目，计数 +1 并刷新时刻；
 * 返回是否命中。不新增条目、不改 MAX_TOASTS、不改 pushToast 行为，供推送汇聚方在
 * pushToast 前调用（配合 alert-levels 的 causeKey/createCauseAggregator 判定同因）。
 * id 取 pushToast 返回值；容忍字符串形入参（帧字段串化场景）。
 */
export function bumpToast(id: number | string): boolean {
  const store = useAlertsStore()
  const nid = typeof id === 'string' ? Number(id) : id
  const t = store.toasts.find((x) => x.id === nid)
  if (!t) return false
  t.count = (t.count || 1) + 1
  /* 与 pushToast 同走服务端钟（未校准回退本地），防计数刷新把时刻打回本地漂移。 */
  t.at = serverNow()
  return true
}
