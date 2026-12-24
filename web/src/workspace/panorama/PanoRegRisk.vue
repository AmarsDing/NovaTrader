<script setup lang="ts">
/**
 * 个股全景 · 盘面 ·「监管风险」（业务深度方案第二期 N-06 / N-07，2026-12-07）。
 * - 偏离值：近 3 日、10 日累计偏离，距离异常波动还差多少，风险警示；
 * - 近 30 日减持、解禁、处罚、退市风险类公告（情报分类）；
 * - 事件日历里这只票未来 60 天的事件。
 * 指数日线没入库的日子，基准用同板块等权近似，并在标题旁标明。
 */
import { computed, ref, watch } from 'vue'
import { getRegRisk, type RegRisk } from '@/api/market'
import { CALENDAR_KIND_LABEL, listCalendar, timeline, type CalendarEvent, type IntelItem } from '@/api/intel'
import NtHint from '@/ui/NtHint.vue'
import { clock, pnlClass } from '@/utils/format'
import { formatDate } from '@/utils/time'
import { serverNow } from '@/utils/server-clock'
import { rangeStart } from '@/view/panorama'
import { REG_EVENT_LABEL } from '@/view/holding-risk'

const props = defineProps<{ code: string }>()

const risk = ref<RegRisk | null>(null)
const riskState = ref<'loading' | 'ok' | 'error'>('loading')
const notices = ref<IntelItem[]>([])
const events = ref<CalendarEvent[]>([])
let seq = 0

/** 监管相关的情报分类（和持仓告警共用一份） */
const REG_EVENTS = REG_EVENT_LABEL

async function load(code: string): Promise<void> {
  const my = ++seq
  riskState.value = 'loading'
  const today = formatDate(serverNow())
  const since = `${rangeStart(today, 30)}T00:00:00+08:00`
  const [r, t, c] = await Promise.allSettled([
    getRegRisk(code),
    timeline(code, { since, limit: 200 }),
    listCalendar({ symbol: code, start: today, end: rangeStart(today, -60) }),
  ])
  if (my !== seq) return
  risk.value = r.status === 'fulfilled' ? r.value : null
  riskState.value = r.status === 'fulfilled' ? 'ok' : 'error'
  notices.value = t.status === 'fulfilled' ? t.value.items.filter((i) => i.eventType && REG_EVENTS[i.eventType]).slice(0, 8) : []
  events.value = c.status === 'fulfilled' ? c.value.filter((e) => e.symbol === code).slice(0, 8) : []
}

watch(() => props.code, (c) => c && void load(c), { immediate: true })

const STATUS: Record<string, { text: string; tone: string }> = {
  normal: { text: '正常', tone: '' },
  near: { text: '接近异常波动', tone: 'nd-tag--warn' },
  abnormal: { text: '已达异常波动', tone: 'nd-tag--danger' },
  severe: { text: '严重异常波动', tone: 'nd-tag--danger' },
  unknown: { text: '数据不足', tone: '' },
}
const status = computed(() => STATUS[risk.value?.status ?? 'unknown'] ?? STATUS.unknown!)
const benchNote = computed(() => {
  const b = risk.value?.benchmark
  if (b === 'board_equal_weight') return '基准为同板块等权近似'
  if (b === 'mixed') return '部分日子基准为板块等权近似'
  return ''
})

function pts(v: number | null): string {
  return v == null ? '—' : `${v > 0 ? '+' : ''}${v.toFixed(2)}`
}
</script>

