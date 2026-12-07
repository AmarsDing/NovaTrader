<script setup lang="ts">
/**
 * 顶栏 chrome（不进 dock）：品牌 + 权益/盈亏 + Kill Switch + 命令面板入口 + 布局预设 + 用户。
 * 分层玻璃 chrome；数字保留等宽和稳定对比，不使用文字光晕。
 */
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import NovaStatusPulse from '@/component/NovaStatusPulse.vue'
import KillSwitchBar from '@/widgets/KillSwitchBar.vue'
import NtButton from '@/ui/NtButton.vue'
import NtIcon from '@/ui/NtIcon.vue'
import { useAccountStore } from '@/stores/account'
import { useAlertsStore } from '@/stores/alerts'
import { useAuthStore } from '@/stores/auth'
import { useLayoutStore } from '@/stores/layout'
import { useSettingsStore } from '@/stores/settings'
import { useSignalsStore } from '@/stores/signals'
import { amount, clock, pnlClass, signed } from '@/utils/format'
import { isLive } from '@/ws/hub'
import { isPendingStatus } from '@/view/decision-desk'
import { DESKS } from './desks'
import { getWorkbench } from './inject'

const props = withDefaults(
  defineProps<{
    workspaceMode?: 'cockpit' | 'dock'
    aiOpen?: boolean
  }>(),
  { workspaceMode: 'cockpit', aiOpen: false },
)
const emit = defineEmits<{
  (e: 'palette'): void
  (e: 'config'): void
  (e: 'focus-command'): void
  (e: 'toggle-mode'): void
  (e: 'toggle-ai'): void
}>()

const router = useRouter()
const auth = useAuthStore()
const account = useAccountStore()
const layout = useLayoutStore()
const settings = useSettingsStore()

function toggleTheme() {
  settings.setTheme(settings.theme === 'dark' ? 'light' : 'dark')
}

const displayName = computed(() => auth.user?.displayName || auth.user?.name || '交易员')
const bookLabel = computed(() => (account.book === 'LIVE' ? '实盘 (LIVE)' : '模拟盘 (SIM)'))
const pnl = computed(() => account.accountOk ? (account.dayPnl != null ? account.dayPnl : account.unrealized) : null)
const pnlLabel = computed(() => (account.dayPnl != null ? '当日盈亏' : '浮动盈亏'))
const accountReadLabel = computed(() => !account.accountOk ? '待核对' :
  isLive() ? '已核对' : `读取于 ${account.checkedAt ? clock(new Date(account.checkedAt)) : '未知时间'} · 非实时`)

/* P3：「待执行 N」与决策台左栏同一口径，30 秒一拍；点击聚焦决策台面板 */
const signals = useSignalsStore()
const pendingCount = computed(() => signals.ready && isLive() ?
  signals.items.filter((item) => isPendingStatus(item.status)).length : null)
let signalTimer: ReturnType<typeof setInterval> | null = null

function focusDesk() {
  if (props.workspaceMode === 'cockpit') {
    emit('focus-command')
    return
  }
  getWorkbench()?.openPanel('overview')
}

const menuOpen = ref(false)
const newName = ref('')
const nameInput = ref<HTMLInputElement | null>(null)
const savedHint = ref('')
let hintTimer: ReturnType<typeof setTimeout> | null = null
const renaming = ref('')
const renameText = ref('')
const fileEl = ref<HTMLInputElement | null>(null)
const presetNames = computed(() => Object.keys(layout.presets))

function toggleMenu() {
  menuOpen.value = !menuOpen.value
}

function onDocDown(event: MouseEvent) {
  const target = event.target as HTMLElement | null
  if (target?.closest?.('.preset-wrap') || target?.closest?.('.preset-menu')) return
  menuOpen.value = false
}

function onDocKey(event: KeyboardEvent) {
  if (event.key === 'Escape') {
    event.preventDefault()
    event.stopPropagation()
    menuOpen.value = false
  }
}

watch(menuOpen, (open) => {
  if (open) {
    document.addEventListener('mousedown', onDocDown)
    document.addEventListener('keydown', onDocKey)
  } else {
    document.removeEventListener('mousedown', onDocDown)
    document.removeEventListener('keydown', onDocKey)
    cancelRename()
  }
})

onMounted(() => {
  void signals.refresh()
  signalTimer = setInterval(() => void signals.refresh(), 30_000)
})

onBeforeUnmount(() => {
  document.removeEventListener('mousedown', onDocDown)
  document.removeEventListener('keydown', onDocKey)
  if (hintTimer) clearTimeout(hintTimer)
  if (signalTimer) clearInterval(signalTimer)
})

