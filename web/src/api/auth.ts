import { request } from '@/api/http'
import { pick } from '@/utils/format'
import type { LoginReply, LoginResult } from './types/auth'
import type { UserRole } from '@/types/session'

export interface LoginPayload {
  username: string
  password: string
}

const DEVICE_KEY = 'nt.device.v1'

function deviceOf(username: string): string | undefined {
  try {
    const saved = JSON.parse(localStorage.getItem(DEVICE_KEY) || '{}')
    return typeof saved[username] === 'string' ? saved[username] : undefined
  } catch {
    return undefined
  }
}

function rememberDevice(username: string, device: unknown): void {
  if (typeof device !== 'string' || !device) return
  try {
    const saved = JSON.parse(localStorage.getItem(DEVICE_KEY) || '{}')
    localStorage.setItem(DEVICE_KEY, JSON.stringify({ ...saved, [username]: device }))
  } catch {
    // 存不下只影响限流分桶，不影响登录。
  }
}

export async function loginApi(payload: LoginPayload): Promise<LoginResult> {
  const device = deviceOf(payload.username)
  const data = await request<LoginReply>('/api/v1/login', {
    method: 'POST',
    json: { user_name: payload.username, password: payload.password, ...(device ? { device } : {}) },
  })
  rememberDevice(payload.username, data?.device)
  const user = data?.user && typeof data.user === 'object' ? data.user : {}
  const name = pick<string>(user, 'displayName', 'display_name', 'name', 'userName', 'user_name') || payload.username
  const roleRaw = pick<string>(user, 'role', 'Role') || ''
  return {
    token: pick<string>(data, 'token') || '',
    mustChangePassword: Boolean(data?.must_change_password),
    user: {
      id: pick<string>(user, 'id', 'userId', 'user_id') || '',
      name,
      displayName: name,
      role: String(roleRaw).toLowerCase() as UserRole,
      local: false,
    },
  }
}
