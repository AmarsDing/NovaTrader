// shortcut-registry.ts：全局快捷键登记表唯一出处（W5b；UI 宪法 R-UI-31/37；综合升级总方案 §3.6.4）。
//
// 纪律：
//   - 组合键先归一（ctrl→alt→shift→meta→key 固定序、键名大写），同一 scope+combo 只许一个 id；
//   - 重复登记即抛 ShortcutConflictError（面板重复挂载不静默覆盖，冲突必须当场暴露）；
//   - 面板卸载调 unregisterScope(panelId) 全量释放，泄漏的键不得继续吞事件；
//   - 「提交前拦截」：isEditableTarget 命中输入控件时不触发（快捷键不劫持打字）；
//   - 全部全局快捷键集中登记在 GLOBAL_SHORTCUT_SPECS / globalShortcutRegistry：
//     下单条采用安全的 Alt+B / Alt+S（对齐 CLAUDE.md），禁止裸 B/S 误触。

export interface ShortcutSpec {
  /** 全局唯一 id，约定 `<panel>.<action>`，如 trade.buy / global.order.buy */
  id: string
  /** 组合键，如 'F9'、'alt+B'、'ctrl+alt+k'；大小写与顺序由 normalizeCombo 归一 */
  combo: string
  /** 人类可读说明（帮助面板/提示位直接引用） */
  desc: string
  /** 归属面板 id；缺省 'global'，面板注销按此全量释放 */
  scope?: string
  /** 是否允许在可编辑输入框内触发（如 Ctrl+K / Ctrl+Shift+P）；默认 false，绝不劫持打字。 */
  allowInInput?: boolean
}

/** 处理器返回 false 表示当前模式下主动放行（例如 cockpit 模式忽略 Shift+1..9），不吞事件。 */
export type ShortcutHandler = () => boolean | void

export class ShortcutConflictError extends Error {
  constructor(
    readonly combo: string,
    readonly scope: string,
    readonly existingId: string,
    readonly incomingId: string,
  ) {
    super(`快捷键冲突：${scope} 内 ${combo} 已被 ${existingId} 占用（${incomingId}）`)
    this.name = 'ShortcutConflictError'
  }
}

const MOD_ORDER = ['ctrl', 'alt', 'shift', 'meta'] as const
const MOD_ALIAS: Record<string, string> = {
  ctrl: 'ctrl',
  control: 'ctrl',
  alt: 'alt',
  option: 'alt',
  shift: 'shift',
  meta: 'meta',
  cmd: 'meta',
  command: 'meta',
}

/** 组合键归一：修饰键固定序 + 主键大写（单字符）/原名（F9、Enter、Escape）。 */
export function normalizeCombo(combo: string): string {
  const parts = combo
    .split(/[+\s]+/)
    .map((p) => p.trim().toLowerCase())
    .filter(Boolean)
  const mods = new Set<string>()
  let key = ''
  for (const p of parts) {
    const mod = MOD_ALIAS[p]
    if (mod) mods.add(mod)
    else key = p.length === 1 ? p.toUpperCase() : p.charAt(0).toUpperCase() + p.slice(1)
  }
  const ordered = MOD_ORDER.filter((m) => mods.has(m))
  return [...ordered, key].filter(Boolean).join('+')
}

/** 键盘事件 → 归一组合键（"meta" 与 ctrl 不合并：跨平台语义不同，登记表显式区分）。
 *  对 Shift+Digit1..9（浏览器 event.key 为 '!' 等符号）及 macOS Alt+Key（产生特殊字符）自动回退 event.code。 */
export function comboFromEvent(e: KeyboardEvent): string {
  if (!e.key || e.key === 'Unidentified') return ''
  let rawKey = e.key
  const code = typeof e.code === 'string' ? e.code : ''
  if (e.shiftKey && code) {
    const dm = /^Digit([0-9])$/.exec(code)
    if (dm) rawKey = dm[1]
  } else if (e.altKey && code && !/^[A-Za-z0-9]$/.test(rawKey)) {
    const km = /^Key([A-Z])$/.exec(code)
    if (km) rawKey = km[1]
  }
  const parts: string[] = []
  if (e.ctrlKey) parts.push('ctrl')
  if (e.altKey) parts.push('alt')
  if (e.shiftKey) parts.push('shift')
  if (e.metaKey) parts.push('meta')
  parts.push(rawKey)
  return normalizeCombo(parts.join('+'))
}

