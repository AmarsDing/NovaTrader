import { describe, expect, it } from 'vitest'
import { classifyPolicyDelta, policyDeltaBarPct } from '../policy-diff-metrics'

describe('policy-diff-metrics Path Factor 词典标尺校准', () => {
  it('对齐 Go policy_diff.go 阈值（±0.4 边际 / ±1.5 显著），缺失返回 null', () => {
    expect(classifyPolicyDelta(null)).toBeNull()
    expect(classifyPolicyDelta(undefined)).toBeNull()
    expect(classifyPolicyDelta(Number.NaN)).toBeNull()

    expect(classifyPolicyDelta(0.2)?.label).toBe('中性')
    expect(classifyPolicyDelta(-0.35)?.label).toBe('中性')

    expect(classifyPolicyDelta(-0.8)).toMatchObject({ direction: 'dovish', label: '偏鸽', tone: 'up' })
    expect(classifyPolicyDelta(-2.6)).toMatchObject({ direction: 'dovish', label: '显著转鸽', tone: 'up' })

    expect(classifyPolicyDelta(0.9)).toMatchObject({ direction: 'hawkish', label: '偏鹰', tone: 'down' })
    expect(classifyPolicyDelta(3.2)).toMatchObject({ direction: 'hawkish', label: '显著转鹰', tone: 'down' })
  })

  it('采用平滑词典标尺 tanh(|Δ|/3.5)·50%，±1.0 不提前饱和且在 [0.4, 6.0] 单调区分', () => {
    expect(policyDeltaBarPct(null)).toBe(0)
    expect(policyDeltaBarPct(0)).toBe(0)

    const w04 = policyDeltaBarPct(0.4)
    const w10 = policyDeltaBarPct(1.0)
    const w30 = policyDeltaBarPct(3.0)
    const w60 = policyDeltaBarPct(6.0)

    // |delta| = 1.0 绝不可饱和至 50%（旧 [-1, +1] 错误标尺会直接打满 50%）
    expect(w10).toBeLessThan(25)
    expect(w10).toBeGreaterThan(w04)
    expect(w30).toBeGreaterThan(w10)
    expect(w60).toBeGreaterThan(w30)
    expect(w60).toBeLessThanOrEqual(50)
    // 正负对称
    expect(policyDeltaBarPct(-3.0)).toBe(w30)
  })

  it('提炼机构级通稿标题并提取因果图谱联动提示词', async () => {
    const { derivePolicyDocTitle, extractPolicyLinkHints } = await import('../policy-diff-metrics')
    const rec = {
      id: 9,
      sourceDocId: 12,
      prevDocId: 11,
      hawkishDovishDelta: -1.8,
      currStanceScore: -2.0,
      prevStanceScore: -0.2,
      addedPhrases: ['适度宽松', '超常规逆周期调节'],
      removedPhrases: ['稳健中性'],
      changedPairs: [],
      pathSurpriseNote: '央行例会措辞显著转鸽。',
      createdAt: '2026-12-24T01:00:00Z',
    }
    const title = derivePolicyDocTitle(rec)
    expect(title).toContain('高层宏观定调')
    expect(title).toContain('适度宽松')
    const hints = extractPolicyLinkHints(rec)
    expect(hints.rootHint).toBe('macro:policy')
    expect(hints.keywords).toContain('适度宽松')
  })
})
