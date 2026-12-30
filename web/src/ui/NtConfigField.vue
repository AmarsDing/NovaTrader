<script setup lang="ts">
/**
 * NtConfigField —— 配置字段卡五件套（§9.1 + W1-T3 检查清单 §0 #3 收敛版）：
 * - 字段说明（field.hint）收敛为标签旁 16px <NtHint> 感叹号悬停气泡，彻底消除常驻说明墙；
 * - mono 合同：number / int / json / secret 恒 mono；text / select / bool 恒非 mono；
 * - 数据纪律：密文一律掩码「••••••」+「已设置 / 未设置」章，不回显明文（§9.1）。
 */
import { computed } from 'vue'
import NtBadge, { type BadgeTone } from './NtBadge.vue'
import NtButton from './NtButton.vue'
import NtHint from './NtHint.vue'
import NtInput from './NtInput.vue'
import NtSelect from './NtSelect.vue'
import NtSwitch from './NtSwitch.vue'

export interface ConfigFieldLite {
  key: string
  label: string
  kind: 'text' | 'number' | 'int' | 'bool' | 'secret' | 'json' | 'select'
  hint?: string
  options?: { value: string; label: string }[]
  unit?: string
  placeholder?: string
}

export type SecretState = 'unset' | 'set' | 'clearing'
export type EffectiveScope = 'immediate' | 'on-save' | 'on-restart'

const props = defineProps<{
  field: ConfigFieldLite
  modelValue?: unknown
  /** 保存值基线：旁挂预留。 */
  baseline?: unknown
  error?: string
  defaultValue?: unknown
  disabled?: boolean
  secretState?: SecretState
  effective?: EffectiveScope
}>()

const emit = defineEmits<{ (e: 'update:modelValue', value: unknown): void; (e: 'clear'): void }>()

const kind = computed(() => props.field.kind)

/** 文本域受控值：string 原样、number / boolean 转串、对象 JSON 化，null / undefined 显空串（不拿 0 冒充）。 */
const textValue = computed(() => {
  const v = props.modelValue
  if (v == null) return ''
  if (typeof v === 'string') return v
  if (typeof v === 'number' || typeof v === 'boolean') return String(v)
  try {
    return JSON.stringify(v, null, 2)
  } catch {
    return ''
  }
})

/** bool：兼容后端字符串态 'true' / 'false'（strategy_config 存字串）；emit 恒回布尔。 */
const boolValue = computed(() => props.modelValue === true || props.modelValue === 'true')

const selectValue = computed(() => {
  const v = props.modelValue
  return typeof v === 'string' || typeof v === 'number' ? v : ''
})

/** 默认值徽注：defaultValue 存在且与当前值 JSON 序列化不同 → 「已修改」accent 小圆点。 */
const showModified = computed(() => props.baseline !== undefined
  ? props.modelValue !== props.baseline
  : props.defaultValue !== undefined && JSON.stringify(props.modelValue) !== JSON.stringify(props.defaultValue))
const defaultTitle = computed(() => {
  const v = props.defaultValue
  const raw = typeof v === 'string' ? v : JSON.stringify(v)
  return `默认值：${raw ?? '未知'}`
})

/** 生效范围章（§9.1 第三件）：立即=success / 保存后=neutral / 重启=warn。 */
const EFFECTIVE_META: Record<EffectiveScope, { text: string; tone: BadgeTone }> = {
  immediate: { text: '立即生效', tone: 'success' },
  'on-save': { text: '保存后生效', tone: 'neutral' },
  'on-restart': { text: '重启后生效', tone: 'warn' },
}
const effectiveMeta = computed(() => (props.effective ? EFFECTIVE_META[props.effective] : null))

/** secret：掩码恒显（不回显明文）；章反映 secretState；清除钮仅 secretState==='set' 且未禁用时可点。 */
const secretSet = computed(() => props.secretState === 'set')
const secretClearDisabled = computed(() => props.disabled || !secretSet.value)

function onUpdate(value: unknown) {
  emit('update:modelValue', value)
}
</script>

