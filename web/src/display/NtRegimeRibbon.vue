<script setup lang="ts">
/**
 * 全局单行双脉冲顶栏带（曜石 Obsidian，32px 高度，flex-wrap: nowrap，W1-T3 升级）：
 * - 根元素采用 <section>（消除与顶栏 CommandBar 重复的 <header> 地标）；
 * - 跨资产背离告警弹层 Teleport 至宿主 ownerDocument.body，支持视口边缘翻转钳位 + Esc 退出；
 * - 支持 disabled / killLocked / l2Locked / l3Locked 权限与安全锁定 props；
 * - 宏观总仓位滑块 step="1" 保持 1% 精度对齐；
 * - 1280px 紧凑视口无静默裁剪响应收拢；
 * - 严守「没取到 ≠ 0」、零裸色、data-motion='reduced' / eco 自动停脉冲；纯展示件（禁引 store/router）。
 */
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import type { AutonomyLevel } from '@/api/hitl'
import type { CrossAssetAlert, OverlayState, RegimeStage } from '@/api/regime'
import { SENTIMENT_STAGES, clock, phaseName } from '@/utils/format'
import NtTerm from './NtTerm.vue'
import NtBadge, { type BadgeTone } from '@/ui/NtBadge.vue'
import NtHint from '@/ui/NtHint.vue'
import NtMissing from '@/ui/NtMissing.vue'
import { useOverlay } from '@/ui/useOverlay'

const AUTONOMY_LEVELS: readonly AutonomyLevel[] = ['L0', 'L1', 'L2', 'L3']

const STAGE_TONES: Record<string, BadgeTone> = {
  ICE: 'down',
  RECOVER: 'accent',
  WARM: 'up',
  HOT: 'warn',
  FADE: 'danger',
}

const props = withDefaults(
  defineProps<{
    /** 内盘 5 态（ice/recover/warm/hot/fade，兼容大写与中文）。 */
    stage?: RegimeStage | string | null
    /** 兼容旧版 phase 别名。 */
    phase?: string
    /** 外盘 Overlay 3 态（normal / risk_off / crisis_shock）。 */
    overlayState?: OverlayState | string | null
    /** 情绪温度（0–100）；缺失传 null。 */
    emotionTemp?: number | null
    /** 5 日情绪温度变化 Δ5；缺失传 null。 */
    delta5?: number | null
    /** 风格剪刀差（沪深300 − 中证2000，小数比率如 0.018 → +1.8%）；缺失传 null。 */
    styleScissors?: number | null
    /** 外围 GRAI Z-Score；缺失传 null。 */
    graiZscore?: number | null
    /** 离岸中国 Z-Score（弹层展示辅助）。 */
    cnOffshoreZscore?: number | null
    /** 跨资产相关性断裂告警清单。 */
    crossAssetAlerts?: CrossAssetAlert[]
    /** L0–L3 自主协同等级。 */
    autonomyLevel?: AutonomyLevel | '' | null
    /** 宏观总仓位上限（0–1，例如 0.65 表示 65%）；缺失传 null。 */
    macroMaxPos?: number | null
    /** 兼容 suggestedMaxPos / positionScale。 */
    suggestedMaxPos?: number | null
    /** 离线态。 */
    offline?: boolean
    /** 陈旧快照态。 */
    stale?: boolean
    /** 数据就绪标志；false 时视为离线/未取到。 */
    ready?: boolean
    /** 快照时间 ISO 字符串。 */
    asOf?: string
    /** 自主等级或仓位保存中。 */
    savingAutonomy?: boolean
    /** 禁用右侧交互控件。 */
    disabled?: boolean
    /** 急停锁定（L4 KillSwitch 触发）：锁死自主档位切换与仓位滑块。 */
    killLocked?: boolean
    /** 锁定 L2 半自动协同升级（例如成熟度/准入未达标）。 */
    l2Locked?: boolean
    /** 锁定 L3 托管执行升级（例如实盘准入闸门未通过）。 */
    l3Locked?: boolean
  }>(),
  {
    stage: '',
    phase: '',
    overlayState: '',
    emotionTemp: null,
    delta5: null,
    styleScissors: null,
    graiZscore: null,
    cnOffshoreZscore: null,
    crossAssetAlerts: () => [],
    autonomyLevel: null,
    macroMaxPos: null,
    suggestedMaxPos: null,
    offline: false,
    stale: false,
    ready: true,
    asOf: '',
    savingAutonomy: false,
    disabled: false,
    killLocked: false,
    l2Locked: false,
    l3Locked: false,
  },
)

