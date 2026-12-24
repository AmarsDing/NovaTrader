import { describe, expect, it } from 'vitest'
import { normalizeRegRisk } from '@/api/market'
import type { IntelItem } from '@/api/intel'
import { holdingRiskFlags } from '@/view/holding-risk'

const item = (eventType: string): IntelItem => ({ id: '1', title: 't', time: '', sentiment: null, importance: null, source: '', kind: 'announcement', eventType })

describe('持仓监管风险告警', () => {
  it('没有风险时不提醒', () => {
    expect(holdingRiskFlags('A', normalizeRegRisk({ status: 'normal', threshold: 20 }), [item('buyback')])).toBeNull()
    expect(holdingRiskFlags('A', null, [])).toBeNull()
  })

  it('接近异常波动和减持公告为留意，同类公告只提一次', () => {
    const f = holdingRiskFlags('A', normalizeRegRisk({ status: 'near', threshold: 20, dev3: 15.2 }), [item('holding_decrease'), item('holding_decrease')])
    expect(f).toMatchObject({ level: 'warn' })
    expect(f!.reasons).toEqual(['接近异常波动（3 日偏离 +15.2 / ±20）', '近 30 天有减持公告'])
  })

  it('风险警示、已达异常波动、处罚为高，排在前面', () => {
    const f = holdingRiskFlags('A', normalizeRegRisk({ st: true, status: 'abnormal', threshold: 12, dev3: -13 }), [item('unlock'), item('penalty')])
    expect(f!.level).toBe('danger')
    expect(f!.reasons.slice(0, 3)).toEqual(['风险警示（ST）', '已达异常波动（3 日偏离 -13.0 / ±12）', '近 30 天有处罚公告'])
  })
})
