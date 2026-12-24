#!/usr/bin/env bash
set -euo pipefail
cd /home/dingsheng/novatrader/src/deploy
chmod +x scripts/*.sh docker/entrypoint.sh
find scripts docker -name '*.sh' -exec sed -i 's/\r$//' {} \;
: "${SUDO_PASS:?请先 export SUDO_PASS（部署机 sudo 口令，不写进仓库）}"; export SUDO_PASS
bash scripts/deploy.sh > /tmp/nt-deploy.log 2>&1
echo EXIT=$? >> /tmp/nt-deploy.log