function savePreset() {
  const name = newName.value.trim()
  const wb = getWorkbench()
  if (!name || !wb) return
  layout.savePreset(name, wb.captureLayout())
  newName.value = ''
  savedHint.value = `已保存「${name}」。点名称即可切回这个模板。`
  if (hintTimer) clearTimeout(hintTimer)
  hintTimer = setTimeout(() => {
    savedHint.value = ''
    hintTimer = null
  }, 2500)
}

function applyPreset(name: string) {
  menuOpen.value = false
  getWorkbench()?.applyLayout(layout.presets[name])
}

/** G6 交易时段桌：一键换整张工作面，Ctrl+Z 可撤销。 */
function applyDesk(id: string) {
  menuOpen.value = false
  getWorkbench()?.applyDesk(id)
}

function dropPreset(name: string) {
  layout.removePreset(name)
}

/** 重命名 = 删旧键 + 存新键（预设值原样迁移）。 */
function startRename(name: string) {
  renaming.value = name
  renameText.value = name
}

function cancelRename() {
  renaming.value = ''
  renameText.value = ''
}

function commitRename(name: string) {
  const next = renameText.value.trim()
  if (renaming.value !== name) return
  if (!next || next === name) {
    cancelRename()
    return
  }
  const value = layout.presets[name]
  layout.removePreset(name)
  layout.savePreset(next, value)
  cancelRename()
}

function resetLayout() {
  menuOpen.value = false
  getWorkbench()?.resetToDefault()
}

function exportPresets() {
  try {
    const blob = new Blob([JSON.stringify(layout.presets, null, 2)], { type: 'application/json' })
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    a.download = 'novatrader-layout-presets.json'
    a.click()
    URL.revokeObjectURL(url)
    useAlertsStore().pushToast('success', '布局预设已导出', a.download)
  } catch {
    useAlertsStore().pushToast('error', '导出失败，未生成文件', '预设仍在本地，可重试')
  }
}

function pickImport() {
  fileEl.value?.click()
}

async function onImport(event: Event) {
  const input = event.target as HTMLInputElement
  const file = input.files?.[0]
  input.value = ''
  if (!file) return
  try {
    const parsed = JSON.parse(await file.text()) as Record<string, unknown>
    Object.entries(parsed).forEach(([name, value]) => layout.savePreset(name, value))
    useAlertsStore().pushToast('success', '布局预设已导入', `${Object.keys(parsed).length} 个模板`)
  } catch {
    useAlertsStore().pushToast('error', '导入失败', '文件不是合法的预设 JSON')
  }
}

function logout() {
  void auth.clear()
  void router.push({ name: 'login' })
}
</script>

