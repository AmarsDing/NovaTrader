package biz

import (
	"context"
	"strings"
	"testing"
	"time"
)

type memIncidentStore struct {
	rows []AlertIncident
	seq  int
}

func (m *memIncidentStore) CreateIncident(_ context.Context, inc AlertIncident) (AlertIncident, error) {
	m.seq++
	inc.ID = m.seq
	m.rows = append(m.rows, inc)
	return inc, nil
}

func (m *memIncidentStore) UpdateIncident(_ context.Context, inc AlertIncident) (AlertIncident, error) {
	for i := range m.rows {
		if m.rows[i].IncidentID == inc.IncidentID {
			m.rows[i] = inc
			return inc, nil
		}
	}
	return AlertIncident{}, ErrNotFound
}

func (m *memIncidentStore) GetIncident(_ context.Context, incidentID string) (AlertIncident, error) {
	for _, r := range m.rows {
		if r.IncidentID == incidentID {
			return r, nil
		}
	}
	return AlertIncident{}, ErrNotFound
}

func (m *memIncidentStore) ListIncidents(_ context.Context, f IncidentFilter) ([]AlertIncident, error) {
	var out []AlertIncident
	for i := len(m.rows) - 1; i >= 0; i-- {
		r := m.rows[i]
		if f.Severity != "" && r.Severity != f.Severity {
			continue
		}
		if f.RootCauseType != "" && r.RootCauseType != f.RootCauseType {
			continue
		}
		if f.SectorCode != "" && r.SectorCode != f.SectorCode {
			continue
		}
		if f.Feedback != "" && r.UserFeedback != f.Feedback {
			continue
		}
		out = append(out, r)
	}
	return out, nil
}

func (m *memIncidentStore) FindActiveCluster(_ context.Context, rootCauseType, sectorCode string, now time.Time) ([]AlertIncident, error) {
	var out []AlertIncident
	for i := len(m.rows) - 1; i >= 0; i-- {
		r := m.rows[i]
		if r.RootCauseType != rootCauseType {
			continue
		}
		if sectorCode != "" && r.SectorCode != sectorCode {
			continue
		}
		if r.CooldownUntil != nil && r.CooldownUntil.After(now) {
			out = append(out, r)
		}
	}
	return out, nil
}

func f64(v float64) *float64 { return &v }

