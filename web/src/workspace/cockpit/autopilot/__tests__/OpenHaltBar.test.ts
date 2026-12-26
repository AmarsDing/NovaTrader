import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { useAccountStore } from '@/stores/account'
import { useAuthStore } from '@/stores/auth'
import NtInput from '@/ui/NtInput.vue'
import { resetReachabilityState } from '@/utils/offline-guard'
import OpenHaltBar from '../OpenHaltBar.vue'

const api = vi.hoisted(() => ({ resolveOpenHalt: vi.fn(), getAccount: vi.fn(), listPositions: vi.fn() }))
vi.mock('@/api/trade', () => api)

beforeEach(() => {
  setActivePinia(createPinia())
  resetReachabilityState()
  vi.resetAllMocks()
  api.getAccount.mockResolvedValue(null)
  api.listPositions.mockResolvedValue(null)
})
afterEach(() => {
  document.body.innerHTML = ''
})

function mountAs(role: 'owner' | 'viewer') {
  const account = useAccountStore()
  account.book = 'LIVE'
  account.openHalted = true
  account.haltReason = '三方对账不平：600519 少 100 股'
  useAuthStore().user = { name: 'ada', role } as never
  return mount(OpenHaltBar, { attachTo: document.body })
}

it('显示停机原因；观察者看不到解除按钮', () => {
  const w = mountAs('viewer')
  expect(w.text()).toContain('三方对账不平')
  expect(w.find('button').exists()).toBe(false)
  w.unmount()
})

it('owner 必须写说明才能解除；后端仍停机时如实显示', async () => {
  api.resolveOpenHalt.mockResolvedValue({ openHalted: true, haltReason: '仍有差额' })
  const w = mountAs('owner')
  await w.find('button').trigger('click')
  await flushPromises()
  const confirm = () => [...document.querySelectorAll('button')].find((b) => b.textContent?.includes('确认解除'))!
  expect(confirm().disabled).toBe(true)
  w.findComponent(NtInput).vm.$emit('update:modelValue', ' 已逐笔核对 ')
  await flushPromises()
  confirm().click()
  await flushPromises()
  expect(api.resolveOpenHalt.mock.calls[0]![0]).toBe('LIVE')
  expect(api.resolveOpenHalt.mock.calls[0]![2]).toBe('已逐笔核对')
  expect(document.body.textContent).toContain('仍有差额')
  w.unmount()
})