/** IME 组合输入守卫：中文/日文输入法组字期间一律放行，禁止快捷键截胡。 */
export function isComposingEvent(e: KeyboardEvent): boolean {
  return Boolean(e.isComposing || e.keyCode === 229)
}

/** 阻塞模态窗守卫：存在 aria-modal="true" 对话框（含 L4 告警、LIVE 确认单、配置中心等）时抑制全局快捷键。 */
export function hasBlockingModal(): boolean {
  if (typeof document === 'undefined') return false
  return Boolean(document.querySelector('[aria-modal="true"]'))
}

/** 原生右键菜单抑制判据（AGENTS.md §6 #18）：放行输入控件与非空选中文本，其余静默拦截。 */
export function shouldSuppressContextMenu(event: MouseEvent, win: Window | null = typeof window !== 'undefined' ? window : null): boolean {
  if (event.defaultPrevented) return false
  if (isEditableTarget(event.target)) return false
  const selection = win?.getSelection()?.toString().trim() ?? ''
  if (selection) return false
  return true
}

/** 桌面 WebView2 破坏性默认热键判据（F5 / Ctrl+R / Ctrl+P / Alt+Left / Alt+Right）。
 *  注意：Ctrl+Shift+P 为命令面板快捷键，不可拦截。 */
export function isDestructiveWebViewKey(event: KeyboardEvent): boolean {
  if (event.defaultPrevented) return false
  const key = event.key.toLowerCase()
  if (key === 'f5') return true
  if ((event.ctrlKey || event.metaKey) && key === 'r') return true
  if ((event.ctrlKey || event.metaKey) && !event.shiftKey && key === 'p') return true
  if (event.altKey && !event.ctrlKey && !event.metaKey && (event.key === 'ArrowLeft' || event.key === 'ArrowRight')) {
    return true
  }
  return false
}

/** 焦点在可编辑控件里时不触发快捷键（不劫持打字）。 */
export function isEditableTarget(target: EventTarget | null): boolean {
  const el = target as HTMLElement | null
  if (!el || typeof el.tagName !== 'string') return false
  const tag = el.tagName.toLowerCase()
  if (tag === 'input' || tag === 'textarea' || tag === 'select') return true
  // jsdom 不实现 isContentEditable 映射，补 contenteditable 属性与祖先检查兜底。
  if (el.isContentEditable) return true
  if (typeof el.getAttribute === 'function' && el.getAttribute('contenteditable') === 'true') return true
  return typeof el.closest === 'function' && !!el.closest('[contenteditable="true"]')
}

export interface ShortcutRegistry {
  register(spec: ShortcutSpec): void
  /** 绑定处理器；返回解绑函数。未登记 id 直接抛错（先登记后绑定）。 */
  bind(id: string, handler: ShortcutHandler): () => void
  unregister(id: string): void
  /** 面板注销：释放该 scope 下全部登记与处理器。 */
  unregisterScope(scope: string): void
  /** 命中返回 id（并执行处理器语义交给调用方 decide）；scope 未命中 global 兜底。 */
  resolve(e: KeyboardEvent, scope?: string): string | null
  run(e: KeyboardEvent, scope?: string): boolean
  list(): ShortcutSpec[]
}

