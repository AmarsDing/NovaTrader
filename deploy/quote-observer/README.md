# 独立行情观察服务

只构建 `backend/app/datahub/cmd/quote-observer`。使用独立的 Compose 项目、网络和数据卷，不引入主应用的环境变量、网关、交易事件、数据库或缓存。运行目录放在代码库外。下列命令适用于本机 PowerShell，使用已核验的证券名录和已缓存的 Alpine 基础镜像。

```powershell
$work = 'E:/teamwork/temp/NovaTrader/deploy/20261230-quotes'
$repo = 'E:/teamwork/NovaTrader'
Copy-Item "$repo/deploy/quote-observer/compose.yaml","$repo/deploy/quote-observer/Dockerfile","$repo/deploy/quote-observer/session_check.py" -Destination $work
# universe.json 为经过证券状态验证的 Security 数组，需包含沪深北、停牌状态和同日的 available_at。
if (-not (Test-Path "$work/universe.json")) { throw '缺少证券名录' }
Push-Location "$repo/backend"
try {
    $env:GOOS='linux'
    $env:GOARCH='amd64'
    $env:CGO_ENABLED='0'
    go build -trimpath -ldflags="-s -w" -o "$work/observer" ./app/datahub/cmd/quote-observer
    if ($LASTEXITCODE) { throw '编译失败' }
} finally {
    Pop-Location
    Remove-Item Env:GOOS,Env:GOARCH,Env:CGO_ENABLED -ErrorAction SilentlyContinue
}
Push-Location $work
try {
    $env:BUILD_TAG = (Get-FileHash observer).Hash.Substring(0,12).ToLower()
    docker build --pull=false --network=none -t "novatrader-quotes:$env:BUILD_TAG" .
    if ($LASTEXITCODE) { throw '构建失败' }
    docker compose -f compose.yaml up -d --no-build --pull never
    if ($LASTEXITCODE) { throw '启动失败' }
    "BUILD_TAG=$env:BUILD_TAG" | Set-Content .env
    docker exec nt-quote-observer wget -qO- http://127.0.0.1:9447/status
} finally {
    Pop-Location
    Remove-Item Env:BUILD_TAG -ErrorAction SilentlyContinue
}
```

## 运维

- 只在容器回环地址开放健康与状态检查。活跃时段以 3 秒为目标轮询，收盘后按分钟检查收盘帧。只在当前交易日证券名录可用时接受回报。跨日会重新发现并核验，证券名录源故障时不能用昨日清单通过今日验收。
- 消费时先看 `status.json`，要求 Accepted，检查交易日、Mode 和时效，再核对 `latest.json` 的 SHA-256 等于 Digest。并发切换时重新取两份文件。仅盘中 Fresh 是新鲜样本。腾讯收盘后的 BJPriceOnly 表示不可用于竞价量额结算的北交所股票数。
- 数据卷 `ntquotes_state` 中 `bj-日期.jsonl.gz` 为盘中北交所行情和轮次记录。每个 gzip 成员为一轮，可连续解压。每天上限 128 MiB。分钟档案从 15 点 30 分后首个完整新浪收盘批次异步采集，原文、收盘参考、校验状态同存于 `minute-日期.jsonl.gz`，归档完整指已收到原文，必须另看 Matched 和 Rejected。保留约 45 天。归档不写入业务数据表。
- 用 `py -3.12 session_check.py 2026-12-30` 读取容器日志。将日期换为待验交易日。容器重建后可加 `--file bj-2026-12-30.jsonl.gz` 验证卷内的成功轮次。脚本按上午及下午分别报告 3 秒格、失败轮次和超过 10 秒的断点。日志中的失败轮次会阻断检查，归档仅包含成功轮次。无盘中样本退出 1。脚本不会更新风控准入。
- 仅在独立进程执行故障探测，不挂载数据卷。执行时需要当日实际行情可用，盘后演练不能证明盘中可用。先从运行容器读取镜像标签。

```powershell
$image = docker inspect nt-quote-observer --format '{{.Config.Image}}'
docker run --rm --read-only --security-opt no-new-privileges=true --cap-drop ALL --memory 384m --cpus 1.5 --network ntquotes_observation --log-driver json-file --log-opt max-size=20m --log-opt max-file=3 $image -verify
```

若需回退，只切换该项目 BUILD_TAG 到已保留的上一镜像并重新执行 Compose up。不要停止主应用或清空数据卷。
