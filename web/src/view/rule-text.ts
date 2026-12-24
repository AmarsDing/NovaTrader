/**
 * 一句话选股（业务深度方案第三期 + Wave 2 确定性本地解耦）：
 * - 支持白名单字段与算子的本地确定性自然语言解析（零 ad-hoc analyzeBrain 依赖）与机构预设模板；
 * - 若调用方显式传入既有 decision_id，仍支持经智脑转成声明式规则 JSON；
 * - 负责：本地解析、预设模板、拼提示词、从回答提取 JSON、把规则翻成中文给人确认。真正校验在后端试扫接口。
 */

export interface RuleExpr {
  op: string
  args?: RuleExpr[]
  num?: number
  bool?: boolean
  name?: string
}

export interface RuleDef {
  version: number
  name: string
  title?: string
  hold_days?: number
  filter?: RuleExpr
  score?: { base?: number; adds?: { when?: RuleExpr; num: RuleExpr; cap?: number }[] }
}

/** 规则可用字段（与后端 decl numFields 白名单一致）及中文名。 */
export const RULE_FIELDS: Record<string, string> = {
  last: '现价',
  prev_close: '昨收',
  open: '今开',
  high: '最高',
  low: '最低',
  close: '收盘',
  amount: '成交额',
  volume: '成交量',
  dev_ma10: '偏离 10 日线',
  pct_chg: '涨跌幅(%)',
  gap_pct: '跳空幅度(%)',
  amp_pct: '振幅(%)',
  intraday_gain: '日内涨幅(%)',
  prev_pct_chg: '昨日涨跌幅(%)',
  prev_amount: '昨日成交额',
  prev_volume: '昨日成交量',
  stage_num: '情绪阶段',
  limit_streak: '连板数',
  turnover_rate: '换手率(%)',
  vol_ratio: '量比',
  sector_pct: '板块涨幅(%)',
  sector_rank: '板块排名',
  lhb_net_buy: '龙虎榜净买入',
  chip_profit_ratio: '获利盘比例',
  main_net_inflow: '主力净流入',
  seal_amount: '封单额',
  emotion_score: '情绪分',
  auction_pct: '竞价涨幅(%)',
  auction_vol_ratio: '竞价量比',
}

export interface RulePreset {
  id: string
  label: string
  sentence: string
  def: RuleDef
}

export const RULE_PRESETS: readonly RulePreset[] = [
  {
    id: 'first_board_vol',
    label: '首板放量',
    sentence: '量比大于 3、换手率 5% 到 15% 的首板',
    def: {
      version: 1,
      name: 'dsl_first_board_vol',
      title: '首板放量换手',
      hold_days: 2,
      filter: {
        op: 'and',
        args: [
          { op: 'eq', args: [{ op: 'field', name: 'limit_streak' }, { op: 'num', num: 1 }] },
          { op: 'gt', args: [{ op: 'field', name: 'vol_ratio' }, { op: 'num', num: 3 }] },
          { op: 'gte', args: [{ op: 'field', name: 'turnover_rate' }, { op: 'num', num: 5 }] },
          { op: 'lte', args: [{ op: 'field', name: 'turnover_rate' }, { op: 'num', num: 15 }] },
        ],
      },
      score: { base: 55 },
    },
  },
  {
    id: 'auction_strong',
    label: '竞价抢筹',
    sentence: '竞价涨幅 2% 到 6%、竞价量比大于 3 且板块排名前 5',
    def: {
      version: 1,
      name: 'dsl_auction_strong',
      title: '竞价抢筹前排',
      hold_days: 2,
      filter: {
        op: 'and',
        args: [
          { op: 'gte', args: [{ op: 'field', name: 'auction_pct' }, { op: 'num', num: 2 }] },
          { op: 'lte', args: [{ op: 'field', name: 'auction_pct' }, { op: 'num', num: 6 }] },
          { op: 'gt', args: [{ op: 'field', name: 'auction_vol_ratio' }, { op: 'num', num: 3 }] },
          { op: 'lte', args: [{ op: 'field', name: 'sector_rank' }, { op: 'num', num: 5 }] },
        ],
      },
      score: { base: 60 },
    },
  },
  {
    id: 'trend_ma20',
    label: '均线多头',
    sentence: '现价大于 20 日均价、涨跌幅大于 3% 且换手率大于 4%',
    def: {
      version: 1,
      name: 'dsl_trend_ma20',
      title: '均线多头放量',
      hold_days: 5,
      filter: {
        op: 'and',
        args: [
          { op: 'gt', args: [{ op: 'field', name: 'last' }, { op: 'ma_close', args: [{ op: 'num', num: 20 }] }] },
          { op: 'gt', args: [{ op: 'field', name: 'pct_chg' }, { op: 'num', num: 3 }] },
          { op: 'gt', args: [{ op: 'field', name: 'turnover_rate' }, { op: 'num', num: 4 }] },
        ],
      },
      score: { base: 52 },
    },
  },
  {
    id: 'sector_leader',
    label: '板块前排',
    sentence: '板块排名小于等于 3、涨跌幅大于 5% 且主力净流入大于 0',
    def: {
      version: 1,
      name: 'dsl_sector_leader',
      title: '主线板块前排',
      hold_days: 3,
      filter: {
        op: 'and',
        args: [
          { op: 'lte', args: [{ op: 'field', name: 'sector_rank' }, { op: 'num', num: 3 }] },
          { op: 'gt', args: [{ op: 'field', name: 'pct_chg' }, { op: 'num', num: 5 }] },
          { op: 'gt', args: [{ op: 'field', name: 'main_net_inflow' }, { op: 'num', num: 0 }] },
        ],
      },
      score: { base: 58 },
    },
  },
] as const

