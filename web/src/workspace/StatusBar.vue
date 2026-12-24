<script setup lang="ts">
/**
 * 底栏 chrome（不进 dock）：链路健康、账本、交易模式、Kill Switch、未读通知、WS 主题、上海时段钟。
 */
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { getIndexSnapshot, type IndexQuoteView } from '@/api/indexSnapshot'
import NtStatusDot, { type DotStatus } from '@/ui/NtStatusDot.vue'
import { linkStatus, statusOf } from '@/ui/status-map'
import { useAccountStore } from '@/stores/account'
import { useNotifyStore } from '@/stores/notify'
import { useRiskStore } from '@/stores/risk'
import { clock, pnlClass, ppText, price } from '@/utils/format'
import { serverDate } from '@/utils/server-clock'
import { formatClock, SESSION_TEXT, sessionOf } from '@/utils/time'
import { getHttpPort, getWsPort } from '@/utils/endpoint'
import { desiredTopics, isLive, link } from '@/ws/hub'
import { getWorkbench } from '@/workspace/inject'

const risk = useRiskStore()
const account = useAccountStore()
const notify = useNotifyStore()

/** 底栏时段钟走 P2-10 服务端钟（未校准回退本地）：时段文案与时钟同上海历。 */
const now = ref(serverDate())
const indices = ref<IndexQuoteView[]>([])
let timer: ReturnType<typeof setInterval> | undefined
let indexTimer: ReturnType<typeof setInterval> | undefined

async function refreshIndices() {
  try {
    const snap = await getIndexSnapshot()
    indices.value = snap.indices.filter((i) => i.found).slice(0, 3)
  } catch {
    /* 离线或测试环境静默忽略，不阻塞状态栏 */
  }
}

const sessionText = computed(() => SESSION_TEXT[sessionOf(now.value)])
const clockText = computed(() => formatClock(now.value))
/** 链路文案只从链路五态册取（§7.1/§10 全局 chrome，一字锁定）：色调与状态词同源。 */
const healthStatus = computed<DotStatus>(() => (link.health === 'ok' ? 'ok' : link.health === 'down' ? 'down' : 'off'))
/** 推送通道全 live（心跳证据齐）取「在线」呼吸态；open/connecting 未就绪记陈旧；idle 记关闭。 */
const wsStatus = computed<DotStatus>(() =>
  isLive() ? 'live' : link.ws === 'open' || link.ws === 'connecting' ? 'stale' : link.ws === 'idle' ? 'off' : 'down',
)
const wsTooltip = computed(() => {
  const base = `推送通道 ${getWsPort()} · ${linkStatus(wsStatus.value).text}`
  return link.error ? `${base} · ${link.error}` : base
})
const recoveryText = computed(() => {
  if (link.sync === 'ready') return '同步已完成'
  if (link.sync === 'syncing') return '权威状态同步中'
  if (link.sync === 'required') return '待恢复 · 未完成核对'
  return '尚未同步'
})
const accountHint = computed(() => account.checkedAt ? `账户最近读取 ${clock(new Date(account.checkedAt))}` : '账户尚未读取')
const riskHint = computed(() => risk.checkedAt ? `风控最近读取 ${clock(new Date(risk.checkedAt))}` : '风控尚未读取')
const riskCurrent = computed(() => risk.ready && isLive())
const killText = computed(() =>
  riskCurrent.value
    ? statusOf(risk.killActive ? 'risk.active' : 'risk.standby').text
    : statusOf(risk.killActive ? 'risk.unverified_active' : 'risk.unverified').text,
)
/** 授权级别徽标（N9 阶梯）：SIM 撮合=青；LIVE 逐单确认=琥珀；LIVE 未验收=红且禁提交。 */
const authzText = computed(() => account.book === 'LIVE' ? 'LIVE · 未授权' : 'SIM 撮合')
const authzClass = computed(() => account.book === 'LIVE' ? 'danger' : 'accent')
const authzHint = computed(() => account.book === 'LIVE'
  ? '实盘执行通道尚未验收，提交保持禁用；切换到 SIM 可继续模拟'
  : '模拟账本撮合授权在位；LIVE 钥匙另行验收（点击开下单条）')
