package data_test

import (
	"context"
	"math"
	"testing"
	"time"

	"server/app/intel/internal/biz"
	"server/app/intel/internal/data"
	"server/ent"
	"server/pkg/impact"
	"server/pkg/tradecal"

	"github.com/go-kratos/kratos/v2/log"
)

func TestImpactLabAgainstPostgres(t *testing.T) { impactLabRoundTrip(t, openTestDB(t)) }

func ptr[T any](v T) *T { return &v }

func impactLabRoundTrip(t *testing.T, client *ent.Client) {
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, del := range []func(context.Context) (int, error){
		client.EventAbnormalReturn.Delete().Exec, client.EventImpactCoef.Delete().Exec, client.EventImpactForecast.Delete().Exec,
		client.EventImpactSettlement.Delete().Exec, client.CompanyExposure.Delete().Exec, client.OverseasQuote.Delete().Exec,
		client.MarketSentiment.Delete().Exec, client.MarginMarket.Delete().Exec, client.Sector.Delete().Exec, client.SectorHeat.Delete().Exec,
		client.EventImpactProfile.Delete().Exec, client.EventPropagationHit.Delete().Exec, client.CausalGraphNode.Delete().Exec,
	} {
		_, err := del(ctx)
		must(err)
	}
	r := data.NewRepo(client, log.DefaultLogger).(biz.ImpactLabStore)
	pgDay := func(t time.Time) time.Time { return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC) }
	sh := tradecal.Shanghai()
	day := time.Date(2026, 12, 10, 0, 0, 0, 0, sh)
	now := day.Add(18*time.Hour + 40*time.Minute)

	// 明细：同键覆盖，算不出的保持 NULL。
	row := biz.AbnormalReturn{ProfileID: 1, Symbol: "600000.SH", Horizon: 5, Direction: -1, AvailableAt: day, Day0: day, EventStatus: impact.StatusNotMature, TradableStatus: impact.StatusNotMature}
	done := row
	done.CarEvent, done.EntryDate, done.EventStatus = ptr(-0.03), &day, impact.StatusOK
	must(r.SaveAbnormalReturns(ctx, []biz.AbnormalReturn{row, row}))
	must(r.SaveAbnormalReturns(ctx, []biz.AbnormalReturn{done}))
	ar, err := client.EventAbnormalReturn.Query().All(ctx)
	must(err)
	if len(ar) != 1 || ar[0].CarEvent == nil || ar[0].CarTradable != nil || ar[0].EntryDate.Format("2006-01-02") != "2026-12-10" {
		t.Fatalf("abnormal return = %+v", ar)
	}

	// 系数：旧版本保留，只读最新版。
	coef := func(version string, to time.Time, post float64) biz.CoefRow {
		return biz.CoefRow{Coef: impact.Coef{Path: []string{"CORP", "CORP_CAPITAL_ACTION"}, N: 90, Dates: 70, Post: post, Grade: impact.GradeA}, Version: version, Category: "CORP", Horizon: 5, Kind: biz.CoefAct, TrainTo: to}
	}
	must(r.SaveCoefs(ctx, []biz.CoefRow{coef("local-20261210", day, -0.01)}))
	must(r.SaveCoefs(ctx, []biz.CoefRow{coef("local-20261211", day.AddDate(0, 0, 1), -0.02)}))
	must(r.SaveCoefs(ctx, []biz.CoefRow{coef("local-20261211", day.AddDate(0, 0, 1), -0.03)}))
	cs, err := r.LatestCoefs(ctx, "CORP")
	must(err)
	if len(cs) != 1 || cs[0].Post != -0.03 || len(cs[0].Path) != 2 || cs[0].HalfLife != nil {
		t.Fatalf("coefs = %+v", cs)
	}
	if n, _ := client.EventImpactCoef.Query().Count(ctx); n != 2 {
		t.Errorf("%d versions kept, want 2", n)
	}

	// 预测：封存摘要经过库里的微秒精度仍能核对；重插不改；到期后只对账一次。
	f, err := impact.Freeze(impact.Forecast{ID: "1:600000.SH:20261210", EventID: "1", Symbol: "600000.SH", Type: "CORP|CORP_CAPITAL_ACTION", CoefVersion: "local-20261211",
		IssuedAt: now.Add(123456 * time.Microsecond), Horizon: 5, DueAt: day.AddDate(0, 0, 7).Add(15 * time.Hour), PointBP: -81.23456789, Lo80: -500.1, Hi80: 333.3, ProbPositive: 0.41234567, Action: impact.ActionBlock})
	must(err)
	fr := biz.ForecastRow{Forecast: f, Side: -1, Grade: "A", Title: "减持"}
	n, err := r.InsertForecasts(ctx, []biz.ForecastRow{fr, fr})
	must(err)
	fr.PointBP = 999
	again, err := r.InsertForecasts(ctx, []biz.ForecastRow{fr})
	must(err)
	if n != 1 || again != 0 {
		t.Fatalf("inserted %d then %d", n, again)
	}
	if due, _ := r.DueForecasts(ctx, now, 10); len(due) != 0 {
		t.Errorf("not due yet: %+v", due)
	}
	later := day.AddDate(0, 0, 8)
	due, err := r.DueForecasts(ctx, later, 10)
	must(err)
	if len(due) != 1 || !due[0].Verify() || due[0].PointBP != f.PointBP || due[0].Side != -1 {
		t.Fatalf("due = %+v", due)
	}
	must(r.InsertSettlement(ctx, f.ID, impact.StatusOK, ptr(-120.5), later))
	must(r.InsertSettlement(ctx, f.ID, impact.StatusSuspended, nil, later))
	if due, _ = r.DueForecasts(ctx, later, 10); len(due) != 0 {
		t.Errorf("settled twice: %+v", due)
	}
	list, err := r.ListForecasts(ctx, day.AddDate(0, 0, -30), 0)
	must(err)
	if len(list) != 1 || list[0].Status != impact.StatusOK || *list[0].RealizedBP != -120.5 {
		t.Fatalf("list = %+v", list)
	}

	// 暴露：还没公布的看不到，同类只取最新一期。
	for _, e := range []biz.CompanyExposure{
		{Symbol: "002475.SZ", Type: "us_revenue", Value: 0.3, Period: day.AddDate(-2, 0, 0), Source: "旧年报", AvailableAt: day.AddDate(-1, 0, 0)},
		{Symbol: "002475.SZ", Type: "us_revenue", Value: 0.4, Period: day.AddDate(-1, 0, 0), Source: "年报", AvailableAt: day.AddDate(0, -6, 0)},
		{Symbol: "002475.SZ", Type: "us_revenue", Value: 0.9, Period: day.AddDate(0, -1, 0), Source: "未公布", AvailableAt: day.AddDate(0, 0, 5)},
	} {
		must(r.SaveExposure(ctx, e))
	}
	ex, err := r.ListExposures(ctx, []string{"002475.SZ"}, now)
	must(err)
	if len(ex) != 1 || ex[0].Value != 0.4 {
		t.Fatalf("exposures = %+v", ex)
	}

	// 外盘、情绪、融资、行业日线。
	must(client.OverseasQuote.Create().SetCode("SPX").SetTradeDate(day).SetClose(6000).SetAsOf(now).Exec(ctx))
	must(client.OverseasQuote.Create().SetCode("SPX").SetTradeDate(day.AddDate(0, 0, -1)).SetAsOf(now).Exec(ctx))
	q, err := r.LoadOverseasCloses(ctx, []string{"SPX"}, day.AddDate(0, 0, -5), now)
	must(err)
	if len(q["SPX"]) != 1 || !q["SPX"][0].Day.Equal(day) {
		t.Fatalf("overseas = %+v", q)
	}
	for _, at := range []int{10, 15} {
		must(client.MarketSentiment.Create().SetTradeDate(pgDay(day)).SetAsOf(day.Add(time.Duration(at) * time.Hour)).SetAdvance(100 * at).SetDecline(1000).SetAmount(1e12).SetPhase("warm").Exec(ctx))
		must(client.SectorHeat.Create().SetSectorCode("BK1").SetTradeDate(pgDay(day)).SetAsOf(day.Add(time.Duration(at) * time.Hour)).SetAvgPct(float64(at) / 10).SetMemberCount(30).SetLeaderSymbol("002475.SZ").Exec(ctx))
	}
	must(client.MarketSentiment.Create().SetTradeDate(pgDay(day.AddDate(0, 0, -1))).SetAsOf(day.AddDate(0, 0, -1).Add(15 * time.Hour)).SetPhase("warm").Exec(ctx))
	must(client.Sector.Create().SetCode("BK1").SetName("消费电子").SetKind("industry").Exec(ctx))
	prev := day.AddDate(0, 0, -1)
	must(client.MarginMarket.Create().SetTradeDate(pgDay(prev)).SetExchange("SSE").SetRzmre(5e9).SetRzche(4e9).Exec(ctx))
	must(client.MarginMarket.Create().SetTradeDate(pgDay(prev)).SetExchange("SZSE").SetRzmre(3e9).SetRzche(4.5e9).Exec(ctx))
	must(client.MarginMarket.Create().SetTradeDate(pgDay(day)).SetExchange("SSE").SetRzmre(5e9).SetRzche(4e9).Exec(ctx))
	pulse, err := r.LoadPulseDays(ctx, day.AddDate(0, 0, -5), now)
	must(err)
	if len(pulse) != 2 || pulse[0].Advance != nil || pulse[0].MarginNetBuy == nil || math.Abs(*pulse[0].MarginNetBuy+5e8) > 1 || *pulse[1].Advance != 1500 || pulse[1].MarginNetBuy != nil {
		t.Fatalf("pulse = %+v", pulse)
	}
	bars, err := r.LoadSectorBars(ctx, []string{"消费电子"}, day.AddDate(0, 0, -5), now)
	must(err)
	if b := bars["消费电子"]; len(b) != 1 || b[0].Close != 101.5 {
		t.Fatalf("sector bars = %+v", bars)
	}
	if early, _ := r.LoadSectorBars(ctx, []string{"消费电子"}, day.AddDate(0, 0, -5), day.Add(11*time.Hour)); len(early["消费电子"]) != 0 {
		t.Errorf("intraday average used as a close: %+v", early)
	}
	st, err := r.SectorStocks(ctx, []string{"消费电子"}, now)
	must(err)
	if len(st["消费电子"]) != 1 || st["消费电子"][0].Role != "leader" {
		t.Fatalf("sector stocks = %+v", st)
	}

	// 宏观类历史事件：发布时刻取自簇首新闻，一跳行业取图谱键。
	pub := day.AddDate(0, 0, -3).Add(9 * time.Hour)
	news, err := client.NewsSentiment.Create().SetNewsTitle("加征关税").SetSource("xinhua").SetContentHash("impact-lab").SetPublishTime(pub).SetReceivedAt(pub.Add(time.Minute)).Save(ctx)
	must(err)
	cl, err := client.IntelCluster.Create().SetTitle("加征关税").SetHeadNewsID(news.ID).SetFirstSeen(pub).SetLastSeen(pub).Save(ctx)
	must(err)
	p, err := client.EventImpactProfile.Create().SetClusterID(cl.ID).SetTaxonomyCode("GEO_TARIFF_SANCTION").SetInitialMagnitude(-60).SetCredibilityTier(biz.CredibilityT1).SetCreatedAt(pub).Save(ctx)
	must(err)
	node, err := client.CausalGraphNode.Create().SetNodeKey("sw2:consumer_elec").SetNodeType("sector").SetName("消费电子").SetValidFrom(pub).Save(ctx)
	must(err)
	must(client.EventPropagationHit.Create().SetProfileID(p.ID).SetTargetNodeID(node.ID).SetHopCount(1).SetDirection(-1).SetPropagatedScore(0.5).Exec(ctx))
	ev, err := r.ListHistoricalTopicEvents(ctx, "GEO", day.AddDate(-1, 0, 0), now, 100)
	must(err)
	if len(ev) != 1 || ev[0].Direction != -1 || ev[0].Sectors["sw2:consumer_elec"] != -1 || !ev[0].AvailableAt.Equal(pub.Add(time.Minute)) {
		t.Fatalf("topic events = %+v", ev)
	}
}
