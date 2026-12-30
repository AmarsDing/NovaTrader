package scheduler

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"github.com/jackc/pgx/v5/pgconn"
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

// Reserve 短事务串行化同一业务时点的检查和登记。网络操作不占用事务。
// 进程崩溃后仅在本次超时时间和收尾宽限耗尽后接管，旧实例不能覆盖新实例回执。
func (s EntStore) Reserve(ctx context.Context, name string, slot time.Time, attempt int, timeout time.Duration) (int, bool, error) {
	id, err := s.reserve(ctx, name, slot, attempt, timeout)
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == "40001" {
		return 0, false, nil
	}
	return id, id != 0 && err == nil, err
}
func (s EntStore) reserve(ctx context.Context, name string, slot time.Time, attempt int, timeout time.Duration) (int, error) {
	tx, err := s.Client.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	now := time.Now()
	last, err := tx.TaskRun.Query().Where(taskrun.TaskNameEQ(name), taskrun.SlotEQ(slot)).Order(ent.Desc(taskrun.FieldID)).First(ctx)
	if err != nil && !ent.IsNotFound(err) {
		return 0, err
	}
	if last != nil {
		switch last.Status {
		case "success", "partial", "degraded", "invalid":
			return 0, nil
		case "running":
			if now.Before(last.StartedAt.Add(timeout + time.Minute)) {
				return 0, nil
			}
			if err := tx.TaskRun.UpdateOneID(last.ID).SetStatus("failed").SetError("interrupted").SetFinishedAt(now).Exec(ctx); err != nil {
				return 0, err
			}
		case "failed":
			if attempt == 1 && last.FinishedAt != nil && now.Before(last.FinishedAt.Add(10*time.Minute)) {
				return 0, nil
			}
		}
	}
	row, err := tx.TaskRun.Create().SetTaskName(name).SetSlot(slot).SetAttempt(attempt).SetStatus("running").SetStartedAt(now).Save(ctx)
	if err != nil {
		return 0, err
	}
	return row.ID, tx.Commit()
}
func (s EntStore) Complete(ctx context.Context, id int, runErr error) error {
	u := s.Client.TaskRun.Update().Where(taskrun.IDEQ(id), taskrun.StatusEQ("running")).SetFinishedAt(time.Now())
	if runErr == nil {
		u.SetStatus("success").ClearError()
	} else {
		status := "failed"
		switch {
		case errors.Is(runErr, Partial):
			status = "partial"
		case errors.Is(runErr, Degraded):
			status = "degraded"
		case ent.IsValidationError(runErr):
			status = "invalid"
		}
		u.SetStatus(status).SetError(runErr.Error())
	}
	n, err := u.Save(ctx)
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("调度记录 %d 已被接管", id)
	}
	return nil
}
