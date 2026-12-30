<script setup lang="ts">
/**
 * 数据管线 ·「大模型 & Kronos 算力用量」区块（V3 真实饱和度与尾延迟直方图升级）：
 * - 移除失真的 tokens / totalDayTokens 100% 份额条，改为真实容量/饱和度遥测：
 *   优先 KV 缓存占比（kvCacheUsage），其次失败率错误预算（failures/calls），再次在飞/排队队列压力（inFlight/queued）；
 * - 完整接入 getOpsGpu() 硬件与吞吐遥测（显存、算力%、温度 tempC、功耗 powerW、brainTokensPerHour、在飞/排队）；
 * - 渲染基于 CSS var(--nt-*) 令牌的紧凑 8 桶延迟尾分布直方图（brainLatencyHistogram），>1s 尾刺高亮预警；
 * - 固定各核指标标签（7B/122B 恒为「今日 Token」，Kronos 恒为「时序调用」），明确区分 Kronos「离线」与「未配置」；
 * - 接入父级 hubOffline 统一离线态，全面消除虚线框与重复重试按钮，严守「没取到 ≠ 0」。
 */
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import {
  brainLatencyHistogram,
  brainStats,
  brainUsage,
  type BrainLatencyHistogram,
  type BrainTierUsage,
  type BrainUsage,
  type TierStats,
} from '@/api/brain'
import { getOpsGpu, type OpsGpu } from '@/api/ops'
import NtBadge, { type BadgeTone } from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtErrorGuide from '@/ui/NtErrorGuide.vue'
import NtHint from '@/ui/NtHint.vue'
import { ratioPct } from '@/utils/format'
import { useBackendReachability, withOfflineSettlement } from '@/utils/offline-guard'

type LoadState = 'loading' | 'ready' | 'offline' | 'error'
type BarTone = 'ai' | 'warn' | 'danger'

const props = withDefaults(
  defineProps<{
    /** 由 PipelineHubView 统一透传的后端离线态：消除卡片级重复重试按钮并收敛为单行实线占位。 */
    hubOffline?: boolean
    offlineReason?: string
  }>(),
  { hubOffline: false, offlineReason: '' },
)

const emit = defineEmits<{ (e: 'open-panel', id: string): void }>()

const reach = useBackendReachability()
const windowMode = ref<'today' | '1h' | '24h'>('today')
const usage = ref<BrainUsage | null>(null)
const usageLoaded = ref(false)
const usageFailReason = ref('')
const latency = ref<BrainLatencyHistogram | null>(null)
const stats = ref<TierStats[]>([])
const gpu = ref<OpsGpu | null>(null)
const state = ref<LoadState>('loading')
const localOfflineReason = ref('')
const errorReason = ref('')
const refreshing = ref(false)
let activeCtrl: AbortController | null = null

const effectiveOffline = computed(() => state.value === 'offline' || (props.hubOffline && state.value !== 'ready'))

async function load(force = false) {
  activeCtrl?.abort()
  const ctrl = new AbortController()
  activeCtrl = ctrl
  const isFirst = state.value !== 'ready'
  if (isFirst) state.value = 'loading'
  refreshing.value = true
  localOfflineReason.value = ''
  errorReason.value = ''
  usageFailReason.value = ''

  const opts = {
    timeoutMs: 3200,
    fastFailIfOffline: !force,
    signal: ctrl.signal,
  }

  const [uRes, lRes, sRes, gRes] = await Promise.all([
    withOfflineSettlement(() => brainUsage(windowMode.value), opts),
    withOfflineSettlement(() => brainLatencyHistogram(60), opts),
    withOfflineSettlement(() => brainStats(), opts),
    withOfflineSettlement(() => getOpsGpu(), opts),
  ])

  if (ctrl.signal.aborted) return
  refreshing.value = false

  usage.value = uRes.ok ? uRes.data : null
  usageLoaded.value = uRes.ok
  if (!uRes.ok) {
    usageFailReason.value = uRes.reason
  }
  latency.value = lRes.ok ? lRes.data : null
  stats.value = sRes.ok ? sRes.data : []
  gpu.value = gRes.ok ? gRes.data : null

  if (uRes.ok || sRes.ok || lRes.ok || gRes.ok) {
    state.value = 'ready'
  } else if (uRes.offline || sRes.offline) {
    localOfflineReason.value = uRes.reason || sRes.reason
    state.value = 'offline'
  } else {
    errorReason.value = uRes.reason || sRes.reason || '算力用量未返回'
    state.value = 'error'
  }
}

