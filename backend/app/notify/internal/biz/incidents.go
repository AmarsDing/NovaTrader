package biz

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

const (
	SeverityP0 = "P0"
	SeverityP1 = "P1"
	SeverityP2 = "P2"

	RootCauseStock         = "stock"
	RootCauseSectorCluster = "sector_cluster"
	RootCauseMarketRegime  = "market_regime"
	RootCauseCrossAsset    = "cross_asset"

	FeedbackUseful        = "useful"
	FeedbackFalsePositive = "false_positive"
	FeedbackMuted         = "muted"

	DefaultIncidentCooldown   = 15 * time.Minute
	MutedCooldownExtension    = 60 * time.Minute
	SectorClusterMinSymbols   = 3
	UpgradeCompositeRDelta    = 0.25
	UpgradeCompositeRCritical = 0.85
)

var (
	ErrInvalidIncident = errors.New("notify: invalid incident request")
	ErrInvalidFeedback = errors.New("notify: feedback must be useful, false_positive, or muted")
)

// AlertIncident 对应 alert_incidents 表。数值型检测指标严格用指针区分「未计算(nil)」与「0」。
type AlertIncident struct {
	ID              int        `json:"id"`
	IncidentID      string     `json:"incident_id"`
	Severity        string     `json:"severity"`
	RootCauseType   string     `json:"root_cause_type"`
	SectorCode      string     `json:"sector_code"`
	AffectedSymbols []string   `json:"affected_symbols"`
	BOCPDProb       *float64   `json:"bocpd_prob"`
	CUSUMZ          *float64   `json:"cusum_z"`
	CompositeR      *float64   `json:"composite_r"`
	CooldownUntil   *time.Time `json:"cooldown_until"`
	UserFeedback    string     `json:"user_feedback"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
}

// IncidentEvent 是上游送入同源聚合与冷却判定的一条告警事件。
type IncidentEvent struct {
	Severity      string    `json:"severity"`
	RootCauseType string    `json:"root_cause_type"`
	SectorCode    string    `json:"sector_code"`
	Symbols       []string  `json:"symbols"`
	BOCPDProb     *float64  `json:"bocpd_prob,omitempty"`
	CUSUMZ        *float64  `json:"cusum_z,omitempty"`
	CompositeR    *float64  `json:"composite_r,omitempty"`
	At            time.Time `json:"at,omitempty"`
}

// IncidentEvalResult 表示聚合/冷却/升级穿透后的裁决结果。
type IncidentEvalResult struct {
	Incident         AlertIncident `json:"incident"`
	Action           string        `json:"action"` // created | merged_sector | suppressed_cooldown | upgraded_bypass
	Suppressed       bool          `json:"suppressed"`
	BypassedCooldown bool          `json:"bypassed_cooldown"`
	Reason           string        `json:"reason,omitempty"`
}

type IncidentFilter struct {
	Severity      string
	RootCauseType string
	SectorCode    string
	Feedback      string
	Limit         int
}

// IncidentStats 汇总告警信噪比（SNR）。无人工反馈样本时 SNR 为 nil（严守「没取到 ≠ 0」）。
type IncidentStats struct {
	Total         int      `json:"total"`
	Useful        int      `json:"useful"`
	FalsePositive int      `json:"false_positive"`
	Muted         int      `json:"muted"`
	Unlabeled     int      `json:"unlabeled"`
	SNR           *float64 `json:"snr"`
}

// IncidentStore 持久化 alert_incidents。
type IncidentStore interface {
	CreateIncident(ctx context.Context, inc AlertIncident) (AlertIncident, error)
	UpdateIncident(ctx context.Context, inc AlertIncident) (AlertIncident, error)
	GetIncident(ctx context.Context, incidentID string) (AlertIncident, error)
	ListIncidents(ctx context.Context, f IncidentFilter) ([]AlertIncident, error)
	// FindActiveCluster 查找在 now 仍处于冷却窗内的同源活跃事件。
	FindActiveCluster(ctx context.Context, rootCauseType, sectorCode string, now time.Time) ([]AlertIncident, error)
}

// IncidentEngine 实现 P0/P1/P2 同源板块/市场聚合、15 分钟冷却与升级突破冷却穿透。
type IncidentEngine struct {
	store    IncidentStore
	cooldown time.Duration
	now      func() time.Time
	mu       sync.Mutex
}

func NewIncidentEngine(store IncidentStore) *IncidentEngine {
	return &IncidentEngine{
		store:    store,
		cooldown: DefaultIncidentCooldown,
		now:      time.Now,
	}
}

func severityRank(sev string) int {
	switch strings.ToUpper(strings.TrimSpace(sev)) {
	case SeverityP0:
		return 3
	case SeverityP1:
		return 2
	case SeverityP2:
		return 1
	default:
		return 0
	}
}

func normalizeSeverity(sev string) (string, error) {
	s := strings.ToUpper(strings.TrimSpace(sev))
	switch s {
	case SeverityP0, SeverityP1, SeverityP2:
		return s, nil
	case "":
		return SeverityP2, nil
	default:
		return "", fmt.Errorf("%w: unsupported severity %q", ErrInvalidIncident, sev)
	}
}

func normalizeRootCause(rc string) (string, error) {
	r := strings.ToLower(strings.TrimSpace(rc))
	switch r {
	case RootCauseStock, RootCauseSectorCluster, RootCauseMarketRegime, RootCauseCrossAsset:
		return r, nil
	default:
		return "", fmt.Errorf("%w: unsupported root_cause_type %q", ErrInvalidIncident, rc)
	}
}

func normalizeSymbols(syms []string) []string {
	set := make(map[string]struct{}, len(syms))
	for _, s := range syms {
		s = strings.ToUpper(strings.TrimSpace(s))
		if s != "" {
			set[s] = struct{}{}
		}
	}
	if len(set) == 0 {
		return []string{}
	}
	out := make([]string, 0, len(set))
	for s := range set {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

func mergeSymbols(a, b []string) []string {
	combined := make([]string, 0, len(a)+len(b))
	combined = append(combined, a...)
	combined = append(combined, b...)
	return normalizeSymbols(combined)
}

func maxOptFloat(a, b *float64) *float64 {
	if a == nil && b == nil {
		return nil
	}
	if a == nil {
		v := *b
		return &v
	}
	if b == nil {
		v := *a
		return &v
	}
	v := *a
	if *b > v {
		v = *b
	}
	return &v
}

// isUpgradeBreach 判定升级穿透：告警级别严格升级（如 P2->P1 / P1->P0）或
// 综合风险度 R 跃升 >= 0.25 / 击穿 0.85 高危阈值时，立即穿透 15 分钟冷却。
func isUpgradeBreach(existing AlertIncident, incomingSev string, incomingR *float64) (bool, string) {
	if severityRank(incomingSev) > severityRank(existing.Severity) {
		return true, fmt.Sprintf("severity_escalated:%s->%s", existing.Severity, incomingSev)
	}
	if incomingR != nil {
		if existing.CompositeR != nil && (*incomingR-*existing.CompositeR) >= UpgradeCompositeRDelta {
			return true, fmt.Sprintf("composite_r_jump:+%.2f", *incomingR-*existing.CompositeR)
		}
		if *incomingR >= UpgradeCompositeRCritical && (existing.CompositeR == nil || *existing.CompositeR < UpgradeCompositeRCritical) {
			return true, fmt.Sprintf("composite_r_critical:%.2f", *incomingR)
		}
	}
	return false, ""
}

// Evaluate 对入站异常执行同源聚类（个股->板块簇/市场状态）、15 分钟反疲劳冷却与升级穿透。
func (e *IncidentEngine) Evaluate(ctx context.Context, ev IncidentEvent) (IncidentEvalResult, error) {
	if e == nil || e.store == nil {
		return IncidentEvalResult{}, errors.New("notify: incident store unavailable")
	}
	sev, err := normalizeSeverity(ev.Severity)
	if err != nil {
		return IncidentEvalResult{}, err
	}
	rootCause, err := normalizeRootCause(ev.RootCauseType)
	if err != nil {
		return IncidentEvalResult{}, err
	}
	sector := strings.TrimSpace(ev.SectorCode)
	if rootCause == RootCauseSectorCluster && sector == "" {
		return IncidentEvalResult{}, fmt.Errorf("%w: sector_code required for sector_cluster", ErrInvalidIncident)
	}
	symbols := normalizeSymbols(ev.Symbols)
	at := ev.At
	if at.IsZero() {
		at = e.now().UTC()
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	// 1. 若同板块已存在活跃 sector_cluster，直接归并进该板块事件；
	// 若同板块下多只个股连续报警达到阈值 (>=3)，升级聚合成 sector_cluster。
	if rootCause == RootCauseStock && sector != "" {
		if sectorActive, err := e.store.FindActiveCluster(ctx, RootCauseSectorCluster, sector, at); err == nil && len(sectorActive) > 0 {
			return e.applyToExisting(ctx, sectorActive[0], sev, symbols, ev, at)
		}
		if stockActive, err := e.store.FindActiveCluster(ctx, RootCauseStock, sector, at); err == nil && len(stockActive) > 0 {
			union := append([]string(nil), symbols...)
			for _, a := range stockActive {
				union = mergeSymbols(union, a.AffectedSymbols)
			}
			// 同一只股票反复报 -> 按同票冷却
			for _, a := range stockActive {
				if sharesAnySymbol(a.AffectedSymbols, symbols) && len(union) < SectorClusterMinSymbols {
					return e.applyToExisting(ctx, a, sev, symbols, ev, at)
				}
			}
			// 板块内达到 >=3 只个股共振 -> 聚合升级为同源 sector_cluster
			if len(union) >= SectorClusterMinSymbols {
				anchor := stockActive[0]
				anchor.RootCauseType = RootCauseSectorCluster
				anchor.AffectedSymbols = union
				if severityRank(sev) > severityRank(anchor.Severity) {
					anchor.Severity = sev
				}
				// 板块共振本身至少是 P1（若原为 P2 则自动抬升至 P1 并穿透冷却）
				promoted := false
				if severityRank(anchor.Severity) < severityRank(SeverityP1) {
					anchor.Severity = SeverityP1
					promoted = true
				}
				anchor.BOCPDProb = maxOptFloat(anchor.BOCPDProb, ev.BOCPDProb)
				anchor.CUSUMZ = maxOptFloat(anchor.CUSUMZ, ev.CUSUMZ)
				anchor.CompositeR = maxOptFloat(anchor.CompositeR, ev.CompositeR)
				cd := at.Add(e.cooldown)
				anchor.CooldownUntil = &cd
				anchor.UpdatedAt = at
				saved, err := e.store.UpdateIncident(ctx, anchor)
				if err != nil {
					return IncidentEvalResult{}, err
				}
				return IncidentEvalResult{
					Incident:         saved,
					Action:           "merged_sector",
					Suppressed:       false,
					BypassedCooldown: promoted,
					Reason:           fmt.Sprintf("sector_cluster_promoted:%s(%d_symbols)", sector, len(union)),
				}, nil
			}
		}
	}

	// 2. 常规同源冷却查询（sector_cluster / market_regime / cross_asset / 单票 stock）
	active, err := e.store.FindActiveCluster(ctx, rootCause, sector, at)
	if err != nil {
		return IncidentEvalResult{}, err
	}
	for _, existing := range active {
		if rootCause == RootCauseStock && !sharesAnySymbol(existing.AffectedSymbols, symbols) {
			continue
		}
		return e.applyToExisting(ctx, existing, sev, symbols, ev, at)
	}

	// 3. 无冷却中同源事件 -> 新建事件并开启 15 分钟冷却窗
	cd := at.Add(e.cooldown)
	inc := AlertIncident{
		IncidentID:      "inc_" + uuid.NewString()[:12],
		Severity:        sev,
		RootCauseType:   rootCause,
		SectorCode:      sector,
		AffectedSymbols: symbols,
		BOCPDProb:       ev.BOCPDProb,
		CUSUMZ:          ev.CUSUMZ,
		CompositeR:      ev.CompositeR,
		CooldownUntil:   &cd,
		CreatedAt:       at,
		UpdatedAt:       at,
	}
	saved, err := e.store.CreateIncident(ctx, inc)
	if err != nil {
		return IncidentEvalResult{}, err
	}
	return IncidentEvalResult{
		Incident:   saved,
		Action:     "created",
		Suppressed: false,
	}, nil
}

func (e *IncidentEngine) applyToExisting(ctx context.Context, existing AlertIncident, incomingSev string, symbols []string, ev IncidentEvent, at time.Time) (IncidentEvalResult, error) {
	breach, breachReason := isUpgradeBreach(existing, incomingSev, ev.CompositeR)
	existing.AffectedSymbols = mergeSymbols(existing.AffectedSymbols, symbols)
	existing.BOCPDProb = maxOptFloat(existing.BOCPDProb, ev.BOCPDProb)
	existing.CUSUMZ = maxOptFloat(existing.CUSUMZ, ev.CUSUMZ)
	existing.CompositeR = maxOptFloat(existing.CompositeR, ev.CompositeR)
	existing.UpdatedAt = at

	if breach {
		if severityRank(incomingSev) > severityRank(existing.Severity) {
			existing.Severity = incomingSev
		}
		cd := at.Add(e.cooldown)
		existing.CooldownUntil = &cd
		saved, err := e.store.UpdateIncident(ctx, existing)
		if err != nil {
			return IncidentEvalResult{}, err
		}
		return IncidentEvalResult{
			Incident:         saved,
			Action:           "upgraded_bypass",
			Suppressed:       false,
			BypassedCooldown: true,
			Reason:           breachReason,
		}, nil
	}

	saved, err := e.store.UpdateIncident(ctx, existing)
	if err != nil {
		return IncidentEvalResult{}, err
	}
	return IncidentEvalResult{
		Incident:   saved,
		Action:     "suppressed_cooldown",
		Suppressed: true,
		Reason:     "within_15m_cooldown",
	}, nil
}

func sharesAnySymbol(a, b []string) bool {
	if len(a) == 0 && len(b) == 0 {
		return true
	}
	set := make(map[string]struct{}, len(a))
	for _, s := range a {
		set[s] = struct{}{}
	}
	for _, s := range b {
		if _, ok := set[s]; ok {
			return true
		}
	}
	return false
}

// SubmitFeedback 记录用户对告警事件的信噪比反馈（useful / false_positive / muted）。
// 标记 muted 时顺延冷却 60 分钟以抑制同类重复噪音。
func (e *IncidentEngine) SubmitFeedback(ctx context.Context, incidentID, feedback string) (AlertIncident, error) {
	if e == nil || e.store == nil {
		return AlertIncident{}, errors.New("notify: incident store unavailable")
	}
	incidentID = strings.TrimSpace(incidentID)
	if incidentID == "" {
		return AlertIncident{}, fmt.Errorf("%w: incident_id required", ErrInvalidIncident)
	}
	fb := strings.ToLower(strings.TrimSpace(feedback))
	switch fb {
	case FeedbackUseful, FeedbackFalsePositive, FeedbackMuted:
	default:
		return AlertIncident{}, ErrInvalidFeedback
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	inc, err := e.store.GetIncident(ctx, incidentID)
	if err != nil {
		return AlertIncident{}, err
	}
	now := e.now().UTC()
	inc.UserFeedback = fb
	inc.UpdatedAt = now
	if fb == FeedbackMuted {
		ext := now.Add(MutedCooldownExtension)
		if inc.CooldownUntil == nil || ext.After(*inc.CooldownUntil) {
			inc.CooldownUntil = &ext
		}
	}
	return e.store.UpdateIncident(ctx, inc)
}

func (e *IncidentEngine) Get(ctx context.Context, incidentID string) (AlertIncident, error) {
	if e == nil || e.store == nil {
		return AlertIncident{}, errors.New("notify: incident store unavailable")
	}
	return e.store.GetIncident(ctx, strings.TrimSpace(incidentID))
}

func (e *IncidentEngine) List(ctx context.Context, f IncidentFilter) ([]AlertIncident, IncidentStats, error) {
	if e == nil || e.store == nil {
		return nil, IncidentStats{}, errors.New("notify: incident store unavailable")
	}
	if f.Limit <= 0 || f.Limit > 200 {
		f.Limit = 50
	}
	rows, err := e.store.ListIncidents(ctx, f)
	if err != nil {
		return nil, IncidentStats{}, err
	}
	stats := IncidentStats{Total: len(rows)}
	for _, r := range rows {
		switch r.UserFeedback {
		case FeedbackUseful:
			stats.Useful++
		case FeedbackFalsePositive:
			stats.FalsePositive++
		case FeedbackMuted:
			stats.Muted++
		default:
			stats.Unlabeled++
		}
	}
	if labeled := stats.Useful + stats.FalsePositive + stats.Muted; labeled > 0 {
		snr := float64(stats.Useful) / float64(labeled)
		stats.SNR = &snr
	}
	return rows, stats, nil
}
