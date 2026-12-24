<script setup lang="ts">
/**
 * 日计划（业务深度方案第二期 N-04）：盘前读今天的计划，收盘后与当天成交对账并写下一交易日的计划。
 * - 读：情绪预判、总仓位上限、关注清单（触发条件、单票上限）；
 * - 对账：计划内几只有买入、计划外买了哪些；
 * - 写：整份保存（覆盖），只读角色只能看。
 * 下一交易日按自然日跳过周末估算，节假日请手动改日期。
 */
import { computed, onBeforeUnmount, reactive, ref, watch } from 'vue'
import { getDayPlan, saveDayPlan, type DayPlan, type DayPlanItem } from '@/api/journal'
import SymbolName from '@/display/SymbolName.vue'
import NtButton from '@/ui/NtButton.vue'
import NtHint from '@/ui/NtHint.vue'
import { useAccountStore } from '@/stores/account'
import { useAuthStore } from '@/stores/auth'
import { messageOf, price, ratioPct } from '@/utils/format'
import { withOfflineSettlement } from '@/utils/offline-guard'
import { normalizeCode } from '@/utils/symbol'
import { formatDate } from '@/utils/time'
import { serverNow } from '@/utils/server-clock'

const props = withDefaults(
  defineProps<{
    mode: 'pre' | 'post'
    /** 可选显式账本（缺省跟随 accountStore.book）。 */
    book?: 'SIM' | 'LIVE'
    /** 嵌入抽屉紧凑模式。 */
    compact?: boolean
  }>(),
  {
    book: undefined,
    compact: false,
  },
)
const emit = defineEmits<{ (e: 'pick', symbol: string): void }>()
const account = useAccountStore()
const auth = useAuthStore()

function nextTradingDay(from: number): string {
  const d = new Date(from + 86_400_000)
  // 周六跳到周一、周日跳到周一（上海时间近似，节假日手动改）
  const dow = new Date(formatDate(d) + 'T12:00:00+08:00').getUTCDay()
  const add = dow === 6 ? 2 : dow === 0 ? 1 : 0
  return formatDate(new Date(d.getTime() + add * 86_400_000))
}

const today = formatDate(serverNow())
const viewDate = ref(today)
const editDate = ref(props.mode === 'post' ? nextTradingDay(serverNow()) : today)
const plan = ref<DayPlan | null>(null)
const state = ref<'loading' | 'ok' | 'offline' | 'error'>('loading')
const editing = ref(false)
const busy = ref(false)
const err = ref('')
const form = reactive<{ outlook: string; cap: string; items: DayPlanItem[] }>({ outlook: '', cap: '', items: [] })
let loadCtrl: AbortController | null = null
let disposed = false

const book = computed<'SIM' | 'LIVE'>(() => {
  const raw = props.book ?? account.book
  return raw === 'LIVE' ? 'LIVE' : 'SIM'
})

async function load(forceRetry = false) {
  loadCtrl?.abort()
  const ctrl = new AbortController()
  loadCtrl = ctrl
  state.value = 'loading'
  err.value = ''
  const res = await withOfflineSettlement(() => getDayPlan(book.value, viewDate.value), {
    timeoutMs: 3000,
    fastFailIfOffline: !forceRetry,
    signal: ctrl.signal,
  })
  if (disposed || ctrl.signal.aborted) return
  if (res.ok) {
    plan.value = res.data
    state.value = 'ok'
  } else if (res.offline) {
    plan.value = null
    err.value = res.reason
    state.value = 'offline'
  } else {
    plan.value = null
    err.value = res.reason
    state.value = 'error'
  }
}
watch([viewDate, book], () => void load(false), { immediate: true })

onBeforeUnmount(() => {
  disposed = true
  loadCtrl?.abort()
})

async function startEdit() {
  err.value = ''
  let base: DayPlan | null
  try {
    base = await getDayPlan(book.value, editDate.value)
  } catch {
    base = null
  }
  form.outlook = base?.outlook ?? ''
  form.cap = base && base.positionCap > 0 ? String(Math.round(base.positionCap * 100)) : ''
  form.items = base?.items.length ? base.items.map((it) => ({ ...it, maxPct: Math.round(it.maxPct * 100) })) : [{ symbol: '', trigger: '', maxPct: 0, note: '' }]
  editing.value = true
}

