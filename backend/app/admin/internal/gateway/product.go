package gateway

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"

	"server/pkg/productmode"
)

// 公开研究模式（product.mode=public_research）的服务端闸门，三道：
//  1. 接口白名单：只放行行情、资讯、历史回测；没列出的一律 403，包括以后新增的接口；
//  2. 字段剔除：放行接口里夹带的目标价、仓位建议、多空打分等字段从响应中删掉；
//  3. 推送只留行情主题。
//
// 白名单以外默认关闭，是因为漏关一个接口就等于对公众荐股，漏开一个只是少个功能。

// publicAPI 的 {} 匹配一个路径段。
var publicAPI = parsePublicAPI(`
GET /api/market/ah-premium
GET /api/market/auction
GET /api/market/bars
POST /api/market/bars-batch
GET /api/market/breadth
GET /api/market/chip-distribution
GET /api/market/emotion-path
GET /api/market/finance-brief
GET /api/market/index-snapshot
GET /api/market/indicators
GET /api/market/intraday-alerts
GET /api/market/kline-gaps
GET /api/market/ladder
GET /api/market/lhb/seats
GET /api/market/limit-premium
GET /api/market/limits
GET /api/market/quote
GET /api/market/reg-risk
GET /api/market/regime/history
GET /api/market/regime/latest
GET /api/market/regime/temperature
GET /api/market/seat-stats
GET /api/market/sectors
GET /api/market/sectors/membership
GET /api/market/security-basics
GET /api/market/security-search
GET /api/market/sentiment
POST /api/market/watchlist
GET /api/intel/calendar
GET /api/intel/hotwords
GET /api/intel/items/{}
GET /api/intel/limit-reasons
GET /api/intel/stocks/{}/timeline
GET /api/backtest/tasks
POST /api/backtest/tasks
GET /api/backtest/tasks/{}
GET /api/backtest/tasks/{}/report
GET /api/backtest/tasks/{}/trades
POST /api/backtest/tasks/{}/cancel
POST /api/backtest/tasks/{}/rerun
GET /api/datahub/backfill/{}
POST /api/datahub/backfill
POST /api/datahub/collect/{}
GET /api/datahub/quality
GET /api/datahub/source-availability
GET /api/datahub/source-catalog
GET /api/datahub/sources
POST /api/datahub/sources/{}/enabled
GET /api/datahub/task-runs
POST /api/risk/killswitch
`)

// publicOps 是网关自有、非 Owner 也能看的只读接口；其余 /api/ops、审计可能带委托与信号内容，公开模式只给 Owner。
var publicOps = map[string]bool{"/api/ops/status": true, "/api/ops/time": true}

// publicScrubbed 是要剔除字段的上游。回测不在内：那里的止损止盈是使用者自己设的参数和历史成交。
var publicScrubbed = map[string]bool{"market": true, "intel": true}

// publicDenied 是要剔除的字段名（小写、去下划线）。
var publicDenied = map[string]bool{
	// 买卖点与目标价
	"entry": true, "entrylow": true, "entryhigh": true, "entryprice": true, "buyprice": true, "sellprice": true,
	"stoploss": true, "stoplossprice": true, "takeprofit": true, "takeprofitprice": true,
	"targetprice": true, "aimpricelow": true, "aimpricehigh": true,
	"rating": true, "lastrating": true, "ratingchange": true,
	// 涨跌预测
	"upprob": true, "probup": true, "winprob": true, "kronosupprob": true, "kronos": true,
	"prediction": true, "predictions": true, "predictedreturn": true, "expectedreturn": true,
	// 仓位与操作建议
	"suggestedmaxpos": true, "positionscale": true, "scorecoef": true, "implication": true,
	"advice": true, "recommendation": true, "recommendations": true, "suggestion": true, "verdict": true,
	"factorshadow": true, "shadowscore": true,
	// 对个股资讯的多空打分
	"sentiment": true, "effectivesentiment": true, "compositesentiment": true,
}

const maxPublicBody = 32 << 20

type publicRule struct {
	method string
	parts  []string
}

func parsePublicAPI(text string) []publicRule {
	var out []publicRule
	for _, line := range strings.Split(strings.TrimSpace(text), "\n") {
		method, path, _ := strings.Cut(strings.TrimSpace(line), " ")
		out = append(out, publicRule{method: method, parts: strings.Split(path, "/")})
	}
	return out
}

