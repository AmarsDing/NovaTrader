#!/usr/bin/env bash
# Probe nt-pyworker /ak/global and /ak/macro (date shapes + item counts).
set -euo pipefail
PROBE=/tmp/nt_probe_ak.py
cat >"$PROBE" <<'PY'
import json, os, urllib.request
for path in ("/ak/global", "/ak/macro"):
    try:
        with urllib.request.urlopen(urllib.request.Request("http://127.0.0.1:18080" + path, headers={"X-Internal-Token": os.environ.get("NT_INTERNAL_TOKEN", "")}), timeout=180) as r:
            obj = json.loads(r.read().decode())
        items = obj.get("items") or []
        print(path, "n=", len(items))
        for it in items:
            print(" ", json.dumps(it, ensure_ascii=False, default=str))
    except Exception as e:
        print(path, "ERR", type(e).__name__, e)
PY
echo "${SUDO_PASS:?请先 export SUDO_PASS}" | sudo -S docker cp "$PROBE" nt-pyworker:/tmp/nt_probe_ak.py
echo "${SUDO_PASS:?请先 export SUDO_PASS}" | sudo -S docker exec nt-pyworker python /tmp/nt_probe_ak.py