function switchWindow(next: 'today' | '1h' | '24h') {
  if (windowMode.value === next) return
  usageLoaded.value = false
  usage.value = null
  windowMode.value = next
  void load(false)
}

onMounted(() => {
  void load(false)
})

onBeforeUnmount(() => {
  activeCtrl?.abort()
  activeCtrl = null
})

defineExpose({ reload: load })

function fmtTokens(n: number | null | undefined): string {
  if (n == null || !Number.isFinite(n)) return '—'
  if (n >= 1_000_000) return `${(n / 1_000_000).toFixed(2)}M`
  if (n >= 10_000) return `${(n / 1000).toFixed(1)}k`
  return String(Math.round(n))
}

function fmtMs(ms: number | null | undefined): string {
  if (ms == null || !Number.isFinite(ms)) return '—'
  return `${Math.round(ms)}ms`
}

/** vLLM kvCacheUsage 固定为 0..1 比例（后端未采集时返回 null），禁止量级猜测。 */
function normalizePct(val: number | null | undefined): number | null {
  if (val == null || !Number.isFinite(val) || val < 0) return null
  return Math.min(100, Math.max(0, Math.round(val * 100)))
}

interface ComputeCard {
  key: '7b' | '122b' | 'kronos'
  title: string
  subtitle: string
  statusText: string
  statusTone: BadgeTone
  latencyText: string
  quotaLabel: string
  quotaText: string
  satLabel: string
  satText: string
  satPct: number | null
  satTone: BarTone
  queueText: string
}

function matchTier(entry: { tier: string; model: string }, key: '7b' | '122b' | 'kronos'): boolean {
  const hay = `${entry.tier} ${entry.model}`.toLowerCase()
  if (key === 'kronos') return /kronos|ts-?core|forecast|time/.test(hay)
  if (key === '7b') return /\b(7b|8b|9b|14b)\b|fast|quick|small|flash|mini/.test(hay)
  return /\b(32b|70b|72b|122b|235b)\b|large|deep|standard|std|heavy|pro|reason/.test(hay)
}

