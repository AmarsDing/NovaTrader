<script setup lang="ts">
/**
 * NovaBrain 随行智脑研判抽屉（曜石 Obsidian · 真 SSE 流式多智能体版）：
 * - 独立 SSE 客户端（50ms 批刷合并 + AbortController 秒停 + thread_id 断点续连）；
 * - 真实后端 `bull` / `bear` / `judge` / 4 席 `committee_*` 通道渐进流式直达 NtDebatePanel；
 * - 顶部 34px 紧凑控制栏：3 档算力模式 + 暂停/继续/停止（<460px 自动切紧凑图标按钮）+ 未完成(N) 检查点；
 * - 一键上下文挂载条（当前标的 + 4 色联动组 + 持仓/T+1 + 当日信号 + 市场状态机 + pinnedContexts），
 *   受控序列化入后端 pane(≤64)/question(≤500) 上限，配合可见 500 字计数器与 `/` 斜杠快指；
 * - 运行前清空陈旧 latestAnalysis、标的错配提醒横幅、「新会话/清空」重置、done 检查点快照真恢复、
 *   暂停/中止偏置遥测回显、错误条内联重试 / 切极速 7B 重试；
 * - 严守数据诚实纪律：引用按 validationReport.checks 交叉核验，不硬编码 verified: true，不静默回落 600519.SH。
 */
import { computed, nextTick, onBeforeUnmount, reactive, ref, shallowRef, watch } from 'vue'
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
import NtDebatePanel, {
  type DebateBundle,
  type DebateCitation,
  type DebateStreamChannels,
} from '@/display/NtDebatePanel.vue'
import { useAccountStore } from '@/stores/account'
import { AI_TASK_LABEL, questionOf, useAiRequestStore, type AiTask } from '@/stores/ai-request'
import { useAuthStore } from '@/stores/auth'
import { useF10Store } from '@/stores/f10'
import { useRegimeStore } from '@/stores/regime'
import { useSignalsStore } from '@/stores/signals'
import { getFdc3Channel, useSymbolStore } from '@/stores/symbol'
import NtBadge, { type BadgeTone } from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtHint from '@/ui/NtHint.vue'
import NtIcon from '@/ui/NtIcon.vue'
import NtMissing from '@/ui/NtMissing.vue'
import NtTooltip from '@/ui/NtTooltip.vue'
import { getShellBridge } from '@/ui/shell-bridge'
import { useOverlay } from '@/ui/useOverlay'
import { queryFocusableElements } from '@/ui/modal-focus'
import { useToast } from '@/ui/useToast'
import { clock, messageOf, num, phaseName, pick, price, strategyLabel, type RawRecord } from '@/utils/format'
import { withOfflineSettlement } from '@/utils/offline-guard'
import { normalizeCode } from '@/utils/symbol'
import { getWorkbench } from '@/workspace/inject'
import RuleScreen from '@/workspace/cockpit/RuleScreen.vue'
import CheckpointDropdown from './copilot/CheckpointDropdown.vue'
import CopilotIdleWorkspace from './copilot/CopilotIdleWorkspace.vue'
import CopilotTelemetryStrip from './copilot/CopilotTelemetryStrip.vue'
import InlineActionCard from './copilot/InlineActionCard.vue'
import NtAiLabel from '@/ui/NtAiLabel.vue'
import MissingTasksPopover from './copilot/MissingTasksPopover.vue'
import {
  applyCompletedStages,
  applyStepToStages,
  buildCopilotMarkdown,
  buildIdlePipelineStages,
  buildInitialStages,
  buildPlaybookPrompt,
  buildVerifiedCitation,
  COMPUTE_MODE_OPTIONS,
  COPILOT_SLASH_COMMANDS,
  countRunes,
  dimLabelCn,
  emptyDebateStreams,
  emptyTelemetry,
  extractAnswerRecord,
  mapAnalysisPayload,
  mapDebatePayloadToBundle,
  MAX_ASK_QUESTION_RUNES,
  restoreCheckpointSnapshot,
  serializeAskWithContext,
  type ContextAttachmentItem,
  type CopilotChatEntry,
  type CopilotPlaybook,
  type CopilotSlashCommand,
  type PipelineStageItem,
} from './copilot/types'

const SSE_THROTTLE_MS = 50

const props = defineProps<{ open: boolean; workspaceMode?: 'cockpit' | 'dock' }>()
const emit = defineEmits<{ (e: 'close'): void }>()

const auth = useAuthStore()
const symbolStore = useSymbolStore()
const aiRequest = useAiRequestStore()
const account = useAccountStore()
const signalsStore = useSignalsStore()
const regimeStore = useRegimeStore()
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
const lastAskQuestion = ref('')

const stages = ref<PipelineStageItem[]>([])
const telemetry = ref<SseTokenTelemetry>(emptyTelemetry())
const missingTasks = ref<SseMissingTask[]>([])
const retryingTaskId = ref('')
const validationReport = ref<SseValidationReport | null>(null)
const latestAnalysis = ref<Analysis | null>(null)
const debateBundle = ref<DebateBundle | null>(null)
const debateStreams = ref<DebateStreamChannels>(emptyDebateStreams())
const debateDegraded = ref(false)
const activeCommitteeRole = ref('')
const reportInlineCards = ref<SseInlineCard[]>([])
const liveStreamText = ref('')
const messages = ref<CopilotChatEntry[]>([])

const drawerRef = ref<HTMLElement | null>(null)
const askInputRef = ref<HTMLInputElement | null>(null)
const unfinished = checkpointList(() => listBrainCheckpoints(30))
const recent = checkpointList(() => listBrainCheckpoints(5, 'recent'))
const snapshotFailure = ref<{ checkpoint: RunCheckpoint; reason: string } | null>(null)
const loadingSnapshot = shallowRef<{ threadId: string } | null>(null)

/** 任务指定的标的优先于全局当前标的；绝不静默回落 600519.SH。 */
const taskSymbol = ref('')
const taskLabel = ref('')
const sessionSymbol = ref('')
const dismissMismatchFor = ref('')

const activeSymbol = computed(() => {
  const raw = taskSymbol.value || symbolStore.code || ''
  return raw ? normalizeCode(raw) : ''
})
const hasActiveSymbol = computed(() => Boolean(activeSymbol.value))

const symbolMismatch = computed(() => {
  const sess = sessionSymbol.value ? normalizeCode(sessionSymbol.value) : ''
  const cur = symbolStore.code ? normalizeCode(symbolStore.code) : ''
  if (!sess || !cur || sess === cur) return false
  if (dismissMismatchFor.value === `${sess}->${cur}`) return false
  return hasReportSurface.value || messages.value.length > 0
})

/* ---------- 一键上下文挂载条（1-click 开关，未点选时不污染原始问句） ---------- */

const enabledContextIds = ref<Set<string>>(new Set())

function toggleContextId(id: string) {
  const next = new Set(enabledContextIds.value)
  if (next.has(id)) next.delete(id)
  else next.add(id)
  enabledContextIds.value = next
}

