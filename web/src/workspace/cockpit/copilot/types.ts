/**
 * AiCopilotDrawer 纯函数转换与共享类型（严守「没取到 ≠ 0」数据纪律）：
 * - 统一归一化 SSE 终态帧中的 analysis / debate / validation / telemetry；
 * - 诚实交叉核验引用状态（禁止硬编码 verified: true，禁止编造 85/55/30 或 100-disagreement）；
 * - 支持上下文胶囊序列化（受控 64 rune pane / 500 rune question 上限）、斜杠指令与 done 检查点快照恢复；
 * - 组装管线阶段圆点列表（fast / standard / deep / ask）；
 * - 生成可一键导出的结构化 Markdown 研判报告。
 */
import { AI_DISCLOSURE } from '@/ui/NtAiLabel.vue'
import type { Analysis, DimensionScore } from '@/api/brain'
import type {
  ComputeMode,
  RunCheckpoint,
  SseCompletedStage,
  SseInlineCard,
  SseMissingTask,
  SseTokenTelemetry,
  SseValidationReport,
} from '@/api/sse-client'
import type {
  DebateBundle,
  DebateCitation,
  DebateCommitteeOpinion,
  DebateJudgeReport,
  DebateSideReport,
  DebateStreamChannels,
} from '@/display/NtDebatePanel.vue'
import type { IconName } from '@/ui/icons'
import { asList, num, pick, type RawRecord } from '@/utils/format'

export type StageDotStatus = 'pending' | 'running' | 'done' | 'degraded' | 'failed' | 'skipped'

export const MAX_ASK_QUESTION_RUNES = 500
export const MAX_ASK_PANE_RUNES = 64

export interface PipelineStageItem {
  id: string
  label: string
  status: StageDotStatus
  agent: string
  tool: string
  elapsedMs: number | null
  detail: string
}

export interface CopilotPlaybook {
  id: 'premarket-audit' | 'leader-chips' | 'macro-causal' | 'intraday-drop'
  title: string
  summary: string
  badge: string
  icon: IconName
  tone: 'warn' | 'up' | 'ai' | 'danger'
  recommendedMode: ComputeMode
}

export const QUANT_PLAYBOOKS: ReadonlyArray<CopilotPlaybook> = [
  {
    id: 'premarket-audit',
    title: '盘前排雷与异动诊断',
    summary: 'ST/解禁/减持/严重异动空间与 Veto 排查',
    badge: 'Veto · R01-R17',
    icon: 'shield',
    tone: 'warn',
    recommendedMode: 'standard',
  },
  {
    id: 'leader-chips',
    title: '龙头筹码与四维席位透视',
    summary: '机构/游资/量化/拉萨四维席位与换手承接',
    badge: '席位 · 筹码',
    icon: 'signal',
    tone: 'up',
    recommendedMode: 'standard',
  },
  {
    id: 'macro-causal',
    title: '宏观事件 3 跳因果推演',
    summary: '外围 GRAI、政策 Diff 与 1–3 跳传导 CAR',
    badge: '3跳图谱 · GRAI',
    icon: 'globe',
    tone: 'ai',
    recommendedMode: 'deep',
  },
  {
    id: 'intraday-drop',
    title: '持仓 30s 急跌根因定性',
    summary: '区分指数误杀、龙头炸板传导或独立派发',
    badge: '30s三路定性',
    icon: 'warning',
    tone: 'danger',
    recommendedMode: 'fast',
  },
]

export interface CopilotSlashCommand {
  command: string
  label: string
  hint: string
  action: 'analyze-deep' | 'analyze-fast' | 'prompt-veto' | 'prompt-chips' | 'prompt-risk' | 'task-mine' | 'reset'
}

export const COPILOT_SLASH_COMMANDS: ReadonlyArray<CopilotSlashCommand> = [
  { command: '/deep', label: '深度红蓝对抗', hint: '切换深度辩论并执行四维+对抗深研', action: 'analyze-deep' },
  { command: '/fast', label: '极速 7B 快筛', hint: '切换 7B 极速模式快速初筛当前标的', action: 'analyze-fast' },
  { command: '/veto', label: '排雷与 Veto 排查', hint: '核验 ST/解禁/减持/异动停牌与证伪红线', action: 'prompt-veto' },
  { command: '/chips', label: '筹码与席位透视', hint: '拆解主力净流入、筹码峰与四维席位', action: 'prompt-chips' },
  { command: '/risk', label: '反面异议与证伪位', hint: '聚焦空方事前验尸与退出红线', action: 'prompt-risk' },
  { command: '/mine', label: '今日持仓关联', hint: '汇总持仓与关注池异动及高优风险', action: 'task-mine' },
  { command: '/clear', label: '新会话 / 清空', hint: '清空当前对话流与研判报告表面', action: 'reset' },
]

export interface ContextAttachmentItem {
  id: string
  kind: 'link' | 'position' | 'signal' | 'regime' | 'pinned'
  paneTag: string
  label: string
  summary: string
  enabled: boolean
  removable?: boolean
}

export function countRunes(text: string): number {
  return Array.from(text || '').length
}

