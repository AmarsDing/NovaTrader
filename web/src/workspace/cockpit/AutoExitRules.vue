<script setup lang="ts">
/**
 * 自动交易与风控 ·「卖出条件」（Wave 2 Track D）：
 * - 严格 SIM 模拟盘专用（镜像后端 exit_rule.go:105）：LIVE 实盘账本呈现只读说明横幅，阐明实盘保护由 M08 R01–R19 + PB1–PB6 确定性承担；
 * - 新增挂单 / 撤单确认模态汇总：显式展示 T+1 可卖股数 / 冻结股数（「今买次日可卖」）与 14:57 收盘集合竞价意识（定时卖出 ≤14:56，尾盘清仓 14:55）；
 * - 全部读写 HTTP 调用经 withOfflineSettlement 包装，严守「没取到 ≠ 0」；
 * - 双层 34px .nt-card-head + 28px .nt-card-subbar（状态筛选 + T+1/14:57 规则提示）。
 */
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import {
  cancelExitRule,
  createExitRule,
  EXIT_KIND_LABEL,
  EXIT_STATUS_LABEL,
  listExitRules,
  type ExitKind,
  type ExitRule,
} from '@/api/trade'
import SymbolName from '@/display/SymbolName.vue'
import NtBadge from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtHint from '@/ui/NtHint.vue'
import NtInput from '@/ui/NtInput.vue'
import NtModal from '@/ui/NtModal.vue'
import NtSelect, { type SelectOption } from '@/ui/NtSelect.vue'
import { useToast } from '@/ui/useToast'
import { useAccountStore } from '@/stores/account'
import { useAuthStore } from '@/stores/auth'
import { formatDateTime } from '@/utils/time'
import { messageOf, price } from '@/utils/format'
import {
  WRITE_SETTLEMENT_TIMEOUT_MS,
  withOfflineSettlement,
  writeFailureText,
} from '@/utils/offline-guard'

const props = withDefaults(
  defineProps<{
    compactOffline?: boolean
  }>(),
  { compactOffline: false },
)

const account = useAccountStore()
const auth = useAuthStore()
const toast = useToast()

const rules = ref<ExitRule[]>([])
const state = ref<'loading' | 'ok' | 'offline' | 'error'>('loading')
const offlineReason = ref('')
const errorReason = ref('')
const busy = ref(false)
const cancelId = ref('')
const statusFilter = ref<'all' | 'active' | 'triggered' | 'cancelled'>('all')

const symbol = ref('')
/** 表单里的类型：多一个「尾盘清仓」预设，提交时转成 14:55 的定时卖出 */
const kind = ref<ExitKind | 'close_out'>('trailing_stop')
const trail = ref('5')
const atTime = ref('14:50')
const priceText = ref('')
const ratioText = ref('50')
const openText = ref('2')

interface PendingCreateSummary {
  symbol: string
  realKind: ExitKind
  kindLabel: string
  paramSummary: string
  trailPct?: number
  atTime?: string
  price?: number
  sellRatio?: number
  openMinPct?: number
  totalQty: number | null
  availableQty: number | null
  t1LockedQty: number | null
}

const confirmCreateOpen = ref(false)
const pendingCreate = ref<PendingCreateSummary | null>(null)
const confirmCancelOpen = ref(false)
const pendingCancel = ref<ExitRule | null>(null)

let ctrl: AbortController | null = null

const isSim = computed(() => account.book !== 'LIVE')
const holdingOptions = computed<SelectOption[]>(() =>
  account.positions.filter((p) => (p.quantity ?? 0) > 0).map((p) => ({ value: p.symbol, label: p.symbol })),
)
const kindOptions: SelectOption[] = [
  { value: 'trailing_stop', label: '移动止损' },
  { value: 'stop_loss', label: '固定止损' },
  { value: 'take_profit', label: '分批止盈' },
  { value: 'limit_break', label: '炸板即卖' },
  { value: 'open_weak', label: '开盘不及预期' },
  { value: 'time_exit', label: '定时卖出' },
  { value: 'close_out', label: '尾盘清仓 (14:55)' },
]
const activeCount = computed<number | null>(() =>
  state.value === 'ok' ? rules.value.filter((r) => r.status === 'active').length : null,
)
const filteredRules = computed(() => {
  if (statusFilter.value === 'all') return rules.value
  return rules.value.filter((r) => r.status === statusFilter.value)
})