const emit = defineEmits<{
  (e: 'update:autonomyLevel', level: AutonomyLevel): void
  (e: 'change-autonomy', level: AutonomyLevel): void
  (e: 'update:macroMaxPos', value: number): void
  (e: 'change-macro-pos', value: number): void
  (e: 'select-alert', alert: CrossAssetAlert): void
}>()

const VIEWPORT_PAD = 8
const POPOVER_W = 300
const POPOVER_GAP = 8

const popoverHost = ref<HTMLElement | null>(null)
const popoverEl = ref<HTMLElement | null>(null)
const alertTriggerEl = ref<HTMLButtonElement | null>(null)
const pinnedPopover = ref(false)
const hoverPopover = ref(false)
const popX = ref(VIEWPORT_PAD)
const popY = ref(VIEWPORT_PAD)
let hoverCloseTimer: ReturnType<typeof setTimeout> | null = null

const teleportTarget = computed<HTMLElement | string>(() => popoverHost.value?.ownerDocument?.body ?? 'body')

const alertOverlay = useOverlay(() => {
  closePopover(true)
})

const popoverOpen = computed(() => alertOverlay.visible.value && props.crossAssetAlerts.length > 0)

function updatePopoverPos() {
  const trigger = alertTriggerEl.value ?? popoverHost.value
  if (!trigger) return
  const doc = trigger.ownerDocument || document
  const win = doc.defaultView ?? (typeof window !== 'undefined' ? window : null)
  const vw = win?.innerWidth ?? 1280
  const vh = win?.innerHeight ?? 720
  const rect = trigger.getBoundingClientRect()
  const pRect = popoverEl.value?.getBoundingClientRect()
  const w = pRect && pRect.width > 0 ? pRect.width : POPOVER_W
  const h = pRect && pRect.height > 0 ? pRect.height : 180

  const rawLeft = rect.left + rect.width / 2 - w / 2
  const maxLeft = Math.max(VIEWPORT_PAD, vw - w - VIEWPORT_PAD)
  popX.value = Math.round(Math.min(maxLeft, Math.max(VIEWPORT_PAD, rawLeft)))

  const belowTop = rect.bottom + POPOVER_GAP
  const aboveTop = rect.top - h - POPOVER_GAP
  const flipUp = belowTop + h > vh - VIEWPORT_PAD && aboveTop >= VIEWPORT_PAD
  const rawTop = flipUp ? aboveTop : belowTop
  const maxTop = Math.max(VIEWPORT_PAD, vh - h - VIEWPORT_PAD)
  popY.value = Math.round(Math.min(maxTop, Math.max(VIEWPORT_PAD, rawTop)))
}

function clearHoverClose() {
  if (hoverCloseTimer) {
    clearTimeout(hoverCloseTimer)
    hoverCloseTimer = null
  }
}

function closePopover(restoreFocus = false) {
  clearHoverClose()
  pinnedPopover.value = false
  hoverPopover.value = false
  alertOverlay.close()
  if (restoreFocus) alertTriggerEl.value?.focus()
}

async function openPopover(pinned: boolean) {
  if (!props.crossAssetAlerts.length) return
  clearHoverClose()
  if (pinned) pinnedPopover.value = true
  else hoverPopover.value = true
  if (!alertOverlay.visible.value) {
    alertOverlay.open({ ownerDocument: popoverHost.value?.ownerDocument ?? null })
  }
  await nextTick()
  updatePopoverPos()
}

function togglePopover() {
  if (!props.crossAssetAlerts.length) return
  if (pinnedPopover.value) closePopover(false)
  else void openPopover(true)
}

function onAlertMouseEnter() {
  void openPopover(false)
}

function onAlertMouseLeave() {
  hoverPopover.value = false
  if (pinnedPopover.value) return
  clearHoverClose()
  hoverCloseTimer = setTimeout(() => {
    hoverCloseTimer = null
    if (!pinnedPopover.value && !hoverPopover.value) alertOverlay.close()
  }, 120)
}

