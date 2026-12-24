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
  height: var(--nt-ctl-h, 32px);
  min-height: var(--nt-ctl-h, 32px);
  padding: 0 26px 0 10px;
  font-size: var(--nt-fs-body);
  font-variant-numeric: tabular-nums;
  color: var(--nt-text-1);
  background-color: var(--nt-field-bg, var(--nt-bg-0));
  background-image:
    linear-gradient(45deg, transparent 50%, var(--nt-field-chevron, var(--nt-accent)) 50%),
    linear-gradient(135deg, var(--nt-field-chevron, var(--nt-accent)) 50%, transparent 50%);
  background-position:
    calc(100% - 14px) 52%,
    calc(100% - 9px) 52%;
  background-size:
    5px 5px,
    5px 5px;
  background-repeat: no-repeat;
  border: 1px solid var(--nt-field-border, var(--nt-border-1));
  border-radius: var(--nt-ctl-radius, var(--nt-radius-m));
  cursor: pointer;
  transition:
    border-color var(--nt-transition),
    box-shadow var(--nt-transition);
}

.nt-select select option {
  background: var(--nt-bg-1);
  color: var(--nt-text-1);
}

.nt-select select:hover:not(:disabled) {
  border-color: var(--nt-border-2);
}

.nt-select select:disabled {
  opacity: 0.45;
  cursor: not-allowed;
}

.nt-select select:focus,
.nt-select select:focus-visible {
  outline: none;
  border-color: var(--nt-accent);
  box-shadow: 0 0 0 2px var(--nt-focus-ring);
}
</style>