function pickCard(key: '7b' | '122b' | 'kronos', title: string, subtitle: string): ComputeCard {
  const winLabel = windowMode.value === 'today' ? '今日' : windowMode.value
  const quotaLabel = key === 'kronos' ? '时序调用' : `${winLabel} Token`
  const verified = state.value === 'ready' && !effectiveOffline.value
  if (!verified) {
    return {
      key,
      title,
      subtitle,
      statusText: effectiveOffline.value ? '离线' : '未核验',
      statusTone: 'neutral',
      latencyText: '— / —',
      quotaLabel,
      quotaText: '—',
      satLabel: '饱和度',
      satText: '—',
      satPct: null,
      satTone: 'ai',
      queueText: '—',
    }
  }

  const matchedStats = stats.value.filter((t) => matchTier(t, key))
  const matchedUsage: BrainTierUsage[] = usageLoaded.value
    ? (usage.value?.tiers ?? []).filter((t) => matchTier(t, key))
    : []

  const circuitOpen = matchedStats.some((s) => s.circuitOpen)
  const configured = matchedStats.some((s) => s.configured)
  const calls = matchedUsage.length
    ? matchedUsage.reduce((acc, x) => acc + x.calls, 0)
    : matchedStats.some((s) => s.calls != null)
      ? matchedStats.reduce((acc, x) => acc + (x.calls ?? 0), 0)
      : null
  const failures = matchedUsage.length
    ? matchedUsage.reduce((acc, x) => acc + x.failures, 0)
    : matchedStats.some((s) => s.failures != null)
      ? matchedStats.reduce((acc, x) => acc + (x.failures ?? 0), 0)
      : null
  const tokens = matchedUsage.length ? matchedUsage.reduce((acc, x) => acc + x.totalTokens, 0) : null
  const p50 = matchedStats.find((s) => s.p50Ms != null)?.p50Ms ?? null
  const p95 = matchedStats.find((s) => s.p95Ms != null)?.p95Ms ?? null

  const kvRaw = matchedStats.find((s) => s.kvCacheUsage != null)?.kvCacheUsage ?? null
  const kvPct = normalizePct(kvRaw)

  const hasInFlight = matchedStats.some((s) => s.inFlight != null || s.running != null)
  const inFlight = hasInFlight
    ? matchedStats.reduce((acc, s) => acc + (s.inFlight ?? s.running ?? 0), 0)
    : null
  const hasQueued = matchedStats.some((s) => s.queued != null || s.waiting != null)
  const queued = hasQueued
    ? matchedStats.reduce((acc, s) => acc + (s.queued ?? s.waiting ?? 0), 0)
    : null

  // stats 只证明是否已配置与熔断状态，没有最近探测成功时间。
  let statusText = '未核验'
  let statusTone: BadgeTone = 'neutral'
  if (circuitOpen) {
    statusText = '熔断'
    statusTone = 'danger'
  } else if (configured) {
    statusText = '已配置'
  } else if (matchedStats.length > 0) {
    statusText = '未配置'
    statusTone = 'neutral'
  }

  // 真实容量/饱和度条：禁止用 tokens/totalDayTokens 冒充负载率。
  // 优先级：KV 缓存 > 活跃并发队列压力 > 错误预算（失败率） > 空闲队列 0/0。
  let satLabel = '饱和度'
  let satText = '—'
  let satPct: number | null = null
  let satTone: BarTone = 'ai'

  const activeQueue = (inFlight ?? 0) + (queued ?? 0)
  const hasQueueTelemetry = inFlight != null || queued != null
  const hasErrorBudget = calls != null && calls > 0 && failures != null

  if (kvPct != null) {
    satLabel = 'KV 缓存'
    satPct = kvPct
    satText = `${kvPct}%`
    satTone = kvPct >= 85 ? 'danger' : kvPct >= 65 ? 'warn' : 'ai'
  } else if (hasQueueTelemetry && activeQueue > 0) {
    satLabel = '在飞/排队'
    satText = `${inFlight ?? '—'}/${queued ?? '—'}`
    if (queued != null && queued > 0) {
      // 有排队说明进入饱和区：按排队占比映射到 50%-100%
      const queueRatio = queued / Math.max(1, activeQueue)
      satPct = Math.min(100, Math.round(50 + queueRatio * 50))
      satTone = queued >= 4 ? 'danger' : 'warn'
    } else {
      // 仅在飞无排队，按轻载步进渲染（单次在飞约 12%，上限 60% 避免误报满载）
      satPct = Math.min(60, activeQueue * 12)
      satTone = 'ai'
    }
  } else if (hasErrorBudget && failures! > 0) {
    const errRate = (failures! / calls!) * 100
    satLabel = matchedUsage.length ? '失败率' : '累计失败率'
    satPct = Math.min(100, Math.round(errRate))
    satText = `${failures}/${calls} (${errRate.toFixed(1)}%)`
    satTone = errRate >= 10 ? 'danger' : errRate >= 2 ? 'warn' : 'ai'
  } else if (hasQueueTelemetry) {
    satLabel = '在飞/排队'
    satText = `${inFlight ?? '—'}/${queued ?? '—'}`
    satPct = 0
    satTone = 'ai'
  } else if (hasErrorBudget) {
    satLabel = matchedUsage.length ? '失败率' : '累计失败率'
    satPct = 0
    satText = `0/${calls} (0.0%)`
    satTone = 'ai'
  }

  const queueText =
    inFlight != null || queued != null
      ? `飞 ${inFlight ?? '—'} · 排 ${queued ?? '—'}`
      : calls != null && failures != null
        ? `败 ${failures}/${calls}`
        : '—'

  return {
    key,
    title,
    subtitle,
    statusText,
    statusTone,
    latencyText: p50 != null || p95 != null ? `${fmtMs(p50)} / ${fmtMs(p95)}` : '— / —',
    quotaLabel,
    quotaText:
      key === 'kronos'
        ? calls != null
          ? `${calls} 次`
          : '—'
        : tokens != null
          ? fmtTokens(tokens)
          : '—',
    satLabel,
    satText,
    satPct,
    satTone,
    queueText,
  }
}