const activeLinkGroup = computed(() => symbolStore.getPanelGroup('ai-copilot'))
const activeLinkMeta = computed(() => getFdc3Channel(activeLinkGroup.value))

const activePosition = computed(() => {
  const sym = activeSymbol.value
  if (!sym) return null
  return account.positions.find((p) => normalizeCode(p.symbol) === sym) ?? null
})

const activeSignal = computed(() => {
  const sym = activeSymbol.value
  if (!sym) return null
  return signalsStore.items.find((s) => normalizeCode(s.symbol) === sym) ?? null
})

const contextAttachments = computed<ContextAttachmentItem[]>(() => {
  const list: ContextAttachmentItem[] = []

  // 1. 4 色联动组
  const grp = activeLinkMeta.value
  list.push({
    id: 'ctx-link',
    kind: 'link',
    paneTag: `G:${grp.glyph}`,
    label: `联动${grp.shortLabel}(${grp.glyph})`,
    summary: activeSymbol.value ? `${grp.label} ${activeSymbol.value}` : grp.label,
    enabled: enabledContextIds.value.has('ctx-link'),
  })

  // 2. 持仓 / T+1 锁定状态
  const pos = activePosition.value
  if (pos) {
    const qty = pos.quantity ?? null
    const avail = pos.available ?? null
    const t1Locked = qty !== null && avail !== null ? Math.max(0, qty - avail) : null
    const summaryParts = [
      qty !== null ? `持仓${qty}股` : '持仓中',
      avail !== null ? `可卖${avail}` : '',
      t1Locked !== null && t1Locked > 0 ? `T+1锁${t1Locked}` : '',
      pos.avgCost != null ? `成本${price(pos.avgCost, activeSymbol.value)}` : '',
    ].filter(Boolean)
    list.push({
      id: 'ctx-position',
      kind: 'position',
      paneTag: 'pos',
      label: t1Locked && t1Locked > 0 ? '持仓·T+1' : '持仓',
      summary: summaryParts.join(' '),
      enabled: enabledContextIds.value.has('ctx-position'),
    })
  }

  // 3. 当前标的活跃信号
  const sig = activeSignal.value
  if (sig) {
    const sc = sig.score ?? sig.ruleScore
    list.push({
      id: 'ctx-signal',
      kind: 'signal',
      paneTag: 'sig',
      label: `信号·${strategyLabel(sig.strategy)}`,
      summary: `${strategyLabel(sig.strategy)} ${sig.side === 'sell' ? '卖' : '买'} 分${sc ?? '—'} 入${price(sig.entry, activeSymbol.value)}`,
      enabled: enabledContextIds.value.has('ctx-signal'),
    })
  }

  // 4. 双轴市场状态机 Regime
  if (regimeStore.stage || regimeStore.overlayState || regimeStore.graiZscore !== null) {
    const parts = [
      regimeStore.stage ? phaseName(regimeStore.stage.toUpperCase()) : '',
      regimeStore.overlayState || '',
      regimeStore.graiZscore !== null ? `GRAI ${regimeStore.graiZscore.toFixed(2)}` : '',
    ].filter(Boolean)
    list.push({
      id: 'ctx-regime',
      kind: 'regime',
      paneTag: 'reg',
      label: `状态机·${regimeStore.stage ? phaseName(regimeStore.stage.toUpperCase()) : 'Regime'}`,
      summary: parts.join(' '),
      enabled: enabledContextIds.value.has('ctx-regime'),
    })
  }

  // 5. 跨面板钉选上下文（pinnedContexts 默认生效，可一键移除）
  for (const pin of aiRequest.pinnedContexts) {
    list.push({
      id: `pin:${pin.id}`,
      kind: 'pinned',
      paneTag: `pin:${pin.kind.slice(0, 6)}`,
      label: pin.label,
      summary: pin.summary,
      enabled: true,
      removable: true,
    })
  }

  return list
})

const serializedPreview = computed(() =>
  serializeAskWithContext({
    question: question.value,
    paneBase: 'ai-copilot',
    attachments: contextAttachments.value,
  }),
)

const selectedContexts = computed(() => contextAttachments.value.filter(item => item.enabled).length)
const rawQuestionRunes = computed(() => countRunes(question.value))
const questionOverCap = computed(() => rawQuestionRunes.value > MAX_ASK_QUESTION_RUNES)

/* ---------- `/` 斜杠快指菜单 ---------- */

const slashActiveIdx = ref(0)
const slashMatches = computed<CopilotSlashCommand[]>(() => {
  const q = question.value.trimStart()
  if (!q.startsWith('/')) return []
  const token = q.split(/\s+/)[0].toLowerCase()
  return COPILOT_SLASH_COMMANDS.filter(
    (c) => c.command.startsWith(token) || c.label.includes(token.slice(1)),
  )
})
const slashMenuOpen = computed(() => !busy.value && slashMatches.value.length > 0 && question.value.trimStart().startsWith('/'))

watch(slashMatches, () => {
  slashActiveIdx.value = 0
})

async function executeSlashCommand(cmd: CopilotSlashCommand) {
  question.value = ''
  switch (cmd.action) {
    case 'analyze-deep':
      computeMode.value = 'deep'
      await runAnalyze('deep')
      return
    case 'analyze-fast':
      computeMode.value = 'fast'
      await runAnalyze('fast')
      return
    case 'prompt-veto':
      if (!hasActiveSymbol.value) {
        toast.info('请先选择标的', '选定标的后再执行排雷与 Veto 排查')
        return
      }
      await sendQuestion(`对 ${activeSymbol.value} 执行排雷与 Veto 排查：核验 ST、解禁减持、严重异动空间与逻辑证伪红线。`)
      return
    case 'prompt-chips':
      if (!hasActiveSymbol.value) {
        toast.info('请先选择标的', '选定标的后再执行筹码与席位透视')
        return
      }
      await sendQuestion(`拆解 ${activeSymbol.value} 的主力净流入、筹码分布集中度与四维席位结构。`)
      return
    case 'prompt-risk':
      if (!hasActiveSymbol.value) {
        toast.info('请先选择标的', '选定标的后再执行反面异议核验')
        return
      }
      await sendQuestion(`总结 ${activeSymbol.value} 需要注意的反面异议、事前验尸失败假设与证伪风险。`)
      return
    case 'task-mine':
      await runTask('mine')
      return
    case 'reset':
      resetSession()
      return
  }
}

function onAskKeydown(ev: KeyboardEvent) {
  if (ev.isComposing || !slashMenuOpen.value) return
  if (ev.key === 'ArrowDown') {
    ev.preventDefault()
    slashActiveIdx.value = (slashActiveIdx.value + 1) % slashMatches.value.length
  } else if (ev.key === 'ArrowUp') {
    ev.preventDefault()
    slashActiveIdx.value = (slashActiveIdx.value - 1 + slashMatches.value.length) % slashMatches.value.length
  } else if (ev.key === 'Enter' && !ev.shiftKey) {
    const picked = slashMatches.value[slashActiveIdx.value]
    if (picked) {
      ev.preventDefault()
      void executeSlashCommand(picked)
    }
  } else if (ev.key === 'Escape') {
    ev.preventDefault()
    ev.stopPropagation()
    question.value = ''
  }
}

