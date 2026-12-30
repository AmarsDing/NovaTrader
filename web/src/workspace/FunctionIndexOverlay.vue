<script setup lang="ts">
/**
 * G2 F1 独立帮助浮层：彭博式「当前航道/功能卡 + 命令语法示例 + 全局热键 + 全目录」。
 * - 驾驶舱模式下默认呈现当前航道卡（含新鲜度口径与航道热键）；专家多屏模式按聚焦面板定格；
 * - 键盘全通：↑↓ 在目录行间移动并自动滚入视口，Enter 执行，Esc 经 useOverlay 栈关闭并回焦；
 * - 模式感知跳转：发射 select-panel / select-lane 事件，不再在驾驶舱里盲目踢去 Dock。
 */
import { computed, getCurrentInstance, nextTick, ref, watch } from 'vue'
import { createModalFocus } from '@/ui/modal-focus'
import { useOverlay } from '@/ui/useOverlay'
import { getWorkbench } from './inject'
import { canPopout, listPanels } from './panel-registry'
import {
  cardOf,
  COCKPIT_LANE_CARDS,
  cockpitLaneOf,
  HOTKEY_ROWS,
  SYNTAX_EXAMPLES,
  usageOf,
  WINDOW_POLICY_NOTES,
  type CockpitLaneCard,
} from './function-index'
import { functionIndex, type FunctionCard } from './command-grammar'
import { isComposingEvent } from './shortcut-registry'
import NtInput from '@/ui/NtInput.vue'
import { searchGlossary } from '@/utils/glossary'

const props = withDefaults(
  defineProps<{
    workspaceMode?: 'cockpit' | 'dock'
    missionTab?: string
  }>(),
  { workspaceMode: 'cockpit', missionTab: 'command' },
)

const emit = defineEmits<{
  (e: 'select-panel', panelId: string): void
  (e: 'select-lane', laneId: CockpitLaneCard['id']): void
}>()

const instance = getCurrentInstance()
const overlay = useOverlay(() => close(), { blocking: true })
const focus = createModalFocus()

/** 当前卡快照：只在 open 时取一次（聚焦面板可能随后切换，卡随操作定格）。 */
const currentCard = ref<FunctionCard | null>(null)
const currentLane = ref<CockpitLaneCard | null>(null)
/** 区块标签快照：与定格卡同源——显式带卡（palette 帮助入口）且非聚焦面板时不再自称「当前面板」。 */
const pinnedLabel = ref('当前面板')
const filter = ref('')
const activeIndex = ref(0)
const dialog = ref<HTMLElement | null>(null)
let previousFocus: HTMLElement | null = null

function open(panelId?: string) {
  previousFocus = document.activeElement instanceof HTMLElement ? document.activeElement : null
  if (panelId) {
    currentCard.value = cardOf(panelId)
    currentLane.value = null
    pinnedLabel.value =
      currentCard.value && currentCard.value.id !== getWorkbench()?.activePanelId() ? '定格功能卡' : '当前面板'
  } else if (props.workspaceMode === 'cockpit') {
    currentCard.value = null
    currentLane.value = cockpitLaneOf(props.missionTab) ?? COCKPIT_LANE_CARDS[0] ?? null
    pinnedLabel.value = '当前航道（五航道驾驶舱）'
  } else {
    currentCard.value = cardOf(getWorkbench()?.activePanelId())
    currentLane.value = null
    pinnedLabel.value = '当前面板（专家多屏）'
  }
  filter.value = ''
  const pinned = panelId ? cards.value.findIndex((card) => card.id === panelId) : -1
  activeIndex.value = Math.max(0, pinned)
  overlay.open()
  void nextTick(() => {
    if (!visible.value || !dialog.value) return
    focus.activate(dialog.value, close, {
      initial: dialog.value.querySelector('input'),
      esc: false,
      isTop: overlay.isTopModal,
    })
    if (pinned >= 0) scrollToCard(pinned)
  })
}

function close(restoreFocus = true) {
  focus.deactivate(false)
  overlay.close()
  if (restoreFocus && previousFocus && typeof previousFocus.focus === 'function') {
    previousFocus.focus()
  }
  previousFocus = null
}

const visible = overlay.visible

const cards = computed(() => functionIndex())

const filtered = computed<FunctionCard[]>(() => {
  const kw = filter.value.trim().toUpperCase()
  if (!kw) return cards.value
  return cards.value.filter(
    (c) =>
      c.prefix.includes(kw) ||
      c.title.toUpperCase().includes(kw) ||
      c.description.toUpperCase().includes(kw) ||
      c.aliases.some((a) => a.toUpperCase().includes(kw)),
  )
})

