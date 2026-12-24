package biz

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"server/pkg/ashare"
	"server/pkg/calib"
	"server/pkg/tradecal"
)

// calibration.go —— AI 综合分的在线校准。
//
// 把历史研判和之后「真能做到」的收益配对：研判后第一个开盘价买入（开盘即封涨停的买不到，剔除），
// 按 T+1 最早在下一个交易日收盘卖出（封死跌停的顺延），扣双边成本，净收益为正算赢。
// 不用「研判当日收盘」或「次日涨幅」：前者当天买当天不能卖，后者从昨收算起，高开那段拿不到。
//
// 模型、提示词或档位变了，分数的含义就变了，所以按「队列」分开校准，旧样本不给新模型作证。

const (
	calibWindow = 365 * 24 * time.Hour
	calibTTL    = 6 * time.Hour
	calibLimit  = 20000
	// calibCost 是一次买卖的成本：双边佣金 0.05%、印花税 0.05%、过户费约 0%、双边滑点 0.2%。
	calibCost = 0.0030
	// calibMaxHold 封死跌停时最多顺延的交易日数，再卖不掉按最后收盘计。
	calibMaxHold = 5

	calibWarming     = "warming"
	calibUnavailable = "unavailable"
)

// ScoredDecision 是一条有 AI 分的研判。
type ScoredDecision struct {
	ID            int
	Symbol        string
	Name          string
	Score         float64
	Model         string
	PromptVersion string
	DecidedAt     time.Time
}

// PriceBar 是校准配对用的不复权日线。PreClose 为 0 表示没取到。
type PriceBar struct {
	Day       time.Time
	Open      float64
	High      float64
	Low       float64
	Close     float64
	PreClose  float64
	AdjFactor float64
}

// CalibrationRepo 读校准样本。
type CalibrationRepo interface {
	// ScoredDecisions 返回 since 之后有 AI 分、未降级、未丢弃的研判，按时间升序；不含历史回放。
	ScoredDecisions(ctx context.Context, since time.Time, limit int) ([]ScoredDecision, error)
	// PriceBars 返回各股 since 之后的日线，按日期升序。
	PriceBars(ctx context.Context, symbols []string, since time.Time) (map[string][]PriceBar, error)
}

// CalibratedScore 是附在研判结果上的校准结论。Status 不是 ok 时没有概率，界面也不能自己换算。
type CalibratedScore struct {
	Status string   `json:"status"` // ok / insufficient / no_skill / out_of_range / warming / unavailable
	Reason string   `json:"reason"`
	Prob   *float64 `json:"prob,omitempty"` // 买入后下一交易日收盘卖出、扣成本后盈利的概率
	Low    *float64 `json:"low,omitempty"`
	High   *float64 `json:"high,omitempty"`
	N      int      `json:"n"`
}

// CohortReport 是一个队列的校准报告。
type CohortReport struct {
	Cohort     string `json:"cohort"`
	Unfillable int    `json:"unfillable"` // 开盘封涨停或停牌，买不到
	Pending    int    `json:"pending"`    // 还没到可卖日
	calib.Report
}

type CalibrationReport struct {
	Status      string         `json:"status"` // ok / warming / unavailable
	Reason      string         `json:"reason,omitempty"`
	GeneratedAt time.Time      `json:"generated_at"`
	Label       string         `json:"label"`
	Cohorts     []CohortReport `json:"cohorts"`
}

const calibLabel = "研判后首个开盘价买入，下一交易日收盘卖出（封死跌停顺延），扣 0.30% 成本后净收益为正"

type calibState struct {
	mu      sync.Mutex
	repo    CalibrationRepo
	report  *CalibrationReport
	running bool
}

// SetCalibration 接上校准样本来源。不接时分数一律标「未校准」。
func (uc *Usecase) SetCalibration(repo CalibrationRepo) { uc.calib.repo = repo }

// cohortOf 用模型、档位和提示词版本划分队列。
func cohortOf(model, promptVersion string) string {
	mode, ver := "standard", ""
	for _, tag := range strings.Split(promptVersion, ",") {
		name, v, _ := strings.Cut(strings.TrimSpace(tag), "@")
		switch name {
		case debateJudgePrompt.Name:
			mode = "deep"
		case fastAnalyzePrompt.Name:
			mode, ver = "fast", v
		case string(Technical), string(News), string(Capital), string(External):
			if ver == "" {
				ver = v
			}
		}
	}
	return model + "|" + mode + "|" + ver
}

