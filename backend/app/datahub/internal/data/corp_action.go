package data

import (
	"context"
	"net/http"
	"sort"
	"time"

	"server/app/datahub/internal/biz"
	"server/ent/corporateaction"
	"server/ent/position"
)

var (
	_ biz.CorpActionRepo   = (*Repo)(nil)
	_ biz.CorpActionSource = (*TdxTCP)(nil)
)

// HeldSymbols 返回模拟盘和实盘当前持有的股票，去重。
func (r *Repo) HeldSymbols(ctx context.Context) ([]string, error) {
	out, err := r.client.Position.Query().Where(position.QuantityGT(0)).Unique(true).Select(position.FieldSymbol).Strings(ctx)
	sort.Strings(out)
	return out, err
}

// SaveCorpActions 写入除权方案；同一股票同一除权日以最近一次为准（交易账本按除权日只入账一次，不受更正影响）。
func (r *Repo) SaveCorpActions(ctx context.Context, items []biz.CorpAction, source string) error {
	for _, it := range items {
		if err := r.client.CorporateAction.Create().SetSymbol(it.Symbol).SetExDate(it.ExDate).
			SetCashPerShare(it.Cash).SetBonusPerShare(it.Bonus).SetRightsPerShare(it.Rights).SetRightsPrice(it.RightsPrice).
			SetPrevClose(it.PrevClose).SetSource(source).
			OnConflictColumns(corporateaction.FieldSymbol, corporateaction.FieldExDate).UpdateNewValues().Exec(ctx); err != nil {
			return err
		}
	}
	return nil
}

// CorpActions 取区间内的分红送配明细。
func (s *TdxTCP) CorpActions(ctx context.Context, from, to time.Time, symbols []string) ([]biz.CorpAction, []string, error) {
	var items []biz.CorpAction
	var skipped []string
	for i := 0; i < len(symbols); i += tcpBatch {
		var out struct {
			Items []struct {
				Symbol      string  `json:"symbol"`
				Date        string  `json:"date"`
				Cash        float64 `json:"cash"`
				Bonus       float64 `json:"bonus"`
				Rights      float64 `json:"rights"`
				RightsPrice float64 `json:"rights_price"`
				PrevClose   float64 `json:"prev_close"`
			} `json:"items"`
			Skipped []string `json:"skipped"`
		}
		part := symbols[i:min(i+tcpBatch, len(symbols))]
		if err := s.call(ctx, http.MethodPost, "/tcp/corp_actions", map[string]any{"from": ymd(from), "to": ymd(to), "symbols": part}, &out); err != nil {
			return nil, nil, err
		}
		skipped = append(skipped, out.Skipped...)
		for _, x := range out.Items {
			if _, err := time.Parse("2006-01-02", x.Date); err != nil || x.PrevClose <= 0 || x.Cash < 0 || x.Bonus < 0 || x.Rights < 0 {
				skipped = append(skipped, x.Symbol)
				continue
			}
			items = append(items, biz.CorpAction{Symbol: x.Symbol, ExDate: x.Date, Cash: x.Cash, Bonus: x.Bonus, Rights: x.Rights, RightsPrice: x.RightsPrice, PrevClose: x.PrevClose})
		}
	}
	return items, skipped, nil
}