const CMP: Record<string, string> = { gt: '>', gte: '≥', lt: '<', lte: '≤', eq: '=', neq: '≠' }
const ARITH: Record<string, string> = { add: '+', sub: '−', mul: '×', div: '÷' }

/** 把表达式树翻成中文；不认识的算子原样显示，由后端校验报错。 */
export function exprText(e: RuleExpr | undefined): string {
  if (!e) return '—'
  const a = e.args ?? []
  switch (e.op) {
    case 'num':
      return String(e.num ?? '—')
    case 'bool':
      return e.bool ? '是' : '否'
    case 'field':
      return RULE_FIELDS[e.name ?? ''] ?? e.name ?? '—'
    case 'param':
      return `参数 ${e.name}`
    case 'and':
      return a.map((x) => wrap(x)).join(' 且 ')
    case 'or':
      return a.map((x) => wrap(x)).join(' 或 ')
    case 'not':
      return `不满足（${exprText(a[0])}）`
    case 'abs':
      return `|${exprText(a[0])}|`
    case 'min':
    case 'max':
      return `${e.op === 'min' ? '较小值' : '较大值'}(${a.map(exprText).join(', ')})`
    case 'clamp':
      return `限定 ${exprText(a[0])} 在 ${exprText(a[1])}–${exprText(a[2])}`
    case 'ma_close':
      return `${exprText(a[0])} 日均价`
    case 'ma_amount':
      return `${exprText(a[0])} 日均成交额`
    case 'high_n':
      return `${exprText(a[0])} 日最高价`
    case 'low_n':
      return `${exprText(a[0])} 日最低价`
    default:
      if (CMP[e.op]) return `${exprText(a[0])} ${CMP[e.op]} ${exprText(a[1])}`
      if (ARITH[e.op]) return `${exprText(a[0])} ${ARITH[e.op]} ${exprText(a[1])}`
      return `${e.op}(${a.map(exprText).join(', ')})`
  }
}

function wrap(e: RuleExpr): string {
  return e.op === 'and' || e.op === 'or' ? `（${exprText(e)}）` : exprText(e)
}

