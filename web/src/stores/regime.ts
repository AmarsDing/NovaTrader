/**
 * 双轴市场状态机与人机协同顶栏状态 Store（综合升级总方案 §1.2.1 & §3.6.1）：
 * - 内盘情绪 5 态（ice/recover/warm/hot/fade）+ 外盘 GRAI Z-Score + 跨资产背离告警 + Overlay 3 态；
 * - L0–L3 自主协同分级 + 顶栏宏观总仓位旋钮（macro_max_pos）+ L2 异常待裁决队列；
 * - 支持定时轮询 + WebSocket 实时推送更新，Pinia scope 销毁时自动释放订阅与定时器；
 * - 严格遵守「没取到 ≠ 0」：所有缺失读数一律保持 null，绝不填 0 冒充。
 */
import { defineStore } from 'pinia'
import { computed, onScopeDispose, ref } from 'vue'
import {
  getAutonomyConfig,
  listHitlPending,
  normalizeAutonomyConfig,
  normalizeHitlTicket,
  updateAutonomyConfig,
  type AutonomyConfig,
  type AutonomyLevel,
  type HitlTicket,
} from '@/api/hitl'
import {
  getLatestRegime,
  normalizeRegimeSnapshot,
  type CrossAssetAlert,
  type OverlayState,
  type RegimeSnapshot,
  type RegimeStage,
  type StructuralScissors,
} from '@/api/regime'
import { quiet } from '@/utils/async'
import { messageOf, type RawRecord } from '@/utils/format'
import { createRefreshQueue } from '@/utils/refresh-queue'
import { serverNow } from '@/utils/server-clock'
import { onPush, type WsPushMessage } from '@/ws/hub'

const DEFAULT_POLL_MS = 15_000

export interface RegimeSyncOptions {
  pollMs?: number
  immediate?: boolean
}

