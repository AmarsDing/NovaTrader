package data

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	marketv1 "server/api/market/v1"
	"server/conf"
	"server/pkg/internalhttp"
	"server/pkg/rules"
	"server/pkg/tradecal"

	"github.com/go-kratos/kratos/v2/log"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

// M13-T01：strategy → market(2021) 的只读 HTTP 客户端。情绪截面（当日阶段，
// 60s 缓存）与日线（批量 POST /v1/market/bars-batch 拿回原始价与复权因子，
// 客户端换算前复权）都从这里取，data 层不再直读
// market_sentiment / market_data 表（横切越权清理，见 M13 设计文档 T01）。
//
// 数据纪律：地址未配置、请求失败、404 当日无截面都是显式缺失（ok=false 或
// 返回 err），绝不回落成编出来的 WARM 或空序列冒充有数据。

const (
	sentimentCacheTTL = 60 * time.Second
	maxBarsPerSymbol  = 1000
	// batchSymbols 不得超过 market 端 maxBatchSymbols(500)，否则尾巴被静默截掉。
	// 取 200：每码约 80 根日线、11KB，一包约 2.3MB，远离 maxReplyBytes。
	batchSymbols = 200
	// maxReplyBytes 是单个应答体上限。超限必须报「过大」，截断后再解码只会得到 unexpected EOF。
	maxReplyBytes = 32 << 20
)

// errNoMarketAddr 表示 strategy.market_addr 未配置。
var errNoMarketAddr = errors.New("strategy: market_addr is empty")

// marketClient 实现 biz.SentimentSource，并作为日线只读口供 marketSource 使用。
type marketClient struct {
	addr string
	http *http.Client
	log  *log.Helper

	// 情绪 60s 缓存（同日同窗口复用；404 也缓存，避免早盘前每轮扫描都打一次）。
	mu      sync.Mutex
	day     string // 缓存对应的交易日 2006-01-02
	stage   rules.Stage
	stageOK bool
	cached  bool
	at      time.Time

	// 双轴 Overlay 60s 缓存（对应 GET /v1/market/regime/latest）。
	ovMu      sync.Mutex
	ovDay     string
	overlay   rules.OverlayState
	overlayOK bool
	ovCached  bool
	ovAt      time.Time
}

// NewMarketClient 装配 market 只读客户端。addr 为空不致命：情绪按缺失返回
// ok=false，日线返回 errNoMarketAddr 让扫描显式失败（没取到≠0，不编数）。
func NewMarketClient(c *conf.Strategy, logger log.Logger) *marketClient {
	addr := ""
	if c != nil {
		addr = strings.TrimRight(c.GetMarketAddr(), "/")
	}
	return &marketClient{
		addr: addr,
		http: internalhttp.Client(10 * time.Second),
		log:  log.NewHelper(log.With(logger, "module", "strategy/market-client")),
	}
}

// Stage 是 biz.SentimentSource：asOf 当日最新情绪阶段。ok=false 为显式缺失
// （404 当日无截面、地址未配置、源端阶段未知）；传输或 5xx 错误用 err 表达。
func (m *marketClient) Stage(ctx context.Context, asOf time.Time) (rules.Stage, bool, error) {
	if m == nil || m.addr == "" {
		return "", false, errNoMarketAddr
	}
	day := asOf.In(tradecal.Shanghai()).Format("2006-01-02")
	now := time.Now()
	m.mu.Lock()
	if m.cached && m.day == day && now.Sub(m.at) < sentimentCacheTTL {
		stage, ok := m.stage, m.stageOK
		m.mu.Unlock()
		return stage, ok, nil
	}
	m.mu.Unlock()

	q := url.Values{
		"trade_date": {day},
		"as_of":      {asOf.Format(time.RFC3339)},
	}
	var reply marketv1.Sentiment
	status, err := m.doGet(ctx, "/v1/market/sentiment", q, &reply)
	if err != nil {
		return "", false, err
	}
	stage, ok := rules.Stage(""), false
	switch {
	case status == http.StatusOK:
		switch s := rules.Stage(reply.GetPhase()); s {
		case rules.StageIce, rules.StageRecover, rules.StageWarm, rules.StageHot, rules.StageFade:
			stage, ok = s, true
		default:
			// 源端回了未知阶段：按缺失处理，不猜（数据纪律）。
			m.log.Warnf("market sentiment phase %q unknown, treated as missing", reply.GetPhase())
		}
	case status == http.StatusNotFound: // 当日还没有情绪截面：缺失，不是故障。
	default:
		return "", false, fmt.Errorf("market sentiment http %d", status)
	}
	m.mu.Lock()
	m.cached, m.day, m.stage, m.stageOK, m.at = true, day, stage, ok, now
	m.mu.Unlock()
	return stage, ok, nil
}

