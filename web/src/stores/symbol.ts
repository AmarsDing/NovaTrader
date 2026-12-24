/**
 * 全局证券与多色联动组 Store（视频设计指引 §8「切 symbol 不换布局」+ 综合升级总方案 §3.6.4）：
 * - 100% 向后兼容既有 `code` / `name` / `source` / `switchedAt` / `setSymbol` / `fillName`；
 * - 新增 FDC3 风格 4 色联动组元数据（global `G` / red `1` / blue `2` / green `3` / purple `4` / unlinked `∅`）；
 * - 提供 `broadcastPanelSymbol(panelId, code, sourcePanelId)` 与 `usePanelLinkGroup(panelId)`，
 *   携带 `lastSource`（`sourcePanelId` + `forceSelfRefetch: false`）支持发信面板自我回声抑制；
 * - 支持按联动组维护独立当前标的，以及同组多 K 线十字线时间戳同步（`groupCrosshairTs`）。
 */
import { defineStore } from 'pinia'
import { computed, ref, toValue, type MaybeRefOrGetter } from 'vue'
import { useSecurityStore } from '@/stores/security'
import { normalizeCode } from '@/utils/symbol'

export type SymbolColorGroup = 'red' | 'blue' | 'green' | 'purple'

export type SymbolLinkGroup = SymbolColorGroup | 'global' | 'unlinked'

export type SharedSymbolGroup = Exclude<SymbolLinkGroup, 'unlinked'>

export const SYMBOL_COLOR_GROUPS: readonly SymbolColorGroup[] = ['red', 'blue', 'green', 'purple'] as const

export const SYMBOL_LINK_GROUPS: readonly SymbolLinkGroup[] = [
  'global',
  'red',
  'blue',
  'green',
  'purple',
  'unlinked',
] as const

export type Fdc3ChannelGlyph = 'G' | '1' | '2' | '3' | '4' | '∅'

export interface Fdc3ChannelMeta {
  id: SymbolLinkGroup
  /** 色觉无关字母/数字标识：G / 1 / 2 / 3 / 4 / ∅ */
  glyph: Fdc3ChannelGlyph
  label: string
  shortLabel: string
  /** 纯语义 token 引用（禁止裸色值） */
  colorVar: string
}

export const FDC3_CHANNELS: readonly Fdc3ChannelMeta[] = [
  { id: 'global', glyph: 'G', label: '全局联动', shortLabel: '全局', colorVar: 'var(--nt-text-2)' },
  { id: 'red', glyph: '1', label: '红色联动组', shortLabel: '红组', colorVar: 'var(--nt-link-1, var(--nt-up))' },
  { id: 'blue', glyph: '2', label: '蓝色联动组', shortLabel: '蓝组', colorVar: 'var(--nt-link-2, var(--nt-accent))' },
  { id: 'green', glyph: '3', label: '绿色联动组', shortLabel: '绿组', colorVar: 'var(--nt-link-3, var(--nt-down))' },
  { id: 'purple', glyph: '4', label: '紫色联动组', shortLabel: '紫组', colorVar: 'var(--nt-link-4, var(--nt-ai))' },
  { id: 'unlinked', glyph: '∅', label: '独立不联动', shortLabel: '独立', colorVar: 'var(--nt-text-3)' },
] as const

export function getFdc3Channel(group: SymbolLinkGroup): Fdc3ChannelMeta {
  return FDC3_CHANNELS.find((c) => c.id === group) ?? FDC3_CHANNELS[0]!
}

export interface SymbolSwitch {
  code: string
  name: string
  source: string
  switchedAt: number
}

export interface SymbolGroupState {
  code: string
  source: string
  switchedAt: number
}

/** 联动广播发信元信息：用于发信面板回声抑制（sourcePanelId 相同且 forceSelfRefetch === false 时不重复自刷）。 */
export interface SymbolBroadcastSource {
  sourcePanelId: string
  forceSelfRefetch: boolean
  at: number
}

export interface BroadcastPanelSymbolOptions {
  displayName?: string
  forceSelfRefetch?: boolean
  group?: SymbolLinkGroup
}

const LINK_GROUPS_STORAGE_KEY = 'nt.panel.linkgroups.v1'
const VALID_LINK_GROUPS = new Set<string>(SYMBOL_LINK_GROUPS)

