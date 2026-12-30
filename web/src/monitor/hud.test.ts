import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, describe, expect, it } from 'vitest'
import { useSecurityStore } from '@/stores/security'
import { resolveHud } from './hud'
import { hudCells } from './timeband'
import { emptyMonitorInput } from './load-input'
import type { MonitorInput } from './types'

/* §10-27 起 HUD 裸码格改读名称字典（stores/security）：describe 级解析在收集期就执行，
 * 模块顶层先装 pinia；用例级再逐个换新实例隔离字典。fetcher 未注册时 ensure 静默 noop。 */
setActivePinia(createPinia())
beforeEach(() => setActivePinia(createPinia()))

/**
 * HUD 十格解析的测试。fixture 从 emptyMonitorInput 起步逐片覆盖，
 * 断言主词/副行/涨跌色，缺口格必须点名缺的接口（不写 0 不画横线）。
 */
function fixture(): MonitorInput {
  const input = emptyMonitorInput()
  input.sentiment = {
    ok: true,
    phase: 'FADE',
    up: 812,
    down: 4330,
    asOf: new Date('2026-10-12T14:47:00+08:00').toISOString(),
    stale: false,
    brokenRate: 0.412,
    maxHeight: 7,
  }
  input.limits = {
    ok: true,
    rows: [
      { symbol: 'SZ000001', consecutive: 2, status: 'sealed' },
      { symbol: 'SH600000', consecutive: 7, status: 'sealed' },
    ],
  }
  input.sectors = {
    ok: true,
    rows: [
      { name: '固态电池', avgPct: 3.42, overseas: 1.2, leader: 'SZ000001' },
      { name: '算力', avgPct: 1.1, overseas: null, leader: '' },
    ],
  }
  input.signals = {
    ok: true,
    items: [
      {
        id: 's1',
        symbol: 'SZ000001',
        name: '固态电池龙头',
        score: 91,
        highValue: true,
        degraded: false,
        status: 'risk_checking',
        evidence: [],
        dims: {},
        entry: 12.3,
        stop: 11.8,
        take: 13.9,
        time: '14:40',
      },
      {
        id: 's2',
        symbol: 'SH600000',
        name: '旧信号',
        score: 62,
        highValue: false,
        degraded: false,
        status: 'filled',
        evidence: [],
        dims: {},
        entry: null,
        stop: null,
        take: null,
        time: '10:12',
      },
    ],
  }
  input.candidates = {
    ok: true,
    items: [
      { symbol: 'SZ300001', name: '漏选甲', strategy: 's', stage: 'ai_scored', missReason: '评分 84 未过线', ruleScore: null, aiScore: null, finalScore: 84 },
      { symbol: 'SZ300002', name: '漏选乙', strategy: 's', stage: 'ai_scored', missReason: '评分 84 未过线', ruleScore: null, aiScore: null, finalScore: 84 },
      { symbol: 'SZ300003', name: '漏选丙', strategy: 's', stage: 'ai_scored', missReason: '涨停后才入选', ruleScore: null, aiScore: null, finalScore: 88 },
      { symbol: 'SZ300004', name: '入选丁', strategy: 's', stage: 'selected', missReason: '', ruleScore: 99, aiScore: 95, finalScore: 96 },
    ],
  }
  input.risk = { ok: true, mode: 'SIM', killActive: false, killReason: '', buysToday: 2, marketBreaker: '' }
  input.brainStats = {
    ok: true,
    tiers: [
      { tier: 'large', model: '本地 32B', configured: true, circuitOpen: false, calls: 41, failures: 0, p95Ms: 1840 },
    ],
  }
  input.ops = {
    ok: true,
    services: [{ name: 'brain', status: 'ok', detail: '' }],
    sources: [],
    resources: [
      { name: '磁盘 F', status: 'ok', detail: '' },
      { name: '显存 GPU0', status: 'ok', detail: '显存 GPU0 已用 6104 MiB / 共 8188 MiB' },
    ],
  }
  input.account = {
    ok: true,
    book: 'SIM',
    equity: 512340.5,
    cash: 100000,
    dayPnl: -1234.5,
    positions: [
      { symbol: 'SZ000001', quantity: 1000, avgCost: 12.0, lastPrice: 12.3 },
      { symbol: 'SH600000', quantity: 500, avgCost: 9.5, lastPrice: 9.2 },
    ],
  }
  input.briefing = {
    ok: true,
    generatedAt: '2026-10-12 08:35',
    stale: false,
    items: [{ title: '固态电池扩散到设备端', body: '', symbol: '', kind: 'theme' }],
  }
  input.hotWords = { ok: true, items: [{ type: 'theme', target: '固态电池', count: 17 }] }
  input.tasks = {
    ok: true,
    items: [
      { id: 't1', name: '回测 A', status: 'running', message: '' },
      { id: 't2', name: '回测 B', status: 'done', message: '' },
    ],
  }
  input.quality = {
    ok: true,
    items: [
      issue('q1', 'kline', 'daily_bar_missing', '2026-10-10', 12),
      issue('q2', 'tick', 'tick_stale', '2026-10-10', 3),
    ],
  }
  return input
}

