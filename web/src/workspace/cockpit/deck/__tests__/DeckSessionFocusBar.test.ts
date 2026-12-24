import { mount } from '@vue/test-utils'
import { describe, expect, it } from 'vitest'
import DeckSessionFocusBar from '../DeckSessionFocusBar.vue'

describe('DeckSessionFocusBar', () => {
  it.each([
    { ts: '2026-12-24T08:45:00+08:00', expected: '盘前态势' },
    { ts: '2026-12-24T09:20:00+08:00', expected: '集合竞价' },
    { ts: '2026-12-24T10:15:00+08:00', expected: '盘中实战' },
    { ts: '2026-12-24T15:30:00+08:00', expected: '盘后复盘' },
  ])('auto-detects active session $expected at $ts', ({ ts, expected }) => {
    const wrapper = mount(DeckSessionFocusBar, {
      props: { nowMs: new Date(ts).getTime(), override: '', asOf: '10:00:00' },
    })
    const active = wrapper.find('.sf-pill.is-active')
    expect(active.exists()).toBe(true)
    expect(active.text()).toContain(expected)
  })

  it('supports manual override and reset without hiding other session pills', async () => {
    const wrapper = mount(DeckSessionFocusBar, {
      props: { nowMs: new Date('2026-12-24T10:15:00+08:00').getTime(), override: '' },
    })
    const pills = wrapper.findAll('.sf-pill')
    expect(pills).toHaveLength(4)

    await pills[3]!.trigger('click')
    expect(wrapper.emitted('update:override')?.[0]).toEqual(['post'])
    expect(wrapper.emitted('jump-focus')?.[0]).toEqual(['post'])

    await wrapper.setProps({ override: 'post' })
    const resetBtn = wrapper.find('.sf-reset')
    expect(resetBtn.exists()).toBe(true)
    await resetBtn.trigger('click')
    expect(wrapper.emitted('update:override')?.[1]).toEqual([''])
  })
})
