<script setup lang="ts">
/**
 * 情报与追踪 ·「事件日历」（业务深度方案第二期 N-07，2026-12-07）。
 * 未来 30 天有明确日期的事件：解禁、业绩披露、减持窗口、股东大会、分红、政策。
 * 人工登记；个股的事件也会出现在个股全景「盘面」页的监管风险里。
 */
import { computed, onMounted, ref } from 'vue'
import { CALENDAR_KIND_LABEL, createCalendar, deleteCalendar, listCalendar, type CalendarEvent } from '@/api/intel'
import SymbolName from '@/display/SymbolName.vue'
import NtButton from '@/ui/NtButton.vue'
import NtHint from '@/ui/NtHint.vue'
import NtInput from '@/ui/NtInput.vue'
import NtSelect, { type SelectOption } from '@/ui/NtSelect.vue'
import { useToast } from '@/ui/useToast'
import { useAuthStore } from '@/stores/auth'
import { messageOf } from '@/utils/format'
import { normalizeCode } from '@/utils/symbol'
import { formatDate } from '@/utils/time'
import { serverNow } from '@/utils/server-clock'
import { rangeStart } from '@/view/panorama'

const emit = defineEmits<{ (e: 'pick', symbol: string): void }>()
const auth = useAuthStore()
const toast = useToast()

const DAYS = 30
const events = ref<CalendarEvent[]>([])
const state = ref<'loading' | 'ok' | 'error'>('loading')
const busy = ref(false)
const delId = ref('')

const date = ref('')
const code = ref('')
const kind = ref('unlock')
const title = ref('')
const kindOptions: SelectOption[] = Object.entries(CALENDAR_KIND_LABEL).map(([value, label]) => ({ value, label }))

const today = computed(() => formatDate(serverNow()))
/** 按日期分组，今天起算第几天 */
const groups = computed(() => {
  const m = new Map<string, CalendarEvent[]>()
  for (const e of events.value) m.set(e.date, [...(m.get(e.date) ?? []), e])
  return [...m.entries()].map(([d, list]) => ({ date: d, list, inDays: Math.round((Date.parse(d) - Date.parse(today.value)) / 86_400_000) }))
})

async function load(): Promise<void> {
  try {
    events.value = await listCalendar({ start: today.value, end: rangeStart(today.value, -DAYS) })
    state.value = 'ok'
  } catch {
    state.value = 'error'
  }
}

async function add(): Promise<void> {
  if (busy.value || auth.isViewer()) return
  const d = date.value.trim() || today.value
  if (!/^\d{4}-\d{2}-\d{2}$/.test(d)) {
    toast.warn('日期要写成 2026-12-15 这样')
    return
  }
  if (!title.value.trim()) {
    toast.warn('写一句事件说明')
    return
  }
  busy.value = true
  try {
    const sym = code.value.trim() ? normalizeCode(code.value.trim()) : ''
    const e = await createCalendar({ date: d, symbol: sym, kind: kind.value, title: title.value.trim(), operator: auth.operatorName })
    title.value = ''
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

onMounted(load)
</script>

<template>
  <section class="nd-sec" aria-label="事件日历">
    <header class="nd-sec__head">
      <h2 class="nd-sec__title">事件日历</h2>
      <NtHint text="未来 30 天有明确日期的事件。代码留空表示全市场事件（例如政策发布会）。个股的事件也会出现在个股全景「盘面」页的监管风险里。" />
      <span class="nd-sec__hint nd-mono">{{ events.length }} 件</span>
    </header>
    <div v-if="!auth.isViewer()" class="cal-form">
      <NtInput v-model="date" class="cal-form__date" mono :placeholder="today" aria-label="事件日期" />
      <NtInput v-model="code" class="cal-form__code" mono placeholder="代码" aria-label="证券代码，可留空" />
      <NtSelect v-model="kind" :options="kindOptions" aria-label="事件类型" />
      <NtInput v-model="title" class="cal-form__title" placeholder="事件说明" aria-label="事件说明" @keydown.enter.prevent="add" />
      <NtButton class="cal-form__btn" size="sm" variant="primary" :loading="busy" @click="add">记入</NtButton>
    </div>
    <p v-if="state === 'loading'" class="nd-blank">读取中</p>
    <p v-else-if="state === 'error'" class="nd-blank">事件日历没有返回。</p>
    <p v-else-if="!events.length" class="nd-blank">未来 30 天还没有登记事件。</p>
    <ul v-else class="cal">
      <li v-for="g in groups" :key="g.date" class="cal__day">
        <div class="cal__date nd-mono">
          {{ g.date.slice(5) }}
          <span class="t3">{{ g.inDays === 0 ? '今天' : `${g.inDays} 天后` }}</span>
        </div>
        <ul class="cal__list">
          <li v-for="e in g.list" :key="e.id" class="cal__row">
            <span class="nd-tag">{{ CALENDAR_KIND_LABEL[e.kind] || e.kind }}</span>
            <SymbolName v-if="e.symbol" :code="e.symbol" mode="inline" @click="emit('pick', e.symbol)" />
            <span v-else class="t3">全市场</span>
            <span class="cal__title">{{ e.title }}</span>
            <NtButton v-if="!auth.isViewer()" size="sm" variant="quiet" :loading="delId === e.id" aria-label="删除这条事件" @click="remove(e)">删除</NtButton>
          </li>
        </ul>
      </li>
    </ul>
  </section>
</template>

<style scoped>
/* 右栏窄：日期、代码、类型一行，说明和按钮一行 */
.cal-form {
  display: grid;
  grid-template-columns: 128px 104px minmax(96px, 1fr);
  gap: 8px;
  padding: 0 var(--nt-gutter, 20px) 8px;
}

.cal-form__title {
  grid-column: 1 / 3;
  min-width: 0;
}

.cal-form__btn {
  justify-self: start;
  align-self: center;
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

.cal__title {
  flex: 1 1 auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--nt-text-1);
}

.t3 {
  color: var(--nt-text-3);
}
</style>