export function sliceRunes(text: string, max: number): string {
  if (max <= 0 || !text) return ''
  return Array.from(text).slice(0, max).join('')
}

/**
 * 将已勾选的上下文胶囊安全序列化到后端现有 `pane`（≤64 rune）与 `question`（≤500 rune）字段中：
 * - 未启用任何额外附件时保持原始 `paneBase` 与 `question` 原封不动；
 * - 启用附件时优先保留用户问题正文，将上下文前缀按剩余 rune 配额压缩拼入，严格不超后端上限。
 */
export function serializeAskWithContext(input: {
  question: string
  paneBase?: string
  attachments: ReadonlyArray<ContextAttachmentItem>
  maxQuestionRunes?: number
  maxPaneRunes?: number
}): { question: string; pane: string; attachedCount: number } {
  const maxQ = input.maxQuestionRunes ?? MAX_ASK_QUESTION_RUNES
  const maxPane = input.maxPaneRunes ?? MAX_ASK_PANE_RUNES
  const basePane = (input.paneBase || 'ai-copilot').trim() || 'ai-copilot'
  const rawQuestion = (input.question || '').trim()
  const active = input.attachments.filter((item) => item.enabled)

  if (!active.length) {
    return {
      question: sliceRunes(rawQuestion, maxQ),
      pane: sliceRunes(basePane, maxPane),
      attachedCount: 0,
    }
  }

  const paneTags = active.map((a) => a.paneTag.trim()).filter(Boolean)
  const pane = sliceRunes([basePane, ...new Set(paneTags)].join('|'), maxPane)

  const qRunes = countRunes(rawQuestion)
  if (qRunes >= maxQ) {
    return { question: sliceRunes(rawQuestion, maxQ), pane, attachedCount: active.length }
  }

  const ctxParts = active
    .map((a) => `${a.label}:${a.summary}`.trim())
    .filter(Boolean)
  if (!ctxParts.length) {
    return { question: rawQuestion, pane, attachedCount: active.length }
  }

  const wrapperOverhead = countRunes('[上下文]  | ')
  const budgetForCtx = maxQ - qRunes - wrapperOverhead
  if (budgetForCtx <= 8) {
    return { question: rawQuestion, pane, attachedCount: active.length }
  }

  const ctxBody = sliceRunes(ctxParts.join('；'), budgetForCtx)
  const combined = `[上下文] ${ctxBody} | ${rawQuestion}`
  return {
    question: sliceRunes(combined, maxQ),
    pane,
    attachedCount: active.length,
  }
}

export function buildPlaybookPrompt(
  playbook: CopilotPlaybook,
  symbol: string,
  holdings: string[] = [],
): string {
  const sym = symbol.trim()
  const target = sym || '当前关注标的'
  const holdText = holdings.length ? `（当前持仓：${holdings.slice(0, 6).join('、')}）` : ''
  switch (playbook.id) {
    case 'premarket-audit':
      return `对 ${target} 执行盘前排雷与异动诊断：逐项核验 ST/立案问询、解禁减持、配股/红利税暗礁、10日+100%/30日+200% 严重异动停牌剩余空间与竞价微结构异常，列出硬排雷 Veto 项与证伪红线。`
    case 'leader-chips':
      return `对 ${target} 执行龙头筹码与四维席位透视：判定板块内位阶（空间龙/换手龙/中军/跟风），拆解龙虎榜机构/游资/量化/拉萨四维席位结构、预期差 gap_surprise 与高位死亡换手风险。`
    case 'macro-causal':
      return `围绕 ${target} 开展宏观事件 3 跳因果推演：结合当前外围 GRAI 风险偏好、跨资产背离与政策语义 Diff，输出 1–3 跳行业因果传导路径、Priced-in 折价及历史同类事件 T+1/T+5/T+20 CAR 参考。`
    case 'intraday-drop':
      return `对 ${target}${holdText} 执行持仓 30s 急跌根因三路定性：区分大盘指数误杀、板块龙头炸板传递熵传导、或个股独立派发（OFI 翻负 / VPIN 飙升 / BOCPD 变点），并给出五态退出机处置建议与止损红线。`
  }
}

/** 空闲待命态常驻展示的机构多智能体管线轨道（7 Analysts → Bull/Bear Debate → Dexter Validator → Judge）。 */
export function buildIdlePipelineStages(mode: ComputeMode = 'standard'): PipelineStageItem[] {
  const modeHint = computeModeLabel(mode)
  return [
    {
      id: 'analysts',
      label: '7路分析师',
      status: 'pending',
      agent: 'multi_analysts',
      tool: 'facts.pack',
      elapsedMs: null,
      detail: `技术/消息/资金/外围/微结构/席位/事件 · ${modeHint}待命`,
    },
    {
      id: 'debate',
      label: '多空辩论',
      status: 'pending',
      agent: 'bull_bear_debate',
      tool: 'debate.r1_r2',
      elapsedMs: null,
      detail: 'Bull 多头逻辑 vs Bear 事前验尸两轮对抗 · 待命',
    },
    {
      id: 'validator',
      label: 'Dexter验真',
      status: 'pending',
      agent: 'dexter_validator',
      tool: 'validator.deterministic',
      elapsedMs: null,
      detail: '确定性数值与涨跌停笼子零幻觉校验 · 待命',
    },
    {
      id: 'judge',
      label: '综合裁决',
      status: 'pending',
      agent: 'judge',
      tool: 'judge.redline',
      elapsedMs: null,
      detail: '裁决结论、证伪红线与安全预填卡（永不自动下单）· 待命',
    },
  ]
}

