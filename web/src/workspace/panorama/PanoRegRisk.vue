<script setup lang="ts">
/**
 * 个股全景 · 盘面 ·「监管风险」（N-06 / N-07 + W2-TG 严重异动进度条与 PB6 空间升级）：
 * - 真实 GetRegRisk 偏离进度条（3日累计偏离/阈值、10日偏离/+100%或-50%、next_up/next_down）；
 * - 接入 fetchPlaybooks() 真实 10日+100% / 30日+200% 严重异动停牌空间（SevereAnomalyHoldingHeadroom）；
 * - 公告与日历行可点击直达外链或模式感知情报面板；
 * - 严格区分「接口未返回/失败」与「确实无记录」，绝不把报错伪装为空态。
 */
import { computed, ref, watch } from 'vue'
import { fetchPlaybooks, type SevereAnomalyHoldingHeadroom } from '@/api/deep'
import { CALENDAR_KIND_LABEL, listCalendar, timeline, type CalendarEvent, type IntelItem } from '@/api/intel'
import { getRegRisk, type RegRisk } from '@/api/market'
import { useAccountStore } from '@/stores/account'
import NtBadge, { type BadgeTone } from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtHint from '@/ui/NtHint.vue'
import NtMissing from '@/ui/NtMissing.vue'
import { getShellBridge } from '@/ui/shell-bridge'
import { clock, pnlClass } from '@/utils/format'
import { withOfflineSettlement } from '@/utils/offline-guard'
import { serverNow } from '@/utils/server-clock'
import { formatDate } from '@/utils/time'
import { REG_EVENT_LABEL } from '@/view/holding-risk'
import { rangeStart, sameSymbol } from '@/view/panorama'
import { getWorkbench } from '@/workspace/inject'

const props = defineProps<{ code: string }>()
const account = useAccountStore()

type LoadState = 'loading' | 'ok' | 'error'

const risk = ref<RegRisk | null>(null)
const riskState = ref<LoadState>('loading')
const notices = ref<IntelItem[]>([])
const noticesState = ref<LoadState>('loading')
const events = ref<CalendarEvent[]>([])
const eventsState = ref<LoadState>('loading')
const headroom = ref<SevereAnomalyHoldingHeadroom | null>(null)
const playbooksState = ref<LoadState>('loading')
let seq = 0

const REG_EVENTS = REG_EVENT_LABEL

async function load(code: string): Promise<void> {
  const my = ++seq
  riskState.value = 'loading'
  noticesState.value = 'loading'
  eventsState.value = 'loading'
  playbooksState.value = 'loading'

  const today = formatDate(serverNow())
  const since = `${rangeStart(today, 30)}T00:00:00+08:00`
  const book = account.book === 'LIVE' ? 'LIVE' : 'SIM'

  const [r, t, c, pb] = await Promise.all([
    withOfflineSettlement((signal) => getRegRisk(code, { signal }), { fastFailIfOffline: false }),
    withOfflineSettlement((signal) => timeline(code, { since, limit: 200, signal }), { fastFailIfOffline: false }),
    withOfflineSettlement((signal) => listCalendar({ symbol: code, start: today, end: rangeStart(today, -60), signal }), { fastFailIfOffline: false }),
    withOfflineSettlement((signal) => fetchPlaybooks({ account: book }, { signal }), { fastFailIfOffline: false }),
  ])
  if (my !== seq) return

  if (r.ok) {
    risk.value = r.data
    riskState.value = 'ok'
  } else {
    risk.value = null
    riskState.value = 'error'
  }

  if (t.ok) {
    notices.value = t.data.items.filter((i) => i.eventType && REG_EVENTS[i.eventType]).slice(0, 8)
    noticesState.value = 'ok'
  } else {
    notices.value = []
    noticesState.value = 'error'
  }

  if (c.ok) {
    events.value = c.data.filter((e) => sameSymbol(e.symbol, code)).slice(0, 8)
    eventsState.value = 'ok'
  } else {
    events.value = []
    eventsState.value = 'error'
  }

  if (pb.ok) {
    const allHeadrooms: SevereAnomalyHoldingHeadroom[] = [
      ...(pb.data.severeAnomalyHoldings ?? []),
      ...pb.data.playbooks.flatMap((p) => p.severeAnomalyHoldings ?? []),
    ]
    headroom.value = allHeadrooms.find((h) => sameSymbol(h.symbol, code)) ?? null
    playbooksState.value = 'ok'
  } else {
    headroom.value = null
    playbooksState.value = 'error'
  }
}