/** 质量问题（ListQualityIssuesReply.issues 的形状）：后端给逐条问题，不是按域汇总 */
function issue(id: string, domain: string, checkName: string, tradeDate: string, hits: number) {
  return { id, domain, checkName, symbol: '', tradeDate, severity: 'medium', source: '', otherSource: '', message: '', hits, lastSeen: '' }
}

describe('resolveHud · 默认十格', () => {
  const cells = resolveHud(fixture(), hudCells('morning'), Date.UTC(2026, 9, 12, 6, 47))

  it('十格齐：三行结构（标签/主词/副行）+ 主词非空', () => {
    expect(cells).toHaveLength(10)
    for (const cell of cells) {
      expect(cell.label.length).toBeGreaterThan(0)
      expect(cell.face.length).toBeGreaterThan(0)
    }
  })

  it('阶段/涨停/炸板率读情绪与涨停接口', () => {
    /* 后端给枚举码 FADE，牌面必须是中文「退潮」（format.phaseName 单一来源） */
    expect(cells[0].face).toBe('退潮')
    expect(cells[0].sub).toBe('涨 812 跌 4330')
    expect(cells[1].face).toBe('2')
    expect(cells[1].sub).toBe('最高 7 板')
    expect(cells[2].face).toBe('41%')
  })

  it('主线取板块第一行，信号数待风控审批的笔数', () => {
    expect(cells[3].face).toBe('固态电池')
    expect(cells[4].face).toBe('1 笔')
    expect(cells[4].sub).toBe('最高 91 分')
  })

  it('漏选剔除已入选的候选，显示漏选数和原因众数', () => {
    expect(cells[5].face).toBe('3')
    expect(cells[5].sub).toBe('评分 84 未过线')
  })

  it('风控/大模型/GPU/当日盈亏', () => {
    expect(cells[6].face).toBe('守着')
    expect(cells[6].sub).toBe('今日买单 2')
    expect(cells[7].face).toBe('41 次')
    expect(cells[7].sub).toContain('P95 1840ms')
    expect(cells[8].face).toBe('75%')
    expect(cells[9].face).toBe('-1,234.50')
    expect(cells[9].tone).toBe('down')
    expect(cells[9].hero).toBe(true)
  })
})

