package data

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"

	"server/app/trade/internal/biz"
	"server/ent"
	"server/ent/eventdisposition"
	"server/ent/tradefill"
)

// M13-T04 实盘回报归并的持久端口（沿用决策 2/9：所有读写走 ent，禁裸 SQL）。

// fillExecKey 把成交编号落成全局唯一的存储键。柜台成交编号只在交易所当日内唯一，
// 而表上的唯一索引是 (book, exec_id)：直接存原编号，跨市场或隔日同号的真实成交会被
// DoNothing 静默丢弃。前缀带委托号即唯一；超过列宽时改用摘要。
func fillExecKey(clientOrderID, execID string) string {
	key := clientOrderID + "|" + execID
	if len(key) > 96 {
		sum := sha256.Sum256([]byte(key))
		key = "sha256|" + hex.EncodeToString(sum[:])
	}
	return key
}

// fillExecFrom 还原对外展示的成交编号；升级前落库的裸编号原样返回。
func fillExecFrom(clientOrderID, stored string) string {
	return strings.TrimPrefix(stored, clientOrderID+"|")
}

// ListOrderFills 按委托读取全部成交（按入账先后）。
func (r *Repo) ListOrderFills(ctx context.Context, clientOrderID string) ([]biz.Fill, error) {
	rows, err := r.clientFor(ctx).TradeFill.Query().
		Where(tradefill.ClientOrderIDEQ(clientOrderID)).Order(ent.Asc(tradefill.FieldID)).All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]biz.Fill, 0, len(rows))
	for _, row := range rows {
		out = append(out, fillFrom(row))
	}
	return out, nil
}

// HasFillExec 按（委托, 成交编号）判重——正常重放走这里；PG 唯一索引只兜并发与
// 修复脚本漏判（见 Commit 内 TradeFill upsert 的 DoNothing 条款）。同时认升级前的裸编号行。
func (r *Repo) HasFillExec(ctx context.Context, book, clientOrderID, execID string) (bool, error) {
	n, err := r.clientFor(ctx).TradeFill.Query().
		Where(tradefill.BookEQ(book), tradefill.ClientOrderIDEQ(clientOrderID),
			tradefill.ExecIDIn(fillExecKey(clientOrderID, execID), execID)).
		Limit(1).Count(ctx)
	return n > 0, err
}

// RecordDisposition 写 event_disposition 人工处置留痕：同 (event_id, action)
// 去重（created=false 表示此前已留痕）——账本事务内串行，归并轮询重启/重放
// 不会产生第二份留痕与第二条告警。留痕只标注、不回改已投事件（N2-02 纪律）。
func (r *Repo) RecordDisposition(ctx context.Context, d biz.Disposition) (bool, error) {
	existing, err := r.clientFor(ctx).EventDisposition.Query().
		Where(eventdisposition.EventIDEQ(clipBytes(d.EventID, 128)), eventdisposition.ActionEQ(d.Action)).
		Limit(1).Count(ctx)
	if err != nil || existing > 0 {
		return false, err
	}
	_, err = r.clientFor(ctx).EventDisposition.Create().
		SetEventID(clipBytes(d.EventID, 128)).SetTraceID(d.TraceID).SetAction(d.Action).
		SetNote(clipBytes(d.Note, 280)).SetActor(d.Actor).
		Save(ctx)
	return err == nil, err
}

func (r *Repo) LookupFillExec(ctx context.Context, book, clientOrderID, execID string) (biz.Fill, bool, error) {
	row, err := r.clientFor(ctx).TradeFill.Query().Where(tradefill.BookEQ(book), tradefill.ClientOrderIDEQ(clientOrderID),
		tradefill.ExecIDIn(fillExecKey(clientOrderID, execID), execID)).Only(ctx)
	if ent.IsNotFound(err) {
		return biz.Fill{}, false, nil
	}
	if err != nil {
		return biz.Fill{}, false, err
	}
	return fillFrom(row), true, nil
}