watch(() => props.code, (c) => c && void load(c), { immediate: true })

const STATUS: Record<string, { text: string; tone: BadgeTone }> = {
  normal: { text: '正常', tone: 'success' },
  near: { text: '接近异常波动', tone: 'warn' },
  abnormal: { text: '已达异常波动', tone: 'danger' },
  severe: { text: '严重异常波动', tone: 'danger' },
  unknown: { text: '数据不足', tone: 'neutral' },
}
const status = computed(() => STATUS[risk.value?.status ?? 'unknown'] ?? STATUS.unknown!)
const benchNote = computed(() => {
  const b = risk.value?.benchmark
  if (b === 'board_equal_weight') return '基准为同板块等权近似'
  if (b === 'mixed') return '部分日子基准为板块等权近似'
  return ''
})

function clampPct(v: number): number {
  return Math.max(0, Math.min(100, v))
}

const dev3Progress = computed<{ pct: number; tone: 'ok' | 'warn' | 'danger' } | null>(() => {
  const r = risk.value
  if (!r || r.dev3 == null || r.threshold == null || r.threshold <= 0) return null
  const ratio = Math.abs(r.dev3) / r.threshold
  return {
    pct: clampPct(ratio * 100),
    tone: ratio >= 1 ? 'danger' : ratio >= 0.75 ? 'warn' : 'ok',
  }
})

const dev10Progress = computed<{ pct: number; capLabel: string; tone: 'ok' | 'warn' | 'danger' } | null>(() => {
  const r = risk.value
  if (!r || r.dev10 == null) return null
  const cap = r.dev10 >= 0 ? 100 : 50
  const ratio = Math.abs(r.dev10) / cap
  return {
    pct: clampPct(ratio * 100),
    capLabel: r.dev10 >= 0 ? '+100%' : '-50%',
    tone: ratio >= 1 ? 'danger' : ratio >= 0.75 ? 'warn' : 'ok',
  }
})

const pb10dBar = computed<{ pct: number; tone: 'ok' | 'warn' | 'danger' } | null>(() => {
  const v = headroom.value?.cumReturn10dPct
  if (v == null || !Number.isFinite(v)) return null
  const ratio = Math.max(0, v) / 100
  return {
    pct: clampPct(ratio * 100),
    tone: ratio >= 1 ? 'danger' : ratio >= 0.75 ? 'warn' : 'ok',
  }
})

const pb30dBar = computed<{ pct: number; tone: 'ok' | 'warn' | 'danger' } | null>(() => {
  const v = headroom.value?.cumReturn30dPct
  if (v == null || !Number.isFinite(v)) return null
  const ratio = Math.max(0, v) / 200
  return {
    pct: clampPct(ratio * 100),
    tone: ratio >= 1 ? 'danger' : ratio >= 0.75 ? 'warn' : 'ok',
  }
})

function pts(v: number | null | undefined): string {
  return v == null || !Number.isFinite(v) ? '—' : `${v > 0 ? '+' : ''}${v.toFixed(2)}%`
}

function openPanelSmart(panelId: string, params?: Record<string, unknown>) {
  const bridgeOpen = getShellBridge().openPanel
  if (bridgeOpen) {
    bridgeOpen(panelId, params)
    return
  }
  getWorkbench()?.openPanel(panelId, params)
}

function onClickNotice(n: IntelItem) {
  if (n.url) {
    window.open(n.url, '_blank', 'noopener')
    return
  }
  openPanelSmart('intel', { symbol: props.code, highlight: n.id || undefined })
}

function onClickEvent(e: CalendarEvent) {
  openPanelSmart('intel', { symbol: props.code, highlight: e.newsId || e.id || undefined, view: 'calendar' })
}
</script>

