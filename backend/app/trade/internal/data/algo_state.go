package data

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"server/app/trade/internal/biz"
	"server/ent"
	"server/ent/tradetag"
)

// 算法母单状态沿用 trade_tag 内部命名空间（与 meta_order / meta_pos 同例），不新增表。
// note 上限 512 字节，超长状态按 rune 边界切成多行：键为 母单号|片序号。
const (
	metaAlgoBook  = "meta_algo"
	algoChunkSize = 500
)

func splitAlgoState(raw string) []string {
	var out []string
	for len(raw) > algoChunkSize {
		cut := algoChunkSize
		for cut > 0 && !utf8.RuneStart(raw[cut]) {
			cut--
		}
		out, raw = append(out, raw[:cut]), raw[cut:]
	}
	return append(out, raw)
}

func (r *Repo) SaveAlgoParent(ctx context.Context, parentID string, state []byte) error {
	tx, commit, rollback, err := r.transaction(ctx)
	if err != nil {
		return err
	}
	defer rollback()
	if _, err := tx.TradeTag.Delete().Where(tradetag.BookEQ(metaAlgoBook), tradetag.TripKeyHasPrefix(parentID+"|")).Exec(ctx); err != nil {
		return err
	}
	for i, part := range splitAlgoState(string(state)) {
		if err := tx.TradeTag.Create().SetBook(metaAlgoBook).SetTripKey(fmt.Sprintf("%s|%02d", parentID, i)).
			SetNote(part).SetOperator("trade/meta").SetUpdatedAt(time.Now()).Exec(ctx); err != nil {
			return err
		}
	}
	return commit()
}

// ListAlgoParents 返回近 7 天有更新的母单；更早的已不可能仍有当日有效的子单。
func (r *Repo) ListAlgoParents(ctx context.Context) (map[string][]byte, error) {
	rows, err := r.clientFor(ctx).TradeTag.Query().
		Where(tradetag.BookEQ(metaAlgoBook), tradetag.UpdatedAtGTE(time.Now().AddDate(0, 0, -7))).
		Order(ent.Asc(tradetag.FieldTripKey)).All(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string][]byte{}
	for _, row := range rows {
		i := strings.LastIndex(row.TripKey, "|")
		if i <= 0 {
			continue
		}
		out[row.TripKey[:i]] = append(out[row.TripKey[:i]], row.Note...)
	}
	return out, nil
}

var _ biz.AlgoStateStore = (*Repo)(nil)
