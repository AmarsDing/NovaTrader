/**
 * 盘中情绪路径图 option 构建（纯函数，可单测；viz/NtEmotionPath.vue 的 option 唯一出处）：
 * 涨停/跌停/炸板三线 + 竞价截面散点标记 + 情绪阶段底色带（markArea）+ 富文本指标提示。
 * 色值全部来自入参 palette（脚本侧颜色唯一来源 theme/tokens.ts，PALETTE/useChartPalette 取）；
 * 本文件禁写任何颜色字面量（ui-literals 守护扫描 viz/）。
 */
import type { EChartsCoreOption } from 'echarts/core'
import type { EmotionPathPoint } from '@/api/market'
import { colorWithAlpha, type Palette } from '@/theme/tokens'
import { phaseName } from '@/utils/format'
import { formatMinute } from '@/utils/time'

export interface EmotionPathOptions {
  /** 在情绪阶段切换处画竖线并标出新阶段（作战中枢用；默认关，图形回归 golden 不变）。 */
  phaseMarks?: boolean
  /** 紧凑：去掉图例、收窄边距，给 160px 左右的小图用。 */
  compact?: boolean
}

function escapeHtml(raw: unknown): string {
  return String(raw ?? '')
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;')
}

/** 阶段切换点（竞价占位点不算）。与 view/deck-pulse.ts 的 phaseShifts 同口径，这里不反向依赖 view 层。 */
function shiftIndexes(points: EmotionPathPoint[]): { index: number; phase: string }[] {
  const out: { index: number; phase: string }[] = []
  let last = ''
  points.forEach((pt, index) => {
    if (pt.auction || !pt.phase) return
    if (last && pt.phase !== last) out.push({ index, phase: pt.phase })
    last = pt.phase
  })
  return out
}

function phaseBandColor(phase: string, p: Palette): string {
  switch (phase.toUpperCase()) {
    case 'ICE':
      return colorWithAlpha(p.down, 0.06)
    case 'RECOVER':
      return colorWithAlpha(p.info, 0.05)
    case 'WARM':
      return colorWithAlpha(p.accent, 0.05)
    case 'HOT':
      return colorWithAlpha(p.up, 0.06)
    case 'FADE':
      return colorWithAlpha(p.warn, 0.06)
    default:
      return colorWithAlpha(p.border1, 0.04)
  }
}

/** 将相邻同阶段的非竞价截面合并为连续区间，用于 subtle markArea 底色带。 */
function buildPhaseBands(points: EmotionPathPoint[], labels: string[], p: Palette) {
  const bands: Array<[{ xAxis: string; itemStyle: { color: string } }, { xAxis: string }]> = []
  let startIdx = -1
  let curPhase = ''

  const flush = (endIdx: number) => {
    if (startIdx >= 0 && endIdx > startIdx && curPhase) {
      bands.push([
        { xAxis: labels[startIdx]!, itemStyle: { color: phaseBandColor(curPhase, p) } },
        { xAxis: labels[endIdx]! },
      ])
    }
  }

  points.forEach((pt, idx) => {
    if (pt.auction || !pt.phase) return
    if (!curPhase) {
      startIdx = idx
      curPhase = pt.phase
    } else if (pt.phase !== curPhase) {
      flush(idx)
      startIdx = idx
      curPhase = pt.phase
    }
  })

  if (startIdx >= 0) {
    flush(points.length - 1)
  }
  return bands
}

function formatBrokenRate(rate: number | null | undefined): string {
  if (typeof rate !== 'number' || !Number.isFinite(rate)) return '—'
  const pct = Math.abs(rate) <= 1 ? rate * 100 : rate
  return `${pct.toFixed(1)}%`
}

