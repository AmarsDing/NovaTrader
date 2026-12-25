import { describe, expect, it } from 'vitest'
import { phaseName } from '../format'
import { GLOSSARY, glossaryText, searchGlossary } from '../glossary'

describe('术语表', () => {
  it('主名与别名全局唯一，一个词只有一种解释', () => {
    const names = GLOSSARY.flatMap((e) => [e.term, ...(e.aliases ?? [])]).map((n) => n.toLowerCase())
    expect(new Set(names).size).toBe(names.length)
  })

  it('缩写大小写不敏感；没收录的返回空串，不编解释', () => {
    expect(glossaryText('vpin')).toBe(glossaryText('知情交易概率'))
    expect(glossaryText('不存在的词')).toBe('')
  })

  it('解释短到能放进提示框，且不许诺收益', () => {
    for (const e of GLOSSARY) {
      expect(`${e.plain}${e.read ?? ''}`.length, e.term).toBeLessThanOrEqual(110)
      expect(`${e.plain}${e.read ?? ''}`, e.term).not.toMatch(/稳赚|必涨|保证盈利/)
    }
  })

  it('按别名也搜得到', () => {
    expect(searchGlossary('hitl').map((e) => e.term)).toContain('待你裁决')
  })
})

it('情绪阶段两种大小写都出中文（监控页曾露出英文 warm）', () => {
  expect(phaseName('warm')).toBe('升温')
  expect(phaseName('WARM')).toBe('升温')
})