export const useRegimeStore = defineStore('regime', () => {
  const snapshot = ref<RegimeSnapshot | null>(null)
  const found = ref(false)
  const loading = ref(false)
  const error = ref('')
  const lastUpdatedAt = ref(0)

  const autonomy = ref<AutonomyConfig | null>(null)
  const pendingTickets = ref<HitlTicket[]>([])
  /** 最近一次待裁决队列有没有读到；false 时界面不能写「没有工单」（工单会超时作废）。 */
  const pendingOk = ref(false)
  const savingAutonomy = ref(false)

  /* ---------- 双轴 Regime 派生只读视图 ---------- */

  const stage = computed<RegimeStage | ''>(() => snapshot.value?.stage ?? '')
  const overlayState = computed<OverlayState | ''>(() => snapshot.value?.overlayState ?? '')
  const graiZscore = computed<number | null>(() => snapshot.value?.graiZscore ?? null)
  const cnOffshoreZscore = computed<number | null>(() => snapshot.value?.cnOffshoreZscore ?? null)
  const styleScissors = computed<number | null>(() => snapshot.value?.styleScissors ?? null)
  const structuralScissors = computed<StructuralScissors | null>(() => snapshot.value?.structuralScissors ?? null)
  const hmmProbs = computed<Record<string, number | null>>(() => snapshot.value?.hmmProbs ?? {})
  const crossAssetAlerts = computed<CrossAssetAlert[]>(() => snapshot.value?.crossAssetAlerts ?? [])
  const hasCriticalAlert = computed(
    () => overlayState.value === 'crisis_shock' || crossAssetAlerts.value.some((a) => a.severity === 'critical'),
  )
  const suggestedMaxPos = computed<number | null>(() => snapshot.value?.suggestedMaxPos ?? null)

  /* ---------- L0–L3 自主协同与宏观总仓位旋钮 ---------- */

  const autonomyLevel = computed<AutonomyLevel | null>(() => {
    const lv = autonomy.value?.level
    return lv ? (lv as AutonomyLevel) : null
  })
  const macroMaxPos = computed<number | null>(() => autonomy.value?.macroMaxPos ?? null)
  const bannedSectors = computed<string[]>(() => autonomy.value?.bannedSectors ?? [])
  const pendingCount = computed(() => pendingTickets.value.length)

  /* ---------- 刷新与写操作 ---------- */

  async function refreshRegime(): Promise<boolean> {
    try {
      const res = await getLatestRegime()
      found.value = res.found
      snapshot.value = res.snapshot
      error.value = ''
      lastUpdatedAt.value = serverNow()
      return res.found
    } catch (err) {
      error.value = messageOf(err)
      return false
    }
  }

  async function refreshAutonomy(): Promise<boolean> {
    const [cfg, pending] = await Promise.all([quiet(() => getAutonomyConfig()), quiet(() => listHitlPending())])
    if (cfg) autonomy.value = cfg
    pendingOk.value = pending != null
    if (pending) pendingTickets.value = pending
    return cfg != null
  }

  const refresh = createRefreshQueue(async () => {
    loading.value = true
    try {
      const [regimeOk, autonomyOk] = await Promise.all([refreshRegime(), refreshAutonomy()])
      return regimeOk || autonomyOk
    } finally {
      loading.value = false
    }
  })

  async function setAutonomyLevel(
    level: AutonomyLevel,
    opts: { actor?: string; reasonCode?: string } = {},
  ): Promise<AutonomyConfig> {
    savingAutonomy.value = true
    try {
      const updated = await updateAutonomyConfig({
        level,
        actor: opts.actor,
        reason_code: opts.reasonCode || 'topbar_level_switch',
      })
      autonomy.value = updated
      return updated
    } finally {
      savingAutonomy.value = false
    }
  }

  async function setMacroMaxPos(
    maxPos: number,
    opts: { actor?: string; reasonCode?: string } = {},
  ): Promise<AutonomyConfig> {
    if (!Number.isFinite(maxPos) || maxPos < 0 || maxPos > 1) {
      throw new RangeError('宏观总仓位旋钮必须在 [0, 1] 之间')
    }
    savingAutonomy.value = true
    try {
      const updated = await updateAutonomyConfig({
        macro_max_pos: Math.round(maxPos * 10000) / 10000,
        actor: opts.actor,
        reason_code: opts.reasonCode || 'topbar_macro_knob',
      })
      autonomy.value = updated
      return updated
    } finally {
      savingAutonomy.value = false
    }
  }

  /* ---------- WS 实时推送消费 ---------- */

  function applyRegimePush(raw: unknown): boolean {
    if (!raw || typeof raw !== 'object') return false
    const rec = raw as RawRecord
    const candidate = rec.snapshot && typeof rec.snapshot === 'object' ? rec.snapshot : rec
    const normalized = normalizeRegimeSnapshot(candidate)
    if (!normalized.stage && !normalized.overlayState && normalized.graiZscore === null && !normalized.asOf) {
      return false
    }
    snapshot.value = normalized
    found.value = true
    error.value = ''
    lastUpdatedAt.value = serverNow()
    return true
  }

  function handleWsPush(msg: WsPushMessage) {
    if (msg.topic === 'resume') {
      void refresh()
      return
    }
    const payload = msg.data && typeof msg.data === 'object' ? (msg.data as RawRecord) : null
    if (!payload) return

    // 1. 双轴 Regime 推送（独立事件或捎带在 market/alert 帧中）
    const ev = (msg.event ?? '').toLowerCase()
    const kind = String(payload.kind ?? payload.type ?? '').toLowerCase()
    if (ev === 'regime' || kind === 'regime' || payload.regime_snapshot || payload.regimeSnapshot) {
      applyRegimePush(payload.regime_snapshot ?? payload.regimeSnapshot ?? payload)
      return
    }
    if (payload.overlay_state !== undefined || payload.grai_zscore !== undefined) {
      applyRegimePush(payload)
      return
    }

    // 2. HITL 工单或自主等级推送
    if (ev === 'hitl_autonomy' || kind === 'hitl_autonomy') {
      autonomy.value = normalizeAutonomyConfig(payload)
      return
    }
    if (ev === 'hitl_ticket' || kind === 'hitl_ticket') {
      const ticket = normalizeHitlTicket(payload)
      if (!ticket.id) return
      const idx = pendingTickets.value.findIndex((t) => t.id === ticket.id)
      if (ticket.status === 'pending') {
        if (idx >= 0) pendingTickets.value.splice(idx, 1, ticket)
        else pendingTickets.value.unshift(ticket)
      } else if (idx >= 0) {
        pendingTickets.value.splice(idx, 1)
      }
    }
  }

  /* ---------- 轮询 + WS 生命周期管理 ---------- */

  let pollTimer: ReturnType<typeof setInterval> | null = null
  let unsubWs: (() => void) | null = null

  function startSync(opts: RegimeSyncOptions = {}): void {
    const pollMs = opts.pollMs ?? DEFAULT_POLL_MS
    if (!unsubWs) {
      unsubWs = onPush(handleWsPush)
    }
    if (pollTimer === null && pollMs > 0) {
      pollTimer = setInterval(() => {
        if (typeof document !== 'undefined' && document.hidden) return
        void refresh()
      }, pollMs)
    }
    if (opts.immediate !== false) {
      void refresh()
    }
  }

  function stopSync(): void {
    if (pollTimer !== null) {
      clearInterval(pollTimer)
      pollTimer = null
    }
    if (unsubWs) {
      unsubWs()
      unsubWs = null
    }
  }

  onScopeDispose(stopSync)

  return {
    snapshot,
    found,
    loading,
    error,
    lastUpdatedAt,
    stage,
    overlayState,
    graiZscore,
    cnOffshoreZscore,
    styleScissors,
    structuralScissors,
    hmmProbs,
    crossAssetAlerts,
    hasCriticalAlert,
    suggestedMaxPos,
    autonomy,
    autonomyLevel,
    macroMaxPos,
    bannedSectors,
    pendingTickets,
    pendingCount,
    pendingOk,
    savingAutonomy,
    refresh,
    refreshRegime,
    refreshAutonomy,
    setAutonomyLevel,
    setMacroMaxPos,
    applyRegimePush,
    startSync,
    stopSync,
  }
})
