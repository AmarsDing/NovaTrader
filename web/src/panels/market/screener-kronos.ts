import { onBeforeUnmount, shallowRef } from 'vue'
import { serverNow } from '@/utils/server-clock'
import { formatDate, formatDateTime, parseTime } from '@/utils/time'
import { isTradingDay, nextTradingDay } from '@/utils/trade-calendar'

interface ResearchSession {
  asOf: string
  target: string
  paths: number
  generated: number
  expires: number
  up: ReadonlyMap<string, number>
  detail: string
}

export function parseResearchSession(raw: unknown, now: number): ResearchSession | null {
  if (!raw || typeof raw !== 'object') return null
  const { asOf, target, generatedAt, paths, lookback, up } = raw as Record<string, unknown>
  if (
    typeof asOf !== 'string' || !/^\d{4}-\d{2}-\d{2}$/.test(asOf) || formatDate(asOf) !== asOf ||
    !isTradingDay(asOf) || typeof target !== 'string' || target !== nextTradingDay(asOf) ||
    typeof generatedAt !== 'string' || !/T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})$/.test(generatedAt) ||
    paths !== 30 || lookback !== 64 || !up || typeof up !== 'object' || Array.isArray(up)
  ) return null

  const generated = parseTime(generatedAt)?.getTime()
  const close = parseTime(`${asOf} 15:00`)?.getTime()
  const expires = parseTime(`${target} 09:30`)?.getTime()
  if (!generated || !close || !expires || !(close <= generated && generated <= now && now < expires)) return null

  const counts = new Map<string, number>()
  for (const [symbol, n] of Object.entries(up)) {
    if (/^\d{6}\.(SH|SZ|BJ)$/.test(symbol) && Number.isInteger(n) && n >= 0 && n <= paths) counts.set(symbol, n)
  }
  if (!counts.size) return null
  const detail = `Kronos-mini · ${asOf} 收盘 → ${target} · ${lookback} 根日线 · ${paths} 路径 · 上海时间 ${formatDateTime(generated)} 生成 · 仅研究`
  return { asOf, target, paths, generated, expires, up: counts, detail }
}

/** 只读展示值。截面独立于行情、风控及交易请求，不向候选池追加标的。 */
export function useScreenerResearch() {
  const session = shallowRef<ResearchSession | null>(null)
  let timer: ReturnType<typeof setTimeout> | undefined

  function checkExpiry() {
    clearTimeout(timer)
    const current = session.value
    if (!current) return
    const now = serverNow()
    if (now < current.generated || now >= current.expires) session.value = null
    else timer = setTimeout(checkExpiry, Math.min(current.expires - now, 60_000))
  }

  async function refresh(signal: AbortSignal) {
    let next: ResearchSession | null = null
    try {
      const response = await fetch('/research/kronos.json', {
        cache: 'no-store',
        signal: AbortSignal.any([signal, AbortSignal.timeout(3500)]),
      })
      if (response.ok) next = parseResearchSession(await response.json(), serverNow())
    } catch {
      // 可选静态文件缺失、超时或返回 SPA 页面时继续使用在线因子。
    }
    if (signal.aborted) return
    session.value = next
    checkExpiry()
  }

  function probability(symbol: string) {
    const current = session.value
    if (!current) return null
    const now = serverNow()
    if (now < current.generated || now >= current.expires) return null
    const n = current.up.get(symbol)
    return n === undefined ? null : (n * 100) / current.paths
  }

  document.addEventListener('visibilitychange', checkExpiry)
  onBeforeUnmount(() => {
    clearTimeout(timer)
    document.removeEventListener('visibilitychange', checkExpiry)
  })
  return { session, refresh, probability }
}
