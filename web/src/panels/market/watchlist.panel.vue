<script setup lang="ts">
/**
 * 自选/扫描面板：登记市场候选池（10 分钟租约，需心跳续期）+ 触发策略扫描。
 * 写操作仅 owner；扫描结果跳到 pool-manager 面板查看。
 */
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { analyzeBatch, type Analysis } from '@/api/brain'
import { scan, type ScanReply } from '@/api/strategy'
import { listSignals } from '@/api/signals'
import { getQuote, getWatchlist, setWatchlist, type WatchLeaseView } from '@/api/market'
import NtBadge from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtErrorGuide from '@/ui/NtErrorGuide.vue'
import NtHint from '@/ui/NtHint.vue'
import NtTable, { type NtTableColumn } from '@/ui/NtTable.vue'
import NtFreshness from '@/ui/NtFreshness.vue'
import SymbolName from '@/display/SymbolName.vue'
import { useAuthStore } from '@/stores/auth'
import { usePanelLinkGroup } from '@/stores/symbol'
import { getWorkbench } from '@/workspace/inject'
import { compactAmount, messageOf, missLabel, pnlClass, ppText, price, signed } from '@/utils/format'
import { withOfflineSettlement } from '@/utils/offline-guard'
import { serverNow } from '@/utils/server-clock'
import { raiseAlert } from '@/utils/notify'

const auth = useAuthStore()
const pageEl = ref<HTMLElement | null>(null)
const panelId = ref('watchlist')
const panelLink = usePanelLinkGroup(panelId)

/** 本机登记 owner：与后端 SetWatchlist 同一口径（operatorName 缺省 'web'）。 */
const ownerName = computed(() => auth.operatorName || 'web')

const draft = ref('')
const saving = ref(false)
const scanning = ref(false)
const batchAnalyzing = ref(false)
const quotesLoading = ref(false)
const error = ref('')
const offlineReason = ref('')
const expiresAt = ref('')
const lastScan = ref<ScanReply | null>(null)

interface WatchQuoteRow extends Record<string, unknown> {
  symbol: string
  last: number | null
  pctChg: number | null
  amount: number | null
  turnoverRate: number | null
  aiScore: number | null
  aiVerdict: string
}

const watchQuoteColumns: NtTableColumn<WatchQuoteRow>[] = [
  { key: 'symbol', title: '证券', kind: 'symbol', symbolMode: 'inline', width: '148px', hideable: false },
  { key: 'last', title: '现价', align: 'right', mono: true, flash: 'price', sortable: true },
  { key: 'pctChg', title: '涨幅%', align: 'right', mono: true, flash: 'diff', sortable: true },
  { key: 'amount', title: '成交额', align: 'right', mono: true, sortable: true },
  { key: 'turnoverRate', title: '换手', align: 'right', mono: true, sortable: true },
  { key: 'aiScore', title: '智脑分', align: 'right', mono: true, sortable: true },
  { key: 'aiVerdict', title: '研判' },
]

const watchQuoteRows = ref<WatchQuoteRow[]>([])
const watchQuotesFreshAt = ref<number | null>(null)
const batchAnalysisMap = ref<Record<string, Analysis>>({})

const activeWatchSymbols = computed(() => {
  const fromDraft = draft.value
    .split(/[\s,;，；]+/)
    .map((s) => s.trim().toUpperCase())
    .filter((s) => SYMBOL_RE.test(s))
  if (fromDraft.length) return [...new Set(fromDraft)]
  const mine = leases.value.find((row) => row.owner === ownerName.value)
  return mine ? [...new Set(mine.symbols)] : []
})

