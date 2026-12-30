<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import NovaStatusPulse from '@/component/NovaStatusPulse.vue'
import BlankLayout from '@/layout/BlankLayout.vue'
import { healthz } from '@/api/system'
import { classifyApiError } from '@/api/http'
import { useAuthStore } from '@/stores/auth'
import NtButton from '@/ui/NtButton.vue'
import NtInput from '@/ui/NtInput.vue'
import { getHost, getHttpPort, getWsPort, setEndpoint } from '@/utils/endpoint'
import { refreshProduct } from '@/utils/product'
import NtHint from '@/ui/NtHint.vue'
import { messageOf } from '@/utils/format'

const router = useRouter()
const route = useRoute()
const auth = useAuthStore()

const form = ref<HTMLFormElement | null>(null)
const missing = ref<'username' | 'password' | ''>('')
const username = ref('')
const password = ref('')
const host = ref(getHost())
const httpPort = ref(String(getHttpPort()))
const wsPort = ref(String(getWsPort()))
const health = ref('检测中')
const nodeSettingsOpen = ref(false)
const nodeSettingsTouched = ref(false)

/** 连接三态按结局着色（直觉5/2）：检测中=中性，可达=success，无响应=danger——不再同色装傻。 */
const healthTone = computed(() =>
  health.value === '检测中' ? 'checking' : health.value.endsWith('可达') ? 'ok' : 'bad',
)

const portLabel = computed(() => `HTTP ${httpPort.value || getHttpPort()} · WebSocket ${wsPort.value || getWsPort()}`)

/** 只有网络不可达才提示「先启动 admin」；账号密码错误等鉴权失败不能误导排查方向（D-08）。 */
const showStartHint = computed(
  () => Boolean(auth.error) && classifyApiError(auth.error).kind === 'network',
)

watch([username, password], () => {
  missing.value = ''
  auth.error = ''
})

function toggleNodeSettings() {
  nodeSettingsTouched.value = true
  nodeSettingsOpen.value = !nodeSettingsOpen.value
}

watch(
  [healthTone, showStartHint],
  ([tone, netErr]) => {
    if (tone === 'bad' || netErr) {
      if (!nodeSettingsTouched.value || netErr) nodeSettingsOpen.value = true
    }
  },
)

function goNext() {
  const redirect = typeof route.query.redirect === 'string' ? route.query.redirect : '/'
  router.replace(redirect || '/')
}

function applyEndpoint() {
  const endpoint = setEndpoint(host.value, httpPort.value, wsPort.value)
  host.value = endpoint.host
  httpPort.value = endpoint.httpPort
  wsPort.value = endpoint.wsPort
}

let checkSeq = 0
async function check() {
  const seq = ++checkSeq
  try {
    applyEndpoint()
  } catch (err) {
    health.value = messageOf(err)
    return
  }
  const port = getHttpPort()
  health.value = '检测中'
  const ok = await healthz()
  if (seq === checkSeq) health.value = ok ? `${port} 可达` : `${port} 无响应`
}

async function onSubmit() {
  if (auth.loading) return
  missing.value = !username.value.trim() ? 'username' : !password.value ? 'password' : ''
  if (missing.value) {
    const field = missing.value === 'username' ? 'username' : 'current-password'
    form.value?.querySelector<HTMLInputElement>(`input[autocomplete="${field}"]`)?.focus()
    return
  }
  try {
    applyEndpoint()
  } catch (err) {
    ++checkSeq
    health.value = messageOf(err)
    nodeSettingsOpen.value = true
    return
  }
  const ok = await auth.login(username.value, password.value)
  if (ok) {
    await refreshProduct()
    if (auth.token) goNext()
  } else if (showStartHint.value) {
    ++checkSeq
    health.value = '登录请求未连通'
  }
}

async function onLocal() {
  const ok = await auth.enterLocal(username.value)
  if (ok) goNext()
}

onMounted(check)
</script>

