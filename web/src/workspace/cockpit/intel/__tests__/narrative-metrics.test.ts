import { describe, expect, it } from 'vitest'
import type { EventImpactProfile, NarrativeThread } from '@/api/causal'
import {
  buildHalfLifeSparkline,
  buildRadarItems,
  CALIBRATION_PRESETS,
  computeElapsedProgressPct,
  credibilityTierBadge,
  filterRadarItems,
  formatHalfLife,
  formatViralVelocity,
  gprBadgeOf,
  isPreEventLeakageHigh,
  normalizePosteriorPct,
  normalizePricedInPct,
  severityOf,
  sortAndPartitionRadar,
} from '../narrative-metrics'

function makeProfile(overrides: Partial<EventImpactProfile> = {}): EventImpactProfile {
  return {
    id: 101,
    clusterId: 1001,
    threadId: 11,
    title: '中东航道供给受限引发油运运价上行',
    taxonomyCode: 'GEO.CHOKEPOINT',
    taxonomyCategory: 'GEO',
    taxonomyName: '地缘咽喉',
    actOrThreat: 'ACT',
    credibilityTier: 'T1',
    credibilityWeight: 1.0,
    autoBuyAllowed: true,
    noveltyScore: 88,
    surpriseScore: 0.72,
    mechanisms: ['supply_chokepoint'],
    scope: 'sector',
    horizonType: 'SWING',
    decayModel: 'exponential',
    halfLifeHours: 48,
    initialMagnitude: 84,
    preEventCar: 0.015,
    pricedInRatio: 0.25,
    regimeAtEvent: 'WARM',
    humanVerified: false,
    createdAt: '2026-12-24T01:00:00Z',
    updatedAt: '2026-12-24T02:00:00Z',
    currentDecay: {
      rawDecayed: 78.2,
      effectiveImpact: 72.5,
      decayFactor: 0.93,
      pricedInFactor: 0.85,
      effectiveHalfLifeHours: 48,
      decayModel: 'exponential',
      pricedInMissing: false,
      elapsedHours: 5,
      expired: false,
    },
    leakage: {
      preEventCar: 0.015,
      expectedCar: 0.06,
      pricedInRatio: 0.25,
      leakageDetected: false,
      status: 'clean',
      warning: '',
    },
    narrative: null,
    propagations: [],
    eventStudy: null,
    ...overrides,
  }
}

function makeThread(overrides: Partial<NarrativeThread> = {}): NarrativeThread {
  return {
    id: 11,
    threadKey: 'geo-hormuz-oil',
    title: '中东航道供给受限引发油运运价上行',
    taxonomyCode: 'GEO.CHOKEPOINT',
    lifecycleStage: 'accelerating',
    viralVelocity: 2.1,
    posteriorProb: 0.78,
    activeUntil: '2026-12-30T00:00:00Z',
    eventCount: 5,
    createdAt: '2026-12-24T00:30:00Z',
    updatedAt: '2026-12-24T02:00:00Z',
    ...overrides,
  }
}