async function refreshWatchQuotes(symbols = activeWatchSymbols.value) {
  if (!symbols.length) {
    watchQuoteRows.value = []
    watchQuotesFreshAt.value = null
    return
  }
  quotesLoading.value = true
  try {
    const times: number[] = []
    const resList = await Promise.all(
      symbols.slice(0, 40).map(async (sym): Promise<WatchQuoteRow> => {
        const res = await withOfflineSettlement(() => getQuote(sym), { timeoutMs: 3000 })
        const ai = batchAnalysisMap.value[sym]
        if (!res.ok) {
          return {
            symbol: sym,
            last: null,
            pctChg: null,
            amount: null,
            turnoverRate: null,
            aiScore: ai?.score ?? null,
            aiVerdict: ai?.verdict || '',
          }
        }
        const q = res.data
        const at = Date.parse(q.asOf || '')
        if (Number.isFinite(at)) times.push(at)
        return {
          symbol: sym,
          last: q.last > 0 ? q.last : null,
          pctChg: q.prevClose > 0 ? q.pctChg : null,
          amount: q.amount > 0 ? q.amount : null,
          turnoverRate: q.turnoverRate > 0 ? q.turnoverRate : null,
          aiScore: ai?.score ?? null,
          aiVerdict: ai?.verdict || '',
        }
      }),
    )
    if (dead) return
    watchQuoteRows.value = resList
    watchQuotesFreshAt.value = times.length ? Math.max(...times) : null
  } finally {
    if (!dead) quotesLoading.value = false
  }
}

async function runBatchAnalyze() {
  const symbols = activeWatchSymbols.value
  if (auth.isViewer() || !symbols.length || batchAnalyzing.value) return
  batchAnalyzing.value = true
  error.value = ''
  try {
    const res = await withOfflineSettlement(() => analyzeBatch(symbols), { timeoutMs: 120_000, fastFailIfOffline: false })
    if (dead) return
    if (!res.ok) {
      if (res.offline) offlineReason.value = res.reason
      else error.value = messageOf(res.error)
      return
    }
    const nextMap = { ...batchAnalysisMap.value }
    for (const item of res.data) {
      if (item.symbol) nextMap[item.symbol.toUpperCase()] = item
    }
    batchAnalysisMap.value = nextMap
    watchQuoteRows.value = watchQuoteRows.value.map((r) => {
      const ai = nextMap[r.symbol.toUpperCase()]
      return ai ? { ...r, aiScore: ai.score ?? null, aiVerdict: ai.verdict || '' } : r
    })
  } finally {
    if (!dead) batchAnalyzing.value = false
  }
}

/** dropped: 规则号 → 只数，按数量倒序。 */
const droppedRows = computed(() =>
  Object.entries(lastScan.value?.dropped ?? {})
    .map(([rule, count]) => ({ rule, count }))
    .sort((a, b) => b.count - a.count),
)
/** misses: 原因代码 → 只数，按数量倒序（与 dropped 同一后端 map 形状）。 */
const missRows = computed(() =>
  Object.entries(lastScan.value?.misses ?? {})
    .map(([rule, count]) => ({ rule, count }))
    .sort((a, b) => b.count - a.count),
)

/**
 * 命中票列表（方案 §10-17 R1 盯盘行）：本次扫描产生买卖信号的标的行情行。
 * 数据链：scan 只回 signalIds/sellSignalIds → listSignals 反查 symbol → GetQuote 补现价/涨跌额·幅/成交额。
 * R1 修订（方案 §7）：量比 GetQuote 未携带盘中口径留 BE-04——撤恒「—」的占位列（空列是噪音不是信息），
 * 改接 Quote 已有的涨/跌停价·振幅·换手率（W1）；振幅/涨跌停派生总闸门=prevClose>0（P3-10c 契约），
 * 换手率 0=未知（无股本数据），一律显「—」不冒充。
 */
