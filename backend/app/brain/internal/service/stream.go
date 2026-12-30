package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"server/app/brain/internal/biz"
	"server/pkg/llm"
)

// stream.go —— 真 SSE (`text/event-stream`) 与 Checkpoint 断点控制 HTTP 适配器。
// 只做协议编解码、SSE 帧写出与错误状态码映射，业务逻辑全部在 biz 层。

type analyzeStreamReq struct {
	Symbol    string          `json:"symbol"`
	Name      string          `json:"name,omitempty"`
	TraceID   string          `json:"trace_id,omitempty"`
	Priority  string          `json:"priority,omitempty"`
	RuleScore float64         `json:"rule_score,omitempty"`
	Phase     string          `json:"phase,omitempty"`
	Mode      string          `json:"mode,omitempty"`      // fast / standard / deep
	ThreadID  string          `json:"thread_id,omitempty"` // 可选断点续传
	AsOf      string          `json:"as_of,omitempty"`
	Facts     []biz.Fact      `json:"facts,omitempty"`
	Intel     []biz.Intel     `json:"intel,omitempty"`
	Levels    *biz.LevelClaim `json:"levels,omitempty"`
}

type askStreamReq struct {
	DecisionID int             `json:"decision_id,omitempty"`
	Symbol     string          `json:"symbol,omitempty"`
	Question   string          `json:"question"`
	Pane       string          `json:"pane,omitempty"`
	Mode       string          `json:"mode,omitempty"`
	ThreadID   string          `json:"thread_id,omitempty"`
	Levels     *biz.LevelClaim `json:"levels,omitempty"`
}

type retryMissingReq struct {
	TaskID string `json:"task_id,omitempty"`
	Tool   string `json:"tool,omitempty"`
	Rerun  *bool  `json:"rerun,omitempty"`
}

// AnalyzeStreamHTTP 处理 POST /api/brain/analyze/stream（及 /v1/brain/analyze/stream）。
func (s *BrainService) AnalyzeStreamHTTP() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSONError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "only POST is supported")
			return
		}
		var req analyzeStreamReq
		if err := decodeJSONBody(r.Body, &req); err != nil {
			writeJSONError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
			return
		}
		in := biz.AnalyzeStreamInput{
			AnalyzeInput: biz.AnalyzeInput{
				Symbol:    req.Symbol,
				Name:      req.Name,
				TraceID:   req.TraceID,
				Priority:  parsePriorityString(req.Priority),
				RuleScore: req.RuleScore,
				Phase:     req.Phase,
				Facts:     req.Facts,
				Intel:     req.Intel,
			},
			Mode:     req.Mode,
			ThreadID: req.ThreadID,
			Levels:   req.Levels,
		}
		if strings.TrimSpace(req.AsOf) != "" {
			t, err := time.Parse(time.RFC3339, req.AsOf)
			if err != nil {
				writeJSONError(w, http.StatusBadRequest, "BAD_REQUEST", "as_of 应为 RFC3339 时间")
				return
			}
			in.AsOf = t
		}

		// 先校验参数再切入 SSE 流，确保 400 错误返回标准 JSON 响应而非 200 SSE。
		if _, err := biz.ParseComputeMode(in.Mode); err != nil {
			writeBizErr(w, err)
			return
		}
		if strings.TrimSpace(in.Symbol) == "" {
			writeJSONError(w, http.StatusBadRequest, "BAD_REQUEST", "symbol 不能为空")
			return
		}

		sw := startSSE(w)
		_, err := s.uc.AnalyzeStream(r.Context(), in, sw.Emit)
		if err != nil {
			sw.Emit(biz.SSEEvent{
				Event: "failed",
				Data: map[string]any{
					"status": biz.StatusFailed,
					"error":  err.Error(),
				},
			})
		}
	}
}

// CalibrationHTTP 处理 GET /api/brain/calibration：AI 分的校准报告与可靠性曲线。
func (s *BrainService) CalibrationHTTP() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeJSONError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "only GET is supported")
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(s.uc.Calibration())
	}
}

