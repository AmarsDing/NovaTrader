<script setup lang="ts">
/**
 * SymbolName 证券标识组件（方案 §6.1，W1-T3 零 store 解耦 + FDC3 面板上下文路由）：
 * - 四模式：inline「名称 裸六位」一行 / stacked 名称上行代码下行 / compact 只名 / code 只码；
 * - 缺名一律显弱化「名称未返回」（text-3），不留空白、禁拿代码冒充名称（数据纪律）；
 * - 零 store/workspace 依赖：经 shell-bridge.ts 解析/补名/导航；
 * - 点击时自动解析外层最近的 [data-nt-panel-id] 传入 openSymbol({ source, panelId, f10 })，
 *   支持 FDC3 色彩联动组与 Cockpit 同模式承接；
 * - f10（opt-in）：true 且码有效时 hover 600ms 出 F10HoverCard 速览，点击/Enter/Space 传 f10: true。
 */
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { getShellBridge } from '@/ui/shell-bridge'
import { normalizeCode } from '@/utils/symbol'
import F10HoverCard from './F10HoverCard.vue'

export type SymbolNameMode = 'inline' | 'stacked' | 'compact' | 'code'

const props = withDefaults(
  defineProps<{
    /** 证券代码：裸六位或全码均可，内部 normalizeCode 归一（6→SH，0/3→SZ，4/8/92→BJ）。 */
    code: string
    /** 可选显式名称：当外壳未注册名称字典时可作兜底。 */
    name?: string
    mode?: SymbolNameMode
    /** 三态：true/false 钉死；缺省（null）时 code 模式不可点、其余模式可点。 */
    clickable?: boolean | null
    /** F10 试点开关：true 时 hover 出速览卡、点击进 F10 抽屉；false（缺省）与现网全等。 */
    f10?: boolean
  }>(),
  { name: '', mode: 'inline', clickable: null, f10: false },
)

const emit = defineEmits<{
  (e: 'select', code: string, opts: { source: string; panelId?: string; f10: boolean }): void
}>()

const root = ref<HTMLElement | null>(null)

const fullCode = computed(() => normalizeCode(props.code ?? ''))

/** 展示用裸码：A 股全码取六位；认不出的原文透传（判错闸门归后端 parseSymbol）。 */
const shortCode = computed(() => /^(\d{6})\.(?:SH|SZ|BJ)$/.exec(fullCode.value)?.[1] ?? fullCode.value)

const resolved = computed(() => {
  if (!fullCode.value) return { code: '', name: '', hasName: false }
  const fromBridge = getShellBridge().resolveSymbol?.(fullCode.value)
  if (fromBridge && fromBridge.hasName) return fromBridge
  const fallbackName = props.name?.trim() || ''
  if (fallbackName) return { code: fullCode.value, name: fallbackName, hasName: true }
  return fromBridge ?? { code: fullCode.value, name: '', hasName: false }
})

const displayName = computed(() => (resolved.value.hasName ? resolved.value.name : '名称未返回'))

const canClick = computed(() => props.clickable ?? props.mode !== 'code')

function ensureName() {
  if (fullCode.value) getShellBridge().ensureSymbols?.([fullCode.value])
}
onMounted(ensureName)
watch(() => props.code, ensureName)

function resolvePanelId(): string | undefined {
  const host = root.value?.closest<HTMLElement>('[data-nt-panel-id]')
  const id = host?.dataset.ntPanelId?.trim()
  return id || undefined
}

function activate() {
  if (!canClick.value || !fullCode.value) return
  if (props.f10) closeHover()
  const opts = {
    source: 'SymbolName',
    panelId: resolvePanelId(),
    f10: Boolean(props.f10),
  }
  emit('select', fullCode.value, opts)
  getShellBridge().openSymbol?.(fullCode.value, opts)
}

function onKeydown(event: KeyboardEvent) {
  if (event.key === 'Enter' || event.key === ' ') {
    event.preventDefault()
    activate()
  }
}