function onPopoverMouseEnter() {
  clearHoverClose()
  hoverPopover.value = true
}

function onPopoverMouseLeave() {
  onAlertMouseLeave()
}

function onWindowPointerDown(ev: PointerEvent) {
  if (!alertOverlay.visible.value) return
  const target = ev.target as Node | null
  if (target && (popoverHost.value?.contains(target) || popoverEl.value?.contains(target))) return
  closePopover(false)
}

onMounted(() => {
  window.addEventListener('pointerdown', onWindowPointerDown)
})

onBeforeUnmount(() => {
  window.removeEventListener('pointerdown', onWindowPointerDown)
  clearHoverClose()
  alertOverlay.close()
})

/* ---------- 内盘状态计算 ---------- */

const isOffline = computed(() => props.offline || !props.ready)

const rawStage = computed(() => String(props.stage || props.phase || '').trim())

const matchedStage = computed(() => {
  if (isOffline.value || !rawStage.value) return null
  const upper = rawStage.value.toUpperCase()
  return SENTIMENT_STAGES.find((s) => s.code === upper || s.label === rawStage.value) ?? null
})

const stageLabel = computed(() => {
  if (!matchedStage.value) {
    if (!rawStage.value || isOffline.value) return null
    const mapped = phaseName(rawStage.value)
    return mapped === '—' ? null : mapped
  }
  return matchedStage.value.label
})

const stageTone = computed<BadgeTone>(() => {
  if (!matchedStage.value) return 'neutral'
  return STAGE_TONES[matchedStage.value.code] ?? 'neutral'
})

const tempText = computed<string | null>(() => {
  if (isOffline.value || props.emotionTemp === null || !Number.isFinite(props.emotionTemp)) return null
  return `${Math.round(props.emotionTemp)}°`
})

const delta5Info = computed<{ arrow: string; text: string; cls: string } | null>(() => {
  if (isOffline.value || props.delta5 === null || !Number.isFinite(props.delta5)) return null
  if (props.delta5 > 0) return { arrow: '▲', text: `+${props.delta5.toFixed(1)}`, cls: 'is-up' }
  if (props.delta5 < 0) return { arrow: '▼', text: props.delta5.toFixed(1), cls: 'is-down' }
  return { arrow: '▸', text: '0.0', cls: 'is-flat' }
})

const scissorsInfo = computed<{ text: string; largePct: number; smallPct: number; cls: string } | null>(() => {
  if (isOffline.value || props.styleScissors === null || !Number.isFinite(props.styleScissors)) return null
  const pct = Math.abs(props.styleScissors) <= 1 ? props.styleScissors * 100 : props.styleScissors
  const clamped = Math.max(-5, Math.min(5, pct))
  const largePct = Math.round(50 + clamped * 8)
  return {
    text: `${pct > 0 ? '+' : ''}${pct.toFixed(1)}%`,
    largePct,
    smallPct: 100 - largePct,
    cls: pct > 0 ? 'is-up' : pct < 0 ? 'is-down' : 'is-flat',
  }
})

/* ---------- 外围 GRAI 与跨资产背离 ---------- */

const graiTone = computed<BadgeTone>(() => {
  const ov = String(props.overlayState || '').toLowerCase()
  if (ov === 'crisis_shock') return 'danger'
  if (ov === 'risk_off') return 'warn'
  if (props.graiZscore === null || !Number.isFinite(props.graiZscore)) return 'neutral'
  if (props.graiZscore <= -2.0) return 'danger'
  if (props.graiZscore <= -1.5) return 'warn'
  if (props.graiZscore >= 1.0) return 'up'
  return 'accent'
})

const graiText = computed<string | null>(() => {
  if (isOffline.value || props.graiZscore === null || !Number.isFinite(props.graiZscore)) return null
  const sign = props.graiZscore > 0 ? '+' : ''
  return `${sign}${props.graiZscore.toFixed(2)}σ`
})

const offshoreInfo = computed<{ text: string; cls: string } | null>(() => {
  if (isOffline.value || props.cnOffshoreZscore === null || !Number.isFinite(props.cnOffshoreZscore)) return null
  const z = props.cnOffshoreZscore
  const sign = z > 0 ? '+' : ''
  return {
    text: `${sign}${z.toFixed(2)}σ`,
    cls: z >= 0.5 ? 'is-up' : z <= -0.5 ? 'is-down' : 'is-flat',
  }
})