interface HitRow {
  symbol: string
  last: number | null
  chg: number | null
  pctChg: number | null
  amount: number | null
  amplitude: number | null
  turnoverRate: number | null
  limitUp: number | null
  limitDown: number | null
  /** 无涨跌幅限制（新股前五日等）→ 涨跌停列显册内「无涨跌幅」文案。 */
  noLimit: boolean
  [key: string]: unknown
}
const hits = ref<HitRow[]>([])
/** 命中列表三态：ok=有行/列取数异常逐格「—」；empty=扫描无信号；failed=有信号但未能从信号列表核到标的。 */
const hitsState = ref<'ok' | 'empty' | 'failed'>('empty')
/** §7.3 首批挂载：命中行情行逐一来自 GetQuote，新鲜度取各行 asOf 最大者；全无证据显「时点未知」。 */
const hitsFreshAt = ref<number | null>(null)

const hitColumns: NtTableColumn<HitRow>[] = [
  { key: 'symbol', title: '证券', kind: 'symbol', symbolMode: 'inline', width: '150px' },
  { key: 'last', title: '现价', align: 'right' },
  { key: 'pctChg', title: '涨跌额/幅', align: 'right' },
  { key: 'amount', title: '成交额', align: 'right' },
  { key: 'amplitude', title: '振幅', align: 'right' },
  { key: 'turnoverRate', title: '换手', align: 'right' },
  { key: 'limit', title: '涨/跌停', align: 'right' },
]

async function loadHits(reply: ScanReply) {
  hits.value = []
  hitsFreshAt.value = null
  hitsState.value = 'empty'
  const ids = new Set([...reply.signalIds, ...reply.sellSignalIds].map((id) => String(id)))
  if (!ids.size) {
    notifyZeroHit()
    return
  }
  const symbols: string[] = []
  try {
    const signals = await listSignals()
    const seen = new Set<string>()
    for (const item of signals) {
      if (!ids.has(String(item.id)) || !item.symbol || seen.has(item.symbol)) continue
      seen.add(item.symbol)
      symbols.push(item.symbol)
    }
  } catch {
    hitsState.value = 'failed'
    return
  }
  if (!symbols.length) {
    hitsState.value = 'failed'
    return
  }
  const hitTimes: number[] = []
  const settled = await Promise.allSettled(
    symbols.map(async (symbol): Promise<HitRow> => {
      const q = await getQuote(symbol)
      const at = Date.parse(q.asOf || '')
      if (Number.isFinite(at)) hitTimes.push(at)
      return {
        symbol,
        last: q.last > 0 ? q.last : null,
        // 昨收缺失时涨跌无口径（P3-10c 契约：prevClose=0 是没取到）——显「—」不显假 0。
        chg: q.prevClose > 0 ? q.chg : null,
        pctChg: q.prevClose > 0 ? q.pctChg : null,
        amount: q.amount > 0 ? q.amount : null,
        // prevClose=0 是振幅/涨跌停派生的不可算总闸门（Quote 契约注释）——缺口径显「—」。
        amplitude: q.prevClose > 0 && q.amplitude > 0 ? q.amplitude : null,
        // 换手率 0=未知（无股本数据），契约口径不显假 0。
        turnoverRate: q.turnoverRate > 0 ? q.turnoverRate : null,
        limitUp: !q.noLimit && q.prevClose > 0 && q.limitUp > 0 ? q.limitUp : null,
        limitDown: !q.noLimit && q.prevClose > 0 && q.limitDown > 0 ? q.limitDown : null,
        noLimit: q.noLimit,
      }
    }),
  )
  hits.value = settled.map((outcome, index) =>
    outcome.status === 'fulfilled'
      ? outcome.value
      : {
          symbol: symbols[index] ?? '',
          last: null,
          chg: null,
          pctChg: null,
          amount: null,
          amplitude: null,
          turnoverRate: null,
          limitUp: null,
          limitDown: null,
          noLimit: false,
        },
  )
  hitsFreshAt.value = hitTimes.length ? Math.max(...hitTimes) : null
  hitsState.value = hits.value.length ? 'ok' : 'empty'
}

