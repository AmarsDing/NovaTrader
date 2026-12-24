#!/usr/bin/env bash
# NovaTrader 一键部署（幂等）。在目标机：cd <src>/deploy && bash scripts/deploy.sh
set -euo pipefail
DEPLOY_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
export SRC_DIR="$(cd "$DEPLOY_DIR/.." && pwd)"
cd "$DEPLOY_DIR"

[[ -f env/.env ]] || { echo "[deploy] 缺少 env/.env —— cp env/env.example env/.env 后填写"; exit 1; }
set -a; source env/.env; set +a

# shellcheck source=_lib.sh
source "$(dirname "${BASH_SOURCE[0]}")/_lib.sh"
# 子脚本继承 docker 包装（bash）
export -f docker 2>/dev/null || true
export SUDO_PASS="${SUDO_PASS:-}"

DC="docker compose"
COMPOSE_BASE=(-f compose/base.compose.yml --env-file env/.env)
COMPOSE_APP=(-f compose/base.compose.yml -f compose/app.compose.yml --env-file env/.env)

DATA="${NT_DATA_ROOT:-/mnt/exdata/novatrader/data}"
mkdir -p "$DATA"/{postgres,redis,nats,app-logs,secrets,backups}
chmod 700 "$DATA/secrets" "$DATA/backups" 2>/dev/null || true
mkdir -p /mnt/exdata/novatrader/pkg 2>/dev/null || true
# runtime 镜像用户 nt=10001；bind 挂载目录必须可写
chown -R 10001:10001 "$DATA/app-logs" "$DATA/secrets" "$DATA/backups" 2>/dev/null || \
  echo "${SUDO_PASS:?请先 export SUDO_PASS}" | sudo -S chown -R 10001:10001 "$DATA/app-logs" "$DATA/secrets" "$DATA/backups"

echo "== [1/6] 渲染配置 =="
bash scripts/render_config.sh

echo "== [2/6] 拉取基础镜像 =="
bash scripts/pull-images.sh

echo "== [3/6] 共享中间件校验 =="
# 中间件已上收为工作区共享栈（E:\teamwork\infra），本项目不再编排 postgres/redis/nats
for c in teamwork-postgres teamwork-redis teamwork-nats; do
  docker inspect "$c" >/dev/null 2>&1 || {
    echo "[deploy] ✗ 缺少共享中间件容器 $c"
    echo "[deploy]   先执行: cd E:/teamwork/infra && docker compose --env-file .env -f compose.yml up -d"
    exit 1
  }
done
docker network inspect teamwork >/dev/null 2>&1 || { echo "[deploy] ✗ 缺少 docker 网络 teamwork"; exit 1; }
docker network inspect nt-net >/dev/null 2>&1 || docker network create --subnet 10.181.0.0/24 nt-net >/dev/null

echo "== [4/6] 等待共享中间件健康 =="
for c in teamwork-postgres teamwork-redis; do
  for i in $(seq 1 60); do
    st=$(docker inspect --format '{{.State.Health.Status}}' "$c" 2>/dev/null || echo missing)
    [[ "$st" == healthy ]] && break
    [[ $i == 60 ]] && { echo "[deploy] ✗ $c 未健康 ($st)"; docker logs --tail 50 "$c"; exit 1; }
    sleep 3
  done
  echo "[deploy] $c healthy ✓"
done
for i in $(seq 1 40); do
  curl -sf -m 3 "http://127.0.0.1:${NATS_HTTP_PORT:-8222}/healthz" >/dev/null && break
  [[ $i == 40 ]] && { echo "[deploy] ✗ teamwork-nats 未就绪"; docker logs --tail 40 teamwork-nats; exit 1; }
  sleep 3
done
echo "[deploy] teamwork-nats ready ✓"

echo "== [5/6] 构建应用镜像并 up =="
bash scripts/build_image.sh
$DC "${COMPOSE_APP[@]}" up -d

for i in $(seq 1 60); do
  st=$(docker inspect --format '{{.State.Health.Status}}' nt-app 2>/dev/null || echo missing)
  [[ "$st" == healthy ]] && break
  [[ $i == 60 ]] && { echo "[deploy] ✗ nt-app 未健康"; docker logs --tail 80 nt-app; exit 1; }
  sleep 5
done
echo "[deploy] nt-app healthy ✓"

echo "== [6/6] 冒烟 =="
bash scripts/smoke.sh
echo "[deploy] 完成"