const hasCriticalAlert = computed(
  () =>
    String(props.overlayState || '').toLowerCase() === 'crisis_shock' ||
    props.crossAssetAlerts.some((a) => String(a.severity).toLowerCase() === 'critical'),
)

/* ---------- 右侧 L0-L3 与宏观仓位旋钮 ---------- */

const effectivePos = computed<number | null>(() => {
  const v = props.macroMaxPos ?? props.suggestedMaxPos
  if (v === null || v === undefined || !Number.isFinite(v)) return null
  return Math.max(0, Math.min(1, v))
})

const sliderPct = ref<number>(effectivePos.value !== null ? Math.round(effectivePos.value * 100) : 50)
watch(effectivePos, (val) => {
  if (val !== null) sliderPct.value = Math.round(val * 100)
})

const displaySliderValue = computed<number>(() =>
  isOffline.value || effectivePos.value === null ? 0 : sliderPct.value,
)

const sliderTrackStyle = computed<Record<string, string>>(() => ({
  '--nt-slider-pct': `${displaySliderValue.value}%`,
}))

function isLevelDisabled(lv: AutonomyLevel): boolean {
  if (props.disabled || props.savingAutonomy) return true
  if (props.killLocked && lv !== 'L0') return true
  if (props.l2Locked && lv === 'L2') return true
  if (props.l3Locked && lv === 'L3') return true
  return false
}

/** 悬停说明：与后端 hitl_gate 的四档语义一致，写成大白话。 */
const LEVEL_PLAIN: Record<AutonomyLevel, string> = {
  L0: 'L0 只看：只记录信号，不下单',
  L1: 'L1 逐笔确认：模拟盘自动，实盘每一笔都等你确认',
  L2: 'L2 半自动：平时自动，遇到异常停下来等你裁决',
  L3: 'L3 托管：只让少数成熟策略在总仓上限内自动交易',
}

function levelTitle(lv: AutonomyLevel): string | undefined {
  if (props.killLocked && lv !== 'L0') return '急停锁生效中，请先解除急停再切换自主档位'
  if (props.l2Locked && lv === 'L2') return 'L2 半自动协同当前已锁定'
  if (props.l3Locked && lv === 'L3') return 'L3 托管执行需满足准入条件后解锁'
  return LEVEL_PLAIN[lv]
}

function onPickLevel(lv: AutonomyLevel) {
  if (isLevelDisabled(lv)) return
  emit('update:autonomyLevel', lv)
  emit('change-autonomy', lv)
}

function onSliderInput(ev: Event) {
  if (props.disabled || props.savingAutonomy || props.killLocked || isOffline.value) return
  const raw = Number((ev.target as HTMLInputElement).value)
  if (!Number.isFinite(raw)) return
  sliderPct.value = raw
  const normalized = Math.round(raw) / 100
  emit('update:macroMaxPos', normalized)
  emit('change-macro-pos', normalized)
}

const offlineReason = computed(() => {
  if (props.offline || !props.ready) return '离线'
  if (props.stale) return props.asOf ? `陈旧 ${clock(props.asOf)}` : '陈旧'
  return ''
})
</script>

