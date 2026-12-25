<script setup lang="ts">
/**
 * 底栏 chrome（不进 dock）：链路健康（含 /healthz RTT + WS 包龄 + 点击重连）、
 * 账本与 real admission 授权状态、openHalted 禁开新仓标识、风控模式、Kill Switch、未读通知、核心指数与上海时段钟。
 */
import { computed, getCurrentInstance, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { getIndexSnapshot, type IndexQuoteView } from '@/api/indexSnapshot'
import { healthz } from '@/api/system'
import NtStatusDot, { type DotStatus } from '@/ui/NtStatusDot.vue'
import { linkStatus, statusOf } from '@/ui/status-map'
import { useAccountStore } from '@/stores/account'
import { useAdmissionStore } from '@/stores/admission'
import { useNotifyStore } from '@/stores/notify'
import { useRiskStore } from '@/stores/risk'
import { clock, pnlClass, ppText, price } from '@/utils/format'
import { serverDate } from '@/utils/server-clock'
import { formatClock, SESSION_TEXT, sessionOf } from '@/utils/time'
import { getHttpPort, getWsPort } from '@/utils/endpoint'
import { desiredTopics, isLive, link, restartLink } from '@/ws/hub'
import { getWorkbench } from '@/workspace/inject'

const props = withDefaults(
  defineProps<{
    workspaceMode?: 'cockpit' | 'dock'
  }>(),
  { workspaceMode: 'cockpit' },
)

const emit = defineEmits<{
  (e: 'navigate', target: 'trade' | 'notify' | 'risk' | 'pipeline'): void
}>()

const instance = getCurrentInstance()
const risk = useRiskStore()
const account = useAccountStore()
const admission = useAdmissionStore()
const notify = useNotifyStore()

/** 底栏时段钟走 P2-10 服务端钟（未校准回退本地）：时段文案与时钟同上海历。 */
const now = ref(serverDate())
const indices = ref<IndexQuoteView[]>([])
const healthRttMs = ref<number | null>(null)
let timer: ReturnType<typeof setInterval> | undefined
let indexTimer: ReturnType<typeof setInterval> | undefined
let rttTimer: ReturnType<typeof setInterval> | undefined
let disposed = false

async function refreshIndices() {
  try {
    const snap = await getIndexSnapshot()
    if (!disposed) indices.value = snap.indices.filter((i) => i.found).slice(0, 3)
  } catch {
    /* 离线或测试环境静默忽略，不阻塞状态栏 */
  }
}

async function probeHealthRtt() {
  const started = typeof performance !== 'undefined' ? performance.now() : Date.now()
  try {
    const ok = await healthz()
    if (disposed) return
    if (ok) {
      const elapsed = (typeof performance !== 'undefined' ? performance.now() : Date.now()) - started
      healthRttMs.value = Math.max(1, Math.round(elapsed))
    } else {
      healthRttMs.value = null
    }
  } catch {
    if (!disposed) healthRttMs.value = null
  }
}

watch(
  () => link.health,
  (h) => {
    if (h !== 'ok') healthRttMs.value = null
    else if (healthRttMs.value === null) void probeHealthRtt()
  },
)

const sessionText = computed(() => SESSION_TEXT[sessionOf(now.value)])
const clockText = computed(() => formatClock(now.value))
/** 链路文案只从链路五态册取（§7.1/§10 全局 chrome，一字锁定）：色调与状态词同源。 */
const healthStatus = computed<DotStatus>(() => (link.health === 'ok' ? 'ok' : link.health === 'down' ? 'down' : 'off'))
const healthRttText = computed(() =>
  link.health === 'ok' && healthRttMs.value !== null ? `${healthRttMs.value}ms` : '—',
)
/** 推送通道全 live（心跳证据齐）取「在线」呼吸态；open/connecting 未就绪记陈旧；idle 记关闭。 */
const wsStatus = computed<DotStatus>(() =>
  isLive() ? 'live' : link.ws === 'open' || link.ws === 'connecting' ? 'stale' : link.ws === 'idle' ? 'off' : 'down',
)
const wsAgeText = computed(() => {
  if (!link.lastAt) return '—'
  const ageSec = Math.max(0, Math.floor((now.value.getTime() - link.lastAt.getTime()) / 1000))
  return ageSec < 60 ? `${ageSec}s` : `${Math.floor(ageSec / 60)}m`
})
const wsTooltip = computed(() => {
  const base = `推送通道 ${getWsPort()} · ${linkStatus(wsStatus.value).text} · 包龄 ${wsAgeText.value}（点击立即重连）`
  return link.error ? `${base} · ${link.error}` : base
})
const recoveryText = computed(() => {
  if (link.sync === 'ready') return '同步已完成'
  if (link.sync === 'syncing') return '权威状态同步中'
  if (link.sync === 'required') return '待恢复 · 未完成核对'
  return '尚未同步'
})
const accountHint = computed(() =>
  account.checkedAt ? `账户最近读取 ${clock(new Date(account.checkedAt))}` : '账户尚未读取',
)
const riskHint = computed(() => (risk.checkedAt ? `风控最近读取 ${clock(new Date(risk.checkedAt))}` : '风控尚未读取'))
const riskCurrent = computed(() => risk.ready && isLive())
const killText = computed(() =>
  riskCurrent.value
    ? statusOf(risk.killActive ? 'risk.active' : 'risk.standby').text
    : statusOf(risk.killActive ? 'risk.unverified_active' : 'risk.unverified').text,
)

/** 实盘授权级别严格绑定 useAdmissionStore()（彻底消除写死 LIVE · 未授权）。 */
const authzText = computed(() => {
  if (account.book !== 'LIVE') return 'SIM 撮合'
  if (!admission.checkedAt && !admission.liveEnabled) return 'LIVE · 待核对'
  if (admission.liveEnabled && admission.brokerConnected) return 'LIVE · 已授权'
  if (admission.liveEnabled && !admission.brokerConnected) return 'LIVE · 通道离线'
  return 'LIVE · 未授权'
})
const authzClass = computed(() => {
  if (account.book !== 'LIVE') return 'accent'
  if (!admission.checkedAt && !admission.liveEnabled) return 'muted'
  if (admission.liveEnabled && admission.brokerConnected) return 'warn'
  return 'danger'
})
const authzHint = computed(() => {
  if (account.book !== 'LIVE') return '模拟账本撮合授权在位；点击进入执行舱'
  if (!admission.checkedAt && !admission.liveEnabled) return '正在核对实盘准入信封（GetAdmission）'
  if (admission.liveEnabled && admission.brokerConnected) return '实盘准入与券商通道均就绪（逐单二次确认生效）'
  if (admission.liveEnabled && !admission.brokerConnected) return '实盘准入已开启但券商通道离线，暂不可提交'
  return '实盘执行通道尚未获准或未完成 20 日模拟盘准入，提交保持禁用；切换到 SIM 可继续模拟'
})

/** 主题健康依赖 hub 的内部计数器，跟着秒针与最后收包时刻重算。 */
const topics = computed(() => {
  void link.lastAt
  void now.value
  return desiredTopics().join(' · ')
})

function onReconnect() {
  restartLink()
  void probeHealthRtt()
}

function routeClick(target: 'trade' | 'notify' | 'risk' | 'pipeline', dockPanel: string) {
  if (instance?.vnode.props?.onNavigate) {
    emit('navigate', target)
    return
  }
  if (props.workspaceMode === 'dock' || getWorkbench()) {
    getWorkbench()?.openPanel(dockPanel)
  }
}

/* G3 任务栏未读徽标：无 tauri badge 插件的零依赖替代——窗口标题前缀。 */
let baseTitle = ''
const stopTitleWatch = watch(
  () => notify.unread,
  (n) => {
    document.title = n > 0 ? `(${n > 99 ? '99+' : n}) ${baseTitle}` : baseTitle
  },
)

onMounted(() => {
  baseTitle = document.title || 'NovaTrader'
  admission.ensureFresh()
  timer = setInterval(() => {
    now.value = serverDate()
  }, 1000)
  void refreshIndices()
  indexTimer = setInterval(() => {
    if (!document.hidden) void refreshIndices()
  }, 30_000)
  if (link.health === 'ok') void probeHealthRtt()
  rttTimer = setInterval(() => {
    if (!document.hidden && link.health === 'ok') void probeHealthRtt()
  }, 15_000)
  notify.start()
})

onBeforeUnmount(() => {
  disposed = true
  clearInterval(timer)
  clearInterval(indexTimer)
  clearInterval(rttTimer)
  stopTitleWatch()
  if (baseTitle) document.title = baseTitle
})
</script>

<template>
  <footer class="bar">
    <!-- 簇 1：链路、RTT、包龄与权威同步（主告警色只落在此处，点击可立即重连） -->
    <div class="cluster cluster--link">
      <button
        type="button"
        class="cell cell--btn"
        :title="`admin ${getHttpPort()} · ${linkStatus(healthStatus).text} · RTT ${healthRttText}（点击测速与重连）`"
        @click="onReconnect"
      >
        <NtStatusDot :status="healthStatus" />
        <span>admin {{ getHttpPort() }} · {{ linkStatus(healthStatus).text }}</span>
        <span class="cell__rtt mono">{{ healthRttText }}</span>
      </button>
      <button
        type="button"
        class="cell cell--ws cell--btn"
        :class="{ pending: Boolean(link.error) }"
        :role="link.error ? 'status' : undefined"
        :title="wsTooltip"
        @click="onReconnect"
      >
        <NtStatusDot :status="wsStatus" />
        <span class="cell__ws-main">推送通道 {{ getWsPort() }} · {{ linkStatus(wsStatus).text }}</span>
        <span class="cell__age mono">{{ wsAgeText }}</span>
        <span v-if="link.error" class="cell__ws-err">· {{ link.error }}</span>
      </button>
      <div
        class="cell cell--recovery"
        :class="{ pending: link.sync === 'required' || link.sync === 'syncing', muted: link.sync === 'idle' }"
        :title="link.error || recoveryText"
      >{{ recoveryText }}</div>
    </div>

    <!-- 簇 2：账本、实盘准入授权、禁开新仓、风控模式与急停 -->
    <div class="cluster cluster--risk">
      <div
        class="cell book"
        :class="{ live: account.book === 'LIVE', muted: !account.accountOk || !isLive() }"
        :title="accountHint"
      >
        {{ account.book === 'LIVE' ? 'LIVE 实盘' : 'SIM 模拟' }} · {{ account.accountOk && isLive() ? '账户已核对' : '账户待核对' }}
      </div>
      <div
        v-if="account.openHalted"
        class="cell halt"
        :title="account.haltReason || '账户当前处于禁止新开仓状态'"
      >禁开新仓</div>
      <button
        type="button"
        class="cell authz"
        :class="authzClass"
        :title="authzHint"
        @click="routeClick('trade', 'trade-bar')"
      >授权 {{ authzText }}</button>
      <div class="cell" :class="{ muted: !riskCurrent }" :title="riskHint">模式 {{ riskCurrent ? risk.mode : '待核对' }}</div>
      <button
        type="button"
        class="cell cell--btn"
        :class="{ warn: risk.killActive, muted: !riskCurrent && !risk.killActive }"
        :title="riskHint"
        @click="routeClick('risk', 'risk-chain')"
      >Kill Switch {{ killText }}</button>
      <button
        type="button"
        class="cell bell"
        :class="{ has: notify.unread > 0 }"
        @click="routeClick('notify', 'notify-center')"
      >
        通知<template v-if="notify.unread > 0"> {{ ' ' }}{{ notify.unread > 99 ? '99+' : notify.unread }}</template>
      </button>
    </div>

    <!-- 簇 3：核心指数 -->
    <div v-if="indices.length" class="cluster cluster--indices">
      <div class="cell indices mono">
        <span v-for="idx in indices" :key="idx.code" class="idx-item">
          {{ idx.name }}
          <strong :class="pnlClass(idx.pctChg)">
            {{ price(idx.last) }} {{ idx.pctChg > 0 ? '+' : '' }}{{ ppText(idx.pctChg, 2) }}
          </strong>
        </span>
      </div>
    </div>

    <!-- 簇 4：实时性、订阅与上海时段钟 -->
    <div class="cluster cluster--meta">
      <div class="cell dim" :class="{ live: isLive() }">{{ isLive() ? '数据实时' : '不是实时' }}</div>
      <div class="cell topics" :title="topics">订阅 {{ topics }}</div>
      <div class="cell clock">{{ sessionText }} · {{ clockText }}</div>
    </div>
  </footer>
</template>

<style scoped>
.bar {
  display: flex;
  align-items: center;
  gap: 8px;
  height: var(--nt-footer-h, 26px);
  max-height: var(--nt-footer-h, 26px);
  padding: 0 12px;
  flex-wrap: nowrap;
  overflow: hidden;
  font-size: var(--nt-fs-micro);
  line-height: 1;
  color: var(--nt-text-3);
  background: var(--nt-bg-1);
  border-top: 1px solid var(--nt-border-1);
}

.cluster {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  flex-shrink: 0;
}

.cluster + .cluster {
  border-left: 1px solid var(--nt-border-0);
  padding-left: 8px;
}

.cluster--link {
  flex: 0 1 auto;
  overflow: hidden;
}

.cluster--indices {
  flex: 0 2 auto;
  overflow: hidden;
}

.cluster--meta {
  margin-left: auto;
  flex: 0 1 auto;
  overflow: hidden;
}

.cell {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  flex-shrink: 0;
  white-space: nowrap;
}

.cell--btn {
  height: calc(var(--nt-footer-h, 26px) - 6px);
  min-height: 0;
  padding: 0 4px;
  border: none;
  border-radius: var(--nt-radius-s);
  background: transparent;
  font: inherit;
  color: inherit;
  cursor: pointer;
  transition: background var(--nt-transition), color var(--nt-transition);
}

.cell--btn:hover {
  background: var(--nt-bg-2);
  color: var(--nt-text-1);
}

.cell--btn:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 1px;
}

