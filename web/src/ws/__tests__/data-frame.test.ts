import { describe, expect, it, vi } from 'vitest'
import {
  createQuoteFlash,
  QUOTE_FLASH_CALM_MS,
  QUOTE_FLASH_MS,
  type QuoteFlashClock,
} from '@/utils/quote-flash'
import {
  createDataFrame,
  FRAME_LOAD_FACTOR,
  FRAME_MIN_INTERVAL_MS,
  HIDDEN_FRAME_INTERVAL_MS,
  type DataFrameClock,
} from '@/ws/data-frame'

/** 手动时钟：now 单调推进；request 只保留最近一次登记并记录 afterMs。 */
function makeClock() {
  let now = 0
  let hidden = false
  let frame: { run: () => void; afterMs: number } | null = null
  const requested: number[] = []
  const clock: DataFrameClock = {
    now: () => now,
    request: (run, afterMs) => {
      frame = { run, afterMs }
      requested.push(afterMs)
      return () => {
        if (frame?.run === run) frame = null
      }
    },
    isHidden: () => hidden,
  }
  return {
    clock,
    get hidden() {
      return hidden
    },
    set hidden(value: boolean) {
      hidden = value
    },
    /** 下一帧的请求延迟；null 表示当前没有排帧。 */
    afterMs: () => frame?.afterMs ?? null,
    allAfterMs: () => [...requested],
    /** 推进时间并执行已排帧（若有）。 */
    step(ms: number) {
      now += ms
      const f = frame
      frame = null
      f?.run()
    },
  }
}

describe('data-frame 合帧', () => {
  it('同 key 一帧内后到覆盖先到，只执行最新任务', () => {
    const env = makeClock()
    const df = createDataFrame({ clock: env.clock })
    const calls: string[] = []
    df.schedule('limit-ladder', () => calls.push('stale'))
    df.schedule('limit-ladder', () => calls.push('fresh'))
    env.step(100)
    expect(calls).toEqual(['fresh'])
    df.dispose()
  })

  it('不同 key 同帧都执行', () => {
    const env = makeClock()
    const df = createDataFrame({ clock: env.clock })
    const calls: string[] = []
    df.schedule('a', () => calls.push('a'))
    df.schedule('b', () => calls.push('b'))
    env.step(100)
    expect(calls.sort()).toEqual(['a', 'b'])
    df.dispose()
  })

  it('可见页帧间隔不低于 66ms（约 15Hz）', () => {
    const env = makeClock()
    const df = createDataFrame({ clock: env.clock })
    df.schedule('a', vi.fn())
    const delay = env.afterMs()
    expect(delay).not.toBeNull()
    expect(delay!).toBeGreaterThanOrEqual(FRAME_MIN_INTERVAL_MS)
    df.dispose()
  })

  it('flush 立即安排一帧', () => {
    const env = makeClock()
    const df = createDataFrame({ clock: env.clock })
    df.flush()
    expect(env.afterMs()).toBe(0)
    df.dispose()
  })

  it('隐藏页退化为 1Hz 兜底', () => {
    const env = makeClock()
    env.hidden = true
    const df = createDataFrame({ clock: env.clock })
    df.schedule('a', vi.fn())
    expect(env.afterMs()).toBeGreaterThanOrEqual(HIDDEN_FRAME_INTERVAL_MS)
    df.dispose()
  })

  it('dispose 取消已排帧且任务不再执行', () => {
    const env = makeClock()
    const df = createDataFrame({ clock: env.clock })
    const task = vi.fn()
    df.schedule('a', task)
    df.dispose()
    env.step(1000)
    expect(task).not.toHaveBeenCalled()
  })
})

describe('data-frame 负载自适应', () => {
  it('帧成本显著上升后间隔被拉长', () => {
    const env = makeClock()
    const df = createDataFrame({ clock: env.clock })
    const initial = df.costMs
    // 帧任务本身花 200ms（模拟应用+提交成本），成本估计应显著抬升。
    df.schedule('heavy-task', () => {
      env.step(200)
    })
    env.step(env.afterMs() ?? FRAME_MIN_INTERVAL_MS)
    expect(df.costMs).toBeGreaterThan(initial)
    df.dispose()
  })

  it('超过 500ms 的帧视为毛刺，不进入成本估计', () => {
    const env = makeClock()
    const df = createDataFrame({ clock: env.clock })
    const before = df.costMs
    df.schedule('spike', () => {
      env.step(800)
    })
    env.step(env.afterMs() ?? FRAME_MIN_INTERVAL_MS)
    expect(df.costMs).toBe(before)
    df.dispose()
  })
})

