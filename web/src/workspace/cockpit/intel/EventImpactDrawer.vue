<script setup lang="ts">
/** 单条事件的说明抽屉：用普通话回答八个问题，附走势扇形图与传导关系。只给建议，不下单。 */
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { getImpactChain, type ImpactChain } from '@/api/impact'
import NtBadge from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtEmpty from '@/ui/NtEmpty.vue'
import NtIcon from '@/ui/NtIcon.vue'
import NtSkeleton from '@/ui/NtSkeleton.vue'
import { createModalFocus } from '@/ui/modal-focus'
import { useOverlay } from '@/ui/useOverlay'
import { messageOf } from '@/utils/format'
import { formatDate, formatMinute } from '@/utils/time'
import EventChainView from './EventChainView.vue'
import EventDecayFan from './EventDecayFan.vue'
import { actionText, actionTone, dirWord, gradeTone, NO_EVIDENCE, plainAnswers } from './impact-text'

const props = withDefaults(
  defineProps<{ open: boolean; eventId: number | null; idType?: 'profile' | 'cluster' | 'news'; title?: string; asOf?: string }>(),
  { idType: 'profile', title: '', asOf: '' },
)
const emit = defineEmits<{ (e: 'update:open', v: boolean): void; (e: 'inspect-symbol', symbol: string): void }>()

const chain = ref<ImpactChain | null>(null)
const loading = ref(false)
const error = ref('')
let ctrl: AbortController | null = null

async function load() {
  ctrl?.abort()
  chain.value = null
  error.value = ''
  if (props.eventId === null) return
  const mine = new AbortController()
  ctrl = mine
  loading.value = true
  try {
    const res = await getImpactChain(props.eventId, { idType: props.idType, asOf: props.asOf || undefined, signal: mine.signal })
    if (ctrl === mine) chain.value = res
  } catch (err) {
    if (ctrl === mine && !mine.signal.aborted) error.value = messageOf(err)
  } finally {
    if (ctrl === mine) loading.value = false
  }
}

const answers = computed(() => (chain.value ? plainAnswers(chain.value) : []))
const assessment = computed(() => chain.value?.assessment ?? null)

const sheet = ref<HTMLElement | null>(null)
const focus = createModalFocus()
const close = () => emit('update:open', false)
const overlay = useOverlay(close, { blocking: true })

watch(
  () => props.open,
  async (v) => {
    if (v) {
      overlay.open()
      void load()
      await nextTick()
      focus.activate(sheet.value, close, { esc: false })
    } else {
      ctrl?.abort()
      overlay.close()
      focus.deactivate(true)
    }
  },
  { immediate: true },
)
watch(() => [props.eventId, props.idType, props.asOf], () => props.open && void load())
onBeforeUnmount(() => ctrl?.abort())
</script>