export interface CopilotChatEntry {
  id: string
  role: 'user' | 'ai'
  text: string
  streaming?: boolean
  citations?: string[]
  model?: string
  at?: string
  threadId?: string
  validation?: SseValidationReport | null
  inlineCards?: SseInlineCard[]
}

export const COMPUTE_MODE_OPTIONS: ReadonlyArray<{
  value: ComputeMode
  label: string
  hint: string
}> = [
  { value: 'fast', label: '极速 7B', hint: '7B 小模型极速单通（约 3s），适合盘中快速初筛' },
  { value: 'standard', label: '标准四维', hint: '技术面/消息面/资金面/外围并行四维研判 + 确定性自验证' },
  { value: 'deep', label: '深度辩论', hint: '标准四维 + 两轮多空红蓝对抗事前验尸 + 逻辑证伪红线' },
]

export const DIM_LABEL_CN: Record<string, string> = {
  technical: '技术面',
  news: '消息面',
  capital: '资金面',
  external: '外围情绪',
}

export const STAGE_LABEL_CN: Record<string, string> = {
  facts: '事实采集',
  context: '上下文',
  fast_analyze: '极速7B',
  dimension: '四维分析',
  dim_technical: '技术面',
  dim_news: '消息面',
  dim_capital: '资金面',
  dim_external: '外围情绪',
  synthesis: '综合研判',
  debate: '红蓝对抗',
  debate_r1_bull: 'R1多头',
  debate_r1_bear: 'R1验尸',
  debate_r2_bull: 'R2多头',
  debate_r2_bear: 'R2验尸',
  debate_judge: '裁决官',
  ask: '证据作答',
  validator: '数字验真',
  inline_cards: '动作卡片',
}

export const COMMITTEE_ROLE_LABEL_CN: Record<string, string> = {
  TechnicalMicroAnalyst: '技术微观结构官',
  FundamentalCatalystAnalyst: '基本面与催化官',
  CapitalLHBAnalyst: '资金与龙虎榜席位官',
  RiskPreMortemOfficer: '首席风控与事前验尸官',
}

export function dimLabelCn(name: string): string {
  return DIM_LABEL_CN[name.toLowerCase()] || name || '—'
}

export function stageLabelCn(stage: string): string {
  return STAGE_LABEL_CN[stage] || stage || '—'
}

export function computeModeLabel(mode: string): string {
  if (mode === 'fast') return '极速 7B'
  if (mode === 'deep') return '深度辩论'
  if (mode === 'standard' || mode === 'std') return '标准四维'
  return mode || '—'
}

export function normalizeStageStatus(raw: string): StageDotStatus {
  const s = (raw || '').toLowerCase()
  if (s === 'running' || s === 'in_progress') return 'running'
  if (s === 'ok' || s === 'done' || s === 'completed') return 'done'
  if (s === 'degraded' || s === 'warn') return 'degraded'
  if (s === 'failed' || s === 'error') return 'failed'
  if (s === 'skipped') return 'skipped'
  return 'pending'
}

/** 按运行模式初始化有序管线阶段，供顶部实时进度圆点条展示。 */
export function buildInitialStages(mode: ComputeMode, kind: 'analyze' | 'ask'): PipelineStageItem[] {
  const ids =
    kind === 'ask'
      ? ['context', 'ask', 'validator', 'inline_cards']
      : mode === 'fast'
        ? ['facts', 'fast_analyze', 'validator', 'inline_cards']
        : mode === 'deep'
          ? ['facts', 'dimension', 'synthesis', 'debate', 'validator', 'inline_cards']
          : ['facts', 'dimension', 'synthesis', 'validator', 'inline_cards']

  return ids.map((id) => ({
    id,
    label: stageLabelCn(id),
    status: 'pending',
    agent: '',
    tool: '',
    elapsedMs: null,
    detail: '',
  }))
}

/** 将细粒度子阶段（如 dim_technical / debate_r1_bull / committee_*）折叠映射到主轨道阶段，保留明细。 */
export function applyStepToStages(
  list: PipelineStageItem[],
  step: {
    stage: string
    agent: string
    tool: string
    status: string
    elapsedMs: number | null
    detail: string
  },
): PipelineStageItem[] {
  const mappedId = step.stage.startsWith('dim_')
    ? 'dimension'
    : step.stage.startsWith('debate_') || step.stage.startsWith('committee_')
      ? 'debate'
      : step.stage

  const nextStatus = normalizeStageStatus(step.status)
  const copy = list.map((item) => ({ ...item }))
  const idx = copy.findIndex((item) => item.id === mappedId)

  if (idx === -1) {
    copy.push({
      id: mappedId,
      label: stageLabelCn(mappedId),
      status: nextStatus,
      agent: step.agent,
      tool: step.tool,
      elapsedMs: step.elapsedMs,
      detail: step.detail,
    })
    return copy
  }

  const target = copy[idx]
  const isSubStage = mappedId !== step.stage
  if (isSubStage) {
    if (target.status === 'pending' || target.status === 'running') {
      target.status = nextStatus === 'failed' ? 'degraded' : 'running'
    }
    target.detail = step.detail || `${stageLabelCn(step.stage)} · ${step.status}`
    if (step.agent) target.agent = step.agent
    if (step.tool) target.tool = step.tool
    return copy
  }

  target.status = nextStatus
  if (step.agent) target.agent = step.agent
  if (step.tool) target.tool = step.tool
  if (step.elapsedMs !== null) target.elapsedMs = step.elapsedMs
  if (step.detail) target.detail = step.detail
  return copy
}

