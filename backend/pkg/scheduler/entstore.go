package scheduler

import (
	"context"
	"time"

	"server/ent"
	"server/ent/taskrun"
	"server/pkg/tradecal"
)

// EntStore 把执行记录写到 task_run。
type EntStore struct {
	Client *ent.Client
}

// NewEntStore 供 Wire 注入。core 依赖 Store，不直接拿 *ent.Client。
func NewEntStore(client *ent.Client) Store {
	return EntStore{Client: client}
}

func (s EntStore) SucceededOn(ctx context.Context, name string, day time.Time) (bool, error) {
	d := day.In(tradecal.Shanghai())
	start := time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, tradecal.Shanghai())
	n, err := s.Client.TaskRun.Query().Where(
		taskrun.TaskNameEQ(name),
		taskrun.StatusEQ("success"),
		taskrun.SlotGTE(start),
		taskrun.SlotLT(start.Add(24*time.Hour)),
	).Count(ctx)
	return n > 0, err
}

func (s EntStore) Start(ctx context.Context, name string, slot time.Time, attempt int) error {
	// 进程在任务执行中退出会留下 running 行。不收尾的话，重启后同一时刻同一次序出现两行 running，
	// Finish 认不出该更新哪一行，成功记不上，任务每 20 秒重跑一遍直到过了补跑窗口。
	if err := s.Client.TaskRun.Update().Where(
		taskrun.TaskNameEQ(name), taskrun.SlotEQ(slot), taskrun.StatusEQ("running"),
	).SetStatus("failed").SetError("interrupted").SetFinishedAt(time.Now()).Exec(ctx); err != nil {
		return err
	}
	return s.Client.TaskRun.Create().
		SetTaskName(name).
		SetSlot(slot).
		SetAttempt(attempt).
		SetStatus("running").
		Exec(ctx)
}

func (s EntStore) Finish(ctx context.Context, name string, slot time.Time, attempt int, runErr error) error {
	row, err := s.Client.TaskRun.Query().Where(
		taskrun.TaskNameEQ(name),
		taskrun.SlotEQ(slot),
		taskrun.AttemptEQ(attempt),
		taskrun.StatusEQ("running"),
	).Only(ctx)
	if err != nil {
		return err
	}
	upd := s.Client.TaskRun.UpdateOneID(row.ID).SetFinishedAt(time.Now())
	if runErr != nil {
		upd.SetStatus("failed").SetError(runErr.Error())
	} else {
		upd.SetStatus("success").ClearError()
	}
	return upd.Exec(ctx)
}
