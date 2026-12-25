import { mount } from '@vue/test-utils'
import { afterEach, expect, it } from 'vitest'
import { termTipsEnabled } from '@/ui/term-tips'
import NtTerm from '../NtTerm.vue'

afterEach(() => { termTipsEnabled.value = true })

it('收录的词可用键盘聚焦并弹出解释', async () => {
  const w = mount(NtTerm, { props: { term: 'GRAI' }, attachTo: document.body })
  const el = w.find('.nt-term')
  expect(el.attributes('tabindex')).toBe('0')
  await el.trigger('focusin')
  await new Promise((r) => setTimeout(r, 260))
  expect(document.querySelector('[role="tooltip"]')?.textContent).toContain('愿不愿意冒险')
  w.unmount()
})

it('关掉提示、或词没收录时退回普通文字，不占 Tab 停靠点', async () => {
  const w = mount(NtTerm, { props: { term: '止损' }, slots: { default: '止损价' } })
  termTipsEnabled.value = false
  await w.vm.$nextTick()
  expect(w.find('.nt-term').exists()).toBe(false)
  expect(w.text()).toBe('止损价')
  expect(mount(NtTerm, { props: { term: '没收录' } }).find('[tabindex]').exists()).toBe(false)
})
