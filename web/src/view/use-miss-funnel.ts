/**
 * 漏斗历史取数。NtMissFunnelHistory 改成纯 props 组件后，两个调用页都没补取数，
 * 图从那以后一直是空的，还写着「没有候选漏斗数据」。取数收在这里，两处共用。
 */
import { getCurrentScope, onScopeDispose, ref } from 'vue'
import { getMissFunnel, type MissFunnelDayItem } from '@/api/strategy'
import { withOfflineSettlement } from '@/utils/offline-guard'

export function useMissFunnel(days: number) {
  const items = ref<MissFunnelDayItem[]>([])
  const loading = ref(true)
  const error = ref('')
  let disposed = false
  if (getCurrentScope()) onScopeDispose(() => { disposed = true })

  async function load() {
    loading.value = true
    const res = await withOfflineSettlement(() => getMissFunnel(days))
    if (disposed) return
    loading.value = false
    if (res.ok) {
      items.value = res.data
      error.value = ''
    } else {
      error.value = res.reason || '漏斗历史没取到'
    }
  }
  load().catch(() => {
    loading.value = false
    error.value = '漏斗历史没取到'
  })
  return { items, loading, error, load }
}
