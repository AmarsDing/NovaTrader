/**
 * 全局证券与多色联动组 Store（视频设计指引 §8「切 symbol 不换布局」+ 综合升级总方案 §3.6.4）：
 * - 100% 向后兼容既有 `code` / `name` / `source` / `switchedAt` / `setSymbol` / `fillName`；
 * - 新增 OpenBB 风格 4 色联动组（red / blue / green / purple）+ global（默认主联动）+ unlinked（独立不联动）；
 * - 支持按联动组维护独立当前标的，以及同组多 K 线十字线时间戳同步（`groupCrosshairTs`）。
 */
import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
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
  const security = useSecurityStore()

  /** 名称唯一出处：§6.2 名称字典。历史字段名保留（空串=未取到），fillName 逻辑下沉为字典写入。 */
  const name = computed(() => (code.value ? security.resolve(code.value).name : ''))

  /** 归一逻辑单源在 @/utils/symbol（与 backend/pkg/symbol FromAShareCode 同一代码段规则）。 */
  function setSymbol(raw: string, from: string, displayName?: string): boolean {
    const next = normalizeCode(raw)
    if (!next) return false
    // 顺手养字典：displayName 落名称字典；缺名走后台批量补（fetcher 未注册时静默 noop）。
    if (displayName) security.put([{ code: next, name: displayName }])
    security.ensure([next])
    if (next === code.value) return false
    code.value = next
    source.value = from
    switchedAt.value = Date.now()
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
  function setGroupSymbol(group: SymbolLinkGroup, raw: string, from: string, displayName?: string): boolean {
    if (group === 'global') return setSymbol(raw, from, displayName)
    const next = normalizeCode(raw)
    if (!next) return false
    if (displayName) security.put([{ code: next, name: displayName }])
    security.ensure([next])
    if (group === 'unlinked') return false
    const cur = groupSymbols.value[group]
    if (cur.code === next) return false
    groupSymbols.value[group] = {
      code: next,
      source: from,
      switchedAt: Date.now(),
    }
    // 切票后清空同组旧标的十字线时间戳，避免误对齐到旧标的时点。
    groupCrosshairTs.value[group] = null
    groupCrosshairSource.value[group] = ''
    return true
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
    setSymbol,
    setGroupSymbol,
    getGroupSymbol,
    getGroupName,
    clearGroupSymbol,
    setGroupCrosshair,
    clearGroupCrosshair,
    getGroupCrosshair,
    fillName,
  }
})
