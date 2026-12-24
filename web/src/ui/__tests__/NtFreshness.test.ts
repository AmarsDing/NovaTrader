/**
 * NtFreshness（方案 §7.3，W1-T3 零 store 解耦）合同测试：
 * - 四分支：年龄「Ns / Nmin / Nh·HH:mm / Nd·MM-DD」、超阈染 warn、「时点未知」弱化、断流「断 · 最后 HH:mm:ss」；
 * - 数据纪律：at 缺失显「时点未知」，绝不拿 0s/当前时刻冒充；
 * - version 分支「v{n}·已生效」优先于年龄显示，但不掩盖 cut；
 * - 共享单例时钟：未注册桥接时多实例共用 shell-bridge 唯一 setInterval；注册 getNowMs 时零额外定时器。
 */
import { mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { nextTick, ref } from 'vue'
import NtFreshness from '../NtFreshness.vue'
import { registerShellBridge, resetShellBridge } from '../shell-bridge'
import { formatClock, formatMinute } from '@/utils/time'

const BASE = new Date('2026-10-20T09:30:00+08:00').getTime()

beforeEach(() => {
  vi.useFakeTimers()
  vi.setSystemTime(BASE)
  resetShellBridge()
})

afterEach(() => {
  resetShellBridge()
  vi.useRealTimers()
  vi.restoreAllMocks()
})

describe('年龄分支', () => {
  it('60s 内显 Ns', () => {
    const wrapper = mount(NtFreshness, { props: { label: '行情', at: BASE - 12_000 } })
    expect(wrapper.text()).toBe('行情 12s')
    wrapper.unmount()
  })

  it('60min 内显 Nmin', () => {
    const wrapper = mount(NtFreshness, { props: { label: '情报', at: BASE - 3 * 60_000 } })
    expect(wrapper.text()).toBe('情报 3min')
    wrapper.unmount()
  })

  it('24h 内显 Nh·HH:mm', () => {
    const wrapper = mount(NtFreshness, { props: { label: '情报', at: BASE - 2 * 3_600_000 } })
    expect(wrapper.text()).toBe(`情报 2h·${formatMinute(BASE - 2 * 3_600_000)}`)
    wrapper.unmount()
  })

  it('24h 及以上显 Nd·MM-DD', () => {
    const wrapper = mount(NtFreshness, { props: { label: '行情', at: BASE - 2 * 86_400_000 } })
    expect(wrapper.text()).toBe('行情 2d·10-18')
    wrapper.unmount()
  })

  it('未超阈不染 warn', () => {
    const wrapper = mount(NtFreshness, { props: { label: '行情', at: BASE - 12_000 } })
    expect(wrapper.classes()).not.toContain('nf--warn')
    wrapper.unmount()
  })
})

describe('超阈与缺失纪律', () => {
  it('年龄超过 staleAfterMs 染 warn（默认 30s）', () => {
    const wrapper = mount(NtFreshness, { props: { label: '行情', at: BASE - 45_000 } })
    expect(wrapper.text()).toBe('行情 45s')
    expect(wrapper.classes()).toContain('nf--warn')
    wrapper.unmount()
  })

  it('自定义阈值生效', () => {
    const wrapper = mount(NtFreshness, { props: { label: '行情', at: BASE - 5_000, staleAfterMs: 3_000 } })
    expect(wrapper.classes()).toContain('nf--warn')
    wrapper.unmount()
  })

  it('时点未知：at 缺失显弱化「时点未知」，不冒充 0s', () => {
    const wrapper = mount(NtFreshness, { props: { label: '行情', at: null } })
    expect(wrapper.text()).toBe('行情 时点未知')
    expect(wrapper.classes()).toContain('nf--muted')
    expect(wrapper.text()).not.toContain('0s')
    wrapper.unmount()
  })
})

describe('断流分支', () => {
  it('cut=true 显「断 · 最后 HH:mm:ss」（warn）', () => {
    const wrapper = mount(NtFreshness, { props: { label: '行情', at: BASE - 60_000, cut: true } })
    expect(wrapper.text()).toBe(`断 · 最后 ${formatClock(BASE - 60_000)}`)
    expect(wrapper.classes()).toContain('nf--warn')
    wrapper.unmount()
  })

  it('cut 且时点缺失：显「断 · 时点未知」，不拿当前时刻冒充', () => {
    const wrapper = mount(NtFreshness, { props: { label: '行情', at: null, cut: true } })
    expect(wrapper.text()).toBe('断 · 时点未知')
    expect(wrapper.classes()).toContain('nf--warn')
    wrapper.unmount()
  })
})

describe('version 优先级', () => {
  it('version 有值显「v{n}·已生效」，优先于年龄分支（muted）', () => {
    const wrapper = mount(NtFreshness, { props: { label: '配置', at: BASE - 5_000, version: 42 } })
    expect(wrapper.text()).toBe('配置 v42·已生效')
    expect(wrapper.classes()).toContain('nf--muted')
    expect(wrapper.text()).not.toContain('5s')
    wrapper.unmount()
  })

  it('version 不掩盖 cut：断流仍显「断 · 最后 HH:mm:ss」（warn）', () => {
    const wrapper = mount(NtFreshness, { props: { label: '配置', at: BASE - 60_000, cut: true, version: 42 } })
    expect(wrapper.text()).toBe(`断 · 最后 ${formatClock(BASE - 60_000)}`)
    expect(wrapper.classes()).toContain('nf--warn')
    expect(wrapper.text()).not.toContain('v42')
    wrapper.unmount()
  })
})

describe('共享单例时钟与 shell-bridge 解耦', () => {
  it('未注册桥接时多实例共用唯一 setInterval，并统一刷新与转 warn', async () => {
    const setIntervalSpy = vi.spyOn(globalThis, 'setInterval')
    const list = Array.from({ length: 5 }, (_, i) =>
      mount(NtFreshness, { props: { label: `源${i}`, at: BASE - 25_000, staleAfterMs: 30_000 } }),
    )

    // 5 个实例只启动 1 个共享定时器
    expect(setIntervalSpy).toHaveBeenCalledTimes(1)
    expect(list[0].text()).toBe('源0 25s')
    expect(list[0].classes()).not.toContain('nf--warn')

    // 推进 6s → 年龄达 31s，全部实例同步刷新并触发 warn
    vi.advanceTimersByTime(6_000)
    await nextTick()
    for (let i = 0; i < list.length; i += 1) {
      expect(list[i].text()).toBe(`源${i} 31s`)
      expect(list[i].classes()).toContain('nf--warn')
    }
    list.forEach((w) => w.unmount())
  })

  it('注册 shell-bridge getNowMs 后直接消费宿主响应式时钟，不启动 fallback 定时器', async () => {
    const setIntervalSpy = vi.spyOn(globalThis, 'setInterval')
    const hostNow = ref(BASE)
    registerShellBridge({ getNowMs: () => hostNow.value })

    const wrapper = mount(NtFreshness, { props: { label: '行情', at: BASE - 10_000, staleAfterMs: 15_000 } })
    expect(setIntervalSpy).not.toHaveBeenCalled()
    expect(wrapper.text()).toBe('行情 10s')

    hostNow.value = BASE + 10_000
    await nextTick()
    expect(wrapper.text()).toBe('行情 20s')
    expect(wrapper.classes()).toContain('nf--warn')
    wrapper.unmount()
  })

  it('零 Pinia 依赖：无任何 store 上下文时不产生 Vue injection 警告', () => {
    const warnSpy = vi.spyOn(console, 'warn').mockImplementation(() => {})
    const wrapper = mount(NtFreshness, { props: { label: '行情', at: BASE - 8_000 } })
    expect(wrapper.text()).toBe('行情 8s')
    expect(warnSpy).not.toHaveBeenCalled()
    wrapper.unmount()
  })
})
