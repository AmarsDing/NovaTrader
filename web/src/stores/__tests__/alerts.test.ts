/**
 * G3 toast 栈纪律 + W1-T2 结构化回执元数据与 L4 KillSwitch WS 帧不静默丢弃测试。
 */
import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { MAX_TOASTS, normalizeL4Kind, useAlertsStore } from '../alerts'

beforeEach(() => setActivePinia(createPinia()))

describe('pushToast 栈上限与结构化回执', () => {
  it('超过 MAX_TOASTS 挤掉最旧，最新保留', () => {
    const alerts = useAlertsStore()
    for (let i = 1; i <= MAX_TOASTS + 2; i += 1) alerts.pushToast('info', `t${i}`)
    expect(alerts.toasts).toHaveLength(MAX_TOASTS)
    expect(alerts.toasts[0].title).toBe('t3')
    expect(alerts.toasts.at(-1)?.title).toBe(`t${MAX_TOASTS + 2}`)
  })

  it('dismissToast 精准移除', () => {
    const alerts = useAlertsStore()
    const a = alerts.pushToast('warn', 'a')
    alerts.pushToast('warn', 'b')
    alerts.dismissToast(a)
    expect(alerts.toasts.map((t) => t.title)).toEqual(['b'])
  })

  it('支持可选 symbol / account / actionLabel / onAction 回执元数据', () => {
    const alerts = useAlertsStore()
    const onAction = vi.fn()
    alerts.pushToast('success', '委托已受理', '买入 600519.SH 100 股', {
      symbol: '600519.SH',
      account: 'SIM',
      actionLabel: '查看委托 ›',
      onAction,
    })
    const toast = alerts.toasts[0]
    expect(toast).toMatchObject({
      symbol: '600519.SH',
      account: 'SIM',
      actionLabel: '查看委托 ›',
    })
    toast.onAction?.()
    expect(onAction).toHaveBeenCalledTimes(1)
  })
})

describe('W1-T2 L4 KillSwitch WS 帧队列', () => {
  it('兼容 killswitch / kill-switch，较新的 L4 帧绝不因已有旧帧而被静默丢弃', () => {
    expect(normalizeL4Kind('kill-switch')).toBe('killswitch')
    expect(normalizeL4Kind('killswitch')).toBe('killswitch')
    expect(normalizeL4Kind('breaker')).toBe('breaker')

    const alerts = useAlertsStore()
    const first = alerts.ingestWsAlertFrame({
      topic: 'alert',
      seq: 10,
      data: {
        kind: 'killswitch',
        level: 'critical',
        account_type: 'LIVE',
        reason: '人工触发急停',
        at: '2026-12-24T09:35:00+08:00',
      },
    })
    expect(first).not.toBeNull()
    expect(alerts.unacknowledgedL4Count).toBe(1)

    // 同 seq 重复回放帧幂等去重
    expect(
      alerts.ingestWsAlertFrame({
        topic: 'alert',
        seq: 10,
        data: { kind: 'killswitch', level: 'critical', reason: '人工触发急停', at: '2026-12-24T09:35:00+08:00' },
      }),
    ).toBeNull()

    // 确认前一条后，更新的 kill-switch 帧必须再次入队，绝不静默丢弃
    alerts.acknowledgeL4(first!.id)
    expect(alerts.unacknowledgedL4Count).toBe(0)

    const second = alerts.ingestWsAlertFrame({
      topic: 'alert',
      seq: 11,
      data: {
        kind: 'kill-switch',
        active: true,
        source: 'risk-engine',
        reason: 'R15 日内亏损二次触发',
        at: '2026-12-24T09:42:00+08:00',
      },
    })
    expect(second).not.toBeNull()
    expect(second?.kind).toBe('killswitch')
    expect(alerts.activeL4?.id).toBe(second?.id)
    expect(alerts.unacknowledgedL4Count).toBe(1)

    // killswitch active: false 解除帧不作为新报警入队
    expect(
      alerts.ingestWsAlertFrame({
        topic: 'alert',
        seq: 12,
        data: { kind: 'killswitch', active: false, reason: '人工复位' },
      }),
    ).toBeNull()
  })
})