function onModeKeydown(ev: KeyboardEvent, index: number) {
  if (busy.value) return
  const count = COMPUTE_MODE_OPTIONS.length
  let next: number
  switch (ev.key) {
    case 'ArrowLeft': case 'ArrowUp': next = (index + count - 1) % count; break
    case 'ArrowRight': case 'ArrowDown': next = (index + 1) % count; break
    case 'Home': next = 0; break
    case 'End': next = count - 1; break
    default: return
  }
  ev.preventDefault()
  ev.stopPropagation()
  computeMode.value = COMPUTE_MODE_OPTIONS[next]!.value
  drawerRef.value?.querySelectorAll<HTMLButtonElement>('.mode-pill')[next]?.focus()
}

function onDrawerTab(ev: KeyboardEvent) {
  const root = drawerRef.value
  if (!root || !props.open || ev.defaultPrevented) return
  const items = queryFocusableElements(root)
  const first = items[0]
  const last = items.at(-1)
  if (ev.target === root || ev.target === (ev.shiftKey ? first : last)) {
    ev.preventDefault()
    ;(ev.shiftKey ? last : first)?.focus()
  }
}

/* ---------- 管线 / 生命周期派生状态 ---------- */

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

const hasDebateStream = computed(
  () =>
    Boolean(debateStreams.value.bull || debateStreams.value.bear || debateStreams.value.judge) ||
    Object.values(debateStreams.value.committee ?? {}).some(Boolean),
)

const hasReportSurface = computed(
  () =>
    Boolean(latestAnalysis.value) ||
    Boolean(debateBundle.value) ||
    hasDebateStream.value ||
    Boolean(validationReport.value) ||
    Boolean(liveStreamText.value) ||
    missingTasks.value.length > 0 ||
    reportInlineCards.value.length > 0,
)

const canResetSession = computed(
  () => !busy.value && (hasReportSurface.value || messages.value.length > 0 || Boolean(error.value || statusNote.value || snapshotFailure.value || loadingSnapshot.value)),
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
  committeeRole: string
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
    debate?.judge?.riskVetoTriggered ||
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
      committeeRole: 'TechnicalMicroAnalyst',
      role: '技术微结构',
      subtitle: techDim ? dimLabelCn(techDim.name) : '量价 / OFI',
      score: techDim?.score ?? null,
      statusLabel: techMeta.label,
      statusTone: techMeta.tone,
      summary: techDim?.comment || '—',
    },
    {
      id: 'catalyst',
      committeeRole: 'FundamentalCatalystAnalyst',
      role: '基本面催化',
      subtitle: newsDim ? dimLabelCn(newsDim.name) : '业绩 / 公告',
      score: newsDim?.score ?? null,
      statusLabel: newsMeta.label,
      statusTone: newsMeta.tone,
      summary: newsDim?.comment || '—',
    },
    {
      id: 'capital',
      committeeRole: 'CapitalLHBAnalyst',
      role: '资金席位',
      subtitle: capDim ? dimLabelCn(capDim.name) : '主力 / 龙虎榜',
      score: capDim?.score ?? null,
      statusLabel: capMeta.label,
      statusTone: capMeta.tone,
      summary: capSummaryParts.join(' · ') || '—',
    },
    {
      id: 'cro_veto',
      committeeRole: 'RiskPreMortemOfficer',
      role: '首席风控官 Veto',
      subtitle: 'R01–R17 · 证伪红线',
      score: riskDim?.score ?? null,
      statusLabel: croLabel,
      statusTone: croTone,
      summary: croSummary,
    },
  ]
})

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
      if (id) push(buildVerifiedCitation(id, validationReport.value, lbl || undefined))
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
      if (m[1]) push(buildVerifiedCitation(m[1], validationReport.value))
    }
  }
  return out.slice(0, 12)
})

let activeHandle: SseStreamHandle | null = null
let streamRevision = 0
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
  loadingSnapshot.value = null
  snapshotFailure.value = null
  streamRevision++
  const handle = activeHandle
  activeHandle = null
  if (handle && handle.isActive()) {
    handle.abort()
  }
  stopElapsedTicker()
}

function resetSession() {
  if (busy.value) return
  closeActiveHandle()
  runStatus.value = 'idle'
  currentThreadId.value = ''
  error.value = ''
  statusNote.value = ''
  taskSymbol.value = ''
  taskLabel.value = ''
  sessionSymbol.value = ''
  dismissMismatchFor.value = ''
  stages.value = []
  telemetry.value = emptyTelemetry()
  missingTasks.value = []
  validationReport.value = null
  latestAnalysis.value = null
  debateBundle.value = null
  debateStreams.value = emptyDebateStreams()
  debateDegraded.value = false
  activeCommitteeRole.value = ''
  reportInlineCards.value = []
  liveStreamText.value = ''
  messages.value = []
}

// 每个列表有独立的缓存、加载和错误状态，历史查询失败不能把未完成数改为未知。
function checkpointList(query: () => Promise<RunCheckpoint[]>) {
  const state = reactive({ items: [] as RunCheckpoint[], loading: false, offline: false })
  let revision = 0
  async function load(force: boolean) {
    const current = ++revision
    state.loading = true
    const result = await withOfflineSettlement(query, { fastFailIfOffline: !force })
    if (current !== revision) return
    if (result.ok) state.items = result.data
    state.offline = !result.ok
    state.loading = false
  }
  return { state, load }
}

function loadCheckpoints(force = false) {
  return Promise.all([unfinished.load(force), recent.load(force)])
}

function openModelConfig() {
  requestClose()
  window.dispatchEvent(new CustomEvent('nt:open-config'))
}

function extractPartialTokenUsage(raw: RawRecord | undefined): SseTokenTelemetry | null {
  if (!raw) return null
  const src = (raw.tokenUsage ?? raw.token_usage) as RawRecord | undefined
  if (!src || typeof src !== 'object') return null
  const stageRaw = (src.stageLatencyMs ?? src.stage_latency_ms) as RawRecord | undefined
  const stageLatencyMs: Record<string, number | null> = {}
  if (stageRaw && typeof stageRaw === 'object') {
    for (const [k, v] of Object.entries(stageRaw)) stageLatencyMs[k] = num(v)
  }
  return {
    promptTokens: num(pick(src, 'promptTokens', 'prompt_tokens')),
    completionTokens: num(pick(src, 'completionTokens', 'completion_tokens')),
    totalTokens: num(pick(src, 'totalTokens', 'total_tokens')),
    toolCalls: num(pick(src, 'toolCalls', 'tool_calls')),
    llmCalls: num(pick(src, 'llmCalls', 'llm_calls')),
    elapsedMs: num(pick(src, 'elapsedMs', 'elapsed_ms')),
    stageLatencyMs,
  }
}