<template>
  <section class="nt-ribbon" aria-label="双轴市场脉冲与协同顶栏">
    <!-- Left: A股情绪前缀章 + 内盘五态 + 情绪温度 + Δ5 + 风格剪刀差 -->
    <div class="nt-ribbon__section nt-ribbon__left">
      <div class="nt-ribbon__group" aria-label="A股内盘情绪">
        <span class="nt-ribbon__zone-tag"><NtTerm term="情绪阶段" placement="bottom" passive>A股情绪</NtTerm></span>
        <NtBadge v-if="stageLabel" :tone="stageTone" dot>{{ stageLabel }}期</NtBadge>
        <NtMissing v-else label="—" :reason="isOffline ? '' : '无快照'" />

        <span class="nt-ribbon__metric mono" title="内盘情绪温度">
          <span class="nt-ribbon__k">温度</span>
          <strong v-if="tempText !== null" class="nt-ribbon__v">{{ tempText }}</strong>
          <NtMissing v-else label="—" />
        </span>

        <span class="nt-ribbon__metric mono" title="情绪温度比 5 个交易日前升了多少（Δ5）">
          <span class="nt-ribbon__k">Δ5</span>
          <span v-if="delta5Info" class="nt-ribbon__delta" :class="delta5Info.cls">
            {{ delta5Info.arrow }}{{ delta5Info.text }}
          </span>
          <NtMissing v-else label="—" />
        </span>
      </div>

      <span class="nt-ribbon__sep" aria-hidden="true" />

      <div class="nt-ribbon__scissors">
        <span class="nt-ribbon__k"><NtTerm term="剪刀差" placement="bottom" passive /></span>
        <template v-if="scissorsInfo">
          <span class="nt-ribbon__sc-bar" aria-hidden="true">
            <i class="sc-lg" :style="{ width: `${scissorsInfo.largePct}%` }" />
            <i class="sc-sm" :style="{ width: `${scissorsInfo.smallPct}%` }" />
          </span>
          <span class="nt-ribbon__sc-val mono" :class="scissorsInfo.cls">{{ scissorsInfo.text }}</span>
        </template>
        <NtMissing v-else label="—" />
      </div>
    </div>

    <span class="nt-ribbon__zone-divider" aria-hidden="true" />

    <!-- Center: 外围脉冲三芯片（外围 GRAI · 离岸 CNH/A50 · 跨资产背离） -->
    <div class="nt-ribbon__section nt-ribbon__center" aria-label="外围脉冲与跨资产背离">
      <div class="nt-ribbon__grai">
        <span class="nt-ribbon__k">外围</span>
        <NtBadge :tone="graiTone">
          <span class="mono">GRAI {{ graiText ?? '—' }}</span>
        </NtBadge>
        <NtHint
          placement="bottom"
          text="外围全球风险偏好指数（GRAI）20/60日波动标准化 Z-Score；低于 -1.5σ 触发 Risk_Off，极端冲击触发 Crisis_Shock 降仓。"
        />
      </div>

      <span class="nt-ribbon__sep" aria-hidden="true" />

      <span class="nt-ribbon__metric mono">
        <span class="nt-ribbon__k nt-ribbon__k--offshore"><NtTerm term="离岸中国" placement="bottom" passive>离岸 CNH/A50</NtTerm></span>
        <strong v-if="offshoreInfo" class="nt-ribbon__v" :class="offshoreInfo.cls">{{ offshoreInfo.text }}</strong>
        <NtMissing v-else label="—" />
      </span>

      <span class="nt-ribbon__sep" aria-hidden="true" />

      <div
        v-if="crossAssetAlerts.length > 0 && !isOffline"
        ref="popoverHost"
        class="nt-ribbon__alert-host"
        @mouseenter="onAlertMouseEnter"
        @mouseleave="onAlertMouseLeave"
      >
        <button
          ref="alertTriggerEl"
          type="button"
          class="nt-ribbon__alert-chip"
          :class="{ 'is-critical': hasCriticalAlert }"
          :aria-expanded="popoverOpen"
          aria-haspopup="dialog"
          @click="togglePopover"
        >
          <span class="nt-ribbon__pulse-dot" aria-hidden="true" />
          <span class="nt-ribbon__alert-text">跨资产背离</span>
          <span class="nt-ribbon__alert-cnt mono">({{ crossAssetAlerts.length }})</span>
        </button>

        <Teleport :to="teleportTarget">
          <div
            v-if="popoverOpen"
            ref="popoverEl"
            class="nt-ribbon__popover"
            role="dialog"
            aria-label="跨资产背离告警详情"
            :style="{ left: `${popX}px`, top: `${popY}px`, zIndex: alertOverlay.zIndex.value }"
            @mouseenter="onPopoverMouseEnter"
            @mouseleave="onPopoverMouseLeave"
          >
            <div class="nt-ribbon__pop-head">
              <span class="nt-ribbon__pop-title">跨资产相关性断裂告警</span>
              <span v-if="cnOffshoreZscore !== null" class="nt-ribbon__pop-sub mono">
                离岸中国 {{ cnOffshoreZscore > 0 ? '+' : '' }}{{ cnOffshoreZscore.toFixed(2) }}σ
              </span>
            </div>
            <ul class="nt-ribbon__pop-list">
              <li v-for="al in crossAssetAlerts" :key="al.code || al.title">
                <button type="button" class="nt-ribbon__pop-item" @click="emit('select-alert', al)">
                  <div class="nt-ribbon__pop-row">
                    <NtBadge :tone="String(al.severity).toLowerCase() === 'critical' ? 'danger' : 'warn'">
                      {{ String(al.severity).toLowerCase() === 'critical' ? '高危' : '警戒' }}
                    </NtBadge>
                    <strong class="nt-ribbon__pop-name">{{ al.title }}</strong>
                  </div>
                  <p v-if="al.implication" class="nt-ribbon__pop-imp">{{ al.implication }}</p>
                </button>
              </li>
            </ul>
          </div>
        </Teleport>
      </div>

      <span v-else class="nt-ribbon__div-status">
        <span class="nt-ribbon__k"><NtTerm term="跨资产背离" placement="bottom" passive /></span>
        <span v-if="!isOffline" class="nt-ribbon__div-ok">正常</span>
        <NtMissing v-else label="—" />
      </span>
    </div>

    <span class="nt-ribbon__zone-divider" aria-hidden="true" />

    <!-- Right: L0-L3 自主协同切换 + 宏观总仓位精密滑块 + 离线/陈旧缺失指示 -->
    <div class="nt-ribbon__section nt-ribbon__right">
      <div class="nt-ribbon__autonomy" role="radiogroup" aria-label="自主协同等级 L0至L3">
        <button
          v-for="lv in AUTONOMY_LEVELS"
          :key="lv"
          type="button"
          role="radio"
          class="nt-ribbon__lv mono"
          :class="{ on: autonomyLevel === lv, 'is-locked': isLevelDisabled(lv) && !disabled && !savingAutonomy }"
          :aria-checked="autonomyLevel === lv"
          :disabled="isLevelDisabled(lv)"
          :title="levelTitle(lv)"
          @click="onPickLevel(lv)"
        >
          {{ lv }}
        </button>
      </div>

      <span class="nt-ribbon__sep" aria-hidden="true" />

      <label class="nt-ribbon__knob">
        <span class="nt-ribbon__k"><NtTerm term="总仓" placement="bottom" passive /></span>
        <input
          type="range"
          min="0"
          max="100"
          step="1"
          class="nt-slider nt-ribbon__slider"
          :style="sliderTrackStyle"
          :value="displaySliderValue"
          :disabled="disabled || savingAutonomy || killLocked || isOffline"
          aria-label="宏观总仓位上限"
          @input="onSliderInput"
        />
        <span
          class="nt-ribbon__pos-pill mono"
          :class="{ 'is-missing': isOffline || effectivePos === null }"
        >
          <template v-if="!isOffline && effectivePos !== null">{{ Math.round(effectivePos * 100) }}%</template>
          <NtMissing v-else label="—" />
        </span>
      </label>

      <span v-if="isOffline || stale" class="nt-ribbon__stale" aria-live="polite">
        <NtMissing label="—" :reason="offlineReason" />
      </span>
    </div>
  </section>