/**
 * §8.1 扫描 0 命中落 L2 提醒（走 §8 统一漏斗：warn toast + 通知中心常显，静默/冷却都认账）。
 * 只在本函数被调用时发——调用方保证扫描本体已成功（runScan 的 try 分支）；
 * 扫描本身失败 / hitsState='failed'（取数落空）一律不响，「没取到≠0」。
 */
function notifyZeroHit() {
  void raiseAlert({
    kind: 'scan_zero_hit',
    level: 'warn',
    title: '扫描 0 命中',
    body: '本次扫描 0 命中，剔除原因见计数',
    at: Date.now(),
  })
}

function openHit(row: { symbol: string }) {
  if (!row.symbol) return
  // 经 usePanelLinkGroup 广播（含 sourcePanelId 回声抑制）+ 打开同组行情侧栏。
  panelLink.broadcast(row.symbol, undefined, { forceSelfRefetch: false })
  getWorkbench()?.openPanel('quote-sidebar', { symbol: row.symbol, linkGroup: panelLink.group.value })
}

const SYMBOL_RE = /^\d{6}\.(SZ|SH|BJ)$/i
let heartbeat: ReturnType<typeof setInterval> | undefined

/** 租约读口回显（W3-B2，评审 §4.9.2「登记后刷新即失忆」根修）：面板挂载 GET 全 owner 租约，逐行倒计时。 */
const leases = ref<WatchLeaseView[]>([])
/** 读口失败态：true 时租约区显「状态未知」，不得以空表冒充「没有活租约」（没取到≠0）。 */
const leasesFailed = ref(false)
const nowTick = ref(serverNow())
let tickTimer: ReturnType<typeof setInterval> | undefined

/** 租约行视图：剩余毫秒按 1s tick 递减；<=0 视为已失效（后端惰性剔除，读口下次返回即缺席）。 */
const leaseRows = computed(() => {
  // owner 只参与内部匹配与列表复用。其他名单按当前列表顺序编号，不展示账号或进程标识。
  let otherIndex = 0
  return leases.value.map((row) => ({
    owner: row.owner,
    count: row.symbols.length,
    remain: Date.parse(row.expiresAt) - nowTick.value,
    label: row.owner === ownerName.value ? '本机名单' : `其他名单 ${++otherIndex}`,
  }))
})

async function loadLeases() {
  const res = await withOfflineSettlement(() => getWatchlist(), { timeoutMs: 3500 })
  if (dead) return
  if (res.ok) {
    leases.value = res.data
    leasesFailed.value = false
    offlineReason.value = ''
  } else {
    leasesFailed.value = true
    if (res.offline) offlineReason.value = res.reason
  }
}

function fmtRemain(ms: number): string {
  const s = Math.max(0, Math.floor(ms / 1000))
  return `${String(Math.floor(s / 60)).padStart(2, '0')}:${String(s % 60).padStart(2, '0')}`
}

/** 当前心跳闭包里的名单（保存失败恢复用）与代际号（迟到回包丢弃判据）。 */
let beatSymbols: string[] = []
let beatSeq = 0
/** 登记代际号：save() 每次发起即 +1；挂载恢复拿它判「GET 在飞期间用户是否已登记」。 */
let saveGen = 0
/** 卸载死旗：onMounted 的 await 之后判死，防迟到回包重启出永不清理的幽灵心跳。 */
let dead = false

