package data

import (
	"testing"
	"time"

	"server/app/brain/internal/biz"
	"server/ent"
)

func TestCheckpointEntRoundTripMapping(t *testing.T) {
	now := time.Date(2026, 10, 8, 10, 0, 0, 0, time.UTC)
	orig := &biz.RunCheckpoint{
		ThreadID: "thr-map-1",
		Kind:     "analyze",
		Symbol:   "600519.SH",
		Mode:     biz.ModeDeep,
		Status:   biz.StatusPaused,
		CompletedStages: []biz.CompletedStage{
			{Stage: "facts", Agent: "data_loader", Tool: "market.load_pack", Status: "ok", ElapsedMS: 42, Output: map[string]any{"ok": true}, At: now},
		},
		MissingTasks: []biz.MissingTask{
			{ID: "mt-1", Stage: "facts", Tool: "market.news", Reason: "timeout", RetryCount: 1, Recovered: false},
		},
		ValidatorChecks: []biz.ValidationCheck{
			{ID: "chk-1", Kind: "price_match", Field: "summary", Claim: "12.90", Expected: "12.90", Passed: true, Severity: "error", Message: "ok"},
		},
		TokenUsage: biz.TokenTelemetry{
			PromptTokens: 200, CompletionTokens: 80, TotalTokens: 280, ToolCalls: 5, LLMCalls: 2, ElapsedMS: 120,
			StageLatencyMS: map[string]int64{"facts": 42},
		},
		RequestMeta: map[string]any{"symbol": "600519.SH", "mode": "deep"},
		CreatedAt:   now,
		UpdatedAt:   now,
	}

	stages, err := toMapSlice(orig.CompletedStages)
	if err != nil {
		t.Fatal(err)
	}
	missing, err := toMapSlice(orig.MissingTasks)
	if err != nil {
		t.Fatal(err)
	}
	checks, err := toMapSlice(orig.ValidatorChecks)
	if err != nil {
		t.Fatal(err)
	}
	usageMap, err := encodeTokenUsage(orig)
	if err != nil {
		t.Fatal(err)
	}

	row := &ent.BrainRunCheckpoint{
		ThreadID:        orig.ThreadID,
		Symbol:          orig.Symbol,
		Mode:            string(orig.Mode),
		Status:          orig.Status,
		CompletedStages: stages,
		MissingTasks:    missing,
		ValidatorChecks: checks,
		TokenUsage:      usageMap,
		CreatedAt:       now,
		UpdatedAt:       now,
	}

	got, err := entToCheckpoint(row)
	if err != nil {
		t.Fatal(err)
	}
	if got.ThreadID != orig.ThreadID || got.Kind != "analyze" || got.Mode != biz.ModeDeep || got.Status != biz.StatusPaused {
		t.Fatalf("header mismatch: %+v", got)
	}
	if len(got.CompletedStages) != 1 || got.CompletedStages[0].Stage != "facts" {
		t.Fatalf("completed_stages mismatch: %+v", got.CompletedStages)
	}
	if len(got.MissingTasks) != 1 || got.MissingTasks[0].Tool != "market.news" || got.MissingTasks[0].RetryCount != 1 {
		t.Fatalf("missing_tasks mismatch: %+v", got.MissingTasks)
	}
	if len(got.ValidatorChecks) != 1 || !got.ValidatorChecks[0].Passed {
		t.Fatalf("validator_checks mismatch: %+v", got.ValidatorChecks)
	}
	if got.TokenUsage.TotalTokens != 280 || got.TokenUsage.ToolCalls != 5 || got.RequestMeta["symbol"] != "600519.SH" {
		t.Fatalf("telemetry/meta mismatch: usage=%+v meta=%+v", got.TokenUsage, got.RequestMeta)
	}
}