</template>

<style scoped>
.nt-ribbon {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: nowrap;
  gap: 8px;
  height: 32px;
  min-height: 32px;
  max-height: 32px;
  padding: 0 12px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-bg);
  color: var(--nt-text-1);
  font-size: var(--nt-fs-caption);
  white-space: nowrap;
}

.nt-ribbon__section {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex-wrap: nowrap;
  min-width: 0;
}

.nt-ribbon__left {
  flex: 0 1 auto;
}

.nt-ribbon__center {
  flex: 1 1 auto;
  justify-content: center;
  gap: 8px;
}

.nt-ribbon__right {
  flex: 0 0 auto;
}

.nt-ribbon__zone-tag {
  display: inline-flex;
  align-items: center;
  height: 20px;
  padding: 0 6px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-bg-2);
  color: var(--nt-text-2);
  font-size: var(--nt-fs-micro);
  font-weight: 600;
  letter-spacing: 0.02em;
  flex-shrink: 0;
}

.nt-ribbon__zone-divider {
  width: 1px;
  height: 16px;
  background: var(--nt-border-1);
  flex-shrink: 0;
}

.nt-ribbon__group {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex-wrap: nowrap;
}

.nt-ribbon__metric {
  display: inline-flex;
  align-items: baseline;
  gap: 4px;
  white-space: nowrap;
}

