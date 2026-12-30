// Package data 是 datahub 的数据访问层：ent 仓储、Redis 快照、外部数据源客户端。
package data

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"server/app/datahub/internal/biz"
	"server/ent"
	"server/ent/backfilljob"
	"server/ent/collectcursor"
	"server/ent/dataqualityissue"
	"server/ent/datasetrecord"
	"server/ent/equityunlock"
	"server/ent/financereport"
	"server/ent/hotrank"
	"server/ent/hsgttop10"
	"server/ent/lhbseat"
	"server/ent/limitpool"
	"server/ent/macroseries"
	"server/ent/margindetail"
	"server/ent/marginmarket"
	"server/ent/marketdata"
	"server/ent/moneyflow"
	"server/ent/overseasquote"
	"server/ent/position"
	"server/ent/rawresponse"
	"server/ent/sector"
	"server/ent/sectormember"
	"server/ent/sourcehealth"
	"server/ent/stockbasic"
	"server/ent/stockdailybasic"
	"server/ent/stocknamehistory"
	"server/ent/tradesignal"
	"server/pkg/dataset"
	"server/pkg/events"
	"server/pkg/outbox"
	"server/pkg/tradecal"

	entsql "entgo.io/ent/dialect/sql"
)

const batchSize = 1000

// Repo 用 ent 实现 biz.Repo。
type Repo struct {
	client *ent.Client
	// 源状态变更历史（N-08）：每个「域|源」最后记下的状态，首次写入时从 source_state_log 补齐
	stateMu   sync.Mutex
	lastState map[string]string
}

func NewRepo(client *ent.Client) *Repo { return &Repo{client: client} }

var _ biz.Repo = (*Repo)(nil)

// withReady 在一个事务里执行写入，并把 md.<domain>.ready 写进 outbox。
func (r *Repo) withReady(ctx context.Context, rd biz.Ready, fn func(tx *ent.Tx) (int, error)) (int, error) {
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return 0, err
	}
	n, err := fn(tx)
	if err != nil {
		_ = tx.Rollback()
		return 0, err
	}
	if rd.Domain != "" {
		rd.Count = n + rd.Prior
		env, err := events.NewWithContext(ctx, "datahub", events.SubjectMDReady(rd.Domain), rd)
		if err != nil {
			_ = tx.Rollback()
			return 0, err
		}
		if err := outbox.Insert(ctx, tx, env); err != nil {
			_ = tx.Rollback()
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return n, nil
}

func chunks[T any](items []T, fn func(part []T) error) error {
	for i := 0; i < len(items); i += batchSize {
		j := i + batchSize
		if j > len(items) {
			j = len(items)
		}
		if err := fn(items[i:j]); err != nil {
			return err
		}
	}
	return nil
}

func shanghaiLoc() *time.Location { return tradecal.Shanghai() }

func day(t time.Time) time.Time {
	d := t.In(tradecal.Shanghai())
	return time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, tradecal.Shanghai())
}

func (r *Repo) UpsertSecurities(ctx context.Context, items []biz.Security, source string, rd biz.Ready) (int, error) {
	return r.withReady(ctx, rd, func(tx *ent.Tx) (int, error) {
		for _, s := range items {
			event := day(time.Now())
			if s.AvailableAt != nil {
				event = *s.AvailableAt
			}
			if err := captureDataset(ctx, tx, "security", s.Symbol, source, event, s.Availability, dataset.Security{Symbol: s.Symbol, Name: s.Name, ListDate: s.ListDate, DelistDate: s.DelistDate, ST: s.ST, Suspended: s.Suspended}); err != nil {
				return 0, err
			}
		}
		err := chunks(items, func(part []biz.Security) error {
			bulk := make([]*ent.StockBasicCreate, 0, len(part))
			for _, s := range part {
				c := tx.StockBasic.Create().
					SetStockCode(s.Symbol).
					SetStockName(s.Name).
					SetMarket(s.Market).
					SetStFlag(s.ST).
					SetSuspendFlag(s.Suspended).
					SetUpdateTime(time.Now()).
					SetNillableListDate(s.ListDate).
					SetNillableDelistDate(s.DelistDate).
					SetNillableTotalShare(s.TotalShare).
					SetNillableFloatShare(s.FloatShare).
					SetNillableFreeShare(s.FreeShare).
					SetNillablePeTtm(s.PeTtm).
					SetNillablePb(s.Pb).
					SetNillableCircMv(s.CircMv).
					SetNillableTotalMv(s.TotalMv)
				if s.Industry != "" {
					c.SetIndustry(s.Industry)
				}
				bulk = append(bulk, c)
			}
			return tx.StockBasic.CreateBulk(bulk...).
				OnConflictColumns(stockbasic.FieldStockCode).
				Update(func(u *ent.StockBasicUpsert) {
					u.UpdateStockName()
					u.UpdateMarket()
					u.UpdateStFlag()
					// 证券枚举不提供盘中停牌标志，不允许用缺省 false 覆写，也不能刷新准入时间。
					if source != biz.SourceTdxTCP && source != biz.SourceTdxLocal {
						u.UpdateSuspendFlag()
						u.UpdateUpdateTime()
					}
				}).Exec(ctx)
		})
		if err != nil {
			return 0, fmt.Errorf("upsert stock_basic: %w", err)
		}
		// 各源字段完整度不同，可空字段只在有值时覆盖，避免备源把主源写好的上市日、股本清空。
		for _, s := range items {
			upd := tx.StockBasic.Update().Where(stockbasic.StockCodeEQ(s.Symbol))
			n := 0
			if s.ListDate != nil {
				upd.SetListDate(*s.ListDate)
				n++
			}
			if s.DelistDate != nil {
				upd.SetDelistDate(*s.DelistDate)
				n++
			}
			if s.TotalShare != nil {
				upd.SetTotalShare(*s.TotalShare)
				n++
			}
			if s.FloatShare != nil {
				upd.SetFloatShare(*s.FloatShare)
				n++
			}
			if s.FreeShare != nil {
				upd.SetFreeShare(*s.FreeShare)
				n++
			}
			if s.PeTtm != nil {
				upd.SetPeTtm(*s.PeTtm)
				n++
			}
			if s.Pb != nil {
				upd.SetPb(*s.Pb)
				n++
			}
			if s.CircMv != nil {
				upd.SetCircMv(*s.CircMv)
				n++
			}
			if s.TotalMv != nil {
				upd.SetTotalMv(*s.TotalMv)
				n++
			}
			if s.Industry != "" {
				upd.SetIndustry(s.Industry)
				n++
			}
			if n == 0 {
				continue
			}
			if err := upd.Exec(ctx); err != nil {
				return 0, err
			}
		}
		return len(items), nil
	})
}