/** 术语解释与功能目录共用一个过滤框：不知道词义的人也不知道它叫什么面板。 */
const glossaryHits = computed(() => searchGlossary(filter.value))

watch(filtered, () => {
  activeIndex.value = 0
}, { flush: 'sync' })

function scrollToCard(idx: number) {
  dialog.value?.querySelector(`[data-help-idx="${idx}"]`)?.scrollIntoView?.({ block: 'nearest' })
}

watch(activeIndex, (idx) => { void nextTick(() => scrollToCard(idx)) })

function openPanelAndClose(card: FunctionCard) {
  close()
  if (instance?.vnode.props?.onSelectPanel) {
    emit('select-panel', card.id)
    return
  }
  getWorkbench()?.openPanel(card.id)
}

function selectLaneAndClose(lane: CockpitLaneCard) {
  close(false)
  emit('select-lane', lane.id)
}

function onDialogKeydown(event: KeyboardEvent) {
  if (isComposingEvent(event)) return
  if (event.key === 'ArrowDown') {
    event.preventDefault()
    if (filtered.value.length) activeIndex.value = (activeIndex.value + 1) % filtered.value.length
  } else if (event.key === 'ArrowUp') {
    event.preventDefault()
    if (filtered.value.length) activeIndex.value = (activeIndex.value - 1 + filtered.value.length) % filtered.value.length
  } else if (event.key === 'Enter') {
    const target = event.target as HTMLElement | null
    if (target?.closest('button, summary')) return
    const card = filtered.value[activeIndex.value]
    if (card) {
      event.preventDefault()
      openPanelAndClose(card)
    }
  }
}

const panelCount = computed(() => listPanels().length)

defineExpose({ open, close })
</script>

