#!/usr/bin/env bash
set +e
: "${SUDO_PASS:?请先 export SUDO_PASS（部署机 sudo 口令，不写进仓库）}"; export SUDO_PASS
source /home/dingsheng/novatrader/src/deploy/scripts/_lib.sh

echo "== rebuild status =="
tail -50 /tmp/nt-rebuild-admin.log 2>/dev/null
pgrep -af 'go build|remote-rebuild|docker build' | head -10 || true

collect() {
  local domain="$1" timeout="${2:-120}" body="${3:-{}}"
  echo "---- collect $domain (timeout=${timeout}s) ----"
  # 令牌从容器自己的环境里取，不经过宿主机命令行；没配时发空头，单机默认照样放行。
  docker exec nt-app sh -c 'wget -qO- -T "$1" \
    --header="Content-Type: application/json" \
    --header="X-Internal-Token: ${NT_INTERNAL_TOKEN:-}" \
    --post-data="$2" \
    "http://127.0.0.1:2011/v1/datahub/collect/$3"' _ "$timeout" "$body" "$domain" 2>&1 | head -c 400
  echo
}

# 先短任务；security 最长
collect limit_pool 60
collect hot_rank 60
collect macro 90
collect overseas 90
collect security 180
collect snapshot 120
collect daily_bar 120 '{"date":"2026-10-28"}'

echo DONE
