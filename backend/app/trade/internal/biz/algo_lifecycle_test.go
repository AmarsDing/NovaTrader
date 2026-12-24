package biz

import (
	"context"
	"testing"
	"time"

	"server/pkg/ems"

	"github.com/go-kratos/kratos/v2/log"
)

type algoStateStore struct {
	*MemStore
	states map[string][]byte
}

func (s *algoStateStore) SaveAlgoParent(_ context.Context, id string, raw []byte) error {
	s.states[id] = append([]byte(nil), raw...)
	return nil
}
func (s *algoStateStore) ListAlgoParents(context.Context) (map[string][]byte, error) {
	return s.states, nil
}

func algoQuote(at *time.Time) func(context.Context, string) (ems.Quote, error) {
	return func(_ context.Context, s string) (ems.Quote, error) {
		return ems.Quote{Symbol: s, Bid1: 9.99, Ask1: 10, Last: 10, LimitUp: 11, LimitDown: 9, MinuteVol: 100000, At: *at}, nil
	}
}

func algoEngine(store Store, risk Checker, now *time.Time) *Engine {
	e := NewEngine(store, risk, Settings{InitialCash: 5_000_000}, log.DefaultLogger)
	e.now = func() time.Time { return *now }
	return e
}

func twap(id string, vol int, start time.Time, window time.Duration) AlgoPlanRequest {
	return AlgoPlanRequest{ParentID: id, Account: "SIM", Symbol: "600519.SH", Side: "buy", Algo: AlgoTWAP, TotalVolume: vol, StartTime: start, EndTime: start.Add(window)}
}

func submitAlgo(t *testing.T, e *Engine, req AlgoPlanRequest, now *time.Time) {
	t.Helper()
	q, _ := algoQuote(now)(context.Background(), req.Symbol)
	if _, err := e.Algo().SubmitParent(context.Background(), req, q); err != nil {
		t.Fatal(err)
	}
}