const computeCards = computed<ComputeCard[]>(() => [
  pickCard('7b', '7B 快语义', '事件抽取 <200ms'),
  pickCard('122b', '122B 深研判', '红蓝对抗 · 验尸'),
  pickCard('kronos', 'Kronos 时序核', 'P10–P90 概率锥'),
])

const gpuTelemetry = computed(() => {
  if (!gpu.value || effectiveOffline.value) return null
  const g0 = gpu.value.gpuAvailable && gpu.value.gpus.length ? gpu.value.gpus[0] : null
  const hasBrainThroughput =
    gpu.value.brainTokensPerHour != null ||
    gpu.value.brainInFlight != null ||
    gpu.value.brainQueued != null ||
    gpu.value.brainCallsToday != null
  if (!g0 && !hasBrainThroughput) return null

  const mem =
    g0 && g0.memTotalMiB > 0
      ? `${(g0.memUsedMiB / 1024).toFixed(1)}/${(g0.memTotalMiB / 1024).toFixed(0)} GiB`
      : '—'
  const util = g0 && g0.utilPct >= 0 ? `${Math.round(g0.utilPct)}%` : '—'
  const tempVal = g0 && g0.tempC >= 0 ? Math.round(g0.tempC) : null
  const temp = tempVal != null ? `${tempVal}°C` : '—'
  const tempTone = tempVal != null ? (tempVal >= 85 ? 'danger' : tempVal >= 75 ? 'warn' : '') : ''
  const power = g0 && g0.powerW >= 0 ? `${Math.round(g0.powerW)}W` : '—'
  const tph = gpu.value.brainTokensPerHour != null ? `${fmtTokens(gpu.value.brainTokensPerHour)}/h` : '—'

  return {
    name: g0?.name || 'DGX Compute',
    mem,
    util,
    temp,
    tempTone,
    power,
    tph,
    callsToday: gpu.value.brainCallsToday,
    inFlight: gpu.value.brainInFlight,
    queued: gpu.value.brainQueued,
  }
})

interface HistBar {
  key: string
  label: string
  count: number
  heightPct: number
  tone: BarTone
  title: string
}

