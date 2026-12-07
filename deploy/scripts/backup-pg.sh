#!/usr/bin/env bash
# NovaTrader PostgreSQL 定时压缩备份与校验脚本（适合接入宿主 cron 每日盘后 16:00 执行）
# 生产加固：
#   - umask 077 保证备份归档仅属主可读（含账本与密文凭据）
#   - pipefail 捕获 pg_dump 任何非零退出，杜绝空包覆盖历史备份
#   - gzip -t + 解压字节计数（完整消费流，避免 head 触发 SIGPIPE 141）校验完整性后才落盘与清理旧档
set -euo pipefail
umask 077

PG_CONTAINER="${PG_CONTAINER:-teamwork-postgres}"
PG_USER="${PG_USER:-postgres}"
PG_DB="${PG_DB:-novatrader}"
BACKUP_DIR="${NT_BACKUP_DIR:-/mnt/exdata/novatrader/backups}"
RETENTION_DAYS="${RETENTION_DAYS:-14}"

mkdir -p "$BACKUP_DIR"
STAMP="$(date +%Y%m%d_%H%M%S)"
OUT="$BACKUP_DIR/${PG_DB}_${STAMP}.sql.gz"
TMP="${OUT}.tmp"
trap 'rm -f "$TMP"' EXIT

echo "[backup-pg] dumping $PG_DB from $PG_CONTAINER -> $OUT"
DOCKER_ENV_ARGS=()
if [ -n "${PGPASSWORD:-}" ]; then
  DOCKER_ENV_ARGS=(-e "PGPASSWORD=${PGPASSWORD}")
fi
docker exec "${DOCKER_ENV_ARGS[@]}" "$PG_CONTAINER" pg_dump -U "$PG_USER" -d "$PG_DB" --no-owner --no-acl | gzip -9 > "$TMP"

gzip -t "$TMP"
BYTES="$(gzip -dc "$TMP" | wc -c)"
if [ "${BYTES:-0}" -le 0 ]; then
  echo "[backup-pg] ERROR: empty dump output, aborting without pruning old backups" >&2
  exit 1
fi

mv "$TMP" "$OUT"
(cd "$BACKUP_DIR" && sha256sum "$(basename "$OUT")") > "${OUT}.sha256"

echo "[backup-pg] pruning backups older than ${RETENTION_DAYS} days"
find "$BACKUP_DIR" -name "${PG_DB}_*.sql.gz*" -mtime "+${RETENTION_DAYS}" -delete
echo "[backup-pg] done: $(ls -lh "$OUT") (${BYTES} bytes SQL)"