.nt-ribbon__k {
  font-family: var(--nt-font-sans);
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  white-space: nowrap;
}

.nt-ribbon__v {
  font-weight: 600;
  color: var(--nt-text-1);
}

.nt-ribbon__delta {
  font-weight: 600;
}

.nt-ribbon__v.is-up,
.nt-ribbon__delta.is-up,
.nt-ribbon__sc-val.is-up {
  color: var(--nt-up);
}

.nt-ribbon__v.is-down,
.nt-ribbon__delta.is-down,
.nt-ribbon__sc-val.is-down {
  color: var(--nt-down);
}

.nt-ribbon__v.is-flat,
.nt-ribbon__delta.is-flat,
.nt-ribbon__sc-val.is-flat {
  color: var(--nt-text-2);
}

.nt-ribbon__div-status {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  white-space: nowrap;
  flex-shrink: 0;
}

.nt-ribbon__div-ok {
  padding: 1px 6px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-success-soft);
  color: var(--nt-success);
  font-size: var(--nt-fs-micro);
  font-weight: 500;
}

.nt-ribbon__sep {
  width: 1px;
  height: 14px;
  background: var(--nt-border-1);
  flex-shrink: 0;
}

.nt-ribbon__scissors {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  flex-shrink: 0;
}

.nt-ribbon__sc-bar {
  display: inline-flex;
  width: 32px;
  height: 5px;
  border-radius: var(--nt-radius-pill);
  overflow: hidden;
  background: var(--nt-bg-3);
}

.sc-lg {
  display: block;
  height: 100%;
  background: var(--nt-accent);
}

.sc-sm {
  display: block;
  height: 100%;
  background: var(--nt-ai);
}

.nt-ribbon__sc-val {
  font-size: var(--nt-fs-micro);
  font-weight: 600;
}

.nt-ribbon__grai {
  display: inline-flex;
  align-items: center;
  gap: 4px;
}

.nt-ribbon__alert-host {
  position: relative;
  display: inline-flex;
  align-items: center;
}

.nt-ribbon__alert-chip {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 22px;
  min-height: 0;
  padding: 0 8px;
  border-radius: var(--nt-radius-pill);
  border: 1px solid color-mix(in srgb, var(--nt-warn) 55%, transparent);
  background: var(--nt-warn-soft);
  color: var(--nt-warn);
  font-size: var(--nt-fs-micro);
  font-weight: 600;
  white-space: nowrap;
  flex-shrink: 0;
  cursor: pointer;
  transition:
    background var(--nt-transition),
    border-color var(--nt-transition);
}

.nt-ribbon__alert-chip.is-critical {
  border-color: color-mix(in srgb, var(--nt-danger) 60%, transparent);
  background: var(--nt-danger-soft);
  color: var(--nt-danger);
}

.nt-ribbon__alert-chip:focus-visible {
  outline: none;
  box-shadow: 0 0 0 2px var(--nt-focus-ring);
}

.nt-ribbon__pulse-dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: currentColor;
  animation: nt-ribbon-pulse 1.6s ease-in-out infinite;
}

@keyframes nt-ribbon-pulse {
  0%,
  100% {
    opacity: 1;
    transform: scale(1);
  }
  50% {
    opacity: 0.35;
    transform: scale(0.75);
  }
}

:global(:root[data-motion='reduced']) .nt-ribbon__pulse-dot,
:global(:root[data-visual-quality='eco']) .nt-ribbon__pulse-dot {
  animation: none;
}

.nt-ribbon__popover {
  position: fixed;
  width: min(300px, calc(100vw - 16px));
  padding: 12px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-overlay-border);
  background: var(--nt-overlay-bg);
  -webkit-backdrop-filter: var(--nt-overlay-filter);
  backdrop-filter: var(--nt-overlay-filter);
  box-shadow: var(--nt-edge-light), var(--nt-shadow-depth);
  white-space: normal;
}

