<script setup lang="ts">
/**
 * 6 大极端实盘处置剧本布防板（Wave 2 Track D）：
 * - 调用 fetchPlaybooks() 展示 PB1–PB6 的实时待命/警戒/触发状态、命中标的、推荐处置动作与审计留痕；
 * - 完整渲染全部 severeAnomalyHoldings 持仓行（不截断）；
 * - 90-8-2 静默至越界配色：待命态中性静默，仅警戒（warn）与已触发（danger）点亮；
 * - 双层 34px .nt-card-head + 28px .nt-card-subbar（承载 R17 危机档位、新开仓状态与禁买标的遥测胶囊）；
 * - 接入 offline-guard，后端离线立即呈现结构化空态与 —（没取到 ≠ 0）。
 */
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { fetchPlaybooks, type PlaybookPosture, type PlaybookStateItem } from '@/api/deep'
import SymbolName from '@/display/SymbolName.vue'
import NtBadge, { type BadgeTone } from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtHint from '@/ui/NtHint.vue'
import { clock, ratioPct } from '@/utils/format'
import { withOfflineSettlement, type SettlementStatus } from '@/utils/offline-guard'
import { extractPb3Headroom, type SevereAnomalyHeadroomView } from '@/view/risk-scenario'

interface PlaybookCatalogItem {
  id: string
  code: string
  title: string
  guardRule: string
}

const PLAYBOOK_CATALOG: PlaybookCatalogItem[] = [
  {
    id: 'Playbook1_LimitDownFreeze',
    code: 'PB1',
    title: '一字跌停枯竭',
    guardRule: '禁反复撤重 · 单笔排队+开板逃生',
  },
  {
    id: 'Playbook2_BrokenBoardTianDiBan',
    code: 'PB2',
    title: '炸板天地板',
    guardRule: 'T+1 锁仓生成次日 09:20 止损预案',
  },
  {
    id: 'Playbook3_SevereAnomalyTrim',
    code: 'PB3',
    title: '严重异动停牌线',
    guardRule: '10日+100%/30日+200% <4% 尾盘减半',
  },
  {
    id: 'Playbook4_CorpActionMinefield',
    code: 'PB4',
    title: '公司行动避雷',
    guardRule: '配股/高红利税/面值退市/大额解禁',
  },
  {
    id: 'Playbook5_MicrocapLiquidityCrash',
    code: 'PB5',
    title: 'R17 流动性踩踏',
    guardRule: '跌停≥50/微盘超额≤-6% 四级降仓',
  },
  {
    id: 'Playbook6_BrokerDisconnectGhostOrder',
    code: 'PB6',
    title: 'MiniQMT 断线自愈',
    guardRule: '三方对账锁仓 · 价格笼子废单自愈',
  },
]

const props = withDefaults(
  defineProps<{
    book?: 'SIM' | 'LIVE' | string
    compactOffline?: boolean
  }>(),
  { book: 'SIM', compactOffline: false },
)

const emit = defineEmits<{
  (e: 'posture', posture: PlaybookPosture | null): void
}>()

const status = ref<SettlementStatus>('idle')
const offlineReason = ref('')
const errorText = ref('')
const posture = ref<PlaybookPosture | null>(null)
const selectedId = ref<string>('')

let ctrl: AbortController | null = null

interface MergedPlaybook extends PlaybookCatalogItem {
  live: PlaybookStateItem | null
  stateLabel: string
  stateTone: BadgeTone
  stateClass: string
}

function statusMeta(st: string | undefined, isOffline: boolean): { label: string; tone: BadgeTone; cls: string } {
  if (isOffline) return { label: '离线', tone: 'neutral', cls: 'is-offline' }
  const s = (st || '').toLowerCase()
  if (s === 'triggered') return { label: '已触发', tone: 'danger', cls: 'is-triggered' }
  if (s === 'armed') return { label: '警戒布防', tone: 'warn', cls: 'is-armed' }
  // 90-8-2 静默至越界：待命守望采用中性静默，不铺绿色噪声
  if (s === 'standby') return { label: '待命守望', tone: 'neutral', cls: 'is-standby' }
  if (s === 'degraded_unverified') return { label: '降级未核', tone: 'warn', cls: 'is-armed' }
  return { label: '未核对', tone: 'neutral', cls: 'is-offline' }
}