async function hydratePartialTelemetry(tid: string) {
  if (!tid) return
  const revision = streamRevision
  const settled = await withOfflineSettlement(() => getBrainCheckpoint(tid), { fastFailIfOffline: false })
  if (revision === streamRevision && settled.ok && settled.data.tokenUsage) {
    telemetry.value = {
      ...telemetry.value,
      ...settled.data.tokenUsage,
      elapsedMs: settled.data.tokenUsage.elapsedMs ?? telemetry.value.elapsedMs,
    }
  }
}

function buildStreamCallbacks(opts: {
  kind: 'analyze' | 'ask'
  symbol: string
  mode: ComputeMode
  chatEntryId?: string
}): SseEventCallbacks {
  const revision = ++streamRevision
  const getChatEntry = () =>
    opts.chatEntryId ? messages.value.find((m) => m.id === opts.chatEntryId) ?? null : null

  return {
    onRunStarted(ev) {
      if (revision !== streamRevision) return
      if (ev.threadId) currentThreadId.value = ev.threadId
      if (ev.symbol) sessionSymbol.value = normalizeCode(ev.symbol)
      statusNote.value = ev.resumed ? `已从检查点 ${ev.threadId.slice(0, 12)} 续跑` : ''
    },
    onStepUpdate(ev) {
      if (revision !== streamRevision) return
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
      if (revision !== streamRevision) return
      if (ev.threadId) currentThreadId.value = ev.threadId
      const ch = (ev.channel || '').toLowerCase()
      if (ch === 'bull' || ch === 'bear' || ch === 'judge') {
        debateStreams.value = {
          ...debateStreams.value,
          [ch]: `${debateStreams.value[ch] || ''}${ev.delta}`,
        }
        return
      }
      if (ch.startsWith('committee_')) {
        debateStreams.value = {
          ...debateStreams.value,
          committee: {
            ...(debateStreams.value.committee ?? {}),
            [ch]: `${debateStreams.value.committee?.[ch] || ''}${ev.delta}`,
          },
        }
        return
      }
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
      if (revision !== streamRevision) return
      missingTasks.value = ev.items
    },
    onValidationResult(ev) {
      if (revision !== streamRevision) return
      validationReport.value = ev.report
      const entry = getChatEntry()
      if (entry) entry.validation = ev.report
    },
    onInlineCards(ev) {
      if (revision !== streamRevision) return
      if (opts.kind === 'ask') {
        const entry = getChatEntry()
        if (entry) entry.inlineCards = ev.cards
        else reportInlineCards.value = ev.cards
      } else {
        reportInlineCards.value = ev.cards
      }
    },
    onDone(ev) {
      if (revision !== streamRevision) return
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
      if (resolvedSymbol) sessionSymbol.value = normalizeCode(resolvedSymbol)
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
      if (revision !== streamRevision) return
      if (ev.threadId) currentThreadId.value = ev.threadId
      runStatus.value = 'paused'
      stopElapsedTicker()
      stages.value = applyCompletedStages(stages.value, ev.completedStages)
      if (ev.missingTasks.length) missingTasks.value = ev.missingTasks
      const partial = extractPartialTokenUsage(ev.raw)
      if (partial) {
        telemetry.value = { ...telemetry.value, ...partial }
      } else if (ev.threadId) {
        void hydratePartialTelemetry(ev.threadId)
      }
      const entry = getChatEntry()
      if (entry) entry.streaming = false
      statusNote.value = '研判已暂停并落盘检查点，可随时点击「继续」恢复'
      void loadCheckpoints()
    },
    onAborted(ev) {
      if (revision !== streamRevision) return
      if (ev.threadId) currentThreadId.value = ev.threadId
      runStatus.value = 'aborted'
      stopElapsedTicker()
      stages.value = applyCompletedStages(stages.value, ev.completedStages)
      const partial = extractPartialTokenUsage(ev.raw)
      if (partial) {
        telemetry.value = { ...telemetry.value, ...partial }
      } else if (ev.threadId) {
        void hydratePartialTelemetry(ev.threadId)
      }
      const entry = getChatEntry()
      if (entry) entry.streaming = false
      statusNote.value = '服务端已确认研判中止'
      void loadCheckpoints()
    },
    onFailed(ev) {
      if (revision !== streamRevision) return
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
      if (revision !== streamRevision) return
      statusNote.value = `流连接波动，正在第 ${info.attempt} 次断点续连…`
    },
  }
}

async function runAnalyze(customMode?: ComputeMode) {
  if (busy.value) return
  const sym = activeSymbol.value
  if (!sym) {
    error.value = '请先在工作台选择标的代码，再发起深度研判'
    return
  }
  const mode = customMode ?? computeMode.value

  closeActiveHandle()
  error.value = ''
  statusNote.value = ''
  currentKind.value = 'analyze'
  currentThreadId.value = ''
  sessionSymbol.value = sym
  dismissMismatchFor.value = ''
  runStatus.value = 'running'
  stages.value = buildInitialStages(mode, 'analyze')
  telemetry.value = emptyTelemetry()
  missingTasks.value = []
  validationReport.value = null
  latestAnalysis.value = null
  debateBundle.value = null
  debateStreams.value = emptyDebateStreams()
  debateDegraded.value = false
  activeCommitteeRole.value = ''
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
    if (activeHandle === handle) {
      activeHandle = null
      if (runStatus.value === 'running') runStatus.value = 'done'
      stopElapsedTicker()
      await drainQueuedTask()
    }
  }
}

