<script setup lang="ts">
/**
 * 应用壳：工作台自带 chrome，登录页自带 BlankLayout。
 * 全局覆盖全部路由（含 /login 与 /monitor）的桌面护栏：
 * - 抑制浏览器原生 contextmenu（放行输入框与选中文本复制，AGENTS.md §6 #18）；
 * - Tauri 桌面壳中拦截 WebView2 破坏性默认热键（F5 / Ctrl+R / Ctrl+P / Alt+Left / Alt+Right）。
 */
import { onBeforeUnmount, onMounted } from 'vue'
import { attachDesktopWindowGuardrails } from '@/workspace/shortcuts'

let stopGuardrails: (() => void) | undefined

onMounted(() => {
  stopGuardrails = attachDesktopWindowGuardrails(window)
})

onBeforeUnmount(() => {
  stopGuardrails?.()
})
</script>

<template>
  <router-view />
</template>
