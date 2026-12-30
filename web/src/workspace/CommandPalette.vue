<script setup lang="ts">
/**
 * 命令面板（Ctrl+K / `/` 面板与标的态；Ctrl+Shift+P / Ctrl+Shift+K 命令态 `>`）：
 * - 统一接线 resolveCommand / resolveSymbolJump（中文名、拼音首字母、3–5 位前缀来自 securityStore.basics）
 *   + 双向助记符（`600519 F10`、`gzmt GP`、`600519 LHB`、`600519 AI`）
 *   + 预填下单语法（`BUY/SELL <ticker|pinyin> [qty]`，严格 `autoExecute: false` 仅预填不自动报单）
 *   + `帮助 <助记符>` 功能卡检索 + `设置 <关键词>` 配置分组直达；
 * - 模式感知路由：驾驶舱内切换标的/下单/F10/AI 绝不把用户踢去专家多屏 Dock；
 * - 发丝分割行、键盘 ↑↓ 自动 scrollIntoView、IME 组字保护、关闭回焦、最近代码严格 6 位纯数字。
 */
import { computed, getCurrentInstance, nextTick, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { askBrain } from '@/api/brain'
import { useAlertsStore } from '@/stores/alerts'
import { useAuthStore } from '@/stores/auth'
import { useF10Store } from '@/stores/f10'
import { useLayoutStore } from '@/stores/layout'
import { useRecentStore } from '@/stores/recent'
import { useSecurityStore } from '@/stores/security'
import { useSettingsStore } from '@/stores/settings'
import { useSymbolStore } from '@/stores/symbol'
import { createModalFocus } from '@/ui/modal-focus'
import { useOverlay } from '@/ui/useOverlay'
import { messageOf } from '@/utils/format'
import { normalizeCode } from '@/utils/symbol'
import { restartLink } from '@/ws/hub'
import {
  isTicker,
  resolveCommand,
  type SecurityCandidate,
  type UnifiedCommand,
} from './command-grammar'
import { refreshAll } from './connection-watchdog'
import {
  buildHelpSpecs,
  buildSettingsSpecs,
  COCKPIT_LANE_CARDS,
  parseHelpQuery,
  parseSettingsQuery,
} from './function-index'
import { getWorkbench } from './inject'
import { buildPaneAttachment, composePaneQuestion, offerAskCandidate } from './pane-context'
import { peekPanelParams } from './panel-bus'
import { getPanel } from './panel-registry'
import { isComposingEvent } from './shortcut-registry'
import type { WorkspaceIntent } from './shortcuts'

type PaletteMode = 'panel' | 'command'

interface Item {
  id: string
  label: string
  hint: string
  keywords?: string
  kind: 'panel' | 'command' | 'preset' | 'mnemonic' | 'recent' | 'ask' | 'symbol' | 'order' | 'setting' | 'lane'
  /** 关联面板 id（功能卡页脚取描述用）。 */
  panelId?: string
  /** undefined = 提示行（不可执行，Enter/点击忽略）；kind=ask 在 run() 特判。 */
  run?: () => void
}

const props = withDefaults(
  defineProps<{
    workspaceMode?: 'cockpit' | 'dock'
    missionTab?: string
  }>(),
  { workspaceMode: 'cockpit', missionTab: 'command' },
)

const emit = defineEmits<{
  (e: 'intent', intent: WorkspaceIntent): void
}>()

const instance = getCurrentInstance()
const router = useRouter()
const auth = useAuthStore()
const f10 = useF10Store()
const layout = useLayoutStore()
const settings = useSettingsStore()
const security = useSecurityStore()
const symbolStore = useSymbolStore()
const recent = useRecentStore()
const overlay = useOverlay(() => onEsc(), { blocking: true })
const focus = createModalFocus()
const dialog = ref<HTMLElement | null>(null)
const query = ref('')
const active = ref(0)
const inputEl = ref<HTMLInputElement | null>(null)
let previousFocus: HTMLElement | null = null

const mode = computed<PaletteMode>(() => (query.value.startsWith('>') ? 'command' : 'panel'))
const keyword = computed(() => (mode.value === 'command' ? query.value.slice(1) : query.value).trim())

/** 安全候选池：从名称字典 securityStore.basics + 最近 6 位代码汇总供拼音/中文/前缀联想。 */
const securityCandidates = computed<SecurityCandidate[]>(() => {
  const list: SecurityCandidate[] = []
  const seen = new Set<string>()
  for (const item of security.basics.values()) {
    const code = normalizeCode(item.code)
    if (!code || seen.has(code)) continue
    seen.add(code)
    list.push({ code, name: item.name ?? '' })
  }
  for (const ticker of recent.tickers) {
    if (!isTicker(ticker)) continue
    const code = normalizeCode(ticker)
    if (!code || seen.has(code)) continue
    seen.add(code)
    list.push({ code, name: '' })
  }
  return list
})

/** 帮助查询（G2）：面板态以「帮助」开头接管结果池。 */
const helpQuery = computed<string | null>(() =>
  mode.value === 'panel' ? parseHelpQuery(keyword.value) : null,
)

/** 设置查询（§9.3）：面板态以「设置」开头接管结果池，直达 ConfigCenter 指定分组。 */
const settingsQuery = computed<string | null>(() =>
  mode.value === 'panel' && helpQuery.value === null ? parseSettingsQuery(keyword.value) : null,
)

/** 统一命令解析：预填下单 > 彭博前置助记符 > 双向助记符 > 键盘精灵证券直达。 */
const unified = computed<UnifiedCommand | null>(() => {
  if (mode.value !== 'panel' || helpQuery.value !== null || settingsQuery.value !== null) return null
  return resolveCommand(keyword.value, { candidates: securityCandidates.value, limit: 12 })
})

/** 仅允许将纯 6 位代码写入最近历史，绝不泄漏自由文本。 */
function recordRecentTicker(raw: string | null | undefined) {
  if (!raw) return
  const six = raw.trim().replace(/^(SH|SZ|BJ)/i, '').replace(/\.(SH|SZ|BJ)$/i, '')
  if (isTicker(six)) recent.pushTicker(six)
}

/** 模式感知意图派发：优先交给 WorkbenchView 统一路由器；独立挂载时就地安全兜底。 */
function dispatchIntent(intent: WorkspaceIntent) {
  if (instance?.vnode.props?.onIntent) {
    emit('intent', intent)
    return
  }
  if (intent.kind === 'symbol') {
    symbolStore.setSymbol(intent.code, intent.source ?? 'command-palette', intent.name)
    if (props.workspaceMode === 'dock') {
      getWorkbench()?.openPanel('market', { symbol: intent.code })
    }
    return
  }
  if (intent.kind === 'f10') {
    const code = intent.code || symbolStore.code
    if (code) f10.openFor(code, intent.tab)
    else useAlertsStore().pushToast('info', '请先选择标的', '输入 6 位代码或拼音选中标的后再打开 F10')
    return
  }
  if (intent.kind === 'lhb') {
    symbolStore.setSymbol(intent.code, 'command-palette')
    if (props.workspaceMode === 'dock') getWorkbench()?.openPanel('intel', { symbol: intent.code })
    else f10.openFor(intent.code, 'chips')
    return
  }
  if (intent.kind === 'order') {
    if (intent.symbol) symbolStore.setSymbol(intent.symbol, 'command-palette')
    if (props.workspaceMode === 'cockpit') {
      window.dispatchEvent(
        new CustomEvent('nt:cockpit-order', {
          detail: { side: intent.side, symbol: intent.symbol, qty: intent.qty ?? undefined, autoExecute: false },
        }),
      )
      if (intent.symbol) {
        window.dispatchEvent(
          new CustomEvent('nt:prefill-order-trial', {
            detail: { side: intent.side, symbol: intent.symbol, qty: intent.qty ?? undefined, autoExecute: false },
          }),
        )
      }
    } else {
      getWorkbench()?.openPanel('trade', {
        side: intent.side,
        ...(intent.symbol ? { symbol: intent.symbol } : {}),
        ...(intent.qty ? { qty: intent.qty } : {}),
      })
    }
    return
  }
  if (intent.kind === 'config') {
    window.dispatchEvent(new CustomEvent('nt:open-config', { detail: { category: intent.category } }))
    return
  }
  if (intent.kind === 'panel') {
    if (props.workspaceMode === 'dock' || intent.forceDock) {
      getWorkbench()?.openPanel(intent.panelId, intent.params)
    } else if (intent.params?.symbol && typeof intent.params.symbol === 'string') {
      symbolStore.setSymbol(intent.params.symbol, 'command-palette')
    }
  }
}

/* ---------- G5 问 AI ---------- */

interface AskAnswer {
  q: string
  text: string
  model: string
  citations: string[]
  generatedAt: string
  pane: string
}

const askBusy = ref(false)
const askError = ref('')
const answer = ref<AskAnswer | null>(null)
let askSeq = 0

const askItem = computed<Item | null>(() => {
  if (mode.value !== 'panel') return null
  if (helpQuery.value !== null || settingsQuery.value !== null) return null
  if (!offerAskCandidate(keyword.value, unified.value != null)) return null
  return {
    id: 'ask:ai',
    label: `问 AI：${keyword.value}`,
    hint: '带当前面板上下文 · Enter 发送',
    kind: 'ask',
  }
})

async function sendAsk() {
  const question = keyword.value.trim()
  if (!question || askBusy.value) return
  const seq = ++askSeq
  askBusy.value = true
  askError.value = ''
  answer.value = null
  try {
    const panelId = props.workspaceMode === 'dock' ? (getWorkbench()?.activePanelId() ?? '') : ''
    const def = panelId ? getPanel(panelId) : undefined
    const attachment = panelId && def ? buildPaneAttachment(panelId, def.title, peekPanelParams(panelId)) : null
    const reply = await askBrain({ question: composePaneQuestion(attachment, question) })
    if (seq !== askSeq) return
    const pairText = attachment
      ? Object.entries(attachment.params).map(([key, value]) => `${key}=${String(value)}`).join(' ')
      : ''
    answer.value = {
      q: question,
      text: reply.answer || '（模型未返回正文）',
      model: reply.model,
      citations: reply.citations,
      generatedAt: reply.generatedAt,
      pane: attachment ? `${attachment.panelTitle}${pairText ? ` · ${pairText}` : ' · 无参数'}` : '五航道驾驶舱上下文',
    }
  } catch (err) {
    if (seq !== askSeq) return
    askError.value = messageOf(err)
  } finally {
    if (seq === askSeq) askBusy.value = false
  }
}

function onEsc() {
  if (askBusy.value || answer.value || askError.value) {
    askSeq += 1
    askBusy.value = false
    answer.value = null
    askError.value = ''
    return
  }
  close(true)
}

function score(target: string, term: string): number {
  if (!term) return 40
  const t = target.toLowerCase()
  const q = term.toLowerCase()
  if (t === q) return 100
  if (t.startsWith(q)) return 80
  const at = t.indexOf(q)
  if (at >= 0) return 60 - Math.min(at, 20)
  let i = 0
  for (const ch of t) {
    if (ch === q[i]) i += 1
    if (i === q.length) return 20
  }
  return -1
}

const PINNED_PANELS = ['limit-ladder', 'market', 'signals', 'trade', 'risk-chain']

const allItems = computed<Item[]>(() => {
  const lanes: Item[] = COCKPIT_LANE_CARDS.map((lane) => ({
    id: `lane:${lane.id}`,
    label: `驾驶舱 · ${lane.title}`,
    hint: `航道 ${lane.key} · ${lane.en}`,
    keywords: `cockpit lane 航道 ${lane.id} ${lane.en} ${lane.title}`,
    kind: 'lane',
    run: () => dispatchIntent({ kind: 'mission', tab: lane.id }),
  }))

  const wb = getWorkbench()
  const panels: Item[] = (wb?.panels ?? [])
    .slice()
    .sort((a, b) => {
      const ia = PINNED_PANELS.indexOf(a.id)
      const ib = PINNED_PANELS.indexOf(b.id)
      if (ia === -1 && ib === -1) return 0
      if (ia === -1) return 1
      if (ib === -1) return -1
      return ia - ib
    })
    .map((def) => ({
      id: `panel:${def.id}`,
      label: def.title,
      hint: def.shortcut
        ? `${def.shortcut.prefix} · ${props.workspaceMode === 'cockpit' ? '模式感知直达' : '打开面板'}`
        : '打开面板',
      keywords: `${def.id} ${def.group} ${def.shortcut?.prefix ?? ''} ${(def.shortcut?.aliases ?? []).join(' ')}`,
      kind: 'panel',
      panelId: def.id,
      run: () => dispatchIntent({ kind: 'panel', panelId: def.id }),
    }))

  const desks: Item[] =
    props.workspaceMode === 'dock'
      ? (wb?.desks ?? []).map((desk) => ({
          id: `desk:${desk.id}`,
          label: desk.title,
          hint: `桌面包 · Shift+${desk.hotkey}`,
          keywords: `desk 桌面 ${desk.id} ${desk.description}`,
          kind: 'preset',
          run: () => void getWorkbench()?.applyDesk(desk.id),
        }))
      : []

  const presets: Item[] =
    props.workspaceMode === 'dock'
      ? Object.keys(layout.presets).map((name) => ({
          id: `preset:${name}`,
          label: name,
          hint: '套用预设布局',
          kind: 'preset',
          run: () => getWorkbench()?.applyLayout(layout.presets[name]),
        }))
      : []

  const commands: Item[] = [
    {
      id: 'cmd:f10',
      label: '打开当前标的 F10 基本面与公告',
      hint: symbolStore.code ? `${symbolStore.code} · F10` : 'F10',
      keywords: 'f10 基本面 公告 财务 overview',
      kind: 'command',
      run: () => dispatchIntent({ kind: 'f10', code: symbolStore.code || undefined }),
    },
    {
      id: 'cmd:ai',
      label: '打开随行智脑研判抽屉',
      hint: 'NovaBrain SSE 流式研判',
      keywords: 'ai brain copilot 智脑 研判',
      kind: 'command',
      run: () => dispatchIntent({ kind: 'ai', code: symbolStore.code || undefined }),
    },
    {
      id: 'cmd:config',
      label: '打开配置中心',
      hint: '数据源、模型、风控与安全口令',
      keywords: 'settings config 设置 配置',
      kind: 'command',
      run: () => dispatchIntent({ kind: 'config' }),
    },
    {
      id: 'cmd:refresh',
      label: '刷新账户 / 行情 / 风控 / 模型',
      hint: '立即拉取全部域',
      keywords: 'reload refresh 刷新',
      kind: 'command',
      run: () => {
        void refreshAll().then(() => {
          useAlertsStore().pushToast('info', '已发起全域刷新', '账户 / 行情 / 风控 / 模型')
        })
      },
    },
    {
      id: 'cmd:monitor',
      label: '打开监控驾驶舱',
      hint: '全链路实时拓扑',
      keywords: 'monitor 3d 监控 拓扑',
      kind: 'command',
      run: () => void router.push('/monitor'),
    },
    {
      id: 'cmd:reconnect',
      label: '重连行情通道',
      hint: 'WebSocket 实时推送',
      keywords: 'ws reconnect 重连',
      kind: 'command',
      run: () => restartLink(),
    },
    {
      id: 'cmd:hotkeys',
      label: '查看全部热键与功能卡',
      hint: 'F1 功能卡 · 热键速查',
      keywords: 'hotkey shortcut key help 帮助 热键',
      kind: 'command',
      run: () => window.dispatchEvent(new CustomEvent<{ panelId?: string }>('nt:open-help', { detail: {} })),
    },
    {
      id: 'cmd:theme',
      label: settings.theme === 'dark' ? '切换为亮色主题（晨雾）' : '切换为暗色主题（曜石）',
      hint: '外观',
      keywords: 'theme light dark 主题',
      kind: 'command',
      run: () => settings.setTheme(settings.theme === 'dark' ? 'light' : 'dark'),
    },
    {
      id: 'cmd:density',
      label: settings.density === 'compact' ? '切换为标准密度' : '切换为紧凑密度',
      hint: '外观',
      keywords: 'density compact 密度',
      kind: 'command',
      run: () => settings.setDensity(settings.density === 'compact' ? 'normal' : 'compact'),
    },
    ...(props.workspaceMode === 'dock'
      ? [
          {
            id: 'cmd:reset-layout',
            label: '重置布局',
            hint: '回默认预设',
            keywords: 'layout reset 恢复盘中 重置为默认',
            kind: 'command' as const,
            run: () => getWorkbench()?.resetToDefault(),
          },
          {
            id: 'cmd:layout-undo',
            label: '撤销布局切换',
            hint: 'Ctrl+Z',
            keywords: 'undo layout 撤销',
            kind: 'command' as const,
            run: () => void getWorkbench()?.undoLayout(),
          },
          {
            id: 'cmd:layout-redo',
            label: '重做布局切换',
            hint: 'Ctrl+Shift+Z / Ctrl+Y',
            keywords: 'redo layout 重做',
            kind: 'command' as const,
            run: () => void getWorkbench()?.redoLayout(),
          },
        ]
      : []),
    {
      id: 'cmd:logout',
      label: '退出登录',
      hint: auth.operatorName,
      keywords: 'logout signout 退出',
      kind: 'command',
      run: () => {
        void auth.clear()
        void router.push({ name: 'login' })
      },
    },
  ]

  return [...lanes, ...panels, ...desks, ...presets, ...commands]
})

/** 统一命令置顶动作行（order_prefill / bidirectional / mnemonic / symbol_jump）。 */
const commandHeadItems = computed<Item[]>(() => {
  const u = unified.value
  if (!u) return []

  if (u.kind === 'order_prefill') {
    const o = u.order
    const sideCn = o.side === 'buy' ? '买入预填' : '卖出预填'
    const runOrder = (code: string, ticker: string, qty: number | null) => () => {
      recordRecentTicker(ticker)
      symbolStore.setSymbol(code, 'command-palette-order')
      dispatchIntent({ kind: 'order', side: o.side, symbol: code, qty, autoExecute: false })
    }

    if (o.state === 'valid' && o.ticker) {
      const qtyPart = o.qty ? ` · ${o.qty} 股` : ''
      const namePart = o.name ? ` ${o.name}` : ''
      return [
        {
          id: `ord:${o.side}:${o.ticker}:${o.qty ?? 'any'}`,
          label: `${sideCn} · ${o.ticker}${namePart}${qtyPart}`,
          hint: '仅预填并试算（不自动提交）· Enter',
          kind: 'order',
          run: runOrder(o.code, o.ticker, o.qty),
        },
      ]
    }
    if (o.state === 'partial') {
      const candRows: Item[] = o.candidates.slice(0, 6).map((c) => ({
        id: `ord:${o.side}:cand:${c.ticker}`,
        label: `${sideCn} · ${c.ticker}${c.name ? ` ${c.name}` : ''}`,
        hint: '仅预填并试算（不自动提交）',
        kind: 'order',
        run: runOrder(c.code, c.ticker, o.qty),
      }))
      return [
        {
          id: `ord:${o.side}:partial`,
          label: `${sideCn} · ${o.symbolToken}…`,
          hint: o.reason,
          kind: 'order',
        },
        ...candRows,
      ]
    }
    if (o.state === 'empty') {
      const recents: Item[] = recent.tickers.slice(0, 4).map((t) => {
        const resolved = security.resolve(t)
        return {
          id: `ord:${o.side}:recent:${t}`,
          label: `${sideCn} · ${t}${resolved.hasName ? ` ${resolved.name}` : ''}`,
          hint: '最近代码 · 仅预填不自动提交',
          kind: 'recent',
          run: runOrder(normalizeCode(t), t, null),
        }
      })
      return [
        {
          id: `ord:${o.side}:empty`,
          label: `${sideCn} · 请输入代码或拼音`,
          hint: o.reason,
          kind: 'order',
        },
        ...recents,
      ]
    }
    return [
      {
        id: `ord:${o.side}:invalid`,
        label: `${sideCn} · 参数无效`,
        hint: o.reason,
        kind: 'order',
      },
    ]
  }

  if (u.kind === 'bidirectional') {
    const bi = u.bidirectional
    const namePart = bi.name ? ` ${bi.name}` : ''
    const primary: Item = (() => {
      if (bi.action === 'f10') {
        return {
          id: `bi:f10:${bi.ticker}`,
          label: `F10 基本面 · ${bi.ticker}${namePart}`,
          hint: `${bi.ticker} F10 · 打开基本面与公告抽屉`,
          kind: 'mnemonic',
          run: () => {
            recordRecentTicker(bi.ticker)
            symbolStore.setSymbol(bi.code, 'command-palette', bi.name || undefined)
            dispatchIntent({ kind: 'f10', code: bi.code })
          },
        }
      }
      if (bi.action === 'lhb') {
        return {
          id: `bi:lhb:${bi.ticker}`,
          label: `龙虎榜与席位 · ${bi.ticker}${namePart}`,
          hint: `${bi.ticker} LHB · 查看席位与资金`,
          kind: 'mnemonic',
          run: () => {
            recordRecentTicker(bi.ticker)
            symbolStore.setSymbol(bi.code, 'command-palette', bi.name || undefined)
            dispatchIntent({ kind: 'lhb', code: bi.code })
          },
        }
      }
      if (bi.action === 'ai') {
        return {
          id: `bi:ai:${bi.ticker}`,
          label: `随行智脑研判 · ${bi.ticker}${namePart}`,
          hint: `${bi.ticker} AI · 打开智脑抽屉`,
          kind: 'mnemonic',
          run: () => {
            recordRecentTicker(bi.ticker)
            symbolStore.setSymbol(bi.code, 'command-palette', bi.name || undefined)
            dispatchIntent({ kind: 'ai', code: bi.code })
          },
        }
      }
      const def = bi.def!
      return {
        id: `bi:panel:${def.id}:${bi.ticker}`,
        label: `${def.title} · ${bi.ticker}${namePart}`,
        hint: `${bi.mnemonic} ${bi.ticker} · 模式感知直达`,
        kind: 'mnemonic',
        panelId: def.id,
        run: () => {
          recordRecentTicker(bi.ticker)
          symbolStore.setSymbol(bi.code, 'command-palette', bi.name || undefined)
          dispatchIntent({ kind: 'panel', panelId: def.id, params: { symbol: bi.code } })
        },
      }
    })()

    const alts: Item[] = bi.candidates
      .slice(1, 5)
      .map((c) => ({
        id: `bi:alt:${bi.action}:${c.ticker}`,
        label: `${bi.mnemonic} · ${c.ticker}${c.name ? ` ${c.name}` : ''}`,
        hint: '候选标的 · Enter 直达',
        kind: 'symbol' as const,
        panelId: bi.def?.id,
        run: () => {
          recordRecentTicker(c.ticker)
          symbolStore.setSymbol(c.code, 'command-palette', c.name || undefined)
          if (bi.action === 'f10') dispatchIntent({ kind: 'f10', code: c.code })
          else if (bi.action === 'lhb') dispatchIntent({ kind: 'lhb', code: c.code })
          else if (bi.action === 'ai') dispatchIntent({ kind: 'ai', code: c.code })
          else if (bi.def) dispatchIntent({ kind: 'panel', panelId: bi.def.id, params: { symbol: c.code } })
        },
      }))

    return [primary, ...alts]
  }

  if (u.kind === 'symbol_jump') {
    const jump = u.jump
    const kindHint =
      jump.kind === 'exact_code'
        ? '代码直达'
        : jump.kind === 'prefix_code'
          ? '代码前缀联想'
          : '名称 / 拼音直达'

    const rows: Item[] = jump.matches.map((m) => ({
      id: `sym:${m.ticker}`,
      label: `${m.name || '名称未返回'} ${m.ticker}`,
      hint: `${m.code} · ${kindHint} · Enter 切换标的`,
      kind: 'symbol',
      panelId: 'market',
      run: () => {
        recordRecentTicker(m.ticker)
        symbolStore.setSymbol(m.code, 'command-palette', m.name || undefined)
        dispatchIntent({ kind: 'symbol', code: m.code, name: m.name || undefined, source: 'command-palette' })
      },
    }))

    if (!rows.length && jump.kind === 'prefix_code') {
      return [
        {
          id: `sym:prefix:${jump.query}`,
          label: `代码联想 · ${jump.query}…`,
          hint: '继续输入满 6 位代码（当前字典暂无前缀匹配）',
          kind: 'symbol',
          panelId: 'market',
        },
      ]
    }

    const top = jump.matches[0]
    if (top && jump.kind === 'exact_code') {
      rows.push({
        id: `sym:f10:${top.ticker}`,
        label: `F10 基本面 · ${top.name || top.ticker}`,
        hint: `${top.ticker} F10 · 查看公告与财务`,
        kind: 'mnemonic',
        run: () => {
          recordRecentTicker(top.ticker)
          symbolStore.setSymbol(top.code, 'command-palette', top.name || undefined)
          dispatchIntent({ kind: 'f10', code: top.code })
        },
      })
    }

    return rows
  }

  // u.kind === 'mnemonic'
  const m = u.mnemonic
  const { def, shortcut: s, state, ticker, side, arg } = m
  const open = (params?: Record<string, unknown>) => () =>
    dispatchIntent({ kind: 'panel', panelId: def.id, params })
  const openTicker = (code6: string) => () => {
    recordRecentTicker(code6)
    const full = normalizeCode(code6)
    symbolStore.setSymbol(full, 'command-palette')
    dispatchIntent({ kind: 'panel', panelId: def.id, params: { symbol: full } })
  }
  const recentRows = (codes: string[]): Item[] =>
    codes.filter(isTicker).map((code6) => {
      const resolved = security.resolve(code6)
      return {
        id: `mn:${def.id}:recent:${code6}`,
        label: `${s.prefix} ${code6}${resolved.hasName ? ` ${resolved.name}` : ''}`,
        hint: '最近使用',
        kind: 'recent',
        panelId: def.id,
        run: openTicker(code6),
      }
    })

  if (s.argKind === 'ticker') {
    if (state === 'valid' && ticker) {
      const resolved = security.resolve(ticker)
      return [
        {
          id: `mn:${def.id}:${ticker}`,
          label: `${def.title} · ${ticker}${resolved.hasName ? ` ${resolved.name}` : ''}`,
          hint: `${s.prefix} ${ticker}`,
          kind: 'mnemonic',
          panelId: def.id,
          run: openTicker(ticker),
        },
      ]
    }
    if (state === 'partial') {
      return [
        {
          id: `mn:${def.id}:partial`,
          label: `${def.title} · ${arg}…`,
          hint: '继续输满 6 位代码',
          kind: 'mnemonic',
          panelId: def.id,
        },
        ...recentRows(recent.tickers.filter((t) => t.startsWith(arg)).slice(0, 5)),
      ]
    }
    if (state === 'invalid') {
      return [
        {
          id: `mn:${def.id}:bad`,
          label: def.title,
          hint: `参数无效：代码需为 6 位数字或已缓存拼音（如 ${s.prefix} ${s.argHint ?? '600519'}）`,
          kind: 'mnemonic',
          panelId: def.id,
        },
      ]
    }
    return [
      {
        id: `mn:${def.id}`,
        label: def.title,
        hint: `${s.description} · 可带代码，如 ${s.prefix} ${s.argHint ?? '600519'}`,
        kind: 'mnemonic',
        panelId: def.id,
        run: open(),
      },
      ...recentRows(recent.tickers.slice(0, 3)),
    ]
  }

  if (s.argKind === 'side') {
    if (state === 'valid' && side) {
      return [
        {
          id: `mn:${def.id}:${side}`,
          label: `${def.title} · ${side === 'buy' ? '买入预填' : '卖出预填'}`,
          hint: `${s.prefix} ${side} · 仅预填不自动提交`,
          kind: 'mnemonic',
          panelId: def.id,
          run: () => dispatchIntent({ kind: 'order', side, autoExecute: false }),
        },
      ]
    }
    if (state === 'invalid') {
      return [
        {
          id: `mn:${def.id}:bad`,
          label: def.title,
          hint: `参数无效：${s.prefix} buy 或 ${s.prefix} sell`,
          kind: 'mnemonic',
          panelId: def.id,
        },
      ]
    }
    return [
      {
        id: `mn:${def.id}`,
        label: def.title,
        hint: `${s.description} · ${s.prefix} buy 预填买入 / ${s.prefix} sell 预填卖出`,
        kind: 'mnemonic',
        panelId: def.id,
        run: open(),
      },
    ]
  }

  return [
    {
      id: `mn:${def.id}`,
      label: def.title,
      hint: s.description,
      kind: 'mnemonic',
      panelId: def.id,
      run: open(),
    },
  ]
})

const helpItems = computed<Item[]>(() => {
  const term = helpQuery.value
  if (term === null) return []
  const openHelp = (panelId?: string) => () =>
    window.dispatchEvent(new CustomEvent<{ panelId?: string }>('nt:open-help', { detail: { panelId } }))
  return buildHelpSpecs(term).map((spec) => ({
    id: spec.id,
    label: spec.label,
    hint: spec.hint,
    kind: 'command' as const,
    panelId: spec.panelId,
    run: spec.action === 'open' ? openHelp(spec.panelId) : undefined,
  }))
})

const settingsItems = computed<Item[]>(() => {
  const term = settingsQuery.value
  if (term === null) return []
  return buildSettingsSpecs(term).map((spec) => ({
    id: spec.id,
    label: spec.label,
    hint: spec.hint,
    kind: 'setting' as const,
    run:
      spec.action === 'open'
        ? () => dispatchIntent({ kind: 'config', category: spec.categoryId })
        : undefined,
  }))
})

const results = computed<Item[]>(() => {
  if (helpQuery.value !== null) return helpItems.value
  if (settingsQuery.value !== null) return settingsItems.value

  const mnemonicPanelId = unified.value?.kind === 'mnemonic' ? unified.value.mnemonic.def.id : null
  let pool =
    mode.value === 'command'
      ? allItems.value.filter((i) => i.kind !== 'panel')
      : allItems.value
  if (mnemonicPanelId) pool = pool.filter((i) => i.id !== `panel:${mnemonicPanelId}`)
  const term = keyword.value
  const scored = pool
    .map((item) => ({ item, s: score(`${item.label} ${item.keywords ?? ''}`, term) }))
    .filter((row) => row.s >= 0)
    .sort((a, b) => b.s - a.s)
    .map((row) => row.item)
  const head = [...(askItem.value ? [askItem.value] : []), ...commandHeadItems.value]
  return [...head, ...scored].slice(0, 40)
})

const footCard = computed(() => {
  const item = results.value[active.value]
  if (item?.kind === 'order') {
    return '安全规则：BUY/SELL 命令仅预填执行舱并触发 M08 风控试算，绝不自动提交报单'
  }
  const def = item?.panelId ? getPanel(item.panelId) : undefined
  if (def?.shortcut) {
    const s = def.shortcut
    const argDoc = s.argKind === 'ticker'
      ? `用法：${s.prefix} ${s.argHint ?? '600519'} 或 ${s.argHint ?? '600519'} ${s.prefix}`
      : s.argKind === 'side'
        ? `用法：${s.prefix} buy ／ ${s.prefix} sell`
        : `用法：${s.prefix}`
    return `${s.prefix} ${def.title} — ${s.description} ${argDoc}`
  }
  return 'gzmt · 600519 F10 · BUY 600519 100 仅预填 · 帮助 GP · 设置 风控 · > 命令'
})

watch(results, () => {
  active.value = 0
})

watch(active, (idx) => {
  void nextTick(() => {
    const el = document.getElementById(`nt-cmd-${idx}`)
    if (el && typeof el.scrollIntoView === 'function') {
      el.scrollIntoView({ block: 'nearest' })
    }
  })
})

function run(item: Item | undefined) {
  if (!item) return
  if (item.kind === 'ask') {
    void sendAsk()
    return
  }
  if (!item.run) return
  // 帮助和配置等后续弹层应从原始入口接管焦点。
  close(true)
  item.run()
}

function onKey(event: KeyboardEvent) {
  if (isComposingEvent(event)) return
  if (event.key === 'ArrowDown') {
    event.preventDefault()
    active.value = results.value.length ? (active.value + 1) % results.value.length : 0
  } else if (event.key === 'ArrowUp') {
    event.preventDefault()
    active.value = results.value.length ? (active.value - 1 + results.value.length) % results.value.length : 0
  } else if (event.key === 'Enter') {
    event.preventDefault()
    run(results.value[active.value])
  }
}

function open(source: PaletteMode = 'panel') {
  previousFocus = document.activeElement instanceof HTMLElement ? document.activeElement : null
  query.value = source === 'command' ? '>' : ''
  active.value = 0
  askSeq += 1
  askBusy.value = false
  answer.value = null
  askError.value = ''
  overlay.open()
  void nextTick(() => {
    if (!overlay.visible.value) return
    focus.activate(dialog.value, onEsc, { initial: inputEl.value, esc: false, isTop: overlay.isTopModal })
  })
}

function close(restoreFocus = true) {
  focus.deactivate(false)
  overlay.close()
  query.value = ''
  if (restoreFocus && previousFocus && typeof previousFocus.focus === 'function') {
    previousFocus.focus()
  }
  previousFocus = null
}

defineExpose({ open, close })
</script>

<template>
  <Teleport to="body">
    <div v-if="overlay.visible.value" class="mask" :style="{ zIndex: overlay.zIndex.value }" @click.self="close(true)">
      <div ref="dialog" class="sheet" role="dialog" tabindex="-1" aria-modal="true" aria-label="命令面板">
        <div class="bar">
          <span class="badge">{{ mode === 'command' ? '命令' : '直达' }}</span>
          <input
            ref="inputEl"
            v-model="query"
            class="input"
            role="combobox"
            aria-expanded="true"
            aria-controls="nt-palette-list"
            :aria-activedescendant="results.length ? `nt-cmd-${active}` : undefined"
            placeholder="代码 / 拼音（gzmt）/ 600519 F10 / BUY 600519 100 / 设置 风控 / `>` 命令"
            @keydown="onKey"
          />
        </div>
        <ul v-if="results.length" id="nt-palette-list" class="list" role="listbox">
          <li
            v-for="(item, index) in results"
            :id="`nt-cmd-${index}`"
            :key="item.id"
            class="row"
            role="option"
            :aria-selected="index === active"
            :aria-disabled="item.kind !== 'ask' && !item.run"
            :class="{
              on: index === active,
              dis: item.kind !== 'ask' && !item.run,
              ask: item.kind === 'ask',
              order: item.kind === 'order',
            }"
            @mousemove="active = index"
            @click="run(item)"
          >
            <span class="label">{{ item.label }}</span>
            <span class="hint">{{ item.hint }}</span>
          </li>
        </ul>
        <p v-else class="none">没有匹配项</p>
        <div v-if="askBusy || answer || askError" class="askbox">
          <p v-if="askError" class="askbox__err">问 AI 失败：{{ askError }}</p>
          <template v-else>
            <p class="askbox__q">
              {{ answer?.q ?? keyword }}
              <span v-if="answer?.pane" class="askbox__pane">{{ answer.pane }}</span>
            </p>
            <p class="askbox__body">{{ askBusy ? '本地模型思考中…' : answer?.text }}</p>
            <p v-if="answer && answer.citations.length" class="askbox__cite">证据：{{ answer.citations.join(' · ') }}</p>
            <p class="askbox__meta">
              {{ askBusy ? 'Esc 取消等待' : `${answer?.model || '模型'}${answer?.generatedAt ? ` · ${answer.generatedAt}` : ''} · Esc 先清答案` }}
            </p>
          </template>
        </div>
        <div class="foot">{{ footCard }}</div>
      </div>
    </div>
  </Teleport>