func (r *Repo) UpsertNameChanges(ctx context.Context, items []biz.NameChange, source string) (int, error) {
	type key struct{ sym, start string }
	uniq := map[key]biz.NameChange{} // 源头同一次更名可能重复给行，同键两次会让整条 upsert 报错
	syms := map[string]bool{}
	for _, it := range items {
		uniq[key{it.Symbol, day(it.Start).Format("2006-01-02")}] = it
		syms[it.Symbol] = true
	}
	return r.withReady(ctx, biz.Ready{}, func(tx *ent.Tx) (int, error) {
		bulk := make([]*ent.StockNameHistoryCreate, 0, len(uniq))
		for _, it := range uniq {
			c := tx.StockNameHistory.Create().SetSymbol(it.Symbol).SetName(truncate(it.Name, 32)).SetStartDate(day(it.Start)).SetSource(source)
			if it.End != nil {
				c.SetEndDate(day(*it.End))
			}
			bulk = append(bulk, c)
		}
		if err := chunks(bulk, func(part []*ent.StockNameHistoryCreate) error {
			return tx.StockNameHistory.CreateBulk(part...).
				OnConflictColumns(stocknamehistory.FieldSymbol, stocknamehistory.FieldStartDate).
				UpdateNewValues().Exec(ctx)
		}); err != nil {
			return 0, fmt.Errorf("upsert stock_name_history: %w", err)
		}
		// 增量只拿到新的一段，旧的一段仍是「至今」，两段会同时生效；接上截止日。
		for sym := range syms {
			rows, err := tx.StockNameHistory.Query().Where(stocknamehistory.SymbolEQ(sym)).Order(stocknamehistory.ByStartDate()).All(ctx)
			if err != nil {
				return 0, err
			}
			for i := 0; i+1 < len(rows); i++ {
				end := day(rows[i+1].StartDate).AddDate(0, 0, -1)
				if rows[i].EndDate != nil && !day(*rows[i].EndDate).After(end) {
					continue
				}
				if err := tx.StockNameHistory.UpdateOne(rows[i]).SetEndDate(end).Exec(ctx); err != nil {
					return 0, err
				}
			}
		}
		return len(uniq), nil
	})
}

func (r *Repo) UpsertBars(ctx context.Context, bars []biz.Bar, source string, rd biz.Ready) (int, error) {
	if source == biz.SourceTdxArchive {
		return r.upsertSupplementBars(ctx, bars, source, rd)
	}
	return r.withReady(ctx, rd, func(tx *ent.Tx) (int, error) {
		for _, b := range bars {
			if rd.SkipVintage {
				break
			}
			key := b.Symbol + "/" + b.Freq + "/" + b.Time.UTC().Format(time.RFC3339Nano)
			if err := captureDataset(ctx, tx, "bar", key, source, b.Time, b.Availability, dataset.Bar{Symbol: b.Symbol, Time: b.Time, Freq: b.Freq, Open: b.Open, High: b.High, Low: b.Low, Close: b.Close, PreClose: b.PreClose, Volume: b.Volume, Amount: b.Amount}); err != nil {
				return 0, err
			}
		}
		if source == biz.SourceSina && len(bars) > 0 && bars[0].Freq == "1m" {
			return writeReconciledMinutes(ctx, tx, bars)
		}
		// 前收只在源头给出时覆盖（通达信文件没有前收），所以分两批写；不再逐行补一次 UPDATE。
		var withPre, withoutPre []biz.Bar
		for _, b := range bars {
			if b.PreClose != nil && b.Freq == "1d" {
				withPre = append(withPre, b)
			} else {
				withoutPre = append(withoutPre, b)
			}
		}
		for _, group := range []struct {
			bars []biz.Bar
			pre  bool
		}{{withPre, true}, {withoutPre, false}} {
			err := chunks(group.bars, func(part []biz.Bar) error {
				bulk := make([]*ent.MarketDataCreate, 0, len(part))
				for _, b := range part {
					bulk = append(bulk, tx.MarketData.Create().
						SetSymbol(b.Symbol).
						SetBarTime(b.Time).
						SetFreq(b.Freq).
						SetOpen(b.Open).
						SetHigh(b.High).
						SetLow(b.Low).
						SetClose(b.Close).
						SetVolume(b.Volume).
						SetAmount(b.Amount).
						SetNillablePreClose(b.PreClose).
						SetSource(source))
				}
				return tx.MarketData.CreateBulk(bulk...).
					OnConflictColumns(marketdata.FieldSymbol, marketdata.FieldBarTime, marketdata.FieldFreq).
					Update(func(u *ent.MarketDataUpsert) {
						u.UpdateOpen()
						u.UpdateHigh()
						u.UpdateLow()
						u.UpdateClose()
						u.UpdateVolume()
						u.UpdateAmount()
						u.UpdateSource()
						if group.pre {
							u.UpdatePreClose()
						}
					}).Exec(ctx)
			})
			if err != nil {
				return 0, fmt.Errorf("upsert market_data: %w", err)
			}
		}
		return len(bars), nil
	})
}

func (r *Repo) UpdateAdjFactors(ctx context.Context, items []biz.AdjFactor, rd biz.Ready) (int, error) {
	return r.withReady(ctx, rd, func(tx *ent.Tx) (int, error) {
		n := 0
		for _, a := range items {
			if err := captureDataset(ctx, tx, "adj_factor", a.Symbol+"/"+day(a.Date).Format("2006-01-02"), rd.Source, day(a.Date), a.Availability, dataset.AdjFactor{Symbol: a.Symbol, Date: day(a.Date), Factor: a.Factor}); err != nil {
				return 0, err
			}
			k, err := tx.MarketData.Update().
				Where(marketdata.SymbolEQ(a.Symbol), marketdata.BarTimeEQ(day(a.Date)), marketdata.FreqEQ("1d")).
				SetAdjFactor(a.Factor).Save(ctx)
			if err != nil {
				return 0, err
			}
			n += k
		}
		return n, nil
	})
}

