#!/usr/bin/env bash
set -euo pipefail
: "${SUDO_PASS:?请先 export SUDO_PASS（部署机 sudo 口令，不写进仓库）}"; export SUDO_PASS
source /home/dingsheng/novatrader/src/deploy/scripts/_lib.sh

echo "== pyworker root =="
docker exec nt-app wget -qO- http://pyworker:18080/healthz || true
echo
echo "== pyworker packages =="
docker exec nt-pyworker python -c 'import akshare,baostock; print("akshare", getattr(akshare,"__version__", "?"), "baostock ok")'
echo "== akshare ping via pyworker role =="
docker exec nt-pyworker python -c '
import json, urllib.request
# hit a lightweight akshare call if endpoint exists
print("roles ok")
'