.cell--ws {
  min-width: 0;
  flex-shrink: 1;
  overflow: hidden;
}

.cell--recovery {
  flex-shrink: 0;
}

.cell__ws-main,
.cell__rtt,
.cell__age {
  flex-shrink: 0;
}

.cell__rtt,
.cell__age {
  color: var(--nt-text-3);
}

.cell__ws-err {
  min-width: 0;
  max-width: 180px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--nt-warn);
}

.cell.warn {
  color: var(--nt-danger);
  font-weight: 600;
}

.cell.halt {
  padding: 1px 6px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-danger-soft);
  color: var(--nt-danger);
  font-weight: 600;
}

.cell.pending {
  color: var(--nt-warn);
}

.cell.muted {
  color: var(--nt-text-3);
}

.book {
  font-weight: 600;
  color: var(--nt-text-2);
}

.book.live {
  color: var(--nt-warn);
}

.book.muted {
  font-weight: 500;
  color: var(--nt-text-3);
}

.authz {
  height: calc(var(--nt-footer-h, 26px) - 6px);
  min-height: 0;
  line-height: 1;
  padding: 0 4px;
  border: none;
  border-radius: var(--nt-radius-s);
  background: transparent;
  font: inherit;
  font-size: var(--nt-fs-micro);
  font-weight: 500;
  cursor: pointer;
  transition: background var(--nt-transition), color var(--nt-transition);
}