<template>
  <section class="pano-sec" aria-label="监管风险">
    <h3 class="pano-sec__t">
      监管风险与严重异动空间
      <NtHint text="偏离值 = 个股涨跌幅 − 基准涨跌幅（百分点）。连续 3 日偏离达阈值即异常波动（主板 ±20，ST ±12，创业/科创 ±30，北交 ±40）；10 日 +100% / 30 日 +200% 为严重异常波动停牌红线。" />
      <NtBadge v-if="risk?.st" tone="danger">风险警示</NtBadge>
      <NtBadge v-if="riskState === 'ok'" :tone="status.tone">{{ status.text }}</NtBadge>
      <span v-if="benchNote" class="pano-meta">{{ benchNote }}</span>
    </h3>

    <p v-if="riskState === 'loading'" class="pano-muted">读取中</p>
    <p v-else-if="riskState === 'error' || !risk" class="pano-muted">
      监管风险接口未返回 · <NtButton size="sm" variant="quiet" @click="load(code)">重试</NtButton>
    </p>
    <template v-else>
      <div class="reg-bars">
        <div class="reg-bar">
          <div class="reg-bar__head">
            <span class="reg-bar__k">3 日累计偏离</span>
            <span class="pano-mono" :class="pnlClass(risk.dev3)">
              {{ pts(risk.dev3) }} / ±{{ risk.threshold != null ? `${risk.threshold}%` : '—' }}
            </span>
          </div>
          <div class="reg-track" role="progressbar" :aria-valuenow="dev3Progress?.pct ?? 0" aria-valuemin="0" aria-valuemax="100">
            <span
              v-if="dev3Progress"
              class="reg-fill"
              :class="`is-${dev3Progress.tone}`"
              :style="{ width: `${dev3Progress.pct}%` }"
            />
          </div>
        </div>

        <div class="reg-bar">
          <div class="reg-bar__head">
            <span class="reg-bar__k">10 日累计偏离</span>
            <span class="pano-mono" :class="pnlClass(risk.dev10)">
              {{ pts(risk.dev10) }} / {{ dev10Progress?.capLabel ?? '+100%' }}
            </span>
          </div>
          <div class="reg-track" role="progressbar" :aria-valuenow="dev10Progress?.pct ?? 0" aria-valuemin="0" aria-valuemax="100">
            <span
              v-if="dev10Progress"
              class="reg-fill"
              :class="`is-${dev10Progress.tone}`"
              :style="{ width: `${dev10Progress.pct}%` }"
            />
          </div>
        </div>
      </div>

      <dl class="pano-kv reg-kv">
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

    <!-- PB6 严重异动停牌空间（10日 +100% / 30日 +200%） -->
    <div class="reg-headroom">
      <div class="reg-sub-row">
        <h4 class="reg-sub">PB6 严重异动停牌空间（10日 / 30日）</h4>
        <NtBadge
          v-if="headroom?.status"
          :tone="headroom.status === 'triggered' ? 'danger' : headroom.status === 'armed' ? 'warn' : 'success'"
        >
          {{ headroom.status === 'triggered' ? '已触及减仓' : headroom.status === 'armed' ? '逼近警戒' : '安全区间' }}
        </NtBadge>
      </div>
      <p v-if="playbooksState === 'loading'" class="pano-muted">剧本空间读取中…</p>
      <p v-else-if="playbooksState === 'error'" class="pano-muted">
        PB6 剧本接口未返回 · <NtButton size="sm" variant="quiet" @click="load(code)">重试</NtButton>
      </p>
      <p v-else-if="!headroom" class="pano-muted">当前不在 PB6 持仓严重异动监控清单中</p>
      <div v-else class="reg-bars">
        <div class="reg-bar">
          <div class="reg-bar__head">
            <span class="reg-bar__k">10 日累计涨幅</span>
            <span v-if="headroom.cumReturn10dPct != null" class="pano-mono">{{ pts(headroom.cumReturn10dPct) }} / +100%</span>
            <NtMissing v-else label="—" />
          </div>
          <div class="reg-track">
            <span v-if="pb10dBar" class="reg-fill" :class="`is-${pb10dBar.tone}`" :style="{ width: `${pb10dBar.pct}%` }" />
          </div>
        </div>
        <div class="reg-bar">
          <div class="reg-bar__head">
            <span class="reg-bar__k">30 日累计涨幅</span>
            <span v-if="headroom.cumReturn30dPct != null" class="pano-mono">{{ pts(headroom.cumReturn30dPct) }} / +200%</span>
            <NtMissing v-else label="—" />
          </div>
          <div class="reg-track">
            <span v-if="pb30dBar" class="reg-fill" :class="`is-${pb30dBar.tone}`" :style="{ width: `${pb30dBar.pct}%` }" />
          </div>
        </div>
        <div class="reg-headroom__meta pano-mono">
          <span>次日向上余量 {{ pts(headroom.regNextUpHeadroomPct) }}</span>
          <span v-if="headroom.trimShares != null && headroom.trimShares > 0" class="warn">
            建议减仓 {{ headroom.trimShares }} 股
          </span>
        </div>
      </div>
    </div>

    <h4 class="reg-sub">近 30 日减持、解禁与处罚</h4>
    <p v-if="noticesState === 'loading'" class="pano-muted">公告读取中…</p>
    <p v-else-if="noticesState === 'error'" class="pano-muted">
      公告接口未返回 · <NtButton size="sm" variant="quiet" @click="load(code)">重试</NtButton>
    </p>
    <p v-else-if="!notices.length" class="pano-muted">近 30 日没有这类公告</p>
    <ul v-else class="reg-list">
      <li v-for="n in notices" :key="n.id">
        <button type="button" class="reg-row-btn" @click="onClickNotice(n)">
          <span class="nd-tag">{{ REG_EVENTS[n.eventType || ''] }}</span>
          <span class="pano-mono t3">{{ formatDate(n.time) }} {{ clock(n.time) }}</span>
          <span class="reg-list__t">{{ n.title }}</span>
        </button>
      </li>
    </ul>

    <h4 class="reg-sub">未来 60 天的事件</h4>
    <p v-if="eventsState === 'loading'" class="pano-muted">事件日历读取中…</p>
    <p v-else-if="eventsState === 'error'" class="pano-muted">
      事件日历接口未返回 · <NtButton size="sm" variant="quiet" @click="load(code)">重试</NtButton>
    </p>
    <p v-else-if="!events.length" class="pano-muted">事件日历里没有这只票的事件</p>
    <ul v-else class="reg-list">
      <li v-for="e in events" :key="e.id">
        <button type="button" class="reg-row-btn" @click="onClickEvent(e)">
          <span class="nd-tag">{{ CALENDAR_KIND_LABEL[e.kind] || e.kind }}</span>
          <span class="pano-mono t3">{{ e.date }}</span>
          <span class="reg-list__t">{{ e.title }}</span>
        </button>
      </li>
    </ul>
  </section>
