<script setup lang="ts">
/** 账户停止开新仓的原因与人工解除入口。对账不平会停机；没有这个入口时只能改数据库恢复。 */
import { computed, ref } from 'vue'
import { resolveOpenHalt } from '@/api/trade'
import { useAccountStore } from '@/stores/account'
import { useAuthStore } from '@/stores/auth'
import NtButton from '@/ui/NtButton.vue'
import NtInput from '@/ui/NtInput.vue'
import NtModal from '@/ui/NtModal.vue'
import { useToast } from '@/ui/useToast'
import { WRITE_SETTLEMENT_TIMEOUT_MS, withOfflineSettlement, writeFailureText } from '@/utils/offline-guard'

const account = useAccountStore()
const auth = useAuthStore()
const toast = useToast()

const open = ref(false)
const note = ref('')
const busy = ref(false)
const error = ref('')
const isOwner = computed(() => auth.user?.role === 'owner')

async function submit() {
  const text = note.value.trim()
  if (!text || busy.value || !isOwner.value) return
  busy.value = true
  error.value = ''
  const book = account.book
  const res = await withOfflineSettlement(() => resolveOpenHalt(book, auth.operatorName, text), {
    timeoutMs: WRITE_SETTLEMENT_TIMEOUT_MS,
    fastFailIfOffline: false,
  })
  busy.value = false
  if (res.ok && !res.data.openHalted) {
    open.value = false
    note.value = ''
    void toast.success('已恢复开新仓', book === 'LIVE' ? '实盘账户' : '模拟账户')
  } else {
    error.value = res.ok ? `仍在停机：${res.data.haltReason || '后端未给出原因'}` : writeFailureText(res)
  }
  await account.refresh()
}
</script>

<template>
  <div v-if="account.openHalted" class="halt" role="alert">
    <span class="halt__text">
      {{ account.book === 'LIVE' ? '实盘' : '模拟' }}账户已停止开新仓，卖出和撤单不受影响。原因：{{ account.haltReason || '后端未给出' }}
    </span>
    <NtButton v-if="isOwner" size="sm" @click="open = true">核对完，解除停机</NtButton>
    <span v-else class="halt__hint">需要 owner 账号解除</span>

    <NtModal v-model:open="open" title="解除停机" width="480px">
      <p class="halt__hint">请先在券商端核对持仓、资金和未成交委托。解除后系统会重新允许买入，说明会写入审计。</p>
      <NtInput v-model="note" label="核对结果（必填）" placeholder="例如：券商端持仓与本地一致，差额是昨日手续费" />
      <p v-if="error" class="halt__err" role="alert">{{ error }}</p>
      <template #footer>
        <NtButton size="sm" variant="quiet" @click="open = false">先不解除</NtButton>
        <NtButton size="sm" variant="primary" :loading="busy" :disabled="!note.trim()" @click="submit">确认解除</NtButton>
      </template>
    </NtModal>
  </div>
</template>

<style scoped>
.halt {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--nt-sp-3);
  padding: var(--nt-sp-2) var(--nt-sp-3);
  border: 1px solid var(--nt-warn);
  border-radius: var(--nt-radius-m);
  background: var(--nt-warn-soft);
  color: var(--nt-text-1);
}
.halt__text {
  min-width: 0;
  overflow-wrap: anywhere;
}
.halt__hint {
  color: var(--nt-text-2);
}
.halt__err {
  color: var(--nt-danger);
}
</style>
