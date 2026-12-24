/**
 * 智脑固定任务请求（业务深度方案第一期 D6–D7，2026-12-07）：任何页面要「问智脑」时不直接打开抽屉，
 * 而是在这里登记一个任务，由工作台打开随行智脑抽屉，抽屉按任务类型执行并给出固定结构的结果。
 * 任务类型：
 * - diagnose 诊断这只票：四维研判（盘面、题材、资金、风险）；
 * - explain  解释这条信号：带上规则分、智脑分、四维与三价，请智脑逐项说明；
 * - mine     今天和我有关的事：持仓与关注池的情报、异动、风险汇总；
 * - event    事件推演：一条消息可能影响的题材与个股，以及历史同类情况。
 * 大模型只给评分与理由，不给价格和仓位，不下单。
 *
 * 新增 pinnedContexts（显式上下文钉选）：允许用户从任意面板钉选信号/持仓/事件/指标卡片，
 * 随 Copilot 追问一并拼入受控字数上限内的 pane/question 上下文。
 */
import { defineStore } from 'pinia'
import { ref } from 'vue'

export type AiTask = 'diagnose' | 'explain' | 'mine' | 'event'

export interface AiRequest {
  task: AiTask
  symbol?: string
  /** 任务上下文：信号要点、消息标题、持仓清单等，拼进问题里 */
  context?: string
  /** 每次登记自增，抽屉据此判断是不是新任务 */
  nonce: number
}

export interface PinnedContext {
  id: string
  /** 来源分类：symbol | signal | holding | event | rule | metric | custom */
  kind: string
  /** 展示胶囊短标题 */
  label: string
  /** 供 Copilot 注入的结构化上下文摘要 */
  summary: string
  symbol?: string
  pinnedAt: number
}

export type PinnedContextDraft = Omit<PinnedContext, 'pinnedAt'> & { pinnedAt?: number }

export const MAX_PINNED_CONTEXTS = 8

export const AI_TASK_LABEL: Record<AiTask, string> = {
  diagnose: '诊断这只票',
  explain: '解释这条信号',
  mine: '今天和我有关的事',
  event: '事件推演',
}

export const useAiRequestStore = defineStore('ai-request', () => {
  const current = ref<AiRequest | null>(null)
  const pinnedContexts = ref<PinnedContext[]>([])
  let seq = 0

  function ask(task: AiTask, symbol?: string, context?: string) {
    current.value = { task, symbol, context, nonce: ++seq }
  }

  /** 钉选一条作用域上下文（同 id 幂等更新，超出上限按最旧淘汰）。 */
  function pinContext(draft: PinnedContextDraft): PinnedContext | null {
    const id = draft.id.trim()
    const label = draft.label.trim()
    const summary = draft.summary.trim()
    if (!id || (!label && !summary)) return null
    const entry: PinnedContext = {
      id,
      kind: draft.kind.trim() || 'custom',
      label: label || id,
      summary: summary || label,
      ...(draft.symbol?.trim() ? { symbol: draft.symbol.trim() } : {}),
      pinnedAt: draft.pinnedAt ?? Date.now(),
    }
    const idx = pinnedContexts.value.findIndex((item) => item.id === id)
    if (idx >= 0) {
      pinnedContexts.value.splice(idx, 1, entry)
    } else {
      pinnedContexts.value.push(entry)
      if (pinnedContexts.value.length > MAX_PINNED_CONTEXTS) {
        pinnedContexts.value.splice(0, pinnedContexts.value.length - MAX_PINNED_CONTEXTS)
      }
    }
    return entry
  }

  /** 移除指定 id 的钉选上下文。 */
  function unpinContext(id: string): boolean {
    const key = id.trim()
    const before = pinnedContexts.value.length
    pinnedContexts.value = pinnedContexts.value.filter((item) => item.id !== key)
    return pinnedContexts.value.length < before
  }

  /** 清空全部钉选上下文。 */
  function clearPinnedContexts(): void {
    pinnedContexts.value = []
  }

  return {
    current,
    pinnedContexts,
    ask,
    pinContext,
    unpinContext,
    clearPinnedContexts,
  }
})

/** 把任务转成发给 /api/brain/ask 的问题；diagnose 走四维研判接口，不在这里拼问题。 */
/** 后端追问接口的问题上限是 500 字，上下文截到 260 字，整句再兜底截到 500。 */
export const MAX_QUESTION = 500

export function questionOf(req: AiRequest): string {
  return questionText(req).slice(0, MAX_QUESTION)
}

/** 将钉选上下文压缩序列化为有界字符串，安全拼入 /api/brain/ask 的 pane 或 context 字段。 */
export function formatPinnedContextsSummary(items: readonly PinnedContext[], maxChars = 240): string {
  if (!items.length || maxChars <= 0) return ''
  return items
    .map((item) => {
      const head = item.symbol ? `[${item.label} ${item.symbol}]` : `[${item.label}]`
      return `${head} ${item.summary}`
    })
    .join('；')
    .slice(0, maxChars)
}

function questionText(req: AiRequest): string {
  const sym = req.symbol || ''
  const ctx = (req.context || '').trim().slice(0, 260)
  switch (req.task) {
    case 'explain':
      return `请逐项解释 ${sym} 这条信号的评分依据：哪几维支持、哪几维反对、最大的风险是什么。信号要点：${ctx}。只解释评分与理由，不要给价格和仓位建议。`
    case 'mine':
      return `汇总今天和我有关的事：持仓与关注池里的情报、异动、风险，按需要处理的紧急程度排序，每条一句话。范围：${ctx || '当前持仓与关注池'}。`
    case 'event':
      return `这条消息可能影响哪些题材和个股？历史上同类消息之后相关股票通常怎么走？消息：${ctx}${sym ? `（相关标的 ${sym}）` : ''}。只做推演与引用证据，不要给交易指令。`
    default:
      return `分析 ${sym} 当前的核心催化与主要风险`
  }
}