export function applyCompletedStages(
  list: PipelineStageItem[],
  completed: SseCompletedStage[],
): PipelineStageItem[] {
  return completed.reduce(
    (acc, item) =>
      applyStepToStages(acc, {
        stage: item.stage,
        agent: item.agent,
        tool: item.tool,
        status: item.status,
        elapsedMs: item.elapsedMs,
        detail: '',
      }),
    list,
  )
}

function asRecord(v: unknown): RawRecord {
  return v && typeof v === 'object' && !Array.isArray(v) ? (v as RawRecord) : {}
}

function extractDimComment(raw: RawRecord): string {
  const direct = pick<string>(raw, 'comment', 'reason', 'text')
  if (direct) return direct
  if (Array.isArray(raw.reasons) && raw.reasons.length) {
    return (raw.reasons as unknown[])
      .map((item) => {
        if (typeof item === 'string') return item
        if (item && typeof item === 'object') {
          return pick<string>(item as RawRecord, 'text', 'reason', 'comment') || ''
        }
        return ''
      })
      .filter(Boolean)
      .join('；')
  }
  return ''
}

/** 将 SSE done 事件中的原始 analysis 结构归一为前端 Analysis 视图模型。 */
export function mapAnalysisPayload(raw: RawRecord | null, fallbackSymbol: string): Analysis | null {
  if (!raw || !Object.keys(raw).length) return null
  const symbol = pick<string>(raw, 'symbol', 'code') || fallbackSymbol
  const name = pick<string>(raw, 'name', 'stockName', 'stock_name') || ''
  const decisionRaw = pick(raw, 'decisionId', 'decision_id')
  const decisionId = decisionRaw != null && String(decisionRaw).trim() ? String(decisionRaw).trim() : ''
  const dimsRaw = Array.isArray(raw.dims) ? raw.dims : Array.isArray(raw.dimensions) ? raw.dimensions : []
  const dimensions: DimensionScore[] = (dimsRaw as RawRecord[]).map((row) => ({
    name: pick<string>(row, 'dim', 'name', 'dimension') || '',
    score: num(pick(row, 'score')),
    comment: extractDimComment(row),
  }))

  const summary = pick<string>(raw, 'summary') || ''
  const reasonsFromList = Array.isArray(raw.reasons) ? raw.reasons.map(String).filter(Boolean) : []
  const reasons = reasonsFromList.length ? reasonsFromList : summary ? [summary] : []
  const risks = Array.isArray(raw.risks)
    ? raw.risks.map(String).filter(Boolean)
    : dimensions.flatMap((_, idx) => {
        const dRaw = (dimsRaw as RawRecord[])[idx]
        return Array.isArray(dRaw?.risks) ? (dRaw.risks as unknown[]).map(String).filter(Boolean) : []
      })

  const modelFromDims = (dimsRaw as RawRecord[])
    .map((d) => pick<string>(d, 'model') || '')
    .filter(Boolean)
  const model =
    pick<string>(raw, 'model', 'modelName', 'model_name') ||
    [...new Set(modelFromDims)].join(', ')

  return {
    decisionId,
    symbol,
    name,
    score: num(pick(raw, 'composite', 'score', 'compositeScore', 'composite_score', 'weighted')),
    ruleScore: num(pick(raw, 'ruleScore', 'rule_score')),
    aiDegraded: Boolean(raw.degraded || raw.aiDegraded || raw.ai_degraded || raw.discarded),
    reason: pick<string>(raw, 'reason') || '',
    verdict: pick<string>(raw, 'verdict', 'phase', 'advice', 'action') || '',
    dimensions,
    reasons,
    risks,
    generatedAt: pick<string>(raw, 'generatedAt', 'generated_at', 'asOf', 'as_of') || '',
    model,
  }
}

/**
 * 诚实核验单条证据编号：
 * - 绝不硬编码 verified: true；
 * - 若 validationReport 缺失或 checks 为空 → verified: undefined（未校验）；
 * - 若有失败检查项显式提及该证据 ID，或 evidence_grounding 检查失败 → verified: false；
 * - 若有通过检查项覆盖证据/数值且整体验证通过无降级 → verified: true；否则 undefined。
 */
