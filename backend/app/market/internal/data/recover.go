package data

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"strings"
	"time"

	entsql "entgo.io/ent/dialect/sql"
	"server/ent"
	"server/ent/marketdata"
	"server/pkg/ashare"
	"server/pkg/market"
	"server/pkg/tradecal"
)

// Recovery 是一只证券一个交易日的双源对账结果。OHLC 后依次为股、元、前收。
// Bars 每行是从 0 开始的连续竞价时段序号及 OHLC、股、元，缺位只在总量完全核平后才能确认为无成交。
type Recovery struct {
	Symbol, Day, Source string
	OHLC                []float64
	Adj                 float64
	Bars                [][]float64
	Prior               []float64
	PriorSource         string
	PriorAdj            float64
	Window              [][]int64
}

func (s Recovery) Validate(now time.Time) error {
	d, err := time.ParseInLocation(time.DateOnly, s.Day, tradecal.Shanghai())
	if err != nil || !ashare.IsAStock(s.Symbol) || now.Before(d.Add(15*time.Hour+30*time.Minute)) {
		return fmt.Errorf("证券或收盘日无效")
	}
	if ok, err := tradecal.Default.Open(d); err != nil || !ok {
		return fmt.Errorf("非交易日")
	}
	p := s.OHLC
	if len(p) != 7 || !market.ValidPriceVolume(p[:6], s.Source == "tdx_bj_total" && strings.HasSuffix(s.Symbol, ".BJ") && s.Bars == nil) || !(p[6] > 0) || !(s.Adj > 0) || s.Adj > 1e6 {
		return fmt.Errorf("日线字段无效")
	}
	if s.Prior != nil {
		if len(s.Prior) != 7 || s.PriorAdj <= 0 || s.Bars != nil {
			return fmt.Errorf("原值凭证无效")
		}
		if s.Source == "factor" {
			for i, x := range s.Prior {
				if x != p[i] {
					return fmt.Errorf("仅调整因子时不能变更价量")
				}
			}
		} else {
			switch s.PriorSource {
			case SourceAgg, "agg_unit_fix", "eastmoney":
			case "tdx_sohu_f32", "sina120_sohu":
				if s.Source != "l2_sohu" {
					return fmt.Errorf("不能替换已核验日线")
				}
			default:
				return fmt.Errorf("原始来源未授权")
			}
		}
	} else if s.Source == "factor" || s.PriorSource != "" || s.PriorAdj != 0 {
		return fmt.Errorf("缺少原值")
	}
	switch s.Source {
	case "sina_history":
		if s.Bars == nil || !strings.HasSuffix(s.Symbol, ".BJ") {
			return fmt.Errorf("北交所历史分钟必须提供完整成交证据")
		}
	case "dw_verified", "sina_tx_close", "sina120_sohu", "tdx_sohu_f32", "sina_session", "tdx_sina_hq", "tdx_bj_total", "em_tdx_vol", "l2_sohu", "l2_close_vwap", "factor":
	default:
		return fmt.Errorf("来源未知")
	}
	if s.Source == "l2_close_vwap" {
		return s.checkWeightedClose()
	}
	if len(s.Window) != 0 {
		return fmt.Errorf("意外的收盘窗口")
	}
	if s.Bars == nil {
		if s.Source == "dw_verified" || s.Source == "l2_sohu" {
			return fmt.Errorf("缺少完整分钟线")
		}
		return nil
	}
	if s.Source != "dw_verified" && s.Source != "l2_sohu" && s.Source != "sina_tx_close" && s.Source != "sina_history" {
		return fmt.Errorf("分钟来源无效")
	}
	return market.CheckSession(p, s.Bars)
}

func (s Recovery) date() time.Time {
	d, _ := time.ParseInLocation(time.DateOnly, s.Day, tradecal.Shanghai())
	return d
}
func (s Recovery) sameDay(d *ent.MarketData) bool {
	p := s.OHLC
	return d.Open != nil && d.High != nil && d.Low != nil && d.Close != nil && d.Volume != nil && d.Amount != nil && d.PreClose != nil && *d.Open == p[0] && *d.High == p[1] && *d.Low == p[2] && *d.Close == p[3] && *d.Volume == int64(p[4]) && math.Abs(*d.Amount-p[5]) < 0.0001 && *d.PreClose == p[6]
}
func priced(c *ent.MarketDataCreate, p []float64) *ent.MarketDataCreate {
	return c.SetOpen(p[0]).SetHigh(p[1]).SetLow(p[2]).SetClose(p[3]).SetVolume(int64(p[4])).SetAmount(p[5])
}

