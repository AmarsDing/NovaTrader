package data

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"server/app/datahub/internal/biz"
)

// roundTrip 让用例按 URL 或请求体返回固定报文，不联网。
type roundTrip func(*http.Request) string

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(f(r)))}, nil
}

func stubEastmoney(f roundTrip) *Eastmoney {
	e := NewEastmoney(HTTPOptions{QPS: 1000})
	e.hc.hc.Transport = f
	return e
}

func stubTushare(t *testing.T, byAPI map[string]string) *Tushare {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		for api, body := range byAPI {
			if bytes.Contains(b, []byte(`"api_name":"`+api+`"`)) {
				fmt.Fprint(w, body)
				return
			}
		}
		fmt.Fprint(w, `{"code":0,"data":{"fields":[],"items":[]}}`)
	}))
	t.Cleanup(srv.Close)
	return NewTushare(srv.URL, "x", HTTPOptions{})
}

func near(t *testing.T, what string, got *float64, want float64) {
	t.Helper()
	if got == nil || math.Abs(*got-want) > 0.01 {
		t.Fatalf("%s = %v, want %.2f", what, got, want)
	}
}

func testDay() time.Time { return time.Date(2026, 12, 23, 0, 0, 0, 0, shanghaiLoc()) }

func TestBlockTradeUnitsAndPremium(t *testing.T) {
	e := stubEastmoney(func(*http.Request) string {
		return `{"success":true,"result":{"pages":1,"data":[{"SECUCODE":"600519.SH","TRADE_DATE":"2026-12-23 00:00:00","DEAL_PRICE":1450.5,"DEAL_VOLUME":20000,"DEAL_AMT":29010000,"CLOSE_PRICE":1500,"PREMIUM_RATIO":-0.033,"BUYER_NAME":"甲","SELLER_NAME":"乙"}]}}`
	})
	got, err := e.BlockTrades(context.Background(), testDay())
	if err != nil || len(got) != 1 {
		t.Fatalf("%v %v", got, err)
	}
	if got[0].TradePrice != 1450.5 || got[0].Volume != 2 || got[0].Amount != 29010000 {
		t.Fatalf("block trade = %+v", got[0])
	}
	near(t, "premium", got[0].PremiumRatio, -3.3)
}

func TestBlockTradeRenamedColumnsAreAnError(t *testing.T) {
	e := stubEastmoney(func(*http.Request) string {
		return `{"success":true,"result":{"pages":1,"data":[{"SECUCODE":"600519.SH","TRADE_DATE":"2026-12-23","PX":1}]}}`
	})
	if _, err := e.BlockTrades(context.Background(), testDay()); err == nil {
		t.Fatal("rows without price/volume must not look like an empty day")
	}
}

