package data

import (
	"context"
	"strings"
	"time"

	"server/app/notify/internal/biz"
	"server/ent"
	"server/ent/alertincident"
	"server/ent/marketdata"
	"server/ent/marketregimesnapshot"
	"server/ent/stockbasic"
	"server/ent/stockdriverattribution"

	entsql "entgo.io/ent/dialect/sql"
)

func (r *Repo) CreateIncident(ctx context.Context, inc biz.AlertIncident) (biz.AlertIncident, error) {
	syms := inc.AffectedSymbols
	if syms == nil {
		syms = []string{}
	}
	row, err := r.db.AlertIncident.Create().
		SetIncidentID(inc.IncidentID).
		SetSeverity(inc.Severity).
		SetRootCauseType(inc.RootCauseType).
		SetSectorCode(inc.SectorCode).
		SetAffectedSymbols(syms).
		SetNillableBocpdProb(inc.BOCPDProb).
		SetNillableCusumZ(inc.CUSUMZ).
		SetNillableCompositeR(inc.CompositeR).
		SetNillableCooldownUntil(inc.CooldownUntil).
		SetUserFeedback(inc.UserFeedback).
		SetCreatedAt(nonZero(inc.CreatedAt)).
		SetUpdatedAt(nonZero(inc.UpdatedAt)).
		Save(ctx)
	if err != nil {
		return biz.AlertIncident{}, err
	}
	return toBizIncident(row), nil
}

func (r *Repo) UpdateIncident(ctx context.Context, inc biz.AlertIncident) (biz.AlertIncident, error) {
	syms := inc.AffectedSymbols
	if syms == nil {
		syms = []string{}
	}
	row, err := r.db.AlertIncident.Query().
		Where(alertincident.IncidentIDEQ(inc.IncidentID)).
		Only(ctx)
	if ent.IsNotFound(err) {
		return biz.AlertIncident{}, biz.ErrNotFound
	}
	if err != nil {
		return biz.AlertIncident{}, err
	}
	u := r.db.AlertIncident.UpdateOneID(row.ID).
		SetSeverity(inc.Severity).
		SetRootCauseType(inc.RootCauseType).
		SetSectorCode(inc.SectorCode).
		SetAffectedSymbols(syms).
		SetUserFeedback(inc.UserFeedback).
		SetUpdatedAt(nonZero(inc.UpdatedAt))
	if inc.BOCPDProb != nil {
		u.SetBocpdProb(*inc.BOCPDProb)
	}
	if inc.CUSUMZ != nil {
		u.SetCusumZ(*inc.CUSUMZ)
	}
	if inc.CompositeR != nil {
		u.SetCompositeR(*inc.CompositeR)
	}
	if inc.CooldownUntil != nil {
		u.SetCooldownUntil(*inc.CooldownUntil)
	}
	updated, err := u.Save(ctx)
	if err != nil {
		return biz.AlertIncident{}, err
	}
	return toBizIncident(updated), nil
}

func (r *Repo) GetIncident(ctx context.Context, incidentID string) (biz.AlertIncident, error) {
	row, err := r.db.AlertIncident.Query().
		Where(alertincident.IncidentIDEQ(incidentID)).
		Only(ctx)
	if ent.IsNotFound(err) {
		return biz.AlertIncident{}, biz.ErrNotFound
	}
	if err != nil {
		return biz.AlertIncident{}, err
	}
	return toBizIncident(row), nil
}

func (r *Repo) ListIncidents(ctx context.Context, f biz.IncidentFilter) ([]biz.AlertIncident, error) {
	q := r.db.AlertIncident.Query()
	if f.Severity != "" {
		q = q.Where(alertincident.SeverityEQ(strings.ToUpper(strings.TrimSpace(f.Severity))))
	}
	if f.RootCauseType != "" {
		q = q.Where(alertincident.RootCauseTypeEQ(strings.ToLower(strings.TrimSpace(f.RootCauseType))))
	}
	if f.SectorCode != "" {
		q = q.Where(alertincident.SectorCodeEQ(strings.TrimSpace(f.SectorCode)))
	}
	if f.Feedback != "" {
		q = q.Where(alertincident.UserFeedbackEQ(strings.ToLower(strings.TrimSpace(f.Feedback))))
	}
	limit := f.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := q.Order(alertincident.ByCreatedAt(entsql.OrderDesc()), alertincident.ByID(entsql.OrderDesc())).
		Limit(limit).
		All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]biz.AlertIncident, 0, len(rows))
	for _, row := range rows {
		out = append(out, toBizIncident(row))
	}
	return out, nil
}

