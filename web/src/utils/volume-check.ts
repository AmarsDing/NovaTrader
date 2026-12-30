import type { Bar } from '@/api/market'
import { formatDate, shanghaiParts } from '@/utils/time'

const shares = (n: number | null) => n == null ? '—' : n.toLocaleString('zh-CN') + ' 股'
const known = (n: number | null | undefined): n is number => n != null && Number.isFinite(n) && n >= 0

/** 只比较末个上海交易日的常规分钟，不跨日补数，不用盘中部分数据判断全日。 */
export function compareMinuteVolume(bars: Bar[], days: Bar[]) {
  const day = formatDate(bars.at(-1)?.time)
  if (!day) return null
  const daily = days.find(b => formatDate(b.time) === day)
  const slots = new Set<number>()
  let volume = 0
  let amount = 0
  let hasShares = true
  let hasAmount = true
  let invalid = false
  for (const bar of bars) {
    if (formatDate(bar.time) !== day) continue
    const time = shanghaiParts(bar.time)
    if (!time) continue
    const minute = time.hour * 60 + time.minute
    if (!(minute >= 570 && minute < 690 || minute >= 780 && minute < 900)) continue
    if (time.second !== 0 || slots.has(minute)) {
      invalid = true
      continue
    }
    slots.add(minute)
    if (known(bar.volume)) volume += bar.volume
    else hasShares = false
    if (known(bar.amount)) amount += bar.amount
    else hasAmount = false
  }
  if (!slots.size) return null
  const count = slots.size
  const dailyVolume = known(daily?.volume) ? daily.volume : null
  const volumeText = hasShares && !invalid ? shares(volume) : '—'
  const result = (message: string, warning = false) => ({ day, count, volumeText, dailyText: shares(dailyVolume), message, warning })
  if (invalid) return result('分钟时间异常', true)
  if (!daily) return result('暂无同日日线')
  if (count !== 240) return result(`缺 ${240 - count} 根分钟线`, true)
  if (!hasShares || dailyVolume == null) return result('成交量不完整', true)
  if (dailyVolume !== volume) return result(`量差 ${shares(Math.abs(volume - dailyVolume))}`, true)
  if (!hasAmount || !known(daily.amount)) return result('量一致，成交额不完整', true)
  const cents = Math.abs(Math.round(amount * 100) - Math.round(daily.amount * 100))
  if (cents) return result(`量一致，额差 ${(cents / 100).toLocaleString('zh-CN', { minimumFractionDigits: 2 })} 元`, true)
  return result('量额一致')
}
