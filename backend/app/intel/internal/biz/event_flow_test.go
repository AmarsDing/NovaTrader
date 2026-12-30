package biz

import (
	"context"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"server/pkg/tradecal"

	"github.com/go-kratos/kratos/v2/log"
)

func newImpactUsecase(now time.Time) (*Usecase, *fullMemStore) {
	st := newFullMemStore()
	u := NewUsecase(st, nil, nil, log.DefaultLogger)
	u.Now = func() time.Time { return now }
	_, _ = u.EnsureSeedCausalGraph(context.Background())
	return u, st
}

var flowNow = time.Date(2026, 12, 24, 10, 30, 0, 0, tradecal.Shanghai())

func TestNarrativePITExcludesFutureVersions(t *testing.T) {
	u, st := newImpactUsecase(flowNow)
	cutoff := flowNow.Add(-24 * time.Hour)
	st.threads[1] = &NarrativeThread{ID: 1, CreatedAt: cutoff, UpdatedAt: cutoff}
	st.threads[2] = &NarrativeThread{ID: 2, CreatedAt: flowNow, UpdatedAt: flowNow}
	st.threads[3] = &NarrativeThread{ID: 3, CreatedAt: cutoff, UpdatedAt: flowNow}
	st.threads[4] = &NarrativeThread{ID: 4, CreatedAt: cutoff}
	st.threads[5] = &NarrativeThread{ID: 5, UpdatedAt: cutoff}
	ctx := context.Background()
	rows, err := u.ListNarratives(ctx, NarrativeFilter{Now: cutoff})
	if err != nil || len(rows) != 1 || rows[0].ID != 1 {
		t.Fatalf("unexpected PIT result: %+v, %v", rows, err)
	}
	st.profiles[4] = &EventImpactProfile{ID: 4, CreatedAt: cutoff, UpdatedAt: flowNow}
	if _, err := u.GetEventImpactRef(ctx, EventRef{ID: 4, Type: EventIDProfile}, cutoff); err != ErrNotFound {
		t.Fatalf("future profile should be hidden: %v", err)
	}
}

