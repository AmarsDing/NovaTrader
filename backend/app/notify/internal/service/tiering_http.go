package service

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"server/app/notify/internal/biz"
)

// tierMessage 是带分级与五句话的通知。proto 的 MessageReply 没有这些字段，走与 incidents 相同的 JSON 端点。
type tierMessage struct {
	ID         int        `json:"id"`
	Category   string     `json:"category"`
	Priority   string     `json:"priority"`
	Title      string     `json:"title"`
	Body       string     `json:"body"`
	DedupKey   string     `json:"dedup_key"`
	Symbol     string     `json:"symbol,omitempty"`
	MergeCount int        `json:"merge_count"`
	Status     string     `json:"status"`
	CreatedAt  string     `json:"created_at"`
	ReadAt     string     `json:"read_at"`
	Tier       string     `json:"tier"`
	TierKind   string     `json:"tier_kind"`
	Fold       string     `json:"fold"`
	Repush     string     `json:"repush"`
	Held       bool       `json:"held"`
	Brief      *biz.Brief `json:"brief"`
}

func (s *NotifyService) handleInbox(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	rows, err := s.p.List(r.Context(), limit)
	if err != nil {
		writeJSONErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := make([]tierMessage, 0, len(rows))
	for _, m := range rows {
		out = append(out, tierMessage{
			ID: m.ID, Category: m.Category, Priority: m.Priority, Title: m.Title, Body: m.Body, DedupKey: m.DedupKey,
			Symbol: m.Fields["symbol"], MergeCount: m.MergeCount, Status: m.Status, CreatedAt: fmtTime(m.CreatedAt), ReadAt: fmtTime(m.ReadAt),
			Tier: m.Fields["tier"], TierKind: m.Fields["tier_kind"], Fold: m.Fields["fold"], Repush: m.Fields["repush"],
			Held: m.Fields["held"] == "1", Brief: biz.BriefOf(m),
		})
	}
	writeJSONOK(w, map[string]any{"messages": out})
}

func (s *NotifyService) handleTiering(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
	case http.MethodPost:
		var in biz.TierUpdate
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<14)).Decode(&in); err != nil {
			writeJSONErr(w, http.StatusBadRequest, "invalid json")
			return
		}
		if err := s.p.UpdateTier(r.Context(), in); err != nil {
			code := http.StatusInternalServerError
			if errors.Is(err, biz.ErrTierInvalid) {
				code = http.StatusBadRequest
			}
			writeJSONErr(w, code, err.Error())
			return
		}
	default:
		writeJSONErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	st, err := s.p.TierStatus(r.Context())
	if err != nil {
		writeJSONErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSONOK(w, st)
}
