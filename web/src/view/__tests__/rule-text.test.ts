import { describe, expect, it } from 'vitest'
import { exprText, extractRule, parseLocalRule, RULE_PRESETS, rulePrompt } from '@/view/rule-text'

describe('一句话选股规则文本', () => {
  const def = {
    version: 1,
    name: 'dsl_vol',
    filter: {
      op: 'and',
      args: [
        { op: 'gt', args: [{ op: 'field', name: 'vol_ratio' }, { op: 'num', num: 3 }] },
        { op: 'or', args: [{ op: 'gte', args: [{ op: 'field', name: 'pct_chg' }, { op: 'num', num: 5 }] }, { op: 'eq', args: [{ op: 'field', name: 'limit_streak' }, { op: 'num', num: 1 }] }] },
      ],
    },
  }

  it('翻成中文条件', () => {
    expect(exprText(def.filter)).toBe('量比 > 3 且 （涨跌幅(%) ≥ 5 或 连板数 = 1）')
    expect(exprText({ op: 'gt', args: [{ op: 'field', name: 'last' }, { op: 'ma_close', args: [{ op: 'num', num: 20 }] }] })).toBe('现价 > 20 日均价')
  })

  it('从带代码块的回答里取出规则', () => {
    const r = extractRule('好的：\n```json\n' + JSON.stringify(def) + '\n```\n以上。')
    expect(r?.def.name).toBe('dsl_vol')
    expect(r?.code).toContain('"vol_ratio"')
  })

  it('没有代码块时取第一个对象；不是规则时返回空', () => {
    expect(extractRule('规则 ' + JSON.stringify(def))?.def.name).toBe('dsl_vol')
    expect(extractRule('{"a":1}')).toBeNull()
    expect(extractRule('模型降级')).toBeNull()
  })

  it('提示词带上句子和字段白名单', () => {
    const p = rulePrompt('量比大于 3 的首板')
    expect(p).toContain('量比大于 3 的首板')
    expect(p).toContain('vol_ratio量比')
    expect(p.length).toBeLessThanOrEqual(500)
    expect(rulePrompt('x'.repeat(400)).length).toBeLessThanOrEqual(500)
  })

  it('本地确定性解析常见中文选股句式且未命中时不伪造', () => {
    const r = parseLocalRule('量比大于 3、换手率 5% 到 15% 的首板')
    expect(r).not.toBeNull()
    expect(exprText(r!.def.filter)).toContain('连板数 = 1')
    expect(exprText(r!.def.filter)).toContain('量比 > 3')
    expect(exprText(r!.def.filter)).toContain('换手率(%) ≥ 5')
    expect(exprText(r!.def.filter)).toContain('换手率(%) ≤ 15')
    expect(parseLocalRule('帮我随便推荐一只好股票')).toBeNull()
    expect(RULE_PRESETS.length).toBeGreaterThanOrEqual(4)
  })
})
