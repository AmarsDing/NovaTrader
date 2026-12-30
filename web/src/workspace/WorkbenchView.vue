<script setup lang="ts">
/**
 * 工作台（`/` 默认路由）：
 * - 双模式无缝切换（持久化 localStorage）+ 统一模式感知 `navigateIntent()` 路由器：
 *   驾驶舱内的点击标的、F10、风控、情报、AI、告警深链与命令面板直达全部留在驾驶舱航道/抽屉内，
 *   绝不把操作员意外踢去专家多屏 Dock；
 * - 分档自适应 AI 抽屉几何：≥1680px 净推回三栏网格；1280–1679px 同位停靠并借助容器查询平滑重排
 *   （零 scale(0.97)、零 brightness(0.85) 模糊、零横向溢出、绝不覆盖 DeckExecutionDock）；
 * - LIVE 实盘环境氛围护栏：顶部 2px 语义细线（--nt-warn 授权态 / --nt-danger 未授权或急停态，
 *   绝不与 --nt-up 红涨撞色）+ 左轨 LIVE 标识；
 * - 注册 ui/ & display/ 纯接口桥接器（registerShellBridge），ConfigCenter & FunctionIndexOverlay 接入 useOverlay() LIFO 栈；
 * - 账号切换时调用 resetHistory() 清空布局撤销栈；Dockview popout 窗口同步挂接右键抑制与桌面热键护栏。
 */