/** 主题健康依赖 hub 的内部计数器，跟着秒针与最后收包时刻重算。 */
const topics = computed(() => {
  void link.lastAt
  void now.value
  return desiredTopics().join(' · ')
})

function openNotify() {
  getWorkbench()?.openPanel('notify-center')
}

/* G3 任务栏未读徽标：无 tauri badge 插件的零依赖替代——窗口标题前缀。
   popout 宿主页不挂本组件，互不抢标题。 */
let baseTitle = ''
const stopTitleWatch = watch(
  () => notify.unread,
  (n) => {
    document.title = n > 0 ? `(${n > 99 ? '99+' : n}) ${baseTitle}` : baseTitle
  },
)

onMounted(() => {
  baseTitle = document.title || 'NovaTrader'
  timer = setInterval(() => {
    now.value = serverDate()
  }, 1000)
  void refreshIndices()
  indexTimer = setInterval(() => {
    if (!document.hidden) void refreshIndices()
  }, 30_000)
  notify.start()
})

onBeforeUnmount(() => {
  clearInterval(timer)
  clearInterval(indexTimer)
  stopTitleWatch()
  if (baseTitle) document.title = baseTitle
})
</script>

<template>
  <footer class="bar">
    <!-- 簇 1：链路与权威同步（主告警色只落在此处，下游单元保持静默层级） -->
    <div class="cluster cluster--link">
      <div class="cell">
        <NtStatusDot :status="healthStatus" />
        <span>admin {{ getHttpPort() }} · {{ linkStatus(healthStatus).text }}</span>
      </div>
      <div
        class="cell cell--ws"
        :class="{ pending: Boolean(link.error) }"
        :role="link.error ? 'status' : undefined"
        :title="wsTooltip"
      >
        <NtStatusDot :status="wsStatus" />
        <span class="cell__ws-main">推送通道 {{ getWsPort() }} · {{ linkStatus(wsStatus).text }}</span>
        <span v-if="link.error" class="cell__ws-err">· {{ link.error }}</span>
      </div>
      <div
        class="cell"
        :class="{ pending: link.sync === 'required' || link.sync === 'syncing', muted: link.sync === 'idle' }"
        :title="link.error || recoveryText"
      >{{ recoveryText }}</div>
    </div>

    <!-- 簇 2：账本、授权、风控模式与急停 -->
    <div class="cluster cluster--risk">
      <div class="cell book" :class="{ live: account.book === 'LIVE', muted: !account.accountOk || !isLive() }" :title="accountHint">
        {{ account.book === 'LIVE' ? 'LIVE 实盘' : 'SIM 模拟' }} · {{ account.accountOk && isLive() ? '账户已核对' : '账户待核对' }}
      </div>
      <button
        type="button"
        class="cell authz"
        :class="authzClass"
        :title="authzHint"
        @click="getWorkbench()?.openPanel('trade-bar')"
      >授权 {{ authzText }}</button>
      <div class="cell" :class="{ muted: !riskCurrent }" :title="riskHint">模式 {{ riskCurrent ? risk.mode : '待核对' }}</div>
      <div class="cell" :class="{ warn: risk.killActive, muted: !riskCurrent && !risk.killActive }" :title="riskHint">Kill Switch {{ killText }}</div>
      <button type="button" class="cell bell" :class="{ has: notify.unread > 0 }" @click="openNotify">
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
  gap: 5px;
  flex-shrink: 0;
  white-space: nowrap;
}

.cell--ws {
  min-width: 0;
  flex-shrink: 1;
  overflow: hidden;
}

.cell__ws-main {
  flex-shrink: 0;
}

.cell__ws-err {
  min-width: 0;
  max-width: 200px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--nt-warn);
}

.cell.warn {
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

.authz.danger {
  color: var(--nt-danger);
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

.topics {
  min-width: 0;
  flex-shrink: 2;
  overflow: hidden;
  text-overflow: ellipsis;
  max-width: 14vw;
  color: var(--nt-text-3);
}

.clock {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  color: var(--nt-text-2);
}

.indices {
  display: inline-flex;
  min-width: 0;
  flex-shrink: 2;
  overflow: hidden;
  gap: 10px;
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

.idx-item strong.up {
  color: var(--nt-up);
}

.idx-item strong.down {
  color: var(--nt-down);
}
</style>
