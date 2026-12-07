<script setup lang="ts">
/**
 * ② 情报与追踪（曜石 B4，2026-12-07 重排为一张舱面）：
 * - 主区：事件与价格（NtIntelPriceTrack：真实 K 线叠加多源情报锚点）+ 情报聚类（按中文业务主题归并）
 * - 右栏：智脑晨报（结论、风险、关注池、持仓看点、高优情报、数字三档核对留痕）+ 全市场热词
 */
import { computed, onMounted, ref, watch } from 'vue'
import { getBriefing, runBriefing, type Briefing } from '@/api/brain'
import { hotWords, timeline, type HotWord, type IntelItem } from '@/api/intel'
import { getBars, type Bar } from '@/api/market'
import SymbolName from '@/display/SymbolName.vue'
import NtButton from '@/ui/NtButton.vue'
import NtErrorGuide from '@/ui/NtErrorGuide.vue'
import NtInput from '@/ui/NtInput.vue'
import NtIntelPriceTrack from '@/viz/NtIntelPriceTrack.vue'
import { useAuthStore } from '@/stores/auth'
import { useSymbolStore } from '@/stores/symbol'
import { clock, hotWordLabel, intelKindLabel, messageOf } from '@/utils/format'
import { normalizeCode } from '@/utils/symbol'

const auth = useAuthStore()
const symbolStore = useSymbolStore()

const codeInput = ref(symbolStore.code || '600519.SH')
const briefing = ref<Briefing | null>(null)
const briefingBusy = ref(false)
const trackBusy = ref(false)
const error = ref('')
const bars = ref<Bar[]>([])
const intel = ref<IntelItem[]>([])
const intelSentiment = ref<number | null>(null)
const words = ref<HotWord[]>([])

interface IntelClusterGroup {
  kind: string
  label: string
  items: IntelItem[]
  avgSentiment: number | null
}

const clusters = computed<IntelClusterGroup[]>(() => {
  const map = new Map<string, IntelItem[]>()
  for (const item of intel.value) {
    const key = (item.kind || 'general').toLowerCase()
    const bucket = map.get(key)
    if (bucket) bucket.push(item)
    else map.set(key, [item])
  }
  return [...map.entries()]
    .map(([kind, list]) => {
      const sents = list.map((x) => x.sentiment).filter((n): n is number => n != null)
      const avg = sents.length ? sents.reduce((a, b) => a + b, 0) / sents.length : null
      return { kind, label: intelKindLabel(kind), items: list, avgSentiment: avg }
    })
    .sort((a, b) => b.items.length - a.items.length)
})

/** 热词：最多 10 个，条长按本组最大值归一 */
const topWords = computed(() => words.value.slice(0, 10))
function wordValue(w: HotWord): number | null {
  return w.score != null ? w.score : (w.count ?? null)
}
const wordMax = computed(() => Math.max(1, ...topWords.value.map((w) => wordValue(w) ?? 0)))

function verdictLabel(v: string): string {
  if (v === 'sourced') return '有出处'
  if (v === 'recomputed') return '重算通过'
  if (v === 'omitted') return '已略※'
  return v || '—'
}

async function loadBriefing() {
  try {
    briefing.value = await getBriefing('')
  } catch {
    briefing.value = null
  }
}

async function generateBriefing() {
  if (auth.isViewer()) return
  briefingBusy.value = true
  error.value = ''
  try {
    briefing.value = await runBriefing({})
  } catch (err) {
    error.value = messageOf(err)
  } finally {
    briefingBusy.value = false
  }
}

let trackSeq = 0

async function loadTrack(rawCode?: string) {
  const code = normalizeCode(rawCode ?? codeInput.value) || codeInput.value.trim()
  if (!code) return
  const seq = ++trackSeq
  codeInput.value = code
  symbolStore.setSymbol(code, 'intel-hub')
  trackBusy.value = true
  error.value = ''
  const [barRes, tlRes] = await Promise.allSettled([getBars(code, '1d', { limit: 40 }), timeline(code)])
  if (seq !== trackSeq) return
  bars.value = barRes.status === 'fulfilled' ? barRes.value : []
  if (tlRes.status === 'fulfilled') {
    intel.value = tlRes.value.items
    intelSentiment.value = tlRes.value.sentiment
  } else {
    intel.value = []
    intelSentiment.value = null
  }
  if (barRes.status === 'rejected' && tlRes.status === 'rejected') {
    error.value = messageOf(tlRes.reason)
  }
  trackBusy.value = false
}