</template>

<style scoped>
.mask {
  position: fixed;
  inset: 0;
  display: flex;
  justify-content: center;
  align-items: flex-start;
  padding: 12vh 16px 16px;
  background: var(--nt-scrim-light);
}

.sheet {
  width: min(620px, 100%);
  max-height: 64vh;
  display: flex;
  flex-direction: column;
  overflow: hidden;
  background: var(--nt-overlay-bg);
  border: 1px solid var(--nt-overlay-border);
  border-radius: var(--nt-radius-l);
  box-shadow: var(--nt-edge-light), var(--nt-shadow-depth);
  -webkit-backdrop-filter: var(--nt-overlay-filter);
  backdrop-filter: var(--nt-overlay-filter);
}

.bar {
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 12px 16px;
  border-bottom: 1px solid var(--nt-border-1);
}

.badge {
  flex: none;
  padding: 2px 8px;
  border: 1px solid var(--nt-border-2);
  border-radius: var(--nt-radius-s);
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
}

.input {
  flex: 1;
  min-width: 0;
  border: none;
  outline: none;
  background: transparent;
  color: var(--nt-text-1);
  font-size: var(--nt-fs-title);
  font-family: var(--nt-font-sans);
}

.input::placeholder {
  color: var(--nt-text-3);
}

