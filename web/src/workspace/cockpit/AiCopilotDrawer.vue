<script setup lang="ts">
/**
 * NovaBrain 随行智脑研判抽屉（曜石 Obsidian · 真 SSE 流式升级版）：
 * - 独立 SSE 客户端（50ms 批刷合并 + AbortController 秒停 + thread_id 断点续连），彻底替换旧同步假步骤；
 * - 顶部 34px 紧凑控制栏：3 档算力模式（极速 7B / 标准四维 / 深度辩论）+ 暂停/继续/停止 + 未完成(N) 检查点续跑；
 * - 实时进度圆点条 + 4 枚 tabular-nums 遥测芯片（LLM调用 / 工具调用 / 耗时 / Tokens）；
 * - 缺失取数自愈紧凑徽章（缺失项 N → 单点重试补数 / 用补齐数据重算），严守「没取到 ≠ 0」与 AGENTS §6 #19；
 * - 安全动态内联动作卡（预填风控试算卡 / 一键布防告警卡 / 证据溯源跳板卡，绝不自动下单）；
 * - 嵌入 NtDebatePanel 红蓝对抗事前验尸 + Dexter Validator 自验证状态章 + 一键 Markdown 导出。
 */
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import type { Analysis } from '@/api/brain'
import {
  abortBrainCheckpoint,
  getBrainCheckpoint,
  listBrainCheckpoints,
  pauseBrainCheckpoint,
  resumeBrainCheckpoint,
  retryBrainMissingStream,
  streamBrainAnalyze,
  streamBrainAsk,
  type ComputeMode,
  type RunCheckpoint,
  type SseEventCallbacks,
  type SseInlineCard,
  type SseMissingTask,
  type SseStreamHandle,
  type SseTokenTelemetry,
  type SseValidationReport,
} from '@/api/sse-client'
import NtDebatePanel, { type DebateBundle, type DebateCitation } from '@/display/NtDebatePanel.vue'
import { useAccountStore } from '@/stores/account'
import { AI_TASK_LABEL, questionOf, useAiRequestStore, type AiTask } from '@/stores/ai-request'
import { useAuthStore } from '@/stores/auth'
import { useF10Store } from '@/stores/f10'
import { useSymbolStore } from '@/stores/symbol'
import NtBadge, { type BadgeTone } from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtHint from '@/ui/NtHint.vue'
import NtIcon from '@/ui/NtIcon.vue'
import NtMissing from '@/ui/NtMissing.vue'
import NtTooltip from '@/ui/NtTooltip.vue'
import { useOverlay } from '@/ui/useOverlay'
import { useToast } from '@/ui/useToast'
import { clock, messageOf } from '@/utils/format'
import { getWorkbench } from '@/workspace/inject'
import RuleScreen from '@/workspace/cockpit/RuleScreen.vue'
import CheckpointDropdown from './copilot/CheckpointDropdown.vue'
import CopilotIdleWorkspace from './copilot/CopilotIdleWorkspace.vue'
import CopilotTelemetryStrip from './copilot/CopilotTelemetryStrip.vue'
import InlineActionCard from './copilot/InlineActionCard.vue'
import {
  applyCompletedStages,
  applyStepToStages,
  buildCopilotMarkdown,
  buildIdlePipelineStages,
  buildInitialStages,
  buildPlaybookPrompt,
  COMPUTE_MODE_OPTIONS,
  dimLabelCn,
  emptyTelemetry,
  extractAnswerRecord,
  mapAnalysisPayload,
  mapDebatePayloadToBundle,
  type CopilotChatEntry,
  type CopilotPlaybook,
  type PipelineStageItem,
} from './copilot/types'
import MissingTasksPopover from './copilot/MissingTasksPopover.vue'

const SSE_THROTTLE_MS = 50

const props = defineProps<{ open: boolean }>()
const emit = defineEmits<{ (e: 'close'): void }>()

const auth = useAuthStore()
const symbolStore = useSymbolStore()
const aiRequest = useAiRequestStore()
const account = useAccountStore()
const f10 = useF10Store()
const toast = useToast()
const overlay = useOverlay(() => {
  if (props.open) requestClose()
})

type RunLifecycle = 'idle' | 'running' | 'paused' | 'done' | 'aborted' | 'failed'

const computeMode = ref<ComputeMode>('standard')
const runStatus = ref<RunLifecycle>('idle')
const currentThreadId = ref('')
const currentKind = ref<'analyze' | 'ask'>('analyze')

const question = ref('')
const error = ref('')
const statusNote = ref('')
const showRuleScreen = ref(false)

const stages = ref<PipelineStageItem[]>([])
const telemetry = ref<SseTokenTelemetry>(emptyTelemetry())
const missingTasks = ref<SseMissingTask[]>([])
const retryingTaskId = ref('')
const validationReport = ref<SseValidationReport | null>(null)
const latestAnalysis = ref<Analysis | null>(null)
const debateBundle = ref<DebateBundle | null>(null)
const debateDegraded = ref(false)
const reportInlineCards = ref<SseInlineCard[]>([])
const liveStreamText = ref('')
const messages = ref<CopilotChatEntry[]>([])

const drawerRef = ref<HTMLElement | null>(null)
const checkpoints = ref<RunCheckpoint[]>([])
const checkpointsLoading = ref(false)
const checkpointsOffline = ref(false)

/** 任务指定的标的优先于全局当前标的 */
const taskSymbol = ref('')
const taskLabel = ref('')
const activeSymbol = computed(() => taskSymbol.value || symbolStore.code || '600519.SH')

const displayStages = computed<PipelineStageItem[]>(() =>
  stages.value.length ? stages.value : buildIdlePipelineStages(computeMode.value),
)
const isIdlePipeline = computed(() => !stages.value.length && runStatus.value === 'idle')

const busy = computed(() => runStatus.value === 'running')
const canPause = computed(() => busy.value && Boolean(currentThreadId.value) && !auth.isViewer())
const canResume = computed(
  () =>
    !busy.value &&
    Boolean(currentThreadId.value) &&
    (runStatus.value === 'paused' || runStatus.value === 'failed') &&
    !auth.isViewer(),
)
const canStop = computed(() => busy.value)

const hasReportSurface = computed(
  () =>
    Boolean(latestAnalysis.value) ||
    Boolean(debateBundle.value) ||
    Boolean(validationReport.value) ||
    Boolean(liveStreamText.value) ||
    missingTasks.value.length > 0 ||
    reportInlineCards.value.length > 0,
)

const canExportMarkdown = computed(
  () => Boolean(latestAnalysis.value || debateBundle.value || messages.value.length || liveStreamText.value),
)

const isDebateLoading = computed(
  () =>
    busy.value &&
    computeMode.value === 'deep' &&
    currentKind.value === 'analyze' &&
    stages.value.some((s) => s.id === 'debate' && s.status === 'running'),
)

const validatorPill = computed<{ label: string; tone: BadgeTone; tip: string } | null>(() => {
  const rep = validationReport.value
  if (!rep) return null
  if (rep.passed && !rep.degraded) {
    return {
      label: '数字校验通过',
      tone: 'success',
      tip: rep.summary || `Dexter 确定性校验通过（${rep.checks.length} 项）`,
    }
  }
  const failedDetail = rep.checks
    .filter((c) => !c.passed)
    .slice(0, 3)
    .map((c) => c.message || `${c.field}: ${c.claim}`)
    .join('；')
  return {
    label: '降级提示',
    tone: 'warn',
    tip: failedDetail ? `${rep.summary || '确定性校验存在差异'}：${failedDetail}` : rep.summary || '确定性校验未完全通过，结果已降级标注',
  }
})

interface CommitteeRoleVerdict {
  id: 'microstructure' | 'catalyst' | 'capital' | 'cro_veto'
  role: string
  subtitle: string
  score: number | null
  statusLabel: string
  statusTone: BadgeTone
  summary: string
}