async function save() {
  const symbols = draft.value
    .split(/[\s,;，；]+/)
    .map((s) => s.trim().toUpperCase())
    .filter(Boolean)
  const bad = symbols.filter((s) => !SYMBOL_RE.test(s))
  if (bad.length) {
    error.value = `代码格式不对：${bad.join('、')}（应为 000001.SZ）`
    return
  }
  saveGen++ // 挂载恢复的迟到回包看到代际前进即放弃，不得回写旧名单
  saving.value = true
  error.value = ''
  // 写序防竞：保存全程先停心跳——已在飞的旧闭包心跳无法取消，若其 POST 晚于本次登记到达后端
  // 会把候选池整体改回旧名单（后端 Set 是 owner 级整池替换）。停心跳把窗口缩到本次 await 期间
  // 残存的一拍；界面侧迟到回包由 beat() 的代际号丢弃，不把旧 expires/lease 行写回。失败即恢复原心跳。
  stopHeartbeat()
  try {
    const res = await withOfflineSettlement(() => setWatchlist(ownerName.value, symbols), {
      timeoutMs: 3500,
      fastFailIfOffline: false,
    })
    if (!res.ok) {
      if (res.offline) offlineReason.value = res.reason
      else error.value = messageOf(res.error)
      startHeartbeat(beatSymbols)
      return
    }
    expiresAt.value = res.data
    offlineReason.value = ''
    startHeartbeat(symbols)
    void loadLeases()
    void refreshWatchQuotes(symbols)
  } finally {
    saving.value = false
  }
}

/** 续期一拍：失败静默（与 loadLeases 同纪律）——不写 error 不扰用户，下一拍自动重试；
 *  晚到的回包按代际号丢弃（名单已换/心跳已停时不得回写旧 expires 与租约行）。 */
async function beat(symbols: string[], seq: number) {
  try {
    const expires = await setWatchlist(ownerName.value, symbols)
    if (seq !== beatSeq) return
    expiresAt.value = expires
    void loadLeases()
  } catch {
    /* 见上注释 */
  }
}

function startHeartbeat(symbols: string[]) {
  stopHeartbeat()
  beatSymbols = symbols
  if (!symbols.length) return
  const seq = beatSeq
  // 租约 10 分钟，8 分钟续一次，不按 document.hidden 跳拍：桌面壳最小化（含托盘）即 hidden，
  // 跳拍超 10 分钟租约即死、池推送静默中断——违背页注「开着本面板即续期」与 data-frame 隐藏态纪律；
  // 8 分钟一拍成本为零。系统睡眠造成的迟到空窗由 onVisible 补一拍兜底。
  heartbeat = setInterval(
    () => {
      void beat(symbols, seq)
    },
    8 * 60 * 1000,
  )
}

function stopHeartbeat() {
  if (heartbeat) clearInterval(heartbeat)
  heartbeat = undefined
  beatSeq++ // 代际+1：在飞回包全部作废
}

/** 回到前台立即补一拍（隐藏期不续、租约 10 分钟可能已死）——死态行不必等下个 8 分钟整拍。 */
function onVisible() {
  if (document.hidden || !heartbeat || !beatSymbols.length) return
  void beat(beatSymbols, beatSeq)
}

async function runScan() {
  scanning.value = true
  error.value = ''
  try {
    const res = await withOfflineSettlement(() => scan({}), { timeoutMs: 60_000, fastFailIfOffline: false })
    if (!res.ok) {
      if (res.offline) offlineReason.value = res.reason
      else error.value = messageOf(res.error)
      return
    }
    offlineReason.value = ''
    lastScan.value = res.data
    void loadHits(res.data)
  } finally {
    scanning.value = false
  }
}

function syncPanelIdFromDom() {
  const host = pageEl.value?.closest<HTMLElement>('[data-nt-panel-id]')
  const detected = host?.dataset.ntPanelId?.trim()
  if (detected && detected !== panelId.value) panelId.value = detected
}

function openPool() {
  getWorkbench()?.openPanel('pool-manager')
}