const latencyBuckets = computed<HistBar[]>(() => {
  if (state.value !== 'ready' || effectiveOffline.value || !latency.value || !latency.value.buckets.length) {
    return []
  }
  const total = latency.value.total
  const buckets = latency.value.buckets
  const maxCount = Math.max(1, ...buckets.map((b) => b.count))
  return buckets.map((b, idx) => {
    const isOverflow = b.leMs <= 0 && idx === buckets.length - 1
    const prevBoundMs = idx > 0 && buckets[idx - 1].leMs > 0 ? buckets[idx - 1].leMs : 5000
    const overflowLabel =
      prevBoundMs >= 1000
        ? `>${(prevBoundMs / 1000).toFixed(prevBoundMs % 1000 === 0 ? 0 : 1)}s`
        : `>${prevBoundMs}ms`
    const label = isOverflow
      ? overflowLabel
      : b.leMs >= 1000
        ? `${(b.leMs / 1000).toFixed(b.leMs % 1000 === 0 ? 0 : 1)}s`
        : `${b.leMs}ms`
    const tone: BarTone = isOverflow || b.leMs > 3000 ? 'danger' : b.leMs > 1000 ? 'warn' : 'ai'
    const share = total > 0 ? ((b.count / total) * 100).toFixed(1) : '0.0'
    const heightPct = b.count > 0 ? Math.max(12, Math.round((b.count / maxCount) * 100)) : 0
    return {
      key: `${idx}-${b.leMs}`,
      label,
      count: b.count,
      heightPct,
      tone,
      title: `${isOverflow ? overflowLabel : `≤${label}`}：${b.count} 次（${share}%）`,
    }
  })
})

const latencySummary = computed(() => {
  if (state.value !== 'ready' || effectiveOffline.value || !latency.value || latency.value.total <= 0) {
    return 'P50 — · P95 —'
  }
  return `P50 ${fmtMs(latency.value.p50Ms)} · P95 ${fmtMs(latency.value.p95Ms)}`
})

function statsForTier(tier: string, model: string): TierStats | undefined {
  return stats.value.find((s) => s.tier === tier && (!model || s.model === model))
}
</script>

