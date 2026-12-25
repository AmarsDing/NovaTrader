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
import { getHost, getHttpPort, getWsPort, setHost, setHttpPort, setWsPort } from '@/utils/endpoint'
import { messageOf } from '@/utils/format'

const router = useRouter()
const route = useRoute()
const auth = useAuthStore()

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
  host.value = setHost(host.value)
  httpPort.value = String(setHttpPort(httpPort.value))
  wsPort.value = String(setWsPort(wsPort.value))
}

async function check() {
  try {
    applyEndpoint()
  } catch (err) {
    health.value = messageOf(err)
    return
  }
  const port = getHttpPort()
  health.value = (await healthz()) ? `${port} 可达` : `${port} 无响应`
}

async function onSubmit() {
  try {
    applyEndpoint()
  } catch (err) {
    health.value = messageOf(err)
    return
  }
  const ok = await auth.login(username.value, password.value)
  if (ok) goNext()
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

      <form class="form" @submit.prevent="onSubmit">
        <NtInput v-model="username" label="账号" placeholder="用户名 / 邮箱" autocomplete="username" />
        <NtInput v-model="password" label="密码" type="password" placeholder="••••••••" autocomplete="current-password" />

        <div class="node-box">
          <div class="node-bar">
            <p class="status" :class="`status--${healthTone}`" role="status" :title="`${health} · ${portLabel}`">
              <span class="status__dot" aria-hidden="true" />
              <span>{{ healthTone === 'ok' ? '后台已连接' : healthTone === 'checking' ? '正在检测后台' : '连不上后台，请先启动后台服务' }}</span>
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
          </div>

          <div v-if="nodeSettingsOpen" id="login-node-settings" class="node-panel">
            <NtInput v-model="host" label="后台地址" mono @blur="check" />
            <div class="ports">
              <NtInput v-model="httpPort" label="HTTP 端口" mono @blur="check" />
              <NtInput v-model="wsPort" label="WebSocket 端口" mono @blur="check" />
            </div>
          </div>
        </div>

        <p v-if="auth.error" class="err" role="alert">{{ auth.error }}<span v-if="showStartHint">——先启动后台服务（admin）再登录</span></p>

        <NtButton type="submit" variant="primary" block :loading="auth.loading">
          {{ auth.loading ? '验证中…' : '登录' }}
        </NtButton>
        <NtButton v-if="auth.canLocal" block @click="onLocal">先进去看看（不连后台，没有真实数据）</NtButton>
      </form>

      <p class="hint">登录凭证只保存在这台电脑的系统凭据库里。没连上后台时，界面会写「没取到」，不会编数字。</p>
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

.hint {
  margin: 16px 0 0;
  font-size: var(--nt-fs-caption);
  line-height: 1.5;
  color: var(--nt-text-3);
}
</style>