<template>
  <header class="bar">
    <div class="brand">
      <NovaStatusPulse :active="isLive()" />
      <span class="logo">NovaTrader</span>
      <span class="sub">智脑</span>
    </div>

    <div class="metrics">
      <div class="metric">
        <span class="label">权益 · {{ bookLabel }} · {{ accountReadLabel }}</span>
        <span class="value nt-holo-num">{{ amount(account.accountOk ? account.equity : null) }}</span>
      </div>
      <div class="metric" :class="account.accountOk && isLive() ? pnlClass(pnl) : ''">
        <span class="label">{{ pnlLabel }}</span>
        <span class="value nt-holo-num">{{ signed(pnl) }}</span>
      </div>
      <button type="button" class="metric pending" :class="{ hot: pendingCount != null && pendingCount > 0 }" title="已同步的待执行信号，点击聚焦作战中枢" @click="focusDesk">
        <span class="label">待执行{{ pendingCount == null ? ' · 待同步' : '' }}</span>
        <span class="value nt-holo-num">{{ pendingCount ?? '—' }}</span>
      </button>
    </div>

    <div class="actions">
      <KillSwitchBar />
      <button
        type="button"
        class="ai-pill"
        :class="{ active: props.aiOpen }"
        title="展开随行 AI 智脑研判抽屉"
        @click="emit('toggle-ai')"
      >
        ✦ 智脑
      </button>
      <NtButton size="sm" title="按分类配置数据源、模型、风控与安全口令" @click="emit('config')">配置</NtButton>
      <NtButton size="sm" title="快速搜索标的/面板/命令 (Ctrl+K)" @click="emit('palette')">命令 Ctrl+K</NtButton>
      <div class="preset-wrap">
        <NtButton size="sm" :aria-expanded="menuOpen" @click="toggleMenu">
          {{ displayName }} ▾
        </NtButton>
        <div v-if="menuOpen" class="preset-menu" role="dialog" aria-label="工作区与视图菜单">
          <p class="preset-menu__label">视图与外观</p>
          <div class="preset-menu__row">
            <button
              type="button"
              class="preset-menu__name"
              @click="menuOpen = false; emit('toggle-mode')"
            >
              {{ props.workspaceMode === 'cockpit' ? '切换至专家多屏（27 面板）' : '返回五航道智脑驾驶舱（推荐）' }}
            </button>
          </div>
          <div class="preset-menu__row">
            <button type="button" class="preset-menu__name" @click="toggleTheme">
              外观主题：{{ settings.theme === 'dark' ? '深海暗色（点击切月白）' : '月白亮色（点击切深海）' }}
            </button>
          </div>
          <div class="preset-menu__row">
            <button type="button" class="preset-menu__name" @click="menuOpen = false; router.push('/monitor')">
              全链路实时拓扑画布（运维监控）
            </button>
          </div>

          <template v-if="props.workspaceMode === 'dock'">
            <p class="preset-menu__label preset-menu__gap">专家多屏 · 交易时段桌（Shift+1~4 · Ctrl+Z 撤销）</p>
            <div v-for="desk in DESKS" :key="desk.id" class="preset-menu__row">
              <button type="button" class="preset-menu__name" :title="desk.description" @click="applyDesk(desk.id)">
                Shift+{{ desk.hotkey }} · {{ desk.title }}
              </button>
            </div>
            <p class="preset-menu__label preset-menu__gap">已保存布局模板（Shift+5~9）</p>
            <p v-if="!presetNames.length" class="preset-menu__empty">还没有保存的模板</p>
            <div v-for="name in presetNames" :key="name" class="preset-menu__row">
              <template v-if="renaming === name">
                <input
                  v-model="renameText"
                  class="preset-menu__input"
                  @keydown.enter="commitRename(name)"
                  @keydown.esc.stop="cancelRename"
                  @blur="commitRename(name)"
                />
              </template>
              <template v-else>
                <button type="button" class="preset-menu__name" @click="applyPreset(name)">
                  <template v-if="layout.hotkeyOfPreset(name) != null">Shift+{{ layout.hotkeyOfPreset(name) }} · </template>{{ name }}
                </button>
                <button type="button" class="preset-menu__icon" title="重命名" aria-label="重命名" @click="startRename(name)">
                  <NtIcon name="edit" :size="14" />
                </button>
                <button type="button" class="preset-menu__icon" title="删除预设" aria-label="删除预设" @click="dropPreset(name)">
                  <NtIcon name="close" :size="14" />
                </button>
              </template>
            </div>
            <p v-if="savedHint" class="preset-menu__hint">{{ savedHint }}</p>
            <div class="preset-menu__save">
              <input
                ref="nameInput"
                v-model="newName"
                class="preset-menu__input"
                placeholder="保存当前布局为模板"
                @keydown.enter="savePreset"
              />
              <button type="button" class="preset-menu__savebtn" :disabled="!newName.trim()" @click="savePreset">
                保存
              </button>
            </div>
            <div class="preset-menu__foot">
              <button type="button" @click="resetLayout">重置默认</button>
              <button type="button" @click="exportPresets">导出</button>
              <button type="button" @click="pickImport">导入</button>
            </div>
            <input ref="fileEl" type="file" accept="application/json" hidden @change="onImport" />
          </template>

          <div class="preset-menu__foot preset-menu__gap">
            <span class="who">当前：{{ displayName }}</span>
            <button type="button" @click="menuOpen = false; logout()">退出登录</button>
          </div>
        </div>
      </div>
    </div>
  </header>
</template>

<style scoped>
.bar {
  position: relative;
  z-index: 40;
  display: flex;
  align-items: center;
  gap: 12px 20px;
  padding: 8px 16px;
  flex-wrap: wrap;
  background: var(--nt-glass-sheen), var(--nt-glass-bg);
  backdrop-filter: var(--nt-glass-filter);
  border-top: 1px solid var(--nt-glass-highlight);
  border-bottom: 1px solid var(--nt-glass-border);
  box-shadow: var(--nt-edge-light); /* §7 glow 白名单：顶栏非常驻发光件，glow-soft 删、栏底光轨删 */
}

.brand,
.actions {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  flex-wrap: wrap;
}

.mode-pill,
.theme-pill,
.ai-pill {
  padding: 4px 12px;
  border-radius: var(--nt-radius-pill);
  border: 1px solid var(--nt-border-2);
  background: var(--nt-data-raised);
  color: var(--nt-text-1);
  font: inherit;
  font-size: var(--nt-fs-caption);
  cursor: pointer;
  transition: border-color var(--nt-transition), color var(--nt-transition), background var(--nt-transition);
}

.mode-pill:hover,
.theme-pill:hover {
  border-color: var(--nt-accent);
  color: var(--nt-accent);
}

.ai-pill {
  border-color: var(--nt-ai-border);
  background: var(--nt-ai-soft);
  color: var(--nt-ai);
  font-weight: 600;
}

