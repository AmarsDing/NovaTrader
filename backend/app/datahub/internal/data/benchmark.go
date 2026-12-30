package data

import (
	"context"
	"database/sql"
	"fmt"
	"server/ent/datasetrecord"
	"server/pkg/backtest"
	"server/pkg/dataset"
	"server/pkg/tradecal"
	"time"
)

// CheckBenchmark 核查离线多源核验的沪深 300 日线。指数点位不能用股票的股均价规则。
// 回填无原始发布时间，保持 unknown。只追加可追溯的基准，不触发业务 outbox。
func (r *Repo) CheckBenchmark(ctx context.Context, bars []backtest.DayBar, apply bool) error {
	if len(bars) == 0 || len(bars) > 366 {
		return fmt.Errorf("基准区间无效")
	}
	tx, err := r.client.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable, ReadOnly: !apply})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	const domain, symbol, source = "benchmark", "000300.SH", "sina_tx_tdx"
	now := time.Now()
	for i, b := range bars {
		d := backtest.Day(b.Day)
		open, err := tradecal.Default.Open(d)
		if err != nil || !open || !d.Equal(b.Day) || d.Add(15*time.Hour+30*time.Minute).After(now) || b.Low <= 0 || b.High < max(b.Open, b.Close) || b.Low > min(b.Open, b.Close) || b.Volume <= 0 || b.Amount <= 0 || b.PreClose <= 0 || b.Adj != 1 {
			return fmt.Errorf("第%d行基准无效", i+1)
		}
		if i > 0 {
			prev := bars[i-1]
			if !prev.Day.Before(d) || prev.Close != b.PreClose || d.Sub(prev.Day) > 31*24*time.Hour {
				return fmt.Errorf("基准前收不连续 %s", d)
			}
			for t := prev.Day.AddDate(0, 0, 1); t.Before(d); t = t.AddDate(0, 0, 1) {
				if opened, e := tradecal.Default.Open(t); e != nil || opened {
					return fmt.Errorf("缺失交易日 %s", t)
				}
			}
		}
		event := d.Add(15 * time.Hour)
		a := dataset.Availability{Evidence: "historical:cross-checked;publication-unknown"}
		rec, err := dataset.NewRecord(domain, symbol, source, event, now, a, b)
		if err != nil {
			return err
		}
		old, err := tx.DatasetRecord.Query().Where(datasetrecord.DomainEQ(domain), datasetrecord.BusinessKeyEQ(symbol), datasetrecord.EventTimeEQ(event)).All(ctx)
		if err != nil {
			return err
		}
		if len(old) > 0 {
			if len(old) != 1 || old[0].RevisionHash != rec.RevisionHash {
				return fmt.Errorf("保留已有基准，需要核对 %s", d)
			}
			continue
		}
		if apply {
			if err := captureDataset(ctx, tx, domain, symbol, source, event, a, b); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}
