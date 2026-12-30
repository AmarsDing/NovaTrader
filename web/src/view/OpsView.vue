<script setup lang="ts">
/**
 * 运维值守面板（W2-TE 曜石终端升级）：
 * - 全面迁移至 Obsidian `.nt-terminal-card` + 单行 34px `.nt-card-head`；
 * - 顶部 KPI 条实测接入 getOpsReadiness() / getOpsDb() / getOpsNats() / getOpsGpu()（统一经 withOfflineSettlement）；
 * - 数据库备份等写盘恢复动作严格按 Owner 角色门禁（非 Owner 显示禁用原因），彻底清除内部开发注释与说明墙；
 * - 严守「没取到 ≠ 0」数据纪律与全令牌 var(--nt-*)。
 */
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import {
  BACKUP_CONFIRM,
  getOpsDb,
  getOpsGpu,
  getOpsNats,
  getOpsReadiness,
  opsStatus,
  runBackup,
  type BackupResult,
  type OpsDb,
  type OpsGpu,
  type OpsNats,
  type OpsNode,
  type OpsReadiness,
} from '@/api/ops'
import { router } from '@/router'
import { useAuthStore } from '@/stores/auth'
import NtSourceTable from '@/display/NtSourceTable.vue'
import { opsNodeStatus, toOpsSourceRow } from '@/display/source-rows'
import NtBadge, { type BadgeTone } from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtErrorGuide from '@/ui/NtErrorGuide.vue'
import NtHint from '@/ui/NtHint.vue'
import NtInput from '@/ui/NtInput.vue'
import NtStatusDot from '@/ui/NtStatusDot.vue'
import NtTable, { type NtTableColumn } from '@/ui/NtTable.vue'
import { clock, messageOf } from '@/utils/format'
import { withOfflineSettlement } from '@/utils/offline-guard'

interface OpsModelRow extends OpsNode {
  latency?: string
}

const auth = useAuthStore()
const isOwner = computed(() => auth.user?.role === 'owner')

const services = ref<OpsNode[]>([])
const sources = ref<OpsNode[]>([])
const models = ref<OpsModelRow[]>([])
const resources = ref<OpsNode[]>([])
const statusLoaded = ref(false)

const readiness = ref<OpsReadiness | null>(null)
const readinessLoaded = ref(false)
const opsDb = ref<OpsDb | null>(null)
const dbLoaded = ref(false)
const opsNats = ref<OpsNats | null>(null)
const natsLoaded = ref(false)
const opsGpu = ref<OpsGpu | null>(null)
const gpuLoaded = ref(false)

const error = ref('')
const loading = ref(false)
let activeCtrl: AbortController | null = null

type NodeRow = Record<string, unknown> & { name: string; status: string; detail: string; latency?: string }

const baseColumns: NtTableColumn<NodeRow>[] = [
  { key: 'name', title: '名称' },
  { key: 'status', title: '状态' },
  { key: 'detail', title: '说明' },
  { key: 'monitor', title: '' },
]
const modelColumns: NtTableColumn<NodeRow>[] = [
  { key: 'name', title: '名称' },
  { key: 'status', title: '状态' },
  { key: 'latency', title: '延迟' },
  { key: 'detail', title: '说明' },
  { key: 'monitor', title: '' },
]

const opsRows = computed(() => sources.value.map(toOpsSourceRow))

function dotStatus(status: string) {
  return opsNodeStatus(status).dot
}
function nodeStatusText(status: string): string {
  return opsNodeStatus(status).text
}

