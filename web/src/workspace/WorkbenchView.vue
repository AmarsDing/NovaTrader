<script setup lang="ts">
/**
 * 工作台（`/` 默认路由）：
 * - 支持双模式无缝切换（持久化 localStorage）：
 *   1. `cockpit`（默认主入口 · 五航道驾驶舱）：作战中枢 / 情报与追踪 / 自动交易与风控 / 数据管线拓扑 / 复盘与绩效
 *      + 随行 AI 智脑抽屉（主画布物理退后）；
 *   2. `dock`（专家多屏 Dockview 扩展）：保留全部 27 面板、多实例分屏、4 色符号联动、时段桌包与多屏 popout。
 * - 顶栏双脉冲带：CommandBar + 无缝嵌入的 36px 单行 NtRegimeRibbon（内盘 5 态 + 外围 GRAI + L0–L3 + 宏观仓位旋钮）。
 * - 全局禁用浏览器原生右键菜单（AGENTS.md §6 #18）：输入框与已选中文本复制放行，其余静默拦截。
 * - 工作区云同步：启动读 GET /api/workspace/prefs，布局/画线/联动组变更防抖写 PUT /api/workspace/prefs，离线优雅降级 localStorage。
 */
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { request } from '@/api/http'
import type { AutonomyLevel } from '@/api/hitl'
import { getRegimeHistory, type RegimeSnapshot } from '@/api/regime'
import ConfirmSheet from '@/widgets/ConfirmSheet.vue'
import { useAccountStore } from '@/stores/account'
import { useAdmissionStore } from '@/stores/admission'
import { useAuthStore } from '@/stores/auth'
import { useLayoutStore } from '@/stores/layout'
import { useMarketStore } from '@/stores/market'
import { useRegimeStore } from '@/stores/regime'
import { useRiskStore } from '@/stores/risk'
import { useSettingsStore } from '@/stores/settings'
import { useAiRequestStore } from '@/stores/ai-request'
import { useSymbolStore } from '@/stores/symbol'
import { useF10Store } from '@/stores/f10'
import { PAPER_DAYS_REQUIRED } from '@/view/decision-desk'
import { VISUAL_DOCUMENT_EVENT } from '@/theme/visual-quality'
import { clock, messageOf } from '@/utils/format'
import { useToast } from '@/ui/useToast'
import { isLive, link, restartLink } from '@/ws/hub'
import NtRegimeRibbon from '@/display/NtRegimeRibbon.vue'
import CommandBar from './CommandBar.vue'
import CommandPalette from './CommandPalette.vue'
import FunctionIndexOverlay from './FunctionIndexOverlay.vue'
import StatusBar from './StatusBar.vue'
import DockHost from './DockHost.vue'
import AlertCenter from './AlertCenter.vue'
import F10Drawer from './F10Drawer.vue'
import ConfigCenter from '@/view/ConfigCenter.vue'
import NtToast from '@/ui/NtToast.vue'
import NtIcon from '@/ui/NtIcon.vue'
import type { IconName } from '@/ui/icons'
import CommandDeckView from './cockpit/CommandDeckView.vue'
import IntelHubView from './cockpit/IntelHubView.vue'
import AutopilotHubView from './cockpit/AutopilotHubView.vue'
import PipelineHubView from './cockpit/PipelineHubView.vue'
import ReviewHubView from './cockpit/ReviewHubView.vue'
import AiCopilotDrawer from './cockpit/AiCopilotDrawer.vue'
import { startWatchdog } from './connection-watchdog'
import { getWorkbench } from './inject'
import { allPanelLinkGroups, hydratePanelLinkGroups } from './panel-registry'
import { isEditable, startHotkeys } from './shortcuts'

type WorkspaceMode = 'cockpit' | 'dock'
type MissionTab = 'command' | 'intel' | 'autopilot' | 'pipeline' | 'review'

interface WorkspacePrefsPayload {
  dock_layouts: Record<string, unknown>
  kline_drawings: Record<string, unknown>
  table_columns: Record<string, unknown>
  plot_configs: Record<string, unknown>
  updated_at?: string
}

const MODE_KEY = 'nt.workbench.mode.v1'
const TAB_KEY = 'nt.workbench.mission.v1'
const WORKSPACE_PREFS_LOCAL_KEY = 'nt.workspace.prefs.v1'
const PREFS_SYNC_DEBOUNCE_MS = 1500
const MACRO_KNOB_DEBOUNCE_MS = 350

function readMode(): WorkspaceMode {
  try {
    const saved = localStorage.getItem(MODE_KEY)
    if (saved === 'dock' || saved === 'cockpit') return saved
  } catch {
    /* 忽略 */
  }
  return 'cockpit'
}

function readTab(): MissionTab {
  try {
    const saved = localStorage.getItem(TAB_KEY)
    if (saved === 'command' || saved === 'intel' || saved === 'autopilot' || saved === 'pipeline' || saved === 'review') return saved
  } catch {
    /* 忽略 */
  }
  return 'command'
}

