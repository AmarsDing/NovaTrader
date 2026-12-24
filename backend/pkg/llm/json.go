package llm

import "strings"

// ExtractJSON 去掉模型偶尔加的 ```json 围栏和前后说明，返回第一个 { 到最后一个 } 之间的内容。
func ExtractJSON(s string) string {
	// 推理模型会把思考过程写在 </think> 之前，里面常有草稿 JSON，不能当成答案的一部分。
	if i := strings.LastIndex(s, "</think>"); i >= 0 {
		s = s[i+len("</think>"):]
	}
	s = strings.TrimSpace(s)
	start := strings.IndexByte(s, '{')
	end := strings.LastIndexByte(s, '}')
	if start < 0 || end < start {
		return s
	}
	return s[start : end+1]
}