function cmpOp(sym: string): string {
  const s = sym.trim()
  if (s === '>=' || s === '≥' || s === '大于等于' || s === '不低于' || s === '不少于' || s === '以上') return 'gte'
  if (s === '<=' || s === '≤' || s === '小于等于' || s === '不超过' || s === '不高于' || s === '以下') return 'lte'
  if (s === '>' || s === '大于' || s === '高于' || s === '超过') return 'gt'
  if (s === '<' || s === '小于' || s === '低于') return 'lt'
  if (s === '=' || s === '==' || s === '等于') return 'eq'
  return 'gt'
}

function scaleAmount(n: number, unit: string): number {
  if (unit === '亿') return n * 1e8
  if (unit === '万') return n * 1e4
  return n
}

const LOCAL_FIELD_PATTERNS: readonly { field: string; pattern: string; amountUnit?: boolean }[] = [
  { field: 'auction_vol_ratio', pattern: '(?:竞价量比|auction_vol_ratio)' },
  { field: 'auction_pct', pattern: '(?:竞价涨幅|竞价涨跌幅|auction_pct)' },
  { field: 'vol_ratio', pattern: '(?:(?<!竞价)量比|vol_ratio)' },
  { field: 'turnover_rate', pattern: '(?:换手率?|turnover_rate)' },
  { field: 'pct_chg', pattern: '(?:(?<!竞价|昨日)涨跌幅|(?<!竞价|日内)涨幅|pct_chg)' },
  { field: 'gap_pct', pattern: '(?:跳空幅度|跳空|高开幅度|gap_pct)' },
  { field: 'amp_pct', pattern: '(?:振幅|amp_pct)' },
  { field: 'sector_rank', pattern: '(?:板块排名|sector_rank)' },
  { field: 'sector_pct', pattern: '(?:板块涨幅|sector_pct)' },
  { field: 'limit_streak', pattern: '(?:连板数?|limit_streak)' },
  { field: 'main_net_inflow', pattern: '(?:主力净流入|main_net_inflow)', amountUnit: true },
  { field: 'amount', pattern: '(?:(?<!昨日)成交额|amount)', amountUnit: true },
  { field: 'last', pattern: '(?:现价|股价|收盘价|last)' },
]

/**
 * 确定性本地中文选股条件解析器：
 * 仅命中白名单字段与标准算子时返回声明式 RuleDef；无法识别的句子返回 null（不伪造条件）。
 */