<template>
  <section class="nt-terminal-card" aria-label="大模型与 Kronos 算力用量">
    <header class="nt-card-head mu-head">
      <div class="nt-card-head__left">
        <h2 class="nt-card-head__title mu-title">大模型 &amp; Kronos 算力用量</h2>
        <NtHint text="模型徽章来自配置与熔断统计，接口未提供最近成功探测。展示 DGX Spark 本地三核（7B 快语义 / 122B 深研判 / Kronos 时序核）真实容量饱和度（KV 缓存 / 并发队列 / 错误预算）、GPU 温功耗与吞吐、以及近 60 分钟 8 桶尾延迟直方图；未取到一律显 —。" />
        <span class="nt-card-head__meta">{{ latencySummary }}</span>
      </div>
      <div class="nt-card-head__actions">
        <NtButton v-if="!hubOffline" size="sm" variant="quiet" :loading="refreshing" @click="load(true)">刷新</NtButton>
        <button type="button" class="nd-link nd-link--ai" @click="emit('open-panel', 'brain-monitor')">模型链路</button>
      </div>
    </header>
    <div class="nt-card-subbar mu-subbar">
      <div class="nd-seg" role="group" aria-label="Token 统计窗口">
        <button type="button" class="nd-seg__btn" :aria-pressed="windowMode === 'today'" @click="switchWindow('today')">今日</button>
        <button type="button" class="nd-seg__btn" :aria-pressed="windowMode === '1h'" @click="switchWindow('1h')">1h</button>
        <button type="button" class="nd-seg__btn" :aria-pressed="windowMode === '24h'" @click="switchWindow('24h')">24h</button>
      </div>
      <span class="mu-subbar__meta nt-tabular">
        <template v-if="usageLoaded && usage">
          总计 {{ fmtTokens(usage.total.totalTokens) }} (入 {{ fmtTokens(usage.total.promptTokens) }} / 出 {{ fmtTokens(usage.total.completionTokens) }})
        </template>
        <template v-else>总计 —</template>
      </span>
    </div>

    <div class="mu-body">
      <!-- 三核算力精简矩阵（7B / 122B / Kronos） -->
      <div class="mu-grid">
        <div v-for="c in computeCards" :key="c.key" class="mu-core" :data-core="c.key">
          <div class="mu-core__top">
            <span class="mu-core__name">{{ c.title }}</span>
            <NtBadge :tone="c.statusTone" dot>{{ c.statusText }}</NtBadge>
          </div>
          <div class="mu-core__metrics">
            <div class="mu-kv">
              <span class="mu-kv__k">最近探测</span>
              <span class="mu-kv__v">未核验</span>
            </div>
            <div class="mu-kv">
              <span class="mu-kv__k">P50/P95</span>
              <span class="mu-kv__v nt-tabular">{{ c.latencyText }}</span>
            </div>
            <div class="mu-kv">
              <span class="mu-kv__k">{{ c.quotaLabel }}</span>
              <span class="mu-kv__v nt-tabular">{{ c.quotaText }}</span>
            </div>
            <div class="mu-kv">
              <span class="mu-kv__k">{{ c.satLabel }}</span>
              <span class="mu-kv__v nt-tabular" :class="`sat--${c.satTone}`" :title="c.queueText">{{ c.satText }}</span>
            </div>
          </div>
          <div
            class="nd-bar mu-bar"
            :class="`mu-bar--${c.satTone}`"
            :title="`${c.satLabel}：${c.satText}（${c.queueText}）`"
            aria-hidden="true"
          >
            <i :style="{ width: c.satPct != null ? `${c.satPct}%` : '0%' }" />
          </div>
        </div>
      </div>

      <!-- GPU 硬件温功耗 + 吞吐遥测条 -->
      <div v-if="gpuTelemetry" class="mu-gpu nt-tabular" aria-label="GPU 与吞吐遥测">
        <span class="mu-gpu__name">{{ gpuTelemetry.name }}</span>
        <span>显存 {{ gpuTelemetry.mem }}</span>
        <span>算力 {{ gpuTelemetry.util }}</span>
        <span :class="gpuTelemetry.tempTone">温度 {{ gpuTelemetry.temp }}</span>
        <span>功耗 {{ gpuTelemetry.power }}</span>
        <span>吞吐 {{ gpuTelemetry.tph }}</span>
        <span>在飞 {{ gpuTelemetry.inFlight ?? '—' }} · 排队 {{ gpuTelemetry.queued ?? '—' }}</span>
      </div>

      <!-- 紧凑 CSS-Token 8 桶延迟尾分布直方图 -->
      <div v-if="latencyBuckets.length && latency && latency.total > 0" class="mu-hist" aria-label="近 60 分钟推理延迟直方图">
        <div class="mu-hist__head">
          <span class="mu-hist__title">延迟尾分布（{{ latency.windowMinutes }}m）</span>
          <span class="mu-hist__meta nt-tabular">
            {{ latencySummary }} · {{ latency.total }} 样本
          </span>
        </div>
        <div class="mu-hist__bars" role="img" :aria-label="`延迟分布直方图，${latencySummary}，共 ${latency.total} 样本`">
          <div
            v-for="b in latencyBuckets"
            :key="b.key"
            class="mu-hist__col"
            :title="b.title"
          >
            <div class="mu-hist__track">
              <i
                class="mu-hist__fill"
                :class="`mu-hist__fill--${b.tone}`"
                :style="{ height: `${b.heightPct}%` }"
              />
            </div>
            <span class="mu-hist__lbl nt-tabular">{{ b.label }}</span>
          </div>
        </div>
      </div>

      <!-- 状态与逐层 Token 明细 -->
      <div v-if="effectiveOffline" class="mu-inline-note is-offline" role="status">
        <span class="mu-inline-note__dot" aria-hidden="true" />
        <span class="nd-mono">—</span>
        <span class="mu-inline-note__txt">等待连接 · 算力与 Token 明细暂不可核验</span>
        <span v-if="!hubOffline && (localOfflineReason || reach.reason.value)" class="mu-inline-note__meta">
          {{ localOfflineReason || reach.reason.value }}
        </span>
        <button v-if="!hubOffline" type="button" class="nd-link" @click="load(true)">重试</button>
      </div>

      <div v-else-if="state === 'error'" class="mu-pad">
        <NtErrorGuide :error="errorReason" context="读取算力用量" retry="重试" :retry-loading="refreshing" @retry="load(true)" />
      </div>

      <div v-else-if="state === 'loading' || (refreshing && !usageLoaded)" class="mu-inline-note" role="status">
        <NtBadge tone="ai" dot>核验算力与 Token 配额中…</NtBadge>
      </div>

      <div v-else-if="!usageLoaded || !usage" class="mu-inline-note">
        <span class="nd-mono">—</span>
        <span>Token 用量明细未返回<template v-if="usageFailReason"> · {{ usageFailReason }}</template></span>
        <button v-if="!hubOffline" type="button" class="nd-link" @click="load(true)">重试</button>
      </div>

      <div v-else-if="!usage.tiers.length" class="mu-inline-note">
        {{ windowMode === 'today' ? '今日' : windowMode }} 暂无大模型调用明细（已核验 · 总计 Token：{{ fmtTokens(usage.total.totalTokens) }}）。
      </div>

      <div v-else class="mu-scroll">
        <table class="nd-tbl mu-tbl">
          <thead>
            <tr>
              <th scope="col">层级 / 模型</th>
              <th scope="col" class="r">调用</th>
              <th scope="col" class="r">失败</th>
              <th scope="col" class="r">失败率</th>
              <th scope="col" class="r">KV</th>
              <th scope="col" class="r">P95</th>
              <th scope="col" class="r">输入 Token</th>
              <th scope="col" class="r">输出 Token</th>
              <th scope="col" class="r">合计 Token</th>
              <th scope="col" class="r">费用</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="t in usage.tiers" :key="t.tier + t.model">
              <td>
                <span class="mu-tier">{{ t.tier || '—' }}</span>
                <span class="t3 mu-model">{{ t.model }}</span>
              </td>
              <td class="r nd-mono">{{ t.calls }}</td>
              <td class="r nd-mono" :class="t.failures ? 'warn' : 't2'">{{ t.failures }}</td>
              <td class="r nd-mono">{{ t.calls ? ratioPct(t.failures / t.calls, 1) : '—' }}</td>
              <td class="r nd-mono t2">
                {{
                  normalizePct(statsForTier(t.tier, t.model)?.kvCacheUsage) != null
                    ? `${normalizePct(statsForTier(t.tier, t.model)?.kvCacheUsage)}%`
                    : '—'
                }}
              </td>
              <td class="r nd-mono t2">{{ fmtMs(statsForTier(t.tier, t.model)?.p95Ms) }}</td>
              <td class="r nd-mono t2">{{ fmtTokens(t.promptTokens) }}</td>
              <td class="r nd-mono t2">{{ fmtTokens(t.completionTokens) }}</td>
              <td class="r nd-mono">{{ fmtTokens(t.totalTokens) }}</td>
              <td class="r nd-mono t3" title="本地算力或未配置费率，严禁以 Token 估算金额">—</td>
            </tr>
          </tbody>
        </table>
      </div>
    </div>
  </section>
