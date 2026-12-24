<script setup lang="ts">
/**
 * AlertCenter：极端行情全屏模态锁 + 未复位 Kill Switch 持久警示条。
 * - 触发源：risk.killActive（kill switch / 熔断 / 模式切换 10s 轮询）+ WS alert 主题
 *   level=critical 的帧（killswitch/breaker/reject_rate/order_unknown）；
 * - L4 KillSwitch Esc 锁定：单按 Esc 绝不静默放行未确认的 Kill Switch 模态锁，
 *   必须显式点击确认或输入 `CONFIRM` 复位；确认模态后只要 risk.killActive 仍为真，
 *   顶部持久渲染未复位警示条并提供内联 `CONFIRM` 复位；
 * - 无障碍：Tab 焦点循环陷阱（focus trap）、时间去重、修复静音按钮三元分支。
 */
import { computed, getCurrentInstance, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { useAuthStore } from '@/stores/auth'
import { useRiskStore } from '@/stores/risk'
import { useSettingsStore } from '@/stores/settings'
import { useOverlay } from '@/ui/useOverlay'
import { startAlarm, stopAlarm } from '@/utils/sound'
import { clock, messageOf, pick } from '@/utils/format'
import { onPush } from '@/ws/hub'
import { getWorkbench } from './inject'

const DETAIL_PANEL: Record<string, string> = {
  killswitch: 'risk-chain',
  breaker: 'risk-chain',
  reject_rate: 'risk-report',
  order_unknown: 'trade-bar',
  mode: 'risk-report',
  param: 'risk-report',
}

interface AlertEvent {
  id: number
  kind: string
  source: string
  title: string
  body: string
  at: string
}

interface ExtraAlert {
  id: string
  kind?: string
  source?: string
  title: string
  body: string
  at: string
}

const props = withDefaults(
  defineProps<{
    extra?: ExtraAlert | null
    workspaceMode?: 'cockpit' | 'dock'
  }>(),
  { extra: null, workspaceMode: 'cockpit' },
)

const emit = defineEmits<{
  (e: 'navigate-detail', payload: { kind: string; panelId: string }): void
}>()

const instance = getCurrentInstance()
const auth = useAuthStore()
const risk = useRiskStore()
const settings = useSettingsStore()

let seq = 0
const queue = ref<AlertEvent[]>([])
const current = computed<AlertEvent | null>(() => queue.value[0] ?? null)
const isKillSwitchModal = computed(() => current.value?.kind === 'killswitch')

/** 防重入：risk 状态每次 refresh 都是同一个 killActive，只在跳变时入队。 */
let killSeen = false
let previousFocus: HTMLElement | null = null

const sheetRef = ref<HTMLElement | null>(null)
const ackBtnRef = ref<HTMLButtonElement | null>(null)
const escLockHint = ref('')
const muted = ref(false)
const ringing = ref(false)

/** 内联 CONFIRM 复位态（模态内与持久横幅共用校验逻辑）。 */
const resetInput = ref('')
const bannerResetOpen = ref(false)
const resetting = ref(false)
const resetError = ref('')
const canConfirmReset = computed(() => resetInput.value.trim() === 'CONFIRM' && !resetting.value && !auth.isViewer())

const overlay = useOverlay(() => onEsc())

function onEsc() {
  if (isKillSwitchModal.value) {
    escLockHint.value = 'Kill Switch 锁定期间不可按 Esc 静默跳过，请明确确认或输入 CONFIRM 复位。'
    ackBtnRef.value?.focus()
    return
  }
  acknowledge()
}

function push(kind: string, source: string, title: string, body: string, at: string) {
  queue.value.push({ id: ++seq, kind, source, title, body, at })
  escLockHint.value = ''
  if (!overlay.visible.value) {
    previousFocus = document.activeElement instanceof HTMLElement ? document.activeElement : null
    overlay.open()
    void nextTick(() => focusFirstInSheet())
  }
}

function onPushMessage(msg: { topic: string; data: unknown }) {
  if (msg.topic !== 'alert' || !msg.data || typeof msg.data !== 'object') return
  const record = msg.data as Record<string, unknown>
  const kind = pick<string>(record, 'kind', 'type') || ''
  if (kind !== 'killswitch' && kind !== 'breaker' && kind !== 'reject_rate' && kind !== 'order_unknown') return
  const level = pick<string>(record, 'level', 'severity') || ''
  if (level && level !== 'critical') return
  if (kind === 'killswitch') return
  const account = pick<string>(record, 'account_type', 'accountType') || ''
  const source = pick<string>(record, 'source') || 'risk'
  const at = pick<string>(record, 'at', 'time') || new Date().toISOString()
  push(kind, account ? `${source} · ${account}` : source, titleOf(kind), bodyCopy(record, kind), at)
}

function titleOf(kind: string): string {
  switch (kind) {
    case 'killswitch':
      return 'Kill Switch 已触发'
    case 'breaker':
      return '熔断已锁存'
    case 'reject_rate':
      return '拦截率预警'
    case 'order_unknown':
      return '委托状态未知'
    case 'mode':
      return '模式已切换'
    case 'param':
      return '风控参数变更'
    default:
      return '风控预警'
  }
}

/** §8.2 正文去重：时间字段统一由底部 .ac-meta 展示，不再在正文末尾重复拼接 clock(at)。 */
function bodyCopy(record: Record<string, unknown>, kind: string): string {
  const object = pick<string>(record, 'symbol', 'code') || '系统'
  const event = titleOf(kind)
  const condition = pick<string>(record, 'message', 'reason') || '触发风控预警'
  return [object, event, condition].join(' · ')
}

watch(
  () => risk.killActive,
  (active) => {
    if (active && !killSeen) {
      killSeen = true
      resetInput.value = ''
      resetError.value = ''
      bannerResetOpen.value = false
      push(
        'killswitch',
        risk.killSource || 'risk',
        'Kill Switch 已触发',
        risk.killReason || '停止新开仓',
        risk.killAt || new Date().toISOString(),
      )
    } else if (!active) {
      killSeen = false
      resetInput.value = ''
      resetError.value = ''
      bannerResetOpen.value = false
      // 急停已解除：若队首是已过时的 killswitch 锁，自动出队释放。
      if (queue.value[0]?.kind === 'killswitch') {
        acknowledge()
      }
    }
  },
  { immediate: true },
)

watch(
  () => props.extra?.id,
  (id) => {
    const item = props.extra
    if (!id || !item) return
    push(item.kind || 'silence', item.source || 'monitor', item.title, item.body, item.at)
  },
)

watch(current, (item) => {
  escLockHint.value = ''
  if (item && settings.sound && !muted.value) {
    ringing.value = startAlarm()
  } else {
    stopAlarm()
    ringing.value = false
  }
  if (item) void nextTick(() => focusFirstInSheet())
})

watch(
  () => [settings.sound, muted.value],
  () => {
    if (current.value && settings.sound && !muted.value) {
      ringing.value = startAlarm()
    } else {
      stopAlarm()
      ringing.value = false
    }
  },
)

const muteLabel = computed(() => {
  if (muted.value) return '取消静音'
  return ringing.value ? '静音警报' : '暂停提示音'
})

const showPersistentKillBanner = computed(
  () => risk.killActive && !(overlay.visible.value && current.value?.kind === 'killswitch'),
)

function focusableNodes(): HTMLElement[] {
  const root = sheetRef.value
  if (!root) return []
  return Array.from(
    root.querySelectorAll<HTMLElement>(
      'button:not(:disabled), input:not(:disabled), select:not(:disabled), textarea:not(:disabled), [tabindex]:not([tabindex="-1"])',
    ),
  )
}

function focusFirstInSheet() {
  if (ackBtnRef.value) {
    ackBtnRef.value.focus()
    return
  }
  focusableNodes()[0]?.focus()
}

function onSheetKeydown(event: KeyboardEvent) {
  if (event.key !== 'Tab') return
  const nodes = focusableNodes()
  if (!nodes.length) return
  const first = nodes[0]!
  const last = nodes[nodes.length - 1]!
  const activeEl = document.activeElement as HTMLElement | null
  if (event.shiftKey) {
    if (!activeEl || activeEl === first || !sheetRef.value?.contains(activeEl)) {
      event.preventDefault()
      last.focus()
    }
  } else if (!activeEl || activeEl === last || !sheetRef.value?.contains(activeEl)) {
    event.preventDefault()
    first.focus()
  }
}

function acknowledge() {
  stopAlarm()
  ringing.value = false
  muted.value = false
  escLockHint.value = ''
  queue.value.shift()
  if (!queue.value.length) {
    overlay.close()
    if (previousFocus && typeof previousFocus.focus === 'function') {
      previousFocus.focus()
    }
    previousFocus = null
  }
}

async function submitKillReset() {
  if (!canConfirmReset.value) return
  resetting.value = true
  resetError.value = ''
  try {
    await risk.reset({
      operator: auth.operatorName,
      reason: 'AlertCenter 内联 CONFIRM 复位急停',
    })
    resetInput.value = ''
    bannerResetOpen.value = false
  } catch (err) {
    resetError.value = messageOf(err)
  } finally {
    resetting.value = false
  }
}

/** 去看详情：先解除模态锁再模式感知导航，避免 overlay 盖住目标。 */
function goDetail() {
  const item = current.value
  const panelId = item ? DETAIL_PANEL[item.kind] : undefined
  acknowledge()
  if (!item || !panelId) return
  if (instance?.vnode.props?.onNavigateDetail) {
    emit('navigate-detail', { kind: item.kind, panelId })
    return
  }
  getWorkbench()?.openPanel(panelId)
}

const offPush = onPush(onPushMessage)

onBeforeUnmount(() => {
  offPush()
  stopAlarm()
})
</script>

<template>
  <Teleport to="body">
    <!-- 未复位 Kill Switch 持久警示条：模态确认后依然常驻，直到真正完成 CONFIRM 复位 -->
    <div
      v-if="showPersistentKillBanner"
      class="ac-banner"
      role="alert"
      aria-live="assertive"
    >
      <div class="ac-banner__info">
        <span class="ac-banner__tag">KILL SWITCH 未复位</span>
        <span class="ac-banner__reason">{{ risk.killReason || '已停止新开仓' }}</span>
        <span v-if="risk.killAt" class="ac-banner__time">{{ clock(risk.killAt) }}</span>
      </div>
      <div v-if="!auth.isViewer()" class="ac-banner__controls">
        <template v-if="bannerResetOpen">
          <input
            v-model="resetInput"
            type="text"
            class="ac-confirm-input"
            placeholder="输入 CONFIRM"
            aria-label="输入 CONFIRM 以复位急停"
            @keydown.enter="submitKillReset"
          />
          <button
            type="button"
            class="ac-reset-btn"
            :disabled="!canConfirmReset"
            @click="submitKillReset"
          >
            {{ resetting ? '复位中…' : '确认复位' }}
          </button>
          <button type="button" class="ac-banner-link" @click="bannerResetOpen = false; resetInput = ''; resetError = ''">
            收起
          </button>
        </template>
        <button v-else type="button" class="ac-reset-btn" @click="bannerResetOpen = true">
          复位急停
        </button>
        <span v-if="resetError" class="ac-reset-err">{{ resetError }}</span>
      </div>
    </div>

    <!-- 全屏极端预警模态锁 -->
    <div
      v-if="overlay.visible.value && current"
      class="ac-mask"
      :style="{ zIndex: overlay.zIndex.value }"
      role="alertdialog"
      aria-modal="true"
      aria-live="assertive"
      aria-label="极端行情预警"
    >
      <div ref="sheetRef" class="ac-sheet" @keydown="onSheetKeydown">
        <p class="ac-eyebrow">极端预警 · {{ current.kind }}</p>
        <h2 class="ac-title">{{ current.title }}</h2>
        <p class="ac-body">{{ current.body }}</p>
        <dl class="ac-meta">
          <div>
            <dt>来源</dt>
            <dd>{{ current.source }}</dd>
          </div>
          <div>
            <dt>时间</dt>
            <dd>{{ clock(current.at) }}</dd>
          </div>
          <div v-if="queue.length > 1">
            <dt>队列</dt>
            <dd>还有 {{ queue.length - 1 }} 条</dd>
          </div>
        </dl>

        <p v-if="escLockHint" class="ac-lock-hint" role="status">{{ escLockHint }}</p>

        <!-- Kill Switch 专属内联 CONFIRM 复位区 -->
        <div v-if="isKillSwitchModal && !auth.isViewer()" class="ac-inline-reset">
          <label class="ac-inline-reset__label" for="ac-modal-confirm">人工核验后输入 CONFIRM 立即复位：</label>
          <div class="ac-inline-reset__row">
            <input
              id="ac-modal-confirm"
              v-model="resetInput"
              type="text"
              class="ac-confirm-input"
              placeholder="输入 CONFIRM"
              @keydown.enter="submitKillReset"
            />
            <button
              type="button"
              class="ac-reset-btn"
              :disabled="!canConfirmReset"
              @click="submitKillReset"
            >
              {{ resetting ? '复位中…' : '复位急停' }}
            </button>
          </div>
          <p v-if="resetError" class="ac-reset-err">{{ resetError }}</p>
        </div>

        <div class="ac-actions">
          <button
            v-if="DETAIL_PANEL[current.kind]"
            type="button"
            class="ac-mute"
            @click="goDetail"
          >
            去看详情
          </button>
          <button v-if="settings.sound" type="button" class="ac-mute" @click="muted = !muted">
            {{ muteLabel }}
          </button>
          <button ref="ackBtnRef" type="button" class="ac-ack" @click="acknowledge">
            {{ isKillSwitchModal ? '已知晓（保持急停锁定）' : '已知晓，解除锁定' }}
          </button>
        </div>
      </div>
    </div>
  </Teleport>
</template>

<style scoped>
.ac-banner {
  position: fixed;
  top: var(--nt-topbar-h, 44px);
  left: var(--nt-rail-w, 64px);
  right: 0;
  z-index: 75;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  min-height: 36px;
  padding: 4px 12px;
  background: var(--nt-bg-1);
  border-top: 2px solid var(--nt-danger);
  border-bottom: 1px solid var(--nt-danger);
  box-shadow: var(--nt-shadow-depth);
}

.ac-banner__info {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  flex-wrap: nowrap;
}

.ac-banner__tag {
  flex-shrink: 0;
  padding: 2px 8px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-danger);
  color: var(--nt-on-danger);
  font-family: var(--nt-font-mono);
  font-size: var(--nt-fs-micro);
  font-weight: 700;
}