const committeeVerdicts = computed<CommitteeRoleVerdict[]>(() => {
  const analysis = latestAnalysis.value
  const debate = debateBundle.value
  const val = validationReport.value
  if (!analysis && !debate && !val) return []

  const dims = analysis?.dimensions ?? []
  const findDim = (keys: string[]) =>
    dims.find((d) => {
      const k = d.name.toLowerCase()
      return keys.some((target) => k === target || k.includes(target))
    })

  const scoreTone = (s: number | null): { label: string; tone: BadgeTone } => {
    if (s === null) return { label: '待验', tone: 'neutral' }
    if (s >= 70) return { label: '偏多', tone: 'up' }
    if (s <= 45) return { label: '偏弱', tone: 'down' }
    return { label: '中性', tone: 'neutral' }
  }

  const techDim = findDim(['technical', 'microstructure', 'tech', '技术'])
  const newsDim = findDim(['news', 'fundamental', 'catalyst', 'event', '消息', '基本面'])
  const capDim = findDim(['capital', 'chips', 'seat', 'money', '资金'])
  const extDim = findDim(['external', 'macro', '外围'])
  const riskDim = findDim(['risk', 'veto', '风控'])

  const techMeta = scoreTone(techDim?.score ?? null)
  const newsMeta = scoreTone(newsDim?.score ?? null)
  const capMeta = scoreTone(capDim?.score ?? null)

  const capSummaryParts: string[] = []
  if (capDim?.comment) capSummaryParts.push(capDim.comment)
  if (extDim?.comment) capSummaryParts.push(`外围：${extDim.comment}`)
  else if (extDim?.score != null) capSummaryParts.push(`外围情绪 ${extDim.score}`)

  const isVetoed =
    debate?.judge?.actionBias === 'veto' ||
    /veto|reject|block|禁入|否决/i.test(analysis?.verdict || '') ||
    (riskDim?.score != null && riskDim.score < 40)
  const isDegraded = Boolean(analysis?.aiDegraded || val?.degraded || (val && !val.passed))
  const isCaution = debate?.judge?.actionBias === 'cautious' || (analysis?.risks.length ?? 0) > 0

  let croLabel = '待验'
  let croTone: BadgeTone = 'neutral'
  if (isVetoed) {
    croLabel = 'VETO 否决'
    croTone = 'danger'
  } else if (isDegraded) {
    croLabel = '风控降级'
    croTone = 'warn'
  } else if (isCaution) {
    croLabel = '红线警戒'
    croTone = 'warn'
  } else if (val?.passed || (analysis && !analysis.aiDegraded)) {
    croLabel = '风控放行'
    croTone = 'success'
  }

  const croSummary =
    debate?.judge?.invalidationCondition ||
    analysis?.risks[0] ||
    riskDim?.comment ||
    val?.summary ||
    (analysis?.aiDegraded ? analysis.reason : '') ||
    '—'

  return [
    {
      id: 'microstructure',
      role: '技术微结构',
      subtitle: techDim ? dimLabelCn(techDim.name) : '量价 / OFI',
      score: techDim?.score ?? null,
      statusLabel: techMeta.label,
      statusTone: techMeta.tone,
      summary: techDim?.comment || '—',
    },
    {
      id: 'catalyst',
      role: '基本面催化',
      subtitle: newsDim ? dimLabelCn(newsDim.name) : '业绩 / 公告',
      score: newsDim?.score ?? null,
      statusLabel: newsMeta.label,
      statusTone: newsMeta.tone,
      summary: newsDim?.comment || '—',
    },
    {
      id: 'capital',
      role: '资金席位',
      subtitle: capDim ? dimLabelCn(capDim.name) : '主力 / 龙虎榜',
      score: capDim?.score ?? null,
      statusLabel: capMeta.label,
      statusTone: capMeta.tone,
      summary: capSummaryParts.join(' · ') || '—',
    },
    {
      id: 'cro_veto',
      role: '首席风控官 Veto',
      subtitle: 'R01–R17 · 证伪红线',
      score: riskDim?.score ?? null,
      statusLabel: croLabel,
      statusTone: croTone,
      summary: croSummary,
    },
  ]
})

function citationFromId(rawId: string, label?: string): DebateCitation {
  const id = rawId.trim()
  const source = id.startsWith('N:')
    ? '情报'
    : id.startsWith('C:')
      ? '案例'
      : id.startsWith('F:lhb_') || id.startsWith('F:capital.')
        ? '资金'
        : '事实包'
  return {
    id,
    label: label || id.replace(/^[A-Z]:/, ''),
    source,
    verified: true,
  }
}

const reportCitations = computed<DebateCitation[]>(() => {
  const seen = new Set<string>()
  const out: DebateCitation[] = []
  const push = (c: DebateCitation) => {
    if (!c.id || seen.has(c.id)) return
    seen.add(c.id)
    out.push(c)
  }

  for (const list of [
    debateBundle.value?.bull?.citations,
    debateBundle.value?.bear?.citations,
    debateBundle.value?.judge?.citations,
  ]) {
    if (list) for (const c of list) push(c)
  }

  for (const card of reportInlineCards.value) {
    if (card.type !== 'evidence_jump') continue
    const items = Array.isArray(card.payload?.items) ? (card.payload.items as Record<string, unknown>[]) : []
    for (const row of items) {
      const id = typeof row.id === 'string' ? row.id.trim() : ''
      const lbl = typeof row.label === 'string' ? row.label.trim() : ''
      if (id) push(citationFromId(id, lbl || undefined))
    }
  }

  const textPool: string[] = []
  if (latestAnalysis.value) {
    textPool.push(...latestAnalysis.value.reasons, ...latestAnalysis.value.risks)
    for (const d of latestAnalysis.value.dimensions) {
      if (d.comment) textPool.push(d.comment)
    }
  }
  const citeRe = /\b([FNC]:[A-Za-z0-9_.-]+)\b/g
  for (const line of textPool) {
    for (const m of line.matchAll(citeRe)) {
      if (m[1]) push(citationFromId(m[1]))
    }
  }
  return out.slice(0, 12)
})

let activeHandle: SseStreamHandle | null = null
let elapsedTimer: ReturnType<typeof setInterval> | null = null
let runStartedAtMs = 0
let queued: { task: AiTask; symbol?: string; context?: string } | null = null
let previousFocusedEl: HTMLElement | null = null

function captureOpenerFocus() {
  const el = document.activeElement
  if (el instanceof HTMLElement && (!drawerRef.value || !drawerRef.value.contains(el))) {
    previousFocusedEl = el
  }
}

function restoreOpenerFocus() {
  const target = previousFocusedEl
  previousFocusedEl = null
  if (target && target.isConnected && typeof target.focus === 'function') {
    target.focus()
  }
}

function requestClose() {
  overlay.close()
  restoreOpenerFocus()
  emit('close')
}

function startElapsedTicker() {
  stopElapsedTicker()
  runStartedAtMs = Date.now()
  elapsedTimer = setInterval(() => {
    if (runStatus.value !== 'running') {
      stopElapsedTicker()
      return
    }
    telemetry.value = {
      ...telemetry.value,
      elapsedMs: Math.max(0, Date.now() - runStartedAtMs),
    }
  }, 250)
}

function stopElapsedTicker() {
  if (elapsedTimer !== null) {
    clearInterval(elapsedTimer)
    elapsedTimer = null
  }
}

function closeActiveHandle() {
  const handle = activeHandle
  activeHandle = null
  if (handle && handle.isActive()) {
    handle.abort()
  }
  stopElapsedTicker()
}

async function loadCheckpoints() {
  checkpointsLoading.value = true
  try {
    checkpoints.value = await listBrainCheckpoints(30)
    checkpointsOffline.value = false
  } catch {
    /* 检查点服务离线时立显结构化离线空态（—），不挂无限骨架 */
    checkpointsOffline.value = true
  } finally {
    checkpointsLoading.value = false
  }
}

function openModelConfig() {
  requestClose()
  window.dispatchEvent(new CustomEvent('nt:open-config'))
}

