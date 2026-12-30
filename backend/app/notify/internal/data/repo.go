package data

import (
	"context"
	"errors"
	"strings"
	"time"

	"server/app/notify/internal/biz"
	"server/ent"
	"server/ent/notifymessage"

	entsql "entgo.io/ent/dialect/sql"
	"github.com/go-kratos/kratos/v2/log"
	"github.com/jackc/pgx/v5/pgconn"
)

// Repo 读写 notify_message。
type Repo struct {
	db  *ent.Client
	log *log.Helper
}

func NewRepo(db *ent.Client, logger log.Logger) *Repo {
	return &Repo{db: db, log: log.NewHelper(log.With(logger, "module", "notify/data"))}
}

func (r *Repo) Insert(ctx context.Context, msg biz.Message) (biz.Message, bool, error) {
	fields := msg.Fields
	if fields == nil {
		fields = map[string]string{}
	}
	row, err := r.db.NotifyMessage.Create().
		SetEventID(msg.EventID).
		SetTraceID(msg.TraceID).
		SetSource(msg.Source).
		SetSubject(msg.Subject).
		SetCategory(msg.Category).
		SetPriority(msg.Priority).
		SetTitle(msg.Title).
		SetBody(msg.Body).
		SetFields(fields).
		SetDedupKey(msg.DedupKey).
		SetStatus(biz.StatusPending).
		SetCreatedAt(nonZero(msg.CreatedAt)).
		Save(ctx)
	if isUnique(err) {
		old, gerr := r.db.NotifyMessage.Query().Where(notifymessage.EventIDEQ(msg.EventID)).Only(ctx)
		if gerr != nil {
			return biz.Message{}, false, gerr
		}
		return toBiz(old), true, nil
	}
	if err != nil {
		return biz.Message{}, false, err
	}
	return toBiz(row), false, nil
}

func (r *Repo) Recent(ctx context.Context, key string, since time.Time, excludeID int) (*biz.Message, error) {
	row, err := r.db.NotifyMessage.Query().
		Where(
			notifymessage.DedupKeyEQ(key),
			notifymessage.IDNEQ(excludeID),
			notifymessage.StatusIn(biz.StatusSent, biz.StatusPartial, biz.StatusHeld, biz.StatusPending),
			notifymessage.CreatedAtGTE(since),
		).
		Order(notifymessage.ByCreatedAt(entsql.OrderDesc()), notifymessage.ByID(entsql.OrderDesc())).
		First(ctx)
	if ent.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := toBiz(row)
	return &out, nil
}

