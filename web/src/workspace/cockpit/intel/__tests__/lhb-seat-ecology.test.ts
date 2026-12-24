import { flushPromises, mount } from '@vue/test-utils'
import { describe, expect, it } from 'vitest'
import type { PolicyDiffRecord } from '@/api/causal'
import type { LhbSeatProfile } from '@/api/regime'
import LhbSeatEcologyCard from '../LhbSeatEcologyCard.vue'
import PolicySemanticDiffCard from '../PolicySemanticDiffCard.vue'
import { classifyPolicyDelta, derivePolicyDocTitle, policyDeltaBarPct } from '../policy-diff-metrics'
import {
  buildSeatQuadrantPoints,
  computeSeatExpectedEdge,
  detectEcologyTrapAlerts,
  evaluateSeatWarning,
  filterSeatsByScope,
  formatLhbDateStamp,
  formatSeatEdge,
  formatSeatPremium,
  formatSeatWinRate,
  LHB_SEAT_DIMENSIONS,
  normalizeRatio,
  shortSeatName,
  summarizeSeatEcology,
  type UnifiedLhbSeatRow,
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

  it('统一 Schema 合并 T+5 胜率、1d/3d 严格隔离、盘中强制 T-1 龙虎榜戳与席位协同标签', async () => {
    const {
      adaptSeatStatsToUnified,
      evaluateSeatSynergy,
      filterSeatsByScope,
      formatLhbDateStamp,
      mergeLhbSeatsWithStats,
    } = await import('../lhb-seat-ecology')

    const statsReply = {
      tradeDate: '2026-12-23',
      found: true,
      asOf: '2026-12-23T15:30:00+08:00',
      rows: [
        {
          seat: '机构专用',
          asOf: '2026-12-23',
          lookback: 60,
          sample: 42,
          sampleT5: 36,
          winRateT1: 0.64,
          avgRetT1: 0.028,
          medRetT1: 0.02,
          winRateT5: 0.71,
          avgRetT5: 0.045,
          medRetT5: 0.032,
          source: 'lhb',
        },
      ],
    }

    const merged = mergeLhbSeatsWithStats(SAMPLE_SEATS, statsReply)
    expect(merged[0]!.winRateT5).toBeCloseTo(0.71, 4)
    expect(merged[0]!.tradeDate).toBe('2026-12-23')
    expect(merged[1]!.winRateT5).toBeNull()

    expect(filterSeatsByScope(merged, '1d')).toHaveLength(4)
    expect(filterSeatsByScope(merged, '3d')).toHaveLength(0)

    const adapted = adaptSeatStatsToUnified(statsReply)
    expect(adapted[0]!.seatTag).toBe('institution')
    expect(adapted[0]!.winRateT5).toBeCloseTo(0.71, 4)

    expect(evaluateSeatSynergy(merged[0]!, merged)?.label).toBe('机构游资共振')

    // 盘中 10:30 CST 强制标注「T-1 龙虎榜」
    const intradayMs = Date.parse('2026-12-24T10:30:00+08:00')
    const stampIntraday = formatLhbDateStamp('2026-12-23', intradayMs)
    expect(stampIntraday.isTMinusOne).toBe(true)
    expect(stampIntraday.text).toBe('T-1 龙虎榜 · 12-23')

    // 收盘后 17:30 CST 且为当日数据标注「盘后龙虎榜」
    const postCloseMs = Date.parse('2026-12-24T17:30:00+08:00')
    const stampPost = formatLhbDateStamp('2026-12-24', postCloseMs)
    expect(stampPost.isTMinusOne).toBe(false)
    expect(stampPost.text).toBe('盘后龙虎榜 · 12-24')
  })
})

