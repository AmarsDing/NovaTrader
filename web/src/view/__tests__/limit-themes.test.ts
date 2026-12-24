import { describe, expect, it } from 'vitest'
import type { LimitBoard } from '@/api/types/market'
import { groupLimitThemes, themeHistory } from '@/view/limit-themes'

const b = (symbol: string, consecutive: number | null, status = 'SEALED', firstSealAt = '09:40'): LimitBoard => ({
  symbol, tradeDate: '2026-12-04', direction: 'UP', status, limitPrice: 10, firstSealAt, lastSealAt: '', openCount: null, sealAmount: null, consecutive, asOf: '',
})

describe('groupLimitThemes', () => {
  it('每只票归到它所属板块里热度最高的一个，按封板只数排序并选出龙头', () => {
    const groups = groupLimitThemes(
      [b('A', 3), b('B', 1), b('C', 1, 'BROKEN'), b('D', 2, 'SEALED', '09:31'), b('E', 2, 'SEALED', '10:00'), b('F', 1)],
      [
        { symbol: 'A', sectors: [{ code: 'S1', name: '机器人' }, { code: 'S2', name: '芯片' }] },
        { symbol: 'B', sectors: [{ code: 'S1', name: '机器人' }] },
        { symbol: 'C', sectors: [{ code: 'S1', name: '机器人' }] },
        { symbol: 'D', sectors: [{ code: 'S2', name: '芯片' }] },
        { symbol: 'E', sectors: [{ code: 'S2', name: '芯片' }] },
      ],
      [
        { code: 'S2', name: '芯片', rank: 2 } as never,
        { code: 'S1', name: '机器人', rank: 1 } as never,
      ],
    )
    const robot = groups.find((g) => g.name === '机器人')!
    expect(robot.members.map((m) => m.symbol)).toEqual(['A', 'B', 'C'])
    expect(robot).toMatchObject({ sealed: 2, broken: 1, maxHeight: 3, leader: 'A', rank: 1 })
    const chip = groups.find((g) => g.name === '芯片')!
    expect(chip.leader).toBe('D')
    expect(groups.find((g) => g.name === '未归属板块')!.members[0]!.symbol).toBe('F')
  })
})

describe('人工修正与题材历史（N-05）', () => {
  const membership = [
    { symbol: 'A', sectors: [{ code: 'S1', name: '机器人' }] },
    { symbol: 'B', sectors: [{ code: 'S1', name: '机器人' }] },
    { symbol: 'X', sectors: [{ code: 'S1', name: '机器人' }] },
  ]
  const heat = [{ code: 'S1', name: '机器人', rank: 1 } as never]

  it('人工修正的票按修正的题材并组并标出', () => {
    const groups = groupLimitThemes([b('A', 2), b('B', 1)], membership, heat, new Map([['B', '减速器']]))
    const fixed = groups.find((g) => g.name === '减速器')!
    expect(fixed).toMatchObject({ code: '', manual: 1, sealed: 1 })
    expect(fixed.members[0]).toMatchObject({ symbol: 'B', manual: true })
    expect(groups.find((g) => g.name === '机器人')!.members.map((m) => m.symbol)).toEqual(['A'])
  })

  it('历史按天数封板只数；当天修正过的票只算进修正的题材', () => {
    const groups = groupLimitThemes([b('A', 2), b('B', 1)], membership, heat, new Map([['B', '减速器']]))
    const hist = themeHistory(
      groups,
      [
        { date: '2026-12-02', boards: [b('X', 1), b('A', 1, 'BROKEN')], overrides: new Map() },
        { date: '2026-12-03', boards: [b('X', 2), b('A', 1)], overrides: new Map([['A', '减速器']]) },
      ],
      membership,
    )
    expect(hist.get(groups.find((g) => g.name === '机器人')!)).toEqual([1, 1])
    expect(hist.get(groups.find((g) => g.name === '减速器')!)).toEqual([0, 1])
  })
})

describe('属性类板块不算题材', () => {
  it('识别交易资格、指数成分、机构持仓、财务状态和昨日表现类板块', async () => {
    const { isAttributeSector } = await import('@/view/limit-themes')
    for (const n of ['融资融券', '深股通', '机构重仓', '基金减仓', 'QFII重仓', '中证500', '小盘股', '破发股', '昨日高振幅', '2026中报预增', '连续亏损', '高市净率', '低价股']) {
      expect(isAttributeSector(n), n).toBe(true)
    }
    for (const n of ['机器人概念', '人工智能', '央国企改革', '半导体概念', '电子', '商业航天']) {
      expect(isAttributeSector(n), n).toBe(false)
    }
  })

  it('只属于属性板块的票归到未归属板块', () => {
    const groups = groupLimitThemes(
      [b('A', 1), b('B', 1)],
      [
        { symbol: 'A', sectors: [{ code: 'R', name: '融资融券' }, { code: 'S1', name: '机器人' }] },
        { symbol: 'B', sectors: [{ code: 'R', name: '融资融券' }] },
      ],
      [{ code: 'R', name: '融资融券', rank: 1 } as never, { code: 'S1', name: '机器人', rank: 5 } as never],
    )
    expect(groups.find((g) => g.name === '机器人')!.members.map((m) => m.symbol)).toEqual(['A'])
    expect(groups.find((g) => g.name === '未归属板块')!.members.map((m) => m.symbol)).toEqual(['B'])
    expect(groups.some((g) => g.name === '融资融券')).toBe(false)
  })
})
