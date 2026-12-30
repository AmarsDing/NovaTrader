package data

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"
	"server/app/datahub/internal/biz"
	"server/pkg/ashare"
)

// Securities 以独立市场名录发现新股及复牌股，再逐批交叉核对同日行情。
// 不从 ActiveSymbols 反推名录，否则旧停牌标志会使复牌证券永远被排除。
func (s *Sina) Securities(ctx context.Context) ([]biz.Security, error) {
	now := time.Now().In(shanghaiLoc())
	names := map[string]string{}
	for i := 1; i <= 100; i++ {
		u := fmt.Sprintf("https://vip.stock.finance.sina.com.cn/quotes_service/api/json_v2.php/Market_Center.getHQNodeData?page=%d&num=80&sort=symbol&asc=1&node=hs_a&symbol=&_s_r_a=init", i)
		raw, err := s.hc.get(ctx, u)
		if err != nil {
			return nil, err
		}
		var rows []struct {
			Symbol string
			Name   string
		}
		if err := json.Unmarshal(raw, &rows); err != nil || rows == nil {
			return nil, fmt.Errorf("证券名录第 %d 页不可用", i)
		}
		for _, r := range rows {
			sym := fromLower(r.Symbol)
			if !ashare.IsAStock(sym) {
				continue
			}
			if _, dup := names[sym]; dup || strings.TrimSpace(r.Name) == "" {
				return nil, fmt.Errorf("证券名录跨页重复或缺名 %s", sym)
			}
			names[sym] = r.Name
		}
		if len(rows) < 80 {
			break
		}
		if i == 100 {
			return nil, fmt.Errorf("证券列表超过安全页数")
		}
	}
	if len(names) < 3000 {
		return nil, fmt.Errorf("证券名录截断 %d", len(names))
	}
	if s.all != nil {
		base, err := s.all(ctx)
		if err != nil {
			return nil, err
		}
		if len(names)*100 < len(base)*98 {
			return nil, fmt.Errorf("证券名录相对已知集合下降过多")
		}
		// 存托凭证可能不在 hs_a 中，不能静默丢弃仍在交易的品种。
		for _, sym := range base {
			if strings.HasPrefix(sym, "689") && strings.HasSuffix(sym, ".SH") {
				if _, ok := names[sym]; !ok {
					names[sym] = ""
				}
			}
		}
	}
	codes := make([]string, 0, len(names))
	for symbol := range names {
		code, ok := lowerCode(symbol)
		if !ok {
			return nil, fmt.Errorf("证券代码无效 %s", symbol)
		}
		codes = append(codes, code)
	}
	sort.Strings(codes)
	const part = 70
	batches := make([][]biz.Security, (len(codes)+part-1)/part)
	g, cctx := errgroup.WithContext(ctx)
	g.SetLimit(3)
	for i := 0; i < len(codes); i += part {
		if cctx.Err() != nil {
			break
		}
		block := codes[i:min(i+part, len(codes))]
		g.Go(func() error {
			raw, err := s.hc.get(cctx, "https://hq.sinajs.cn/list="+strings.Join(block, ","))
			if err != nil {
				return err
			}
			items, err := sinaSecurityBlock(gbk(raw), block, names, now, time.Now().In(shanghaiLoc()))
			if err != nil {
				return err
			}
			batches[i/part] = items
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}
	out := make([]biz.Security, 0, len(codes))
	for _, batch := range batches {
		out = append(out, batch...)
	}
	if len(out) != len(codes) {
		return nil, fmt.Errorf("名录核验未完成")
	}
	return out, nil
}

func sinaSecurityBlock(body string, codes []string, names map[string]string, day, now time.Time) ([]biz.Security, error) {
	expected := map[string]bool{}
	for _, code := range codes {
		expected[code] = true
	}
	out := make([]biz.Security, 0, len(codes))
	for _, line := range strings.Split(body, ";") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		id, rest, ok := strings.Cut(line, "=\"")
		code := strings.TrimPrefix(id, "var hq_str_")
		sym := fromLower(code)
		f := strings.Split(strings.TrimSuffix(rest, "\""), ",")
		if !ok || sym == "" || !expected[code] || len(f) < 33 || strings.TrimSpace(f[0]) == "" {
			return nil, fmt.Errorf("证券状态缺失或重复 %s", sym)
		}
		delete(expected, code)
		at, err := time.ParseInLocation("2006-01-02 15:04:05", f[30]+" "+f[31], shanghaiLoc())
		if err != nil || at.Format("2006-01-02") != day.Format("2006-01-02") || at.After(now.Add(time.Second)) || day.Format("2006-01-02") != now.Format("2006-01-02") {
			return nil, fmt.Errorf("证券状态时间无效 %s", sym)
		}
		vol, ve := strconv.ParseInt(f[8], 10, 64)
		a, ae := strconv.ParseFloat(f[9], 64)
		last, le := strconv.ParseFloat(f[3], 64)
		if ve != nil || ae != nil || le != nil || vol < 0 || a < 0 || last < 0 || math.IsNaN(a+last) || math.IsInf(a+last, 0) {
			return nil, fmt.Errorf("证券状态字段异常 %s", sym)
		}
		suspended := f[32] == "03"
		if suspended && (vol != 0 || a != 0) || !suspended && (f[32] != "00" || now.Hour() >= 10 && (vol <= 0 || a <= 0 || last <= 0)) {
			return nil, fmt.Errorf("证券状态不确定 %s", sym)
		}
		name := names[sym]
		if name == "" {
			name = f[0]
		}
		item := biz.Security{Symbol: sym, Name: name, Market: sym[len(sym)-2:], ST: isST(name) || isST(f[0]), Suspended: suspended}
		item.AvailableAt = &at
		item.Evidence = "sina:hs_a+hq:" + f[32]
		out = append(out, item)
	}
	if len(expected) > 0 {
		return nil, fmt.Errorf("证券回报缺少 %d 条", len(expected))
	}
	return out, nil
}

// ListingDatesKnown 避免用推测的首个采集日覆盖上市时间。
func (r *Repo) ListingDatesKnown(ctx context.Context) (map[string]bool, error) {
	rows, err := r.client.StockBasic.Query().Select("stock_code", "list_date").All(ctx)
	if err != nil {
		return nil, err
	}
	flags := make(map[string]bool, len(rows))
	for _, row := range rows {
		flags[row.StockCode] = row.ListDate != nil
	}
	return flags, nil
}