const mergedPlaybooks = computed<MergedPlaybook[]>(() => {
  const byId = new Map<string, PlaybookStateItem>()
  const byCode = new Map<string, PlaybookStateItem>()
  for (const pb of posture.value?.playbooks ?? []) {
    if (pb.id) byId.set(pb.id, pb)
    if (pb.code) byCode.set(pb.code.toUpperCase(), pb)
  }
  const offline = status.value === 'offline' || !posture.value
  return PLAYBOOK_CATALOG.map((cat) => {
    const live = byId.get(cat.id) ?? byCode.get(cat.code) ?? null
    const meta = statusMeta(live?.status, offline)
    return {
      ...cat,
      live,
      stateLabel: meta.label,
      stateTone: meta.tone,
      stateClass: meta.cls,
    }
  })
})

const selectedPlaybook = computed<MergedPlaybook | null>(() => {
  if (!selectedId.value) return null
  return mergedPlaybooks.value.find((p) => p.id === selectedId.value) ?? null
})

function isUnverified(code: string): boolean {
  return posture.value?.playbooks.some((p) => p.code.toUpperCase() === code && p.status === 'degraded_unverified') ?? false
}
const unverifiedCount = computed(
  () => posture.value?.playbooks.filter((p) => p.status === 'degraded_unverified').length ?? 0,
)

const crisisTierMeta = computed<{ label: string; tone: BadgeTone }>(() => {
  const tier = posture.value?.activeCrisisTier
  if (tier == null) return { label: '—', tone: 'neutral' }
  // 危机档没有真实读数时后端给 0：不能写成「常态」。
  if (tier === 0 && isUnverified('PB5')) return { label: '危机档未核', tone: 'warn' }
  if (tier === 0) return { label: 'Lv0 常态', tone: 'neutral' }
  if (tier === 1) return { label: 'Lv1 警戒 60%', tone: 'warn' }
  if (tier === 2) return { label: 'Lv2 收缩 40%', tone: 'danger' }
  return { label: `Lv${tier} 防御 ≤20%`, tone: 'danger' }
})

const openGateMeta = computed<{ label: string; tone: BadgeTone }>(() => {
  if (!posture.value) return { label: '—', tone: 'neutral' }
  // 区分「暂停新开·持仓续管」(Amber warn) 与 KillSwitch L0 (Rose-Magenta danger)
  if (posture.value.haltNewOpens) return { label: '暂停新开 · 持仓续管', tone: 'warn' }
  if (posture.value.haltSatelliteBuys) return { label: '禁卫星开仓', tone: 'warn' }
  return { label: '允许开仓', tone: 'neutral' }
})

const blockedBuySymbols = computed(() => posture.value?.blockedBuySymbols ?? [])
const pb3Headroom = computed<SevereAnomalyHeadroomView[]>(() => extractPb3Headroom(posture.value))
const pb3Tightest = computed<SevereAnomalyHeadroomView | null>(() => pb3Headroom.value[0] ?? null)

function headroomTone(item: SevereAnomalyHeadroomView): BadgeTone {
  if (item.status === 'triggered' || (item.regNextUpHeadroomPct != null && item.regNextUpHeadroomPct < 4)) return 'danger'
  if (item.status === 'armed' || (item.regNextUpHeadroomPct != null && item.regNextUpHeadroomPct < 8)) return 'warn'
  return 'neutral'
}

function headroomBarWidth(pct: number | null): string {
  if (pct == null || !Number.isFinite(pct)) return '0%'
  const proximity = Math.max(0, Math.min(20, 20 - pct))
  return `${Math.max(6, Math.round((proximity / 20) * 100))}%`
}

function fmtSignedReturn(v: number | null): string {
  if (v == null || !Number.isFinite(v)) return '—'
  return `${v >= 0 ? '+' : ''}${v.toFixed(1)}%`
}

function toggleSelect(id: string) {
  selectedId.value = selectedId.value === id ? '' : id
}

