package data

import (
	"context"

	"server/app/backtest/internal/biz"
	"server/ent"
	"server/ent/agentdecision"
	"server/ent/position"
	"server/ent/stockbasic"
	"server/ent/tradesignal"
)

// StrategySignals 按策略倒序查近期交易信号，并仅关联同一追踪编号及证券唯一匹配的 agent_decisions.id 供二级钻取点击溯源。
func (r *Repo) StrategySignals(ctx context.Context, strategy string, limit int) ([]biz.ArenaSignalRecord, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := r.client.TradeSignal.Query().
		Where(tradesignal.StrategyEQ(strategy), tradesignal.BookEQ("paper")).
		Order(ent.Desc(tradesignal.FieldSignalTime), ent.Desc(tradesignal.FieldID)).
		Limit(limit).
		All(ctx)
	if err != nil {
		return nil, err
	}
	type key struct{ trace, symbol string }
	traces := make([]string, 0, len(rows))
	for _, s := range rows {
		if s.TraceID != "" {
			traces = append(traces, s.TraceID)
		}
	}
	matches := map[key]int{}
	if len(traces) > 0 {
		ds, err := r.client.AgentDecision.Query().Where(agentdecision.TraceIDIn(traces...), agentdecision.Discarded(false)).Select(agentdecision.FieldID, agentdecision.FieldSymbol, agentdecision.FieldTraceID).All(ctx)
		if err != nil {
			return nil, err
		}
		for _, d := range ds {
			k := key{d.TraceID, d.Symbol}
			if _, seen := matches[k]; seen {
				matches[k] = 0
				continue
			}
			matches[k] = d.ID
		}
	}
	out := make([]biz.ArenaSignalRecord, 0, len(rows))
	for _, row := range rows {
		score := row.ConfidenceScore
		entry := row.EntryPrice
		var did *int
		if id := matches[key{row.TraceID, row.StockCode}]; id > 0 {
			v := id
			did = &v
		}
		out = append(out, biz.ArenaSignalRecord{
			SignalID:   row.ID,
			DecisionID: did,
			Symbol:     row.StockCode,
			Side:       string(row.SignalType),
			Time:       row.SignalTime,
			Score:      &score,
			EntryPrice: &entry,
			PnlPct:     row.PnlPct,
			Reason:     row.SignalReasoning,
			Status:     row.Status,
		})
	}
	return out, nil
}

// Positions 读取当前账本持仓并附带行业标签，供 What-If 压力测试使用。
func (r *Repo) Positions(ctx context.Context, book string) ([]biz.WhatIfPosition, error) {
	rows, err := r.client.Position.Query().
		Where(position.BookEQ(book), position.QuantityGT(0)).
		All(ctx)
	if err != nil {
		return nil, err
	}
	syms := make([]string, 0, len(rows))
	for _, row := range rows {
		syms = append(syms, row.Symbol)
	}
	basics := map[string]*ent.StockBasic{}
	if len(syms) > 0 {
		if sbRows, berr := r.client.StockBasic.Query().Where(stockbasic.StockCodeIn(syms...)).All(ctx); berr == nil {
			for _, sb := range sbRows {
				basics[sb.StockCode] = sb
			}
		}
	}
	out := make([]biz.WhatIfPosition, 0, len(rows))
	for _, row := range rows {
		var px float64
		if row.CurrentPrice != nil && *row.CurrentPrice > 0 {
			px = *row.CurrentPrice
		} else if row.AvgCost != nil && *row.AvgCost > 0 {
			px = *row.AvgCost
		}
		if px <= 0 {
			continue
		}
		item := biz.WhatIfPosition{
			Symbol:   row.Symbol,
			Quantity: row.Quantity,
			Price:    px,
		}
		if sb := basics[row.Symbol]; sb != nil {
			item.Name = sb.StockName
			if sb.Industry != nil {
				item.Sector = *sb.Industry
			}
		}
		out = append(out, item)
	}
	return out, nil
}