// RecoverBatch 同日同频事务。日线补缺或逐项比对原值后修正，分钟线只允许覆盖原聚合器或同一套已核平的序列。
// 不调用聚合引擎，不发布 ready、信号、撮合或交易事件。
func (r *Repo) RecoverBatch(ctx context.Context, rows []Recovery) error {
	if len(rows) == 0 {
		return nil
	}
	day := rows[0].date()
	minutes := rows[0].Bars != nil
	if len(rows) > RecoveryLimit(minutes) {
		return fmt.Errorf("修复批次过大 %d", len(rows))
	}
	bySymbol := make(map[string]string, len(rows))
	syms := make([]string, 0, len(rows))
	for _, s := range rows {
		if err := s.Validate(time.Now()); err != nil {
			return fmt.Errorf("%s: %w", s.Symbol, err)
		}
		if minutes && s.Source != rows[0].Source {
			return fmt.Errorf("分钟来源混杂")
		}
		if (s.Prior != nil) != (rows[0].Prior != nil) || s.Day != rows[0].Day || (s.Bars != nil) != minutes {
			return fmt.Errorf("批次日期或频率不一致")
		}
		if _, ok := bySymbol[s.Symbol]; ok {
			return fmt.Errorf("修复批次内证券重复 %s", s.Symbol)
		}
		bySymbol[s.Symbol] = s.Source
		syms = append(syms, s.Symbol)
	}
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	daily, err := tx.MarketData.Query().Where(marketdata.SymbolIn(syms...), marketdata.FreqEQ("1d"), marketdata.BarTimeGTE(day), marketdata.BarTimeLT(day.AddDate(0, 0, 1))).ForUpdate().All(ctx)
	if err != nil {
		return err
	}
	ref := map[string]*ent.MarketData{}
	for _, d := range daily {
		if !d.BarTime.Equal(day) || ref[d.Symbol] != nil {
			return fmt.Errorf("重复日线 %s", d.Symbol)
		}
		ref[d.Symbol] = d
	}
	haveMinutes := false
	if minutes {
		old, err := tx.MarketData.Query().Where(marketdata.SymbolIn(syms...), marketdata.FreqEQ("1m"), marketdata.BarTimeGTE(day), marketdata.BarTimeLT(day.AddDate(0, 0, 1))).Select(marketdata.FieldBarTime, marketdata.FieldSource, marketdata.FieldSymbol).ForUpdate().All(ctx)
		if err != nil {
			return err
		}
		haveMinutes = len(old) > 0
		for _, v := range old {
			t := v.BarTime.Sub(day)
			if !canReplaceMinute(bySymbol[v.Symbol], v.Source) || t%time.Minute != 0 || !(t >= 570*time.Minute && t < 690*time.Minute || t >= 780*time.Minute && t < 900*time.Minute) {
				return fmt.Errorf("存在其他来源或异常时点 %s", v.Symbol)
			}
		}
	}
	var creates, empty []*ent.MarketDataCreate
	var totals []*ent.MarketDataCreate
	for _, s := range rows {
		d := ref[s.Symbol]
		if s.Prior != nil {
			if d == nil {
				return fmt.Errorf("待纠正日线不存在 %s", s.Symbol)
			}
			previous := s
			previous.OHLC = s.Prior
			if s.sameDay(d) && d.AdjFactor == s.Adj && (d.Source == s.Source || s.Source == "factor") {
				continue
			}
			if d.Source != s.PriorSource || d.AdjFactor != s.PriorAdj || !previous.sameDay(d) {
				return fmt.Errorf("日线在复核后发生变化 %s %s", s.Symbol, s.Day)
			}
			if s.Source == "factor" {
				s.Source = d.Source
			}
		} else if d != nil && (s.Source == "l2_sohu" || s.Source == "l2_close_vwap") && d.Source == s.Source && d.Amount != nil {
			exact := s
			exact.OHLC = append([]float64(nil), s.OHLC...)
			var fen int64
			for _, b := range s.Bars {
				fen += int64(math.Round(b[6] * 100))
			}
			exact.OHLC[5] = float64(fen) / 100
			if !exact.sameDay(d) {
				return fmt.Errorf("逐笔重放日线不符 %s", s.Symbol)
			}
		} else if d != nil && !s.sameDay(d) {
			return fmt.Errorf("已存在不同日线 %s %s", s.Symbol, s.Day)
		}
		if !minutes {
			if d != nil && s.Prior == nil {
				if d.AdjFactor != s.Adj {
					return fmt.Errorf("复权因子不符 %s", s.Symbol)
				}
				continue
			}
			creates = append(creates, priced(tx.MarketData.Create().SetSymbol(s.Symbol).SetBarTime(day).SetFreq("1d").SetSource(s.Source).SetAdjFactor(s.Adj).SetPreClose(s.OHLC[6]), s.OHLC))
			continue
		}
		if d == nil || d.AdjFactor <= 0 {
			return fmt.Errorf("缺少日线 %s", s.Symbol)
		}
		tag, zero := "sina_verified", "sina_zero"
		if s.Source == "sina_history" && (d.Source != "sina120_sohu" && d.Source != "tdx_sohu_f32" || d.AdjFactor != s.Adj) {
			return fmt.Errorf("北交所历史分钟缺少独立日线量价与因子对照 %s", s.Symbol)
		}
		if s.Source == "dw_verified" {
			tag, zero = "dw_verified", "dw_zero"
		}
		if s.Source == "l2_sohu" || s.Source == "l2_close_vwap" {
			tag, zero = "tape_verified", "tape_zero"
			// 逐笔数据与独立日线四价、总股数和成交额容差均已核验，金额以分精确加总。
			if !canRefineDaily(d.Source, s.Source) {
				return fmt.Errorf("日线来源不允许以逐笔更新 %s", s.Symbol)
			}
			var fen int64
			for _, bar := range s.Bars {
				v := bar[6] * 100
				if math.Abs(v-math.Round(v)) > 0.0001 {
					return fmt.Errorf("逐笔金额精度不符")
				}
				fen += int64(math.Round(v))
			}
			if d.Source != s.Source || d.Amount == nil || *d.Amount != float64(fen)/100 {
				totals = append(totals, priced(tx.MarketData.Create().SetSymbol(s.Symbol).SetBarTime(day).SetFreq("1d").SetSource(s.Source).SetAdjFactor(d.AdjFactor).SetPreClose(s.OHLC[6]), s.OHLC).SetAmount(float64(fen)/100))
			}
		}
		j := 0
		for i := 0; i < 240; i++ {
			n := 570 + i
			if i >= 120 {
				n += 90
			}
			c := tx.MarketData.Create().SetSymbol(s.Symbol).SetBarTime(day.Add(time.Duration(n) * time.Minute)).SetFreq("1m").SetAdjFactor(d.AdjFactor)
			if j < len(s.Bars) && int(s.Bars[j][0]) == i {
				priced(c, s.Bars[j][1:]).SetSource(tag)
				creates = append(creates, c)
				j++
			} else {
				// 不复制上笔价格，OHLC 全部留空。仅为有日量守恒证明的无成交格保留计数。
				c.SetVolume(0).SetAmount(0).SetSource(zero)
				empty = append(empty, c)
			}
		}
	}
	// 单条 SQL 使用固定的列集。无成交行从不与有价行拼在同一语句，
	// 避免不同证券的空值位置生成海量不同的 DEFAULT 排列和预编译计划。
	// 写入批次拆分不拆事务，任一分片失败时连同日线一起回滚。
	for kind, group := range [][]*ent.MarketDataCreate{creates, empty} {
		for i := 0; i < len(group); i += recoverySQLRows {
			bulk := tx.MarketData.CreateBulk(group[i:min(len(group), i+recoverySQLRows)]...)
			if haveMinutes || rows[0].Prior != nil {
				// 相同分片重试不制造新行版本。IS DISTINCT FROM 也覆盖空分钟与有价行的互换。
				err = bulk.OnConflict(entsql.ConflictColumns(marketdata.FieldSymbol, marketdata.FieldBarTime, marketdata.FieldFreq),
					entsql.UpdateWhere(entsql.ExprP(`(market_data.open,market_data.high,market_data.low,market_data.close,market_data.volume,market_data.amount,market_data.pre_close,market_data.adj_factor,market_data.source) IS DISTINCT FROM (excluded.open,excluded.high,excluded.low,excluded.close,excluded.volume,excluded.amount,excluded.pre_close,excluded.adj_factor,excluded.source)`))).Update(func(u *ent.MarketDataUpsert) {
					if kind == 1 {
						u.ClearOpen().ClearHigh().ClearLow().ClearClose()
					} else {
						u.UpdateOpen().UpdateHigh().UpdateLow().UpdateClose()
					}
					u.UpdateVolume().UpdateAmount().UpdateSource().UpdateAdjFactor()
					if minutes {
						u.ClearPreClose()
					} else {
						u.UpdatePreClose()
					}
				}).Exec(ctx)
			} else {
				err = bulk.Exec(ctx)
			}
			if err != nil {
				return err
			}
		}
	}
	if len(totals) > 0 {
		err = tx.MarketData.CreateBulk(totals...).OnConflictColumns(marketdata.FieldSymbol, marketdata.FieldBarTime, marketdata.FieldFreq).Update(func(u *ent.MarketDataUpsert) { u.UpdateAmount().UpdateSource() }).Exec(ctx)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

// 当日收盘集合竞价没有成交时，沪深收盘价可能不同于最后一笔。
// Window 是从末笔所在自然分钟的上一分钟起的逐笔数据（秒、分、股）。
// 既验证滚动 60 秒均价，也把窗口覆盖的每根真实分钟线重新合成比较。绝不改写末笔。
func (s Recovery) checkWeightedClose() error {
	if len(s.Window) == 0 || len(s.Bars) == 0 || strings.HasSuffix(s.Symbol, ".BJ") {
		return fmt.Errorf("缺少收盘逐笔凭证")
	}
	last := s.Window[len(s.Window)-1]
	if len(last) != 3 || last[0] < 46920 || last[0] >= 53820 {
		return fmt.Errorf("末笔不在可验证时段")
	}
	end := last[0]
	lo := (end/60 - 1) * 60
	type bar struct{ o, h, l, c, q, a int64 }
	byMinute := map[int64]*bar{}
	var q, amt, prev int64
	for _, v := range s.Window {
		if len(v) != 3 || v[0] < lo || v[0] < prev || v[0] > end || v[1] < 1 || v[1] > 10000000 || v[2] < 1 || v[2] > 100000000 || q > 10000000000 {
			return fmt.Errorf("无效收盘逐笔数据")
		}
		t, p, n := v[0], v[1], v[2]
		prev = t
		k := 120 + (t-46800)/60
		if byMinute[k] == nil {
			byMinute[k] = &bar{o: p, h: p, l: p}
		}
		b := byMinute[k]
		b.h = max(b.h, p)
		b.l = min(b.l, p)
		b.c = p
		b.q += n
		b.a += p * n
		if t > end-60 {
			q += n
			amt += p * n
		}
	}
	if q <= 0 || (2*amt+q)/(2*q) != int64(math.Round(s.OHLC[3]*100)) {
		return fmt.Errorf("收盘加权结果与日线不符")
	}
	for _, r := range s.Bars {
		if len(r) != 7 {
			return fmt.Errorf("分钟字段不完整")
		}
		k := int64(r[0])
		if k < 120+(lo-46800)/60 {
			continue
		}
		b := byMinute[k]
		if b == nil || float64(b.o)/100 != r[1] || float64(b.h)/100 != r[2] || float64(b.l)/100 != r[3] || float64(b.c)/100 != r[4] || float64(b.q) != r[5] || float64(b.a)/100 != r[6] {
			return fmt.Errorf("分钟与逐笔不一致")
		}
		delete(byMinute, k)
	}
	if len(byMinute) != 0 {
		return fmt.Errorf("收盘窗口缺分钟")
	}
	p := append([]float64(nil), s.OHLC...)
	p[3] = float64(last[1]) / 100
	return market.CheckSession(p, s.Bars)
}

// 只允许来源明确的增量聚合及订正片段被整日核验的成交序列替换，不覆盖其他逐笔档案。
func canReplaceMinute(source, old string) bool {
	if old == SourceAgg {
		return true
	}
	if source == "sina_tx_close" || source == "sina_history" {
		return old == "sina_verified" || old == "sina_zero"
	}
	if source == "dw_verified" {
		return old == "dw_zero" || old == "dw_verified"
	}
	if source != "l2_sohu" && source != "l2_close_vwap" {
		return false
	}
	switch old {
	case "call_tdx_em", "agg_cum_delta", "agg_sse_vol", "agg_unit_fix", "dw_flat", "tape_verified", "tape_zero":
		return true
	}
	return false
}
func canRefineDaily(old, source string) bool {
	if old == source {
		return true
	}
	switch old {
	case "tdx_sohu_f32", "sina120_sohu", "em_tdx_vol", "dw_flat_tdx", "eastmoney", SourceAgg, "tdx_sina_hq", "sina_tx_close":
		return true
	}
	return false
}

// RecoveryLimit 同时约束命令和直接调用方的事务规模。分钟最多 720 行。
func RecoveryLimit(minutes bool) int {
	if minutes {
		return 3
	}
	return 180
}

const recoverySQLRows = 120
