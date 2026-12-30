package biz

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"server/pkg/ashare"
	"server/pkg/backtest"
	"server/pkg/factor"
	"server/pkg/tradecal"
)

// 日线多因子的影子评分：只记录和结算，不进选股、不进下单。
// 样本外的意思是分数在次日开盘前就定下来，所以错过当晚的日子不补记，缺一天就是缺一天。

const (
	ShadowChampion   = "champion"           // 与历史评测同口径
	ShadowChallenger = "challenger_neutral" // 多一步行业与流通市值中性化，并行观察，不替换前者

	// shadowLookback 覆盖 250 个交易日的最长窗口，再留出长假的余量。
	shadowLookback = 400
	// shadowComplete 是一天行情相对前 20 日中位数的最低比例，低于它说明采集没完成，不是真的停牌。
	shadowComplete = 0.9
	// shadowCloseBy 之前必须写完，过了次日集合竞价就不算样本外。
	shadowCloseBy = 9*time.Hour + 15*time.Minute
	// shadowSizeCover 是中性化版本要求的市值与行业覆盖率。
	shadowSizeCover = 0.8
)

// ErrShadowNotReady 表示当天数据还没到齐，调度应稍后重试。
var ErrShadowNotReady = errors.New("factor shadow: 数据未到齐")

// FactorShadowRun 是一天一个版本的打分与结算。指针为空表示还没结算或算不出。
type FactorShadowRun struct {
	ID         int
	Day        time.Time
	Variant    string
	WeightID   string
	WeightHash string
	ScoredAt   time.Time
	Universe   int
	Scored     int
	Notes      []string

	SettledAt                    *time.Time
	Samples, Blocked             *int
	IC, PoolRet, LowRet, HighRet *float64
}

// FactorShadowRepo 是影子评分的存取。打分与结算都只能写一次。
type FactorShadowRepo interface {
	// SaveFactorShadow 在一个事务里写入 run 与明细；同日同版本已存在时返回 false，不改动旧结果。
	SaveFactorShadow(ctx context.Context, run FactorShadowRun, rows []factor.ShadowRow) (bool, error)
	HasFactorShadow(ctx context.Context, day time.Time, variant, weightID string) (bool, error)
	OpenFactorShadows(ctx context.Context) ([]FactorShadowRun, error)
	FactorShadowRows(ctx context.Context, runID int) ([]factor.ShadowRow, error)
	SettleFactorShadow(ctx context.Context, run FactorShadowRun) error
	// FactorShadowRuns 按日期升序返回最近 limit 个 run。
	FactorShadowRuns(ctx context.Context, variant, weightID, weightHash string, limit int) ([]FactorShadowRun, error)
	FactorShadowOf(ctx context.Context, runID int, symbol string) (*factor.ShadowRow, error)
	// CircMv 返回某日在 asOf 之前已经可得的流通市值。alive 表示近几日有数据进来，缺的只是这一天。
	CircMv(ctx context.Context, day, asOf time.Time) (mv map[string]float64, alive bool, err error)
	Industries(ctx context.Context) (map[string]string, error)
}

func (uc *Usecase) shadowRepo() (FactorShadowRepo, error) {
	r, ok := uc.repo.(FactorShadowRepo)
	if !ok {
		return nil, fmt.Errorf("factor shadow: 当前存储不支持")
	}
	return r, nil
}

// RunFactorShadow 先结算到期的，再给最近一个收盘日打分。返回本次新增的打分数与结算数。
func (uc *Usecase) RunFactorShadow(ctx context.Context) (scored, settled int, err error) {
	repo, err := uc.shadowRepo()
	if err != nil {
		return 0, 0, err
	}
	// 结算失败不能挡住打分：打分错过今晚就没有了，结算明天还能做。
	settled, settleErr := uc.settleFactorShadow(ctx, repo)
	scored, scoreErr := uc.scoreFactorShadow(ctx, repo)
	return scored, settled, errors.Join(scoreErr, settleErr)
}