function addRow() {
  if (form.items.length < 30) form.items.push({ symbol: '', trigger: '', maxPct: 0, note: '' })
}

async function save() {
  err.value = ''
  const cap = form.cap.trim() ? Number(form.cap) / 100 : 0
  if (!Number.isFinite(cap) || cap < 0 || cap > 1) {
    err.value = '仓位上限填 0 到 100 之间的百分数'
    return
  }
  const items = form.items
    .map((it) => ({ symbol: normalizeCode(it.symbol.trim()) || it.symbol.trim().toUpperCase(), trigger: it.trigger.trim(), maxPct: (Number(it.maxPct) || 0) / 100, note: it.note.trim() }))
    .filter((it) => it.symbol)
  busy.value = true
  try {
    await saveDayPlan({ account: book.value, date: editDate.value, outlook: form.outlook, positionCap: cap, items, operator: auth.operatorName })
    editing.value = false
    if (editDate.value === viewDate.value) await load()
  } catch (e) {
    err.value = messageOf(e)
  } finally {
    busy.value = false
  }
}

const checkBy = computed(() => new Map((plan.value?.check.items ?? []).map((c) => [c.symbol, c])))
</script>

<template>
  <div class="plan" :class="{ 'is-compact': compact }">
    <div class="plan__head">
      <span class="plan__t">{{ mode === 'pre' ? '今日计划' : '计划对账' }}</span>
      <NtHint text="日计划：收盘后写下一交易日的情绪预判、总仓位上限与关注清单（每只票的触发条件和单票上限），第二天盘前在这里看，收盘后自动与当天成交对账：计划内买了几只、计划外买了哪些。" />
      <span class="nd-mono t3">{{ viewDate }}</span>
      <span v-if="plan?.updatedAt" class="t3">· {{ plan.operator || '—' }} 更新于 {{ plan.updatedAt.slice(5, 16).replace('T', ' ') }}</span>
      <NtButton v-if="!editing" size="sm" variant="ghost" @click="load(true)">刷新</NtButton>
      <NtButton v-if="!editing && !auth.isViewer()" size="sm" class="plan__btn" @click="startEdit">{{ mode === 'post' ? '写下一交易日计划' : '编辑计划' }}</NtButton>
    </div>

    <template v-if="!editing">
      <p v-if="state === 'loading'" class="muted">读取中</p>
      <p v-else-if="state === 'offline'" class="muted">计划对账离线 · 读数 —</p>
      <p v-else-if="state === 'error'" class="muted">计划没有返回：{{ err }}</p>
      <p v-else-if="!plan?.found" class="muted">这天还没有计划。{{ mode === 'post' ? '收盘后可以写下一交易日的计划。' : '' }}</p>
      <template v-else-if="plan">
        <p v-if="plan.outlook" class="outlook">{{ plan.outlook }}</p>
        <p class="muted">
          总仓位上限 {{ plan.positionCap > 0 ? ratioPct(plan.positionCap, 0) : '不设' }} · 关注 {{ plan.items.length }} 只
          <template v-if="mode === 'post'"> · 计划内买入 {{ plan.check.tradedPlanned }} / {{ plan.check.planned }}</template>
        </p>
        <table v-if="plan.items.length" class="nd-tbl">
          <thead>
            <tr>
              <th scope="col">标的</th>
              <th scope="col">触发条件</th>
              <th scope="col" class="r">单票上限</th>
              <th scope="col">今天</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="it in plan.items" :key="it.symbol" tabindex="0" @click="emit('pick', it.symbol)" @keydown.enter.prevent="emit('pick', it.symbol)">
              <td><SymbolName :code="it.symbol" mode="inline" :clickable="false" /></td>
              <td class="wrap">{{ it.trigger || '—' }}</td>
              <td class="r nd-mono">{{ it.maxPct > 0 ? ratioPct(it.maxPct, 0) : '—' }}</td>
              <td>
                <span v-if="checkBy.get(it.symbol)?.traded" class="nd-tag nd-tag--accent">已买 {{ checkBy.get(it.symbol)?.buyQty }} 股 @{{ price(checkBy.get(it.symbol)?.buyAvg ?? null) }}</span>
                <span v-else class="t3">未买入</span>
              </td>
            </tr>
          </tbody>
        </table>
        <p v-if="plan.check.offPlan.length" class="muted warn">计划外买入：{{ plan.check.offPlan.join('、') }}</p>
      </template>
    </template>

    <form v-else class="edit" @submit.prevent="save">
      <label class="edit__f">
        <span>计划日期</span>
        <input v-model="editDate" type="date" aria-label="计划日期" />
      </label>
      <label class="edit__f">
        <span>总仓位上限 %</span>
        <input v-model="form.cap" type="number" min="0" max="100" step="5" placeholder="不设" aria-label="总仓位上限百分比" />
      </label>
      <label class="edit__f edit__f--wide">
        <span>情绪预判与要点</span>
        <textarea v-model="form.outlook" rows="2" maxlength="500" aria-label="情绪预判与要点" />
      </label>
      <table class="nd-tbl edit__tbl">
        <thead><tr><th scope="col">代码</th><th scope="col">触发条件</th><th scope="col" class="r">单票上限 %</th><th scope="col"><span class="sr">删除</span></th></tr></thead>
        <tbody>
          <tr v-for="(it, i) in form.items" :key="i">
            <td><input v-model="it.symbol" type="text" placeholder="600519" aria-label="代码" /></td>
            <td><input v-model="it.trigger" type="text" placeholder="例如：竞价高开 0–3% 且量比大于 3" aria-label="触发条件" /></td>
            <td class="r"><input v-model.number="it.maxPct" type="number" min="0" max="100" step="5" aria-label="单票上限百分比" /></td>
            <td><button type="button" class="nd-link" @click="form.items.splice(i, 1)">删</button></td>
          </tr>
        </tbody>
      </table>
      <p v-if="err" class="err" role="alert">{{ err }}</p>
      <div class="edit__acts">
        <button type="button" class="nd-link" @click="addRow">加一行</button>
        <NtButton size="sm" variant="quiet" @click="editing = false">取消</NtButton>
        <NtButton type="submit" size="sm" variant="primary" :loading="busy">保存</NtButton>
      </div>
    </form>
  </div>
