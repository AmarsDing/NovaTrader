package data

import (
	"context"
	"time"

	"server/app/datahub/internal/biz"
	"server/ent"
	"server/ent/taskrun"
)

var _ biz.TaskRunReader = (*Repo)(nil)

// ListTaskRuns 读 task_run（全部走 ent）。错误文本截断到 300 字。
func (r *Repo) ListTaskRuns(ctx context.Context, from, to time.Time, prefix string) ([]biz.TaskRunRow, error) {
	q := r.client.TaskRun.Query().Where(taskrun.SlotGTE(from), taskrun.SlotLT(to))
	if prefix != "" {
		q = q.Where(taskrun.TaskNameHasPrefix(prefix))
	}
	rows, err := q.Order(ent.Asc(taskrun.FieldSlot), ent.Asc(taskrun.FieldTaskName), ent.Asc(taskrun.FieldAttempt)).Limit(2000).All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]biz.TaskRunRow, 0, len(rows))
	for _, row := range rows {
		msg := ""
		if row.Error != nil {
			msg = *row.Error
			if r := []rune(msg); len(r) > 300 {
				msg = string(r[:300])
			}
		}
		out = append(out, biz.TaskRunRow{
			TaskName: row.TaskName, Slot: row.Slot, Attempt: row.Attempt, Status: row.Status,
			StartedAt: row.StartedAt, FinishedAt: row.FinishedAt, Error: msg,
		})
	}
	return out, nil
}