export function parseLocalRule(sentence: string): { def: RuleDef; code: string } | null {
  const s = sentence.trim()
  if (!s) return null

  const clauses: RuleExpr[] = []

  // 1. 特殊中文惯用语：首板 / 二板 / N连板 / 板块前N / 站上N日线
  if (/首板/.test(s)) {
    clauses.push({ op: 'eq', args: [{ op: 'field', name: 'limit_streak' }, { op: 'num', num: 1 }] })
  } else {
    const streakMatch = /(\d+)\s*连板/.exec(s)
    if (streakMatch) {
      clauses.push({
        op: 'eq',
        args: [{ op: 'field', name: 'limit_streak' }, { op: 'num', num: Number(streakMatch[1]) }],
      })
    }
  }

  const sectorTopMatch = /板块(?:排名)?前\s*(\d+)/.exec(s)
  if (sectorTopMatch) {
    clauses.push({
      op: 'lte',
      args: [{ op: 'field', name: 'sector_rank' }, { op: 'num', num: Number(sectorTopMatch[1]) }],
    })
  }

  const maMatch = /(?:现价|股价|收盘价?)?\s*(?:大于|高于|站上|>)\s*(\d+)\s*日(?:均价|均线)/.exec(s)
  if (maMatch) {
    clauses.push({
      op: 'gt',
      args: [
        { op: 'field', name: 'last' },
        { op: 'ma_close', args: [{ op: 'num', num: Number(maMatch[1]) }] },
      ],
    })
  }

  // 2. 字段区间（如「换手率 5% 到 15%」或「换手率在 5%-15%」）与比较子句（如「量比大于 3」）
  for (const spec of LOCAL_FIELD_PATTERNS) {
    const rangeRe = new RegExp(
      `${spec.pattern}\\s*(?:在|为|介于)?\\s*(-?\\d+(?:\\.\\d+)?)\\s*(%|亿|万)?\\s*(?:到|至|~|—|–|-)\\s*(-?\\d+(?:\\.\\d+)?)\\s*(%|亿|万)?`,
      'i',
    )
    const rm = rangeRe.exec(s)
    if (rm) {
      let lo = Number(rm[1])
      let hi = Number(rm[3])
      if (spec.amountUnit) {
        lo = scaleAmount(lo, rm[2] || rm[4] || '')
        hi = scaleAmount(hi, rm[4] || rm[2] || '')
      }
      if (Number.isFinite(lo) && Number.isFinite(hi)) {
        const minV = Math.min(lo, hi)
        const maxV = Math.max(lo, hi)
        clauses.push({ op: 'gte', args: [{ op: 'field', name: spec.field }, { op: 'num', num: minV }] })
        clauses.push({ op: 'lte', args: [{ op: 'field', name: spec.field }, { op: 'num', num: maxV }] })
        continue
      }
    }

    const cmpRe = new RegExp(
      `${spec.pattern}\\s*(>=|<=|≥|≤|>|<|==|=|大于等于|小于等于|不低于|不超过|不高于|不少于|大于|高于|超过|小于|低于|等于)\\s*(-?\\d+(?:\\.\\d+)?)\\s*(%|亿|万)?`,
      'i',
    )
    const cm = cmpRe.exec(s)
    if (cm) {
      let val = Number(cm[2])
      if (spec.amountUnit) val = scaleAmount(val, cm[3] || '')
      if (Number.isFinite(val)) {
        clauses.push({
          op: cmpOp(cm[1]!),
          args: [{ op: 'field', name: spec.field }, { op: 'num', num: val }],
        })
      }
    }
  }

  if (!clauses.length) return null

  const filter: RuleExpr = clauses.length === 1 ? clauses[0]! : { op: 'and', args: clauses }
  const def: RuleDef = {
    version: 1,
    name: 'dsl_local_screen',
    title: s.slice(0, 18),
    hold_days: 2,
    filter,
    score: { base: 50 },
  }
  return { def, code: JSON.stringify(def, null, 2) }
}

/** 从智脑回答里取出第一段 JSON（优先 ```json 代码块，其次第一个花括号对象）。取不到返回 null。 */
export function extractRule(answer: string): { def: RuleDef; code: string } | null {
  const fenced = /```(?:json)?\s*([\s\S]*?)```/i.exec(answer)
  const candidates = fenced ? [fenced[1]!] : []
  const start = answer.indexOf('{')
  const end = answer.lastIndexOf('}')
  if (start >= 0 && end > start) candidates.push(answer.slice(start, end + 1))
  for (const c of candidates) {
    try {
      const def = JSON.parse(c.trim()) as RuleDef
      if (def && typeof def === 'object' && def.version === 1 && typeof def.name === 'string' && def.filter) {
        return { def, code: JSON.stringify(def, null, 2) }
      }
    } catch {
      /* 继续试下一段 */
    }
  }
  return null
}

/** 给智脑的提示：只许用白名单字段与算子，只输出一段 JSON。后端追问上限 500 字，提示要压在这之内。 */
export const PROMPT_FIELDS = ['last', 'pct_chg', 'gap_pct', 'amount', 'turnover_rate', 'vol_ratio', 'limit_streak', 'auction_pct', 'sector_rank']

export function rulePrompt(sentence: string): string {
  const fields = PROMPT_FIELDS.map((k) => `${k}${RULE_FIELDS[k]}`).join(' ')
  return [
    '把选股条件转成JSON规则，只输出```json代码块。',
    '格式{"version":1,"name":"英文小写名","title":"中文名","hold_days":2,"filter":表达式,"score":{"base":50}}。',
    '节点{"op":"gt","args":[{"op":"field","name":"vol_ratio"},{"op":"num","num":3}]}；op可用and or not gt gte lt lte eq add sub mul div ma_close(周期)。',
    `字段(%单位,3即3%)：${fields}。`,
    `条件：${sentence.trim().slice(0, 70)}`,
  ].join(String.fromCharCode(10)).slice(0, 500)
}