func (uc *Usecase) scoreFactorShadow(ctx context.Context, repo FactorShadowRepo) (int, error) {
	day, err := uc.LastClosed()
	if err != nil {
		return 0, err
	}
	next, err := tradecal.Default.NextOpen(day)
	if err != nil {
		return 0, err
	}
	now := uc.now()
	deadline := backtest.Day(next).Add(shadowCloseBy)
	if !now.Before(deadline) {
		uc.log.Warnf("factor shadow: %s 已错过次日开盘前的打分时间，不补记", day.Format("2006-01-02"))
		return 0, nil
	}
	table, err := factor.LoadWeights(factor.DailyComposite)
	if err != nil {
		return 0, err
	}
	hash, err := factor.WeightHash(factor.DailyComposite)
	if err != nil {
		return 0, err
	}
	todo := map[string]bool{}
	for _, v := range []string{ShadowChampion, ShadowChallenger} {
		done, err := repo.HasFactorShadow(ctx, day, v, factor.DailyComposite)
		if err != nil {
			return 0, err
		}
		if !done {
			todo[v] = true
		}
	}
	if len(todo) == 0 {
		return 0, nil
	}
	p, gaps, notes, err := uc.shadowPanel(ctx, day.AddDate(0, 0, -shadowLookback), day, true)
	if err != nil {
		return 0, err
	}
	last := len(p.Days) - 1
	if last < 0 || !p.Days[last].Equal(day) {
		return 0, fmt.Errorf("%w：%s 没有日线", ErrShadowNotReady, day.Format("2006-01-02"))
	}
	if gaps[last] {
		return 0, fmt.Errorf("%w：%s 的日线不完整", ErrShadowNotReady, day.Format("2006-01-02"))
	}
	// 20 日窗口的因子至少要 15 个有效日，缺得再多就整列算不出，等补数。
	if n := countTrue(gaps[max(0, last-19):]); n > 3 {
		return 0, fmt.Errorf("%w：近 20 个交易日有 %d 天日线不完整", ErrShadowNotReady, n)
	}
	if n := countTrue(gaps); n > 0 {
		notes = append(notes, fmt.Sprintf("近 %d 个交易日里有 %d 天日线不完整，长窗口因子会受影响", len(p.Days), n))
	}
	save := func(variant string, group []string, size []float64, extra ...string) (bool, error) {
		res, err := factor.ShadowScore(p, table, group, size)
		if err != nil {
			return false, err
		}
		scoredAt := uc.now()
		if !scoredAt.Before(deadline) {
			uc.log.Warnf("factor shadow: %s 计算完成时已过次日开盘前的打分时间，不补记", day.Format("2006-01-02"))
			return false, nil
		}
		return repo.SaveFactorShadow(ctx, FactorShadowRun{
			Day: day, Variant: variant, WeightID: factor.DailyComposite, WeightHash: hash, ScoredAt: scoredAt,
			Universe: res.Universe, Scored: len(res.Rows), Notes: append(append(append([]string{}, notes...), res.Notes...), extra...),
		}, res.Rows)
	}
	n := 0
	if todo[ShadowChampion] {
		ok, err := save(ShadowChampion, nil, nil)
		if err != nil {
			return n, err
		}
		if ok {
			n++
		}
	}
	if todo[ShadowChallenger] {
		group, size, cover, alive, err := uc.shadowExposure(ctx, repo, p, day)
		switch {
		case err != nil:
			return n, err
		case cover < shadowSizeCover && alive:
			return n, fmt.Errorf("%w：%s 只有 %.0f%% 的股票有行业和流通市值，中性化版本稍后再试", ErrShadowNotReady, day.Format("2006-01-02"), cover*100)
		case cover < shadowSizeCover:
			uc.log.Warnf("factor shadow: 没有当日流通市值（daily_basic 未采集），中性化版本不打分")
			return n, nil
		}
		ok, err := save(ShadowChallenger, group, size, "行业取打分当日的分类，流通市值取当日值")
		if err != nil {
			return n, err
		}
		if ok {
			n++
		}
	}
	return n, nil
}

