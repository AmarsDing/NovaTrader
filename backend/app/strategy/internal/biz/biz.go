// Package biz 是 M06 选股与信号的业务编排：漏斗、AI 精筛、价格、信号状态、冷却、卖出、后验。
// 规则本身在 pkg/rules，和回测共用；这里只负责取数、调 M05、落库和发事件。
package biz

import (
	"errors"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"server/conf"
	"server/pkg/rules"
	"server/pkg/tradecal"

	"github.com/go-kratos/kratos/v2/log"
	"github.com/google/wire"
)

var ProviderSet = wire.NewSet(NewSettings, NewUsecase)

// ErrBadTransition 表示状态迁移不合法。
var ErrBadTransition = errors.New("strategy: illegal status transition")

// Settings 是 conf.Strategy 补上默认值后的运行参数。
type Settings struct {
	Book             string
	ScanInterval     time.Duration
	FullScanInterval time.Duration
	AIConcurrency    int
	AITimeout        time.Duration
	BuyCutoff        int // 当天第几分钟以后不出买入信号
}

func NewSettings(c *conf.Strategy) Settings {
	s := Settings{
		Book:             "paper",
		ScanInterval:     time.Minute,
		FullScanInterval: 10 * time.Minute,
		AIConcurrency:    4,
		AITimeout:        30 * time.Second,
		BuyCutoff:        14*60 + 50,
	}
	if c == nil {
		return s
	}
	if c.GetBook() != "" {
		s.Book = c.GetBook()
	}
	if d := c.GetScanInterval().AsDuration(); d > 0 {
		s.ScanInterval = d
	}
	if d := c.GetFullScanInterval().AsDuration(); d > 0 {
		s.FullScanInterval = d
	}
	if n := c.GetAiConcurrency(); n > 0 {
		s.AIConcurrency = int(n)
	}
	if d := c.GetAiTimeout().AsDuration(); d > 0 {
		s.AITimeout = d
	}
	if m, ok := parseClock(c.GetBuyCutoff()); ok {
		s.BuyCutoff = m
	}
	return s
}

func parseClock(s string) (int, bool) {
	h, m, ok := strings.Cut(strings.TrimSpace(s), ":")
	if !ok {
		return 0, false
	}
	hh, err1 := strconv.Atoi(h)
	mm, err2 := strconv.Atoi(m)
	if err1 != nil || err2 != nil || hh < 0 || hh > 23 || mm < 0 || mm > 59 {
		return 0, false
	}
	return hh*60 + mm, true
}

// Params 是一次扫描用的选股参数，从 strategy_config 读取，缺省用 pkg/rules 的默认值。
type Params struct {
	Funnel       rules.FunnelParams
	Fuse         rules.FuseParams
	Price        rules.PriceParams
	Shape        rules.ShapeParams // B9 形态前置滤 AI（Band<=0 关停）
	Strategies   []rules.Strategy
	AITopN       int
	MaxDaily     int
	TTL          time.Duration
	BuyCooldown  time.Duration
	SellCooldown time.Duration
	AIRescoreGap time.Duration // 同一票再次研判的最短间隔
	AIDailyMax   int           // 同一票同一策略每日研判次数上限
	VersionID    *int
}

// LoadParams 把参数表的字符串值转成 Params。解析失败的键忽略并用默认值。
func LoadParams(values map[string]string, version *int) Params {
	get := func(key string) (float64, bool) {
		raw, ok := values[key]
		if !ok {
			return 0, false
		}
		v, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
		return v, err == nil
	}
	num := func(key string, def float64) float64 {
		if v, ok := get(key); ok {
			return v
		}
		return def
	}
	minutes := func(key string, def float64) time.Duration {
		return time.Duration(num(key, def) * float64(time.Minute))
	}
	strats := rules.Templates(get)
	if num("m06.enable_extended_templates", 0) > 0 {
		strats = rules.AllTemplates(get)
	}
	return Params{
		Funnel:       rules.LoadFunnel(get),
		Fuse:         rules.LoadFuse(get),
		Price:        rules.LoadPrice(get),
		Shape:        rules.LoadShape(get),
		Strategies:   strats,
		AITopN:       int(num("m06.ai_top_n", 30)),
		MaxDaily:     int(num("m06.max_daily_signals", 5)),
		TTL:          minutes("m06.signal_ttl_minutes", 30),
		BuyCooldown:  minutes("m06.buy_cooldown_minutes", 240),
		SellCooldown: minutes("m06.sell_cooldown_minutes", 5),
		AIRescoreGap: minutes("m06.ai_rescore_minutes", 15),
		AIDailyMax:   int(num("m06.ai_max_daily_per_symbol", 3)),
		VersionID:    version,
	}
}

