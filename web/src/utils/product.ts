/**
 * 产品模式能力位：服务端（admin 网关 /api/product）说了算，界面只按能力位显示。
 * 这里关掉的入口在服务端同样是 403；界面隐藏只是为了不给用户一排打不开的按钮。
 */
import { computed, reactive, readonly } from 'vue'

import { request } from '@/api/http'

export const CAPABILITIES = ['stock_signals', 'price_targets', 'price_prediction', 'trading', 'ai_analysis'] as const
export type Capability = (typeof CAPABILITIES)[number]

interface ProductState {
  mode: 'self_use' | 'public_research'
  notice: string
  capabilities: Record<Capability, boolean>
}

const all = (open: boolean) => Object.fromEntries(CAPABILITIES.map((c) => [c, open])) as Record<Capability, boolean>
const state = reactive<ProductState>({ mode: 'self_use', notice: '', capabilities: all(true) })

export const product = readonly(state)
export const isPublicResearch = computed(() => state.mode !== 'self_use')
export const can = (cap: Capability): boolean => state.capabilities[cap]

/** 收到回执后落位：模式不认识、能力位缺失或不是 true，一律按关闭处理。 */
export function applyProduct(raw: unknown): void {
  const data = (raw && typeof raw === 'object' ? raw : {}) as Record<string, unknown>
  const caps = (data.capabilities && typeof data.capabilities === 'object' ? data.capabilities : {}) as Record<string, unknown>
  const selfUse = data.mode === 'self_use'
  state.mode = selfUse ? 'self_use' : 'public_research'
  state.notice = typeof data.notice === 'string' ? data.notice : ''
  for (const cap of CAPABILITIES) state.capabilities[cap] = selfUse && caps[cap] === true
}

/**
 * 读不到（离线、旧版服务端没有这个接口）时保持现状：受限数据本来就由服务端挡住，
 * 不能因为一次网络抖动把自用界面整个藏起来。
 */
export async function refreshProduct(): Promise<void> {
  try {
    applyProduct(await request('/api/product', { timeoutMs: 2000 }))
  } catch {
    /* 保持现状 */
  }
}

/** 公开研究模式下可用的面板。新面板默认不在内，要开放须显式加进来。 */
const PUBLIC_PANELS = new Set([
  'market',
  'market-board',
  'limit-ladder',
  'intraday-alerts',
  'quote-sidebar',
  'intel',
  'backtest',
  'datasource-health',
  'datasource-center',
  'ops',
  'settings',
  'audit-trail',
])

export const panelAllowed = (id: string): boolean => !isPublicResearch.value || PUBLIC_PANELS.has(id)