export function resolveCitationVerified(
  id: string,
  validation?: SseValidationReport | null,
): boolean | undefined {
  if (!validation || !Array.isArray(validation.checks) || validation.checks.length === 0) {
    return undefined
  }
  const needle = id.trim()
  if (!needle) return undefined

  for (const chk of validation.checks) {
    const mentions =
      chk.claim.includes(needle) ||
      chk.field.includes(needle) ||
      chk.expected.includes(needle) ||
      chk.message.includes(needle)
    if (!chk.passed && (mentions || chk.kind === 'evidence_grounding')) {
      return false
    }
  }

  for (const chk of validation.checks) {
    const mentions =
      chk.claim.includes(needle) ||
      chk.field.includes(needle) ||
      chk.expected.includes(needle) ||
      chk.message.includes(needle)
    if (chk.passed && mentions) {
      return true
    }
  }

  if (validation.passed && !validation.degraded && validation.checks.some((c) => c.passed)) {
    return true
  }
  return undefined
}

export function buildVerifiedCitation(
  rawId: string,
  validation?: SseValidationReport | null,
  label?: string,
): DebateCitation {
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
    verified: resolveCitationVerified(id, validation),
  }
}

function toCitations(ids: unknown, validation?: SseValidationReport | null): DebateCitation[] {
  if (!Array.isArray(ids)) return []
  const seen = new Set<string>()
  const out: DebateCitation[] = []
  for (const item of ids) {
    const id = String(item ?? '').trim()
    if (!id || seen.has(id)) continue
    seen.add(id)
    out.push(buildVerifiedCitation(id, validation))
  }
  return out
}

function extractInvalidationPrice(redline: string): number | null {
  if (!redline) return null
  const m = redline.match(/(?:跌破|破位|止损|低于|下破|红线)[^\d]{0,6}(\d+(?:\.\d{1,3})?)\s*(?:元)?/)
  if (!m) return null
  const parsed = Number(m[1])
  return Number.isFinite(parsed) && parsed > 0 ? parsed : null
}

function highestSeverityOf(rows: RawRecord[]): string | null {
  const rank: Record<string, number> = { high: 3, medium: 2, low: 1 }
  let best = ''
  let bestRank = 0
  for (const row of rows) {
    const sev = (pick<string>(row, 'severity') || '').toLowerCase()
    const r = rank[sev] ?? 0
    if (r > bestRank) {
      bestRank = r
      best = sev
    }
  }
  return best || null
}

function mapCommitteeOpinions(
  rows: RawRecord[],
  validation?: SseValidationReport | null,
): DebateCommitteeOpinion[] {
  return rows
    .map((row): DebateCommitteeOpinion | null => {
      const role = pick<string>(row, 'role') || ''
      if (!role) return null
      const vote = (pick<string>(row, 'vote') || '').toLowerCase()
      const conviction = num(pick(row, 'conviction'))
      const thesis = pick<string>(row, 'thesis') || ''
      const failureMode = pick<string>(row, 'failureMode', 'failure_mode') || ''
      const trigger = pick<string>(row, 'trigger') || ''
      const severity = (pick<string>(row, 'severity') || '').toLowerCase()
      const round = num(pick(row, 'round'))
      const evIds = Array.isArray(row.evidence) ? row.evidence : []
      return {
        role,
        label: COMMITTEE_ROLE_LABEL_CN[role] || role,
        vote: vote || 'neutral',
        conviction,
        riskVeto: Boolean(row.riskVeto ?? row.risk_veto),
        thesis,
        ...(failureMode ? { failureMode } : {}),
        ...(trigger ? { trigger } : {}),
        ...(severity ? { severity } : {}),
        citations: toCitations(evIds, validation),
        round,
        degraded: Boolean(row.degraded),
      }
    })
    .filter((item): item is DebateCommitteeOpinion => item !== null)
}

/**
 * 将后端 SSE done.debate 载荷诚实映射为 NtDebatePanel 消费的 DebateBundle：
 * - 严禁编造 85/55/30 空方风险权重，空方仅在后端提供真实数值 confidence 时展示，否则置 null 并透传原始 severity；
 * - 严禁编造 `100 - disagreementScore` 裁决信念，仅展示真实 conviction（缺省 null → '—'）与真实 disagreementScore；
 * - 所有引用按 validationReport.checks 诚实核验，绝不硬编码 verified: true。
 */