function holdingShares(sym: string): { totalQty: number | null; availableQty: number | null; t1LockedQty: number | null } {
  const pos = account.positions.find((p) => p.symbol === sym)
  if (!pos) return { totalQty: null, availableQty: null, t1LockedQty: null }
  const totalQty = pos.quantity != null && Number.isFinite(pos.quantity) ? pos.quantity : null
  const availableQty = pos.available != null && Number.isFinite(pos.available) ? pos.available : null
  const t1LockedQty = totalQty != null && availableQty != null ? Math.max(0, totalQty - availableQty) : null
  return { totalQty, availableQty, t1LockedQty }
}

const selectedHoldingInfo = computed(() => {
  const sym = symbol.value || String(holdingOptions.value[0]?.value ?? '')
  return sym ? holdingShares(sym) : null
})

async function load(forceRetry = false): Promise<void> {
  ctrl?.abort()
  ctrl = new AbortController()
  const signal = ctrl.signal

  state.value = 'loading'
  offlineReason.value = ''
  errorReason.value = ''

  const res = await withOfflineSettlement(() => listExitRules('SIM'), {
    timeoutMs: 3500,
    fastFailIfOffline: !forceRetry,
    signal,
  })

  if (signal.aborted) return

  if (res.ok) {
    rules.value = res.data
    state.value = 'ok'
    return
  }

  rules.value = []
  if (res.offline) {
    state.value = 'offline'
    offlineReason.value = res.reason
  } else {
    state.value = 'error'
    errorReason.value = res.reason || '卖出条件未返回'
  }
}

function validateTimeClock(hhmm: string): boolean {
  const m = /^(\d{2}):(\d{2})$/.exec(hhmm.trim())
  if (!m) return false
  const total = Number(m[1]) * 60 + Number(m[2])
  // 镜像后端 exit_rule.go：连续竞价时段 09:31–11:29、13:00–14:56（14:57–15:00 收盘集合竞价不可撮合）
  return (total >= 9 * 60 + 31 && total <= 11 * 60 + 29) || (total >= 13 * 60 && total <= 14 * 60 + 56)
}

function prepareSubmit(): void {
  if (busy.value || auth.isViewer() || state.value === 'offline' || !isSim.value) return
  const sym = symbol.value || String(holdingOptions.value[0]?.value ?? '')
  if (!sym) {
    toast.warn('模拟盘没有持仓，挂不了卖出条件')
    return
  }
  const pct = Number(trail.value) / 100
  if (kind.value === 'trailing_stop' && !(pct >= 0.01 && pct <= 0.2)) {
    toast.warn('回撤比例要在 1%–20% 之间')
    return
  }
  const px = Number(priceText.value)
  if ((kind.value === 'stop_loss' || kind.value === 'take_profit') && !(px > 0)) {
    toast.warn('写上触发价')
    return
  }
  const ratio = Number(ratioText.value) / 100
  if (kind.value === 'take_profit' && !(ratio >= 0.1 && ratio <= 1)) {
    toast.warn('卖出比例要在 10%–100% 之间')
    return
  }
  const openMin = Number(openText.value)
  if (kind.value === 'open_weak' && !(Number.isFinite(openMin) && openMin >= -10 && openMin <= 10)) {
    toast.warn('开盘涨幅阈值要在 −10%–+10% 之间')
    return
  }
  const effectiveTime = kind.value === 'close_out' ? '14:55' : atTime.value.trim()
  if ((kind.value === 'time_exit' || kind.value === 'close_out') && !validateTimeClock(effectiveTime)) {
    toast.warn('定时卖出须在连续竞价内（09:31–11:29 或 13:00–14:56），避开 14:57 收盘集合竞价')
    return
  }

  const realKind: ExitKind = kind.value === 'close_out' ? 'time_exit' : kind.value
  const shares = holdingShares(sym)
  let paramSummary: string
  if (realKind === 'trailing_stop') paramSummary = `最高价回撤 ${Number(trail.value).toFixed(1)}% 全卖`
  else if (realKind === 'stop_loss') paramSummary = `跌破 ¥${price(px)} 全卖`
  else if (realKind === 'take_profit') paramSummary = `涨至 ¥${price(px)} 卖出 ${Math.round(ratio * 100)}%`
  else if (realKind === 'limit_break') paramSummary = '封板后开板即卖'
  else if (realKind === 'open_weak') paramSummary = `开盘涨幅低于 ${openMin >= 0 ? '+' : ''}${openMin.toFixed(1)}% 卖出`
  else paramSummary = `${effectiveTime} 触发定时卖出（避开 14:57 收盘集合竞价）`

  pendingCreate.value = {
    symbol: sym,
    realKind,
    kindLabel: kind.value === 'close_out' ? '尾盘清仓' : EXIT_KIND_LABEL[realKind] || realKind,
    paramSummary,
    trailPct: realKind === 'trailing_stop' ? pct : undefined,
    atTime: realKind === 'time_exit' ? effectiveTime : undefined,
    price: realKind === 'stop_loss' || realKind === 'take_profit' ? px : undefined,
    sellRatio: realKind === 'take_profit' ? ratio : undefined,
    openMinPct: realKind === 'open_weak' ? openMin : undefined,
    ...shares,
  }
  confirmCreateOpen.value = true
}

