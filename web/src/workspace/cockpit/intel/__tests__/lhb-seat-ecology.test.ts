import { describe, expect, it } from 'vitest'
import type { LhbSeatProfile } from '@/api/regime'
import {
  buildSeatQuadrantPoints,
  computeSeatExpectedEdge,
  detectEcologyTrapAlerts,
  evaluateSeatWarning,
  formatSeatEdge,
  formatSeatPremium,
  formatSeatWinRate,
  LHB_SEAT_DIMENSIONS,
  normalizeRatio,
  shortSeatName,
  summarizeSeatEcology,
} from '../lhb-seat-ecology'

const SAMPLE_SEATS: LhbSeatProfile[] = [
  {
    seatName: '机构专用',
    seatTag: 'institution',
    winRateT1: 0.64,
    avgPremiumT1: 0.028,
    sampleCnt: 42,
    updatedAt: '2026-12-24T08:00:00Z',
  },
  {
    seatName: '国泰君安证券股份有限公司南京太平南路证券营业部',
    seatTag: 'hot_money',
    winRateT1: 0.58,
    avgPremiumT1: 0.034,
    sampleCnt: 25,
    updatedAt: '2026-12-24T08:00:00Z',
  },
  {
    seatName: '中国国际金融股份有限公司上海分公司',
    seatTag: 'quant',
    winRateT1: 0.42,
    avgPremiumT1: -0.015,
    sampleCnt: 60,
    updatedAt: '2026-12-24T08:00:00Z',
  },
  {
    seatName: '东方财富证券股份有限公司拉萨团结路第二证券营业部',
    seatTag: 'lasa',
    winRateT1: null,
    avgPremiumT1: null,
    sampleCnt: 18,
    updatedAt: '2026-12-24T08:00:00Z',
  },
]

