package data

import (
	"context"
	"fmt"
	"strings"
	"time"

	"server/app/trade/internal/biz"
	"server/ent"
	"server/ent/humanoverridelog"
	"server/ent/shadowsignal"
)

// RecordOverride 写入 human_override_log 审计记录（唯一写权限归属 trade 服务）。
// 严守「没取到 ≠ 0」：所有未到期的 PnL 字段仅在非 nil 时落库，否则保留 NULL。
func (r *Repo) RecordOverride(ctx context.Context, entry biz.OverrideLogEntry) (int, error) {
	if r == nil || r.client == nil {
		return 0, fmt.Errorf("%w: ent client unavailable", biz.ErrInvalid)
	}
	b := r.clientFor(ctx).HumanOverrideLog.Create().
		SetTargetType(strings.TrimSpace(entry.TargetType)).
		SetTargetID(strings.TrimSpace(entry.TargetID)).
		SetActor(strings.TrimSpace(entry.Actor)).
		SetAction(strings.TrimSpace(entry.Action)).
		SetReasonCode(strings.TrimSpace(entry.ReasonCode))
	if entry.BeforeJSON != nil {
		b.SetBeforeJSON(entry.BeforeJSON)
	}
	if entry.AfterJSON != nil {
		b.SetAfterJSON(entry.AfterJSON)
	}
	if entry.ShadowPnlT1 != nil {
		b.SetShadowPnlT1(*entry.ShadowPnlT1)
	}
	if entry.ShadowPnlT5 != nil {
		b.SetShadowPnlT5(*entry.ShadowPnlT5)
	}
	if entry.ShadowPnlT20 != nil {
		b.SetShadowPnlT20(*entry.ShadowPnlT20)
	}
	if entry.ActualPnlT1 != nil {
		b.SetActualPnlT1(*entry.ActualPnlT1)
	}
	if entry.ActualPnlT5 != nil {
		b.SetActualPnlT5(*entry.ActualPnlT5)
	}
	if entry.ActualPnlT20 != nil {
		b.SetActualPnlT20(*entry.ActualPnlT20)
	}
	if entry.OverrideAlphaT5 != nil {
		b.SetOverrideAlphaT5(*entry.OverrideAlphaT5)
	}
	if !entry.CreatedAt.IsZero() {
		b.SetCreatedAt(entry.CreatedAt)
	}
	row, err := b.Save(ctx)
	if err != nil {
		return 0, err
	}
	return row.ID, nil
}

// ListOverrides 查询人机干预记录（按创建时间倒序）。
func (r *Repo) ListOverrides(ctx context.Context, f biz.OverrideAlphaFilter) ([]biz.OverrideLogEntry, error) {
	if r == nil || r.client == nil {
		return nil, nil
	}
	q := r.clientFor(ctx).HumanOverrideLog.Query()
	if f.TargetType != "" {
		q = q.Where(humanoverridelog.TargetTypeEQ(f.TargetType))
	}
	if f.Actor != "" {
		q = q.Where(humanoverridelog.ActorEQ(f.Actor))
	}
	if f.ReasonCode != "" {
		q = q.Where(humanoverridelog.ReasonCodeEQ(f.ReasonCode))
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 200
	}
	rows, err := q.Order(ent.Desc(humanoverridelog.FieldCreatedAt)).Limit(limit).All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]biz.OverrideLogEntry, 0, len(rows))
	for _, row := range rows {
		out = append(out, overrideLogFrom(row))
	}
	return out, nil
}

