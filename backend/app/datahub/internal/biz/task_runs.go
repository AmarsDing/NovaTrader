package biz

import (
	"context"
	"errors"
	"time"
)

// TaskRunRow 是一条调度执行记录（task_run 表，只读）。
type TaskRunRow struct {
	TaskName   string
	Slot       time.Time
	Attempt    int
	Status     string
	StartedAt  time.Time
	FinishedAt *time.Time
	Error      string
}

// TaskRunReader 读调度执行记录。data.Repo 实现；没有实现时返回 ErrUnsupported。
type TaskRunReader interface {
	ListTaskRuns(ctx context.Context, from, to time.Time, prefix string) ([]TaskRunRow, error)
}

// TaskRuns 返回计划时刻落在 [day, day+1) 的执行记录（业务深度方案第二期 E-10 / N-08）。
func (c *Collector) TaskRuns(ctx context.Context, day time.Time, prefix string) ([]TaskRunRow, error) {
	r, ok := c.repo.(TaskRunReader)
	if !ok {
		return nil, errors.Join(ErrUnsupported, errors.New("当前存储不支持调度记录"))
	}
	return r.ListTaskRuns(ctx, day, day.Add(24*time.Hour), prefix)
}
