package data

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"server/app/datahub/internal/biz"
)

// 全市场快照 55 页、每秒 2 次要 28 秒。3 秒的期限下应当看到总数就停手，而不是每轮白打几次再超时。
func TestClistStopsWhenPagesCannotFit(t *testing.T) {
	n := 0
	e := NewEastmoney(HTTPOptions{QPS: 2, Concurrency: 2, JitterGap: time.Nanosecond})
	e.hc.hc.Transport = roundTrip(func(*http.Request) string {
		n++
		return `{"data":{"total":5500,"diff":[{"f12":"600519","f13":1,"f2":1500,"f124":1}]}}`
	})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	start := time.Now()
	if _, err := e.Snapshots(ctx, nil); err == nil {
		t.Fatal("expected an error")
	}
	if n != 1 || time.Since(start) > time.Second {
		t.Fatalf("requests=%d elapsed=%v", n, time.Since(start))
	}
}

func TestTdxTCPAdjFactorsAreRatiosInBatches(t *testing.T) {
	var sizes []int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Symbols []string `json:"symbols"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		sizes = append(sizes, len(body.Symbols))
		fmt.Fprintf(w, `{"items":[{"symbol":%q,"date":"2026-12-23","ratio":2}],"skipped":[]}`, body.Symbols[0])
	}))
	defer srv.Close()
	syms := make([]string, 90)
	for i := range syms {
		syms[i] = fmt.Sprintf("60%04d.SH", i)
	}
	got, err := NewTdxTCP(srv.URL, HTTPOptions{}).AdjFactors(context.Background(), testDay(), syms)
	if err != nil || len(got) != 3 || fmt.Sprint(sizes) != "[40 40 10]" {
		t.Fatalf("%v %v %v", got, sizes, err)
	}
	if got[0].Ratio == nil || *got[0].Ratio != 2 || got[0].Factor != 0 {
		t.Fatalf("%+v", got[0])
	}
}

func TestTushareSecuritiesIncludeDelistedAndSuspended(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			API    string         `json:"api_name"`
			Params map[string]any `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&q)
		fields := `"fields":["ts_code","name","industry","list_date","delist_date"]`
		switch {
		case q.API == "suspend_d":
			fmt.Fprint(w, `{"code":0,"data":{"fields":["ts_code","suspend_timing"],"items":[["600002.SH",null],["600001.SH","09:30-10:00"]]}}`)
		case q.API == "daily_basic":
			fmt.Fprint(w, `{"code":0,"data":{"fields":["ts_code","pe_ttm","pb","total_share","float_share","free_share","total_mv","circ_mv"],"items":[["600001.SH",null,0.9,20000.5,15000,8000,200005,150000]]}}`)
		case q.Params["list_status"] == "L":
			fmt.Fprintf(w, `{"code":0,"data":{%s,"items":[["600001.SH","甲","银行","20100104",null],["600002.SH","*ST乙","银行","20100104",null]]}}`, fields)
		case q.Params["list_status"] == "D":
			fmt.Fprintf(w, `{"code":0,"data":{%s,"items":[["600003.SH","退市丙","银行","20000104","20240603"],["600004.SH","无退市日","银行","20000104",null]]}}`, fields)
		default:
			fmt.Fprintf(w, `{"code":0,"data":{%s,"items":[]}}`, fields)
		}
	}))
	defer srv.Close()
	items, err := NewTushare(srv.URL, "x", HTTPOptions{}).Securities(context.Background())
	if err != nil || len(items) != 3 {
		t.Fatalf("%+v %v", items, err)
	}
	by := map[string]biz.Security{}
	for _, s := range items {
		by[s.Symbol] = s
	}
	if by["600001.SH"].Suspended || !by["600002.SH"].Suspended || !by["600002.SH"].ST {
		t.Fatalf("%+v", by)
	}
	a := by["600001.SH"]
	if a.FloatShare == nil || *a.FloatShare != 150_000_000 || *a.TotalShare != 200_005_000 || *a.FreeShare != 80_000_000 || *a.CircMv != 1.5e9 || a.PeTtm != nil {
		t.Fatalf("daily_basic units: %+v", a)
	}
	if by["600002.SH"].FloatShare != nil {
		t.Fatal("missing row must stay nil")
	}
	if d := by["600003.SH"].DelistDate; d == nil || d.Format("2006-01-02") != "2024-06-03" {
		t.Fatalf("delist %v", d)
	}
}

// 上证指数决定风控的大盘跌幅档位，全市场名单里必须带上它；点名查询时不额外添加。
func TestFullMarketQuotesIncludeIndexes(t *testing.T) {
	var asked string
	s := NewSina(HTTPOptions{}, func(context.Context) ([]string, error) { return []string{"600519.SH"}, nil })
	s.hc.hc.Transport = roundTrip(func(r *http.Request) string {
		asked = r.URL.String()
		return `var hq_str_sh000001="上证指数,3900,3910,3880.5,3920,3870,0,0,100,200` + strings.Repeat(",0", 20) + `,2026-12-23,10:00:00,00";`
	})
	b, err := s.Snapshots(context.Background(), nil)
	if err != nil || len(b.Items) != 1 || b.Items[0].Symbol != "000001.SH" || b.Items[0].Last != 3880.5 || b.Items[0].PreClose != 3910 {
		t.Fatalf("%+v %v", b, err)
	}
	if !strings.Contains(asked, "sh000001") || !strings.Contains(asked, "sz399006") {
		t.Fatal(asked)
	}
	if _, err := s.Snapshots(context.Background(), []string{"600519.SH"}); err != nil || strings.Contains(asked, "sh000001") {
		t.Fatalf("%v %s", err, asked)
	}
}

func TestSnapshotMissingFromRecentRoundsIsStale(t *testing.T) {
	now := time.Now()
	meta := biz.SnapshotMeta{AsOf: now}
	if !IsSnapshotStale(biz.Snapshot{Last: 10, AsOf: now.Add(-48 * time.Hour)}, meta) {
		t.Fatal("two days old quote of a suspended stock must be stale")
	}
	if IsSnapshotStale(biz.Snapshot{Last: 10, AsOf: now.Add(-6 * time.Second)}, meta) {
		t.Fatal("missing one or two rounds is jitter")
	}
}