function asObj(value: unknown): Record<string, unknown> {
  return value && typeof value === 'object' && !Array.isArray(value) ? (value as Record<string, unknown>) : {}
}

function readLocalWorkspacePrefs(): WorkspacePrefsPayload {
  try {
    const raw = localStorage.getItem(WORKSPACE_PREFS_LOCAL_KEY)
    if (!raw) {
      return { dock_layouts: {}, kline_drawings: {}, table_columns: {}, plot_configs: {} }
    }
    const parsed = asObj(JSON.parse(raw))
    return {
      dock_layouts: asObj(parsed.dock_layouts),
      kline_drawings: asObj(parsed.kline_drawings),
      table_columns: asObj(parsed.table_columns),
      plot_configs: asObj(parsed.plot_configs),
      updated_at: typeof parsed.updated_at === 'string' ? parsed.updated_at : undefined,
    }
  } catch {
    return { dock_layouts: {}, kline_drawings: {}, table_columns: {}, plot_configs: {} }
  }
}

function writeLocalWorkspacePrefs(payload: WorkspacePrefsPayload): void {
  try {
    localStorage.setItem(WORKSPACE_PREFS_LOCAL_KEY, JSON.stringify(payload))
  } catch {
    /* localStorage 不可用时仅保内存态 */
  }
}

const route = useRoute()
const router = useRouter()
const accountStore = useAccountStore()
const admissionStore = useAdmissionStore()
const auth = useAuthStore()
const layoutStore = useLayoutStore()
const marketStore = useMarketStore()
const regimeStore = useRegimeStore()
const riskStore = useRiskStore()
const settings = useSettingsStore()
const symbolStore = useSymbolStore()
const toast = useToast()

const dock = ref<InstanceType<typeof DockHost> | null>(null)
const cockpitScrollRef = ref<HTMLElement | null>(null)
const palette = ref<InstanceType<typeof CommandPalette> | null>(null)
const help = ref<InstanceType<typeof FunctionIndexOverlay> | null>(null)
const configOpen = ref(false)
const workspaceMode = ref<WorkspaceMode>(readMode())
const missionTab = ref<MissionTab>(readTab())
const aiDrawerOpen = ref(false)
/* 任何页面登记智脑任务（stores/ai-request）都打开随行智脑抽屉，由抽屉执行任务 */
const aiRequest = useAiRequestStore()
watch(
  () => aiRequest.current?.nonce,
  (n) => {
    if (n) aiDrawerOpen.value = true
  },
)

/** 五航道：顺序即业务先后，也是数字键 1–5 的顺序。short 是导航栏上的两字标签。 */
const MISSIONS: { id: MissionTab; label: string; short: string; en: string; icon: IconName }[] = [
  { id: 'command', label: '作战中枢', short: '作战', en: 'Command', icon: 'signal' },
  { id: 'intel', label: '情报与追踪', short: '情报', en: 'Intel', icon: 'intel' },
  { id: 'autopilot', label: '自动交易与风控', short: '自动', en: 'Autopilot', icon: 'shield' },
  { id: 'pipeline', label: '数据管线拓扑', short: '数据', en: 'Pipeline', icon: 'server' },
  { id: 'review', label: '复盘与绩效', short: '复盘', en: 'Review', icon: 'backtest' },
]

/** 顶栏的「我在哪」：驾驶舱显示当前航道，专家多屏显示固定标题。 */
const where = computed(() => {
  if (workspaceMode.value === 'dock') return { title: '专家多屏', en: 'Expert Dock' }
  const mission = MISSIONS.find((m) => m.id === missionTab.value) ?? MISSIONS[0]
  return { title: mission.label, en: mission.en }
})

const banner = computed(() => {
  if (isLive()) return ''
  const local = auth.user?.local ? ' · 本地会话' : ''
  if (link.health === 'down') return `admin 不可达 · 不是实时${local}`
  if (link.ws === 'idle' || link.ws === 'connecting') return `正在连接实时通道${local}`
  if (link.ws === 'open' && link.sync === 'syncing') return `推送已连接 · 正在核对权威状态 · 不是实时${local}`
  if (link.ws === 'open' && link.sync === 'required') return `待恢复 · ${link.error || '权威状态尚未核对'} · 不是实时${local}`
  if (link.lastAt) return `截至 ${clock(link.lastAt)} · 不是实时${local}`
  return `实时通道中断 · 正在重连${local}`
})

/* ---------- 顶栏双脉冲带（NtRegimeRibbon）数据与写操作 ---------- */

const STAGE_TEMP_ANCHOR: Record<string, number> = {
  ice: 15,
  recover: 42,
  warm: 66,
  hot: 90,
  fade: 32,
}

function clampTemp(v: number): number {
  return Math.max(0, Math.min(100, v))
}