// AskStreamHTTP 处理 POST /api/brain/ask/stream（及 /v1/brain/ask/stream）。
func (s *BrainService) AskStreamHTTP() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSONError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "only POST is supported")
			return
		}
		var req askStreamReq
		if err := decodeJSONBody(r.Body, &req); err != nil {
			writeJSONError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
			return
		}
		if strings.TrimSpace(req.Question) == "" {
			writeJSONError(w, http.StatusBadRequest, "BAD_REQUEST", "question 不能为空")
			return
		}
		if req.DecisionID <= 0 && strings.TrimSpace(req.Symbol) == "" {
			writeJSONError(w, http.StatusBadRequest, "BAD_REQUEST", "decision_id 与 symbol 至少提供一项")
			return
		}
		if _, err := biz.ParseComputeMode(req.Mode); err != nil {
			writeBizErr(w, err)
			return
		}

		sw := startSSE(w)
		_, err := s.uc.AskStream(r.Context(), biz.AskStreamInput{
			DecisionID: req.DecisionID,
			Symbol:     req.Symbol,
			Question:   req.Question,
			Pane:       req.Pane,
			Mode:       req.Mode,
			ThreadID:   req.ThreadID,
			Levels:     req.Levels,
		}, sw.Emit)
		if err != nil {
			sw.Emit(biz.SSEEvent{
				Event: "failed",
				Data: map[string]any{
					"status": biz.StatusFailed,
					"error":  err.Error(),
				},
			})
		}
	}
}

// CheckpointsListHTTP 默认仅返回未完成运行，scope=recent 额外包含已完成的近期会话。
func (s *BrainService) CheckpointsListHTTP() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeJSONError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "only GET is supported")
			return
		}
		limit := 50
		if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
			if n, err := strconv.Atoi(raw); err == nil && n > 0 {
				limit = n
			}
		}
		list := s.uc.ListCheckpoints
		switch r.URL.Query().Get("scope") {
		case "", "unfinished":
		case "recent":
			list = s.uc.ListRecentCheckpoints
		default:
			writeJSONError(w, http.StatusBadRequest, "BAD_REQUEST", "scope must be unfinished or recent")
			return
		}
		items, err := list(r.Context(), limit)
		if err != nil {
			writeBizErr(w, err)
			return
		}
		if items == nil {
			items = []*biz.RunCheckpoint{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
	}
}

// CheckpointActionHTTP 处理：
//   - GET  /api/brain/checkpoints/:thread_id
//   - POST /api/brain/checkpoints/:thread_id/pause
//   - POST /api/brain/checkpoints/:thread_id/resume
//   - POST /api/brain/checkpoints/:thread_id/abort
//   - POST /api/brain/checkpoints/:thread_id/retry-missing
func (s *BrainService) CheckpointActionHTTP() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		threadID, action, ok := parseCheckpointPath(r.URL.Path)
		if !ok {
			writeJSONError(w, http.StatusNotFound, "NOT_FOUND", "invalid checkpoint route")
			return
		}
		if action == "" {
			if r.Method != http.MethodGet {
				writeJSONError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "only GET is supported")
				return
			}
			cp, err := s.uc.GetCheckpoint(r.Context(), threadID)
			if err != nil {
				writeBizErr(w, err)
				return
			}
			writeJSON(w, http.StatusOK, cp)
			return
		}

		if r.Method != http.MethodPost {
			writeJSONError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "only POST is supported")
			return
		}

		switch action {
		case "pause":
			cp, err := s.uc.PauseCheckpoint(r.Context(), threadID)
			if err != nil {
				writeBizErr(w, err)
				return
			}
			writeJSON(w, http.StatusOK, cp)

		case "abort":
			cp, err := s.uc.AbortCheckpoint(r.Context(), threadID)
			if err != nil {
				writeBizErr(w, err)
				return
			}
			writeJSON(w, http.StatusOK, cp)

		case "resume":
			if wantsSSE(r) {
				// 先验证检查点存在且可恢复，再切入 SSE 流。
				cp, err := s.uc.GetCheckpoint(r.Context(), threadID)
				if err != nil {
					writeBizErr(w, err)
					return
				}
				if cp.Status == biz.StatusAborted {
					writeJSONError(w, http.StatusBadRequest, "BAD_REQUEST", "任务已中止，无法恢复")
					return
				}
				sw := startSSE(w)
				if _, err := s.uc.ResumeCheckpoint(r.Context(), threadID, sw.Emit); err != nil {
					sw.Emit(biz.SSEEvent{Event: "failed", Data: map[string]any{"thread_id": threadID, "status": biz.StatusFailed, "error": err.Error()}})
				}
				return
			}
			outcome, err := s.uc.ResumeCheckpoint(r.Context(), threadID, nil)
			if err != nil {
				writeBizErr(w, err)
				return
			}
			writeJSON(w, http.StatusOK, outcome)

		case "retry-missing":
			var req retryMissingReq
			if r.Body != nil {
				if err := decodeOptionalJSONBody(r.Body, &req); err != nil {
					writeJSONError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid JSON body: "+err.Error())
					return
				}
			}
			in := biz.RetryMissingInput{
				ThreadID: threadID,
				TaskID:   req.TaskID,
				Tool:     req.Tool,
				Rerun:    req.Rerun,
			}
			if wantsSSE(r) {
				if _, err := s.uc.GetCheckpoint(r.Context(), threadID); err != nil {
					writeBizErr(w, err)
					return
				}
				sw := startSSE(w)
				if _, err := s.uc.RetryMissing(r.Context(), in, sw.Emit); err != nil {
					sw.Emit(biz.SSEEvent{Event: "failed", Data: map[string]any{"thread_id": threadID, "status": biz.StatusFailed, "error": err.Error()}})
				}
				return
			}
			res, err := s.uc.RetryMissing(r.Context(), in, nil)
			if err != nil {
				writeBizErr(w, err)
				return
			}
			writeJSON(w, http.StatusOK, res)

		default:
			writeJSONError(w, http.StatusNotFound, "NOT_FOUND", "unknown checkpoint action: "+action)
		}
	}
}

