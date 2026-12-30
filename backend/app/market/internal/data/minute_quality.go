package data

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"math"
	"strings"
	"time"

	entsql "entgo.io/ent/dialect/sql"
	"server/app/market/internal/biz"
	"server/ent"
	"server/ent/dataqualityissue"
	"server/ent/datasetrecord"
	"server/ent/marketdata"
	"server/pkg/ashare"
	"server/pkg/market"
)

// 一次聚合只传 240 个时点和价量摘要，避免读回上百万行实体。
// 明确的零量与没有记录分别核对。停牌状态若不新鲜，不能据此免检。
func (r *Repo) CheckMinutes(ctx context.Context, day time.Time) error {
	// 以同一版日线、分钟线和告警进行复核；分页落库中途出错必须整次回滚。
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := NewRepo(tx.Client()).checkMinutes(ctx, market.DateOf(day)); err != nil {
		return err
	}
	return tx.Commit()
}

func (r *Repo) checkMinutes(ctx context.Context, day time.Time) error {
	daily, err := r.DailyBarsOn(ctx, day)
	if err != nil {
		return err
	}
	exceptions, err := r.db.MarketData.Query().Where(marketdata.FreqEQ("1d"), marketdata.BarTimeEQ(day), marketdata.SourceIn("l2_close_vwap", "l2_tdx_vwap", "tdx_bj_total")).Select(marketdata.FieldSymbol, marketdata.FieldSource).All(ctx)
	if err != nil {
		return err
	}
	mode := map[string]string{}
	for _, row := range exceptions {
		mode[row.Symbol] = row.Source
	}
	type summary struct {
		FirstPrice float64 `json:"first_price"`
		LastPrice  float64 `json:"last_price"`
		EndSlot    string  `json:"end_slot"`

		Symbol        string
		Slots         string
		Vol           int64
		Amt, Hi, Lo   float64
		Bad, Verified int
	}
	var rows []summary
	agg := func(expr string) ent.AggregateFunc { return func(_ *entsql.Selector) string { return expr } }
	err = r.db.MarketData.Query().Where(marketdata.FreqEQ("1m"), marketdata.BarTimeGTE(day), marketdata.BarTimeLT(day.AddDate(0, 0, 1))).GroupBy(marketdata.FieldSymbol).Aggregate(
		agg("string_agg(to_char(bar_time AT TIME ZONE 'Asia/Shanghai','HH24MI'),',' ORDER BY bar_time) AS slots"),
		agg("coalesce(sum(volume),0) AS vol"), agg("coalesce(sum(amount),0) AS amt"), agg("coalesce(max(high) filter(where volume>0),0) AS hi"), agg("coalesce(min(low) filter(where volume>0),0) AS lo"),
		agg("coalesce((array_agg(open ORDER BY bar_time) FILTER (WHERE volume>0))[1],0) AS first_price"),
		agg("coalesce((array_agg(close ORDER BY bar_time DESC) FILTER (WHERE volume>0))[1],0) AS last_price"),
		agg("coalesce(to_char(max(bar_time) FILTER (WHERE volume>0) AT TIME ZONE 'Asia/Shanghai','HH24MI'),'') AS end_slot"),
		agg("count(*) FILTER (WHERE source IN ('sina_verified','sina_zero','tape_verified','tape_zero','dw_verified','dw_zero')) AS verified"),
		agg("count(*) FILTER (WHERE volume IS NULL OR amount IS NULL OR volume<0 OR amount<0 OR (volume=0)<>(amount=0) OR (volume>0 AND (amount<low*volume-GREATEST(1,volume*0.00001) OR amount>high*volume+GREATEST(1,volume*0.00001))) OR date_trunc('minute',bar_time)<>bar_time OR CASE WHEN source IN ('sina_zero','tape_zero','dw_zero') THEN volume<>0 OR amount<>0 OR open IS NOT NULL OR close IS NOT NULL OR low IS NOT NULL OR high IS NOT NULL ELSE open IS NULL OR close IS NULL OR low IS NULL OR high IS NULL OR low<=0 OR low>least(open,close) OR high<greatest(open,close) END) AS bad"),
	).Scan(ctx, &rows)
	if err != nil {
		return err
	}
	bySym := make(map[string]summary, len(rows))
	for _, row := range rows {
		bySym[row.Symbol] = row
	}
	var expected []string
	for at := day.Add(570 * time.Minute); ; {
		expected = append(expected, at.Format("1504"))
		next, ok := market.NextSlot(at)
		if !ok {
			break
		}
		at = next
	}
	normal := strings.Join(expected, ",")
	issues := make([]biz.QualityIssue, 0)
	coverage := map[string]int{}
	verified := make([]string, 0, len(daily)+1)
	// 只使用当日收盘后归档的明确停牌回执。零量快照、昨日停牌状态或一张缺日线的表均不足以说明停牌。
	paused, err := r.db.DatasetRecord.Query().Where(datasetrecord.DomainEQ("security"), datasetrecord.SourceEQ("sina"),
		datasetrecord.EventTimeGTE(day.Add(15*time.Hour)), datasetrecord.EventTimeLT(day.AddDate(0, 0, 1)),
		datasetrecord.AvailabilityEvidenceEQ("sina:hs_a+hq:03")).Select(datasetrecord.FieldBusinessKey).Strings(ctx)
	if err != nil {
		return err
	}
	confirmed := make(map[string]bool, len(paused))
	for _, sym := range paused {
		confirmed[sym] = true
	}
	var noDaily []biz.QualityIssue
	for sym, s := range bySym {
		if !ashare.IsAStock(sym) {
			continue
		}
		if _, ok := daily[sym]; !ok {
			if confirmed[sym] && s.Vol == 0 && s.Amt == 0 && s.Bad == 0 {
				verified = append(verified, sym)
				continue
			}
			noDaily = append(noDaily, biz.QualityIssue{Domain: "market", Check: "minute_no_day", Symbol: sym, TradeDate: day, Severity: "warn", Source: "market.kline", Message: "有分钟记录但缺少日线，无法核验量额与价域", Detail: map[string]any{"minute_volume": s.Vol, "minute_amount": s.Amt}})
		}
	}
	for sym, d := range daily {
		if !ashare.IsAStock(sym) {
			delete(daily, sym)
			continue
		}
		s := bySym[sym]
		var reasons []string
		var gaps []string
		if s.Slots != normal {
			seen := map[string]bool{}
			for _, slot := range strings.Split(s.Slots, ",") {
				seen[slot] = true
			}
			for _, slot := range expected {
				if !seen[slot] {
					gaps = append(gaps, slot)
					coverage[slot]++
				}
			}
			reasons = append(reasons, fmt.Sprintf("缺少 %d 分钟或存在异常时点", len(gaps)))
		}
		weighted := (mode[sym] == "l2_close_vwap" || mode[sym] == "l2_tdx_vwap") && s.EndSlot != "" && s.EndSlot < "1457"
		if d.Incomplete || mode[sym] == "tdx_bj_total" || !market.ValidTradedBar([]float64{d.Open, d.High, d.Low, d.Close, float64(d.Volume), d.Amount}) || s.Bad > 0 || s.Hi != d.High || s.Lo != d.Low || s.FirstPrice != d.Open || (!weighted && s.LastPrice != d.Close) {
			reasons = append(reasons, "四价、分钟均价或字段异常")
		}
		if s.Verified > 0 && s.Verified != 240 {
			reasons = append(reasons, "核验标记不完整")
		}
		if s.Vol != d.Volume {
			reasons = append(reasons, "成交量不守恒")
		}
		if math.Abs(s.Amt-d.Amount) > math.Max(1, d.Amount*1e-6) {
			reasons = append(reasons, "成交额不守恒")
		}
		if len(reasons) == 0 {
			verified = append(verified, sym)
			continue
		}
		sig := sha256.Sum256([]byte(fmt.Sprintf("%v/%v", s, d)))
		issues = append(issues, biz.QualityIssue{Domain: "market", Check: "minute_integrity", Symbol: sym, TradeDate: day, Severity: "error", Source: "market.kline", Message: strings.Join(reasons, "，"), Detail: map[string]any{"missing": gaps, "minute_volume": s.Vol, "daily_volume": d.Volume, "minute_amount": s.Amt, "daily_amount": d.Amount, "invalid": s.Bad, "minute_ohlc": []float64{s.FirstPrice, s.Hi, s.Lo, s.LastPrice}, "daily_ohlc": []float64{d.Open, d.High, d.Low, d.Close}, "last_trade_slot": s.EndSlot, "summary_hash": fmt.Sprintf("%x", sig)}})
	}
	if len(issues) > 0 {
		severity := "warn"
		if len(issues)*20 > len(daily) {
			severity = "error"
		}
		issues = append(issues, biz.QualityIssue{Domain: "market", Check: "minute_integrity", TradeDate: day, Severity: severity, Source: "market.kline", Message: fmt.Sprintf("分钟核验异常 %d/%d", len(issues), len(daily)), Detail: map[string]any{"universe": len(daily), "failed": len(issues), "missing_by_slot": coverage, "missing_daily": len(noDaily)}})
	} else if len(daily) > 0 && len(noDaily) == 0 {
		verified = append(verified, "")
	}
	if err := r.SaveIssues(ctx, append(issues, noDaily...)); err != nil {
		return err
	}
	// 只解除本次逐票核验通过的告警，保留原始摘要、计数与首次/末次异常时间。再次异常由 upsert 重新开启。
	if len(verified) == 0 {
		return nil
	}
	return r.db.DataQualityIssue.Update().Where(dataqualityissue.DomainEQ("market"),
		dataqualityissue.SourceEQ("market.kline"), dataqualityissue.CheckNameIn("minute_integrity", "minute_no_day"),
		dataqualityissue.TradeDateEQ(pgDay(day)), dataqualityissue.SymbolIn(verified...), dataqualityissue.SeverityNEQ("resolved")).
		SetSeverity("resolved").SetMessage("分钟与日线或同日停牌凭据复核通过，原异常摘要保留在详情").Exec(ctx)
}