function deriveSnapshotTemp(snap: RegimeSnapshot | null): number | null {
  if (!snap) return null
  let weighted = 0
  let weightSum = 0
  for (const [k, rawProb] of Object.entries(snap.hmmProbs ?? {})) {
    const anchor = STAGE_TEMP_ANCHOR[k.toLowerCase()]
    if (anchor === undefined || rawProb === null || !Number.isFinite(rawProb) || rawProb < 0) continue
    weighted += rawProb * anchor
    weightSum += rawProb
  }
  if (weightSum > 0) return clampTemp(weighted / weightSum)
  if (snap.limitUpCnt != null && snap.brokenRate != null) {
    const premiumBoost = snap.prevLimitPremium != null ? snap.prevLimitPremium * 200 : 0
    return clampTemp(30 + Math.min(snap.limitUpCnt, 120) * 0.55 - snap.brokenRate * 40 + premiumBoost)
  }
  if (snap.suggestedMaxPos != null && Number.isFinite(snap.suggestedMaxPos)) {
    return clampTemp(snap.suggestedMaxPos * 100)
  }
  return null
}

function deriveMarketTemp(): number | null {
  if (!marketStore.ready) return null
  if (marketStore.up != null && marketStore.down != null && marketStore.up + marketStore.down > 0) {
    const breadth = (marketStore.up / (marketStore.up + marketStore.down)) * 100
    const brokenPenalty = marketStore.brokenRate != null ? marketStore.brokenRate * 20 : 0
    return clampTemp(breadth - brokenPenalty)
  }
  if (marketStore.positionScale != null && Number.isFinite(marketStore.positionScale)) {
    return clampTemp(marketStore.positionScale * 100)
  }
  return null
}

const regimeHistory = ref<RegimeSnapshot[]>([])
const autonomySwitching = ref(false)

async function refreshRegimeHistory() {
  try {
    const res = await getRegimeHistory({ days: 7, limit: 7 })
    if (disposed) return
    regimeHistory.value = res.items
  } catch {
    /* 离线或无历史快照时保持空，严守「没取到 ≠ 0」不伪造 Δ5 */
  }
}

const ribbonStage = computed(() => regimeStore.stage || (marketStore.ready ? marketStore.phase : ''))
const ribbonEmotionTemp = computed<number | null>(() => {
  if (regimeStore.found) return deriveSnapshotTemp(regimeStore.snapshot) ?? deriveMarketTemp()
  return deriveMarketTemp()
})
const ribbonDelta5 = computed<number | null>(() => {
  const cur = ribbonEmotionTemp.value
  if (cur === null || !regimeHistory.value.length) return null
  const sorted = [...regimeHistory.value]
    .filter((item) => item.asOf)
    .sort((a, b) => a.asOf.localeCompare(b.asOf))
  if (sorted.length < 2) return null
  const currentAsOf = regimeStore.snapshot?.asOf ?? ''
  const prior = sorted.filter((item) => item.asOf !== currentAsOf)
  if (!prior.length) return null
  const baseline = prior[Math.max(0, prior.length - 5)]
  const baseTemp = deriveSnapshotTemp(baseline)
  if (baseTemp === null) return null
  return Math.round((cur - baseTemp) * 10) / 10
})
const ribbonAutonomyLevel = computed<AutonomyLevel | null>(() => {
  if (regimeStore.autonomyLevel) return regimeStore.autonomyLevel
  if (riskStore.ready && ['L0', 'L1', 'L2', 'L3'].includes(riskStore.mode)) {
    return riskStore.mode as AutonomyLevel
  }
  return null
})
const ribbonSuggestedMaxPos = computed(
  () => regimeStore.suggestedMaxPos ?? (marketStore.ready ? marketStore.positionScale : null),
)
const ribbonStyleScissors = computed(
  () => regimeStore.styleScissors ?? regimeStore.structuralScissors?.csi300VsCsi2000 ?? null,
)
const ribbonReady = computed(() => regimeStore.found || regimeStore.autonomy != null || marketStore.ready)
const ribbonOffline = computed(() => !isLive() && !regimeStore.found && !marketStore.ready)
const ribbonStale = computed(
  () => (!isLive() && (regimeStore.found || marketStore.ready)) || (marketStore.ready && marketStore.sentimentStale && !regimeStore.found),
)

const paperDays = computed(() => accountStore.paperDays ?? admissionStore.report?.consecutive_days ?? null)
const simGateMet = computed(
  () => admissionStore.liveEnabled || (paperDays.value != null && paperDays.value >= PAPER_DAYS_REQUIRED),
)

function autonomyLockReason(level: AutonomyLevel): string {
  if (level !== 'L0' && riskStore.killActive) {
    return '急停（Kill Switch）已触发，仅允许维持 L0 观察模式，请先人工复位急停。'
  }
  if ((level === 'L2' || level === 'L3') && accountStore.book === 'LIVE' && !simGateMet.value) {
    return `LIVE 实盘需连续完成 ${PAPER_DAYS_REQUIRED} 个交易日 SIM 准入后方可开启 ${level} 档位。`
  }
  return ''
}

let macroKnobTimer: ReturnType<typeof setTimeout> | null = null
let prefsSyncTimer: ReturnType<typeof setTimeout> | null = null
let disposed = false

