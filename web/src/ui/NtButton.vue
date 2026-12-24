<script setup lang="ts">
import { computed, useAttrs } from 'vue'
import NtIcon from './NtIcon.vue'
import type { IconName } from './icons'

defineOptions({ inheritAttrs: false })

export type ButtonVariant = 'primary' | 'ghost' | 'danger' | 'success' | 'quiet'

const props = withDefaults(
  defineProps<{
    variant?: ButtonVariant
    icon?: IconName | null
    /** lg=主行动档（B3）：单屏唯一主行动（买卖/提交类）才用，非默认放大器。 */
    size?: 'sm' | 'md' | 'lg'
    loading?: boolean
    block?: boolean
    disabled?: boolean
    /** 禁用原因（B3）：禁用时作悬浮说明。禁用钮本身不发指针事件，经外层包裹 span 承载 title——
     *  仅在「禁用且给了原因」时加包裹，既有调用 DOM 结构零变化（golden 定格帧安全）。 */
    disabledReason?: string
    /** 默认 button；表单内主操作传 submit */
    type?: 'button' | 'submit' | 'reset'
  }>(),
  { variant: 'ghost', icon: null, size: 'md', loading: false, block: false, disabled: false, disabledReason: '', type: 'button' },
)

const attrs = useAttrs()
const classes = computed(() => [
  `nt-btn--${props.variant}`,
  {
    'nt-btn--sm': props.size === 'sm',
    'nt-btn--lg': props.size === 'lg',
    'nt-btn--block': props.block,
    'nt-btn--with-icon': Boolean(props.icon || props.loading),
  },
])
/** 禁用且给了原因才包一层：浏览器对被禁用 button 不派发鼠标事件，title 必须挂在包裹物上。 */
const why = computed(() => (props.disabled && props.disabledReason ? props.disabledReason : ''))
</script>

<template>
  <span v-if="why" class="nt-btn-why" :title="why" tabindex="0" :aria-label="why">
    <button v-bind="attrs" :type="props.type" class="nt-btn" :class="classes" disabled>
      <span v-if="props.loading" class="nt-btn__spin" aria-hidden="true" />
      <NtIcon v-else-if="props.icon" :name="props.icon" />
      <span class="nt-btn__label"><slot /></span>
    </button>
  </span>
  <button v-else v-bind="attrs" :type="props.type" class="nt-btn" :class="classes" :disabled="props.loading || props.disabled">
    <span v-if="props.loading" class="nt-btn__spin" aria-hidden="true" />
    <NtIcon v-else-if="props.icon" :name="props.icon" />
    <span class="nt-btn__label"><slot /></span>
  </button>
</template>

<style scoped>
.nt-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
  gap: 8px;
  min-height: var(--nt-ctl-h, 32px);
  padding: 0 12px;
  font-size: var(--nt-fs-body);
  font-weight: var(--nt-btn-weight, 600);
  font-variant-numeric: tabular-nums;
  line-height: 1;
  /* 默认（次操作）颜色走组件令牌：Aether 是冰青柔底，曜石是中性底（theme/skin-obsidian.css） */
  color: var(--nt-btn-fg);
  background: var(--nt-btn-bg);
  border: 1px solid var(--nt-btn-border);
  border-radius: var(--nt-ctl-radius, var(--nt-radius-s));
  white-space: nowrap;
  cursor: pointer;
  transition:
    background-color var(--nt-transition),
    border-color var(--nt-transition),
    color var(--nt-transition),
    box-shadow var(--nt-transition);
}

.nt-btn__label {
  display: inline-flex;
  align-items: center;
  white-space: nowrap;
}

/* 禁用原因包裹（B3）：自身不可点，悬停把原因托给 title；不影响内层按钮布局。 */
.nt-btn-why {
  display: inline-flex;
  flex-shrink: 0;
  cursor: not-allowed;
}

.nt-btn-why:focus-visible {
  outline: none;
  border-radius: var(--nt-ctl-radius, var(--nt-radius-s));
  box-shadow: 0 0 0 2px var(--nt-focus-ring);
}

.nt-btn-why:has(> .nt-btn--block) {
  display: flex;
  flex-shrink: 1;
  width: 100%;
}

.nt-btn:hover:not(:disabled) {
  background: var(--nt-btn-bg-hover);
  border-color: var(--nt-btn-border-hover);
}

.nt-btn:active:not(:disabled) {
  transform: scale(0.98);
}

.nt-btn:focus-visible {
  outline: none;
  border-color: var(--nt-accent);
  box-shadow: 0 0 0 2px var(--nt-focus-ring);
}

.nt-btn:disabled {
  opacity: 0.45;
  cursor: not-allowed;
}

.nt-btn--with-icon {
  padding-left: 8px;
}

/* 严格 4/8px 栅格与密度联动高度 */
.nt-btn--sm {
  min-height: var(--nt-ctl-h-sm, 24px);
  padding: 0 8px;
  gap: 4px;
  font-size: var(--nt-fs-caption);
}

.nt-btn--sm.nt-btn--with-icon {
  padding-left: 8px;
}

:global(:root[data-density='compact']) .nt-btn--sm {
  min-height: var(--nt-ctl-h-sm, 22px);
}

.nt-btn--lg {
  min-height: var(--nt-ctl-h-lg, 44px);
  padding: 0 16px;
  font-size: var(--nt-fs-title);
}

.nt-btn--lg.nt-btn--with-icon {
  padding-left: 12px;
}

@media (pointer: coarse) {
  .nt-btn {
    min-height: 44px;
  }
}

.nt-btn--block {
  flex-shrink: 1;
  width: 100%;
}

.nt-btn--primary {
  color: var(--nt-on-accent);
  background: var(--nt-accent);
  border-color: transparent;
  font-weight: 600;
}

.nt-btn--primary:hover:not(:disabled) {
  background: color-mix(in srgb, var(--nt-accent) 86%, var(--nt-text-0));
  border-color: transparent;
}

.nt-btn--danger {
  color: var(--nt-on-danger);
  background: var(--nt-danger);
  border-color: transparent;
  font-weight: 600;
}

.nt-btn--danger:hover:not(:disabled) {
  background: color-mix(in srgb, var(--nt-danger) 86%, var(--nt-text-0));
  border-color: transparent;
}

.nt-btn--success {
  color: var(--nt-on-success);
  background: var(--nt-success);
  border-color: transparent;
}

.nt-btn--success:hover:not(:disabled) {
  background: color-mix(in srgb, var(--nt-success) 86%, var(--nt-text-0));
  border-color: transparent;
}

.nt-btn--quiet {
  color: var(--nt-text-2);
  background: transparent;
  border-color: var(--nt-border-1);
}

.nt-btn--quiet:hover:not(:disabled) {
  color: var(--nt-text-1);
  background: var(--nt-bg-2);
  border-color: var(--nt-border-2);
}

.nt-btn__spin {
  width: 12px;
  height: 12px;
  flex-shrink: 0;
  border: 2px solid currentColor;
  border-top-color: transparent;
  border-radius: 50%;
  animation: nt-spin 0.7s linear infinite;
}

@keyframes nt-spin {
  to {
    transform: rotate(360deg);
  }
}

:global(:root[data-motion='reduced']) .nt-btn__spin,
:global(:root[data-visual-quality='eco']) .nt-btn__spin {
  animation: none;
}
</style>