func publicAllowed(method, path string) bool {
	if method == http.MethodHead {
		method = http.MethodGet
	}
	parts := strings.Split(path, "/")
	for _, rule := range publicAPI {
		if rule.method != method || len(rule.parts) != len(parts) {
			continue
		}
		ok := true
		for i, want := range rule.parts {
			if want == "{}" && parts[i] != "" {
				continue
			}
			if want != parts[i] {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

// product 告诉界面当前模式与能力位。不含敏感信息，登录前也可读。
func (g *Gate) product(w http.ResponseWriter, _ *http.Request) {
	open := !g.Settings.Mode.Public()
	mode, notice := productmode.SelfUse, ""
	if !open {
		mode, notice = productmode.PublicResearch, productmode.Notice
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"mode": mode, "notice": notice,
		"capabilities": map[string]bool{
			"stock_signals":    open, // 个股买卖点、候选、信号
			"price_targets":    open, // 目标价、止损止盈价
			"price_prediction": open, // 涨跌概率与方向预测
			"trading":          open, // 委托、持仓、自动交易
			"ai_analysis":      open, // 大模型个股研判与问答
		},
	})
}

// admitProduct 在公开模式下拦截受限接口；自用模式直接放行。
func (g *Gate) admitProduct(w http.ResponseWriter, r *http.Request) bool {
	if !g.Settings.Mode.Public() {
		return true
	}
	path := r.URL.Path
	switch {
	case strings.HasPrefix(path, "/api/ops/") || path == "/api/v1/audit":
		if p, ok := g.principal(r); ok && !isOwner(p.Role) && !publicOps[path] {
			writeErr(w, http.StatusForbidden, "需要 Owner")
			return false
		}
		return true
	case path == "/api/config" || strings.HasPrefix(path, "/api/config/") || path == "/api/workspace/prefs":
		return true
	case !publicAllowed(r.Method, path):
		writeJSON(w, http.StatusForbidden, map[string]string{"reason": "PRODUCT_MODE", "message": productmode.Notice})
		return false
	}
	if path == "/api/market/intraday-alerts" {
		// 只看候选池会间接暴露策略选中了哪些股票。
		q := r.URL.Query()
		for key := range q {
			if normalizeField(key) == "watchonly" {
				q.Del(key)
			}
		}
		r.URL.RawQuery = q.Encode()
	}
	// 压缩过的响应没法剔除字段；去掉这个头后由传输层自己协商并解压。
	r.Header.Del("Accept-Encoding")
	return true
}

func normalizeField(key string) string {
	return strings.ToLower(strings.ReplaceAll(key, "_", ""))
}

// scrubFields 原地删除受限字段，返回是否删过。
func scrubFields(v any) (changed bool) {
	switch node := v.(type) {
	case map[string]any:
		for key, child := range node {
			if publicDenied[normalizeField(key)] {
				delete(node, key)
				changed = true
				continue
			}
			changed = scrubFields(child) || changed
		}
	case []any:
		for _, child := range node {
			changed = scrubFields(child) || changed
		}
	}
	return changed
}

// scrubJSON 解析失败时返回错误而不是原文：看不懂的内容不能当作安全内容放出去。
func scrubJSON(raw []byte) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber() // 保持金额与编号的原始精度
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, fmt.Errorf("trailing data after json value")
	}
	if !scrubFields(v) {
		return raw, nil
	}
	return json.Marshal(v)
}

// scrubResponse 挂在反向代理的 ModifyResponse 上；返回错误时由 ErrorHandler 回 502。
func scrubResponse(resp *http.Response) error {
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxPublicBody+1))
	if err != nil {
		return err
	}
	if len(body) > maxPublicBody {
		return fmt.Errorf("response too large to filter")
	}
	if len(bytes.TrimSpace(body)) > 0 {
		if kind, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type")); resp.StatusCode < 300 && kind != "application/json" {
			return fmt.Errorf("cannot filter %q", kind)
		} else if kind == "application/json" {
			if body, err = scrubJSON(body); err != nil {
				return err
			}
		}
	}
	resp.Body = io.NopCloser(bytes.NewReader(body))
	resp.ContentLength = int64(len(body))
	resp.Header.Set("Content-Length", fmt.Sprint(len(body)))
	resp.Header.Del("ETag")
	return nil
}
