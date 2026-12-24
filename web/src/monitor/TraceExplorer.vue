<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { createModalFocus } from '@/ui/modal-focus'
import {
  DISPOSITION_ACTIONS,
  dispositionLabel,
  getTrace,
  getTraceCoverage,
  listDispositions,
  writeDisposition,
  type Disposition,
  type TraceCoverage,
  type TraceSnapshot,
} from '@/api/traces'
import { useAuthStore } from '@/stores/auth'
import NtBadge from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtErrorGuide from '@/ui/NtErrorGuide.vue'
import NtHint from '@/ui/NtHint.vue'
import NtInput from '@/ui/NtInput.vue'
import NtSelect, { type SelectOption } from '@/ui/NtSelect.vue'
import { useOverlay } from '@/ui/useOverlay'
import { clock, messageOf } from '@/utils/format'

const overlay = useOverlay(() => close())
const auth = useAuthStore()
const isOwner = computed(() => auth.user?.role === 'owner')

const query = ref('')
const snapshot = ref<TraceSnapshot | null>(null)
const busy = ref(false)
const error = ref('')
const dispositions = ref<Disposition[]>([])
const dispositionError = ref('')
const coverage = ref<TraceCoverage | null>(null)
const coverageError = ref('')
let generation = 0
let controller: AbortController | undefined

const draft = ref({ eventId: '', action: 'acknowledged' as string, note: '' })
const draftBusy = ref(false)
const draftError = ref('')

async function load() {
  const run = ++generation
  controller?.abort()
  controller = new AbortController()
  busy.value = true
  error.value = ''
  snapshot.value = null
  dispositions.value = []
  dispositionError.value = ''
  coverage.value = null
  coverageError.value = ''
  try {
    const out = await getTrace(query.value.trim(), controller.signal)
    if (run !== generation) return
    snapshot.value = out
    if (out.events.length && !out.events.some((e) => e.eventId === draft.value.eventId)) {
      draft.value.eventId = out.events[0].eventId
    }
    try {
      const cov = await getTraceCoverage(controller.signal)
      if (run === generation) coverage.value = cov
    } catch (e) {
      if (run === generation) coverageError.value = messageOf(e)
    }
    const trace = query.value.trim()
    if (trace && out.events.length) {
      try {
        const rows = await listDispositions({ traceId: trace }, controller.signal)
        if (run === generation) dispositions.value = rows
      } catch (e) {
        if (run === generation) dispositionError.value = messageOf(e)
      }
    }
  } catch (e) {
    if (run === generation) error.value = messageOf(e)
  } finally {
    if (run === generation) busy.value = false
  }
}

function open() {
  if (!overlay.visible.value) overlay.open()
  void load()
}

function close() {
  generation++
  controller?.abort()
  busy.value = false
  overlay.close()
}

const sheetEl = ref<HTMLElement | null>(null)
const sheetFocus = createModalFocus()
watch(
  () => overlay.visible.value,
  async (isOpen) => {
    if (isOpen) {
      await nextTick()
      sheetFocus.activate(sheetEl.value, close)
    } else {
      sheetFocus.deactivate()
    }
  },
)

onBeforeUnmount(() => {
  generation++
  controller?.abort()
})

const states: Record<string, string> = {
  pending: '待投递',
  published: '总线投递成功',
  leased: '正在投递',
  retry_wait: '退避等待',
  dead_letter: '死信待处置',
}

function stateTone(st: string): 'success' | 'danger' | 'warn' | 'accent' | 'neutral' {
  if (st === 'published') return 'success'
  if (st === 'dead_letter') return 'danger'
  if (st === 'retry_wait') return 'warn'
  if (st === 'leased') return 'accent'
  return 'neutral'
}

function shortEvent(id: string): string {
  return id.length > 20 ? `${id.slice(0, 20)}…` : id
}

const eventOptions = computed<SelectOption[]>(() =>
  (snapshot.value?.events ?? []).map((e) => ({
    value: e.eventId,
    label: `${e.subject} · ${shortEvent(e.eventId)}`,
  })),
)

const actionOptions: SelectOption[] = DISPOSITION_ACTIONS.map(([value, label]) => ({ value, label }))

async function send() {
  if (!draft.value.eventId || draftBusy.value) return
  draftBusy.value = true
  draftError.value = ''
  try {
    await writeDisposition({
      eventId: draft.value.eventId,
      traceId: query.value.trim(),
      action: draft.value.action,
      note: draft.value.note.trim(),
    })
    draft.value.note = ''
    dispositions.value = await listDispositions({ traceId: query.value.trim() })
  } catch (e) {
    draftError.value = messageOf(e)
  } finally {
    draftBusy.value = false
  }
}
</script>

