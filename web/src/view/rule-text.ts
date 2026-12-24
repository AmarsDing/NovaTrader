/**
 * 一句话选股（业务深度方案第三期）：把自然语言交给智脑转成声明式规则（decl JSON，后端 pkg/rules/decl 白名单），
 * 这里负责三件事：拼提示词、从回答里取出 JSON、把规则翻成中文给人确认。真正的校验在后端试扫接口。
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
