<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref } from 'vue'

import { getLiveChannelPolicy, type LiveChannelPolicy } from '@/api/trade'
import NtHint from '@/ui/NtHint.vue'

/** 说明实盘通道（MiniQMT / 文件单）是否可用以及为什么。没取到时写「未核实」，不当作可用。 */
const policy = ref<LiveChannelPolicy | null>(null)
const failed = ref(false)
const abort = new AbortController()

onMounted(async () => {
  try {
    policy.value = await getLiveChannelPolicy({ signal: abort.signal })
  } catch {
    failed.value = true
  }
})
onBeforeUnmount(() => abort.abort())
</script>

<template>
  <p v-if="policy" class="live-notice" :class="{ 'is-off': !policy.allowed }" data-testid="live-channel-notice">
    <span v-if="policy.allowed">已声明客户类型「{{ policy.clientTypeLabel }}」及券商书面确认</span>
    <span v-else>{{ policy.reason || '实盘通道已停用' }}</span>
    <NtHint v-if="policy.notice" :text="policy.notice" />
  </p>
  <p v-else-if="failed" class="live-notice" data-testid="live-channel-notice">实盘通道准入：未核实</p>
</template>

<style scoped>
.live-notice {
  display: flex;
  align-items: center;
  gap: var(--nt-sp-1);
  margin: 0;
  color: var(--nt-text-2);
  font-size: var(--nt-fs-micro);
}

.live-notice.is-off {
  color: var(--nt-warn);
}
</style>