<template>
  <Teleport to="body">
    <div v-if="visible" class="help-mask" :style="{ zIndex: overlay.zIndex.value }" @mousedown.self="close()">
      <div
        ref="dialog"
        class="help"
        tabindex="-1"
        role="dialog"
        aria-modal="true"
        aria-label="功能卡索引与热键速查"
        @keydown="onDialogKeydown"
      >
        <header class="help__head">
          <h2 class="nt-title">功能卡与热键索引</h2>
          <span class="help__meta">
            {{ props.workspaceMode === 'cockpit' ? '五航道驾驶舱' : '专家多屏' }} · {{ panelCount }} 面板 · ↑↓ 选择 · Enter 直达 · Esc 关闭
          </span>
        </header>

        <section v-if="currentCard" class="help__current">
          <p class="help__label">{{ pinnedLabel }}</p>
          <div class="card">
            <div class="card__titleline">
              <span class="prefix">{{ currentCard.prefix }}</span>
              <span v-for="alias in currentCard.aliases" :key="alias" class="prefix alias">{{ alias }}</span>
              <b class="card__title">{{ currentCard.title }}</b>
              <span class="policy-tag">{{ canPopout(currentCard.id) ? '支持副屏弹出' : '主窗固定（安全域）' }}</span>
              <span class="usage">{{ usageOf(currentCard) }}</span>
            </div>
            <p class="card__desc">{{ currentCard.description || '（注册表未填写描述）' }}</p>
          </div>
        </section>

        <section v-else-if="currentLane" class="help__current">
          <p class="help__label">{{ pinnedLabel }}</p>
          <div class="card">
            <div class="card__titleline">
              <span class="prefix">键 {{ currentLane.key }}</span>
              <b class="card__title">{{ currentLane.title }}</b>
              <span class="prefix alias">{{ currentLane.en }}</span>
              <span class="usage">{{ currentLane.freshness }}</span>
            </div>
            <p class="card__desc">{{ currentLane.description }}</p>
            <div class="lane-pills">
              <span v-for="hk in currentLane.panelHotkeys" :key="hk" class="lane-pill">{{ hk }}</span>
            </div>
            <div class="lane-switch">
              <button
                v-for="lane in COCKPIT_LANE_CARDS"
                :key="lane.id"
                type="button"
                class="lane-btn"
                :class="{ active: lane.id === currentLane.id }"
                @click="selectLaneAndClose(lane)"
              >
                <span class="lane-btn__k">{{ lane.key }}</span>
                <span>{{ lane.title }}</span>
              </button>
            </div>
          </div>
        </section>

        <section v-else class="help__current">
          <p class="help__label">{{ pinnedLabel }}</p>
          <p class="help__nocard">本面板未挂助记符，从下方目录开启任意功能。</p>
        </section>

        <section class="help__index">
          <p class="help__label">功能目录</p>
          <NtInput v-model="filter" aria-label="过滤功能与术语" placeholder="搜功能或术语，例如 止损、GRAI、风控（↑↓ 移动，Enter 打开）" type="search" />
          <ul class="index" role="listbox" aria-label="功能目录列表">
            <li v-for="(card, index) in filtered" :key="card.id" role="option" :aria-selected="index === activeIndex">
              <button
                type="button"
                class="index__row"
                :class="{ 'is-active': index === activeIndex }"
                :data-help-idx="index"
                @mousemove="activeIndex = index"
                @click="openPanelAndClose(card)"
              >
                <span class="prefix">{{ card.prefix }}</span>
                <span class="index__title">{{ card.title }}</span>
                <span class="index__usage">{{ usageOf(card) }}</span>
                <span class="index__desc">{{ card.description }}</span>
              </button>
            </li>
            <li v-if="!filtered.length" class="index__empty">没有匹配的功能，看看下面的术语</li>
          </ul>
        </section>

        <details class="reference">
          <summary>命令示例、全局热键与窗口策略</summary>
          <section class="help__syntax">
            <p class="help__label">命令面板语法示例（Ctrl+K 或 /）</p>
            <ul class="syntax-grid">
              <li v-for="ex in SYNTAX_EXAMPLES" :key="ex.syntax">
                <code class="syntax-code">{{ ex.syntax }}</code>
                <span class="syntax-meaning">{{ ex.meaning }}</span>
              </li>
            </ul>
          </section>

          <section class="help__hotkeys">
            <p class="help__label">全局热键</p>
            <ul class="hotkeys">
              <li v-for="row in HOTKEY_ROWS" :key="row.keys">
                <span class="keys">{{ row.keys }}</span>
                <span class="action">{{ row.action }}</span>
              </li>
            </ul>
          </section>

          <section class="help__policy">
            <p class="help__label">桌面窗口与安全策略</p>
            <ul class="policy-list">
              <li v-for="note in WINDOW_POLICY_NOTES" :key="note">{{ note }}</li>
            </ul>
          </section>

        </details>

        <section class="help__terms">
          <p class="help__label">术语解释（{{ glossaryHits.length }}）</p>
          <dl v-if="glossaryHits.length" class="terms">
            <div v-for="g in glossaryHits" :key="g.term" class="terms__row">
              <dt>{{ g.term }}<small v-if="g.aliases?.length">{{ g.aliases.slice(0, 3).join(' · ') }}</small></dt>
              <dd>{{ g.plain }}{{ g.read ?? '' }}</dd>
            </div>
          </dl>
          <p v-else class="help__nocard">没有收录这个词。</p>
        </section>
      </div>
    </div>
  </Teleport>
</template>

<style scoped>
.help-mask {
  position: fixed;
  inset: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 24px;
  background: var(--nt-scrim);
}

.help {
  width: min(840px, 94vw);
  max-height: 84vh;
  overflow: auto;
  padding: 16px;
  border: 1px solid var(--nt-overlay-border);
  border-radius: var(--nt-radius-l);
  background: var(--nt-overlay-bg);
  -webkit-backdrop-filter: var(--nt-overlay-filter);
  backdrop-filter: var(--nt-overlay-filter);
  box-shadow: var(--nt-edge-light), var(--nt-shadow-depth);
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.help > * { flex: none; }
.reference > summary {
  cursor: pointer;
  padding: 8px 0;
  color: var(--nt-accent);
  font-size: var(--nt-fs-caption);
}
.reference > section { margin: 12px 0; }
.hotkeys li { min-width: 0; }
.hotkeys .keys { max-width: 44%; white-space: normal; overflow-wrap: anywhere; }

.help__nocard {
  margin: 0;
  padding: 12px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  color: var(--nt-text-3);
  font-size: var(--nt-fs-body);
}

.help__head {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
}

.help__meta {
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.help__label {
  margin: 0 0 8px;
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  color: var(--nt-text-3);
}

.card {
  padding: 12px;
  border: 1px solid var(--nt-accent-border);
  border-radius: var(--nt-radius-s);
  background: var(--nt-accent-soft);
}

.card__titleline {
  display: flex;
  align-items: baseline;
  gap: 8px;
  flex-wrap: wrap;
}

.prefix {
  font-family: var(--nt-font-mono);
  font-size: var(--nt-fs-caption);
  font-weight: 700;
  color: var(--nt-accent);
  padding: 0 8px;
  border: 1px solid var(--nt-accent-border);
  border-radius: var(--nt-radius-s);
}

.prefix.alias {
  color: var(--nt-text-2);
  border-color: var(--nt-border-1);
}

.policy-tag {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  padding: 0 4px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-2);
}

.card__title {
  font-size: var(--nt-fs-panel);
  color: var(--nt-text-1);
}

.usage {
  margin-left: auto;
  font-family: var(--nt-font-mono);
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
}

.card__desc {
  margin: 8px 0 0;
  font-size: var(--nt-fs-body);
  color: var(--nt-text-2);
  line-height: 1.5;
}

.lane-pills {
  display: flex;
  flex-wrap: wrap;
  gap: 4px 8px;
  margin-top: 8px;
}

.lane-pill {
  font-family: var(--nt-font-mono);
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
  padding: 2px 8px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-1);
  border: 1px solid var(--nt-border-1);
}