describe('lhb-seat-ecology 四维席位生态纯函数', () => {
  it('按机构/游资/量化/拉萨四维汇总统计，缺失与离线严格返回 null（没取到 != 0）', () => {
    expect(LHB_SEAT_DIMENSIONS.map((d) => d.tag)).toEqual(['institution', 'hot_money', 'quant', 'lasa'])

    const online = summarizeSeatEcology(SAMPLE_SEATS, false)
    expect(online).toHaveLength(4)
    expect(online[0]!.seatCount).toBe(1)
    expect(online[0]!.avgWinRateT1).toBeCloseTo(0.64, 4)
    expect(online[2]!.trapCount).toBe(1)
    // 拉萨席位 winRateT1 / avgPremiumT1 为 null，汇总绝不伪造 0
    expect(online[3]!.seatCount).toBe(1)
    expect(online[3]!.avgWinRateT1).toBeNull()
    expect(online[3]!.avgPremiumT1).toBeNull()

    // 离线态全部维度均返回 null，杜绝显示 0
    const offline = summarizeSeatEcology(SAMPLE_SEATS, true)
    for (const dim of offline) {
      expect(dim.seatCount).toBeNull()
      expect(dim.avgWinRateT1).toBeNull()
      expect(dim.avgPremiumT1).toBeNull()
      expect(dim.totalSamples).toBeNull()
    }
  })

  it('准确标注量化核按钮/高频一日游与拉萨接盘陷阱预警胶囊', () => {
    const instWarn = evaluateSeatWarning(SAMPLE_SEATS[0]!)
    expect(instWarn?.label).toBe('机构锁仓')
    expect(instWarn?.isTrap).toBe(false)

    const hmWarn = evaluateSeatWarning(SAMPLE_SEATS[1]!)
    expect(hmWarn?.label).toBe('游资溢价')
    expect(hmWarn?.isTrap).toBe(false)

    const quantWarn = evaluateSeatWarning(SAMPLE_SEATS[2]!)
    expect(quantWarn?.label).toBe('量化核按钮')
    expect(quantWarn?.tone).toBe('danger')
    expect(quantWarn?.isTrap).toBe(true)

    const lasaWarn = evaluateSeatWarning(SAMPLE_SEATS[3]!)
    expect(lasaWarn?.label).toBe('拉萨接盘')
    expect(lasaWarn?.tone).toBe('danger')
    expect(lasaWarn?.isTrap).toBe(true)

    const alerts = detectEcologyTrapAlerts(SAMPLE_SEATS)
    expect(alerts.map((a) => a.tag)).toEqual(['quant', 'lasa'])
    expect(alerts[0]!.label).toBe('量化主导陷阱')
    expect(alerts[1]!.label).toBe('拉萨天团预警')
  })

  it('精简营业部名称并格式化胜率/溢价，缺失值返回 null', () => {
    expect(shortSeatName('国泰君安证券股份有限公司南京太平南路证券营业部')).toBe('国泰君安证券南京太平南路营业部')
    expect(formatSeatWinRate(0.64)).toBe('64%')
    expect(formatSeatWinRate(64)).toBe('64%')
    expect(formatSeatWinRate(null)).toBeNull()
    expect(formatSeatPremium(0.028)).toBe('+2.80%')
    expect(formatSeatPremium(-0.015)).toBe('-1.50%')
    expect(formatSeatPremium(null)).toBeNull()
  })

  it('修复 [0,1] 与 [0,100] 标尺混算：41% 胜率量化席位编码为 41 时准确触发量化核按钮而非误判高胜率', () => {
    expect(normalizeRatio(0.41)).toBeCloseTo(0.41, 6)
    expect(normalizeRatio(41)).toBeCloseTo(0.41, 6)
    expect(normalizeRatio(null)).toBeNull()

    const quantPctEncoded: LhbSeatProfile = {
      seatName: '某量化高频席位',
      seatTag: 'quant',
      winRateT1: 41,
      avgPremiumT1: 1.2,
      sampleCnt: 30,
      updatedAt: '2026-12-24T08:00:00Z',
    }
    const warn = evaluateSeatWarning(quantPctEncoded)
    expect(warn?.label).toBe('量化核按钮')
    expect(warn?.tone).toBe('danger')

    const instPctEncoded: LhbSeatProfile = {
      seatName: '机构专用',
      seatTag: 'institution',
      winRateT1: 62,
      avgPremiumT1: 2.1,
      sampleCnt: 25,
      updatedAt: '2026-12-24T08:00:00Z',
    }
    expect(evaluateSeatWarning(instPctEncoded)?.label).toBe('机构锁仓')
  })

  it('计算期望边际 E[R_T+1] 与小样本经验贝叶斯收缩，并按四象限输出完整坐标点', () => {
    const smallSampleSeat: LhbSeatProfile = {
      seatName: '小样本游资席位',
      seatTag: 'hot_money',
      winRateT1: 1.0,
      avgPremiumT1: 0.06,
      sampleCnt: 2,
      updatedAt: '2026-12-24T08:00:00Z',
    }
    const eb = computeSeatExpectedEdge(smallSampleSeat)
    expect(eb.smallSample).toBe(true)
    expect(eb.rawEdge).toBeCloseTo(0.06, 6)
    expect(eb.shrinkageWeight).toBeCloseTo(2 / 12, 6)
    expect(eb.shrunkEdge).toBeCloseTo(0.01, 6)
    expect(formatSeatEdge(eb.shrunkEdge)).toBe('+1.00%')

    // 缺失数据绝不伪造 0
    const missingEdge = computeSeatExpectedEdge(SAMPLE_SEATS[3]!)
    expect(missingEdge.rawEdge).toBeNull()
    expect(missingEdge.shrunkEdge).toBeNull()

    // 四象限过滤掉 null 坐标的拉萨席位，仅保留 3 个完整坐标点
    const pts = buildSeatQuadrantPoints(SAMPLE_SEATS)
    expect(pts).toHaveLength(3)
    expect(pts[0]!.quadrant).toBe('alpha')
    expect(pts[1]!.quadrant).toBe('alpha')
    expect(pts[2]!.quadrant).toBe('trap')
  })
})
