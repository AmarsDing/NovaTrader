/**
 * 证券名称字典（方案 §6.2）：全站唯一的 code → 基本信息（名称/市场/行业/估值章）查表。
 *
 * 纪律：
 * - 「没取到≠0」：name 为 null 表示未取到，UI 走 resolve(...).hasName=false 显「名称未返回」，
 *   禁空串冒充、禁拿 code 冒充名称占位不标注；
 * - 填充三路：registerBasicsFetcher 注入的批量补齐（store 不 import api 层，防循环依赖）、
 *   各 API 适配层拿到 name 时顺手 put、GetQuote 单点回填；
 * - basicsLoaded 水合分离：行情/异动仅回填 name/市值快照时 basicsLoaded 保持 false，
 *   ensure 四重去重只认 basicsLoaded === true / pending / inflight / 冷却 5min，
 *   避免 quote 先回填名称后导致 F10 永远短路、industry/PE/PB/circMv 停在「—」；
 * - put 合并：name 为 null/undefined/'' 不覆盖已有 name；updatedAt 只认服务端时点、只增
 *   （旧快照整体拒收，无时点补丁不顶新服务端时点）；LRU 淘汰看写入时刻 seenAt；
 * - 持久化：localStorage 'nt.secbasic.v1'，上限 3000 条，超出按写入时刻 seenAt 最旧淘汰（LRU）。
 *
 * 注意：useSecurityStore() 必须在函数体内调用，禁模块顶层调用（pinia 初始化时序）。
 */
import { defineStore } from 'pinia'
import { ref } from 'vue'

export interface SecurityBasic {
  /** 规范全码，如 '600519.SH'。 */
  code: string
  /** null = 未取到（数据纪律：缺失非空串）。 */
  name: string | null
  market?: string // 'SH'|'SZ'|'BJ'
  industry?: string
  st?: boolean
  suspended?: boolean
  peTtm?: number | null
  pb?: number | null
  /** 流通市值，元。 */
  circMv?: number | null
  /** 自由流通市值，元（实际可交易流通盘，缺失为 null）。 */
  freeFloatMv?: number | null
  /** 总市值，元（字典日级口径；与 Quote 盘中 last×total_share 即席口径分开，勿混）。 */
  totalMv?: number | null
  /** 是否已完成全量基本面字典水合（仅 fetchSecurityBasics 置 true；quote/alert 回填不置 true，且不覆盖已有 true）。 */
  basicsLoaded?: boolean
  /** epoch ms，服务端签发（update_time）。stale 闸只认它；无 updatedAt 的补丁（名字回填）不得顶到墙钟。 */
  updatedAt?: number
  /** epoch ms，本端最近一次写入时刻——LRU 淘汰判据（与服务端时点分离，回填只刷新它）。 */
  seenAt?: number
}

export type SecurityBasicPatch = Partial<SecurityBasic> & { code: string }

export type SecurityBasicsFetcher = (codes: string[]) => Promise<SecurityBasicPatch[]>

export interface SecurityResolved {
  code: string
  /** hasName=false 时为空串，UI 据此显「名称未返回」。 */
  name: string
  hasName: boolean
}

const KEY = 'nt.secbasic.v1'
// 覆盖基础档案接口单次返回的全部 6000 个代码，并给自选和 ETF 保留空间。
const MAX = 8000
const MAX_PERSISTED = 3000
const BATCH_MS = 300
const COOLDOWN_MS = 5 * 60 * 1000

const CODE_RE = /^\d{6}$/
const FULL_RE = /^(\d{6})\.(SH|SZ|BJ)$/
const PREFIX_RE = /^(SH|SZ|BJ)(\d{6})$/

/** 裸六位归一为全码：6xx/605/688→.SH，00x/30x→.SZ，4xx/8xx/92x→.BJ。
 * 与 stores/symbol.ts 的 normalize、backend/pkg/symbol.go FromAShareCode 同一代码段规则；
 * 认不出的原文透传（trim+大写），判错闸门留给后端 parseSymbol。 */
export function normalizeCode(raw: string): string {
  const s = raw.trim().toUpperCase()
  const full = FULL_RE.exec(s)
  if (full) return `${full[1]}.${full[2]}`
  const prefixed = PREFIX_RE.exec(s)
  if (prefixed) return `${prefixed[2]}.${prefixed[1]}`
  if (CODE_RE.test(s)) {
    const market =
      s[0] === '6'
        ? 'SH'
        : s[0] === '0' || s[0] === '3'
          ? 'SZ'
          : s[0] === '4' || s[0] === '8' || s.startsWith('92')
            ? 'BJ'
            : ''
    if (market) return `${s}.${market}`
  }
  return s
}