// Overlay 是 biz.RegimeOverlaySource：从 M02 /v1/market/regime/latest 读取外盘/系统性冲击 Overlay 状态。
// 严格遵守「没取到 ≠ 0」：found=false / 404 / 未知状态返回 ("", false, nil)，绝不编造。
func (m *marketClient) Overlay(ctx context.Context, asOf time.Time) (rules.OverlayState, bool, error) {
	if m == nil || m.addr == "" {
		return "", false, errNoMarketAddr
	}
	day := asOf.In(tradecal.Shanghai()).Format("2006-01-02")
	now := time.Now()
	m.ovMu.Lock()
	if m.ovCached && m.ovDay == day && now.Sub(m.ovAt) < sentimentCacheTTL {
		ov, ok := m.overlay, m.overlayOK
		m.ovMu.Unlock()
		return ov, ok, nil
	}
	m.ovMu.Unlock()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, m.addr+"/v1/market/regime/latest", nil)
	if err != nil {
		return "", false, err
	}
	resp, err := m.http.Do(req)
	if err != nil {
		return "", false, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return "", false, err
	}
	ov, ok := rules.OverlayState(""), false
	switch resp.StatusCode {
	case http.StatusOK:
		var payload struct {
			Found    bool `json:"found"`
			Snapshot *struct {
				OverlayState string `json:"overlay_state"`
			} `json:"snapshot"`
		}
		if err := json.Unmarshal(raw, &payload); err != nil {
			return "", false, fmt.Errorf("market regime/latest decode: %w", err)
		}
		if payload.Found && payload.Snapshot != nil {
			if parsed, valid := parseOverlayState(payload.Snapshot.OverlayState); valid {
				ov, ok = parsed, true
			}
		}
	case http.StatusNotFound:
	default:
		return "", false, fmt.Errorf("market regime/latest http %d", resp.StatusCode)
	}
	m.ovMu.Lock()
	m.ovCached, m.ovDay, m.overlay, m.overlayOK, m.ovAt = true, day, ov, ok, now
	m.ovMu.Unlock()
	return ov, ok, nil
}

func parseOverlayState(raw string) (rules.OverlayState, bool) {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case string(rules.OverlayNormal):
		return rules.OverlayNormal, true
	case string(rules.OverlayRiskOff):
		return rules.OverlayRiskOff, true
	case string(rules.OverlayCrisisShock):
		return rules.OverlayCrisisShock, true
	default:
		return "", false
	}
}

// RegHeadroom 是 biz.RegRiskSource：调用 M02 /v1/market/reg-risk 取严重异动停牌剩余涨幅空间。
// 优先按 A 股严重异动口径（10 交易日 +100% / 30 交易日 +200% 复利累计偏离）计算真实剩余空间，
// 避免把 3 日普通异动距离（NextUp）误当严重异动停牌线错杀正常二板股；
// 仅在 M02 仅提供 NextUp（无 Days/Dev10 明细）时兼容回落到 NextUp/100。
// 严格遵守「没取到 ≠ 0」：404 或全部关键字段缺失/非有限数时返回 (0, false, nil)。
func (m *marketClient) RegHeadroom(ctx context.Context, symbol string) (float64, bool, error) {
	if m == nil || m.addr == "" {
		return 0, false, errNoMarketAddr
	}
	q := url.Values{"symbol": {symbol}}
	var reply marketv1.RegRiskReply
	status, err := m.doGet(ctx, "/v1/market/reg-risk", q, &reply)
	if err != nil {
		return 0, false, err
	}
	if status == http.StatusNotFound {
		return 0, false, nil
	}
	if status != http.StatusOK {
		return 0, false, fmt.Errorf("market reg-risk %s http %d", symbol, status)
	}
	hr, ok := ComputeSevereRegHeadroom(&reply)
	return hr, ok, nil
}

