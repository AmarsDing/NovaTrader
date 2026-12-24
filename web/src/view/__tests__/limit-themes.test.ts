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
    expect(groups.find((g) => g.name === '未归属板块')!.members[0]!.symbol).toBe('B')
    expect(groups.some((g) => g.name === '融资融券')).toBe(false)
  })
})

describe('A股连板梯队、非ST/ST广度、炸板池与跌停池（Wave 2 Track C）', () => {
  it('正确提取 getLadder 1→2 / 2→3 / 3+ 晋级率，无样本严格返回 null', async () => {
    const { extractLadderPromotions } = await import('@/view/limit-themes')
    const promos = extractLadderPromotions({
      days: [
        {
          tradeDate: '2026-12-24',
          steps: [
            { fromHeight: 1, sample: 40, succeeded: 10, rate: 0.25 },
            { fromHeight: 2, sample: 8, succeeded: 4, rate: 0.5 },
            { fromHeight: 3, sample: 0, succeeded: 0, rate: 0 },
          ],
        },
      ],
      total: [],
    })
    expect(promos.map((p) => ({ label: p.label, rate: p.rate }))).toEqual([
      { label: '1→2', rate: 0.25 },
      { label: '2→3', rate: 0.5 },
      { label: '3+晋级', rate: null },
    ])
  })

  it('按高度分组空间板/N连板/首板，计算封流比与非ST/ST广度，并严格区分炸板池与跌停池', async () => {
    const {
      buildBrokenPool,
      buildLimitDownPool,
      groupLimitLadder,
      summarizeLimitBreadth,
    } = await import('@/view/limit-themes')

    const upBoards: LimitBoard[] = [
      { ...b('600001.SH', 4, 'SEALED', '09:31'), sealAmount: 1e8 },
      { ...b('000001.SZ', 2, 'SEALED', '09:45'), sealAmount: 5e7 },
      { ...b('000002.SZ', 1, 'SEALED', '10:02'), sealAmount: null },
      { ...b('300001.SZ', 2, 'BROKEN', '09:35'), openCount: 3, lastBreakAt: '14:12' },
    ]
    const downBoards: LimitBoard[] = [
      {
        symbol: '600999.SH',
        tradeDate: '2026-12-24',
        direction: 'DOWN',
        status: 'SEALED',
        limitPrice: 8.1,
        firstSealAt: '09:30',
        lastSealAt: '09:30',
        openCount: 0,
        sealAmount: 2e7,
        consecutive: 2,
        asOf: '',
      },
    ]
    const meta = (sym: string) => {
      if (sym === '600001.SH') return { name: '龙一科技', isSt: false, circMv: 2e9 }
      if (sym === '000002.SZ') return { name: '*ST示例', isSt: true, circMv: 1e9 }
      return { name: '普通股', isSt: false, circMv: null }
    }

    const breadth = summarizeLimitBreadth(upBoards, downBoards, meta)
    expect(breadth).toMatchObject({
      totalUp: 4,
      sealedUp: 3,
      brokenUp: 1,
      nonStSealed: 2,
      stSealed: 1,
      downCount: 1,
      maxHeight: 4,
    })
    expect(breadth.brokenRate).toBeCloseTo(0.25, 4)

    const tiers = groupLimitLadder(upBoards, meta)
    expect(tiers.map((t) => t.label)).toEqual(['空间板 · 4板', '2连板', '首板'])
    expect(tiers[0]!.items[0]!.sealFloatRatio).toBeCloseTo(0.05, 4)
    expect(tiers[1]!.items[0]!.sealFloatRatio).toBeNull()

    const broken = buildBrokenPool(upBoards, meta)
    expect(broken).toHaveLength(1)
    expect(broken[0]).toMatchObject({ symbol: '300001.SZ', openCount: 3, lastBreakAt: '14:12' })

    const down = buildLimitDownPool(downBoards, meta)
    expect(down).toHaveLength(1)
    expect(down[0]).toMatchObject({ symbol: '600999.SH', status: 'sealed', consecutive: 2 })
  })
})