<template>
  <div class="nt-config-field">
    <div class="nt-config-field__head">
      <span class="nt-config-field__label">{{ field.label }}</span>
      <NtHint v-if="field.hint" class="nt-config-field__hint" :text="field.hint" />
    </div>
    <div class="nt-config-field__row">
      <div class="nt-config-field__control">
        <!-- text：恒非 mono -->
        <NtInput
          v-if="kind === 'text'"
          type="text"
          :aria-label="field.label"
          :invalid="!!error"
          :hint="error"
          :mono="/\.(url|endpoint|pyworker)$/.test(field.key)"
          :model-value="textValue"
          :placeholder="field.placeholder"
          :disabled="disabled"
          @update:model-value="onUpdate"
        />
        <!-- number / int：恒 mono -->
        <NtInput
          v-else-if="kind === 'number' || kind === 'int'"
          type="number"
          :aria-label="field.label"
          :invalid="!!error"
          :hint="error"
          mono
          :model-value="textValue"
          :placeholder="field.placeholder"
          :disabled="disabled"
          @update:model-value="onUpdate"
        />
        <!-- bool：开关（NtSwitch），恒非 mono -->
        <NtSwitch v-else-if="kind === 'bool'" :aria-label="field.label" :model-value="boolValue" :disabled="disabled" @update:model-value="onUpdate" />
        <!-- select：恒非 mono -->
        <NtSelect
          v-else-if="kind === 'select'"
          :model-value="selectValue"
          :options="field.options ?? []"
          :disabled="disabled"
          @update:model-value="onUpdate"
        />
        <!-- json：多行 textarea，恒 mono -->
        <textarea
          v-else-if="kind === 'json'"
          class="nt-config-field__json"
          :aria-invalid="error ? 'true' : undefined"
          :value="textValue"
          :placeholder="field.placeholder"
          :disabled="disabled"
          :aria-label="field.label"
          @input="onUpdate(($event.target as HTMLTextAreaElement).value)"
        />
        <!-- secret：只读掩码 + 已设置/未设置章 + 清除钮，恒 mono；不回显明文 -->
        <div v-else class="nt-config-field__secret">
          <span class="nt-config-field__mask" aria-label="密文不回显明文">••••••</span>
          <NtBadge :tone="secretSet ? 'accent' : 'neutral'" dot>{{ secretSet ? '已设置' : '未设置' }}</NtBadge>
          <NtButton class="nt-config-field__clear" size="sm" variant="quiet" :disabled="secretClearDisabled" @click="emit('clear')"
            >清除</NtButton
          >
        </div>
        <span v-if="kind === 'json' && error" role="alert" class="nt-config-field__error">{{ error }}</span>
      </div>
      <span v-if="field.unit && (kind === 'number' || kind === 'int')" class="nt-config-field__unit">{{ field.unit }}</span>
      <NtBadge v-if="showModified" tone="accent" dot :title="defaultTitle">已修改</NtBadge>
      <NtBadge v-if="effectiveMeta" :tone="effectiveMeta.tone">{{ effectiveMeta.text }}</NtBadge>
    </div>
  </div>
</template>

<style scoped>
.nt-config-field__error {
  color: var(--nt-danger);
  font-size: var(--nt-fs-caption);
}
.nt-config-field {
  display: flex;
  flex-direction: column;
  gap: 4px;
  min-width: 0;
}

.nt-config-field__head {
  display: flex;
  align-items: center;
  gap: 4px;
  min-width: 0;
}

.nt-config-field__label {
  flex: 0 1 auto;
  min-width: 0;
  font-size: var(--nt-fs-body);
  color: var(--nt-text-2);
}

.nt-config-field__row {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
  min-width: 0;
}

.nt-config-field__control {
  flex: 1 1 160px;
  min-width: 0;
}

.nt-config-field__unit {
  flex: 0 0 auto;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.nt-config-field__json {
  width: 100%;
  font-family: var(--nt-font-mono);
  font-size: var(--nt-fs-body);
  min-height: 96px;
  resize: vertical;
}

.nt-config-field__secret {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
}

.nt-config-field__mask {
  font-family: var(--nt-font-mono);
  font-size: var(--nt-fs-body);
  letter-spacing: 0.1em;
  color: var(--nt-text-3);
}
</style>
