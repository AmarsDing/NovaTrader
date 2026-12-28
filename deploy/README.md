# NovaTrader 部署包

对标 HotCraftFlow `deploy/`：在共享测试机（如 192.168.4.44）与 twinserver / HCF / aranea 共存。

## 最短路径

```bash
cd deploy
cp env/env.example env/.env
# 编辑 .env：PG_PASSWORD=$(openssl rand -hex 16)
bash scripts/deploy.sh
```

手册见 `doc/开发文档/部署/44-部署手册.md`。

## 端口（宿主）

| 服务 | 宿主端口 |
|------|----------|
| admin HTTP / WS | 22001 / 22003 |
| web | 9302 |

中间件（PostgreSQL / Redis / NATS）不再由本项目占用宿主端口，统一由工作区共享栈
`E:\teamwork\infra`（127.0.0.1:5436 / 6382 / 4222+8222，external 网络 `teamwork`）提供；
库 `novatrader` / 角色 `novatrader_app`。规则见 `E:\teamwork\AGENTS.md` §8。

## 首次登录

`.env` 的 `NT_ADMIN_PASSWORD` 留空时，admin 首启生成随机初始口令，写在 `$NT_DATA_ROOT/secrets/initial-admin-password`（仅属主可读）。
用它登录后到「配置中心 → 访问与安全」修改，改完该文件自动删除。仓库里不再带默认口令。

内部服务（2011–2102）默认只听容器内回环；对外只有 admin 的 HTTP/WS 与 web，默认绑宿主 127.0.0.1。
要给局域网用，请在前面加一层带 TLS 的反向代理，并把代理地址写进 `NT_TRUSTED_PROXIES`。

## 服务间令牌（升级须知）

网关、9 个内部服务和 pyworker 用同一个 `NT_INTERNAL_TOKEN` 互认（HTTP 头 `X-Internal-Token`，gRPC 同名元数据）。

| 部署方式 | 要做什么 |
|---|---|
| 单容器（`app.compose.yml`） | **升级前必须**填 `NT_INTERNAL_TOKEN`：后端虽在一个容器里，pyworker 是另一个容器，它现在也校验令牌；没填 compose 直接报错 |
| 不用容器、全部进程只听 127.0.0.1（含 pyworker） | 不用改。留空时只接受本机调用；想更严就设上令牌，所有进程用同一个值 |
| 分容器（`prod-isolated.compose.yml`） | **升级前必须**在 `env/.env` 填 `NT_INTERNAL_TOKEN=$(openssl rand -hex 32 的结果)`，否则 compose 直接报错 |
| 自己改过配置、让内部端口听 0.0.0.0 或局域网地址 | 同上；没有令牌的服务会拒绝启动 |

- 三个后端容器要一起升级、一起重启：新旧版本混跑时，旧网关不带令牌，会收到 401。
- 直接访问内部端口的脚本和 Prometheus 抓取要带 `X-Internal-Token` 头；只有 `/healthz` 免令牌。
- 令牌能防「同网络的其他容器直连下单」，不能防窃听：内部仍是明文 HTTP，不要跨主机暴露这些端口。

## 实盘通道准入（升级须知）

MiniQMT 与文件单通道改为默认停用。要启用，须同时设置 `NT_LIVE_CLIENT_TYPE`（客户类型，可选值见 `env/env.example`）和 `NT_LIVE_BROKER_CONFIRMED=true`（已取得券商书面确认）。

- **已在用这两条通道的部署**：升级后通道不再装配，界面显示离线和原因，本软件不能再对它们下单或撤单。升级前先在券商终端确认没有未了结委托和依赖本软件止损的持仓。
- 个人投资者不在该规范列举的客户之内，填 `individual` 会保持停用。个人可改用券商自有终端（标准版 QMT、PTrade）。
- 这是防误用的闸门，不是法律结论；能否接入以券商书面答复为准。

## 产品模式

`product.mode`（或环境变量 `NT_PRODUCT_MODE`）：`self_use` 是默认，功能与以前一样；`public_research` 用于向公众提供。

公开模式下网关只放行行情、资讯和历史回测接口，其余一律 403（以后新增的接口也默认关闭）；放行的响应会剔除目标价、仓位建议、多空打分等字段；推送只留行情；trade 不再自动买入（卖出保护照常）；nt-mcp 不启动。
它不能代替牌照判断：荐股边界、行情展示授权、模型备案仍须律师确认。飞书推送发往部署者自己配置的群，不受模式限制，不要把公众拉进那个群。

## 注意

- 部署账号不在 docker 组时脚本走 sudo：先在自己的终端 `export SUDO_PASS=…`，口令不写进仓库、脚本或文档
- 不改 `/etc/docker/daemon.json`、不重启 docker
- 网络 `nt-net` = `10.181.0.0/24`
- 无 discovery / broker-gw / 通达信；模拟盘 + AkShare/Baostock
- 本机自测若把 `env/.env` 的 `NT_ADMIN_PASSWORD` 设成 `123456` 这类弱口令：用公开默认口令的账号只能看不能动（紧急停止除外），自测要放开写操作再设 `NT_ALLOW_DEFAULT_PASSWORD=true`；生产部署必须换成强口令，且口令只放在 `.env`（已 gitignore），不写回 `configs/config.yaml`。
