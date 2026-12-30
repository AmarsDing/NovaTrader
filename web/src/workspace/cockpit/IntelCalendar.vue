<script setup lang="ts">
/**
 * 情报与追踪 ·「事件日历」（业务深度方案第二期 N-07 + Wave 2 Track C）：
 * - 未来 30 天有明确日期的事件：解禁、业绩披露、减持窗口、股东大会、分红、政策；
 * - 快捷登记表单收纳进「+ 登记」NtModal 弹窗，消除卡片内持久化表单杂乱；
 * - 接入 withOfflineSettlement() + AbortSignal 透传，离线 <1s 收敛；
 * - 所有 <SymbolName> 均传 :clickable="false" 避免双触发或 Dock 模式弹出。
 */
import { computed, nextTick, onBeforeUnmount, onMounted, ref } from 'vue'
import { CALENDAR_KIND_LABEL, createCalendar, deleteCalendar, listCalendar, type CalendarEvent } from '@/api/intel'
import SymbolName from '@/display/SymbolName.vue'
import NtBadge from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtHint from '@/ui/NtHint.vue'
import NtInput from '@/ui/NtInput.vue'
import NtModal from '@/ui/NtModal.vue'
import NtSelect, { type SelectOption } from '@/ui/NtSelect.vue'
import { useToast } from '@/ui/useToast'
import { useAuthStore } from '@/stores/auth'
import { messageOf } from '@/utils/format'
import { withOfflineSettlement, type SettlementStatus } from '@/utils/offline-guard'
import { normalizeCode } from '@/utils/symbol'
import { formatDate } from '@/utils/time'
import { serverNow } from '@/utils/server-clock'
import { rangeStart } from '@/view/panorama'

const emit = defineEmits<{ (e: 'pick', symbol: string): void }>()
const auth = useAuthStore()
const toast = useToast()

const SETTLE_TIMEOUT_MS = 900
const DAYS = 30
const events = ref<CalendarEvent[]>([])
const status = ref<SettlementStatus>('loading')
const offlineReason = ref('')
const busy = ref(false)
const delId = ref('')
const addOpen = ref(false)

const date = ref('')
const code = ref('')
const kind = ref('unlock')
const title = ref('')
const invalidField = ref<'date' | 'title' | 'code' | ''>('')
const dateInput = ref<InstanceType<typeof NtInput>>()
const codeInput = ref<InstanceType<typeof NtInput>>()
const titleInput = ref<InstanceType<typeof NtInput>>()
const kindOptions: SelectOption[] = Object.entries(CALENDAR_KIND_LABEL).map(([value, label]) => ({ value, label }))

let loadSeq = 0
let activeCtrl: AbortController | null = null

const today = computed(() => formatDate(serverNow()))
/** 按日期分组，今天起算第几天 */
const groups = computed(() => {
  const m = new Map<string, CalendarEvent[]>()
  for (const e of events.value) m.set(e.date, [...(m.get(e.date) ?? []), e])
  return [...m.entries()].map(([d, list]) => ({
    date: d,
    list,
    inDays: Math.round((Date.parse(d) - Date.parse(today.value)) / 86_400_000),
  }))
})

async function load(force = false): Promise<void> {
  const seq = ++loadSeq
  activeCtrl?.abort()
  const ctrl = new AbortController()
  activeCtrl = ctrl

  status.value = 'loading'
  offlineReason.value = ''

  const res = await withOfflineSettlement(
    (signal) => listCalendar({ start: today.value, end: rangeStart(today.value, -DAYS), signal }),
    {
      timeoutMs: SETTLE_TIMEOUT_MS,
      fastFailIfOffline: !force,
      signal: ctrl.signal,
    },
  )
  if (seq !== loadSeq || ctrl.signal.aborted) return

  if (res.ok) {
    events.value = res.data
    status.value = 'ready'
    return
  }
  if (res.offline) {
    status.value = 'offline'
    offlineReason.value = res.reason
    return
  }
  status.value = 'error'
}