describe('narrative-metrics 纯函数', () => {
  it('列表自带的 PIT 分值和画像编号可在详情加载前排序，缺分排在零分后', () => {
    const items = buildRadarItems([
      makeThread({ id: 1, threadKey: 'a', title: '未知' }),
      makeThread({ id: 2, threadKey: 'b', title: '零分', effectiveImpact: 0 }),
      makeThread({ id: 3, threadKey: 'c', title: '负分', effectiveImpact: -3.5, profileId: '991' }),
    ], {})
    const { primary } = sortAndPartitionRadar(items, 'impact')
    expect(primary.map((i) => i.effectiveImpact)).toEqual([-3.5, 0, null])
    expect(primary[0]?.profileId).toBe(991)
  })
  it('严格遵守「没取到 ≠ 0」：缺失半衰期或初始强度时返回空衰减曲线，缺失 Priced-in 返回 null', () => {
    expect(buildHalfLifeSparkline(null)).toEqual([])
    expect(buildHalfLifeSparkline(makeProfile({ halfLifeHours: null, currentDecay: null }))).toEqual([])
    expect(buildHalfLifeSparkline(makeProfile({ initialMagnitude: null }))).toEqual([])
    expect(normalizePricedInPct(null)).toBeNull()
    expect(normalizePricedInPct(undefined)).toBeNull()
    expect(normalizePosteriorPct(null)).toBeNull()
    expect(normalizePosteriorPct(undefined)).toBeNull()
    expect(normalizePosteriorPct(-0.2)).toBeNull()
    expect(normalizePosteriorPct(0.86)).toBe(86)
    expect(normalizePosteriorPct(72)).toBe(72)
    expect(formatHalfLife(null)).toBeNull()
  })

  it('指数衰减与幂律衰减均单调递减，且幂律尾部衰减慢于指数衰减', () => {
    const expSeries = buildHalfLifeSparkline(
      makeProfile({ decayModel: 'exponential', horizonType: 'PULSE', halfLifeHours: 24, initialMagnitude: 80 }),
      8,
    )
    const powSeries = buildHalfLifeSparkline(
      makeProfile({
        decayModel: 'power_law',
        horizonType: 'STRUCTURAL',
        halfLifeHours: 24,
        initialMagnitude: 80,
        currentDecay: {
          rawDecayed: 70,
          effectiveImpact: 68,
          decayFactor: 0.9,
          pricedInFactor: 0.85,
          effectiveHalfLifeHours: 24,
          decayModel: 'power_law',
          pricedInMissing: false,
          elapsedHours: 4,
          expired: false,
        },
      }),
      8,
    )
    expect(expSeries.length).toBe(8)
    expect(powSeries.length).toBe(8)
    expect(expSeries[0]).toBeGreaterThan(expSeries[expSeries.length - 1]!)
    expect(powSeries[0]).toBeGreaterThan(powSeries[powSeries.length - 1]!)
    expect(powSeries[powSeries.length - 1]!).toBeGreaterThan(expSeries[expSeries.length - 1]!)
  })

  it('准确识别 GPRA/GPRT、T1–T4 信源分层、严重度与 Pre-Event Leakage >60% 泄密预警', () => {
    expect(gprBadgeOf('ACT')?.label).toBe('实锤 GPRA')
    expect(gprBadgeOf('THREAT')?.label).toBe('威胁 GPRT')
    expect(gprBadgeOf('')).toBeNull()

    expect(credibilityTierBadge('T1')?.tone).toBe('accent')
    expect(credibilityTierBadge('T4')?.blockedAutoBuy).toBe(true)
    expect(credibilityTierBadge('T4')?.tone).toBe('danger')

    expect(severityOf(85).label).toBe('红警')
    expect(severityOf(64).label).toBe('高优')
    expect(severityOf(40).label).toBe('中度')
    expect(severityOf(12).label).toBe('低噪')
    expect(severityOf(null).level).toBe('unknown')

    expect(isPreEventLeakageHigh(makeProfile({ pricedInRatio: 0.65, leakage: null }))).toBe(true)
    expect(isPreEventLeakageHigh(makeProfile({ pricedInRatio: 0.55, leakage: null }))).toBe(false)
    expect(
      isPreEventLeakageHigh(
        makeProfile({
          pricedInRatio: 0.4,
          leakage: {
            preEventCar: 0.05,
            expectedCar: 0.06,
            pricedInRatio: 0.83,
            leakageDetected: true,
            status: 'high_leakage_warning',
            warning: '提前兑现 83%',
          },
        }),
      ),
    ).toBe(true)
  })

  it('按 I(t) 与按时间排序正确，且自动折叠低新颖度重复叙事', () => {
    const t1 = makeThread({ id: 1, threadKey: 'k1', title: '央行意外降准50BP', updatedAt: '2026-12-24T01:00:00Z' })
    const t2 = makeThread({ id: 2, threadKey: 'k2', title: '算力出口管制升级传闻', updatedAt: '2026-12-24T03:00:00Z' })
    const t3 = makeThread({ id: 3, threadKey: 'k3', title: '旧闻复述：油价波动', updatedAt: '2026-12-24T04:00:00Z' })

    const p1 = makeProfile({
      id: 1,
      threadId: 1,
      title: '央行意外降准50BP',
      noveltyScore: 95,
      updatedAt: '2026-12-24T01:00:00Z',
      currentDecay: {
        rawDecayed: 88,
        effectiveImpact: 86,
        decayFactor: 0.96,
        pricedInFactor: 0.95,
        effectiveHalfLifeHours: 72,
        decayModel: 'exponential',
        pricedInMissing: false,
        elapsedHours: 2,
        expired: false,
      },
    })
    const p2 = makeProfile({
      id: 2,
      threadId: 2,
      title: '算力出口管制升级传闻',
      noveltyScore: 72,
      updatedAt: '2026-12-24T03:00:00Z',
      currentDecay: {
        rawDecayed: 62,
        effectiveImpact: 58,
        decayFactor: 0.9,
        pricedInFactor: 0.9,
        effectiveHalfLifeHours: 24,
        decayModel: 'exponential',
        pricedInMissing: false,
        elapsedHours: 3,
        expired: false,
      },
    })
    const p3 = makeProfile({
      id: 3,
      threadId: 3,
      title: '旧闻复述：油价波动',
      noveltyScore: 28,
      updatedAt: '2026-12-24T04:00:00Z',
      currentDecay: {
        rawDecayed: 22,
        effectiveImpact: 18,
        decayFactor: 0.4,
        pricedInFactor: 0.8,
        effectiveHalfLifeHours: 12,
        decayModel: 'exponential',
        pricedInMissing: false,
        elapsedHours: 16,
        expired: false,
      },
    })

    const items = buildRadarItems([t1, t2, t3], { k1: p1, k2: p2, k3: p3 })

    const byImpact = sortAndPartitionRadar(items, 'impact')
    expect(byImpact.primary.map((x) => x.key)).toEqual(['k1', 'k2'])
    expect(byImpact.folded.map((x) => x.key)).toEqual(['k3'])

    const byTime = sortAndPartitionRadar(items, 'time')
    expect(byTime.primary.map((x) => x.key)).toEqual(['k2', 'k1'])
    expect(byTime.folded.map((x) => x.key)).toEqual(['k3'])
  })

  it('一键校准预设生成准确的后端请求体', () => {
    expect(CALIBRATION_PRESETS.priced_in.buildRequest('alice')).toMatchObject({
      priced_in_ratio: 0.95,
      actor: 'alice',
      reason_code: 'human_mark_priced_in',
    })
    expect(CALIBRATION_PRESETS.rumor.buildRequest('alice')).toMatchObject({
      credibility_tier: 'T4',
      act_or_threat: 'THREAT',
      actor: 'alice',
    })
    expect(CALIBRATION_PRESETS.red_alert.buildRequest('alice')).toMatchObject({
      act_or_threat: 'ACT',
      initial_magnitude: 90,
      actor: 'alice',
    })
  })

  it('不把 NarrativeThread.id 当作 EventImpactProfile.id 裸键绑定，且多别名键下的未匹配画像严格去重不产生幽灵卡片', () => {
    const thread = makeThread({ id: 5, threadKey: 'thread-alpha', title: '叙事 Alpha' })
    const unrelatedProfile = makeProfile({
      id: 5, // 与 thread.id 碰巧相同，但 threadId=99 属于完全不同的叙事
      threadId: 99,
      title: '完全无关事件 Beta',
      narrative: makeThread({ id: 99, threadKey: 'thread-beta', title: '完全无关事件 Beta' }),
    })

    // 同一份 profile 同时挂在 3 个别名键下
    const profilesByKey: Record<string, EventImpactProfile> = {
      '5': unrelatedProfile,
      'profile-5': unrelatedProfile,
      'thread-99': unrelatedProfile,
      'thread-beta': unrelatedProfile,
    }

    const items = buildRadarItems([thread], profilesByKey)
    const alpha = items.find((i) => i.key === 'thread-alpha')
    expect(alpha).toBeTruthy()
    expect(alpha!.profile).toBeNull()
    expect(alpha!.profileId).toBeNull()

    // 未匹配的 unrelatedProfile 只应生成 1 张卡片，绝不产生重复幽灵折叠卡
    const betaCards = items.filter((i) => i.profileId === 5)
    expect(betaCards).toHaveLength(1)
    const { primary, folded } = sortAndPartitionRadar(items, 'impact')
    expect(primary.length + folded.length).toBe(2)
    expect(folded.filter((i) => i.profileId === 5)).toHaveLength(0)
  })

  it('支持快捷筛选（GPRA实锤 / 泄密>60% / 禁T4）、扩散速度格式化与已过时长进度标尺', () => {
    expect(formatViralVelocity(2.84)).toBe('2.8x/h')
    expect(formatViralVelocity(null)).toBeNull()
    expect(computeElapsedProgressPct(makeProfile({ halfLifeHours: 48, currentDecay: { ...makeProfile().currentDecay!, effectiveHalfLifeHours: 48, elapsedHours: 24 } }))).toBe(17)
    expect(computeElapsedProgressPct(null)).toBeNull()

    const items = buildRadarItems(
      [
        makeThread({ id: 1, threadKey: 'gpra-clean', title: '实锤利好' }),
        makeThread({ id: 2, threadKey: 'gprt-leak', title: '传闻提前兑现' }),
        makeThread({ id: 3, threadKey: 't4-rumor', title: '小作文传闻' }),
      ],
      {
        'gpra-clean': makeProfile({ id: 1, threadId: 1, actOrThreat: 'ACT', credibilityTier: 'T1', pricedInRatio: 0.2, leakage: null }),
        'gprt-leak': makeProfile({ id: 2, threadId: 2, actOrThreat: 'THREAT', credibilityTier: 'T2', pricedInRatio: 0.72, leakage: null }),
        't4-rumor': makeProfile({ id: 3, threadId: 3, actOrThreat: 'THREAT', credibilityTier: 'T4', autoBuyAllowed: false, pricedInRatio: 0.1, leakage: null }),
      },
    )

    expect(filterRadarItems(items, 'all')).toHaveLength(3)
    expect(filterRadarItems(items, 'gpra').map((x) => x.key)).toEqual(['gpra-clean'])
    expect(filterRadarItems(items, 'leakage').map((x) => x.key)).toEqual(['gprt-leak'])
    expect(filterRadarItems(items, 'no_t4').map((x) => x.key)).toEqual(['gpra-clean', 'gprt-leak'])
  })

  it('支持生命周期阶段筛选并从传导目标精确提取 A 股标的', async () => {
    const { resolvePrimaryPropagationSymbol } = await import('../narrative-metrics')
    const items = buildRadarItems(
      [
        makeThread({ id: 1, threadKey: 's1', title: '萌芽事件', lifecycleStage: 'budding' }),
        makeThread({ id: 2, threadKey: 's2', title: '加速事件', lifecycleStage: 'accelerating' }),
        makeThread({ id: 3, threadKey: 's3', title: '拥挤事件', lifecycleStage: 'crowded' }),
      ],
      {
        s2: makeProfile({
          id: 2,
          threadId: 2,
          propagations: [
            {
              id: 1,
              profileId: 2,
              targetNodeId: 10,
              targetKey: 'sector:ai',
              targetName: '算力',
              targetType: 'sector',
              hopCount: 1,
              direction: 1,
              propagatedScore: 30,
              causalPath: [],
              histCarT1: null,
              histCarT5: null,
              histCarT20: null,
              histWinRate: null,
              histSampleN: null,
              insufficientSample: true,
            },
            {
              id: 2,
              profileId: 2,
              targetNodeId: 11,
              targetKey: '300308.SZ',
              targetName: '中际旭创',
              targetType: 'stock',
              hopCount: 2,
              direction: 1,
              propagatedScore: 22,
              causalPath: [],
              histCarT1: null,
              histCarT5: null,
              histCarT20: null,
              histWinRate: null,
              histSampleN: null,
              insufficientSample: true,
            },
          ],
        }),
      },
    )

    expect(filterRadarItems(items, 'all', 'budding').map((x) => x.key)).toEqual(['s1'])
    expect(filterRadarItems(items, 'all', 'crowded').map((x) => x.key)).toEqual(['s3'])
    expect(resolvePrimaryPropagationSymbol(items.find((x) => x.key === 's2'))).toBe('300308.SZ')
    expect(resolvePrimaryPropagationSymbol(items.find((x) => x.key === 's1'))).toBe('')
  })
})