async function confirmCreate(): Promise<void> {
  const draft = pendingCreate.value
  if (!draft || busy.value || auth.isViewer() || !isSim.value) return
  busy.value = true
  try {
    const res = await withOfflineSettlement(
      () =>
        createExitRule({
          symbol: draft.symbol,
          kind: draft.realKind,
          trailPct: draft.trailPct,
          atTime: draft.atTime,
          price: draft.price,
          sellRatio: draft.sellRatio,
          openMinPct: draft.openMinPct,
          operator: auth.operatorName,
        }),
      { timeoutMs: WRITE_SETTLEMENT_TIMEOUT_MS, fastFailIfOffline: false },
    )
    if (res.ok) {
      rules.value = [res.data, ...rules.value]
      state.value = 'ok'
      confirmCreateOpen.value = false
      pendingCreate.value = null
      toast.success(`${draft.symbol} 已挂${EXIT_KIND_LABEL[res.data.kind] || '卖出条件'}`)
    } else if (res.offline) {
      state.value = 'offline'
      offlineReason.value = res.reason
      confirmCreateOpen.value = false
      toast.warn('卖出条件是否挂上还不确定', writeFailureText(res))
      void load(true)
    } else {
      toast.error('操作没有成功', res.reason)
    }
  } catch (e) {
    toast.error('操作没有成功', messageOf(e))
  } finally {
    busy.value = false
  }
}

function requestCancel(r: ExitRule): void {
  if (cancelId.value || auth.isViewer() || !isSim.value) return
  pendingCancel.value = r
  confirmCancelOpen.value = true
}

async function confirmCancel(): Promise<void> {
  const r = pendingCancel.value
  if (!r || cancelId.value || auth.isViewer()) return
  cancelId.value = r.id
  try {
    const res = await withOfflineSettlement(() => cancelExitRule(r.id, auth.operatorName), {
      timeoutMs: WRITE_SETTLEMENT_TIMEOUT_MS,
      fastFailIfOffline: false,
    })
    if (res.ok) {
      rules.value = rules.value.map((x) => (x.id === r.id ? res.data : x))
      confirmCancelOpen.value = false
      pendingCancel.value = null
      toast.success('卖出条件已撤销', `${r.symbol} · ${EXIT_KIND_LABEL[r.kind] || r.kind}`)
    } else if (res.offline) {
      toast.warn('是否撤销还不确定', writeFailureText(res))
      void load(true)
    } else {
      toast.error('撤单未成功', res.reason)
    }
  } catch (e) {
    toast.error('操作没有成功', messageOf(e))
  } finally {
    cancelId.value = ''
  }
}

