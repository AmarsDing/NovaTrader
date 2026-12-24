import { describe, expect, it } from 'vitest'
import { MAX_QUESTION, questionOf } from '@/stores/ai-request'

describe('questionOf', () => {
  it('上下文很长时问题也不超过后端 500 字上限', () => {
    const q = questionOf({ task: 'mine', context: '600000.SH、'.repeat(200), nonce: 1 })
    expect(q.length).toBeLessThanOrEqual(MAX_QUESTION)
    expect(questionOf({ task: 'explain', symbol: 'A', context: '规则分 80', nonce: 2 })).toContain('规则分 80')
  })
})