/* ---------- F10 悬浮卡宿主（opt-in；延时结构同 NtTooltip） ---------- */

const hoverRect = ref<{ x: number; y: number; width: number; height: number } | null>(null)
const hoverOpen = ref(false)
let hoverTimer: ReturnType<typeof setTimeout> | null = null
let leaveTimer: ReturnType<typeof setTimeout> | null = null

function onPointerEnter() {
  if (!props.f10 || !fullCode.value) return
  if (leaveTimer) {
    clearTimeout(leaveTimer)
    leaveTimer = null
  }
  if (hoverOpen.value || hoverTimer) return
  hoverTimer = setTimeout(() => {
    hoverTimer = null
    const el = root.value
    if (!el) return
    const r = el.getBoundingClientRect()
    hoverRect.value = { x: r.x, y: r.y, width: r.width, height: r.height }
    hoverOpen.value = true
  }, 600)
}

function onPointerLeave() {
  if (!props.f10) return
  if (hoverTimer) {
    clearTimeout(hoverTimer)
    hoverTimer = null
  }
  if (!hoverOpen.value || leaveTimer) return
  leaveTimer = setTimeout(closeHover, 100)
}

function onCardEnter() {
  if (leaveTimer) {
    clearTimeout(leaveTimer)
    leaveTimer = null
  }
}

function closeHover() {
  if (hoverTimer) {
    clearTimeout(hoverTimer)
    hoverTimer = null
  }
  if (leaveTimer) {
    clearTimeout(leaveTimer)
    leaveTimer = null
  }
  hoverOpen.value = false
  hoverRect.value = null
}

onBeforeUnmount(closeHover)
</script>

<template>
  <span
    ref="root"
    class="sn"
    :class="[`sn--${mode}`, { 'sn--click': canClick, 'sn--noname': !resolved.hasName }]"
    :role="canClick ? 'button' : undefined"
    :tabindex="canClick ? 0 : undefined"
    @click="activate"
    @keydown="onKeydown"
    @pointerenter="onPointerEnter"
    @pointerleave="onPointerLeave"
  >
    <template v-if="mode === 'code'">
      <span class="sn__code">{{ shortCode }}</span>
    </template>
    <template v-else-if="mode === 'compact'">
      <span class="sn__name">{{ displayName }}</span>
    </template>
    <template v-else>
      <span class="sn__name">{{ displayName }}</span>
      <span class="sn__code">{{ shortCode }}</span>
    </template>
    <F10HoverCard
      v-if="hoverOpen && hoverRect"
      :code="fullCode"
      :rect="hoverRect"
      @close="closeHover"
      @enter="onCardEnter"
    />
  </span>
</template>

<style scoped>
.sn {
  display: inline-flex;
  align-items: baseline;
  gap: 0.45em;
  max-width: 100%;
  vertical-align: baseline;
  border-radius: var(--nt-radius-s);
}

.sn--stacked {
  flex-direction: column;
  align-items: flex-start;
  gap: 0.12em;
}

.sn--click {
  cursor: pointer;
}

/* hover 反馈对齐 Nt* 语言：1px 同色下划，禁 glow。 */
.sn--click:hover .sn__name,
.sn--click:hover .sn__code {
  text-decoration: underline;
  text-decoration-thickness: 1px;
  text-underline-offset: 0.18em;
}

.sn--click:focus-visible {
  outline: none;
  box-shadow: 0 0 0 2px var(--nt-focus-ring);
}

.sn__name {
  font-family: var(--nt-font-sans);
  color: var(--nt-text-1);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.sn--stacked .sn__name {
  font-weight: 500;
}

.sn--noname .sn__name {
  color: var(--nt-text-3);
}

.sn__code {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  font-size: 0.92em;
  color: var(--nt-text-3);
  white-space: nowrap;
}

/* code 模式（豁免位）：代码是唯一内容，回到整倍字号、前进一档色。 */
.sn--code .sn__code {
  font-size: 1em;
  color: var(--nt-text-2);
}
</style>