// shadowExposure 取面板各股的行业与流通市值。cover 是两者都有的股票占当日有成交股票的比例。
func (uc *Usecase) shadowExposure(ctx context.Context, repo FactorShadowRepo, p *factor.Panel, day time.Time) (group []string, size []float64, cover float64, alive bool, err error) {
	mv, alive, err := repo.CircMv(ctx, day, uc.now())
	if err != nil {
		return nil, nil, 0, false, err
	}
	ind, err := repo.Industries(ctx)
	if err != nil {
		return nil, nil, 0, false, err
	}
	group, size = make([]string, len(p.Symbols)), make([]float64, len(p.Symbols))
	have, all, last := 0, 0, len(p.Days)-1
	for i, s := range p.Symbols {
		group[i], size[i] = ind[s], math.NaN()
		if v := mv[s]; v > 0 {
			size[i] = v
		}
		if p.Traded(i, last) {
			all++
			if group[i] != "" && size[i] > 0 {
				have++
			}
		}
	}
	if all > 0 {
		cover = float64(have) / float64(all)
	}
	return group, size, cover, alive, nil
}

func (uc *Usecase) settleFactorShadow(ctx context.Context, repo FactorShadowRepo) (int, error) {
	open, err := repo.OpenFactorShadows(ctx)
	if err != nil || len(open) == 0 {
		return 0, err
	}
	closed, err := uc.LastClosed()
	if err != nil {
		return 0, err
	}
	first := open[0].Day
	for _, r := range open {
		if r.Day.Before(first) {
			first = r.Day
		}
	}
	// 多读一段，算涨跌停价和累计复权因子要用信号日之前的收盘。
	days, err := uc.src.TradingDays(ctx, first, closed)
	if err != nil {
		return 0, err
	}
	if len(days) <= factor.ShadowHold+factor.ShadowRoll {
		return 0, nil // 最早的一天也还没到期，不必读行情
	}
	p, gaps, _, err := uc.shadowPanel(ctx, first.AddDate(0, 0, -45), closed, false)
	if err != nil || len(p.Days) == 0 {
		return 0, err
	}
	at := map[int64]int{}
	for t, d := range p.Days {
		at[d.Unix()] = t
	}
	label := factor.OpenToOpen(p, factor.ShadowHold, factor.ShadowRoll)
	n := 0
	for _, run := range open {
		t, found := at[backtest.Day(run.Day).Unix()]
		if !found || label.Mature[t] > len(p.Days)-1 {
			continue
		}
		bad := ""
		for k := t + 1; k <= label.Mature[t]; k++ {
			if gaps[k] {
				bad = p.Days[k].Format("2006-01-02")
			}
		}
		if bad != "" { // 缺采会把全市场当成停牌，结算一次就不能改，等补齐
			uc.log.Warnf("factor shadow: 结算 %s 需要的 %s 日线不完整，等补齐", run.Day.Format("2006-01-02"), bad)
			continue
		}
		rows, err := repo.FactorShadowRows(ctx, run.ID)
		if err != nil {
			return n, err
		}
		o, done := factor.ShadowSettle(p, label, t, rows)
		if !done {
			continue
		}
		at := uc.now()
		run.SettledAt, run.Samples, run.Blocked = &at, &o.Samples, &o.Blocked
		run.IC, run.PoolRet, run.LowRet, run.HighRet = finitePtr(o.IC), finitePtr(o.PoolRet), finitePtr(o.LowRet), finitePtr(o.HiRet)
		if err := repo.SettleFactorShadow(ctx, run); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

func finitePtr(v float64) *float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return nil
	}
	return &v
}

func ptrNaN(p *float64) float64 {
	if p == nil {
		return math.NaN()
	}
	return *p
}

func countTrue(v []bool) int {
	n := 0
	for _, x := range v {
		if x {
			n++
		}
	}
	return n
}