.ai-pill.active,
.ai-pill:hover {
  border-color: var(--nt-ai);
  box-shadow: var(--nt-glow-ai);
}

.logo {
  font-weight: 700;
  color: var(--nt-text-1);
  letter-spacing: 0.035em;
}

.logo::before {
  content: '';
  display: inline-block;
  width: 10px;
  height: 10px;
  margin-right: 8px;
  border: 2px solid var(--nt-accent);
  background: var(--nt-accent-soft);
  transform: rotate(45deg);
}

.sub {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
  padding: 2px 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-2);
}

.metrics {
  display: flex;
  flex: 1;
  justify-content: center;
  gap: 32px;
}

.metric {
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.metric .label {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.metric .value {
  font-size: var(--nt-fs-num-lg); /* 收编自 16px 裸值 */
  font-weight: 600; /* 650→600：字重台阶 400/500/600/700 */
}

.metric.up .value {
  color: var(--nt-up);
}

.metric.down .value {
  color: var(--nt-down);
}

/* 「待执行 N」是可点的 metric：平时与权益同款，有待执行时数值进 accent */
button.metric {
  border: none;
  background: none;
  padding: 0;
  font: inherit;
  color: inherit;
  cursor: pointer;
  text-align: left;
}

.metric.pending .value {
  color: var(--nt-text-2);
}

.metric.pending.hot .value {
  color: var(--nt-accent);
}

.metric.pending:hover .label {
  color: var(--nt-accent);
}

.actions {
  margin-left: auto;
}

.who {
  color: var(--nt-text-2);
  font-size: var(--nt-fs-body);
}

.preset-wrap {
  position: relative;
}

.preset-menu {
  position: absolute;
  right: 0;
  left: auto;
  top: calc(100% + 8px);
  width: 280px;
  padding: 12px;
  z-index: 80;
  background: var(--nt-glass-sheen), var(--nt-glass-bg);
  backdrop-filter: var(--nt-glass-filter);
  border: 1px solid var(--nt-glass-border);
  border-radius: var(--nt-radius-m);
  box-shadow: var(--nt-edge-light), var(--nt-shadow-depth);
}

.preset-menu button {
  min-height: 28px;
  height: 28px;
  padding: 0 8px;
  font-size: var(--nt-fs-caption);
  font-weight: 500;
  letter-spacing: 0;
  line-height: 28px;
  color: var(--nt-text-2);
  background: transparent;
  border: none;
  border-radius: var(--nt-radius-s);
  white-space: nowrap;
}

.preset-menu__label,
.preset-menu__empty {
  margin: 0;
  font-size: var(--nt-fs-caption);
  line-height: 1.4;
}

.preset-menu__label {
  color: var(--nt-text-3);
}

.preset-menu__gap {
  margin-top: 12px;
  padding-top: 8px;
  border-top: 1px solid var(--nt-border-1);
}

.preset-menu__empty,
.preset-menu__hint {
  margin-top: 4px;
  color: var(--nt-text-2);
}

.preset-menu__hint {
  color: var(--nt-accent);
}

.preset-menu__row,
.preset-menu__save,
.preset-menu__foot {
  display: flex;
  align-items: center;
  gap: 4px;
}

.preset-menu__row {
  margin-top: 4px;
}

.preset-menu button.preset-menu__name {
  flex: 1;
  justify-content: flex-start;
  text-align: left;
  color: var(--nt-text-1);
}

.preset-menu button.preset-menu__name:hover,
.preset-menu__foot button:hover {
  color: var(--nt-accent);
  background: var(--nt-accent-soft);
}

.preset-menu button.preset-menu__icon {
  width: 24px;
  height: 24px;
  min-height: 24px;
  padding: 0;
  color: var(--nt-text-3);
}

.preset-menu button.preset-menu__icon:hover {
  color: var(--nt-danger);
}

.preset-menu__save {
  margin-top: 8px;
}

.preset-menu__input {
  flex: 1;
  min-width: 0;
  height: 28px;
  padding: 0 8px;
  border: 1px solid var(--nt-border-2);
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-0);
  color: var(--nt-text-1);
  font-size: var(--nt-fs-caption);
  outline: none;
}

.preset-menu button.preset-menu__savebtn {
  color: var(--nt-bg-0);
  background: var(--nt-accent);
}

.preset-menu button.preset-menu__savebtn:disabled {
  opacity: 0.4;
  cursor: not-allowed;
}

.preset-menu__foot {
  margin-top: 8px;
  padding-top: 8px;
  border-top: 1px solid var(--nt-border-1);
}

.preset-menu__foot button:first-child {
  margin-right: auto;
}
</style>