function openAddModal() {
  invalidField.value = ''
  if (!date.value) date.value = today.value
  addOpen.value = true
}

async function add(): Promise<void> {
  if (busy.value || auth.isViewer()) return
  const d = date.value.trim()
  if (!/^\d{4}-\d{2}-\d{2}$/.test(d) || formatDate(d) !== d) {
    invalidField.value = 'date'
    await nextTick()
    dateInput.value?.$el.querySelector('input')?.focus()
    return
  }
  const sym = normalizeCode(code.value)
  if (sym && !/^\d{6}\.(SH|SZ|BJ)$/.test(sym)) {
    invalidField.value = 'code'
    await nextTick()
    codeInput.value?.$el.querySelector('input')?.focus()
    return
  }
  if (!title.value.trim()) {
    invalidField.value = 'title'
    await nextTick()
    titleInput.value?.$el.querySelector('input')?.focus()
    return
  }
  invalidField.value = ''
  busy.value = true
  try {
    const e = await createCalendar({ date: d, symbol: sym, kind: kind.value, title: title.value.trim(), operator: auth.operatorName })
    title.value = ''
    code.value = ''
    addOpen.value = false
    if (e.date >= today.value && e.date <= rangeStart(today.value, -DAYS)) {
      events.value = [...events.value, e].sort((a, b) => a.date.localeCompare(b.date))
    }
    toast.success('已记入事件日历')
  } catch (err) {
    toast.error('没有记上', messageOf(err))
  } finally {
    busy.value = false
  }
}

async function remove(e: CalendarEvent): Promise<void> {
  if (delId.value || auth.isViewer()) return
  delId.value = e.id
  try {
    await deleteCalendar(e.id)
    events.value = events.value.filter((x) => x.id !== e.id)
  } catch (err) {
    toast.error('没有删掉', messageOf(err))
  } finally {
    delId.value = ''
  }
}

onMounted(() => {
  void load(false)
})

onBeforeUnmount(() => {
  activeCtrl?.abort()
  activeCtrl = null
})

defineExpose({ refresh: () => load(true) })
</script>

<template>
  <section class="nd-sec" aria-label="事件日历">
    <header class="nd-sec__head nt-card-head">
      <h2 class="nd-sec__title">事件日历</h2>
      <NtHint text="未来 30 天有明确日期的事件（解禁、减持、业绩披露、股东大会、分红、政策）。代码留空表示全市场事件。点「+ 登记」新增条目。" />
      <span class="nd-sec__hint nd-mono">{{ events.length }} 件</span>
      <div class="nd-sec__meta">
        <NtButton v-if="!auth.isViewer()" size="sm" variant="quiet" @click="openAddModal">+ 登记</NtButton>
      </div>
    </header>

    <p v-if="status === 'loading'" class="nd-blank">读取中</p>
    <div v-else-if="status === 'offline'" class="nd-blank cal-state" role="status">
      <span>暂无数据 · 离线（{{ offlineReason || '后端不可达' }}）</span>
      <NtButton size="sm" variant="quiet" @click="load(true)">重试</NtButton>
    </div>
    <div v-else-if="status === 'error'" class="nd-blank cal-state" role="alert">
      <span>事件日历没有返回。</span>
      <NtButton size="sm" variant="quiet" @click="load(true)">重试</NtButton>
    </div>
    <p v-else-if="!events.length" class="nd-blank">未来 30 天还没有登记事件。</p>
    <ul v-else class="cal">
      <li v-for="g in groups" :key="g.date" class="cal__day">
        <div class="cal__date nd-mono">
          <span>{{ g.date.slice(5) }}</span>
          <span :class="g.inDays <= 7 ? 'cal__urgent' : 't3'">{{ g.inDays === 0 ? '今天' : `${g.inDays} 天后` }}</span>
        </div>
        <ul class="cal__list">
          <li v-for="e in g.list" :key="e.id" class="cal__row">
            <NtBadge :tone="g.inDays <= 7 && ['unlock', 'holding_decrease', 'earnings'].includes(e.kind) ? 'danger' : 'neutral'">
              {{ CALENDAR_KIND_LABEL[e.kind] || e.kind }}
            </NtBadge>
            <button v-if="e.symbol" type="button" class="cal__sym-btn" @click="emit('pick', e.symbol)">
              <SymbolName :code="e.symbol" mode="inline" :clickable="false" />
            </button>
            <span v-else class="t3">全市场</span>
            <span class="cal__title">{{ e.title }}</span>
            <NtButton
              v-if="!auth.isViewer()"
              size="sm"
              variant="quiet"
              :loading="delId === e.id"
              aria-label="删除这条事件"
              @click="remove(e)"
            >
              删除
            </NtButton>
          </li>
        </ul>
      </li>
    </ul>

    <NtModal v-model:open="addOpen" title="登记事件日历" width="460px">
      <div class="cal-modal-form">
        <NtInput