func (r *Repo) MarkMerged(ctx context.Context, id, anchorID int, latest biz.Message) error {
	tx, err := r.db.Tx(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := tx.NotifyMessage.UpdateOneID(id).
		SetStatus(biz.StatusMerged).
		SetMergedInto(anchorID).
		Exec(ctx); err != nil {
		return err
	}
	anchor, err := tx.NotifyMessage.Get(ctx, anchorID)
	if err != nil {
		return err
	}
	u := tx.NotifyMessage.UpdateOneID(anchorID).AddMergeCount(1)
	if anchor.Status == biz.StatusHeld || anchor.Status == biz.StatusPending {
		fields := latest.Fields
		if fields == nil {
			fields = map[string]string{}
		}
		u.SetTitle(latest.Title).SetBody(latest.Body).SetFields(fields)
	}
	if err := u.Exec(ctx); err != nil {
		return err
	}
	return tx.Commit()
}

func (r *Repo) MarkHeld(ctx context.Context, id int) error {
	return r.db.NotifyMessage.UpdateOneID(id).SetStatus(biz.StatusHeld).Exec(ctx)
}

func (r *Repo) SaveDelivery(ctx context.Context, msg biz.Message) error {
	u := r.db.NotifyMessage.UpdateOneID(msg.ID).
		SetStatus(msg.Status).
		SetRendered(msg.Rendered).
		SetDesktopStatus(msg.DesktopStatus).
		SetDesktopAttempts(msg.DesktopAttempts).
		SetDesktopError(msg.DesktopError).
		SetFeishuStatus(msg.FeishuStatus).
		SetFeishuAttempts(msg.FeishuAttempts).
		SetFeishuError(msg.FeishuError)
	if !msg.SentAt.IsZero() {
		u.SetSentAt(msg.SentAt)
	}
	return u.Exec(ctx)
}

func (r *Repo) Get(ctx context.Context, id int) (biz.Message, error) {
	row, err := r.db.NotifyMessage.Get(ctx, id)
	if ent.IsNotFound(err) {
		return biz.Message{}, biz.ErrNotFound
	}
	if err != nil {
		return biz.Message{}, err
	}
	return toBiz(row), nil
}

func (r *Repo) List(ctx context.Context, limit int) ([]biz.Message, error) {
	rows, err := r.db.NotifyMessage.Query().
		Order(notifymessage.ByID(entsql.OrderDesc())).
		Limit(limit).
		All(ctx)
	if err != nil {
		return nil, err
	}
	return toBizList(rows), nil
}

func (r *Repo) ListStatus(ctx context.Context, status string) ([]biz.Message, error) {
	rows, err := r.db.NotifyMessage.Query().
		Where(notifymessage.StatusEQ(status)).
		Order(notifymessage.ByID()).
		Limit(500).
		All(ctx)
	if err != nil {
		return nil, err
	}
	return toBizList(rows), nil
}

// ListUndelivered 供后台补投：只看最近一段时间，避免陈年失败记录占满额度。
func (r *Repo) ListUndelivered(ctx context.Context, since time.Time, limit int) ([]biz.Message, error) {
	rows, err := r.db.NotifyMessage.Query().
		Where(
			notifymessage.Or(
				notifymessage.And(notifymessage.StatusIn(biz.StatusFailed, biz.StatusPartial), notifymessage.CreatedAtGTE(since)),
				notifymessage.And(notifymessage.CategoryEQ("digest"), notifymessage.StatusIn(biz.StatusPending, biz.StatusFailed, biz.StatusPartial))),
		).
		Order(notifymessage.ByID(entsql.OrderDesc())).
		Limit(limit).
		All(ctx)
	if err != nil {
		return nil, err
	}
	return toBizList(rows), nil
}

// MarkRead 逐条已读回写：只对 read_at 仍为 NULL 的行落时刻，重复回写不覆盖首读时刻，
// 返回实际翻转的行数（含不存在的 id 时不另计）。
func (r *Repo) MarkRead(ctx context.Context, ids []int64, at time.Time) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	rows := make([]int, 0, len(ids))
	for _, id := range ids {
		rows = append(rows, int(id))
	}
	n, err := r.db.NotifyMessage.Update().
		Where(notifymessage.IDIn(rows...), notifymessage.ReadAtIsNil()).
		SetReadAt(at).
		Save(ctx)
	if err != nil {
		return 0, err
	}
	return int64(n), nil
}

func toBizList(rows []*ent.NotifyMessage) []biz.Message {
	out := make([]biz.Message, 0, len(rows))
	for _, row := range rows {
		out = append(out, toBiz(row))
	}
	return out
}

func toBiz(row *ent.NotifyMessage) biz.Message {
	msg := biz.Message{
		ID: row.ID, EventID: row.EventID, TraceID: row.TraceID, Source: row.Source, Subject: row.Subject,
		Category: row.Category, Priority: row.Priority, Title: row.Title, Body: row.Body, Fields: row.Fields,
		DedupKey: row.DedupKey, MergeCount: row.MergeCount, Status: row.Status, Rendered: row.Rendered,
		DesktopStatus: row.DesktopStatus, DesktopAttempts: row.DesktopAttempts, DesktopError: row.DesktopError,
		FeishuStatus: row.FeishuStatus, FeishuAttempts: row.FeishuAttempts, FeishuError: row.FeishuError,
		CreatedAt: row.CreatedAt,
	}
	if row.MergedInto != nil {
		msg.MergedInto = *row.MergedInto
	}
	if row.SentAt != nil {
		msg.SentAt = *row.SentAt
	}
	if row.ReadAt != nil {
		msg.ReadAt = *row.ReadAt
	}
	if msg.Fields == nil {
		msg.Fields = map[string]string{}
	}
	return msg
}

