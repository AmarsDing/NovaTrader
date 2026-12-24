package biz

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"server/pkg/calib"
	"server/pkg/llm"
	"server/pkg/tradecal"
)

func deepRun(t *testing.T, bear func() (string, error)) *StreamRunOutcome {
	t.Helper()
	e := newEnv(func(req llm.Request) (string, error) {
		if req.Task == "debate_bear" {
			return bear()
		}
		return fullModeReply(req)
	})
	out, err := e.uc.AnalyzeStream(context.Background(), AnalyzeStreamInput{
		AnalyzeInput: AnalyzeInput{Symbol: "600519", RuleScore: 60, Phase: "WARM"}, Mode: "deep"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func cardSide(cards []InlineCard) any {
	for _, c := range cards {
		if c.Type == "prefill_order_trial" {
			return c.Payload["side"]
		}
	}
	return nil
}

// 空头证伪官跑不起来时不能当成「没有风险」。原来综合分照旧 75、还给出买入预填卡。
func TestMissingRiskReviewFailsClosed(t *testing.T) {
	out := deepRun(t, func() (string, error) { return "", llm.ErrUnavailable })
	if !out.Debate.RiskReviewMissing || out.Analysis.Composite > riskCap || !strings.Contains(out.Analysis.Reason, "风险审查") {
		t.Fatalf("composite=%v reason=%q debate=%+v", out.Analysis.Composite, out.Analysis.Reason, out.Debate)
	}
	if n := out.Debate.VoteTally["neutral"] + out.Debate.VoteTally["bullish"] + out.Debate.VoteTally["bearish"]; n != 3 {
		t.Fatalf("没跑成的角色不计票: %v", out.Debate.VoteTally)
	}
	if side := cardSide(out.InlineCards); side != "watch" {
		t.Fatalf("side = %v", side)
	}

	veto := deepRun(t, func() (string, error) {
		return `{"premortems":[{"failure_mode":"流动性枯竭","trigger":"放量跌破均线","severity":"high","evidence":["F:close"]}]}`, nil
	})
	if !veto.Debate.RiskVetoTriggered || cardSide(veto.InlineCards) != "watch" {
		t.Fatalf("否决后预填卡不能是买入: %v", cardSide(veto.InlineCards))
	}

	ok := deepRun(t, func() (string, error) {
		return `{"premortems":[{"failure_mode":"量能衰减","trigger":"跌破均线","severity":"low","evidence":["F:close"]}]}`, nil
	})
	if cardSide(ok.InlineCards) != "buy" {
		t.Fatalf("审过且无否决时应给买入: %v composite=%v", cardSide(ok.InlineCards), ok.Analysis.Composite)
	}
	if !ok.Debate.CommitteeDerived || ok.Debate.Round2Novelty == nil || *ok.Debate.Round2Novelty != 0 {
		t.Fatalf("两轮论点相同，新内容应为 0: %+v", ok.Debate)
	}
}

func TestSingleModelDebateIsLabelled(t *testing.T) {
	res := &DebateResult{Models: []string{"qwen"}}
	finalizeCommitteeMetrics(res)
	if !res.SingleModel {
		t.Fatal("同一模型自辩要标出来")
	}
	res = &DebateResult{Models: []string{"a", "b"}}
	finalizeCommitteeMetrics(res)
	if res.SingleModel {
		t.Fatal("两个模型不算单模型")
	}
}

func TestAskCardNeverSuggestsBuying(t *testing.T) {
	e := newEnv(fullModeReply)
	out, err := e.uc.AskStream(context.Background(), AskStreamInput{Symbol: "600519", Question: "最近有什么公告"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if side := cardSide(out.InlineCards); side != "watch" {
		t.Fatalf("追问没有研判，不能预填买入: %v", side)
	}
}

func TestThreadIsBoundToItsSymbol(t *testing.T) {
	e := newEnv(fullModeReply)
	run := func(sym string) *StreamRunOutcome {
		out, err := e.uc.AnalyzeStream(context.Background(), AnalyzeStreamInput{
			AnalyzeInput: AnalyzeInput{Symbol: sym, Phase: "WARM"}, Mode: "fast", ThreadID: "thr-x"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	run("600519")
	n := len(e.llm.calls)
	out := run("000001")
	if out.Analysis.Symbol != "000001.SZ" || out.InlineCards[0].Symbol != "000001.SZ" || len(e.llm.calls) == n {
		t.Fatalf("换股票必须重新研判: analysis=%s card=%s 新增调用=%d", out.Analysis.Symbol, out.InlineCards[0].Symbol, len(e.llm.calls)-n)
	}
}

func TestResumeRerunsDegradedStage(t *testing.T) {
	down := true
	e := newEnv(func(req llm.Request) (string, error) {
		if down {
			return "", llm.ErrUnavailable
		}
		return fullModeReply(req)
	})
	out, _ := e.uc.AnalyzeStream(context.Background(), AnalyzeStreamInput{
		AnalyzeInput: AnalyzeInput{Symbol: "600519", RuleScore: 60, Phase: "WARM"}, Mode: "standard", ThreadID: "thr-d"}, nil)
	if !out.Analysis.Degraded {
		t.Fatal("首跑应降级")
	}
	down = false
	again, err := e.uc.ResumeCheckpoint(context.Background(), "thr-d", nil)
	if err != nil || again.Analysis.Degraded {
		t.Fatalf("模型恢复后续跑应重算: %+v %v", again.Analysis, err)
	}
	if again.Analysis.DecisionID != again.DecisionID {
		t.Fatalf("研判编号应是本次的: %d / %d", again.Analysis.DecisionID, again.DecisionID)
	}
}

// 断点放久了，价格已经变了，续跑要重新取数；历史回放时点固定，不重取。
func TestStaleCheckpointReloadsFacts(t *testing.T) {
	for _, live := range []bool{true, false} {
		blk := &blockingLLM{started: make(chan struct{})}
		e := newEnv(nil)
		e.uc.llm = blk
		clock := time.Date(2026, 10, 8, 10, 0, 0, 0, tradecal.Shanghai())
		e.uc.now = func() time.Time { return clock }
		in := AnalyzeInput{Symbol: "600519", Phase: "WARM"}
		if !live {
			in.AsOf = clock.AddDate(0, 0, -30)
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			_, _ = e.uc.AnalyzeStream(ctx, AnalyzeStreamInput{AnalyzeInput: in, Mode: "fast", ThreadID: "thr-s"}, nil)
			close(done)
		}()
		<-blk.started
		cancel()
		<-done
		clock = clock.Add(40 * time.Minute)
		e.market.bars = append(risingBars(29), Bar{Time: clock, Open: 99, High: 99, Low: 99, Close: 99, Volume: 1, Amount: 1, AdjFactor: 1})
		l := &fakeLLM{reply: fullModeReply}
		e.uc.llm = l
		if _, err := e.uc.ResumeCheckpoint(context.Background(), "thr-s", nil); err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(allPrompts(l.calls), "99 元"); got != live {
			t.Fatalf("live=%v 重取数=%v", live, got)
		}
	}
}

func TestRunHasDeadline(t *testing.T) {
	e := newEnv(nil)
	e.uc.cfg.AnalyzeTimeout = 10 * time.Millisecond
	e.uc.llm = &blockingLLM{started: make(chan struct{})}
	var evs []SSEEvent
	out, err := e.uc.AnalyzeStream(context.Background(), AnalyzeStreamInput{
		AnalyzeInput: AnalyzeInput{Symbol: "600519", Phase: "WARM"}, Mode: "fast"}, collectEvents(&evs))
	if err != nil || out.Status != StatusPaused {
		t.Fatalf("模型挂起应到点停下: %+v %v", out, err)
	}
	for _, ev := range evs {
		if ev.Event == "paused" && ev.Data["reason"] == "timeout" {
			return
		}
	}
	t.Fatalf("缺超时原因: %+v", evs)
}

func TestReplayIsIsolated(t *testing.T) {
	e := newEnv(happyReply(map[string]int{"technical": 80, "news": 70, "capital": 60, "external": 50}))
	mv, pe := 1e10, 30.0
	e.market.info.CircMV, e.market.info.PE = &mv, &pe
	past := e.uc.now().AddDate(0, 0, -200)
	res, err := e.uc.Analyze(context.Background(), AnalyzeInput{Symbol: "600519", RuleScore: 60, Phase: "WARM", AsOf: past})
	if err != nil {
		t.Fatal(err)
	}
	rec := e.decisions.rows[res.DecisionID]
	if !res.Replay || res.LeakageRisk != "unknown" || rec.Kind != decisionReplay || rec.Confidence != nil {
		t.Fatalf("回放未隔离: %+v kind=%s conf=%v", res, rec.Kind, rec.Confidence)
	}
	if p := allPrompts(e.llm.calls); strings.Contains(p, "流通市值") || strings.Contains(p, "市盈率") {
		t.Fatal("股票档案只有当前值，回放时不能给模型看")
	}
	cut := past.AddDate(0, 0, 10)
	if leakageRisk(past, cut) != "high" || leakageRisk(cut.AddDate(0, 0, 1), cut) != "low" {
		t.Fatal("泄露风险判断不对")
	}
	live, _ := e.uc.Analyze(context.Background(), AnalyzeInput{Symbol: "600519", RuleScore: 60, Phase: "WARM", AsOf: e.uc.now().Add(-time.Minute)})
	if live.Replay || e.decisions.rows[live.DecisionID].Confidence == nil {
		t.Fatalf("盘中研判不是回放: %+v", live)
	}
}

func TestDegradedScoreIsNotAIConfidence(t *testing.T) {
	e := newEnv(func(llm.Request) (string, error) { return "", llm.ErrUnavailable })
	res, _ := e.uc.Analyze(context.Background(), AnalyzeInput{Symbol: "600519", RuleScore: 88, Phase: "WARM"})
	if rec := e.decisions.rows[res.DecisionID]; !res.Degraded || rec.Confidence != nil {
		t.Fatalf("降级时的 88 是规则分，不能记成 AI 分: %v", rec.Confidence)
	}
}

func TestPrevCloseDependsOnSession(t *testing.T) {
	d := func(n int) time.Time { return time.Date(2026, 11, n, 0, 0, 0, 0, tradecal.Shanghai()) }
	bars := []Bar{{Time: d(2), Close: 10}, {Time: d(3), Close: 11}}
	if f := prevCloseFact(bars, d(4).Add(10*time.Hour)); f[0].Value != 11 {
		t.Fatalf("盘中昨收应是上一根收盘: %+v", f)
	}
	if f := prevCloseFact(bars, d(3).Add(16*time.Hour)); f[0].Value != 10 {
		t.Fatalf("封盘后昨收应再前一根: %+v", f)
	}
}

type fakeCalib struct {
	rows []ScoredDecision
	bars map[string][]PriceBar
	err  error
}

func (f *fakeCalib) ScoredDecisions(context.Context, time.Time, int) ([]ScoredDecision, error) {
	return f.rows, f.err
}
func (f *fakeCalib) PriceBars(context.Context, []string, time.Time) (map[string][]PriceBar, error) {
	return f.bars, f.err
}

func TestTradableReturn(t *testing.T) {
	d := func(n int) time.Time { return time.Date(2026, 11, n, 0, 0, 0, 0, tradecal.Shanghai()) }
	b := func(day int, o, h, l, c, pre float64) PriceBar {
		return PriceBar{Day: d(day), Open: o, High: h, Low: l, Close: c, PreClose: pre, AdjFactor: 1}
	}
	ex := b(4, 5.2, 5.5, 5.1, 5.5, 5)
	ex.AdjFactor = 2
	for _, c := range []struct {
		name  string
		bars  []PriceBar
		want  float64
		state fillState
	}{
		{"次日收盘卖出并扣成本", []PriceBar{b(3, 10, 10.5, 9.9, 10.2, 10), b(4, 10.3, 11, 10.2, 10.8, 10.2)}, 0.077, fillOK},
		{"开盘封涨停买不到", []PriceBar{b(3, 11, 11, 11, 11, 10), b(4, 12, 12.1, 11.5, 12.1, 11)}, 0, fillBlocked},
		{"当日停牌", []PriceBar{b(4, 10, 10, 10, 10, 10)}, 0, fillBlocked},
		{"还没到可卖日", []PriceBar{b(3, 10, 10.5, 9.9, 10.2, 10)}, 0, fillPending},
		{"次日封死跌停顺延", []PriceBar{b(3, 10, 10, 9.8, 10, 10), b(4, 9, 9, 9, 9, 10), b(5, 8.5, 8.8, 8.2, 8.5, 9)}, -0.153, fillOK},
		{"封死跌停后还没有日线", []PriceBar{b(3, 10, 10, 9.8, 10, 10), b(4, 9, 9, 9, 9, 10)}, 0, fillPending},
		{"除权按因子折算", []PriceBar{b(3, 10, 10.5, 9.9, 10, 10), ex}, 0.097, fillOK},
	} {
		got, st := tradableReturn(c.bars, "600123.SH", "测试", "2026-11-03")
		if st != c.state || (st == fillOK && (got < c.want-1e-9 || got > c.want+1e-9)) {
			t.Errorf("%s: ret=%.4f state=%d", c.name, got, st)
		}
	}
}

func TestCalibrationNeverInventsProbability(t *testing.T) {
	e := newEnv(happyReply(map[string]int{"technical": 80, "news": 70, "capital": 60, "external": 50}))
	in := AnalyzeInput{Symbol: "600519", RuleScore: 60, Phase: "WARM"}
	res, _ := e.uc.Analyze(context.Background(), in)
	if c := res.Calibration; c == nil || c.Status != calibUnavailable || c.Prob != nil {
		t.Fatalf("没接样本: %+v", c)
	}

	repo := &fakeCalib{err: errors.New("db down")}
	e.uc.SetCalibration(repo)
	if err := e.uc.RefreshCalibration(context.Background()); err == nil {
		t.Fatal("取数失败要报错")
	}
	if c := e.uc.calibrate("m", "technical@v2", 70); c.Status != calibUnavailable || c.Prob != nil {
		t.Fatalf("取数失败: %+v", c)
	}

	// 同一只票一天研判 50 次只算一个样本
	at := time.Date(2026, 9, 8, 10, 0, 0, 0, tradecal.Shanghai())
	repo.err = nil
	for i := 0; i < 50; i++ {
		repo.rows = append(repo.rows, ScoredDecision{Symbol: "600123.SH", Score: 70, Model: "m", PromptVersion: "technical@v2", DecidedAt: at.Add(time.Duration(i) * time.Minute)})
	}
	day := func(n int) time.Time { return time.Date(2026, 9, n, 0, 0, 0, 0, tradecal.Shanghai()) }
	repo.bars = map[string][]PriceBar{"600123.SH": {
		{Day: day(9), Open: 10, High: 10.2, Low: 9.9, Close: 10.1, PreClose: 10, AdjFactor: 1},
		{Day: day(10), Open: 10.2, High: 10.6, Low: 10.1, Close: 10.5, PreClose: 10.1, AdjFactor: 1}}}
	if err := e.uc.RefreshCalibration(context.Background()); err != nil {
		t.Fatal(err)
	}
	c := e.uc.calibrate("m", "technical@v2", 70)
	if c.Status != calib.StatusInsufficient || c.Prob != nil || c.N != 1 || !strings.Contains(c.Reason, "1/200") {
		t.Fatalf("样本不足: %+v", c)
	}
	// 换了模型，旧样本不作数
	if c := e.uc.calibrate("m2", "technical@v2", 70); c.Status != calib.StatusInsufficient || c.N != 0 {
		t.Fatalf("队列隔离: %+v", c)
	}
}

func TestCalibrationEndToEnd(t *testing.T) {
	repo := &fakeCalib{bars: map[string][]PriceBar{}}
	day := time.Date(2026, 2, 2, 9, 0, 0, 0, tradecal.Shanghai())
	for n := 0; n < 130; n++ {
		for {
			if open, err := tradecal.Default.Open(day); err != nil {
				t.Skip(err)
			} else if open {
				break
			}
			day = day.AddDate(0, 0, 1)
		}
		next, err := tradecal.Default.NextOpen(day)
		if err != nil {
			t.Skip(err)
		}
		for k := 0; k < 10; k++ {
			sym := fmt.Sprintf("600%03d.SH", (n*10+k)%1000)
			score := 40 + float64(k)*5
			c := 9.8
			if (n*7+k*3)%10 < k { // 分数越高，赢的比例越高
				c = 10.5
			}
			repo.rows = append(repo.rows, ScoredDecision{Symbol: sym, Score: score, Model: "m", PromptVersion: "technical@v2", DecidedAt: day})
			repo.bars[sym] = append(repo.bars[sym],
				PriceBar{Day: shDate(day), Open: 10, High: 10.2, Low: 9.9, Close: 10, PreClose: 10, AdjFactor: 1},
				PriceBar{Day: shDate(next), Open: 10, High: 10.6, Low: 9.8, Close: c, PreClose: 10, AdjFactor: 1})
		}
		day = day.AddDate(0, 0, 2) // 隔日取样，避免同股日线重叠
	}
	e := newEnv(nil)
	e.uc.SetCalibration(repo)
	if err := e.uc.RefreshCalibration(context.Background()); err != nil {
		t.Fatal(err)
	}
	hi, lo := e.uc.calibrate("m", "technical@v2", 80), e.uc.calibrate("m", "technical@v2", 45)
	if hi.Prob == nil || lo.Prob == nil || *hi.Prob-*lo.Prob < 0.4 || *hi.Low >= *hi.Prob || *hi.High <= *hi.Prob {
		t.Fatalf("hi=%+v lo=%+v", hi, lo)
	}
	if c := e.uc.calibrate("m", "technical@v2", 99); c.Status != "out_of_range" || c.Prob != nil {
		t.Fatalf("没见过的分数: %+v", c)
	}
	raw, err := json.Marshal(e.uc.Calibration())
	if err != nil || !strings.Contains(string(raw), `"bins"`) || !strings.Contains(string(raw), `"win_rate"`) {
		t.Fatalf("报告要带可靠性曲线: %v %s", err, raw)
	}
}