import { computed, defineAsyncComponent, nextTick, onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { request } from '@/api/http'
import type { AutonomyLevel } from '@/api/hitl'
import { getIndexSnapshot } from '@/api/indexSnapshot'
import { timeline } from '@/api/intel'
import { getRegimeHistory, type RegimeSnapshot } from '@/api/regime'
import { getSignalEvents } from '@/api/strategy'
import ConfirmSheet from '@/widgets/ConfirmSheet.vue'
import { useAccountStore } from '@/stores/account'
import { useAdmissionStore } from '@/stores/admission'
import { useAlertsStore } from '@/stores/alerts'
import { useAuthStore } from '@/stores/auth'
import { useClockStore } from '@/stores/clock'
import { parseViewLevel, useLayoutStore, type ViewLevel } from '@/stores/layout'
import { useMarketStore } from '@/stores/market'
import { useRegimeStore } from '@/stores/regime'
import { useRiskStore } from '@/stores/risk'
import { useSecurityStore } from '@/stores/security'
import { useSettingsStore } from '@/stores/settings'
import { useAiRequestStore } from '@/stores/ai-request'
import { useSymbolStore } from '@/stores/symbol'
import { useF10Store } from '@/stores/f10'
import { PAPER_DAYS_REQUIRED } from '@/view/decision-desk'
import { VISUAL_DOCUMENT_EVENT } from '@/theme/visual-quality'
import { clock, messageOf } from '@/utils/format'
import { can, isPublicResearch, product } from '@/utils/product'
import { withOfflineSettlement } from '@/utils/offline-guard'
import { registerShellBridge } from '@/ui/shell-bridge'
import NtModal from '@/ui/NtModal.vue'
import { createModalFocus } from '@/ui/modal-focus'
import { useOverlay } from '@/ui/useOverlay'
import { useToast } from '@/ui/useToast'
import { isLive, link, restartLink } from '@/ws/hub'
import NtRegimeRibbon from '@/display/NtRegimeRibbon.vue'
import CommandBar, { type ShellNotice } from './CommandBar.vue'
import CommandPalette from './CommandPalette.vue'
import FunctionIndexOverlay from './FunctionIndexOverlay.vue'
import StatusBar from './StatusBar.vue'
import DockHost from './DockHost.vue'
import AlertCenter from './AlertCenter.vue'
import NtToast from '@/ui/NtToast.vue'
import NtIcon from '@/ui/NtIcon.vue'
import type { IconName } from '@/ui/icons'
import { startWatchdog } from './connection-watchdog'
import { getWorkbench } from './inject'
import { resetHistory } from './layout-history'
import { allPanelLinkGroups, basePanelId, getPanel, hydratePanelLinkGroups, listPanels } from './panel-registry'
import {
  attachDesktopWindowGuardrails,
  startHotkeys,
  type MissionTabId,
  type WorkspaceIntent,
} from './shortcuts'

const SimpleView = defineAsyncComponent(() => import('./simple/SimpleView.vue'))
const F10Drawer = defineAsyncComponent(() => import('./F10Drawer.vue'))
const ConfigCenter = defineAsyncComponent(() => import('@/view/ConfigCenter.vue'))
const CommandDeckView = defineAsyncComponent(() => import('./cockpit/CommandDeckView.vue'))
const IntelHubView = defineAsyncComponent(() => import('./cockpit/IntelHubView.vue'))
const AutopilotHubView = defineAsyncComponent(() => import('./cockpit/AutopilotHubView.vue'))
const PipelineHubView = defineAsyncComponent(() => import('./cockpit/PipelineHubView.vue'))
const ReviewHubView = defineAsyncComponent(() => import('./cockpit/ReviewHubView.vue'))
const AiCopilotDrawer = defineAsyncComponent(() => import('./cockpit/AiCopilotDrawer.vue'))

type WorkspaceMode = 'cockpit' | 'dock'
type MissionTab = MissionTabId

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

/** 驾驶舱模式下面板 ID → 归属航道映射（防止 Cockpit 交互意外踢出到 Dock）。 */
const PANEL_TO_MISSION: Record<string, MissionTab> = {
  overview: 'command',
  signals: 'command',
  market: 'command',
  'quote-sidebar': 'command',
  trade: 'command',
  'trade-bar': 'command',
  intel: 'intel',
  'limit-ladder': 'intel',
  'intraday-alerts': 'intel',
  'morning-briefing': 'intel',
  'market-board': 'intel',
  watchlist: 'intel',
  screener: 'intel',
  'notify-center': 'intel',
  'risk-chain': 'autopilot',
  'risk-report': 'autopilot',
  'alert-rules': 'autopilot',
  'pool-manager': 'autopilot',
  evolution: 'autopilot',
  ops: 'pipeline',
  'datasource-health': 'pipeline',
  'datasource-center': 'pipeline',
  'brain-monitor': 'pipeline',
  'audit-trail': 'pipeline',
  backtest: 'review',
  'emotion-review': 'review',
  'kb-search': 'review',
}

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
const alertsStore = useAlertsStore()
const auth = useAuthStore()
const clockStore = useClockStore()
const f10Store = useF10Store()
const layoutStore = useLayoutStore()
const marketStore = useMarketStore()
const regimeStore = useRegimeStore()
const riskStore = useRiskStore()
const securityStore = useSecurityStore()
const settings = useSettingsStore()
const symbolStore = useSymbolStore()
const toast = useToast()

const dock = ref<InstanceType<typeof DockHost> | null>(null)
const cockpitScrollRef = ref<HTMLElement | null>(null)
const palette = ref<InstanceType<typeof CommandPalette> | null>(null)
const help = ref<InstanceType<typeof FunctionIndexOverlay> | null>(null)
const configOverlay = useOverlay(() => closeConfig(), { blocking: true })
const configRoot = ref<HTMLElement | null>(null)
const configFocus = createModalFocus()
const configCategory = ref<string>()
const configEditor = ref<{ requestClose?: () => void } | null>(null)
const panelCount = computed(() => listPanels().length)
const detailPanel = shallowRef<ReturnType<typeof getPanel>>()
const detailComponent = computed(() => {
  const def = detailPanel.value
  return def && defineAsyncComponent(def.loader)
})
const configOpen = configOverlay.visible
// 公开研究模式只有多屏行情工作台：驾驶舱五航道都围绕信号、研判与交易。
const workspaceMode = ref<WorkspaceMode>(isPublicResearch.value ? 'dock' : readMode())
const missionTab = ref<MissionTab>(readTab())
/** 简洁视图下是否停在「今日」首页；点别的航道后变 false，专业视图里不起作用。 */
const simpleHome = ref(true)
const aiDrawerOpen = ref(false)
let configPreviousFocus: HTMLElement | null = null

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

/* ---------- 简洁视图：少露面，不减能力。隐藏的航道仍可由告警、命令面板、F1 到达；急停与状态栏始终在。 ---------- */

const isSimple = computed(() => layoutStore.viewLevel === 'simple')
const onSimpleHome = computed(() => isSimple.value && workspaceMode.value === 'cockpit' && simpleHome.value)
const SIMPLE_MISSIONS: readonly MissionTab[] = ['command', 'intel', 'review']
const SIMPLE_SHORT: Partial<Record<MissionTab, string>> = { command: '交易' }

/** 导航栏条目：数字键 1..5 与这里的顺序一致，两种视图都是「看到第几个就按几」。 */
const railItems = computed<{ id: MissionTab | 'today'; label: string; short: string; icon: IconName }[]>(() => {
  if (isPublicResearch.value) return []
  if (!isSimple.value) return MISSIONS
  return [
    { id: 'today', label: '今日', short: '今日', icon: 'clock' },
    ...MISSIONS.filter((m) => SIMPLE_MISSIONS.includes(m.id)).map((m) => ({ ...m, short: SIMPLE_SHORT[m.id] ?? m.short })),
  ]
})

function railActive(id: MissionTab | 'today'): boolean {
  if (workspaceMode.value !== 'cockpit') return false
  return onSimpleHome.value ? id === 'today' : id === missionTab.value
}

function selectRail(id: MissionTab | 'today') {
  if (id === 'today') goSimpleHome()
  else selectMission(id)
}

function goSimpleHome() {
  simpleHome.value = true
  if (workspaceMode.value !== 'cockpit') setWorkspaceMode('cockpit')
}

function setViewLevel(next: ViewLevel) {
  layoutStore.setViewLevel(next)
  if (next === 'simple') goSimpleHome()
  else if (workspaceMode.value !== 'cockpit') setWorkspaceMode('cockpit')
  window.dispatchEvent(new CustomEvent('nt:workspace-prefs-dirty'))
}

function toggleViewLevel() {
  setViewLevel(isSimple.value ? 'pro' : 'simple')
}

/** 顶栏的「我在哪」：驾驶舱显示当前航道，专家多屏显示固定标题。 */
const where = computed(() => {
  if (workspaceMode.value === 'dock') return { title: '专家多屏', en: 'Expert Dock' }
  if (onSimpleHome.value) return { title: '今日', en: '' }
  const mission = MISSIONS.find((m) => m.id === missionTab.value) ?? MISSIONS[0]!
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

/** 收敛全部外壳级提醒为单一数组交给 CommandBar 紧凑计数芯片 + 弹框（Checklist §0 #2）。 */
const shellNotices = computed<ShellNotice[]>(() => {
  const list: ShellNotice[] = []
  if (banner.value) {
    list.push({
      id: 'link-banner',
      tone: link.health === 'down' ? 'danger' : 'warn',
      title: '实时链路未就绪',
      detail: banner.value,
      actionLabel: '立即重连',
      onAction: () => restartLink(),
    })
  }
  if (auth.mustChangePassword && !auth.isViewer()) {
    list.push({
      id: 'default-password',
      tone: 'warn',
      title: '默认口令提醒',
      detail: '当前账号仍在使用默认口令，建议立即修改以确保账户与交易安全。',
      actionLabel: '修改口令',
      onAction: () => openConfigCategory('access'),
    })
  }
  return list
})

const isLiveBook = computed(() => accountStore.book === 'LIVE')
const isLiveDanger = computed(
  () => isLiveBook.value && (riskStore.killActive || !admissionStore.liveEnabled || !admissionStore.brokerConnected),
)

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
  const baseTemp = deriveSnapshotTemp(baseline ?? null)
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

const killLocked = computed(() => riskStore.killActive)
const l2Locked = computed(() => Boolean(autonomyLockReason('L2')))
const l3Locked = computed(() => Boolean(autonomyLockReason('L3')))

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
  const owner = accountKey()
  const localCache = readLocalWorkspacePrefs()
  let effective = localCache
  try {
    const raw = asObj(await request('/api/workspace/prefs'))
    if (disposed || owner !== accountKey()) return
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

  if (disposed || owner !== accountKey()) return

  const dockLayouts = effective.dock_layouts
  if (dockLayouts.linkGroups && typeof dockLayouts.linkGroups === 'object') {
    hydratePanelLinkGroups(dockLayouts.linkGroups as Record<string, unknown>)
  }
  // 视图档位跟账号走：这台机器没选过才用云端的，选过就听本机的
  const cloudLevel = parseViewLevel(dockLayouts.viewLevel)
  if (cloudLevel && !layoutStore.hasSavedViewLevel()) layoutStore.setViewLevel(cloudLevel)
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
      viewLevel: layoutStore.viewLevel,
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

/* ---------- 统一模式感知路由器（navigateIntent）与模式切换 ---------- */

let stopWatchdog: (() => void) | undefined
let stopHotkeys: (() => void) | undefined
let stopPopoutAppearance: (() => void) | undefined

function setWorkspaceMode(next: WorkspaceMode) {
  detailPanel.value = undefined
  if (isPublicResearch.value) next = 'dock'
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
  detailPanel.value = undefined
  missionTab.value = tab
  simpleHome.value = false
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

function focusConfig() {
  if (!configOpen.value) return
  const root = configRoot.value
  configFocus.activate(root, closeConfig, {
    esc: false,
    isTop: configOverlay.isTopModal,
    initial: root?.querySelector<HTMLElement>('.cfg__head > button') ?? root,
  })
}

// 组件异步加载时先让遮罩接管 Tab，挂载后再将焦点移到关闭按钮。
watch(configEditor, (editor) => {
  if (editor && document.activeElement === configRoot.value) focusConfig()
}, { flush: 'post' })

function openConfig(event?: Event) {
  const category = (event as CustomEvent<{ category?: unknown }> | undefined)?.detail?.category
  configCategory.value = typeof category === 'string' ? category : undefined
  if (!configOverlay.visible.value) {
    configPreviousFocus = document.activeElement instanceof HTMLElement ? document.activeElement : null
    configOverlay.open()
    void nextTick(focusConfig)
  }
}

function closeConfig() {
  if (configEditor.value?.requestClose) configEditor.value.requestClose()
  else finishConfigClose()
}

function finishConfigClose() {
  configFocus.deactivate(false)
  configOverlay.close()
  if (configPreviousFocus && typeof configPreviousFocus.focus === 'function') {
    configPreviousFocus.focus()
  }
  configPreviousFocus = null
}

function openConfigCategory(category?: string) {
  window.dispatchEvent(new CustomEvent('nt:open-config', { detail: { category } }))
}

function openF10For(code?: string, tab?: 'quote' | 'chips' | 'overview' | 'announce' | 'signals' | 'mine' | 'ai') {
  const target = (code ?? symbolStore.code).trim()
  if (!target) {
    void toast.info('请先选择标的', '点击任意标的或按 Ctrl+K 搜索代码后再打开 F10 基本面')
    return
  }
  f10Store.openFor(target, tab)
}

/**
 * 统一模式感知意图路由器：
 * - Cockpit 模式下所有标的切换、F10、LHB、AI、下单预填、风险/情报/复盘钻取均留在驾驶舱航道或抽屉内；
 * - Dock 模式下路由至对应 Dockview 面板；仅当 `forceDock: true` 时显式切入多屏。
 */
function navigateIntent(intent: WorkspaceIntent) {
  switch (intent.kind) {
    case 'mission':
      selectMission(intent.tab)
      return

    case 'symbol': {
      symbolStore.setSymbol(intent.code, intent.source ?? 'workbench', intent.name)
      if (workspaceMode.value === 'cockpit') {
        selectMission('command')
      } else {
        dock.value?.openPanel('market', { symbol: intent.code })
      }
      return
    }

    case 'order': {
      if (intent.symbol) symbolStore.setSymbol(intent.symbol, 'order-intent')
      if (workspaceMode.value === 'cockpit') {
        selectMission('command')
        void nextTick(() => {
          window.dispatchEvent(
            new CustomEvent('nt:cockpit-order', {
              detail: {
                side: intent.side,
                symbol: intent.symbol,
                qty: intent.qty ?? undefined,
                autoExecute: false,
              },
            }),
          )
          if (intent.symbol) {
            window.dispatchEvent(
              new CustomEvent('nt:prefill-order-trial', {
                detail: {
                  side: intent.side,
                  symbol: intent.symbol,
                  qty: intent.qty ?? undefined,
                  autoExecute: false,
                },
              }),
            )
          }
        })
      } else {
        dock.value?.openPanel('trade', {
          side: intent.side,
          ...(intent.symbol ? { symbol: intent.symbol } : {}),
          ...(intent.qty ? { qty: intent.qty } : {}),
        })
      }
      return
    }

    case 'f10':
      openF10For(intent.code, intent.tab)
      return

    case 'lhb':
      symbolStore.setSymbol(intent.code, 'lhb-intent')
      if (workspaceMode.value === 'cockpit') {
        selectMission('intel')
      } else {
        dock.value?.openPanel('intel', { symbol: intent.code })
      }
      return

    case 'ai':
      if (intent.code) symbolStore.setSymbol(intent.code, 'ai-intent')
      aiDrawerOpen.value = true
      return

    case 'config':
      openConfigCategory(intent.category)
      return

    case 'notify':
      openDetail('notify-center')
      return

    case 'panel': {
      const baseId = basePanelId(intent.panelId)
      if (baseId === 'settings') {
        openConfig()
        return
      }
      if (workspaceMode.value === 'cockpit' && !intent.forceDock) {
        if (typeof intent.params?.symbol === 'string' && intent.params.symbol) {
          symbolStore.setSymbol(intent.params.symbol, 'panel-intent')
        }
        const side = intent.params?.side
        if (side === 'buy' || side === 'sell') {
          navigateIntent({
            kind: 'order',
            side,
            symbol: typeof intent.params?.symbol === 'string' ? intent.params.symbol : undefined,
            autoExecute: false,
          })
          return
        }
        // 带代码的交易和行情意图保留驾驶舱联动。独立功能打开同名面板，
        // 避免同一航道内的“日报 / 回测 / 配置”只滚回页面顶部。
        const lane = PANEL_TO_MISSION[baseId]
        if (lane === 'command' || (baseId === 'intel' && intent.params?.symbol)) {
          selectMission(lane ?? 'intel')
        } else {
          openDetail(baseId, intent.params)
        }
        return
      }
      setWorkspaceMode('dock')
      dock.value?.openPanel(intent.panelId, intent.params)
      return
    }
  }
}

function openDetail(panelId: string, params?: Record<string, unknown>) {
  const def = getPanel(panelId)
  if (!def) {
    void toast.info('此面板当前不可用')
    return
  }
  if (def.id === 'settings') {
    openConfig()
    return
  }
  if (workspaceMode.value === 'dock') {
    dock.value?.openPanel(panelId, params)
    return
  }
  if (typeof params?.symbol === 'string' && params.symbol) {
    symbolStore.setSymbol(params.symbol, 'panel-detail')
  }
  detailPanel.value = def
}

function openLegacyPanel(panelId: string, params?: Record<string, unknown>) {
  if (panelId === 'signals' || params?.side || panelId === 'trade-bar') {
    navigateIntent({ kind: 'panel', panelId, params })
    return
  }
  openDetail(panelId, params)
}

function inspectSymbolInCommand(code: string, source = 'review-hub') {
  navigateIntent({ kind: 'symbol', code, source })
}

function onStatusBarNavigate(target: 'trade' | 'notify' | 'risk' | 'pipeline') {
  if (target === 'trade') {
    navigateIntent({ kind: 'panel', panelId: 'trade-bar' })
    toast.info('已定位下单执行', '仅查看执行面板，交易授权未变更。')
  } else if (target === 'risk') navigateIntent({ kind: 'panel', panelId: 'risk-chain' })
  else if (target === 'pipeline') navigateIntent({ kind: 'panel', panelId: 'ops' })
  else navigateIntent({ kind: 'notify' })
}

function onAlertDetail(payload: { kind: string; panelId: string }) {
  navigateIntent({ kind: 'panel', panelId: payload.panelId })
}

function onOpenHelp(event: Event) {
  const panelId = (event as CustomEvent<{ panelId?: string }>).detail?.panelId
  help.value?.open(typeof panelId === 'string' && panelId ? panelId : undefined)
}

function registerWorkbenchShellBridge() {
  registerShellBridge({
    getNowMs: () => clockStore.now,
    getToasts: () => alertsStore.toasts,
    pushToast: (kind, title, body, meta) => alertsStore.pushToast(kind, title, body, meta),
    dismissToast: (id) => alertsStore.dismissToast(id),
    resolveSymbol: (code) => {
      const res = securityStore.resolve(code)
      const basic = securityStore.get(code)
      return {
        code: res.code,
        name: res.name,
        hasName: res.hasName,
        board: basic?.market,
        industry: basic?.industry,
        peTtm: basic?.peTtm,
        pb: basic?.pb,
        circMv: basic?.circMv,
        totalMv: basic?.totalMv,
        isSt: basic?.st,
      }
    },
    ensureSymbols: (codes) => securityStore.ensure(codes),
    openSymbol: (code, opts) => {
      if (opts?.f10) {
        navigateIntent({ kind: 'f10', code })
        return
      }
      // 模式感知：驾驶舱内停留在作战中枢更新当前标的，绝不调 openPanel('quote-sidebar') 踢出到 Dock！
      if (workspaceMode.value === 'cockpit') {
        symbolStore.setSymbol(code, opts?.source ?? 'SymbolName')
        if ((missionTab.value !== 'command' || onSimpleHome.value) && opts?.source !== 'inline-stay') {
          selectMission('command')
        }
        return
      }
      symbolStore.setSymbol(code, opts?.source ?? 'SymbolName')
      dock.value?.openPanel(opts?.panelId || 'quote-sidebar', { symbol: code })
    },
    openPanel: (panelId, params) => navigateIntent({ kind: 'panel', panelId, params }),
    fetchSymbolHoverContext: async (code) => {
      const settled = await withOfflineSettlement(() => timeline(code))
      if (!settled.ok) return null
      return {
        announcements: settled.data.items
          .filter((it) => it.kind === 'announcement')
          .slice(0, 2)
          .map((it) => ({
            title: it.title,
            time: it.time,
            kind: it.kind,
            id: it.id,
            source: it.source,
            url: it.url,
          })),
      }
    },
    fetchIndexSnapshot: () => getIndexSnapshot(),
    fetchSignalEvents: (signalId) => getSignalEvents(signalId),
  })
}

function consumeDeepLink() {
  const id = route.params.id
  if (typeof id === 'string' && id) {
    const params: Record<string, unknown> = {}
    Object.entries(route.query).forEach(([key, value]) => {
      if (typeof value === 'string') params[key] = value
    })
    navigateIntent({ kind: 'panel', panelId: id, params, forceDock: true })
  }
  if (route.path !== '/') void router.replace({ path: '/' })
}

onMounted(() => {
  registerWorkbenchShellBridge()
  const api = dock.value?.getApi()
  if (api) {
    const attached = new Map<string, () => void>()
    const attach = (item: { id: string; window: Window }) => {
      attached.get(item.id)?.()
      const detachVisual = settings.attachVisualDocument(item.window.document)
      const detachGuardrails = attachDesktopWindowGuardrails(item.window)
      attached.set(item.id, () => {
        detachGuardrails()
        detachVisual()
      })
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
  const initialRoute = route.fullPath
  const prefsReady = hydrateWorkspacePrefs()
  stopHotkeys = startHotkeys({
    dock: () => dock.value?.getApi() ?? null,
    openKillSwitch: () => window.dispatchEvent(new CustomEvent('nt:kill-switch')),
    openHelp: () => help.value?.open(),
    openPalette: (source) => palette.value?.open(source),
    getMode: () => workspaceMode.value,
    selectMissionIndex: (idx) => {
      const target = railItems.value[idx]
      if (target) selectRail(target.id)
    },
    toggleViewLevel,
    openCockpitOrder: (side) => {
      navigateIntent({ kind: 'order', side, autoExecute: false })
    },
    openF10: () => {
      navigateIntent({ kind: 'f10' })
    },
    openPanel: (panelId, params) => {
      navigateIntent({ kind: 'panel', panelId, params })
    },
    undoLayout: () => Boolean(getWorkbench()?.undoLayout()),
    redoLayout: () => Boolean(getWorkbench()?.redoLayout()),
    onLayoutFeedback: (kind, applied) => {
      if (kind === 'undo') {
        void toast.info(applied ? '已撤销布局变更' : '没有可撤销的布局记录')
      } else {
        void toast.info(applied ? '已重做布局变更' : '没有可重做的布局记录')
      }
    },
  })
  window.addEventListener('nt:open-config', openConfig)
  window.addEventListener('nt:open-help', onOpenHelp)
  window.addEventListener('nt:workspace-prefs-dirty', scheduleWorkspacePrefsPush)
  // 先恢复布局，再消费直达链接，避免晚到的云端快照移除目标页签。
  if (route.params.id) {
    void prefsReady.then(() => {
      if (!disposed && route.fullPath === initialRoute) consumeDeepLink()
    })
  }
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
  window.removeEventListener('nt:open-config', openConfig)
  window.removeEventListener('nt:open-help', onOpenHelp)
  window.removeEventListener('nt:workspace-prefs-dirty', scheduleWorkspacePrefsPush)
})

watch(
  () => auth.user?.name,
  (next, prev) => {
    if (next && next !== prev) {
      resetHistory()
      void hydrateWorkspacePrefs()
    }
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
  <div
    class="shell"
    :class="{
      'shell--live': isLiveBook,
      'shell--live-danger': isLiveDanger,
      'shell--ai-open': aiDrawerOpen,
      'shell--simple-home': onSimpleHome,
    }"
  >
    <nav class="rail" aria-label="业务航道">
      <div class="rail__brand" :class="{ live: isLive() }" :title="isLive() ? 'NovaTrader · 数据实时' : 'NovaTrader · 不是实时'">
        <svg viewBox="0 0 32 32" width="24" height="24" aria-hidden="true">
          <path class="rail__brand-o" d="M16 3.5 28.5 16 16 28.5 3.5 16Z" />
          <path class="rail__brand-i" d="M16 10.5 21.5 16 16 21.5 10.5 16Z" />
        </svg>
        <span
          v-if="isLiveBook"
          class="rail__live-badge"
          :class="{ danger: isLiveDanger }"
          :title="isLiveDanger ? 'LIVE 实盘（通道未就绪或急停）' : 'LIVE 实盘模式'"
        >LIVE</span>
      </div>
      <div class="rail__nav">
        <button
          v-for="(m, index) in railItems"
          :key="m.id"
          type="button"
          class="rail__item"
          :class="{ active: railActive(m.id) }"
          :aria-current="railActive(m.id) ? 'page' : undefined"
          :title="`${m.label}（按 ${index + 1}）`"
          @click="selectRail(m.id)"
        >
          <NtIcon :name="m.icon" :size="20" />
          <span>{{ m.short }}</span>
        </button>
      </div>
      <div class="rail__foot">
        <button
          v-if="can('ai_analysis')"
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
          v-if="!isPublicResearch"
          type="button"
          class="rail__item"
          :title="isSimple ? '切到专业视图：五航道与全部面板（Shift+V）' : '切到简洁视图：只看今天该看什么、持仓、信号、风险（Shift+V）'"
          @click="toggleViewLevel"
        >
          <NtIcon :name="isSimple ? 'expand' : 'menu'" :size="20" />
          <span>{{ isSimple ? '专业' : '简洁' }}</span>
        </button>
        <button
          v-if="!isPublicResearch && (!isSimple || workspaceMode === 'dock')"
          type="button"
          class="rail__item"
          :class="{ active: workspaceMode === 'dock' }"
          :aria-pressed="workspaceMode === 'dock'"
          :title="`专家多屏：${panelCount} 个面板自由布局`"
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
        :notices="shellNotices"
        :hide-pnl="onSimpleHome || (workspaceMode === 'cockpit' && missionTab === 'command')"
        :view-level="layoutStore.viewLevel"
        @palette="palette?.open('panel')"
        @config="openConfig"
        @focus-command="selectMission('command')"
        @toggle-mode="toggleWorkspaceMode"
        @toggle-view="toggleViewLevel"
      />

      <!-- 单行双脉冲顶栏带：内盘 5 态 + 外围 GRAI + 跨资产背离 + L0–L3 + 宏观仓位旋钮（32px 紧凑单行） -->
      <p v-if="isPublicResearch" class="shell__product" role="note">{{ product.notice }}</p>
      <div v-else-if="!onSimpleHome" class="shell__ribbon">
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
          :kill-locked="killLocked"
          :l2-locked="l2Locked"
          :l3-locked="l3Locked"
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
          <SimpleView v-if="onSimpleHome" @intent="navigateIntent" @pro="setViewLevel('pro')" />
          <CommandDeckView
            v-else-if="missionTab === 'command'"
            :workspace-mode="workspaceMode"
            @navigate="selectMission"
            @open-panel="openLegacyPanel"
            @open-ai="aiDrawerOpen = true"
          />
          <IntelHubView
            v-else-if="missionTab === 'intel'"
            @inspect-symbol="(code) => inspectSymbolInCommand(code, 'intel-hub')"
            @navigate="selectMission"
          />
          <AutopilotHubView v-else-if="missionTab === 'autopilot'" @open-panel="openLegacyPanel" />
          <PipelineHubView v-else-if="missionTab === 'pipeline'" @open-panel="openLegacyPanel" />
          <ReviewHubView v-else @inspect-symbol="inspectSymbolInCommand" @open-panel="openLegacyPanel" />
        </div>
      </div>
    </main>

    <!-- 自由多屏 Dockview 工作台（常驻挂载保 getWorkbench() 可用，按需切显；任何面板被唤醒自动切入 dock） -->
    <DockHost v-show="workspaceMode === 'dock'" ref="dock" class="shell__main" @panel-activated="setWorkspaceMode('dock')" />

    <StatusBar
      class="shell__status"
      :workspace-mode="workspaceMode"
      @navigate="onStatusBarNavigate"
    />

    <AiCopilotDrawer v-if="can('ai_analysis')" :open="aiDrawerOpen" :workspace-mode="workspaceMode" @close="aiDrawerOpen = false" />
    <ConfirmSheet />
    <CommandPalette
      ref="palette"
      :workspace-mode="workspaceMode"
      :mission-tab="missionTab"
      @intent="navigateIntent"
    />
    <FunctionIndexOverlay
      ref="help"
      :workspace-mode="workspaceMode"
      :mission-tab="missionTab"
      @select-panel="openDetail"
      @select-lane="selectMission"
    />
    <NtModal
      :open="!!detailPanel"
      :title="detailPanel?.title"
      width="94vw"
      @update:open="detailPanel = undefined"
    >
      <div v-if="detailComponent" class="detail-panel nt-panel-host">
        <component :is="detailComponent" />
      </div>
    </NtModal>
    <div
      v-if="configOpen"
      ref="configRoot"
      tabindex="-1"
      class="config-mask"
      role="dialog"
      aria-modal="true"
      aria-label="配置中心"
      :style="{ zIndex: configOverlay.zIndex.value }"
      @mousedown.self="closeConfig()"
    >
      <ConfigCenter ref="configEditor" overlay :initial-category="configCategory" @close="finishConfigClose" />
    </div>
    <AlertCenter :workspace-mode="workspaceMode" @navigate-detail="onAlertDetail" />
    <F10Drawer />
    <NtToast />
  </div>
</template>

<style scoped>
.shell__product {
  margin: 0;
  padding: var(--nt-sp-1) var(--nt-sp-3);
  color: var(--nt-text-2);
  font-size: var(--nt-fs-micro);
}

/* 外壳网格：左导航贯穿顶栏到主区，状态栏通栏。浮层都是 fixed，不占网格。 */
.shell {
  --nt-ai-drawer-w: clamp(380px, 28vw, 440px);
  height: 100vh;
  height: 100dvh;
  display: grid;
  grid-template-columns: var(--nt-rail-w, 64px) minmax(0, 1fr);
  grid-template-rows: auto minmax(0, 1fr) var(--nt-footer-h, 26px);
  background: var(--nt-space-bg);
  overflow: hidden;
  box-sizing: border-box;
}

/* LIVE 实盘环境氛围护栏：顶部 2px 语义细线（绝不使用易与红涨冲突的橙红色） */
.shell--live {
  border-top: 2px solid var(--nt-warn);
}

.shell--live.shell--live-danger {
  border-top-color: var(--nt-danger);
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
  width: var(--nt-ai-drawer-w);
  z-index: 35;
  border-top: 1px solid var(--nt-border-1);
}

.shell--simple-home :deep(.ai-drawer) {
  top: var(--nt-topbar-h, 44px);
}

.shell--live :deep(.ai-drawer) {
  top: calc(var(--nt-topbar-h, 44px) + 34px);
}

/* 导航比舞台暗一档：显式曜石底面与发丝右边界。 */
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
  min-height: var(--nt-topbar-h, 44px);
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 2px;
  padding: 4px 0;
}

.rail__live-badge {
  padding: 0 4px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-warn-soft);
  color: var(--nt-warn);
  font-family: var(--nt-font-mono);
  font-size: var(--nt-fs-micro);
  line-height: 14px;
  font-weight: 700;
}

.rail__live-badge.danger {
  background: var(--nt-danger-soft);
  color: var(--nt-danger);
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
  width: 48px;
  height: 48px;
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
  left: -8px;
  top: 14px;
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
  min-width: 0;
  overflow-x: hidden;
  transition: padding-right var(--nt-dur-2, 200ms) var(--nt-ease);
}

/* 分档自适应 AI 抽屉几何：≥1680px 净推回主三栏；1280–1679px 同位停靠并触发容器查询平滑重排，零 scale/blur、零横向溢出 */
@media (min-width: 1680px) {
  .cockpit-stage.receded {
    padding-right: var(--nt-ai-drawer-w);
  }
}

@media (min-width: 1280px) and (max-width: 1679px) {
  .shell {
    --nt-ai-drawer-w: 360px;
  }

  .cockpit-stage.receded {
    padding-right: var(--nt-ai-drawer-w);
  }
}

.cockpit-scroll {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  overflow-x: hidden;
  container-type: inline-size;
  padding: 8px 12px 8px 8px;
}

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
    width: min(420px, 100vw);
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
    left: 14px;
    top: 0;
    width: 20px;
    height: 2px;
  }

  .shell__status {
    grid-row: 4;
  }

  .cockpit-scroll {
    padding: 8px;
  }
}

.detail-panel {
  min-width: 0;
  height: 72dvh;
  overflow: auto;
  overscroll-behavior: contain;
}

.config-mask {
  position: fixed;
  inset: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 24px;
  background: var(--nt-scrim);
}
</style>
