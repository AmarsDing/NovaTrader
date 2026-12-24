#!/usr/bin/env bash
# 部署后冒烟（失败 exit 1）
set -euo pipefail
DEPLOY_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
[[ -f "$DEPLOY_DIR/env/.env" ]] && { set -a; source "$DEPLOY_DIR/env/.env"; set +a; }
# shellcheck source=_lib.sh
source "$(dirname "${BASH_SOURCE[0]}")/_lib.sh"

HTTP_PORT="${ADMIN_HTTP_PORT:-9420}"
WS_HINT="${ADMIN_WS_PORT:-9421}"
WEB_PORT="${WEB_PORT:-9410}"
NATS_HTTP="${NATS_HTTP_PORT:-8222}"
fail=0

ok() { echo "[smoke] ✓ $1"; }
bad() { echo "[smoke] ✗ $1"; fail=1; }

# 中间件为工作区共享栈（E:\teamwork\infra），容器名 teamwork-*
st=$(docker inspect --format '{{.State.Health.Status}}' teamwork-postgres 2>/dev/null || echo missing)
[[ "$st" == healthy ]] && ok "container teamwork-postgres" || bad "container teamwork-postgres ($st)"

st=$(docker inspect --format '{{.State.Health.Status}}' teamwork-redis 2>/dev/null || echo missing)
[[ "$st" == healthy ]] && ok "container teamwork-redis" || bad "container teamwork-redis ($st)"

st=$(docker inspect --format '{{.State.Health.Status}}' nt-app 2>/dev/null || echo missing)
[[ "$st" == healthy ]] && ok "container nt-app" || bad "container nt-app ($st)"

docker inspect --format '{{.State.Running}}' nt-pyworker 2>/dev/null | grep -qx true \
  && ok "container nt-pyworker running" || bad "container nt-pyworker"

docker inspect --format '{{.State.Running}}' nt-web 2>/dev/null | grep -qx true \
  && ok "container nt-web running" || bad "container nt-web"

curl -sf -m 5 "http://127.0.0.1:${NATS_HTTP}/healthz" >/dev/null \
  && ok "nats /healthz" || bad "nats /healthz"

curl -sf -m 8 "http://127.0.0.1:${HTTP_PORT}/healthz" >/dev/null \
  && ok "admin /healthz :${HTTP_PORT}" || bad "admin /healthz"

curl -sf -m 5 "http://127.0.0.1:${WEB_PORT}/" >/dev/null \
  && ok "web :${WEB_PORT}" || bad "web"

# 登录口令来自 .env 或首启生成的初始口令；在界面改过口令后两者都会失效，此时只提示、不判失败。
INIT_PW="${NT_DATA_ROOT:-/mnt/exdata/novatrader/data}/secrets/initial-admin-password"
export SMOKE_PW="${NT_ADMIN_PASSWORD:-}"
[[ -z "$SMOKE_PW" && -r "$INIT_PW" ]] && SMOKE_PW="$(cat "$INIT_PW")"
if [[ -z "$SMOKE_PW" ]]; then
  echo "[smoke] ⚠ 跳过登录检查：未设 NT_ADMIN_PASSWORD，也读不到 $INIT_PW（需要用 sudo 查看）"
else
  code=$(python3 -c 'import json,os;print(json.dumps({"user_name":"admin","password":os.environ["SMOKE_PW"]}))' \
    | curl -s -m 10 -o /dev/null -w '%{http_code}' -X POST "http://127.0.0.1:${HTTP_PORT}/api/v1/login" \
        -H 'Content-Type: application/json' --data-binary @- || true)
  case "$code" in
    200) ok "登录 admin" ;;
    401) echo "[smoke] ⚠ 登录 401：若已在界面改过口令属正常" ;;
    *) bad "登录接口异常（HTTP ${code:-000}，WS=${WS_HINT}）" ;;
  esac
fi

echo "[smoke] 宿主入口: HTTP :${HTTP_PORT}  WS :${WS_HINT}  Web :${WEB_PORT}"
[[ "$fail" == 0 ]] || exit 1
echo "[smoke] 失败项: 0"
