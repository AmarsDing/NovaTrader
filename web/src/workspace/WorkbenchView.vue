<script setup lang="ts">
/**
 * 工作台（`/` 默认路由）：
 * - 支持双模式无缝切换（持久化 localStorage）：
 *   1. `cockpit`（默认主入口 · NovaTrader Next V2 五航道驾驶舱）：作战中枢 / 情报与追踪 / 自动交易与风控 / 数据管线拓扑 / 复盘与绩效
 *      + 底部 Aether V2 分层玻璃浮坞 + 随行 AI 智脑抽屉（主画布物理退后）；
 *   2. `dock`（专家多屏 Dockview 扩展）：保留全部 27 面板、助记符、时段桌包与多屏 popout。
 * - 深链 `/panel/:id` 与命令面板打开专有面板时，自动切换至自由多屏并聚焦对应面板。
 */
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import ConfirmSheet from '@/widgets/ConfirmSheet.vue'
import { useAuthStore } from '@/stores/auth'
import { useSettingsStore } from '@/stores/settings'
import { VISUAL_DOCUMENT_EVENT } from '@/theme/visual-quality'
import { clock } from '@/utils/format'
import { isLive, link, restartLink } from '@/ws/hub'
import CommandBar from './CommandBar.vue'
import CommandPalette from './CommandPalette.vue'
import FunctionIndexOverlay from './FunctionIndexOverlay.vue'
import StatusBar from './StatusBar.vue'
import DockHost from './DockHost.vue'
import AlertCenter from './AlertCenter.vue'
import F10Drawer from './F10Drawer.vue'
import ConfigCenter from '@/view/ConfigCenter.vue'
import NtToast from '@/ui/NtToast.vue'
import CommandDeckView from './cockpit/CommandDeckView.vue'
import IntelHubView from './cockpit/IntelHubView.vue'
import AutopilotHubView from './cockpit/AutopilotHubView.vue'
import PipelineHubView from './cockpit/PipelineHubView.vue'
import ReviewHubView from './cockpit/ReviewHubView.vue'
import AiCopilotDrawer from './cockpit/AiCopilotDrawer.vue'
import { useSymbolStore } from '@/stores/symbol'
import { useF10Store } from '@/stores/f10'
import { startWatchdog } from './connection-watchdog'
import { getWorkbench } from './inject'
import { isEditable, startHotkeys } from './shortcuts'

type WorkspaceMode = 'cockpit' | 'dock'
type MissionTab = 'command' | 'intel' | 'autopilot' | 'pipeline' | 'review'

const MODE_KEY = 'nt.workbench.mode.v1'
const TAB_KEY = 'nt.workbench.mission.v1'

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

const route = useRoute()
const router = useRouter()
const auth = useAuthStore()
const settings = useSettingsStore()
const symbolStore = useSymbolStore()

const dock = ref<InstanceType<typeof DockHost> | null>(null)
const palette = ref<InstanceType<typeof CommandPalette> | null>(null)
const help = ref<InstanceType<typeof FunctionIndexOverlay> | null>(null)
const configOpen = ref(false)
const workspaceMode = ref<WorkspaceMode>(readMode())
const missionTab = ref<MissionTab>(readTab())
const aiDrawerOpen = ref(false)

const MISSIONS: { id: MissionTab; label: string }[] = [
  { id: 'command', label: '① 作战中枢' },
  { id: 'intel', label: '② 情报与追踪' },
  { id: 'autopilot', label: '③ 自动交易与风控' },
  { id: 'pipeline', label: '④ 数据管线拓扑' },
  { id: 'review', label: '⑤ 复盘与绩效' },
]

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
  window.addEventListener('nt:open-config', openConfig)
  window.addEventListener('nt:open-help', onOpenHelp)
  consumeDeepLink()
})

onBeforeUnmount(() => {
  stopWatchdog?.()
  stopHotkeys?.()
  stopPopoutAppearance?.()
  window.removeEventListener('keydown', onKeydown)
  window.removeEventListener('nt:open-config', openConfig)
  window.removeEventListener('nt:open-help', onOpenHelp)
})

watch(() => route.fullPath, consumeDeepLink)
</script>

