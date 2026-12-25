// strategy 是 M06 选股与信号服务：漏斗、AI 精筛、价格、信号状态、卖出检查、后验回填。HTTP 2061，gRPC 2062。
//
//	go run ./app/strategy/cmd -conf ./configs
package main

import (
	"flag"
	"os"
	"strings"

	"server/app/strategy/internal/core"
	"server/conf"
	"server/pkg/internalhttp"

	"github.com/go-kratos/kratos/v2"
	"github.com/go-kratos/kratos/v2/config"
	"github.com/go-kratos/kratos/v2/config/file"
	"github.com/go-kratos/kratos/v2/log"
	"github.com/go-kratos/kratos/v2/transport/grpc"
	"github.com/go-kratos/kratos/v2/transport/http"
)

var (
	Name     = "strategy"
	Version  string
	flagconf string
	id, _    = os.Hostname()
)

func init() {
	flag.StringVar(&flagconf, "conf", "../../../configs", "config path, eg: -conf config.yaml")
}

func newApp(logger log.Logger, hs *http.Server, gs *grpc.Server, runner *core.Runner) *kratos.App {
	return kratos.New(
		kratos.ID(id),
		kratos.Name(Name),
		kratos.Version(Version),
		kratos.Logger(logger),
		kratos.Server(hs, gs, runner),
	)
}

func main() {
	flag.Parse()
	logger := log.With(log.NewStdLogger(os.Stdout),
		"ts", log.DefaultTimestamp,
		"caller", log.DefaultCaller,
		"service.name", Name,
	)
	c := config.New(config.WithSource(file.NewSource(flagconf)))
	defer c.Close()
	if err := c.Load(); err != nil {
		panic(err)
	}
	var bc conf.Bootstrap
	if err := c.Scan(&bc); err != nil {
		panic(err)
	}
	if s := bc.GetStrategy(); s != nil {
		if v := strings.TrimSpace(os.Getenv("NT_STRATEGY_MARKET_ADDR")); v != "" {
			s.MarketAddr = v
		}
		if v := strings.TrimSpace(os.Getenv("NT_STRATEGY_BRAIN_ADDR")); v != "" {
			s.BrainAddr = v
		}
		if v := strings.TrimSpace(os.Getenv("NT_STRATEGY_INTEL_ADDR")); v != "" {
			s.IntelAddr = v
		}
	}
	internalhttp.MustCheck(Name, bc.GetStrategy().GetHttp().GetAddr(), bc.GetStrategy().GetGrpc().GetAddr())
	app, cleanup, err := wireApp(bc.GetStrategy(), bc.GetPostgres(), bc.GetRedis(), bc.GetNats(), logger)
	if err != nil {
		panic(err)
	}
	defer cleanup()
	if err := app.Run(); err != nil {
		panic(err)
	}
}
