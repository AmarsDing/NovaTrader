<script setup lang="ts">
/**
 * 情报与追踪 ·「涨停题材」区块（业务深度方案第二期 N-05 第一版）：今天每只涨停股归到所属板块里热度最高的一个，
 * 按题材汇总封板只数、炸板、最高板与龙头，回答「今天市场在炒什么、每个题材谁是龙头」。
 * 机器归类（板块成分 × 当日热度），盘前与非交易日回看最近一个交易日。
 */
import { computed, onMounted, ref } from 'vue'
import { listLimitReasons, saveLimitReason } from '@/api/intel'
import { getLadder, listLimits, listSectors, type SectorRow } from '@/api/market'
import type { LimitBoard } from '@/api/types/market'
import { sectorMembership, type SectorMembershipItem } from '@/api/membership'
import SymbolName from '@/display/SymbolName.vue'
import NtButton from '@/ui/NtButton.vue'
import NtHint from '@/ui/NtHint.vue'
import NtInput from '@/ui/NtInput.vue'
import { useToast } from '@/ui/useToast'
import { useAuthStore } from '@/stores/auth'
import { messageOf } from '@/utils/format'
import { normalizeCode } from '@/utils/symbol'
import { formatDate } from '@/utils/time'
import { serverNow } from '@/utils/server-clock'
import NtSparkline from '@/viz/NtSparkline.vue'
import { useF10Store } from '@/stores/f10'
import { groupLimitThemes, themeHistory, type ThemeDay } from '@/view/limit-themes'

const f10 = useF10Store()
const boards = ref<LimitBoard[]>([])
const members = ref<SectorMembershipItem[]>([])
const heat = ref<SectorRow[]>([])
const state = ref<'loading' | 'ok' | 'error'>('loading')
const day = ref('')
const auth = useAuthStore()
const toast = useToast()
/** 当天的人工修正：代码 → 题材 */
const overrides = ref(new Map<string, string>())
/** 前 5 个交易日的涨停池与修正（由早到晚），算题材历史 */
const pastDays = ref<ThemeDay[]>([])
const pastMembers = ref<SectorMembershipItem[]>([])
const HISTORY_DAYS = 5

const fixCode = ref('')
const fixTheme = ref('')
const fixBusy = ref(false)

function toMap(rows: { symbol: string; theme: string; date: string }[], date: string): Map<string, string> {
  return new Map(rows.filter((r) => r.date === date && r.theme).map((r) => [r.symbol, r.theme]))
}

onMounted(async () => {
  try {
    let list = await listLimits('UP')
    day.value = ''
    const lad = await getLadder(HISTORY_DAYS + 1).catch(() => null)
    const ladderDays = (lad?.days ?? []).map((d) => d.tradeDate).filter(Boolean)
    if (!list.length) {
      const last = ladderDays[0] ?? ''
      if (last) {
        list = await listLimits('UP', last)
        day.value = last
      }
    }
    boards.value = list
    const current = day.value || formatDate(serverNow())
    const past = ladderDays.filter((d) => d < current).slice(0, HISTORY_DAYS).reverse()
    const [m, h, r, ...prev] = await Promise.allSettled([
      sectorMembership([...new Set(list.map((b) => b.symbol))].slice(0, 200)),
      listSectors(50),
      listLimitReasons(past[0] || current, current),
      ...past.map((d) => listLimits('UP', d)),
    ])
    members.value = m.status === 'fulfilled' ? m.value.items : []
    heat.value = h.status === 'fulfilled' ? h.value : []
    const reasons = r.status === 'fulfilled' ? r.value : []
    overrides.value = toMap(reasons, current)
    state.value = 'ok'
    // 历史：每天的涨停池 + 当天修正；成分取这些票当前的板块归属（历史成分没有存，近 5 日变化很小）
    const days: ThemeDay[] = past.map((d, i) => ({
      date: d,
      boards: prev[i]?.status === 'fulfilled' ? (prev[i] as PromiseFulfilledResult<LimitBoard[]>).value : [],
      overrides: toMap(reasons, d),
    }))
    const known = new Set(list.map((b) => b.symbol))
    const extra = [...new Set(days.flatMap((d) => d.boards.map((b) => b.symbol)))].filter((x) => !known.has(x)).slice(0, 200)
    const em = extra.length ? await sectorMembership(extra).catch(() => null) : null
    pastMembers.value = [...members.value, ...(em?.items ?? [])]
    pastDays.value = days
  } catch {
    state.value = 'error'
  }
})

const themes = computed(() => groupLimitThemes(boards.value, members.value, heat.value, overrides.value))
const history = computed(() => themeHistory(themes.value, pastDays.value, pastMembers.value))
/** 题材历史 + 今天：前几天都是 0 的算「新起」 */
function trendOf(g: (typeof themes.value)[number]): { series: number[]; fresh: boolean } {
  const past = history.value.get(g) ?? []
  return { series: [...past, g.sealed], fresh: past.length > 0 && past.every((n) => n === 0) }
}

