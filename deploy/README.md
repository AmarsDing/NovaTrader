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

## 注意

- dingsheng **无 docker 组**：`echo "${SUDO_PASS:?请先 export SUDO_PASS}" | sudo -S docker ...`
- 不改 `/etc/docker/daemon.json`、不重启 docker
- 网络 `nt-net` = `10.181.0.0/24`
- 无 discovery / broker-gw / 通达信；模拟盘 + AkShare/Baostock
- 本机自测若把 `env/.env` 的 `NT_ADMIN_PASSWORD` 设成 `123456` 这类弱口令：该口令只对本地测试环境有效，生产部署必须换成强口令，且口令只放在 `.env`（已 gitignore），不写回 `configs/config.yaml`。