describe('resolveHud · 时段特化格', () => {
  it('盘前三格替换为缺口格与外围格，点名缺的接口', () => {
    const cells = resolveHud(fixture(), hudCells('preopen'), Date.UTC(2026, 9, 12, 6, 47))
    expect(cells[0].key).toBe('gap:perf')
    expect(cells[0].face).toBe('未接入')
    expect(cells[0].sub).toContain('/v1/strategy/performance')
    expect(cells[2].key).toBe('overnight:overseas')
    expect(cells[2].face).toBe('固态电池')
    expect(cells[2].sub).toBe('外围 1.20%')
  })

  it('竞价三格全部点名竞价接口', () => {
    const cells = resolveHud(fixture(), hudCells('auction'), Date.UTC(2026, 9, 12, 6, 47))
    expect(cells.slice(0, 3).map((cell) => cell.key)).toEqual(['gap:auction-amount', 'gap:auction-limit', 'gap:auction-rush'])
    for (const cell of cells.slice(0, 3)) expect(cell.sub).toContain('/v1/market/auction')
  })

  it('午休：半场盈亏红绿、半场涨停数、下午关注取晨报头条', () => {
    const cells = resolveHud(fixture(), hudCells('lunch'), Date.UTC(2026, 9, 12, 6, 47))
    expect(cells[0].face).toBe('-1,234.50')
    expect(cells[0].tone).toBe('down')
    expect(cells[1].face).toBe('2')
    expect(cells[2].face).toBe('固态电池扩散到设备端')
  })

  it('尾盘：持仓浮盈、距止损最近、距收盘倒计时', () => {
    /* 时刻钉 +08:00：倒计时/时段判定按市场钟读（UTC 机上跑测同结论）。 */
    const at = new Date('2026-10-12T14:47:00+08:00').getTime()
    const cells = resolveHud(fixture(), hudCells('closing'), at)
    /* 浮盈 = (12.3-12.0)*1000 + (9.2-9.5)*500 = 300 - 150 = +150 */
    expect(cells[0].face).toBe('+150.00')
    expect(cells[0].tone).toBe('up')
    /* 距止损：SZ000001 (12.3-11.8)/12.3=4.1%；SH600000 无 stop 对齐 */
    expect(cells[1].face).toBe('4.1%')
    expect(cells[1].sub).toContain('SZ000001')
    expect(cells[2].face).toBe('13 分')
  })

  it('盘后：胜率/归因/相关性三格缺口，点名接口', () => {
    const cells = resolveHud(fixture(), hudCells('postmarket'), Date.UTC(2026, 9, 12, 6, 47))
    expect(cells[0].sub).toContain('/v1/strategy/performance')
    expect(cells[2].sub).toContain('/v1/strategy/score-vs-pnl')
  })

  it('休市：回测任务数、质量问题命中条数、库体积缺口', () => {
    const cells = resolveHud(fixture(), hudCells('offday'), Date.UTC(2026, 9, 12, 6, 47))
    expect(cells[0].face).toBe('2')
    expect(cells[0].sub).toBe('1 个在跑')
    expect(cells[1].face).toBe('15')
    expect(cells[2].face).toBe('未接入')
    expect(cells[2].sub).toContain('库体积')
  })
})