func (r *Repo) UpsertLimitPool(ctx context.Context, d time.Time, items []biz.LimitEntry, source string, rd biz.Ready) (int, error) {
	now := time.Now()
	return r.withReady(ctx, rd, func(tx *ent.Tx) (int, error) {
		// 池子是当前名单，不是流水：上午涨停、午后开板的股票会从涨停池转到炸板池，
		// 旧行不清就会两边各算一次，收盘涨停家数和炸板率都虚高。只清本批给出的池，缺席的池可能是源丢块。
		inPool := map[string][]string{}
		for _, e := range items {
			inPool[e.Pool] = append(inPool[e.Pool], e.Symbol)
		}
		for pool, syms := range inPool {
			if _, err := tx.LimitPool.Delete().Where(limitpool.TradeDateEQ(day(d)), limitpool.PoolEQ(pool), limitpool.SymbolNotIn(syms...)).Exec(ctx); err != nil {
				return 0, err
			}
		}
		bulk := make([]*ent.LimitPoolCreate, 0, len(items))
		for _, e := range items {
			bulk = append(bulk, tx.LimitPool.Create().
				SetTradeDate(day(d)).
				SetSymbol(e.Symbol).
				SetPool(e.Pool).
				SetName(e.Name).
				SetNillableClose(e.Close).
				SetNillablePctChg(e.PctChg).
				SetNillableAmount(e.Amount).
				SetNillableFirstSealAt(e.FirstSealAt).
				SetNillableLastSealAt(e.LastSealAt).
				SetOpenCount(e.OpenCount).
				SetSealAmount(e.SealAmount).
				SetConsecutive(e.Consecutive).
				SetReason(e.Reason).
				SetSource(source).
				SetAsOf(now))
		}
		err := chunks(bulk, func(part []*ent.LimitPoolCreate) error {
			return tx.LimitPool.CreateBulk(part...).
				OnConflictColumns(limitpool.FieldTradeDate, limitpool.FieldSymbol, limitpool.FieldPool).
				UpdateNewValues().Exec(ctx)
		})
		return len(items), err
	})
}

func (r *Repo) UpsertMoneyFlows(ctx context.Context, d time.Time, items []biz.MoneyFlow, source string, rd biz.Ready) (int, error) {
	return r.withReady(ctx, rd, func(tx *ent.Tx) (int, error) {
		bulk := make([]*ent.MoneyFlowCreate, 0, len(items))
		for _, m := range items {
			bulk = append(bulk, tx.MoneyFlow.Create().
				SetSymbol(m.Symbol).
				SetTradeDate(day(d)).
				SetNillableMainNet(m.MainNet).
				SetNillableSuperNet(m.SuperNet).
				SetNillableBigNet(m.BigNet).
				SetNillableMidNet(m.MidNet).
				SetNillableSmallNet(m.SmallNet).
				SetSource(source))
		}
		err := chunks(bulk, func(part []*ent.MoneyFlowCreate) error {
			return tx.MoneyFlow.CreateBulk(part...).
				OnConflictColumns(moneyflow.FieldSymbol, moneyflow.FieldTradeDate).
				UpdateNewValues().
				// 整批都没有的列不会出现在 INSERT 里，不显式更新就会留下上一个源的值。
				Update(func(u *ent.MoneyFlowUpsert) {
					u.UpdateMainNet().UpdateSuperNet().UpdateBigNet().UpdateMidNet().UpdateSmallNet()
				}).Exec(ctx)
		})
		return len(items), err
	})
}

func (r *Repo) UpsertLhbSeats(ctx context.Context, d time.Time, items []biz.LhbSeat, rd biz.Ready) (int, error) {
	// 同一席位同时出现在买卖榜时合并成一行。
	type key struct{ sym, reason, seat string }
	merged := map[key]*biz.LhbSeat{}
	var order []key
	for _, s := range items {
		k := key{s.Symbol, truncate(s.Reason, 128), truncate(s.SeatName, 128)}
		if m, ok := merged[k]; ok {
			m.BuyAmount += s.BuyAmount
			m.SellAmount += s.SellAmount
			continue
		}
		c := s
		c.Reason, c.SeatName = k.reason, k.seat
		merged[k] = &c
		order = append(order, k)
	}
	return r.withReady(ctx, rd, func(tx *ent.Tx) (int, error) {
		bulk := make([]*ent.LhbSeatCreate, 0, len(order))
		for _, k := range order {
			s := merged[k]
			bulk = append(bulk, tx.LhbSeat.Create().
				SetSymbol(s.Symbol).
				SetTradeDate(day(d)).
				SetReason(s.Reason).
				SetSeatName(s.SeatName).
				SetBuyAmount(s.BuyAmount).
				SetSellAmount(s.SellAmount))
		}
		err := chunks(bulk, func(part []*ent.LhbSeatCreate) error {
			return tx.LhbSeat.CreateBulk(part...).
				OnConflictColumns(lhbseat.FieldSymbol, lhbseat.FieldTradeDate, lhbseat.FieldReason, lhbseat.FieldSeatName).
				UpdateNewValues().Exec(ctx)
		})
		return len(order), err
	})
}

func (r *Repo) UpsertUnlockPlans(ctx context.Context, from, to time.Time, items []biz.UnlockPlan, source string, rd biz.Ready) (int, error) {
	return r.withReady(ctx, rd, func(tx *ent.Tx) (int, error) {
		// 窗口内整批替换：源头推迟/取消的解禁批次同步消失；空窗只删不写，是真无解禁。
		if _, err := tx.EquityUnlock.Delete().
			Where(equityunlock.FreeDateGTE(day(from)), equityunlock.FreeDateLTE(day(to))).
			Exec(ctx); err != nil {
			return 0, err
		}
		bulk := make([]*ent.EquityUnlockCreate, 0, len(items))
		for _, p := range items {
			cr := tx.EquityUnlock.Create().
				SetSymbol(p.Symbol).
				SetFreeDate(day(p.FreeDate)).
				SetLiftType(truncate(p.LiftType, 64)).
				SetShares(p.Shares).
				SetNillableBatchHolderNum(p.BatchHolderNum).
				SetNillableRatioPct(p.RatioPct).
				SetNillableTotalRatioPct(p.TotalRatioPct).
				SetNillableMarketValue(p.MarketValue).
				SetSource(source).
				SetUpdatedAt(time.Now())
			bulk = append(bulk, cr)
		}
		err := chunks(bulk, func(part []*ent.EquityUnlockCreate) error {
			return tx.EquityUnlock.CreateBulk(part...).
				OnConflictColumns(equityunlock.FieldSymbol, equityunlock.FieldFreeDate, equityunlock.FieldLiftType).
				UpdateNewValues().Exec(ctx)
		})
		return len(items), err
	})
}

