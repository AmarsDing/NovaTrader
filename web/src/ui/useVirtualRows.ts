/**
 * useVirtualRows：固定行高虚拟滚动窗口计算（NtTable v2/W1-T3 配套，自研实现，零第三方库）。
 *
 * 纯计算部分（windowRange）与框架解耦可单测；响应式部分负责 scroll/resize 监听、
 * 动态密度重测（remeasure）与编程式滚动定位（scrollToIndex）。
 */
import { computed, onBeforeUnmount, ref, watch, type ComputedRef, type Ref } from 'vue'

export interface VirtualWindow {
  /** 首个渲染行（含 overscan）。 */
  start: number
  /** 末尾渲染行（不含，含 overscan）。 */
  end: number
  /** 上撑高 px（= start × rowHeight）。 */
  padTop: number
  /** 下撑高 px（= (total − end) × rowHeight）。 */
  padBottom: number
}

/** 可视窗口纯计算：scrollTop/viewportH → [start, end)。行高 ≤0 或总行数 ≤0 时退化为空窗。 */
export function windowRange(
  scrollTop: number,
  viewportH: number,
  total: number,
  rowHeight: number,
  overscan = 6,
): { start: number; end: number } {
  if (total <= 0 || rowHeight <= 0) return { start: 0, end: 0 }
  // 越界滚动（数据骤减后残留的大 scrollTop）收拢到末页窗口，不允许空渲染。
  const maxScroll = Math.max(0, total * rowHeight - viewportH)
  const st = Math.min(Math.max(0, scrollTop), maxScroll)
  const first = Math.max(0, Math.floor(st / rowHeight) - overscan)
  const last = Math.min(total, Math.ceil((st + viewportH) / rowHeight) + overscan)
  return { start: Math.min(first, last), end: last }
}

/**
 * 响应式虚拟窗口。viewportRef 是滚动容器；rowHeight 为 px（消费方负责与真实行高一致，
 * NtTable 会在未显式传入时实测首行兜底）。非 virtual 表格零监听开销。
 */
export function useVirtualRows(opts: {
  /** 只有 enabled 时才挂监听；非虚拟表格零开销（enabled 恒 false）。 */
  enabled: Ref<boolean>
  total: Ref<number>
  rowHeight: Ref<number>
  viewportRef: Ref<HTMLElement | null>
  onViewportResize?: () => void
  overscan?: number
}): {
  window: ComputedRef<VirtualWindow>
  onScroll: (e: Event) => void
  viewportH: Ref<number>
  remeasure: () => void
  scrollToIndex: (index: number, align?: 'auto' | 'start' | 'center' | 'end') => void
} {
  const overscan = opts.overscan ?? 6
  const scrollTop = ref(0)
  const viewportH = ref(0)
  let ro: ResizeObserver | null = null

  function measure() {
    const el = opts.viewportRef.value
    viewportH.value = el?.clientHeight ?? 0
    if (el) {
      const maxScroll = Math.max(0, opts.total.value * opts.rowHeight.value - viewportH.value)
      if (scrollTop.value > maxScroll) {
        scrollTop.value = maxScroll
      }
    }
  }

  function onScroll(e: Event) {
    scrollTop.value = (e.target as HTMLElement).scrollTop
  }

  function scrollToIndex(index: number, align: 'auto' | 'start' | 'center' | 'end' = 'auto') {
    const total = opts.total.value
    const rh = opts.rowHeight.value
    if (total <= 0 || rh <= 0) return
    const clamped = Math.max(0, Math.min(total - 1, Math.floor(index)))
    const el = opts.viewportRef.value
    const vh = el?.clientHeight || viewportH.value || rh * 10
    const rowTop = clamped * rh
    const rowBot = rowTop + rh
    const curTop = el ? el.scrollTop : scrollTop.value
    let nextTop = curTop

    if (align === 'start') {
      nextTop = rowTop
    } else if (align === 'center') {
      nextTop = rowTop - Math.max(0, (vh - rh) / 2)
    } else if (align === 'end') {
      nextTop = rowBot - vh
    } else {
      if (rowTop < curTop) nextTop = rowTop
      else if (rowBot > curTop + vh) nextTop = rowBot - vh
    }

    const maxScroll = Math.max(0, total * rh - vh)
    const finalTop = Math.round(Math.min(maxScroll, Math.max(0, nextTop)))
    scrollTop.value = finalTop
    if (el) el.scrollTop = finalTop
  }

  function teardown() {
    ro?.disconnect()
    ro = null
  }

  // enabled 翻正后等 DOM 落位再量；容器或行高变更时重测防密度切换失配。
  watch(
    [opts.enabled, opts.viewportRef],
    ([on, el]) => {
      teardown()
      if (!on || !el) return
      measure()
      if (typeof ResizeObserver !== 'undefined') {
        ro = new ResizeObserver(() => {
          measure()
          opts.onViewportResize?.()
        })
        ro.observe(el)
      }
    },
    { immediate: true, flush: 'post' },
  )

  watch(opts.rowHeight, () => {
    if (opts.enabled.value) measure()
  })

  onBeforeUnmount(teardown)

  const window = computed<VirtualWindow>(() => {
    const { start, end } = windowRange(scrollTop.value, viewportH.value, opts.total.value, opts.rowHeight.value, overscan)
    return {
      start,
      end,
      padTop: start * opts.rowHeight.value,
      padBottom: (opts.total.value - end) * opts.rowHeight.value,
    }
  })

  return { window, onScroll, viewportH, remeasure: measure, scrollToIndex }
}
