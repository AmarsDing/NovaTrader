package service

import (
	"context"
	"time"

	v1 "server/api/datahub/v1"

	kerrors "github.com/go-kratos/kratos/v2/errors"
)

// ListTaskRuns 调度执行记录（业务深度方案第二期 E-10 / N-08）。
func (s *DatahubService) ListTaskRuns(ctx context.Context, req *v1.ListTaskRunsRequest) (*v1.ListTaskRunsReply, error) {
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		loc = time.FixedZone("CST", 8*3600)
	}
	day := time.Now().In(loc)
	day = time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, loc)
	if req.GetDate() != "" {
		d, err := time.ParseInLocation("2006-01-02", req.GetDate(), loc)
		if err != nil {
			return nil, kerrors.BadRequest("DATAHUB_INVALID", "日期格式应为 YYYY-MM-DD")
		}
		day = d
	}
	rows, err := s.c.TaskRuns(ctx, day, req.GetPrefix())
	if err != nil {
		return nil, mapErr(err)
	}
	out := &v1.ListTaskRunsReply{Date: day.Format("2006-01-02"), Runs: make([]*v1.TaskRun, 0, len(rows))}
	for _, r := range rows {
		run := &v1.TaskRun{
			TaskName: r.TaskName, Slot: r.Slot.Format(time.RFC3339), Attempt: int32(r.Attempt),
			Status: r.Status, StartedAt: r.StartedAt.Format(time.RFC3339), Error: r.Error,
		}
		if r.FinishedAt != nil {
			run.FinishedAt = r.FinishedAt.Format(time.RFC3339)
			ms := r.FinishedAt.Sub(r.StartedAt).Milliseconds()
			run.DurationMs = &ms
		}
		out.Runs = append(out.Runs, run)
	}
	return out, nil
}