// UpsertBlockTrades 落某日大宗交易：PIT append-only 过渡落库（dataset_record，零迁移）。
// 业务键 symbol/交易日/买卖营业部；同日同对手方同价同量的重复申报与整批重采都靠
// payload 规范化后的 revision_hash 幂等去重。披露时间未知——available_at 留空记 unknown
// （没取到≠0，禁止拿采集时钟冒充披露证据）。
func (r *Repo) UpsertBlockTrades(ctx context.Context, d time.Time, items []biz.BlockTrade, source string, rd biz.Ready) (int, error) {
	return r.withReady(ctx, rd, func(tx *ent.Tx) (int, error) {
		for _, t := range items {
			key := t.Symbol + "/" + day(t.TradeDate).Format("2006-01-02") + "/" + truncate(t.Buyer, 64) + "/" + truncate(t.Seller, 64)
			if err := captureDataset(ctx, tx, "block_trade", key, source, day(t.TradeDate), dataset.Availability{}, t); err != nil {
				return 0, err
			}
		}
		return len(items), nil
	})
}

func (r *Repo) UpsertMargins(ctx context.Context, d time.Time, items []biz.Margin, source string, rd biz.Ready) (int, error) {
	return r.withReady(ctx, rd, func(tx *ent.Tx) (int, error) {
		bulk := make([]*ent.MarginDetailCreate, 0, len(items))
		for _, m := range items {
			bulk = append(bulk, tx.MarginDetail.Create().
				SetSymbol(m.Symbol).
				SetTradeDate(day(d)).
				SetNillableRzye(m.Rzye).
				SetNillableRzmre(m.Rzmre).
				SetNillableRzche(m.Rzche).
				SetNillableRqye(m.Rqye).
				SetNillableRqmcl(m.Rqmcl).
				SetNillableRzrqye(m.Rzrqye).
				SetSource(source))
		}
		err := chunks(bulk, func(part []*ent.MarginDetailCreate) error {
			return tx.MarginDetail.CreateBulk(part...).
				OnConflictColumns(margindetail.FieldSymbol, margindetail.FieldTradeDate).
				UpdateNewValues().
				Update(func(u *ent.MarginDetailUpsert) { // 同 money_flow：新源缺的列要清空
					u.UpdateRzye().UpdateRzmre().UpdateRzche().UpdateRqye().UpdateRqmcl().UpdateRzrqye()
				}).Exec(ctx)
		})
		return len(items), err
	})
}

// UpsertMarginMkt 写全市场两融汇总（trade_date+exchange 幂等）。数值列
// SetNillable：源缺列保持 NULL，不冒充 0（0.数据纪律 §3）。
func (r *Repo) UpsertMarginMkt(ctx context.Context, d time.Time, items []biz.MarginMkt, source string, rd biz.Ready) (int, error) {
	return r.withReady(ctx, rd, func(tx *ent.Tx) (int, error) {
		bulk := make([]*ent.MarginMarketCreate, 0, len(items))
		for _, m := range items {
			bulk = append(bulk, tx.MarginMarket.Create().
				SetTradeDate(day(d)).
				SetExchange(m.Exchange).
				SetNillableRzye(m.Rzye).
				SetNillableRzmre(m.Rzmre).
				SetNillableRzche(m.Rzche).
				SetNillableRqye(m.Rqye).
				SetNillableRqmcl(m.Rqmcl).
				SetNillableRzrqye(m.Rzrqye).
				SetSource(source))
		}
		err := chunks(bulk, func(part []*ent.MarginMarketCreate) error {
			return tx.MarginMarket.CreateBulk(part...).
				OnConflictColumns(marginmarket.FieldTradeDate, marginmarket.FieldExchange).
				UpdateNewValues().Exec(ctx)
		})
		return len(items), err
	})
}

func (r *Repo) UpsertHsgtTop10(ctx context.Context, d time.Time, items []biz.HsgtTop, source string, rd biz.Ready) (int, error) {
	return r.withReady(ctx, rd, func(tx *ent.Tx) (int, error) {
		bulk := make([]*ent.HsgtTop10Create, 0, len(items))
		for _, h := range items {
			bulk = append(bulk, tx.HsgtTop10.Create().
				SetTradeDate(day(d)).
				SetSymbol(h.Symbol).
				SetChannel(h.Channel).
				SetRank(h.Rank).
				SetName(h.Name).
				SetNillableClose(h.Close).
				SetNillablePctChg(h.PctChg).
				SetAmount(h.Amount).
				SetNillableNetAmount(h.NetAmount).
				SetSource(source))
		}
		err := tx.HsgtTop10.CreateBulk(bulk...).
			OnConflictColumns(hsgttop10.FieldTradeDate, hsgttop10.FieldSymbol, hsgttop10.FieldChannel).
			UpdateNewValues().Exec(ctx)
		return len(items), err
	})
}