// calibrate 给分数查历史胜率。只读缓存，缓存过期时在后台重算，不拖慢研判。
func (uc *Usecase) calibrate(model, promptVersion string, score float64) *CalibratedScore {
	rep := uc.cachedCalibration()
	if rep.Status != calib.StatusOK {
		return &CalibratedScore{Status: rep.Status, Reason: rep.Reason}
	}
	key := cohortOf(model, promptVersion)
	for i := range rep.Cohorts {
		c := &rep.Cohorts[i]
		if c.Cohort != key {
			continue
		}
		out := &CalibratedScore{Status: c.Status, Reason: c.Reason, N: c.N}
		if c.Status != calib.StatusOK {
			return out
		}
		e, ok := c.Estimate(score)
		if !ok {
			out.Status, out.Reason = "out_of_range", "这个分数在历史样本里没出现过，不给出胜率"
			return out
		}
		p, lo, hi := round(e.Prob, 3), round(e.Low, 3), round(e.High, 3)
		out.Prob, out.Low, out.High, out.N = &p, &lo, &hi, e.N
		return out
	}
	return &CalibratedScore{Status: calib.StatusInsufficient, Reason: "当前模型和提示词版本还没有到期样本，暂不给出胜率"}
}

// Calibration 返回最近一次校准报告。
func (uc *Usecase) Calibration() *CalibrationReport { return uc.cachedCalibration() }

func (uc *Usecase) cachedCalibration() *CalibrationReport {
	st := &uc.calib
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.repo == nil {
		return &CalibrationReport{Status: calibUnavailable, Reason: "未接入校准样本，分数未经校准", Label: calibLabel}
	}
	if (st.report == nil || uc.now().Sub(st.report.GeneratedAt) > calibTTL) && !st.running {
		st.running = true
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			if err := uc.RefreshCalibration(ctx); err != nil {
				uc.log.Warnf("calibration: %v", err)
			}
			st.mu.Lock()
			st.running = false
			st.mu.Unlock()
		}()
	}
	if st.report == nil {
		return &CalibrationReport{Status: calibWarming, Reason: "校准尚未算完，分数未经校准", Label: calibLabel}
	}
	return st.report
}

// RefreshCalibration 重算全部队列。失败时保留旧报告；从没算成过则记 unavailable，等下个周期再试。
func (uc *Usecase) RefreshCalibration(ctx context.Context) error {
	st := &uc.calib
	if st.repo == nil {
		return nil
	}
	now := uc.now()
	rep, err := buildCalibration(ctx, st.repo, now, calib.DefaultParams())
	st.mu.Lock()
	defer st.mu.Unlock()
	if err != nil {
		if st.report == nil {
			st.report = &CalibrationReport{Status: calibUnavailable, Reason: "校准样本没取到，分数未经校准", GeneratedAt: now, Label: calibLabel}
		}
		return err
	}
	st.report = rep
	return nil
}