.ac-banner__reason {
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-1);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.ac-banner__time {
  flex-shrink: 0;
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.ac-banner__controls {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-shrink: 0;
}

.ac-banner-link {
  padding: 4px 8px;
  border: none;
  background: transparent;
  color: var(--nt-text-2);
  font-size: var(--nt-fs-caption);
  cursor: pointer;
}

.ac-banner-link:hover {
  color: var(--nt-text-0);
}

.ac-confirm-input {
  width: 132px;
  height: 28px;
  padding: 0 8px;
  border: 1px solid var(--nt-border-2);
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-0);
  color: var(--nt-text-1);
  font-family: var(--nt-font-mono);
  font-size: var(--nt-fs-caption);
}

.ac-confirm-input:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 1px;
}

.ac-reset-btn {
  height: 28px;
  padding: 0 12px;
  border: 1px solid var(--nt-danger);
  border-radius: var(--nt-radius-s);
  background: var(--nt-danger-soft);
  color: var(--nt-danger);
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  white-space: nowrap;
  cursor: pointer;
}

.ac-reset-btn:disabled {
  opacity: 0.45;
  cursor: not-allowed;
}

.ac-reset-err {
  margin: 0;
  font-size: var(--nt-fs-micro);
  color: var(--nt-danger);
}

.ac-mask {
  position: fixed;
  inset: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 24px;
  background: color-mix(in srgb, var(--nt-danger) 6%, var(--nt-scrim));
}