</template>

<style scoped>
.reg-bars {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 8px 12px;
  margin-bottom: 8px;
}

.reg-bar {
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: 6px 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
}

.reg-bar__head {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 8px;
  font-size: var(--nt-fs-micro);
}

.reg-bar__k {
  color: var(--nt-text-3);
}

.reg-track {
  position: relative;
  height: 5px;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-bg-3);
  overflow: hidden;
}

.reg-fill {
  display: block;
  height: 100%;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-accent);
}

.reg-fill.is-warn {
  background: var(--nt-warn);
}

.reg-fill.is-danger {
  background: var(--nt-danger);
}

.reg-kv {
  margin-top: 4px;
}

.reg-days {
  margin-top: 8px;
}

.reg-headroom {
  margin-top: 10px;
}

.reg-headroom__meta {
  grid-column: 1 / -1;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
}

.reg-sub-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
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
  border-bottom: 1px solid var(--nt-border-0);
}

.reg-row-btn {
  display: flex;
  align-items: center;
  gap: 8px;
  width: 100%;
  min-height: 28px;
  padding: 2px 4px;
  border: none;
  border-radius: var(--nt-radius-s);
  background: transparent;
  font: inherit;
  font-size: var(--nt-fs-caption);
  text-align: left;
  cursor: pointer;
}

.reg-row-btn:hover {
  background: var(--nt-accent-soft);
}

.reg-row-btn:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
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

.warn {
  color: var(--nt-warn);
}
</style>