async function loadHotWords() {
  try {
    words.value = await hotWords()
  } catch {
    words.value = []
  }
}

watch(
  () => symbolStore.code,
  (next) => {
    if (next && next !== codeInput.value) {
      codeInput.value = next
      void loadTrack(next)
    }
  },
)

onMounted(() => {
  void loadBriefing()
  void loadHotWords()
  void loadTrack(codeInput.value)
})
</script>

<template>
  <div class="nd-deck nd-deck--split">
    <div v-if="error" class="nd-error"><NtErrorGuide :error="error" /></div>

    <!-- 主区：事件与价格 + 情报聚类 -->
    <div class="nd-pane">
      <section class="nd-sec" aria-label="事件与价格">
        <header class="nd-sec__head">
          <h2 class="nd-sec__title">事件与价格</h2>
          <span class="nd-sec__hint">
            把情报钉在价格走势上，看事件之后资金怎么走
            <template v-if="intelSentiment != null"> · 综合情感 <span class="nd-mono">{{ intelSentiment.toFixed(2) }}</span></template>
          </span>
          <form class="nd-sec__meta code-form" @submit.prevent="loadTrack()">
            <NtInput v-model="codeInput" placeholder="600519.SH" mono aria-label="证券代码" />
            <NtButton size="sm" variant="primary" :loading="trackBusy" @click="loadTrack()">追踪</NtButton>
          </form>
        </header>
        <div class="track">
          <NtIntelPriceTrack :symbol="codeInput" :bars="bars" :intel="intel" :loading="trackBusy" />
        </div>
      </section>

      <section class="nd-sec" aria-label="情报聚类">
        <header class="nd-sec__head">
          <h2 class="nd-sec__title">情报聚类</h2>
          <span class="nd-sec__hint">按中文业务主题归并 · <span class="nd-mono">{{ codeInput }}</span> 共 <span class="nd-mono">{{ intel.length }}</span> 条</span>
        </header>
        <template v-if="clusters.length">
          <div v-for="g in clusters" :key="g.kind" class="cluster">
            <div class="cluster__head">
              <strong>{{ g.label }}</strong>
              <span class="nd-mono cluster__meta">
                {{ g.items.length }} 条
                <template v-if="g.avgSentiment != null">
                  · 情感 <span :class="g.avgSentiment > 0 ? 'up' : g.avgSentiment < 0 ? 'down' : ''">{{ g.avgSentiment > 0 ? '+' : '' }}{{ g.avgSentiment.toFixed(2) }}</span>
                </template>
              </span>
            </div>
            <ul class="nd-list">
              <li v-for="it in g.items.slice(0, 4)" :key="it.id || it.title" class="nd-list__row">
                <span class="nd-mono it-time">{{ clock(it.time) }}</span>
                <span class="it-title">{{ it.title }}</span>
                <span class="it-src">{{ it.source || '—' }}</span>
              </li>
            </ul>
          </div>
        </template>
        <p v-else class="nd-blank">当前证券暂无聚类情报记录。</p>
      </section>
    </div>

    <!-- 右栏：智脑晨报 + 热词 -->
    <aside class="nd-pane" aria-label="智脑晨报">
      <section class="nd-sec">
        <header class="nd-sec__head">
          <h2 class="nd-sec__title nd-sec__title--ai"><span aria-hidden="true">✦</span>智脑晨报</h2>
          <span v-if="briefing" class="nd-sec__hint nd-mono">{{ briefing.date || '今日' }}<template v-if="briefing.createdAt"> · {{ clock(briefing.createdAt) }}</template></span>
          <div class="nd-sec__meta">
            <span v-if="briefing?.degraded" class="nd-tag nd-tag--warn">模型降级</span>
            <NtButton v-if="!auth.isViewer()" size="sm" :loading="briefingBusy" @click="generateBriefing">生成今日简报</NtButton>
          </div>
        </header>
        <div v-if="briefing && (briefing.headline || briefing.marketView || briefing.reason)" class="nd-sec__body brief">
          <p v-if="briefing.headline" class="brief__headline">{{ briefing.headline }}</p>
          <p v-if="briefing.marketView" class="brief__view">{{ briefing.marketView }}</p>
          <p v-if="briefing.reason" class="brief__reason">{{ briefing.reason }}</p>
        </div>
        <p v-else class="nd-blank">今日暂无晨报（模型未配置，或还没到 08:30 定时生成）。</p>
      </section>

      <section v-if="briefing?.risks.length" class="nd-sec" aria-label="风险提示">
        <header class="nd-sec__head"><h2 class="nd-sec__title">风险提示</h2></header>
        <ol class="numbered">
          <li v-for="(r, idx) in briefing.risks" :key="idx"><span class="nd-mono">{{ String(idx + 1).padStart(2, '0') }}</span><span>{{ r }}</span></li>
        </ol>
      </section>

      <section v-if="briefing?.watchlist.length" class="nd-sec" aria-label="关注池线索">
        <header class="nd-sec__head">
          <h2 class="nd-sec__title">关注池线索</h2>
          <span class="nd-sec__hint">点一行在左侧追踪</span>
        </header>
        <ul class="nd-list">
          <li
            v-for="w in briefing.watchlist"
            :key="w.symbol"
            class="nd-list__row lead"
            role="button"
            tabindex="0"
            @click="loadTrack(w.symbol)"
            @keydown.enter.prevent="loadTrack(w.symbol)"
            @keydown.space.prevent="loadTrack(w.symbol)"
          >
            <SymbolName v-if="w.symbol" :code="w.symbol" mode="inline" :clickable="false" />
            <span class="lead__text">{{ w.reason || '—' }}</span>
          </li>
        </ul>
      </section>

      <section v-if="briefing?.positions.length" class="nd-sec" aria-label="持仓看点">
        <header class="nd-sec__head"><h2 class="nd-sec__title">持仓看点</h2></header>
        <ul class="nd-list">
          <li
            v-for="p in briefing.positions"
            :key="p.symbol"
            class="nd-list__row lead"
            role="button"
            tabindex="0"
            @click="loadTrack(p.symbol)"
            @keydown.enter.prevent="loadTrack(p.symbol)"
            @keydown.space.prevent="loadTrack(p.symbol)"
          >
            <SymbolName v-if="p.symbol" :code="p.symbol" mode="inline" :clickable="false" />
            <span class="lead__text">{{ p.view || '—' }}</span>
          </li>
        </ul>
      </section>

      <section v-if="briefing?.news.length" class="nd-sec" aria-label="高优情报">
        <header class="nd-sec__head">
          <h2 class="nd-sec__title">高优情报</h2>
          <span class="nd-sec__hint nd-mono">{{ briefing.news.length }} 条</span>
        </header>
        <ul class="nd-list">
          <li v-for="n in briefing.news.slice(0, 12)" :key="n.id || n.title" class="nd-list__row">
            <span class="nd-tag">P{{ n.importance ?? '—' }}</span>
            <SymbolName v-if="n.symbol" :code="n.symbol" mode="inline" @click="loadTrack(n.symbol)" />
            <span class="it-title">{{ n.title }}</span>
          </li>
        </ul>
      </section>

      <section v-if="briefing?.evidence.length" class="nd-sec" aria-label="数字核对留痕">
        <header class="nd-sec__head">
          <h2 class="nd-sec__title">数字核对</h2>
          <span class="nd-sec__hint">有出处 / 重算通过 / 无出处替换「略※」</span>
        </header>
        <ul class="nd-list">
          <li v-for="(e, i) in briefing.evidence" :key="`${e.field}-${i}`" class="nd-list__row audit">
            <span class="nd-tag" :class="e.verdict === 'omitted' ? '' : e.verdict === 'recomputed' ? 'nd-tag--accent' : 'nd-tag--ok'">{{ verdictLabel(e.verdict) }}</span>
            <span class="audit__body">
              <span class="nd-mono audit__field">E{{ i + 1 }} · {{ e.field || '指标' }} · {{ e.span || '—' }}</span>
              <span class="audit__desc">{{ e.match || '无出处，正文已替换为「（略※）」' }}</span>
            </span>
          </li>
        </ul>
      </section>

      <section class="nd-sec" aria-label="全市场热词">
        <header class="nd-sec__head">
          <h2 class="nd-sec__title">热词</h2>
          <span class="nd-sec__hint">按中文主题归并</span>
        </header>
        <ul v-if="topWords.length" class="words">
          <li v-for="(w, i) in topWords" :key="w.type + w.target" class="words__row">
            <span class="nd-mono words__rank">{{ i + 1 }}</span>
            <span class="words__name">
              <SymbolName v-if="w.type === 'stock'" :code="w.target" mode="inline" @click="loadTrack(w.target)" />
              <template v-else>{{ hotWordLabel(w.target, w.type) }}</template>
            </span>
            <span class="nd-bar words__bar" :class="{ hot: i < 2 }"><i :style="{ width: `${Math.round(((wordValue(w) ?? 0) / wordMax) * 100)}%` }" /></span>
            <span class="nd-mono words__val">{{ wordValue(w) != null ? Math.round(wordValue(w) as number) : '—' }}</span>
          </li>
        </ul>
        <p v-else class="nd-blank">热词还没返回。</p>
      </section>
    </aside>
  </div>