async function onChangeAutonomy(level: AutonomyLevel) {
  if (auth.isViewer() || autonomySwitching.value || ribbonAutonomyLevel.value === level) return
  const lockReason = autonomyLockReason(level)
  if (lockReason) {
    void toast.warn(`${level} 档位已锁定`, lockReason)
    return
  }
  autonomySwitching.value = true
  try {
    // 先经确定性 Go 风控引擎核验与切档（校验 KillSwitch / live_admitted），避免风控与协同双态分裂
    await riskStore.switchMode({ mode: level, operator: auth.operatorName, reason: '顶栏双脉冲带切换协同等级' })
  } catch (err) {
    void toast.error(`风控引擎拒绝切换至 ${level}`, messageOf(err))
    autonomySwitching.value = false
    return
  }
  try {
    await regimeStore.setAutonomyLevel(level, { actor: auth.operatorName, reasonCode: 'topbar_level_switch' })
    void toast.success('协同等级已同步', `当前自主档位：${level}`)
  } catch (err) {
    void toast.warn('风控模式已切换，协同配置同步失败', messageOf(err))
  } finally {
    autonomySwitching.value = false
  }
}

function onChangeMacroPos(value: number) {
  if (auth.isViewer()) return
  if (macroKnobTimer !== null) clearTimeout(macroKnobTimer)
  macroKnobTimer = setTimeout(() => {
    macroKnobTimer = null
    if (disposed) return
    void regimeStore
      .setMacroMaxPos(value, { actor: auth.operatorName })
      .catch((err) => {
        void toast.warn('宏观总仓位更新失败', messageOf(err))
      })
  }, MACRO_KNOB_DEBOUNCE_MS)
}

function onSelectCrossAssetAlert() {
  selectMission('intel')
}

/* ---------- 工作区云同步（GET/PUT /api/workspace/prefs + localStorage 降级） ---------- */

function accountKey(): string {
  return auth.user?.name || 'local'
}

async function hydrateWorkspacePrefs() {
  const localCache = readLocalWorkspacePrefs()
  let effective = localCache
  try {
    const raw = asObj(await request('/api/workspace/prefs'))
    if (disposed) return
    if (raw.found === true) {
      effective = {
        dock_layouts: asObj(raw.dock_layouts),
        kline_drawings: asObj(raw.kline_drawings),
        table_columns: asObj(raw.table_columns),
        plot_configs: asObj(raw.plot_configs),
        updated_at: typeof raw.updated_at === 'string' ? raw.updated_at : undefined,
      }
      writeLocalWorkspacePrefs(effective)
    }
  } catch {
    // 后端未启用或离线时静默降级使用 localStorage 缓存。
  }

  if (disposed) return

  const dockLayouts = effective.dock_layouts
  if (dockLayouts.linkGroups && typeof dockLayouts.linkGroups === 'object') {
    hydratePanelLinkGroups(dockLayouts.linkGroups as Record<string, unknown>)
  }
  const cloudPresets = asObj(dockLayouts.presets)
  for (const [name, snapshot] of Object.entries(cloudPresets)) {
    if (!Object.prototype.hasOwnProperty.call(layoutStore.presets, name) && snapshot != null) {
      layoutStore.savePreset(name, snapshot)
    }
  }
  const hasLocalLayout = layoutStore.load(accountKey()) != null
  if (!hasLocalLayout && dockLayouts.current && typeof dockLayouts.current === 'object') {
    dock.value?.applyLayout(dockLayouts.current, { persist: true, record: false, notifyCloud: false })
  }

  window.dispatchEvent(new CustomEvent('nt:workspace-prefs-hydrated', { detail: effective }))
}

function buildWorkspacePrefsPayload(): WorkspacePrefsPayload {
  const localCache = readLocalWorkspacePrefs()
  const currentDock = dock.value?.captureLayout() ?? null
  return {
    dock_layouts: {
      ...localCache.dock_layouts,
      ...(currentDock ? { current: currentDock } : {}),
      presets: { ...layoutStore.presets },
      linkGroups: allPanelLinkGroups(),
    },
    kline_drawings: localCache.kline_drawings,
    table_columns: localCache.table_columns,
    plot_configs: localCache.plot_configs,
    updated_at: new Date().toISOString(),
  }
}

function scheduleWorkspacePrefsPush() {
  if (prefsSyncTimer !== null) clearTimeout(prefsSyncTimer)
  prefsSyncTimer = setTimeout(() => {
    prefsSyncTimer = null
    if (disposed) return
    const payload = buildWorkspacePrefsPayload()
    writeLocalWorkspacePrefs(payload)
    if (!auth.user || auth.isViewer()) return
    void request('/api/workspace/prefs', {
      method: 'PUT',
      json: {
        dock_layouts: payload.dock_layouts,
        kline_drawings: payload.kline_drawings,
        table_columns: payload.table_columns,
        plot_configs: payload.plot_configs,
      },
    }).catch(() => {
      // 离线/未启用云存储时已写入 localStorage，静默降级不扰操作。
    })
  }, PREFS_SYNC_DEBOUNCE_MS)
}

/* ---------- 全局原生右键菜单抑制（AGENTS.md §6 #18） ---------- */