<template>
  <BlankLayout>
    <div class="card">
      <div class="head">
        <NovaStatusPulse :active="healthTone === 'ok'" />
        <div>
          <h1 class="title">NovaTrader 智脑</h1>
          <p class="desc">A 股短线信号、下单与风控，一处看清</p>
        </div>
      </div>

      <form ref="form" class="form" @submit.prevent="onSubmit">
        <NtInput v-model="username" :invalid="missing === 'username'" label="账号" placeholder="用户名 / 邮箱" autocomplete="username" />
        <NtInput v-model="password" :invalid="missing === 'password'" label="密码" type="password" placeholder="••••••••" autocomplete="current-password" />

        <div class="node-box">
          <div class="node-bar">
            <p class="status" :class="`status--${healthTone}`" :role="healthTone === 'bad' ? 'alert' : 'status'" :title="`${health} · ${portLabel}`">
              <span class="status__dot" aria-hidden="true" />
              <span>{{ healthTone === 'ok' ? '后台已连接' : healthTone === 'checking' ? '正在检测后台' : health }}</span>
            </p>
            <button
              type="button"
              class="node-toggle"
              :aria-expanded="nodeSettingsOpen"
              aria-controls="login-node-settings"
              @click="toggleNodeSettings"
            >
              <span>连接设置</span>
              <span class="node-toggle__caret" :class="{ open: nodeSettingsOpen }" aria-hidden="true">▾</span>
            </button>
            <NtHint text="网页版在当前会话保存登录令牌。使用公用电脑时，请在离开前退出账号。" />
          </div>

          <div v-if="nodeSettingsOpen" id="login-node-settings" class="node-panel">
            <NtInput v-model="host" label="后台地址" mono @blur="check" />
            <div class="ports">
              <NtInput v-model="httpPort" label="HTTP 端口" mono @blur="check" />
              <NtInput v-model="wsPort" label="WebSocket 端口" mono @blur="check" />
            </div>
          </div>
        </div>

        <p v-if="missing" class="err" role="alert">{{ missing === 'username' ? '请输入账号' : '请输入密码' }}</p>
        <p v-else-if="auth.error" class="err" role="alert">{{ showStartHint ? '登录请求失败，请检查连接设置后重试。' : auth.error }}</p>

        <NtButton type="submit" variant="primary" size="lg" block :loading="auth.loading">
          {{ auth.loading ? '验证中…' : '登录' }}
        </NtButton>
        <NtButton v-if="auth.canLocal" block @click="onLocal">先进去看看（不连后台，没有真实数据）</NtButton>
      </form>


    </div>
  </BlankLayout>
</template>

<style scoped>
.card {
  width: min(420px, 100%);
  padding: 28px;
  background: var(--nt-bg-1);
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-l);
  box-shadow: var(--nt-shadow-depth);
}

.head {
  display: flex;
  gap: 16px;
  align-items: flex-start;
  margin-bottom: 24px;
}

.title {
  margin: 0;
  font-size: var(--nt-fs-hero); /* 收编自 20px 裸值（§5.3 hero 档 24 单面板≤1 组——登录页唯一焦点恰是它） */
  font-weight: 700;
  color: var(--nt-text-1);
}

.desc {
  margin: 4px 0 0;
  font-size: var(--nt-fs-panel); /* 收编自 13px（panel 档，同值） */
  color: var(--nt-text-2);
}

.form {
  display: flex;
  flex-direction: column;
  gap: 16px;
}

.node-box {
  display: flex;
  flex-direction: column;
  gap: 10px;
  padding-top: 8px;
  border-top: 1px solid var(--nt-border-0);
}

.node-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  flex-wrap: wrap;
}

.node-toggle {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  min-height: 24px;
  height: 24px;
  padding: 0 6px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-0);
  color: var(--nt-text-2);
  font-size: var(--nt-fs-micro);
  font-weight: 500;
  white-space: nowrap;
  cursor: pointer;
  transition:
    color var(--nt-transition),
    border-color var(--nt-transition),
    background var(--nt-transition);
}

.node-toggle:hover {
  color: var(--nt-text-1);
  border-color: var(--nt-border-2);
  background: var(--nt-bg-2);
}

.node-toggle__caret {
  display: inline-block;
  transition: transform var(--nt-transition);
}

.node-toggle__caret.open {
  transform: rotate(180deg);
}

.node-panel {
  display: flex;
  flex-direction: column;
  gap: 12px;
  padding: 12px;
  background: var(--nt-data-inset);
  border: 1px solid var(--nt-border-0);
  border-radius: var(--nt-radius-m);
}

.ports {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 12px;
}

.status {
  margin: 0;
  margin-right: auto;
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
}

.status__dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: currentColor;
  flex-shrink: 0;
}

.status--ok {
  color: var(--nt-success);
}

.status--bad {
  color: var(--nt-danger);
}

.err {
  margin: 0;
  font-size: var(--nt-fs-body); /* 收编自 12.5px（body 档，同值） */
  color: var(--nt-danger);
}

</style>
