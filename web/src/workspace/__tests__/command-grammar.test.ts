/**
 * G2 助记符语法单测：解析、归一、参数状态机。
 * 用真实注册表（22 面板）驱动，助记符表变更时此套件同步锁定行为。
 */
import { describe, expect, it } from 'vitest'
import {
  functionIndex,
  isTicker,
  normalizeSide,
  normalizeTicker,
  parseMnemonic,
  resolveCommand,
  resolveMnemonic,
  resolveSymbolJump,
  toPinyinInitials,
  type SecurityCandidate,
} from '../command-grammar'

describe('parseMnemonic 分段', () => {
  it('无前缀参数 → null', () => {
    expect(parseMnemonic('')).toBeNull()
    expect(parseMnemonic('   ')).toBeNull()
  })

  it('首段大写化，余段为参数', () => {
    expect(parseMnemonic('gp 600519')).toEqual({ prefix: 'GP', arg: '600519' })
    expect(parseMnemonic('DB')).toEqual({ prefix: 'DB', arg: '' })
    expect(parseMnemonic('  hq   600519.SH ')).toEqual({ prefix: 'HQ', arg: '600519.SH' })
  })

  it('首段非字母数字或超 4 位 → null（交给模糊搜索）', () => {
    expect(parseMnemonic('涨停')).toBeNull()
    expect(parseMnemonic('ABCDE')).toBeNull()
  })

  it('连写不分段 → null（无空格即非助记符，交给模糊搜索）', () => {
    // 前缀最长 4 位且必须整词匹配，GP600519 整体 8 位无法入语法。
    expect(parseMnemonic('GP600519')).toBeNull()
    expect(resolveMnemonic('GP600519')).toBeNull()
  })
})

describe('normalizeTicker 代码归一', () => {
  it('6 位数字原样通过', () => {
    expect(normalizeTicker('600519')).toBe('600519')
    expect(normalizeTicker('000001')).toBe('000001')
  })

  it('交易所前后缀兼容', () => {
    expect(normalizeTicker('600519.SH')).toBe('600519')
    expect(normalizeTicker('SH600519')).toBe('600519')
    expect(normalizeTicker('sz000001')).toBe('000001')
    expect(normalizeTicker('430047.bj')).toBe('430047')
  })

  it('非法形态 → null', () => {
    expect(normalizeTicker('60051')).toBeNull()
    expect(normalizeTicker('6005199')).toBeNull()
    expect(normalizeTicker('贵州茅台')).toBeNull()
    expect(normalizeTicker('')).toBeNull()
  })

  it('isTicker 只认归一形态', () => {
    expect(isTicker('600519')).toBe(true)
    expect(isTicker('600519.SH')).toBe(false)
    expect(isTicker('hello')).toBe(false)
  })
})

describe('normalizeSide 买卖归一', () => {
  it('buy 家族', () => {
    expect(normalizeSide('buy')).toBe('buy')
    expect(normalizeSide('B')).toBe('buy')
    expect(normalizeSide('买')).toBe('buy')
  })

  it('sell 家族', () => {
    expect(normalizeSide('sell')).toBe('sell')
    expect(normalizeSide('S')).toBe('sell')
    expect(normalizeSide('卖')).toBe('sell')
  })

  it('其他 → null', () => {
    expect(normalizeSide('hold')).toBeNull()
    expect(normalizeSide('')).toBeNull()
  })
})

describe('resolveMnemonic 状态机', () => {
  it('未知前缀 → null', () => {
    expect(resolveMnemonic('ZZ')).toBeNull()
    expect(resolveMnemonic('GP60')).toBeNull()
  })

  it('无参数面板：前缀即开，多余参数宽松忽略', () => {
    const r = resolveMnemonic('DB')
    expect(r?.def.id).toBe('limit-ladder')
    expect(r?.state).toBe('valid')
    expect(resolveMnemonic('DB anything')?.state).toBe('valid')
  })

  it('ticker 面板：空参 / 输入中 / 有效 / 非法 四态', () => {
    expect(resolveMnemonic('GP')?.state).toBe('empty')
    expect(resolveMnemonic('GP 600')?.state).toBe('partial')
    const ok = resolveMnemonic('GP 600519')
    expect(ok?.state).toBe('valid')
    expect(ok?.ticker).toBe('600519')
    expect(resolveMnemonic('GP 贵州')?.state).toBe('invalid')
  })

  it('ticker 归一从前缀命令直达', () => {
    expect(resolveMnemonic('HQ sz000001')?.ticker).toBe('000001')
  })

  it('side 面板：买/卖/非法', () => {
    const buy = resolveMnemonic('JY buy')
    expect(buy?.def.id).toBe('trade')
    expect(buy?.side).toBe('buy')
    expect(resolveMnemonic('JY 卖')?.side).toBe('sell')
    expect(resolveMnemonic('JY')?.state).toBe('empty')
    expect(resolveMnemonic('JY hold')?.state).toBe('invalid')
  })

  it('别名命中同一面板', () => {
    expect(resolveMnemonic('HQ')?.def.id).toBe('market')
    expect(resolveMnemonic('HQ 600519')?.ticker).toBe('600519')
  })
})

