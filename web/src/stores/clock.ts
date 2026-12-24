/**
 * 全局共享秒级时钟 Store（单一定时器，杜绝多面板重复 setInterval）。
 *
 * - 读数走 @/utils/server-clock 的 serverNow()，与服务端校准时钟口径一致；
 * - 全站仅维护一个 1s 定时器；多个组件共同读取 clock.now 零额外开销；
 * - 绑定 Pinia effectScope 的 onScopeDispose 自动清理定时器与页面可见性监听。
 */
import { defineStore } from 'pinia'
import { computed, onScopeDispose, ref } from 'vue'
import { serverNow } from '@/utils/server-clock'

const DEFAULT_INTERVAL_MS = 1000

export const useClockStore = defineStore('clock', () => {
  const now = ref<number>(serverNow())
  const running = ref(false)

  let timer: ReturnType<typeof setInterval> | null = null
  let visibilityHandler: (() => void) | null = null

  const nowDate = computed(() => new Date(now.value))

  function tick(): number {
    const ts = serverNow()
    now.value = ts
    return ts
  }

  function start(intervalMs = DEFAULT_INTERVAL_MS): void {
    if (timer !== null) return
    const ms = Number.isFinite(intervalMs) && intervalMs > 0 ? intervalMs : DEFAULT_INTERVAL_MS
    tick()
    running.value = true
    timer = setInterval(() => {
      tick()
    }, ms)
    if (typeof document !== 'undefined' && !visibilityHandler) {
      visibilityHandler = () => {
        if (!document.hidden) tick()
      }
      document.addEventListener('visibilitychange', visibilityHandler)
    }
  }

  function stop(): void {
    if (timer !== null) {
      clearInterval(timer)
      timer = null
    }
    if (typeof document !== 'undefined' && visibilityHandler) {
      document.removeEventListener('visibilitychange', visibilityHandler)
      visibilityHandler = null
    }
    running.value = false
  }

  // 默认随 store 激活启动，Pinia / effectScope 销毁时自动释放。
  start()
  onScopeDispose(stop)

  return {
    now,
    nowDate,
    running,
    tick,
    start,
    stop,
  }
})