onMounted(async () => {
  syncPanelIdFromDom()
  window.addEventListener('nt:panel-id-assigned', syncPanelIdFromDom)
  // 倒计时 tick（1s，P2-10 纪律：有效期判定一律 serverNow，禁本地钟）；隐藏标签页不空转，回前台下一秒自对齐。
  tickTimer = setInterval(() => {
    if (document.hidden) return
    nowTick.value = serverNow()
  }, 1000)
  document.addEventListener('visibilitychange', onVisible)
  const genAtMount = saveGen
  await loadLeases()
  if (dead || genAtMount !== saveGen) return
  const mine = leases.value.find((row) => row.owner === ownerName.value)
  if (mine && Date.parse(mine.expiresAt) > serverNow()) {
    if (!draft.value.trim()) draft.value = mine.symbols.join(' ')
    expiresAt.value = mine.expiresAt
    startHeartbeat(mine.symbols)
    void beat(mine.symbols, beatSeq)
    void refreshWatchQuotes(mine.symbols)
  }
})
onBeforeUnmount(() => {
  dead = true
  window.removeEventListener('nt:panel-id-assigned', syncPanelIdFromDom)
  document.removeEventListener('visibilitychange', onVisible)
  stopHeartbeat()
  if (tickTimer) clearInterval(tickTimer)
})
</script>

