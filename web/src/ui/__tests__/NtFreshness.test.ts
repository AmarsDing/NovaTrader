/**
 * NtFreshness（方案 §7.3）合同测试：
 * - 四分支：年龄「Ns / Nmin / Nh·HH:mm / Nd·MM-DD」、超阈染 warn、「时点未知」弱化、断流「断 · 最后 HH:mm:ss」；
 * - 数据纪律：at 缺失显「时点未知」，绝不拿 0s/当前时刻冒充；
 * - version 分支「v{n}·已生效」优先于年龄显示，但不掩盖 cut；
 * - 全局单例时钟：多实例共享 useClockStore() 唯一 setInterval，推进时间统一响应刷新。
 */
import { mount } from '@vue/test-utils'
import { createPinia, getActivePinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { nextTick } from 'vue'
import NtFreshness from '../NtFreshness.vue'
import { useClockStore } from '@/stores/clock'
import { formatClock, formatMinute } from '@/utils/time'

const BASE = new Date('2026-10-20T09:30:00+08:00').getTime()

beforeEach(() => {
  vi.useFakeTimers()
  vi.setSystemTime(BASE)
  setActivePinia(createPinia())
})

afterEach(() => {
  const active = getActivePinia()
  if (active) useClockStore(active).stop()
  setActivePinia(undefined)
  vi.useRealTimers()
  vi.restoreAllMocks()
})

describe('年龄分支', () => {
  it('60s 内显 Ns', () => {
    const wrapper = mount(NtFreshness, { props: { label: '行情', at: BASE - 12_000 } })
    expect(wrapper.text()).toBe('行情 12s')
  })

  it('60min 内显 Nmin', () => {
    const wrapper = mount(NtFreshness, { props: { label: '情报', at: BASE - 3 * 60_000 } })
    expect(wrapper.text()).toBe('情报 3min')
  })

  it('24h 内显 Nh·HH:mm', () => {
    const wrapper = mount(NtFreshness, { props: { label: '情报', at: BASE - 2 * 3_600_000 } })
    expect(wrapper.text()).toBe(`情报 2h·${formatMinute(BASE - 2 * 3_600_000)}`)
  })

  it('24h 及以上显 Nd·MM-DD', () => {
    const wrapper = mount(NtFreshness, { props: { label: '行情', at: BASE - 2 * 86_400_000 } })
    expect(wrapper.text()).toBe('行情 2d·10-18')
  })

  it('未超阈不染 warn', () => {
    const wrapper = mount(NtFreshness, { props: { label: '行情', at: BASE - 12_000 } })
    expect(wrapper.classes()).not.toContain('nf--warn')
  })
})

describe('超阈与缺失纪律', () => {
  it('年龄超过 staleAfterMs 染 warn（默认 30s）', () => {
    const wrapper = mount(NtFreshness, { props: { label: '行情', at: BASE - 45_000 } })
    expect(wrapper.text()).toBe('行情 45s')
    expect(wrapper.classes()).toContain('nf--warn')
  })

  it('自定义阈值生效', () => {
    const wrapper = mount(NtFreshness, { props: { label: '行情', at: BASE - 5_000, staleAfterMs: 3_000 } })
    expect(wrapper.classes()).toContain('nf--warn')
  })

  it('时点未知：at 缺失显弱化「时点未知」，不冒充 0s', () => {
    const wrapper = mount(NtFreshness, { props: { label: '行情', at: null } })
    expect(wrapper.text()).toBe('行情 时点未知')
    expect(wrapper.classes()).toContain('nf--muted')
    expect(wrapper.text()).not.toContain('0s')
  })
})

describe('断流分支', () => {
  it('cut=true 显「断 · 最后 HH:mm:ss」（warn）', () => {
    const wrapper = mount(NtFreshness, { props: { label: '行情', at: BASE - 60_000, cut: true } })
    expect(wrapper.text()).toBe(`断 · 最后 ${formatClock(BASE - 60_000)}`)
    expect(wrapper.classes()).toContain('nf--warn')
  })

  it('cut 且时点缺失：显「断 · 时点未知」，不拿当前时刻冒充', () => {
    const wrapper = mount(NtFreshness, { props: { label: '行情', at: null, cut: true } })
    expect(wrapper.text()).toBe('断 · 时点未知')
    expect(wrapper.classes()).toContain('nf--warn')
  })
})

describe('version 优先级', () => {
  it('version 有值显「v{n}·已生效」，优先于年龄分支（muted）', () => {
    const wrapper = mount(NtFreshness, { props: { label: '配置', at: BASE - 5_000, version: 42 } })
    expect(wrapper.text()).toBe('配置 v42·已生效')
    expect(wrapper.classes()).toContain('nf--muted')
    expect(wrapper.text()).not.toContain('5s')
  })

  it('version 不掩盖 cut：断流仍显「断 · 最后 HH:mm:ss」（warn）', () => {
    const wrapper = mount(NtFreshness, { props: { label: '配置', at: BASE - 60_000, cut: true, version: 42 } })
    expect(wrapper.text()).toBe(`断 · 最后 ${formatClock(BASE - 60_000)}`)
    expect(wrapper.classes()).toContain('nf--warn')
    expect(wrapper.text()).not.toContain('v42')
  })
})

describe('共享单例 useClockStore 时钟', () => {
  it('多实例共用唯一 setInterval，并随全局时钟统一刷新与转 warn', async () => {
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

  it('无活跃 Pinia 时安全降级读 serverNow 且不产生 Vue injection 警告', () => {
    const warnSpy = vi.spyOn(console, 'warn').mockImplementation(() => {})
    setActivePinia(undefined)
    const wrapper = mount(NtFreshness, { props: { label: '行情', at: BASE - 8_000 } })
    expect(wrapper.text()).toBe('行情 8s')
    expect(warnSpy).not.toHaveBeenCalled()
  })

  it('有活跃 Pinia 但未通过 app.use(pinia) 注入时不产生 Vue injection 警告', () => {
    const warnSpy = vi.spyOn(console, 'warn').mockImplementation(() => {})
    const wrapper = mount(NtFreshness, { props: { label: '行情', at: BASE - 10_000 } })
    expect(wrapper.text()).toBe('行情 10s')
    expect(warnSpy).not.toHaveBeenCalled()
    wrapper.unmount()
  })
})