async function fetchAll(quiet = false) {
  activeCtrl?.abort()
  activeCtrl = new AbortController()
  if (!quiet) {
    loading.value = true
    error.value = ''
  }

  const opts = {
    timeoutMs: 3500,
    fastFailIfOffline: quiet,
    signal: activeCtrl.signal,
  }

  const [statusRes, readyRes, dbRes, natsRes, gpuRes] = await Promise.all([
    withOfflineSettlement(() => opsStatus(), opts),
    withOfflineSettlement(() => getOpsReadiness(), opts),
    withOfflineSettlement(() => getOpsDb(), opts),
    withOfflineSettlement(() => getOpsNats(), opts),
    withOfflineSettlement(() => getOpsGpu(), opts),
  ])

  // 切换面板时 activeCtrl 可能已为空或指向下一批请求。
  if (opts.signal.aborted) return
  loading.value = false

  if (statusRes.ok) {
    services.value = statusRes.data.services
    sources.value = statusRes.data.sources
    models.value = statusRes.data.models as OpsModelRow[]
    resources.value = statusRes.data.resources
    statusLoaded.value = true
    error.value = ''
  } else if (!quiet) {
    services.value = []
    sources.value = []
    models.value = []
    resources.value = []
    statusLoaded.value = false
    error.value = statusRes.offline ? statusRes.reason : messageOf(statusRes.error)
  }

  if (readyRes.ok) {
    readiness.value = readyRes.data
    readinessLoaded.value = true
  } else if (!quiet) {
    readiness.value = null
    readinessLoaded.value = false
  }

  if (dbRes.ok) {
    opsDb.value = dbRes.data
    dbLoaded.value = true
  } else if (!quiet) {
    opsDb.value = null
    dbLoaded.value = false
  }

  if (natsRes.ok) {
    opsNats.value = natsRes.data
    natsLoaded.value = true
  } else if (!quiet) {
    opsNats.value = null
    natsLoaded.value = false
  }

  if (gpuRes.ok) {
    opsGpu.value = gpuRes.data
    gpuLoaded.value = true
  } else if (!quiet) {
    opsGpu.value = null
    gpuLoaded.value = false
  }
}

async function load() {
  await fetchAll(false)
}

const QUIET_POLL_MS = 30_000
let pollTimer: ReturnType<typeof setInterval> | undefined

onMounted(() => {
  void load()
  pollTimer = setInterval(() => {
    if (document.hidden) return
    void fetchAll(true)
  }, QUIET_POLL_MS)
})

onBeforeUnmount(() => {
  activeCtrl?.abort()
  activeCtrl = null
  if (pollTimer) clearInterval(pollTimer)
})

function openMonitor() {
  void router.push('/monitor')
}

function openMonitorEntity(name: string) {
  void router.push({ path: '/monitor', query: { node: name } })
}

const summary = computed(() => {
  if (!statusLoaded.value) return { red: null as number | null, warn: null as number | null, total: null as number | null }
  let red = 0
  let warn = 0
  let total = 0
  const tally = (dot: string) => {
    total += 1
    if (dot === 'warn' || dot === 'stale') warn += 1
    else if (dot !== 'live' && dot !== 'off') red += 1
  }
  for (const row of [...services.value, ...models.value, ...resources.value]) tally(dotStatus(row.status))
  for (const row of opsRows.value) tally(row.status)
  return { red, warn, total }
})

const readinessTone = computed<BadgeTone>(() => {
  if (!readinessLoaded.value || !readiness.value) return 'neutral'
  if (readiness.value.blockers.length === 0) return 'success'
  return readiness.value.blockers.some((b) => b.severity === 'danger' || b.state === 'down') ? 'danger' : 'warn'
})

const dbKpi = computed(() => {
  if (!dbLoaded.value || !opsDb.value) {
    return { main: '—', sub: '数据库连接未核验', tone: '' }
  }
  const pool = opsDb.value.pool
  const pct = pool?.usedPct != null ? `${Math.round(pool.usedPct)}%` : '—'
  const main = opsDb.value.sizePretty || (pool ? `池 ${pct}` : '—')
  const conn = opsDb.value.connections
    ? `活跃 ${opsDb.value.connections.active}/${opsDb.value.connections.total}`
    : pool
      ? `在用 ${pool.inUse}/${pool.maxOpen || '∞'}`
      : '池未返回'
  const slow = opsDb.value.slowAvailable ? ` · 慢查 ${opsDb.value.slowTop.length}` : ''
  const tone = pool?.usedPct != null && pool.usedPct >= 85 ? 'warn' : ''
  return { main, sub: `池 ${pct} · ${conn}${slow}`, tone }
})

const natsKpi = computed(() => {
  if (!natsLoaded.value || !opsNats.value) {
    return { main: '—', sub: '消息总线未核验', tone: '' }
  }
  if (!opsNats.value.connected) {
    return { main: '已断开', sub: opsNats.value.note || 'NATS 未连通', tone: 'danger' }
  }
  const lag = opsNats.value.lagTotal
  const pending = opsNats.value.pendingTotal
  const streamMsgs = opsNats.value.stream ? ` · 流消息 ${opsNats.value.stream.messages}` : ''
  return {
    main: lag != null ? `${lag} 积压` : '在线',
    sub: `待确认 ${pending ?? '—'} · 消费者 ${opsNats.value.consumers.length}${streamMsgs}`,
    tone: lag != null && lag > 0 ? 'warn' : '',
  }
})

