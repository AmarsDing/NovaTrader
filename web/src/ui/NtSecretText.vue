<script setup lang="ts">
/**
 * 凭据遮蔽文本（R-UI-24，W1-T3 升级）：
 * - 「•••」是遮蔽槽（已设置密文），与「—」缺位槽（未设置）语义严格分家，永不混用；
 * - revealable=false 用于只写不读的后端凭据（如 API Token），仅展示固定掩码（及可选末位摘要），
 *   不提供“显示原文”切钮，防止误导或暴露占位文本；
 * - 受控：传 masked + update:masked 自行管理；非受控：内部管理，初始遮蔽；
 * - copyable 开启复制按钮，复制的是原文（仅非 unset 时可用）。
 */
import { computed, ref } from 'vue'

const props = withDefaults(
  defineProps<{
    text: string
    /** 受控遮蔽态；不传则内部管理（初始遮蔽）。 */
    masked?: boolean
    /** 是否允许切换显示原文；只写不读的密文槽传 false。 */
    revealable?: boolean
    /** 显式未设置态：渲染缺位符「—」而非掩码「•••」，两者语义严格分家。 */
    unset?: boolean
    /** 只写密文可选末位尾号（如 'a1b2'），遮蔽态呈现 `••••a1b2`。 */
    tail?: string
    copyable?: boolean
    maskChar?: string
    maskLength?: number
  }>(),
  {
    masked: undefined,
    revealable: true,
    unset: false,
    tail: '',
    copyable: false,
    maskChar: '•',
    maskLength: 8,
  },
)

const emit = defineEmits<{ (e: 'update:masked', value: boolean): void }>()

const innerMasked = ref(true)
const displayMasked = computed(() => (!props.revealable ? true : (props.masked ?? innerMasked.value)))
const dataState = computed<'unset' | 'masked' | 'plain'>(() => {
  if (props.unset) return 'unset'
  return displayMasked.value ? 'masked' : 'plain'
})

const displayText = computed(() => {
  if (props.unset) return '—'
  if (!displayMasked.value) return props.text
  if (props.tail) return `${props.maskChar.repeat(4)}${props.tail}`
  return props.maskChar.repeat(props.maskLength)
})

function toggle() {
  if (!props.revealable || props.unset) return
  const next = !displayMasked.value
  if (props.masked === undefined) innerMasked.value = next
  emit('update:masked', next)
}

async function copy() {
  if (props.unset || !props.text) return
  try {
    await navigator.clipboard.writeText(props.text)
  } catch {
    // 剪贴板不可用时静默：遮蔽语义不受影响。
  }
}
</script>

<template>
  <span class="nt-secret" :data-state="dataState">
    <code class="nt-secret-text" :aria-label="unset ? '未设置' : displayMasked ? '已遮蔽凭据' : undefined">{{ displayText }}</code>
    <button
      v-if="revealable && !unset"
      type="button"
      class="nt-secret-btn"
      :aria-label="displayMasked ? '显示原文' : '遮蔽'"
      @click="toggle"
    >
      {{ displayMasked ? '显示' : '遮蔽' }}
    </button>
    <button v-if="copyable && !unset" type="button" class="nt-secret-btn" aria-label="复制原文" @click="copy">复制</button>
  </span>
</template>

<style scoped>
.nt-secret {
  display: inline-flex;
  align-items: center;
  gap: 8px;
}

.nt-secret-text {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  letter-spacing: 0.04em;
  color: var(--nt-text-1);
}

.nt-secret[data-state='masked'] .nt-secret-text,
.nt-secret[data-state='unset'] .nt-secret-text {
  color: var(--nt-text-3);
}

.nt-secret-btn {
  min-height: 0;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
  background: transparent;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  padding: 2px 8px;
  cursor: pointer;
}

.nt-secret-btn:hover {
  color: var(--nt-text-1);
  border-color: var(--nt-border-2);
}

.nt-secret-btn:focus-visible {
  outline: none;
  border-color: var(--nt-accent);
  box-shadow: 0 0 0 2px var(--nt-focus-ring);
}
</style>
