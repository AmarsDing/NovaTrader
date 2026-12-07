<script setup lang="ts">
export interface SelectOption {
  value: string | number
  label: string
  disabled?: boolean
}

const props = withDefaults(
  defineProps<{
    modelValue?: string | number | null
    options?: SelectOption[]
    label?: string
    placeholder?: string
    disabled?: boolean
  }>(),
  { modelValue: '', options: () => [], label: '', placeholder: '', disabled: false },
)

const emit = defineEmits<{ (e: 'update:modelValue', value: string | number): void }>()

function onChange(event: Event) {
  const raw = (event.target as HTMLSelectElement).value
  const hit = props.options.find((opt) => String(opt.value) === raw)
  emit('update:modelValue', hit ? hit.value : raw)
}
</script>

<template>
  <label class="nt-select">
    <span v-if="label" class="nt-select__label">{{ label }}</span>
    <select :value="String(modelValue ?? '')" :disabled="disabled" @change="onChange">
      <option v-if="placeholder" value="" disabled>{{ placeholder }}</option>
      <option v-for="opt in options" :key="String(opt.value)" :value="String(opt.value)" :disabled="opt.disabled">
        {{ opt.label }}
      </option>
    </select>
  </label>
</template>

<style scoped>
.nt-select {
  display: flex;
  flex-direction: column;
  gap: 4px;
  min-width: 0;
}

.nt-select__label {
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.nt-select select {
  appearance: none;
  height: 32px;
  min-height: 32px;
  padding: 0 28px 0 12px;
  font-size: var(--nt-fs-panel);
  color: var(--nt-text-1);
  background-color: var(--nt-field-bg, var(--nt-bg-0));
  background-image:
    linear-gradient(45deg, transparent 50%, var(--nt-field-chevron, var(--nt-accent)) 50%),
    linear-gradient(135deg, var(--nt-field-chevron, var(--nt-accent)) 50%, transparent 50%);
  background-position:
    calc(100% - 15px) 52%,
    calc(100% - 10px) 52%;
  background-size:
    5px 5px,
    5px 5px;
  background-repeat: no-repeat;
  border: 1px solid var(--nt-field-border, var(--nt-border-2));
  border-radius: var(--nt-ctl-radius, var(--nt-radius-s));
  cursor: pointer;
  transition: border-color var(--nt-transition);
}

.nt-select select:disabled {
  opacity: 0.45;
  cursor: not-allowed;
}

.nt-select select:focus {
  border-color: var(--nt-accent);
  box-shadow: none;
}

.nt-select select:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
  box-shadow: 0 0 0 2px var(--nt-focus-ring);
}
</style>
