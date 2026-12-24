<script setup lang="ts">
/**
 * 顶栏 chrome（不进 dock）：我在哪 + 权益/盈亏/待执行 + 搜索与命令 + Kill Switch + 用户与布局菜单。
 * 曜石外壳（2026-12-07）：品牌、智脑、配置入口移到左导航；顶栏实底、只留一条底线。数字保留等宽和稳定对比。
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
    /** 当前所在：航道名或「专家多屏」，由工作台传入。 */
    title?: string
    titleEn?: string
  }>(),
  { workspaceMode: 'cockpit', title: 'NovaTrader', titleEn: '' },
)
const emit = defineEmits<{
  (e: 'palette'): void
  (e: 'config'): void
  (e: 'focus-command'): void
  (e: 'toggle-mode'): void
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
const bookLabel = computed(() => (account.book === 'LIVE' ? 'LIVE' : 'SIM'))
const bookFullLabel = computed(() => (account.book === 'LIVE' ? '实盘 (LIVE)' : '模拟盘 (SIM)'))
const pnl = computed(() => account.accountOk ? (account.dayPnl != null ? account.dayPnl : account.unrealized) : null)
const pnlLabel = computed(() => (account.dayPnl != null ? '当日盈亏' : '浮动盈亏'))
const accountReadLabel = computed(() => !account.accountOk ? '待核对' :
  isLive() ? '已核对' : `${account.checkedAt ? clock(new Date(account.checkedAt)) : '未知'} · 非实时`)
const accountFullTitle = computed(() =>
  `账户权益 · ${bookFullLabel.value} · ${!account.accountOk ? '待核对' : isLive() ? '已核对（实时）' : `读取于 ${account.checkedAt ? clock(new Date(account.checkedAt)) : '未知时间'} · 非实时`}`,
)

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
    <div class="where">
      <h1 class="where__title">{{ props.title }}</h1>
      <span v-if="props.titleEn" class="where__en">{{ props.titleEn }}</span>
      <NovaStatusPulse :active="isLive()" />
      <!-- 外壳级提醒（不是实时、默认口令等）：紧凑告警按钮，说明放悬浮提示，不另占一行横幅 -->
      <slot name="notices" />
    </div>

    <div class="metrics" aria-label="核心账户指标">
      <div class="metric" :title="accountFullTitle">
        <span class="label">
          <span>权益 ·</span>
          <span class="book-tag mono" :class="{ live: account.book === 'LIVE' }">{{ bookLabel }}</span>
          <span class="state-tag" :class="{ ok: account.accountOk && isLive() }">{{ accountReadLabel }}</span>
        </span>
        <span class="value nt-holo-num">{{ amount(account.accountOk ? account.equity : null) }}</span>
      </div>
      <span class="metrics__sep" aria-hidden="true" />
      <div class="metric" :class="account.accountOk && isLive() ? pnlClass(pnl) : ''" :title="pnlLabel">
        <span class="label">{{ pnlLabel }}</span>
        <span class="value nt-holo-num">{{ signed(pnl) }}</span>
      </div>
      <span class="metrics__sep" aria-hidden="true" />
      <button
        type="button"
        class="metric pending"
        :class="{ hot: pendingCount != null && pendingCount > 0 }"
        title="已同步的待执行信号，点击聚焦作战中枢"
        @click="focusDesk"
      >
        <span class="label">
          <span>待执行</span>
          <span v-if="pendingCount == null" class="state-tag">待同步</span>
        </span>
        <span class="value nt-holo-num">{{ pendingCount ?? '—' }}</span>
      </button>
    </div>

    <div class="actions">
      <button type="button" class="search" title="搜索标的、面板或命令（Ctrl+K）" @click="emit('palette')">
        <NtIcon name="search" :size="16" />
        <span class="search__ph">搜索标的、面板或命令</span>
        <kbd>Ctrl</kbd><kbd>K</kbd>
      </button>
      <KillSwitchBar />
      <div class="preset-wrap">
        <NtButton :aria-expanded="menuOpen" @click="toggleMenu">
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
              {{ props.workspaceMode === 'cockpit' ? '切换至专家多屏（27 面板）' : '返回五航道驾驶舱' }}
            </button>
          </div>
          <div class="preset-menu__row">
            <button type="button" class="preset-menu__name" @click="toggleTheme">
              外观主题：{{ settings.theme === 'dark' ? '曜石暗色（点击切晨雾）' : '晨雾亮色（点击切曜石）' }}
            </button>
          </div>
          <div class="preset-menu__row">
            <button type="button" class="preset-menu__name" @click="menuOpen = false; emit('config')">
              配置中心（数据源、模型、风控、口令）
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
  gap: 8px 10px;
  height: var(--nt-topbar-h, 44px);
  min-height: var(--nt-topbar-h, 44px);
  padding: 0 12px 0 8px;
  /* 常规桌面宽度下单行：三段弹性协调，确保 1280–1440px 下三项 KPI 完整不裁剪 */
  flex-wrap: nowrap;
  background: var(--nt-bg-1);
  border-bottom: 1px solid var(--nt-border-1);
}

.where,
.actions {
  display: flex;
  align-items: center;
  gap: 8px;
  flex: 0 1 auto;
  min-width: 0;
}

.where {
  gap: 8px 10px;
}

/* 顶栏按钮图文不折行、不被挤扁，高度统一对齐 --nt-ctl-h（AGENTS §6 第 19 条） */
.actions :deep(.nt-btn) {
  flex-shrink: 0;
  white-space: nowrap;
  height: var(--nt-ctl-h, 32px);
  min-height: var(--nt-ctl-h, 32px);
  padding: 0 12px;
  font-size: var(--nt-fs-body);
}