// SyncShadowReturns 将 shadow_signal 已到期的真实 T+1 / T+5 收益率回填至
// human_override_log，并计算 override_alpha_t5 = actual_pnl_t5 - shadow_pnl_t5。
// 若 shadow_signal 尚未到期（ret_t5 IS NULL），严格保持 NULL 不伪造 0。
func (r *Repo) SyncShadowReturns(ctx context.Context) (int, error) {
	if r == nil || r.client == nil {
		return 0, nil
	}
	c := r.clientFor(ctx)
	pending, err := c.HumanOverrideLog.Query().
		Where(
			humanoverridelog.TargetTypeEQ("signal"),
			humanoverridelog.ShadowPnlT5IsNil(),
		).
		Order(ent.Desc(humanoverridelog.FieldCreatedAt)).
		Limit(200).
		All(ctx)
	if err != nil {
		return 0, err
	}
	updated := 0
	for _, row := range pending {
		entry := overrideLogFrom(row)
		sh, ok, err := r.lookupShadowForOverride(ctx, c, row)
		if err != nil {
			return updated, err
		}
		if !ok {
			continue
		}
		if !biz.ApplyShadowReturnToEntry(&entry, sh.RetT1, sh.RetT5) {
			continue
		}
		upd := c.HumanOverrideLog.UpdateOneID(row.ID)
		if entry.ShadowPnlT1 != nil {
			upd.SetShadowPnlT1(*entry.ShadowPnlT1)
		}
		if entry.ActualPnlT1 != nil {
			upd.SetActualPnlT1(*entry.ActualPnlT1)
		}
		if entry.ShadowPnlT5 != nil {
			upd.SetShadowPnlT5(*entry.ShadowPnlT5)
		}
		if entry.ActualPnlT5 != nil {
			upd.SetActualPnlT5(*entry.ActualPnlT5)
		}
		if entry.OverrideAlphaT5 != nil {
			upd.SetOverrideAlphaT5(*entry.OverrideAlphaT5)
		}
		if err := upd.Exec(ctx); err != nil {
			return updated, err
		}
		updated++
	}
	return updated, nil
}

func (r *Repo) lookupShadowForOverride(ctx context.Context, c *ent.Client, row *ent.HumanOverrideLog) (*ent.ShadowSignal, bool, error) {
	if row.BeforeJSON != nil {
		if raw, ok := row.BeforeJSON["shadow_decision_id"]; ok {
			var decID int
			switch v := raw.(type) {
			case float64:
				decID = int(v)
			case int:
				decID = v
			}
			if decID > 0 {
				sh, err := c.ShadowSignal.Query().Where(shadowsignal.DecisionIDEQ(decID)).Only(ctx)
				if err == nil {
					return sh, true, nil
				}
				if !ent.IsNotFound(err) {
					return nil, false, err
				}
			}
		}
		if sym, ok := row.BeforeJSON["symbol"].(string); ok && strings.TrimSpace(sym) != "" {
			windowStart := row.CreatedAt.Add(-24 * time.Hour)
			windowEnd := row.CreatedAt.Add(24 * time.Hour)
			sh, err := c.ShadowSignal.Query().
				Where(
					shadowsignal.SymbolEQ(strings.TrimSpace(sym)),
					shadowsignal.DecidedAtGTE(windowStart),
					shadowsignal.DecidedAtLTE(windowEnd),
				).
				Order(ent.Desc(shadowsignal.FieldDecidedAt)).
				First(ctx)
			if err == nil {
				return sh, true, nil
			}
			if !ent.IsNotFound(err) {
				return nil, false, err
			}
		}
	}
	return nil, false, nil
}

func overrideLogFrom(row *ent.HumanOverrideLog) biz.OverrideLogEntry {
	return biz.OverrideLogEntry{
		ID:              row.ID,
		TargetType:      row.TargetType,
		TargetID:        row.TargetID,
		Actor:           row.Actor,
		Action:          row.Action,
		ReasonCode:      row.ReasonCode,
		BeforeJSON:      row.BeforeJSON,
		AfterJSON:       row.AfterJSON,
		ShadowPnlT1:     row.ShadowPnlT1,
		ShadowPnlT5:     row.ShadowPnlT5,
		ShadowPnlT20:    row.ShadowPnlT20,
		ActualPnlT1:     row.ActualPnlT1,
		ActualPnlT5:     row.ActualPnlT5,
		ActualPnlT20:    row.ActualPnlT20,
		OverrideAlphaT5: row.OverrideAlphaT5,
		Ledger:          row.LedgerJSON,
		LedgerSettledAt: row.LedgerSettledAt,
		CreatedAt:       row.CreatedAt,
	}
}

// 编译期接口断言：确保 *Repo 实现 biz.OverrideLogStore。
var _ biz.OverrideLogStore = (*Repo)(nil)