// ComputeSevereRegHeadroom 根据 M02 RegRiskReply 计算距 A 股严重异动停牌线的真实剩余涨幅空间（小数比例）：
//  1. Status == "severe" → 0（已触发严重异动）；
//  2. 若返回逐日明细 Days（>=9 日），用复利累计收益偏离 (∏(1+r_i)-1) - (∏(1+b_i)-1) 分别估算：
//     - 10 日 +100% 剩余空间：1.00 - cumDev(最近 9 日)；
//     - 30 日 +200% 剩余空间（当 len(Days) >= 29）：2.00 - cumDev(最近 29 日)；
//     取二者较小值；
//  3. 若无足够逐日明细但 Dev10 存在：用 (100 - Dev10) / 100；
//  4. 仅当以上均缺失时兼容回落到 NextUp / 100；全缺失返回 (0, false)。
func ComputeSevereRegHeadroom(reply *marketv1.RegRiskReply) (float64, bool) {
	if reply == nil {
		return 0, false
	}
	if strings.EqualFold(strings.TrimSpace(reply.GetStatus()), "severe") {
		return 0, true
	}
	days := reply.GetDays()
	if n := len(days); n >= 9 {
		if dev9, ok := compoundedCumDev(days[n-9:]); ok {
			hr := 1.00 - dev9
			if n >= 29 {
				if dev29, ok29 := compoundedCumDev(days[n-29:]); ok29 {
					if hr30 := 2.00 - dev29; hr30 < hr {
						hr = hr30
					}
				}
			}
			if isFiniteFloat64(hr) {
				return hr, true
			}
		}
	}
	if reply.Dev10 != nil && isFiniteFloat64(*reply.Dev10) {
		return (100.0 - *reply.Dev10) / 100.0, true
	}
	if reply.NextUp != nil && isFiniteFloat64(*reply.NextUp) {
		return *reply.NextUp / 100.0, true
	}
	return 0, false
}

// compoundedCumDev 计算区间复利累计收益率偏离：(∏(1 + pct/100) - 1) - (∏(1 + bench_pct/100) - 1)。
func compoundedCumDev(days []*marketv1.RegRiskDay) (float64, bool) {
	if len(days) == 0 {
		return 0, false
	}
	stockProd := 1.0
	benchProd := 1.0
	for _, d := range days {
		if d == nil {
			return 0, false
		}
		r := d.GetPct() / 100.0
		b := d.GetBenchPct() / 100.0
		if !isFiniteFloat64(r) || !isFiniteFloat64(b) || r <= -1.0 || b <= -1.0 {
			return 0, false
		}
		stockProd *= 1.0 + r
		benchProd *= 1.0 + b
	}
	dev := (stockProd - 1.0) - (benchProd - 1.0)
	if !isFiniteFloat64(dev) {
		return 0, false
	}
	return dev, true
}

// 窗口/复权基准/缺因子口径统一收在 rebaseDailyBars：adjust=NONE 拿回原始价与
// 复权因子，客户端以截尾窗口最后一根有效因子为基准换前复权。基准显式固定在
// day 之前（与原直读库 queryDailyBars 口径一致）；不用 M02 的 QFQ 参数，是为
// 避免「返回窗口最后一根」随调用区间漂移基准。

// dailyBarsBatch 一次批量取多码日线（M13-T01 W2 留账：替代按代码 HTTP conc 8
// 的读放大）。窗口/复权口径见 rebaseDailyBars；按 batchSymbols
// 分包，窗口内无行的码在返回 map 中缺席（缺席即缺数），任一包非 2xx 整体报错、
// 不降级逐码重试（缺代码候选集静默放行会让漏斗的分不再是全集可比的分）。
func (m *marketClient) dailyBarsBatch(ctx context.Context, codes []string, day time.Time) (map[string][]rules.Bar, error) {
	out := make(map[string][]rules.Bar, len(codes))
	if len(codes) == 0 {
		return out, nil
	}
	start := day.AddDate(0, 0, -historyDays).Format("2006-01-02")
	end := day.AddDate(0, 0, -1).Format("2006-01-02")
	for lo := 0; lo < len(codes); lo += batchSymbols {
		chunk := codes[lo:min(lo+batchSymbols, len(codes))]
		res, err := m.barsBatch(ctx, chunk, start, end, maxBarsPerSymbol)
		if err != nil {
			return nil, err
		}
		for sym, rows := range res {
			bars, err := rebaseDailyBars(sym, rows)
			if err != nil {
				return nil, err
			}
			if len(bars) > 0 {
				out[sym] = bars
			}
		}
	}
	return out, nil
}

// rebaseDailyBars 截尾 keepBars 后以末根有效因子为基准换算前复权；因子<=0 的行
// k=1（缺因子不编数）。时间戳兼容 RFC3339 与纯日期——market 端 1d 按日串下发。
func rebaseDailyBars(symbol string, rows []*marketv1.Bar) ([]rules.Bar, error) {
	if len(rows) > keepBars {
		rows = rows[len(rows)-keepBars:]
	}
	base := 0.0
	if n := len(rows); n > 0 {
		base = rows[n-1].GetAdjFactor()
	}
	if base <= 0 {
		base = 1
	}
	out := make([]rules.Bar, 0, len(rows))
	for _, r := range rows {
		t, terr := parseBarTime(r.GetTime())
		if terr != nil {
			return nil, fmt.Errorf("market bars %s time %q: %w", symbol, r.GetTime(), terr)
		}
		k := 1.0
		if r.GetAdjFactor() > 0 {
			k = r.GetAdjFactor() / base
		}
		out = append(out, rules.Bar{
			Time: t, Open: r.GetOpen() * k, High: r.GetHigh() * k, Low: r.GetLow() * k, Close: r.GetClose() * k,
			Volume: r.GetVolume(), Amount: r.GetAmount(), Adj: k,
		})
	}
	return out, nil
}

