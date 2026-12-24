import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

const request = vi.fn()
vi.mock('@/api/http', () => ({ request: (...args: unknown[]) => request(...args) }))

import { loginApi } from '@/api/auth'

describe('登录设备凭证', () => {
  beforeEach(() => {
    const store = new Map<string, string>()
    vi.stubGlobal('localStorage', {
      getItem: (k: string) => store.get(k) ?? null,
      setItem: (k: string, v: string) => void store.set(k, v),
    })
    request.mockReset()
  })
  afterEach(() => vi.unstubAllGlobals())

  it('登录成功后记住，下次只对同一账号带上', async () => {
    request.mockResolvedValue({ token: 't', device: 'dev-ada', user: { name: 'ada', role: 'owner' } })
    await loginApi({ username: 'ada', password: 'pw' })
    expect(request.mock.calls[0][1].json).toEqual({ user_name: 'ada', password: 'pw' })
    await loginApi({ username: 'ada', password: 'pw' })
    expect(request.mock.calls[1][1].json.device).toBe('dev-ada')
    await loginApi({ username: 'bob', password: 'pw' })
    expect(request.mock.calls[2][1].json).toEqual({ user_name: 'bob', password: 'pw' })
  })
})
