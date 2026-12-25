/** 时间衰减扇形图的 ECharts 配置：中线为历史平均的累计超额，阴影为 50% / 80% 区间，实线为实际走势。 */
import type { EChartsCoreOption } from 'echarts/core'
import type { ImpactCurve } from '@/api/impact'
import { colorWithAlpha, type Palette } from '@/theme/tokens'
import { fmtBp } from './impact-text'

export function decayFanOption(curve: ImpactCurve, p: Palette): EChartsCoreOption | null {
  const actual = curve.actual.filter((a) => a.bp !== null)
  if (!curve.points.length && !actual.length) return null
  const pts = curve.points.length ? [{ day: 0, mean: 0, lo50: 0, hi50: 0, lo80: 0, hi80: 0 }, ...curve.points] : []
  const series: Record<string, unknown>[] = []
  const band = (id: string, lo: 'lo50' | 'lo80', hi: 'hi50' | 'hi80', alpha: number) => {
    // 区间用「下沿 + 宽度」堆叠。下沿多为负数，必须 stackStrategy: 'all'，否则正负分开堆，阴影会错位。
    const common = { type: 'line', stack: id, stackStrategy: 'all', symbol: 'none', silent: true, lineStyle: { opacity: 0 }, tooltip: { show: false } }
    series.push(
      { ...common, id: `${id}-lo`, data: pts.map((x) => [x.day, x[lo]]) },
      { ...common, id: `${id}-w`, data: pts.map((x) => [x.day, x[hi] - x[lo]]), areaStyle: { color: colorWithAlpha(p.accent, alpha) } },
    )
  }
  if (pts.length) {
    band('b80', 'lo80', 'hi80', 0.12)
    band('b50', 'lo50', 'hi50', 0.18)
    series.push({
      id: 'mean',
      name: '历史平均',
      type: 'line',
      symbol: 'none',
      data: pts.map((x) => [x.day, x.mean]),
      lineStyle: { color: p.accent, width: 2, type: 'dashed' },
      itemStyle: { color: p.accent },
    })
  }
  const now = curve.nowDay
  series.push({
    id: 'actual',
    name: '实际走势',
    type: 'line',
    symbol: 'circle',
    symbolSize: 5,
    connectNulls: false,
    data: [[0, 0], ...curve.actual.map((a) => [a.day, a.bp])],
    lineStyle: { color: p.text0, width: 2 },
    itemStyle: { color: p.text0 },
    markLine:
      now !== null && now <= curve.horizon
        ? {
            symbol: 'none',
            silent: true,
            animation: false,
            lineStyle: { color: p.text2, type: 'solid', width: 1 },
            label: { formatter: '现在', color: p.text1, position: 'insideEndTop' },
            data: [{ xAxis: Math.max(0, now) }],
          }
        : undefined,
  })
  return {
    grid: { left: 8, right: 16, top: 28, bottom: 24, containLabel: true },
    legend: { top: 0, right: 0, itemWidth: 14, itemHeight: 2, textStyle: { color: p.text1, fontSize: 11 }, data: pts.length ? ['历史平均', '实际走势'] : ['实际走势'] },
    tooltip: { trigger: 'axis', valueFormatter: (v: unknown) => (typeof v === 'number' ? (fmtBp(v) ?? '—') : '—') },
    xAxis: {
      type: 'value',
      min: 0,
      max: curve.horizon,
      interval: 5,
      name: '交易日',
      nameLocation: 'end',
      nameTextStyle: { color: p.text2, fontSize: 11, align: 'right', verticalAlign: 'top', padding: [8, 0, 0, 0] },
      axisLabel: { color: p.text2, fontSize: 11 },
      axisLine: { lineStyle: { color: p.border1 } },
      splitLine: { show: false },
    },
    yAxis: {
      type: 'value',
      axisLabel: { color: p.text2, fontSize: 11, formatter: (v: number) => (v > 0 ? `+${v}` : `${v}`) },
      splitLine: { lineStyle: { color: colorWithAlpha(p.border1, 0.5) } },
    },
    series,
  }
}