ref="dateInput" v-model="date" label="事件日期" mono :placeholder="today" aria-label="事件日期"
          :invalid="invalidField === 'date'" :hint="invalidField === 'date' ? '请输入有效日期，例如 2026-12-15' : ''"
          @update:model-value="invalidField = ''" />
        <NtInput
ref="codeInput" v-model="code" label="证券代码" mono placeholder="留空表示全市场" aria-label="证券代码，可留空"
          :invalid="invalidField === 'code'" :hint="invalidField === 'code' ? '请输入证券代码，例如 600519.SH' : ''"
          @update:model-value="invalidField = ''" />
        <label class="cal-field">
          <span>事件类型</span>
          <NtSelect v-model="kind" :options="kindOptions" aria-label="事件类型" />
        </label>
        <NtInput
ref="titleInput" v-model="title" label="事件说明" placeholder="例如 限售股解禁 / 业绩预告披露" aria-label="事件说明"
          :invalid="invalidField === 'title'" :hint="invalidField === 'title' ? '写一句事件说明' : ''"
          @update:model-value="invalidField = ''" @keydown.enter.prevent="add" />
      </div>
      <template #footer>
        <NtButton variant="quiet" @click="addOpen = false">取消</NtButton>
        <NtButton variant="primary" :loading="busy" @click="add">记入</NtButton>
      </template>
    </NtModal>
  </section>
</template>

<style scoped>
.cal-state {
  display: flex;
  align-items: center;
  gap: 8px;
}

.cal {
  margin: 0;
  padding: 0 var(--nt-gutter, 20px) 12px;
  list-style: none;
}

.cal__day {
  display: grid;
  grid-template-columns: 88px minmax(0, 1fr);
  gap: 8px;
  padding: 6px 0;
  border-top: 1px solid var(--nt-border-0);
}

.cal__date {
  display: flex;
  flex-direction: column;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-1);
}

.cal__urgent {
  color: var(--nt-warn);
  font-size: var(--nt-fs-micro);
}

.cal__list {
  margin: 0;
  padding: 0;
  list-style: none;
}

.cal__row {
  display: flex;
  align-items: center;
  gap: 8px;
  min-height: 28px;
  font-size: var(--nt-fs-caption);
}

.cal__sym-btn {
  padding: 0;
  border: 0;
  background: none;
  color: var(--nt-text-1);
  font: inherit;
  cursor: pointer;
}

.cal__sym-btn:hover {
  color: var(--nt-accent);
}

.cal__title {
  flex: 1 1 auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--nt-text-1);
}

.cal-modal-form {
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.cal-field {
  display: flex;
  flex-direction: column;
  gap: 4px;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
}

.t3 {
  color: var(--nt-text-3);
}
</style>