describe('resolveHud · P2 口径', () => {
  it('昨日漏选涨停：limits × 候选交集，无交集明说「都在池内」', () => {
    const cells = resolveHud(fixture(), hudCells('preopen'), Date.UTC(2026, 9, 12, 6, 47))
    expect(cells[1].key).toBe('gap:misslimit')
    expect(cells[1].face).toBe('0 只')
    expect(cells[1].sub).toBe('涨停 2 家都在池内')

    const input = fixture()
    input.candidates = {
      ok: true,
      items: [
        { symbol: 'SZ000001', name: '漏选涨停', strategy: 's', stage: 'ai_scored', missReason: '评分 84 未过线', ruleScore: null, aiScore: null, finalScore: 84 },
        { symbol: 'SZ300001', name: '漏选甲', strategy: 's', stage: 'ai_scored', missReason: '评分 80 未过线', ruleScore: null, aiScore: null, finalScore: 80 },
      ],
    }
    /* §10-27：交集行裸码改「名称 代码」双件——字典未命中显「代码 · 名称未返回」
     *（原期望 'SZ000001 · 涨停 2 家'：接名称字典后的新输出，候选 name 只养字典、不回填行文） */
    const miss = resolveHud(input, hudCells('preopen'), Date.UTC(2026, 9, 12, 6, 47))[1]
    expect(miss.face).toBe('1 只')
    expect(miss.sub).toBe('000001.SZ · 名称未返回 · 涨停 2 家')
    /* 字典命中：名称超 6 字截断加…（沿用画布截断惯例），拼「名称 代码」 */
    useSecurityStore().put([{ code: 'SZ000001', name: '固态电池龙头股' }])
    const hit = resolveHud(input, hudCells('preopen'), Date.UTC(2026, 9, 12, 6, 47))[1]
    expect(hit.sub).toBe('固态电池龙头… 000001.SZ · 涨停 2 家')
  })

  it('竞价抢筹格 face 显「名称 代码」双件：缺名显「名称未返回」，长名截断', () => {
    const input = fixture()
    input.marketP1 = {
      ok: true,
      auction: {
        tradeDate: '2026-10-12',
        found: true,
        totalAmount: 120000000,
        limitUpCount: 3,
        limitUps: [],
        topRush: [
          { symbol: '300750', auctionPct: 5.5, auctionAmount: 32000000, auctionVolRatio: 2.3, auctionTurnover: 1.1, auctionLimitUp: false, auctionUnmatched: 0 },
        ],
        asOf: '09:25',
      },
    }
    const at = Date.UTC(2026, 9, 12, 6, 47)
    /* 字典未命中：face 显「代码 · 名称未返回」，并 ensure 后台补（fetcher 未注册静默 noop） */
    expect(resolveHud(input, hudCells('auction'), at)[2].face).toBe('300750.SZ · 名称未返回')
    /* 字典命中：名称超 6 字截断加…，拼「名称 代码」 */
    useSecurityStore().put([{ code: '300750', name: '宁德时代新能源' }])
    expect(resolveHud(input, hudCells('auction'), at)[2].face).toBe('宁德时代新能… 300750.SZ')
  })

  it('漏选涨停格不拿涨停家数冒充：名单接口没通就点名缺口', () => {
    const input = fixture()
    input.limits = null
    const cells = resolveHud(input, hudCells('preopen'), Date.UTC(2026, 9, 12, 6, 47))
    expect(cells[1].face).toBe('未返回')
    expect(cells[1].sub).toContain('/v1/market/limits')
  })

  it('库体积格接 /api/ops/db：主词 sizePretty，副行池用量与连接数', () => {
    const input = fixture()
    input.opsP2 = {
      ok: true,
      db: {
        pool: { maxOpen: 25, open: 12, inUse: 5, idle: 7, waitCount: 3, waitMs: 42, usedPct: 20 },
        sizeBytes: 1073741824,
        sizePretty: '1024 MiB',
        maxConnections: 100,
        connections: { total: 14, active: 2, idle: 11, idleInTx: 0 },
        slowAvailable: false,
        slowNote: 'pg_stat_statements 扩展未安装',
        slowTop: [],
        note: '',
      },
      nats: null,
    }
    const cells = resolveHud(input, hudCells('offday'), Date.UTC(2026, 9, 12, 6, 47))
    expect(cells[2].face).toBe('1024 MiB')
    expect(cells[2].sub).toContain('池 5/25')
    /* 慢查询缺口占副行时连接总数让位（连接数在弹层里全量呈现） */
    expect(cells[2].sub).toContain('慢查询未接入')
    expect(cells[2].sub).not.toContain('连接 14/100')
  })

  it('补数格并入 K 线缺口口径：有缺口报只数，无缺口说无缺口', () => {
    const input = fixture()
    input.marketP2 = {
      ok: true,
      premium: null,
      breadth: null,
      klineGaps: { tradeDate: '2026-10-13', found: true, universe: 5000, days: [], missingTotal: 7, asOf: '' },
    }
    const cells = resolveHud(input, hudCells('offday'), Date.UTC(2026, 9, 12, 6, 47))
    expect(cells[1].face).toBe('15')
    expect(cells[1].sub).toContain('缺口 7 只')

    input.marketP2 = {
      ok: true,
      premium: null,
      breadth: null,
      klineGaps: { tradeDate: '2026-10-13', found: false, universe: 5000, days: [], missingTotal: 0, asOf: '' },
    }
    const clean = resolveHud(input, hudCells('offday'), Date.UTC(2026, 9, 12, 6, 47))
    expect(clean[1].sub).toContain('K 线无缺口')
  })
})

describe('resolveHud · 空输入降级', () => {
  it('emptyMonitorInput 全部返回「未返回/未接入」而非 0 或横线', () => {
    const cells = resolveHud(emptyMonitorInput(), hudCells('morning'), 0)
    for (const cell of cells) {
      expect(cell.face).not.toBe('0')
      expect(cell.face).not.toBe('-')
      expect(cell.face).not.toBe('')
    }
    expect(cells[8].face).toBe('未接入')
  })

  it('账户在但无持仓：浮盈格说「无持仓」', () => {
    const input = fixture()
    input.account = { ok: true, book: 'SIM', equity: 1, cash: 1, dayPnl: 0, positions: [] }
    const cells = resolveHud(input, hudCells('closing'), new Date('2026-10-12T14:47:00+08:00').getTime())
    expect(cells[0].face).toBe('无持仓')
    expect(cells[1].face).toBe('无持仓')
  })
})