.ac-sheet {
  width: min(540px, 100%);
  padding: 24px;
  background: var(--nt-overlay-bg);
  border: 1px solid var(--nt-danger);
  border-radius: var(--nt-radius-l);
  box-shadow:
    var(--nt-edge-light),
    var(--nt-glow-danger),
    var(--nt-shadow-depth);
  -webkit-backdrop-filter: var(--nt-overlay-filter);
  backdrop-filter: var(--nt-overlay-filter);
  animation: ac-pulse 1.6s ease-in-out 3;
}

@keyframes ac-pulse {
  0%,
  100% {
    border-color: var(--nt-danger);
  }
  50% {
    border-color: color-mix(in srgb, var(--nt-danger) 35%, transparent);
  }
}

.ac-eyebrow {
  margin: 0 0 8px;
  font-size: var(--nt-fs-caption);
  letter-spacing: 0.12em;
  color: var(--nt-danger);
  font-family: var(--nt-font-mono);
}

.ac-title {
  margin: 0 0 12px;
  font-size: var(--nt-fs-hero);
  font-weight: 700;
  line-height: 1.2;
  color: var(--nt-text-1);
}

.ac-body {
  margin: 0 0 16px;
  max-width: 72ch;
  font-size: var(--nt-fs-title);
  line-height: 1.6;
  color: var(--nt-text-1);
  white-space: pre-wrap;
  text-wrap: pretty;
}