export function mapDebatePayloadToBundle(
  raw: RawRecord | null,
  symbol: string,
  validation?: SseValidationReport | null,
): DebateBundle | null {
  if (!raw || !Object.keys(raw).length) return null

  const bullRows = asList<RawRecord>(raw, 'bullThesis', 'bull_thesis')
  const bearRows = asList<RawRecord>(raw, 'bearPreMortem', 'bear_premortem')
  const committeeRows = asList<RawRecord>(raw, 'committee')
  const redline = pick<string>(raw, 'invalidationRedline', 'invalidation_redline') || ''
  const judgeSummary = pick<string>(raw, 'judgeSummary', 'judge_summary') || ''
  const disagreement = num(pick(raw, 'disagreementScore', 'disagreement_score'))
  const explicitConviction = num(pick(raw, 'conviction', 'judgeConviction', 'judge_conviction'))
  const riskVetoTriggered = Boolean(raw.riskVetoTriggered ?? raw.risk_veto_triggered)
  const riskVetoReasons = Array.isArray(raw.riskVetoReasons ?? raw.risk_veto_reasons)
    ? ((raw.riskVetoReasons ?? raw.risk_veto_reasons) as unknown[]).map(String).filter(Boolean)
    : []

  if (!bullRows.length && !bearRows.length && !committeeRows.length && !judgeSummary && !redline) {
    return null
  }

  let bull: DebateSideReport | null = null
  if (bullRows.length) {
    const confs = bullRows.map((r) => num(r.confidence)).filter((v): v is number => v !== null)
    const avgConf = confs.length ? Math.round(confs.reduce((a, b) => a + b, 0) / confs.length) : null
    const allEv = bullRows.flatMap((r) => (Array.isArray(r.evidence) ? r.evidence : []))
    bull = {
      thesis: pick<string>(bullRows[0], 'point') || '—',
      points: bullRows
        .slice(1)
        .map((r) => {
          const roundTag = num(r.round) != null ? `[R${num(r.round)}] ` : ''
          return `${roundTag}${pick<string>(r, 'point') || ''}`.trim()
        })
        .filter(Boolean),
      confidence: avgConf,
      citations: toCitations(allEv, validation),
    }
  }

  let bear: DebateSideReport | null = null
  if (bearRows.length) {
    const realConfs = bearRows.map((r) => num(r.confidence)).filter((v): v is number => v !== null)
    const avgConf = realConfs.length ? Math.round(realConfs.reduce((a, b) => a + b, 0) / realConfs.length) : null
    const allEv = bearRows.flatMap((r) => (Array.isArray(r.evidence) ? r.evidence : []))
    const first = bearRows[0]
    const firstMode = pick<string>(first, 'failureMode', 'failure_mode') || ''
    const firstTrig = pick<string>(first, 'trigger') || ''
    bear = {
      thesis: firstTrig ? `${firstMode}（触发：${firstTrig}）` : firstMode || '—',
      points: bearRows
        .slice(1)
        .map((r) => {
          const mode = pick<string>(r, 'failureMode', 'failure_mode') || ''
          const trig = pick<string>(r, 'trigger') || ''
          const sev = (pick<string>(r, 'severity') || '').toUpperCase()
          const prefix = sev ? `[${sev}] ` : ''
          return `${prefix}${mode}${trig ? ` · 触发：${trig}` : ''}`.trim()
        })
        .filter(Boolean),
      confidence: avgConf,
      severity: highestSeverityOf(bearRows),
      citations: toCitations(allEv, validation),
    }
  }

  let judge: DebateJudgeReport | null = null
  if (judgeSummary || redline || disagreement !== null || riskVetoTriggered) {
    const actionBias = riskVetoTriggered
      ? 'veto'
      : disagreement === null
        ? 'neutral'
        : disagreement >= 65
          ? 'cautious'
          : disagreement <= 30
            ? 'bullish'
            : 'neutral'
    const verdict = riskVetoTriggered
      ? '首席风控官 VETO 否决'
      : disagreement !== null
        ? disagreement >= 65
          ? `分歧偏高 (${Math.round(disagreement)}) · 谨慎`
          : disagreement <= 30
            ? `共识较强 (分歧 ${Math.round(disagreement)})`
            : `多空拉锯 (分歧 ${Math.round(disagreement)})`
        : '综合裁决'
    judge = {
      verdict,
      summary: judgeSummary || '—',
      conviction: explicitConviction,
      disagreementScore: disagreement,
      actionBias,
      invalidationPrice: extractInvalidationPrice(redline),
      invalidationCondition: redline,
      riskVetoTriggered,
      riskVetoReasons,
      symbol,
      validatorPassed: validation ? validation.passed && !validation.degraded : null,
      validatorNote: validation?.summary || '',
      citations: toCitations(raw.judgeEvidence ?? raw.judge_evidence, validation),
    }
  }

  const committee = mapCommitteeOpinions(committeeRows, validation)
  return { bull, bear, judge, ...(committee.length ? { committee } : {}) }
}

export function emptyDebateStreams(): DebateStreamChannels {
  return { bull: '', bear: '', judge: '', committee: {} }
}

export interface RestoredCheckpointView {
  symbol: string
  mode: ComputeMode
  kind: 'analyze' | 'ask'
  analysis: Analysis | null
  debate: DebateBundle | null
  debateDegraded: boolean
  validation: SseValidationReport | null
  stages: PipelineStageItem[]
  missingTasks: SseMissingTask[]
  telemetry: SseTokenTelemetry
  messages: CopilotChatEntry[]
}