// shadowPanel 读沪深 A 股日线（与评测样本一致，不含北交所）。gaps 标出行情明显不全的交易日。
func (uc *Usecase) shadowPanel(ctx context.Context, from, to time.Time, scoring bool) (*factor.Panel, []bool, []string, error) {
	days, err := uc.src.TradingDays(ctx, from, to)
	if err != nil {
		return nil, nil, nil, err
	}
	bars, err := uc.src.DailyBars(ctx, from, to)
	if err != nil {
		return nil, nil, nil, err
	}
	names, err := uc.src.Names(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	// 可选的短历史补充只给本次打分使用，不影响结算、其他数据源或行情库。
	var notes []string
	if scoring {
		var note string
		bars, note, err = shadowWarmup(ctx, days, bars, uc.now())
		if err != nil {
			return nil, nil, nil, fmt.Errorf("factor shadow: 预热日档校验失败: %w", err)
		}
		if note != "" {
			notes = append(notes, note)
		}
	}
	p, gaps := buildShadowPanel(days, bars, names)
	return p, gaps, notes, nil
}

func buildShadowPanel(days []time.Time, bars map[string][]backtest.DayBar, names map[string][]backtest.NameSpan) (*factor.Panel, []bool) {
	p := &factor.Panel{}
	at := make(map[int64]int, len(days))
	for t, d := range days {
		d = backtest.Day(d)
		p.Days = append(p.Days, d)
		at[d.Unix()] = t
	}
	for s := range bars {
		if ashare.IsAStock(s) && !strings.HasSuffix(s, ".BJ") {
			p.Symbols = append(p.Symbols, s)
		}
	}
	sort.Strings(p.Symbols)
	N, T := len(p.Symbols), len(p.Days)
	for _, m := range []*factor.Matrix{&p.Open, &p.High, &p.Low, &p.Close, &p.PreClose, &p.Amount, &p.UpLimit, &p.DnLimit} {
		*m = factor.NewMatrix(N, T)
	}
	count := make([]int, T)
	for n, s := range p.Symbols {
		var prev *backtest.DayBar
		for i := range bars[s] {
			b := &bars[s][i]
			t, known := at[backtest.Day(b.Day).Unix()]
			// 有的源给停牌日补一根无量的平线，不能当成交日。
			if !known || !(b.Open > 0) || !(b.Close > 0) || b.Volume <= 0 && b.Amount <= 0 {
				continue
			}
			count[t]++
			p.Open[n][t], p.High[n][t], p.Low[n][t], p.Close[n][t] = b.Open, b.High, b.Low, b.Close
			if b.Amount > 0 {
				p.Amount[n][t] = b.Amount
			}
			if pc := shadowPreClose(prev, b); pc > 0 {
				p.PreClose[n][t] = pc
				if ratio, err := ashare.RatioOn(s, stOn(names[s], b.Day), b.Day); err == nil {
					p.UpLimit[n][t], p.DnLimit[n][t] = ashare.Limit(pc, ratio)
				}
			}
			prev = b
		}
	}
	return p, incompleteDays(count)
}

// shadowPreClose 返回除权后的前收，取不到为 0。
func shadowPreClose(prev, b *backtest.DayBar) float64 {
	if b.PreClose > 0 {
		return b.PreClose
	}
	// 源没给前收时由复权因子推。因子停在默认值 1 分不清是没除权还是没采到，不拿昨收冒充。
	if prev == nil || prev.Adj <= 0 || b.Adj <= 0 || prev.Adj == 1 || b.Adj == 1 {
		return 0
	}
	return math.Round(prev.Close*prev.Adj/b.Adj*100) / 100
}

func stOn(spans []backtest.NameSpan, d time.Time) bool {
	for i := len(spans) - 1; i >= 0; i-- {
		if s := spans[i]; !s.Start.After(d) && (s.End.IsZero() || !s.End.Before(d)) {
			return strings.Contains(strings.ToUpper(s.Name), "ST")
		}
	}
	return false
}

// incompleteDays 把每天的股票数与前 20 天的中位数比。开头几天没有参照，用后面的。
func incompleteDays(count []int) []bool {
	out := make([]bool, len(count))
	for t := range count {
		lo := max(0, t-20)
		ref := append([]int(nil), count[lo:t]...)
		if len(ref) < 5 {
			ref = append([]int(nil), count[:min(len(count), 20)]...)
		}
		sort.Ints(ref)
		out[t] = count[t] == 0 || float64(count[t]) < shadowComplete*float64(ref[len(ref)/2])
	}
	return out
}
