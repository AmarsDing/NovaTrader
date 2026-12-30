<script setup lang="ts">
/**
 * 情报与追踪 ·「和我有关」区块（业务深度方案第一期 D6 + Wave 2 Track C 持仓排雷升级）：
 * - 持仓与关注池里每只票的最新情报，按时间倒序合成一条流，高亮问询/减持/解禁/监管排雷线索；
 * - 接入 withOfflineSettlement() + AbortSignal 透传，严格区分离线、接口异常与确实为空；
 * - 每条支持模式感知下钻（作战台 / 全景 / 智脑推演，autoExecute: false），所有 <SymbolName> 均传 :clickable="false"。
 */
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { timeline } from '@/api/intel'
import type { IntelItem } from '@/api/types/intel'
import { getWatchlist } from '@/api/market'
import SymbolName from '@/display/SymbolName.vue'
import NtBadge from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtHint from '@/ui/NtHint.vue'
import { useAccountStore } from '@/stores/account'
import { useAiRequestStore } from '@/stores/ai-request'
import { useF10Store } from '@/stores/f10'
import { clock, intelKindLabel } from '@/utils/format'
import { withOfflineSettlement, type SettlementStatus } from '@/utils/offline-guard'
import { formatDate } from '@/utils/time'

const emit = defineEmits<{
  (e: 'inspect-symbol', symbol: string): void
  (e: 'open-f10', symbol: string): void
}>()

const MINEFIELD_RE = /问询|关注函|监管函|立案|处罚|减持|解禁|质押|退市|警示|违规|停牌|预亏|下修/
const SETTLE_TIMEOUT_MS = 900
const MAX_SYMBOLS = 8

const account = useAccountStore()
const ai = useAiRequestStore()
const f10 = useF10Store()

interface Row extends IntelItem {
  symbol: string
  holding: boolean
  isMinefield: boolean
}

const rows = ref<Row[]>([])
const watch = ref<string[]>([])
const status = ref<SettlementStatus>('loading')
const offlineReason = ref('')
const only = ref<'all' | 'holding' | 'watch'>('all')

let loadSeq = 0
let activeCtrl: AbortController | null = null

function isMinefieldItem(it: IntelItem): boolean {
  const evt = (it.eventType || '').toLowerCase()
  if (['holding_decrease', 'unlock', 'litigation', 'pledge', 'suspension'].includes(evt)) return true
  return MINEFIELD_RE.test(it.title || '')
}

async function load(force = false) {
  const seq = ++loadSeq
  activeCtrl?.abort()
  const ctrl = new AbortController()
  activeCtrl = ctrl

  status.value = 'loading'
  offlineReason.value = ''

  const watchRes = await withOfflineSettlement((signal) => getWatchlist(undefined, { signal }), {
    timeoutMs: SETTLE_TIMEOUT_MS,
    fastFailIfOffline: !force,
    signal: ctrl.signal,
  })
  if (seq !== loadSeq || ctrl.signal.aborted) return

  const watchSyms = watchRes.ok ? [...new Set(watchRes.data.flatMap((l) => l.symbols))] : []
  watch.value = watchSyms
  const holdings = account.positions.map((p) => p.symbol)
  const syms = [...new Set([...holdings, ...watchSyms])].slice(0, MAX_SYMBOLS)

  if (!syms.length) {
    if (!watchRes.ok && watchRes.offline) {
      status.value = 'offline'
      offlineReason.value = watchRes.reason
      return
    }
    if (!watchRes.ok) {
      status.value = 'error'
      return
    }
    rows.value = []
    status.value = 'ready'
    return
  }

  const res = await Promise.all(
    syms.map((s) =>
      withOfflineSettlement((signal) => timeline(s, { signal }), {
        timeoutMs: SETTLE_TIMEOUT_MS,
        fastFailIfOffline: !force,
        signal: ctrl.signal,
      }),
    ),
  )
  if (seq !== loadSeq || ctrl.signal.aborted) return

  const out: Row[] = []
  res.forEach((r, i) => {
    if (!r.ok) return
    const sym = syms[i]!
    for (const it of r.data.items.slice(0, 6)) {
      out.push({
        ...it,
        symbol: sym,
        holding: holdings.includes(sym),
        isMinefield: isMinefieldItem(it),
      })
    }
  })

  rows.value = out.sort((a, b) => String(b.time).localeCompare(String(a.time)))

  if (res.every((r) => !r.ok)) {
    if (res.some((r) => r.offline)) {
      status.value = 'offline'
      offlineReason.value = res.find((r) => r.offline)?.reason || '后端离线'
    } else {
      status.value = 'error'
    }
    return
  }
  status.value = 'ready'
}

onMounted(() => {
  void load(false)
})

onBeforeUnmount(() => {
  activeCtrl?.abort()
  activeCtrl = null
})

defineExpose({ refresh: () => load(true) })

