package data

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"server/app/strategy/internal/biz"
	"server/ent"
	"server/ent/stockdriverattribution"
)

// SaveAttribution 持久化单票信号归因快照（按 symbol+ts+strategy 唯一键 upsert）。
func (r *signalRepo) SaveAttribution(ctx context.Context, attr biz.DriverAttribution) (biz.DriverAttribution, error) {
	if r == nil || r.d == nil || r.d.client == nil {
		return biz.DriverAttribution{}, fmt.Errorf("strategy: db unavailable")
	}
	driversJSON := make([]map[string]any, 0, len(attr.ShapDrivers))
	for _, d := range attr.ShapDrivers {
		item := map[string]any{
			"feature":      d.Feature,
			"label":        d.Label,
			"contribution": d.Contribution,
			"direction":    d.Direction,
		}
		if d.Value != nil {
			item["value"] = *d.Value
		} else {
			item["value"] = nil
		}
		driversJSON = append(driversJSON, item)
	}
	vetoReasons := attr.VetoReasons
	if vetoReasons == nil {
		vetoReasons = []string{}
	}
	ts := attr.TS.UTC()
	if ts.IsZero() {
		ts = time.Now().UTC()
	}
	// PostgreSQL timestamptz 精度为微秒，截断纳秒避免 Create 后 TsEQ(ts) 回查不命中。
	ts = ts.Truncate(time.Microsecond)
	err := r.d.client.StockDriverAttribution.Create().
		SetSymbol(attr.Symbol).
		SetTs(ts).
		SetStrategy(attr.Strategy).
		SetRegimeStage(attr.RegimeStage).
		SetVetoPassed(attr.VetoPassed).
		SetVetoReasons(vetoReasons).
		SetNillableBaseProb(attr.BaseProb).
		SetNillableFinalProb(attr.FinalProb).
		SetShapDrivers(driversJSON).
		SetRoleTag(attr.RoleTag).
		SetInvalidationCond(attr.InvalidationCond).
		OnConflictColumns(
			stockdriverattribution.FieldSymbol,
			stockdriverattribution.FieldTs,
			stockdriverattribution.FieldStrategy,
		).
		UpdateNewValues().
		Exec(ctx)
	if err != nil {
		return biz.DriverAttribution{}, err
	}
	row, err := r.d.client.StockDriverAttribution.Query().
		Where(
			stockdriverattribution.SymbolEQ(attr.Symbol),
			stockdriverattribution.TsEQ(ts),
			stockdriverattribution.StrategyEQ(attr.Strategy),
		).
		Only(ctx)
	if err != nil {
		return biz.DriverAttribution{}, err
	}
	return toBizAttribution(row), nil
}

// ListAttributionsBySymbol 按时间倒序读取单票驱动归因列表。
func (r *signalRepo) ListAttributionsBySymbol(ctx context.Context, symbol string, limit int) ([]biz.DriverAttribution, error) {
	if r == nil || r.d == nil || r.d.client == nil {
		return nil, fmt.Errorf("strategy: db unavailable")
	}
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	rows, err := r.d.client.StockDriverAttribution.Query().
		Where(stockdriverattribution.SymbolEQ(symbol)).
		Order(ent.Desc(stockdriverattribution.FieldTs), ent.Desc(stockdriverattribution.FieldID)).
		Limit(limit).
		All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]biz.DriverAttribution, 0, len(rows))
	for _, row := range rows {
		out = append(out, toBizAttribution(row))
	}
	return out, nil
}

func toBizAttribution(row *ent.StockDriverAttribution) biz.DriverAttribution {
	drivers := make([]biz.ShapDriver, 0, len(row.ShapDrivers))
	for _, raw := range row.ShapDrivers {
		b, err := json.Marshal(raw)
		if err != nil {
			continue
		}
		var d biz.ShapDriver
		if json.Unmarshal(b, &d) == nil {
			drivers = append(drivers, d)
		}
	}
	veto := row.VetoReasons
	if veto == nil {
		veto = []string{}
	}
	return biz.DriverAttribution{
		ID:               row.ID,
		Symbol:           row.Symbol,
		TS:               row.Ts,
		Strategy:         row.Strategy,
		RegimeStage:      row.RegimeStage,
		VetoPassed:       row.VetoPassed,
		VetoReasons:      veto,
		BaseProb:         row.BaseProb,
		FinalProb:        row.FinalProb,
		ShapDrivers:      drivers,
		RoleTag:          row.RoleTag,
		InvalidationCond: row.InvalidationCond,
		CreatedAt:        row.CreatedAt,
	}
}