.list {
  margin: 0;
  padding: 4px 8px;
  list-style: none;
  overflow: auto;
}

.row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 8px 12px;
  border-radius: var(--nt-radius-s);
  border-bottom: 1px solid var(--nt-border-0);
  cursor: pointer;
}

.row:last-child {
  border-bottom: none;
}

.row.on {
  background: var(--nt-accent-soft);
}

.row.dis {
  cursor: default;
}

.row.dis .label {
  color: var(--nt-text-2);
}

.row.ask .label {
  color: var(--nt-accent);
}

.row.order .label {
  color: var(--nt-warn);
  font-weight: 600;
}

.askbox {
  max-height: 30vh;
  overflow: auto;
  padding: 12px 16px;
  border-top: 1px solid var(--nt-border-1);
  background: var(--nt-data-raised);
}

.askbox__q {
  display: flex;
  flex-wrap: wrap;
  gap: 4px 12px;
  align-items: baseline;
  margin: 0;
  font-size: var(--nt-fs-body);
  font-weight: 600;
  color: var(--nt-text-1);
}

.askbox__pane {
  font-size: var(--nt-fs-micro);
  font-weight: 400;
  color: var(--nt-text-3);
}

.askbox__body {
  margin: 8px 0 0;
  max-width: 72ch;
  font-size: var(--nt-fs-body);
  line-height: 1.6;
  color: var(--nt-text-1);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  text-wrap: pretty;
}

.askbox__cite {
  margin: 8px 0 0;
  font-size: var(--nt-fs-caption);
  line-height: 1.5;
  color: var(--nt-text-2);
  overflow-wrap: anywhere;
}

.askbox__meta,
.askbox__err {
  margin: 8px 0 0;
  font-size: var(--nt-fs-caption);
}

.askbox__meta {
  color: var(--nt-text-3);
}

.askbox__err {
  color: var(--nt-danger);
}

.label {
  font-size: var(--nt-fs-panel);
  color: var(--nt-text-1);
}

.hint {
  flex: 0 1 auto;
  min-width: 0;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.none {
  margin: 0;
  padding: 16px;
  font-size: var(--nt-fs-body);
  color: var(--nt-text-3);
}

.foot {
  padding: 8px 16px;
  border-top: 1px solid var(--nt-border-1);
  font-size: var(--nt-fs-caption);
  line-height: 1.5;
  color: var(--nt-text-3);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}
</style>
