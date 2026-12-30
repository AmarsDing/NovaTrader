package biz

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"testing"
	"time"

	"server/pkg/backtest"
)

type ledgerTCAStub struct {
	stubTCARepo
	live  []TCAFillRecord
	calls int
	err   error
}

func (s *ledgerTCAStub) LiveTCAOrders(context.Context, time.Time) ([]TCAFillRecord, error) {
	s.calls++
	return s.live, s.err
}

func TestTCALedgerSourceIsolationAndCombinedNotional(t *testing.T) {
	ctx := context.Background()
	adv := 2e8
	sim := backtest.ComputeImplementationShortfall([]backtest.TCAOrder{{
		Symbol: "000001.SZ", Side: "buy", TargetQty: 100, FilledQty: 100, DecisionPrice: 10, ArrivalPrice: 10, AvgExecPrice: 11, ADVYuan: &adv,
	}})
	raw, err := json.Marshal(backtest.Report{TCA: &sim, Config: backtest.DefaultConfig()})
	if err != nil {
		t.Fatal(err)
	}
	ledger := &ledgerTCAStub{
		stubTCARepo: stubTCARepo{task: &Task{ID: 6, Kind: KindSingle}, report: raw},
		live:        []TCAFillRecord{{Source: "live", Symbol: "000002.SZ", Side: "sell", TargetQty: 300, FilledQty: 300, DecisionPrice: 10, ArrivalPrice: 10, AvgExecPrice: 10.2, ADVYuan: &adv}},
	}
	uc := NewUsecase(ledger, nil, nil, Settings{}, nil, nil)
	for _, tc := range []struct {
		source  string
		n, live int
		bps     float64
	}{
		{"sim", 1, 0, 1000}, {"live", 1, 1, -200}, {"all", 2, 1, 100}, {"", 2, 1, 100},
	} {
		rep, err := uc.RunTCACalibration(ctx, TCACalibrationRequest{TaskID: 6, Source: tc.source})
		if err != nil {
			t.Fatal(err)
		}
		if rep.TotalISBps == nil || math.Abs(*rep.TotalISBps-tc.bps) > 1e-7 || rep.OverallTCA.ValidOrders != tc.n || rep.LiveAccountOrders != tc.live ||
			len(rep.Buckets) != 3 || rep.Buckets[1].FillCount != tc.n || rep.Buckets[1].Recommendation.Calibrated {
			t.Fatalf("wrong source %q: %+v", tc.source, rep)
		}
		if (tc.live == 0) != (rep.Buckets[1].Recommendation.Confidence == "sim_only_not_evidence") {
			t.Fatalf("wrong confidence for %q", tc.source)
		}
	}
	if ledger.calls != 3 {
		t.Fatalf("ledger accesses %d", ledger.calls)
	}
	ledger.err = errors.New("ledger offline")
	req := TCACalibrationRequest{TaskID: 6, Source: "all"}
	if _, err := uc.RunTCACalibration(ctx, req); !errors.Is(err, ledger.err) {
		t.Fatal("must not return a partial total on ledger error")
	}
	req.Fills = ledger.live
	rep, err := uc.RunTCACalibration(ctx, req)
	if err != nil || rep.OverallTCA.ValidOrders != 1 || ledger.calls != 4 {
		t.Fatalf("explicit sample must stay isolated: %v", err)
	}
}