</template>

<style scoped>
.plan {
  margin-top: 16px;
  padding-top: 12px;
  border-top: 1px solid var(--nt-border-0);
}

.plan.is-compact {
  margin-top: 0;
  padding-top: 0;
  border-top: 0;
}

.plan__head {
  display: flex;
  align-items: center;
  gap: 8px;
  min-height: 32px;
  font-size: var(--nt-fs-caption);
}

.plan__t {
  font-weight: 600;
  color: var(--nt-text-2);
}

.plan__btn {
  margin-left: auto;
}

.outlook {
  margin: 8px 0 0;
  font-size: var(--nt-fs-body);
  line-height: 22px;
  color: var(--nt-text-1);
  max-width: 72ch;
}

.muted {
  margin: 8px 0;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.warn {
  color: var(--nt-warn);
}

.edit {
  display: flex;
  flex-wrap: wrap;
  gap: 8px 12px;
  margin-top: 8px;
}

.edit__f {
  display: grid;
  gap: 4px;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.edit__f--wide {
  flex: 1 1 100%;
}

.edit input,
.edit textarea {
  width: 100%;
  min-width: 0;
  padding: 4px 8px;
  border: 0;
  border-radius: var(--nt-ctl-radius, var(--nt-radius-s));
  background: var(--nt-field-bg, var(--nt-bg-0));
  box-shadow: inset 0 0 0 1px var(--nt-field-border, var(--nt-border-1));
  color: var(--nt-text-1);
  font: inherit;
  font-size: var(--nt-fs-caption);
}

.edit__tbl {
  flex: 1 1 100%;
}

.edit__tbl td {
  height: 36px;
}

.edit__acts {
  display: flex;
  align-items: center;
  gap: 12px;
  margin-left: auto;
}

.err {
  flex: 1 1 100%;
  margin: 0;
  font-size: var(--nt-fs-caption);
  color: var(--nt-danger);
}

.sr {
  position: absolute;
  width: 1px;
  height: 1px;
  overflow: hidden;
  clip: rect(0 0 0 0);
}

.t3 {
  color: var(--nt-text-3);
}
</style>
