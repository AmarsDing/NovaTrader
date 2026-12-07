<script setup lang="ts">
/**
 * ② 情报与追踪（NovaTrader Next V2）：
 * - 左栏：AI 晨报/盘中简报 + 数字三档核对审计账簿（有出处 / 重算通过 / 已略※）
 * - 右上：事件-价格共振追踪轴（NtIntelPriceTrack：真实 K 线叠加多源情报锚点）
 * - 右下：语义聚类情报账簿（中文业务标签归一，告别 raw tag 平铺）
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
  <div class="intel-grid">
    <!-- Left: AI Brief & 3-Tier Numerical Verification Audit -->
    <section class="ai-panel">
      <header class="panel-head">
        <div class="panel-head__title">
          <span class="icon-seat icon-seat--ai" aria-hidden="true">✦</span>
          <div>
            <h2>AI 市场简报 · 数字三档核对</h2>
            <p>有出处 / 重算通过 / 无出处替换「（略※）」</p>
          </div>
        </div>
        <NtButton v-if="!auth.isViewer()" size="sm" :loading="briefingBusy" @click="generateBriefing">
          生成今日简报
        </NtButton>
      </header>

      <div v-if="briefing" class="brief-content">
        <div class="verdict-box">
          <div class="verdict-box__meta mono">
            <span>{{ briefing.date || '今日' }}</span>
            <span v-if="briefing.createdAt">· {{ clock(briefing.createdAt) }}</span>
            <span v-if="briefing.degraded" class="warn">· 模型降级</span>
          </div>
          <p v-if="briefing.headline" class="verdict-box__headline">{{ briefing.headline }}</p>
          <p v-if="briefing.marketView" class="verdict-box__view">{{ briefing.marketView }}</p>
          <p v-if="briefing.reason" class="verdict-box__reason">{{ briefing.reason }}</p>
        </div>

        <div v-if="briefing.risks.length" class="sub-block">
          <h3>核心风险提示</h3>
          <ul class="risk-list">
            <li v-for="(r, idx) in briefing.risks" :key="idx">⚠ {{ r }}</li>
          </ul>
        </div>

        <div v-if="briefing.watchlist.length" class="sub-block">
          <h3>关注池线索</h3>
          <ul class="watch-list">
            <li
              v-for="w in briefing.watchlist"
              :key="w.symbol"
              role="button"
              tabindex="0"
              @click="loadTrack(w.symbol)"
              @keydown.enter.prevent="loadTrack(w.symbol)"
              @keydown.space.prevent="loadTrack(w.symbol)"
            >
              <SymbolName v-if="w.symbol" :code="w.symbol" mode="inline" />
              <span class="watch-reason">{{ w.reason || '—' }}</span>
            </li>
          </ul>
        </div>

        <div v-if="briefing.positions.length" class="sub-block">
          <h3>持仓看点</h3>
          <ul class="watch-list">
            <li
              v-for="p in briefing.positions"
              :key="p.symbol"
              role="button"
              tabindex="0"
              @click="loadTrack(p.symbol)"
              @keydown.enter.prevent="loadTrack(p.symbol)"
              @keydown.space.prevent="loadTrack(p.symbol)"
            >
              <SymbolName v-if="p.symbol" :code="p.symbol" mode="inline" />
              <span class="watch-reason">{{ p.view || '—' }}</span>
            </li>
          </ul>
        </div>

        <div v-if="briefing.news.length" class="sub-block">
          <h3>原始高优情报（{{ briefing.news.length }} 条）</h3>
          <ul class="news-list">
            <li v-for="n in briefing.news.slice(0, 12)" :key="n.id || n.title">
              <span class="mono news-imp">P{{ n.importance ?? '—' }}</span>
              <SymbolName v-if="n.symbol" :code="n.symbol" mode="inline" @click="loadTrack(n.symbol)" />
              <span class="news-text">{{ n.title }}</span>
            </li>
          </ul>
        </div>

        <div v-if="briefing.evidence.length" class="sub-block">
          <h3>数字核对留痕（{{ briefing.evidence.length }} 条）</h3>
          <div class="audit-list">
            <div v-for="(e, i) in briefing.evidence" :key="`${e.field}-${i}`" class="audit-row">
              <div class="audit-row__top">
                <span class="mono audit-field">[E{{ i + 1 }}] {{ e.field || '指标' }} · {{ e.span || '—' }}</span>
                <span class="audit-badge" :class="e.verdict === 'omitted' ? 'warn' : 'ok'">
                  {{ verdictLabel(e.verdict) }}
                </span>
              </div>
              <p class="audit-row__desc">{{ e.match || '无出处，正文已替换为「（略※）」' }}</p>
            </div>
          </div>
        </div>
      </div>
      <p v-else class="empty-note">今日暂无晨报记录（模型未配置或未到 08:30 定时触发）。</p>
    </section>

    <!-- Right: Intel-to-Price Attribution + Semantic Clustered Feed -->
    <div class="intel-right">
      <NtErrorGuide :error="error" />

      <section class="glass-panel">
        <header class="panel-head">
          <div class="panel-head__title">
            <span class="icon-seat" aria-hidden="true">◉</span>
            <div>
              <h2>事件-价格共振追踪轴</h2>
              <p>
                将多源情报锚定到价格走势上，追踪事件后市场资金反应
                <template v-if="intelSentiment != null">
                  · 综合情感 <strong class="mono">{{ intelSentiment.toFixed(2) }}</strong>
                </template>
              </p>
            </div>
          </div>

          <form class="code-form" @submit.prevent="loadTrack()">
            <NtInput v-model="codeInput" placeholder="600519.SH" mono />
            <NtButton size="sm" variant="primary" :loading="trackBusy" @click="loadTrack()">追踪</NtButton>
          </form>
        </header>

        <NtIntelPriceTrack :symbol="codeInput" :bars="bars" :intel="intel" :loading="trackBusy" />
      </section>

      <section class="glass-panel">
        <header class="panel-head">
          <div class="panel-head__title">
            <span class="icon-seat" aria-hidden="true">≡</span>
            <div>
              <h2>全市场热词与语义聚类情报</h2>
              <p>已按中文业务主题归一（消除英文 raw key 平铺）</p>
            </div>
          </div>
        </header>

        <div v-if="words.length" class="hotword-strip">
          <div
            v-for="w in words.slice(0, 12)"
            :key="w.type + w.target"
            class="hw-chip"
          >
            <SymbolName v-if="w.type === 'stock'" :code="w.target" mode="inline" @click="loadTrack(w.target)" />
            <span v-else>{{ hotWordLabel(w.target, w.type) }}</span>
            <strong class="mono">{{ w.score != null ? w.score.toFixed(0) : (w.count ?? '—') }}</strong>
          </div>
        </div>

        <div v-if="clusters.length" class="cluster-list">
          <div v-for="g in clusters" :key="g.kind" class="cluster-card">
            <div class="cluster-card__head">
              <strong>{{ g.label }}</strong>
              <span class="mono cluster-meta">
                {{ g.items.length }} 条
                <template v-if="g.avgSentiment != null">
                  · 情感 {{ g.avgSentiment > 0 ? '+' : '' }}{{ g.avgSentiment.toFixed(2) }}
                </template>
              </span>
            </div>
            <ul class="cluster-items">
              <li v-for="it in g.items.slice(0, 4)" :key="it.id || it.title">
                <span class="mono it-time">{{ clock(it.time) }}</span>
                <span class="it-title">{{ it.title }}</span>
                <span class="it-src">{{ it.source || '—' }}</span>
              </li>
            </ul>
          </div>
        </div>
        <p v-else class="empty-note">当前证券暂无聚类情报记录。</p>
      </section>
    </div>
  </div>
</template>

<style scoped>
.intel-grid {
  display: grid;
  grid-template-columns: minmax(300px, 0.95fr) minmax(0, 1.45fr);
  gap: 16px;
  align-items: start;
}

.intel-right {
  display: flex;
  flex-direction: column;
  gap: 12px;
  min-width: 0;
}

.ai-panel {
  display: flex;
  flex-direction: column;
  gap: 12px;
  padding: 12px 16px;
  background:
    radial-gradient(circle at 0% 0%, var(--nt-ai-soft), transparent 32%),
    var(--nt-glass-sheen),
    var(--nt-data-bg);
  border: 1px solid var(--nt-ai-border);
  border-radius: var(--nt-radius-l);
  box-shadow: var(--nt-edge-light);
}

.glass-panel {
  display: flex;
  flex-direction: column;
  gap: 12px;
  padding: 12px 16px;
  background: var(--nt-glass-sheen), var(--nt-data-bg);
  border: 1px solid var(--nt-glass-border);
  border-radius: var(--nt-radius-l);
  box-shadow: var(--nt-edge-light);
}

.panel-head {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 8px 12px;
}

.panel-head__title {
  display: flex;
  align-items: flex-start;
  gap: 12px;
}

.panel-head__title h2 {
  margin: 0;
  font-size: var(--nt-fs-title);
  font-weight: 700;
  color: var(--nt-text-1);
}

.panel-head__title p {
  margin: 2px 0 0;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.icon-seat {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 32px;
  height: 32px;
  flex-shrink: 0;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-accent-border);
  background: var(--nt-accent-soft);
  color: var(--nt-accent);
  font-size: var(--nt-fs-num-lg);
  line-height: 1;
}

.icon-seat--ai {
  border-color: var(--nt-ai-border);
  background: var(--nt-ai-soft);
  color: var(--nt-ai);
}

.code-form {
  display: flex;
  align-items: center;
  gap: 8px;
}

.brief-content {
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.verdict-box {
  padding: 12px;
  border-radius: var(--nt-radius-m);
  background: var(--nt-data-inset);
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.verdict-box__meta {
  display: flex;
  gap: 8px;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.verdict-box__headline {
  margin: 0;
  font-size: var(--nt-fs-panel);
  font-weight: 600;
  color: var(--nt-text-1);
}

.verdict-box__view {
  margin: 0;
  max-width: 72ch;
  font-size: var(--nt-fs-body);
  color: var(--nt-text-2);
  line-height: 1.6;
  text-wrap: pretty;
}

.verdict-box__reason {
  margin: 0;
  font-size: var(--nt-fs-caption);
  color: var(--nt-warn);
}

.risk-list,
.news-list {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.risk-list li {
  padding: 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-warn);
  background: var(--nt-data-bg);
  color: var(--nt-warn);
  font-size: var(--nt-fs-caption);
}

.news-list {
  max-height: 300px;
  overflow-y: auto;
}

.news-list li {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: 8px;
  padding: 8px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-data-inset);
  font-size: var(--nt-fs-caption);
}

.news-imp {
  padding: 0 4px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-warn);
  color: var(--nt-warn);
  font-size: var(--nt-fs-micro);
}

.news-text {
  color: var(--nt-text-1);
  line-height: 1.45;
}

.sub-block h3 {
  margin: 0 0 8px;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.watch-list {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.watch-list li {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: 8px;
  padding: 8px 12px;
  border-radius: var(--nt-radius-s);
  border: 1px solid transparent;
  background: var(--nt-data-inset);
  cursor: pointer;
  transition: border-color var(--nt-transition);
}

.watch-list li:hover {
  border-color: var(--nt-accent);
}

.watch-list li:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.watch-reason {
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
}

.audit-list {
  display: flex;
  flex-direction: column;
  gap: 8px;
  max-height: 360px;
  overflow-y: auto;
}

.audit-row {
  padding: 8px 12px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-data-inset);
}

.audit-row__top {
  display: flex;
  justify-content: space-between;
  gap: 8px;
  font-size: var(--nt-fs-caption);
}

.audit-field {
  color: var(--nt-text-1);
  font-weight: 600;
}

.audit-badge {
  padding: 2px 8px;
  border-radius: var(--nt-radius-pill);
  border: 1px solid currentColor;
  font-size: var(--nt-fs-micro);
}

.audit-badge.ok {
  color: var(--nt-success);
}

.audit-badge.warn,
.warn {
  color: var(--nt-warn);
}

.audit-row__desc {
  margin: 4px 0 0;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.hotword-strip {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}

.hw-chip {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  padding: 4px 12px;
  border-radius: var(--nt-radius-pill);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-bg);
  color: var(--nt-text-1);
  font: inherit;
  font-size: var(--nt-fs-caption);
  cursor: pointer;
}

.hw-chip:hover {
  border-color: var(--nt-accent);
}

.hw-chip strong {
  color: var(--nt-accent);
}

.cluster-list {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.cluster-card {
  padding: 12px;
  border-radius: var(--nt-radius-m);
  background: var(--nt-data-inset);
}

.cluster-card__head {
  display: flex;
  justify-content: space-between;
  align-items: baseline;
  margin-bottom: 8px;
  font-size: var(--nt-fs-body);
  color: var(--nt-text-1);
}

.cluster-meta {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.cluster-items {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.cluster-items li {
  display: grid;
  grid-template-columns: auto minmax(0, 1fr) auto;
  align-items: baseline;
  gap: 8px;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
}

.it-time,
.it-src {
  color: var(--nt-text-3);
}

.it-title {
  color: var(--nt-text-1);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.empty-note {
  margin: 0;
  padding: 16px;
  text-align: center;
  border-radius: var(--nt-radius-m);
  background: var(--nt-data-inset);
  color: var(--nt-text-3);
  font-size: var(--nt-fs-caption);
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

@media (max-width: 1080px) {
  .intel-grid {
    grid-template-columns: 1fr;
  }
}
</style>
