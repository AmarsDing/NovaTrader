import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import LiveChannelNotice from '../LiveChannelNotice.vue'

const mocks = vi.hoisted(() => ({ request: vi.fn() }))
vi.mock('@/api/http', async (importOriginal) => ({ ...(await importOriginal<object>()), request: mocks.request }))

async function text() {
  const w = mount(LiveChannelNotice, { global: { stubs: { NtHint: true } } })
  await flushPromises()
  return w.get('[data-testid="live-channel-notice"]').text()
}

describe('LiveChannelNotice', () => {
  beforeEach(() => {
    mocks.request.mockReset()
  })

  it('停用时直接写出原因', async () => {
    mocks.request.mockResolvedValue({ allowed: false, reason: '实盘通道已停用：未声明客户类型', notice: 'n' })
    expect(await text()).toContain('未声明客户类型')
  })

  it('放行字段缺失时不当作已放行', async () => {
    mocks.request.mockResolvedValue({})
    expect(await text()).toBe('实盘通道已停用')
  })

  it('读取失败时写未核实', async () => {
    mocks.request.mockRejectedValue(new Error('x'))
    expect(await text()).toContain('未核实')
  })

  it('放行时写出声明的客户类型', async () => {
    mocks.request.mockResolvedValue({ allowed: true, client_type_label: '已登记的私募基金管理人' })
    expect(await text()).toContain('已登记的私募基金管理人')
  })
})
