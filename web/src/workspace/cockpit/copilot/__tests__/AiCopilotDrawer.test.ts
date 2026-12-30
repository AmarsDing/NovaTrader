import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type {
  RunCheckpoint,
  SseInlineCard,
  SseMissingTask,
  SseRequestOptions,
  SseStreamHandle,
  SseTerminalEvent,
} from '@/api/sse-client'
import NtDebatePanel from '@/display/NtDebatePanel.vue'
import { useAiRequestStore } from '@/stores/ai-request'
import { useF10Store } from '@/stores/f10'
import { useSymbolStore } from '@/stores/symbol'
import { registerShellBridge, resetShellBridge } from '@/ui/shell-bridge'
import { registerWorkbench, unregisterWorkbench, type WorkbenchApi } from '@/workspace/inject'
import AiCopilotDrawer from '../../AiCopilotDrawer.vue'
import CheckpointDropdown from '../CheckpointDropdown.vue'
import CopilotIdleWorkspace from '../CopilotIdleWorkspace.vue'
import CopilotTelemetryStrip from '../CopilotTelemetryStrip.vue'
import InlineActionCard from '../InlineActionCard.vue'
import MissingTasksPopover from '../MissingTasksPopover.vue'
import {
  applyStepToStages,
  buildCopilotMarkdown,
  buildIdlePipelineStages,
  buildInitialStages,
  buildPlaybookPrompt,
  emptyTelemetry,
  formatElapsedMs,
  formatTokenCount,
  mapDebatePayloadToBundle,
  QUANT_PLAYBOOKS,
  restoreCheckpointSnapshot,
  serializeAskWithContext,
} from '../types'

const sseMocks = vi.hoisted(() => ({
  streamBrainAnalyze: vi.fn(),
  streamBrainAsk: vi.fn(),
  resumeBrainCheckpoint: vi.fn(),
  retryBrainMissingStream: vi.fn(),
  listBrainCheckpoints: vi.fn(),
  getBrainCheckpoint: vi.fn(),
  pauseBrainCheckpoint: vi.fn(),
  abortBrainCheckpoint: vi.fn(),
}))

const alertRuleMocks = vi.hoisted(() => ({
  createAlertRule: vi.fn(),
}))

vi.mock('@/api/sse-client', () => ({
  streamBrainAnalyze: sseMocks.streamBrainAnalyze,
  streamBrainAsk: sseMocks.streamBrainAsk,
  resumeBrainCheckpoint: sseMocks.resumeBrainCheckpoint,
  retryBrainMissingStream: sseMocks.retryBrainMissingStream,
  listBrainCheckpoints: sseMocks.listBrainCheckpoints,
  getBrainCheckpoint: sseMocks.getBrainCheckpoint,
  pauseBrainCheckpoint: sseMocks.pauseBrainCheckpoint,
  abortBrainCheckpoint: sseMocks.abortBrainCheckpoint,
}))

vi.mock('@/api/alert-rules', async () => {
  const actual = await vi.importActual<typeof import('@/api/alert-rules')>('@/api/alert-rules')
  return {
    ...actual,
    createAlertRule: alertRuleMocks.createAlertRule,
  }
})

interface ControlledHandle {
  handle: SseStreamHandle
  options: SseRequestOptions
  resolve: (ev: SseTerminalEvent | null) => void
  abortSpy: ReturnType<typeof vi.fn>
}

function makeControlledStream(options: SseRequestOptions, threadId = 'thr-test-001'): ControlledHandle {
  let active = true
  let resolver!: (ev: SseTerminalEvent | null) => void
  const done = new Promise<SseTerminalEvent | null>((r) => {
    resolver = r
  })
  const abortSpy = vi.fn(() => {
    active = false
    resolver(null)
  })
  const handle: SseStreamHandle = {
    get threadId() {
      return threadId
    },
    isActive: () => active,
    flush: vi.fn(),
    abort: abortSpy,
    done,
  }
  return {
    handle,
    options,
    resolve: (ev) => {
      active = false
      resolver(ev)
    },
    abortSpy,
  }
}

const SAMPLE_MISSING: SseMissingTask[] = [
  {
    id: 'mt-market_news-600519.SH',
    stage: 'facts',
    tool: 'market.news',
    reason: 'news_sentiment: timeout',
    retryCount: 1,
    recovered: false,
    lastError: 'upstream 504',
  },
]

const SAMPLE_CARDS: SseInlineCard[] = [
  {
    id: 'card-order-trial-600519.SH',
    type: 'prefill_order_trial',
    title: '预填下单试算 · 600519.SH',
    subtitle: '仅预填，须过 R01-R17 风控',
    symbol: '600519.SH',
    readOnlyPrefill: true,
    autoExecute: false,
    payload: {
      symbol: '600519.SH',
      side: 'buy',
      entry_price: 1520.5,
      stop_loss: 1475.0,
      take_profit: 1612.0,
      auto_execute: false,
    },
  },
  {
    id: 'card-alert-rule-600519.SH',
    type: 'set_alert_rule',
    title: '一键设置证伪告警 · 600519.SH',
    subtitle: '跌破 1475.00 元触发逻辑证伪复核',
    symbol: '600519.SH',
    readOnlyPrefill: true,
    autoExecute: false,
    payload: {
      symbol: '600519.SH',
      condition: 'price_below',
      trigger_price: 1475.0,
      redline_text: '跌破 1475.00 元触发逻辑证伪复核',
      auto_execute: false,
    },
  },
  {
    id: 'card-evidence-jump-600519.SH',
    type: 'evidence_jump',
    title: '证据溯源跳板（2 条）',
    subtitle: '点击直达源面板',
    symbol: '600519.SH',
    readOnlyPrefill: true,
    autoExecute: false,
    payload: {
      symbol: '600519.SH',
      items: [
        { id: 'F:lhb_net', label: '龙虎榜净买', target_pane: 'capital-flow', value: '1.8亿' },
        { id: 'N:101', label: '业绩快报超预期', target_pane: 'intel-radar', source: '巨潮' },
      ],
    },
  },
]

const SAMPLE_CHECKPOINT: RunCheckpoint = {
  threadId: 'thr-paused-88',
  kind: 'analyze',
  symbol: '300750.SZ',
  mode: 'deep',
  status: 'paused',
  completedStages: [
    { stage: 'facts', agent: 'data_loader', tool: 'market.load_pack', status: 'ok', elapsedMs: 180, at: '2026-12-24T09:35:00Z' },
  ],
  missingTasks: SAMPLE_MISSING,
  validatorChecks: [],
  tokenUsage: {
    promptTokens: 520,
    completionTokens: 180,
    totalTokens: 700,
    toolCalls: 4,
    llmCalls: 1,
    elapsedMs: 1240,
    stageLatencyMs: {},
  },
  createdAt: '2026-12-24T09:35:00Z',
  updatedAt: '2026-12-24T09:35:10Z',
}

