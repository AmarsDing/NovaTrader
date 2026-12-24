<script setup lang="ts">
/**
 * @deprecated V1 主线与异动区块已由 `DeckScannerColumn.vue`（主线与位阶）与 `DeckOpsDrawer.vue`（异动流）分担；保留纯展示兼容。
 *
 * 作战中枢 ·「主线与异动」区块（业务深度方案第一期 D1，2026-12-07）。
 * - 板块强度：主线是谁、强到什么程度（涨幅、涨停数、上涨占比、成交额、龙头），点行在执行舱看龙头；
 *   第二期 E-02 补了持续天数（连续几日收盘排进热度前 10）和中军（上涨成员里成交额最大的一只）；
 * - 异动流：刚才谁急拉、封板、炸板，按时间倒序，可按类别筛，点行在执行舱看这只票。
 * 纯展示：数据由 CommandDeckView 取好传入。
 */
import { computed, ref } from 'vue'
import type { IntradayAlert, IntradayAlertKind, SectorRow } from '@/api/market'
import NtAlertFeed from '@/display/NtAlertFeed.vue'
import SymbolName from '@/display/SymbolName.vue'
import NtHint from '@/ui/NtHint.vue'
import { compactAmount, pnlClass, ppText, ratioPct } from '@/utils/format'

const props = withDefaults(
  defineProps<{
    sectors: SectorRow[]
    sectorsReady: boolean
    alerts: IntradayAlert[]
    alertsReady: boolean
    /** 异动是回看的上一交易日时传日期 */
    alertsDate?: string
    loading?: boolean
  }>(),
  { loading: false, alertsDate: '' },
)

const emit = defineEmits<{ (e: 'pick', symbol: string): void; (e: 'more-intel'): void }>()

const ALERT_LIMIT = 14
const kind = ref<'all' | IntradayAlertKind>('all')

const sortedAlerts = computed(() =>
  [...props.alerts].sort((a, b) => String(b.time).localeCompare(String(a.time))),
)
const counts = computed(() => {
  const c: Record<IntradayAlertKind, number> = { surge: 0, limit_up: 0, break: 0 }
  for (const a of props.alerts) if (a.kind in c) c[a.kind]++
  return c
})
const shownAlerts = computed(() =>
  (kind.value === 'all' ? sortedAlerts.value : sortedAlerts.value.filter((a) => a.kind === kind.value)).slice(0, ALERT_LIMIT),
)
const topSectors = computed(() => props.sectors.slice(0, 8))

/** 持续天数：读历史到头时显示 N+；当天不在前 10 不显示 */
function streakText(s: SectorRow): string {
  if (s.topStreak == null || s.topStreak <= 0) return ''
  return `${s.topStreak}${s.topStreakCapped ? '+' : ''} 天`
}

function onSector(s: SectorRow) {
  if (s.leader) emit('pick', s.leader)
  else emit('more-intel')
}
</script>