func analyze(t *testing.T, u *Usecase, in EventAnalyzeInput) *EventImpactProfile {
	t.Helper()
	if in.PublishTime.IsZero() {
		in.PublishTime = u.Now()
	}
	p, err := u.AnalyzeAndPersistEvent(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestNeutralEventHasNoDirection(t *testing.T) {
	for _, title := range []string{"2025年年度股东大会决议公告", "关于公司股票停牌的公告"} {
		u, st := newImpactUsecase(flowNow)
		st.positions = []HoldingPosition{{Book: "paper", Symbol: "600519.SH", Quantity: 100, CurrentPrice: floatPtr(10)}}
		st.links = map[int][]string{1: {"600519.SH"}}
		p := analyze(t, u, EventAnalyzeInput{ClusterID: 1, Title: title, Kind: KindAnnouncement, Source: "cninfo", Importance: 3})
		if p.InitialMagnitude != nil || p.Direction != nil || p.CurrentDecay != nil {
			t.Errorf("%s: magnitude=%v direction=%v, want nil", title, p.InitialMagnitude, p.Direction)
		}
		rep, err := u.ComputeHoldingShock(context.Background(), "paper", flowNow, 72)
		if err != nil {
			t.Fatal(err)
		}
		if it := rep.Items[0]; it.NetShockScore != nil || it.ShockLabel != "unexposed" {
			t.Errorf("%s: label=%s score=%v", title, it.ShockLabel, it.NetShockScore)
		}
	}
}

func TestEscalationRaisesPosterior(t *testing.T) {
	u, _ := newImpactUsecase(flowNow)
	prev, key := 0.5, ""
	for i, title := range []string{"伊朗向以色列发射导弹", "以色列空袭伊朗核设施", "中东局势升级 多国撤侨", "中东战争全面爆发"} {
		p := analyze(t, u, EventAnalyzeInput{ClusterID: i + 1, Title: title, Kind: KindFlash, Source: "reuters", Sentiment: -0.8, Importance: 5})
		if post := *p.Narrative.PosteriorProb; post <= prev {
			t.Fatalf("%s: posterior %.3f must rise above %.3f", title, post, prev)
		} else {
			prev = post
		}
		if key != "" && p.Narrative.ThreadKey != key {
			t.Fatalf("same conflict split into %s and %s", key, p.Narrative.ThreadKey)
		}
		key = p.Narrative.ThreadKey
	}
	p := analyze(t, u, EventAnalyzeInput{ClusterID: 9, Title: "以色列与伊朗达成停火协议，中东局势缓和", Kind: KindFlash, Source: "reuters", Sentiment: 0.7, Importance: 5, ThreadKey: key})
	if post := *p.Narrative.PosteriorProb; post >= prev {
		t.Fatalf("a ceasefire must lower the escalation posterior: %.3f -> %.3f", prev, post)
	}
	// 同一簇重跑不再更新信念，也不再压低新颖度。
	again := analyze(t, u, EventAnalyzeInput{ClusterID: 9, Title: "以色列与伊朗达成停火协议，中东局势缓和", Kind: KindFlash, Source: "reuters", Sentiment: 0.7, Importance: 5, ThreadKey: key})
	if *again.Narrative.PosteriorProb != *p.Narrative.PosteriorProb || *again.NoveltyScore != *p.NoveltyScore {
		t.Fatalf("replay changed belief %.3f -> %.3f, novelty %.1f -> %.1f", *p.Narrative.PosteriorProb, *again.Narrative.PosteriorProb, *p.NoveltyScore, *again.NoveltyScore)
	}
}

func TestUnrelatedCompaniesDoNotShareNarrative(t *testing.T) {
	u, _ := newImpactUsecase(flowNow)
	keys := map[string]bool{}
	for i := 0; i < 12; i++ {
		in := EventAnalyzeInput{ClusterID: i + 1, Title: fmt.Sprintf("第%d家公司业绩预告预增", i), Kind: KindAnnouncement, Source: "cninfo", Sentiment: 0.3, Importance: 3}
		if i%2 == 0 {
			in.Subjects = []string{fmt.Sprintf("60000%d.SH", i/2)}
		}
		p := analyze(t, u, in)
		keys[p.Narrative.ThreadKey] = true
		if *p.NoveltyScore != 100 {
			t.Fatalf("company %d: novelty %.1f diluted by other companies", i, *p.NoveltyScore)
		}
	}
	if len(keys) != 12 {
		t.Fatalf("threads = %d, want 12", len(keys))
	}
	// 同一家公司的后续仍归到一条线。
	p := analyze(t, u, EventAnalyzeInput{ClusterID: 99, Title: "业绩预告修正 继续预增", Kind: KindAnnouncement, Source: "cninfo", Sentiment: 0.3, Importance: 3, Subjects: []string{"600000.SH"}})
	if !keys[p.Narrative.ThreadKey] {
		t.Fatalf("follow-up of the same company opened a new thread %s", p.Narrative.ThreadKey)
	}
}

func shockOf(t *testing.T, titles []string) HoldingShockItem {
	t.Helper()
	u, st := newImpactUsecase(flowNow)
	st.positions = []HoldingPosition{{Book: "paper", Symbol: "600030.SH", Quantity: 100, CurrentPrice: floatPtr(10), Sectors: []string{"证券"}}}
	for i, title := range titles {
		analyze(t, u, EventAnalyzeInput{ClusterID: i + 1, Title: title, Kind: KindFlash, Source: "eastmoney", Sentiment: 0.6, Importance: 5})
	}
	rep, err := u.ComputeHoldingShock(context.Background(), "paper", flowNow, 72)
	if err != nil {
		t.Fatal(err)
	}
	return rep.Items[0]
}

func TestRepeatedNewsCountsOnce(t *testing.T) {
	one := shockOf(t, []string{"央行宣布降准0.5个百分点"})
	same := make([]string, 20)
	for i := range same {
		same[i] = "央行宣布降准0.5个百分点"
	}
	twenty := shockOf(t, same)
	if one.NetShockScore == nil || *one.NetShockScore <= 0 || *twenty.NetShockScore != *one.NetShockScore {
		t.Fatalf("20 reprints = %v, one = %v", derefFloat(twenty.NetShockScore), derefFloat(one.NetShockScore))
	}
	// 换了说法的转载也只能小幅加分，且有上限。
	mixed := shockOf(t, append(same[:5:5], "重磅!央行降准50个基点 万亿资金来了", "存款准备金率下调 长期流动性释放约1万亿元"))
	if *mixed.NetShockScore > 1.45**one.NetShockScore {
		t.Fatalf("rewrites inflate the score: %v vs %v", *mixed.NetShockScore, *one.NetShockScore)
	}
	if len(twenty.Drivers) != 20 || twenty.Drivers[1].CountedWeight != 0 || twenty.Drivers[1].DuplicateOf == nil {
		t.Fatalf("reprints must stay listed but marked: %+v", twenty.Drivers[1])
	}
}

func TestHoldingShockRespectsAsOfAndHorizon(t *testing.T) {
	u, st := newImpactUsecase(flowNow)
	st.positions = []HoldingPosition{{Book: "paper", Symbol: "600519.SH", Quantity: 100, CurrentPrice: floatPtr(10)}}
	st.links = map[int][]string{1: {"600519.SH"}, 2: {"600519.SH"}}
	analyze(t, u, EventAnalyzeInput{ClusterID: 1, Title: "公司被立案调查", Kind: KindAnnouncement, Source: "cninfo", Sentiment: -0.9, Importance: 5})
	rep, err := u.ComputeHoldingShock(context.Background(), "paper", flowNow.Add(-7*24*time.Hour), 72)
	if err != nil {
		t.Fatal(err)
	}
	if rep.ExposedHoldingCount != 0 {
		t.Fatalf("a replay of last week saw today's event: %+v", rep.Items[0].Drivers)
	}
	// 半衰期 10 天的立案，过了 72 小时窗口仍应计入。
	rep, err = u.ComputeHoldingShock(context.Background(), "paper", flowNow.Add(8*24*time.Hour), 72)
	if err != nil {
		t.Fatal(err)
	}
	if rep.ExposedHoldingCount != 1 || *rep.Items[0].NetShockScore >= -5 {
		t.Fatalf("a structural event vanished after 72h: %+v", rep.Items[0])
	}
}

func TestCalibrateNeedsUnambiguousID(t *testing.T) {
	ctx := context.Background()
	u, st := newImpactUsecase(flowNow)
	a := analyze(t, u, EventAnalyzeInput{ClusterID: 7001, Title: "甲公司中标大单", Kind: KindAnnouncement, Source: "cninfo", Sentiment: 0.3, Importance: 2})
	b := analyze(t, u, EventAnalyzeInput{ClusterID: a.ID, Title: "乙公司中标大单", Kind: KindAnnouncement, Source: "cninfo", Sentiment: 0.3, Importance: 2})
	tier := CredibilityT4
	if _, err := u.CalibrateEventImpact(ctx, a.ID, EventCalibrationInput{CredibilityTier: &tier}); err == nil {
		t.Fatal("an ambiguous id must be refused, not guessed")
	}
	got, err := u.CalibrateEventImpact(ctx, a.ID, EventCalibrationInput{CredibilityTier: &tier, IDType: EventIDProfile})
	if err != nil || got.ClusterID != 7001 {
		t.Fatalf("profile id must hit cluster 7001, got %+v err=%v", got, err)
	}
	if st.profiles[b.ID].HumanVerified {
		t.Fatal("the other event was modified")
	}
	if _, err := u.CalibrateEventImpact(ctx, a.ID, EventCalibrationInput{IDType: "bogus"}); err == nil {
		t.Fatal("unknown id_type accepted")
	}
	// 人工校准过的画像不会被重跑覆盖。
	again := analyze(t, u, EventAnalyzeInput{ClusterID: 7001, Title: "甲公司中标大单", Kind: KindAnnouncement, Source: "cninfo", Sentiment: 0.3, Importance: 2})
	if again.CredibilityTier != CredibilityT4 || !again.HumanVerified {
		t.Fatalf("human calibration overwritten: %+v", again)
	}
}

func TestPropagationNeverFabricatesHistory(t *testing.T) {
	u, _ := newImpactUsecase(flowNow)
	p := analyze(t, u, EventAnalyzeInput{ClusterID: 1, Title: "国际油价持续下跌 布伦特原油跌破60美元", Kind: KindNews, Source: "cls", Sentiment: 0, Importance: 4})
	if len(p.Propagations) == 0 {
		t.Fatal("a named commodity move must propagate even with zero sentiment")
	}
	for _, h := range p.Propagations {
		if h.HistCarT1 != nil || h.HistCarT5 != nil || h.HistWinRate != nil || !h.Insufficient {
			t.Fatalf("history without measured returns: %+v", h)
		}
		if h.TargetKey == "sw2:oil_gas_extract" && h.Direction != -1 {
			t.Fatalf("falling oil must hurt producers, got %+d", h.Direction)
		}
	}
	q := analyze(t, u, EventAnalyzeInput{ClusterID: 2, Title: "国际原油市场周报", Kind: KindNews, Source: "cls", Sentiment: 0.5, Importance: 4})
	if len(q.Propagations) != 0 {
		t.Fatalf("no direction, no propagation: %d hits", len(q.Propagations))
	}
	if math.IsNaN(*p.HalfLifeHours) || !strings.HasPrefix(p.Narrative.ThreadKey, "thread:commodity_energy_oil_gas:cmdty:crude_oil:") {
		t.Fatalf("thread key = %s", p.Narrative.ThreadKey)
	}
}

func TestRedAlertKeepsDirection(t *testing.T) {
	u, _ := newImpactUsecase(flowNow)
	analyze(t, u, EventAnalyzeInput{ClusterID: 5001, Title: "公司被立案调查", Kind: KindAnnouncement, Source: "cninfo", Sentiment: -0.7, Importance: 4})
	got, err := u.CalibrateEventImpact(context.Background(), 5001, EventCalibrationInput{InitialMagnitude: floatPtr(90), ReasonCode: ReasonRedAlert, IDType: EventIDCluster})
	if err != nil || *got.InitialMagnitude != -90 {
		t.Fatalf("red alert on an investigation = %+v err=%v, want -90", got, err)
	}
}
