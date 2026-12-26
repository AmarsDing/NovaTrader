<script setup lang="ts">
/** 信号正反证据：支持 ≤3 条、反对 ≤3 条、什么情况说明判断错了。两栏等宽，反方不折叠。 */
import { onBeforeUnmount, ref, watch } from 'vue'
import { getSignalCase, type SignalCase } from '@/api/hitl'

const props = defineProps<{ signalId: string }>()
const data = ref<SignalCase | null>(null)
const state = ref<'loading' | 'ok' | 'error'>('loading')
let seq = 0

async function load() {
  const mine = ++seq
  data.value = null
  if (!/^\d+$/.test(props.signalId)) {
    state.value = 'error'
    return
  }
  state.value = 'loading'
  try {
    const res = await getSignalCase(props.signalId)
    if (mine !== seq) return
    data.value = res
    state.value = 'ok'
  } catch {
    if (mine === seq) state.value = 'error'
  }
}

watch(() => props.signalId, () => void load(), { immediate: true })
onBeforeUnmount(() => {
  seq++
})
</script>

<template>
  <section class="scase" aria-label="正反证据">
    <p v-if="state !== 'ok' || !data" class="scase__muted">{{ state === 'loading' ? '正在整理正反证据' : '正反证据没有返回，请不要只凭单方理由决定' }}</p>
    <template v-else>
      <div class="scase__cols">
        <div>
          <h3>支持</h3>
          <ul v-if="data.support.length">
            <li v-for="it in data.support" :key="it.source + it.text" :title="`来源 ${it.source}`">{{ it.text }}</li>
          </ul>
          <p v-else class="scase__muted">{{ data.supportNote || '没有找到支持的证据' }}</p>
        </div>
        <div>
          <h3>反对</h3>
          <ul v-if="data.oppose.length">
            <li v-for="it in data.oppose" :key="it.source + it.text" :title="`来源 ${it.source}`">{{ it.text }}</li>
          </ul>
          <p v-else class="scase__muted">{{ data.opposeNote || '没有找到反对的证据' }}</p>
        </div>
        <div>
          <h3>出现这些就说明判断错了</h3>
          <ul v-if="data.wrongIf.length">
            <li v-for="it in data.wrongIf" :key="it">{{ it }}</li>
          </ul>
          <p v-else class="scase__muted">这条信号没有给出止损和有效期</p>
        </div>
      </div>
      <p class="scase__muted">{{ data.winRateText }}</p>
      <p v-if="data.missing.length" class="scase__muted">没有查到：{{ data.missing.join('、') }}</p>
    </template>
  </section>
</template>

<style scoped>
.scase {
  padding: 12px;
  border-bottom: 1px solid var(--nt-border-1);
}

.scase__cols {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(200px, 1fr));
  gap: 16px;
}

.scase h3 {
  margin: 0 0 4px;
  color: var(--nt-text-2);
  font-size: var(--nt-fs-caption);
}

.scase ul {
  margin: 0;
  padding-left: 16px;
}

.scase li {
  font-size: var(--nt-fs-caption);
  line-height: 1.6;
}

.scase__muted {
  margin: 4px 0 0;
  color: var(--nt-text-3);
  font-size: var(--nt-fs-caption);
}
</style>