/** 从 `getBrainCheckpoint(threadId)` 的真实持久化记录恢复完整研判快照（不重新消耗 LLM 算力）。 */
export function restoreCheckpointSnapshot(cp: RunCheckpoint): RestoredCheckpointView {
  const mode: ComputeMode =
    cp.mode === 'fast' || cp.mode === 'deep' || cp.mode === 'standard' ? cp.mode : 'standard'
  const kind: 'analyze' | 'ask' = cp.kind === 'ask' ? 'ask' : 'analyze'
  const stages = applyCompletedStages(buildInitialStages(mode, kind), cp.completedStages)

  const stageByName = new Map<string, SseCompletedStage>()
  for (const st of cp.completedStages) {
    stageByName.set(st.stage, st)
  }

  const valStage = stageByName.get('validator')
  let validation: SseValidationReport | null = null
  if (valStage || cp.validatorChecks.length) {
    const out = asRecord(valStage?.output)
    const failedCount =
      num(pick(out, 'failed_count', 'failedCount')) ??
      cp.validatorChecks.filter((c) => !c.passed).length
    const passed =
      typeof out.passed === 'boolean'
        ? out.passed
        : cp.validatorChecks.every((c) => c.passed)
    const degraded = valStage?.status === 'degraded' || !passed
    validation = {
      passed,
      degraded,
      repairAttempted: false,
      repairSucceeded: false,
      checks: cp.validatorChecks,
      failedCount,
      summary: passed && !degraded ? `检查点快照校验通过（${cp.validatorChecks.length} 项）` : `检查点快照含 ${failedCount} 项未通过`,
    }
  }

  let analysis: Analysis | null = null
  const fastOut = asRecord(stageByName.get('fast_analyze')?.output)
  const dimOut = asRecord(stageByName.get('dimension')?.output)
  const rawAnalysis =
    (fastOut.analysis && typeof fastOut.analysis === 'object' ? (fastOut.analysis as RawRecord) : null) ??
    (dimOut.analysis && typeof dimOut.analysis === 'object' ? (dimOut.analysis as RawRecord) : null)
  if (rawAnalysis) {
    const synthOut = asRecord(stageByName.get('synthesis')?.output)
    const merged: RawRecord = {
      ...rawAnalysis,
      ...(typeof synthOut.summary === 'string' && synthOut.summary ? { summary: synthOut.summary } : {}),
    }
    analysis = mapAnalysisPayload(merged, cp.symbol)
  }

  let debate: DebateBundle | null = null
  let debateDegraded = false
  const debOut = asRecord(stageByName.get('debate')?.output)
  if (debOut.debate && typeof debOut.debate === 'object') {
    const rawDeb = debOut.debate as RawRecord
    debateDegraded = Boolean(rawDeb.degraded)
    debate = mapDebatePayloadToBundle(rawDeb, cp.symbol, validation)
  }

  const messages: CopilotChatEntry[] = []
  if (kind === 'ask') {
    const reqMeta = asRecord(cp.requestMeta)
    const askQuestion = pick<string>(reqMeta, 'question') || ''
    if (askQuestion) {
      messages.push({
        id: `cp-u-${cp.threadId}`,
        role: 'user',
        text: askQuestion,
        threadId: cp.threadId,
      })
    }
    const askOut = asRecord(stageByName.get('ask')?.output)
    if (Object.keys(askOut).length) {
      const ans = extractAnswerRecord(askOut)
      messages.push({
        id: `cp-a-${cp.threadId}`,
        role: 'ai',
        text: ans.answer || (ans.degraded && ans.reason ? `模型降级：${ans.reason}` : '—'),
        citations: ans.citations,
        model: ans.model || (ans.degraded ? '模型降级' : ''),
        at: cp.updatedAt || cp.createdAt,
        threadId: cp.threadId,
        validation,
      })
    }
  }

  return {
    symbol: cp.symbol,
    mode,
    kind,
    analysis,
    debate,
    debateDegraded,
    validation,
    stages,
    missingTasks: cp.missingTasks,
    telemetry: cp.tokenUsage,
    messages,
  }
}

export function formatElapsedMs(ms: number | null): string | null {
  if (ms === null || !Number.isFinite(ms)) return null
  if (ms < 1000) return `${Math.round(ms)}ms`
  return `${(ms / 1000).toFixed(1)}s`
}

export function formatTokenCount(count: number | null): string | null {
  if (count === null || !Number.isFinite(count)) return null
  if (count >= 10_000) return `${(count / 1000).toFixed(1)}k`
  return String(Math.round(count))
}

export function emptyTelemetry(): SseTokenTelemetry {
  return {
    promptTokens: null,
    completionTokens: null,
    totalTokens: null,
    toolCalls: null,
    llmCalls: null,
    elapsedMs: null,
    stageLatencyMs: {},
  }
}

export interface MarkdownExportInput {
  symbol: string
  symbolName?: string
  mode: ComputeMode
  threadId?: string
  analysis: Analysis | null
  debate: DebateBundle | null
  validation: SseValidationReport | null
  missingTasks: SseMissingTask[]
  telemetry: SseTokenTelemetry
  messages: CopilotChatEntry[]
}