.authz:hover {
  text-decoration: none;
  background: var(--nt-bg-2);
}

.authz:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 1px;
}

.authz.accent {
  color: var(--nt-accent);
}

.authz.warn {
  color: var(--nt-warn);
  font-weight: 600;
}

.authz.danger {
  color: var(--nt-danger);
  font-weight: 600;
}

.authz.muted {
  color: var(--nt-text-3);
}

.bell {
  height: calc(var(--nt-footer-h, 26px) - 6px);
  min-height: 0;
  line-height: 1;
  padding: 0 4px;
  border: none;
  border-radius: var(--nt-radius-s);
  background: none;
  color: var(--nt-text-3);
  font: inherit;
  font-size: var(--nt-fs-micro);
  cursor: pointer;
}

.bell.has {
  color: var(--nt-accent);
  font-weight: 600;
}

.bell:hover {
  text-decoration: underline;
}

.cell.dim.live {
  color: var(--nt-text-2);
}

/* 订阅主题是排障信息，窄屏先让它走，保住时钟与指数 */
@media (max-width: 1599px) {
  .topics {
    display: none;
  }
}

.topics {
  min-width: 0;
  flex-shrink: 2;
  overflow: hidden;
  text-overflow: ellipsis;
  max-width: 14vw;
  color: var(--nt-text-3);
}

.clock,
.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

.clock {
  color: var(--nt-text-2);
}

/* 1366 屏放不下三个指数：靠换行 + 单行高度，让放不下的整只让位。
   不能直接裁：「2,741.63」被切成「2,74」看上去仍像一个真价格。 */
.indices {
  display: flex;
  flex-wrap: wrap;
  align-content: flex-start;
  flex-shrink: 1;
  min-width: 0;
  height: 16px;
  line-height: 16px;
  overflow: hidden;
  gap: 8px;
}

.idx-item {
  flex: none;
  white-space: nowrap;
}

.idx-item strong.up {
  color: var(--nt-up);
}

.idx-item strong.down {
  color: var(--nt-down);
}
</style>
