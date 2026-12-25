package biz

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"server/pkg/impact"
	"server/pkg/tradecal"
)

// 外围隔夜 → 沪深 300。系数用本地最近 500 个交易日滚动估计；样本不足时只说方向，不给幅度。

const (
	overseasType      = "OVERSEAS"
	overnightLookback = 3 * 365 * 24 * time.Hour
	overnightGap      = "gap"      // 开盘相对前收
	overnightIntraday = "intraday" // 开盘到收盘
	// 单因子方向门槛：标普涨跌小于 0.3% 视为没有明显方向。
	overnightQuiet = 0.003
)

type overseasAsset struct {
	Code, Name string
	// lag 是当地交易日零点（按上海日期记）到收盘可得的时长。不用表里的 as_of：采集端每天回写最近几天，
	// as_of 会被改成最后一次采集的时刻，拿它回放会把早就知道的收盘当成没收到。
	lag time.Duration
}

var overseasAssets = []overseasAsset{
	{"SPX", "标普 500", 30 * time.Hour},
	{"IXIC", "纳斯达克", 30 * time.Hour},
	{"SOX", "费城半导体", 30 * time.Hour},
	{"UDI", "美元指数", 30 * time.Hour},
}

// overseasNotCollected 是文献认为有用、但目前没有采集的外围变量，界面照实列出。
var overseasNotCollected = []string{"A50 夜盘期货", "纳斯达克中国金龙指数", "美债收益率", "VIX", "原油"}

// overnightChange 返回 (from, to] 之间新出的收盘相对 from 之前最后一次收盘的涨跌。没有新收盘返回 NaN：休市是「没有更新」，不是 0%。
func overnightChange(closes []OverseasClose, lag time.Duration, from, to time.Time) float64 {
	base, last := math.NaN(), math.NaN()
	for _, c := range closes {
		at := dayStart(c.Day).Add(lag)
		if c.Close <= 0 || at.After(to) {
			continue
		}
		if !at.After(from) {
			base = c.Close
		} else {
			last = c.Close
		}
	}
	return last/base - 1
}

func sessionBounds(prev, day time.Time) (from, to time.Time) {
	return dayStart(prev).Add(sessionClose), dayStart(day).Add(9 * time.Hour)
}

// OvernightView 是外围隔夜的完整结论。
type OvernightView struct {
	Day      time.Time
	Changes  map[string]float64 // 资产 → 涨跌，小数；没有更新的不在里面
	Assets   []string           // 进入模型的资产
	Gap      *impact.Estimate
	Intraday *impact.Estimate
	GapModel impact.OvernightModel
	DayModel impact.OvernightModel
}

// targetSession 是外围影响要落到的交易日：收盘前为今天，收盘后和休市日为下一个交易日。
func targetSession(asOf time.Time) time.Time {
	d := dayStart(asOf)
	if isTradingDay(d) && asOf.Before(d.Add(sessionClose)) {
		return d
	}
	for i := 0; i < 30; i++ {
		d = d.AddDate(0, 0, 1)
		if isTradingDay(d) {
			break
		}
	}
	return d
}

func prevSession(day time.Time) time.Time {
	d := dayStart(day)
	for i := 0; i < 30; i++ {
		d = d.AddDate(0, 0, -1)
		if isTradingDay(d) {
			break
		}
	}
	return d
}

func (u *Usecase) overnight(ctx context.Context, asOf time.Time) (*OvernightView, error) {
	lab, err := u.labStore()
	if err != nil {
		return nil, err
	}
	hist := u.historyStore()
	if hist == nil {
		return nil, fmt.Errorf("%w: 当前存储没有历史行情", ErrInvalid)
	}
	asOf = asOf.In(tradecal.Shanghai())
	day := targetSession(asOf)
	market, err := hist.LoadMarketDays(ctx, day.Add(-overnightLookback), asOf)
	if err != nil {
		return nil, err
	}
	codes := make([]string, len(overseasAssets))
	for i, a := range overseasAssets {
		codes[i] = a.Code
	}
	closes, err := lab.LoadOverseasCloses(ctx, codes, day.Add(-overnightLookback-30*24*time.Hour), asOf)
	if err != nil {
		return nil, err
	}
	v := &OvernightView{Day: day, Changes: map[string]float64{}}
	from, to := sessionBounds(prevSession(day), day)
	if asOf.Before(to) {
		to = asOf
	}
	var use []overseasAsset
	for _, a := range overseasAssets {
		if x := overnightChange(closes[a.Code], a.lag, from, to); !math.IsNaN(x) {
			v.Changes[a.Code] = x
			use = append(use, a)
		}
	}
	gap, intraday := overnightRows(market, closes, use, day)
	// 某个资产历史太短会把整行都删掉，先去掉它。
	use, gap, intraday = dropSparse(use, gap, intraday)
	x := make([]float64, len(use))
	for i, a := range use {
		v.Assets = append(v.Assets, a.Code)
		x[i] = v.Changes[a.Code]
	}
	v.GapModel, v.DayModel = impact.FitOvernight(gap, v.Assets), impact.FitOvernight(intraday, v.Assets)
	if e, ok := v.GapModel.Predict(x); ok {
		v.Gap = &e
	}
	if e, ok := v.DayModel.Predict(x); ok {
		v.Intraday = &e
	}
	return v, nil
}

