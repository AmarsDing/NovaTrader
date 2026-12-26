package data

import (
	"context"
	"fmt"
	"math"
	"time"

	"server/app/backtest/internal/biz"
	"server/ent"
	"server/ent/factorshadowrun"
	"server/ent/factorshadowscore"
	"server/ent/stockbasic"
	"server/ent/stockdailybasic"
	"server/pkg/backtest"
	"server/pkg/factor"
)

var _ biz.FactorShadowRepo = (*Repo)(nil)

const shadowBatch = 1000

func round6(v float64) float64 { return math.Round(v*1e6) / 1e6 }

func (r *Repo) SaveFactorShadow(ctx context.Context, run biz.FactorShadowRun, rows []factor.ShadowRow) (bool, error) {
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }() // 提交后是空操作
	head, err := tx.FactorShadowRun.Create().
		SetTradeDate(backtest.Day(run.Day)).SetVariant(run.Variant).SetWeightID(run.WeightID).SetWeightHash(run.WeightHash).
		SetScoredAt(run.ScoredAt).SetUniverse(run.Universe).SetScored(run.Scored).SetNotes(run.Notes).
		Save(ctx)
	if ent.IsConstraintError(err) {
		return false, nil // 已经有了。冻结的结果不改，哪怕这次算出来不一样
	}
	if err != nil {
		return false, err
	}
	for i := 0; i < len(rows); i += shadowBatch {
		part := rows[i:min(i+shadowBatch, len(rows))]
		bulk := make([]*ent.FactorShadowScoreCreate, 0, len(part))
		for _, s := range part {
			c := make(map[string]float64, len(s.Contrib))
			for k, v := range s.Contrib {
				c[k] = round6(v)
			}
			bulk = append(bulk, tx.FactorShadowScore.Create().
				SetRunID(head.ID).SetSymbol(s.Symbol).SetScore(s.Score).SetPct(s.Pct).SetBucket(s.Bucket).SetContrib(c))
		}
		if err := tx.FactorShadowScore.CreateBulk(bulk...).Exec(ctx); err != nil {
			return false, err
		}
	}
	return true, tx.Commit()
}

func (r *Repo) HasFactorShadow(ctx context.Context, day time.Time, variant, weightID string) (bool, error) {
	return r.client.FactorShadowRun.Query().
		Where(factorshadowrun.TradeDate(backtest.Day(day)), factorshadowrun.Variant(variant), factorshadowrun.WeightID(weightID)).
		Exist(ctx)
}

func (r *Repo) OpenFactorShadows(ctx context.Context) ([]biz.FactorShadowRun, error) {
	rows, err := r.client.FactorShadowRun.Query().Where(factorshadowrun.SettledAtIsNil()).
		Order(factorshadowrun.ByTradeDate(), factorshadowrun.ByID()).All(ctx)
	if err != nil {
		return nil, err
	}
	return toFactorRuns(rows), nil
}

func (r *Repo) FactorShadowRuns(ctx context.Context, variant, weightID, weightHash string, limit int) ([]biz.FactorShadowRun, error) {
	rows, err := r.client.FactorShadowRun.Query().
		Where(factorshadowrun.Variant(variant), factorshadowrun.WeightID(weightID), factorshadowrun.WeightHash(weightHash)).
		Order(ent.Desc(factorshadowrun.FieldTradeDate)).Limit(limit).All(ctx)
	if err != nil {
		return nil, err
	}
	for i, j := 0, len(rows)-1; i < j; i, j = i+1, j-1 {
		rows[i], rows[j] = rows[j], rows[i]
	}
	return toFactorRuns(rows), nil
}

func (r *Repo) FactorShadowRows(ctx context.Context, runID int) ([]factor.ShadowRow, error) {
	rows, err := r.client.FactorShadowScore.Query().Where(factorshadowscore.RunID(runID)).
		Order(factorshadowscore.BySymbol()).All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]factor.ShadowRow, len(rows))
	for i, s := range rows {
		out[i] = toShadowRow(s)
	}
	return out, nil
}