/** 生成一键导出的 Markdown 研判报告。 */
export function buildCopilotMarkdown(input: MarkdownExportInput): string {
  const lines: string[] = []
  const title = input.symbolName ? `${input.symbol} ${input.symbolName}` : input.symbol
  lines.push(`# NovaBrain 智脑研判报告 · ${title}`)
  lines.push('')
  lines.push(`- **算力模式**: ${computeModeLabel(input.mode)}`)
  lines.push(`- **内容标识**: ${AI_DISCLOSURE}`)
  if (input.threadId) lines.push(`- **检查点 ID**: \`${input.threadId}\``)
  lines.push(`- **导出时间**: ${new Date().toISOString()}`)
  if (input.validation) {
    const vTag = input.validation.passed && !input.validation.degraded ? '数字校验通过' : '降级提示'
    lines.push(`- **Validator 自验证**: ${vTag}${input.validation.summary ? `（${input.validation.summary}）` : ''}`)
  }
  lines.push(
    `- **执行遥测**: LLM调用 ${input.telemetry.llmCalls ?? '—'} · 工具调用 ${input.telemetry.toolCalls ?? '—'} · 耗时 ${formatElapsedMs(input.telemetry.elapsedMs) ?? '—'} · Tokens ${formatTokenCount(input.telemetry.totalTokens) ?? '—'}`,
  )
  lines.push('')

  if (input.analysis) {
    lines.push('## 四维研判摘要')
    lines.push('')
    lines.push(
      `- **综合评分**: ${input.analysis.score ?? '—'} | **规则分**: ${input.analysis.ruleScore ?? '—'} | **状态**: ${input.analysis.aiDegraded ? '模型降级' : input.analysis.verdict || '正常'}`,
    )
    if (input.analysis.dimensions.length) {
      lines.push('')
      lines.push('| 维度 | 评分 | 说明 |')
      lines.push('| :--- | ---: | :--- |')
      for (const d of input.analysis.dimensions) {
        lines.push(`| ${dimLabelCn(d.name)} | ${d.score ?? '—'} | ${(d.comment || '—').replace(/\|/g, '\\|')} |`)
      }
    }
    if (input.analysis.reasons.length) {
      lines.push('')
      lines.push('### 核心论据')
      for (const r of input.analysis.reasons) lines.push(`- ${r}`)
    }
    if (input.analysis.risks.length) {
      lines.push('')
      lines.push('### 风险提示')
      for (const r of input.analysis.risks) lines.push(`- ${r}`)
    }
    lines.push('')
  }

  if (input.debate && (input.debate.bull || input.debate.bear || input.debate.judge)) {
    lines.push('## 红蓝对抗与事前验尸')
    lines.push('')
    if (input.debate.bull) {
      lines.push(`### 多方逻辑 Bull（置信度 ${input.debate.bull.confidence ?? '—'}%）`)
      lines.push(input.debate.bull.thesis)
      for (const pt of input.debate.bull.points) lines.push(`- ${pt}`)
      lines.push('')
    }
    if (input.debate.bear) {
      const bearMetric =
        input.debate.bear.confidence != null
          ? `风险权重 ${input.debate.bear.confidence}%`
          : input.debate.bear.severity
            ? `风险等级 ${input.debate.bear.severity.toUpperCase()}`
            : '风险权重 —'
      lines.push(`### 空方事前验尸 Pre-Mortem（${bearMetric}）`)
      lines.push(input.debate.bear.thesis)
      for (const pt of input.debate.bear.points) lines.push(`- ${pt}`)
      lines.push('')
    }
    if (input.debate.judge) {
      lines.push(`### 裁决与证伪红线 Judge（${input.debate.judge.verdict}）`)
      lines.push(input.debate.judge.summary)
      if (input.debate.judge.invalidationCondition) {
        lines.push(`> **证伪红线**: ${input.debate.judge.invalidationCondition}`)
      }
      lines.push('')
    }
  }

  if (input.missingTasks.length) {
    lines.push('## 缺失取数记录')
    lines.push('')
    for (const m of input.missingTasks) {
      lines.push(`- \`${m.tool}\` (${m.recovered ? '已补齐' : '缺失'}): ${m.reason || m.lastError || '—'}`)
    }
    lines.push('')
  }

  if (input.messages.length) {
    lines.push('## 追问与交互记录')
    lines.push('')
    for (const m of input.messages) {
      lines.push(`### ${m.role === 'user' ? '用户提问' : 'NovaBrain 回答'}`)
      lines.push(m.text || '—')
      if (m.citations?.length) lines.push(`- 引用: ${m.citations.join(', ')}`)
      lines.push('')
    }
  }

  lines.push('---')
  lines.push('> 安全边界：AI 仅产出评分、理由与证据索引，不直接下单；价格与仓位由确定性规则计算并过 R01–R17 风控链。')
  return lines.join('\n')
}

export function extractAnswerRecord(raw: RawRecord | null): {
  answer: string
  citations: string[]
  degraded: boolean
  reason: string
  model: string
} {
  const rec = asRecord(raw)
  const citesRaw = Array.isArray(rec.evidence)
    ? rec.evidence
    : Array.isArray(rec.citations)
      ? rec.citations
      : []
  return {
    answer: pick<string>(rec, 'answer', 'text', 'reply') || '',
    citations: citesRaw.map(String).filter(Boolean),
    degraded: Boolean(rec.degraded || rec.aiDegraded || rec.ai_degraded || rec.discarded),
    reason: pick<string>(rec, 'reason') || '',
    model: pick<string>(rec, 'model', 'modelName', 'model_name') || '',
  }
}