function paramText(r: ExitRule): string {
  if (r.kind === 'trailing_stop') {
    const pct = r.trailPct != null ? `回撤 ${(r.trailPct * 100).toFixed(1)}%` : '—'
    if (r.highWater == null) return pct
    return `${pct} · 最高 ${price(r.highWater)} · 线 ${price(r.highWater * (1 - (r.trailPct ?? 0)))}`
  }
  if (r.kind === 'limit_break') return r.sealedSeen ? '今天封过板，开板即卖' : '等封板后开板'
  if (r.kind === 'time_exit') return `${r.atTime} 卖出`
  if (r.kind === 'stop_loss') return `跌破 ${price(r.price)} 全卖`
  if (r.kind === 'take_profit') return `到 ${price(r.price)} 卖 ${Math.round(r.sellRatio * 100)}%`
  if (r.kind === 'open_weak') return `开盘不到 ${(r.openMinPct ?? 0) >= 0 ? '+' : ''}${(r.openMinPct ?? 0).toFixed(1)}% 就卖`
  return '—'
}

function statusTone(s: string): string {
  if (s === 'active') return 'nd-tag--accent'
  if (s === 'triggered') return 'nd-tag--ok'
  if (s === 'failed') return 'nd-tag--danger'
  return ''
}

onMounted(() => {
  void load(false)
})

onBeforeUnmount(() => {
  ctrl?.abort()
  ctrl = null
})

defineExpose({ load })
</script>

