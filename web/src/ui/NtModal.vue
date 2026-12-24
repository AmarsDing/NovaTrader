<script setup lang="ts">
import { nextTick, ref, watch } from 'vue'
import { createModalFocus } from './modal-focus'
import { useOverlay } from './useOverlay'
import NtButton from './NtButton.vue'
import NtIcon from './NtIcon.vue'

const props = withDefaults(
  defineProps<{
    open: boolean
    title?: string
    width?: string
    closable?: boolean
  }>(),
  { title: '', width: '440px', closable: true },
)

const emit = defineEmits<{ (e: 'update:open', value: boolean): void }>()

const titleId = `nt-modal-title-${Math.random().toString(36).slice(2, 9)}`

const overlay = useOverlay(() => {
  if (props.closable) emit('update:open', false)
})

/* 焦点（AGENTS §6 第 11 条）：打开时记住触发按钮、焦点送进层内首个输入或操作，
   Tab 在层内循环；关闭（含 Esc）后焦点回到触发按钮。 */
const sheet = ref<HTMLElement | null>(null)
const focus = createModalFocus()

watch(
  () => props.open,
  async (value) => {
    if (value) {
      overlay.open()
      await nextTick()
      const el = sheet.value
      const initial =
        el?.querySelector<HTMLElement>(
          '.nt-modal__body input:not([disabled]), .nt-modal__body select:not([disabled]), .nt-modal__body textarea:not([disabled]), .nt-modal__body button:not([disabled]), .nt-modal__foot button:not([disabled])',
        ) ?? el
      focus.activate(el, () => props.closable && emit('update:open', false), { initial, esc: props.closable })
    } else {
      overlay.close()
      focus.deactivate(true)
    }
  },
  { immediate: true },
)

function close() {
  emit('update:open', false)
}
</script>

<template>
  <Teleport to="body">
    <div v-if="open" class="nt-modal" :style="{ zIndex: overlay.zIndex.value }" @mousedown.self="closable && close()">
      <section
        ref="sheet"
        class="nt-modal__sheet"
        :style="{ width: `min(${width}, 100%)` }"
        role="dialog"
        aria-modal="true"
        :aria-labelledby="title ? titleId : undefined"
        tabindex="-1"
      >
        <header v-if="title || closable" class="nt-modal__head">
          <h2 :id="titleId" class="nt-modal__title">{{ title }}</h2>
          <NtButton v-if="closable" variant="quiet" size="sm" aria-label="关闭" @click="close">
            <NtIcon name="close" :size="16" />
          </NtButton>
        </header>
        <div class="nt-modal__body"><slot /></div>
        <footer v-if="$slots.footer" class="nt-modal__foot"><slot name="footer" /></footer>
      </section>
    </div>
  </Teleport>
</template>

<style scoped>
/* 浮层采用统一曜石令牌与 1px 机构发丝线，取消玻璃顶边光漂移。 */
.nt-modal {
  position: fixed;
  inset: 0;
  display: grid;
  place-items: center;
  padding: 24px;
  background: var(--nt-scrim);
}

.nt-modal__sheet {
  display: flex;
  flex-direction: column;
  gap: 12px;
  padding: 16px 20px;
  /* 浮层统一配方（theme/skin-obsidian.css 的 --nt-overlay-*） */
  background: var(--nt-overlay-bg);
  border: 1px solid var(--nt-overlay-border, var(--nt-border-1));
  box-shadow: var(--nt-shadow-depth);
  -webkit-backdrop-filter: var(--nt-overlay-filter);
  backdrop-filter: var(--nt-overlay-filter);
  border-radius: var(--nt-radius-m);
}

.nt-modal__sheet:focus {
  outline: none;
}

.nt-modal__sheet:focus-visible {
  outline: none;
  box-shadow: 0 0 0 2px var(--nt-focus-ring), var(--nt-shadow-depth);
}

.nt-modal__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding-bottom: 10px;
  border-bottom: 1px solid var(--nt-border-0);
}

.nt-modal__title {
  margin: 0;
  font-size: var(--nt-fs-title); /* 收编自 15px 裸值（§5.3 title 档，同值） */
  font-weight: 600;
  color: var(--nt-text-1);
}

.nt-modal__body {
  min-height: 0;
}

.nt-modal__foot {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
  padding-top: 10px;
  border-top: 1px solid var(--nt-border-0);
}
</style>
