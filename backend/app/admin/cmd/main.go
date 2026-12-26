// NovaTrader admin：桌面端的 HTTP / gRPC / WebSocket 入口。
package main

import (
	"flag"
	"os"

	"server/app/admin/internal/core"
	"server/app/admin/internal/gateway"
	"server/app/admin/internal/server"
	"server/conf"
	"server/pkg/internalhttp"
	"server/pkg/productmode"
	cfgsecret "server/pkg/secret"
	alog "server/utils/log"

	"github.com/go-kratos/kratos/v2"
	"github.com/go-kratos/kratos/v2/config"
	"github.com/go-kratos/kratos/v2/config/file"
	"github.com/go-kratos/kratos/v2/log"
	"github.com/go-kratos/kratos/v2/middleware/tracing"
	"github.com/go-kratos/kratos/v2/registry"
	"github.com/go-kratos/kratos/v2/transport/grpc"
	"github.com/go-kratos/kratos/v2/transport/http"
)

var (
	Name     = "admin"
	Version  string
	flagconf string
	id, _    = os.Hostname()
)

func init() {
	flag.StringVar(&flagconf, "conf", "../../../configs", "config path, eg: -conf config.yaml")
}

func newApp(logger log.Logger, hs *http.Server, gs *grpc.Server, rr registry.Registrar, ws *server.WebsocketServer, runner *core.Runner) *kratos.App {
	return kratos.New(
		kratos.ID(id),
		kratos.Name(Name),
		kratos.Version(Version),
		kratos.Logger(logger),
		kratos.Server(hs, gs, ws, runner),
		kratos.Registrar(rr),
	)
}

func main() {
	flag.Parse()
	c := config.New(config.WithSource(file.NewSource(flagconf)))
	defer c.Close()
	if err := c.Load(); err != nil {
		panic(err)
	}
	var bc conf.Bootstrap
	if err := c.Scan(&bc); err != nil {
		panic(err)
	}
	logger := alog.Logger(bc.Log,
		"ts", log.DefaultTimestamp,
		"caller", log.DefaultCaller,
		"service.id", id,
		"service.name", Name,
		"service.version", Version,
		"trace.id", tracing.TraceID(),
		"span.id", tracing.SpanID(),
	)
	// 令牌太短时网关带不出它，所有上游都会 401；不如启动就说清楚。
	if _, err := internalhttp.Token(); err != nil {
		panic(err)
	}
	mode, modeOK := productmode.FromConfig(c)
	productmode.Set(mode)
	if !modeOK {
		log.NewHelper(logger).Errorf("product.mode 的值无法识别，已按 %s 处理（可选：%s、%s）", mode, productmode.SelfUse, productmode.PublicResearch)
	}
	secret := ""
	if bc.GetAuth() != nil {
		secret = bc.GetAuth().GetKey()
	}
	upstream := ""
	if bc.GetAdmin() != nil {
		upstream = bc.GetAdmin().GetBacktestUpstream()
	}
	var users gateway.FileConfig
	if err := c.Value("admin").Scan(&users); err != nil {
		log.NewHelper(logger).Warnf("读取网关账号：%v", err)
	}
	settings := gateway.BuildSettings(users, upstream, secret)
	settings.Mode = mode
	if bc.GetRedis() != nil {
		settings.RedisAddr = bc.GetRedis().GetAddr()
	}
	// D-04：弱密钥拒绝启动，凭据可用环境变量覆盖（配置是 git 跟踪的）。
	helper := log.NewHelper(logger)
	// 配置中心 P1：主密钥启动自检。不可用只降级（密钥类按未配置处理、保存被拒），
	// 绝不清空或覆盖库内密文。指纹用于与备份核对，本身不是密钥。
	if src, fp, err := cfgsecret.ConfigKeyStatus(); err != nil {
		helper.Warnf("配置加密密钥不可用：%v；界面保存密钥类配置会被拒绝，已存密文按未配置处理", err)
	} else {
		helper.Infof("配置加密密钥已加载：来源=%s 指纹=%s", src, fp)
	}
	if err := gateway.ApplyEnvOverrides(&settings); err != nil {
		helper.Errorf("环境变量覆盖失败：%v", err)
		os.Exit(1)
	}
	if err := settings.Validate(); err != nil {
		helper.Errorf("admin 启动被拒绝：%v", err)
		helper.Errorf("修复方式：设置 >=%d 字节随机密钥（openssl rand -hex 32），写入 configs 的 auth.key 或用环境变量 %s 注入", gateway.MinTokenSecretLen, gateway.EnvAuthKey)
		os.Exit(1)
	}
	if path, err := gateway.EnsureInitialPassword(&settings, cfgsecret.SiblingFile("initial-admin-password")); err != nil {
		helper.Errorf("生成初始口令失败（可改用环境变量 %s 指定）：%v", gateway.EnvAdminPassword, err)
	} else if path != "" {
		helper.Warnf("未配置管理员口令：初始口令已写入 %s（仅本用户可读）；若从未在界面改过口令，请用它登录后立即修改", path)
	}
	for _, warning := range gateway.DefaultPasswordWarnings(settings.Users) {
		helper.Warnf("安全告警：%s", warning)
	}
	app, cleanup, err := wireApp(bc.GetAdmin(), bc.GetNats(), settings, bc.GetPostgres(), logger)
	if err != nil {
		panic(err)
	}
	defer cleanup()
	if err := app.Run(); err != nil {
		panic(err)
	}
}