// parseBarTime 试行 RFC3339，回落上海时区纯日期（market 端 freq=1d 的发稿口径）。
func parseBarTime(s string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	return time.ParseInLocation("2006-01-02", s, tradecal.Shanghai())
}

// closesRaw 取 [from-200d, to] 日线原始价与复权因子。多取的窗口只为找到
// from 之前最后一根因子（折算基准，与原 DailyCloses 口径一致；停牌跨长假
// 也能覆盖）；消费方按自己的 [from, to] 区间过滤结果。
func (m *marketClient) closesRaw(ctx context.Context, symbol string, from, to time.Time) ([]*marketv1.Bar, error) {
	start := dayStart(from).AddDate(0, 0, -200).Format("2006-01-02")
	end := dayStart(to).Format("2006-01-02")
	return m.barsRaw(ctx, symbol, start, end, maxBarsPerSymbol)
}

func (m *marketClient) barsRaw(ctx context.Context, symbol, start, end string, limit int) ([]*marketv1.Bar, error) {
	if m == nil || m.addr == "" {
		return nil, errNoMarketAddr
	}
	q := url.Values{
		"symbol": {symbol},
		"freq":   {"1d"},
		"start":  {start},
		"end":    {end},
		"adjust": {marketv1.Adjust_NONE.String()},
		"limit":  {fmt.Sprint(limit)},
	}
	var reply marketv1.GetBarsReply
	status, err := m.doGet(ctx, "/v1/market/bars", q, &reply)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("market bars %s http %d", symbol, status)
	}
	return reply.GetBars(), nil
}

// barsBatch 批量日线 POST（H5 /v1/market/bars-batch）。adjust=NONE 拿回原始价与
// 复权因子（客户端统一在 rebaseDailyBars 换算）；非 2xx 整体错误，调用方自行分包。
func (m *marketClient) barsBatch(ctx context.Context, symbols []string, start, end string, limit int) (map[string][]*marketv1.Bar, error) {
	if m == nil || m.addr == "" {
		return nil, errNoMarketAddr
	}
	reqMsg := &marketv1.GetBarsBatchRequest{
		Symbols: symbols, Start: start, End: end,
		Adjust: marketv1.Adjust_NONE, Limit: int32(limit),
	}
	var reply marketv1.GetBarsBatchReply
	status, err := m.doPost(ctx, "/v1/market/bars-batch", reqMsg, &reply)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("market bars-batch http %d", status)
	}
	out := make(map[string][]*marketv1.Bar, len(reply.GetResults()))
	for _, sb := range reply.GetResults() {
		out[sb.GetSymbol()] = sb.GetBars()
	}
	return out, nil
}

// doGet 发 GET，200 时按 protojson 解码；非 2xx（含 404 无截面）只回状态码不解码。
func (m *marketClient) doGet(ctx context.Context, path string, query url.Values, out proto.Message) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, m.addr+path+"?"+query.Encode(), nil)
	if err != nil {
		return 0, err
	}
	resp, err := m.http.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	raw, err := readReply(resp.Body)
	if err != nil {
		return 0, err
	}
	if resp.StatusCode != http.StatusOK {
		return resp.StatusCode, nil
	}
	if err := protojson.Unmarshal(raw, out); err != nil {
		return resp.StatusCode, fmt.Errorf("market %s decode: %w", path, err)
	}
	return resp.StatusCode, nil
}

// readReply 读完应答体。超过上限显式报错，不把截断的 JSON 交给解码器。
func readReply(r io.Reader) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(r, maxReplyBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxReplyBytes {
		return nil, fmt.Errorf("market reply exceeds %d MiB", maxReplyBytes>>20)
	}
	return raw, nil
}

// doPost 发 protojson POST，语义同 doGet（200 解码，非 2xx 只回状态码）。
// 批量端把 symbols 放 body，避免 GET query 过长被代理截断。
func (m *marketClient) doPost(ctx context.Context, path string, in, out proto.Message) (int, error) {
	body, err := protojson.Marshal(in)
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.addr+path, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := m.http.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	raw, err := readReply(resp.Body)
	if err != nil {
		return 0, err
	}
	if resp.StatusCode != http.StatusOK {
		return resp.StatusCode, nil
	}
	if err := protojson.Unmarshal(raw, out); err != nil {
		return resp.StatusCode, fmt.Errorf("market %s decode: %w", path, err)
	}
	return resp.StatusCode, nil
}
