<script setup lang="ts">
/**
 * 作战中枢 · 持仓卡片工具栏里的「监管风险」告警按钮（业务深度方案 6.2 验收场景 3）。
 * 每只持仓查监管风险（偏离值、风险警示）和近 30 天减持、解禁、处罚类公告；有要提醒的才显示按钮和计数，
 * 点开弹框看逐只原因，点标的打开个股全景「盘面」页。最多查 10 只。
 */
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { getRegRisk } from '@/api/market'
import { timeline } from '@/api/intel'
import SymbolName from '@/display/SymbolName.vue'
import NtModal from '@/ui/NtModal.vue'
import { withOfflineSettlement } from '@/utils/offline-guard'
import { formatDate } from '@/utils/time'
import { serverNow } from '@/utils/server-clock'
import { holdingRiskFlags, type HoldingRiskFlag } from '@/view/holding-risk'
import { rangeStart } from '@/view/panorama'

const props = defineProps<{ symbols: string[] }>()
const emit = defineEmits<{ (e: 'open', symbol: string): void }>()

const MAX = 10
const flags = ref<HoldingRiskFlag[]>([])
const open = ref(false)
let seq = 0
let ctrl: AbortController | null = null
let disposed = false

async function load(list: string[]): Promise<void> {
  ctrl?.abort()
  const nextCtrl = new AbortController()
  ctrl = nextCtrl
  const my = ++seq
  const syms = [...new Set(list)].slice(0, MAX)
  if (!syms.length) {
    flags.value = []
    return
  }
  const since = `${rangeStart(formatDate(serverNow()), 30)}T00:00:00+08:00`
  const opts = { timeoutMs: 2800, signal: nextCtrl.signal }
  const rows = await Promise.all(
    syms.map(async (s) => {
      const [r, t] = await Promise.all([
        withOfflineSettlement((sig) => getRegRisk(s, { signal: sig }), opts),
        withOfflineSettlement((sig) => timeline(s, { since, limit: 200, signal: sig }), opts),
      ])
      return holdingRiskFlags(s, r.ok ? r.data : null, t.ok ? t.data.items : [])
    }),
  )
  if (disposed || my !== seq || nextCtrl.signal.aborted) return
  flags.value = rows.filter((x): x is HoldingRiskFlag => x != null).sort((a, b) => (a.level === b.level ? 0 : a.level === 'danger' ? -1 : 1))
}

watch(
  () => props.symbols.join(','),
  () => void load(props.symbols),
  { immediate: true },
)

onBeforeUnmount(() => {
  disposed = true
  ctrl?.abort()
})

const danger = computed(() => flags.value.some((f) => f.level === 'danger'))

function pick(symbol: string): void {
  open.value = false
  emit('open', symbol)
}
</script>

<template>
  <button
    v-if="flags.length"
    type="button"
    class="risk-btn"
    :class="danger ? 'risk-btn--danger' : 'risk-btn--warn'"
    :aria-label="`持仓监管风险 ${flags.length} 只，点开查看`"
    @click="open = true"
  >
    监管风险 <span class="nd-mono">{{ flags.length }}</span>
  </button>
  <NtModal v-model:open="open" title="持仓监管风险" width="520px">
    <ul class="risk-list">
      <li v-for="f in flags" :key="f.symbol" class="risk-list__row">
        <button type="button" class="risk-list__sym" @click="pick(f.symbol)"><SymbolName :code="f.symbol" mode="inline" :clickable="false" /></button>
        <span class="nd-tag" :class="f.level === 'danger' ? 'nd-tag--danger' : 'nd-tag--warn'">{{ f.level === 'danger' ? '高' : '留意' }}</span>
        <span class="risk-list__why">{{ f.reasons.join('；') }}</span>
      </li>
    </ul>
  </NtModal>
</template>

<style scoped>
.risk-btn {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 24px;
  min-height: 0;
  padding: 0 8px;
  border: 1px solid currentColor;
  border-radius: var(--nt-radius-s);
  background: transparent;
  font: inherit;
  font-size: var(--nt-fs-caption);
  white-space: nowrap;
  cursor: pointer;
}

.risk-btn--warn {
  color: var(--nt-warn);
}

.risk-btn--danger {
  color: var(--nt-danger);
}

.risk-list {
  margin: 0;
  padding: 0;
  list-style: none;
}

.risk-list__row {
  display: grid;
  grid-template-columns: 120px 40px minmax(0, 1fr);
  align-items: center;
  gap: 8px;
  min-height: 32px;
  padding: 4px 0;
  border-bottom: 1px solid var(--nt-border-0);
  font-size: var(--nt-fs-caption);
}

.risk-list__sym {
  min-height: 0;
  padding: 0;
  border: 0;
  background: none;
  color: var(--nt-text-1);
  font: inherit;
  text-align: left;
  cursor: pointer;
}

.risk-list__sym:hover {
  color: var(--nt-accent);
}

.risk-list__why {
  line-height: 1.5;
  color: var(--nt-text-2);
}
</style>
