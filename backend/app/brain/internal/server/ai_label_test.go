package server

import (
	"encoding/json"
	"net/http/httptest"
	"testing"

	kjson "github.com/go-kratos/kratos/v2/encoding/json"

	v1 "server/api/brain/v1"
	"server/app/brain/internal/biz"
)

func TestModelTextCarriesAILabel(t *testing.T) {
	for name, c := range map[string]struct {
		reply any
		want  bool
	}{
		"研判":      {&v1.Analysis{Symbol: "600519.SH", Summary: "量价齐升"}, true},
		"降级为规则分":  {&v1.Analysis{Symbol: "600519.SH", AiDegraded: true}, false},
		"批量有一条":   {&v1.AnalyzeBatchReply{Items: []*v1.Analysis{{AiDegraded: true}, {Summary: "x"}}}, true},
		"批量全降级":   {&v1.AnalyzeBatchReply{Items: []*v1.Analysis{{AiDegraded: true}}}, false},
		"晨报":      {&v1.Briefing{Headline: "x"}, true},
		"降级晨报":    {&v1.Briefing{Degraded: true}, false},
		"异动解释":    {&v1.Explanation{Summary: "x"}, true},
		"追问":      {&v1.AskReply{Answer: "x"}, true},
		"AI 复盘":   {&v1.ProgramReview{Content: "x", Model: "m"}, true},
		"程序版复盘":   {&v1.ProgramReview{Content: "x"}, false},
		"统计不算模型文": {&v1.StatsReply{}, false},
	} {
		t.Run(name, func(t *testing.T) {
			w := httptest.NewRecorder()
			if err := encodeWithAILabel(w, httptest.NewRequest("GET", "/", nil), c.reply); err != nil {
				t.Fatal(err)
			}
			var got map[string]any
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
				t.Fatalf("%v: %s", err, w.Body)
			}
			labelled := got["ai_generated"] == true && got["disclosure"] == biz.AIDisclosure && w.Header().Get(aiHeader) == "true"
			if labelled != c.want || (!c.want && (got["ai_generated"] != nil || w.Header().Get(aiHeader) != "")) {
				t.Fatalf("标识=%v 期望=%v：%s", labelled, c.want, w.Body)
			}
		})
	}
	// strategy 用 kratos 客户端解码，多出来的字段不能让研判失败。
	w := httptest.NewRecorder()
	if err := encodeWithAILabel(w, httptest.NewRequest("GET", "/", nil), &v1.Analysis{Symbol: "600519.SH", CompositeScore: 71}); err != nil {
		t.Fatal(err)
	}
	var back v1.Analysis
	if err := kjson.UnmarshalOptions.Unmarshal(w.Body.Bytes(), &back); err != nil || back.GetCompositeScore() != 71 {
		t.Fatalf("旧调用方解码失败：%v %v", err, &back)
	}
}