type Usecase struct {
	cfg          Settings
	market       MarketSource
	sentiment    SentimentSource
	overlay      RegimeOverlaySource // 可选：双轴状态机外盘 Overlay 端口
	regRisk      RegRiskSource       // 可选：监管严重异动停牌剩余空间端口
	eventImpact  EventImpactSource   // 可选：事件衰减冲击与半衰期端口
	news         NewsSource
	analyzer     Analyzer
	params       ParamRepo
	signals      SignalRepo
	candidates   CandidateRepo
	blacklist    BlacklistRepo
	positions    PositionRepo
	feedback     FeedbackRepo
	library      LibraryRepo     // B4 在册声明式策略端口（可选，见 library.go）
	attributions AttributionRepo // 单票信号驱动归因端口（stock_driver_attributions）
	cal          *tradecal.Calendar
	log          *log.Helper

	scanMu sync.Mutex // 买入扫描互斥
	watch  []string   // 最近一次卖出扫描的可卖持仓，exitMu 保护
	exitMu sync.Mutex // 卖出扫描互斥。与 scanMu 分开：止损不能排在模型研判后面等
	aiMu   sync.Mutex
	aiDay  time.Time
	aiMemo map[string]*verdict
	killed atomic.Bool
}

func NewUsecase(cfg Settings, market MarketSource, sentiment SentimentSource, news NewsSource, analyzer Analyzer,
	params ParamRepo, signals SignalRepo, candidates CandidateRepo, blacklist BlacklistRepo, positions PositionRepo,
	feedback FeedbackRepo, logger log.Logger) *Usecase {
	uc := &Usecase{
		cfg: cfg, market: market, sentiment: sentiment, news: news, analyzer: analyzer, params: params, signals: signals,
		candidates: candidates, blacklist: blacklist, positions: positions, feedback: feedback,
		cal: tradecal.Default, log: log.NewHelper(log.With(logger, "module", "strategy/biz")),
	}
	if ar, ok := signals.(AttributionRepo); ok {
		uc.attributions = ar
	}
	if ov, ok := sentiment.(RegimeOverlaySource); ok {
		uc.overlay = ov
	}
	if rr, ok := sentiment.(RegRiskSource); ok {
		uc.regRisk = rr
	}
	if ei, ok := market.(EventImpactSource); ok {
		uc.eventImpact = ei
	} else if ei, ok := news.(EventImpactSource); ok {
		uc.eventImpact = ei
	}
	return uc
}

// SetOverlay 装配双轴状态机 Overlay 端口（测试或显式扩展装配用）。
func (uc *Usecase) SetOverlay(o RegimeOverlaySource) {
	if uc != nil {
		uc.overlay = o
	}
}

// SetRegRisk 装配监管异动剩余空间端口。
func (uc *Usecase) SetRegRisk(r RegRiskSource) {
	if uc != nil {
		uc.regRisk = r
	}
}

// SetEventImpact 装配事件衰减冲击端口。
func (uc *Usecase) SetEventImpact(e EventImpactSource) {
	if uc != nil {
		uc.eventImpact = e
	}
}

func (uc *Usecase) Settings() Settings { return uc.cfg }

// SetKillSwitch 记录 Kill Switch 状态。生效时停止出买入信号，卖出不受影响。
func (uc *Usecase) SetKillSwitch(active bool) {
	if uc.killed.Swap(active) != active {
		uc.log.Warnf("kill switch active=%v", active)
	}
}

func (uc *Usecase) KillSwitch() bool { return uc.killed.Load() }

// tradeDay 是 t 在上海时区的日期零点。
func tradeDay(t time.Time) time.Time {
	d := t.In(tradecal.Shanghai())
	return time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, tradecal.Shanghai())
}

func minuteOfDay(t time.Time) int {
	d := t.In(tradecal.Shanghai())
	return d.Hour()*60 + d.Minute()
}

// validUntil 是信号有效期：出信号后 ttl，盘前出的从 09:30 起算，最晚当日 14:57。
func validUntil(asOf time.Time, ttl time.Duration) time.Time {
	return validTill(asOf, ttl, 14*time.Hour+57*time.Minute)
}

// validSellUntil 的截止放到 15:00：14:57 之后的止损还能参加收盘集合竞价，不能一生成就过期。
func validSellUntil(asOf time.Time, ttl time.Duration) time.Time {
	return validTill(asOf, ttl, 15*time.Hour)
}

func validTill(asOf time.Time, ttl, last time.Duration) time.Time {
	day := tradeDay(asOf)
	start := asOf
	if open := day.Add(9*time.Hour + 30*time.Minute); start.Before(open) {
		start = open
	}
	end := start.Add(ttl)
	if last := day.Add(last); end.After(last) {
		end = last
	}
	return end
}