function buildStreamCallbacks(opts: {
  kind: 'analyze' | 'ask'
  symbol: string
  mode: ComputeMode
  chatEntryId?: string
}): SseEventCallbacks {
  const getChatEntry = () =>
    opts.chatEntryId ? messages.value.find((m) => m.id === opts.chatEntryId) ?? null : null

  return {
    onRunStarted(ev) {
      if (ev.threadId) currentThreadId.value = ev.threadId
      statusNote.value = ev.resumed ? `已从检查点 ${ev.threadId.slice(0, 12)} 续跑` : ''
    },
    onStepUpdate(ev) {
      if (ev.threadId) currentThreadId.value = ev.threadId
      stages.value = applyStepToStages(stages.value, {
        stage: ev.stage,
        agent: ev.agent,
        tool: ev.tool,
        status: ev.status,
        elapsedMs: ev.elapsedMs,
        detail: ev.detail,
      })
    },
    onTokenDelta(ev) {
      if (ev.threadId) currentThreadId.value = ev.threadId
      if (opts.kind === 'ask') {
        const entry = getChatEntry()
        if (entry) {
          entry.text += ev.delta
        }
      } else {
        liveStreamText.value += ev.delta
      }
    },
    onMissingTasks(ev) {
      missingTasks.value = ev.items
    },
    onValidationResult(ev) {
      validationReport.value = ev.report
      const entry = getChatEntry()
      if (entry) entry.validation = ev.report
    },
    onInlineCards(ev) {
      if (opts.kind === 'ask') {
        const entry = getChatEntry()
        if (entry) entry.inlineCards = ev.cards
        else reportInlineCards.value = ev.cards
      } else {
        reportInlineCards.value = ev.cards
      }
    },
    onDone(ev) {
      if (ev.threadId) currentThreadId.value = ev.threadId
      runStatus.value = 'done'
      stopElapsedTicker()
      if (ev.tokenUsage) {
        telemetry.value = ev.tokenUsage
      }
      if (ev.validation) {
        validationReport.value = ev.validation
      }
      missingTasks.value = ev.missingTasks

      const resolvedSymbol = ev.symbol || opts.symbol
      if (ev.analysis) {
        const mapped = mapAnalysisPayload(ev.analysis, resolvedSymbol)
        if (mapped) {
          if (!mapped.decisionId && ev.decisionId != null) {
            mapped.decisionId = String(ev.decisionId)
          }
          latestAnalysis.value = mapped
        }
      }
      if (ev.debate) {
        debateDegraded.value = Boolean(ev.debate.degraded)
        debateBundle.value = mapDebatePayloadToBundle(ev.debate, resolvedSymbol, ev.validation ?? validationReport.value)
      }
      if (opts.kind === 'ask') {
        const entry = getChatEntry()
        const ans = extractAnswerRecord(ev.answer)
        if (entry) {
          entry.streaming = false
          if (ans.answer) entry.text = ans.answer
          else if (!entry.text) {
            entry.text = ans.degraded && ans.reason ? `模型降级：${ans.reason}` : '模型未返回正文。'
          }
          entry.citations = ans.citations
          entry.model = ans.model || (ans.degraded ? '模型降级' : '')
          entry.at = new Date().toISOString()
          entry.threadId = ev.threadId
          if (ev.validation) entry.validation = ev.validation
          if (ev.inlineCards.length) entry.inlineCards = ev.inlineCards
        }
      } else if (ev.inlineCards.length) {
        reportInlineCards.value = ev.inlineCards
      }
      statusNote.value = ''
      void loadCheckpoints()
    },
    onPaused(ev) {
      if (ev.threadId) currentThreadId.value = ev.threadId
      runStatus.value = 'paused'
      stopElapsedTicker()
      stages.value = applyCompletedStages(stages.value, ev.completedStages)
      if (ev.missingTasks.length) missingTasks.value = ev.missingTasks
      const entry = getChatEntry()
      if (entry) entry.streaming = false
      statusNote.value = '研判已暂停并落盘检查点，可随时点击「继续」恢复'
      void loadCheckpoints()
    },
    onAborted(ev) {
      if (ev.threadId) currentThreadId.value = ev.threadId
      runStatus.value = 'aborted'
      stopElapsedTicker()
      stages.value = applyCompletedStages(stages.value, ev.completedStages)
      const entry = getChatEntry()
      if (entry) entry.streaming = false
      statusNote.value = '已中止当前流式研判并释放算力'
      void loadCheckpoints()
    },
    onFailed(ev) {
      if (ev.threadId) currentThreadId.value = ev.threadId
      runStatus.value = 'failed'
      stopElapsedTicker()
      error.value = ev.error || '流式研判失败'
      const entry = getChatEntry()
      if (entry) {
        entry.streaming = false
        if (!entry.text) entry.text = `研判失败：${error.value}`
      }
      void loadCheckpoints()
    },
    onReconnect(info) {
      statusNote.value = `流连接波动，正在第 ${info.attempt} 次断点续连…`
    },
  }
}

async function runAnalyze(customMode?: ComputeMode) {
  if (busy.value) return
  const mode = customMode ?? computeMode.value
  const sym = activeSymbol.value

  closeActiveHandle()
  error.value = ''
  statusNote.value = ''
  currentKind.value = 'analyze'
  currentThreadId.value = ''
  runStatus.value = 'running'
  stages.value = buildInitialStages(mode, 'analyze')
  telemetry.value = emptyTelemetry()
  missingTasks.value = []
  validationReport.value = null
  debateBundle.value = null
  debateDegraded.value = false
  reportInlineCards.value = []
  liveStreamText.value = ''
  startElapsedTicker()

  const handle = streamBrainAnalyze(
    {
      symbol: sym,
      name: taskSymbol.value ? undefined : symbolStore.name || undefined,
      mode,
    },
    {
      throttleMs: SSE_THROTTLE_MS,
      ...buildStreamCallbacks({ kind: 'analyze', symbol: sym, mode }),
    },
  )
  activeHandle = handle
  try {
    await handle.done
  } finally {
    if (activeHandle === handle) activeHandle = null
    if (runStatus.value === 'running') {
      runStatus.value = 'done'
    }
    stopElapsedTicker()
    await drainQueuedTask()
  }
}

async function sendQuestion(custom?: string) {
  const q = (custom ?? question.value).trim()
  if (!q || busy.value) return
  question.value = ''
  error.value = ''
  statusNote.value = ''

  const sym = activeSymbol.value
  const mode = computeMode.value
  const userId = `u-${Date.now()}`
  const aiId = `a-${Date.now() + 1}`

  messages.value.push({ id: userId, role: 'user', text: q })
  messages.value.push({ id: aiId, role: 'ai', text: '', streaming: true })

  closeActiveHandle()
  currentKind.value = 'ask'
  currentThreadId.value = ''
  runStatus.value = 'running'
  stages.value = buildInitialStages(mode, 'ask')
  telemetry.value = emptyTelemetry()
  missingTasks.value = []
  validationReport.value = null
  startElapsedTicker()

  const decisionIdNum =
    latestAnalysis.value && latestAnalysis.value.symbol === sym && latestAnalysis.value.decisionId
      ? Number(latestAnalysis.value.decisionId) || undefined
      : undefined

  const handle = streamBrainAsk(
    {
      ...(decisionIdNum ? { decision_id: decisionIdNum } : {}),
      symbol: sym,
      question: q,
      pane: 'ai-copilot',
      mode,
    },
    {
      throttleMs: SSE_THROTTLE_MS,
      ...buildStreamCallbacks({ kind: 'ask', symbol: sym, mode, chatEntryId: aiId }),
    },
  )
  activeHandle = handle
  try {
    await handle.done
  } finally {
    if (activeHandle === handle) activeHandle = null
    const aiEntry = messages.value.find((m) => m.id === aiId)
    if (aiEntry) aiEntry.streaming = false
    if (runStatus.value === 'running') runStatus.value = 'done'
    stopElapsedTicker()
    await drainQueuedTask()
  }
}

async function handlePause() {
  if (!canPause.value) return
  const tid = currentThreadId.value
  try {
    await pauseBrainCheckpoint(tid)
    statusNote.value = '已发送暂停指令，将在当前阶段落盘检查点…'
  } catch (err) {
    error.value = messageOf(err)
  }
}

