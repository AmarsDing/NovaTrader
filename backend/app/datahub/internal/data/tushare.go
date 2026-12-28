package data

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	"server/app/datahub/internal/biz"
	"server/pkg/appcfg"
	"server/pkg/symbol"
)

const tushareURL = "http://api.tushare.pro"

// Tushare 是 Tushare Pro 官方 HTTP 接口，official=true。
// 单位：vol 手、amount 千元、资金流万元、股本万股，入库前换成股和元。
type Tushare struct {
	hc    *httpc
	url   string
	token string
}

func NewTushare(url, token string, opt HTTPOptions) *Tushare {
	if url == "" {
		url = tushareURL
	}
	if opt.Concurrency <= 0 {
		opt.Concurrency = 2
	}
	return &Tushare{url: url, token: token, hc: newHTTPC(biz.SourceTushare, opt, nil)}
}

func (t *Tushare) Name() string { return biz.SourceTushare }

// tsTable 是 Tushare 的表格式返回。
type tsTable struct {
	Fields []string `json:"fields"`
	Items  [][]any  `json:"items"`
}

func (tb tsTable) rows() []map[string]any {
	out := make([]map[string]any, 0, len(tb.Items))
	for _, it := range tb.Items {
		m := make(map[string]any, len(tb.Fields))
		for i, f := range tb.Fields {
			if i < len(it) {
				m[f] = it[i]
			}
		}
		out = append(out, m)
	}
	return out
}

func (t *Tushare) query(ctx context.Context, api string, params map[string]any, fields string) ([]map[string]any, error) {
	token := strings.TrimSpace(appcfg.Get(ctx, "app.ds.tushare.token"))
	if token == "" {
		token = t.token
	}
	if token == "" {
		return nil, biz.Unavailable(biz.SourceTushare, "未配置令牌（配置页或 datahub.sources.tushare.token）")
	}
	b, err := t.hc.postJSON(ctx, t.url, map[string]any{"api_name": api, "token": token, "params": params, "fields": fields})
	if err != nil {
		return nil, err
	}
	return parseTushare(api, b)
}

