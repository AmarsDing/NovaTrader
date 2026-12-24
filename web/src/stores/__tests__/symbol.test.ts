/**
 * 全局当前证券 store（§8 恒随）：
 * - A 股归一与 backend/pkg/symbol.go FromAShareCode 同一代码段规则；
 * - setSymbol 空/同值短路，source 记录发起方；
 * - 名称走 §6.2 security 名称字典：fillName 落字典到自己代码那一格，慢响应盖不到当前票，
 *   切到已养过名的票立即回显。 */
import { beforeEach, describe, expect, it } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import {
  broadcastPanelSymbol,
  FDC3_CHANNELS,
  getFdc3Channel,
  usePanelLinkGroup,
  useSymbolStore,
} from '../symbol'

describe('symbol store', () => {
  beforeEach(() => setActivePinia(createPinia()))

  it('A 股裸码归一为通达信形态，带后缀/前缀原样规整，认不出的透传', () => {
    const store = useSymbolStore()
    expect(store.setSymbol('600519', 'test')).toBe(true)
    expect(store.code).toBe('600519.SH')
    store.setSymbol('300750', 'test')
    expect(store.code).toBe('300750.SZ')
    store.setSymbol('920001', 'test')
    expect(store.code).toBe('920001.BJ')
    store.setSymbol('sh600519', 'test')
    expect(store.code).toBe('600519.SH')
    store.setSymbol('600519.sz', 'test')
    expect(store.code).toBe('600519.SZ')
    store.setSymbol('HSI', 'test')
    expect(store.code).toBe('HSI')
  })

  it('setSymbol 空值不写、同值短路只回填名称，切换记录发起方', () => {
    const store = useSymbolStore()
    expect(store.setSymbol('', 'test')).toBe(false)
    expect(store.code).toBe('')
    expect(store.setSymbol('600519', 'GP')).toBe(true)
    expect(store.source).toBe('GP')
    const at = store.switchedAt
    expect(store.setSymbol('600519.SH', 'other')).toBe(false)
    expect(store.switchedAt).toBe(at)
    expect(store.source).toBe('GP')
    // 同值时带名只更新显示名，不算一次切换。
    expect(store.setSymbol('600519.SH', 'other', '贵州茅台')).toBe(false)
    expect(store.name).toBe('贵州茅台')
    expect(store.setSymbol('000001', 'QB')).toBe(true)
    expect(store.code).toBe('000001.SZ')
    expect(store.source).toBe('QB')
    expect(store.name).toBe('')
  })

  it('fillName 落名称字典：只归自己代码那格，慢响应盖不到当前票；切到养过名的票直接回显', () => {
    const store = useSymbolStore()
    store.setSymbol('600519', 'GP')
    // 别的票的名称回填进字典但不显在当前票上（当前票字典缺名 → 空串）。
    store.fillName('000001.SZ', '平安银行')
    expect(store.name).toBe('')
    store.fillName('600519.SH', '贵州茅台')
    expect(store.name).toBe('贵州茅台')
    // §6.2 字典语义：走过一次的票已养名，切过去立即回显，不再发空窗。
    store.setSymbol('000001', 'QB')
    expect(store.name).toBe('平安银行')
    store.fillName('600519.SH', '贵州茅台')
    expect(store.name).toBe('平安银行')
  })

  it('支持 4 色联动组（red/blue/green/purple）、global 与 unlinked 隔离', () => {
    const store = useSymbolStore()
    store.setSymbol('600519', 'top', '贵州茅台')

    expect(store.setGroupSymbol('red', '300750', 'kline-1', '宁德时代')).toBe(true)
    expect(store.setGroupSymbol('blue', '000001', 'kline-2', '平安银行')).toBe(true)
    expect(store.getGroupSymbol('red')).toBe('300750.SZ')
    expect(store.getGroupName('red')).toBe('宁德时代')
    expect(store.getGroupSymbol('blue')).toBe('000001.SZ')
    expect(store.getGroupSymbol('green')).toBe('')
    expect(store.getGroupSymbol('purple')).toBe('')
    // 色组切换不污染 global
    expect(store.code).toBe('600519.SH')
    expect(store.getGroupSymbol('global')).toBe('600519.SH')

    // 同组同值短路
    expect(store.setGroupSymbol('red', 'sz300750', 'kline-1')).toBe(false)

    // unlinked 组不污染 global 也不落任何色组，但仍顺手养名称字典
    expect(store.setGroupSymbol('unlinked', '688981', 'free-pane', '中芯国际')).toBe(false)
    expect(store.getGroupSymbol('unlinked')).toBe('')
    expect(store.code).toBe('600519.SH')

    // clearGroupSymbol 清空指定色组
    store.clearGroupSymbol('blue')
    expect(store.getGroupSymbol('blue')).toBe('')
  })

  it('同组十字线时间戳同步（groupCrosshairTs），unlinked 隔离且切票清旧十字线', () => {
    const store = useSymbolStore()
    store.setGroupSymbol('red', '300750', 'kline-1')
    store.setGroupCrosshair('red', 1735000200, 'kline-1')
    store.setGroupCrosshair('global', 1735000260, 'main-kline')
    store.setGroupCrosshair('unlinked', 1735000300, 'free-kline')

    expect(store.groupCrosshairTs.red).toBe(1735000200)
    expect(store.groupCrosshairSource.red).toBe('kline-1')
    expect(store.groupCrosshairTs.global).toBe(1735000260)
    expect(store.groupCrosshairTs.blue).toBeNull()
    expect(store.getGroupCrosshair('unlinked')).toBeNull()

    // 同组切票自动清空旧标的十字线时间戳
    store.setGroupSymbol('red', '002594', 'kline-1')
    expect(store.groupCrosshairTs.red).toBeNull()
    expect(store.groupCrosshairSource.red).toBe('')

    // global 组切票同样对称清空旧标的十字线时间戳（setSymbol 与 setGroupSymbol('global') 均一致）
    store.setSymbol('600519', 'top')
    store.setGroupCrosshair('global', 1735000400, 'main-kline')
    expect(store.groupCrosshairTs.global).toBe(1735000400)
    store.setSymbol('000001', 'top')
    expect(store.groupCrosshairTs.global).toBeNull()
    expect(store.groupCrosshairSource.global).toBe('')

    store.setGroupCrosshair('global', 1735000500, 'main-kline')
    store.setGroupSymbol('global', '600036', 'top')
    expect(store.groupCrosshairTs.global).toBeNull()
    expect(store.groupCrosshairSource.global).toBe('')
  })

  it('W1-T2：FDC3 通道元数据（G/1/2/3/4/∅）、broadcastPanelSymbol 与 usePanelLinkGroup 回声抑制', () => {
    expect(FDC3_CHANNELS.map((c) => `${c.id}:${c.glyph}`)).toEqual([
      'global:G',
      'red:1',
      'blue:2',
      'green:3',
      'purple:4',
      'unlinked:∅',
    ])
    for (const ch of FDC3_CHANNELS) {
      expect(ch.colorVar).toMatch(/^var\(--nt-/)
    }
    expect(getFdc3Channel('red').glyph).toBe('1')

    const store = useSymbolStore()
    const scanner = usePanelLinkGroup('scanner#1')
    const chart = usePanelLinkGroup('market#1')

    scanner.setGroup('red')
    chart.setGroup('red')
    expect(scanner.channel.value.glyph).toBe('1')

    // scanner 广播标的：同组 chart 收到更新且非自回声，scanner 自身 isSelfEcho === true（forceSelfRefetch: false）
    expect(broadcastPanelSymbol('scanner#1', '300750', 'scanner#1')).toBe(true)
    expect(chart.symbol.value).toBe('300750.SZ')
    expect(store.lastSource.red).toMatchObject({ sourcePanelId: 'scanner#1', forceSelfRefetch: false })
    expect(scanner.isSelfEcho.value).toBe(true)
    expect(chart.isSelfEcho.value).toBe(false)

    // 当 forceSelfRefetch: true 时不抑制自刷
    expect(scanner.broadcast('688981', '中芯国际', { forceSelfRefetch: true })).toBe(true)
    expect(store.lastSource.red.forceSelfRefetch).toBe(true)
    expect(scanner.isSelfEcho.value).toBe(false)
    expect(chart.name.value).toBe('中芯国际')
  })
})