async function handleResume(cp?: RunCheckpoint) {
  const tid = cp?.threadId || currentThreadId.value
  if (!tid || busy.value || auth.isViewer()) return
  if (cp?.status === 'aborted' || (!cp && runStatus.value === 'aborted')) return

  const sym = cp?.symbol || activeSymbol.value
  const kind: 'analyze' | 'ask' = cp ? (cp.kind === 'ask' ? 'ask' : 'analyze') : currentKind.value
  const mode: ComputeMode =
    cp?.mode === 'fast' || cp?.mode === 'deep' || cp?.mode === 'standard'
      ? cp.mode
      : computeMode.value

  if (cp?.symbol) taskSymbol.value = cp.symbol
  computeMode.value = mode
  currentKind.value = kind
  currentThreadId.value = tid
  error.value = ''
  statusNote.value = `正在从检查点 ${tid.slice(0, 12)} 恢复…`

  let chatEntryId: string | undefined
  if (kind === 'ask') {
    chatEntryId = `a-resume-${Date.now()}`
    messages.value.push({ id: chatEntryId, role: 'ai', text: '', streaming: true, threadId: tid })
  } else {
    liveStreamText.value = ''
  }

  stages.value = applyCompletedStages(buildInitialStages(mode, kind), cp?.completedStages ?? [])
  if (cp?.missingTasks?.length) missingTasks.value = cp.missingTasks
  runStatus.value = 'running'
  startElapsedTicker()

  const handle = resumeBrainCheckpoint(tid, {
    throttleMs: SSE_THROTTLE_MS,
    ...buildStreamCallbacks({ kind, symbol: sym, mode, chatEntryId }),
  })
  activeHandle = handle
  try {
    await handle.done
  } finally {
    if (activeHandle === handle) activeHandle = null
    if (chatEntryId) {
      const entry = messages.value.find((m) => m.id === chatEntryId)
      if (entry) entry.streaming = false
    }
    if (runStatus.value === 'running') runStatus.value = 'done'
    stopElapsedTicker()
  }
}

function handleStop() {
  if (!canStop.value) return
  const tid = currentThreadId.value
  closeActiveHandle()
  runStatus.value = 'aborted'
  statusNote.value = '已秒停流式研判并释放算力'
  for (const m of messages.value) {
    if (m.streaming) m.streaming = false
  }
  if (tid) {
    void abortBrainCheckpoint(tid)
      .catch(() => {
        /* 流已主动断连，服务端若已结束则忽略 */
      })
      .finally(() => {
        void loadCheckpoints()
      })
  }
}

async function handleRetrySingleMissing(item: SseMissingTask) {
  const tid = currentThreadId.value
  if (!tid || busy.value || auth.isViewer()) return
  retryingTaskId.value = item.id
  error.value = ''
  runStatus.value = 'running'
  startElapsedTicker()

  // rerun=false 时后端只落库重试结果并正常 EOF（零帧），必须关掉 autoReconnect 防止误触发 /resume 整次重跑。
  const handle = retryBrainMissingStream(
    tid,
    { task_id: item.id, tool: item.tool, rerun: false },
    {
      throttleMs: SSE_THROTTLE_MS,
      autoReconnect: false,
      ...buildStreamCallbacks({ kind: currentKind.value, symbol: activeSymbol.value, mode: computeMode.value }),
    },
  )
  activeHandle = handle
  try {
    const term = await handle.done
    if (term?.event === 'failed') {
      toast.error('补数请求失败', `${item.tool}：${term.error}`)
      return
    }
    // 主动拉取最新检查点同步 missingTasks / recovered / retryCount / lastError 状态。
    try {
      const latest = await getBrainCheckpoint(tid)
      missingTasks.value = latest.missingTasks
      telemetry.value = latest.tokenUsage
      stages.value = applyCompletedStages(stages.value, latest.completedStages)
      const updated = latest.missingTasks.find((m) => (item.id && m.id === item.id) || m.tool === item.tool)
      if (updated?.recovered) {
        toast.success('补数成功', `${item.tool} 已补齐，可点击「用补齐数据重算」`)
      } else {
        const why = updated?.lastError || updated?.reason || '数据源仍未返回有效记录'
        toast.warn('补数未成功', `${item.tool}：${why}`)
      }
    } catch (cpErr) {
      error.value = messageOf(cpErr)
      toast.warn('补数状态同步失败', error.value)
    }
  } finally {
    retryingTaskId.value = ''
    if (activeHandle === handle) activeHandle = null
    if (runStatus.value === 'running') runStatus.value = 'done'
    stopElapsedTicker()
    void loadCheckpoints()
  }
}

async function handleRerunWithRecovered() {
  const tid = currentThreadId.value
  if (!tid || busy.value || auth.isViewer()) return

  const kind = currentKind.value
  const sym = activeSymbol.value
  const mode = computeMode.value
  const hasUnrecovered = missingTasks.value.some((m) => !m.recovered)

  retryingTaskId.value = ''
  error.value = ''
  statusNote.value = ''
  if (kind === 'analyze') liveStreamText.value = ''
  runStatus.value = 'running'
  stages.value = buildInitialStages(mode, kind)
  startElapsedTicker()

  let chatEntryId: string | undefined
  if (kind === 'ask') {
    chatEntryId = `a-rerun-${Date.now()}`
    messages.value.push({ id: chatEntryId, role: 'ai', text: '', streaming: true, threadId: tid })
  }

  let finishedCleanly = false
  try {
    // 若所有缺失项已在单点重试中补齐（recovered=true），后端 RetryMissing 会跳过已恢复项且不再重算；
    // 此时直接调 resumeBrainCheckpoint 用最新检查点重算下游阶段。
    if (!hasUnrecovered) {
      const resumeHandle = resumeBrainCheckpoint(tid, {
        throttleMs: SSE_THROTTLE_MS,
        ...buildStreamCallbacks({ kind, symbol: sym, mode, chatEntryId }),
      })
      activeHandle = resumeHandle
      const term = await resumeHandle.done
      finishedCleanly = term?.event === 'done'
      if (finishedCleanly) toast.success('已完成补齐数据重算', sym)
      return
    }

    // 仍有未补齐项：先带 rerun=true 且 autoReconnect=false 执行补数+重算
    const retryHandle = retryBrainMissingStream(
      tid,
      { rerun: true },
      {
        throttleMs: SSE_THROTTLE_MS,
        autoReconnect: false,
        ...buildStreamCallbacks({ kind, symbol: sym, mode, chatEntryId }),
      },
    )
    activeHandle = retryHandle
    const term = await retryHandle.done
    if (term?.event === 'done') {
      finishedCleanly = true
      toast.success('已完成补齐数据重算', sym)
      return
    }
    if (term?.event === 'failed' || term?.event === 'paused' || term?.event === 'aborted') {
      return
    }

    // 后端未发终态帧（EOF）：同步检查点查看是否已有前期单点补齐项可重算
    const latest = await getBrainCheckpoint(tid)
    missingTasks.value = latest.missingTasks
    telemetry.value = latest.tokenUsage
    if (latest.missingTasks.some((m) => m.recovered) && latest.status !== 'aborted') {
      const resumeHandle = resumeBrainCheckpoint(tid, {
        throttleMs: SSE_THROTTLE_MS,
        ...buildStreamCallbacks({ kind, symbol: sym, mode, chatEntryId }),
      })
      activeHandle = resumeHandle
      const resumeTerm = await resumeHandle.done
      finishedCleanly = resumeTerm?.event === 'done'
      if (finishedCleanly) toast.success('已完成补齐数据重算', sym)
    } else {
      toast.warn('未触发重算', '缺失数据源重试均未恢复，暂无新增补齐数据')
    }
  } catch (err) {
    error.value = messageOf(err)
  } finally {
    if (chatEntryId) {
      const entry = messages.value.find((m) => m.id === chatEntryId)
      if (entry) {
        entry.streaming = false
        if (!entry.text && !finishedCleanly) {
          messages.value = messages.value.filter((m) => m.id !== chatEntryId)
        }
      }
    }
    activeHandle = null
    if (runStatus.value === 'running') runStatus.value = 'done'
    stopElapsedTicker()
    void loadCheckpoints()
  }
}

