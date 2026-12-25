<script setup lang="ts">
import NtIcon from './NtIcon.vue'
import type { IconName } from './icons'

const hintId = `nt-input-hint-${Math.random().toString(36).slice(2, 9)}`

withDefaults(
  defineProps<{
    modelValue?: string | number | null
    label?: string
    placeholder?: string
    type?: 'text' | 'number' | 'password' | 'search'
    icon?: IconName | null
    mono?: boolean
    invalid?: boolean
    hint?: string
    disabled?: boolean
    /** 没有可见 label 时给读屏用；落到 input 上，不能落在外层 label。 */
    ariaLabel?: string
    /** 透传给原生 input，让系统密码管理器认得账号 / 密码框。 */
    autocomplete?: string
  }>(),
  {
    modelValue: '',
    label: '',
    placeholder: '',
    type: 'text',
    icon: null,
    mono: false,
    invalid: false,
    hint: '',
    disabled: false,
    ariaLabel: undefined,
    autocomplete: undefined,
  },
)

const emit = defineEmits<{
  (e: 'update:modelValue', value: string): void
  // 必须显式声明并透传：原生 blur 不冒泡，未声明时 @blur 会挂到根 <label> 上，永远不触发（D-02）。
  (e: 'blur', event: FocusEvent): void
}>()

function onInput(event: Event) {
  emit('update:modelValue', (event.target as HTMLInputElement).value)
}

function onBlur(event: FocusEvent) {
  emit('blur', event)
}
</script>

<template>
  <label class="nt-input">
    <span v-if="label" class="nt-input__label">{{ label }}</span>
    <span class="nt-input__box" :class="{ 'nt-input__box--invalid': invalid }">
      <NtIcon v-if="icon" :name="icon" :size="16" />
      <input
        :type="type"
        :value="modelValue"
        :placeholder="placeholder"
        :disabled="disabled"
        :aria-label="ariaLabel || undefined"
        :autocomplete="autocomplete"
        :step="type === 'number' ? 'any' : undefined"
        :aria-invalid="invalid ? 'true' : undefined"
        :aria-describedby="hint ? hintId : undefined"
        :class="{ 'nt-input__field--mono': mono }"
        @input="onInput"
        @blur="onBlur"
      />
    </span>
    <span
      v-if="hint"
      :id="hintId"
      class="nt-input__hint"
      :class="{ 'nt-input__hint--invalid': invalid }"
      :role="invalid ? 'alert' : undefined"
    >
      {{ hint }}
    </span>
  </label>
</template>

<style scoped>
.nt-input {
  display: flex;
  flex-direction: column;
  gap: 4px;
  min-width: 0;
}

.nt-input__label {
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.nt-input__box {
  display: flex;
  align-items: center;
  gap: 8px;
  height: var(--nt-ctl-h, 32px);
  padding: 0 8px;
  background: var(--nt-field-bg, var(--nt-bg-0));
  border: 1px solid var(--nt-field-border, var(--nt-border-1));
  border-radius: var(--nt-ctl-radius, var(--nt-radius-m));
  color: var(--nt-text-3);
  transition:
    border-color var(--nt-transition),
    box-shadow var(--nt-transition);
}

.nt-input__box:hover:not(:has(input:disabled)) {
  border-color: var(--nt-border-2);
}

.nt-input__box:focus-within {
  border-color: var(--nt-accent);
  box-shadow: 0 0 0 2px var(--nt-focus-ring);
}

.nt-input__box:has(input:disabled) {
  opacity: 0.45;
  cursor: not-allowed;
}

.nt-input__box--invalid {
  border-color: var(--nt-danger);
}

.nt-input__box--invalid:focus-within {
  border-color: var(--nt-danger);
  box-shadow: 0 0 0 2px color-mix(in srgb, var(--nt-danger) 35%, transparent);
}

.nt-input__box input {
  flex: 1;
  width: 100%;
  min-width: 0;
  height: 100%;
  min-height: 0;
  padding: 0;
  font: inherit;
  font-size: var(--nt-fs-body);
  line-height: 1.3;
  color: var(--nt-text-1);
  background: transparent;
  border: 0;
  border-radius: 0;
  outline: none;
  box-shadow: none;
}

.nt-input__box input::placeholder {
  color: var(--nt-text-3);
  opacity: 0.85;
}

.nt-input__field--mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

.nt-input__hint {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.nt-input__hint--invalid {
  color: var(--nt-danger);
}
</style>