// SyncSectors 写板块与成分：新成分记 in_date，消失的成分记 out_date。只处理本次给出的板块。
// 同时把行业、概念回写 stock_basic，供 M03 关联词典使用。
func (r *Repo) SyncSectors(ctx context.Context, d time.Time, items []biz.Sector, source string, rd biz.Ready) (int, error) {
	today := day(d)
	return r.withReady(ctx, rd, func(tx *ent.Tx) (int, error) {
		for _, s := range items {
			s.Members = append([]string{}, s.Members...)
			sort.Strings(s.Members)
			if err := captureDataset(ctx, tx, "sector_members", s.Code+"/"+today.Format("2006-01-02"), source, today, s.Availability, s); err != nil {
				return 0, err
			}
		}
		bulk := make([]*ent.SectorCreate, 0, len(items))
		codes := make([]string, 0, len(items))
		for _, s := range items {
			bulk = append(bulk, tx.Sector.Create().SetCode(s.Code).SetName(truncate(s.Name, 64)).SetKind(s.Kind).SetSource(source))
			codes = append(codes, s.Code)
		}
		if err := chunks(bulk, func(part []*ent.SectorCreate) error {
			return tx.Sector.CreateBulk(part...).OnConflictColumns(sector.FieldCode).UpdateNewValues().Exec(ctx)
		}); err != nil {
			return 0, fmt.Errorf("upsert sector: %w", err)
		}
		open := map[string]map[string]int{}
		for i := 0; i < len(codes); i += batchSize {
			j := min(i+batchSize, len(codes))
			rows, err := tx.SectorMember.Query().
				Where(sectormember.SectorCodeIn(codes[i:j]...), sectormember.OutDateIsNil()).
				All(ctx)
			if err != nil {
				return 0, err
			}
			for _, m := range rows {
				if open[m.SectorCode] == nil {
					open[m.SectorCode] = map[string]int{}
				}
				open[m.SectorCode][m.Symbol] = m.ID
			}
		}
		var add []*ent.SectorMemberCreate
		var closeIDs []int
		changed := 0
		for _, s := range items {
			now := map[string]bool{}
			for _, sym := range s.Members {
				now[sym] = true
				if _, ok := open[s.Code][sym]; !ok {
					add = append(add, tx.SectorMember.Create().SetSectorCode(s.Code).SetSymbol(sym).SetInDate(today))
				}
			}
			for sym, id := range open[s.Code] {
				if !now[sym] {
					closeIDs = append(closeIDs, id)
				}
			}
		}
		if err := chunks(add, func(part []*ent.SectorMemberCreate) error {
			return tx.SectorMember.CreateBulk(part...).
				OnConflictColumns(sectormember.FieldSectorCode, sectormember.FieldSymbol, sectormember.FieldInDate).
				Update(func(u *ent.SectorMemberUpsert) { u.ClearOutDate() }).Exec(ctx)
		}); err != nil {
			return 0, fmt.Errorf("insert sector_member: %w", err)
		}
		changed += len(add)
		if err := chunks(closeIDs, func(part []int) error {
			return tx.SectorMember.Update().Where(sectormember.IDIn(part...)).SetOutDate(today).Exec(ctx)
		}); err != nil {
			return 0, err
		}
		changed += len(closeIDs)
		if err := writeStockSectors(ctx, tx, items); err != nil {
			return 0, err
		}
		return changed, nil
	})
}

func writeStockSectors(ctx context.Context, tx *ent.Tx, items []biz.Sector) error {
	industry := map[string]string{}
	concepts := map[string][]string{}
	for _, s := range items {
		for _, sym := range s.Members {
			switch s.Kind {
			case biz.SectorIndustry:
				if _, ok := industry[sym]; !ok {
					industry[sym] = s.Name
				}
			case biz.SectorConcept:
				concepts[sym] = append(concepts[sym], s.Name)
			}
		}
	}
	syms := map[string]bool{}
	for s := range industry {
		syms[s] = true
	}
	for s := range concepts {
		syms[s] = true
	}
	for sym := range syms {
		upd := tx.StockBasic.Update().Where(stockbasic.StockCodeEQ(sym))
		if v, ok := industry[sym]; ok {
			upd.SetIndustry(truncate(v, 64))
		}
		if v, ok := concepts[sym]; ok {
			sort.Strings(v)
			upd.SetConcept(strings.Join(v, ","))
		}
		if err := upd.Exec(ctx); err != nil {
			return err
		}
	}
	return nil
}

func (r *Repo) UpsertFinance(ctx context.Context, items []biz.FinanceItem, source string, rd biz.Ready) (int, error) {
	return r.withReady(ctx, rd, func(tx *ent.Tx) (int, error) {
		for _, f := range items {
			if err := captureDataset(ctx, tx, "finance", f.Symbol+"/"+f.EndDate.Format("2006-01-02")+"/"+f.Kind, source, f.EndDate, f.Availability, f); err != nil {
				return 0, err
			}
		}
		bulk := make([]*ent.FinanceReportCreate, 0, len(items))
		seen := map[string]bool{}
		for _, f := range items {
			k := f.Symbol + f.EndDate.Format("20060102") + f.Kind + f.AnnDate.Format("20060102")
			if seen[k] {
				continue
			}
			seen[k] = true
			c := tx.FinanceReport.Create().
				SetSymbol(f.Symbol).
				SetEndDate(day(f.EndDate)).
				SetKind(f.Kind).
				SetAnnDate(day(f.AnnDate)).
				SetForecastType(truncate(f.ForecastType, 16)).
				SetNillableNetProfit(f.NetProfit).
				SetNillableNetProfitYoy(f.NetProfitYoY).
				SetSummary(f.Summary).
				SetSource(source)
			if f.Data != nil {
				c.SetData(f.Data)
			}
			bulk = append(bulk, c)
		}
		err := chunks(bulk, func(part []*ent.FinanceReportCreate) error {
			return tx.FinanceReport.CreateBulk(part...).
				OnConflictColumns(financereport.FieldSymbol, financereport.FieldEndDate, financereport.FieldKind, financereport.FieldAnnDate).
				UpdateNewValues().Exec(ctx)
		})
		return len(bulk), err
	})
}

func (r *Repo) UpsertOverseas(ctx context.Context, items []biz.OverseasQuote, source string, rd biz.Ready) (int, error) {
	return r.withReady(ctx, rd, func(tx *ent.Tx) (int, error) {
		bulk := make([]*ent.OverseasQuoteCreate, 0, len(items))
		for _, q := range items {
			close := q.Close
			bulk = append(bulk, tx.OverseasQuote.Create().
				SetCode(q.Code).
				SetName(truncate(q.Name, 64)).
				SetTradeDate(time.Date(q.TradeDate.Year(), q.TradeDate.Month(), q.TradeDate.Day(), 0, 0, 0, 0, tradecal.Shanghai())).
				SetClose(close).
				SetNillablePctChg(q.PctChg).
				SetAsOf(q.AsOf).
				SetSource(source))
		}
		err := tx.OverseasQuote.CreateBulk(bulk...).
			OnConflictColumns(overseasquote.FieldCode, overseasquote.FieldTradeDate).
			UpdateNewValues().Exec(ctx)
		return len(items), err
	})
}