describe('copilot/types 纯函数与数据纪律', () => {
  it('严守 没取到 != 0：null 值返回 null 不伪造 0', () => {
    expect(formatElapsedMs(null)).toBeNull()
    expect(formatElapsedMs(450)).toBe('450ms')
    expect(formatElapsedMs(2350)).toBe('2.4s')
    expect(formatTokenCount(null)).toBeNull()
    expect(formatTokenCount(840)).toBe('840')
    expect(formatTokenCount(12500)).toBe('12.5k')
  })

  it('管线阶段映射与子阶段折叠', () => {
    const init = buildInitialStages('deep', 'analyze')
    expect(init.map((s) => s.id)).toEqual(['facts', 'dimension', 'synthesis', 'debate', 'validator', 'inline_cards'])
    const updated = applyStepToStages(init, {
      stage: 'dim_technical',
      agent: 'technical_analyst',
      tool: 'llm.technical',
      status: 'running',
      elapsedMs: null,
      detail: '分析技术面',
    })
    expect(updated.find((s) => s.id === 'dimension')?.status).toBe('running')
  })

  it('将后端 DebateResult 映射为 NtDebatePanel DebateBundle 并导出 Markdown', () => {
    const bundle = mapDebatePayloadToBundle(
      {
        bull_thesis: [{ point: '量价齐升突破前高', evidence: ['F:close'], confidence: 80, round: 1 }],
        bear_premortem: [{ failure_mode: '高位放量滞涨', trigger: '跌破 1475.00 元', severity: 'high', evidence: ['F:vol'], round: 1 }],
        invalidation_redline: '跌破 1475.00 元即逻辑证伪',
        disagreement_score: 28,
        judge_summary: '多方逻辑占优，但须严守 1475.00 证伪红线。',
        judge_evidence: ['F:close'],
      },
      '600519.SH',
      { passed: true, degraded: false, repairAttempted: false, repairSucceeded: false, checks: [], failedCount: 0, summary: '通过' },
    )
    expect(bundle?.bull?.confidence).toBe(80)
    expect(bundle?.judge?.invalidationPrice).toBe(1475)
    expect(bundle?.judge?.validatorPassed).toBe(true)

    const md = buildCopilotMarkdown({
      symbol: '600519.SH',
      symbolName: '贵州茅台',
      mode: 'deep',
      threadId: 'thr-1',
      analysis: null,
      debate: bundle,
      validation: { passed: true, degraded: false, repairAttempted: false, repairSucceeded: false, checks: [], failedCount: 0, summary: '通过' },
      missingTasks: SAMPLE_MISSING,
      telemetry: { ...emptyTelemetry(), llmCalls: 3, toolCalls: 5, elapsedMs: 2100, totalTokens: 1850 },
      messages: [],
    })
    expect(md).toContain('# NovaBrain 智脑研判报告 · 600519.SH 贵州茅台')
    expect(md).toContain('数字校验通过')
    expect(md).toContain('跌破 1475.00 元即逻辑证伪')
    expect(md).toContain('`market.news`')
  })
})

describe('CopilotTelemetryStrip & MissingTasksPopover', () => {
  it('渲染阶段圆点状态与 4 枚等宽遥测芯片，缺失项以 — 呈示', () => {
    const stages = buildInitialStages('standard', 'analyze')
    stages[0].status = 'done'
    stages[1].status = 'running'
    stages[2].status = 'failed'

    const w = mount(CopilotTelemetryStrip, {
      props: {
        stages,
        telemetry: { ...emptyTelemetry(), llmCalls: 4, toolCalls: null, elapsedMs: 1620, totalTokens: null },
        streaming: true,
      },
    })
    expect(w.find('.stage-dot--done').exists()).toBe(true)
    expect(w.find('.stage-dot--running').exists()).toBe(true)
    expect(w.find('.stage-dot--failed').exists()).toBe(true)
    expect(w.text()).toContain('LLM调用')
    expect(w.text()).toContain('4')
    expect(w.text()).toContain('工具调用')
    expect(w.text()).toContain('1.6s')
    expect(w.findAll('.nt-missing-inline')).toHaveLength(2)
  })

  it('缺失项紧凑徽章点击展开弹层，支持单点重试补数与用补齐数据重算', async () => {
    const w = mount(MissingTasksPopover, {
      props: { items: SAMPLE_MISSING },
    })
    expect(w.text()).toContain('缺失项 (1)')
    expect(w.find('.missing-popover').exists()).toBe(false)

    await w.find('.missing-trigger').trigger('click')
    expect(w.find('.missing-popover').exists()).toBe(true)
    expect(w.text()).toContain('market.news')

    const btns = w.findAll('button')
    const retryBtn = btns.find((b) => b.text().includes('单点重试补数'))
    const rerunBtn = btns.find((b) => b.text().includes('用补齐数据重算'))
    expect(retryBtn).toBeDefined()
    expect(rerunBtn).toBeDefined()

    await retryBtn!.trigger('click')
    expect(w.emitted('retry-one')?.[0]?.[0]).toMatchObject({ id: 'mt-market_news-600519.SH' })

    await rerunBtn!.trigger('click')
    expect(w.emitted('rerun-all')).toHaveLength(1)
  })

  it('MissingTasksPopover 与 CheckpointDropdown 按 Esc 关闭后自动回焦到触发按钮，且禁用已中止/只读续跑', async () => {
    const mp = mount(MissingTasksPopover, {
      attachTo: document.body,
      props: { items: SAMPLE_MISSING },
    })
    await mp.find('.missing-trigger').trigger('click')
    expect(mp.find('.missing-popover').exists()).toBe(true)
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', cancelable: true }))
    await flushPromises()
    expect(mp.find('.missing-popover').exists()).toBe(false)
    expect(document.activeElement).toBe(mp.find('.missing-trigger').element)
    mp.unmount()

    const abortedCp: RunCheckpoint = { ...SAMPLE_CHECKPOINT, threadId: 'thr-aborted-1', status: 'aborted' }
    const cp = mount(CheckpointDropdown, {
      attachTo: document.body,
      props: { checkpoints: [SAMPLE_CHECKPOINT, abortedCp], disabled: false },
    })
    await cp.find('.cp-trigger').trigger('click')
    expect(cp.find('.cp-menu').exists()).toBe(true)

    const items = cp.findAll('.cp-item')
    expect(items).toHaveLength(2)
    // paused 项允许续跑，aborted 项禁用并提示不可恢复
    expect(items[0].find('button').attributes('disabled')).toBeUndefined()
    expect(items[1].find('button').attributes('disabled')).toBeDefined()
    expect(items[1].text()).toContain('不可恢复')

    // Esc 关闭并回焦
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', cancelable: true }))
    await flushPromises()
    expect(cp.find('.cp-menu').exists()).toBe(false)
    expect(document.activeElement).toBe(cp.find('.cp-trigger').element)

    // viewer 只读态禁用所有续跑按钮
    await cp.setProps({ disabled: true })
    await cp.find('.cp-trigger').trigger('click')
    expect(cp.findAll('.cp-item')[0].find('button').attributes('disabled')).toBeDefined()
    cp.unmount()
  })
})

describe('InlineActionCard 安全动态内联卡片', () => {
  const openPanelSpy = vi.fn()

  beforeEach(() => {
    setActivePinia(createPinia())
    openPanelSpy.mockReset()
    alertRuleMocks.createAlertRule.mockReset()
    registerWorkbench({
      openPanel: openPanelSpy,
      captureLayout: () => ({}),
      applyLayout: () => {},
      resetToDefault: () => {},
      applyDesk: () => false,
      undoLayout: () => false,
      redoLayout: () => false,
      popoutPanel: () => {},
      activePanelId: () => undefined,
      panels: [],
      desks: [],
    } satisfies WorkbenchApi)
  })

  afterEach(() => {
    unregisterWorkbench()
  })

  it('预填风控试算卡仅派发预填与 M08 试算事件，永不自动报单', async () => {
    const trialSpy = vi.fn()
    const quickSpy = vi.fn()
    window.addEventListener('nt:prefill-order-trial', trialSpy)
    window.addEventListener('nt:quick-price', quickSpy)

    const w = mount(InlineActionCard, { props: { card: SAMPLE_CARDS[0] } })
    expect(w.text()).toContain('仅预填 · R01-R17')
    expect(w.text()).toContain('1,520.50')

    await w.find('button').trigger('click')
    expect(trialSpy).toHaveBeenCalledTimes(1)
    expect(quickSpy).toHaveBeenCalledTimes(1)
    const detail = (trialSpy.mock.calls[0][0] as CustomEvent).detail
    expect(detail).toMatchObject({
      symbol: '600519.SH',
      side: 'buy',
      entryPrice: 1520.5,
      stopLoss: 1475,
      takeProfit: 1612,
      triggerTrial: true,
      autoExecute: false,
    })

    window.removeEventListener('nt:prefill-order-trial', trialSpy)
    window.removeEventListener('nt:quick-price', quickSpy)
  })

  it('一键布防告警卡可预填 M08 告警阈值并打开告警面板', async () => {
    const prefillSpy = vi.fn()
    window.addEventListener('nt:prefill-alert-rule', prefillSpy)

    const w = mount(InlineActionCard, { props: { card: SAMPLE_CARDS[1] } })
    const btn = w.findAll('button').find((b) => b.text().includes('预填告警阈值'))
    expect(btn).toBeDefined()
    await btn!.trigger('click')

    expect(prefillSpy).toHaveBeenCalledTimes(1)
    expect((prefillSpy.mock.calls[0][0] as CustomEvent).detail).toMatchObject({
      symbol: '600519.SH',
      condition: 'below',
      targetPrice: 1475,
      autoExecute: false,
    })
    expect(openPanelSpy).toHaveBeenCalledWith('alert-rules', expect.objectContaining({ prefill: expect.any(Object) }))

    window.removeEventListener('nt:prefill-alert-rule', prefillSpy)
  })

  it('证据溯源跳板卡支持直达 F10 / 龙虎榜 / 风控链 / 因果图谱', async () => {
    const jumpSpy = vi.fn()
    window.addEventListener('nt:evidence-jump', jumpSpy)

    const w = mount(InlineActionCard, { props: { card: SAMPLE_CARDS[2] } })
    const f10 = useF10Store()

    await w.findAll('.jump-chip').find((b) => b.text().includes('F10'))!.trigger('click')
    expect(f10.open).toBe(true)
    expect(f10.code).toBe('600519.SH')

    await w.findAll('.jump-chip').find((b) => b.text().includes('龙虎榜'))!.trigger('click')
    expect(f10.tab).toBe('chips')

    await w.findAll('.jump-chip').find((b) => b.text().includes('风控链'))!.trigger('click')
    expect(openPanelSpy).toHaveBeenCalledWith('risk-chain', { symbol: '600519.SH' })

    await w.findAll('.jump-chip').find((b) => b.text().includes('因果图谱'))!.trigger('click')
    expect(openPanelSpy).toHaveBeenCalledWith('intel', expect.objectContaining({ symbol: '600519.SH', view: 'causal-graph' }))
    expect(jumpSpy).toHaveBeenCalledTimes(4)

    window.removeEventListener('nt:evidence-jump', jumpSpy)
  })
})