<template>
  <section class="exit-card nt-terminal-card" aria-label="卖出条件">
    <header class="nt-card-head">
      <div class="nt-card-head__left">
        <h2 class="nt-card-head__title">卖出条件（SIM 专用）</h2>
        <NtHint
          text="严格限模拟盘持仓（镜像后端 exit_rule.go）：支持移动止损 / 固定止损 / 分批止盈 / 炸板即卖 / 开盘不及预期 / 定时卖出（≤14:56，避开 14:57 收盘集合竞价）/ 14:55 尾盘清仓。由确定性 Go 引擎按分钟线求值并经 R01–R19 风控链审核，遵循 T+1（今买次日可卖），单条仅触发一次。实盘保护由 M08 R01–R19 + PB1–PB6 承担。"
        />
        <span class="nt-card-head__meta">生效 {{ activeCount ?? '—' }}</span>
        <NtBadge v-if="!isSim" tone="warn">实盘只读</NtBadge>
        <NtBadge v-else-if="state === 'offline'" tone="warn">离线</NtBadge>
      </div>
      <div class="nt-card-head__actions">
        <NtButton size="sm" variant="quiet" :loading="state === 'loading'" @click="load(true)">刷新</NtButton>
      </div>
    </header>

    <!-- 28px 副栏：状态过滤 + T+1 / 14:57 规则提示 -->
    <div class="nt-card-subbar exit-subbar">
      <div class="nd-seg" role="tablist" aria-label="卖出条件状态过滤">
        <button
          type="button"
          role="tab"
          class="nd-seg__btn"
          :aria-selected="statusFilter === 'all'"
          @click="statusFilter = 'all'"
        >
          全部<span class="nd-mono">{{ state === 'ok' ? rules.length : '—' }}</span>
        </button>
        <button
          type="button"
          role="tab"
          class="nd-seg__btn"
          :aria-selected="statusFilter === 'active'"
          @click="statusFilter = 'active'"
        >
          生效<span class="nd-mono">{{ activeCount ?? '—' }}</span>
        </button>
        <button
          type="button"
          role="tab"
          class="nd-seg__btn"
          :aria-selected="statusFilter === 'triggered'"
          @click="statusFilter = 'triggered'"
        >
          已触发
        </button>
        <button
          type="button"
          role="tab"
          class="nd-seg__btn"
          :aria-selected="statusFilter === 'cancelled'"
          @click="statusFilter = 'cancelled'"
        >
          已撤销
        </button>
      </div>
      <span class="nt-tabular t3 exit-subbar__note">T+1 今买次日可卖 · 14:57 收盘集合竞价前须 ≤14:56</span>
    </div>

    <div class="exit-card__body">
      <!-- LIVE 实盘只读保护说明横幅 -->
      <div v-if="!isSim" class="exit-live-banner" role="status">
        <div class="exit-live-banner__head">
          <NtBadge tone="warn">LIVE 实盘隔离</NtBadge>
          <strong>卖出条件仅对 SIM 模拟盘开放（镜像后端 exit_rule.go）</strong>
        </div>
        <p class="exit-live-banner__desc">
          实盘账本的止损、跌停逃生、异动减半与流动性降仓由确定性 <strong>M08 R01–R19 风控链</strong> 与
          <strong>PB1–PB6 极端处置剧本</strong> 统一接管，防止客户端私有条件单与机构风控链冲突。如需演练条件退出，请切换至 SIM 模拟盘。
        </p>
      </div>

      <template v-else>
        <div v-if="!auth.isViewer() && state !== 'offline'" class="exit-form-wrap">
          <div class="exit-form">
            <NtSelect v-model="symbol" :options="holdingOptions" placeholder="选持仓" aria-label="持仓" />
            <NtSelect v-model="kind" :options="kindOptions" aria-label="条件类型" />
            <NtInput v-if="kind === 'trailing_stop'" v-model="trail" class="exit-form__num" type="number" mono aria-label="回撤比例（%）" placeholder="回撤%" />
            <NtInput v-else-if="kind === 'time_exit'" v-model="atTime" class="exit-form__num" mono aria-label="卖出时刻" placeholder="14:50" />
            <NtInput v-else-if="kind === 'stop_loss' || kind === 'take_profit'" v-model="priceText" class="exit-form__num" type="number" mono :aria-label="kind === 'stop_loss' ? '止损价' : '止盈价'" :placeholder="kind === 'stop_loss' ? '止损价' : '止盈价'" />
            <NtInput v-if="kind === 'take_profit'" v-model="ratioText" class="exit-form__num" type="number" mono aria-label="卖出比例（%）" placeholder="卖出%" />
            <NtInput v-else-if="kind === 'open_weak'" v-model="openText" class="exit-form__num" type="number" mono aria-label="开盘涨幅阈值（%）" placeholder="开盘%" />
            <NtButton size="sm" variant="primary" :loading="busy" :disabled="!holdingOptions.length" disabled-reason="模拟盘没有持仓" @click="prepareSubmit">挂上</NtButton>
          </div>
          <div v-if="selectedHoldingInfo" class="exit-t1-strip nt-tabular">
            <span class="t3">所选持仓 T+1 口径：</span>
            <span>总持仓 <strong>{{ selectedHoldingInfo.totalQty ?? '—' }}</strong></span>
            <span>今日可卖 <strong>{{ selectedHoldingInfo.availableQty ?? '—' }}</strong></span>
            <span :class="(selectedHoldingInfo.t1LockedQty ?? 0) > 0 ? 'warn' : 't3'">
              T+1 冻结 {{ selectedHoldingInfo.t1LockedQty ?? '—' }}<template v-if="(selectedHoldingInfo.t1LockedQty ?? 0) > 0">（今买次日可卖）</template>
            </span>
          </div>
        </div>

        <div v-if="state === 'offline' && props.compactOffline" class="exit-card__offline-inline" role="status" aria-live="polite">
          <span class="t2">卖出条件服务暂不可达（均按 — 处理）</span>
          <span class="nt-tabular t3">生效 —</span>
        </div>

        <div v-else-if="state === 'offline'" class="nt-offline-state" role="status" aria-live="polite">
          <span class="nt-offline-state__badge">离线 · 没取到 ≠ 0</span>
          <span class="nt-offline-state__title">卖出条件服务暂不可达（生效数 —）</span>
          <span class="nt-offline-state__meta">{{ offlineReason || '后端服务离线' }}</span>
          <NtButton size="sm" @click="load(true)">重试连接</NtButton>
        </div>

        <p v-else-if="state === 'loading'" class="exit-card__blank">正在同步卖出条件…</p>

        <div v-else-if="state === 'error'" class="exit-card__err" role="alert">
          <span>{{ errorReason || '卖出条件未返回。' }}</span>
          <NtButton size="sm" variant="quiet" @click="load(true)">重试</NtButton>
        </div>

        <div v-else-if="filteredRules.length" class="exit-card__table-wrap">
          <table class="nd-tbl exit-tbl">
            <thead>
              <tr>
                <th scope="col">标的</th>
                <th scope="col">条件</th>
                <th scope="col">参数</th>
                <th scope="col">状态</th>
                <th scope="col">说明</th>
                <th scope="col" class="r">操作</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="r in filteredRules.slice(0, 20)" :key="r.id">
                <td><SymbolName :code="r.symbol" mode="inline" /></td>
                <td>{{ EXIT_KIND_LABEL[r.kind] || r.kind }}</td>
                <td class="nd-mono">{{ paramText(r) }}</td>
                <td><span class="nd-tag" :class="statusTone(r.status)">{{ EXIT_STATUS_LABEL[r.status] || r.status }}</span></td>
                <td class="reason" :title="r.reason">
                  {{ r.reason || (r.status === 'active' ? `有效到 ${formatDateTime(r.validUntil)}` : '—') }}
                </td>
                <td class="r">
                  <NtButton
                    v-if="r.status === 'active' && !auth.isViewer()"
                    size="sm"
                    variant="quiet"
                    :loading="cancelId === r.id"
                    @click="requestCancel(r)"
                  >
                    撤销
                  </NtButton>
                  <span v-else class="t3">—</span>
                </td>
              </tr>
            </tbody>
          </table>
        </div>

        <p v-else class="exit-card__blank" role="status">
          <template v-if="statusFilter !== 'all'">暂无{{ EXIT_STATUS_LABEL[statusFilter] }}的卖出条件。</template>
          <template v-else-if="isSim && holdingOptions.length">暂无卖出条件。在上方选择模拟盘持仓与条件类型。</template>
          <template v-else>暂无卖出条件。</template>
        </p>
      </template>
    </div>

    <!-- 挂单确认摘要模态（含 T+1 可卖股数与 14:57 收盘集合竞价提示） -->
    <NtModal v-model:open="confirmCreateOpen" title="确认挂上 SIM 卖出条件" width="460px">
      <div v-if="pendingCreate" class="exit-confirm">
        <dl class="exit-confirm__dl">
          <div>
            <dt>标的与条件</dt>
            <dd class="nt-tabular">{{ pendingCreate.symbol }} · {{ pendingCreate.kindLabel }}</dd>
          </div>
          <div>
            <dt>触发规则</dt>
            <dd>{{ pendingCreate.paramSummary }}</dd>
          </div>
          <div>
            <dt>T+1 可卖股数（今买次日可卖）</dt>
            <dd class="nt-tabular">
              总持仓 {{ pendingCreate.totalQty ?? '—' }} · 可卖 {{ pendingCreate.availableQty ?? '—' }} · T+1 冻结
              <strong :class="(pendingCreate.t1LockedQty ?? 0) > 0 ? 'warn' : ''">
                {{ pendingCreate.t1LockedQty ?? '—' }}
              </strong>
            </dd>
          </div>
        </dl>
        <p v-if="(pendingCreate.availableQty ?? 0) === 0 && (pendingCreate.t1LockedQty ?? 0) > 0" class="exit-confirm__warn">
          注意：当前该持仓今日可卖股数为 0（全为 T+1 冻结，今买次日可卖），今日触发卖出将被 R06 拦截，仅次日起可卖。
        </p>
        <p class="exit-confirm__note">
          14:57–15:00 为收盘集合竞价时段，连续竞价卖出条件不撮合；定时卖出须 ≤14:56，触发后仍须经 R01–R19 风控链审核，单条仅触发一次。
        </p>
      </div>
      <template #footer>
        <NtButton size="sm" variant="quiet" @click="confirmCreateOpen = false">取消</NtButton>
        <NtButton size="sm" variant="primary" :loading="busy" @click="void confirmCreate()">确认挂上</NtButton>
      </template>
    </NtModal>

    <!-- 撤单确认摘要模态 -->
    <NtModal v-model:open="confirmCancelOpen" title="确认撤销 SIM 卖出条件" width="440px">
      <div v-if="pendingCancel" class="exit-confirm">
        <dl class="exit-confirm__dl">
          <div>
            <dt>标的与条件</dt>
            <dd class="nt-tabular">{{ pendingCancel.symbol }} · {{ EXIT_KIND_LABEL[pendingCancel.kind] || pendingCancel.kind }}</dd>
          </div>
          <div>
            <dt>当前参数</dt>
            <dd class="nt-tabular">{{ paramText(pendingCancel) }}</dd>
          </div>
          <div>
            <dt>当前持仓可卖 / T+1 冻结</dt>
            <dd class="nt-tabular">
              可卖 {{ holdingShares(pendingCancel.symbol).availableQty ?? '—' }} · 冻结 {{ holdingShares(pendingCancel.symbol).t1LockedQty ?? '—' }}（今买次日可卖）
            </dd>
          </div>
        </dl>
        <p class="exit-confirm__note">
          撤销后本条卖出条件立即失效，不再监听分钟线或 14:57 收盘集合竞价前定时触发；已发出的委托不受影响。
        </p>
      </div>
      <template #footer>
        <NtButton size="sm" variant="quiet" @click="confirmCancelOpen = false">保留条件</NtButton>
        <NtButton size="sm" variant="danger" :loading="Boolean(cancelId)" @click="void confirmCancel()">确认撤销</NtButton>
      </template>
    </NtModal>
  </section>