async function load(forceRetry = false): Promise<void> {
  ctrl?.abort()
  ctrl = new AbortController()
  const signal = ctrl.signal

  status.value = 'loading'
  offlineReason.value = ''
  errorText.value = ''

  const account = props.book === 'LIVE' ? 'LIVE' : 'SIM'
  const res = await withOfflineSettlement(
    (sig) => fetchPlaybooks({ account }, { signal: sig }),
    { timeoutMs: 3500, fastFailIfOffline: !forceRetry, signal },
  )

  if (signal.aborted) return

  if (res.ok) {
    posture.value = res.data
    status.value = 'ready'
    emit('posture', res.data)
    const firstTriggered = res.data.playbooks.find((p) => p.status === 'triggered')
    if (firstTriggered && !selectedId.value) {
      selectedId.value = firstTriggered.id
    }
    return
  }

  posture.value = null
  emit('posture', null)
  if (res.offline) {
    status.value = 'offline'
    offlineReason.value = res.reason
  } else {
    status.value = 'error'
    errorText.value = res.reason || '极端剧本态势未返回'
  }
}

watch(
  () => props.book,
  () => {
    void load(false)
  },
)

onMounted(() => {
  void load(false)
})

onBeforeUnmount(() => {
  ctrl?.abort()
  ctrl = null
})

defineExpose({ load })
</script>