func parseTushare(api string, b []byte) ([]map[string]any, error) {
	var out struct {
		Code int     `json:"code"`
		Msg  string  `json:"msg"`
		Data tsTable `json:"data"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, fmt.Errorf("tushare %s: decode: %v", api, err)
	}
	switch {
	case out.Code == 0:
		return out.Data.rows(), nil
	case out.Code == 40101 || out.Code == 40203:
		// 40101 令牌无效，40203 积分不足或无权限。
		return nil, biz.Unavailable(biz.SourceTushare, "%s：%d %s", api, out.Code, out.Msg)
	}
	return nil, fmt.Errorf("tushare %s: %d %s", api, out.Code, out.Msg)
}

func tsDate(d time.Time) string { return d.In(shanghaiLoc()).Format("20060102") }

func tsParseDate(v any) (time.Time, bool) {
	s := anyStr(v)
	if len(s) != 8 {
		return time.Time{}, false
	}
	t, err := time.ParseInLocation("20060102", s, shanghaiLoc())
	return t, err == nil
}

func tsSymbol(v any) string {
	s, err := symbol.Parse(anyStr(v))
	if err != nil {
		return ""
	}
	return s.Tongdaxin()
}

// Securities 取在市、暂停上市和已退市的全部股票。退市股必须入库：回测和历史覆盖率要靠它们去掉幸存者偏差，
// 退市日也只有这里有。停牌状态另查 suspend_d，取不到时（积分不足）按未停牌处理。
func (t *Tushare) Securities(ctx context.Context) ([]biz.Security, error) {
	var items []biz.Security
	for _, status := range []string{"L", "P", "D"} {
		rows, err := t.query(ctx, "stock_basic", map[string]any{"list_status": status}, "ts_code,name,industry,list_date,delist_date")
		if err != nil {
			return nil, fmt.Errorf("list_status=%s: %w", status, err)
		}
		for _, r := range rows {
			sym := tsSymbol(r["ts_code"])
			if sym == "" {
				continue
			}
			s := biz.Security{Symbol: sym, Name: anyStr(r["name"]), Market: sym[len(sym)-2:], Industry: anyStr(r["industry"]),
				ST: isST(anyStr(r["name"])), Suspended: status == "P"}
			if d, ok := tsParseDate(r["list_date"]); ok {
				s.ListDate = &d
			}
			if d, ok := tsParseDate(r["delist_date"]); ok {
				s.DelistDate = &d
			}
			if status == "D" && s.DelistDate == nil {
				continue // 没有退市日就入库，会被当成仍在市
			}
			items = append(items, s)
		}
	}
	if rows, err := t.query(ctx, "suspend_d", map[string]any{"trade_date": tsDate(time.Now()), "suspend_type": "S"}, "ts_code,suspend_timing"); err == nil {
		full := map[string]bool{}
		for _, r := range rows {
			if anyStr(r["suspend_timing"]) == "" { // 有时段的是盘中临停，不算全天停牌
				full[tsSymbol(r["ts_code"])] = true
			}
		}
		for i := range items {
			items[i].Suspended = items[i].Suspended || full[items[i].Symbol]
		}
	}
	t.fillBasics(ctx, items)
	return items, nil
}

// fillBasics 用 daily_basic 补股本、市值和估值。stock_basic 接口没有这些列，而本源排在证券域首位，
// 不补的话流通股本永远为空，换手率、封板强度、市值分层全部算不出。取不到就留空，不覆盖库里已有值。
func (t *Tushare) fillBasics(ctx context.Context, items []biz.Security) {
	const wan = 10000
	for back := 0; back <= 10; back++ { // 盘前只有上一交易日的数据，长假最多往回找十天
		rows, err := t.query(ctx, "daily_basic", map[string]any{"trade_date": tsDate(time.Now().AddDate(0, 0, -back))},
			"ts_code,pe_ttm,pb,total_share,float_share,free_share,total_mv,circ_mv")
		if err != nil {
			return
		}
		if len(rows) == 0 {
			continue
		}
		by := make(map[string]map[string]any, len(rows))
		for _, r := range rows {
			by[tsSymbol(r["ts_code"])] = r
		}
		shares := func(v any) *int64 {
			f, ok := anyNum(v)
			if !ok || f <= 0 {
				return nil
			}
			n := int64(math.Round(f * wan))
			return &n
		}
		money := func(v any) *float64 {
			f, ok := anyNum(v)
			if !ok || f <= 0 {
				return nil
			}
			f *= wan
			return &f
		}
		for i := range items {
			r, ok := by[items[i].Symbol]
			if !ok {
				continue
			}
			items[i].TotalShare, items[i].FloatShare, items[i].FreeShare = shares(r["total_share"]), shares(r["float_share"]), shares(r["free_share"])
			items[i].TotalMv, items[i].CircMv = money(r["total_mv"]), money(r["circ_mv"])
			items[i].PeTtm, items[i].Pb = anyPtr(r["pe_ttm"]), anyPtr(r["pb"]) // 亏损股 pe_ttm 源头为空，保持空
		}
		return
	}
}

// nameChangeCap 是单次返回行数的保守上限；到顶说明可能被截断，对半拆区间重取。
const nameChangeCap = 3000

func (t *Tushare) NameChanges(ctx context.Context, from, to time.Time) ([]biz.NameChange, error) {
	rows, err := t.query(ctx, "namechange", map[string]any{"start_date": tsDate(from), "end_date": tsDate(to)}, "ts_code,name,start_date,end_date")
	if err != nil {
		return nil, err
	}
	if span := to.Sub(from); len(rows) >= nameChangeCap && span >= 48*time.Hour {
		mid := day(from.Add(span / 2))
		left, err := t.NameChanges(ctx, from, mid)
		if err != nil {
			return nil, err
		}
		right, err := t.NameChanges(ctx, mid.AddDate(0, 0, 1), to)
		return append(left, right...), err
	}
	items := make([]biz.NameChange, 0, len(rows))
	for _, r := range rows {
		sym, name := tsSymbol(r["ts_code"]), anyStr(r["name"])
		start, ok := tsParseDate(r["start_date"])
		if sym == "" || name == "" || !ok {
			continue
		}
		it := biz.NameChange{Symbol: sym, Name: name, Start: start}
		if end, ok := tsParseDate(r["end_date"]); ok {
			it.End = &end
		}
		items = append(items, it)
	}
	return items, nil
}

// DailyBars 按交易日拉全市场，或按个股拉区间。
func (t *Tushare) DailyBars(ctx context.Context, q biz.BarQuery) (biz.BarBatch, error) {
	fields := "ts_code,trade_date,open,high,low,close,pre_close,vol,amount"
	var rows []map[string]any
	if len(q.Symbols) == 0 {
		if ymd(q.Start) != ymd(q.End) {
			return biz.BarBatch{}, biz.ErrUnsupported
		}
		r, err := t.query(ctx, "daily", map[string]any{"trade_date": tsDate(q.Start)}, fields)
		if err != nil {
			return biz.BarBatch{}, err
		}
		rows = r
	} else {
		for _, sym := range q.Symbols {
			r, err := t.query(ctx, "daily", map[string]any{"ts_code": sym, "start_date": tsDate(q.Start), "end_date": tsDate(q.End)}, fields)
			if err != nil {
				return biz.BarBatch{}, err
			}
			rows = append(rows, r...)
		}
	}
	if len(q.Symbols) == 0 {
		// 大盘风控、板块基准和回测基准都读库里的指数日线，daily 接口不含指数。
		// 指数取不到不影响个股入库：缺的是基准，由覆盖检查单独提示。
		for _, idx := range coreIndexes {
			r, err := t.query(ctx, "index_daily", map[string]any{"ts_code": idx, "start_date": tsDate(q.Start), "end_date": tsDate(q.End)}, fields)
			if err != nil {
				break
			}
			for _, x := range r {
				if anyStr(x["ts_code"]) == idx {
					rows = append(rows, x)
				}
			}
		}
	}
	bars := make([]biz.Bar, 0, len(rows))
	last := ""
	for _, r := range rows {
		sym := tsSymbol(r["ts_code"])
		d, ok := tsParseDate(r["trade_date"])
		if sym == "" || !ok {
			continue
		}
		pc := anyPtr(r["pre_close"])
		// 「没取到≠0」（P3-10）：pre_close 解析失败保持 nil，禁止伪 0 前收污染离群检查；
		// PreClose 为 nil 时 CheckBars 的涨跌幅检查跳过（无法判定就不判，而不是按 0 判）。
		bars = append(bars, biz.Bar{Symbol: sym, Time: d, Freq: "1d", Open: anyF(r["open"]), High: anyF(r["high"]), Low: anyF(r["low"]),
			Close: anyF(r["close"]), PreClose: pc, Volume: int64(anyF(r["vol"])*100 + 0.5), Amount: anyF(r["amount"]) * 1000})
		if s := ymd(d); s > last {
			last = s
		}
	}
	return biz.BarBatch{Bars: bars, LastDate: last, Stale: q.Expect.IsZero() == false && last < ymd(q.Expect), Expect: ymd(q.Expect)}, nil
}

func (t *Tushare) AdjFactors(ctx context.Context, d time.Time, symbols []string) ([]biz.AdjFactor, error) {
	rows, err := t.query(ctx, "adj_factor", map[string]any{"trade_date": tsDate(d)}, "ts_code,trade_date,adj_factor")
	if err != nil {
		return nil, err
	}
	want := map[string]bool{}
	for _, s := range symbols {
		want[s] = true
	}
	items := make([]biz.AdjFactor, 0, len(rows))
	for _, r := range rows {
		sym := tsSymbol(r["ts_code"])
		dd, ok := tsParseDate(r["trade_date"])
		if sym == "" || !ok || (len(want) > 0 && !want[sym]) {
			continue
		}
		f, fok := anyNum(r["adj_factor"])
		// 「没取到≠0」（P3-10）：adj_factor 缺失或非正禁止写 0（会把历史复权价清零）；
		// 跳过该行，等下个交易日同代码有因子时自然补齐。整批缺失由上层空检查兜底。
		if !fok || f <= 0 {
			continue
		}
		items = append(items, biz.AdjFactor{Symbol: sym, Date: dd, Factor: f})
	}
	return items, nil
}

func (t *Tushare) MoneyFlows(ctx context.Context, d time.Time) ([]biz.MoneyFlow, error) {
	rows, err := t.query(ctx, "moneyflow", map[string]any{"trade_date": tsDate(d)},
		"ts_code,buy_sm_amount,sell_sm_amount,buy_md_amount,sell_md_amount,buy_lg_amount,sell_lg_amount,buy_elg_amount,sell_elg_amount")
	if err != nil {
		return nil, err
	}
	const wan = 10000
	items := make([]biz.MoneyFlow, 0, len(rows))
	for _, r := range rows {
		sym := tsSymbol(r["ts_code"])
		if sym == "" {
			continue
		}
		// 买卖两列缺一就算不出净额，留空；主力 = 超大单 + 大单，同样缺一留空。
		net := func(k string) *float64 {
			buy, ok1 := anyNum(r["buy_"+k+"_amount"])
			sell, ok2 := anyNum(r["sell_"+k+"_amount"])
			if !ok1 || !ok2 {
				return nil
			}
			v := (buy - sell) * wan
			return &v
		}
		m := biz.MoneyFlow{Symbol: sym, SuperNet: net("elg"), BigNet: net("lg"), MidNet: net("md"), SmallNet: net("sm")}
		if m.SuperNet != nil && m.BigNet != nil {
			v := *m.SuperNet + *m.BigNet
			m.MainNet = &v
		}
		if m.MainNet == nil && m.SuperNet == nil && m.BigNet == nil && m.MidNet == nil && m.SmallNet == nil {
			continue
		}
		items = append(items, m)
	}
	return items, nil
}

// mergeLhbSides 合并买、卖两张榜。同一席位两榜都上时金额完全相同，只能算一次；
// 「机构专用」这类同名席位在同一张榜里可以有多行不同金额，每行都是一家机构，必须全部保留。
// 所以按 (股票, 原因, 席位, 买, 卖) 取两榜出现次数的较大值，而不是按席位名去重或相加。
func mergeLhbSides(buy, sell []biz.LhbSeat) []biz.LhbSeat {
	inBuy := map[biz.LhbSeat]int{}
	out := make([]biz.LhbSeat, 0, len(buy)+len(sell))
	for _, it := range buy {
		inBuy[it]++
		out = append(out, it)
	}
	for _, it := range sell {
		if inBuy[it] > 0 {
			inBuy[it]--
			continue
		}
		out = append(out, it)
	}
	return out
}

func (t *Tushare) LhbSeats(ctx context.Context, d time.Time) ([]biz.LhbSeat, error) {
	rows, err := t.query(ctx, "top_inst", map[string]any{"trade_date": tsDate(d)}, "ts_code,exalter,side,buy,sell,reason")
	if err != nil {
		return nil, err
	}
	// side：0 为买入前五榜，1 为卖出前五榜。同一席位会在两张榜各出现一次。
	var buySide, sellSide []biz.LhbSeat
	for _, r := range rows {
		sym := tsSymbol(r["ts_code"])
		seat := anyStr(r["exalter"])
		if sym == "" || seat == "" {
			continue
		}
		it := biz.LhbSeat{Symbol: sym, Reason: anyStr(r["reason"]), SeatName: seat, BuyAmount: anyF(r["buy"]), SellAmount: anyF(r["sell"])}
		if anyStr(r["side"]) == "1" {
			sellSide = append(sellSide, it)
		} else {
			buySide = append(buySide, it)
		}
	}
	return mergeLhbSides(buySide, sellSide), nil
}

func (t *Tushare) Margins(ctx context.Context, d time.Time) ([]biz.Margin, error) {
	rows, err := t.query(ctx, "margin_detail", map[string]any{"trade_date": tsDate(d)}, "ts_code,rzye,rzmre,rzche,rqye,rqmcl,rzrqye")
	if err != nil {
		return nil, err
	}
	items := make([]biz.Margin, 0, len(rows))
	for _, r := range rows {
		sym := tsSymbol(r["ts_code"])
		if sym == "" {
			continue
		}
		items = append(items, biz.Margin{Symbol: sym, Rzye: anyPtr(r["rzye"]), Rzmre: anyPtr(r["rzmre"]), Rzche: anyPtr(r["rzche"]),
			Rqye: anyPtr(r["rqye"]), Rqmcl: anyIPtr(r["rqmcl"]), Rzrqye: marginTotal(r["rzrqye"], r["rzye"], r["rqye"])})
	}
	return items, nil
}

// MarginMkt 全市场两融汇总（Tushare api_name=margin），交易所维度每交易日
// SSE/SZSE/BSE 各一行。与 MarginDetail（个股明细）互补：答「全市场杠杆水位」。
// 列用 anyPtr/anyIPtr 留 nil——源缺列不落 0（0.数据纪律 §3）。
func (t *Tushare) MarginMkts(ctx context.Context, d time.Time) ([]biz.MarginMkt, error) {
	rows, err := t.query(ctx, "margin", map[string]any{"trade_date": tsDate(d)},
		"trade_date,exchange_id,rzye,rzmre,rzche,rqye,rqmcl,rzrqye")
	if err != nil {
		return nil, err
	}
	items := make([]biz.MarginMkt, 0, len(rows))
	for _, r := range rows {
		ex := strings.ToUpper(anyStr(r["exchange_id"]))
		if ex != "SSE" && ex != "SZSE" && ex != "BSE" {
			continue
		}
		items = append(items, biz.MarginMkt{Exchange: ex,
			Rzye: anyPtr(r["rzye"]), Rzmre: anyPtr(r["rzmre"]), Rzche: anyPtr(r["rzche"]),
			Rqye: anyPtr(r["rqye"]), Rqmcl: anyIPtr(r["rqmcl"]), Rzrqye: anyPtr(r["rzrqye"])})
	}
	return items, nil
}

func (t *Tushare) HsgtTop10(ctx context.Context, d time.Time) ([]biz.HsgtTop, error) {
	rows, err := t.query(ctx, "hsgt_top10", map[string]any{"trade_date": tsDate(d)}, "ts_code,name,close,change,rank,market_type,amount,net_amount")
	if err != nil {
		return nil, err
	}
	items := make([]biz.HsgtTop, 0, len(rows))
	for _, r := range rows {
		sym := tsSymbol(r["ts_code"])
		if sym == "" {
			continue
		}
		ch := "SH"
		if anyStr(r["market_type"]) == "3" {
			ch = "SZ"
		}
		items = append(items, biz.HsgtTop{Symbol: sym, Channel: ch, Rank: int(anyF(r["rank"])), Name: anyStr(r["name"]),
			Close: anyPtr(r["close"]), PctChg: pctFromChange(r["close"], r["change"]), Amount: anyF(r["amount"]), NetAmount: anyPtr(r["net_amount"])})
	}
	return items, nil
}

// pctFromChange 由收盘价和涨跌额算涨跌幅（%）。hsgt_top10 的 change 是涨跌额（元），不是涨跌幅。
func pctFromChange(close, change any) *float64 {
	c, ok1 := anyNum(close)
	d, ok2 := anyNum(change)
	if !ok1 || !ok2 || c-d <= 0 {
		return nil
	}
	v := d / (c - d) * 100
	return &v
}

// expressYoY 取快报归母净利同比（%）。yoy_net_profit 名字像增速，实际是「去年同期修正后净利润」（元），不能用；
// 增速是 yoy_dedu_np，缺失时用本期与去年同期净利润现算，去年为 0 时没有意义，留空。
func expressYoY(r map[string]any) *float64 {
	if v := anyPtr(r["yoy_dedu_np"]); v != nil {
		return v
	}
	cur, ok := anyNum(r["n_income"])
	if !ok {
		return nil
	}
	for _, k := range []string{"yoy_net_profit", "np_last_year"} {
		if last, ok := anyNum(r[k]); ok && last != 0 {
			v := (cur - last) / math.Abs(last) * 100
			return &v
		}
	}
	return nil
}

// Finance 按公告日逐日拉预告和快报，since 到今天，最多 31 天。
func (t *Tushare) Finance(ctx context.Context, since time.Time) ([]biz.FinanceItem, error) {
	today := day(time.Now())
	start := day(since)
	if today.Sub(start) > 31*24*time.Hour {
		start = today.AddDate(0, 0, -31)
	}
	return t.FinanceRange(ctx, start, today)
}

// FinanceRange 取公告日在 [from, to] 的预告和快报。接口只支持单日查询，每天两次请求。
func (t *Tushare) FinanceRange(ctx context.Context, from, to time.Time) ([]biz.FinanceItem, error) {
	var items []biz.FinanceItem
	for d := day(from); !d.After(day(to)); d = d.AddDate(0, 0, 1) {
		rows, err := t.query(ctx, "forecast", map[string]any{"ann_date": tsDate(d)},
			"ts_code,ann_date,end_date,type,p_change_min,p_change_max,net_profit_min,net_profit_max,summary,change_reason")
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			sym := tsSymbol(r["ts_code"])
			ann, ok1 := tsParseDate(r["ann_date"])
			end, ok2 := tsParseDate(r["end_date"])
			if sym == "" || !ok1 || !ok2 {
				continue
			}
			it := biz.FinanceItem{Symbol: sym, EndDate: end, Kind: biz.FinanceForecast, AnnDate: ann, ForecastType: anyStr(r["type"]),
				Summary: anyStr(r["summary"]), NetProfitYoY: anyPtr(r["p_change_max"]),
				Data: map[string]any{"p_change_min": r["p_change_min"], "net_profit_min": r["net_profit_min"], "change_reason": r["change_reason"]}}
			if v, ok := anyNum(r["net_profit_max"]); ok {
				v *= 10000
				it.NetProfit = &v
			}
			items = append(items, it)
		}
		rows, err = t.query(ctx, "express", map[string]any{"ann_date": tsDate(d)},
			"ts_code,ann_date,end_date,revenue,n_income,yoy_net_profit,yoy_dedu_np,np_last_year,diluted_eps,diluted_roe")
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			sym := tsSymbol(r["ts_code"])
			ann, ok1 := tsParseDate(r["ann_date"])
			end, ok2 := tsParseDate(r["end_date"])
			if sym == "" || !ok1 || !ok2 {
				continue
			}
			items = append(items, biz.FinanceItem{Symbol: sym, EndDate: end, Kind: biz.FinanceExpress, AnnDate: ann,
				NetProfit: anyPtr(r["n_income"]), NetProfitYoY: expressYoY(r),
				Data: map[string]any{"revenue": r["revenue"], "eps": r["diluted_eps"], "roe": r["diluted_roe"]}})
		}
	}
	return items, nil
}

// DailyBasics 取某日全市场 daily_basic。源头单位：股本万股、市值万元、换手率 %，这里换成股、元、小数。
func (t *Tushare) DailyBasics(ctx context.Context, d time.Time) ([]biz.DailyBasic, error) {
	rows, err := t.query(ctx, "daily_basic", map[string]any{"trade_date": tsDate(d)},
		"ts_code,trade_date,close,turnover_rate,turnover_rate_f,total_share,float_share,free_share,total_mv,circ_mv")
	if err != nil {
		return nil, err
	}
	const wan = 10000
	shares := func(v any) *int64 {
		f, ok := anyNum(v)
		if !ok || f <= 0 {
			return nil
		}
		n := int64(math.Round(f * wan))
		return &n
	}
	scaled := func(v any, k float64) *float64 {
		f, ok := anyNum(v)
		if !ok || f < 0 {
			return nil
		}
		f *= k
		return &f
	}
	positive := func(v any, k float64) *float64 {
		if f := scaled(v, k); f != nil && *f > 0 {
			return f
		}
		return nil
	}
	items := make([]biz.DailyBasic, 0, len(rows))
	for _, r := range rows {
		sym := tsSymbol(r["ts_code"])
		if sym == "" || anyStr(r["trade_date"]) != tsDate(d) {
			continue
		}
		items = append(items, biz.DailyBasic{
			Symbol: sym, Close: positive(r["close"], 1),
			Turnover: scaled(r["turnover_rate"], 0.01), TurnoverFree: scaled(r["turnover_rate_f"], 0.01),
			TotalShare: shares(r["total_share"]), FloatShare: shares(r["float_share"]), FreeShare: shares(r["free_share"]),
			TotalMv: positive(r["total_mv"], wan), CircMv: positive(r["circ_mv"], wan),
		})
	}
	return items, nil
}