async function sendQuestion(custom?: string, overrideMode?: ComputeMode) {
  const raw = (custom ?? question.value).trim()
  if (!raw || busy.value) return
  if (countRunes(raw) > MAX_ASK_QUESTION_RUNES) {
    error.value = '提问超过 500 字，请缩短正文再发送'
    return
  }

  // 斜杠快指拦截（仅当用户在输入框直接提交时）
  if (custom === undefined && raw.startsWith('/')) {
    const exact = COPILOT_SLASH_COMMANDS.find((c) => c.command === raw.split(/\s+/)[0].toLowerCase())
    if (exact) {
      await executeSlashCommand(exact)
      return
    }
  }

  const sym = activeSymbol.value
  const decisionIdNum =
    latestAnalysis.value && latestAnalysis.value.symbol === sym && latestAnalysis.value.decisionId
      ? Number(latestAnalysis.value.decisionId) || undefined
      : undefined

  if (!sym && !decisionIdNum) {
    error.value = '请先在工作台选择标的，再向智脑追问'
    return
  }

  const serialized = serializeAskWithContext({
    question: raw,
    paneBase: 'ai-copilot',
    attachments: contextAttachments.value,
  })
  const finalQuestion = serialized.question
  const finalPane = serialized.pane
  if (serialized.attachedCount < selectedContexts.value) {
    toast.info('上下文超出长度限制', `保留完整正文，已附加 ${serialized.attachedCount}/${selectedContexts.value} 项上下文`)
  }

  question.value = ''
  error.value = ''
  statusNote.value = ''
  lastAskQuestion.value = raw

  const mode = overrideMode ?? computeMode.value
  const userId = `u-${Date.now()}`
  const aiId = `a-${Date.now() + 1}`

  messages.value.push({ id: userId, role: 'user', text: raw })
  messages.value.push({ id: aiId, role: 'ai', text: '', streaming: true })

  closeActiveHandle()
  currentKind.value = 'ask'
  currentThreadId.value = ''
  if (sym) sessionSymbol.value = sym
  dismissMismatchFor.value = ''
  runStatus.value = 'running'
  stages.value = buildInitialStages(mode, 'ask')
  telemetry.value = emptyTelemetry()
  missingTasks.value = []
  validationReport.value = null
  startElapsedTicker()

  const handle = streamBrainAsk(
    {
      ...(decisionIdNum ? { decision_id: decisionIdNum } : {}),
      symbol: sym || undefined,
      question: finalQuestion,
      pane: finalPane,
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
    if (activeHandle === handle) {
      activeHandle = null
      const aiEntry = messages.value.find((m) => m.id === aiId)
      if (aiEntry) aiEntry.streaming = false
      if (runStatus.value === 'running') runStatus.value = 'done'
      stopElapsedTicker()
      await drainQueuedTask()
    }
  }
}

async function handleRetryAfterError(fallbackFast = false) {
  if (busy.value) return
  if (fallbackFast) computeMode.value = 'fast'
  const nextMode: ComputeMode = fallbackFast ? 'fast' : computeMode.value
  if (currentKind.value === 'ask' && lastAskQuestion.value) {
    await sendQuestion(lastAskQuestion.value, nextMode)
    return
  }
  await runAnalyze(nextMode)
}

async function handlePause() {
  if (!canPause.value) return
  const revision = streamRevision
  const tid = currentThreadId.value
  try {
    const cp = await pauseBrainCheckpoint(tid)
    if (revision !== streamRevision || !busy.value) return
    if (cp?.tokenUsage) {
      telemetry.value = {
        ...telemetry.value,
        ...cp.tokenUsage,
        elapsedMs: cp.tokenUsage.elapsedMs ?? telemetry.value.elapsedMs,
      }
    }
    statusNote.value = '已发送暂停指令，将在当前阶段落盘检查点…'
  } catch (err) {
    if (revision === streamRevision && busy.value) error.value = messageOf(err)
  }
}

async function handleResume(cp?: RunCheckpoint) {
  const tid = cp?.threadId || currentThreadId.value
  if (!tid || busy.value || auth.isViewer()) return
  if (cp?.status === 'aborted' || (!cp && runStatus.value === 'aborted')) return
  loadingSnapshot.value = null
  snapshotFailure.value = null

  const sym = cp?.symbol || activeSymbol.value
  const kind: 'analyze' | 'ask' = cp ? (cp.kind === 'ask' ? 'ask' : 'analyze') : currentKind.value
  const mode: ComputeMode =
    cp?.mode === 'fast' || cp?.mode === 'deep' || cp?.mode === 'standard'
      ? cp.mode
      : computeMode.value

  if (cp?.symbol) taskSymbol.value = cp.symbol
  if (sym) sessionSymbol.value = normalizeCode(sym)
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

/** 真正通过 getBrainCheckpoint(threadId) 恢复已完成检查点的结构化研判快照（不重跑 LLM）。 */
async function handleRestoreCheckpoint(cp: RunCheckpoint) {
  if (busy.value || loadingSnapshot.value || !cp.threadId || cp.status !== 'done') return
  const attempt = { threadId: cp.threadId }
  loadingSnapshot.value = attempt
  snapshotFailure.value = null
  error.value = ''
  statusNote.value = ''
  const settled = await withOfflineSettlement(
    () => getBrainCheckpoint(cp.threadId),
    { fastFailIfOffline: false },
  )
  if (attempt !== loadingSnapshot.value || !props.open) return
  loadingSnapshot.value = null
  if (!settled.ok || settled.data.threadId !== cp.threadId || settled.data.status !== 'done') {
    snapshotFailure.value = {
      checkpoint: cp,
      reason: settled.ok ? '检查点状态已变化，请刷新最近会话' : settled.reason || '无法读取检查点快照',
    }
    statusNote.value = ''
    return
  }
  const view = restoreCheckpointSnapshot(settled.data)
  if (view.symbol) {
    taskSymbol.value = view.symbol
    sessionSymbol.value = normalizeCode(view.symbol)
  }
  computeMode.value = view.mode
  currentKind.value = view.kind
  currentThreadId.value = settled.data.threadId
  stages.value = view.stages
  missingTasks.value = view.missingTasks
  telemetry.value = view.telemetry
  validationReport.value = view.validation
  latestAnalysis.value = view.analysis
  debateBundle.value = view.debate
  debateDegraded.value = view.debateDegraded
  debateStreams.value = emptyDebateStreams()
  liveStreamText.value = ''
  if (view.messages.length) {
    messages.value = view.messages
  }
  runStatus.value = 'done'
  statusNote.value = `已恢复历史检查点快照（${view.symbol || '—'} · 零算力消耗）`
}

function handleStop() {
  if (!canStop.value) return
  const tid = currentThreadId.value
  const elapsed = runStartedAtMs > 0 ? Math.max(0, Date.now() - runStartedAtMs) : telemetry.value.elapsedMs
  closeActiveHandle()
  telemetry.value = { ...telemetry.value, elapsedMs: elapsed }
  runStatus.value = 'aborted'
  queued = null
  const revision = streamRevision
  statusNote.value = tid ? '本地已停止接收，等待服务端确认中止' : '本地已停止接收，未取得任务编号，服务端状态未知'
  for (const m of messages.value) {
    if (m.streaming) m.streaming = false
  }
  if (tid) {
    void abortBrainCheckpoint(tid)
      .then((cp) => {
        if (revision !== streamRevision || runStatus.value !== 'aborted') return
        statusNote.value = cp?.threadId === tid && cp.status === 'aborted'
          ? '服务端已确认研判中止'
          : '本地已停止接收，服务端尚未确认中止'
        if (cp?.tokenUsage) {
          telemetry.value = {
            ...telemetry.value,
            ...cp.tokenUsage,
            elapsedMs: cp.tokenUsage.elapsedMs ?? elapsed,
          }
        }
      })
      .catch(() => {
        if (revision === streamRevision && runStatus.value === 'aborted') {
          statusNote.value = '本地已停止接收，中止请求失败，请刷新检查点核实'
        }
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

function openPanelSmart(panelId: string, params?: Record<string, unknown>) {
  const bridgeOpen = getShellBridge().openPanel
  if (bridgeOpen) {
    bridgeOpen(panelId, params)
    return
  }
  getWorkbench()?.openPanel(panelId, params)
}

function handleSelectDebateCitation(citation: DebateCitation) {
  const sym = activeSymbol.value
  if (citation.id.startsWith('N:')) {
    openPanelSmart('intel', { symbol: sym, highlight: citation.id })
  } else if (citation.id.startsWith('C:')) {
    openPanelSmart('kb-search', { symbol: sym, query: citation.id })
  } else if (citation.id.startsWith('F:lhb_') || citation.id.startsWith('F:capital.')) {
    if (sym) f10.openFor(sym, 'chips')
  } else if (sym) {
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
  handleSelectDebateCitation(buildVerifiedCitation(rawId, validationReport.value))
}

function handleSelectCommitteeCard(roleName: string) {
  activeCommitteeRole.value = roleName
}

async function handleLaunchCommitteeRole(roleId: 'microstructure' | 'catalyst' | 'capital' | 'cro_veto') {
  if (busy.value) return
  const sym = activeSymbol.value
  if (!sym) {
    error.value = '请先选定标的再启动投委会研判'
    return
  }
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
    symbol: activeSymbol.value || sessionSymbol.value || '未选标的',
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
    a.download = `NovaBrain-${(activeSymbol.value || 'report').replace(/[^A-Za-z0-9._-]/g, '_')}.md`
    document.body.appendChild(a)
    a.click()
    a.remove()
    URL.revokeObjectURL(url)
  } catch {
    /* jsdom 等无 Blob URL 环境静默兜底 */
  }
  toast.success('已导出 Markdown 研判报告', `${activeSymbol.value || '报告'}（同时已尝试写入剪贴板）`)
}

async function handleLaunchPlaybook(playbook: CopilotPlaybook) {
  if (busy.value) return
  if (!hasActiveSymbol.value) {
    error.value = '请先在工作台选定标的再运行量化剧本'
    return
  }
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

async function handleSyncMismatchAndAnalyze() {
  taskSymbol.value = ''
  dismissMismatchFor.value = ''
  await runAnalyze()
}

function handleKeepCurrentSessionSymbol() {
  if (sessionSymbol.value && symbolStore.code) {
    dismissMismatchFor.value = `${normalizeCode(sessionSymbol.value)}->${normalizeCode(symbolStore.code)}`
  }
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
      loadingSnapshot.value = null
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
    :inert="!props.open"
    @keydown.tab="onDrawerTab"
  >
    <!-- 单行紧凑标题栏 (36px) -->
    <header class="drawer-head">
      <div class="drawer-head__left">
        <span class="ai-icon" aria-hidden="true">✦</span>
        <h2 class="drawer-title">NovaBrain</h2>
        <NtHint
          text="AI 仅产出评分、理由与证据索引，永不直接下单。停止会断开本地接收，取得任务编号后还会向服务端请求中止。按 Esc 退出智脑并回到入口。"
          placement="bottom"
        />
        <span v-if="hasActiveSymbol" class="drawer-symbol mono" :title="!taskSymbol ? symbolStore.name : activeSymbol">{{ activeSymbol }}</span>
        <span v-else class="drawer-symbol drawer-symbol--empty">未选标的</span>
        <span v-if="taskLabel || (!taskSymbol && symbolStore.name)" class="drawer-name" :title="taskLabel || symbolStore.name">
          {{ taskLabel || symbolStore.name }}
        </span>
      </div>

      <div class="drawer-head__right">
        <NtTooltip text="清空当前对话与研判表面，开始新会话" placement="bottom">
          <button
            type="button"
            class="reset-btn"
            :disabled="!canResetSession"
            aria-label="新会话 / 清空"
            @click="resetSession"
          >
            <NtIcon name="plus" :size="16" />
          </button>
        </NtTooltip>
        <NtButton
          v-if="!auth.isViewer()"
          size="sm"
          variant="primary"
          :loading="busy"
          :disabled="!hasActiveSymbol"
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
        <NtTooltip v-for="(opt, index) in COMPUTE_MODE_OPTIONS" :key="opt.value" :text="opt.hint" placement="bottom">
          <button
            type="button"
            role="radio"
            class="mode-pill"
            :class="{ 'is-active': computeMode === opt.value }"
            :aria-checked="computeMode === opt.value"
            :tabindex="computeMode === opt.value ? 0 : -1"
            :disabled="busy"
            @keydown="onModeKeydown($event, index)"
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
            <span class="life-btn__txt">暂停</span>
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
            <span class="life-btn__txt">继续</span>
          </button>
        </NtTooltip>

        <NtTooltip text="停止本地接收，有任务编号时请求服务端中止" placement="bottom">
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
            <span class="life-btn__txt">停止</span>
          </button>
        </NtTooltip>

        <CheckpointDropdown
          :checkpoints="unfinished.state.items"
          :loading="unfinished.state.loading"
          :offline="unfinished.state.offline"
          :busy="busy"
          :disabled="auth.isViewer()"
          :active-thread-id="currentThreadId"
          @resume="handleResume"
          @refresh="loadCheckpoints(true)"
        />
      </div>
    </div>

    <!-- 常驻多智能体管线轨道 + 4 枚等宽遥测芯片 -->
    <div class="telemetry-dock">
      <CopilotTelemetryStrip
        :stages="displayStages"
        :telemetry="telemetry"
        :streaming="busy"
        :idle="isIdlePipeline"
        :run-status="runStatus"
      />
    </div>

    <div class="drawer-body">
      <!-- 标的错配提醒横幅（中途切换工作台标的时提醒，避免张冠李戴） -->
      <div v-if="symbolMismatch" class="mismatch-banner" role="status">
        <span class="mismatch-banner__text">
          当前研判为 <strong class="mono">{{ sessionSymbol }}</strong>，工作台已切换至 <strong class="mono">{{ symbolStore.code }}</strong>
        </span>
        <div class="mismatch-banner__acts">
          <button type="button" class="quick-chip is-on" :disabled="busy" @click="handleSyncMismatchAndAnalyze">
            切换并深研
          </button>
          <button type="button" class="quick-chip" @click="handleKeepCurrentSessionSymbol">
            保留当前
          </button>
        </div>
      </div>

      <p v-if="loadingSnapshot" class="status-note" aria-live="polite">正在加载检查点快照 {{ loadingSnapshot.threadId.slice(0, 12) }}…</p>
      <p v-else-if="statusNote" class="status-note" aria-live="polite">{{ statusNote }}</p>

      <div v-if="snapshotFailure" class="err-box" role="alert">
        <span class="err-box__msg">{{ snapshotFailure.reason }}</span>
        <button type="button" class="err-btn" :disabled="busy" @click="handleRestoreCheckpoint(snapshotFailure.checkpoint)">
          重试查看
        </button>
      </div>
      <div v-else-if="error" class="err-box" role="alert">
        <span class="err-box__msg">{{ error }}</span>
        <div class="err-box__acts">
          <button type="button" class="err-btn" :disabled="busy" @click="handleRetryAfterError(false)">
            重试
          </button>
          <button
            v-if="computeMode !== 'fast'"
            type="button"
            class="err-btn err-btn--fast"
            :disabled="busy"
            @click="handleRetryAfterError(true)"
          >
            切极速 7B 重试
          </button>
        </div>
      </div>

      <!-- 主研判报告卡 -->
      <section v-if="hasReportSurface" class="report-card" aria-label="智脑研判报告">
        <header class="report-toolbar">
          <div class="report-toolbar__left">
            <strong class="report-sym mono">{{ latestAnalysis?.symbol || sessionSymbol || activeSymbol || '—' }}</strong>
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
            <NtAiLabel v-if="latestAnalysis && !latestAnalysis.aiDegraded" :model="latestAnalysis.model" />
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

        <!-- 四席投委会裁决矩阵（点击任意席位可联动钻取 NtDebatePanel 对应席位） -->
        <div v-if="committeeVerdicts.length" class="committee-grid" aria-label="四席投委会裁决">
          <article
            v-for="seat in committeeVerdicts"
            :key="seat.id"
            class="committee-card"
            :class="[`committee-card--${seat.id}`, { 'is-selected': activeCommitteeRole === seat.committeeRole }]"
            role="button"
            tabindex="0"
            @click="handleSelectCommitteeCard(seat.committeeRole)"
            @keydown.enter.prevent="handleSelectCommitteeCard(seat.committeeRole)"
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
              :class="{ 'is-verified': c.verified === true, 'is-failed': c.verified === false }"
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

        <!-- 嵌入红蓝对抗与事前验尸面板（支持渐进流式 bull/bear/judge/committee 通道与四席钻取） -->
        <NtDebatePanel
          v-if="debateBundle || hasDebateStream || isDebateLoading"
          embedded
          :bull="debateBundle?.bull"
          :bear="debateBundle?.bear"
          :judge="debateBundle?.judge"
          :committee="debateBundle?.committee"
          :streaming-channels="debateStreams"
          :streaming="busy"
          :active-committee-role="activeCommitteeRole"
          :degraded="debateDegraded"
          :loading="isDebateLoading && !debateBundle && !hasDebateStream"
          @select-citation="handleSelectDebateCitation"
          @select-committee-role="(role) => (activeCommitteeRole = role)"
        />
      </section>

      <!-- 安全动态内联动作卡区（报告级） -->
      <section v-if="reportInlineCards.length" class="cards-stack" aria-label="可执行安全建议卡片">
        <InlineActionCard
          v-for="card in reportInlineCards"
          :key="card.id"
          :card="card"
          :workspace-mode="props.workspaceMode"
        />
      </section>

      <!-- 对话与追问流 -->
      <div v-if="messages.length" class="chat-stream" aria-label="追问对话流">
        <div v-for="m in messages" :key="m.id" class="msg" :class="`msg--${m.role}`">
          <div v-if="m.role === 'ai'" class="msg__head">
            <NtAiLabel />
            <NtBadge v-if="m.validation" :tone="m.validation.passed && !m.validation.degraded ? 'success' : 'warn'">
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
            <InlineActionCard
              v-for="card in m.inlineCards"
              :key="card.id"
              :card="card"
              :workspace-mode="props.workspaceMode"
            />
          </div>
          <span v-if="m.model || m.at" class="msg__meta mono">
            {{ m.model || '' }}{{ m.model && m.at ? ' · ' : '' }}{{ m.at ? clock(m.at) : '' }}
          </span>
        </div>
      </div>

      <!-- 专业待命工作区 -->
      <CopilotIdleWorkspace
        v-if="!hasReportSurface && !messages.length && !busy"
        :symbol="activeSymbol"
        :symbol-name="taskSymbol ? '' : symbolStore.name || ''"
        :checkpoints="recent.state.items"
        :loading="recent.state.loading"
        :offline="recent.state.offline"
        :busy="busy || Boolean(loadingSnapshot)"
        :readonly="auth.isViewer()"
        @launch-playbook="handleLaunchPlaybook"
        @launch-role="handleLaunchCommitteeRole"
        @resume="handleResume"
        @rerun="handleRerunSession"
        @restore="handleRestoreCheckpoint"
        @refresh-sessions="loadCheckpoints(true)"
      />

      <!-- 可折叠一句话选股 -->
      <div v-if="showRuleScreen" class="screen-box">
        <RuleScreen />
      </div>
    </div>

    <footer class="drawer-foot">
      <!-- 1-click 上下文挂载条 -->
      <div class="ctx-bar" role="toolbar" aria-label="一键上下文挂载">
        <span class="ctx-bar__tag mono">{{ activeSymbol || '未选标的' }}</span>
        <button
          v-for="item in contextAttachments"
          :key="item.id"
          type="button"
          class="ctx-chip"
          :class="{ 'is-on': item.enabled, 'is-pinned': item.kind === 'pinned' }"
          :aria-pressed="item.enabled"
          :title="item.summary"
          @click="item.removable ? aiRequest.unpinContext(item.id.slice(4)) : toggleContextId(item.id)"
        >
          <span>{{ item.label }}</span>
          <span v-if="item.removable" class="ctx-chip__x" aria-hidden="true">×</span>
        </button>
      </div>

      <div class="quick-row">
        <button type="button" class="quick-chip" :disabled="busy || !hasActiveSymbol" @click="runTask('diagnose')">
          诊断这只票
        </button>
        <button type="button" class="quick-chip" :disabled="busy" @click="runTask('mine')">
          和我有关
        </button>
        <button
          type="button"
          class="quick-chip"
          :disabled="busy || !hasActiveSymbol"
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

      <div class="ask-wrap">
        <!-- `/` 斜杠快指浮层 -->
        <ul v-if="slashMenuOpen" class="slash-menu" role="listbox" aria-label="斜杠快捷指令">
          <li
            v-for="(cmd, idx) in slashMatches"
            :key="cmd.command"
            class="slash-item"
            :class="{ 'is-active': idx === slashActiveIdx }"
            role="option"
            :aria-selected="idx === slashActiveIdx"
            @mousedown.prevent="executeSlashCommand(cmd)"
          >
            <strong class="slash-item__cmd mono">{{ cmd.command }}</strong>
            <span class="slash-item__label">{{ cmd.label }}</span>
            <span class="slash-item__hint">{{ cmd.hint }}</span>
          </li>
        </ul>

        <div v-if="selectedContexts && question.trim()" class="context-count mono" role="status">
          上下文 {{ serializedPreview.attachedCount }}/{{ selectedContexts }}
          <template v-if="serializedPreview.attachedCount < selectedContexts"> · 超限部分不发送</template>
        </div>
        <form class="ask-form" @submit.prevent="sendQuestion()">
          <input
            ref="askInputRef"
            v-model="question"
            type="text"
            class="ask-input"
            aria-label="向智脑提问"
            :placeholder="hasActiveSymbol ? `向智脑追问 ${activeSymbol}（输入 / 呼出快指）…` : '先选定标的，或输入 /clear /mine …'"
            :disabled="busy"
            @keydown="onAskKeydown"
          />
          <span
            class="rune-counter mono"
            :class="{ 'is-warn': rawQuestionRunes >= 420 && !questionOverCap, 'is-over': questionOverCap }"
            title="正文优先，剩余字数用于附加完整上下文"
          >
            {{ rawQuestionRunes }}/{{ MAX_ASK_QUESTION_RUNES }}
          </span>
          <NtButton
            type="submit"
            size="sm"
            variant="primary"
            :loading="busy"
            :disabled="!question.trim() || questionOverCap"
          >
            发送
          </NtButton>
        </form>
      </div>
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
  flex: none;
  font-size: var(--nt-fs-caption);
  color: var(--nt-ai);
  white-space: nowrap;
}

.drawer-name {
  min-width: 0;
  font-size: var(--nt-fs-caption);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.drawer-symbol--empty {
  color: var(--nt-text-3);
}

.reset-btn,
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
  font: 500 var(--nt-fs-micro)/1 var(--nt-font-sans);
  white-space: nowrap;
  flex-shrink: 0;
  cursor: pointer;
}

.close-btn {
  font-family: var(--nt-font-mono);
}

.reset-btn:hover:not(:disabled),
.close-btn:hover {
  border-color: var(--nt-accent);
  color: var(--nt-accent);
}

.reset-btn:disabled {
  opacity: 0.4;
  cursor: not-allowed;
}

.reset-btn:focus-visible,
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

/* <460px 时生命周期按钮自动收成紧凑图标按钮，防止控制栏挤压换行 */
@container (max-width: 460px) {
  .life-btn {
    padding: 0 6px;
  }

  .life-btn__txt {
    position: absolute;
    width: 1px;
    height: 1px;
    overflow: hidden;
    clip-path: inset(50%);
    white-space: nowrap;
  }
}

.drawer-body {
  overscroll-behavior: contain;
  flex: 1;
  overflow-y: auto;
  padding: 10px 14px;
  background: var(--nt-bg-0);
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.mismatch-banner {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  flex-wrap: wrap;
  padding: 6px 10px;
  border-radius: var(--nt-radius-s);
  border: 1px solid color-mix(in srgb, var(--nt-warn) 50%, var(--nt-border-1));
  background: var(--nt-warn-soft);
  color: var(--nt-warn);
  font-size: var(--nt-fs-micro);
}

.mismatch-banner__acts {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  flex-shrink: 0;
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
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  flex-wrap: wrap;
  margin: 0;
  padding: 8px 12px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-danger);
  background: var(--nt-danger-soft);
  color: var(--nt-danger);
  font-size: var(--nt-fs-caption);
}

.err-box__msg {
  flex: 1 1 auto;
  min-width: 0;
}

.err-box__acts {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  flex-shrink: 0;
}

.err-btn {
  min-height: 22px;
  padding: 0 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid color-mix(in srgb, var(--nt-danger) 55%, var(--nt-border-1));
  background: var(--nt-bg-1);
  color: var(--nt-danger);
  font: 500 var(--nt-fs-micro)/1 var(--nt-font-sans);
  cursor: pointer;
}

.err-btn--fast {
  border-color: var(--nt-ai-border);
  color: var(--nt-ai);
}

.err-btn:disabled {
  opacity: 0.45;
  cursor: not-allowed;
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
  cursor: pointer;
}

.committee-card.is-selected {
  border-color: var(--nt-ai-border);
  background: var(--nt-bg-2);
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
}

.cite-chip.is-verified {
  border-color: color-mix(in srgb, var(--nt-success) 45%, var(--nt-border-1));
}

.cite-chip.is-failed {
  border-color: color-mix(in srgb, var(--nt-danger) 50%, var(--nt-border-1));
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

@container (max-width: 420px) {
  .ai-icon { display: none; }
  .drawer-head, .ctrl-bar { padding-inline: 8px; gap: 4px; }
  .drawer-head__left, .drawer-head__right, .ctrl-actions { gap: 4px; }
  .mode-pill, .life-btn, .reset-btn, .close-btn { padding-inline: 4px; }
}

@container (max-width: 335px) {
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
  gap: 6px;
}

/* 1-click 上下文挂载条 */
.ctx-bar {
  display: flex;
  align-items: center;
  gap: 4px;
  overflow-x: auto;
  scrollbar-width: none;
  flex-wrap: nowrap;
  min-height: 24px;
}

.ctx-bar::-webkit-scrollbar {
  display: none;
}

.ctx-bar__tag {
  flex-shrink: 0;
  padding: 2px 6px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-data-inset);
  border: 1px solid var(--nt-border-0);
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  white-space: nowrap;
}

.ctx-chip {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  min-height: 22px;
  padding: 0 7px;
  border-radius: var(--nt-radius-pill);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-inset);
  color: var(--nt-text-3);
  font: 500 var(--nt-fs-micro)/1 var(--nt-font-sans);
  white-space: nowrap;
  flex-shrink: 0;
  cursor: pointer;
}

.ctx-chip:hover {
  border-color: var(--nt-accent-border);
  color: var(--nt-text-1);
}

.ctx-chip.is-on {
  border-color: var(--nt-ai-border);
  background: var(--nt-ai-soft);
  color: var(--nt-ai);
}

.ctx-chip.is-pinned {
  border-color: var(--nt-accent-border);
  background: var(--nt-accent-soft);
  color: var(--nt-accent);
}

.ctx-chip__x {
  font-weight: 700;
  opacity: 0.8;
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

.ask-wrap {
  position: relative;
}

.slash-menu {
  position: absolute;
  left: 0;
  right: 0;
  bottom: calc(100% + 6px);
  z-index: 20;
  margin: 0;
  padding: 4px;
  list-style: none;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-overlay-border);
  background: var(--nt-overlay-bg);
  -webkit-backdrop-filter: var(--nt-overlay-filter);
  backdrop-filter: var(--nt-overlay-filter);
  box-shadow: var(--nt-shadow-depth);
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.slash-item {
  display: flex;
  align-items: baseline;
  gap: 8px;
  padding: 5px 8px;
  border-radius: var(--nt-radius-s);
  cursor: pointer;
  font-size: var(--nt-fs-micro);
}

.slash-item.is-active,
.slash-item:hover {
  background: var(--nt-ai-soft);
}

.slash-item__cmd {
  color: var(--nt-ai);
  font-weight: 600;
  flex-shrink: 0;
}

.slash-item__label {
  color: var(--nt-text-1);
  font-weight: 600;
  flex-shrink: 0;
}

.slash-item__hint {
  color: var(--nt-text-3);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.ask-form {
  display: flex;
  align-items: center;
  gap: 6px;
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

.context-count {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
  margin-bottom: 4px;
}

.rune-counter {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  white-space: nowrap;
  flex-shrink: 0;
}

.rune-counter.is-warn {
  color: var(--nt-warn);
}

.rune-counter.is-over {
  color: var(--nt-danger);
  font-weight: 600;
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