function handleSelectDebateCitation(citation: DebateCitation) {
  const sym = activeSymbol.value
  if (citation.id.startsWith('N:')) {
    getWorkbench()?.openPanel('intel', { symbol: sym, highlight: citation.id })
  } else if (citation.id.startsWith('C:')) {
    getWorkbench()?.openPanel('kb-search', { symbol: sym, query: citation.id })
  } else if (citation.id.startsWith('F:lhb_') || citation.id.startsWith('F:capital.')) {
    f10.openFor(sym, 'chips')
  } else {
    f10.openFor(sym, 'quote')
  }
  window.dispatchEvent(
    new CustomEvent('nt:evidence-jump', {
      detail: { target: citation.source || 'citation', symbol: sym, evidenceId: citation.id, source: 'ai-copilot' },
    }),
  )
}

function handleSelectCitationId(rawId: string) {
  if (!rawId.trim()) return
  handleSelectDebateCitation(citationFromId(rawId))
}

async function handleLaunchCommitteeRole(roleId: 'microstructure' | 'catalyst' | 'capital' | 'cro_veto') {
  if (busy.value) return
  const sym = activeSymbol.value
  if (roleId === 'cro_veto') {
    computeMode.value = 'deep'
    taskLabel.value = '首席风控官 Veto'
    await runAnalyze('deep')
    return
  }
  const promptMap: Record<'microstructure' | 'catalyst' | 'capital', { label: string; prompt: string }> = {
    microstructure: {
      label: '技术微结构',
      prompt: `以「技术微结构」投委视角深度诊断 ${sym}：评估趋势结构、量价配合、OFI/WOBI 订单流失衡、VPIN 毒性分位与假突破风险，列出关键支撑/压力位与事实引用。`,
    },
    catalyst: {
      label: '基本面催化',
      prompt: `以「基本面催化」投委视角深度诊断 ${sym}：核验业绩预告/快报、研报一致预期与目标价空间、近期公告事件催化与 Priced-in 程度，列出事实引用。`,
    },
    capital: {
      label: '资金席位',
      prompt: `以「资金席位」投委视角深度诊断 ${sym}：拆解主力净流入、筹码集中度与套牢盘、龙虎榜机构/游资/量化/拉萨四维席位结构，列出事实引用。`,
    },
  }
  const picked = promptMap[roleId]
  computeMode.value = 'standard'
  taskLabel.value = picked.label
  await sendQuestion(picked.prompt)
}

async function handleExportMarkdown() {
  if (!canExportMarkdown.value) return
  const md = buildCopilotMarkdown({
    symbol: activeSymbol.value,
    symbolName: taskSymbol.value ? '' : symbolStore.name || '',
    mode: computeMode.value,
    threadId: currentThreadId.value,
    analysis: latestAnalysis.value,
    debate: debateBundle.value,
    validation: validationReport.value,
    missingTasks: missingTasks.value,
    telemetry: telemetry.value,
    messages: messages.value,
  })

  try {
    if (navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(md)
    }
  } catch {
    /* 非 HTTPS/受限上下文允许回退到文件下载 */
  }

  try {
    const blob = new Blob([md], { type: 'text/markdown;charset=utf-8' })
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    a.download = `NovaBrain-${activeSymbol.value.replace(/[^A-Za-z0-9._-]/g, '_')}.md`
    document.body.appendChild(a)
    a.click()
    a.remove()
    URL.revokeObjectURL(url)
  } catch {
    /* jsdom 等无 Blob URL 环境静默兜底 */
  }
  toast.success('已导出 Markdown 研判报告', `${activeSymbol.value}（同时已尝试写入剪贴板）`)
}

async function handleLaunchPlaybook(playbook: CopilotPlaybook) {
  if (busy.value) return
  computeMode.value = playbook.recommendedMode
  taskLabel.value = playbook.title
  const holdings = account.positions.map((p) => p.symbol).filter(Boolean)
  await sendQuestion(buildPlaybookPrompt(playbook, activeSymbol.value, holdings))
}

async function handleRerunSession(cp: RunCheckpoint) {
  if (busy.value || auth.isViewer()) return
  if (cp.symbol) taskSymbol.value = cp.symbol
  const mode: ComputeMode =
    cp.mode === 'fast' || cp.mode === 'deep' || cp.mode === 'standard' ? cp.mode : computeMode.value
  computeMode.value = mode
  await runAnalyze(mode)
}

/** 执行一个固定任务：diagnose 走流式研判，其余拼成结构化问题走流式追问。 */
async function runTask(task: AiTask, symbol?: string, context?: string) {
  if (busy.value) {
    queued = { task, symbol, context }
    return
  }
  taskLabel.value = AI_TASK_LABEL[task]
  taskSymbol.value = symbol || ''
  if (task === 'diagnose') {
    await runAnalyze()
  } else {
    const ctx = task === 'mine' && !context ? account.positions.map((p) => p.symbol).join('、') : context
    await sendQuestion(questionOf({ task, symbol: symbol || activeSymbol.value, context: ctx, nonce: 0 }))
  }
}

async function drainQueuedTask() {
  const next = queued
  queued = null
  if (next && !busy.value) {
    await runTask(next.task, next.symbol, next.context)
  }
}

watch(
  () => aiRequest.current?.nonce,
  () => {
    const req = aiRequest.current
    if (req) void runTask(req.task, req.symbol, req.context)
  },
)

watch(
  () => props.open,
  (open, wasOpen) => {
    if (open) {
      captureOpenerFocus()
      overlay.open()
      void loadCheckpoints()
      void nextTick(() => {
        if (props.open && drawerRef.value) {
          drawerRef.value.focus({ preventScroll: true })
        }
      })
    } else {
      overlay.close()
      taskSymbol.value = ''
      taskLabel.value = ''
      if (wasOpen) restoreOpenerFocus()
    }
  },
  { immediate: true },
)

watch(
  () => symbolStore.code,
  () => {
    taskSymbol.value = ''
  },
)

onBeforeUnmount(() => {
  overlay.close()
  closeActiveHandle()
})
</script>