<template>
  <Teleport to="body">
    <div v-if="open" class="eid" :style="{ zIndex: overlay.zIndex.value }" @mousedown.self="close">
      <aside ref="sheet" class="eid__sheet" role="dialog" aria-modal="true" aria-labelledby="eid-title" tabindex="-1">
        <header class="eid__head">
          <div class="eid__head-main">
            <h2 id="eid-title" class="eid__title">{{ chain?.title || title || '事件影响' }}</h2>
            <p v-if="assessment" class="eid__meta">
              <NtBadge :tone="assessment.direction == null ? 'neutral' : assessment.direction > 0 ? 'up' : 'down'">{{ dirWord(assessment.direction) }}</NtBadge>
              <NtBadge :tone="gradeTone(assessment.grade)">证据：{{ assessment.gradeLabel }}</NtBadge>
              <NtBadge :tone="actionTone(assessment.decision)">{{ actionText(assessment.decision) }}</NtBadge>
              <span v-if="chain?.at" class="eid__time">{{ formatDate(chain.at) }} {{ formatMinute(chain.at) }}</span>
            </p>
          </div>
          <NtButton size="sm" variant="quiet" aria-label="关闭" @click="close"><NtIcon name="close" :size="14" /></NtButton>
        </header>

        <div class="eid__body">
          <NtSkeleton v-if="loading" :rows="8" />
          <NtEmpty v-else-if="error" state="missing" title="这条事件的影响没取到" :hint="error" action="重试" @action="load" />
          <NtEmpty v-else-if="!assessment || !chain" title="这条消息还没有影响结论" hint="可能还没有做过事件分析。" />
          <template v-else>
            <p v-if="assessment.grade === 'D'" class="eid__prior" role="note">{{ NO_EVIDENCE }}。下面的方向和持续时间都是专家假设。</p>
            <dl class="eid__qa">
              <div v-for="a in answers" :key="a.key" class="eid__qa-row" :data-testid="`answer-${a.key}`">
                <dt>{{ a.question }}</dt>
                <dd>
                  <strong>{{ a.answer }}</strong>
                  <span v-if="a.detail">{{ a.detail }}</span>
                </dd>
              </div>
            </dl>
            <section class="eid__sec">
              <h3>影响怎么展开<template v-if="chain.curve">：{{ chain.curve.name }}累计超额（bp）</template></h3>
              <EventDecayFan :curve="chain.curve" />
            </section>
            <section class="eid__sec">
              <h3>怎么关联</h3>
              <EventChainView :chain="chain" @inspect-symbol="emit('inspect-symbol', $event)" />
            </section>
          </template>
        </div>
      </aside>
    </div>
  </Teleport>
</template>

<style scoped>
.eid {
  position: fixed;
  inset: 0;
  display: flex;
  justify-content: flex-end;
  background: color-mix(in srgb, var(--nt-bg-0) 55%, transparent);
}

.eid__sheet {
  display: flex;
  flex-direction: column;
  width: min(560px, 100%);
  height: 100%;
  border-left: 1px solid var(--nt-border-1);
  background: var(--nt-bg-1);
  outline: none;
}

.eid__head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
  padding: 14px 16px 12px;
  border-bottom: 1px solid var(--nt-border-1);
}

.eid__head-main {
  min-width: 0;
}

.eid__title {
  margin: 0;
  font-size: var(--nt-fs-panel);
  font-weight: 600;
  line-height: 1.45;
  color: var(--nt-text-0);
}

.eid__meta {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px;
  margin: 8px 0 0;
}

.eid__time {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
}

.eid__body {
  display: flex;
  flex: 1 1 0;
  flex-direction: column;
  gap: 16px;
  min-height: 0;
  padding: 14px 16px 24px;
  overflow-y: auto;
}

.eid__prior {
  margin: 0;
  padding: 8px 10px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-2);
  background: repeating-linear-gradient(135deg, transparent 0 6px, var(--nt-border-0) 6px 7px);
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-1);
}

.eid__qa {
  display: flex;
  flex-direction: column;
  margin: 0;
}

.eid__qa-row {
  display: grid;
  grid-template-columns: 84px minmax(0, 1fr);
  gap: 12px;
  padding: 9px 0;
  border-bottom: 1px solid var(--nt-border-0);
}

.eid__qa-row dt {
  font-size: var(--nt-fs-caption);
  line-height: 1.55;
  color: var(--nt-text-2);
}

.eid__qa-row dd {
  display: flex;
  flex-direction: column;
  gap: 2px;
  margin: 0;
}

.eid__qa-row strong {
  font-size: var(--nt-fs-body);
  font-weight: 600;
  line-height: 1.5;
  color: var(--nt-text-1);
}

.eid__qa-row span {
  font-size: var(--nt-fs-caption);
  line-height: 1.55;
  color: var(--nt-text-2);
}

.eid__sec {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.eid__sec h3 {
  margin: 0;
  font-size: var(--nt-fs-body);
  font-weight: 600;
  color: var(--nt-text-1);
}
</style>