<template>
  <NtButton size="sm" variant="ghost" @click="open">事件追踪</NtButton>
  <Teleport to="body">
    <div
      v-if="overlay.visible.value"
      class="nt-pop"
      :style="{ zIndex: overlay.zIndex.value }"
      role="dialog"
      aria-modal="true"
      aria-label="持久事件追踪"
      @click.self="close"
    >
      <section ref="sheetEl" class="nt-pop__sheet nt-pop__sheet--wide trace-sheet" tabindex="-1">
        <header>
          <div>
            <h2>事件追踪与投递状态</h2>
            <p>跨服务持久事件 · 原身份 · 直接父事件</p>
          </div>
          <NtButton size="sm" variant="quiet" @click="close">关闭</NtButton>
        </header>
        <div class="nt-pop__body">
          <form class="trace-search" @submit.prevent="load">
            <NtInput
              v-model="query"
              class="trace-search__input"
              mono
              aria-label="精确trace_id"
              placeholder="输入精确 trace_id，留空查看投递概况"
            />
            <NtButton type="submit" size="sm" variant="primary" :loading="busy">查询</NtButton>
          </form>

          <NtErrorGuide :error="error" />
          <p v-if="!snapshot?.available" class="note">持久事件仓储尚未核验，数量未知。</p>
          <template v-else>
            <dl class="trace-dl">
              <div>
                <dt>待投递（含租约）</dt>
                <dd>{{ snapshot.pending ?? '—' }}</dd>
              </div>
              <div>
                <dt>正在投递</dt>
                <dd>{{ snapshot.leased ?? '—' }}</dd>
              </div>
              <div>
                <dt>死信</dt>
                <dd>{{ snapshot.deadLetters ?? '—' }}</dd>
              </div>
              <div>
                <dt>最早待投递形成时间</dt>
                <dd>{{ clock(snapshot.oldestPendingAt) || '—' }}</dd>
              </div>
            </dl>
            <p class="note">{{ snapshot.note }} 截至 {{ clock(snapshot.asOf) }}。</p>

            <section v-if="coverage || coverageError" class="coverage" aria-label="因果覆盖口径">
              <div class="sec-bar">
                <h3>因果覆盖（窗口口径）</h3>
                <NtHint
                  v-if="coverage?.available"
                  :text="`${coverage.note} 窗口上限 ${coverage.windowLimit ?? '未知'} 条${coverage.oldestInWindow ? `，最老一条 ${clock(coverage.oldestInWindow)}` : ''}；孤儿父≠链路断裂（内存域父事件本就不落盘）。`"
                />
              </div>
              <NtErrorGuide v-if="coverageError" :error="coverageError" context="因果覆盖读取失败（GET /api/ops/trace-coverage）" />
              <template v-else-if="coverage">
                <p v-if="!coverage.available" class="note">因果覆盖仓储未核验。</p>
                <template v-else>
                  <dl class="trace-dl">
                    <div>
                      <dt>窗口事件</dt>
                      <dd>{{ coverage.windowRows ?? '—' }}</dd>
                    </div>
                    <div>
                      <dt>有链号</dt>
                      <dd>{{ coverage.totals.withTrace ?? '—' }}</dd>
                    </div>
                    <div>
                      <dt>带因果父</dt>
                      <dd>{{ coverage.totals.children ?? '—' }}</dd>
                    </div>
                    <div>
                      <dt>无链号</dt>
                      <dd>{{ coverage.totals.withoutTrace ?? '—' }}</dd>
                    </div>
                    <div>
                      <dt>父事件未在窗口</dt>
                      <dd>{{ coverage.totals.orphanParents ?? '—' }}</dd>
                    </div>
                  </dl>
                  <table v-if="coverage.bySource.length">
                    <thead>
                      <tr><th>来源</th><th>事件</th><th>有链</th><th>无链</th><th>续链</th><th>孤儿父</th></tr>
                    </thead>
                    <tbody>
                      <tr v-for="s in coverage.bySource" :key="s.source">
                        <td>{{ s.source }}</td>
                        <td>{{ s.total ?? '—' }}</td>
                        <td>{{ s.withTrace ?? '—' }}</td>
                        <td>{{ s.withoutTrace ?? '—' }}</td>
                        <td>{{ s.children ?? '—' }}</td>
                        <td>{{ s.orphanParents ?? '—' }}</td>
                      </tr>
                    </tbody>
                  </table>
                </template>
              </template>
            </section>

            <p v-if="snapshot.truncated" class="warn">结果超过200条，当前仅展示部分链路。</p>
            <p v-if="snapshot.missingParents.length" class="warn">
              本次未观测到 {{ snapshot.missingParents.length }} 个直接父事件，关联链条不完整。
            </p>
            <p v-if="query && !snapshot.events.length" class="note">该范围没有持久事件记录；不能据此推断业务从未发生。</p>

            <section v-if="query && snapshot.events.length" class="receipts" aria-label="处置留痕">
              <div class="sec-bar">
                <h3>处置留痕</h3>
                <NtHint text="留痕只标注，不改投递状态、不回放事件；死信重放与处置审批另需实现。" />
              </div>
              <NtErrorGuide :error="dispositionError" context="留痕读取失败" />
              <p v-if="!dispositions.length && !dispositionError" class="note">本链路暂无处置留痕。</p>
              <ul v-else>
                <li v-for="d in dispositions" :key="d.id">
                  {{ dispositionLabel(d.action) }} · {{ d.actor }} · {{ clock(d.createdAt) || '时间未知' }}<template v-if="d.note"> — {{ d.note }}</template>
                </li>
              </ul>
              <form v-if="isOwner" class="receipt-form" @submit.prevent="send">
                <NtSelect v-model="draft.eventId" :options="eventOptions" aria-label="留痕目标事件" />
                <NtSelect v-model="draft.action" :options="actionOptions" aria-label="处置动作" />
                <NtInput v-model="draft.note" class="receipt-form__note" placeholder="备注（≤280字，可空）" aria-label="处置备注" />
                <NtButton type="submit" size="sm" variant="primary" :loading="draftBusy">留痕</NtButton>
              </form>
              <p v-else class="note">新增留痕需要 Owner 角色。</p>
              <NtErrorGuide :error="draftError" />
            </section>

            <ol class="trace-list">
              <li v-for="e in snapshot.events" :key="e.eventId" :class="{ failed: e.state === 'dead_letter' }">
                <div class="trace-item__head">
                  <strong>{{ e.source }} · {{ e.subject }}</strong>
                  <NtBadge :tone="stateTone(e.state)" dot>{{ states[e.state] || '状态未知' }}</NtBadge>
                </div>
                <p>
                  形成 {{ clock(e.formedAt) }} · 源 {{ e.sourceTime ? clock(e.sourceTime) : '未知' }} · 投递
                  {{ e.publishedAt ? clock(e.publishedAt) : '尚无成功记录' }} · 尝试 {{ e.attempts ?? '—' }}
                </p>
                <code>{{ e.eventId }}</code>
                <p>直接父事件 {{ e.causationId || '未记录' }} · 实体 {{ e.entityId || '未记录' }}</p>
                <p v-if="e.errorClass" class="warn">{{ e.errorClass }}</p>
              </li>
            </ol>
          </template>
        </div>
      </section>
    </div>
  </Teleport>