<template>
  <section class="nd-sec mainline" aria-label="主线与异动">
    <div class="mainline__grid">
      <div class="mainline__col">
        <header class="nd-sec__head">
          <h2 class="nd-sec__title">主线板块</h2>
          <NtHint text="按板块热度排序。名称旁的天数是连续几个交易日收盘排进热度前 10（含今天，带 + 表示历史只读到这里）。涨停为板块内今日涨停只数，上涨占比为板块成员上涨家数占比。龙头优先取连板最高的涨停股；中军是上涨成员里成交额最大的一只。点一行在右侧执行舱看龙头。" />
          <div class="nd-sec__meta">
            <button type="button" class="nd-link" @click="emit('more-intel')">题材与情报</button>
          </div>
        </header>
        <table v-if="topSectors.length" class="nd-tbl">
          <thead>
            <tr>
              <th scope="col">板块</th>
              <th scope="col" class="r">涨幅</th>
              <th scope="col" class="r">涨停</th>
              <th scope="col" class="r">上涨占比</th>
              <th scope="col" class="r">成交额</th>
              <th scope="col">龙头</th>
              <th scope="col">中军</th>
            </tr>
          </thead>
          <tbody>
            <tr
              v-for="s in topSectors"
              :key="s.code || s.name"
              tabindex="0"
              :title="s.leaderReason || (s.leader ? '在执行舱看龙头' : '')"
              @click="onSector(s)"
              @keydown.enter.prevent="onSector(s)"
            >
              <td class="name">
                {{ s.name }}<span v-if="streakText(s)" class="streak mono" :class="{ 'streak--hot': (s.topStreak ?? 0) >= 3 }">{{ streakText(s) }}</span>
              </td>
              <td class="r mono" :class="pnlClass(s.avgPct)">{{ s.avgPct != null && s.avgPct > 0 ? '+' : '' }}{{ ppText(s.avgPct, 2) }}</td>
              <td class="r mono">{{ s.upLimitCount ?? '—' }}</td>
              <td class="r mono">{{ ratioPct(s.advanceRatio, 0) }}</td>
              <td class="r mono t2">{{ compactAmount(s.amount) }}</td>
              <td>
                <SymbolName v-if="s.leader" :code="s.leader" mode="inline" :clickable="false" />
                <span v-else class="t3">—</span>
              </td>
              <td>
                <SymbolName v-if="s.core" :code="s.core" mode="inline" :clickable="false" />
                <span v-else class="t3">—</span>
              </td>
            </tr>
          </tbody>
        </table>
        <p v-else class="nd-blank">{{ sectorsReady ? '板块热度还没有产出。' : '板块热度没有返回。' }}</p>
      </div>

      <div class="mainline__col">
        <header class="nd-sec__head">
          <h2 class="nd-sec__title">异动</h2>
          <span v-if="alertsDate" class="nd-tag">{{ alertsDate }}</span>
          <NtHint text="盘中急拉、封板、开板的流水，按时间倒序，最多显示 14 条。点一行在右侧执行舱看这只票。" />
          <div class="nd-sec__meta">
            <div class="nd-seg" role="group" aria-label="异动类别">
              <button type="button" class="nd-seg__btn" :aria-pressed="kind === 'all'" @click="kind = 'all'">全部</button>
              <button type="button" class="nd-seg__btn" :aria-pressed="kind === 'limit_up'" @click="kind = 'limit_up'">封板<span class="nd-mono">{{ counts.limit_up }}</span></button>
              <button type="button" class="nd-seg__btn" :aria-pressed="kind === 'break'" @click="kind = 'break'">开板<span class="nd-mono">{{ counts.break }}</span></button>
              <button type="button" class="nd-seg__btn" :aria-pressed="kind === 'surge'" @click="kind = 'surge'">急拉<span class="nd-mono">{{ counts.surge }}</span></button>
            </div>
          </div>
        </header>
        <div class="mainline__feed">
          <NtAlertFeed :alerts="shownAlerts" :ready="alertsReady" :loading="loading" @select="(a) => emit('pick', a.symbol)" />
        </div>
      </div>
    </div>
  </section>
</template>

<style scoped>
.mainline__grid {
  display: grid;
  grid-template-columns: minmax(0, 1.2fr) minmax(0, 1fr);
  min-width: 0;
}

.mainline__col {
  min-width: 0;
  overflow-x: auto;
}

.mainline__col + .mainline__col {
  border-left: 1px solid var(--nt-border-1);
}

.mainline__feed {
  max-height: 336px;
  overflow-y: auto;
  padding: 0 12px 12px;
}

.name {
  font-weight: 500;
}

.streak {
  margin-left: 8px;
  font-size: var(--nt-fs-caption);
  font-weight: 400;
  color: var(--nt-text-3);
}

.streak--hot {
  color: var(--nt-warn);
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

.t2 {
  color: var(--nt-text-2);
}

.t3 {
  color: var(--nt-text-3);
}

.up {
  color: var(--nt-up);
}

.down {
  color: var(--nt-down);
}

@container deck-main (max-width: 820px) {
  .mainline__grid {
    grid-template-columns: minmax(0, 1fr);
  }

  .mainline__col + .mainline__col {
    border-left: 0;
    border-top: 1px solid var(--nt-border-1);
  }
}
</style>