// sseWriter 将 biz.SSEEvent 序列化为标准 text/event-stream 帧并立即 Flush。
type sseWriter struct {
	w       http.ResponseWriter
	flusher http.Flusher
	seq     atomic.Int64
}

func startSSE(w http.ResponseWriter) *sseWriter {
	// 解除写超时，防止长 SSE 研判被 HTTP Server WriteTimeout 误杀。
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})

	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-cache, no-transform")
	h.Set("Connection", "keep-alive")
	h.Set("X-AI-Generated", "true") // 流里是模型实时输出，头上先标明；正文标识在 done 事件里
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	flusher, _ := w.(http.Flusher)
	if flusher != nil {
		flusher.Flush()
	}
	return &sseWriter{w: w, flusher: flusher}
}

func (sw *sseWriter) Emit(ev biz.SSEEvent) {
	id := sw.seq.Add(1)
	raw, err := json.Marshal(ev.Data)
	if err != nil {
		raw = []byte(`{"error":"marshal_failed"}`)
	}
	_, _ = fmt.Fprintf(sw.w, "id: %d\nevent: %s\ndata: %s\n\n", id, ev.Event, raw)
	if sw.flusher != nil {
		sw.flusher.Flush()
	}
}

func parseCheckpointPath(path string) (threadID, action string, ok bool) {
	for _, prefix := range []string{"/api/brain/checkpoints/", "/v1/brain/checkpoints/"} {
		if strings.HasPrefix(path, prefix) {
			rest := strings.Trim(strings.TrimPrefix(path, prefix), "/")
			if rest == "" {
				return "", "", false
			}
			parts := strings.Split(rest, "/")
			if len(parts) == 1 {
				return parts[0], "", true
			}
			if len(parts) == 2 {
				return parts[0], parts[1], true
			}
			return "", "", false
		}
	}
	return "", "", false
}

func wantsSSE(r *http.Request) bool {
	if strings.Contains(strings.ToLower(r.Header.Get("Accept")), "text/event-stream") {
		return true
	}
	return strings.EqualFold(r.URL.Query().Get("stream"), "true")
}

func parsePriorityString(raw string) llm.Priority {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "POSITION_RISK":
		return llm.PositionRisk
	case "BRIEFING":
		return llm.Briefing
	case "NEWS_BATCH":
		return llm.NewsBatch
	case "REVIEW":
		return llm.Review
	default:
		return llm.Intraday
	}
}

func decodeJSONBody(body io.Reader, out any) error {
	if body == nil {
		return errors.New("empty request body")
	}
	dec := json.NewDecoder(io.LimitReader(body, 2<<20))
	if err := dec.Decode(out); err != nil {
		return fmt.Errorf("invalid JSON body: %w", err)
	}
	return nil
}

func decodeOptionalJSONBody(body io.Reader, out any) error {
	raw, err := io.ReadAll(io.LimitReader(body, 1<<20))
	if err != nil {
		return err
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return nil
	}
	return json.Unmarshal(raw, out)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeJSONError(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]any{
		"code":    status,
		"reason":  code,
		"message": msg,
	})
}

func writeBizErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, biz.ErrBadRequest):
		writeJSONError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
	case errors.Is(err, biz.ErrNotFound):
		writeJSONError(w, http.StatusNotFound, "NOT_FOUND", err.Error())
	default:
		writeJSONError(w, http.StatusInternalServerError, "INTERNAL", err.Error())
	}
}