.where__title,
.where__en {
  align-self: baseline;
}

.where__title {
  margin: 0;
  font-size: var(--nt-fs-title);
  line-height: 24px;
  font-weight: 600;
  color: var(--nt-text-0);
  white-space: nowrap;
}

.where__en {
  font-family: var(--nt-font-mono);
  font-size: var(--nt-fs-micro);
  letter-spacing: 0.08em;
  text-transform: uppercase;
  color: var(--nt-text-3);
  white-space: nowrap;
}

.where :deep(.pulse) {
  align-self: center;
}

/* 搜索入口：长得像输入框，点开的是命令面板。 */
.search {
  display: flex;
  align-items: center;
  gap: 6px;
  width: clamp(132px, 13vw, 210px);
  min-width: 104px;
  flex: 0 1 auto;
  height: var(--nt-ctl-h, 32px);
  min-height: var(--nt-ctl-h, 32px);
  padding: 0 8px 0 10px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-m);
  background: var(--nt-bg-0);
  color: var(--nt-text-3);
  font: inherit;
  font-size: var(--nt-fs-body);
  cursor: pointer;
  transition: border-color var(--nt-transition), color var(--nt-transition);
}

.search:hover {
  border-color: var(--nt-border-2);
  color: var(--nt-text-2);
}

.search:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.search__ph {
  flex: 1;
  min-width: 0;
  text-align: left;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.search kbd {
  min-width: 20px;
  padding: 0 4px;
  border: 1px solid var(--nt-border-1);
  border-radius: 4px;
  background: var(--nt-bg-2);
  color: var(--nt-text-3);
  font-family: var(--nt-font-mono);
  font-size: var(--nt-fs-micro);
  line-height: 16px;
  text-align: center;
}

.metrics {
  display: flex;
  flex: 1 1 auto;
  min-width: 0;
  flex-wrap: nowrap;
  align-items: center;
  justify-content: flex-start;
  gap: 10px;
  padding-left: 10px;
  border-left: 1px solid var(--nt-border-1);
  overflow-x: auto;
  overflow-y: hidden;
  scrollbar-width: none;
}

.metrics::-webkit-scrollbar {
  display: none;
}

.metrics__sep {
  width: 1px;
  height: 16px;
  background: var(--nt-border-0);
  flex-shrink: 0;
}

.metric {
  display: inline-flex;
  flex-direction: row;
  align-items: baseline;
  gap: 6px;
  height: auto;
  min-height: 0;
  min-width: 0;
  padding: 4px 0;
  line-height: 1;
  white-space: nowrap;
  flex: 0 1 auto;
}

.metric .label {
  display: inline-flex;
  align-items: baseline;
  gap: 4px;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  font-size: var(--nt-fs-caption);
  line-height: 1;
  color: var(--nt-text-3);
}

.metric .book-tag {
  font-size: var(--nt-fs-micro);
  font-weight: 600;
  color: var(--nt-text-2);
}

.metric .book-tag.live {
  color: var(--nt-warn);
}

.metric .state-tag {
  padding: 1px 5px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-2);
  color: var(--nt-text-3);
  font-size: var(--nt-fs-micro);
  line-height: 14px;
  font-weight: 500;
}

.metric .state-tag.ok {
  background: var(--nt-success-soft);
  color: var(--nt-success);
}

.metric .value {
  font-size: var(--nt-fs-panel);
  line-height: 1;
  font-weight: 600;
  color: var(--nt-text-1);
  flex-shrink: 0;
}

.metric.up .value {
  color: var(--nt-up);
}

.metric.down .value {
  color: var(--nt-down);
}

/* 「待执行 N」是可点的 metric：保持 flex: 0 0 auto 永不被 notices 挤裁 */
button.metric {
  display: inline-flex;
  flex-direction: row;
  align-items: baseline;
  justify-content: flex-start;
  flex: 0 0 auto;
  height: auto;
  min-height: 0;
  padding: 4px 6px;
  margin: 0 -6px;
  border: none;
  border-radius: var(--nt-radius-s);
  background: transparent;
  font: inherit;
  color: inherit;
  cursor: pointer;
  text-align: left;
  transition:
    background var(--nt-transition),
    color var(--nt-transition);
}

button.metric:hover {
  background: var(--nt-bg-2);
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

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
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
  background: var(--nt-overlay-bg, var(--nt-glass-bg));
  -webkit-backdrop-filter: var(--nt-overlay-filter, none);
  backdrop-filter: var(--nt-overlay-filter, none);
  border: 1px solid var(--nt-overlay-border, var(--nt-glass-border));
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
  color: var(--nt-on-accent);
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

/* 中等桌面宽（1280–1360px）：隐藏英文副标与收紧搜索快捷键，保三项 KPI 零裁剪 */
@media (max-width: 1360px) {
  .where__en {
    display: none;
  }

  .search {
    width: clamp(112px, 11vw, 156px);
    min-width: 96px;
  }

  .search kbd {
    display: none;
  }

  .metrics {
    gap: 8px;
    padding-left: 8px;
  }
}

/* 窄屏：标题一行、搜索与急停一行、账户指标一行。放在样式末尾，保证盖过上面的桌面规则。 */
@media (max-width: 879px) {
  .bar {
    height: auto;
    flex-wrap: wrap;
    padding: 8px 12px;
  }

  .where {
    flex: 1 1 100%;
  }

  .actions {
    order: 2;
    flex: 1 1 100%;
    min-width: 0;
  }

  .search {
    flex: 1 1 auto;
    width: auto;
  }

  .metrics {
    order: 3;
    flex: 1 1 100%;
    gap: 24px;
    padding-left: 0;
    border-left: 0;
  }
}
</style>
