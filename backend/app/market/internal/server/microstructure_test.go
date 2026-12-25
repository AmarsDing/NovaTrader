package server

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"server/app/market/internal/biz"
	"server/app/market/internal/service"
	"server/conf"
	"server/pkg/internalhttp/internalhttptest"
	"server/pkg/market"
	"server/pkg/tradecal"

	"github.com/go-kratos/kratos/v2/log"
)

type stubMarketRepo struct {
	stocks        []market.StockInfo
	basic         biz.StockBasicRow
	secBasics     []biz.SecurityBasicRow
	barsByFreq    map[string][]biz.BarRow
	barsMulti     map[string][]biz.BarRow
	factorsAt     []biz.FactorRecord
	boardsByDay   map[string][]market.LimitBoard
	dailyBars     map[string]map[string]market.DayBar
	members       map[string][]string
	sectorNames   map[string]string
	sectorHeats   []market.SectorHeat
	sealed        map[string]int
}

func (s *stubMarketRepo) LoadStocks(context.Context) ([]market.StockInfo, error) { return s.stocks, nil }
func (s *stubMarketRepo) StockBasic(context.Context, string) (biz.StockBasicRow, error) {
	return s.basic, nil
}
func (s *stubMarketRepo) SecurityBasics(context.Context, []string) ([]biz.SecurityBasicRow, time.Time, error) {
	return s.secBasics, time.Time{}, nil
}
func (s *stubMarketRepo) DailyHistory(context.Context, time.Time, int) (map[string][]market.DayBar, error) {
	return nil, nil
}
func (s *stubMarketRepo) SealedOn(context.Context, time.Time) (map[string]int, error) {
	return s.sealed, nil
}
func (s *stubMarketRepo) ClosePhase(context.Context, time.Time) (market.Phase, error) {
	return market.PhaseWarm, nil
}
func (s *stubMarketRepo) Config(context.Context, string) (string, error)               { return "", nil }
func (s *stubMarketRepo) SaveMinuteBars(context.Context, []market.Bar, map[string]float64) error {
	return nil
}
func (s *stubMarketRepo) SaveDailyIfAbsent(context.Context, []market.DayBar) error { return nil }
func (s *stubMarketRepo) SaveFactors(context.Context, time.Time, string, []market.FactorRow) error {
	return nil
}
func (s *stubMarketRepo) SaveBoards(context.Context, []market.LimitBoard) error  { return nil }
func (s *stubMarketRepo) SaveSentiment(context.Context, market.Sentiment) error  { return nil }
func (s *stubMarketRepo) SentimentTrail(context.Context, time.Time) ([]market.Sentiment, error) {
	return nil, nil
}
func (s *stubMarketRepo) SaveIntradayAlerts(context.Context, time.Time, []market.Alert) error {
	return nil
}
func (s *stubMarketRepo) IntradayAlertsOn(context.Context, time.Time, float64, []string) ([]biz.IntradayAlertRow, error) {
	return nil, nil
}
func (s *stubMarketRepo) SaveSectorHeat(context.Context, time.Time, time.Time, []market.SectorHeat) error {
	return nil
}
func (s *stubMarketRepo) SectorMembers(context.Context, time.Time) (map[string][]string, map[string]string, error) {
	return s.members, s.sectorNames, nil
}
func (s *stubMarketRepo) SectorMembership(context.Context, []string, time.Time) ([]biz.SectorMembershipRow, error) {
	return nil, nil
}
func (s *stubMarketRepo) MoneyFlows(context.Context, time.Time, int) (map[string][]market.Flow, error) {
	return nil, nil
}
func (s *stubMarketRepo) DayAmounts(context.Context, time.Time) (map[string]float64, error) {
	return nil, nil
}
func (s *stubMarketRepo) LhbSeats(context.Context, time.Time) (map[string][]market.Seat, error) {
	return nil, nil
}
func (s *stubMarketRepo) SeatTags(context.Context) (map[string]string, error) { return nil, nil }
func (s *stubMarketRepo) EnsureDefaults(context.Context) error                { return nil }
func (s *stubMarketRepo) OverseasQuotes(context.Context, time.Time) ([]market.Quote, error) {
	return nil, nil
}
func (s *stubMarketRepo) OverseasMappings(context.Context) ([]market.Mapping, error) {
	return nil, nil
}
func (s *stubMarketRepo) Bars(_ context.Context, _ string, freq string, _, _ time.Time, _ int) ([]biz.BarRow, error) {
	return s.barsByFreq[freq], nil
}
func (s *stubMarketRepo) BarsMulti(_ context.Context, _ []string, freq string, _, _ time.Time) (map[string][]biz.BarRow, error) {
	if freq == "1d" {
		return s.barsMulti, nil
	}
	return nil, nil
}
func (s *stubMarketRepo) FinanceBriefRows(context.Context, string, int) ([]biz.FinanceBriefRow, error) {
	return nil, nil
}
func (s *stubMarketRepo) FactorsAt(context.Context, time.Time, string, time.Time, []string) ([]biz.FactorRecord, error) {
	return s.factorsAt, nil
}
func (s *stubMarketRepo) SentimentAt(context.Context, time.Time, time.Time) (market.Sentiment, bool, error) {
	return market.Sentiment{}, false, nil
}
func (s *stubMarketRepo) Boards(_ context.Context, day time.Time, _, _ string) ([]market.LimitBoard, error) {
	return s.boardsByDay[day.Format("2006-01-02")], nil
}
func (s *stubMarketRepo) SectorHeatAt(context.Context, time.Time, time.Time, int) ([]market.SectorHeat, error) {
	return s.sectorHeats, nil
}
func (s *stubMarketRepo) DailyBarDays(context.Context, time.Time, time.Time) ([]biz.DailyBarDay, error) {
	return nil, nil
}
func (s *stubMarketRepo) DailyBarsOn(_ context.Context, day time.Time) (map[string]market.DayBar, error) {
	return s.dailyBars[day.Format("2006-01-02")], nil
}
func (s *stubMarketRepo) SaveIssues(context.Context, []biz.QualityIssue) error { return nil }
func (s *stubMarketRepo) PremiumRows(context.Context, time.Time) ([]biz.PremiumRow, error) {
	return nil, nil
}
func (s *stubMarketRepo) PremiumRange(context.Context, time.Time, time.Time) ([]biz.PremiumRow, error) {
	return nil, nil
}
func (s *stubMarketRepo) SavePremiums(context.Context, []biz.PremiumRow) error { return nil }
func (s *stubMarketRepo) BreadthRange(context.Context, time.Time, time.Time) ([]biz.BreadthRecord, error) {
	return nil, nil
}
func (s *stubMarketRepo) SaveBreadth(context.Context, biz.BreadthDay) error { return nil }
func (s *stubMarketRepo) LhbSeatRange(context.Context, time.Time, time.Time) ([]biz.SeatRecord, error) {
	return nil, nil
}
func (s *stubMarketRepo) SaveSeatStats(context.Context, []biz.SeatStatRow) error { return nil }
func (s *stubMarketRepo) SeatStatsRows(context.Context, time.Time) ([]biz.SeatStatRow, error) {
	return nil, nil
}
func (s *stubMarketRepo) ReportEstimateRows(context.Context, string, time.Time, time.Time) ([]biz.ReportEstimateItem, error) {
	return nil, nil
}
func (s *stubMarketRepo) SaveRegimeSnapshot(context.Context, biz.RegimeSnapshot) error { return nil }
func (s *stubMarketRepo) LatestRegimeSnapshot(context.Context) (*biz.RegimeSnapshot, error) {
	return nil, nil
}
func (s *stubMarketRepo) RegimeHistory(context.Context, time.Time, time.Time, int) ([]biz.RegimeSnapshot, error) {
	return nil, nil
}
func (s *stubMarketRepo) SaveLhbSeatProfiles(context.Context, []biz.LhbSeatProfile) error {
	return nil
}
func (s *stubMarketRepo) ListLhbSeatProfiles(context.Context, string, int) ([]biz.LhbSeatProfile, error) {
	return nil, nil
}