function loadPanelLinkGroupsFromStorage(): Record<string, SymbolLinkGroup> {
  try {
    if (typeof localStorage === 'undefined') return {}
    const raw = localStorage.getItem(LINK_GROUPS_STORAGE_KEY)
    if (!raw) return {}
    const parsed = JSON.parse(raw) as Record<string, unknown>
    if (!parsed || typeof parsed !== 'object') return {}
    const out: Record<string, SymbolLinkGroup> = {}
    for (const [k, v] of Object.entries(parsed)) {
      if (typeof v === 'string' && VALID_LINK_GROUPS.has(v)) {
        out[k] = v as SymbolLinkGroup
      }
    }
    return out
  } catch {
    return {}
  }
}

function emptyGroupMap(): Record<SymbolColorGroup, SymbolGroupState> {
  return {
    red: { code: '', source: '', switchedAt: 0 },
    blue: { code: '', source: '', switchedAt: 0 },
    green: { code: '', source: '', switchedAt: 0 },
    purple: { code: '', source: '', switchedAt: 0 },
  }
}

function emptyCrosshairMap(): Record<SharedSymbolGroup, number | null> {
  return {
    global: null,
    red: null,
    blue: null,
    green: null,
    purple: null,
  }
}

function emptyCrosshairSourceMap(): Record<SharedSymbolGroup, string> {
  return {
    global: '',
    red: '',
    blue: '',
    green: '',
    purple: '',
  }
}

function emptyLastSourceMap(): Record<SharedSymbolGroup, SymbolBroadcastSource> {
  return {
    global: { sourcePanelId: '', forceSelfRefetch: false, at: 0 },
    red: { sourcePanelId: '', forceSelfRefetch: false, at: 0 },
    blue: { sourcePanelId: '', forceSelfRefetch: false, at: 0 },
    green: { sourcePanelId: '', forceSelfRefetch: false, at: 0 },
    purple: { sourcePanelId: '', forceSelfRefetch: false, at: 0 },
  }
}

export function isColorGroup(group: string): group is SymbolColorGroup {
  return group === 'red' || group === 'blue' || group === 'green' || group === 'purple'
}