export const useSecurityStore = defineStore('security', () => {
  const basics = ref(new Map<string, SecurityBasic>())

  let fetcher: SecurityBasicsFetcher | null = null
  let hydrated = false
  const pending = new Set<string>()
  const inflight = new Set<string>()
  /** code → 冷却截止 epoch ms（取数失败/查无此票）。 */
  const cooldown = new Map<string, number>()
  let flushTimer: ReturnType<typeof setTimeout> | null = null

  /** api 层注入批量取数器；返回反注册函数。重复注册以新为准。 */
  function registerBasicsFetcher(fn: SecurityBasicsFetcher): () => void {
    fetcher = fn
    return () => {
      if (fetcher === fn) fetcher = null
    }
  }

  /** 超上限时按写入时刻 seenAt 最旧淘汰（旧档位无 seenAt 回落服务端 updatedAt）。 */
  function evictOverflow() {
    const map = basics.value
    if (map.size <= MAX) return
    const oldestFirst = [...map.values()].sort(
      (a, b) => (a.seenAt ?? a.updatedAt ?? 0) - (b.seenAt ?? b.updatedAt ?? 0),
    )
    for (const entry of oldestFirst.slice(0, map.size - MAX)) map.delete(entry.code)
  }

  function persist() {
    try {
      const records = [...basics.value.values()]
      if (records.length > MAX_PERSISTED) {
        records.sort((a, b) => (a.seenAt ?? a.updatedAt ?? 0) - (b.seenAt ?? b.updatedAt ?? 0))
      }
      localStorage.setItem(KEY, JSON.stringify(records.slice(-MAX_PERSISTED)))
    } catch {
      /* 存储满/隐私模式忽略 */
    }
  }

  /** 合并写入：null/undefined/'' 的 name 不覆盖已有名称；updatedAt 回退的旧快照整体拒收；
   * undefined 的可选字段不覆盖已有值（局部补丁友好）；basicsLoaded 一旦为 true 不被局部补丁覆写回 false。 */
  function put(list: SecurityBasicPatch[]) {
    if (!Array.isArray(list)) return
    let dirty = false
    for (const item of list) {
      if (!item || typeof item.code !== 'string' || !item.code.trim()) continue
      const code = normalizeCode(item.code)
      if (!code) continue
      const prev = basics.value.get(code)
      if (prev?.updatedAt != null && item.updatedAt != null && item.updatedAt < prev.updatedAt) continue
      const next: SecurityBasic = {
        code,
        name: item.name ? item.name : (prev?.name ?? null),
        market: item.market ?? prev?.market,
        industry: item.industry ?? prev?.industry,
        st: item.st ?? prev?.st,
        suspended: item.suspended ?? prev?.suspended,
        peTtm: item.peTtm !== undefined ? item.peTtm : (prev?.peTtm ?? null),
        pb: item.pb !== undefined ? item.pb : (prev?.pb ?? null),
        circMv: item.circMv !== undefined ? item.circMv : (prev?.circMv ?? null),
        freeFloatMv: item.freeFloatMv !== undefined ? item.freeFloatMv : (prev?.freeFloatMv ?? null),
        totalMv: item.totalMv !== undefined ? item.totalMv : (prev?.totalMv ?? null),
        basicsLoaded: item.basicsLoaded !== undefined ? (item.basicsLoaded || !!prev?.basicsLoaded) : !!prev?.basicsLoaded,
        // updatedAt 只认服务端签发：无 updatedAt 的补丁（如 GetQuote 顺手回填名字）不得顶到墙钟「现在」，
        // 否则其后 update_time 更早的字典包被上方 stale 闸整包拒收，字典数值（含 totalMv）永久冻结。
        updatedAt: item.updatedAt ?? prev?.updatedAt,
        seenAt: Date.now(),
      }
      basics.value.set(code, next)
      dirty = true
    }
    if (dirty) {
      evictOverflow()
      persist()
    }
  }

  /** 缺全量基本面的代码收进 300ms 批量窗，经注入 fetcher 后台补齐；fetcher 未注册时静默 noop。
   * 注意：只认 basicsLoaded === true 短路，绝不因 quote/alert 回填了 name 就跳过行业/PE/PB/circMv 水合。 */
  function ensure(codes: string[]) {
    if (!fetcher || !Array.isArray(codes)) return
    const now = Date.now()
    for (const raw of codes) {
      if (typeof raw !== 'string' || !raw.trim()) continue
      const code = normalizeCode(raw)
      if (!code) continue
      // 四重去重：已完成全量 basics 水合 / 已在窗 / 在飞行 / 冷却中。
      if (basics.value.get(code)?.basicsLoaded) continue
      if (pending.has(code) || inflight.has(code)) continue
      const until = cooldown.get(code)
      if (until != null && until > now) continue
      pending.add(code)
    }
    if (pending.size > 0) scheduleFlush()
  }

  function scheduleFlush() {
    if (flushTimer != null) return
    flushTimer = setTimeout(() => {
      flushTimer = null
      void flush()
    }, BATCH_MS)
  }

  async function flush() {
    if (!fetcher || pending.size === 0) return
    const batch = [...pending]
    pending.clear()
    batch.forEach((c) => inflight.add(c))
    try {
      const fetched = await fetcher(batch)
      put(
        (Array.isArray(fetched) ? fetched : []).map((row) => ({
          ...row,
          basicsLoaded: row.basicsLoaded ?? true,
        })),
      )
      // 取回仍未完成全量水合的按「查无此票」冷却，防渲染期反复 ensure 造成请求风暴。
      const missAt = Date.now() + COOLDOWN_MS
      for (const c of batch) if (!basics.value.get(c)?.basicsLoaded) cooldown.set(c, missAt)
    } catch {
      // 取数失败冷却 5min；不写 0 不写空名，缺失交 UI 显「名称未返回」。
      const retryAt = Date.now() + COOLDOWN_MS
      batch.forEach((c) => cooldown.set(c, retryAt))
    } finally {
      batch.forEach((c) => inflight.delete(c))
      // 飞行期间新来的继续成窗。
      if (pending.size > 0) scheduleFlush()
    }
  }

  /** UI 取显示名：hasName=false 时必须显「名称未返回」。 */
  function resolve(raw: string): SecurityResolved {
    const code = normalizeCode(raw)
    const name = code ? (basics.value.get(code)?.name ?? null) : null
    return { code, name: name ?? '', hasName: name != null && name !== '' }
  }

  function get(raw: string): SecurityBasic | undefined {
    return basics.value.get(normalizeCode(raw))
  }

  /** 启动时从 localStorage 恢复字典（main.ts 在 pinia 激活后调用一次）；坏存储净化而非崩溃。 */
  function hydrate() {
    if (hydrated) return
    hydrated = true
    try {
      const raw = localStorage.getItem(KEY)
      if (!raw) return
      const data: unknown = JSON.parse(raw)
      if (!Array.isArray(data)) return
      for (const entry of data) {
        if (!entry || typeof entry !== 'object') continue
        const e = entry as Record<string, unknown>
        if (typeof e.code !== 'string' || !e.code.trim()) continue
        const code = normalizeCode(e.code)
        if (!code) continue
        basics.value.set(code, {
          code,
          name: typeof e.name === 'string' && e.name ? e.name : null,
          market: typeof e.market === 'string' && e.market ? e.market : undefined,
          industry: typeof e.industry === 'string' && e.industry ? e.industry : undefined,
          st: typeof e.st === 'boolean' ? e.st : undefined,
          suspended: typeof e.suspended === 'boolean' ? e.suspended : undefined,
          peTtm: typeof e.peTtm === 'number' ? e.peTtm : null,
          pb: typeof e.pb === 'number' ? e.pb : null,
          circMv: typeof e.circMv === 'number' ? e.circMv : null,
          freeFloatMv: typeof e.freeFloatMv === 'number' ? e.freeFloatMv : null,
          totalMv: typeof e.totalMv === 'number' ? e.totalMv : null,
          basicsLoaded: typeof e.basicsLoaded === 'boolean' ? e.basicsLoaded : false,
          updatedAt: typeof e.updatedAt === 'number' ? e.updatedAt : 0,
        })
      }
      evictOverflow()
    } catch {
      // 损坏存储回空，不阻塞启动。
    }
  }

  return { basics, put, ensure, resolve, get, hydrate, registerBasicsFetcher, normalizeCode }
})
