<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { createModalFocus, queryFocusableElements } from './modal-focus'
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
const anchor = ref<HTMLElement | null>(null)
const teleportTarget = computed<HTMLElement | string>(() => anchor.value?.ownerDocument?.body ?? 'body')

/**
 * 统一经 useOverlay 协调 LIFO Esc 栈：
 * - blocking=true：阻断背景快捷键；
 * - consumeOnly=() => !props.closable：不可关闭模态（如 ConfirmSheet / L4 AlertCenter）消费 Esc 不穿透至下层。
 */
const overlay = useOverlay(
  () => {
    if (props.closable) emit('update:open', false)
  },
  {
    blocking: true,
    consumeOnly: () => !props.closable,
  },
)

/* 焦点（AGENTS §6 第 11 条）：打开时记住触发元素、焦点送进层内首个可聚焦控件，
   Tab 在层内循环；Esc 交由 useOverlay LIFO 栈统一派发（esc: false 防重复入栈）。 */
const sheet = ref<HTMLElement | null>(null)
const focus = createModalFocus()

function findInitialFocus(root: HTMLElement | null): HTMLElement | null {
  if (!root) return null
  const bodyEl = root.querySelector<HTMLElement>('.nt-modal__body')
  const footEl = root.querySelector<HTMLElement>('.nt-modal__foot')
  const bodyFocusable = bodyEl ? queryFocusableElements(bodyEl).find((el) => !el.matches('.nt-hint')) : undefined
  if (bodyFocusable) return bodyFocusable
  const footFocusable = footEl ? queryFocusableElements(footEl)[0] : undefined
  if (footFocusable) return footFocusable
  return queryFocusableElements(root)[0] ?? root
}

watch(
  () => props.open,
  async (value) => {
    if (value) {
      overlay.open({ ownerDocument: anchor.value?.ownerDocument ?? null })
      await nextTick()
      const el = sheet.value
      const initial = findInitialFocus(el)
      focus.activate(el, () => props.closable && emit('update:open', false), {
        initial,
        isTop: overlay.isTopModal,
        esc: false,
      })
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
  <span ref="anchor" class="nt-modal-anchor" aria-hidden="true" />
  <Teleport :to="teleportTarget">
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
.nt-modal-anchor {
  display: none;
}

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
  max-height: min(86vh, 92dvh);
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
  flex: none;
  gap: 12px;
  padding-bottom: 10px;
  border-bottom: 1px solid var(--nt-border-0);
}

.nt-modal__title {
  margin: 0;
  font-size: var(--nt-fs-title); /* 收编自 15px 裸值（§5.3 title 档，同值） */
  font-weight: 600;
  line-height: 1.3;
  color: var(--nt-text-1);
}

.nt-modal__body {
  flex: 1 1 auto;
  min-height: 0;
  overflow-y: auto;
}

.nt-modal__foot {
  display: flex;
  justify-content: flex-end;
  flex: none;
  gap: 8px;
  padding-top: 10px;
  border-top: 1px solid var(--nt-border-0);
}
</style>