const gpuKpi = computed(() => {
  if (!gpuLoaded.value || !opsGpu.value) {
    return { main: '—', sub: '算力遥测未核验', tone: '' }
  }
  const g0 = opsGpu.value.gpuAvailable && opsGpu.value.gpus.length ? opsGpu.value.gpus[0] : null
  if (!g0) {
    const queue = opsGpu.value.brainInFlight != null ? `在飞 ${opsGpu.value.brainInFlight}` : '无 GPU 指标'
    return { main: '—', sub: opsGpu.value.gpuNote || queue, tone: '' }
  }
  const mem = g0.memTotalMiB > 0 ? `${(g0.memUsedMiB / 1024).toFixed(1)}/${(g0.memTotalMiB / 1024).toFixed(0)} GiB` : '—'
  const util = g0.utilPct >= 0 ? `${Math.round(g0.utilPct)}%` : '—'
  const temp = g0.tempC >= 0 ? `${Math.round(g0.tempC)}°C` : '—'
  const power = g0.powerW >= 0 ? `${Math.round(g0.powerW)}W` : '—'
  const tone = g0.tempC >= 85 ? 'danger' : g0.tempC >= 75 ? 'warn' : ''
  return {
    main: mem,
    sub: `${g0.name || 'GPU'} · 算力 ${util} · ${temp} · ${power}`,
    tone,
  }
})

const blocks = computed(() => [
  { title: '服务', rows: services.value, extra: false },
  { title: '数据源', rows: sources.value, extra: false },
  { title: '模型', rows: models.value, extra: true },
  { title: '本机资源', rows: resources.value, extra: false },
])

// 写盘恢复动作（数据库备份）：严格 Owner 门禁 + 二次口令确认
const asking = ref(false)
const phrase = ref('')
const busy = ref(false)
const backupResult = ref<BackupResult | null>(null)
const backupError = ref('')

const ownerDisabledReason = computed(() => (isOwner.value ? '' : '仅 Owner 角色可执行写盘恢复操作'))
const canRun = computed(() => isOwner.value && phrase.value.trim() === BACKUP_CONFIRM && !busy.value)
const sizeText = computed(() => {
  const size = backupResult.value?.size
  if (size == null) return '大小未返回'
  if (size < 1024 * 1024) return `${(size / 1024).toFixed(1)} KB`
  return `${(size / 1048576).toFixed(2)} MB`
})
const durationText = computed(() => {
  const ms = backupResult.value?.durationMs
  return ms == null ? '耗时未返回' : `${ms} ms`
})

function startBackup() {
  if (!isOwner.value) return
  backupError.value = ''
  backupResult.value = null
  phrase.value = ''
  asking.value = true
}

function cancelBackup() {
  if (busy.value) return
  asking.value = false
  phrase.value = ''
}