<template>
  <section class="pb nt-terminal-card" aria-label="6 大极端实盘处置剧本布防板">
    <header class="nt-card-head">
      <div class="nt-card-head__left">
        <h2 class="nt-card-head__title">6 大极端处置剧本</h2>
        <NtHint
          text="覆盖 A 股实盘 6 大尾部极端场景（PB1 一字跌停、PB2 炸板天地板、PB3 严重异动停牌线、PB4 公司行动避雷、PB5 R17 流动性踩踏四级降仓、PB6 MiniQMT 断线幽灵单自愈）。所有剧本严格 Fail-Closed，命中高危立即收紧新开仓闸门与仓位上限，所有委托仍须过 R01–R19 风控链。"
        />
        <NtBadge
          v-if="posture?.triggeredCount != null && posture.triggeredCount > 0"
          tone="danger"
          dot
        >
          触发 {{ posture.triggeredCount }}
        </NtBadge>
        <NtBadge
          v-else-if="posture?.armedCount != null && posture.armedCount > 0"
          tone="warn"
          dot
        >
          警戒 {{ posture.armedCount }}
        </NtBadge>
        <NtBadge v-else-if="status === 'offline'" tone="warn">离线</NtBadge>
        <NtBadge v-else-if="unverifiedCount > 0" tone="warn">{{ unverifiedCount }} 项缺数据未核</NtBadge>
        <NtBadge v-else-if="posture" tone="neutral">全线守望</NtBadge>
      </div>

      <div class="nt-card-head__actions">
        <NtButton size="sm" variant="quiet" :loading="status === 'loading'" @click="load(true)">刷新</NtButton>
      </div>
    </header>

    <!-- 28px 副栏：R17 态势 + 新开仓闸门 + 禁买标的遥测 -->
    <div class="nt-card-subbar pb__subbar">
      <div class="pb__subbar-left nt-tabular">
        <NtBadge :tone="crisisTierMeta.tone">{{ crisisTierMeta.label }}</NtBadge>
        <NtBadge :tone="openGateMeta.tone">{{ openGateMeta.label }}</NtBadge>
        <span class="t3">
          仓位上限 <strong class="t1">{{ posture?.effectivePosCap != null ? ratioPct(posture.effectivePosCap, 0) : '—' }}</strong>
        </span>
      </div>
      <div class="pb__subbar-right nt-tabular t3">
        <template v-if="blockedBuySymbols.length">
          禁买 {{ blockedBuySymbols.slice(0, 3).join('、') }}<template v-if="blockedBuySymbols.length > 3"> +{{ blockedBuySymbols.length - 3 }}</template>
        </template>
        <template v-else>
          触发/警戒 {{ posture?.triggeredCount ?? '—' }}/{{ posture?.armedCount ?? '—' }}
        </template>
      </div>
    </div>

    <div class="pb__body">
      <div v-if="status === 'offline' && compactOffline" class="pb__offline-inline" role="status" aria-live="polite">
        <span class="t2">PB1–PB6 极端剧本实时态势未连接（均按 — 处理）</span>
        <span class="nt-tabular t3">R17 — · 仓位上限 — · 触发/警戒 —/—</span>
      </div>

      <div v-else-if="status === 'offline'" class="nt-offline-state" role="status" aria-live="polite">
        <span class="nt-offline-state__badge">离线 · 没取到 ≠ 0</span>
        <span class="nt-offline-state__title">极端剧本实时布防态势暂不可用</span>
        <span class="nt-offline-state__meta">{{ offlineReason || '后端服务不可达' }}</span>
        <NtButton size="sm" @click="load(true)">重试连接</NtButton>
      </div>

      <template v-else>
        <div v-if="status === 'error'" class="pb__err" role="alert">
          <span>{{ errorText }}</span>
          <NtButton size="sm" variant="quiet" @click="load(true)">重试</NtButton>
        </div>

        <!-- 2x3 紧凑剧本布防网格 -->
        <div class="pb__grid">
          <button
            v-for="item in mergedPlaybooks"
            :key="item.id"
            type="button"
            class="pb__tile"
            :class="[item.stateClass, { 'is-selected': selectedId === item.id }]"
            :aria-pressed="selectedId === item.id"
            @click="toggleSelect(item.id)"
          >
            <div class="pb__tile-top">
              <span class="pb__code nt-tabular">{{ item.code }}</span>
              <span class="pb__name">{{ item.title }}</span>
              <NtBadge class="pb__st" :tone="item.stateTone">{{ item.stateLabel }}</NtBadge>
            </div>

            <div class="pb__rule">{{ item.guardRule }}</div>

            <div class="pb__tile-foot nt-tabular">
              <span v-if="item.live?.triggeredSymbols.length" class="pb__syms">
                命中 {{ item.live.triggeredSymbols.slice(0, 2).join('、') }}
                <template v-if="item.live.triggeredSymbols.length > 2">
                  +{{ item.live.triggeredSymbols.length - 2 }}
                </template>
              </span>
              <span
                v-else-if="item.code === 'PB3' && pb3Tightest && pb3Tightest.regNextUpHeadroomPct != null"
                :class="headroomTone(pb3Tightest) === 'danger' ? 'pb__syms' : headroomTone(pb3Tightest) === 'warn' ? 'warn' : 't3'"
              >
                最紧 {{ pb3Tightest.symbol }} 余 {{ pb3Tightest.regNextUpHeadroomPct.toFixed(1) }}%
              </span>
              <span v-else class="t3">命中 —</span>
              <span class="t3">计 {{ item.live?.triggerCount ?? '—' }}</span>
            </div>
          </button>
        </div>

        <!-- PB3 严重异动停牌空间：渲染全部 severeAnomalyHoldings 行 -->
        <div v-if="pb3Headroom.length" class="pb__headroom" aria-label="PB3 严重异动停牌空间">
          <div class="pb__hr-head">
            <span class="pb__hr-title">PB3 严重异动停牌空间（共 {{ pb3Headroom.length }} 只 · 10日+100% / 30日+200%）</span>
            <span class="nt-tabular t3">&lt;8% 警戒 · &lt;4% 尾盘减半 50%</span>
          </div>
          <div class="pb__hr-list">
            <div
              v-for="item in pb3Headroom"
              :key="item.symbol"
              class="pb__hr-row"
              :class="`is-${headroomTone(item)}`"
            >
              <div class="pb__hr-top">
                <SymbolName :code="item.symbol" mode="inline" :clickable="false" />
                <span class="nt-tabular t3 pb__hr-cum">
                  10日 {{ fmtSignedReturn(item.cumReturn10dPct) }} · 30日 {{ fmtSignedReturn(item.cumReturn30dPct) }}
                </span>
                <span class="pb__hr-right">
                  <NtBadge v-if="item.trimShares != null && item.trimShares > 0" tone="danger">
                    尾盘减半 {{ item.trimShares }}股
                  </NtBadge>
                  <strong class="nt-tabular pb__hr-pct" :class="headroomTone(item)">
                    余 {{ item.regNextUpHeadroomPct != null ? `${item.regNextUpHeadroomPct.toFixed(1)}%` : '—' }}
                  </strong>
                </span>
              </div>
              <div
                class="pb__hr-bar"
                role="img"
                :aria-label="`${item.symbol} 距严重异动停牌剩余空间 ${item.regNextUpHeadroomPct != null ? `${item.regNextUpHeadroomPct.toFixed(1)}%` : '未知'}`"
              >
                <i :style="{ width: headroomBarWidth(item.regNextUpHeadroomPct) }" />
              </div>
            </div>
          </div>
        </div>

        <!-- 选中剧本的处置动作与原因展开面板 -->
        <div v-if="selectedPlaybook" class="pb__detail">
          <div class="pb__detail-head">
            <strong class="pb__detail-title">
              <span class="nt-tabular">{{ selectedPlaybook.code }}</span> · {{ selectedPlaybook.title }}
            </strong>
            <NtBadge :tone="selectedPlaybook.stateTone">{{ selectedPlaybook.stateLabel }}</NtBadge>
            <span v-if="selectedPlaybook.live?.lastEvaluatedAt" class="nt-tabular t3 pb__detail-time">
              评估 {{ clock(selectedPlaybook.live.lastEvaluatedAt) }}
            </span>
          </div>

          <ul v-if="selectedPlaybook.live?.reasons.length" class="pb__reasons">
            <li v-for="(r, idx) in selectedPlaybook.live.reasons" :key="idx">{{ r }}</li>
          </ul>
          <p v-else class="pb__detail-empty">
            {{ selectedPlaybook.live ? '当前无异常触发原因，规则持续守望中。' : '后端离线，暂无实时触发明细。' }}
          </p>

          <div v-if="selectedPlaybook.live?.actions.length" class="pb__actions">
            <div v-for="(act, idx) in selectedPlaybook.live.actions" :key="`${act.code}-${idx}`" class="pb__act-row">
              <NtBadge :tone="act.mandatory ? 'danger' : 'warn'">{{ act.mandatory ? '强制' : '建议' }}</NtBadge>
              <span class="nt-tabular pb__act-sym">{{ act.targetSymbol || '全局' }}</span>
              <span class="pb__act-desc">{{ act.description || act.code }}</span>
              <span v-if="act.scheduleWindow" class="nt-tabular t3">{{ act.scheduleWindow }}</span>
            </div>
          </div>
        </div>

        <!-- 近期剧本状态切换审计条 -->
        <div v-if="posture?.auditLogs.length" class="pb__audit">
          <span class="pb__audit-k">剧本审计留痕</span>
          <div v-for="log in posture.auditLogs.slice(0, 2)" :key="`${log.id}-${log.at}`" class="pb__audit-row">
            <span class="nt-tabular t3">{{ clock(log.at) }}</span>
            <span class="nt-tabular pb__audit-id">{{ log.playbookId.replace(/^Playbook(\d+)_.*/, 'PB$1') }}</span>
            <span class="pb__audit-sum">{{ log.summary || `${log.prevStatus} → ${log.newStatus}` }}</span>
          </div>
        </div>
      </template>
    </div>
  </section>
