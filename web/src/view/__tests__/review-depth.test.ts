import { beforeEach, describe, expect, it, vi } from 'vitest'
import {
  bucketsMonotonic,
  bucketsSpearman,
  clearReviewDedupCache,
  dedupRequest,
  navStats,
  scoreBuckets,
} from '@/view/review-depth'

const pt = (score: number, actualReturn: number) => ({
  signalId: '',
  symbol: '',
  score,
  actualReturn,
  tradeDate: '',
  strategy: '',
})

function repeatPts(score: number, actualReturn: number, n: number) {
  return Array.from({ length: n }, () => pt(score, actualReturn))
}

describe('scoreBuckets & Spearman bucketsMonotonic', () => {
  it('按分档算平均收益与胜率，空档不显示，并剔除 <30 薄桶避免小样本误判', () => {
    const b = scoreBuckets([pt(76, -0.01), pt(78, 0.01), pt(86, 0.02), pt(88, 0.03), pt(95, 0.05)])
    expect(b.map((x) => x.label)).toEqual(['75–80', '85–90', '90 分以上'])
    expect(b[0]).toMatchObject({ n: 2, thin: true, winRate: 0.5 })
    expect(b[1]!.avgReturn).toBeCloseTo(0.025)
    // 三档均不足 30 样本（thin=true），严格剔除后有效档不足两档 → null
    expect(bucketsMonotonic(b)).toBeNull()
    expect(bucketsSpearman(b)).toMatchObject({ validCount: 0, excludedThin: 3, monotonic: null, rho: null })
  })

  it('有效非薄分档（n>=30）单调递增时 Spearman ρ=1 判为 true', () => {
    const pts = [
      ...repeatPts(72, -0.005, 32),
      ...repeatPts(78, 0.008, 35),
      ...repeatPts(83, 0.018, 34),
      ...repeatPts(92, 0.036, 31),
    ]
    const b = scoreBuckets(pts)
    expect(b.every((x) => !x.thin)).toBe(true)
    const sp = bucketsSpearman(b)
    expect(sp.rho).toBeCloseTo(1, 5)
    expect(sp.validCount).toBe(4)
    expect(sp.monotonic).toBe(true)
    expect(bucketsMonotonic(b)).toBe(true)
  })

  it('中间档严重倒挂（首<尾但中段飙高回落）被 Spearman 检验识别为非单调 false', () => {
    const pts = [
      ...repeatPts(72, 0.005, 30), // 最低分 0.5%
      ...repeatPts(78, 0.045, 30), // 中间档 4.5%（最高）
      ...repeatPts(88, 0.010, 30), // 高分档回落 1.0%（虽高于最低分，但 Spearman ρ=0.5 存在倒挂）
    ]
    const b = scoreBuckets(pts)
    const sp = bucketsSpearman(b)
    expect(sp.rho).toBeCloseTo(0.5, 5)
    expect(bucketsMonotonic(b)).toBe(false)
  })

  it('只有一档时不判断区分度', () => {
    expect(bucketsMonotonic(scoreBuckets(repeatPts(80, 0.01, 35)))).toBeNull()
  })
})

describe('navStats', () => {
  it('算区间收益、最大回撤、逐日水下回撤与连涨连跌', () => {
    const s = navStats([
      { date: '2026-12-01', equity: 100 },
      { date: '2026-12-02', equity: 105 },
      { date: '2026-12-03', equity: 110 },
      { date: '2026-12-04', equity: 99 },
      { date: '2026-12-05', equity: 98 },
      { date: '2026-12-06', equity: null },
      { date: '2026-12-07', equity: 103 },
    ])
    expect(s.days).toHaveLength(6)
    expect(s.ret).toBeCloseTo(0.03)
    expect(s.maxDrawdown).toBeCloseTo(1 - 98 / 110)
    expect(s.troughDate).toBe('2026-12-05')
    expect(s.days[2]!.drawdown).toBe(0)
    expect(s.days[4]!.drawdown).toBeCloseTo(-(1 - 98 / 110))
    expect(s.winStreak).toBe(2)
    expect(s.lossStreak).toBe(2)
    expect(s.upDays).toBe(3)
  })

  it('不足两日时收益和回撤为缺失', () => {
    const s = navStats([{ date: '2026-12-01', equity: 100 }])
    expect(s.ret).toBeNull()
    expect(s.maxDrawdown).toBeNull()
  })
})

describe('dedupRequest 并发在途去重', () => {
  beforeEach(() => {
    clearReviewDedupCache()
  })

  it('并发相同 key 只触发一次底层拉取，force=true 时强制重拉', async () => {
    let calls = 0
    const fetcher = vi.fn(async () => {
      calls++
      await Promise.resolve()
      return { value: calls }
    })

    const [a, b] = await Promise.all([
      dedupRequest('k1', fetcher),
      dedupRequest('k1', fetcher),
    ])
    expect(fetcher).toHaveBeenCalledTimes(1)
    expect(a).toEqual({ value: 1 })
    expect(b).toEqual({ value: 1 })

    // TTL 内再次读取命中缓存
    const c = await dedupRequest('k1', fetcher)
    expect(fetcher).toHaveBeenCalledTimes(1)
    expect(c).toEqual({ value: 1 })

    // force=true 强制绕过缓存
    const d = await dedupRequest('k1', fetcher, { force: true })
    expect(fetcher).toHaveBeenCalledTimes(2)
    expect(d).toEqual({ value: 2 })
  })
})
