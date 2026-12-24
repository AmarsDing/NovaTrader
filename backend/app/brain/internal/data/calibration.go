package data

import (
	"context"
	"time"

	"server/app/brain/internal/biz"
	"server/ent"
	"server/ent/agentdecision"
	"server/ent/marketdata"
	"server/ent/stockbasic"
	"server/pkg/tradecal"
)

type calibrationRepo struct {
	db *ent.Client
}

func NewCalibrationRepo(db *ent.Client) biz.CalibrationRepo {
	return &calibrationRepo{db: db}
}

// calibChunk 是一次按代码查日线的股票数，避免 IN 列表过长。
const calibChunk = 200

func (r *calibrationRepo) ScoredDecisions(ctx context.Context, since time.Time, limit int) ([]biz.ScoredDecision, error) {
	rows, err := r.db.AgentDecision.Query().
		Where(
			agentdecision.AgentNameEQ(agentName),
			agentdecision.DecisionTypeEQ("analyze"),
			agentdecision.CreatedAtGTE(since),
			agentdecision.SymbolNEQ(""),
			agentdecision.ConfidenceNotNil(),
			// 降级研判的分数是规则分，不是 AI 分。
			agentdecision.AiDegraded(false),
			agentdecision.Discarded(false),
		).
		// 不取 content：每行带整个事实包，两万行会有几百 MB。
		Select(agentdecision.FieldID, agentdecision.FieldSymbol, agentdecision.FieldConfidence,
			agentdecision.FieldModel, agentdecision.FieldPromptVersion, agentdecision.FieldCreatedAt).
		Order(ent.Desc(agentdecision.FieldID)). // 超限时留最近的
		Limit(limit).
		All(ctx)
	if err != nil {
		return nil, err
	}
	names, err := r.names(ctx, rows)
	if err != nil {
		return nil, err
	}
	out := make([]biz.ScoredDecision, len(rows))
	for i, row := range rows {
		out[len(rows)-1-i] = biz.ScoredDecision{
			ID: row.ID, Symbol: row.Symbol, Name: names[row.Symbol], Score: *row.Confidence,
			Model: row.Model, PromptVersion: row.PromptVersion, DecidedAt: row.CreatedAt,
		}
	}
	return out, nil
}

func (r *calibrationRepo) names(ctx context.Context, rows []*ent.AgentDecision) (map[string]string, error) {
	seen := map[string]bool{}
	var symbols []string
	for _, row := range rows {
		if !seen[row.Symbol] {
			seen[row.Symbol] = true
			symbols = append(symbols, row.Symbol)
		}
	}
	out := make(map[string]string, len(symbols))
	for from := 0; from < len(symbols); from += calibChunk {
		list, err := r.db.StockBasic.Query().
			Where(stockbasic.StockCodeIn(symbols[from:min(from+calibChunk, len(symbols))]...)).
			Select(stockbasic.FieldStockCode, stockbasic.FieldStockName).
			All(ctx)
		if err != nil {
			return nil, err
		}
		for _, s := range list {
			out[s.StockCode] = s.StockName
		}
	}
	return out, nil
}

func (r *calibrationRepo) PriceBars(ctx context.Context, symbols []string, since time.Time) (map[string][]biz.PriceBar, error) {
	out := make(map[string][]biz.PriceBar, len(symbols))
	// 今天没收盘的日线不能当作已实现收益。
	until := dailyBarCutoff(time.Now())
	for from := 0; from < len(symbols); from += calibChunk {
		rows, err := r.db.MarketData.Query().
			Where(
				marketdata.SymbolIn(symbols[from:min(from+calibChunk, len(symbols))]...),
				marketdata.FreqEQ("1d"),
				marketdata.BarTimeGTE(since),
				marketdata.BarTimeLT(until),
				marketdata.OpenNotNil(), marketdata.HighNotNil(), marketdata.LowNotNil(), marketdata.CloseNotNil(),
			).
			Order(marketdata.BySymbol(), marketdata.ByBarTime()).
			All(ctx)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			t := row.BarTime.In(tradecal.Shanghai())
			bar := biz.PriceBar{
				Day:  time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, tradecal.Shanghai()),
				Open: deref(row.Open), High: deref(row.High), Low: deref(row.Low), Close: deref(row.Close),
				PreClose: deref(row.PreClose), AdjFactor: row.AdjFactor,
			}
			out[row.Symbol] = append(out[row.Symbol], bar)
		}
	}
	return out, nil
}