export function createShortcutRegistry(): ShortcutRegistry {
  const specs = new Map<string, Required<Omit<ShortcutSpec, 'allowInInput'>> & { allowInInput: boolean }>()
  const handlers = new Map<string, ShortcutHandler>()
  /** `${scope}|${combo}` → id */
  const index = new Map<string, string>()

  const scopeOf = (spec: ShortcutSpec) => spec.scope || 'global'

  function register(spec: ShortcutSpec) {
    if (!spec.id || !spec.combo) throw new Error('快捷键登记缺 id 或 combo')
    if (specs.has(spec.id)) throw new Error(`快捷键 id 重复登记：${spec.id}`)
    const scope = scopeOf(spec)
    const combo = normalizeCombo(spec.combo)
    const key = `${scope}|${combo}`
    const existing = index.get(key)
    if (existing) throw new ShortcutConflictError(combo, scope, existing, spec.id)
    specs.set(spec.id, { ...spec, combo, scope, allowInInput: Boolean(spec.allowInInput) })
    index.set(key, spec.id)
  }

  function unregister(id: string) {
    const spec = specs.get(id)
    if (!spec) return
    specs.delete(id)
    handlers.delete(id)
    index.delete(`${spec.scope}|${spec.combo}`)
  }

  function bind(id: string, handler: ShortcutHandler) {
    if (!specs.has(id)) throw new Error(`快捷键未登记即绑定：${id}`)
    handlers.set(id, handler)
    return () => {
      if (handlers.get(id) === handler) handlers.delete(id)
    }
  }

  function resolve(e: KeyboardEvent, scope = 'global'): string | null {
    const combo = comboFromEvent(e)
    if (!combo) return null
    const hit = index.get(`${scope}|${combo}`)
    if (hit) return hit
    if (scope !== 'global') return index.get(`global|${combo}`) ?? null
    return null
  }

  return {
    register,
    bind,
    unregister,
    unregisterScope(scope) {
      for (const spec of [...specs.values()]) {
        if (spec.scope === scope) unregister(spec.id)
      }
    },
    resolve,
    run(e, scope = 'global') {
      if (isComposingEvent(e) || e.repeat) return false
      const id = resolve(e, scope)
      if (!id) return false
      const spec = specs.get(id)
      if (!spec?.allowInInput && isEditableTarget(e.target)) return false
      const handler = handlers.get(id)
      if (!handler) return false
      return handler() !== false
    },
    list() {
      return [...specs.values()].map((s) => ({ ...s }))
    },
  }
}

/**
 * 全站工作台全局快捷键规范清单（唯一权威登记源）。
 * - 下单热键严格使用 Alt+B / Alt+S（CLAUDE.md 决策 3），彻底废除裸 B / S；
 * - Shift+1..9 仅在专家多屏（dock）模式生效，驾驶舱（cockpit）模式下守卫放行。
 */
