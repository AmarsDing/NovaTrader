import { configDefaults, defineConfig } from 'vitest/config'
import vue from '@vitejs/plugin-vue'
import { visualizer } from 'rollup-plugin-visualizer'
import path from 'path'
import { fileURLToPath } from 'url'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const analyze = process.env.ANALYZE === '1'

// https://vite.dev/config/
export default defineConfig({
  plugins: [
    vue(),
    // npm run analyze → 产物体积报告（treemap），输出到 web/bundle-stats.html（不进 dist）
    ...(analyze ? [visualizer({ filename: 'bundle-stats.html', template: 'treemap', gzipSize: true, brotliSize: true })] : []),
  ],
  clearScreen: false,
  envPrefix: ['VITE_', 'TAURI_'],
  server: {
    // 统一号段 9410-9450：容器 Web 9410 / 本地 Dev 9411
    host: '127.0.0.1',
    port: 9411,
    strictPort: true,
  },
  build: {
    rollupOptions: {
      input: {
        main: path.resolve(__dirname, 'index.html'),
        popout: path.resolve(__dirname, 'popout.html'),
      },
      output: {
        // 重依赖各自独立块，便于缓存与体积审计（D-11）。
        // 使用 Rolldown 的 codeSplitting（替代已弃用的 advancedChunks），
        // zrender 与 echarts 按子包拆块，避免单块突破 500 kB 告警线。
        codeSplitting: {
          groups: [
            { name: 'zrender', test: /[\\/]node_modules[\\/]zrender[\\/]/ },
            { name: 'echarts-charts', test: /[\\/]node_modules[\\/]echarts[\\/]lib[\\/]chart[\\/]/ },
            { name: 'echarts-components', test: /[\\/]node_modules[\\/]echarts[\\/]lib[\\/]component[\\/]/ },
            { name: 'echarts-core', test: /[\\/]node_modules[\\/]echarts[\\/]/ },
            { name: 'dockview', test: /[\\/]node_modules[\\/]dockview/ },
            { name: 'lwc', test: /[\\/]node_modules[\\/]lightweight-charts[\\/]/ },
            { name: 'vue-vendor', test: /[\\/]node_modules[\\/](@vue|vue|vue-router|pinia)[\\/]/ },
            { name: 'vendor', test: /[\\/]node_modules[\\/]/ },
          ],
        },
      },
    },
  },
  resolve: {
    alias: {
      '@': path.resolve(__dirname, 'src'),
    },
  },
  test: {
    environment: 'jsdom',
    /* graphics/ 是 Playwright 图形回归（P2-12），它的 *.spec.ts 归 playwright 跑，vitest 不能捡；
     * 在默认排除数组上追加，不整体替换（丢了 cypress/config 文件等默认项会误捡别的目录） */
    exclude: [...configDefaults.exclude, 'graphics/**'],
  },
})
