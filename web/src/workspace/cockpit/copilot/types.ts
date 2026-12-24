/**
 * AiCopilotDrawer 纯函数转换与共享类型（严守「没取到 ≠ 0」数据纪律）：
 * - 统一归一化 SSE 终态帧中的 analysis / debate / validation / telemetry；
 * - 组装管线阶段圆点列表（fast / standard / deep / ask）；
 * - 生成可一键导出的结构化 Markdown 研判报告。
 */
import type { Analysis, DimensionScore } from '@/api/brain'
import type {
  ComputeMode,
  SseCompletedStage,
  SseInlineCard,
  SseMissingTask,
  SseTokenTelemetry,
  SseValidationReport,
} from '@/api/sse-client'
import type { DebateBundle, DebateCitation, DebateJudgeReport, DebateSideReport } from '@/display/NtDebatePanel.vue'
import type { IconName } from '@/ui/icons'
import { asList, num, pick, type RawRecord } from '@/utils/format'

export type StageDotStatus = 'pending' | 'running' | 'done' | 'degraded' | 'failed' | 'skipped'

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

export function buildPlaybookPrompt(
  playbook: CopilotPlaybook,
  symbol: string,
  holdings: string[] = [],
): string {
  const sym = symbol || '600519.SH'
  const holdText = holdings.length ? `（当前持仓：${holdings.slice(0, 6).join('、')}）` : ''
  switch (playbook.id) {
    case 'premarket-audit':
      return `对 ${sym} 执行盘前排雷与异动诊断：逐项核验 ST/立案问询、解禁减持、配股/红利税暗礁、10日+100%/30日+200% 严重异动停牌剩余空间与竞价微结构异常，列出硬排雷 Veto 项与证伪红线。`
    case 'leader-chips':
      return `对 ${sym} 执行龙头筹码与四维席位透视：判定板块内位阶（空间龙/换手龙/中军/跟风），拆解龙虎榜机构/游资/量化/拉萨四维席位结构、预期差 gap_surprise 与高位死亡换手风险。`
    case 'macro-causal':
      return `围绕 ${sym} 开展宏观事件 3 跳因果推演：结合当前外围 GRAI 风险偏好、跨资产背离与政策语义 Diff，输出 1–3 跳行业因果传导路径、Priced-in 折价及历史同类事件 T+1/T+5/T+20 CAR 参考。`
    case 'intraday-drop':
      return `对 ${sym}${holdText} 执行持仓 30s 急跌根因三路定性：区分大盘指数误杀、板块龙头炸板传递熵传导、或个股独立派发（OFI 翻负 / VPIN 飙升 / BOCPD 变点），并给出五态退出机处置建议与止损红线。`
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

/** 将细粒度子阶段（如 dim_technical / debate_r1_bull）折叠映射到主轨道阶段，保留明细。 */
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
    : step.stage.startsWith('debate_')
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
  // 子阶段 running 不覆盖主阶段已终结态，除非主阶段本身处于 pending/running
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

function toCitations(ids: unknown): DebateCitation[] {
  if (!Array.isArray(ids)) return []
  const seen = new Set<string>()
  const out: DebateCitation[] = []
  for (const item of ids) {
    const id = String(item ?? '').trim()
    if (!id || seen.has(id)) continue
    seen.add(id)
    const source = id.startsWith('N:')
      ? '情报'
      : id.startsWith('C:')
        ? '案例'
        : id.startsWith('F:lhb_') || id.startsWith('F:capital.')
          ? '资金'
          : '事实包'
    out.push({
      id,
      label: id.replace(/^[A-Z]:/, ''),
      source,
      verified: true,
    })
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

/** 将后端 SSE done.debate 载荷映射为 NtDebatePanel 消费的 DebateBundle。 */
export function mapDebatePayloadToBundle(
  raw: RawRecord | null,
  symbol: string,
  validation?: SseValidationReport | null,
): DebateBundle | null {
  if (!raw || !Object.keys(raw).length) return null

  const bullRows = asList<RawRecord>(raw, 'bullThesis', 'bull_thesis')
  const bearRows = asList<RawRecord>(raw, 'bearPreMortem', 'bear_premortem')
  const redline = pick<string>(raw, 'invalidationRedline', 'invalidation_redline') || ''
  const judgeSummary = pick<string>(raw, 'judgeSummary', 'judge_summary') || ''
  const disagreement = num(pick(raw, 'disagreementScore', 'disagreement_score'))

  if (!bullRows.length && !bearRows.length && !judgeSummary && !redline) {
    return null
  }

  let bull: DebateSideReport | null = null
  if (bullRows.length) {
    const confs = bullRows.map((r) => num(r.confidence)).filter((v): v is number => v !== null)
    const avgConf = confs.length ? Math.round(confs.reduce((a, b) => a + b, 0) / confs.length) : null
    const allEv = bullRows.flatMap((r) => (Array.isArray(r.evidence) ? r.evidence : []))
    bull = {
      thesis: pick<string>(bullRows[0], 'point') || '—',
      points: bullRows.slice(1).map((r) => {
        const roundTag = num(r.round) != null ? `[R${num(r.round)}] ` : ''
        return `${roundTag}${pick<string>(r, 'point') || ''}`.trim()
      }).filter(Boolean),
      confidence: avgConf,
      citations: toCitations(allEv),
    }
  }

  let bear: DebateSideReport | null = null
  if (bearRows.length) {
    const sevWeight = (s: string): number | null =>
      s === 'high' ? 85 : s === 'medium' ? 55 : s === 'low' ? 30 : null
    const weights = bearRows
      .map((r) => sevWeight((pick<string>(r, 'severity') || '').toLowerCase()))
      .filter((v): v is number => v !== null)
    const avgRisk = weights.length ? Math.round(weights.reduce((a, b) => a + b, 0) / weights.length) : null
    const allEv = bearRows.flatMap((r) => (Array.isArray(r.evidence) ? r.evidence : []))
    const first = bearRows[0]
    const firstMode = pick<string>(first, 'failureMode', 'failure_mode') || ''
    const firstTrig = pick<string>(first, 'trigger') || ''
    bear = {
      thesis: firstTrig ? `${firstMode}（触发：${firstTrig}）` : firstMode || '—',
      points: bearRows.slice(1).map((r) => {
        const mode = pick<string>(r, 'failureMode', 'failure_mode') || ''
        const trig = pick<string>(r, 'trigger') || ''
        const sev = (pick<string>(r, 'severity') || '').toUpperCase()
        const prefix = sev ? `[${sev}] ` : ''
        return `${prefix}${mode}${trig ? ` · 触发：${trig}` : ''}`.trim()
      }).filter(Boolean),
      confidence: avgRisk,
      citations: toCitations(allEv),
    }
  }

  let judge: DebateJudgeReport | null = null
  if (judgeSummary || redline || disagreement !== null) {
    const actionBias =
      disagreement === null
        ? 'neutral'
        : disagreement >= 65
          ? 'cautious'
          : disagreement <= 30
            ? 'bullish'
            : 'neutral'
    const verdict =
      disagreement !== null
        ? disagreement >= 65
          ? `分歧偏高 (${Math.round(disagreement)}) · 谨慎`
          : disagreement <= 30
            ? `共识较强 (分歧 ${Math.round(disagreement)})`
            : `多空拉锯 (分歧 ${Math.round(disagreement)})`
        : '综合裁决'
    const conviction = disagreement !== null ? Math.max(0, Math.min(100, Math.round(100 - disagreement))) : null
    judge = {
      verdict,
      summary: judgeSummary || '—',
      conviction,
      actionBias,
      invalidationPrice: extractInvalidationPrice(redline),
      invalidationCondition: redline,
      symbol,
      validatorPassed: validation ? validation.passed && !validation.degraded : null,
      validatorNote: validation?.summary || '',
      citations: toCitations(raw.judgeEvidence ?? raw.judge_evidence),
    }
  }

  return { bull, bear, judge }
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
      lines.push(`### 空方事前验尸 Pre-Mortem（风险权重 ${input.debate.bear.confidence ?? '—'}%）`)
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