function onGlobalContextMenu(event: MouseEvent) {
  if (event.defaultPrevented) return
  if (isEditable(event.target)) return
  const selection = typeof window !== 'undefined' ? window.getSelection()?.toString().trim() : ''
  if (selection) return
  event.preventDefault()
}

let stopWatchdog: (() => void) | undefined
let stopHotkeys: (() => void) | undefined
let stopPopoutAppearance: (() => void) | undefined

function setWorkspaceMode(next: WorkspaceMode) {
  workspaceMode.value = next
  try {
    localStorage.setItem(MODE_KEY, next)
  } catch {
    /* 忽略 */
  }
  if (next === 'dock') {
    void nextTick(() => dock.value?.relayout())
  }
}

function toggleWorkspaceMode() {
  setWorkspaceMode(workspaceMode.value === 'cockpit' ? 'dock' : 'cockpit')
}

function selectMission(tab: MissionTab) {
  missionTab.value = tab
  if (workspaceMode.value !== 'cockpit') setWorkspaceMode('cockpit')
  void nextTick(() => {
    if (cockpitScrollRef.value) cockpitScrollRef.value.scrollTop = 0
  })
  try {
    localStorage.setItem(TAB_KEY, tab)
  } catch {
    /* 忽略 */
  }
}

function openLegacyPanel(panelId: string, params?: Record<string, unknown>) {
  setWorkspaceMode('dock')
  dock.value?.openPanel(panelId, params)
}

function inspectSymbolInCommand(code: string) {
  symbolStore.setSymbol(code, 'review-hub')
  selectMission('command')
}

function openConfig() {
  configOpen.value = true
}

function openConfigCategory(category: string) {
  window.dispatchEvent(new CustomEvent('nt:open-config', { detail: { category } }))
}

function onOpenHelp(event: Event) {
  const panelId = (event as CustomEvent<{ panelId?: string }>).detail?.panelId
  help.value?.open(typeof panelId === 'string' && panelId ? panelId : undefined)
}

function onKeydown(event: KeyboardEvent) {
  if (event.key === 'Escape' && !event.defaultPrevented) {
    if (aiDrawerOpen.value) {
      aiDrawerOpen.value = false
      return
    }
    if (configOpen.value) {
      configOpen.value = false
      return
    }
  }
  if (!event.ctrlKey && !event.metaKey) return
  const key = event.key.toLowerCase()
  if (key === 'k' && event.shiftKey) {
    event.preventDefault()
    palette.value?.open('command')
  } else if (key === 'k') {
    event.preventDefault()
    palette.value?.open('panel')
  } else if (key === 'p' && event.shiftKey) {
    event.preventDefault()
    palette.value?.open('command')
  } else if (key === 'z') {
    if (isEditable(event.target)) return
    event.preventDefault()
    if (event.shiftKey) getWorkbench()?.redoLayout()
    else getWorkbench()?.undoLayout()
  }
}

function consumeDeepLink() {
  const id = route.params.id
  if (typeof id === 'string' && id) {
    const params: Record<string, unknown> = {}
    Object.entries(route.query).forEach(([key, value]) => {
      if (typeof value === 'string') params[key] = value
    })
    setWorkspaceMode('dock')
    dock.value?.openPanel(id, params)
  }
  if (route.path !== '/') void router.replace({ path: '/' })
}

onMounted(() => {
  const api = dock.value?.getApi()
  if (api) {
    const attached = new Map<string, () => void>()
    const attach = (item: { id: string; window: Window }) => {
      attached.get(item.id)?.()
      attached.set(item.id, settings.attachVisualDocument(item.window.document))
      queueMicrotask(() => document.dispatchEvent(new Event(VISUAL_DOCUMENT_EVENT)))
    }
    const detach = (item: { id: string }) => {
      attached.get(item.id)?.()
      attached.delete(item.id)
      queueMicrotask(() => document.dispatchEvent(new Event(VISUAL_DOCUMENT_EVENT)))
    }
    const added = api.onDidAddPopoutGroup(attach)
    const removed = api.onDidRemovePopoutGroup(detach)
    const closing = api.onWillClosePopoutWindow(detach)
    api.getPopouts().forEach(attach)
    stopPopoutAppearance = () => {
      added.dispose()
      removed.dispose()
      closing.dispose()
      for (const release of attached.values()) release()
      attached.clear()
    }
  }
  stopWatchdog = startWatchdog()
  regimeStore.startSync()
  admissionStore.ensureFresh()
  void refreshRegimeHistory()
  void hydrateWorkspacePrefs()
  stopHotkeys = startHotkeys({
    dock: () => dock.value?.getApi() ?? null,
    openKillSwitch: () => window.dispatchEvent(new CustomEvent('nt:kill-switch')),
    openHelp: () => help.value?.open(),
    getMode: () => workspaceMode.value,
    selectMissionIndex: (idx) => {
      const target = MISSIONS[idx]
      if (target) selectMission(target.id)
    },
    openCockpitOrder: (side) => {
      selectMission('command')
      void nextTick(() => {
        window.dispatchEvent(new CustomEvent('nt:cockpit-order', { detail: { side } }))
      })
    },
    openF10: () => {
      useF10Store().openFor(symbolStore.code || '600519.SH')
    },
  })
  window.addEventListener('keydown', onKeydown)
  window.addEventListener('contextmenu', onGlobalContextMenu)
  window.addEventListener('nt:open-config', openConfig)
  window.addEventListener('nt:open-help', onOpenHelp)
  window.addEventListener('nt:workspace-prefs-dirty', scheduleWorkspacePrefsPush)
  consumeDeepLink()
})