</template>

<style scoped>
.up {
  color: var(--nt-up);
}

.down {
  color: var(--nt-down);
}

.code-form {
  gap: 8px;
}

.code-form :deep(.nt-input),
.code-form :deep(input) {
  width: 152px;
}

.track {
  padding: 0 var(--nt-gutter, 20px) 16px;
}

.cluster + .cluster {
  border-top: 1px solid var(--nt-border-0);
}

.cluster__head {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 12px;
  padding: 12px var(--nt-gutter, 20px) 8px;
}

.cluster__head strong {
  font-size: var(--nt-fs-body);
  font-weight: 600;
  color: var(--nt-text-1);
}

.cluster__meta {
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.cluster .nd-list__row {
  padding-top: 8px;
  padding-bottom: 8px;
}

.it-time {
  flex: none;
  width: 48px;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.it-title {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.it-src {
  flex: none;
  max-width: 160px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.brief__headline {
  margin: 0;
  max-width: 72ch;
  font-size: var(--nt-fs-num-lg);
  line-height: 28px;
  font-weight: 600;
  color: var(--nt-text-1);
  text-wrap: balance;
}

.brief__view,
.brief__reason {
  margin: 8px 0 0;
  max-width: 72ch;
  font-size: var(--nt-fs-body);
  line-height: 20px;
  color: var(--nt-text-2);
  text-wrap: pretty;
}

.numbered {
  margin: 0;
  padding: 0 var(--nt-gutter, 20px) 16px;
  list-style: none;
  display: grid;
  gap: 8px;
}

.numbered li {
  display: grid;
  grid-template-columns: 24px minmax(0, 1fr);
  gap: 8px;
  font-size: var(--nt-fs-body);
  line-height: 20px;
  color: var(--nt-text-1);
  text-wrap: pretty;
}

.numbered .nd-mono {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.lead {
  flex-direction: column;
  gap: 4px;
}

.lead__text {
  font-size: var(--nt-fs-caption);
  line-height: 20px;
  color: var(--nt-text-2);
  text-wrap: pretty;
}

.audit__body {
  display: grid;
  gap: 4px;
  min-width: 0;
}

.audit__field {
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
}

.audit__desc {
  font-size: var(--nt-fs-caption);
  line-height: 20px;
  color: var(--nt-text-3);
  text-wrap: pretty;
}

.words {
  margin: 0;
  padding: 0 var(--nt-gutter, 20px) 16px;
  list-style: none;
}

.words__row {
  display: grid;
  grid-template-columns: 16px minmax(0, 1fr) 96px 40px;
  align-items: center;
  gap: 12px;
  height: 32px;
  border-top: 1px solid var(--nt-border-0);
  font-size: var(--nt-fs-caption);
}

.words__rank {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.words__name {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--nt-text-1);
}

.words__bar > i {
  background: var(--nt-text-3);
}

.words__bar.hot > i {
  background: var(--nt-ai);
}

.words__val {
  text-align: right;
  color: var(--nt-text-2);
}
</style>