<template>
  <aside
    ref="drawerRef"
    class="ai-drawer"
    :class="{ open: props.open }"
    :style="{ zIndex: overlay.zIndex.value }"
    role="dialog"
    tabindex="-1"
    aria-label="NovaBrain 随行智脑研判抽屉"
    :aria-hidden="!props.open"
  >
    <!-- 单行紧凑标题栏 (36px) -->
    <header class="drawer-head">
      <div class="drawer-head__left">
        <span class="ai-icon" aria-hidden="true">✦</span>
        <h2 class="drawer-title">NovaBrain</h2>
        <NtHint
          text="AI 仅产出评分、理由与证据索引，永不直接下单；价格与仓位由确定性规则计算并过 R01–R17 风控链。独立 SSE 50ms 批刷流式通道，支持随时暂停与 Abort 秒停释放 GPU 算力。"
          placement="bottom"
        />
        <span class="drawer-symbol mono">
          {{ activeSymbol }}<template v-if="!taskSymbol && symbolStore.name"> {{ symbolStore.name }}</template>
        </span>
        <NtBadge v-if="taskLabel" tone="ai">{{ taskLabel }}</NtBadge>
      </div>

      <div class="drawer-head__right">
        <NtButton
          v-if="!auth.isViewer()"
          size="sm"
          variant="primary"
          :loading="busy"
          @click="runAnalyze()"
        >
          深研
        </NtButton>
        <button type="button" class="close-btn" aria-label="关闭随行智脑抽屉" @click="requestClose">
          <NtIcon name="close" :size="14" />
          <span>Esc</span>
        </button>
      </div>
    </header>

    <!-- 紧凑单行顶部控制栏 (34px)：3 档算力 + 暂停/继续/停止 + 未完成(N) 检查点 -->
    <div class="ctrl-bar" role="toolbar" aria-label="算力档位与任务控制">
      <div class="mode-pills" role="radiogroup" aria-label="算力档位">
        <NtTooltip v-for="opt in COMPUTE_MODE_OPTIONS" :key="opt.value" :text="opt.hint" placement="bottom">
          <button
            type="button"
            role="radio"
            class="mode-pill"
            :class="{ 'is-active': computeMode === opt.value }"
            :aria-checked="computeMode === opt.value"
            :disabled="busy"
            @click="computeMode = opt.value"
          >
            {{ opt.label }}
          </button>
        </NtTooltip>
      </div>

      <div class="ctrl-actions">
        <NtTooltip text="暂停当前流并落盘检查点" placement="bottom">
          <button
            type="button"
            class="life-btn"
            :disabled="!canPause"
            aria-label="暂停"
            @click="handlePause"
          >
            <svg class="life-ico" width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" aria-hidden="true">
              <rect x="6" y="5" width="4" height="14" rx="1" />
              <rect x="14" y="5" width="4" height="14" rx="1" />
            </svg>
            <span>暂停</span>
          </button>
        </NtTooltip>

        <NtTooltip text="从当前断点继续执行" placement="bottom">
          <button
            type="button"
            class="life-btn"
            :disabled="!canResume"
            aria-label="继续"
            @click="handleResume()"
          >
            <svg class="life-ico" width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" aria-hidden="true">
              <polygon points="6 4 20 12 6 20 6 4" />
            </svg>
            <span>继续</span>
          </button>
        </NtTooltip>

        <NtTooltip text="立即中止 SSE 请求并释放算力" placement="bottom">
          <button
            type="button"
            class="life-btn life-btn--stop"
            :disabled="!canStop"
            aria-label="停止"
            @click="handleStop"
          >
            <svg class="life-ico" width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" aria-hidden="true">
              <rect x="6" y="6" width="12" height="12" rx="1.5" />
            </svg>
            <span>停止</span>
          </button>
        </NtTooltip>

        <CheckpointDropdown
          :checkpoints="checkpoints"
          :loading="checkpointsLoading"
          :offline="checkpointsOffline"
          :busy="busy"
          :disabled="auth.isViewer()"
          :active-thread-id="currentThreadId"
          @resume="handleResume"
          @refresh="loadCheckpoints"
        />
      </div>
    </div>

    <!-- 常驻多智能体管线轨道 + 4 枚等宽遥测芯片（空闲待命态亦始终呈示） -->
    <div class="telemetry-dock">
      <CopilotTelemetryStrip
        :stages="displayStages"
        :telemetry="telemetry"
        :streaming="busy"
        :idle="isIdlePipeline"
      />
    </div>

    <div class="drawer-body">
      <p v-if="statusNote" class="status-note" aria-live="polite">{{ statusNote }}</p>
      <p v-if="error" class="err-box" role="alert">{{ error }}</p>

      <!-- 主研判报告卡：含单行工具栏（Validator 章 / 缺失项自愈徽章 / 导出 MD）+ 实时流 + 四维 + NtDebatePanel -->
      <section v-if="hasReportSurface" class="report-card" aria-label="智脑研判报告">
        <header class="report-toolbar">
          <div class="report-toolbar__left">
            <strong class="report-sym mono">{{ latestAnalysis?.symbol || activeSymbol }}</strong>
            <span v-if="latestAnalysis" class="report-score mono">
              <template v-if="latestAnalysis.aiDegraded">
                规则 {{ latestAnalysis.ruleScore ?? '—' }}
              </template>
              <template v-else>
                综合
                <strong v-if="latestAnalysis.score !== null">{{ latestAnalysis.score }}</strong>
                <NtMissing v-else label="—" />
              </template>
            </span>
          </div>

          <div class="report-toolbar__right">
            <NtTooltip v-if="validatorPill" :text="validatorPill.tip" placement="bottom">
              <NtBadge :tone="validatorPill.tone">{{ validatorPill.label }}</NtBadge>
            </NtTooltip>

            <MissingTasksPopover
              :items="missingTasks"
              :busy="busy"
              :retrying-id="retryingTaskId"
              :disabled="auth.isViewer() || !currentThreadId"
              @retry-one="handleRetrySingleMissing"
              @rerun-all="handleRerunWithRecovered"
            />

            <NtTooltip text="导出当前研判报告为 Markdown" placement="bottom">
              <button
                type="button"
                class="export-btn"
                :disabled="!canExportMarkdown"
                aria-label="导出 Markdown"
                @click="handleExportMarkdown"
              >
                <span>导出 MD</span>
              </button>
            </NtTooltip>
          </div>
        </header>

        <!-- 实时 SSE token_delta 流式输出缓冲 -->
        <div v-if="liveStreamText && (busy || !latestAnalysis)" class="stream-preview" aria-live="polite">
          <p class="stream-preview__text">{{ liveStreamText }}<span v-if="busy" class="stream-caret" aria-hidden="true" /></p>
        </div>

        <!-- 四席投委会裁决矩阵（技术微结构 / 基本面催化 / 资金席位 / 首席风控官 Veto） -->
        <div v-if="committeeVerdicts.length" class="committee-grid" aria-label="四席投委会裁决">
          <article
            v-for="seat in committeeVerdicts"
            :key="seat.id"
            class="committee-card"
            :class="`committee-card--${seat.id}`"
          >
            <header class="committee-card__head">
              <div class="committee-card__title">
                <span class="committee-card__role">{{ seat.role }}</span>
                <span class="committee-card__sub">{{ seat.subtitle }}</span>
              </div>
              <div class="committee-card__right">
                <strong v-if="seat.score !== null" class="committee-card__score mono">{{ seat.score }}</strong>
                <NtMissing v-else-if="seat.id !== 'cro_veto'" label="—" />
                <NtBadge :tone="seat.statusTone">{{ seat.statusLabel }}</NtBadge>
              </div>
            </header>
            <p class="committee-card__summary">{{ seat.summary }}</p>
          </article>
        </div>

        <!-- 可点击证据溯源胶囊条 -->
        <div v-if="reportCitations.length" class="cite-strip" aria-label="证据引用溯源">
          <span class="cite-strip__label">证据溯源</span>
          <div class="cite-strip__list">
            <button
              v-for="c in reportCitations"
              :key="c.id"
              type="button"
              class="cite-chip mono"
              :title="`点击溯源：${c.source || '事实包'} ${c.id}`"
              @click="handleSelectDebateCitation(c)"
            >
              <span v-if="c.source" class="cite-chip__src">{{ c.source }}</span>
              <span>{{ c.id }}</span>
            </button>
          </div>
        </div>

        <!-- 原始论据与风险明细 -->
        <template v-if="latestAnalysis">
          <ul v-if="latestAnalysis.reasons.length" class="plain-list">
            <li v-for="(r, i) in latestAnalysis.reasons" :key="i">{{ r }}</li>
          </ul>

          <ul v-if="latestAnalysis.risks.length" class="risk-list">
            <li v-for="(r, i) in latestAnalysis.risks" :key="i">{{ r }}</li>
          </ul>

          <div v-if="latestAnalysis.aiDegraded" class="degrade-row">
            <span class="degrade-row__msg">{{ latestAnalysis.reason || '模型未配置或校验降级，已退回规则分' }}</span>
            <button type="button" class="quick-chip" @click="openModelConfig">配置大模型 →</button>
          </div>
        </template>

        <!-- 嵌入红蓝对抗与事前验尸面板（embedded 避免盒子套盒子） -->
        <NtDebatePanel
          v-if="debateBundle || isDebateLoading"
          embedded
          :bull="debateBundle?.bull"
          :bear="debateBundle?.bear"
          :judge="debateBundle?.judge"
          :degraded="debateDegraded"
          :loading="isDebateLoading && !debateBundle"
          @select-citation="handleSelectDebateCitation"
        />
      </section>

      <!-- 安全动态内联动作卡区（报告级） -->
      <section v-if="reportInlineCards.length" class="cards-stack" aria-label="可执行安全建议卡片">
        <InlineActionCard v-for="card in reportInlineCards" :key="card.id" :card="card" />
      </section>

      <!-- 对话与追问流（含流式吐字 + 动态内联卡片） -->
      <div v-if="messages.length" class="chat-stream" aria-label="追问对话流">
        <div v-for="m in messages" :key="m.id" class="msg" :class="`msg--${m.role}`">
          <div v-if="m.role === 'ai' && m.validation" class="msg__head">
            <NtBadge :tone="m.validation.passed && !m.validation.degraded ? 'success' : 'warn'">
              {{ m.validation.passed && !m.validation.degraded ? '数字校验通过' : '降级提示' }}
            </NtBadge>
          </div>
          <p class="msg__text">
            {{ m.text || (m.streaming ? '正在检索事实包并生成回答…' : '—') }}
            <span v-if="m.streaming" class="stream-caret" aria-hidden="true" />
          </p>
          <div v-if="m.citations?.length" class="msg__cites" aria-label="可点击证据引用">
            <button
              v-for="(c, i) in m.citations"
              :key="`${c}-${i}`"
              type="button"
              class="cite-chip mono"
              :title="`点击溯源证据 ${c}`"
              @click="handleSelectCitationId(c)"
            >
              <span>{{ c }}</span>
            </button>
          </div>
          <div v-if="m.inlineCards?.length" class="msg__cards">
            <InlineActionCard v-for="card in m.inlineCards" :key="card.id" :card="card" />
          </div>
          <span v-if="m.model || m.at" class="msg__meta mono">
            {{ m.model || '' }}{{ m.model && m.at ? ' · ' : '' }}{{ m.at ? clock(m.at) : '' }}
          </span>
        </div>
      </div>

      <!-- 专业待命工作区：2×2 机构量化研判剧本速启矩阵 + 紧凑近期会话历史 -->
      <CopilotIdleWorkspace
        v-if="!hasReportSurface && !messages.length && !busy"
        :symbol="activeSymbol"
        :symbol-name="taskSymbol ? '' : symbolStore.name || ''"
        :checkpoints="checkpoints"
        :loading="checkpointsLoading"
        :offline="checkpointsOffline"
        :busy="busy"
        :readonly="auth.isViewer()"
        @launch-playbook="handleLaunchPlaybook"
        @launch-role="handleLaunchCommitteeRole"
        @resume="handleResume"
        @rerun="handleRerunSession"
        @refresh-sessions="loadCheckpoints"
      />

      <!-- 可折叠一句话选股（按需展开，不挤占主研判视口） -->
      <div v-if="showRuleScreen" class="screen-box">
        <RuleScreen />
      </div>
    </div>

    <footer class="drawer-foot">
      <div class="quick-row">
        <button type="button" class="quick-chip" :disabled="busy" @click="runTask('diagnose')">
          诊断这只票
        </button>
        <button type="button" class="quick-chip" :disabled="busy" @click="runTask('mine')">
          和我有关
        </button>
        <button
          type="button"
          class="quick-chip"
          :disabled="busy"
          @click="sendQuestion(`总结 ${activeSymbol} 需要注意的反面异议与证伪风险`)"
        >
          反面异议
        </button>
        <button
          type="button"
          class="quick-chip"
          :class="{ 'is-on': showRuleScreen }"
          @click="showRuleScreen = !showRuleScreen"
        >
          一句话选股
        </button>
      </div>

      <form class="ask-form" @submit.prevent="sendQuestion()">
        <input
          v-model="question"
          type="text"
          class="ask-input"
          :placeholder="`向智脑追问 ${activeSymbol}（SSE 实时流式作答）…`"
          :disabled="busy"
        />
        <NtButton type="submit" size="sm" variant="primary" :loading="busy" :disabled="!question.trim()">
          发送
        </NtButton>
      </form>
    </footer>
  </aside>
