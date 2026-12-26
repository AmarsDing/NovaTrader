<script setup lang="ts">
/** 提醒分级现状：今天推了几条、攒了几条、哪类一直没看。降级只由用户点确认。 */
import { onBeforeUnmount, onMounted, ref } from 'vue'
import { getTierStatus, updateTier, type TierHint, type TierStatus } from '@/api/notify'
import { useAuthStore } from '@/stores/auth'
import { TIER_LABEL } from '@/ui/alert-levels'
import NtButton from '@/ui/NtButton.vue'
import { messageOf } from '@/utils/format'

const auth = useAuthStore()
const status = ref<TierStatus | null>(null)
const busy = ref('')
const error = ref('')
let disposed = false

async function run(key: string, fn: () => Promise<TierStatus>) {
  if (busy.value) return
  busy.value = key
  error.value = ''
  try {
    const res = await fn()
    if (!disposed) status.value = res
  } catch (err) {
    if (!disposed && key !== 'load') error.value = messageOf(err)
  } finally {
    busy.value = ''
  }
}

const accept = (h: TierHint) => run(h.kind, () => updateTier({ kind: h.kind, tier: h.to, actor: auth.operatorName }))
const dismiss = (h: TierHint) => run(h.kind, () => updateTier({ kind: h.kind, dismiss: true, actor: auth.operatorName }))
function onCap(ev: Event) {
  const n = Number((ev.target as HTMLInputElement).value)
  if (Number.isInteger(n) && n >= 0 && n <= 100) void run('cap', () => updateTier({ daily_cap: n, actor: auth.operatorName }))
}

onMounted(() => void run('load', getTierStatus))
onBeforeUnmount(() => {
  disposed = true
})
</script>

<template>
  <section v-if="status" class="ntier" aria-label="提醒分级">
    <p>
      今天单独提醒 <b class="mono">{{ status.pushedToday ?? '—' }}</b> 条，上限
      <input type="number" min="0" max="100" :value="status.dailyCap ?? ''" :disabled="auth.isViewer()" aria-label="普通提醒每日上限" @change="onCap" />
      条；<span class="mono">{{ status.queued ?? '—' }}</span> 条等下一次汇总。资金安全和急停不受上限影响。
    </p>
    <p v-if="error" role="alert">没有保存：{{ error }}</p>
    <div v-for="h in status.hints" :key="h.kind" class="ntier__hint" data-testid="tier-hint">
      <span>「{{ h.label }}」连续 {{ h.ignored }} 次没看，要从「{{ TIER_LABEL[h.from] ?? h.from }}」降为「{{ TIER_LABEL[h.to] ?? h.to }}」吗？</span>
      <NtButton size="sm" :loading="busy === h.kind" :disabled="auth.isViewer()" @click="accept(h)">降级</NtButton>
      <NtButton size="sm" variant="ghost" :disabled="auth.isViewer() || busy === h.kind" @click="dismiss(h)">保持原样</NtButton>
    </div>
  </section>
</template>

<style scoped>
.ntier {
  display: grid;
  gap: 4px;
  padding: 8px 12px;
  border-bottom: 1px solid var(--nt-border-1);
  font-size: var(--nt-fs-caption);
}

.ntier p {
  margin: 0;
}

.ntier input {
  width: 48px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  background: transparent;
  color: inherit;
  font: inherit;
}

.ntier__hint {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  align-items: center;
}
</style>