export function buildEmotionPathOption(points: EmotionPathPoint[], p: Palette, opts: EmotionPathOptions = {}): EChartsCoreOption {
  const labels = points.map((pt) => formatMinute(pt.time) || pt.time)
  // 竞价截面（09:25 占位点）用 accent 散点单独标出——它是集合竞价的落锤读数，与盘中截面语义不同。
  const auctionDots = points
    .map((pt, i) => (pt.auction ? { coord: [labels[i]!, pt.up], value: pt.up } : null))
    .filter((d): d is { coord: [string, number]; value: number } => d !== null)
  const marks = opts.phaseMarks
    ? shiftIndexes(points).map((m) => ({
        xAxis: labels[m.index]!,
        label: { formatter: phaseName(m.phase), color: p.text2, fontSize: 10, position: 'end', distance: 2 },
      }))
    : []
  const phaseBands = buildPhaseBands(points, labels, p)

  const tooltipFormatter = (params: unknown): string => {
    const list = Array.isArray(params) ? params : [params]
    const first = list[0] as { dataIndex?: number } | undefined
    const idx = typeof first?.dataIndex === 'number' ? first.dataIndex : -1
    const pt = idx >= 0 ? points[idx] : undefined
    if (!pt) return ''

    const timeLabel = escapeHtml(labels[idx] || pt.time)
    const stageText = pt.phase ? escapeHtml(phaseName(pt.phase)) : '—'
    const tag = pt.auction ? ` · <span style="color:${p.accent}">集合竞价</span>` : ''
    const upText = typeof pt.up === 'number' && Number.isFinite(pt.up) ? String(pt.up) : '—'
    const downText = typeof pt.down === 'number' && Number.isFinite(pt.down) ? String(pt.down) : '—'
    const brokenText = typeof pt.broken === 'number' && Number.isFinite(pt.broken) ? String(pt.broken) : '—'
    const rateText = formatBrokenRate(pt.brokenRate)
    const heightText = typeof pt.maxHeight === 'number' && Number.isFinite(pt.maxHeight) ? `${pt.maxHeight}板` : '—'
    const coefText = typeof pt.scoreCoef === 'number' && Number.isFinite(pt.scoreCoef) ? pt.scoreCoef.toFixed(2) : '—'

    return [
      `<div style="font-weight:600;color:${p.text0};margin-bottom:4px">${timeLabel} · ${stageText}${tag}</div>`,
      `<div style="display:flex;justify-content:space-between;gap:12px"><span style="color:${p.up}">涨停</span><span style="color:${p.text0};font-weight:600">${upText}</span></div>`,
      `<div style="display:flex;justify-content:space-between;gap:12px"><span style="color:${p.down}">跌停</span><span style="color:${p.text0};font-weight:600">${downText}</span></div>`,
      `<div style="display:flex;justify-content:space-between;gap:12px"><span style="color:${p.warn}">炸板</span><span style="color:${p.text0};font-weight:600">${brokenText}</span></div>`,
      `<div style="display:flex;justify-content:space-between;gap:12px;margin-top:3px;padding-top:3px;border-top:1px solid ${p.border1}"><span style="color:${p.text2}">炸板率</span><span style="color:${p.text1}">${rateText}</span></div>`,
      `<div style="display:flex;justify-content:space-between;gap:12px"><span style="color:${p.text2}">最高连板</span><span style="color:${p.text1}">${heightText}</span></div>`,
      `<div style="display:flex;justify-content:space-between;gap:12px"><span style="color:${p.text2}">评分系数</span><span style="color:${p.accent};font-weight:600">${coefText}</span></div>`,
    ].join('')
  }

  return {
    color: [p.up, p.down, p.warn],
    grid: opts.compact ? { left: 34, right: 12, top: marks.length ? 18 : 10, bottom: 20 } : { left: 40, right: 14, top: 28, bottom: 24 },
    legend: {
      show: !opts.compact,
      top: 0,
      data: ['涨停', '跌停', '炸板'],
      textStyle: { color: p.text3, fontSize: 11 },
      itemWidth: 14,
      itemHeight: 8,
    },
    tooltip: {
      trigger: 'axis',
      formatter: tooltipFormatter,
    },
    xAxis: {
      type: 'category',
      data: labels,
      boundaryGap: false,
      axisLine: { lineStyle: { color: p.border1 } },
      axisTick: { show: false },
      axisLabel: { color: p.text3, fontSize: 10 },
    },
    yAxis: {
      type: 'value',
      minInterval: 1,
      splitLine: { lineStyle: { color: p.border1 } },
      axisLabel: { color: p.text3, fontSize: 10 },
    },
    series: [
      {
        name: '涨停',
        type: 'line',
        data: points.map((pt) => pt.up),
        symbol: 'none',
        lineStyle: { width: 1.6 },
        ...(marks.length
          ? { markLine: { silent: true, symbol: 'none', lineStyle: { color: p.border2, type: 'dashed', width: 1 }, data: marks } }
          : {}),
        ...(phaseBands.length
          ? { markArea: { silent: true, label: { show: false }, data: phaseBands } }
          : {}),
      },
      { name: '跌停', type: 'line', data: points.map((pt) => pt.down), symbol: 'none', lineStyle: { width: 1.6 } },
      { name: '炸板', type: 'line', data: points.map((pt) => pt.broken), symbol: 'none', lineStyle: { width: 1.2, type: 'dashed' } },
      {
        name: '竞价',
        type: 'scatter',
        data: auctionDots,
        symbolSize: 7,
        itemStyle: { color: p.accent },
        tooltip: { show: false },
        z: 3,
      },
    ],
  }
}
