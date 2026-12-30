/**
 * 后端地址：配 admin 主机 + HTTP/WS 端口。
 * 优先级（D-03）：运行期注入 window.__NT_ENDPOINT__（/config.js）> 构建期 VITE_DEFAULT_* > 历史默认 2001/2003。
 * 部署镜像在容器启动时生成 config.js，避免「构建期变量丢失 → 首屏全连 2001」。
 * 桌面端不让界面直连 datahub / trade 等其他服务。
 * 共享机部署（如 44）可改端口避让冲突。
 */
import { getToken } from './token'

const HOST_KEY = 'nt_admin_host'
const HTTP_PORT_KEY = 'nt_admin_http_port'
const WS_PORT_KEY = 'nt_admin_ws_port'

type RuntimeEndpoint = {
  host?: string
  httpPort?: number | string
  wsPort?: number | string
}

declare global {
  interface Window {
    __NT_ENDPOINT__?: RuntimeEndpoint
  }
}

const RUNTIME: RuntimeEndpoint =
  typeof window === 'undefined' ? {} : window.__NT_ENDPOINT__ || {}

const DEFAULT_HTTP_PORT = readPort(
  RUNTIME.httpPort == null ? null : String(RUNTIME.httpPort),
  Number(import.meta.env.VITE_DEFAULT_HTTP_PORT) || 2001,
)
const DEFAULT_WS_PORT = readPort(
  RUNTIME.wsPort == null ? null : String(RUNTIME.wsPort),
  Number(import.meta.env.VITE_DEFAULT_WS_PORT) || 2003,
)
const DEFAULT_HOST =
  sanitizeHost(RUNTIME.host) || String(import.meta.env.VITE_DEFAULT_HOST || '127.0.0.1')

export function getHost(): string {
  const raw = localStorage.getItem(HOST_KEY) || DEFAULT_HOST
  return sanitizeHost(raw) || DEFAULT_HOST || '127.0.0.1'
}

export function setHost(value: unknown): string {
  const host = sanitizeHost(value)
  if (!host) throw new Error('请填写 admin 主机名或 IP')
  localStorage.setItem(HOST_KEY, host)
  return host
}

export function getHttpPort(): number {
  return readPort(localStorage.getItem(HTTP_PORT_KEY), DEFAULT_HTTP_PORT)
}

export function getWsPort(): number {
  return readPort(localStorage.getItem(WS_PORT_KEY), DEFAULT_WS_PORT)
}

export function setHttpPort(value: unknown): number {
  const port = parsePort(value)
  if (!port) throw new Error('请填写有效的 HTTP 端口（1–65535）')
  localStorage.setItem(HTTP_PORT_KEY, String(port))
  return port
}

export function setWsPort(value: unknown): number {
  const port = parsePort(value)
  if (!port) throw new Error('请填写有效的 WebSocket 端口（1–65535）')
  localStorage.setItem(WS_PORT_KEY, String(port))
  return port
}

export class EndpointError extends Error {
  constructor(public field: 'host' | 'httpPort' | 'wsPort', message: string) {
    super(message)
  }
}

/** 先校验整组，再写入兼容旧版的三个键。存储异常时恢复已写的键。 */
export function setEndpoint(host: unknown, httpPort: unknown, wsPort: unknown) {
  const name = sanitizeHost(host)
  if (!name) throw new EndpointError('host', '请填写有效的 admin 主机名或 IP')
  const http = parsePort(httpPort)
  if (!http) throw new EndpointError('httpPort', '请填写有效的 HTTP 端口（1–65535）')
  const ws = parsePort(wsPort)
  if (!ws) throw new EndpointError('wsPort', '请填写有效的 WebSocket 端口（1–65535）')
  const keys = [HOST_KEY, HTTP_PORT_KEY, WS_PORT_KEY]
  const values = [name, String(http), String(ws)]
  const previous = keys.map(key => localStorage.getItem(key))
  let i = 0
  try {
    for (; i < keys.length; i++) localStorage.setItem(keys[i], values[i])
  } catch (err) {
    while (--i >= 0) {
      const old = previous[i]
      if (old === null) localStorage.removeItem(keys[i])
      else localStorage.setItem(keys[i], old)
    }
    throw err
  }
  return { host: name, httpPort: String(http), wsPort: String(ws) }
}

export function httpBase(): string {
  return `http://${getHost()}:${getHttpPort()}`
}

export function wsUrl(): string {
  const url = `ws://${getHost()}:${getWsPort()}/ws`
  const token = getToken()
  if (!token) return url
  return `${url}?token=${encodeURIComponent(token)}`
}

export function sanitizeHost(value: unknown): string {
  const raw = String(value ?? '').trim().replace(/^(?:https?|wss?):\/\//i, '')
  if (!raw || /[\s@\\]/.test(raw) || /^[/?#]/.test(raw) || raw.includes('://')) return ''
  try {
    return new URL(`http://${raw}`).hostname
  } catch {
    return ''
  }
}

function readPort(raw: string | null, fallback: number): number {
  if (raw == null || raw === '') return fallback
  const n = Number(raw)
  if (!Number.isInteger(n) || n < 1 || n > 65535) return fallback
  return n
}

function parsePort(value: unknown): number | null {
  const raw = String(value ?? '').trim()
  if (!/^\d+$/.test(raw)) return null
  const n = Number(raw)
  if (!Number.isInteger(n) || n < 1 || n > 65535) return null
  return n
}