func (r *Repo) UpsertMacro(ctx context.Context, items []biz.MacroPoint, source string, rd biz.Ready) (int, error) {
	if source == biz.SourceOpenBBFred {
		return r.upsertSupplementMacro(ctx, items, source, rd)
	}
	now := time.Now()
	return r.withReady(ctx, rd, func(tx *ent.Tx) (int, error) {
		bulk := make([]*ent.MacroSeriesCreate, 0, len(items))
		for _, m := range items {
			if err := captureDataset(ctx, tx, "macro", m.Code+"/"+day(m.Date).Format("2006-01-02"), source, day(m.Date), m.Availability, m); err != nil {
				return 0, err
			}
			bulk = append(bulk, tx.MacroSeries.Create().
				SetCode(m.Code).
				SetName(truncate(m.Name, 64)).
				SetObsDate(day(m.Date)).
				SetValue(m.Value).
				SetUnit(m.Unit).
				SetSource(source).
				SetAsOf(now))
		}
		err := chunks(bulk, func(part []*ent.MacroSeriesCreate) error {
			return tx.MacroSeries.CreateBulk(part...).
				OnConflictColumns(macroseries.FieldCode, macroseries.FieldObsDate).
				UpdateNewValues().Exec(ctx)
		})
		if err != nil {
			return 0, err
		}
		// 旧版把采集日当成统计日期写过错值，排在真实最新一期之后会一直被当成最新，随采随清。
		newest := map[string]time.Time{}
		for _, m := range items {
			if o := day(m.Date); o.After(newest[m.Code]) {
				newest[m.Code] = o
			}
		}
		for code, o := range newest {
			if _, err := tx.MacroSeries.Delete().Where(macroseries.CodeEQ(code), macroseries.SourceEQ(source), macroseries.ObsDateGT(o)).Exec(ctx); err != nil {
				return 0, err
			}
		}
		return len(items), nil
	})
}

func (r *Repo) InsertHotRank(ctx context.Context, at time.Time, items []biz.HotItem, source string) (int, error) {
	bulk := make([]*ent.HotRankCreate, 0, len(items))
	for _, h := range items {
		bulk = append(bulk, r.client.HotRank.Create().
			SetBoard(h.Board).SetSnapTime(at).SetRank(h.Rank).SetSymbol(h.Symbol).SetNillableHeat(h.Heat).SetSource(source))
	}
	err := r.client.HotRank.CreateBulk(bulk...).
		OnConflictColumns(hotrank.FieldBoard, hotrank.FieldSnapTime, hotrank.FieldRank).
		UpdateNewValues().Exec(ctx)
	return len(items), err
}

func (r *Repo) ActiveSymbols(ctx context.Context, d time.Time) ([]string, error) {
	dd := day(d)
	q := r.client.StockBasic.Query().Where(
		stockbasic.Or(stockbasic.ListDateIsNil(), stockbasic.ListDateLTE(dd)),
		stockbasic.Or(stockbasic.DelistDateIsNil(), stockbasic.DelistDateGT(dd)),
	)
	// 停牌标记只代表当前状态，补历史时不按它过滤。
	if dd.Equal(day(time.Now())) {
		q = q.Where(stockbasic.SuspendFlagEQ(false))
	}
	return q.Select(stockbasic.FieldStockCode).Strings(ctx)
}

// gubaWatchCap 股吧观察清单上限：gbapi 每股强制 ≥2s 间隔（gubaInterval），30 只一轮
// 约 1 分钟出头，与 worker 15 分钟低频节奏配套；超出部分按「持仓优先、信号时间倒序」截断。
const gubaWatchCap = 30

// GubaWatchSymbols 组装股吧低频扫描清单：当前持仓（quantity>0）∪ 近 3 日信号股，
// 去重后截断到 cap。空仓且无新信号时空清单合法——guba 侧返回 ErrUnsupported 计跳过
// 不计失败，刷盘期从零仓起步不会刷红。
func (r *Repo) GubaWatchSymbols(ctx context.Context, now time.Time) ([]string, error) {
	pos, err := r.client.Position.Query().
		Where(position.QuantityGT(0)).
		Select(position.FieldSymbol).Strings(ctx)
	if err != nil {
		return nil, err
	}
	sigs, err := r.client.TradeSignal.Query().
		Where(tradesignal.SignalTimeGTE(day(now).AddDate(0, 0, -3))).
		Order(ent.Desc(tradesignal.FieldSignalTime)).
		Select(tradesignal.FieldStockCode).Strings(ctx)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(pos))
	out := make([]string, 0, len(pos))
	for _, s := range append(pos, sigs...) {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
		if len(out) >= gubaWatchCap {
			break
		}
	}
	return out, nil
}

func (r *Repo) DailyBars(ctx context.Context, d time.Time, symbols []string) (map[string]biz.Bar, map[string]string, error) {
	q := r.client.MarketData.Query().Where(marketdata.FreqEQ("1d"), marketdata.BarTimeEQ(day(d)))
	if len(symbols) > 0 {
		q = q.Where(marketdata.SymbolIn(symbols...))
	}
	rows, err := q.All(ctx)
	if err != nil {
		return nil, nil, err
	}
	bars := make(map[string]biz.Bar, len(rows))
	src := make(map[string]string, len(rows))
	for _, m := range rows {
		bars[m.Symbol] = biz.Bar{Symbol: m.Symbol, Time: m.BarTime, Freq: m.Freq,
			Open: deref(m.Open), High: deref(m.High), Low: deref(m.Low), Close: deref(m.Close),
			Volume: derefInt(m.Volume), Amount: deref(m.Amount), PreClose: m.PreClose}
		src[m.Symbol] = m.Source
	}
	return bars, src, nil
}

// prevAdjWindow 覆盖长假；停牌更久的股票再逐只查。
const prevAdjWindow = 30 * 24 * time.Hour

