package biz

import (
	"context"
	"fmt"
	"time"
)

// gapScanDays 是每次回看的交易日数。
const gapScanDays = 20

func gapMarker(domain string) string { return "gap:" + domain }

// ScanGaps 检查最近若干个已收盘交易日有没有整天或大面积缺数，缺的登记补数任务。
// 停机超过调度的 6 小时补跑窗口后，那几天原本不会再有任何任务去补。同一天同一域一昼夜只登记一次。
func (c *Collector) ScanGaps(ctx context.Context) (CollectSummary, error) {
	now := c.now()
	if year, missing := c.cal.NextYearMissing(now); missing {
		c.alertOnce(ctx, fmt.Sprintf("calendar:%d", year), "error", fmt.Sprintf("缺少 %d 年休市安排", year),
			"交易日历没有内置次年放假表，元旦起采集、信号、交易任务都会停摆，请按国务院办公厅通知更新 pkg/tradecal。")
	}
	recent, err := c.repo.ListBackfills(ctx, "", nil, now.Add(-24*time.Hour))
	if err != nil {
		return CollectSummary{}, err
	}
	submitted := map[string]bool{}
	for _, j := range recent {
		if j.RequestedBy == gapMarker(j.Domain) {
			submitted[j.Domain+j.Start.In(shanghai()).Format("20060102")] = true
		}
	}
	day, err := c.cal.LastClosedDay(now)
	if err != nil {
		return CollectSummary{}, err
	}
	// 东财只有当天的市值；没有能查历史的源时登记补数只会天天失败。
	basicHistory := false
	c.p.EachSource(func(name string, _ Source, enabled bool, _ SourceConfig) {
		basicHistory = basicHistory || name == SourceTushare && enabled
	})
	found := 0
	submit := func(domain string, day time.Time, why string) {
		key := domain + day.Format("20060102")
		if submitted[key] || !c.p.DomainEnabled(domain) {
			return
		}
		if covered, err := c.BackfillCovered(ctx, domain, day); err != nil || covered {
			return
		}
		if _, err := c.SubmitBackfill(ctx, BackfillJob{Domain: domain, Start: day, End: day, RequestedBy: gapMarker(domain)}); err != nil {
			c.log.Warnf("gap %s %s: %v", domain, day.Format("2006-01-02"), err)
			return
		}
		found++
		c.saveIssues(ctx, domain, "", day, []Issue{{Check: CheckCompleteness, Severity: "warn", Message: why + "，已登记补数"}})
	}
	for i := 0; i < gapScanDays; i++ {
		if ctx.Err() != nil {
			return CollectSummary{Rows: found}, ctx.Err()
		}
		expect, err := c.repo.ActiveSymbols(ctx, day)
		if err != nil {
			return CollectSummary{Rows: found}, err
		}
		if len(expect) > 0 { // 分母未知时不判缺口：没取到名单不等于缺行情
			got, err := c.repo.BarSymbols(ctx, day, "1d")
			if err != nil {
				return CollectSummary{Rows: found}, err
			}
			cov, _ := Completeness(got, expect)
			if v, ok := cov.Value(); ok && v < c.opt.CompletenessPartial {
				submit(DomainDailyBar, day, fmt.Sprintf("日线覆盖 %.1f%%", v*100))
			}
		}
		if n, err := c.repo.DomainRows(ctx, DomainLimitPool, day, day); err == nil && n == 0 {
			submit(DomainLimitPool, day, "涨跌停池整天无记录")
		}
		if basicHistory && len(expect) > 0 {
			if n, err := c.repo.DomainRows(ctx, DomainDailyBasic, day, day); err == nil && n == 0 {
				submit(DomainDailyBasic, day, "股本与市值整天无记录")
			}
		}
		if day, err = c.cal.PrevOpen(day); err != nil {
			break
		}
	}
	return CollectSummary{Rows: found, Message: fmt.Sprintf("登记补数 %d 项", found)}, nil
}
