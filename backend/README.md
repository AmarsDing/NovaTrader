# NovaTrader backend

Go 1.24 + Kratos v2 后端（module 名 `server`）。工程约定见仓库根 `CLAUDE.md`。

## API 契约唯一来源

**`api/<服务>/v1/*.proto` 是全部 HTTP/gRPC 接口的唯一契约源**（proto-first）：

- 新增/变更接口：先改 proto，再 `make proto` / `buf generate` 生成 pb 代码，再实现 service。禁止手写生成物。
- 前端 REST 调用走 admin 网关（HTTP :2001），实时推送走 WebSocket :2003；路由聚合在 `app/admin/internal/gateway/`。
- 本目录**不维护 openapi.yaml**：曾经的 `openapi.yaml` 是 Kratos 脚手架生成残留（PrecisionAirConditionerService 模板件），2026-11-08 删除。需要 OpenAPI 文档时从 proto 重新生成，不得以手写件顶替。

## 事件契约

NATS subject 与事件载荷见 `pkg/events/envelope.go`（JetStream 信封七元数据）；outbox 投递见 `pkg/outbox/`。

## 集成测试

单测 `go test ./app/... ./pkg/...` 不需要外部依赖，连不上数据库或 NATS 的用例会跳过。要真正跑到，按 CI（`.github/workflows/ci.yml` 的 backend 作业）准备隔离环境：

| 变量 | 值 | 说明 |
|---|---|---|
| （固定） | PostgreSQL `127.0.0.1:5432` | 镜像 `pgvector/pgvector:pg16`，postgres/postgres；部分套件写死这个口 |
| `NT_TEST_PG_PORT` | `15432` | 指向同一个实例的另一个口；写 5432 会直接失败 |
| `NT_TEST_NATS_URL` | `nats://127.0.0.1:14222` | JetStream；不许用生产口 4222 |
| `NT_TEST_EXECUTION_NATS_URL` | `nats://127.0.0.1:14223` | 单独一个实例，用例要断言流里最后一条是自己发的 |
| `NT_BROKER_PYTHON`、`NT_TEST_SOURCE_PYTHON` | python3 路径 | 跨进程合同用例，只用标准库 |
| `NT_TEST_RESEARCH_PYTHON` | 隔离环境解释器 | 需装 `research-worker/requirements.lock.txt`；CI 不设 |
| `NT_TEST_UPDATE_FIXTURES=1` | | 重写 `runtime/nav-export-contract.json`，平时不设 |

每个包用自己的库（`novatrader_*test`），先建库、再装 vector 扩展、再迁移，不要假设别的包先跑过，也不要连业务库 `novatrader`。
CI 用 `scripts/ci_test_report.py` 检查 `go test -json` 的输出：名单外的跳过算失败。
