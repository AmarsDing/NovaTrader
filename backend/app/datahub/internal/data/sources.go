package data

import (
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"strings"
	"time"

	"server/app/datahub/internal/biz"
	"server/conf"
	"server/pkg/appcfg"
	"server/pkg/secret"

	"github.com/go-kratos/kratos/v2/log"
	"google.golang.org/protobuf/types/known/durationpb"
)

const defaultPyworker = "http://127.0.0.1:18080"

// NewCollector 按配置注册源、建流水线和采集器。
func NewCollector(cfg *conf.Datahub, repo *Repo, snap *SnapshotStore, bus biz.Publisher, logger log.Logger) (*biz.Collector, error) {
	if cfg == nil {
		return nil, fmt.Errorf("data: datahub config is missing")
	}
	alert := NewAlerter(bus, logger)
	opt := sourceOpts{cfg: cfg, repo: repo, log: log.NewHelper(log.With(logger, "module", "datahub/source"))}
	if cfg.GetRawEnabled() {
		opt.raw = func(ctx context.Context, r biz.RawRecord) {
			go func() { _ = repo.SaveRaw(context.WithoutCancel(ctx), r) }()
		}
	}
	srcs, err := opt.build()
	if err != nil {
		return nil, err
	}
	bizCfg := toBizConfig(cfg)
	// D-09（数据源）：缺凭据的源启动即禁用并在健康状态标注原因，避免每次调度都失败刷日志。
	// 令牌可来自 datahub.sources.tushare.token（env:/enc:/明文）或配置页 app.ds.tushare.token；
	// 之后补配令牌可在监控页显式重新启用该源。
	if strings.TrimSpace(opt.token(biz.SourceTushare)) == "" &&
		strings.TrimSpace(appcfg.Get(context.Background(), "app.ds.tushare.token")) == "" {
		if bizCfg.DisabledReasons == nil {
			bizCfg.DisabledReasons = map[string]string{}
		}
		bizCfg.DisabledReasons[biz.SourceTushare] = "未配置 Tushare 令牌（配置页 app.ds.tushare.token / 环境变量 TUSHARE_TOKEN / datahub.sources.tushare.token）"
	}
	if strings.TrimSpace(opt.token(biz.SourceBocha)) == "" &&
		strings.TrimSpace(appcfg.Get(context.Background(), "app.ds.bocha.token")) == "" &&
		strings.TrimSpace(os.Getenv("BOCHA_API_KEY")) == "" {
		if bizCfg.DisabledReasons == nil {
			bizCfg.DisabledReasons = map[string]string{}
		}
		bizCfg.DisabledReasons[biz.SourceBocha] = "未配置 Bocha API 令牌（配置页 app.ds.bocha.token / 环境变量 BOCHA_API_KEY / datahub.sources.bocha.token）"
	}
	if strings.TrimSpace(opt.rawURL(biz.SourceSearXNG)) == "" &&
		strings.TrimSpace(appcfg.Get(context.Background(), "app.ds.searxng.url")) == "" &&
		strings.TrimSpace(os.Getenv("SEARXNG_URL")) == "" {
		if bizCfg.DisabledReasons == nil {
			bizCfg.DisabledReasons = map[string]string{}
		}
		bizCfg.DisabledReasons[biz.SourceSearXNG] = "未配置自托管 SearXNG 地址（配置页 app.ds.searxng.url / 环境变量 SEARXNG_URL / datahub.sources.searxng.url）"
	}
	p, warnings := biz.NewPipeline(bizCfg, srcs, alert)
	for _, w := range warnings {
		opt.log.Warn(w)
	}
	if rows, err := repo.LoadHealth(context.Background()); err == nil {
		p.SeedHealth(rows, time.Now())
	}
	col := biz.NewCollector(p, repo, snap, bus, nil, alert, biz.Options{
		StaleAfter:         dur(cfg.GetSnapshot().GetStaleAfter(), 10*time.Second),
		SnapshotTimeout:    dur(cfg.GetSnapshot().GetTimeout(), 5*time.Second),
		SnapshotHedgeAfter: 2450 * time.Millisecond, CompletenessFail: .95, MinVenueCoverage: .95,
	}, logger)
	return col, nil
}

type sourceOpts struct {
	cfg  *conf.Datahub
	repo *Repo
	log  *log.Helper
	raw  RawSink
}

func (o sourceOpts) src(name string) *conf.DataSource {
	if o.cfg.GetSources() == nil {
		return nil
	}
	return o.cfg.GetSources()[name]
}

func (o sourceOpts) httpOpt(name string) HTTPOptions {
	s := o.src(name)
	opt := HTTPOptions{Raw: o.raw, Concurrency: 4}
	if s != nil {
		opt.QPS = s.GetQps()
		if s.GetConcurrency() > 0 {
			opt.Concurrency = int(s.GetConcurrency())
		}
		// 源配置的 timeout 语义是「单次调用超时」，这里落到单个 HTTP 请求上；
		// 整包域（如板块全量成分）用 RunOptions.Budget 放宽的是整批期限，不在这里放宽。
		if t := s.GetTimeout().AsDuration(); t > 0 {
			opt.RequestTimeout = t
		}
	}
	return opt
}

func (o sourceOpts) url(name string) string {
	if name == biz.SourceTdxTCP {
		if addr := strings.TrimSpace(os.Getenv("NT_TDX_TCP_URL")); addr != "" {
			return addr
		}
	}
	if s := o.src(name); s != nil && s.GetUrl() != "" {
		return s.GetUrl()
	}
	if s := o.src(biz.SourceTdxFile); s != nil && s.GetUrl() != "" {
		return s.GetUrl()
	}
	return defaultPyworker
}