</template>

<style scoped>
.pb__subbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--nt-sp-2);
  height: 28px;
  min-height: 28px;
  padding: 0 var(--nt-sp-3);
  border-bottom: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
  font-size: var(--nt-fs-micro);
}

.pb__subbar-left,
.pb__subbar-right {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.pb__body {
  display: flex;
  flex-direction: column;
  gap: var(--nt-sp-2);
  padding: var(--nt-sp-3);
  min-width: 0;
}

.pb__offline-inline {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--nt-sp-2);
  flex-wrap: wrap;
  padding: 6px 10px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
  font-size: var(--nt-fs-micro);
}

.pb__err {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--nt-sp-2);
  padding: var(--nt-sp-2) var(--nt-sp-3);
  border-radius: var(--nt-radius-m);
  border: 1px solid color-mix(in srgb, var(--nt-danger) 40%, transparent);
  background: var(--nt-danger-soft);
  color: var(--nt-danger);
  font-size: var(--nt-fs-caption);
}

.pb__grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: var(--nt-sp-2);
}

.pb__tile {
  display: flex;
  flex-direction: column;
  gap: 6px;
  padding: 10px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-bg);
  color: var(--nt-text-1);
  font: inherit;
  text-align: left;
  cursor: pointer;
  min-width: 0;
}

.pb__tile:hover {
  background: var(--nt-bg-2);
  border-color: var(--nt-border-2);
}

.pb__tile.is-selected {
  border-color: var(--nt-accent-border);
  box-shadow: inset 2px 0 0 var(--nt-accent);
}

.pb__tile.is-triggered {
  border-color: color-mix(in srgb, var(--nt-danger) 48%, var(--nt-border-1));
  background: color-mix(in srgb, var(--nt-danger) 7%, var(--nt-data-bg));
}

.pb__tile.is-armed {
  border-color: color-mix(in srgb, var(--nt-warn) 44%, var(--nt-border-1));
  background: color-mix(in srgb, var(--nt-warn) 6%, var(--nt-data-bg));
}

.pb__tile:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.pb__tile-top {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
}