export const GLOBAL_SHORTCUT_SPECS: readonly ShortcutSpec[] = [
  { id: 'global.palette.panel', combo: 'Ctrl+K', desc: '打开命令面板（标的直达与面板）', scope: 'global', allowInInput: true },
  { id: 'global.palette.panel.meta', combo: 'Meta+K', desc: '打开命令面板（macOS 标的与面板）', scope: 'global', allowInInput: true },
  { id: 'global.palette.command', combo: 'Ctrl+Shift+P', desc: '打开命令面板（命令态）', scope: 'global', allowInInput: true },
  { id: 'global.palette.command.meta', combo: 'Meta+Shift+P', desc: '打开命令面板（macOS 命令态）', scope: 'global', allowInInput: true },
  { id: 'global.palette.command.alt', combo: 'Ctrl+Shift+K', desc: '打开命令面板（命令态备用键）', scope: 'global', allowInInput: true },
  { id: 'global.palette.command.alt.meta', combo: 'Meta+Shift+K', desc: '打开命令面板（macOS 命令态备用键）', scope: 'global', allowInInput: true },
  { id: 'global.palette.slash', combo: '/', desc: '打开命令面板（非输入态一键搜索）', scope: 'global' },
  { id: 'global.layout.undo', combo: 'Ctrl+Z', desc: '专家多屏布局撤销（仅 Dock 模式）', scope: 'global' },
  { id: 'global.layout.undo.meta', combo: 'Meta+Z', desc: '专家多屏布局撤销（macOS，仅 Dock 模式）', scope: 'global' },
  { id: 'global.layout.redo', combo: 'Ctrl+Shift+Z', desc: '专家多屏布局重做（仅 Dock 模式）', scope: 'global' },
  { id: 'global.layout.redo.meta', combo: 'Meta+Shift+Z', desc: '专家多屏布局重做（macOS，仅 Dock 模式）', scope: 'global' },
  { id: 'global.layout.redo.win', combo: 'Ctrl+Y', desc: '专家多屏布局重做（Windows 标准，仅 Dock 模式）', scope: 'global' },
  { id: 'global.help', combo: 'F1', desc: '打开功能卡与热键帮助浮层', scope: 'global' },
  { id: 'global.f10', combo: 'F10', desc: '打开当前标的 F10 基本面与公告抽屉', scope: 'global' },
  { id: 'global.order.buy', combo: 'Alt+B', desc: '快捷买入预填（驾驶舱聚焦买单舱 / 多屏预填买单，不自动提交）', scope: 'global' },
  { id: 'global.order.sell', combo: 'Alt+S', desc: '快捷卖出预填（驾驶舱聚焦卖单舱 / 多屏预填卖单，不自动提交）', scope: 'global' },
  { id: 'global.slot.1', combo: '1', desc: '驾驶舱切第 1 航道 / 多屏切第 1 面板', scope: 'global' },
  { id: 'global.slot.2', combo: '2', desc: '驾驶舱切第 2 航道 / 多屏切第 2 面板', scope: 'global' },
  { id: 'global.slot.3', combo: '3', desc: '驾驶舱切第 3 航道 / 多屏切第 3 面板', scope: 'global' },
  { id: 'global.slot.4', combo: '4', desc: '驾驶舱切第 4 航道 / 多屏切第 4 面板', scope: 'global' },
  { id: 'global.slot.5', combo: '5', desc: '驾驶舱切第 5 航道 / 多屏切第 5 面板', scope: 'global' },
  { id: 'global.slot.6', combo: '6', desc: '多屏切组内第 6 面板', scope: 'global' },
  { id: 'global.slot.7', combo: '7', desc: '多屏切组内第 7 面板', scope: 'global' },
  { id: 'global.slot.8', combo: '8', desc: '多屏切组内第 8 面板', scope: 'global' },
  { id: 'global.slot.9', combo: '9', desc: '多屏切组内第 9 面板', scope: 'global' },
  { id: 'global.view.level', combo: 'Shift+V', desc: '简洁视图 / 专业视图切换', scope: 'global' },
  { id: 'global.panel.trade', combo: 'Shift+T', desc: '打开交易面板', scope: 'global' },
  { id: 'global.killswitch', combo: 'Shift+K', desc: '打开 Kill Switch 急停确认', scope: 'global' },
  { id: 'global.panel.limit-ladder', combo: 'Shift+M', desc: '打开涨停梯队面板', scope: 'global' },
  { id: 'global.panel.risk-chain', combo: 'Shift+R', desc: '打开风控链面板', scope: 'global' },
  { id: 'global.desk.1', combo: 'Shift+1', desc: '专家多屏切换交易时段桌 1（盘前准备）', scope: 'global' },
  { id: 'global.desk.2', combo: 'Shift+2', desc: '专家多屏切换交易时段桌 2（竞价监控）', scope: 'global' },
  { id: 'global.desk.3', combo: 'Shift+3', desc: '专家多屏切换交易时段桌 3（打板作战）', scope: 'global' },
  { id: 'global.desk.4', combo: 'Shift+4', desc: '专家多屏切换交易时段桌 4（盘后复盘）', scope: 'global' },
  { id: 'global.preset.5', combo: 'Shift+5', desc: '专家多屏套用布局预设 5', scope: 'global' },
  { id: 'global.preset.6', combo: 'Shift+6', desc: '专家多屏套用布局预设 6', scope: 'global' },
  { id: 'global.preset.7', combo: 'Shift+7', desc: '专家多屏套用布局预设 7', scope: 'global' },
  { id: 'global.preset.8', combo: 'Shift+8', desc: '专家多屏套用布局预设 8', scope: 'global' },
  { id: 'global.preset.9', combo: 'Shift+9', desc: '专家多屏套用布局预设 9', scope: 'global' },
] as const

/** 向指定注册表幂等补齐全部全局快捷键登记（已登记同 id 时跳过，不破坏冲突检测语义）。 */
export function ensureGlobalShortcuts(registry: ShortcutRegistry): void {
  const existingIds = new Set(registry.list().map((s) => s.id))
  for (const spec of GLOBAL_SHORTCUT_SPECS) {
    if (!existingIds.has(spec.id)) {
      registry.register(spec)
    }
  }
}

/** 全站共享快捷键注册表单例（模块加载时即完成全部全局快捷键登记）。 */
export const globalShortcutRegistry: ShortcutRegistry = createShortcutRegistry()
ensureGlobalShortcuts(globalShortcutRegistry)