// isUnique 识别 event_id 冲突。本机 PostgreSQL 的报错是中文，ent 只匹配英文 "violates unique constraint"。
func isUnique(err error) bool {
	if err == nil {
		return false
	}
	if ent.IsConstraintError(err) {
		return true
	}
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return true
	}
	msg := err.Error()
	return strings.Contains(msg, "SQLSTATE 23505") || strings.Contains(msg, "violates unique constraint")
}

func nonZero(t time.Time) time.Time {
	if t.IsZero() {
		return time.Now()
	}
	return t
}

func (r *Repo) QueueCount(ctx context.Context) (int, error) {
	return r.db.NotifyMessage.Query().Where(notifymessage.StatusEQ(biz.StatusQueued)).Count(ctx)
}
func (r *Repo) QueueWindow(ctx context.Context) ([]biz.Message, error) {
	q := r.db.NotifyMessage.Query().Where(notifymessage.StatusEQ(biz.StatusQueued))
	last, err := q.Clone().Order(ent.Desc(notifymessage.FieldID)).FirstID(ctx)
	if ent.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var rows []biz.Message
	for cursor := 0; cursor < last; {
		page, err := q.Clone().Where(notifymessage.IDGT(cursor), notifymessage.IDLTE(last)).Order(notifymessage.ByID()).Limit(500).All(ctx)
		if err != nil {
			return nil, err
		}
		if len(page) == 0 {
			break
		}
		rows = append(rows, toBizList(page)...)
		cursor = page[len(page)-1].ID
	}
	return rows, nil
}

// 汇总与明细归属同一事务。digested 仅表示已编入该批，送达以汇总行的渠道回执为准。
func (r *Repo) SealDigest(ctx context.Context, msg biz.Message, ids []int) (biz.Message, bool, error) {
	tx, err := r.db.Tx(ctx)
	if err != nil {
		return biz.Message{}, false, err
	}
	defer tx.Rollback()
	db := tx.Client()
	err = db.NotifyMessage.Create().SetEventID(msg.EventID).SetTraceID(msg.TraceID).SetSource(msg.Source).SetSubject(msg.Subject).SetCategory(msg.Category).SetPriority(msg.Priority).SetTitle(msg.Title).SetBody(msg.Body).SetFields(msg.Fields).SetDedupKey(msg.DedupKey).SetStatus(biz.StatusPending).SetCreatedAt(nonZero(msg.CreatedAt)).Exec(ctx)
	if isUnique(err) {
		return biz.Message{}, true, nil
	}
	if err != nil {
		return biz.Message{}, false, err
	}
	row, err := db.NotifyMessage.Query().Where(notifymessage.EventIDEQ(msg.EventID)).Only(ctx)
	if err != nil {
		return biz.Message{}, false, err
	}
	for len(ids) > 0 {
		n := min(500, len(ids))
		changed, err := db.NotifyMessage.Update().Where(notifymessage.IDIn(ids[:n]...), notifymessage.StatusEQ(biz.StatusQueued)).SetStatus(biz.StatusDigested).SetMergedInto(row.ID).Save(ctx)
		if err != nil {
			return biz.Message{}, false, err
		}
		if changed != n {
			return biz.Message{}, false, errors.New("汇总队列已变化，请重新读取")
		}
		ids = ids[n:]
	}
	return toBiz(row), false, tx.Commit()
}
