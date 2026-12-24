/**
 * 服务端未读基线同步桥（隔离 alerts ↔ notify 模块环）：
 * - alerts.refresh() 通过 publishUnreadBaseline 广播权威未读数；
 * - notify store 初始化时通过 registerUnreadBaseline 登记接收回调；
 * - 不调用 getActivePinia()，避免仅用 setActivePinia() 的组件单测触发 Vue Symbol(pinia) 注入警告。
 */
let unreadHandler: ((n: number) => void) | null = null

export function publishUnreadBaseline(n: number): void {
  unreadHandler?.(n)
}

export function registerUnreadBaseline(fn: (n: number) => void): void {
  unreadHandler = fn
}
