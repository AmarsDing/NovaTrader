#!/bin/sh
# 运行期端点注入（D-03）：容器启动时把环境变量写成 /config.js，
# 前端（web/src/utils/endpoint.ts）优先读 window.__NT_ENDPOINT__。
# 这样即使构建期 VITE_DEFAULT_* 丢失/构建环境不一致，部署版首屏也不会连错端口。
set -eu

HOST="${NT_DEFAULT_HOST:-127.0.0.1}"
HTTP_PORT="${NT_DEFAULT_HTTP_PORT:-2001}"
WS_PORT="${NT_DEFAULT_WS_PORT:-2003}"

# 值会原样写进页面脚本，只允许主机名与 IP 用到的字符
case "$HOST" in *[!A-Za-z0-9.:_-]*|'') HOST=127.0.0.1 ;; esac
case "$HTTP_PORT" in *[!0-9]*|'') HTTP_PORT=2001 ;; esac
case "$WS_PORT" in *[!0-9]*|'') WS_PORT=2003 ;; esac

cat > /usr/share/nginx/html/config.js <<EOF
window.__NT_ENDPOINT__ = {
  host: "${HOST}",
  httpPort: ${HTTP_PORT},
  wsPort: ${WS_PORT}
}
EOF

echo "nt-web endpoint: ${HOST}:${HTTP_PORT} ws ${WS_PORT}"