<template>
  <section class="pano-sec" aria-label="监管风险">
    <h3 class="pano-sec__t">
      监管风险
      <NtHint text="偏离值 = 个股涨跌幅 − 基准涨跌幅（百分点）。连续 3 个交易日累计偏离达到阈值即异常波动（主板 ±20，风险警示股 ±12，创业板和科创板 ±30，北交所 ±40）；10 日累计 +100 或 −50 为严重异常波动。基准按交易所口径取对应指数，指数日线没入库的日子用同板块全部股票的等权平均近似。「明天再偏离」是下一个交易日偏离达到多少就触发。" />
      <span v-if="risk?.st" class="nd-tag nd-tag--danger">风险警示</span>
      <span v-if="riskState === 'ok'" class="nd-tag" :class="status.tone">{{ status.text }}</span>
      <span v-if="benchNote" class="pano-meta">{{ benchNote }}</span>
    </h3>
    <p v-if="riskState === 'loading'" class="pano-muted">读取中</p>
    <p v-else-if="riskState === 'error' || !risk" class="pano-muted">监管风险没有返回</p>
    <template v-else>
      <dl class="pano-kv">
        <div><dt>3 日累计偏离</dt><dd class="pano-mono" :class="pnlClass(risk.dev3)">{{ pts(risk.dev3) }} / ±{{ risk.threshold ?? '—' }}</dd></div>
        <div><dt>10 日累计偏离</dt><dd class="pano-mono" :class="pnlClass(risk.dev10)">{{ pts(risk.dev10) }}</dd></div>
        <div><dt>明天再偏离（向上）</dt><dd class="pano-mono">{{ pts(risk.nextUp) }}</dd></div>
        <div><dt>明天再偏离（向下）</dt><dd class="pano-mono">{{ pts(risk.nextDown) }}</dd></div>
      </dl>
      <table v-if="risk.days.length" class="pano-tbl reg-days">
        <thead>
          <tr><th>日期</th><th class="r">涨跌</th><th class="r">基准</th><th class="r">偏离</th></tr>
        </thead>
        <tbody>
          <tr v-for="d in risk.days.slice(-5).reverse()" :key="d.tradeDate">
            <td class="pano-mono">{{ d.tradeDate }}</td>
            <td class="r pano-mono" :class="pnlClass(d.pct)">{{ pts(d.pct) }}</td>
            <td class="r pano-mono">{{ pts(d.benchPct) }}<span v-if="d.proxy" class="t3">≈</span></td>
            <td class="r pano-mono" :class="pnlClass(d.dev)">{{ pts(d.dev) }}</td>
          </tr>
        </tbody>
      </table>
    </template>

    <h4 class="reg-sub">近 30 日减持、解禁与处罚</h4>
    <p v-if="!notices.length" class="pano-muted">没有这类公告</p>
    <ul v-else class="reg-list">
      <li v-for="n in notices" :key="n.id">
        <span class="nd-tag">{{ REG_EVENTS[n.eventType || ''] }}</span>
        <span class="pano-mono t3">{{ formatDate(n.time) }} {{ clock(n.time) }}</span>
        <span class="reg-list__t">{{ n.title }}</span>
      </li>
    </ul>

    <h4 class="reg-sub">未来 60 天的事件</h4>
    <p v-if="!events.length" class="pano-muted">事件日历里没有这只票的事件</p>
    <ul v-else class="reg-list">
      <li v-for="e in events" :key="e.id">
        <span class="nd-tag">{{ CALENDAR_KIND_LABEL[e.kind] || e.kind }}</span>
        <span class="pano-mono t3">{{ e.date }}</span>
        <span class="reg-list__t">{{ e.title }}</span>
      </li>
    </ul>
  </section>
</template>

<style scoped>
.reg-days {
  margin-top: 8px;
}

.reg-sub {
  margin: 12px 0 4px;
  font-size: var(--nt-fs-caption);
  font-weight: 500;
  line-height: 1.35;
  color: var(--nt-text-2);
}

.reg-list {
  margin: 0;
  padding: 0;
  list-style: none;
}

.reg-list li {
  display: flex;
  align-items: center;
  gap: 8px;
  min-height: 28px;
  font-size: var(--nt-fs-caption);
  border-bottom: 1px solid var(--nt-border-0);
}

.reg-list__t {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--nt-text-1);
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
</style>
