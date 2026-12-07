import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'

const requestMock = vi.fn()
vi.mock('@/api/http', () => ({
  request: (...args: unknown[]) => requestMock(...args),
}))

import { analyzeBrain, askBrain } from '../brain'

describe('brain V2 契约归一（brain.proto 对齐）', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    requestMock.mockReset()
  })

  it('analyzeBrain 提取 decisionId / compositeScore / aiDegraded 与嵌套维度理由', async () => {
    requestMock.mockResolvedValue({
      decisionId: '38226',
      symbol: '600519.SH',
      compositeScore: 0,
      ruleScore: 68,
      aiDegraded: true,
      phase: 'RECOVER',
      reason: '模型不可用，退回规则分',
      dimensions: [
        { dim: 'technical', score: 0, source: 'failed', reasons: [] },
        { dim: 'news', score: 50, source: 'rule', reasons: [{ text: '缺少消息面数据，按中性处理', evidence: [] }] },
      ],
    })
    const res = await analyzeBrain({ symbol: '600519.SH' })
    expect(res.decisionId).toBe('38226')
    expect(res.score).toBe(0)
    expect(res.ruleScore).toBe(68)
    expect(res.aiDegraded).toBe(true)
    expect(res.verdict).toBe('RECOVER')
    expect(res.dimensions[0].comment).toBe('模型未调用')
    expect(res.dimensions[1].comment).toBe('缺少消息面数据，按中性处理')
  })

  it('askBrain 兼容 proto evidence 数组并透传 aiDegraded / reason', async () => {
    requestMock.mockResolvedValue({
      decision_id: '38226',
      answer: '量价齐升，注意高位分歧。',
      evidence: ['N:22833', 'F:close'],
      ai_degraded: false,
      reason: '',
    })
    const reply = await askBrain({ decision_id: 38226, question: '风险点？', pane: 'ai-copilot' })
    expect(reply.decisionId).toBe('38226')
    expect(reply.answer).toContain('量价齐升')
    expect(reply.citations).toEqual(['N:22833', 'F:close'])
    expect(reply.aiDegraded).toBe(false)
  })
})
