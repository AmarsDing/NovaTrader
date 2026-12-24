<script setup lang="ts">
/**
 * 自动交易与风控 ·「卖出条件」（V2-3D 接入 offline-guard 有界离线收敛）：
 * - 给模拟盘持仓挂移动止损、炸板即卖、定时卖出、固定止损、分批止盈、开盘不及预期、尾盘清仓（14:55）；
 * - 使用 withOfflineSettlement 绑定有界超时与离线熔断，后端 admin(:2001) 离线时立即落入结构化空态，
 *   绝不挂死在「读取中」，且离线时不伪造「生效 0」。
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
import NtSelect, { type SelectOption } from '@/ui/NtSelect.vue'
import { useToast } from '@/ui/useToast'
import { useAccountStore } from '@/stores/account'
import { useAuthStore } from '@/stores/auth'
import { formatDateTime } from '@/utils/time'
import { messageOf, price } from '@/utils/format'
import { withOfflineSettlement } from '@/utils/offline-guard'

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

const symbol = ref('')
/** 表单里的类型：多一个「尾盘清仓」预设，提交时转成 14:55 的定时卖出 */
const kind = ref<ExitKind | 'close_out'>('trailing_stop')
const trail = ref('5')
const atTime = ref('14:50')
const priceText = ref('')
const ratioText = ref('50')
const openText = ref('2')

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
  { value: 'close_out', label: '尾盘清仓' },
]
const activeCount = computed<number | null>(() =>
  state.value === 'ok' ? rules.value.filter((r) => r.status === 'active').length : null,
)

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

async function submit(): Promise<void> {
  if (busy.value || auth.isViewer() || state.value === 'offline') return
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
  const realKind: ExitKind = kind.value === 'close_out' ? 'time_exit' : kind.value
  busy.value = true
  try {
    const res = await withOfflineSettlement(
      () =>
        createExitRule({
          symbol: sym,
          kind: realKind,
          trailPct: realKind === 'trailing_stop' ? pct : undefined,
          atTime: kind.value === 'close_out' ? '14:55' : realKind === 'time_exit' ? atTime.value.trim() : undefined,
          price: realKind === 'stop_loss' || realKind === 'take_profit' ? px : undefined,
          sellRatio: realKind === 'take_profit' ? ratio : undefined,
          openMinPct: realKind === 'open_weak' ? openMin : undefined,
          operator: auth.operatorName,
        }),
      { timeoutMs: 3500, fastFailIfOffline: false },
    )
    if (res.ok) {
      rules.value = [res.data, ...rules.value]
      state.value = 'ok'
      toast.success(`${sym} 已挂${EXIT_KIND_LABEL[res.data.kind] || '卖出条件'}`)
    } else if (res.offline) {
      state.value = 'offline'
      offlineReason.value = res.reason
      toast.warn('后端离线，卖出条件未提交', res.reason)
    } else {
      toast.error('操作没有成功', res.reason)
    }
  } catch (e) {
    toast.error('操作没有成功', messageOf(e))
  } finally {
    busy.value = false
  }
}

async function cancel(r: ExitRule): Promise<void> {
  if (cancelId.value || auth.isViewer()) return
  cancelId.value = r.id
  try {
    const next = await cancelExitRule(r.id, auth.operatorName)
    rules.value = rules.value.map((x) => (x.id === r.id ? next : x))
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
        <h2 class="nt-card-head__title">卖出条件</h2>
        <NtHint
          text="给模拟盘持仓挂自动卖出条件（移动止损 / 固定止损 / 分批止盈 / 炸板即卖 / 开盘不及预期 / 定时卖出 / 14:55 尾盘清仓）。每根分钟线收盘后由确定性 Go 引擎求值，触发后按规则生成卖单并经 R01–R17 风控链审核，遵循 T+1，单条仅触发一次。实盘通道不开放。"
        />
        <span class="nt-card-head__meta">生效 {{ activeCount ?? '—' }}</span>
        <NtBadge v-if="state === 'offline'" tone="warn">离线</NtBadge>
      </div>
      <div class="nt-card-head__actions">
        <NtButton size="sm" variant="quiet" :loading="state === 'loading'" @click="load(true)">刷新</NtButton>
      </div>
    </header>

    <div class="exit-card__body">
      <div v-if="isSim && !auth.isViewer() && state !== 'offline'" class="exit-form">
        <NtSelect v-model="symbol" :options="holdingOptions" placeholder="选持仓" aria-label="持仓" />
        <NtSelect v-model="kind" :options="kindOptions" aria-label="条件类型" />
        <NtInput v-if="kind === 'trailing_stop'" v-model="trail" class="exit-form__num" type="number" mono aria-label="回撤比例（%）" placeholder="回撤%" />
        <NtInput v-else-if="kind === 'time_exit'" v-model="atTime" class="exit-form__num" mono aria-label="卖出时刻" placeholder="14:50" />
        <NtInput v-else-if="kind === 'stop_loss' || kind === 'take_profit'" v-model="priceText" class="exit-form__num" type="number" mono :aria-label="kind === 'stop_loss' ? '止损价' : '止盈价'" :placeholder="kind === 'stop_loss' ? '止损价' : '止盈价'" />
        <NtInput v-if="kind === 'take_profit'" v-model="ratioText" class="exit-form__num" type="number" mono aria-label="卖出比例（%）" placeholder="卖出%" />
        <NtInput v-else-if="kind === 'open_weak'" v-model="openText" class="exit-form__num" type="number" mono aria-label="开盘涨幅阈值（%）" placeholder="开盘%" />
        <NtButton size="sm" variant="primary" :loading="busy" :disabled="!holdingOptions.length" disabled-reason="模拟盘没有持仓" @click="submit">挂上</NtButton>
      </div>

      <p v-if="!isSim" class="exit-card__blank">卖出条件只用于模拟盘，切到模拟账户后使用。</p>

      <div v-else-if="state === 'offline' && props.compactOffline" class="exit-card__offline-inline" role="status" aria-live="polite">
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

      <div v-else-if="rules.length" class="exit-card__table-wrap">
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
            <tr v-for="r in rules.slice(0, 20)" :key="r.id">
              <td><SymbolName :code="r.symbol" mode="inline" /></td>
              <td>{{ EXIT_KIND_LABEL[r.kind] || r.kind }}</td>
              <td class="nd-mono">{{ paramText(r) }}</td>
              <td><span class="nd-tag" :class="statusTone(r.status)">{{ EXIT_STATUS_LABEL[r.status] || r.status }}</span></td>
              <td class="reason" :title="r.reason">
                {{ r.reason || (r.status === 'active' ? `有效到 ${formatDateTime(r.validUntil)}` : '—') }}
              </td>
              <td class="r">
                <NtButton v-if="r.status === 'active' && !auth.isViewer()" size="sm" variant="quiet" :loading="cancelId === r.id" @click="cancel(r)">撤销</NtButton>
              </td>
            </tr>
          </tbody>
        </table>
      </div>

      <p v-else class="exit-card__blank">暂无活跃卖出条件。在上方选模拟盘持仓与条件类型挂上。</p>
    </div>
  </section>
</template>

<style scoped>
.exit-card__body {
  display: flex;
  flex-direction: column;
  gap: var(--nt-sp-2);
  padding: var(--nt-sp-3);
  min-width: 0;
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

.t2 {
  color: var(--nt-text-2);
}

.t3 {
  color: var(--nt-text-3);
}

.reason {
  max-width: 240px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--nt-text-2);
}
</style>