<template>
  <div class="shell">
    <CommandBar
      :workspace-mode="workspaceMode"
      :ai-open="aiDrawerOpen"
      @palette="palette?.open('panel')"
      @config="openConfig"
      @focus-command="selectMission('command')"
      @toggle-mode="toggleWorkspaceMode"
      @toggle-ai="aiDrawerOpen = !aiDrawerOpen"
    />

    <p v-if="banner" class="stale">
      {{ banner }}
      <button type="button" class="stale__act" @click="restartLink()">重连</button>
    </p>

    <p v-if="auth.mustChangePassword && !auth.isViewer()" class="stale">
      安全提醒：当前账号仍在使用默认口令，建议立即修改以确保账户与交易安全。
      <button type="button" class="stale__act" @click="openConfigCategory('access')">前往修改口令</button>
    </p>

    <!-- V2 五航道智脑驾驶舱（唯一主体验） -->
    <div v-if="workspaceMode === 'cockpit'" class="cockpit-stage" :class="{ receded: aiDrawerOpen }">
      <div class="cockpit-scroll">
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

      <!-- Aether V2 底部悬浮玻璃导航坞（独立布局行，永不遮挡正文与操作条） -->
      <div class="dock-row">
        <nav class="glass-dock" aria-label="主航道切换坞">
          <button
            v-for="m in MISSIONS"
            :key="m.id"
            type="button"
            class="dock-btn"
            :class="{ active: missionTab === m.id }"
            @click="selectMission(m.id)"
          >
            {{ m.label }}
          </button>
          <span class="dock-sep" aria-hidden="true" />
          <button
            type="button"
            class="dock-btn dock-btn--ai"
            :class="{ active: aiDrawerOpen }"
            @click="aiDrawerOpen = !aiDrawerOpen"
          >
            ✦ 智脑抽屉
          </button>
          <button type="button" class="dock-btn" title="切换至 27 面板专家多屏扩展" @click="setWorkspaceMode('dock')">
            专家多屏
          </button>
        </nav>
      </div>
    </div>

    <!-- 自由多屏 Dockview 工作台（常驻挂载保 getWorkbench() 可用，按需切显；任何面板被唤醒自动切入 dock） -->
    <DockHost v-show="workspaceMode === 'dock'" ref="dock" @panel-activated="setWorkspaceMode('dock')" />

    <StatusBar />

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
.shell {
  height: 100vh;
  display: flex;
  flex-direction: column;
  background: var(--nt-space-bg);
  overflow: hidden;
}

.cockpit-stage {
  flex: 1;
  min-height: 0;
  display: flex;
  flex-direction: column;
  transition: transform 0.28s cubic-bezier(0.22, 0.8, 0.22, 1), filter 0.28s ease;
  transform-origin: center top;
}

.cockpit-stage.receded {
  transform: scale(0.988);
  filter: brightness(0.86);
}

.cockpit-scroll {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  padding: 12px 16px 24px;
}

.cockpit-inner {
  max-width: 1560px;
  margin: 0 auto;
}

.dock-row {
  flex-shrink: 0;
  display: flex;
  justify-content: center;
  padding: 4px 12px 8px;
}

.glass-dock {
  display: flex;
  align-items: center;
  gap: 4px;
  padding: 4px 8px;
  max-width: 100%;
  overflow-x: auto;
  border-radius: var(--nt-radius-pill);
  border: 1px solid var(--nt-glass-border);
  background: var(--nt-glass-sheen), var(--nt-glass-bg);
  box-shadow: var(--nt-edge-light);
  backdrop-filter: var(--nt-glass-filter);
}

.dock-btn {
  padding: 4px 12px;
  border-radius: var(--nt-radius-pill);
  border: 1px solid transparent;
  background: transparent;
  color: var(--nt-text-2);
  font: inherit;
  font-size: var(--nt-fs-body);
  white-space: nowrap;
  cursor: pointer;
  transition:
    color var(--nt-transition),
    background var(--nt-transition),
    border-color var(--nt-transition),
    box-shadow var(--nt-transition);
}

.dock-btn:hover {
  color: var(--nt-text-1);
  background: var(--nt-accent-soft);
}

.dock-btn.active {
  background: linear-gradient(135deg, var(--nt-accent), var(--nt-accent-2));
  color: var(--nt-on-accent);
  font-weight: 600;
  box-shadow: var(--nt-glow-accent);
}

.dock-btn--ai {
  color: var(--nt-ai);
}

.dock-btn--ai.active {
  background: var(--nt-ai-soft);
  border-color: var(--nt-ai);
  color: var(--nt-ai);
  box-shadow: var(--nt-glow-ai);
}

.dock-sep {
  width: 1px;
  height: 16px;
  margin: 0 4px;
  background: var(--nt-border-2);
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

.stale {
  margin: 8px 16px 0;
  padding: 8px 12px;
  border-radius: var(--nt-radius-s);
  color: color-mix(in srgb, var(--nt-warn) 80%, var(--nt-text-1));
  background: color-mix(in srgb, var(--nt-warn) 9%, var(--nt-bg-1));
  border: 1px solid color-mix(in srgb, var(--nt-warn) 45%, var(--nt-border-1));
  font-size: var(--nt-fs-body);
  box-shadow: inset 3px 0 var(--nt-warn);
}

.stale__act {
  margin-left: 12px;
  padding: 1px 12px;
  border: 1px solid color-mix(in srgb, var(--nt-warn) 55%, var(--nt-border-1));
  border-radius: var(--nt-radius-s);
  background: transparent;
  color: inherit;
  font-size: var(--nt-fs-body);
  cursor: pointer;
}

.stale__act:hover {
  background: color-mix(in srgb, var(--nt-warn) 16%, transparent);
}
</style>
