<script setup lang="ts">
export interface SegmentOption {
  value: string | number
  label: string
}

const props = withDefaults(
  defineProps<{
    modelValue?: string | number | null
    options?: SegmentOption[]
    size?: 'sm' | 'md'
  }>(),
  { modelValue: '', options: () => [], size: 'md' },
)

const emit = defineEmits<{ (e: 'update:modelValue', value: string | number): void }>()

function pick(value: string | number) {
  emit('update:modelValue', value)
}
</script>

<template>
  <div class="nt-seg" :class="{ 'nt-seg--sm': size === 'sm' }" role="radiogroup">
    <button
      v-for="opt in props.options"
      :key="String(opt.value)"
      type="button"
      role="radio"
      :aria-checked="String(opt.value) === String(modelValue)"
      class="nt-seg__item"
      :class="{ on: String(opt.value) === String(modelValue) }"
      @click="pick(opt.value)"
    >
      {{ opt.label }}
    </button>
  </div>
</template>

<style scoped>
/* 外 8px、内边距 2px、内 6px：同心圆角 + 曜石发丝框与单焦点环 */
.nt-seg {
  display: inline-flex;
  align-items: center;
  flex-shrink: 0;
  gap: 2px;
  padding: 2px;
  background: var(--nt-data-inset, var(--nt-field-bg, var(--nt-bg-0)));
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-m);
  transition: border-color var(--nt-transition);
}

.nt-seg:focus-within {
  border-color: var(--nt-border-2);
}

.nt-seg__item {
  min-height: 24px;
  padding: 0 10px;
  font-size: var(--nt-fs-body);
  font-weight: 500;
  font-variant-numeric: tabular-nums;
  line-height: 1;
  white-space: nowrap;
  flex-shrink: 0;
  color: var(--nt-text-2);
  background: transparent;
  border: 0;
  border-radius: var(--nt-radius-s);
  cursor: pointer;
  transition:
    color var(--nt-transition),
    background-color var(--nt-transition),
    box-shadow var(--nt-transition);
}

.nt-seg--sm .nt-seg__item {
  min-height: 20px;
  padding: 0 8px;
  font-size: var(--nt-fs-caption);
}

.nt-seg__item:hover {
  color: var(--nt-text-1);
}

.nt-seg__item.on {
  color: var(--nt-choice-on-fg);
  background: var(--nt-choice-on-bg);
  box-shadow: inset 0 0 0 1px var(--nt-border-1);
}

.nt-seg__item:focus-visible {
  outline: none;
  box-shadow: 0 0 0 2px var(--nt-focus-ring);
}
</style>
