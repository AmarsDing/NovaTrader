#!/usr/bin/env python3
"""读 `go test -json` 的输出：打印失败用例的完整日志，并把「本该跑却跳过」的用例当失败。

数据库、NATS 连不上时很多集成用例会 t.Skip，go test 仍然是绿的。CI 里依赖都已就位，
出现名单外的跳过就说明集成没有真正跑到。
用法：python3 ci_test_report.py <go-test.json>
"""
import collections
import json
import sys

# 需要 research-worker/requirements.lock.txt 隔离环境的用例，本门禁不装。
ALLOWED_SKIPS = {
    "TestResearchHTTPToFrozenManifestRealWorkerAndArtifact",
    "TestResearchExecutorRealPythonAndArtifactIntegrity",
    "TestResearchExecutorCancellationKillsChild",
}


def main(path):
    output = collections.defaultdict(list)
    result = {}
    with open(path, encoding="utf-8", errors="replace") as stream:
        for line in stream:
            try:
                event = json.loads(line)
            except ValueError:
                print(line, end="")
                continue
            action = event.get("Action", "")
            if action == "build-output":
                print(event.get("Output", ""), end="")
                continue
            key = (event.get("Package", ""), event.get("Test", ""))
            if action == "output":
                output[key].append(event.get("Output", ""))
            elif action in ("pass", "fail", "skip"):
                result[key] = action
    failed = sorted(k for k, v in result.items() if v == "fail")
    # 包级 skip 只表示没有测试文件，不算。
    skipped = sorted(k for k, v in result.items() if v == "skip" and k[1])
    unexpected = [k for k in skipped if k[1] not in ALLOWED_SKIPS]
    for package, test in failed:
        print(f"\n=== FAIL {package} {test}\n{''.join(output[(package, test)])[-20000:]}")
    for package, test in unexpected:
        print(f"\n=== 未预期的跳过 {package} {test}\n{''.join(output[(package, test)])[-2000:]}")
    passed = sum(1 for k, v in result.items() if v == "pass" and k[1])
    print(f"\n用例：通过 {passed}，失败 {sum(1 for k in failed if k[1])}，跳过 {len(skipped)}（未预期 {len(unexpected)}）")
    return 1 if failed or unexpected or not passed else 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1]))