func (r *Repo) PrevAdjBases(ctx context.Context, d time.Time, symbols []string) (map[string]biz.AdjBase, error) {
	end := day(d)
	fields := []string{marketdata.FieldSymbol, marketdata.FieldClose, marketdata.FieldAdjFactor}
	out := make(map[string]biz.AdjBase, len(symbols))
	for i := 0; i < len(symbols); i += batchSize {
		part := symbols[i:min(i+batchSize, len(symbols))]
		rows, err := r.client.MarketData.Query().
			Where(marketdata.FreqEQ("1d"), marketdata.SymbolIn(part...), marketdata.BarTimeLT(end), marketdata.BarTimeGTE(end.Add(-prevAdjWindow))).
			Order(marketdata.ByBarTime()).Select(fields...).All(ctx)
		if err != nil {
			return nil, err
		}
		for _, m := range rows { // 升序，后写的就是最近一根
			out[m.Symbol] = biz.AdjBase{Factor: m.AdjFactor, Close: deref(m.Close)}
		}
	}
	for _, sym := range symbols {
		if _, ok := out[sym]; ok {
			continue
		}
		m, err := r.client.MarketData.Query().
			Where(marketdata.FreqEQ("1d"), marketdata.SymbolEQ(sym), marketdata.BarTimeLT(end)).
			Order(marketdata.ByBarTime(entsql.OrderDesc())).Select(fields...).First(ctx)
		if ent.IsNotFound(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out[sym] = biz.AdjBase{Factor: m.AdjFactor, Close: deref(m.Close)}
	}
	return out, nil
}

func (r *Repo) BarSymbols(ctx context.Context, d time.Time, freq string) ([]string, error) {
	start := day(d)
	return r.client.MarketData.Query().
		Where(marketdata.FreqEQ(freq), marketdata.BarTimeGTE(start), marketdata.BarTimeLT(start.AddDate(0, 0, 1))).
		Unique(true).Select(marketdata.FieldSymbol).Strings(ctx)
}

func (r *Repo) SaveIssues(ctx context.Context, issues []biz.Issue) error {
	// 同一批里同键的问题先合并，避免 ON CONFLICT 在一条语句里命中两次。
	type key struct{ d, c, s, t string }
	merged := map[key]biz.Issue{}
	hits := map[key]int{}
	var order []key
	for _, is := range issues {
		k := key{is.Domain, is.Check, is.Symbol, day(is.TradeDate).Format("20060102")}
		if _, ok := merged[k]; !ok {
			order = append(order, k)
		}
		merged[k] = is
		hits[k]++
	}
	now := time.Now()
	bulk := make([]*ent.DataQualityIssueCreate, 0, len(order))
	for _, k := range order {
		is := merged[k]
		c := r.client.DataQualityIssue.Create().
			SetDomain(is.Domain).
			SetCheckName(is.Check).
			SetSymbol(is.Symbol).
			SetTradeDate(day(is.TradeDate)).
			SetSeverity(is.Severity).
			SetSource(is.Source).
			SetOtherSource(is.OtherSource).
			SetMessage(truncate(is.Message, 2000)).
			SetHits(hits[k]).
			SetFirstSeen(now).
			SetLastSeen(now)
		if is.Detail != nil {
			c.SetDetail(is.Detail)
		}
		bulk = append(bulk, c)
	}
	return chunks(bulk, func(part []*ent.DataQualityIssueCreate) error {
		return r.client.DataQualityIssue.CreateBulk(part...).
			OnConflictColumns(dataqualityissue.FieldDomain, dataqualityissue.FieldCheckName, dataqualityissue.FieldSymbol, dataqualityissue.FieldTradeDate).
			Update(func(u *ent.DataQualityIssueUpsert) {
				u.AddHits(1)
				u.UpdateLastSeen()
				u.UpdateMessage()
				u.UpdateDetail()
				u.UpdateSeverity()
				u.UpdateSource()
				u.UpdateOtherSource()
			}).Exec(ctx)
	})
}

func (r *Repo) ListIssues(ctx context.Context, d *time.Time, domain string, limit int) ([]biz.StoredIssue, error) {
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	q := r.client.DataQualityIssue.Query().Where(dataqualityissue.SeverityNEQ("resolved"))
	if d != nil {
		q = q.Where(dataqualityissue.TradeDateEQ(day(*d)))
	}
	if domain != "" {
		q = q.Where(dataqualityissue.DomainEQ(domain))
	}
	rows, err := q.Order(dataqualityissue.ByLastSeen(entsql.OrderDesc())).Limit(limit).All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]biz.StoredIssue, 0, len(rows))
	for _, x := range rows {
		out = append(out, biz.StoredIssue{ID: x.ID, Hits: x.Hits, LastSeen: x.LastSeen, Issue: biz.Issue{
			Domain: x.Domain, Check: x.CheckName, Symbol: x.Symbol, TradeDate: x.TradeDate, Severity: x.Severity,
			Source: x.Source, OtherSource: x.OtherSource, Message: x.Message, Detail: x.Detail}})
	}
	return out, nil
}

func (r *Repo) SaveHealth(ctx context.Context, rows []biz.Health) error {
	if len(rows) == 0 {
		return nil
	}
	bulk := make([]*ent.SourceHealthCreate, 0, len(rows))
	for _, h := range rows {
		c := r.client.SourceHealth.Create().
			SetDomain(h.Domain).
			SetSource(h.Source).
			SetPriority(h.Priority).
			SetEnabled(h.Enabled).
			SetOfficial(h.Official).
			SetState(h.State).
			SetConsecutiveFailures(h.Failures).
			SetSuccessCount(h.Success).
			SetFailureCount(h.Failure).
			SetLastLatencyMs(h.LastLatency.Milliseconds()).
			SetAvgLatencyMs(h.AvgLatency.Milliseconds()).
			SetLastError(h.LastError).
			SetQuotaUsed(h.QuotaUsed).
			SetQuotaLimit(h.QuotaLimit).
			SetUpdatedAt(time.Now())
		if !h.LastSuccessAt.IsZero() {
			c.SetLastSuccessAt(h.LastSuccessAt)
		}
		if !h.LastFailureAt.IsZero() {
			c.SetLastFailureAt(h.LastFailureAt)
		}
		bulk = append(bulk, c)
	}
	if err := r.client.SourceHealth.CreateBulk(bulk...).
		OnConflictColumns(sourcehealth.FieldDomain, sourcehealth.FieldSource).
		UpdateNewValues().Exec(ctx); err != nil {
		return err
	}
	return r.logStateChanges(ctx, rows)
}

func (r *Repo) LoadHealth(ctx context.Context) ([]biz.Health, error) {
	rows, err := r.client.SourceHealth.Query().All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]biz.Health, 0, len(rows))
	for _, x := range rows {
		h := biz.Health{Domain: x.Domain, Source: x.Source, Success: x.SuccessCount, Failure: x.FailureCount,
			AvgLatency: time.Duration(x.AvgLatencyMs) * time.Millisecond, LastError: x.LastError}
		if x.LastSuccessAt != nil {
			h.LastSuccessAt = *x.LastSuccessAt
		}
		if x.LastFailureAt != nil {
			h.LastFailureAt = *x.LastFailureAt
		}
		if day(x.UpdatedAt).Equal(day(time.Now())) {
			h.QuotaUsed = x.QuotaUsed
		}
		out = append(out, h)
	}
	return out, nil
}

