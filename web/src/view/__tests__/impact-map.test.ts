import { describe, expect, it } from 'vitest'
import { downDomains, IMPACT_MAP, impactOf, impactUnion } from '@/view/impact-map'

describe('影响面登记（N-09）', () => {
  it('每个数据域只登记一次', () => {
    const domains = IMPACT_MAP.map((e) => e.domain)
    expect(new Set(domains).size).toBe(domains.length)
  })

  it('同一域只要有一个源在线就不算断；未启用的源不参与', () => {
    const src = [
      { domain: 'snapshot', kind: '', enabled: true, ok: false },
      { domain: 'snapshot', kind: '', enabled: true, ok: true },
      { domain: 'limit_pool', kind: '', enabled: true, ok: false },
      { domain: 'macro', kind: '', enabled: false, ok: false },
    ]
    expect(downDomains(src, (s) => s.ok)).toEqual(['limit_pool'])
  })

  it('合并影响时去重并保留登记顺序', () => {
    const u = impactUnion(['limit_pool', 'sector', 'unknown_domain'])
    expect(u.templates).toEqual(['first_board_weak2strong', 'leader_relay'])
    expect(u.blocks).toContain('情报与追踪 · 涨停题材')
    expect(u.blocks.filter((b) => b === '情报与追踪 · 涨停题材')).toHaveLength(1)
    expect(impactOf('unknown_domain')).toBeNull()
  })

  it('包含 hsgt_top10 沪深股通十大域影响登记', () => {
    const entry = impactOf('hsgt_top10')
    expect(entry).not.toBeNull()
    expect(entry?.brain).toBe('资金面')
    expect(entry?.blocks.length).toBeGreaterThan(0)
  })
})
