package data

import (
	"context"
	"encoding/json"
	"time"

	"server/app/market/internal/biz"
	"server/ent"
	"server/ent/lhbseatprofile"
	"server/ent/marketregimesnapshot"

	entsql "entgo.io/ent/dialect/sql"
)

// SaveRegimeSnapshot 持久化双轴市场状态快照到 market_regime_snapshot（按 as_of 幂等 upsert）。
// 所有可空指标使用 SetNillable，确保缺失保持 SQL NULL（没取到 != 0）。
func (r *Repo) SaveRegimeSnapshot(ctx context.Context, snap biz.RegimeSnapshot) error {
	alertsJSON := make([]map[string]any, 0, len(snap.CrossAssetAlerts))
	for _, a := range snap.CrossAssetAlerts {
		b, err := json.Marshal(a)
		if err != nil {
			continue
		}
		var m map[string]any
		if json.Unmarshal(b, &m) == nil {
			alertsJSON = append(alertsJSON, m)
		}
	}
	c := r.db.MarketRegimeSnapshot.Create().
		SetAsOf(snap.AsOf).
		SetStage(snap.Stage).
		SetOverlayState(snap.OverlayState).
		SetNillableLimitUpCnt(snap.LimitUpCnt).
		SetNillableBrokenRate(snap.BrokenRate).
		SetNillablePrevLimitPremium(snap.PrevLimitPremium).
		SetNillableMaxStreak(snap.MaxStreak).
		SetNillableTurnoverCrowdP90(snap.TurnoverCrowdP90).
		SetNillableGraiZscore(snap.GraiZscore).
		SetNillableCnOffshoreZscore(snap.CnOffshoreZscore).
		SetNillableStyleScissors(snap.StyleScissors).
		SetNillableSuggestedMaxPos(snap.SuggestedMaxPos)
	if len(snap.HmmProbs) > 0 {
		c.SetHmmProbs(snap.HmmProbs)
	}
	// 无条件写入（空数组为 []），避免同 as_of 幂等重算后告警清零时被 UpdateNewValues 跳过、残留旧告警。
	c.SetCrossAssetAlerts(alertsJSON)
	return c.OnConflictColumns(marketregimesnapshot.FieldAsOf).
		UpdateNewValues().Exec(ctx)
}

func regimeFromEnt(row *ent.MarketRegimeSnapshot) biz.RegimeSnapshot {
	alerts := make([]biz.CrossAssetAlert, 0, len(row.CrossAssetAlerts))
	for _, m := range row.CrossAssetAlerts {
		b, err := json.Marshal(m)
		if err != nil {
			continue
		}
		var a biz.CrossAssetAlert
		if json.Unmarshal(b, &a) == nil && a.Code != "" {
			alerts = append(alerts, a)
		}
	}
	return biz.RegimeSnapshot{
		AsOf:             row.AsOf,
		Stage:            row.Stage,
		HmmProbs:         row.HmmProbs,
		LimitUpCnt:       row.LimitUpCnt,
		BrokenRate:       row.BrokenRate,
		PrevLimitPremium: row.PrevLimitPremium,
		MaxStreak:        row.MaxStreak,
		TurnoverCrowdP90: row.TurnoverCrowdP90,
		OverlayState:     row.OverlayState,
		GraiZscore:       row.GraiZscore,
		CnOffshoreZscore: row.CnOffshoreZscore,
		StyleScissors:    row.StyleScissors,
		StructuralScissors: biz.StructuralScissors{
			CSI300VsCSI2000: row.StyleScissors,
		},
		CrossAssetAlerts: alerts,
		SuggestedMaxPos:  row.SuggestedMaxPos,
	}
}

// LatestRegimeSnapshot 读 market_regime_snapshot 最新一条；表空返回 (nil, nil)。
func (r *Repo) LatestRegimeSnapshot(ctx context.Context) (*biz.RegimeSnapshot, error) {
	row, err := r.db.MarketRegimeSnapshot.Query().
		Order(marketregimesnapshot.ByAsOf(entsql.OrderDesc())).
		First(ctx)
	if ent.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	snap := regimeFromEnt(row)
	return &snap, nil
}

// RegimeHistory 按时间窗读历史双轴状态快照（as_of 倒序）。
func (r *Repo) RegimeHistory(ctx context.Context, from, to time.Time, limit int) ([]biz.RegimeSnapshot, error) {
	q := r.db.MarketRegimeSnapshot.Query()
	if !from.IsZero() {
		q = q.Where(marketregimesnapshot.AsOfGTE(from))
	}
	if !to.IsZero() {
		q = q.Where(marketregimesnapshot.AsOfLTE(to))
	}
	if limit <= 0 {
		limit = 60
	}
	rows, err := q.Order(marketregimesnapshot.ByAsOf(entsql.OrderDesc())).Limit(limit).All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]biz.RegimeSnapshot, 0, len(rows))
	for _, row := range rows {
		out = append(out, regimeFromEnt(row))
	}
	return out, nil
}

// SaveLhbSeatProfiles 批量 upsert 龙虎榜四维席位画像（按 seat_name 唯一）。
func (r *Repo) SaveLhbSeatProfiles(ctx context.Context, rows []biz.LhbSeatProfile) error {
	if len(rows) == 0 {
		return nil
	}
	return chunks(len(rows), func(lo, hi int) error {
		bulk := make([]*ent.LhbSeatProfileCreate, 0, hi-lo)
		for _, row := range rows[lo:hi] {
			c := r.db.LhbSeatProfile.Create().
				SetSeatName(row.SeatName).
				SetSeatTag(row.SeatTag).
				SetNillableWinRateT1(row.WinRateT1).
				SetNillableAvgPremiumT1(row.AvgPremiumT1).
				SetSampleCnt(row.SampleCnt)
			if !row.UpdatedAt.IsZero() {
				c.SetUpdatedAt(row.UpdatedAt)
			}
			bulk = append(bulk, c)
		}
		return r.db.LhbSeatProfile.CreateBulk(bulk...).
			OnConflictColumns(lhbseatprofile.FieldSeatName).
			UpdateNewValues().Exec(ctx)
	})
}

// ListLhbSeatProfiles 按标签过滤查询 lhb_seat_profiles（sample_cnt 倒序）。
func (r *Repo) ListLhbSeatProfiles(ctx context.Context, tag string, limit int) ([]biz.LhbSeatProfile, error) {
	q := r.db.LhbSeatProfile.Query()
	if tag != "" {
		q = q.Where(lhbseatprofile.SeatTagEQ(tag))
	}
	if limit <= 0 {
		limit = 100
	}
	rows, err := q.Order(
		lhbseatprofile.BySampleCnt(entsql.OrderDesc()),
		lhbseatprofile.BySeatName(entsql.OrderAsc()),
	).Limit(limit).All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]biz.LhbSeatProfile, 0, len(rows))
	for _, row := range rows {
		out = append(out, biz.LhbSeatProfile{
			SeatName:     row.SeatName,
			SeatTag:      row.SeatTag,
			WinRateT1:    row.WinRateT1,
			AvgPremiumT1: row.AvgPremiumT1,
			SampleCnt:    row.SampleCnt,
			UpdatedAt:    row.UpdatedAt,
		})
	}
	return out, nil
}