func (r *Repo) Cursor(ctx context.Context, name string) (string, error) {
	row, err := r.client.CollectCursor.Query().Where(collectcursor.NameEQ(name)).Only(ctx)
	if ent.IsNotFound(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return row.Value, nil
}

func (r *Repo) SetCursor(ctx context.Context, name, value string) error {
	return r.client.CollectCursor.Create().SetName(name).SetValue(value).SetUpdatedAt(time.Now()).
		OnConflictColumns(collectcursor.FieldName).UpdateNewValues().Exec(ctx)
}

func (r *Repo) CreateBackfill(ctx context.Context, j biz.BackfillJob) (biz.BackfillJob, error) {
	row, err := r.client.BackfillJob.Create().
		SetDomain(j.Domain).
		SetSymbols(j.Symbols).
		SetStartDate(day(j.Start)).
		SetEndDate(day(j.End)).
		SetSource(j.Source).
		SetStatus(j.Status).
		SetTotal(j.Total).
		SetRequestedBy(truncate(j.RequestedBy, 32)).
		Save(ctx)
	if err != nil {
		return biz.BackfillJob{}, err
	}
	return toJob(row), nil
}

func (r *Repo) UpdateBackfill(ctx context.Context, j biz.BackfillJob) error {
	return r.client.BackfillJob.UpdateOneID(j.ID).
		SetStatus(j.Status).
		SetDone(j.Done).
		SetRows(j.Rows).
		SetError(j.Error).
		SetNillableStartedAt(j.StartedAt).
		SetNillableFinishedAt(j.FinishedAt).
		Exec(ctx)
}

func (r *Repo) GetBackfill(ctx context.Context, id int) (biz.BackfillJob, error) {
	row, err := r.client.BackfillJob.Get(ctx, id)
	if err != nil {
		return biz.BackfillJob{}, err
	}
	return toJob(row), nil
}

// PendingBackfills 返回待执行的任务。服务重启时停在 running 的任务也重新执行，写入是幂等的。
func (r *Repo) PendingBackfills(ctx context.Context) ([]biz.BackfillJob, error) {
	rows, err := r.client.BackfillJob.Query().
		Where(backfilljob.StatusIn(biz.JobPending, biz.JobRunning)).
		Order(backfilljob.ByCreatedAt()).All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]biz.BackfillJob, 0, len(rows))
	for _, x := range rows {
		j := toJob(x)
		if j.Status == biz.JobRunning {
			j.Done, j.Rows = 0, 0
		}
		out = append(out, j)
	}
	return out, nil
}

func toJob(x *ent.BackfillJob) biz.BackfillJob {
	// date 列读回为 UTC 零点渲染，归上海日历日零点后与写入侧 day() 可逆（Equal 比价成立）。
	return biz.BackfillJob{ID: x.ID, Domain: x.Domain, Symbols: x.Symbols, Start: day(x.StartDate), End: day(x.EndDate),
		Source: x.Source, Status: x.Status, Total: x.Total, Done: x.Done, Rows: x.Rows, Error: x.Error,
		RequestedBy: x.RequestedBy, CreatedAt: x.CreatedAt, StartedAt: x.StartedAt, FinishedAt: x.FinishedAt}
}

// RecentBackfills 按创建时间倒序，批量入库时间相同时按 ID 稳定排序。
func (r *Repo) RecentBackfills(ctx context.Context, limit int) ([]biz.BackfillJob, error) {
	rows, err := r.client.BackfillJob.Query().
		Order(backfilljob.ByCreatedAt(entsql.OrderDesc()), backfilljob.ByID(entsql.OrderDesc())).
		Limit(limit).All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]biz.BackfillJob, 0, len(rows))
	for _, row := range rows {
		out = append(out, toJob(row))
	}
	return out, nil
}

// ListBackfills 按域/状态/创建时间下界查补办任务（D10 sunk 确认；含终态）。
func (r *Repo) ListBackfills(ctx context.Context, domain string, statuses []string, since time.Time) ([]biz.BackfillJob, error) {
	q := r.client.BackfillJob.Query()
	if domain != "" {
		q = q.Where(backfilljob.DomainEQ(domain))
	}
	if len(statuses) > 0 {
		q = q.Where(backfilljob.StatusIn(statuses...))
	}
	if !since.IsZero() {
		q = q.Where(backfilljob.CreatedAtGTE(since))
	}
	rows, err := q.Order(backfilljob.ByCreatedAt()).All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]biz.BackfillJob, 0, len(rows))
	for _, x := range rows {
		out = append(out, toJob(x))
	}
	return out, nil
}

// DomainRows 读窗口内已落行数（D10 sunk 确认真回补；读口没有的域一律报错=未确认）。
func (r *Repo) DomainRows(ctx context.Context, domain string, from, to time.Time) (int, error) {
	switch domain {
	case biz.DomainUnlock:
		return r.client.EquityUnlock.Query().
			Where(equityunlock.FreeDateGTE(day(from)), equityunlock.FreeDateLTE(day(to))).Count(ctx)
	case biz.DomainBlockTrade:
		return r.client.DatasetRecord.Query().
			Where(datasetrecord.DomainEQ("block_trade"),
				datasetrecord.EventTimeGTE(day(from)), datasetrecord.EventTimeLTE(day(to))).Count(ctx)
	case biz.DomainDailyBasic:
		return r.client.StockDailyBasic.Query().
			Where(stockdailybasic.TradeDateGTE(day(from)), stockdailybasic.TradeDateLTE(day(to))).Count(ctx)
	case biz.DomainLimitPool:
		// trade_date 由 UpsertLimitPool 用 day()（上海零点）写入，读侧同口径。
		return r.client.LimitPool.Query().
			Where(limitpool.TradeDateGTE(day(from)), limitpool.TradeDateLTE(day(to))).Count(ctx)
	}
	return 0, fmt.Errorf("datahub: %s 没有 sunk 行数读口", domain)
}

func (r *Repo) SaveRaw(ctx context.Context, raw biz.RawRecord) error {
	return r.client.RawResponse.Create().
		SetSource(raw.Source).SetDomain(raw.Domain).SetRequest(raw.Request).
		SetStatus(raw.Status).SetBody(raw.Body).SetFetchedAt(raw.At).Exec(ctx)
}

func (r *Repo) PurgeRaw(ctx context.Context, before time.Time) (int, error) {
	return r.client.RawResponse.Delete().Where(rawresponse.FetchedAtLT(before)).Exec(ctx)
}

func (r *Repo) DispatchOutbox(ctx context.Context, pub biz.Publisher, limit int) (int, error) {
	return outbox.Dispatch(ctx, r.client, pub, limit)
}

func deref(p *float64) float64 {
	if p == nil {
		return 0
	}
	return *p
}

func derefInt(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}
