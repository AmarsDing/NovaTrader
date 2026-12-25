package core

import (
	"context"
	"errors"
	"time"

	"server/app/intel/internal/biz"
	"server/pkg/observe"
	"server/pkg/scheduler"
	"server/pkg/tradecal"
)

const (
	impactTick     = time.Minute
	overnightSpec  = "55 8 * * *"  // 外盘 08:20 采完，09:30 前必须冻结
	impactDayStart = "40 18 * * *" // 日线 16:00、板块与融资之后，留出对账补数时间
)

// newImpactScheduler 登记影响因子引擎的两个任务。预测只写库，不产生任何委托。
func (w *Worker) newImpactScheduler(store scheduler.Store) *scheduler.Scheduler {
	return scheduler.New(tradecal.Default, store,
		scheduler.Job{
			Name: "intel.impact_overnight", Spec: overnightSpec, TradingDayOnly: true, Timeout: 2 * time.Minute, Retry: 1, MaxDelay: 30 * time.Minute,
			Run: func(ctx context.Context) error {
				n, err := w.uc.RunImpactOvernight(ctx, time.Now())
				if err == nil {
					w.log.Infof("impact overnight: froze %d forecasts", n)
				}
				return err
			},
		},
		scheduler.Job{
			Name: "intel.impact_daily", Spec: impactDayStart, TradingDayOnly: true, Timeout: 30 * time.Minute, Retry: 0, MaxDelay: 5 * time.Hour,
			Run: func(ctx context.Context) error {
				rep, err := w.uc.RunImpactDaily(ctx, time.Now())
				if rep != nil {
					w.log.Infof("impact daily: returns=%d coefs=%d forecasts=%d settled=%d voided=%d failed=%v skipped=%v",
						rep.Returns, rep.Coefs, rep.Forecasts, rep.Settled, rep.Voided, rep.Failed, rep.Skipped)
				}
				return err
			},
		},
	)
}

func (w *Worker) tickImpact(ctx context.Context) {
	finish := observe.ForService("intel").Op("impact").Begin()
	err := w.impact.Tick(ctx, time.Now())
	observe.FinishError(finish, err)
	switch {
	case err == nil || ctx.Err() != nil:
	case errors.Is(err, biz.ErrNotReady):
		w.log.Infof("impact: %v，稍后重试", err)
	default:
		w.log.Errorf("impact jobs: %v", err)
	}
}
