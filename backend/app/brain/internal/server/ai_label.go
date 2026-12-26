package server

import (
	"bytes"
	"encoding/json"
	"net/http"

	v1 "server/api/brain/v1"
	"server/app/brain/internal/biz"

	khttp "github.com/go-kratos/kratos/v2/transport/http"
)

// aiHeader 是响应头上的机器可读标识，经网关原样到达前端与导出工具。
const aiHeader = "X-AI-Generated"

// containsModelText 判断回复里有没有模型写的文字。降级成规则分、程序版复盘和纯统计不算，
// 给它们打标识反而误导。
func containsModelText(v any) bool {
	switch m := v.(type) {
	case *v1.Analysis:
		return m != nil && !m.GetAiDegraded()
	case *v1.AnalyzeBatchReply:
		for _, item := range m.GetItems() {
			if containsModelText(item) {
				return true
			}
		}
	case *v1.Briefing:
		return m != nil && !m.GetDegraded()
	case *v1.Explanation:
		return m != nil && !m.GetAiDegraded()
	case *v1.AskReply:
		return m != nil && !m.GetAiDegraded()
	case *v1.ProgramReview:
		return m.GetModel() != ""
	}
	return false
}

// encodeWithAILabel 在含模型文字的 JSON 回复里加上 ai_generated 与 disclosure，与流式接口的
// done 事件同名同义。字段加在编码层，协议不变，旧调用方按未知字段忽略。
func encodeWithAILabel(w http.ResponseWriter, r *http.Request, v any) error {
	if !containsModelText(v) {
		return khttp.DefaultResponseEncoder(w, r, v)
	}
	w.Header().Set(aiHeader, "true")
	buf := &bufferedWriter{ResponseWriter: w}
	if err := khttp.DefaultResponseEncoder(buf, r, v); err != nil {
		return err
	}
	body := bytes.TrimSpace(buf.body.Bytes())
	if len(body) > 2 && body[0] == '{' {
		disclosure, err := json.Marshal(biz.AIDisclosure)
		if err != nil {
			return err
		}
		labelled := append([]byte(`{"ai_generated":true,"disclosure":`), disclosure...)
		body = append(append(labelled, ','), body[1:]...)
	}
	_, err := w.Write(body)
	return err
}

// bufferedWriter 只截下正文，头照常写到原响应上。
type bufferedWriter struct {
	http.ResponseWriter
	body bytes.Buffer
}

func (b *bufferedWriter) Write(p []byte) (int, error) { return b.body.Write(p) }
