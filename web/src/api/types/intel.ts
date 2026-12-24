/** M03 情报流与热词。经 admin 代理 /api/intel/*。 */

export interface IntelItem {
  id: string
  title: string
  time: string
  sentiment: number | null
  importance: number | null
  source: string
  kind: string
  /** 公告/研报原文外链：后端 proto 已下发 url 字段，前端此前丢弃；无链为 undefined，UI 走内链通道。 */
  url?: string
  /** 事件分类：unlock 解禁、holding_decrease 减持、penalty 处罚等；旧接口没给为空串 */
  eventType?: string
  /** 来源等级（E-07）：A 法定披露、B 媒体与研报、C 快讯与社交；旧接口没给为空串 */
  tier?: string
  /** 同一事件最早一条的发布时间与来源（只在时间线里有）；没给为空串 */
  firstTime?: string
  firstSource?: string
}

export interface IntelTimeline {
  sentiment: number | null
  items: IntelItem[]
}

export interface HotWord {
  type: string
  target: string
  count: number | null
  /** 上一个同长窗口的簇数，用来看升温还是降温 */
  prevCount: number | null
  score: number | null
  /** 当前窗口等分后由早到晚每段的簇数（E-07）；没要时序为空数组 */
  series: number[]
}

export interface Alias {
  alias: string
  symbol: string
  name: string
}
