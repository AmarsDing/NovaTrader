// 运行期端点配置（D-03）。部署镜像启动时由 docker-entrypoint 按环境变量重写本文件；
// 开发/构建产物里保留空对象，前端会回退到构建期 VITE_DEFAULT_* 或历史默认端口。
/* global window */
window.__NT_ENDPOINT__ = window.__NT_ENDPOINT__ || {}