describe('W3-T2 回归锁定：LHB T-1 日期戳、1d/3d 严格隔离与中性政策 Diff 标记', () => {
  it('盘中全时段与跨日落后数据均强制标出 T-1 龙虎榜戳；1d 与 3d 榜单在 LhbSeatEcologyCard 中严格隔离不回退', async () => {
    // 1. 竞价/早盘/午休/尾盘及收盘后但数据早于今日，全部强制 isTMinusOne = true
    for (const iso of [
      '2026-12-24T09:20:00+08:00',
      '2026-12-24T10:30:00+08:00',
      '2026-12-24T12:15:00+08:00',
      '2026-12-24T14:45:00+08:00',
    ]) {
      const s = formatLhbDateStamp('2026-12-23', Date.parse(iso))
      expect(s.isTMinusOne, iso).toBe(true)
      expect(s.text).toBe('T-1 龙虎榜 · 12-23')
    }
    const postPrior = formatLhbDateStamp('2026-12-23', Date.parse('2026-12-24T18:00:00+08:00'))
    expect(postPrior.isTMinusOne).toBe(true)
    expect(postPrior.text).toBe('T-1 龙虎榜 · 12-23')

    const mixedRows: UnifiedLhbSeatRow[] = [
      { ...SAMPLE_SEATS[0]!, scope: '1d', tradeDate: '2026-12-23' },
      { ...SAMPLE_SEATS[1]!, scope: '1d', tradeDate: '2026-12-23' },
      {
        seatName: '深股通专用',
        seatTag: 'institution',
        winRateT1: 0.72,
        avgPremiumT1: 0.031,
        sampleCnt: 15,
        updatedAt: '2026-12-23T17:00:00+08:00',
        scope: '3d',
        tradeDate: '2026-12-23',
      },
    ]

    expect(filterSeatsByScope(mixedRows, '1d')).toHaveLength(2)
    expect(filterSeatsByScope(mixedRows, '3d')).toHaveLength(1)

    // 2. 挂载 LhbSeatEcologyCard：盘中显示 T-1 戳，1日榜仅 2 条、切换 3日榜仅 1 条
    const w = mount(LhbSeatEcologyCard, {
      props: {
        items: mixedRows,
        tradeDate: '2026-12-23',
        nowMs: Date.parse('2026-12-24T10:30:00+08:00'),
      },
    })
    await flushPromises()
    expect(w.find('.lhb-date-stamp').text()).toBe('T-1 龙虎榜 · 12-23')
    expect(w.text()).toContain('机构专用')
    expect(w.text()).not.toContain('深股通专用')

    const btn3d = w.findAll('button').find((b) => b.text().trim() === '3日榜')!
    await btn3d.trigger('click')
    await flushPromises()
    expect(w.emitted('update:scope')?.[0]).toEqual(['3d'])
    expect(w.text()).toContain('深股通专用')
    expect(w.text()).not.toContain('南京太平南路')
    w.unmount()

    // 3. 无 3日榜样本时切至 3日榜：严格呈现空态，绝不回退混入 1日榜数据
    const wOnly1d = mount(LhbSeatEcologyCard, {
      props: {
        items: mixedRows.slice(0, 2),
        tradeDate: '2026-12-23',
        nowMs: Date.parse('2026-12-24T10:30:00+08:00'),
      },
    })
    await wOnly1d.findAll('button').find((b) => b.text().trim() === '3日榜')!.trigger('click')
    await flushPromises()
    expect(wOnly1d.text()).toContain('当前 3 日龙虎榜口径暂无席位记录')
    expect(wOnly1d.find('.lhb-card__table-wrap').exists()).toBe(false)
    expect(wOnly1d.findAll('.lhb-dim__top .nt-badge').map((b) => b.text().trim())).toEqual(['—', '—', '—', '—'])
    wOnly1d.unmount()
  })

  it('政策语义 Diff 文本增删严守中性标记，仅 Path Factor 鹰鸽变化携带多空极性且阈值对齐后端', async () => {
    // 1. 纯函数边界：|delta| < 0.4 中性，>= 0.4 边际，>= 1.5 显著，null -> null
    expect(classifyPolicyDelta(null)).toBeNull()
    expect(classifyPolicyDelta(0)).toMatchObject({ direction: 'neutral', label: '中性', tone: 'neutral' })
    expect(classifyPolicyDelta(0.39)).toMatchObject({ direction: 'neutral', label: '中性', tone: 'neutral' })
    expect(classifyPolicyDelta(-0.39)).toMatchObject({ direction: 'neutral', label: '中性', tone: 'neutral' })
    expect(classifyPolicyDelta(-0.4)).toMatchObject({ direction: 'dovish', label: '偏鸽', tone: 'up' })
    expect(classifyPolicyDelta(-1.5)).toMatchObject({ direction: 'dovish', label: '显著转鸽', tone: 'up' })
    expect(classifyPolicyDelta(0.4)).toMatchObject({ direction: 'hawkish', label: '偏鹰', tone: 'down' })
    expect(classifyPolicyDelta(1.5)).toMatchObject({ direction: 'hawkish', label: '显著转鹰', tone: 'down' })

    // 刻度宽度平滑缩放，不提前饱和
    expect(policyDeltaBarPct(null)).toBe(0)
    expect(policyDeltaBarPct(0)).toBe(0)
    expect(policyDeltaBarPct(1.0)).toBeLessThan(policyDeltaBarPct(3.0))
    expect(policyDeltaBarPct(3.0)).toBeLessThan(policyDeltaBarPct(6.0))
    expect(policyDeltaBarPct(6.0)).toBeLessThanOrEqual(50)

    // 2. 组件挂载：文本增删芯片与逐句改写恒为中性类（不含 is-dovish/is-hawkish/up/down），中性 delta 呈中性徽标
    const neutralDiff: PolicyDiffRecord = {
      id: 11,
      sourceDocId: 102,
      prevDocId: 101,
      currStanceScore: 0.2,
      prevStanceScore: 0.05,
      hawkishDovishDelta: 0.15,
      pathSurpriseNote: '央行货币政策维持稳健基调，边际措辞小幅微调',
      addedPhrases: ['适度宽松', '超常规逆周期'],
      removedPhrases: ['稳健中性'],
      changedPairs: [{ removed: '稳健的货币政策', added: '适度宽松的货币政策', similarity: 0.72 }],
      createdAt: '2026-12-24T09:00:00+08:00',
    }
    expect(derivePolicyDocTitle(neutralDiff)).toContain('高层宏观定调')

    const wNeutral = mount(PolicySemanticDiffCard, {
      props: { diffs: [neutralDiff] },
      global: { stubs: { NtModal: true } },
    })
    await flushPromises()

    expect(wNeutral.find('.pdiff__delta-pill').text()).toBe('中性')
    expect(wNeutral.find('.pdiff__kv strong.is-dovish').exists()).toBe(false)
    expect(wNeutral.find('.pdiff__kv strong.is-hawkish').exists()).toBe(false)

    const addChips = wNeutral.findAll('.pdiff__chip--add')
    const remChips = wNeutral.findAll('.pdiff__chip--rem')
    expect(addChips).toHaveLength(2)
    expect(remChips).toHaveLength(1)
    expect(addChips[0]!.text()).toBe('+ 适度宽松')
    expect(remChips[0]!.text()).toBe('− 稳健中性')
    for (const el of [...addChips, ...remChips, ...wNeutral.findAll('.pdiff__pair-line')]) {
      expect(el.classes()).not.toContain('is-dovish')
      expect(el.classes()).not.toContain('is-hawkish')
      expect(el.classes()).not.toContain('up')
      expect(el.classes()).not.toContain('down')
    }
    wNeutral.unmount()

    // 3. 即使 Path Factor 显著转鹰（+2.10），极性类仅落在 Path Factor 区域，文本增删芯片依旧保持中性
    const hawkDiff: PolicyDiffRecord = { ...neutralDiff, id: 12, hawkishDovishDelta: 2.1 }
    const wHawk = mount(PolicySemanticDiffCard, {
      props: { diffs: [hawkDiff] },
      global: { stubs: { NtModal: true } },
    })
    await flushPromises()
    expect(wHawk.find('.pdiff__kv strong.is-hawkish').exists()).toBe(true)
    expect(wHawk.find('.pdiff__delta-pill').text()).toBe('显著转鹰')
    for (const el of [...wHawk.findAll('.pdiff__chip--add'), ...wHawk.findAll('.pdiff__chip--rem')]) {
      expect(el.classes()).not.toContain('is-hawkish')
      expect(el.classes()).not.toContain('is-dovish')
    }
    wHawk.unmount()
  })
})
