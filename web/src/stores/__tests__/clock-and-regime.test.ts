import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { effectScope } from 'vue'
import { useClockStore } from '../clock'
import { useRegimeStore } from '../regime'

describe('useClockStore 单例共享秒级时钟', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-12-24T09:30:00+08:00'))
    setActivePinia(createPinia())
  })

  afterEach(() => {
    vi.useRealTimers()
    vi.restoreAllMocks()
  })

  it('单一定时器每秒递增 now，并在 stop / scope 销毁时自动清理', () => {
    const setIntervalSpy = vi.spyOn(globalThis, 'setInterval')
    const clearIntervalSpy = vi.spyOn(globalThis, 'clearInterval')

    const pinia = createPinia()
    setActivePinia(pinia)
    const scope = effectScope()
    let clock!: ReturnType<typeof useClockStore>
    scope.run(() => {
      clock = useClockStore()
      // 再次调用 start 不产生第二个定时器
      clock.start()
    })

    expect(setIntervalSpy).toHaveBeenCalledTimes(1)
    expect(clock.running).toBe(true)
    const t0 = clock.now

    vi.advanceTimersByTime(3000)
    expect(clock.now).toBe(t0 + 3000)
    expect(clock.nowDate.getTime()).toBe(t0 + 3000)

    clock.stop()
    expect(clock.running).toBe(false)
    expect(clearIntervalSpy).toHaveBeenCalledTimes(1)

    vi.advanceTimersByTime(5000)
    expect(clock.now).toBe(t0 + 3000)
    scope.stop()
  })
})

describe('useRegimeStore 双轴状态机与 L0-L3 自主协同', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
  })

  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('refresh 并发拉取双轴 Regime + Autonomy + Pending，且缺失字段保持 null', async () => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = String(input)
      if (url.includes('/api/market/regime/latest')) {
        return new Response(
          JSON.stringify({
            found: true,
            snapshot: {
              as_of: '2026-12-24T10:15:00Z',
              stage: 'hot',
              overlay_state: 'risk_off',
              grai_zscore: -1.85,
              cn_offshore_zscore: -1.2,
              suggested_max_pos: 0.55,
              cross_asset_alerts: [{ code: 'DECOUPLE', title: '美股涨A50跌', severity: 'critical', implication: '脱钩风险', evidence: {} }],
            },
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        )
      }
      if (url.includes('/api/trade/hitl/autonomy')) {
        return new Response(
          JSON.stringify({ level: 'L2', macro_max_pos: 0.7, banned_sectors: ['微盘'] }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        )
      }
      if (url.includes('/api/trade/hitl/pending')) {
        return new Response(
          JSON.stringify({ pending: [{ id: 'tk-9', symbol: '600519.SH', status: 'pending', triggers: [] }] }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        )
      }
      return new Response('{}', { status: 404 })
    })

    const store = useRegimeStore()
    await store.refresh()

    expect(store.found).toBe(true)
    expect(store.stage).toBe('hot')
    expect(store.overlayState).toBe('risk_off')
    expect(store.graiZscore).toBe(-1.85)
    expect(store.styleScissors).toBeNull()
    expect(store.hasCriticalAlert).toBe(true)
    expect(store.suggestedMaxPos).toBe(0.55)
    expect(store.autonomyLevel).toBe('L2')
    expect(store.macroMaxPos).toBe(0.7)
    expect(store.pendingCount).toBe(1)
  })

  it('setAutonomyLevel / setMacroMaxPos 校验边界并提交后端，applyRegimePush 实时更新', async () => {
    const store = useRegimeStore()
    await expect(store.setMacroMaxPos(1.5)).rejects.toThrow(RangeError)
    await expect(store.setMacroMaxPos(-0.1)).rejects.toThrow(RangeError)

    vi.spyOn(globalThis, 'fetch').mockImplementation(async () =>
      new Response(JSON.stringify({ level: 'L3', macro_max_pos: 0.4 }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      }),
    )

    await store.setAutonomyLevel('L3')
    expect(store.autonomyLevel).toBe('L3')
    await store.setMacroMaxPos(0.4)
    expect(store.macroMaxPos).toBe(0.4)

    expect(
      store.applyRegimePush({
        as_of: '2026-12-24T14:00:00Z',
        stage: 'fade',
        overlay_state: 'crisis_shock',
        grai_zscore: -2.6,
      }),
    ).toBe(true)
    expect(store.stage).toBe('fade')
    expect(store.overlayState).toBe('crisis_shock')
    expect(store.hasCriticalAlert).toBe(true)
  })
})