describe('data-frame 业务节流', () => {
  it('scheduleThrottled 未到最小间隔不执行，到点执行', () => {
    const env = makeClock()
    const df = createDataFrame({ clock: env.clock })
    const task = vi.fn()
    df.scheduleThrottled('limit-ladder', 100, task)
    env.step(env.afterMs() ?? 0) // 首帧：首次立即执行
    expect(task).toHaveBeenCalledTimes(1)

    df.scheduleThrottled('limit-ladder', 100, task)
    env.step(50) // 距上次 50ms < 100，不执行
    expect(task).toHaveBeenCalledTimes(1)

    env.step(60) // 累计 110ms > 100，下一帧执行
    expect(task).toHaveBeenCalledTimes(2)
    df.dispose()
  })

  it('节流任务同 key 重排覆盖旧任务', () => {
    const env = makeClock()
    const df = createDataFrame({ clock: env.clock })
    const calls: string[] = []
    df.scheduleThrottled('k', 0, () => calls.push('old'))
    df.scheduleThrottled('k', 0, () => calls.push('new'))
    env.step(100)
    expect(calls).toEqual(['new'])
    df.dispose()
  })
})

/** 共享确定性时钟：同时驱动 data-frame 66ms 合帧与 quote-flash 300ms 闪动 + 300ms 冷静窗。 */
function makeSharedClock() {
  let now = 0
  let hidden = false
  let nextId = 1
  const timers = new Map<number, { run: () => void; at: number }>()

  function scheduleTimer(run: () => void, afterMs: number): () => void {
    const id = nextId++
    timers.set(id, { run, at: now + Math.max(0, afterMs) })
    return () => {
      timers.delete(id)
    }
  }

  const dfClock: DataFrameClock = {
    now: () => now,
    request: (run, afterMs) => scheduleTimer(run, afterMs),
    isHidden: () => hidden,
  }

  const flashClock: QuoteFlashClock = {
    now: () => now,
    defer: (run, afterMs) => scheduleTimer(run, afterMs),
  }

  function advance(ms: number) {
    const target = now + ms
    let guard = 200
    while (guard-- > 0) {
      let earliestId: number | null = null
      let earliestAt = Infinity
      for (const [id, item] of timers) {
        if (item.at <= target && item.at < earliestAt) {
          earliestAt = item.at
          earliestId = id
        }
      }
      if (earliestId === null) break
      const entry = timers.get(earliestId)!
      timers.delete(earliestId)
      now = entry.at
      entry.run()
    }
    now = target
  }

  return {
    dfClock,
    flashClock,
    advance,
    now: () => now,
    setHidden: (v: boolean) => {
      hidden = v
    },
  }
}