// overnightRows 组训练样本，只用 before 之前的交易日。
func overnightRows(market []impact.MarketDay, closes map[string][]OverseasClose, use []overseasAsset, before time.Time) (gap, intraday []impact.OvernightRow) {
	for i := 1; i < len(market); i++ {
		d := market[i]
		if d.Open == nil || !d.Date.Before(before) {
			continue
		}
		from, to := sessionBounds(market[i-1].Date, d.Date)
		x := make([]float64, len(use))
		for j, a := range use {
			// 收盘序列很长，只看这一天前后的部分。
			x[j] = overnightChange(nearCloses(closes[a.Code], d.Date), a.lag, from, to)
		}
		date := d.Date.Format("2006-01-02")
		gap = append(gap, impact.OvernightRow{Date: date, X: x, Y: *d.Open})
		intraday = append(intraday, impact.OvernightRow{Date: date, X: x, Y: (1+d.Return)/(1+*d.Open) - 1})
	}
	return gap, intraday
}

// nearCloses 取 day 前 30 天的收盘。closes 须按日期升序。
func nearCloses(closes []OverseasClose, day time.Time) []OverseasClose {
	lo, hi := len(closes), len(closes)
	for hi > 0 && closes[hi-1].Day.After(day) {
		hi--
	}
	for lo = hi; lo > 0 && closes[lo-1].Day.After(day.AddDate(0, 0, -30)); {
		lo--
	}
	return closes[lo:hi]
}

func dropSparse(use []overseasAsset, gap, intraday []impact.OvernightRow) ([]overseasAsset, []impact.OvernightRow, []impact.OvernightRow) {
	count := make([]int, len(use))
	best := 0
	for _, r := range gap {
		for j, x := range r.X {
			if !math.IsNaN(x) {
				count[j]++
				best = max(best, count[j])
			}
		}
	}
	keep := []int{}
	for j := range use {
		if best > 0 && float64(count[j]) >= 0.8*float64(best) {
			keep = append(keep, j)
		}
	}
	if len(keep) == len(use) {
		return use, gap, intraday
	}
	pick := func(rows []impact.OvernightRow) []impact.OvernightRow {
		out := make([]impact.OvernightRow, len(rows))
		for i, r := range rows {
			x := make([]float64, len(keep))
			for k, j := range keep {
				x[k] = r.X[j]
			}
			out[i] = impact.OvernightRow{Date: r.Date, X: x, Y: r.Y}
		}
		return out
	}
	assets := make([]overseasAsset, len(keep))
	for k, j := range keep {
		assets[k] = use[j]
	}
	return assets, pick(gap), pick(intraday)
}

// overnightForecasts 把外围预测冻结成可对账的两条：开盘跳空与开盘到收盘。
func overnightForecasts(v *OvernightView, at time.Time) []ForecastRow {
	var out []ForecastRow
	add := func(part string, est *impact.Estimate, m impact.OvernightModel, due time.Time) {
		if est == nil || !due.After(at) {
			return
		}
		side := int8(1)
		if est.MeanBP < 0 {
			side = -1
		}
		id := fmt.Sprintf("overseas:%s:%s", v.Day.Format("20060102"), part)
		f, err := impact.Freeze(impact.Forecast{
			ID: id, EventID: "overseas:" + v.Day.Format("20060102"), Symbol: indexSymbol, Type: overseasType + "|" + part,
			CoefVersion: "roll-" + strings.ReplaceAll(m.To, "-", ""), IssuedAt: at.Truncate(time.Microsecond), Horizon: 1, DueAt: due,
			PointBP: est.MeanBP, Lo80: est.PredLo80, Hi80: est.PredHi80, ProbPositive: est.ProbPositive, Action: impact.ActionNotify,
		})
		if err != nil {
			return
		}
		out = append(out, ForecastRow{Forecast: f, Side: side, Grade: string(m.Grade), Title: "外围隔夜 → 沪深 300 " + eventTypeNames[part]})
	}
	add(overnightGap, v.Gap, v.GapModel, v.Day.Add(sessionOpen))
	add(overnightIntraday, v.Intraday, v.DayModel, v.Day.Add(sessionClose))
	return out
}

// RunImpactOvernight 盘前冻结当日外围预测。样本不足时不冻结，返回 0。
func (u *Usecase) RunImpactOvernight(ctx context.Context, now time.Time) (int, error) {
	lab, err := u.labStore()
	if err != nil {
		return 0, err
	}
	v, err := u.overnight(ctx, now)
	if err != nil {
		return 0, err
	}
	if !v.Day.Equal(dayStart(now)) || now.After(v.Day.Add(sessionOpen)) {
		return 0, nil // 开盘后再补就不算预测了
	}
	return lab.InsertForecasts(ctx, overnightForecasts(v, now))
}