func (r *Repo) FactorShadowOf(ctx context.Context, runID int, symbol string) (*factor.ShadowRow, error) {
	s, err := r.client.FactorShadowScore.Query().
		Where(factorshadowscore.RunID(runID), factorshadowscore.Symbol(symbol)).Only(ctx)
	if ent.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	row := toShadowRow(s)
	return &row, nil
}

// SettleFactorShadow 只在还没结算时写入，结算过的不再改。
func (r *Repo) SettleFactorShadow(ctx context.Context, run biz.FactorShadowRun) error {
	if run.SettledAt == nil {
		return fmt.Errorf("factor shadow: run %d has no settled_at", run.ID)
	}
	return r.client.FactorShadowRun.Update().
		Where(factorshadowrun.ID(run.ID), factorshadowrun.SettledAtIsNil()).
		SetSettledAt(*run.SettledAt).SetNillableSamples(run.Samples).SetNillableBlocked(run.Blocked).
		SetNillableIc(run.IC).SetNillablePoolRet(run.PoolRet).SetNillableLowRet(run.LowRet).SetNillableHighRet(run.HighRet).
		Exec(ctx)
}

// CircMv 同一天有多行时，先比来源（tushare 优先），再取 asOf 之前最新的一行。
func (r *Repo) CircMv(ctx context.Context, day, asOf time.Time) (map[string]float64, bool, error) {
	day = backtest.Day(day)
	rows, err := r.client.StockDailyBasic.Query().
		Where(stockdailybasic.TradeDate(day), stockdailybasic.AvailableAtLTE(asOf), stockdailybasic.CollectedAtLTE(asOf)).
		Order(stockdailybasic.ByAvailableAt()).
		Select(stockdailybasic.FieldSymbol, stockdailybasic.FieldCircMv, stockdailybasic.FieldSource, stockdailybasic.FieldAvailableAt).
		All(ctx)
	if err != nil {
		return nil, false, err
	}
	out, main := map[string]float64{}, map[string]bool{}
	for _, b := range rows {
		primary := b.Source == "tushare"
		if b.CircMv == nil || main[b.Symbol] && !primary {
			continue
		}
		out[b.Symbol], main[b.Symbol] = *b.CircMv, primary
	}
	alive := len(rows) > 0
	if !alive {
		alive, err = r.client.StockDailyBasic.Query().
			Where(stockdailybasic.TradeDateGTE(day.AddDate(0, 0, -7)), stockdailybasic.TradeDateLT(day)).Exist(ctx)
	}
	return out, alive, err
}

func (r *Repo) Industries(ctx context.Context) (map[string]string, error) {
	rows, err := r.client.StockBasic.Query().Where(stockbasic.IndustryNotNil()).
		Select(stockbasic.FieldStockCode, stockbasic.FieldIndustry).All(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(rows))
	for _, b := range rows {
		out[b.StockCode] = *b.Industry
	}
	return out, nil
}

func toShadowRow(s *ent.FactorShadowScore) factor.ShadowRow {
	return factor.ShadowRow{Symbol: s.Symbol, Score: s.Score, Pct: s.Pct, Bucket: s.Bucket, Contrib: s.Contrib}
}

func toFactorRuns(rows []*ent.FactorShadowRun) []biz.FactorShadowRun {
	out := make([]biz.FactorShadowRun, len(rows))
	for i, r := range rows {
		out[i] = biz.FactorShadowRun{
			ID: r.ID, Day: backtest.Day(r.TradeDate), Variant: r.Variant, WeightID: r.WeightID, WeightHash: r.WeightHash,
			ScoredAt: r.ScoredAt, Universe: r.Universe, Scored: r.Scored, Notes: r.Notes,
			SettledAt: r.SettledAt, Samples: r.Samples, Blocked: r.Blocked,
			IC: r.Ic, PoolRet: r.PoolRet, LowRet: r.LowRet, HighRet: r.HighRet,
		}
	}
	return out
}