</template>

<style scoped>
.ai-drawer {
  position: fixed;
  top: calc(var(--nt-topbar-h, 44px) + 32px);
  right: 0;
  bottom: var(--nt-footer-h, 26px);
  z-index: 80;
  width: clamp(380px, 30vw, 460px);
  max-width: 100vw;
  container-type: inline-size;
  display: flex;
  flex-direction: column;
  background: var(--nt-bg-1);
  border-left: 1px solid var(--nt-border-2);
  box-shadow: var(--nt-edge-light), var(--nt-shadow-depth);
  transform: translateX(104%);
  transition: transform 0.24s var(--nt-ease);
  pointer-events: none;
  outline: none;
}

.ai-drawer.open {
  transform: translateX(0);
  pointer-events: auto;
}

/* 标题栏：严格 36px 紧凑单行 */
.drawer-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  height: 36px;
  min-height: 36px;
  padding: 0 14px;
  background: var(--nt-bg-1);
  border-bottom: 1px solid var(--nt-border-1);
  flex-wrap: nowrap;
}

.drawer-head__left {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  flex-wrap: nowrap;
}

.drawer-head__right {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  flex-shrink: 0;
}

.ai-icon {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 24px;
  height: 24px;
  flex-shrink: 0;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-ai-border);
  background: var(--nt-ai-soft);
  color: var(--nt-ai);
  font-size: var(--nt-fs-caption);
}

.drawer-title {
  margin: 0;
  font-size: var(--nt-fs-panel);
  font-weight: 600;
  line-height: 1.35;
  color: var(--nt-text-1);
  white-space: nowrap;
}

.drawer-symbol {
  font-size: var(--nt-fs-caption);
  color: var(--nt-ai);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.close-btn {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  min-height: 26px;
  padding: 0 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-2);
  background: transparent;
  color: var(--nt-text-2);
  font: 500 var(--nt-fs-micro)/1 var(--nt-font-mono);
  white-space: nowrap;
  flex-shrink: 0;
  cursor: pointer;
  transition:
    border-color var(--nt-transition),
    color var(--nt-transition);
}

.close-btn:hover {
  border-color: var(--nt-accent);
  color: var(--nt-accent);
}

.close-btn:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

/* 顶部单行控制栏：34px 高度 */
.ctrl-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  min-height: 34px;
  padding: 4px 14px;
  border-bottom: 1px solid var(--nt-border-1);
  background: var(--nt-data-bg);
  flex-wrap: nowrap;
}

.telemetry-dock {
  padding: 8px 14px;
  border-bottom: 1px solid var(--nt-border-1);
  background: var(--nt-bg-0);
  flex-shrink: 0;
}

.mode-pills {
  display: inline-flex;
  align-items: center;
  gap: 2px;
  padding: 2px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-bg-0);
  flex-shrink: 0;
}

.mode-pill {
  min-height: 22px;
  padding: 0 8px;
  border: none;
  border-radius: var(--nt-radius-s);
  background: transparent;
  color: var(--nt-text-3);
  font: 500 var(--nt-fs-micro)/1 var(--nt-font-sans);
  white-space: nowrap;
  flex-shrink: 0;
  cursor: pointer;
  transition:
    background var(--nt-transition),
    color var(--nt-transition);
}

.mode-pill:hover:not(:disabled) {
  color: var(--nt-text-1);
}

.mode-pill.is-active {
  background: var(--nt-ai-soft);
  color: var(--nt-ai);
  font-weight: 600;
}

.mode-pill:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}

.mode-pill:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.ctrl-actions {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  flex-wrap: nowrap;
  flex-shrink: 0;
}

.life-btn {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  min-height: 26px;
  padding: 0 7px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-bg-2);
  color: var(--nt-text-2);
  font: 500 var(--nt-fs-micro)/1 var(--nt-font-sans);
  white-space: nowrap;
  flex-shrink: 0;
  cursor: pointer;
  transition:
    border-color var(--nt-transition),
    background var(--nt-transition),
    color var(--nt-transition);
}

.life-btn:hover:not(:disabled) {
  border-color: var(--nt-accent-border);
  background: var(--nt-bg-3);
  color: var(--nt-text-1);
}

.life-btn--stop:hover:not(:disabled) {
  border-color: color-mix(in srgb, var(--nt-danger) 55%, transparent);
  background: var(--nt-danger-soft);
  color: var(--nt-danger);
}

.life-btn:disabled {
  opacity: 0.38;
  cursor: not-allowed;
}

.life-btn:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.life-ico {
  flex-shrink: 0;
}

.drawer-body {
  flex: 1;
  overflow-y: auto;
  padding: 10px 14px;
  background: var(--nt-bg-0);
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.status-note {
  margin: 0;
  padding: 6px 10px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-ai-border);
  background: var(--nt-ai-soft);
  color: var(--nt-ai);
  font-size: var(--nt-fs-micro);
}