func buildCalibration(ctx context.Context, repo CalibrationRepo, now time.Time, p calib.Params) (*CalibrationReport, error) {
	rows, err := repo.ScoredDecisions(ctx, now.Add(-calibWindow), calibLimit)
	if err != nil {
		return nil, fmt.Errorf("read decisions: %w", err)
	}
	seen := map[string]bool{}
	var symbols []string
	for _, r := range rows {
		if !seen[r.Symbol] {
			seen[r.Symbol] = true
			symbols = append(symbols, r.Symbol)
		}
	}
	bars := map[string][]PriceBar{}
	if len(symbols) > 0 {
		if bars, err = repo.PriceBars(ctx, symbols, now.Add(-calibWindow-20*24*time.Hour)); err != nil {
			return nil, fmt.Errorf("read bars: %w", err)
		}
	}

	type pairKey struct{ cohort, symbol, day string }
	last := map[pairKey]ScoredDecision{}
	for _, r := range rows {
		day, err := entryDay(r.DecidedAt)
		if err != nil {
			continue // 日历缺年份
		}
		// 同一只票一天可能研判多次，只留买入前最后一次，否则一只票能占几十个样本。
		last[pairKey{cohortOf(r.Model, r.PromptVersion), r.Symbol, day.Format("2006-01-02")}] = r
	}
	type agg struct {
		samples             []calib.Sample
		unfillable, pending int
	}
	groups := map[string]*agg{}
	for k, r := range last {
		g := groups[k.cohort]
		if g == nil {
			g = &agg{}
			groups[k.cohort] = g
		}
		ret, state := tradableReturn(bars[r.Symbol], r.Symbol, r.Name, k.day)
		switch state {
		case fillOK:
			g.samples = append(g.samples, calib.Sample{Score: r.Score, Win: ret > 0, Ret: ret, Day: k.day})
		case fillBlocked:
			g.unfillable++
		default:
			g.pending++
		}
	}
	out := &CalibrationReport{Status: calib.StatusOK, GeneratedAt: now, Label: calibLabel, Cohorts: []CohortReport{}}
	for name, g := range groups {
		// map 遍历无序，先定序，保证同样的样本得到同样的结论。
		sort.Slice(g.samples, func(i, j int) bool {
			a, b := g.samples[i], g.samples[j]
			if a.Day != b.Day {
				return a.Day < b.Day
			}
			if a.Score != b.Score {
				return a.Score < b.Score
			}
			return a.Ret < b.Ret
		})
		out.Cohorts = append(out.Cohorts, CohortReport{Cohort: name, Unfillable: g.unfillable, Pending: g.pending, Report: calib.Evaluate(g.samples, p)})
	}
	sort.Slice(out.Cohorts, func(i, j int) bool {
		if out.Cohorts[i].N != out.Cohorts[j].N {
			return out.Cohorts[i].N > out.Cohorts[j].N
		}
		return out.Cohorts[i].Cohort < out.Cohorts[j].Cohort
	})
	return out, nil
}

// entryDay 是研判后第一个能按开盘价买入的交易日：开盘前的研判用当日，其余用下一交易日。
func entryDay(at time.Time) (time.Time, error) {
	t := at.In(tradecal.Shanghai())
	d := shDate(t)
	open, err := tradecal.Default.Open(d)
	if err != nil {
		return time.Time{}, err
	}
	if open && t.Hour()*60+t.Minute() < 9*60+30 {
		return d, nil
	}
	n, err := tradecal.Default.NextOpen(d)
	return shDate(n), err
}

type fillState int

const (
	fillPending fillState = iota
	fillOK
	fillBlocked
)

// tradableReturn 算扣成本后的可成交收益（小数）。
func tradableReturn(bars []PriceBar, sym, name, day string) (float64, fillState) {
	i := sort.Search(len(bars), func(i int) bool { return bars[i].Day.Format("2006-01-02") >= day })
	if i >= len(bars) {
		return 0, fillPending
	}
	buy := bars[i]
	if buy.Day.Format("2006-01-02") != day { // 当日停牌
		return 0, fillBlocked
	}
	if buy.Open <= 0 || buy.Close <= 0 {
		return 0, fillPending
	}
	st := strings.Contains(strings.ToUpper(name), "ST")
	limits := func(b PriceBar) (up, down float64, ok bool) {
		ratio, err := ashare.RatioOn(sym, st, b.Day)
		if err != nil || b.PreClose <= 0 {
			return 0, 0, false
		}
		up, down = ashare.Limit(b.PreClose, ratio)
		return up, down, true
	}
	if up, _, ok := limits(buy); ok && buy.Open >= up-0.001 {
		return 0, fillBlocked
	}
	var sell PriceBar
	found := false
	for j := i + 1; j < len(bars) && j <= i+calibMaxHold; j++ {
		b := bars[j]
		if b.Close <= 0 {
			continue
		}
		sell, found = b, true
		if _, down, ok := limits(b); ok && b.High <= down+0.001 && j < i+calibMaxHold {
			// 全天封死跌停卖不出，顺延；后面没有日线了就还没到期。
			found = false
			continue
		}
		break
	}
	if !found {
		return 0, fillPending
	}
	adj := func(b PriceBar) float64 {
		if b.AdjFactor > 0 {
			return b.AdjFactor
		}
		return 1
	}
	r := sell.Close*adj(sell)/(buy.Open*adj(buy)) - 1 - calibCost
	if math.IsNaN(r) || math.IsInf(r, 0) {
		return 0, fillPending
	}
	return r, fillOK
}