async function saveFix(): Promise<void> {
  if (fixBusy.value || auth.isViewer()) return
  const sym = normalizeCode(fixCode.value.trim())
  if (!sym || !boards.value.some((b) => b.symbol === sym)) {
    toast.warn('只能修正当天涨停池里的票')
    return
  }
  fixBusy.value = true
  try {
    const date = day.value || formatDate(serverNow())
    await saveLimitReason({ date, symbol: sym, theme: fixTheme.value.trim(), operator: auth.operatorName })
    const next = new Map(overrides.value)
    if (fixTheme.value.trim()) next.set(sym, fixTheme.value.trim())
    else next.delete(sym)
    overrides.value = next
    toast.success(fixTheme.value.trim() ? `${sym} 改归「${fixTheme.value.trim()}」` : `${sym} 回到机器归类`)
    fixCode.value = ''
    fixTheme.value = ''
  } catch (e) {
    toast.error('没有保存', messageOf(e))
  } finally {
    fixBusy.value = false
  }
}
</script>

<template>
  <section class="nd-sec" aria-label="涨停题材">
    <header class="nd-sec__head">
      <h2 class="nd-sec__title">涨停题材</h2>
      <NtHint text="每只涨停股归到它所属板块里今天热度最高的那个（机器归类），融资融券、沪深股通、机构重仓、昨日高振幅这类属性板块不算题材；归错的可以在右边写上代码和真正的题材改归，标「人工」，题材留空保存就撤销修正。曲线是这个题材前 5 个交易日到今天每天的涨停只数，前 5 天都没有的标「新起」。龙头取最高板里最早封板的一只。点标的看个股全景。" />
      <span class="nd-sec__hint"><template v-if="day">{{ day }} · </template>{{ boards.length }} 只涨停<template v-if="overrides.size"> · 人工修正 {{ overrides.size }}</template></span>
      <div v-if="!auth.isViewer() && boards.length" class="nd-sec__meta fix-form">
        <NtInput v-model="fixCode" class="fix-form__code" mono placeholder="代码" aria-label="要修正的涨停股代码" />
        <NtInput v-model="fixTheme" class="fix-form__theme" placeholder="真正的题材" aria-label="题材，留空为撤销修正" @keydown.enter.prevent="saveFix" />
        <NtButton size="sm" :loading="fixBusy" @click="saveFix">改归</NtButton>
      </div>
    </header>
    <p v-if="state === 'loading'" class="nd-blank">读取中</p>
    <p v-else-if="state === 'error'" class="nd-blank">涨停池没有返回。</p>
    <p v-else-if="!themes.length" class="nd-blank">还没有涨停股。</p>
    <table v-else class="nd-tbl">
      <thead>
        <tr><th scope="col">题材</th><th scope="col" class="r">封板</th><th scope="col">近 5 日</th><th scope="col" class="r">炸板</th><th scope="col" class="r">最高</th><th scope="col">龙头</th><th scope="col">成员</th></tr>
      </thead>
      <tbody>
        <tr v-for="g in themes.slice(0, 12)" :key="g.code || g.name">
          <td>{{ g.name }}<span v-if="g.rank" class="t3 nd-mono"> #{{ g.rank }}</span><span v-if="g.manual" class="nd-tag nd-tag--ai">人工</span></td>
          <td class="r nd-mono">{{ g.sealed }}</td>
          <td class="trend">
            <NtSparkline v-if="trendOf(g).series.length >= 2" :values="trendOf(g).series" :width="56" :height="18" :stroke="trendOf(g).fresh ? 'var(--nt-warn)' : 'var(--nt-text-3)'" />
            <span v-if="trendOf(g).fresh" class="nd-tag nd-tag--warn">新起</span>
          </td>
          <td class="r nd-mono t3">{{ g.broken || '—' }}</td>
          <td class="r nd-mono">{{ g.maxHeight ? `${g.maxHeight} 板` : '—' }}</td>
          <td>
            <button v-if="g.leader" type="button" class="sym-btn" @click="f10.openFor(g.leader, 'quote')"><SymbolName :code="g.leader" mode="inline" :clickable="false" /></button>
            <span v-else class="t3">—</span>
          </td>
          <td class="wrap">
            <div class="members">
            <button v-for="m in g.members.filter((x) => x.symbol !== g.leader).slice(0, 4)" :key="m.symbol" type="button" class="sym-btn" :class="{ broken: !m.sealed }" @click="f10.openFor(m.symbol, 'quote')">
              <SymbolName :code="m.symbol" mode="inline" :clickable="false" />
            </button>
            <span v-if="g.members.length > 5" class="t3">+{{ g.members.length - 5 }}</span>
            </div>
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

.fix-form {
  display: flex;
  flex-wrap: nowrap;
  align-items: center;
  gap: 8px;
}

.fix-form__code {
  width: 96px;
}

.fix-form__theme {
  width: 120px;
}

.trend {
  display: flex;
  align-items: center;
  gap: 4px;
}

.members {
  display: flex;
  flex-wrap: wrap;
  gap: 4px 12px;
}

.sym-btn {
  min-height: 0;
  padding: 0;
  border: 0;
  background: none;
  color: var(--nt-text-1);
  font: inherit;
  cursor: pointer;
}

.sym-btn.broken {
  opacity: 0.55;
}

.sym-btn:hover {
  color: var(--nt-accent);
}
</style>