<template>
  <div ref="pageEl" class="nt-terminal-card wl">
    <header class="nt-card-head">
      <div class="nt-card-head__left">
        <h1 class="nt-card-head__title">自选 / 扫描</h1>
        <NtHint
          text="登记候选池租约 10 分钟（开着本面板每 8 分钟续期）；支持实时报价表、一键策略扫描与批量智脑分析。"
          placement="bottom"
        />
      </div>
      <div class="nt-card-head__actions">
        <NtButton v-if="!auth.isViewer()" size="sm" variant="primary" :loading="scanning" @click="runScan">
          立即扫描
        </NtButton>
        <NtButton
          v-if="!auth.isViewer()"
          size="sm"
          variant="quiet"
          :loading="batchAnalyzing"
          :disabled="!activeWatchSymbols.length"
          @click="runBatchAnalyze"
        >
          批量智脑
        </NtButton>
        <NtButton size="sm" variant="quiet" @click="openPool">股池 ↗</NtButton>
      </div>
    </header>

    <div class="wl-body">
    <div v-if="offlineReason" class="nt-offline-state wl-offline" role="status">
      <span class="nt-offline-state__badge">后端离线</span>
      <span class="nt-offline-state__meta">{{ offlineReason }}</span>
      <NtButton size="sm" variant="quiet" @click="loadLeases">重连</NtButton>
    </div>

    <section class="nt-panel">
      <h2 class="nt-panel__title">候选池</h2>
      <textarea v-model="draft" class="draft" rows="3" aria-label="要登记的股票代码，空格或逗号分隔" placeholder="000001.SZ 600519.SH …（空格或逗号分隔）" />
      <div class="row">
        <NtButton v-if="!auth.isViewer()" size="sm" :loading="saving" :disabled="!draft.trim()" @click="save">登记</NtButton>
        <NtButton size="sm" variant="quiet" :loading="quotesLoading" :disabled="!activeWatchSymbols.length" @click="refreshWatchQuotes()">刷新报价</NtButton>
        <NtButton size="sm" variant="quiet" @click="openPool">打开股池面板</NtButton>
      </div>
      <ul v-if="leaseRows.length" class="leases">
        <li v-for="row in leaseRows" :key="row.owner" class="lease" :class="{ 'lease--dead': row.remain <= 0 }">
          <span class="lease__owner">{{ row.label }}</span>
          <span class="lease__count">{{ row.count }} 只</span>
          <span v-if="row.remain > 0" class="lease__remain">剩余 {{ fmtRemain(row.remain) }}</span>
          <span v-else class="lease__dead">已失效，重新登记恢复推送</span>
        </li>
      </ul>
      <p v-else-if="leasesFailed" class="nt-note">租约读口失败，当前池状态未知——稍后重开面板复查，勿凭缺表提示把池整池改小。</p>
      <p v-else class="nt-note">当前没有活租约——登记后池中标的才有分钟行情推送。</p>
      <NtErrorGuide :error="error" />
    </section>

    <section v-if="lastScan" class="nt-panel">
      <h2 class="nt-panel__title">命中票列表</h2>
      <NtFreshness label="命中行情" :at="hitsFreshAt" />
      <p v-if="!hits.length" class="nt-empty">
        {{
          hitsState === 'failed'
            ? '有信号产出但没能从信号列表核对到标的——凭下方 trace 到信号中枢核对。'
            : '本次扫描没有产生买卖信号的票——被规则剔除与漏选的原因见下方计数。'
        }}
      </p>
      <NtTable v-else :columns="hitColumns" :rows="hits" row-key="symbol" dense clickable @row-click="openHit">
        <!-- F10 试点（§6.5）：命中列表证券格 hover 600ms 出速览、点击进 F10 抽屉；
             拦下冒泡，防触发行点击的 setSymbol + 行情侧栏联动（行其余格仍走 openHit）。 -->
        <template #cell-symbol="{ row }">
          <span @click.stop><SymbolName :code="row.symbol" mode="inline" :f10="true" /></span>
        </template>
        <template #cell-last="{ row }">{{ row.last != null ? price(row.last) : '—' }}</template>
        <template #cell-pctChg="{ row }">
          <!-- R1 涨跌额/幅同格，方向色走 toneOf 唯一出口（红涨绿跌在令牌，class 只有 up/down） -->
          <span :class="pnlClass(row.pctChg)">{{
            row.pctChg != null ? `${signed(row.chg)} · ${row.pctChg >= 0 ? '+' : ''}${row.pctChg.toFixed(2)}%` : '—'
          }}</span>
        </template>
        <template #cell-amount="{ row }">{{ row.amount != null ? compactAmount(row.amount) : '—' }}</template>
        <template #cell-amplitude="{ row }">{{ row.amplitude != null ? ppText(row.amplitude) : '—' }}</template>
        <template #cell-turnoverRate="{ row }">{{ row.turnoverRate != null ? ppText(row.turnoverRate) : '—' }}</template>
        <template #cell-limit="{ row }">
          <!-- 涨/跌停同格（红涨绿跌令牌色）；无涨跌幅限制显册内文案，缺口径显「—」（同 quote-sidebar 价格区先例） -->
          <span v-if="row.noLimit" class="nt-note">无涨跌幅</span>
          <template v-else-if="row.limitUp != null && row.limitDown != null">
            <span class="up">{{ price(row.limitUp) }}</span> / <span class="down">{{ price(row.limitDown) }}</span>
          </template>
          <template v-else>—</template>
        </template>
      </NtTable>
    </section>

    <section v-if="lastScan" class="nt-panel">
      <h2 class="nt-panel__title">本次扫描</h2>
      <p class="nt-note">
        范围 {{ lastScan.universe ?? '—' }} 只 → 命中 {{ lastScan.matched ?? '—' }} → 进模型排序
        {{ lastScan.ranked ?? '—' }}（调用 {{ lastScan.aiCalls ?? '—' }} 次
        <template v-if="lastScan.degraded">，模型降级</template>） → 买入信号 {{ lastScan.signalIds.length }} 条 / 卖出信号
        {{ lastScan.sellSignalIds.length }} 条。耗时 {{ lastScan.elapsedMs ?? '—' }} ms。
        <span v-if="lastScan.killSwitch" class="kill">扫描时急停开着，买入信号不会执行。</span>
      </p>

      <template v-if="droppedRows.length">
        <h3 class="sub">被规则剔除</h3>
        <ul class="kv">
          <li v-for="row in droppedRows" :key="row.rule">
            <span>{{ missLabel(row.rule) }}</span>
            <b>{{ row.count }} 只</b>
          </li>
        </ul>
      </template>

      <template v-if="missRows.length">
        <h3 class="sub">通过规则但没进信号（按原因）</h3>
        <ul class="kv">
          <li v-for="row in missRows" :key="row.rule">
            <span>{{ missLabel(row.rule) }}</span>
            <b>{{ row.count }} 只</b>
          </li>
        </ul>
      </template>

      <p class="nt-note">trace {{ lastScan.traceId || '—' }}，凭它可以在股池面板核对候选。</p>
    </section>

    <section v-if="watchQuoteRows.length" class="nt-panel">
      <div class="wl-sec-head">
        <h2 class="nt-panel__title">自选实时行情</h2>
        <NtFreshness label="自选" :at="watchQuotesFreshAt" />
      </div>
      <NtTable
        :columns="watchQuoteColumns"
        :rows="watchQuoteRows"
        row-key="symbol"
        dense
        clickable
        @row-click="openHit"
      >
        <template #cell-last="{ row }">{{ row.last != null ? price(row.last, row.symbol) : '—' }}</template>
        <template #cell-pctChg="{ row }">
          <span :class="pnlClass(row.pctChg)">
            {{ row.pctChg != null ? `${row.pctChg >= 0 ? '+' : ''}${row.pctChg.toFixed(2)}%` : '—' }}
          </span>
        </template>
        <template #cell-amount="{ row }">{{ row.amount != null ? compactAmount(row.amount) : '—' }}</template>
        <template #cell-turnoverRate="{ row }">{{ row.turnoverRate != null ? ppText(row.turnoverRate) : '—' }}</template>
        <template #cell-aiScore="{ row }">
          <NtBadge v-if="row.aiScore != null" :tone="row.aiScore >= 60 ? 'accent' : 'warn'">
            {{ Math.round(row.aiScore) }}
          </NtBadge>
          <span v-else>—</span>
        </template>
        <template #cell-aiVerdict="{ row }">{{ row.aiVerdict || '—' }}</template>
      </NtTable>
    </section>
    </div>
  </div>