func (r *Repo) FindActiveCluster(ctx context.Context, rootCauseType, sectorCode string, now time.Time) ([]biz.AlertIncident, error) {
	q := r.db.AlertIncident.Query().
		Where(
			alertincident.RootCauseTypeEQ(rootCauseType),
			alertincident.CooldownUntilGT(now),
		)
	if sectorCode != "" {
		q = q.Where(alertincident.SectorCodeEQ(sectorCode))
	}
	rows, err := q.Order(alertincident.ByUpdatedAt(entsql.OrderDesc())).Limit(50).All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]biz.AlertIncident, 0, len(rows))
	for _, row := range rows {
		out = append(out, toBizIncident(row))
	}
	return out, nil
}

func toBizIncident(row *ent.AlertIncident) biz.AlertIncident {
	syms := row.AffectedSymbols
	if syms == nil {
		syms = []string{}
	}
	return biz.AlertIncident{
		ID:              row.ID,
		IncidentID:      row.IncidentID,
		Severity:        row.Severity,
		RootCauseType:   row.RootCauseType,
		SectorCode:      row.SectorCode,
		AffectedSymbols: syms,
		BOCPDProb:       row.BocpdProb,
		CUSUMZ:          row.CusumZ,
		CompositeR:      row.CompositeR,
		CooldownUntil:   row.CooldownUntil,
		UserFeedback:    row.UserFeedback,
		CreatedAt:       row.CreatedAt,
		UpdatedAt:       row.UpdatedAt,
	}
}

// --- 飞书机器人严格只读查询实现（BotReadOnlyProvider） ---

func (r *Repo) GetStatus(ctx context.Context) (biz.BotStatusSnapshot, error) {
	var out biz.BotStatusSnapshot
	if r == nil || r.db == nil {
		return out, nil
	}
	if reg, err := r.db.MarketRegimeSnapshot.Query().
		Order(marketregimesnapshot.ByAsOf(entsql.OrderDesc())).
		First(ctx); err == nil {
		out.RegimeStage = reg.Stage
		out.OverlayState = reg.OverlayState
		out.GRAIZScore = reg.GraiZscore
		out.UpdatedAt = reg.AsOf
	}
	if cnt, err := r.db.AlertIncident.Query().
		Where(alertincident.CooldownUntilGT(time.Now().UTC())).
		Count(ctx); err == nil {
		out.ActiveAlerts = &cnt
	}
	return out, nil
}

func (r *Repo) GetQuote(ctx context.Context, symbol string) (biz.BotQuoteSnapshot, error) {
	out := biz.BotQuoteSnapshot{Symbol: symbol}
	if r == nil || r.db == nil {
		return out, nil
	}
	if sb, err := r.db.StockBasic.Query().Where(stockbasic.StockCodeEQ(symbol)).Only(ctx); err == nil {
		out.Name = sb.StockName
	}
	if bar, err := r.db.MarketData.Query().
		Where(marketdata.SymbolEQ(symbol)).
		Order(marketdata.ByBarTime(entsql.OrderDesc())).
		First(ctx); err == nil {
		out.Last = bar.Close
		if bar.Close != nil && bar.PreClose != nil && *bar.PreClose > 0 {
			pct := (*bar.Close - *bar.PreClose) / *bar.PreClose
			out.ChangePct = &pct
		}
		out.AsOf = bar.BarTime
	}
	return out, nil
}

func (r *Repo) GetAnalysis(ctx context.Context, symbol string) (biz.BotAnalysisSnapshot, error) {
	out := biz.BotAnalysisSnapshot{Symbol: symbol}
	if r == nil || r.db == nil {
		return out, nil
	}
	if attr, err := r.db.StockDriverAttribution.Query().
		Where(stockdriverattribution.SymbolEQ(symbol)).
		Order(stockdriverattribution.ByTs(entsql.OrderDesc())).
		First(ctx); err == nil {
		vp := attr.VetoPassed
		out.Strategy = attr.Strategy
		out.RegimeStage = attr.RegimeStage
		out.VetoPassed = &vp
		out.VetoReasons = attr.VetoReasons
		out.FinalProb = attr.FinalProb
		out.RoleTag = attr.RoleTag
		out.InvalidationCond = attr.InvalidationCond
		out.AsOf = attr.Ts
	}
	return out, nil
}
