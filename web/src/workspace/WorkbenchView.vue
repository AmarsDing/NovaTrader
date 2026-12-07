<script setup lang="ts">
/**
 * 工作台（`/` 默认路由）：
 * - 支持双模式无缝切换（持久化 localStorage）：
 *   1. `cockpit`（默认主入口 · 五航道驾驶舱）：作战中枢 / 情报与追踪 / 自动交易与风控 / 数据管线拓扑 / 复盘与绩效
 *      + 随行 AI 智脑抽屉（主画布物理退后）；
 * - 曜石外壳（2026-12-07）：左侧导航栏承载五航道、智脑、专家多屏与配置；顶栏只留「我在哪 + 账户 + 搜索 + 急停」；
 *   原底部玻璃浮坞取消。数字键 1–5 切航道（shortcuts.ts）。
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
import NtIcon from '@/ui/NtIcon.vue'
import type { IconName } from '@/ui/icons'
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

    <CommandBar
      class="shell__top"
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

    <!-- 五航道驾驶舱（唯一主体验） -->
    <main v-if="workspaceMode === 'cockpit'" class="shell__main cockpit-stage" :class="{ receded: aiDrawerOpen }">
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
  grid-template-rows: auto minmax(0, 1fr) auto;
  background: var(--nt-space-bg);
  overflow: hidden;
}

.shell__top {
  grid-column: 2;
  grid-row: 1;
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
}

/* 外壳级提醒：顶栏里的紧凑告警按钮，完整说明在悬浮提示里（AGENTS §6 第 19、20 条） */
.notice {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  flex: none;
  max-width: 320px;
  height: 24px;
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

/* 导航比舞台暗一档：平时退后，选中才提亮。 */
.rail {
  grid-column: 1;
  grid-row: 1 / 3;
  display: flex;
  flex-direction: column;
  align-items: center;
  min-height: 0;
  padding-bottom: 8px;
  overflow: hidden auto;
}

.rail__brand {
  flex: none;
  height: var(--nt-topbar-h, 52px);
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
  padding: 12px 16px 24px 4px;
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
    grid-template-rows: auto minmax(0, 1fr) auto auto;
  }

  .shell__top,
  .shell__main {
    grid-column: 1;
  }

  .rail {
    grid-column: 1;
    grid-row: 3;
    flex-direction: row;
    padding: 0 8px;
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