.pb__code {
  font-size: var(--nt-fs-micro);
  font-weight: 600;
  color: var(--nt-text-2);
  flex-shrink: 0;
}

.pb__tile.is-armed .pb__code {
  color: var(--nt-warn);
}

.pb__tile.is-triggered .pb__code {
  color: var(--nt-danger);
}

.pb__name {
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  color: var(--nt-text-1);
  white-space: nowrap;
  flex: 1 1 auto;
  min-width: 0;
}

.pb__st {
  flex-shrink: 0;
}

.pb__rule {
  font-size: var(--nt-fs-micro);
  line-height: 16px;
  color: var(--nt-text-2);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.pb__tile-foot {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
  font-size: var(--nt-fs-micro);
}

.pb__syms {
  color: var(--nt-danger);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.pb__detail {
  display: flex;
  flex-direction: column;
  gap: var(--nt-sp-2);
  padding: 10px 12px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-inset);
}

.pb__detail-head {
  display: flex;
  align-items: center;
  gap: var(--nt-sp-2);
  font-size: var(--nt-fs-caption);
}

.pb__detail-title {
  color: var(--nt-text-1);
}

.pb__detail-time {
  margin-left: auto;
  font-size: var(--nt-fs-micro);
}

.pb__reasons {
  margin: 0;
  padding-left: 16px;
  display: flex;
  flex-direction: column;
  gap: 4px;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
}

.pb__detail-empty {
  margin: 0;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.pb__actions {
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.pb__act-row {
  display: flex;
  align-items: center;
  gap: var(--nt-sp-2);
  padding: 4px 8px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-data-bg);
  font-size: var(--nt-fs-micro);
}

.pb__act-sym {
  font-weight: 600;
  color: var(--nt-text-1);
  flex-shrink: 0;
}

.pb__act-desc {
  flex: 1 1 auto;
  color: var(--nt-text-2);
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.pb__audit {
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding-top: var(--nt-sp-2);
  border-top: 1px solid var(--nt-border-0);
}

.pb__audit-k {
  font-size: var(--nt-fs-micro);
  font-weight: 600;
  color: var(--nt-text-3);
}

.pb__audit-row {
  display: grid;
  grid-template-columns: 56px 32px minmax(0, 1fr);
  gap: var(--nt-sp-2);
  font-size: var(--nt-fs-micro);
  align-items: baseline;
}

.pb__audit-id {
  color: var(--nt-text-2);
  font-weight: 600;
}

.pb__audit-sum {
  color: var(--nt-text-2);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.t1 {
  color: var(--nt-text-1);
}

.t2 {
  color: var(--nt-text-2);
}

.t3 {
  color: var(--nt-text-3);
}

.warn {
  color: var(--nt-warn);
}

.danger {
  color: var(--nt-danger);
}

.pb__headroom {
  display: flex;
  flex-direction: column;
  gap: 6px;
  padding: 8px 10px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
}

.pb__hr-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--nt-sp-2);
  flex-wrap: wrap;
  font-size: var(--nt-fs-micro);
}

.pb__hr-title {
  font-weight: 600;
  color: var(--nt-text-1);
}

.pb__hr-list {
  display: flex;
  flex-direction: column;
  gap: 6px;
  max-height: 220px;
  overflow-y: auto;
}

.pb__hr-row {
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: 6px 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-bg);
}

.pb__hr-row.is-danger {
  border-color: color-mix(in srgb, var(--nt-danger) 44%, var(--nt-border-0));
}

.pb__hr-row.is-warn {
  border-color: color-mix(in srgb, var(--nt-warn) 44%, var(--nt-border-0));
}

.pb__hr-top {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: var(--nt-fs-micro);
  min-width: 0;
}

.pb__hr-cum {
  flex: 1 1 auto;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.pb__hr-right {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  flex-shrink: 0;
}

.pb__hr-pct {
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-1);
}

.pb__hr-bar {
  height: 4px;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-bg-3);
  overflow: hidden;
}

.pb__hr-bar > i {
  display: block;
  height: 100%;
  border-radius: inherit;
  background: var(--nt-text-3);
}

.pb__hr-row.is-warn .pb__hr-bar > i {
  background: var(--nt-warn);
}

.pb__hr-row.is-danger .pb__hr-bar > i {
  background: var(--nt-danger);
}

@container nd-pane (max-width: 480px) {
  .pb__grid {
    grid-template-columns: minmax(0, 1fr);
  }
}
</style>