.ac-meta {
  display: flex;
  flex-wrap: wrap;
  gap: 8px 24px;
  margin: 0 0 16px;
}

.ac-meta div {
  display: flex;
  gap: 8px;
}

.ac-meta dt {
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.ac-meta dd {
  margin: 0;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
  font-family: var(--nt-font-mono);
}

.ac-lock-hint {
  margin: 0 0 12px;
  padding: 8px 12px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-warn-soft);
  color: var(--nt-warn);
  font-size: var(--nt-fs-caption);
}

.ac-inline-reset {
  display: flex;
  flex-direction: column;
  gap: 8px;
  margin-bottom: 16px;
  padding: 12px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  background: var(--nt-data-inset);
}

.ac-inline-reset__label {
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
}

.ac-inline-reset__row {
  display: flex;
  align-items: center;
  gap: 8px;
}

.ac-actions {
  display: flex;
  justify-content: flex-end;
  gap: 12px;
  flex-wrap: wrap;
}

.ac-mute {
  padding: 8px 16px;
  font-size: var(--nt-fs-panel);
  color: var(--nt-text-2);
  background: transparent;
  border: 1px solid var(--nt-border-2);
  border-radius: var(--nt-radius-s);
  cursor: pointer;
}

.ac-mute:focus-visible,
.ac-ack:focus-visible,
.ac-reset-btn:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.ac-ack {
  padding: 8px 20px;
  min-height: 44px;
  font-size: var(--nt-fs-panel);
  font-weight: 600;
  color: var(--nt-on-danger);
  background: var(--nt-danger);
  border: none;
  border-radius: var(--nt-radius-s);
  cursor: pointer;
}

.ac-ack:hover {
  box-shadow: var(--nt-glow-danger);
}

:global(:root[data-motion='reduced']) .ac-sheet,
:global(:root[data-visual-quality='eco']) .ac-sheet {
  animation: none;
}
</style>