.lane-switch {
  display: flex;
  flex-wrap: wrap;
  gap: 4px;
  margin-top: 8px;
  padding-top: 8px;
  border-top: 1px solid var(--nt-border-1);
}

.lane-btn {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 24px;
  padding: 0 8px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-1);
  color: var(--nt-text-2);
  font: inherit;
  font-size: var(--nt-fs-micro);
  cursor: pointer;
}

.lane-btn:hover,
.lane-btn.active {
  border-color: var(--nt-accent-border);
  color: var(--nt-text-0);
  background: var(--nt-bg-2);
}

.lane-btn__k {
  font-family: var(--nt-font-mono);
  color: var(--nt-accent);
  font-weight: 600;
}

.syntax-grid {
  list-style: none;
  margin: 0;
  padding: 0;
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 4px 12px;
}

.syntax-grid li {
  display: flex;
  align-items: baseline;
  gap: 8px;
  font-size: var(--nt-fs-caption);
  min-width: 0;
}

.syntax-code {
  flex: none;
  padding: 1px 6px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-2);
  border: 1px solid var(--nt-border-1);
  color: var(--nt-accent);
  font-family: var(--nt-font-mono);
  font-size: var(--nt-fs-micro);
}

.syntax-meaning {
  color: var(--nt-text-2);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.hotkeys {
  list-style: none;
  margin: 0;
  padding: 0;
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 4px 16px;
}

.hotkeys li {
  display: flex;
  gap: 8px;
  align-items: baseline;
  font-size: var(--nt-fs-caption);
}

.hotkeys .keys {
  flex: none;
  min-width: 132px;
  font-family: var(--nt-font-mono);
  color: var(--nt-accent);
}

.hotkeys .action {
  color: var(--nt-text-2);
}

.policy-list {
  margin: 0;
  padding-left: 16px;
  display: flex;
  flex-direction: column;
  gap: 4px;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
  line-height: 1.45;
}

.index {
  list-style: none;
  margin: 8px 0 0;
  padding: 0;
  max-height: 32vh;
  overflow: auto;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
}

.index__row {
  display: grid;
  grid-template-columns: 64px 92px 150px 1fr;
  gap: 8px;
  align-items: baseline;
  width: 100%;
  padding: 8px 12px;
  border: none;
  border-bottom: 1px solid var(--nt-border-0);
  background: none;
  font: inherit;
  font-size: var(--nt-fs-caption);
  text-align: left;
  cursor: pointer;
}

.index li:last-child .index__row {
  border-bottom: none;
}

.index__row:hover,
.index__row.is-active {
  background: var(--nt-accent-soft);
}

.index__title {
  color: var(--nt-text-1);
}

.index__usage {
  font-family: var(--nt-font-mono);
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
}

.index__desc {
  color: var(--nt-text-3);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.index__empty {
  padding: 12px;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}
.terms {
  display: grid;
  gap: 2px 24px;
  grid-template-columns: repeat(auto-fit, minmax(min(100%, 340px), 1fr));
  margin: 0;
}

.terms__row {
  display: grid;
  grid-template-columns: 112px minmax(0, 1fr);
  gap: 12px;
  padding: 6px 0;
  border-bottom: 1px solid var(--nt-border-0);
}

.terms dt {
  font-size: var(--nt-fs-body);
  font-weight: 600;
  color: var(--nt-text-1);
}

.terms dt small {
  display: block;
  font-size: var(--nt-fs-micro);
  font-weight: 400;
  color: var(--nt-text-3);
  overflow-wrap: anywhere;
}

.terms dd {
  margin: 0;
  font-size: var(--nt-fs-caption);
  line-height: 18px;
  color: var(--nt-text-2);
}
</style>