describe('AiCopilotDrawer 真 SSE、控制栏、自愈与辩论集成', () => {
  const mounted: Array<{ unmount: () => void }> = []
  function mountDrawer(props: { open: boolean }, attachTo?: Element) {
    const w = mount(AiCopilotDrawer, { props, ...(attachTo ? { attachTo } : {}) })
    mounted.push(w)
    return w
  }

  beforeEach(() => {
    setActivePinia(createPinia())
    vi.clearAllMocks()
    sseMocks.listBrainCheckpoints.mockResolvedValue([SAMPLE_CHECKPOINT])
    sseMocks.getBrainCheckpoint.mockResolvedValue({
      ...SAMPLE_CHECKPOINT,
      threadId: 'thr-heal-1',
      missingTasks: SAMPLE_MISSING.map((m) => ({ ...m, recovered: true, retryCount: 2, lastError: '' })),
    })
    sseMocks.pauseBrainCheckpoint.mockResolvedValue({ ...SAMPLE_CHECKPOINT, status: 'paused' })
    sseMocks.abortBrainCheckpoint.mockResolvedValue({ ...SAMPLE_CHECKPOINT, status: 'aborted' })
    useSymbolStore().setSymbol('600519.SH', 'test')
  })

  afterEach(() => {
    while (mounted.length) {
      mounted.pop()?.unmount()
    }
  })

  it('切换 3 档算力模式，走 50ms 真 SSE 研判，渲染遥测、缺失徽章、NtDebatePanel、Validator 章与内联卡', async () => {
    let ctrl!: ControlledHandle
    sseMocks.streamBrainAnalyze.mockImplementation((_body: unknown, opts: SseRequestOptions) => {
      ctrl = makeControlledStream(opts, 'thr-deep-99')
      return ctrl.handle
    })

    const w = mountDrawer({ open: true })
    await flushPromises()

    // 切换为 深度辩论
    const deepBtn = w.findAll('.mode-pill').find((b) => b.text().includes('深度辩论'))
    expect(deepBtn).toBeDefined()
    await deepBtn!.trigger('click')

    // 点击「深研」触发真 SSE
    const runBtn = w.findAll('button').find((b) => b.text().trim() === '深研')
    await runBtn!.trigger('click')

    expect(sseMocks.streamBrainAnalyze).toHaveBeenCalledWith(
      expect.objectContaining({ symbol: '600519.SH', mode: 'deep' }),
      expect.objectContaining({ throttleMs: 50 }),
    )

    // 推送 SSE 生命周期事件
    ctrl.options.onRunStarted?.({
      event: 'run_started',
      id: '1',
      threadId: 'thr-deep-99',
      kind: 'analyze',
      symbol: '600519.SH',
      mode: 'deep',
      resumed: false,
      startedAt: '2026-12-24T09:30:00Z',
      raw: {},
    })
    ctrl.options.onStepUpdate?.({
      event: 'step_update',
      id: '2',
      threadId: 'thr-deep-99',
      stage: 'facts',
      agent: 'data_loader',
      tool: 'market.load_pack',
      status: 'degraded',
      elapsedMs: 120,
      detail: '',
      raw: {},
    })
    ctrl.options.onTokenDelta?.({
      event: 'token_delta',
      id: '3',
      threadId: 'thr-deep-99',
      channel: 'synthesis',
      delta: '核心催化：业绩超预期且放量突破。',
      batchCount: 2,
    })
    ctrl.options.onMissingTasks?.({
      event: 'missing_tasks',
      id: '4',
      threadId: 'thr-deep-99',
      items: SAMPLE_MISSING,
      raw: {},
    })
    ctrl.options.onValidationResult?.({
      event: 'validation_result',
      id: '5',
      threadId: 'thr-deep-99',
      report: {
        passed: true,
        degraded: false,
        repairAttempted: false,
        repairSucceeded: false,
        checks: [],
        failedCount: 0,
        summary: '确定性校验通过（共 6 项）',
      },
      raw: {},
    })
    ctrl.options.onInlineCards?.({
      event: 'inline_cards',
      id: '6',
      threadId: 'thr-deep-99',
      cards: SAMPLE_CARDS,
      raw: {},
    })
    await flushPromises()

    // 流运行中：暂停 & 停止 可用，继续 禁用
    expect(w.find('button[aria-label="暂停"]').attributes('disabled')).toBeUndefined()
    expect(w.find('button[aria-label="停止"]').attributes('disabled')).toBeUndefined()
    expect(w.find('button[aria-label="继续"]').attributes('disabled')).toBeDefined()
    expect(w.text()).toContain('核心催化：业绩超预期且放量突破。')
    expect(w.text()).toContain('缺失项 (1)')
    expect(w.text()).toContain('数字校验通过')

    // 推送终态 done（含四维分析与红蓝对抗）
    const doneEv: SseTerminalEvent = {
      event: 'done',
      id: '7',
      threadId: 'thr-deep-99',
      status: 'done',
      mode: 'deep',
      symbol: '600519.SH',
      decisionId: 404,
      analysis: {
        symbol: '600519.SH',
        composite: 84,
        rule_score: 79,
        summary: '四维共振偏强，严守证伪红线。',
        dims: [{ dim: 'technical', score: 86, reasons: [{ text: '放量站上20日线' }] }],
      },
      debate: {
        bull_thesis: [{ point: '机构资金回流明显', evidence: ['F:lhb_net'], confidence: 82, round: 1 }],
        bear_premortem: [{ failure_mode: '量能无法持续', trigger: '跌破 1475.00 元', severity: 'high', evidence: ['F:vol'], round: 1 }],
        invalidation_redline: '跌破 1475.00 元即逻辑证伪',
        disagreement_score: 26,
        judge_summary: '偏多试错，严守止损。',
        judge_evidence: ['F:lhb_net'],
      },
      answer: null,
      validation: {
        passed: true,
        degraded: false,
        repairAttempted: false,
        repairSucceeded: false,
        checks: [],
        failedCount: 0,
        summary: '确定性校验通过（共 6 项）',
      },
      inlineCards: SAMPLE_CARDS,
      missingTasks: SAMPLE_MISSING,
      tokenUsage: {
        promptTokens: 1200,
        completionTokens: 450,
        totalTokens: 1650,
        toolCalls: 5,
        llmCalls: 6,
        elapsedMs: 3200,
        stageLatencyMs: {},
      },
      raw: {},
    }
    ctrl.options.onDone?.(doneEv)
    ctrl.resolve(doneEv)
    await flushPromises()

    expect(w.findComponent(NtDebatePanel).exists()).toBe(true)
    expect(w.findAllComponents(InlineActionCard)).toHaveLength(3)
    expect(w.text()).toContain('1650')
    expect(w.text()).toContain('3.2s')
  })

  it('档位键盘循环，满长正文不伪挂上下文，本地停止后忽略迟到事件', async () => {
    let ctrl!: ControlledHandle
    sseMocks.streamBrainAnalyze.mockImplementation((_body: unknown, opts: SseRequestOptions) => {
      ctrl = makeControlledStream(opts)
      return ctrl.handle
    })
    const w = mountDrawer({ open: true }, document.body)
    await flushPromises()
    const modes = w.findAll('.mode-pill')
    await modes[0]!.trigger('keydown', { key: 'ArrowLeft' })
    expect(document.activeElement).toBe(modes[2]!.element)
    await modes[2]!.trigger('keydown', { key: 'ArrowRight' })
    expect(modes[0]!.attributes('aria-checked')).toBe('true')
    await w.get('.ctx-chip').trigger('click')
    expect(w.get('.rune-counter').text()).toBe('0/500')
    await w.get('.ask-input').setValue('测'.repeat(500))
    expect(w.get('.context-count').text()).toContain('0/1')
    await w.findAll('button').find(b => b.text() === '深研')!.trigger('click')
    await w.get('button[aria-label="停止"]').trigger('click')
    ctrl.options.onFailed?.({ event: 'failed', id: '1', threadId: 'late', status: 'failed', error: '过期错误', raw: {} })
    await flushPromises()
    expect(w.get('.status-note').text()).toContain('服务端状态未知')
    expect(w.text()).not.toContain('释放算力')
    expect(w.text()).not.toContain('过期错误')
    expect(sseMocks.abortBrainCheckpoint).not.toHaveBeenCalled()
  })

  it('支持暂停、停止以及未完成(N)检查点一键续跑', async () => {
    let runCtrl!: ControlledHandle
    sseMocks.streamBrainAnalyze.mockImplementation((_body: unknown, opts: SseRequestOptions) => {
      runCtrl = makeControlledStream(opts, 'thr-live-1')
      return runCtrl.handle
    })
    let resumeCtrl!: ControlledHandle
    sseMocks.resumeBrainCheckpoint.mockImplementation((tid: string, opts: SseRequestOptions) => {
      resumeCtrl = makeControlledStream(opts, tid)
      return resumeCtrl.handle
    })

    const w = mountDrawer({ open: true })
    await flushPromises()

    // 打开时自动拉取未完成检查点，显示 未完成 (1)
    expect(w.text()).toContain('未完成 (1)')

    // 启动流后点暂停与停止
    await w.findAll('button').find((b) => b.text().trim() === '深研')!.trigger('click')
    runCtrl.options.onRunStarted?.({
      event: 'run_started',
      id: '1',
      threadId: 'thr-live-1',
      kind: 'analyze',
      symbol: '600519.SH',
      mode: 'standard',
      resumed: false,
      startedAt: '',
      raw: {},
    })
    await flushPromises()

    await w.find('button[aria-label="暂停"]').trigger('click')
    expect(sseMocks.pauseBrainCheckpoint).toHaveBeenCalledWith('thr-live-1')

    sseMocks.abortBrainCheckpoint.mockResolvedValueOnce({ ...SAMPLE_CHECKPOINT, threadId: 'thr-live-1', status: 'aborted' })
    await w.find('button[aria-label="停止"]').trigger('click')
    expect(runCtrl.abortSpy).toHaveBeenCalledTimes(1)
    expect(sseMocks.abortBrainCheckpoint).toHaveBeenCalledWith('thr-live-1')
    await flushPromises()

    // 任务中止后「继续」按钮必须保持禁用（后端拒绝恢复 aborted 检查点）
    expect(w.get('.status-note').text()).toContain('服务端已确认研判中止')
    expect(w.find('button[aria-label="继续"]').attributes('disabled')).toBeDefined()

    // 从未完成(1)下拉菜单点击续跑 thr-paused-88
    await w.find('.cp-trigger').trigger('click')
    const resumeBtn = w.findAll('.cp-item button').find((b) => b.text().includes('续跑'))
    expect(resumeBtn).toBeDefined()
    await resumeBtn!.trigger('click')

    expect(sseMocks.resumeBrainCheckpoint).toHaveBeenCalledWith(
      'thr-paused-88',
      expect.objectContaining({ throttleMs: 50 }),
    )
    resumeCtrl.resolve(null)
    await flushPromises()
  })

  it('缺失取数自愈：单点重试关闭 autoReconnect 并回查检查点刷新状态，全部补齐后重算直接走 resumeBrainCheckpoint', async () => {
    let analyzeCtrl!: ControlledHandle
    sseMocks.streamBrainAnalyze.mockImplementation((_body: unknown, opts: SseRequestOptions) => {
      analyzeCtrl = makeControlledStream(opts, 'thr-heal-1')
      return analyzeCtrl.handle
    })
    sseMocks.retryBrainMissingStream.mockImplementation((tid: string, _body: unknown, opts: SseRequestOptions) => {
      const c = makeControlledStream(opts, tid)
      c.resolve(null)
      return c.handle
    })
    sseMocks.resumeBrainCheckpoint.mockImplementation((tid: string, opts: SseRequestOptions) => {
      const c = makeControlledStream(opts, tid)
      const doneEv: SseTerminalEvent = {
        event: 'done',
        id: '9',
        threadId: tid,
        status: 'done',
        mode: 'standard',
        symbol: '600519.SH',
        decisionId: 13,
        analysis: { symbol: '600519.SH', composite: 82, summary: '已使用补齐数据重算' },
        debate: null,
        answer: null,
        validation: {
          passed: true,
          degraded: false,
          repairAttempted: false,
          repairSucceeded: false,
          checks: [],
          failedCount: 0,
          summary: '确定性校验通过',
        },
        inlineCards: [],
        missingTasks: SAMPLE_MISSING.map((m) => ({ ...m, recovered: true, retryCount: 2, lastError: '' })),
        tokenUsage: emptyTelemetry(),
        raw: {},
      }
      c.options.onDone?.(doneEv)
      c.resolve(doneEv)
      return c.handle
    })

    const w = mountDrawer({ open: true })
    await flushPromises()

    await w.findAll('button').find((b) => b.text().trim() === '深研')!.trigger('click')
    analyzeCtrl.options.onRunStarted?.({
      event: 'run_started',
      id: '1',
      threadId: 'thr-heal-1',
      kind: 'analyze',
      symbol: '600519.SH',
      mode: 'standard',
      resumed: false,
      startedAt: '',
      raw: {},
    })
    analyzeCtrl.options.onDone?.({
      event: 'done',
      id: '2',
      threadId: 'thr-heal-1',
      status: 'done',
      mode: 'standard',
      symbol: '600519.SH',
      decisionId: 12,
      analysis: { symbol: '600519.SH', composite: 70, summary: '部分数据缺失' },
      debate: null,
      answer: null,
      validation: {
        passed: false,
        degraded: true,
        repairAttempted: true,
        repairSucceeded: false,
        checks: [{ id: 'c1', kind: 'price_match', field: 'summary', claim: '999', expected: '1520', passed: false, severity: 'error', message: '价格偏差' }],
        failedCount: 1,
        summary: '确定性校验未通过（1/1 项失败）',
      },
      inlineCards: [],
      missingTasks: SAMPLE_MISSING,
      tokenUsage: emptyTelemetry(),
      raw: {},
    })
    analyzeCtrl.resolve(null)
    await flushPromises()

    expect(w.text()).toContain('降级提示')
    expect(w.text()).toContain('缺失项 (1)')
    await w.find('.missing-trigger').trigger('click')
    await w.findAll('.missing-popover button').find((b) => b.text().includes('单点重试补数'))!.trigger('click')
    await flushPromises()

    // 必须显式 autoReconnect: false，并通过 getBrainCheckpoint 刷新恢复态
    expect(sseMocks.retryBrainMissingStream).toHaveBeenCalledWith(
      'thr-heal-1',
      { task_id: 'mt-market_news-600519.SH', tool: 'market.news', rerun: false },
      expect.objectContaining({ throttleMs: 50, autoReconnect: false }),
    )
    expect(sseMocks.getBrainCheckpoint).toHaveBeenCalledWith('thr-heal-1')
    expect(w.text()).toContain('已补齐 (1)')

    // 所有缺失项已补齐后点击「用补齐数据重算」，直接调 resumeBrainCheckpoint 而非重复 retry-missing
    await w.findAll('.missing-popover button').find((b) => b.text().includes('用补齐数据重算'))!.trigger('click')
    await flushPromises()

    expect(sseMocks.resumeBrainCheckpoint).toHaveBeenCalledWith(
      'thr-heal-1',
      expect.objectContaining({ throttleMs: 50 }),
    )
    expect(w.text()).toContain('已使用补齐数据重算')
  })

  it('在先执行过追问（ask）后从下拉菜单恢复 analyze 检查点，正确走 analyze 轨道且不污染对话气泡', async () => {
    sseMocks.streamBrainAsk.mockImplementation((_body: unknown, opts: SseRequestOptions) => {
      const c = makeControlledStream(opts, 'thr-ask-prior')
      const doneEv: SseTerminalEvent = {
        event: 'done',
        id: '1',
        threadId: 'thr-ask-prior',
        status: 'done',
        mode: 'standard',
        symbol: '600519.SH',
        decisionId: 88,
        analysis: null,
        debate: null,
        answer: { answer: '历史追问回答', evidence: [], model: 'qwen-72b' },
        validation: null,
        inlineCards: [],
        missingTasks: [],
        tokenUsage: emptyTelemetry(),
        raw: {},
      }
      c.options.onDone?.(doneEv)
      c.resolve(doneEv)
      return c.handle
    })

    let resumeCtrl!: ControlledHandle
    sseMocks.resumeBrainCheckpoint.mockImplementation((tid: string, opts: SseRequestOptions) => {
      resumeCtrl = makeControlledStream(opts, tid)
      return resumeCtrl.handle
    })

    const w = mountDrawer({ open: true })
    await flushPromises()

    // 先跑一次 ask，令 currentKind === 'ask'，此时应有 2 条消息（1 user + 1 ai）
    await w.find('.ask-input').setValue('先问一个问题')
    await w.find('.ask-form').trigger('submit')
    await flushPromises()
    expect(w.findAll('.msg')).toHaveLength(2)

    // 从检查点下拉菜单恢复 kind='analyze' 的 SAMPLE_CHECKPOINT
    await w.find('.cp-trigger').trigger('click')
    const resumeBtn = w.findAll('.cp-item button').find((b) => b.text().includes('续跑'))
    await resumeBtn!.trigger('click')
    await flushPromises()

    // 不得追加空 ask 气泡（仍是 2 条消息），且阶段轨为 analyze 阶段（事实采集 / 四维分析 / 红蓝对抗）
    expect(w.findAll('.msg')).toHaveLength(2)
    expect(w.text()).toContain('事实采集')
    expect(w.text()).toContain('四维分析')
    expect(w.text()).toContain('红蓝对抗')
    resumeCtrl.resolve(null)
    await flushPromises()
  })

  it('追问流走 streamBrainAsk 50ms 批刷并在消息流内渲染内联动作卡与支持导出 MD', async () => {
    let askCtrl!: ControlledHandle
    sseMocks.streamBrainAsk.mockImplementation((_body: unknown, opts: SseRequestOptions) => {
      askCtrl = makeControlledStream(opts, 'thr-ask-7')
      return askCtrl.handle
    })

    const w = mountDrawer({ open: true })
    await flushPromises()

    const input = w.find('.ask-input')
    await input.setValue('分析当前回撤风险与证伪位')
    await w.find('.ask-form').trigger('submit')

    expect(sseMocks.streamBrainAsk).toHaveBeenCalledWith(
      expect.objectContaining({ symbol: '600519.SH', question: '分析当前回撤风险与证伪位', pane: 'ai-copilot' }),
      expect.objectContaining({ throttleMs: 50 }),
    )

    askCtrl.options.onTokenDelta?.({
      event: 'token_delta',
      id: '1',
      threadId: 'thr-ask-7',
      channel: 'answer',
      delta: '建议重点关注 1475.00 元防守位。',
      batchCount: 1,
    })
    askCtrl.options.onInlineCards?.({
      event: 'inline_cards',
      id: '2',
      threadId: 'thr-ask-7',
      cards: [SAMPLE_CARDS[1]],
      raw: {},
    })
    askCtrl.options.onDone?.({
      event: 'done',
      id: '3',
      threadId: 'thr-ask-7',
      status: 'done',
      mode: 'standard',
      symbol: '600519.SH',
      decisionId: 99,
      analysis: null,
      debate: null,
      answer: { answer: '建议重点关注 1475.00 元防守位。', evidence: ['F:low20'], model: 'qwen-72b' },
      validation: {
        passed: true,
        degraded: false,
        repairAttempted: false,
        repairSucceeded: false,
        checks: [],
        failedCount: 0,
        summary: '通过',
      },
      inlineCards: [SAMPLE_CARDS[1]],
      missingTasks: [],
      tokenUsage: { ...emptyTelemetry(), llmCalls: 1, toolCalls: 2, elapsedMs: 850, totalTokens: 420 },
      raw: {},
    })
    askCtrl.resolve(null)
    await flushPromises()

    expect(w.text()).toContain('建议重点关注 1475.00 元防守位。')
    expect(w.text()).toContain('F:low20')
    expect(w.findAllComponents(InlineActionCard)).toHaveLength(1)
  })

  it('空闲待命态始终展示 4 阶段多智能体管线轨道、4 枚 — 遥测芯片、2×2 机构量化剧本矩阵与近期会话', async () => {
    const doneCp: RunCheckpoint = {
      ...SAMPLE_CHECKPOINT,
      threadId: 'thr-done-1',
      symbol: '600519.SH',
      status: 'done',
      updatedAt: '2026-12-24T09:42:00Z',
    }
    sseMocks.listBrainCheckpoints.mockResolvedValue([doneCp, SAMPLE_CHECKPOINT])

    let askCtrl!: ControlledHandle
    sseMocks.streamBrainAsk.mockImplementation((_body: unknown, opts: SseRequestOptions) => {
      askCtrl = makeControlledStream(opts, 'thr-playbook-1')
      return askCtrl.handle
    })

    const w = mountDrawer({ open: true })
    await flushPromises()

    // 1. 始终呈示 Pipeline Stage Rail（7路分析师 → 多空辩论 → Dexter验真 → 综合裁决）与待命标
    const strip = w.findComponent(CopilotTelemetryStrip)
    expect(strip.exists()).toBe(true)
    expect(strip.props('idle')).toBe(true)
    expect(buildIdlePipelineStages('standard').map((s) => s.label)).toEqual([
      '7路分析师',
      '多空辩论',
      'Dexter验真',
      '综合裁决',
    ])
    for (const stageLabel of ['7路分析师', '多空辩论', 'Dexter验真', '综合裁决']) {
      expect(strip.text()).toContain(stageLabel)
    }
    expect(strip.text()).toContain('待命')
    // 4 枚遥测芯片在空闲态严守 没取到 != 0，全显 —（4 处 .nt-missing-inline）
    expect(strip.findAll('.nt-missing-inline')).toHaveLength(4)

    // 2. 2×2 机构量化剧本矩阵完整渲染
    const idleWs = w.findComponent(CopilotIdleWorkspace)
    expect(idleWs.exists()).toBe(true)
    const cards = idleWs.findAll('.playbook-card')
    expect(cards).toHaveLength(4)
    expect(QUANT_PLAYBOOKS.map((p) => p.title)).toEqual([
      '盘前排雷与异动诊断',
      '龙头筹码与四维席位透视',
      '宏观事件 3 跳因果推演',
      '持仓 30s 急跌根因定性',
    ])
    for (const pb of QUANT_PLAYBOOKS) {
      expect(idleWs.text()).toContain(pb.title)
    }
    expect(buildPlaybookPrompt(QUANT_PLAYBOOKS[2], '600519.SH')).toContain('GRAI')

    // 3. 近期会话列表展示「再研」与「续跑」
    const rows = idleWs.findAll('.session-row')
    expect(rows).toHaveLength(2)
    expect(rows[0].text()).toContain('再研')
    expect(rows[1].text()).toContain('续跑')

    // 4. 点击「宏观事件 3 跳因果推演」自动切换推荐模式（deep）并直发 SSE 追问
    await cards[2].trigger('click')
    expect(sseMocks.streamBrainAsk).toHaveBeenCalledWith(
      expect.objectContaining({
        symbol: '600519.SH',
        mode: 'deep',
        question: expect.stringContaining('宏观事件 3 跳因果推演'),
      }),
      expect.objectContaining({ throttleMs: 50 }),
    )
    askCtrl.resolve(null)
    await flushPromises()
  })

  it('后端检查点接口离线时立即解析为结构化离线态（—）且无无限骨架，顶栏 CheckpointDropdown 同步显 未完成 (—)', async () => {
    sseMocks.listBrainCheckpoints.mockRejectedValue(new Error('admin :2001 unreachable'))
    const w = mountDrawer({ open: true })
    await flushPromises()

    // 1. 顶栏 CheckpointDropdown 严守 没取到 != 0：显 未完成 (—)，绝不伪造 未完成 (0)
    const cpTrigger = w.find('.cp-trigger')
    expect(cpTrigger.text()).toContain('未完成 (—)')
    expect(cpTrigger.text()).not.toContain('未完成 (0)')

    await cpTrigger.trigger('click')
    await flushPromises()
    expect(w.find('.cp-offline').exists()).toBe(true)
    expect(w.find('.cp-menu').text()).toContain('检查点服务暂不可达（未完成 —）')
    expect(w.find('.cp-menu').text()).not.toContain('暂无未完成检查点')

    const callsBeforeRetry = sseMocks.listBrainCheckpoints.mock.calls.length
    await w.find('.cp-retry').trigger('click')
    await flushPromises()
    expect(sseMocks.listBrainCheckpoints.mock.calls.length).toBeGreaterThan(callsBeforeRetry)

    // 2. 待命工作区同样立显结构化离线态（—）
    const idleWs = w.findComponent(CopilotIdleWorkspace)
    expect(idleWs.exists()).toBe(true)
    expect(idleWs.find('.session-empty--offline').exists()).toBe(true)
    expect(idleWs.text()).toContain('离线')
    expect(idleWs.text()).toContain('历史会话暂不可达')
    expect(idleWs.find('.session-empty--offline .nt-missing-inline').exists()).toBe(true)
  })

  it('已缓存历史会话后后端转离线：CopilotIdleWorkspace 与 CheckpointDropdown 均以「离线缓存」徽标保持口径一致', async () => {
    sseMocks.listBrainCheckpoints
      .mockResolvedValueOnce([SAMPLE_CHECKPOINT])
      .mockResolvedValueOnce([SAMPLE_CHECKPOINT])
      .mockRejectedValue(new Error('admin :2001 offline'))

    const w = mountDrawer({ open: true })
    await flushPromises()
    expect(w.find('.cp-trigger').text()).toContain('未完成 (1)')

    // 触发刷新失败进入 stale + offline 态
    await w.find('.ws-refresh').trigger('click')
    await flushPromises()

    const idleWs = w.findComponent(CopilotIdleWorkspace)
    expect(idleWs.find('.ws-count').text()).toBe('1')
    expect(idleWs.text()).toContain('离线缓存')
    expect(idleWs.findAll('.session-row')).toHaveLength(1)

    await w.find('.cp-trigger').trigger('click')
    await flushPromises()
    expect(w.find('.cp-menu__head').text()).toContain('离线缓存')
  })

  it('最近会话单独查询已完成记录，查看失败只重试读取，且不会启动模型或续跑', async () => {
    const done = { ...SAMPLE_CHECKPOINT, threadId: 'done-ask', kind: 'ask', status: 'done', missingTasks: [] }
    sseMocks.listBrainCheckpoints.mockImplementation(async (_limit: number, scope?: string) =>
      scope === 'recent' ? [done] : [],
    )
    sseMocks.getBrainCheckpoint
      .mockRejectedValueOnce(new Error('读取快照失败'))
      .mockResolvedValueOnce({
        ...done,
        requestMeta: { question: '历史问题' },
        completedStages: [{ ...SAMPLE_CHECKPOINT.completedStages[0], stage: 'ask', output: { answer: '历史回答' } }],
      })
    const w = mountDrawer({ open: true })
    await flushPromises()
    expect(sseMocks.listBrainCheckpoints).toHaveBeenCalledWith(30)
    expect(sseMocks.listBrainCheckpoints).toHaveBeenCalledWith(5, 'recent')
    expect(w.find('.cp-trigger').text()).toContain('未完成 (0)')
    expect(w.find('.ws-count').text()).toBe('1')
    await w.find('.session-act--restore').trigger('click')
    await flushPromises()
    expect(w.find('.err-box').text()).toContain('重试查看')
    expect(w.findAll('.err-box button')).toHaveLength(1)
    await w.find('.err-box button').trigger('click')
    await flushPromises()
    expect(sseMocks.getBrainCheckpoint.mock.calls).toEqual([['done-ask'], ['done-ask']])
    expect(w.text()).toContain('历史问题')
    expect(w.text()).toContain('历史回答')
    expect(w.find('.err-box').exists()).toBe(false)
    expect(sseMocks.streamBrainAsk).not.toHaveBeenCalled()
    expect(sseMocks.streamBrainAnalyze).not.toHaveBeenCalled()
    expect(sseMocks.resumeBrainCheckpoint).not.toHaveBeenCalled()
  })

  it('历史列表离线不影响未完成查询，反向离线也保留最近会话', async () => {
    sseMocks.listBrainCheckpoints
      .mockResolvedValueOnce([SAMPLE_CHECKPOINT])
      .mockRejectedValueOnce(new Error('history offline'))
      .mockRejectedValueOnce(new Error('unfinished offline'))
      .mockResolvedValueOnce([{ ...SAMPLE_CHECKPOINT, status: 'done' }])
    const w = mountDrawer({ open: true })
    await flushPromises()
    expect(w.find('.cp-trigger').text()).toContain('未完成 (1)')
    await w.find('.session-empty--offline button').trigger('click')
    await flushPromises()
    expect(w.find('.session-act--restore').exists()).toBe(true)
    expect(w.find('.session-empty--offline').exists()).toBe(false)
    expect(w.findComponent(CheckpointDropdown).props('offline')).toBe(true)
    expect(w.find('.cp-trigger').text()).toContain('未完成 (1)')
  })

  it('Esc 完整回焦契约：子菜单优先消费 Esc，再次按 Esc 关闭抽屉并将焦点还给触发源按钮', async () => {
    const triggerBtn = document.createElement('button')
    triggerBtn.textContent = '打开智脑'
    document.body.appendChild(triggerBtn)
    triggerBtn.focus()
    expect(document.activeElement).toBe(triggerBtn)

    const w = mount(AiCopilotDrawer, {
      attachTo: document.body,
      props: { open: false },
    })

    // 打开抽屉 → 记住触发源焦点并把焦点移入抽屉
    await w.setProps({ open: true })
    await flushPromises()
    expect(document.activeElement).toBe(w.find('aside.ai-drawer').element)

    // 先打开子下拉菜单 CheckpointDropdown，按一次 Esc 仅关闭子菜单不关闭抽屉
    await w.find('.cp-trigger').trigger('click')
    expect(w.find('.cp-menu').exists()).toBe(true)
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', cancelable: true }))
    await flushPromises()
    expect(w.find('.cp-menu').exists()).toBe(false)
    expect(w.emitted('close')).toBeUndefined()

    // 再次按 Esc 关闭抽屉，触发 close 事件并把焦点精确归还触发源按钮
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', cancelable: true }))
    await flushPromises()
    expect(w.emitted('close')).toHaveLength(1)
    expect(document.activeElement).toBe(triggerBtn)

    w.unmount()
    triggerBtn.remove()
  })

  it('待命工作区与结构化研判报告均呈现四席投委会（技术微结构/基本面催化/资金席位/首席风控官 Veto）及可点击证据溯源芯片', async () => {
    const openPanelSpy = vi.fn()
    registerWorkbench({
      openPanel: openPanelSpy,
      captureLayout: () => ({}),
      applyLayout: () => {},
      resetToDefault: () => {},
      applyDesk: () => false,
      undoLayout: () => false,
      redoLayout: () => false,
      popoutPanel: () => {},
      activePanelId: () => undefined,
      panels: [],
      desks: [],
    } satisfies WorkbenchApi)

    let analyzeCtrl!: ControlledHandle
    sseMocks.streamBrainAnalyze.mockImplementation((_body: unknown, opts: SseRequestOptions) => {
      analyzeCtrl = makeControlledStream(opts, 'thr-committee-1')
      return analyzeCtrl.handle
    })

    const w = mountDrawer({ open: true })
    await flushPromises()

    // 1. 待命态渲染四席投委会，严守 没取到 != 0（每席均为 —）
    const idleRoles = w.findAll('.role-card')
    expect(idleRoles).toHaveLength(4)
    for (const role of ['技术微结构', '基本面催化', '资金席位', '首席风控官 Veto']) {
      expect(w.text()).toContain(role)
    }

    // 点击「首席风控官 Veto」触发深度研判
    await idleRoles[3].trigger('click')
    expect(sseMocks.streamBrainAnalyze).toHaveBeenCalledWith(
      expect.objectContaining({ symbol: '600519.SH', mode: 'deep' }),
      expect.objectContaining({ throttleMs: 50 }),
    )

    // 2. 推送结构化研判与辩论结果，验证四席裁决与可点击证据芯片
    const doneEv: SseTerminalEvent = {
      event: 'done',
      id: '10',
      threadId: 'thr-committee-1',
      status: 'done',
      mode: 'deep',
      symbol: '600519.SH',
      decisionId: 501,
      analysis: {
        symbol: '600519.SH',
        composite: 78,
        rule_score: 74,
        verdict: 'watch',
        summary: '放量突破但需警惕高位分歧 F:main_net',
        dims: [
          { dim: 'technical', score: 82, comment: '突破20日均线，OFI 转正' },
          { dim: 'news', score: 75, comment: '业绩预告超预期 N:205' },
          { dim: 'capital', score: 68, comment: '机构席位净买 F:lhb_inst_net' },
        ],
        risks: ['高位换手放大'],
      },
      debate: {
        bull_thesis: [{ point: '量价共振', evidence: ['F:lhb_net'], confidence: 80, round: 1 }],
        bear_premortem: [{ failure_mode: '量能衰减', trigger: '跌破 1470.00 元', severity: 'high', evidence: ['N:205'], round: 1 }],
        invalidation_redline: '跌破 1470.00 元即逻辑证伪',
        disagreement_score: 40,
        judge_summary: '轻仓试错',
        judge_evidence: ['F:lhb_net'],
      },
      answer: null,
      validation: {
        passed: true,
        degraded: false,
        repairAttempted: false,
        repairSucceeded: false,
        checks: [],
        failedCount: 0,
        summary: '校验通过',
      },
      inlineCards: [],
      missingTasks: [],
      tokenUsage: emptyTelemetry(),
      raw: {},
    }
    analyzeCtrl.options.onDone?.(doneEv)
    analyzeCtrl.resolve(doneEv)
    await flushPromises()

    const committeeCards = w.findAll('.committee-card')
    expect(committeeCards).toHaveLength(4)
    expect(committeeCards[0].text()).toContain('技术微结构')
    expect(committeeCards[0].text()).toContain('82')
    expect(committeeCards[1].text()).toContain('基本面催化')
    expect(committeeCards[1].text()).toContain('75')
    expect(committeeCards[2].text()).toContain('资金席位')
    expect(committeeCards[2].text()).toContain('68')
    expect(committeeCards[3].text()).toContain('首席风控官 Veto')
    expect(committeeCards[3].text()).toContain('红线警戒')
    expect(committeeCards[3].text()).toContain('跌破 1470.00 元即逻辑证伪')

    // 3. 点击可交互证据引用芯片，校验精准溯源路由与事件派发
    const jumpSpy = vi.fn()
    window.addEventListener('nt:evidence-jump', jumpSpy)

    const citeButtons = w.findAll('.cite-strip .cite-chip')
    expect(citeButtons.length).toBeGreaterThanOrEqual(2)
    const newsChip = citeButtons.find((b) => b.text().includes('N:205'))
    expect(newsChip).toBeDefined()
    await newsChip!.trigger('click')
    expect(openPanelSpy).toHaveBeenCalledWith('intel', { symbol: '600519.SH', highlight: 'N:205' })

    const lhbChip = citeButtons.find((b) => b.text().includes('F:lhb_net'))
    expect(lhbChip).toBeDefined()
    await lhbChip!.trigger('click')
    expect(useF10Store().open).toBe(true)
    expect(useF10Store().tab).toBe('chips')
    expect(jumpSpy).toHaveBeenCalledTimes(2)

    window.removeEventListener('nt:evidence-jump', jumpSpy)
    unregisterWorkbench()
  })

  it('数据诚实纪律：禁止硬编码 verified:true、禁止编造 85/55/30 空方权重与 100-disagreement 裁决信念', () => {
    const bundleNoVal = mapDebatePayloadToBundle(
      {
        bull_thesis: [{ point: '量价齐升', evidence: ['F:close'], confidence: 76, round: 1 }],
        bear_premortem: [{ failure_mode: '高位滞涨', trigger: '跌破 1480', severity: 'high', evidence: ['F:vol'], round: 1 }],
        invalidation_redline: '跌破 1480 元',
        disagreement_score: 35,
        judge_summary: '分歧中等',
        judge_evidence: ['F:close'],
      },
      '600519.SH',
      null,
    )
    expect(bundleNoVal?.bear?.confidence).toBeNull()
    expect(bundleNoVal?.bear?.severity).toBe('high')
    expect(bundleNoVal?.judge?.conviction).toBeNull()
    expect(bundleNoVal?.judge?.disagreementScore).toBe(35)
    expect(bundleNoVal?.bull?.citations?.[0]?.verified).toBeUndefined()

    const bundleFailedCheck = mapDebatePayloadToBundle(
      {
        bull_thesis: [{ point: '量价齐升', evidence: ['F:close'], confidence: 76, round: 1 }],
        bear_premortem: [],
        judge_summary: '测试',
      },
      '600519.SH',
      {
        passed: false,
        degraded: true,
        repairAttempted: false,
        repairSucceeded: false,
        checks: [{ id: 'c1', kind: 'evidence_grounding', field: 'bull', claim: 'F:close', expected: 'valid', passed: false, severity: 'error', message: '未命中 F:close' }],
        failedCount: 1,
        summary: '校验失败',
      },
    )
    expect(bundleFailedCheck?.bull?.citations?.[0]?.verified).toBe(false)

    // 上下文挂载序列化严守 64 rune pane 与 500 rune question 上限
    const ser = serializeAskWithContext({
      question: '分析风险',
      attachments: [
        { id: 'ctx-pos', kind: 'position', paneTag: 'pos', label: '持仓', summary: '持仓1000股 可卖500 T+1锁500', enabled: true },
      ],
    })
    expect(ser.pane).toBe('ai-copilot|pos')
    expect(ser.question).toContain('[上下文] 持仓:')
    expect(ser.question.endsWith('分析风险')).toBe(true)
    expect(Array.from(ser.question).length).toBeLessThanOrEqual(500)
  })

  it('无标的时不静默回落 600519.SH；支持牛/熊/裁决/四席实时流式通道、标的错配横幅、新会话清空、错误内联重试与 done 快照恢复', async () => {
    // 1. 清空全局标的：绝不回落 600519.SH
    useSymbolStore().code = ''
    const wEmpty = mountDrawer({ open: true })
    await flushPromises()
    expect(wEmpty.text()).toContain('未选标的')
    expect(wEmpty.text()).not.toContain('600519.SH')
    const analyzeBtnEmpty = wEmpty.findAll('button').find((b) => b.text().trim() === '深研')!
    expect(analyzeBtnEmpty.attributes('disabled')).toBeDefined()
    wEmpty.unmount()

    // 2. 选定 300750.SZ，验证 bull/bear/judge/committee_* 流式通道直达 NtDebatePanel
    useSymbolStore().setSymbol('300750.SZ', 'test')
    const doneCp: RunCheckpoint = {
      ...SAMPLE_CHECKPOINT,
      threadId: 'thr-done-restore',
      symbol: '600519.SH',
      mode: 'deep',
      status: 'done',
      completedStages: [
        {
          stage: 'dimension',
          agent: '4d_analysts',
          tool: 'llm.4d_parallel',
          status: 'ok',
          elapsedMs: 650,
          output: { analysis: { symbol: '600519.SH', composite: 81, summary: '历史快照恢复结论' } },
          at: '2026-12-24T09:40:00Z',
        },
      ],
    }
    sseMocks.listBrainCheckpoints.mockResolvedValue([doneCp])
    sseMocks.getBrainCheckpoint.mockResolvedValue(doneCp)

    let ctrl!: ControlledHandle
    sseMocks.streamBrainAnalyze.mockImplementation((_body: unknown, opts: SseRequestOptions) => {
      ctrl = makeControlledStream(opts, 'thr-stream-debate')
      return ctrl.handle
    })

    const w = mountDrawer({ open: true })
    await flushPromises()

    // 点击历史 done 会话「查看」恢复快照（走 getBrainCheckpoint，不调 streamBrainAnalyze）
    const restoreBtn = w.findAll('.session-act--restore')[0]
    expect(restoreBtn).toBeDefined()
    await restoreBtn.trigger('click')
    await flushPromises()
    expect(sseMocks.getBrainCheckpoint).toHaveBeenCalledWith('thr-done-restore')
    expect(w.text()).toContain('历史快照恢复结论')
    expect(restoreCheckpointSnapshot(doneCp).analysis?.score).toBe(81)

    // 新会话清空
    await w.find('button[aria-label="新会话 / 清空"]').trigger('click')
    await flushPromises()
    expect(w.text()).not.toContain('历史快照恢复结论')

    // 发起深度研判并推送 bull / bear / committee_technical 流式通道
    await w.findAll('button').find((b) => b.text().trim() === '深研')!.trigger('click')
    ctrl.options.onTokenDelta?.({
      event: 'token_delta',
      id: 'd1',
      threadId: 'thr-stream-debate',
      channel: 'bull',
      delta: '[R1 多头 置信80] 放量突破前高',
      batchCount: 1,
    })
    ctrl.options.onTokenDelta?.({
      event: 'token_delta',
      id: 'd2',
      threadId: 'thr-stream-debate',
      channel: 'committee_technical',
      delta: '[TechnicalMicroAnalyst bullish 确信82] 均线多头排列',
      batchCount: 1,
    })
    await flushPromises()
    expect(w.findComponent(NtDebatePanel).exists()).toBe(true)
    expect(w.text()).toContain('放量突破前高')
    expect(w.text()).toContain('均线多头排列')

    // 触发失败后 .err-box 提供内联「重试」与「切极速 7B 重试」
    ctrl.options.onFailed?.({
      event: 'failed',
      id: 'f1',
      threadId: 'thr-stream-debate',
      status: 'failed',
      error: '模型响应超时',
      raw: {},
    })
    ctrl.resolve(null)
    await flushPromises()
    expect(w.find('.err-box').text()).toContain('模型响应超时')
    expect(w.find('.err-btn--fast').exists()).toBe(true)

    // 切标的触发标的错配横幅
    useSymbolStore().setSymbol('000001.SZ', 'test')
    await flushPromises()
    expect(w.find('.mismatch-banner').exists()).toBe(true)
    expect(w.find('.mismatch-banner').text()).toContain('300750.SZ')
    expect(w.find('.mismatch-banner').text()).toContain('000001.SZ')

    // 上下文挂载条 + 500 字计数器 + `/` 斜杠快指
    useAiRequestStore().pinContext({ id: 'sig-1', kind: 'signal', label: '首板信号', summary: '评分88' })
    await flushPromises()
    expect(w.find('.ctx-bar').text()).toContain('首板信号')
    expect(w.find('.rune-counter').text()).toContain('/500')
    await w.find('.ask-input').setValue('/de')
    await flushPromises()
    expect(w.find('.slash-menu').exists()).toBe(true)
    expect(w.find('.slash-menu').text()).toContain('/deep')
  })

  it('CopilotTelemetryStrip 支持 is-paused / is-aborted 态与 prompt/completion/stageLatencyMs 明细提示；InlineActionCard 支持模式感知智能联动、add_watchlist 与 create_conditional_plan', async () => {
    const strip = mount(CopilotTelemetryStrip, {
      props: {
        stages: buildInitialStages('standard', 'analyze'),
        telemetry: {
          promptTokens: 320,
          completionTokens: 180,
          totalTokens: 500,
          toolCalls: 2,
          llmCalls: 1,
          elapsedMs: 950,
          stageLatencyMs: { facts: 120, synthesis: 830 },
        },
        runStatus: 'paused',
      },
    })
    expect(strip.find('.telemetry-strip').classes()).toContain('is-paused')
    expect(strip.text()).toContain('已暂停')
    expect(strip.html()).toContain('输入 320')
    expect(strip.html()).toContain('事实采集 120ms')
    await strip.setProps({ runStatus: 'aborted' })
    expect(strip.find('.telemetry-strip').classes()).toContain('is-aborted')
    expect(strip.text()).toContain('已中止')
    strip.unmount()

    // InlineActionCard 模式感知：优先 shell-bridge.openPanel，不误踢出 Cockpit
    const bridgeOpenSpy = vi.fn()
    const dockOpenSpy = vi.fn()
    registerShellBridge({ openPanel: bridgeOpenSpy })
    registerWorkbench({
      openPanel: dockOpenSpy,
      captureLayout: () => ({}),
      applyLayout: () => {},
      resetToDefault: () => {},
      applyDesk: () => false,
      undoLayout: () => false,
      redoLayout: () => false,
      popoutPanel: () => {},
      activePanelId: () => undefined,
      panels: [],
      desks: [],
    } satisfies WorkbenchApi)

    const evCard = mount(InlineActionCard, { props: { card: SAMPLE_CARDS[2] } })
    await evCard.findAll('.jump-chip').find((b) => b.text().includes('风控链'))!.trigger('click')
    expect(bridgeOpenSpy).toHaveBeenCalledWith('risk-chain', { symbol: '600519.SH' })
    expect(dockOpenSpy).not.toHaveBeenCalled()
    evCard.unmount()

    // create_conditional_plan 严守 autoExecute: false
    const planSpy = vi.fn()
    window.addEventListener('nt:prefill-conditional-plan', planSpy)
    const planCard = mount(InlineActionCard, {
      props: {
        card: {
          id: 'card-plan-1',
          type: 'create_conditional_plan',
          title: '条件执行计划 · 510300.SH',
          subtitle: '回踩均线触发',
          symbol: '510300.SH',
          readOnlyPrefill: true,
          autoExecute: false,
          payload: { entry_low: 4.125, entry_high: 4.155, stop_loss: 4.02, take_profit: 4.35, signal_id: 12 },
        },
      },
    })
    expect(planCard.text()).toContain('4.125–4.155')
    await planCard.findAll('button').find((b) => b.text().includes('预填条件计划'))!.trigger('click')
    expect(planSpy).toHaveBeenCalledTimes(1)
    expect((planSpy.mock.calls[0][0] as CustomEvent).detail).toMatchObject({
      symbol: '510300.SH',
      autoExecute: false,
      readOnlyPrefill: true,
    })
    window.removeEventListener('nt:prefill-conditional-plan', planSpy)
    planCard.unmount()

    resetShellBridge()
    unregisterWorkbench()
  })
})