async function doBackup() {
  if (!canRun.value) return
  busy.value = true
  backupError.value = ''
  backupResult.value = null
  try {
    backupResult.value = await runBackup(phrase.value.trim())
    asking.value = false
    phrase.value = ''
  } catch (err) {
    backupError.value = messageOf(err)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <div class="ops-page">
    <!-- 顶部 Obsidian 总览与 KPI 遥测带 -->
    <section class="nt-terminal-card" aria-label="运维总览与基础设施遥测">
      <header class="nt-card-head ops-head">
        <div class="nt-card-head__left">
          <h1 class="nt-card-head__title">运维值守</h1>
          <NtHint text="聚合管理网关节点状态、就绪闸门、PostgreSQL 连接池、NATS 消费者积压与 GPU 算力遥测；每 30 秒静默刷新，未取到一律显 —。" />
          <NtBadge :tone="readinessTone" dot>
            {{ !readinessLoaded ? '闸门未核验' : readiness?.blockers.length ? `阻塞 ${readiness.blockers.length} 项` : '闸门就绪' }}
          </NtBadge>
          <span v-if="readinessLoaded && readiness?.asOf" class="nt-card-head__meta nt-tabular">
            探针 {{ clock(readiness.asOf) }}
          </span>
        </div>
        <div class="nt-card-head__actions">
          <NtButton size="sm" variant="ghost" @click="openMonitor">监控大屏</NtButton>
          <NtButton size="sm" variant="primary" :loading="loading" @click="load">刷新</NtButton>
        </div>
      </header>

      <div class="ops-kpis" aria-label="运维核心指标">
        <div class="ops-kpi" data-testid="kpi-nodes">
          <span class="ops-kpi__k">节点总览</span>
          <span
            class="ops-kpi__v nt-tabular"
            :class="{ danger: (summary.red ?? 0) > 0, warn: !(summary.red ?? 0) && (summary.warn ?? 0) > 0 }"
          >
            <template v-if="statusLoaded">{{ summary.total }}<small>节点</small></template>
            <template v-else>—</template>
          </span>
          <span class="ops-kpi__s nt-tabular">
            <template v-if="statusLoaded">
              异常 {{ summary.red }} · 预警 {{ summary.warn }}
            </template>
            <template v-else>管理网关未返回</template>
          </span>
        </div>

        <div class="ops-kpi" data-testid="kpi-readiness">
          <span class="ops-kpi__k">运行就绪闸门</span>
          <span
            class="ops-kpi__v nt-tabular"
            :class="{
              danger: readinessLoaded && readinessTone === 'danger',
              warn: readinessLoaded && readinessTone === 'warn',
            }"
          >
            <template v-if="readinessLoaded && readiness">
              {{ readiness.gates.filter((g) => g.state === 'ok').length }}<small>/ {{ readiness.gates.length }}</small>
            </template>
            <template v-else>—</template>
          </span>
          <span class="ops-kpi__s">
            <template v-if="readinessLoaded && readiness">
              {{ readiness.blockers.length ? `阻塞：${readiness.blockers.map((b) => b.gate).join('、')}` : '全部闸门通过' }}
            </template>
            <template v-else>探针接口未返回</template>
          </span>
        </div>

        <div class="ops-kpi" data-testid="kpi-db">
          <span class="ops-kpi__k">PostgreSQL 存储</span>
          <span class="ops-kpi__v nt-tabular" :class="dbKpi.tone">{{ dbKpi.main }}</span>
          <span class="ops-kpi__s nt-tabular">{{ dbKpi.sub }}</span>
        </div>

        <div class="ops-kpi" data-testid="kpi-nats">
          <span class="ops-kpi__k">NATS 总线积压</span>
          <span class="ops-kpi__v nt-tabular" :class="natsKpi.tone">{{ natsKpi.main }}</span>
          <span class="ops-kpi__s nt-tabular">{{ natsKpi.sub }}</span>
        </div>

        <div class="ops-kpi" data-testid="kpi-gpu">
          <span class="ops-kpi__k">GPU / 算力</span>
          <span class="ops-kpi__v nt-tabular" :class="gpuKpi.tone">{{ gpuKpi.main }}</span>
          <span class="ops-kpi__s nt-tabular">{{ gpuKpi.sub }}</span>
        </div>
      </div>
    </section>

    <NtErrorGuide :error="error" context="运维状态" retry="重试" :retry-loading="loading" @retry="load" />

    <!-- 节点健康双栏矩阵 -->
    <div class="ops-grid">
      <section v-for="block in blocks" :key="block.title" class="nt-terminal-card" :aria-label="block.title">
        <header class="nt-card-head ops-head">
          <div class="nt-card-head__left">
            <h2 class="nt-card-head__title">{{ block.title }}</h2>
            <span class="nt-card-head__meta nt-tabular">
              {{ statusLoaded ? `${block.rows.length} 项` : '— 项' }}
            </span>
          </div>
        </header>
        <div class="ops-table-body">
          <NtSourceTable v-if="block.title === '数据源'" variant="ops" :ops="opsRows" :empty="statusLoaded ? '暂无数据源状态' : loading ? '正在读取数据源状态…' : '数据源状态没取到，不代表数据源正常'" />
          <NtTable
            v-else
            :columns="block.extra ? modelColumns : baseColumns"
            :rows="block.rows as NodeRow[]"
            row-key="name"
            :empty="statusLoaded ? '暂无节点记录' : loading ? '正在读取节点状态…' : '节点状态没取到，不代表节点正常；稍后会自动重试'"
          >
            <template #cell-name="{ value, row }">
              <span class="cell-name">
                <NtStatusDot
                  :status="dotStatus(row.status)"
                  :label="nodeStatusText(row.status)"
                  :title="row.status || '状态未返回'"
                />{{ value }}
              </span>
            </template>
            <template #cell-status="{ value }">{{ value || '—' }}</template>
            <template #cell-latency="{ value }">{{ value || '—' }}</template>
            <template #cell-detail="{ value }">{{ value || '—' }}</template>
            <template #cell-monitor="{ row }">
              <NtButton size="sm" variant="quiet" @click="openMonitorEntity(row.name)">定位大屏</NtButton>
            </template>
          </NtTable>
        </div>
      </section>
    </div>

    <!-- Owner 门禁恢复操作卡（数据库备份） -->
    <section class="nt-terminal-card" aria-label="Owner 恢复与备份操作">
      <header class="nt-card-head ops-head">
        <div class="nt-card-head__left">
          <h2 class="nt-card-head__title">数据库备份与恢复操作</h2>
          <NtHint text="在后端执行 pg_dump 写出到备份目录（NT_BACKUP_DIR，默认 backups/）。写盘操作需 Owner 角色与二次确认口令，成败均写入审计日志。" />
          <NtBadge :tone="isOwner ? 'accent' : 'neutral'" dot>
            {{ isOwner ? 'Owner 已授权' : '需 Owner 权限' }}
          </NtBadge>
        </div>
        <div class="nt-card-head__actions">
          <NtButton
            v-if="!asking"
            size="sm"
            variant="ghost"
            :disabled="!isOwner || busy"
            :disabled-reason="ownerDisabledReason"
            data-testid="ops-backup-trigger"
            @click="startBackup"
          >
            备份数据库
          </NtButton>
        </div>
      </header>

      <div class="ops-recovery-body">
        <div v-if="asking" class="confirm">
          <NtInput
            v-model="phrase"
            :label="`输入 ${BACKUP_CONFIRM} 确认`"
            :placeholder="BACKUP_CONFIRM"
            mono
            :disabled="busy"
          />
          <div class="actions">
            <NtButton size="sm" variant="primary" :disabled="!canRun" :loading="busy" @click="doBackup">
              执行备份
            </NtButton>
            <NtButton size="sm" variant="quiet" :disabled="busy" @click="cancelBackup">取消</NtButton>
          </div>
        </div>
        <NtErrorGuide :error="backupError" />
        <p v-if="backupResult" class="result">
          已写出 <b>{{ backupResult.path }}</b>（{{ sizeText }}，{{ durationText }}，库 {{ backupResult.database }}）
        </p>
        <p v-else-if="!asking" class="ops-recovery-idle">
          {{ isOwner ? '就绪 · 点击右上角「备份数据库」发起二次确认备份。' : '当前账号为非 Owner 角色，写盘恢复操作已锁定。' }}
        </p>
      </div>
    </section>
  </div>
</template>

<style scoped>
.ops-page {
  display: flex;
  flex-direction: column;
  gap: 12px;
  min-width: 0;
}

.ops-head {
  flex-wrap: nowrap;
  height: var(--nt-card-head-h, 34px);
}

.ops-kpis {
  display: grid;
  grid-template-columns: repeat(5, minmax(0, 1fr));
  background: var(--nt-bg-1);
}

.ops-kpi {
  display: grid;
  gap: 2px;
  padding: 8px 14px 10px;
  min-width: 0;
}

.ops-kpi + .ops-kpi {
  border-left: 1px solid var(--nt-border-0);
}

.ops-kpi__k {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.ops-kpi__v {
  font-size: var(--nt-fs-num-lg);
  line-height: 24px;
  font-weight: 600;
  color: var(--nt-text-0);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.ops-kpi__v small {
  margin-left: 3px;
  font-family: var(--nt-font-sans);
  font-size: var(--nt-fs-caption);
  font-weight: 400;
  color: var(--nt-text-3);
}

.ops-kpi__v.warn {
  color: var(--nt-warn);
}

.ops-kpi__v.danger {
  color: var(--nt-danger);
}

.ops-kpi__s {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.ops-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 12px;
  align-items: start;
}

.ops-table-body {
  background: var(--nt-data-bg);
}

.ops-recovery-body {
  padding: 12px;
  display: grid;
  gap: 8px;
  background: var(--nt-data-bg);
}

.ops-recovery-idle {
  margin: 0;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.actions {
  display: flex;
  gap: 8px;
  flex-wrap: wrap;
}

.confirm {
  display: flex;
  flex-direction: column;
  gap: 8px;
  max-width: 380px;
}

.result {
  margin: 0;
  font-size: var(--nt-fs-body);
  color: var(--nt-text-2);
  word-break: break-all;
}

.result b {
  font-family: var(--nt-font-mono);
  font-weight: 500;
  color: var(--nt-text-1);
}

.cell-name {
  display: inline-flex;
  align-items: center;
  gap: 8px;
}

@media (max-width: 1120px) {
  .ops-kpis {
    grid-template-columns: repeat(auto-fit, minmax(160px, 1fr));
  }

  .ops-grid {
    grid-template-columns: minmax(0, 1fr);
  }
}
</style>