</template>

<style scoped>
.mu-head {
  flex-wrap: nowrap;
  height: var(--nt-card-head-h, 34px);
}

.mu-subbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  height: 28px;
  padding: 0 12px;
  border-bottom: 1px solid var(--nt-border-0);
  background: var(--nt-bg-1);
}

.mu-subbar__meta {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.mu-title {
  color: var(--nt-ai);
}

.mu-body {
  padding: 10px 12px 12px;
  display: grid;
  gap: 8px;
  grid-template-columns: minmax(0, 1fr);
  background: var(--nt-data-bg);
}

.mu-grid {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 8px;
}

.mu-core {
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  gap: 6px;
  padding: 8px 10px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-1);
  min-width: 0;
}

.mu-core__top {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
  min-width: 0;
}

.mu-core__name {
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  color: var(--nt-text-1);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.mu-core__metrics {
  display: grid;
  gap: 3px;
}

.mu-kv {
  display: flex;
  flex-wrap: wrap;
  min-width: 0;
  align-items: baseline;
  justify-content: space-between;
  gap: 0 4px;
  font-size: var(--nt-fs-micro);
}

.mu-kv__k {
  color: var(--nt-text-3);
  white-space: nowrap;
}

.mu-kv__v {
  margin-left: auto;
  min-width: 0;
  color: var(--nt-text-1);
  white-space: normal;
  overflow-wrap: anywhere;
  text-align: right;
}

.sat--warn {
  color: var(--nt-warn);
}

.sat--danger {
  color: var(--nt-danger);
}

.mu-bar--ai > i {
  background: var(--nt-ai);
}

.mu-bar--warn > i {
  background: var(--nt-warn);
}

.mu-bar--danger > i {
  background: var(--nt-danger);
}

.mu-gpu {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 4px 12px;
  padding: 6px 10px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
}

.mu-gpu__name {
  color: var(--nt-text-1);
  font-weight: 600;
}

/* ── 紧凑 8 桶延迟尾分布直方图（纯 CSS 语义令牌） ────────────────────────── */
.mu-hist {
  display: grid;
  gap: 6px;
  padding: 7px 10px;
  border: 1px solid var(--nt-border-0);
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-1);
}