onBeforeUnmount(() => {
  disposed = true
  if (macroKnobTimer !== null) clearTimeout(macroKnobTimer)
  if (prefsSyncTimer !== null) clearTimeout(prefsSyncTimer)
  macroKnobTimer = null
  prefsSyncTimer = null
  regimeStore.stopSync()
  stopWatchdog?.()
  stopHotkeys?.()
  stopPopoutAppearance?.()
  window.removeEventListener('keydown', onKeydown)
  window.removeEventListener('contextmenu', onGlobalContextMenu)
  window.removeEventListener('nt:open-config', openConfig)
  window.removeEventListener('nt:open-help', onOpenHelp)
  window.removeEventListener('nt:workspace-prefs-dirty', scheduleWorkspacePrefsPush)
})

watch(
  () => auth.user?.name,
  (next, prev) => {
    if (next && next !== prev) void hydrateWorkspacePrefs()
  },
)

watch(
  () => regimeStore.snapshot?.asOf,
  (next, prev) => {
    if (next && next !== prev) void refreshRegimeHistory()
  },
)

watch(() => route.fullPath, consumeDeepLink)
</script>

<template>
  <div class="shell">
    <nav class="rail" aria-label="业务航道">
      <div class="rail__brand" :class="{ live: isLive() }" :title="isLive() ? 'NovaTrader · 数据实时' : 'NovaTrader · 不是实时'">
        <svg viewBox="0 0 32 32" width="24" height="24" aria-hidden="true">
          <path class="rail__brand-o" d="M16 3.5 28.5 16 16 28.5 3.5 16Z" />
          <path class="rail__brand-i" d="M16 10.5 21.5 16 16 21.5 10.5 16Z" />
        </svg>
      </div>
      <div class="rail__nav">
        <button
          v-for="(m, index) in MISSIONS"
          :key="m.id"
          type="button"
          class="rail__item"
          :class="{ active: workspaceMode === 'cockpit' && missionTab === m.id }"
          :aria-current="workspaceMode === 'cockpit' && missionTab === m.id ? 'page' : undefined"
          :title="`${m.label}（按 ${index + 1}）`"
          @click="selectMission(m.id)"
        >
          <NtIcon :name="m.icon" :size="20" />
          <span>{{ m.short }}</span>
        </button>
      </div>
      <div class="rail__foot">
        <button
          type="button"
          class="rail__item rail__item--ai"
          :class="{ active: aiDrawerOpen }"
          :aria-pressed="aiDrawerOpen"
          title="随行智脑研判抽屉"
          @click="aiDrawerOpen = !aiDrawerOpen"
        >
          <NtIcon name="brain" :size="20" />
          <span>智脑</span>
        </button>
        <button
          type="button"
          class="rail__item"
          :class="{ active: workspaceMode === 'dock' }"
          :aria-pressed="workspaceMode === 'dock'"
          title="专家多屏：27 个面板自由布局"
          @click="toggleWorkspaceMode"
        >
          <NtIcon name="dashboard" :size="20" />
          <span>专家</span>
        </button>
        <span class="rail__sep" aria-hidden="true" />
        <button type="button" class="rail__item" title="配置：数据源、模型、风控与安全口令" @click="openConfig">
          <NtIcon name="settings" :size="20" />
          <span>配置</span>
        </button>
      </div>
    </nav>

    <div class="shell__top">
      <CommandBar
        :workspace-mode="workspaceMode"
        :title="where.title"
        :title-en="where.en"
        @palette="palette?.open('panel')"
        @config="openConfig"
        @focus-command="selectMission('command')"
        @toggle-mode="toggleWorkspaceMode"
      >
        <template #notices>
          <button
            v-if="banner"
            type="button"
            class="notice"
            role="status"
            :title="`${banner}。点击重连实时通道`"
            @click="restartLink()"
          >
            <NtIcon name="warning" :size="14" />
            <span class="notice__text">{{ banner }}</span>
          </button>
          <button
            v-if="auth.mustChangePassword && !auth.isViewer()"
            type="button"
            class="notice"
            title="当前账号仍在使用默认口令，建议立即修改以确保账户与交易安全。点击前往修改口令"
            @click="openConfigCategory('access')"
          >
            <NtIcon name="shield" :size="14" />
            <span class="notice__text">默认口令</span>
          </button>
        </template>
      </CommandBar>

      <!-- 单行双脉冲顶栏带：内盘 5 态 + 外围 GRAI + 跨资产背离 + L0–L3 + 宏观仓位旋钮（32px 紧凑单行） -->
      <div class="shell__ribbon">
        <NtRegimeRibbon
          class="shell__ribbon-inner"
          :stage="ribbonStage"
          :overlay-state="regimeStore.overlayState"
          :emotion-temp="ribbonEmotionTemp"
          :delta5="ribbonDelta5"
          :style-scissors="ribbonStyleScissors"
          :grai-zscore="regimeStore.graiZscore"
          :cn-offshore-zscore="regimeStore.cnOffshoreZscore"
          :cross-asset-alerts="regimeStore.crossAssetAlerts"
          :autonomy-level="ribbonAutonomyLevel"
          :macro-max-pos="regimeStore.macroMaxPos"
          :suggested-max-pos="ribbonSuggestedMaxPos"
          :offline="ribbonOffline"
          :stale="ribbonStale"
          :ready="ribbonReady"
          :as-of="regimeStore.snapshot?.asOf || marketStore.sentimentAsOf || ''"
          :saving-autonomy="regimeStore.savingAutonomy || autonomySwitching"
          :disabled="auth.isViewer()"
          @change-autonomy="onChangeAutonomy"
          @change-macro-pos="onChangeMacroPos"
          @select-alert="onSelectCrossAssetAlert"
        />
      </div>
    </div>

    <!-- 五航道驾驶舱（唯一主体验） -->
    <main v-if="workspaceMode === 'cockpit'" class="shell__main cockpit-stage" :class="{ receded: aiDrawerOpen }">
      <div ref="cockpitScrollRef" class="cockpit-scroll">
        <div class="cockpit-inner">
          <CommandDeckView
            v-if="missionTab === 'command'"
            @navigate="selectMission"
            @open-panel="openLegacyPanel"
            @open-ai="aiDrawerOpen = true"
          />
          <IntelHubView v-else-if="missionTab === 'intel'" />
          <AutopilotHubView v-else-if="missionTab === 'autopilot'" @open-panel="openLegacyPanel" />
          <PipelineHubView v-else-if="missionTab === 'pipeline'" @open-panel="openLegacyPanel" />
          <ReviewHubView v-else @inspect-symbol="inspectSymbolInCommand" @open-panel="openLegacyPanel" />
        </div>
      </div>
    </main>

    <!-- 自由多屏 Dockview 工作台（常驻挂载保 getWorkbench() 可用，按需切显；任何面板被唤醒自动切入 dock） -->
    <DockHost v-show="workspaceMode === 'dock'" ref="dock" class="shell__main" @panel-activated="setWorkspaceMode('dock')" />

    <StatusBar class="shell__status" />

    <AiCopilotDrawer :open="aiDrawerOpen" @close="aiDrawerOpen = false" />
    <ConfirmSheet />
    <CommandPalette ref="palette" />
    <FunctionIndexOverlay ref="help" />
    <div v-if="configOpen" class="config-mask" @mousedown.self="configOpen = false">
      <ConfigCenter overlay @close="configOpen = false" />
    </div>
    <AlertCenter />
    <F10Drawer />
    <NtToast />
  </div>
