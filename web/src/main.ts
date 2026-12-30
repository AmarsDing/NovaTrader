/**
 * 应用入口。
 * 顺序约定：先创建并激活 Pinia，再 hydrate 会话——store 门面在激活前不可调用。
 */
import { createPinia, setActivePinia } from 'pinia'
import { createApp, watch } from 'vue'
import App from './App.vue'
import { router } from './router'
import { setUnauthorizedHandler } from '@/api/http'
import { getIndexSnapshot } from '@/api/indexSnapshot'
import { timeline } from '@/api/intel'
import { fetchSecurityBasics } from '@/api/market'
import { getSignalEvents } from '@/api/strategy'
import { useAlertsStore } from '@/stores/alerts'
import { useAuthStore } from '@/stores/auth'
import { useClockStore } from '@/stores/clock'
import { useF10Store } from '@/stores/f10'
import { useSecurityStore } from '@/stores/security'
import { useSettingsStore } from '@/stores/settings'
import { useSymbolStore } from '@/stores/symbol'
import { registerShellBridge } from '@/ui/shell-bridge'
import { withOfflineSettlement } from '@/utils/offline-guard'
import { refreshProduct } from '@/utils/product'
import { startServerClock, stopServerClock } from '@/utils/server-clock'
import { primeQuietFromServer } from '@/utils/alert-quiet-server'

import './style/global.css'

const pinia = createPinia()
setActivePinia(pinia)

const app = createApp(App)
app.use(pinia)
app.use(router)

useSettingsStore().init()
// §6.2 名称字典：启动即恢复本地缓存并注册批量取数器，彻底消除冷启动驾驶舱「名称未返回」。
const securityStore = useSecurityStore()
securityStore.hydrate()
securityStore.registerBasicsFetcher(fetchSecurityBasics)

// 注册全局基础 shell-bridge（ui/ 与 display/ 零 store/api 耦合契约；WorkbenchView 挂载后升级模式感知路由）。
const clockStore = useClockStore()
const alertsStore = useAlertsStore()
const symbolStore = useSymbolStore()
const f10Store = useF10Store()

registerShellBridge({
  getNowMs: () => clockStore.now,
  getToasts: () => alertsStore.toasts,
  pushToast: (kind, title, body, meta) => alertsStore.pushToast(kind, title, body, meta),
  dismissToast: (id) => alertsStore.dismissToast(id),
  resolveSymbol: (code) => {
    const res = securityStore.resolve(code)
    const basic = securityStore.get(code)
    return {
      code: res.code,
      name: res.name,
      hasName: res.hasName,
      board: basic?.market,
      industry: basic?.industry,
      peTtm: basic?.peTtm,
      pb: basic?.pb,
      circMv: basic?.circMv,
      totalMv: basic?.totalMv,
      isSt: basic?.st,
    }
  },
  ensureSymbols: (codes) => securityStore.ensure(codes),
  openSymbol: (code, opts) => {
    if (opts?.f10) {
      f10Store.openFor(code)
      return
    }
    symbolStore.setSymbol(code, opts?.source ?? 'SymbolName')
  },
  fetchSymbolHoverContext: async (code) => {
    const settled = await withOfflineSettlement(() => timeline(code))
    if (!settled.ok) return null
    return {
      announcements: settled.data.items
        .filter((it) => it.kind === 'announcement')
        .slice(0, 2)
        .map((it) => ({
          title: it.title,
          time: it.time,
          kind: it.kind,
          id: it.id,
          source: it.source,
          url: it.url,
        })),
    }
  },
  fetchIndexSnapshot: () => getIndexSnapshot(),
  fetchSignalEvents: (signalId) => getSignalEvents(signalId),
})

const auth = useAuthStore()

setUnauthorizedHandler(() => {
  void auth.clear()
  if (router.currentRoute.value.path !== '/login') void router.push('/login')
})

async function bootstrap() {
  await auth.hydrate()
  const hasRemoteSession = () => Boolean(auth.token && !auth.token.startsWith('local-'))
  // 未登录和本地预览不请求需鉴权的时钟、配置及能力接口。
  if (hasRemoteSession()) await refreshProduct()
  watch(hasRemoteSession, (connected) => {
    if (!connected) return stopServerClock()
    startServerClock()
    void primeQuietFromServer()
  }, { immediate: true })
  app.mount('#app')
}

void bootstrap()