func TestIncidentClusteringCooldownAndUpgradeBreachBypass(t *testing.T) {
	store := &memIncidentStore{}
	eng := NewIncidentEngine(store)
	base := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	eng.now = func() time.Time { return base }

	ctx := context.Background()

	// 1. Initial P2 market_regime alert -> created with 15m cooldown.
	r1, err := eng.Evaluate(ctx, IncidentEvent{
		Severity:      SeverityP2,
		RootCauseType: RootCauseMarketRegime,
		Symbols:       []string{"000300.SH"},
		CompositeR:    f64(0.40),
		At:            base,
	})
	if err != nil {
		t.Fatal(err)
	}
	if r1.Action != "created" || r1.Suppressed || r1.BypassedCooldown {
		t.Fatalf("unexpected r1: %+v", r1)
	}
	if r1.Incident.CooldownUntil == nil || !r1.Incident.CooldownUntil.Equal(base.Add(15*time.Minute)) {
		t.Fatalf("expected 15m cooldown, got %v", r1.Incident.CooldownUntil)
	}

	// 2. Duplicate P2 within 5 minutes -> suppressed by 15m cooldown.
	r2, err := eng.Evaluate(ctx, IncidentEvent{
		Severity:      SeverityP2,
		RootCauseType: RootCauseMarketRegime,
		Symbols:       []string{"000905.SH"},
		CompositeR:    f64(0.45),
		At:            base.Add(5 * time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	if !r2.Suppressed || r2.Action != "suppressed_cooldown" || r2.Incident.IncidentID != r1.Incident.IncidentID {
		t.Fatalf("expected cooldown suppression, got %+v", r2)
	}
	if len(r2.Incident.AffectedSymbols) != 2 {
		t.Fatalf("expected merged symbols, got %+v", r2.Incident.AffectedSymbols)
	}

	// 3. Severity escalation P2 -> P0 within cooldown -> UPGRADE-BREACH BYPASS!
	r3, err := eng.Evaluate(ctx, IncidentEvent{
		Severity:      SeverityP0,
		RootCauseType: RootCauseMarketRegime,
		Symbols:       []string{"000852.SH"},
		CompositeR:    f64(0.90),
		At:            base.Add(8 * time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	if r3.Suppressed || !r3.BypassedCooldown || r3.Action != "upgraded_bypass" || r3.Incident.Severity != SeverityP0 {
		t.Fatalf("expected upgrade-breach bypass, got %+v", r3)
	}

	// 4. Same-sector 3 stocks cluster into sector_cluster automatically.
	s1, err := eng.Evaluate(ctx, IncidentEvent{Severity: SeverityP2, RootCauseType: RootCauseStock, SectorCode: "SW_SEMI", Symbols: []string{"688981.SH"}, At: base})
	if err != nil || s1.Action != "created" {
		t.Fatalf("s1 failed: %+v %v", s1, err)
	}
	s2, err := eng.Evaluate(ctx, IncidentEvent{Severity: SeverityP2, RootCauseType: RootCauseStock, SectorCode: "SW_SEMI", Symbols: []string{"002371.SZ"}, At: base.Add(time.Minute)})
	if err != nil || s2.Action != "created" {
		t.Fatalf("s2 failed: %+v %v", s2, err)
	}
	s3, err := eng.Evaluate(ctx, IncidentEvent{Severity: SeverityP2, RootCauseType: RootCauseStock, SectorCode: "SW_SEMI", Symbols: []string{"688012.SH"}, At: base.Add(2 * time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	if s3.Action != "merged_sector" || s3.Incident.RootCauseType != RootCauseSectorCluster || s3.Incident.Severity != SeverityP1 || len(s3.Incident.AffectedSymbols) != 3 {
		t.Fatalf("expected sector_cluster promotion on 3rd stock, got %+v", s3)
	}

	// 5. User feedback: useful / false_positive / muted & SNR stats.
	if _, err := eng.SubmitFeedback(ctx, r1.Incident.IncidentID, "bad_value"); err == nil {
		t.Fatal("expected invalid feedback error")
	}
	if _, err := eng.SubmitFeedback(ctx, r1.Incident.IncidentID, FeedbackUseful); err != nil {
		t.Fatal(err)
	}
	muted, err := eng.SubmitFeedback(ctx, s3.Incident.IncidentID, FeedbackMuted)
	if err != nil {
		t.Fatal(err)
	}
	if muted.UserFeedback != FeedbackMuted || muted.CooldownUntil == nil || !muted.CooldownUntil.After(base.Add(30*time.Minute)) {
		t.Fatalf("expected muted feedback to extend cooldown, got %+v", muted)
	}

	_, stats, err := eng.List(ctx, IncidentFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if stats.Useful != 1 || stats.Muted != 1 || stats.SNR == nil || *stats.SNR != 0.5 {
		t.Fatalf("unexpected stats: %+v", stats)
	}
}

type mockBotProvider struct{}

func (mockBotProvider) GetStatus(context.Context) (BotStatusSnapshot, error) {
	ks := false
	alerts := 2
	return BotStatusSnapshot{
		RegimeStage:  "warm",
		OverlayState: "normal",
		GRAIZScore:   f64(0.35),
		KillSwitchOn: &ks,
		ActiveAlerts: &alerts,
	}, nil
}

func (mockBotProvider) GetQuote(_ context.Context, symbol string) (BotQuoteSnapshot, error) {
	return BotQuoteSnapshot{
		Symbol:    symbol,
		Name:      "贵州茅台",
		Last:      f64(1520.0),
		ChangePct: f64(0.018),
		OBITop5:   f64(0.245),
	}, nil
}

func (mockBotProvider) GetAnalysis(_ context.Context, symbol string) (BotAnalysisSnapshot, error) {
	vp := true
	return BotAnalysisSnapshot{
		Symbol:           symbol,
		Strategy:         "firstboard",
		RegimeStage:      "warm",
		VetoPassed:       &vp,
		FinalProb:        f64(0.68),
		RoleTag:          "core",
		InvalidationCond: "跌破分时均线且五档OBI翻负",
		Summary:          "放量突破关键平台",
	}, nil
}

func TestFeishuBotReadOnlyAllowsQueriesAndRejectsAllTradingCommands(t *testing.T) {
	bot := NewFeishuBot(mockBotProvider{})
	ctx := context.Background()

	// Allowed read-only commands
	st := bot.HandleCommand(ctx, "/status")
	if !st.Allowed || st.Rejected || !strings.Contains(st.Reply, "warm") {
		t.Fatalf("status failed: %+v", st)
	}
	qt := bot.HandleCommand(ctx, "@NovaTrader /quote 600519")
	if !qt.Allowed || qt.Symbol != "600519.SH" || !strings.Contains(qt.Reply, "1520.00") {
		t.Fatalf("quote failed: %+v", qt)
	}
	an := bot.HandleCommand(ctx, "/analyze 600519.SH")
	if !an.Allowed || an.Symbol != "600519.SH" || !strings.Contains(an.Reply, "core") {
		t.Fatalf("analyze failed: %+v", an)
	}

	// Explicitly FORBIDDEN trading commands must ALL be rejected!
	forbidden := []string{
		"/buy 600519.SH 100",
		"/sell 600519.SH 100",
		"/order 600519.SH",
		"/cancel 12345",
		"/trade buy 600519",
		"/买入 600519 100股",
		"/卖出 600519",
		"/下单 600519",
		"/撤单 99",
		"/清仓",
		"帮我买入 600519.SH 100股",
		"please place order 600519",
	}
	for _, cmd := range forbidden {
		res := bot.HandleCommand(ctx, cmd)
		if res.Allowed || !res.Rejected || res.Reason != "trading_forbidden" {
			t.Errorf("command %q was NOT rejected as trading_forbidden: %+v", cmd, res)
		}
	}
}