</template>

<style scoped>
/* 外壳网格：左导航贯穿顶栏到主区，状态栏通栏。浮层都是 fixed，不占网格。 */
.shell {
  height: 100vh;
  height: 100dvh;
  display: grid;
  grid-template-columns: var(--nt-rail-w, 64px) minmax(0, 1fr);
  grid-template-rows: auto minmax(0, 1fr) var(--nt-footer-h, 26px);
  background: var(--nt-space-bg);
  overflow: hidden;
}

.shell__top {
  grid-column: 2;
  grid-row: 1;
  position: relative;
  z-index: 45;
  min-width: 0;
  display: flex;
  flex-direction: column;
}

/* 32px 紧凑双脉冲带：无缝承接顶栏，单行不折行，曜石实底层次。 */
.shell__ribbon {
  height: 32px;
  min-height: 32px;
  max-height: 32px;
  padding: 0 12px 0 8px;
  display: flex;
  align-items: center;
  flex-wrap: nowrap;
  background: var(--nt-bg-1);
  border-bottom: 1px solid var(--nt-border-1);
  min-width: 0;
}

.shell__ribbon-inner {
  width: 100%;
  min-width: 0;
  border: none;
  border-radius: 0;
  background: transparent;
  padding: 0;
}

.shell__main {
  grid-column: 2;
  grid-row: 2;
  min-width: 0;
  min-height: 0;
}

.shell__status {
  grid-column: 1 / -1;
  grid-row: 3;
  height: var(--nt-footer-h, 26px);
  max-height: var(--nt-footer-h, 26px);
  overflow: hidden;
}

/* 随行智脑抽屉停靠在顶栏双脉冲带之下、底栏之上，绝不遮挡 KillSwitchBar 与协同控制 */
.shell :deep(.ai-drawer) {
  top: calc(var(--nt-topbar-h, 44px) + 32px);
  bottom: var(--nt-footer-h, 26px);
  z-index: 35;
  border-top: 1px solid var(--nt-border-1);
}