const shown = computed(() =>
  rows.value
    .filter((r) => (only.value === 'all' ? true : only.value === 'holding' ? r.holding : watch.value.includes(r.symbol)))
    .slice(0, 20),
)
const today = formatDate(new Date())
function when(t: string): string {
  return formatDate(t) === today ? clock(t) : formatDate(t).slice(5)
}
function tone(s: number | null): string {
  if (s == null) return ''
  return s > 0.2 ? 'nd-tag--up' : s < -0.2 ? 'nd-tag--down' : ''
}
function handleOpenF10(symbol: string) {
  emit('open-f10', symbol)
  f10.openFor(symbol, 'quote')
}
</script>

<template>
  <section class="nd-sec" aria-label="和我有关">
    <header class="nd-sec__head nt-card-head">
      <h2 class="nd-sec__title">和我有关</h2>
      <NtHint text="持仓和关注池里的票最近的情报，按时间倒序。最多取 8 只票，每只最近 6 条；问询/减持/解禁/监管类公告自动标「雷区」。情绪偏多标红、偏空标绿。" />
      <span class="nd-sec__hint">持仓 {{ account.positions.length }} · 关注 {{ watch.length }}</span>
      <button type="button" class="nd-link nd-link--ai" @click="ai.ask('mine', '', [...new Set(rows.map((r) => r.symbol))].join('、'))">让智脑汇总</button>
      <div class="nd-sec__meta">
        <div class="nd-seg" role="group" aria-label="范围">
          <button type="button" class="nd-seg__btn" :aria-pressed="only === 'all'" @click="only = 'all'">全部</button>
          <button type="button" class="nd-seg__btn" :aria-pressed="only === 'holding'" @click="only = 'holding'">持仓</button>
          <button type="button" class="nd-seg__btn" :aria-pressed="only === 'watch'" @click="only = 'watch'">关注</button>
        </div>
        <button type="button" class="nd-link" @click="load(true)">刷新</button>
      </div>
    </header>
    <p v-if="status === 'loading'" class="nd-blank">读取中</p>
    <div v-else-if="status === 'offline'" class="nd-blank mine-state" role="status">
      <span>暂无数据 · 离线（{{ offlineReason || '后端不可达' }}）</span>
      <NtButton size="sm" variant="quiet" @click="load(true)">重试</NtButton>
    </div>
    <div v-else-if="status === 'error'" class="nd-blank mine-state" role="alert">
      <span>情报接口返回异常，未能核验持仓与关注消息。</span>
      <NtButton size="sm" variant="quiet" @click="load(true)">重试</NtButton>
    </div>
    <p v-else-if="!shown.length" class="nd-blank" role="status">
      <template v-if="only === 'holding'">{{ account.positions.length ? '当前持仓暂无新情报。' : '当前没有持仓。' }}</template>
      <template v-else-if="only === 'watch'">{{ watch.length ? '当前关注列表暂无新情报。' : '当前没有关注标的。' }}</template>
      <template v-else>持仓和关注列表暂无新情报。</template>
    </p>
    <table v-else class="nd-tbl">
      <thead>
        <tr>
          <th scope="col">时间</th>
          <th scope="col">标的</th>
          <th scope="col">情报</th>
          <th scope="col">类别</th>
          <th scope="col" class="r">操作</th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="r in shown" :key="r.symbol + (r.id || r.time + r.title)">
          <td class="nd-mono t3">{{ when(r.time) }}</td>
          <td>
            <button type="button" class="sym-btn" @click="emit('inspect-symbol', r.symbol)">
              <SymbolName :code="r.symbol" mode="inline" :clickable="false" />
            </button>
            <span v-if="r.holding" class="nd-tag nd-tag--accent tag-s">持仓</span>
          </td>
          <td class="wrap">
            <NtBadge v-if="r.isMinefield" tone="danger" class="tag-s">雷区</NtBadge>
            <span v-if="r.importance != null && r.importance >= 4" class="nd-tag nd-tag--warn tag-s">P{{ r.importance }}</span>
            {{ r.title }}
          </td>
          <td><span class="nd-tag" :class="tone(r.sentiment)">{{ intelKindLabel(r.kind) }}</span></td>
          <td class="r">
            <span class="acts">
              <button type="button" class="nd-link" @click="handleOpenF10(r.symbol)">全景</button>
              <button type="button" class="nd-link nd-link--ai" title="事件推演：这条消息可能影响谁" @click="ai.ask('event', r.symbol, r.title)">推演</button>
            </span>
          </td>
        </tr>
      </tbody>
    </table>
  </section>
</template>

<style scoped>
.t3 {
  color: var(--nt-text-3);
}

.tag-s {
  height: 16px;
  margin-left: 4px;
  margin-right: 4px;
  padding: 0 4px;
}

.acts {
  display: inline-flex;
  gap: 12px;
}

.sym-btn {
  padding: 0;
  border: 0;
  background: none;
  color: var(--nt-text-1);
  font: inherit;
  cursor: pointer;
}

.sym-btn:hover {
  color: var(--nt-accent);
}

.mine-state {
  display: flex;
  align-items: center;
  gap: 8px;
}
</style>
