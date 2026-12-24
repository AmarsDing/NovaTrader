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

内部服务（2011–2102）没有鉴权，只听容器内回环；对外只有 admin 的 HTTP/WS 与 web，默认绑宿主 127.0.0.1。
要给局域网用，请在前面加一层带 TLS 的反向代理，并把代理地址写进 `NT_TRUSTED_PROXIES`。

## 注意

- 部署账号不在 docker 组时脚本走 sudo：先在自己的终端 `export SUDO_PASS=…`，口令不写进仓库、脚本或文档
- 不改 `/etc/docker/daemon.json`、不重启 docker
- 网络 `nt-net` = `10.181.0.0/24`
- 无 discovery / broker-gw / 通达信；模拟盘 + AkShare/Baostock
- 本机自测若把 `env/.env` 的 `NT_ADMIN_PASSWORD` 设成 `123456` 这类弱口令：用公开默认口令的账号只能看不能动（紧急停止除外），自测要放开写操作再设 `NT_ALLOW_DEFAULT_PASSWORD=true`；生产部署必须换成强口令，且口令只放在 `.env`（已 gitignore），不写回 `configs/config.yaml`。
