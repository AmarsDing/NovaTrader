<script setup lang="ts">
/**
 * Kill Switch 常驻条（原 component/KillSwitchButton.vue）。
 * 触发/恢复二合一弹层，恢复必须输入 CONFIRM；查看角色锁定。
 * 玻璃+发光只在此弹层与按钮 hot 态（发光预算允许）。
 */
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useAccountStore } from '@/stores/account'
import { useAuthStore } from '@/stores/auth'
import { useRiskStore } from '@/stores/risk'
import { messageOf } from '@/utils/format'
import NtButton from '@/ui/NtButton.vue'
import NtErrorGuide from '@/ui/NtErrorGuide.vue'
import NtInput from '@/ui/NtInput.vue'
import NtModal from '@/ui/NtModal.vue'
import { isLive } from '@/ws/hub'

const account = useAccountStore()
const auth = useAuthStore()
const risk = useRiskStore()
const isLiveBook = computed(() => String(account.book || '').toUpperCase() === 'LIVE')
const wsOnline = computed(() => isLive())

const open = ref(false)
const reason = ref('手动急停')
const confirmWord = ref('')
const error = ref('')
const busy = ref(false)

/** Shift+K 热键从工作台打开本弹层（查看角色也能打开看说明）。 */
function onHotkeyOpen() {
  open.value = true
}

onMounted(() => window.addEventListener('nt:kill-switch', onHotkeyOpen))
onBeforeUnmount(() => window.removeEventListener('nt:kill-switch', onHotkeyOpen))

async function submit() {
  if (auth.isViewer() || busy.value) return
  error.value = ''
  if (risk.killActive && confirmWord.value !== 'CONFIRM') {
    error.value = '恢复必须输入 CONFIRM'
    return
  }
  busy.value = true
  try {
    const operator = auth.operatorName
    if (risk.killActive) {
      await risk.reset({ operator, confirm: 'CONFIRM', reason: reason.value || '客户端恢复' })
    } else {
      await risk.trigger({ source: 'client', reason: reason.value || '手动急停', operator })
    }
    open.value = false
    confirmWord.value = ''
  } catch (err) {
    error.value = messageOf(err)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <NtButton
    :variant="risk.killActive ? 'danger' : 'ghost'"
    :class="[risk.killActive ? 'kill--hot' : 'kill--idle', isLiveBook ? 'is-live' : 'is-sim']"
    title="急停（Kill Switch，Shift+K）：停止新买入，并撤掉还没成交的委托"
    @click="open = true"
  >
    {{ risk.killActive ? '急停中' : '急停' }}
  </NtButton>

  <NtModal v-model:open="open" :title="risk.killActive ? '解除急停（Kill Switch）' : '触发急停（Kill Switch）'" width="440px">
    <p class="kill-book" :class="isLiveBook ? 'is-live' : 'is-sim'">
      当前账本：{{ isLiveBook ? 'LIVE 实盘' : 'SIM 模拟' }}
    </p>
    <p v-if="!wsOnline" class="kill-offline" role="status">
      实时推送离线：急停指令仍可尝试下发，操作后请核对挂单与风控状态。
    </p>
    <p class="nt-note">
      {{
        risk.killActive
          ? `来源 ${risk.killSource || '—'}。恢复后系统仍停在 L0（只记录信号，不下单），需要你再手动调高档位。`
          : '停止新买入，并请求撤掉还没成交的委托；系统降到 L0（只记录信号，不下单）。已有持仓不会被卖出。'
      }}
    </p>
    <NtInput v-model="reason" label="原因" />
    <NtInput v-if="risk.killActive" v-model="confirmWord" label="确认字样" placeholder="CONFIRM" mono />
    <p v-if="auth.isViewer()" class="nt-err">当前是查看角色，不能操作急停。</p>
    <NtErrorGuide :error="error" />
    <template #footer>
      <NtButton @click="open = false">关闭</NtButton>
      <NtButton
        :variant="risk.killActive ? 'primary' : 'danger'"
        :disabled="auth.isViewer() || busy"
        :loading="busy"
        @click="submit"
      >
        {{ risk.killActive ? '恢复' : '触发' }}
      </NtButton>
    </template>
  </NtModal>
</template>

<style scoped>
/* 未触发：危险语义的次操作，玫红文字 + 玫红细描边，常驻可见但不抢主操作 */
.kill--idle {
  color: var(--nt-danger);
  border-color: color-mix(in srgb, var(--nt-danger) 44%, transparent);
}

.kill--idle.is-live {
  border-color: color-mix(in srgb, var(--nt-danger) 72%, transparent);
}

.kill--idle:hover:not(:disabled) {
  color: var(--nt-danger);
  background: var(--nt-danger-soft, color-mix(in srgb, var(--nt-danger) 12%, transparent));
  border-color: color-mix(in srgb, var(--nt-danger) 60%, transparent);
}

/* Kill Switch hot 态发光：发光预算允许的一处。 */
.kill--hot {
  box-shadow: var(--nt-glow-danger);
}

.kill-book {
  margin: 0 0 8px;
  padding: 4px 8px;
  border-radius: var(--nt-radius-s);
  font-size: var(--nt-fs-micro);
  font-weight: 600;
}

.kill-book.is-live {
  border-left: 3px solid var(--nt-danger);
  background: var(--nt-danger-soft);
  color: var(--nt-danger);
}

.kill-book.is-sim {
  border-left: 3px solid var(--nt-warn);
  background: var(--nt-warn-soft);
  color: var(--nt-warn);
}

.kill-offline {
  margin: 0 0 8px;
  padding: 4px 8px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-warn-soft);
  color: var(--nt-warn);
  font-size: var(--nt-fs-micro);
}

.nt-note {
  margin: 0;
  font-size: var(--nt-fs-caption);
}
</style>
