package data

import (
	"context"
	"time"

	"server/app/datahub/internal/biz"
	"server/ent"
	"server/ent/sourcestatelog"
)

// 数据源状态变更历史（业务深度方案第二期 N-08），全部走 ent。

var _ biz.SourceHistoryReader = (*Repo)(nil)

// logStateChanges 把和上次记下的不同的状态追加进 source_state_log。第一次调用时按源补读最后一条记录；
// 从没记过的源写一行 from_state 为空的起点。
func (r *Repo) logStateChanges(ctx context.Context, rows []biz.Health) error {
	r.stateMu.Lock()
	defer r.stateMu.Unlock()
	if r.lastState == nil {
		r.lastState = map[string]string{}
		for _, h := range rows {
			last, err := r.client.SourceStateLog.Query().
				Where(sourcestatelog.DomainEQ(h.Domain), sourcestatelog.SourceEQ(h.Source)).
				Order(ent.Desc(sourcestatelog.FieldAt), ent.Desc(sourcestatelog.FieldID)).First(ctx)
			if ent.IsNotFound(err) {
				continue
			}
			if err != nil {
				r.lastState = nil
				return err
			}
			r.lastState[h.Domain+"|"+h.Source] = last.ToState
		}
	}
	now := time.Now()
	var bulk []*ent.SourceStateLogCreate
	for _, h := range rows {
		if h.State == "" {
			continue
		}
		k := h.Domain + "|" + h.Source
		prev, seen := r.lastState[k]
		if seen && prev == h.State {
			continue
		}
		bulk = append(bulk, r.client.SourceStateLog.Create().
			SetDomain(h.Domain).SetSource(h.Source).SetPriority(h.Priority).
			SetFromState(prev).SetToState(h.State).SetError(clipBytes(h.LastError, 512)).SetAt(now))
	}
	if len(bulk) == 0 {
		return nil
	}
	if err := r.client.SourceStateLog.CreateBulk(bulk...).Exec(ctx); err != nil {
		return err
	}
	for _, h := range rows {
		if h.State != "" {
			r.lastState[h.Domain+"|"+h.Source] = h.State
		}
	}
	return nil
}

// SourceStateHistory 读窗口前每个源最后一次变更，以及窗口内全部变更。
func (r *Repo) SourceStateHistory(ctx context.Context, from, to time.Time) (map[string]biz.StateChange, []biz.StateChange, error) {
	// 源只有几十个：先列出源，再各取一条走 (domain, source, at) 索引。流水只增不删，不能把历史整表读进来。
	var pairs []struct {
		Domain string `json:"domain"`
		Source string `json:"source"`
	}
	if err := r.client.SourceStateLog.Query().Where(sourcestatelog.AtLT(from)).
		GroupBy(sourcestatelog.FieldDomain, sourcestatelog.FieldSource).Scan(ctx, &pairs); err != nil {
		return nil, nil, err
	}
	before := make(map[string]biz.StateChange, len(pairs))
	for _, p := range pairs {
		row, err := r.client.SourceStateLog.Query().
			Where(sourcestatelog.DomainEQ(p.Domain), sourcestatelog.SourceEQ(p.Source), sourcestatelog.AtLT(from)).
			Order(ent.Desc(sourcestatelog.FieldAt), ent.Desc(sourcestatelog.FieldID)).First(ctx)
		if err != nil {
			return nil, nil, err
		}
		before[p.Domain+"|"+p.Source] = stateChangeFrom(row)
	}
	rows, err := r.client.SourceStateLog.Query().Where(sourcestatelog.AtGTE(from), sourcestatelog.AtLTE(to)).
		Order(ent.Asc(sourcestatelog.FieldDomain), ent.Asc(sourcestatelog.FieldSource), ent.Asc(sourcestatelog.FieldAt), ent.Asc(sourcestatelog.FieldID)).
		All(ctx)
	if err != nil {
		return nil, nil, err
	}
	changes := make([]biz.StateChange, 0, len(rows))
	for _, row := range rows {
		changes = append(changes, stateChangeFrom(row))
	}
	return before, changes, nil
}

func stateChangeFrom(row *ent.SourceStateLog) biz.StateChange {
	return biz.StateChange{
		Domain: row.Domain, Source: row.Source, Priority: row.Priority,
		From: row.FromState, To: row.ToState, Error: row.Error, At: row.At,
	}
}

// clipBytes 按字节截断且不切断多字节字符（ent 的 MaxLen 按字节校验）。
func clipBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && !utf8RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

func utf8RuneStart(b byte) bool { return b&0xC0 != 0x80 }