.nt-ribbon__pop-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding-bottom: 8px;
  border-bottom: 1px solid var(--nt-border-0);
}

.nt-ribbon__pop-title {
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  color: var(--nt-text-1);
}

.nt-ribbon__pop-sub {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.nt-ribbon__pop-list {
  margin: 8px 0 0;
  padding: 0;
  list-style: none;
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.nt-ribbon__pop-item {
  display: flex;
  flex-direction: column;
  gap: 4px;
  width: 100%;
  min-height: 0;
  padding: 6px 8px;
  border: 1px solid var(--nt-border-0);
  border-radius: var(--nt-radius-s);
  background: var(--nt-data-inset);
  color: var(--nt-text-1);
  text-align: left;
  cursor: pointer;
  transition: border-color var(--nt-transition);
}

.nt-ribbon__pop-item:hover {
  border-color: var(--nt-border-2);
}

.nt-ribbon__pop-item:focus-visible {
  outline: none;
  box-shadow: 0 0 0 2px var(--nt-focus-ring);
}

.nt-ribbon__pop-row {
  display: flex;
  align-items: center;
  gap: 6px;
}

.nt-ribbon__pop-name {
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  color: var(--nt-text-1);
}

.nt-ribbon__pop-imp {
  margin: 0;
  font-size: var(--nt-fs-micro);
  line-height: 1.45;
  color: var(--nt-text-2);
}

.nt-ribbon__autonomy {
  display: inline-flex;
  align-items: center;
  gap: 2px;
  padding: 2px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-bg-0);
  flex-shrink: 0;
}

.nt-ribbon__lv {
  min-width: 24px;
  min-height: 0;
  height: 20px;
  padding: 0 6px;
  border: none;
  border-radius: var(--nt-radius-s);
  background: transparent;
  color: var(--nt-text-3);
  font-size: var(--nt-fs-micro);
  font-weight: 600;
  white-space: nowrap;
  flex-shrink: 0;
  cursor: pointer;
  transition:
    background var(--nt-transition),
    color var(--nt-transition);
}

.nt-ribbon__lv:hover:not(:disabled) {
  color: var(--nt-text-1);
}

.nt-ribbon__lv.on {
  background: var(--nt-accent-soft);
  color: var(--nt-accent);
}

.nt-ribbon__lv:focus-visible {
  outline: none;
  box-shadow: 0 0 0 2px var(--nt-focus-ring);
}

.nt-ribbon__lv:disabled {
  opacity: 0.45;
  cursor: not-allowed;
}

.nt-ribbon__knob {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex-shrink: 0;
}

/* 继承 skin-obsidian.css 的 .nt-slider 轨道/滑块头样式，此处仅以更高优先级收紧顶栏带宽度 */
input[type='range'].nt-slider.nt-ribbon__slider {
  width: 72px;
  flex: 0 0 72px;
}

.nt-ribbon__pos-pill {
  display: inline-flex;
  align-items: center;
  justify-content: flex-end;
  min-width: 40px;
  height: 22px;
  padding: 0 6px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-bg-0);
  font-size: var(--nt-fs-micro);
  font-weight: 600;
  color: var(--nt-accent);
}

.nt-ribbon__pos-pill.is-missing {
  justify-content: center;
  color: var(--nt-text-3);
}

.nt-ribbon__stale {
  display: inline-flex;
  align-items: center;
  flex-shrink: 0;
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

/* 1280px 桌面紧凑收拢：压缩间距与辅助条宽，保障单行零裁剪 */
@media (max-width: 1360px) {
  .nt-ribbon {
    gap: 6px;
    padding: 0 8px;
  }

  .nt-ribbon__section,
  .nt-ribbon__group,
  .nt-ribbon__center {
    gap: 4px;
  }

  .nt-ribbon__sc-bar {
    display: none;
  }

  .nt-ribbon__knob {
    gap: 4px;
  }

  input[type='range'].nt-slider.nt-ribbon__slider {
    width: 56px;
    flex: 0 0 56px;
  }
}

@media (max-width: 1279px) {
  .nt-ribbon__zone-tag {
    display: none;
  }

  input[type='range'].nt-slider.nt-ribbon__slider {
    width: 48px;
    flex: 0 0 48px;
  }
}
</style>
