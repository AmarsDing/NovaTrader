import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, describe, expect, it } from 'vitest'
import {
  formatPinnedContextsSummary,
  MAX_PINNED_CONTEXTS,
  MAX_QUESTION,
  questionOf,
  useAiRequestStore,
} from '@/stores/ai-request'

beforeEach(() => setActivePinia(createPinia()))

describe('questionOf', () => {
  it('上下文很长时问题也不超过后端 500 字上限', () => {
    const q = questionOf({ task: 'mine', context: '600000.SH、'.repeat(200), nonce: 1 })
    expect(q.length).toBeLessThanOrEqual(MAX_QUESTION)
    expect(questionOf({ task: 'explain', symbol: 'A', context: '规则分 80', nonce: 2 })).toContain('规则分 80')
  })
})

describe('W1-T2 pinnedContexts 上下文钉选', () => {
  it('支持 pinContext（同 id 幂等更新与上限淘汰）、unpinContext 与 clearPinnedContexts', () => {
    const store = useAiRequestStore()
    store.pinContext({ id: 'sig-1', kind: 'signal', label: '首板信号', summary: '总分 88', symbol: '600519.SH' })
    expect(store.pinnedContexts).toHaveLength(1)

    // 同 id 更新不重复
    store.pinContext({ id: 'sig-1', kind: 'signal', label: '首板信号', summary: '总分 92', symbol: '600519.SH' })
    expect(store.pinnedContexts).toHaveLength(1)
    expect(store.pinnedContexts[0].summary).toBe('总分 92')

    const summary = formatPinnedContextsSummary(store.pinnedContexts)
    expect(summary).toContain('600519.SH')
    expect(summary).toContain('总分 92')

    expect(store.unpinContext('sig-1')).toBe(true)
    expect(store.unpinContext('missing')).toBe(false)
    expect(store.pinnedContexts).toHaveLength(0)

    for (let i = 1; i <= MAX_PINNED_CONTEXTS + 2; i += 1) {
      store.pinContext({ id: `ctx-${i}`, kind: 'metric', label: `项${i}`, summary: `值${i}` })
    }
    expect(store.pinnedContexts).toHaveLength(MAX_PINNED_CONTEXTS)
    expect(store.pinnedContexts[0].id).toBe('ctx-3')

    store.clearPinnedContexts()
    expect(store.pinnedContexts).toEqual([])
  })
})
