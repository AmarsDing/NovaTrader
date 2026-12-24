/** 登录与会话（admin 自有接口 /api/v1/login）。 */
import type { SessionUser, UserRole } from '@/types/session'

export type { SessionUser, UserRole }

export interface LoginRequest {
  user_name: string
  password: string
  device?: string
}

export interface LoginReply {
  token?: string
  /** 设备凭证：不能代替口令，只让本机的登录次数限制与同一出口地址上的其他人分开计。 */
  device?: string
  must_change_password?: boolean
  user?: {
    id?: string
    name?: string
    display_name?: string
    role?: string
  }
}

export interface LoginResult {
  token: string
  mustChangePassword?: boolean
  user: SessionUser
}