// rawURL 只返回该源自身显式配置的 URL，不回落到 pyworker 默认地址。
func (o sourceOpts) rawURL(name string) string {
	if s := o.src(name); s != nil {
		return strings.TrimSpace(s.GetUrl())
	}
	return ""
}

func (o sourceOpts) token(name string) string {
	s := o.src(name)
	if s == nil {
		return ""
	}
	v, err := resolveToken(s.GetToken(), o.cfg.GetSecretKeyFile())
	if err != nil {
		o.log.Warnf("%s token: %v", name, err)
		return ""
	}
	return v
}

func (o sourceOpts) feeds(name string) []string {
	if s := o.src(name); s != nil {
		return s.GetFeeds()
	}
	return nil
}

// eastmoney 装配东方财富源并注入股吧观察清单（持仓∪近 3 日信号股，见 Eastmoney.SetGubaWatch）。
func (o sourceOpts) eastmoney() *Eastmoney {
	em := NewEastmoney(o.httpOpt(biz.SourceEastmoney))
	em.SetGubaWatch(func(ctx context.Context) ([]string, error) {
		return o.repo.GubaWatchSymbols(ctx, time.Now())
	})
	return em
}

func (o sourceOpts) build() ([]biz.Source, error) {
	universe := func(ctx context.Context) ([]string, error) {
		return o.repo.ActiveSymbols(ctx, time.Now())
	}
	tcp := NewTdxTCP(o.url(biz.SourceTdxTCP), o.httpOpt(biz.SourceTdxTCP))
	tcp.SetUniverse(universe)
	sources := []biz.Source{
		NewTushare("", o.token(biz.SourceTushare), o.httpOpt(biz.SourceTushare)),
		NewTdxLocal(o.url(biz.SourceTdxLocal), o.httpOpt(biz.SourceTdxLocal)),
		NewTdxFile(o.url(biz.SourceTdxFile), o.httpOpt(biz.SourceTdxFile)),
		tcp,
		NewAkshare(o.url(biz.SourceAkshare), o.httpOpt(biz.SourceAkshare)),
		NewBaostock(o.url(biz.SourceBaostock), universe, o.httpOpt(biz.SourceBaostock)),
		o.eastmoney(),
		NewSina(o.httpOpt(biz.SourceSina), universe),
		NewTencent(o.httpOpt(biz.SourceTencent), universe),
		NewCninfo(o.httpOpt(biz.SourceCninfo)),
		NewTavily(o.token(biz.SourceTavily), o.feeds(biz.SourceTavily), o.httpOpt(biz.SourceTavily)),
		NewBocha(o.rawURL(biz.SourceBocha), o.token(biz.SourceBocha), o.feeds(biz.SourceBocha), o.httpOpt(biz.SourceBocha)),
		NewSearXNG(o.rawURL(biz.SourceSearXNG), o.token(biz.SourceSearXNG), o.feeds(biz.SourceSearXNG), o.httpOpt(biz.SourceSearXNG)),
		NewRSS(o.feeds(biz.SourceRSS), o.httpOpt(biz.SourceRSS)),
		NewSina7x24(o.feeds(biz.SourceSina7x24), o.httpOpt(biz.SourceSina7x24)),
	}
	// No default config or snapshot registration. Both service and source must be explicitly enabled.
	if cfg := o.src(biz.SourceTdxArchive); cfg != nil && cfg.GetEnabled() {
		s, err := NewTdxArchiveSource(cfg.GetUrl())
		if err != nil {
			return nil, err
		}
		sources = append(sources, s)
	}
	if cfg := o.src(biz.SourceOpenBBFred); cfg != nil && cfg.GetEnabled() {
		s, err := NewOpenBBFredSource(cfg.GetUrl())
		if err != nil {
			return nil, err
		}
		sources = append(sources, s)
	}
	return sources, nil
}

func toBizConfig(cfg *conf.Datahub) biz.Config {
	out := biz.Config{
		AllowUnofficial: cfg.GetAllowUnofficial(),
		Sources:         map[string]biz.SourceConfig{},
		Domains:         map[string]biz.DomainConfig{},
		BreakerFailures: int(cfg.GetBreakerFailures()),
		BreakerCooldown: dur(cfg.GetBreakerCooldown(), time.Minute),
	}
	for name, s := range cfg.GetSources() {
		sc := biz.SourceConfig{Enabled: s.GetEnabled(), Official: s.GetOfficial(), DailyQuota: s.GetDailyQuota(), Timeout: dur(s.GetTimeout(), 10*time.Second)}
		out.Sources[name] = sc
	}
	for name, d := range cfg.GetDomains() {
		out.Domains[name] = biz.DomainConfig{Enabled: d.GetEnabled(), Sources: d.GetSources(), Interval: dur(d.GetInterval(), 0)}
	}
	return out
}

func dur(p *durationpb.Duration, def time.Duration) time.Duration {
	if p == nil {
		return def
	}
	if v := p.AsDuration(); v > 0 {
		return v
	}
	return def
}

func resolveToken(raw, keyFile string) (string, error) {
	raw = strings.TrimSpace(raw)
	switch {
	case raw == "":
		return "", nil
	case strings.HasPrefix(raw, "env:"):
		return os.Getenv(strings.TrimPrefix(raw, "env:")), nil
	case strings.HasPrefix(raw, "enc:"):
		if keyFile == "" {
			return "", fmt.Errorf("enc: token needs secret_key_file")
		}
		key, err := secret.LoadKey(keyFile)
		if err != nil {
			return "", err
		}
		b, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(raw, "enc:"))
		if err != nil {
			return "", err
		}
		plain, err := secret.Decrypt(key, b)
		if err != nil {
			return "", err
		}
		return string(plain), nil
	default:
		return raw, nil
	}
}