.mu-hist__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  font-size: var(--nt-fs-micro);
}

.mu-hist__title {
  color: var(--nt-text-2);
  font-weight: 500;
}

.mu-hist__meta {
  color: var(--nt-text-3);
}

.mu-hist__bars {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(26px, 1fr));
  gap: 4px;
  align-items: end;
}

.mu-hist__col {
  display: grid;
  gap: 3px;
  justify-items: center;
  min-width: 0;
}

.mu-hist__track {
  width: 100%;
  height: 28px;
  display: flex;
  align-items: flex-end;
  padding: 1px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-data-inset);
  border: 1px solid var(--nt-border-0);
}

.mu-hist__fill {
  display: block;
  width: 100%;
  border-radius: 2px;
  transition: height var(--nt-dur-2, 200ms) var(--nt-ease, ease);
}

.mu-hist__fill--ai {
  background: var(--nt-ai);
}

.mu-hist__fill--warn {
  background: var(--nt-warn);
}

.mu-hist__fill--danger {
  background: var(--nt-danger);
}

.mu-hist__lbl {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
  max-width: 100%;
}

.mu-inline-note {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px 8px;
  padding: 7px 10px;
  border: 1px solid var(--nt-border-0);
  border-radius: var(--nt-radius-s);
  background: var(--nt-data-inset);
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.mu-inline-note.is-offline {
  border-left: 2px solid var(--nt-warn);
}

.mu-inline-note__dot {
  width: 6px;
  height: 6px;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-warn);
  flex-shrink: 0;
}

.mu-inline-note__txt {
  color: var(--nt-text-2);
}

.mu-inline-note__meta {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.mu-pad {
  padding: 2px 0;
}

.mu-scroll {
  max-height: 180px;
  overflow: auto;
  border: 1px solid var(--nt-border-0);
  border-radius: var(--nt-radius-s);
}

.mu-tbl th {
  position: sticky;
  top: 0;
  z-index: 1;
  background: var(--nt-bg-1);
  height: 28px;
  padding: 0 7px;
  font-size: var(--nt-fs-micro);
}

.mu-tbl td {
  height: 28px;
  padding: 0 7px;
  font-size: var(--nt-fs-caption);
}

.mu-tbl th:first-child,
.mu-tbl td:first-child {
  padding-left: 10px;
}

.mu-tbl th:last-child,
.mu-tbl td:last-child {
  padding-right: 10px;
}

.mu-tier {
  font-weight: 500;
  color: var(--nt-text-1);
}

.mu-model {
  margin-left: 6px;
  font-size: var(--nt-fs-micro);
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

@media (max-width: 720px) {
  .mu-grid {
    grid-template-columns: minmax(0, 1fr);
  }
}
</style>