export const useSymbolStore = defineStore('symbol', () => {
  const code = ref('')
  const source = ref('')
  const switchedAt = ref(0)
  const groupSymbols = ref<Record<SymbolColorGroup, SymbolGroupState>>(emptyGroupMap())
  const groupCrosshairTs = ref<Record<SharedSymbolGroup, number | null>>(emptyCrosshairMap())
  const groupCrosshairSource = ref<Record<SharedSymbolGroup, string>>(emptyCrosshairSourceMap())
  const lastSource = ref<Record<SharedSymbolGroup, SymbolBroadcastSource>>(emptyLastSourceMap())
  const panelLinkGroups = ref<Record<string, SymbolLinkGroup>>(loadPanelLinkGroupsFromStorage())
  const security = useSecurityStore()

  // 与 workspace/panel-registry 的 setPanelLinkGroup 保持同源同步，避免静态循环依赖。
  if (typeof window !== 'undefined') {
    window.addEventListener('nt:workspace-prefs-dirty', (ev: Event) => {
      const detail = (ev as CustomEvent<{ source?: string; panelId?: string; group?: string }>).detail
      if (detail?.source !== 'link-group' || !detail.panelId || !detail.group) return
      if (VALID_LINK_GROUPS.has(detail.group)) {
        panelLinkGroups.value[detail.panelId] = detail.group as SymbolLinkGroup
      }
    })
  }

  /** 名称唯一出处：§6.2 名称字典。历史字段名保留（空串=未取到），fillName 逻辑下沉为字典写入。 */
  const name = computed(() => (code.value ? security.resolve(code.value).name : ''))

  /** 读取面板实例绑定的联动组（缺省 global）。 */
  function getPanelGroup(panelId: string): SymbolLinkGroup {
    if (!panelId) return 'global'
    return panelLinkGroups.value[panelId] ?? 'global'
  }

  /** 设置面板实例的联动组并写回本地存储键（与 panel-registry 同键）。 */
  function setPanelGroup(panelId: string, group: SymbolLinkGroup): void {
    if (!panelId || !VALID_LINK_GROUPS.has(group)) return
    panelLinkGroups.value[panelId] = group
    try {
      if (typeof localStorage !== 'undefined') {
        localStorage.setItem(LINK_GROUPS_STORAGE_KEY, JSON.stringify(panelLinkGroups.value))
      }
    } catch {
      /* optional */
    }
  }

  /** 归一逻辑单源在 @/utils/symbol（与 backend/pkg/symbol FromAShareCode 同一代码段规则）。 */
  function setSymbol(raw: string, from: string, displayName?: string, forceSelfRefetch = false): boolean {
    const next = normalizeCode(raw)
    if (!next) return false
    // 顺手养字典：displayName 落名称字典；缺名走后台批量补（fetcher 未注册时静默 noop）。
    if (displayName) security.put([{ code: next, name: displayName }])
    security.ensure([next])
    if (next === code.value) return false
    const now = Date.now()
    code.value = next
    source.value = from
    switchedAt.value = now
    lastSource.value.global = { sourcePanelId: from, forceSelfRefetch, at: now }
    // 切票后同步清空 global 组旧标的十字线时间戳，与 4 色联动组行为完全对称。
    groupCrosshairTs.value.global = null
    groupCrosshairSource.value.global = ''
    return true
  }

  /**
   * 按联动组切换标的：
   * - 'global'：等价于 setSymbol；
   * - 'red' | 'blue' | 'green' | 'purple'：仅更新该色组当前标的，不污染全局与其他组；
   * - 'unlinked'：不写入任何共享组（仅顺手养名称字典），返回 false。
   */
  function setGroupSymbol(
    group: SymbolLinkGroup,
    raw: string,
    from: string,
    displayName?: string,
    forceSelfRefetch = false,
  ): boolean {
    if (group === 'global') return setSymbol(raw, from, displayName, forceSelfRefetch)
    const next = normalizeCode(raw)
    if (!next) return false
    if (displayName) security.put([{ code: next, name: displayName }])
    security.ensure([next])
    if (group === 'unlinked') return false
    const cur = groupSymbols.value[group]
    if (cur.code === next) return false
    const now = Date.now()
    groupSymbols.value[group] = {
      code: next,
      source: from,
      switchedAt: now,
    }
    lastSource.value[group] = { sourcePanelId: from, forceSelfRefetch, at: now }
    // 切票后清空同组旧标的十字线时间戳，避免误对齐到旧标的时点。
    groupCrosshairTs.value[group] = null
    groupCrosshairSource.value[group] = ''
    return true
  }

  /**
   * 按面板实例所属联动组广播新标的，并记录发信方 `sourcePanelId` 与 `forceSelfRefetch`（默认 false），
   * 使发信面板可通过 `lastSource` 抑制自身重复拉数与滚动条跳回顶部。
   */
  function broadcastPanelSymbol(
    panelId: string,
    rawCode: string,
    sourcePanelId?: string,
    opts?: BroadcastPanelSymbolOptions,
  ): boolean {
    const group = opts?.group ?? getPanelGroup(panelId)
    const from = sourcePanelId || panelId || 'panel'
    const forceSelfRefetch = opts?.forceSelfRefetch ?? false
    return setGroupSymbol(group, rawCode, from, opts?.displayName, forceSelfRefetch)
  }

  /** 读取指定联动组当前规范代码；unlinked 恒返回空串（由面板自行维护局部代码）。 */
  function getGroupSymbol(group: SymbolLinkGroup): string {
    if (group === 'global') return code.value
    if (group === 'unlinked') return ''
    return groupSymbols.value[group].code
  }

  /** 读取指定联动组当前标的显示名（走统一名称字典；未取到回空串）。 */
  function getGroupName(group: SymbolLinkGroup): string {
    const sym = getGroupSymbol(group)
    return sym ? security.resolve(sym).name : ''
  }

  /** 清空指定颜色组的标的与十字线。 */
  function clearGroupSymbol(group: SymbolColorGroup): void {
    groupSymbols.value[group] = { code: '', source: '', switchedAt: 0 }
    lastSource.value[group] = { sourcePanelId: '', forceSelfRefetch: false, at: 0 }
    groupCrosshairTs.value[group] = null
    groupCrosshairSource.value[group] = ''
  }

  /**
   * 广播同组十字线时间戳（epoch 秒或毫秒，由同组图表统一口径）；
   * unlinked 组不广播；source 记录发起图表 id 以防自我回声。
   */
  function setGroupCrosshair(group: SymbolLinkGroup, ts: number | null, from = ''): void {
    if (group === 'unlinked') return
    const next = ts !== null && Number.isFinite(ts) ? ts : null
    groupCrosshairTs.value[group] = next
    groupCrosshairSource.value[group] = next !== null ? from : ''
  }

  function clearGroupCrosshair(group: SymbolLinkGroup): void {
    if (group === 'unlinked') return
    groupCrosshairTs.value[group] = null
    groupCrosshairSource.value[group] = ''
  }

  function getGroupCrosshair(group: SymbolLinkGroup): number | null {
    if (group === 'unlinked') return null
    return groupCrosshairTs.value[group]
  }

  /** 接口回来后的名称回填：写入名称字典——慢响应只落自己代码那一格，天然盖不到当前票。 */
  function fillName(forCode: string, displayName: string) {
    if (!displayName) return
    security.put([{ code: forCode, name: displayName }])
  }

  return {
    code,
    name,
    source,
    switchedAt,
    groupSymbols,
    groupCrosshairTs,
    groupCrosshairSource,
    lastSource,
    panelLinkGroups,
    getPanelGroup,
    setPanelGroup,
    setSymbol,
    setGroupSymbol,
    broadcastPanelSymbol,
    getGroupSymbol,
    getGroupName,
    clearGroupSymbol,
    setGroupCrosshair,
    clearGroupCrosshair,
    getGroupCrosshair,
    fillName,
  }
})

