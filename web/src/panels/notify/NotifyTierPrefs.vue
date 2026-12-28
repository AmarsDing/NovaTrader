<script setup lang="ts">
/** 设置 → 通知：按类别选提醒级别。交易信号默认「今天要看」，想要弹窗的人在这里改回「必须处理」。
 *  只列类别固定的四类；盘中异动和消息按具体类型分级，降级建议在通知中心给。风控与交易通道后端不允许改。 */
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { getTierStatus, updateTier, type TierStatus } from '@/api/notify'
import { useAuthStore } from '@/stores/auth'
import { TIER_LABEL } from '@/ui/alert-levels'
import NtButton from '@/ui/NtButton.vue'
import NtHint from '@/ui/NtHint.vue'
import NtSelect from '@/ui/NtSelect.vue'
import { messageOf } from '@/utils/format'

const KINDS = [
  { kind: 'signal', label: '交易信号' },
  { kind: 'fill', label: '成交回报' },
  { kind: 'briefing', label: '晨报' },
  { kind: 'review', label: '复盘' },
]
const OPTIONS = [
  { value: 'default', label: `系统默认（${TIER_LABEL.today}）` },
  ...['must', 'today', 'fyi', 'ledger'].map((value) => ({ value, label: TIER_LABEL[value] ?? value })),
]

const auth = useAuthStore()
const status = ref<TierStatus | null>(null)
const busy = ref('')
const error = ref('')
let disposed = false

const tierOf = computed(() => Object.fromEntries((status.value?.overrides ?? []).map((o) => [o.kind, o.tier])))

async function run(key: string, fn: () => Promise<TierStatus>) {
  if (busy.value) return
  busy.value = key
  error.value = ''
  try {
    const res = await fn()
    if (!disposed) status.value = res
  } catch (err) {
    if (!disposed) error.value = `${key === 'load' ? '当前设置没取到' : '没有保存'}：${messageOf(err)}`
  } finally {
    busy.value = ''
  }
}

const load = () => run('load', getTierStatus)
const save = (kind: string, tier: string | number) => run(kind, () => updateTier({ kind, tier: String(tier), actor: auth.operatorName }))

onMounted(() => void load())
onBeforeUnmount(() => {
  disposed = true
})
</script>

<template>
  <article class="ntp" aria-label="提醒分级">
    <header class="ntp__head">
      <strong>提醒分级</strong>
      <NtHint text="必须处理：弹窗并出声，不占每日上限，免打扰时段也发。今天要看：单独提醒，占每日上限。顺带知道：只进盘前、午间、盘后汇总。只记账：只留在通知中心。风控和交易通道提醒始终按必须处理，不能改。" />
    </header>
    <p v-if="error" class="ntp__err" role="alert">
      {{ error }}
      <NtButton v-if="!status" size="sm" variant="quiet" :loading="busy === 'load'" @click="load">重试</NtButton>
    </p>
    <div v-if="status" class="ntp__grid">
      <div v-for="k in KINDS" :key="k.kind" class="ntp__row" :data-testid="`tier-pref-${k.kind}`">
        <span>{{ k.label }}</span>
        <NtSelect
          :model-value="tierOf[k.kind] || 'default'"
          :options="OPTIONS"
          :label="`${k.label}提醒级别`"
          :disabled="auth.isViewer() || !!busy"
          @update:model-value="save(k.kind, $event)"
        />
      </div>
    </div>
  </article>
</template>

<style scoped>
.ntp {
  display: grid;
  gap: 8px;
  padding: 12px 14px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-m);
  font-size: var(--nt-fs-body);
}

.ntp__head {
  display: flex;
  gap: 8px;
  align-items: center;
}

.ntp__err {
  margin: 0;
  color: var(--nt-warn);
}

.ntp__grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(240px, 1fr));
  gap: 8px 16px;
}

.ntp__row {
  display: flex;
  gap: 12px;
  align-items: center;
  justify-content: space-between;
}
</style>