func TestLimitDownPoolSealAmount(t *testing.T) {
	e := stubEastmoney(func(r *http.Request) string {
		if strings.Contains(r.URL.Path, "getTopicDTPool") {
			return `{"data":{"pool":[{"c":"600001","m":1,"n":"X","p":9000,"zdp":-10,"amount":500000000,"fund":80000000,"lbt":145500,"fba":3000000,"days":2,"oc":1}]}}`
		}
		return `{"data":{"pool":[]}}`
	})
	got, err := e.LimitPool(context.Background(), testDay())
	if err != nil || len(got) != 1 || got[0].SealAmount != 8e7 || got[0].Consecutive != 2 {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestTushareHsgtChangeIsAmountNotPercent(t *testing.T) {
	ts := stubTushare(t, map[string]string{"hsgt_top10": `{"code":0,"data":{"fields":["ts_code","name","close","change","rank","market_type","amount","net_amount"],"items":[["600519.SH","贵州茅台",1500,-30.5,1,"1",1e9,null]]}}`})
	got, err := ts.HsgtTop10(context.Background(), testDay())
	if err != nil || len(got) != 1 {
		t.Fatalf("%v %v", got, err)
	}
	near(t, "pct", got[0].PctChg, -1.99)
}

func TestTushareExpressGrowth(t *testing.T) {
	ts := stubTushare(t, map[string]string{"express": `{"code":0,"data":{"fields":["ts_code","ann_date","end_date","n_income","yoy_net_profit","yoy_dedu_np"],"items":[
		["600001.SH","20261220","20261231",1.2e9,1.0e9,null],
		["600002.SH","20261220","20261231",1.2e9,1.0e9,18.5],
		["600003.SH","20261220","20261231",1.0e8,-1.0e8,null]]}}`})
	got, err := ts.Finance(context.Background(), time.Now())
	if err != nil || len(got) != 3 {
		t.Fatalf("%d %v", len(got), err)
	}
	near(t, "computed growth", got[0].NetProfitYoY, 20)
	near(t, "reported growth", got[1].NetProfitYoY, 18.5)
	near(t, "loss to profit", got[2].NetProfitYoY, 200)
}

// 同一席位同时在买、卖榜只算一次；同名的「机构专用」每一行都是一家机构，不能丢。
func TestLhbSidesMerge(t *testing.T) {
	ts := stubTushare(t, map[string]string{"top_inst": `{"code":0,"data":{"fields":["ts_code","exalter","side","buy","sell","reason"],"items":[
		["600001.SH","某营业部","0",100,40,"涨幅"],["600001.SH","机构专用","0",300,0,"涨幅"],["600001.SH","机构专用","0",200,0,"涨幅"],
		["600001.SH","某营业部","1",100,40,"涨幅"],["600001.SH","机构专用","1",0,50,"涨幅"]]}}`})
	got, err := ts.LhbSeats(context.Background(), testDay())
	if err != nil {
		t.Fatal(err)
	}
	sum := map[string][2]float64{}
	for _, s := range got {
		v := sum[s.SeatName]
		sum[s.SeatName] = [2]float64{v[0] + s.BuyAmount, v[1] + s.SellAmount}
	}
	if sum["某营业部"] != [2]float64{100, 40} || sum["机构专用"] != [2]float64{500, 50} {
		t.Fatalf("%v", sum)
	}

	e := stubEastmoney(func(r *http.Request) string {
		if strings.Contains(r.URL.RawQuery, "DAILYDETAILSBUY") {
			return `{"success":true,"result":{"pages":1,"data":[{"SECUCODE":"600001.SH","OPERATEDEPT_NAME":"机构专用","EXPLANATION":"涨幅","BUY":300,"SELL":0},{"SECUCODE":"600001.SH","OPERATEDEPT_NAME":"机构专用","EXPLANATION":"涨幅","BUY":200,"SELL":0}]}}`
		}
		return `{"success":true,"result":{"pages":1,"data":[{"SECUCODE":"600001.SH","OPERATEDEPT_NAME":"机构专用","EXPLANATION":"涨幅","BUY":300,"SELL":0}]}}`
	})
	rows, err := e.LhbSeats(context.Background(), testDay())
	if err != nil || len(rows) != 2 {
		t.Fatalf("institution rows = %d %v", len(rows), err)
	}
}

var _ biz.LhbSource = (*Tushare)(nil)

// 源缺列必须留空：写成 0 会被读成「没有融资盘」「主力没有净买入」。
func TestMarginAndFlowMissingColumnsStayNil(t *testing.T) {
	ts := stubTushare(t, map[string]string{
		"margin_detail": `{"code":0,"data":{"fields":["ts_code","rzye","rqye","rzrqye"],"items":[["600519.SH",100,5,null],["000001.SZ",100,null,null]]}}`,
		"moneyflow": `{"code":0,"data":{"fields":["ts_code","buy_sm_amount","sell_sm_amount","buy_lg_amount","sell_lg_amount","buy_elg_amount","sell_elg_amount"],"items":[
			["600519.SH",1,2,5,3,10,null],["000001.SZ",1,1,5,3,10,4],["000002.SZ",null,null,null,null,null,null]]}}`})
	mg, err := ts.Margins(context.Background(), testDay())
	if err != nil || len(mg) != 2 {
		t.Fatalf("%v %v", mg, err)
	}
	if mg[0].Rzmre != nil || mg[0].Rqmcl != nil || mg[0].Rzrqye == nil || *mg[0].Rzrqye != 105 {
		t.Fatalf("margin[0] = %+v", mg[0])
	}
	if mg[1].Rqye != nil || mg[1].Rzrqye != nil {
		t.Fatalf("融券余额缺失时不能给出两融合计: %+v", mg[1])
	}
	fl, err := ts.MoneyFlows(context.Background(), testDay())
	if err != nil || len(fl) != 2 {
		t.Fatalf("%v %v", fl, err)
	}
	if fl[0].SuperNet != nil || fl[0].MainNet != nil || fl[0].MidNet != nil || fl[0].BigNet == nil || *fl[0].BigNet != 2e4 {
		t.Fatalf("flow[0] = %+v", fl[0])
	}
	if *fl[1].MainNet != 8e4 || *fl[1].SmallNet != 0 {
		t.Fatalf("flow[1] = %+v", fl[1])
	}
}