</template>

<style scoped>
.exit-subbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--nt-sp-2);
  height: 28px;
  min-height: 28px;
  padding: 0 var(--nt-sp-3);
  border-bottom: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
}

.exit-subbar__note {
  font-size: var(--nt-fs-micro);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.exit-card__body {
  display: flex;
  flex-direction: column;
  gap: var(--nt-sp-2);
  padding: var(--nt-sp-3);
  min-width: 0;
}

.exit-live-banner {
  display: flex;
  flex-direction: column;
  gap: 6px;
  padding: 10px 12px;
  border-radius: var(--nt-radius-m);
  border: 1px solid color-mix(in srgb, var(--nt-warn) 44%, var(--nt-border-1));
  background: var(--nt-warn-soft);
}

.exit-live-banner__head {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-1);
}

.exit-live-banner__desc {
  margin: 0;
  font-size: var(--nt-fs-micro);
  line-height: 17px;
  color: var(--nt-text-2);
}

.exit-form-wrap {
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.exit-form {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--nt-sp-2);
  padding: var(--nt-sp-2);
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
}

.exit-form__num {
  width: 84px;
}

.exit-t1-strip {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
  padding: 4px 10px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-bg);
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
}

.exit-t1-strip strong {
  color: var(--nt-text-1);
}