/* 外壳级提醒：顶栏里的紧凑告警按钮，完整说明在悬浮提示里（AGENTS §6 第 19、20 条） */
.notice {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  flex: 0 1 auto;
  min-width: 0;
  max-width: 180px;
  height: 24px;
  min-height: 24px;
  padding: 0 8px;
  border: 1px solid color-mix(in srgb, var(--nt-warn) 44%, transparent);
  border-radius: var(--nt-radius-s);
  background: var(--nt-warn-soft, transparent);
  color: var(--nt-warn);
  font: inherit;
  font-size: var(--nt-fs-caption);
  font-weight: 500;
  white-space: nowrap;
  cursor: pointer;
  transition: background var(--nt-transition);
}

.notice:hover {
  background: color-mix(in srgb, var(--nt-warn) 20%, transparent);
}

.notice:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.notice__text {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
}

/* 导航比舞台暗一档：显式曜石底面与发丝右边界，消除与顶栏的层级反转。 */
.rail {
  grid-column: 1;
  grid-row: 1 / 3;
  display: flex;
  flex-direction: column;
  align-items: center;
  min-height: 0;
  padding-bottom: 8px;
  background: var(--nt-bg-0);
  border-right: 1px solid var(--nt-border-1);
  overflow: hidden auto;
}

.rail__brand {
  flex: none;
  height: var(--nt-topbar-h, 44px);
  display: grid;
  place-items: center;
}

.rail__brand-o {
  fill: none;
  stroke: var(--nt-text-3);
  stroke-width: 1.5;
  stroke-linejoin: round;
}

.rail__brand-i {
  fill: var(--nt-text-3);
}

.rail__brand.live .rail__brand-i {
  fill: var(--nt-accent);
}

.rail__nav,
.rail__foot {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 4px;
}

.rail__nav {
  flex: 1;
  padding-top: 8px;
}

.rail__sep {
  width: 24px;
  height: 1px;
  margin: 4px 0;
  background: var(--nt-border-1);
}

.rail__item {
  position: relative;
  flex: none;
  width: 52px;
  height: 52px;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 4px;
  padding: 0;
  border: 0;
  border-radius: var(--nt-radius-m);
  background: transparent;
  color: var(--nt-text-3);
  font: inherit;
  font-size: var(--nt-fs-micro);
  line-height: 12px;
  font-weight: 500;
  cursor: pointer;
  transition:
    color var(--nt-transition),
    background var(--nt-transition);
}

.rail__item:hover {
  color: var(--nt-text-1);
  background: var(--nt-bg-1);
}

.rail__item:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: -2px;
}

.rail__item.active {
  color: var(--nt-text-0);
  background: var(--nt-bg-2);
}

.rail__item.active::before {
  content: '';
  position: absolute;
  left: -6px;
  top: 16px;
  width: 2px;
  height: 20px;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-accent);
}

.rail__item--ai:hover,
.rail__item--ai.active {
  color: var(--nt-ai);
}

.rail__item--ai.active {
  background: var(--nt-ai-soft);
}

.rail__item--ai.active::before {
  background: var(--nt-ai);
}

.cockpit-stage {
  display: flex;
  flex-direction: column;
}

.cockpit-scroll {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  container-type: inline-size;
  padding: 8px 12px 8px 4px;
}

/* 内容区不设像素上限，随窗口铺满（AGENTS §6 第 10 条） */
.cockpit-inner {
  width: 100%;
  min-width: 0;
}

/* 窄屏：导航落到底部成标签栏，触控目标 ≥ 44px。 */
@media (max-width: 879px) {
  .shell {
    grid-template-columns: minmax(0, 1fr);
    grid-template-rows: auto minmax(0, 1fr) auto var(--nt-footer-h, 26px);
  }

  .shell :deep(.ai-drawer) {
    top: 0;
    bottom: 0;
    z-index: 80;
    border-top: 0;
  }

  .shell__top,
  .shell__main {
    grid-column: 1;
  }

  .shell__ribbon {
    padding: 0 8px;
    overflow-x: auto;
    scrollbar-width: none;
  }

  .shell__ribbon::-webkit-scrollbar {
    display: none;
  }

  .rail {
    grid-column: 1;
    grid-row: 3;
    flex-direction: row;
    padding: 0 8px;
    border-right: 0;
    border-top: 1px solid var(--nt-border-1);
    overflow: auto hidden;
  }

  .rail__brand,
  .rail__sep {
    display: none;
  }

  .rail__nav,
  .rail__foot {
    flex-direction: row;
    padding: 0;
  }

  .rail__nav {
    flex: 1;
    justify-content: space-around;
  }

  .rail__item.active::before {
    left: 16px;
    top: 0;
    width: 20px;
    height: 2px;
  }

  .shell__status {
    grid-row: 4;
  }

  .notice__text {
    max-width: 96px;
  }

  .cockpit-scroll {
    padding: 8px;
  }
}

.config-mask {
  position: fixed;
  inset: 0;
  z-index: 70;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 24px;
  background: var(--nt-scrim);
}
</style>
