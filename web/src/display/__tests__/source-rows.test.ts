/**
 * 数据源行归一（source-rows.ts）单测：
 * - PIT / 幸存者偏差关键修复：state === 'coverage_unknown' 必须映射为 'stale'（warn 色），严禁返回 'live'！
 * - 链路五态与网关节点四态口径回归锁死，缺失指标严格保持 null（没取到 ≠ 0）。
 */
import { describe, expect, it } from 'vitest'
import type { DataSource } from '@/api/datahub'
import { opsNodeStatus, SOURCE_STALE_MS, sourceStatus, toHealthRow, toOpsSourceRow } from '../source-rows'

function freshIso(offsetMs = 60_000): string {
  return new Date(Date.now() - offsetMs).toISOString()
}

describe('sourceStatus（数据源状态灯唯一事实层）', () => {
  it('PIT/幸存者偏差防线：coverage_unknown 即使 lastAt 新鲜也必须返回 stale，绝不返回 live', () => {
    expect(
      sourceStatus({
        enabled: true,
        status: 'coverage_unknown',
        lastAt: freshIso(10_000),
      }),
    ).toBe('stale')

    expect(
      sourceStatus({
        enabled: true,
        status: 'COVERAGE_UNKNOWN',
        lastAt: freshIso(1_000),
      }),
    ).toBe('stale')
  })

  it('half_open 恢复态返回 stale；disabled 返回 off；断路/错误返回 down', () => {
    expect(sourceStatus({ enabled: false, status: 'closed', lastAt: freshIso() })).toBe('off')
    expect(sourceStatus({ enabled: true, status: 'half_open', lastAt: freshIso() })).toBe('stale')
    expect(sourceStatus({ enabled: true, status: 'open', lastAt: freshIso() })).toBe('down')
    expect(sourceStatus({ enabled: true, status: 'unavailable', lastAt: freshIso() })).toBe('down')
    expect(sourceStatus({ enabled: true, status: 'upstream_down', lastAt: freshIso() })).toBe('down')
    expect(sourceStatus({ enabled: true, status: 'network_error', lastAt: freshIso() })).toBe('down')
  })

  it('closed 态按 SOURCE_STALE_MS 判定 live / stale，缺失或非法时间返回 stale', () => {
    expect(sourceStatus({ enabled: true, status: 'closed', lastAt: freshIso(60_000) })).toBe('live')
    expect(sourceStatus({ enabled: true, status: 'closed', lastAt: freshIso(SOURCE_STALE_MS + 60_000) })).toBe('stale')
    expect(sourceStatus({ enabled: true, status: 'closed', lastAt: '' })).toBe('stale')
    expect(sourceStatus({ enabled: true, status: 'closed', lastAt: 'invalid-date' })).toBe('stale')
  })
})

describe('toHealthRow & opsNodeStatus', () => {
  it('toHealthRow 将 coverage_unknown 归一为 stale 并保留 null 指标（没取到 ≠ 0）', () => {
    const src: DataSource = {
      id: 'daily_bar:akshare',
      name: 'akshare',
      kind: 'daily_bar',
      enabled: true,
      status: 'coverage_unknown',
      detail: '补源返回记录不等于历史全市场覆盖率',
      lastAt: freshIso(5_000),
      lastFailureAt: '',
      lastError: '',
      successRate: null,
      latencyMs: null,
      consecutiveFailures: null,
      successCount: null,
      failureCount: null,
    }
    const row = toHealthRow(src)
    expect(row.status).toBe('stale')
    expect(row.dotLabel).toBe('akshare · 陈旧')
    expect(row.successRate).toBeNull()
    expect(row.latencyMs).toBeNull()
  })

  it('opsNodeStatus 将 warn / half_open / coverage_unknown 映射为 stale「部分降级」', () => {
    expect(opsNodeStatus('warn')).toEqual({ dot: 'stale', text: '部分降级' })
    expect(opsNodeStatus('coverage_unknown')).toEqual({ dot: 'stale', text: '部分降级' })
    expect(opsNodeStatus('half_open')).toEqual({ dot: 'stale', text: '部分降级' })
    expect(opsNodeStatus('ok')).toEqual({ dot: 'live', text: '在线' })
    expect(opsNodeStatus('unknown')).toEqual({ dot: 'off', text: '未知' })
    expect(opsNodeStatus('down')).toEqual({ dot: 'down', text: '中断' })

    const opsRow = toOpsSourceRow({ name: 'cz', status: 'coverage_unknown', detail: '覆盖率未证实' })
    expect(opsRow.status).toBe('stale')
    expect(opsRow.statusText).toBe('部分降级')
    expect(opsRow.rawStatus).toBe('coverage_unknown')
  })
})
