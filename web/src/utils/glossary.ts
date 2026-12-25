/**
 * 术语表：给没做过量化的人看的一句话解释。全站只认这一份（NtTerm 悬停、F1 帮助浮层同源）。
 * 写法纪律：先说「它是什么」，再说「看到高 / 低意味着什么」；不写公式推导，不写保证收益的话。
 */
export interface GlossaryEntry {
  /** 主名（界面上最常出现的写法） */
  term: string
  /** 其它写法：英文缩写、旧称 */
  aliases?: readonly string[]
  /** 是什么 */
  plain: string
  /** 怎么看 */
  read?: string
}

export const GLOSSARY: readonly GlossaryEntry[] = [
  { term: '综合分', aliases: ['四维分'], plain: '把技术、消息、资金、外围四方面的打分合成一个 0–100 的数。', read: '分越高，符合规则的条件越多；它不是上涨概率，也不保证赚钱。' },
  { term: '规则分', plain: '只按写死的规则算出来的分，没有经过大模型复核。', read: '模型不在线时会退回规则分，消息面和资金面可能没看到。' },
  { term: '盈亏比', aliases: ['R:R', '风险收益比'], plain: '目标能赚的钱 ÷ 止损要亏的钱。', read: '1.8 表示愿意亏 1 元去博 1.8 元；低于 1 说明亏的比赚的多。' },
  { term: '止损', plain: '跌到这个价就认错卖出，把亏损控制在事先想好的范围。', read: '跌停封死或停牌时可能卖不掉，实际亏损会比止损价算出来的大。' },
  { term: '止盈', plain: '涨到这个价就按计划卖出，把利润落袋。' },
  { term: '可卖', aliases: ['T+1', '今冻'], plain: 'A 股当天买的股票下个交易日才能卖。可卖 = 总持仓减去今天刚买的和已经挂单要卖的。' },
  { term: '浮动盈亏', aliases: ['浮盈'], plain: '按现价估算、还没卖出的盈亏，没扣卖出时的税费。' },
  { term: '情绪阶段', aliases: ['冰点', '修复', '升温', '高潮', '退潮'], plain: '用涨停家数、炸板率、昨日涨停股今天的表现，把市场冷热分成五档：冰点、修复、升温、高潮、退潮。', read: '升温时短线机会多；高潮和退潮时追高最容易亏。' },
  { term: '建议总仓位', aliases: ['总仓'], plain: '按当前市场冷热，系统建议股票市值最多占总资产的比例。', read: '剩下的留现金。它是上限，不是让你一定买满。' },
  { term: '炸板率', aliases: ['炸板'], plain: '盘中摸到涨停又打开的股票，占所有摸到过涨停股票的比例。', read: '越高说明追涨停越容易被套。' },
  { term: '当日亏损熔断', aliases: ['熔断', '当日亏损'], plain: '今天亏到设定比例后，系统自动停止买入。', read: '只拦买入，不拦卖出。' },
  { term: '急停', aliases: ['Kill Switch'], plain: '一键停止所有新买入，并撤掉还没成交的委托；要人工确认才能恢复。', read: '行情异常或程序看起来不对时先按它。已有持仓不会被它卖掉。' },
  { term: '自主档位', aliases: ['L0', 'L1', 'L2', 'L3'], plain: '系统能自己做多少事：L0 只记录信号不下单；L1 模拟盘自动、实盘每一笔都要你确认；L2 平时自动，遇到异常停下来等你点头；L3 只让少数成熟策略在限额内全自动。' },
  { term: '待你裁决', aliases: ['HITL', '人工裁决'], plain: '系统觉得这笔委托不寻常，先停下来等你同意或否决；到时间没人处理就作废。' },
  { term: '模拟盘', aliases: ['SIM'], plain: '用假钱按真实行情撮合的练习账户，不会动到真实资金。' },
  { term: '实盘', aliases: ['LIVE'], plain: '真实资金账户，成交后盈亏都是真的。' },
  { term: '外围风险指数', aliases: ['GRAI'], plain: '把美股、汇率、商品、波动率等隔夜市场合成一个「全球愿不愿意冒险」的指数。', read: '单位是标准差（σ）：0 是平常；低于 -1.5 说明外面在避险，A 股次日容易低开。' },
  { term: '离岸中国', aliases: ['CNH/A50'], plain: '离岸人民币、富时 A50 期货、恒生科技合成的指标，A 股没开盘时也在交易。', read: '明显为负时，留意 A 股开盘承压。' },
  { term: '剪刀差', aliases: ['风格剪刀差'], plain: '沪深 300（大盘股）涨幅减去中证 2000（小盘股）涨幅。', read: '为正说明大票强，为负说明小票强。' },
  { term: '跨资产背离', plain: '平时一起涨跌的几类资产突然走反了。', read: '常常出现在市场要变脸之前，只是提醒，不是方向判断。' },
  { term: '委比', aliases: ['委差'], plain: '盘口上排队想买的量和想卖的量谁多。', read: '正数是买盘多。挂单可以随时撤，不要单独靠它下决定。' },
  { term: '订单流失衡', aliases: ['OFI'], plain: '一段时间里主动买入和主动卖出的力量差。', read: '为正说明买方更急。' },
  { term: '知情交易概率', aliases: ['VPIN'], plain: '估计盘口里「比别人先知道消息的人」占多大比例。', read: 'P90 以上表示比过去 90% 的时间都高，价格容易突然跳动。' },
  { term: '变点概率', aliases: ['BOCPD'], plain: '这只股票的走势规律刚刚发生改变的可能性。', read: '高的时候，之前总结的规律可能不再管用。' },
  { term: 'Kronos 概率锥', aliases: ['Kronos', 'P10', 'P50', 'P90'], plain: '模型推演未来一段时间价格可能落在的范围：P10 到 P90 之间覆盖约八成情形。', read: '锥越宽越没把握；它给范围，不给确定的价格。' },
  { term: '算法单', aliases: ['TWAP', 'UVWAP', 'VWAP', 'POV', 'ICEBERG', 'LIMIT_SWEEP'], plain: '把一笔大单拆成很多小单慢慢成交，避免一次性把价格打上去或砸下来。' },
  { term: '夏普比率', aliases: ['Sharpe', '夏普'], plain: '每承担一份波动，换来多少超额收益。', read: '1 以上算不错；短样本算出的高夏普多半靠运气。' },
  { term: '最大回撤', aliases: ['MDD'], plain: '从最高点跌到最低点，账户最多缩水多少。', read: '问自己能不能扛住这么大的亏损再决定用不用这个策略。' },
  { term: '样本外', aliases: ['Walk-Forward', '走查'], plain: '用策略没见过的那段历史来检验它。', read: '样本内很好、样本外很差，就是过拟合，不能信。' },
  { term: '滑点', aliases: ['TCA'], plain: '想成交的价格和实际成交价格的差。', read: '交易越频繁、盘子越小，滑点越吃利润。' },
  { term: '超额归因', aliases: ['Brinson'], plain: '把跑赢或跑输指数的部分拆开：是选对了行业，还是选对了个股。' },
  { term: '单票仓位', plain: '一只股票最多能占多少钱。', read: '压得太重，这一只跌停就会伤筋动骨。' },
  { term: '当日开仓笔数', plain: '今天一共买了几笔、最多允许买几笔。', read: '限制笔数是为了防止越亏越急着翻本。' },
  { term: '条件风险价值', aliases: ['CVaR'], plain: '最坏的 5% 日子里，平均会亏多少。' },
  { term: '集中度', aliases: ['HHI', '板块集中'], plain: '钱是不是压在少数几只股票或一个板块上。', read: '越接近 1 越集中，一只出事影响越大。' },
] as const

const INDEX = new Map<string, GlossaryEntry>()
for (const entry of GLOSSARY) {
  for (const name of [entry.term, ...(entry.aliases ?? [])]) INDEX.set(name.toLowerCase(), entry)
}

export function glossaryOf(name: string): GlossaryEntry | null {
  return INDEX.get(name.trim().toLowerCase()) ?? null
}

/** 悬停用的一段话；没收录返回空串，由调用方退回普通文字，不编解释。 */
export function glossaryText(name: string): string {
  const hit = glossaryOf(name)
  if (!hit) return ''
  return hit.read ? `${hit.plain}${hit.read}` : hit.plain
}

export function searchGlossary(keyword: string): GlossaryEntry[] {
  const kw = keyword.trim().toLowerCase()
  if (!kw) return [...GLOSSARY]
  return GLOSSARY.filter((e) => [e.term, ...(e.aliases ?? []), e.plain].some((t) => t.toLowerCase().includes(kw)))
}