type stubSnaps struct {
	all []market.Snapshot
}

func (s *stubSnaps) All(context.Context) ([]market.Snapshot, error) { return s.all, nil }
func (s *stubSnaps) GetOne(_ context.Context, sym string) (*market.Snapshot, error) {
	for i := range s.all {
		if s.all[i].Symbol == sym {
			cp := s.all[i]
			return &cp, nil
		}
	}
	return nil, nil
}
func (s *stubSnaps) GetMany(context.Context, []string) ([]market.Snapshot, error) { return nil, nil }

type stubPub struct{}

func (stubPub) Publish(context.Context, string, any) error { return nil }

func TestHTTPServer_V2MicrostructureRoutes_DualMount(t *testing.T) {
	sh := tradecal.Shanghai()
	day := time.Date(2026, 9, 15, 0, 0, 0, 0, sh)
	prevDay, err := tradecal.Default.PrevOpen(day)
	if err != nil {
		t.Fatal(err)
	}

	// Build 30 1m bars for 600519.SH
	bars1m := make([]biz.BarRow, 0, 30)
	t0 := day.Add(9*time.Hour + 30*time.Minute)
	px := 1500.0
	for i := 0; i < 30; i++ {
		o := px
		px += 1.5 * math.Sin(float64(i)*0.7)
		bars1m = append(bars1m, biz.BarRow{
			Bar: market.Bar{
				Symbol: "600519.SH", Time: t0.Add(time.Duration(i) * time.Minute),
				Open: o, High: math.Max(o, px) + 1, Low: math.Min(o, px) - 1, Close: px,
				Volume: 20000, Amount: 20000 * px,
			},
			Adj: 1, PreClose: 1500.0,
		})
	}

	repo := &stubMarketRepo{
		basic: biz.StockBasicRow{Name: "贵州茅台", Market: "SH", FloatShare: 1.25e9, CircMv: 1.8e12, Found: true},
		secBasics: []biz.SecurityBasicRow{
			{Code: "600519.SH", Name: "贵州茅台", CircMv: 1.8e12},
			{Code: "000001.SZ", Name: "空间龙", CircMv: 5e9},
			{Code: "300100.SZ", Name: "跟风股", CircMv: 2e9},
		},
		barsByFreq: map[string][]biz.BarRow{"1m": bars1m},
		factorsAt: []biz.FactorRecord{
			{
				FactorRow: market.FactorRow{
					Symbol: "000001.SZ", AsOf: day.Add(9*time.Hour + 25*time.Minute),
					Values: market.Values{"auction_pct": 5.2, "auction_amount": 8e7},
				},
				Kind: biz.KindAuction,
			},
		},
		boardsByDay: map[string][]market.LimitBoard{
			prevDay.Format("2006-01-02"): {
				{Symbol: "000001.SZ", Direction: market.DirUp, Status: market.StatusBroken, LimitPrice: 10.0},
			},
			day.Format("2006-01-02"): {
				{Symbol: "000001.SZ", Direction: market.DirUp, Status: market.StatusSealed, LimitPrice: 11.0, Consecutive: 3},
			},
		},
		dailyBars: map[string]map[string]market.DayBar{
			prevDay.Format("2006-01-02"): {
				"000001.SZ": {Symbol: "000001.SZ", Close: 10.0, Amount: 4e8, Volume: 4e7},
			},
			day.Format("2006-01-02"): {
				"000001.SZ": {Symbol: "000001.SZ", Open: 10.5, High: 11.0, Low: 10.4, Close: 11.0, PreClose: 10.0, Amount: 6e8, Volume: 5.5e7},
				"600519.SH": {Symbol: "600519.SH", Open: 1500, High: 1530, Low: 1495, Close: 1525, PreClose: 1500, Amount: 5e9, Volume: 3.3e6},
				"300100.SZ": {Symbol: "300100.SZ", Open: 10.0, High: 10.2, Low: 9.9, Close: 10.1, PreClose: 10.0, Amount: 1.5e8, Volume: 1.5e7},
			},
		},
		members:     map[string][]string{"BK01": {"000001.SZ", "600519.SH", "300100.SZ"}},
		sectorNames: map[string]string{"BK01": "核心赛道"},
		sectorHeats: []market.SectorHeat{{SectorCode: "BK01", Rank: 1, Heat: 80}},
	}

	uc := biz.NewUsecase(repo, &stubSnaps{}, stubPub{}, biz.NewConfig(nil), log.DefaultLogger)
	svc := service.NewMarketService(uc)
	srv := NewHTTPServer(&conf.Market{}, svc, log.DefaultLogger)

	// 1. Dual-mount /api/market/auction/board & /v1/market/auction/board
	for _, path := range []string{
		"/api/market/auction/board?date=2026-09-15&top=10",
		"/v1/market/auction/board?date=2026-09-15&top=10",
	} {
		req := internalhttptest.NewRequest(http.MethodGet, path, nil)
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("%s status=%d body=%s", path, w.Code, w.Body.String())
		}
		var rep biz.CallAuctionBoardReport
		if err := json.Unmarshal(w.Body.Bytes(), &rep); err != nil {
			t.Fatalf("%s decode: %v", path, err)
		}
		if !rep.Found || len(rep.Items) != 1 || rep.Items[0].Classification != market.AuctionSuperExpectedWeakToStrong {
			t.Fatalf("%s unexpected payload: %+v", path, rep)
		}
	}

	// 2. Dual-mount /api/market/microstructure/{symbol} & /v1/market/microstructure/{symbol} (supports bare 6-digit symbol)
	for _, path := range []string{
		"/api/market/microstructure/600519.SH?as_of=2026-09-15T10:05:00%2B08:00",
		"/v1/market/microstructure/600519?as_of=2026-09-15T10:05:00%2B08:00",
	} {
		req := internalhttptest.NewRequest(http.MethodGet, path, nil)
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("%s status=%d body=%s", path, w.Code, w.Body.String())
		}
		var rep biz.SymbolMicrostructureReport
		if err := json.Unmarshal(w.Body.Bytes(), &rep); err != nil {
			t.Fatalf("%s decode: %v", path, err)
		}
		if !rep.Found || rep.Symbol != "600519.SH" || !rep.Degraded || !rep.OFIWOBI.Degraded {
			t.Fatalf("%s unexpected microstructure: %+v", path, rep)
		}
		if rep.Window.Code != "morning_relay" {
			t.Fatalf("%s window = %+v, want morning_relay", path, rep.Window)
		}
		if !rep.BOCPD.Available || rep.BOCPD.ChangePointProb == nil {
			t.Fatalf("%s expected BOCPD P_cp, got %+v", path, rep.BOCPD)
		}
	}

	// 3. Dual-mount /api/market/sector-roles & /v1/market/sector-roles
	for _, path := range []string{
		"/api/market/sector-roles?date=2026-09-15&sector=BK01",
		"/v1/market/sector-roles?date=2026-09-15&top=5",
	} {
		req := internalhttptest.NewRequest(http.MethodGet, path, nil)
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("%s status=%d body=%s", path, w.Code, w.Body.String())
		}
		var rep biz.SectorRolesReport
		if err := json.Unmarshal(w.Body.Bytes(), &rep); err != nil {
			t.Fatalf("%s decode: %v", path, err)
		}
		if !rep.Found || len(rep.Sectors) != 1 || rep.Sectors[0].SpaceLeaderSymbol != "000001.SZ" {
			t.Fatalf("%s unexpected sector roles: %+v", path, rep)
		}
		if len(rep.Sectors[0].CapacityCores) != 1 || rep.Sectors[0].CapacityCores[0].Symbol != "600519.SH" {
			t.Fatalf("%s expected 600519.SH as CapacityCore: %+v", path, rep.Sectors[0].CapacityCores)
		}
		if len(rep.Sectors[0].Followers) != 1 || rep.Sectors[0].Followers[0].Symbol != "300100.SZ" {
			t.Fatalf("%s expected 300100.SZ as Follower: %+v", path, rep.Sectors[0].Followers)
		}
	}

	// 4. Validation error checks (400)
	for _, bad := range []string{
		"/api/market/auction/board?date=not-a-date",
		"/api/market/auction/board?top=-3",
		"/api/market/microstructure/INVALID_SYM",
		"/api/market/sector-roles?date=2026-99-99",
	} {
		req := internalhttptest.NewRequest(http.MethodGet, bad, nil)
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, req)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("%s expected 400, got %d body=%s", bad, w.Code, w.Body.String())
		}
	}
}
