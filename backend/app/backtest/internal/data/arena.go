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

// StrategySignals 按策略倒序查近期交易信号，并关联最新匹配的 agent_decisions.id 供二级钻取点击溯源。
func (r *Repo) StrategySignals(ctx context.Context, strategy string, limit int) ([]biz.ArenaSignalRecord, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := r.client.TradeSignal.Query().
		Where(tradesignal.StrategyEQ(strategy)).
		Order(ent.Desc(tradesignal.FieldSignalTime), ent.Desc(tradesignal.FieldID)).
		Limit(limit).
		All(ctx)
	if err != nil {
		return nil, err
	}
	syms := make([]string, 0, len(rows))
	seen := map[string]bool{}
	for _, row := range rows {
		if !seen[row.StockCode] {
			seen[row.StockCode] = true
			syms = append(syms, row.StockCode)
		}
	}
	decisionBySym := map[string]int{}
	if len(syms) > 0 {
		if decs, derr := r.client.AgentDecision.Query().
			Where(agentdecision.SymbolIn(syms...)).
			Order(ent.Desc(agentdecision.FieldID)).
			Limit(limit * 3).
			All(ctx); derr == nil {
			for _, d := range decs {
				if _, exists := decisionBySym[d.Symbol]; !exists {
					decisionBySym[d.Symbol] = d.ID
				}
			}
		}
	}
	out := make([]biz.ArenaSignalRecord, 0, len(rows))
	for _, row := range rows {
		score := row.ConfidenceScore
		entry := row.EntryPrice
		var did *int
		if id, ok := decisionBySym[row.StockCode]; ok {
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