describe('W3-T3 回归锁：data-frame 合帧 × 300ms quote-flash + 300ms 冷静窗吞吐节律', () => {
  it('锁定核心时序常量（66ms 合帧、1000ms 隐藏页、4x 负载系数、300ms 闪动 + 300ms 冷静）', () => {
    expect(FRAME_MIN_INTERVAL_MS).toBe(66)
    expect(HIDDEN_FRAME_INTERVAL_MS).toBe(1000)
    expect(FRAME_LOAD_FACTOR).toBe(4)
    expect(QUOTE_FLASH_MS).toBe(300)
    expect(QUOTE_FLASH_CALM_MS).toBe(300)
  })

  it('单帧高频突发 20 条 tick 合并为 1 次提交并触发 300ms 闪动，随后 300ms 冷静窗屏蔽同向连闪、反转即刻重闪', () => {
    const env = makeSharedClock()
    const df = createDataFrame({ clock: env.dfClock })
    const flash = createQuoteFlash(env.flashClock)
    const snapshots: Array<{ at: number; sample: ReturnType<typeof flash.get> }> = []
    flash.onChange(() => {
      snapshots.push({ at: env.now(), sample: flash.get('600519.SH') })
    })

    let lastAppliedPrice = 1500.0
    const appliedPrices: number[] = []
    function pushTick(symbol: string, nextPrice: number) {
      df.schedule(`quote:${symbol}`, () => {
        const dir = nextPrice > lastAppliedPrice ? 'up' : nextPrice < lastAppliedPrice ? 'down' : 'flat'
        lastAppliedPrice = nextPrice
        appliedPrices.push(nextPrice)
        if (dir !== 'flat') flash.mark(symbol, dir)
      })
    }

    // t=0: 单帧内突发 20 条上涨 tick -> 合帧只提交最新一条（1502.0）
    for (let i = 1; i <= 20; i++) {
      pushTick('600519.SH', 1500 + i * 0.1)
    }
    env.advance(FRAME_MIN_INTERVAL_MS) // t=66
    expect(appliedPrices).toEqual([1502.0])
    expect(flash.get('600519.SH')).toEqual({ direction: 'up', flashing: true })
    expect(snapshots).toHaveLength(1)

    // t=166 (+100ms，仍在 300ms 闪动窗内): 再次同向上涨，快照内容不变不额外派发 onChange，窗口顺延 300ms（至 t=466）
    const snapBefore = flash.snapshot()
    env.advance(100) // t=166
    pushTick('600519.SH', 1502.5)
    env.advance(0) // elapsed=100 >= 66，帧于 t=166 立即执行
    expect(appliedPrices).toEqual([1502.0, 1502.5])
    expect(flash.get('600519.SH')).toEqual({ direction: 'up', flashing: true })
    expect(flash.snapshot()).toBe(snapBefore)
    expect(snapshots).toHaveLength(1)

    // 推进 299ms 至 t=465：仍在闪动窗内；再推进 1ms 至 t=466：闪动结束，进入 300ms 冷静窗（466..766）
    env.advance(QUOTE_FLASH_MS - 1) // t=465
    expect(flash.get('600519.SH')).toEqual({ direction: 'up', flashing: true })
    env.advance(1) // t=466
    expect(flash.get('600519.SH')).toEqual({ direction: 'up', flashing: false })
    expect(snapshots).toHaveLength(2)

    // 冷静窗内（t=566）：同向再涨不得重闪，防止高频股常驻闪烁/变暗，并顺延冷静结束至 t=866
    env.advance(100) // t=566
    pushTick('600519.SH', 1503.0)
    env.advance(0) // elapsed=400 >= 66，帧于 t=566 立即执行
    expect(flash.get('600519.SH')).toEqual({ direction: 'up', flashing: false })
    expect(snapshots).toHaveLength(2)

    // 冷静窗内方向反转（t=700 下跌）：立即打破冷静窗重闪 300ms（direction='down', flashing=true）
    env.advance(134) // t=700（仍在 566..866 延长的冷静窗内）
    pushTick('600519.SH', 1501.0)
    env.advance(0) // elapsed=134 >= 66，帧于 t=700 立即执行 -> flashEndAt=1000, calmEndAt=1300
    expect(flash.get('600519.SH')).toEqual({ direction: 'down', flashing: true })

    // 反转闪动 300ms 结束（t=1000）-> 冷静 300ms 结束（t=1300）后自动清理条目
    env.advance(QUOTE_FLASH_MS) // t=1000
    expect(flash.get('600519.SH')).toEqual({ direction: 'down', flashing: false })
    env.advance(QUOTE_FLASH_CALM_MS - 1) // t=1299
    expect(flash.get('600519.SH')).toEqual({ direction: 'down', flashing: false })
    env.advance(1) // t=1300
    expect(flash.get('600519.SH')).toBeUndefined()

    df.dispose()
    flash.dispose()
  })

  it('多标的并行合帧独立维护各自 300ms 闪动与冷静窗', () => {
    const env = makeSharedClock()
    const df = createDataFrame({ clock: env.dfClock })
    const flash = createQuoteFlash(env.flashClock)

    df.schedule('q:A', () => flash.mark('600519.SH', 'up'))
    env.advance(FRAME_MIN_INTERVAL_MS) // t=66: A 闪动 66..366

    env.advance(200) // t=266
    df.schedule('q:B', () => flash.mark('300750.SZ', 'down'))
    env.advance(0) // t=266: elapsed 200 >= 66，立即执行 B 闪动 266..566

    env.advance(100) // t=366: A 进入冷静窗，B 仍在闪动
    expect(flash.get('600519.SH')).toEqual({ direction: 'up', flashing: false })
    expect(flash.get('300750.SZ')).toEqual({ direction: 'down', flashing: true })

    env.advance(300) // t=666: A 冷静期结束已清理，B 已转入冷静窗
    expect(flash.get('600519.SH')).toBeUndefined()
    expect(flash.get('300750.SZ')).toEqual({ direction: 'down', flashing: false })

    df.dispose()
    flash.dispose()
  })

  it('持续重载帧自动降频但绝不超过 1000ms 上限，隐藏页切回可见页后恢复正常节律', () => {
    const env = makeClock()
    const df = createDataFrame({ clock: env.clock })

    // 连续多轮 400ms 重帧（低于 500ms 毛刺阈值，计入成本估计），间隔拉长但不超过 1000ms 上限
    for (let i = 0; i < 12; i++) {
      df.schedule('heavy', () => {
        env.step(400)
      })
      const wait = env.afterMs()!
      expect(wait).toBeLessThanOrEqual(HIDDEN_FRAME_INTERVAL_MS)
      env.step(wait)
    }
    expect(df.costMs).toBeGreaterThan(250)
    df.schedule('check-cap', vi.fn())
    expect(env.afterMs()!).toBeLessThanOrEqual(HIDDEN_FRAME_INTERVAL_MS)
    env.step(env.afterMs()!)

    // 隐藏页 1Hz 兜底，切回可见页后取消 1000ms 慢节律
    const env2 = makeClock()
    env2.hidden = true
    const df2 = createDataFrame({ clock: env2.clock })
    df2.schedule('bg', vi.fn())
    expect(env2.afterMs()).toBe(HIDDEN_FRAME_INTERVAL_MS)
    env2.step(HIDDEN_FRAME_INTERVAL_MS)

    env2.hidden = false
    df2.schedule('fg', vi.fn())
    expect(env2.afterMs()).toBeLessThan(HIDDEN_FRAME_INTERVAL_MS)

    df.dispose()
    df2.dispose()
  })
})
