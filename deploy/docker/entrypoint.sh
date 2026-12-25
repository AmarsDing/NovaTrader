#!/bin/sh
# NovaTrader 统一运行入口：支持按故障域拆组运行（NT_SERVICE_GROUP=all|market|core|ai）。
# 生产加固：
#   1) 故障隔离：通过 prod-isolated.compose.yml 将核心交易风控（core）、行情采集（market）、
#      投研回测通知（ai）分容器部署，非核心进程异常绝不拖挂 trade/risk；
#   2) 日志轮转：全部服务直出 stdout/stderr（各 Kratos 进程已自带 service.name 字段），
#      由 Docker json-file 驱动（max-size/max-file）统一轮转，消除日志文件无限膨胀风险；
#   3) 迁移门闩：datahub 建库/pgvector 迁移未就绪直接 fail-fast 退出，不再静默忽略；
#   4) 真实 PID 追踪：直接后台拉起二进制（不经管道包装），SIGTERM 精准送达每个子进程，
#      任一子进程异常退出以非零状态码（1）退出，交由编排层感知重启。
set -eu
CONF="${NT_CONF:-/app/configs}"
GROUP="${NT_SERVICE_GROUP:-all}"
NT_INTERNAL_TOKEN="${NT_INTERNAL_TOKEN:-}"

# 分容器部署时服务之间要跨容器访问，内部端口必须对容器网络开放；同容器（all）保持回环。
# 开放之后靠 NT_INTERNAL_TOKEN 区分自己人：各服务校验它，没有它会拒绝在回环以外监听。
if [ "$GROUP" != "all" ]; then
  if [ "${#NT_INTERNAL_TOKEN}" -lt 32 ]; then
    echo "[entrypoint] 分容器部署必须设置 NT_INTERNAL_TOKEN（至少 32 个字符，三个容器同一个值；生成：openssl rand -hex 32）" >&2
    exit 1
  fi
  RUN_CONF="$(mktemp -d)"
  cp -R "$CONF/." "$RUN_CONF/"
  sed -i -E 's/^([[:space:]]+addr:[[:space:]]*)127\.0\.0\.1:(2[0-9]{3})([^0-9]|$)/\10.0.0.0:\2\3/' "$RUN_CONF/config.yaml"
  CONF="$RUN_CONF"
fi

[ -d /app/secrets ] || mkdir -p /app/secrets

PIDS=""
start() {
  name="$1"
  bin="/app/bin/$name"
  if [ ! -x "$bin" ]; then
    echo "[entrypoint] missing $bin" >&2
    exit 1
  fi
  echo "[entrypoint] start $name (group=$GROUP)"
  "$bin" -conf "$CONF" &
  PIDS="$PIDS $!"
}

shutdown_all() {
  trap - INT TERM
  code="${1:-0}"
  echo "[entrypoint] stop group=$GROUP (exit=$code)" >&2
  for p in $PIDS; do
    kill "$p" 2>/dev/null || true
  done
  wait || true
  exit "$code"
}

wait_http() {
  port="$1"
  i=0
  while [ "$i" -lt 60 ]; do
    if wget -qO- "http://127.0.0.1:${port}/healthz" >/dev/null 2>&1; then
      return 0
    fi
    i=$((i + 1))
    sleep 2
  done
  echo "[entrypoint] timeout waiting :${port}/healthz" >&2
  shutdown_all 1
}

trap 'shutdown_all 0' INT TERM

case "$GROUP" in
  market)
    start datahub
    wait_http 2011
    sleep 2
    start market
    ;;
  core)
    start risk
    start trade
    sleep 2
    start admin
    wait_http 2001
    ;;
  ai)
    start intel
    start brain
    start strategy
    start backtest
    start notify
    ;;
  all)
    start datahub
    wait_http 2011
    sleep 3
    start market
    start intel
    start brain
    start strategy
    start risk
    start backtest
    start trade
    start notify
    sleep 2
    start admin
    wait_http 2001
    ;;
  *)
    echo "[entrypoint] unknown NT_SERVICE_GROUP=$GROUP (expected all|market|core|ai)" >&2
    exit 1
    ;;
esac

is_alive() {
  pid="$1"
  if ! kill -0 "$pid" 2>/dev/null; then
    return 1
  fi
  # PID 1 未 wait 时已退出子进程会呈僵尸态（Z），kill -0 仍返回 0；必须检查 /proc/$pid/stat
  if [ -r "/proc/$pid/stat" ]; then
    state="$(awk '{print $3}' "/proc/$pid/stat" 2>/dev/null || echo "")"
    if [ "$state" = "Z" ] || [ "$state" = "X" ]; then
      return 1
    fi
  fi
  return 0
}

while true; do
  for p in $PIDS; do
    if ! is_alive "$p"; then
      echo "[entrypoint] pid $p exited unexpectedly (group=$GROUP)" >&2
      shutdown_all 1
    fi
  done
  sleep 3
done