/** 独立便捷入口：按面板联动组广播标的（委托给活跃 Pinia 的 useSymbolStore）。 */
export function broadcastPanelSymbol(
  panelId: string,
  rawCode: string,
  sourcePanelId?: string,
  opts?: BroadcastPanelSymbolOptions,
): boolean {
  return useSymbolStore().broadcastPanelSymbol(panelId, rawCode, sourcePanelId, opts)
}

/** 面板级 FDC3 联动组组合式函数：统一解析联动通道、当前标的、回声抑制（isSelfEcho）与广播方法。 */
export function usePanelLinkGroup(panelId: MaybeRefOrGetter<string>) {
  const store = useSymbolStore()
  const resolvedPanelId = computed(() => toValue(panelId) || '')
  const group = computed<SymbolLinkGroup>({
    get: () => store.getPanelGroup(resolvedPanelId.value),
    set: (next) => store.setPanelGroup(resolvedPanelId.value, next),
  })
  const channel = computed<Fdc3ChannelMeta>(() => getFdc3Channel(group.value))
  const symbol = computed<string>(() => store.getGroupSymbol(group.value))
  const name = computed<string>(() => store.getGroupName(group.value))
  const lastSource = computed<SymbolBroadcastSource | null>(() =>
    group.value === 'unlinked' ? null : store.lastSource[group.value],
  )
  const isSelfEcho = computed<boolean>(() => {
    const src = lastSource.value
    if (!src || src.forceSelfRefetch) return false
    return src.sourcePanelId !== '' && src.sourcePanelId === resolvedPanelId.value
  })

  function broadcast(rawCode: string, displayName?: string, opts?: { forceSelfRefetch?: boolean }): boolean {
    return store.broadcastPanelSymbol(resolvedPanelId.value, rawCode, resolvedPanelId.value, {
      displayName,
      forceSelfRefetch: opts?.forceSelfRefetch ?? false,
    })
  }

  function setCrosshair(ts: number | null): void {
    store.setGroupCrosshair(group.value, ts, resolvedPanelId.value)
  }

  function setGroup(next: SymbolLinkGroup): void {
    store.setPanelGroup(resolvedPanelId.value, next)
  }

  return {
    panelId: resolvedPanelId,
    group,
    channel,
    symbol,
    name,
    lastSource,
    isSelfEcho,
    broadcast,
    setCrosshair,
    setGroup,
  }
}