.err-box {
  margin: 0;
  padding: 8px 12px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-danger);
  background: var(--nt-danger-soft);
  color: var(--nt-danger);
  font-size: var(--nt-fs-caption);
}

/* 研判报告卡 */
.report-card {
  display: flex;
  flex-direction: column;
  gap: 10px;
  padding: 10px 12px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-bg);
}

.report-toolbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  min-height: 32px;
  padding-bottom: 8px;
  border-bottom: 1px solid var(--nt-border-0);
  flex-wrap: nowrap;
}

.report-toolbar__left {
  display: inline-flex;
  align-items: baseline;
  gap: 8px;
  min-width: 0;
  white-space: nowrap;
}

.report-toolbar__right {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  flex-shrink: 0;
  flex-wrap: nowrap;
}

.report-sym {
  font-size: var(--nt-fs-body);
  color: var(--nt-text-1);
}

.report-score {
  font-size: var(--nt-fs-caption);
  color: var(--nt-accent);
}

.export-btn {
  display: inline-flex;
  align-items: center;
  min-height: 24px;
  padding: 0 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-bg-2);
  color: var(--nt-text-2);
  font: 500 var(--nt-fs-micro)/1 var(--nt-font-sans);
  white-space: nowrap;
  flex-shrink: 0;
  cursor: pointer;
  transition:
    border-color var(--nt-transition),
    color var(--nt-transition);
}

.export-btn:hover:not(:disabled) {
  border-color: var(--nt-accent-border);
  color: var(--nt-accent);
}

.export-btn:disabled {
  opacity: 0.4;
  cursor: not-allowed;
}

.export-btn:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.stream-preview {
  padding: 8px 10px;
  border-radius: var(--nt-radius-s);
  border-left: 2px solid var(--nt-ai);
  background: var(--nt-data-inset);
}

.stream-preview__text {
  margin: 0;
  white-space: pre-wrap;
  font-size: var(--nt-fs-caption);
  line-height: 1.5;
  color: var(--nt-text-1);
}

.stream-caret {
  display: inline-block;
  width: 6px;
  height: 12px;
  margin-left: 3px;
  vertical-align: -1px;
  background: var(--nt-ai);
  border-radius: 1px;
  animation: nt-caret-blink 0.9s steps(2, start) infinite;
}

.committee-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 6px;
}

.committee-card {
  display: flex;
  flex-direction: column;
  gap: 5px;
  padding: 8px 9px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-inset);
  min-width: 0;
}

.committee-card--cro_veto {
  border-color: color-mix(in srgb, var(--nt-warn) 38%, var(--nt-border-1));
}

.committee-card__head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 6px;
  min-width: 0;
}

.committee-card__title {
  display: flex;
  flex-direction: column;
  gap: 1px;
  min-width: 0;
}

.committee-card__role {
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  color: var(--nt-text-1);
  line-height: 1.25;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.committee-card__sub {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.committee-card__right {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  flex-shrink: 0;
}

.committee-card__score {
  font-size: var(--nt-fs-caption);
  font-weight: 700;
  color: var(--nt-text-0);
}

.committee-card__summary {
  margin: 0;
  font-size: var(--nt-fs-micro);
  line-height: 1.45;
  color: var(--nt-text-2);
  word-break: break-word;
}

.cite-strip {
  display: flex;
  flex-direction: column;
  gap: 5px;
  padding: 6px 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
}

.cite-strip__label {
  font-size: var(--nt-fs-micro);
  font-weight: 600;
  color: var(--nt-text-3);
}

.cite-strip__list {
  display: flex;
  flex-wrap: wrap;
  gap: 4px;
}

.cite-chip {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  min-height: 22px;
  padding: 0 7px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-bg-2);
  color: var(--nt-text-2);
  font-size: var(--nt-fs-micro);
  cursor: pointer;
  transition:
    border-color var(--nt-transition),
    background var(--nt-transition),
    color var(--nt-transition);
}

.cite-chip:hover {
  border-color: var(--nt-ai-border);
  background: var(--nt-ai-soft);
  color: var(--nt-ai);
}

.cite-chip:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.cite-chip__src {
  color: var(--nt-text-3);
  font-family: var(--nt-font-sans);
}

.cite-chip:hover .cite-chip__src {
  color: var(--nt-ai);
}

@container (max-width: 440px) {
  .ctrl-bar {
    flex-wrap: wrap;
    row-gap: 6px;
  }

  .ctrl-actions {
    width: 100%;
    justify-content: flex-end;
    flex-wrap: wrap;
  }

  .report-toolbar {
    flex-wrap: wrap;
    row-gap: 6px;
  }
}

@container (max-width: 359px) {
  .committee-grid {
    grid-template-columns: 1fr;
  }
}

.plain-list,
.risk-list {
  margin: 0;
  padding-left: 16px;
  font-size: var(--nt-fs-caption);
  line-height: 1.5;
  color: var(--nt-text-2);
}

.risk-list {
  color: var(--nt-warn);
}

.degrade-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 6px 8px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-warn-soft);
}

.degrade-row__msg {
  font-size: var(--nt-fs-micro);
  color: var(--nt-warn);
}

.cards-stack {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.chat-stream {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.msg {
  padding: 8px 12px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-bg);
  font-size: var(--nt-fs-body);
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.msg--user {
  border-color: var(--nt-accent-border);
  background: var(--nt-accent-soft);
}

.msg--ai {
  border-color: var(--nt-ai-border);
}

.msg__head {
  display: flex;
  align-items: center;
  gap: 6px;
}

.msg__text {
  margin: 0;
  white-space: pre-wrap;
  line-height: 1.5;
  color: var(--nt-text-1);
}

.msg__cites {
  display: flex;
  flex-wrap: wrap;
  gap: 4px;
}

.msg__cards {
  display: flex;
  flex-direction: column;
  gap: 6px;
  padding-top: 4px;
}

.msg__meta {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.screen-box {
  padding: 10px 12px;
  border: 1px solid var(--nt-ai-border);
  border-radius: var(--nt-radius-m);
  background: var(--nt-data-bg);
}

.drawer-foot {
  padding: 8px 14px 10px;
  border-top: 1px solid var(--nt-border-1);
  background: var(--nt-bg-1);
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.quick-row {
  display: flex;
  flex-wrap: nowrap;
  gap: 6px;
  overflow-x: auto;
  scrollbar-width: none;
}

.quick-row::-webkit-scrollbar {
  display: none;
}

.quick-chip {
  min-height: 24px;
  padding: 0 8px;
  border-radius: var(--nt-radius-pill);
  border: 1px solid var(--nt-border-2);
  background: transparent;
  color: var(--nt-text-2);
  font: 500 var(--nt-fs-micro)/1 var(--nt-font-sans);
  white-space: nowrap;
  flex-shrink: 0;
  cursor: pointer;
  transition:
    border-color var(--nt-transition),
    background var(--nt-transition),
    color var(--nt-transition);
}

.quick-chip:hover:not(:disabled),
.quick-chip.is-on {
  border-color: var(--nt-ai);
  background: var(--nt-ai-soft);
  color: var(--nt-ai);
}

.quick-chip:disabled {
  opacity: 0.45;
  cursor: not-allowed;
}

.quick-chip:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.ask-form {
  display: flex;
  align-items: center;
  gap: 8px;
}

.ask-input {
  flex: 1;
  min-width: 0;
  min-height: 32px;
  padding: 6px 10px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-2);
  background: var(--nt-data-inset);
  color: var(--nt-text-1);
  font: inherit;
  font-size: var(--nt-fs-body);
}

.ask-input:focus {
  outline: none;
  border-color: var(--nt-ai);
  box-shadow: 0 0 0 2px var(--nt-focus-ring);
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

@keyframes nt-caret-blink {
  0%,
  100% {
    opacity: 1;
  }
  50% {
    opacity: 0;
  }
}

:global(:root[data-motion='reduced']) .stream-caret,
:global(:root[data-visual-quality='eco']) .stream-caret {
  animation: none;
}
</style>