describe('functionIndex 功能卡', () => {
  it('覆盖全部面板且字段齐备（数量与 registry 同步演进）', () => {
    const cards = functionIndex()
    // 26 = 23 + 3 - 1 + 1：FE-B1/W0-3 模型统计并入模型链路（model-stats 面板移除）。
    // +1 market-board（TSP 看板信息架构移植，2026-11-08 市场看板实施批）。
    // +1 screener（实时多列量化选股扫描器，V2-3F）。
    expect(cards).toHaveLength(23 + 3 - 1 + 1 + 1 + 1)
    for (const c of cards) {
      expect(c.prefix).toMatch(/^[A-Z0-9]{2,4}$/)
      expect(c.title).toBeTruthy()
      expect(c.description).toBeTruthy()
      if (c.argKind !== 'none') expect(c.argHint).toBeTruthy()
    }
  })
})

const SAMPLE_SECURITIES: SecurityCandidate[] = [
  { code: '600519.SH', name: '贵州茅台' },
  { code: '600036.SH', name: '招商银行' },
  { code: '000001.SZ', name: '平安银行' },
  { code: '300750.SZ', name: '宁德时代' },
  { code: '600900.SH', name: '长江电力' },
  { code: '600132.SH', name: '重庆啤酒' },
  { code: '510300.SH', name: '沪深300ETF' },
]

describe('键盘精灵直达：裸 6 位码、3-5 位前缀、中文与拼音首字母', () => {
  it('toPinyinInitials 准确处理常见 A 股简称与多音字（银行/长江/重庆/数字）', () => {
    expect(toPinyinInitials('贵州茅台')).toBe('gzmt')
    expect(toPinyinInitials('平安银行')).toBe('payh')
    expect(toPinyinInitials('宁德时代')).toBe('ndsd')
    expect(toPinyinInitials('长江电力')).toBe('cjdl')
    expect(toPinyinInitials('重庆啤酒')).toBe('cqpj')
    expect(toPinyinInitials('沪深300ETF')).toBe('hs300etf')
  })

  it('resolveMnemonic 兼容裸 6 位代码与 3-5 位数字前缀直达行情面板', () => {
    const exact = resolveMnemonic('600519')
    expect(exact?.def.id).toBe('market')
    expect(exact?.state).toBe('valid')
    expect(exact?.ticker).toBe('600519')

    const withSuffix = resolveMnemonic('sz000001')
    expect(withSuffix?.def.id).toBe('market')
    expect(withSuffix?.state).toBe('valid')
    expect(withSuffix?.ticker).toBe('000001')

    const prefix = resolveMnemonic('6005')
    expect(prefix?.def.id).toBe('market')
    expect(prefix?.state).toBe('partial')
    expect(prefix?.ticker).toBeNull()
  })

  it('resolveSymbolJump 支持裸码、3-5 位前缀、中文简称与拼音首字母瞬时跳转', () => {
    const exact = resolveSymbolJump('600519', SAMPLE_SECURITIES)
    expect(exact?.kind).toBe('exact_code')
    expect(exact?.ticker).toBe('600519')
    expect(exact?.matches[0]?.name).toBe('贵州茅台')

    const prefix = resolveSymbolJump('600', SAMPLE_SECURITIES)
    expect(prefix?.kind).toBe('prefix_code')
    expect(prefix?.matches.map((m) => m.ticker)).toEqual(['600036', '600132', '600519', '600900'])

    const cn = resolveSymbolJump('茅台', SAMPLE_SECURITIES)
    expect(cn?.kind).toBe('name_or_pinyin')
    expect(cn?.matches[0]?.ticker).toBe('600519')

    const py = resolveSymbolJump('GZMT', SAMPLE_SECURITIES)
    expect(py?.kind).toBe('name_or_pinyin')
    expect(py?.matches[0]?.ticker).toBe('600519')

    const pyBank = resolveSymbolJump('payh', SAMPLE_SECURITIES)
    expect(pyBank?.matches[0]?.ticker).toBe('000001')

    const pyEtf = resolveSymbolJump('hs300', SAMPLE_SECURITIES)
    expect(pyEtf?.matches[0]?.ticker).toBe('510300')
  })

  it('resolveCommand 保留彭博助记符优先级，同时支持拼音/中文/裸码瞬时跳转', () => {
    const mn = resolveCommand('GP 600519', { candidates: SAMPLE_SECURITIES })
    expect(mn?.kind).toBe('mnemonic')
    if (mn?.kind === 'mnemonic') {
      expect(mn.mnemonic.def.id).toBe('market')
      expect(mn.mnemonic.ticker).toBe('600519')
    }

    const db = resolveCommand('DB', { candidates: SAMPLE_SECURITIES })
    expect(db?.kind).toBe('mnemonic')

    const jump = resolveCommand('gzmt', { candidates: SAMPLE_SECURITIES })
    expect(jump?.kind).toBe('symbol_jump')
    if (jump?.kind === 'symbol_jump') {
      expect(jump.jump.matches[0]?.ticker).toBe('600519')
    }

    const bare = resolveCommand('300750', { candidates: SAMPLE_SECURITIES })
    expect(bare?.kind).toBe('symbol_jump')
    if (bare?.kind === 'symbol_jump') {
      expect(bare.jump.ticker).toBe('300750')
    }
  })
})
