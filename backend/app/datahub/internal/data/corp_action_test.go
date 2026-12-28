package data

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"server/app/datahub/internal/biz"
)

func TestTdxCorpActionsKeepsUnknownOut(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if r.URL.Path != "/tcp/corp_actions" || !strings.Contains(string(b), `"from":"2026-12-13"`) {
			t.Errorf("%s %s", r.URL.Path, b)
		}
		fmt.Fprint(w, `{"items":[{"symbol":"600001.SH","date":"2026-12-23","cash":0.5,"bonus":1,"rights":0,"rights_price":0,"prev_close":20},
			{"symbol":"600002.SH","date":"2026-12-23","cash":0.5,"bonus":0,"prev_close":0}],"skipped":["600003.SH"]}`)
	}))
	defer srv.Close()
	day := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	items, skipped, err := NewTdxTCP(srv.URL, HTTPOptions{}).CorpActions(context.Background(), day.AddDate(0, 0, -10), day, []string{"600001.SH", "600002.SH", "600003.SH"})
	if err != nil || len(items) != 1 || items[0] != (biz.CorpAction{Symbol: "600001.SH", ExDate: "2026-12-23", Cash: 0.5, Bonus: 1, PrevClose: 20}) {
		t.Fatalf("%+v %v", items, err)
	}
	if strings.Join(skipped, ",") != "600003.SH,600002.SH" {
		t.Fatalf("没有前收盘价的方案不能入库：%v", skipped)
	}
}