</template>

<style scoped>
.wl {
  height: 100%;
  min-height: 0;
}

.wl-body {
  flex: 1 1 auto;
  min-height: 0;
  overflow: auto;
  padding: var(--nt-sp-3);
  display: flex;
  flex-direction: column;
  gap: var(--nt-sp-3);
}

.wl-offline {
  flex-direction: row;
  justify-content: space-between;
  padding: 6px 10px;
}

.wl-sec-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  margin-bottom: 8px;
}

.wl-sec-head .nt-panel__title {
  margin: 0;
}

.row {
  display: flex;
  gap: 8px;
  margin-top: 8px;
  flex-wrap: wrap;
}

.draft {
  width: 100%;
  box-sizing: border-box;
  padding: 8px 12px;
  font-family: var(--nt-font-mono);
  font-size: var(--nt-fs-body);
  color: var(--nt-text-1);
  background: var(--nt-bg-2);
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  resize: vertical;
}

.draft:focus {
  outline: none;
  border-color: var(--nt-accent);
}

.sub {
  margin: 12px 0 0;
  font-size: var(--nt-fs-body);
  font-weight: 600;
}

.kv {
  list-style: none;
  margin: 8px 0 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 4px;
  font-size: var(--nt-fs-body);
}

.kv li {
  display: flex;
  gap: 8px;
  align-items: baseline;
}

.kv b {
  margin-left: auto;
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  font-weight: 500;
}

.leases {
  list-style: none;
  margin: 8px 0 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.lease {
  display: flex;
  gap: 8px;
  align-items: baseline;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
}

.lease--dead {
  color: var(--nt-text-3);
}

.lease__owner {
  font-family: var(--nt-font-mono);
  color: var(--nt-text-1);
}

.lease__dead {
  color: var(--nt-warn);
}

.sym {
  padding: 0;
  border: none;
  background: none;
  color: var(--nt-accent);
  font: inherit;
  font-family: var(--nt-font-mono);
  cursor: pointer;
}

.sym:hover {
  text-decoration: underline;
}

.kill {
  color: var(--nt-danger);
  font-weight: 600;
}
</style>