// drive 每 5 秒一拍推进，并在每根分钟线收完后撮合。
func drive(t *testing.T, e *Engine, now *time.Time, until time.Time, volume int64) {
	t.Helper()
	ctx := context.Background()
	for now.Before(until) {
		if _, err := e.Algo().Tick(ctx, *now, algoQuote(now)); err != nil {
			t.Fatal(err)
		}
		*now = now.Add(5 * time.Second)
		if volume > 0 && now.Second() == 5 {
			bar := now.Truncate(time.Minute).Add(-time.Minute)
			if _, err := e.ApplyBar(ctx, "SIM", "600519.SH", Quote{Time: bar, Open: 9.97, High: 10.01, Low: 9.95, Close: 10, Volume: volume, LimitUp: 11, LimitDown: 9}); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func openCount(mem *MemStore) int {
	rows, _ := mem.ListOpen(context.Background(), BookPaper, "")
	return len(rows)
}

func TestAlgoCancelParentCancelsEveryChild(t *testing.T) {
	now := decAt(24, 10, 0)
	mem := NewMemStore()
	e := algoEngine(mem, allow{}, &now)
	submitAlgo(t, e, twap("tw", 3000, now, 30*time.Minute), &now)
	drive(t, e, &now, decAt(24, 10, 2), 0)
	if openCount(mem) < 2 {
		t.Fatalf("setup: want several resting children, got %d", openCount(mem))
	}
	p, err := e.Algo().CancelParent(context.Background(), "tw")
	if err != nil || p.Status != AlgoCancelled || openCount(mem) != 0 {
		t.Fatalf("parent=%+v err=%v open=%d", p, err, openCount(mem))
	}
}

func TestAlgoWithSignalDispatchesEverySlice(t *testing.T) {
	now := decAt(24, 10, 0)
	mem := NewMemStore()
	e := algoEngine(mem, allow{}, &now)
	req := twap("sg", 500, now, 5*time.Minute)
	req.SignalID = "77"
	submitAlgo(t, e, req, &now)
	drive(t, e, &now, decAt(24, 10, 8), 1_000_000)
	if p, _ := e.Algo().GetParent("sg"); p.FilledVolume != 500 || p.Status != AlgoCompleted {
		t.Fatalf("parent=%+v", p)
	}
}

func TestAlgoStopsAfterRepeatedRejections(t *testing.T) {
	now := decAt(24, 10, 0)
	mem := NewMemStore()
	e := algoEngine(mem, deny{"x"}, &now)
	submitAlgo(t, e, twap("rj", 2000, now, 20*time.Minute), &now)
	drive(t, e, &now, decAt(24, 10, 15), 0)
	if p, _ := e.Algo().GetParent("rj"); p.Status != AlgoFailed || len(p.ChildOrderIDs) != algoMaxRejects {
		t.Fatalf("status=%s children=%d reason=%s", p.Status, len(p.ChildOrderIDs), p.Reason)
	}
}

func TestAlgoNeverOverfillsAndStopsAtWindowEnd(t *testing.T) {
	now := decAt(24, 10, 0)
	mem := NewMemStore()
	e := algoEngine(mem, allow{}, &now)
	submitAlgo(t, e, twap("end", 1000, now, 5*time.Minute), &now)
	drive(t, e, &now, decAt(24, 10, 7), 0) // 一直没有成交
	p, _ := e.Algo().GetParent("end")
	if p.Status != AlgoCompleted || p.RemainingVolume != 1000 || openCount(mem) != 0 {
		t.Fatalf("window end must cancel children and report the residual: %+v open=%d", p, openCount(mem))
	}
	// POV 在旧子单仍挂着时不得重复派发同一份剩余量。
	now = decAt(24, 10, 10)
	req := twap("pov", 1000, now, 10*time.Minute)
	req.Algo = AlgoPOV
	submitAlgo(t, e, req, &now)
	for now.Before(decAt(24, 10, 15)) {
		_, _ = e.Algo().Tick(context.Background(), now, algoQuote(&now))
		now = now.Add(5 * time.Second)
		open := 0
		rows, _ := mem.ListOpen(context.Background(), BookPaper, "")
		for _, o := range rows {
			open += o.Volume - o.Filled
		}
		if open > 1000 {
			t.Fatalf("open children %d exceed parent 1000", open)
		}
	}
}

func TestAlgoSurvivesRestart(t *testing.T) {
	now := decAt(24, 10, 0)
	store := &algoStateStore{MemStore: NewMemStore(), states: map[string][]byte{}}
	e := algoEngine(store, allow{}, &now)
	ctx := context.Background()
	submitAlgo(t, e, twap("tw", 1000, now, 20*time.Minute), &now)
	ice := twap("ice", 1000, now, 0)
	ice.Algo, ice.EndTime = AlgoIceberg, time.Time{}
	submitAlgo(t, e, ice, &now)
	drive(t, e, &now, decAt(24, 10, 8), 1_000_000)
	before, _ := e.Algo().GetParent("tw")
	if before.FilledVolume == 0 || before.FilledVolume == 1000 {
		t.Fatalf("setup: %+v", before)
	}

	e2 := algoEngine(store, allow{}, &now)
	if err := e2.Algo().Restore(ctx); err != nil {
		t.Fatal(err)
	}
	got, ok := e2.Algo().GetParent("tw")
	if !ok || got.Status != AlgoActive || got.FilledVolume < before.FilledVolume {
		t.Fatalf("restored=%+v before=%+v", got, before)
	}
	drive(t, e2, &now, decAt(24, 10, 21), 1_000_000)
	if got, _ = e2.Algo().GetParent("tw"); got.Status != AlgoCompleted || got.FilledVolume != 1000 {
		t.Fatalf("after resume: %+v", got)
	}
	if n := store.pos[BookPaper+"|600519.SH"].Quantity; n > 2000 {
		t.Fatalf("restart double-bought: %d", n)
	}
	// 自动编号不得与重启前重号。
	req := twap("", 100, now, time.Minute)
	a, err := e2.Algo().SubmitParent(ctx, req, ems.Quote{Symbol: "600519.SH", Bid1: 9.99, Ask1: 10, Last: 10, LimitUp: 11, LimitDown: 9})
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Second)
	b, err := algoEngine(store, allow{}, &now).Algo().SubmitParent(ctx, twap("", 100, now, time.Minute), ems.Quote{Symbol: "600519.SH", Bid1: 9.99, Ask1: 10, Last: 10, LimitUp: 11, LimitDown: 9})
	if err != nil || a.ParentID == b.ParentID {
		t.Fatalf("id reused across restart: %s err=%v", b.ParentID, err)
	}
}

func TestAlgoRestoreStopsStatefulAlgos(t *testing.T) {
	now := decAt(24, 10, 0)
	store := &algoStateStore{MemStore: NewMemStore(), states: map[string][]byte{}}
	e := algoEngine(store, allow{}, &now)
	req := twap("ice", 1000, now, 0)
	req.Algo, req.EndTime, req.DisplayQty = AlgoIceberg, time.Time{}, 200
	submitAlgo(t, e, req, &now)
	if _, err := e.Algo().Tick(context.Background(), now, algoQuote(&now)); err != nil {
		t.Fatal(err)
	}
	if openCount(store.MemStore) != 1 {
		t.Fatal("setup: iceberg tip missing")
	}
	e2 := algoEngine(store, allow{}, &now)
	if err := e2.Algo().Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	if p, ok := e2.Algo().GetParent("ice"); !ok || p.Status != AlgoFailed || openCount(store.MemStore) != 0 {
		t.Fatalf("iceberg after restart: %+v open=%d", p, openCount(store.MemStore))
	}
}