</template>

<style scoped>
.trace-search {
  display: flex;
  align-items: center;
  gap: 8px;
  margin: 12px 0;
}

.trace-search__input {
  flex: 1 1 auto;
  min-width: 0;
}

.sec-bar {
  display: flex;
  align-items: center;
  gap: 6px;
  margin-bottom: 8px;
}

.trace-dl {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(140px, 1fr));
  gap: 12px;
  margin: 0 0 8px;
}

dt,
.note {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
}

dd {
  margin: 4px 0 0;
  font: var(--nt-fs-num-lg) var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  line-height: 1.15;
  letter-spacing: -0.02em;
  color: var(--nt-accent);
}

.trace-list {
  list-style: none;
  padding: 0;
  border-left: 1px solid var(--nt-border-1);
}

.trace-list li {
  margin: 12px 0 12px 12px;
  padding: 12px;
  background: var(--nt-bg-1);
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
}

.trace-item__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}

.trace-list li p {
  margin: 4px 0 0;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
}

code {
  font-family: var(--nt-font-mono);
  font-size: var(--nt-fs-micro);
  overflow-wrap: anywhere;
}

.warn,
p.warn,
.trace-list li p.warn {
  color: var(--nt-warn);
}

.failed {
  border-color: var(--nt-danger);
}

.receipts,
.coverage {
  margin: 12px 0;
  padding: 12px;
  background: var(--nt-bg-1);
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
}

.receipts h3,
.coverage h3 {
  margin: 0;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-1);
}

.coverage table {
  width: 100%;
  margin: 8px 0 0;
  border-collapse: collapse;
  font-size: var(--nt-fs-micro);
}

.coverage th,
.coverage td {
  padding: 4px 8px;
  text-align: right;
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  color: var(--nt-text-2);
  border-bottom: 1px solid var(--nt-border-0);
}

.coverage th:first-child,
.coverage td:first-child {
  text-align: left;
  font-family: inherit;
  color: var(--nt-text-1);
}

.receipts ul {
  margin: 8px 0;
  padding: 0;
  list-style: none;
}

.receipts ul li {
  margin: 0;
  padding: 8px 4px;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-1);
  background: transparent;
  border: none;
  border-bottom: 1px solid var(--nt-border-0);
  border-radius: 0;
}

.receipt-form {
  display: grid;
  grid-template-columns: minmax(160px, 1.2fr) minmax(120px, 0.8fr) minmax(160px, 1.4fr) auto;
  align-items: center;
  gap: 8px;
  margin: 12px 0 0;
}

.receipt-form__note {
  min-width: 0;
}

@media (max-width: 720px) {
  .receipt-form {
    grid-template-columns: 1fr;
  }
}
</style>