.exit-card__table-wrap {
  border: 1px solid var(--nt-border-0);
  border-radius: var(--nt-radius-m);
  background: var(--nt-data-bg);
  overflow-x: auto;
}

.exit-tbl th:first-child,
.exit-tbl td:first-child {
  padding-left: 12px;
}

.exit-tbl th:last-child,
.exit-tbl td:last-child {
  padding-right: 12px;
}

.exit-tbl td {
  height: 34px;
  font-size: var(--nt-fs-caption);
}

.exit-card__blank {
  margin: 0;
  padding: var(--nt-sp-3) var(--nt-sp-2);
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.exit-card__err {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--nt-sp-2);
  padding: var(--nt-sp-2) var(--nt-sp-3);
  border-radius: var(--nt-radius-m);
  border: 1px solid color-mix(in srgb, var(--nt-danger) 40%, transparent);
  background: var(--nt-danger-soft);
  color: var(--nt-danger);
  font-size: var(--nt-fs-caption);
}

.exit-card__offline-inline {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--nt-sp-2);
  flex-wrap: wrap;
  padding: 6px 10px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
  font-size: var(--nt-fs-micro);
}

.exit-confirm {
  display: flex;
  flex-direction: column;
  gap: var(--nt-sp-2);
}

.exit-confirm__dl {
  margin: 0;
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.exit-confirm__dl dt {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.exit-confirm__dl dd {
  margin: 2px 0 0;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-1);
}

.exit-confirm__warn {
  margin: 0;
  padding: 8px 10px;
  border-radius: var(--nt-radius-s);
  border: 1px solid color-mix(in srgb, var(--nt-warn) 44%, var(--nt-border-0));
  background: var(--nt-warn-soft);
  color: var(--nt-warn);
  font-size: var(--nt-fs-micro);
  line-height: 16px;
}

.exit-confirm__note {
  margin: 0;
  font-size: var(--nt-fs-micro);
  line-height: 16px;
  color: var(--nt-text-2);
}

.t2 {
  color: var(--nt-text-2);
}

.t3 {
  color: var(--nt-text-3);
}

.warn {
  color: var(--nt-warn);
}

.reason {
  max-width: 240px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--nt-text-2);
}
</style>
