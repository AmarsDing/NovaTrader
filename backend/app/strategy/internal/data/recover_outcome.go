package data

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"time"

	"server/app/strategy/internal/biz"
	"server/ent"
	"server/ent/marketdata"
	"server/ent/strategycandidate"
	"server/pkg/tradecal"
)

// 先在内存生成差异。同一事务按 ID、原收益与参考价锁定快照，校验整份摘要后才回填空档。
type outcomeChange struct {
	ID           int
	Symbol, Date string
	RefPrice     float64
	Old, New     [3]*float64
}
type outcomePlan struct {
	biz.CandidateRepo
	candidates []biz.Candidate
	byID       map[int]biz.Candidate
	history    map[string][]*ent.MarketData
	changes    []outcomeChange
}

func (p *outcomePlan) PendingOutcomes(context.Context, time.Time, time.Time) ([]biz.Candidate, error) {
	return p.candidates, nil
}
func (p *outcomePlan) SetOutcome(_ context.Context, id int, t1, t3, t5 *float64) error {
	c := p.byID[id]
	old, next := [3]*float64{c.RetT1, c.RetT3, c.RetT5}, [3]*float64{t1, t3, t5}
	for i, x := range next {
		if old[i] != nil && (x == nil || *old[i] != *x) {
			return fmt.Errorf("禁止覆盖已有收益 %d", id)
		}
		if x != nil && (math.IsNaN(*x) || math.IsInf(*x, 0)) {
			return fmt.Errorf("无效收益 %d", id)
		}
	}
	p.changes = append(p.changes, outcomeChange{id, c.Symbol, c.TradeDate.Format(time.DateOnly), c.RefPrice, old, next})
	return nil
}
func (p *outcomePlan) closes(_ context.Context, sym string, from, to time.Time) (map[string]float64, error) {
	base := 0.
	out := map[string]float64{}
	for _, r := range p.history[sym] {
		if r.BarTime.After(to) {
			break
		}
		if r.BarTime.Before(from) {
			base = r.AdjFactor
			continue
		}
		if base <= 0 || r.AdjFactor <= 0 || r.Close == nil || *r.Close <= 0 {
			return nil, fmt.Errorf("缺少有效复权基准或价格 %s", sym)
		}
		out[r.BarTime.In(tradecal.Shanghai()).Format(time.DateOnly)] = *r.Close * r.AdjFactor / base
	}
	return out, nil
}

func RecoverOutcomes(ctx context.Context, client *ent.Client, asOf time.Time, apply string) ([]byte, int, error) {
	if asOf.After(time.Now()) || asOf.In(tradecal.Shanghai()).Hour() < 16 {
		return nil, 0, fmt.Errorf("仅允许已收盘的历史时点")
	}
	tx, err := client.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: apply == ""})
	if err != nil {
		return nil, 0, err
	}
	defer tx.Rollback()
	db := tx.Client()
	repo := NewCandidateRepo(&Data{client: db})
	day := dayStart(asOf)
	list, err := repo.PendingOutcomes(ctx, time.Time{}, day)
	if err != nil {
		return nil, 0, err
	}
	p := &outcomePlan{CandidateRepo: repo, candidates: list, byID: map[int]biz.Candidate{}, history: map[string][]*ent.MarketData{}, changes: []outcomeChange{}}
	first := day
	var syms []string
	for _, c := range list {
		p.byID[c.ID] = c
		if _, ok := p.history[c.Symbol]; !ok {
			syms = append(syms, c.Symbol)
			p.history[c.Symbol] = nil
		}
		if c.TradeDate.Before(first) {
			first = c.TradeDate
		}
	}
	if len(syms) > 0 {
		rows, err := db.MarketData.Query().Where(marketdata.FreqEQ("1d"), marketdata.BarTimeGTE(first.AddDate(0, 0, -200)), marketdata.BarTimeLTE(day), marketdata.SymbolIn(syms...), marketdata.SourceNEQ("market_partial")).Order(marketdata.ByBarTime()).Select(marketdata.FieldSymbol, marketdata.FieldBarTime, marketdata.FieldAdjFactor, marketdata.FieldClose).All(ctx)
		if err != nil {
			return nil, 0, err
		}
		for _, row := range rows {
			p.history[row.Symbol] = append(p.history[row.Symbol], row)
		}
	}
	if _, err = biz.FillFromHistory(ctx, asOf, p, p.closes); err != nil {
		return nil, 0, err
	}
	buf, err := json.Marshal(p.changes)
	if err != nil {
		return nil, 0, err
	}
	n := 0
	for _, item := range p.changes {
		for i, v := range item.New {
			if v != nil && item.Old[i] == nil {
				n++
			}
		}
	}
	if apply == "" {
		return buf, n, nil
	}
	if fmt.Sprintf("%x", sha256.Sum256(buf)) != apply {
		return nil, 0, fmt.Errorf("候选或行情已变化，请重新核对")
	}
	for _, item := range p.changes {
		update := db.StrategyCandidate.UpdateOneID(item.ID).Where(strategycandidate.StockCodeEQ(item.Symbol), strategycandidate.RefPriceEQ(item.RefPrice))
		if item.Old[0] == nil && item.New[0] != nil {
			update.Where(strategycandidate.RetT1IsNil()).SetRetT1(*item.New[0])
		}
		if item.Old[1] == nil && item.New[1] != nil {
			update.Where(strategycandidate.RetT3IsNil()).SetRetT3(*item.New[1])
		}
		if item.Old[2] == nil && item.New[2] != nil {
			update.Where(strategycandidate.RetT5IsNil()).SetRetT5(*item.New[2])
		}
		if err := update.Exec(ctx); err != nil {
			return nil, 0, err
		}
	}
	return buf, n, tx.Commit()
}
