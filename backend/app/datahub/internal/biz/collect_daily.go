package biz

import (
	"context"
	"fmt"
	"math"
	"sort"
	"time"
)

// CollectSecurities 同步证券基础信息。
func (c *Collector) CollectSecurities(ctx context.Context, only string) (CollectSummary, error) {
	items, src, err := Run(ctx, c.p, DomainSecurity, RunOptions{Only: only, Budget: 3 * time.Minute},
		func(ctx context.Context, s Source) ([]Security, error) {
			return s.(SecuritySource).Securities(ctx)
		},
		func(v []Security) error {
			if len(v) < 3000 {
				return fmt.Errorf("证券列表只有 %d 只，少于 3000", len(v))
			}
			return nil
		})
	if err != nil {
		return CollectSummary{Domain: DomainSecurity}, err
	}
	day := dateOf(c.now())
	n, err := c.repo.UpsertSecurities(ctx, items, src, ready(DomainSecurity, day, len(items), src, false))
	if err == nil {
		c.expectMu.Lock()
		c.expected = nil
		c.expectMu.Unlock()
		// 更名史缺失时回测把历史 ST 全当成非 ST；取不到只告警，不影响当日名单。
		if err := c.collectNameChanges(ctx, day); err != nil && ctx.Err() == nil {
			c.log.Warnf("name history: %v", err)
			c.saveIssues(ctx, DomainSecurity, "", day, []Issue{{Check: CheckCompleteness, Severity: "warn", Message: "证券更名史未更新：" + err.Error()}})
		}
	}
	return CollectSummary{Domain: DomainSecurity, Source: src, Rows: n}, err
}

const nameCursor = "name_history"

// nameHistoryStart 早于股权分置改革，覆盖全部 ST 变更。
var nameHistoryStart = time.Date(2005, 1, 1, 0, 0, 0, 0, time.UTC)

// collectNameChanges 从上次水位续取更名记录，每次最多推进五年，首次运行分几天补齐全部历史。
func (c *Collector) collectNameChanges(ctx context.Context, today time.Time) error {
	from := dateOf(nameHistoryStart)
	if v, err := c.repo.Cursor(ctx, nameCursor); err != nil {
		return err
	} else if t, perr := time.ParseInLocation("2006-01-02", v, shanghai()); perr == nil {
		from = t
	}
	for i := 0; i < 5 && !from.After(today); i++ {
		to := from.AddDate(1, 0, -1)
		if to.After(today) {
			to = today
		}
		items, src, err := Run(ctx, c.p, DomainSecurity, RunOptions{Budget: time.Minute},
			func(ctx context.Context, s Source) ([]NameChange, error) {
				ns, ok := s.(NameHistorySource)
				if !ok {
					return nil, ErrUnsupported
				}
				return ns.NameChanges(ctx, from, to)
			}, nil)
		if err != nil {
			return err
		}
		if _, err := c.repo.UpsertNameChanges(ctx, items, src); err != nil {
			return err
		}
		// 水位停在本段最后一天：当天晚些时候公告的更名下次还能取到，重复写入是幂等的。
		if err := c.repo.SetCursor(ctx, nameCursor, to.Format("2006-01-02")); err != nil {
			return err
		}
		if !to.Before(today) {
			return nil
		}
		from = to
	}
	return nil
}

// CollectDailyBars 采某个交易日的日线。symbols 为空表示全市场。
func (c *Collector) CollectDailyBars(ctx context.Context, day time.Time, symbols []string, only string) (CollectSummary, error) {
	return c.collectBars(ctx, DomainDailyBar, "1d", day, symbols, only, barPart{last: true})
}

// minuteBatch 是全市场分钟线每批的股票数。整市场一天约 130 万根 1 分钟线，一次请求的 JSON 超过 200MB，
// 会撞上响应上限和单请求超时；本地文件与 7709 也都要求点名。
const minuteBatch = 200

// barPart 描述分批采集中的一批。
type barPart struct {
	last  bool // 最后一批，由它发完成事件
	prior int  // 之前各批已写入的行数
	bulk  bool // 全市场分钟线：不逐行留版本
}

// CollectMinuteBars 采某个交易日的 1 分钟和 5 分钟线。
func (c *Collector) CollectMinuteBars(ctx context.Context, day time.Time, symbols []string, only string) (CollectSummary, error) {
	total := CollectSummary{Domain: DomainMinuteBar}
	batches := [][]string{symbols}
	bulk := len(symbols) == 0
	if bulk {
		all, err := c.repo.ActiveSymbols(ctx, day)
		if err != nil {
			return total, err
		}
		if len(all) == 0 {
			return total, fmt.Errorf("分钟线：stock_basic 为空，先跑 security 采集")
		}
		sort.Strings(all)
		batches = batches[:0]
		for i := 0; i < len(all); i += minuteBatch {
			batches = append(batches, all[i:min(i+minuteBatch, len(all))])
		}
	}
	for _, freq := range []string{"1m", "5m"} {
		r, err := c.collectMinuteBatches(ctx, freq, day, batches, only, bulk)
		if err != nil {
			return total, fmt.Errorf("%s: %w", freq, err)
		}
		total.Rows += r.Rows
		total.Source = r.Source
		total.Stale = total.Stale || r.Stale
	}
	return total, nil
}

// collectMinuteBatches 逐批采集并落库。个别批失败不丢掉其余批，但会记问题并让任务失败重试（写入是幂等的）；
// 开头连续三批都失败说明没有可用源，立即返回，不把全市场挨个试一遍。
func (c *Collector) collectMinuteBatches(ctx context.Context, freq string, day time.Time, batches [][]string, only string, bulk bool) (CollectSummary, error) {
	total := CollectSummary{Domain: DomainMinuteBar}
	var firstErr error
	failed := 0
	for i, part := range batches {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		r, err := c.collectBars(ctx, DomainMinuteBar, freq, day, part, only,
			barPart{last: i == len(batches)-1 && failed == 0, prior: total.Rows, bulk: bulk})
		if err != nil {
			failed++
			if firstErr == nil {
				firstErr = err
			}
			if failed == i+1 && failed >= 3 {
				break
			}
			continue
		}
		total.Rows += r.Rows
		total.Source = r.Source
		total.Stale = total.Stale || r.Stale
	}
	if failed > 0 {
		return total, fmt.Errorf("%d/%d 批失败：%w", failed, len(batches), firstErr)
	}
	return total, nil
}

func (c *Collector) collectBars(ctx context.Context, domain, freq string, day time.Time, symbols []string, only string, part barPart) (CollectSummary, error) {
	day = dateOf(day)
	q := BarQuery{Freq: freq, Start: day, End: day, Expect: day, Symbols: symbols}
	var expect []string
	if len(symbols) == 0 {
		var err error
		if expect, err = c.repo.ActiveSymbols(ctx, day); err != nil {
			return CollectSummary{Domain: domain}, err
		}
	} else {
		expect = symbols
	}
	var issues []Issue
	var coverage float64 = 1
	batch, src, err := Run(ctx, c.p, domain, RunOptions{Only: only, Budget: 10 * time.Minute},
		func(ctx context.Context, s Source) (*BarBatch, error) {
			var b BarBatch
			var err error
			if freq == "1d" {
				b, err = s.(DailyBarSource).DailyBars(ctx, q)
			} else {
				b, err = s.(MinuteBarSource).MinuteBars(ctx, q)
			}
			return &b, err
		},
		func(b *BarBatch) error {
			if b.Stale && len(b.Bars) == 0 {
				return &StaleError{Reason: fmt.Sprintf("本地数据最后日期 %s，应为 %s，请在通达信终端做盘后数据下载", b.LastDate, b.Expect)}
			}
			clean, iss := CheckBars(domain, b.Bars, q, c.opt.MaxBarPct)
			b.Bars = clean
			issues = iss
			if len(b.Bars) == 0 {
				return fmt.Errorf("%s %s 没有 K 线", freq, day.Format("2006-01-02"))
			}
			if err := CheckUnits(b.Bars); err != nil {
				return err
			}
			got := distinctSymbols(b.Bars)
			if b.CoverageUnknown && len(symbols) == 0 {
				coverage = -1
				issues = append(issues, Issue{Check: CheckCompleteness, Severity: "warn", Message: "补源历史覆盖率未知：记录总数不是已上市/退市/停牌分母"})
				return nil
			}
			cov, _ := Completeness(got, expect)
			v, ok := cov.Value()
			if !ok {
				// 「没取到≠满分」：分母未知时放行（冷启动不能卡死），但必须显式可见。
				coverage = -1
				issues = append(issues, Issue{Check: CheckCompleteness, Severity: "warn",
					Message: "覆盖率无法判定：" + cov.String()})
				return nil
			}
			coverage = v
			if coverage < c.opt.CompletenessFail {
				return fmt.Errorf("%s 覆盖率 %.1f%%，低于 %.0f%%", freq, coverage*100, c.opt.CompletenessFail*100)
			}
			return nil
		})
	if err != nil {
		if reason, ok := staleReason(err); ok {
			c.saveIssues(ctx, domain, "", day, []Issue{{Check: CheckStale, Severity: "error", Message: reason}})
			c.alertOnce(ctx, domain+":"+day.Format("20060102"), "error", "数据不是最新："+domain, reason)
		}
		return CollectSummary{Domain: domain}, err
	}
	if coverage >= 0 && coverage < c.opt.CompletenessWarn {
		_, missing := Completeness(distinctSymbols(batch.Bars), expect)
		issues = append(issues, Issue{Check: CheckCompleteness, Severity: "warn",
			Message: fmt.Sprintf("%s 覆盖率 %.2f%%，缺 %d 只", freq, coverage*100, len(missing)),
			Detail:  map[string]any{"missing": head(missing, 50), "expect": len(expect)}})
	}
	if batch.Stale {
		issues = append(issues, Issue{Check: CheckStale, Severity: "error",
			Message: fmt.Sprintf("本地数据最后日期 %s，应为 %s；已入库的只有历史部分", batch.LastDate, batch.Expect)})
	}
	r := ready(domain, day, len(batch.Bars), src, batch.Stale)
	r.Prior, r.SkipVintage = part.prior, part.bulk
	if !part.last {
		r.Domain = "" // 中间批只落库不发事件，下游以最后一批的完成事件为准
	}
	if coverage >= 0 {
		r.Coverage = &coverage
		r.Partial = coverage < c.opt.CompletenessPartial
	}
	n, err := c.repo.UpsertBars(ctx, batch.Bars, src, r)
	c.saveIssues(ctx, domain, src, day, issues)
	if err != nil {
		return CollectSummary{Domain: domain, Source: src}, err
	}
	return CollectSummary{Domain: domain, Source: src, Rows: n, Stale: batch.Stale}, nil
}

// CollectAdjFactors 采某日的复权因子并更新当日日线。依赖日线已入库。
func (c *Collector) CollectAdjFactors(ctx context.Context, day time.Time, symbols []string, only string) (CollectSummary, error) {
	day = dateOf(day)
	if len(symbols) == 0 {
		var err error
		if symbols, err = c.repo.ActiveSymbols(ctx, day); err != nil {
			return CollectSummary{Domain: DomainAdjFactor}, err
		}
	}
	items, src, err := Run(ctx, c.p, DomainAdjFactor, RunOptions{Only: only, Budget: 20 * time.Minute},
		func(ctx context.Context, s Source) ([]AdjFactor, error) {
			return s.(AdjFactorSource).AdjFactors(ctx, day, symbols)
		},
		func(v []AdjFactor) error {
			if len(v) == 0 {
				return fmt.Errorf("复权因子为空")
			}
			for _, a := range v {
				v := a.Factor
				if a.Ratio != nil {
					v = *a.Ratio
				}
				if !(v > 0) || math.IsInf(v, 0) {
					return fmt.Errorf("%s 复权因子 %v 非正", a.Symbol, v)
				}
			}
			return nil
		})
	srcErr := err
	if srcErr != nil {
		if ctx.Err() != nil {
			return CollectSummary{Domain: DomainAdjFactor}, srcErr
		}
		items, src = nil, sourcePreClose // 所有源都失败时仍按前收接续，不让当天因子停在默认值 1
	}
	today, _, err := c.repo.DailyBars(ctx, day, symbols)
	if err != nil {
		return CollectSummary{Domain: DomainAdjFactor, Source: src}, err
	}
	want := make([]string, 0, len(today))
	for sym := range today {
		want = append(want, sym)
	}
	prev, err := c.repo.PrevAdjBases(ctx, day, want)
	if err != nil {
		return CollectSummary{Domain: DomainAdjFactor, Source: src}, err
	}
	resolved, issues, unresolved := resolveAdjFactors(day, items, prev, today)
	if srcErr != nil && len(resolved) == 0 {
		return CollectSummary{Domain: DomainAdjFactor}, srcErr
	}
	n, err := c.repo.UpdateAdjFactors(ctx, resolved, ready(DomainAdjFactor, day, len(resolved), src, false))
	c.saveIssues(ctx, DomainAdjFactor, src, day, issues)
	if err == nil && srcErr != nil && len(unresolved) > 0 {
		err = srcErr // 有股票连前收都没有，留给重试
	}
	return CollectSummary{Domain: DomainAdjFactor, Source: src, Rows: n}, err
}

// CollectLimitPool 采涨停、跌停、炸板池。盘中每 10 秒，收盘后再采一次定稿。
func (c *Collector) CollectLimitPool(ctx context.Context, day time.Time, only string) (CollectSummary, error) {
	day = dateOf(day)
	var issues []Issue
	items, src, err := Run(ctx, c.p, DomainLimitPool, RunOptions{Only: only},
		func(ctx context.Context, s Source) ([]LimitEntry, error) {
			return s.(LimitPoolSource).LimitPool(ctx, day)
		},
		func(v []LimitEntry) error {
			if err := nonEmpty[LimitEntry]("涨跌停池")(v); err != nil {
				return err
			}
			// 池型缺席按缺失记而非零（「没取到≠0」）：当日某池无条目可能是真实市况，
			// 也可能是源丢块，标注 partial 让下游自行降权，而不是原样冒充完整三池。
			present := map[string]bool{}
			for _, e := range v {
				present[e.Pool] = true
			}
			for _, p := range []string{PoolUp, PoolDown, PoolBroken} {
				if !present[p] {
					issues = append(issues, Issue{Check: CheckCompleteness, Severity: "warn",
						Message: p + " 池当日无条目：按未知记录，不冒充整池为零"})
				}
			}
			return nil
		})
	if err != nil {
		return CollectSummary{Domain: DomainLimitPool}, err
	}
	r := ready(DomainLimitPool, day, len(items), src, false)
	r.Partial = len(issues) > 0
	n, err := c.repo.UpsertLimitPool(ctx, day, items, src, r)
	c.saveIssues(ctx, DomainLimitPool, src, day, issues)
	return CollectSummary{Domain: DomainLimitPool, Source: src, Rows: n}, err
}

// CollectMoneyFlow 采盘后个股资金流向。
func (c *Collector) CollectMoneyFlow(ctx context.Context, day time.Time, only string) (CollectSummary, error) {
	day = dateOf(day)
	expect, err := c.repo.ActiveSymbols(ctx, day)
	if err != nil {
		return CollectSummary{Domain: DomainMoneyFlow}, err
	}
	var (
		coverage *float64
		issues   []Issue
	)
	items, src, err := Run(ctx, c.p, DomainMoneyFlow, RunOptions{Only: only, Budget: 3 * time.Minute},
		func(ctx context.Context, s Source) ([]MoneyFlow, error) {
			fs, ok := s.(MoneyFlowSource)
			if !ok {
				return nil, ErrUnsupported
			}
			return fs.MoneyFlows(ctx, day)
		},
		func(v []MoneyFlow) error {
			syms := make([]string, len(v))
			for i, m := range v {
				syms[i] = m.Symbol
			}
			coverage = nil
			issues = nil
			// 「没取到≠满分」：expect 分母为空时 Completeness 返回 Missing，此处放行
			// （无分母无从判定），但不会再被误读成覆盖率 100%。
			if cov, _ := Completeness(syms, expect); cov.IsOK() {
				if val, ok := cov.Value(); ok {
					coverage = &val
					if val < c.opt.CompletenessFail {
						return fmt.Errorf("资金流向覆盖率 %.1f%%", val*100)
					}
					if val < c.opt.CompletenessPartial {
						issues = append(issues, Issue{Check: CheckCompleteness, Severity: "warn",
							Message: fmt.Sprintf("资金流向覆盖 %.1f%%，按 partial 标记", val*100)})
					}
				}
			}
			return nil
		})
	if err != nil {
		return CollectSummary{Domain: DomainMoneyFlow}, err
	}
	r := ready(DomainMoneyFlow, day, len(items), src, false)
	r.Coverage = coverage
	r.Partial = coverage != nil && *coverage < c.opt.CompletenessPartial
	n, err := c.repo.UpsertMoneyFlows(ctx, day, items, src, r)
	c.saveIssues(ctx, DomainMoneyFlow, src, day, issues)
	return CollectSummary{Domain: DomainMoneyFlow, Source: src, Rows: n}, err
}

// CollectLhb 采龙虎榜席位。
func (c *Collector) CollectLhb(ctx context.Context, day time.Time, only string) (CollectSummary, error) {
	day = dateOf(day)
	items, src, err := Run(ctx, c.p, DomainLhb, RunOptions{Only: only, Budget: 2 * time.Minute},
		func(ctx context.Context, s Source) ([]LhbSeat, error) {
			return s.(LhbSource).LhbSeats(ctx, day)
		}, nonEmpty[LhbSeat]("龙虎榜"))
	if err != nil {
		return CollectSummary{Domain: DomainLhb}, err
	}
	n, err := c.repo.UpsertLhbSeats(ctx, day, items, ready(DomainLhb, day, len(items), src, false))
	return CollectSummary{Domain: DomainLhb, Source: src, Rows: n}, err
}

// CollectUnlock 滚动采 [day, day+90天] 窗口内的限售解禁计划。
// 不做非空校验：未来 90 天一张解禁都没有是合法结果，仓储层整窗替换保证推迟/取消的批次同步消失。
func (c *Collector) CollectUnlock(ctx context.Context, day time.Time, only string) (CollectSummary, error) {
	day = dateOf(day)
	to := day.AddDate(0, 0, 90)
	items, src, err := Run(ctx, c.p, DomainUnlock, RunOptions{Only: only, Budget: 2 * time.Minute},
		func(ctx context.Context, s Source) ([]UnlockPlan, error) {
			return s.(UnlockSource).UnlockPlans(ctx, day, to)
		}, nil)
	if err != nil {
		return CollectSummary{Domain: DomainUnlock}, err
	}
	n, err := c.repo.UpsertUnlockPlans(ctx, day, to, items, src, ready(DomainUnlock, day, len(items), src, false))
	return CollectSummary{Domain: DomainUnlock, Source: src, Rows: n}, err
}

// CollectBlockTrades 采某个交易日的大宗交易明细（东财 RPT_DATA_BLOCKTRADE，盘后披露）。
// 不做非空校验：当日零成交是合法结果（口径同 CollectUnlock）；过渡期 PIT 落 dataset_record。
func (c *Collector) CollectBlockTrades(ctx context.Context, day time.Time, only string) (CollectSummary, error) {
	day = dateOf(day)
	items, src, err := Run(ctx, c.p, DomainBlockTrade, RunOptions{Only: only, Budget: 2 * time.Minute},
		func(ctx context.Context, s Source) ([]BlockTrade, error) {
			return s.(BlockTradeSource).BlockTrades(ctx, day)
		}, nil)
	if err != nil {
		return CollectSummary{Domain: DomainBlockTrade}, err
	}
	n, err := c.repo.UpsertBlockTrades(ctx, day, items, src, ready(DomainBlockTrade, day, len(items), src, false))
	return CollectSummary{Domain: DomainBlockTrade, Source: src, Rows: n}, err
}

// CollectMargin 采融资融券。数据次日早上才有，调度在次交易日盘前抓上一交易日。
func (c *Collector) CollectMargin(ctx context.Context, day time.Time, only string) (CollectSummary, error) {
	day = dateOf(day)
	items, src, err := Run(ctx, c.p, DomainMargin, RunOptions{Only: only, Budget: 3 * time.Minute},
		func(ctx context.Context, s Source) ([]Margin, error) {
			return s.(MarginSource).Margins(ctx, day)
		},
		func(v []Margin) error {
			if len(v) < 1000 {
				return fmt.Errorf("两融明细只有 %d 只", len(v))
			}
			return nil
		})
	if err != nil {
		return CollectSummary{Domain: DomainMargin}, err
	}
	n, err := c.repo.UpsertMargins(ctx, day, items, src, ready(DomainMargin, day, len(items), src, false))
	return CollectSummary{Domain: DomainMargin, Source: src, Rows: n}, err
}

// CollectMarginMkt 采全市场两融汇总（交易所维度每交易日数行）。与个股明细同为
// T+1：次交易日盘前抓上一交易日。行数少是常态（SSE/SZSE/BSE），只查非空。
func (c *Collector) CollectMarginMkt(ctx context.Context, day time.Time, only string) (CollectSummary, error) {
	day = dateOf(day)
	items, src, err := Run(ctx, c.p, DomainMarginMkt, RunOptions{Only: only, Timeout: 3 * time.Minute},
		func(ctx context.Context, s Source) ([]MarginMkt, error) {
			return s.(MarginMktSource).MarginMkts(ctx, day)
		}, nonEmpty[MarginMkt]("全市场两融汇总"))
	if err != nil {
		return CollectSummary{Domain: DomainMarginMkt}, err
	}
	n, err := c.repo.UpsertMarginMkt(ctx, day, items, src, ready(DomainMarginMkt, day, len(items), src, false))
	return CollectSummary{Domain: DomainMarginMkt, Source: src, Rows: n}, err
}

// CollectHsgtTop10 采沪深股通十大成交股。
func (c *Collector) CollectHsgtTop10(ctx context.Context, day time.Time, only string) (CollectSummary, error) {
	day = dateOf(day)
	items, src, err := Run(ctx, c.p, DomainHsgtTop10, RunOptions{Only: only},
		func(ctx context.Context, s Source) ([]HsgtTop, error) {
			return s.(HsgtSource).HsgtTop10(ctx, day)
		}, nonEmpty[HsgtTop]("沪深股通十大成交股"))
	if err != nil {
		return CollectSummary{Domain: DomainHsgtTop10}, err
	}
	n, err := c.repo.UpsertHsgtTop10(ctx, day, items, src, ready(DomainHsgtTop10, day, len(items), src, false))
	return CollectSummary{Domain: DomainHsgtTop10, Source: src, Rows: n}, err
}

// CollectSectors 同步板块与成分。成分消失的记 out_date，新出现的记 in_date。
func (c *Collector) CollectSectors(ctx context.Context, only string) (CollectSummary, error) {
	// 东财板块成分逐板块请求（~500 个 × 3 类榜单）且客户端 QPS=2，源默认 60s 远不够：Budget
	// 放宽的是「整批 fetch」的期限（夜间实测约 15 分钟，作业上限 30 分钟）——D-05。
	// 单个 HTTP 请求仍受 sources.eastmoney.timeout（60s）约束，避免一个卡住的连接吃掉整个预算。
	items, src, err := Run(ctx, c.p, DomainSector, RunOptions{Only: only, Timeout: 25 * time.Minute, Budget: 25 * time.Minute},
		func(ctx context.Context, s Source) ([]Sector, error) {
			return s.(SectorSource).Sectors(ctx)
		},
		func(v []Sector) error {
			members := 0
			for _, s := range v {
				members += len(s.Members)
			}
			if len(v) < 50 || members < 3000 {
				return fmt.Errorf("板块 %d 个、成分 %d 条，数量不足", len(v), members)
			}
			return nil
		})
	if err != nil {
		return CollectSummary{Domain: DomainSector}, err
	}
	day := dateOf(c.now())
	n, err := c.repo.SyncSectors(ctx, day, items, src, ready(DomainSector, day, len(items), src, false))
	return CollectSummary{Domain: DomainSector, Source: src, Rows: n}, err
}

// CollectFinance 采最近一周公告的业绩预告、快报。
func (c *Collector) CollectFinance(ctx context.Context, since time.Time, only string) (CollectSummary, error) {
	return c.CollectFinanceRange(ctx, since, time.Time{}, only)
}

// CollectFinanceRange 采公告日落在 [since, until] 的财务公告。until 为零表示到今天，任何源都可用；
// 指定了截止日的历史区间只交给支持区间查询的源，其余源只会返回最近数据，不能拿来冒充历史。
func (c *Collector) CollectFinanceRange(ctx context.Context, since, until time.Time, only string) (CollectSummary, error) {
	items, src, err := Run(ctx, c.p, DomainFinance, RunOptions{Only: only, Budget: 10 * time.Minute},
		func(ctx context.Context, s Source) ([]FinanceItem, error) {
			if until.IsZero() {
				return s.(FinanceSource).Finance(ctx, since)
			}
			rs, ok := s.(FinanceRangeSource)
			if !ok {
				return nil, ErrUnsupported
			}
			return rs.FinanceRange(ctx, since, until)
		}, nil)
	if err != nil {
		return CollectSummary{Domain: DomainFinance}, err
	}
	day := dateOf(c.now())
	n, err := c.repo.UpsertFinance(ctx, items, src, ready(DomainFinance, day, len(items), src, false))
	return CollectSummary{Domain: DomainFinance, Source: src, Rows: n}, err
}

// CollectOverseas 采外围行情。
func (c *Collector) CollectOverseas(ctx context.Context) (CollectSummary, error) {
	// hist 限速重试在 pyworker 侧可达 1–2 分钟；共享机东财抖动时再留余量
	items, src, err := Run(ctx, c.p, DomainOverseas, RunOptions{Timeout: 3 * time.Minute},
		func(ctx context.Context, s Source) ([]OverseasQuote, error) {
			return s.(OverseasSource).Overseas(ctx)
		},
		func(v []OverseasQuote) error {
			codes := map[string]bool{}
			for _, q := range v {
				codes[q.Code] = true
			}
			if len(codes) < 3 {
				return fmt.Errorf("外围行情只有 %d 项", len(codes))
			}
			return nil
		})
	if err != nil {
		return CollectSummary{Domain: DomainOverseas}, err
	}
	day := dateOf(c.now())
	n, err := c.repo.UpsertOverseas(ctx, items, src, ready(DomainOverseas, day, len(items), src, false))
	return CollectSummary{Domain: DomainOverseas, Source: src, Rows: n}, err
}

// CollectMacro 采宏观序列。
func (c *Collector) CollectMacro(ctx context.Context) (CollectSummary, error) {
	items, src, err := Run(ctx, c.p, DomainMacro, RunOptions{Timeout: 3 * time.Minute},
		func(ctx context.Context, s Source) ([]MacroPoint, error) {
			return s.(MacroSource).Macro(ctx)
		}, nonEmpty[MacroPoint]("宏观序列"))
	if err != nil {
		return CollectSummary{Domain: DomainMacro}, err
	}
	day := dateOf(c.now())
	n, err := c.repo.UpsertMacro(ctx, items, src, ready(DomainMacro, day, len(items), src, false))
	return CollectSummary{Domain: DomainMacro, Source: src, Rows: n}, err
}

// CollectHotRank 采热榜，时间按 5 分钟取整。
func (c *Collector) CollectHotRank(ctx context.Context) (CollectSummary, error) {
	items, src, err := Run(ctx, c.p, DomainHotRank, RunOptions{},
		func(ctx context.Context, s Source) ([]HotItem, error) {
			return s.(HotRankSource).HotRank(ctx)
		}, nonEmpty[HotItem]("热榜"))
	if err != nil {
		return CollectSummary{Domain: DomainHotRank}, err
	}
	at := c.now().Truncate(5 * time.Minute)
	n, err := c.repo.InsertHotRank(ctx, at, items, src)
	return CollectSummary{Domain: DomainHotRank, Source: src, Rows: n}, err
}

func distinctSymbols(bars []Bar) []string {
	seen := map[string]struct{}{}
	var out []string
	for _, b := range bars {
		if _, ok := seen[b.Symbol]; !ok {
			seen[b.Symbol] = struct{}{}
			out = append(out, b.Symbol)
		}
	}
	return out
}

func head(s []string, n int) []string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// CollectDailyBasic 采某日全市场的换手、股本和市值。
func (c *Collector) CollectDailyBasic(ctx context.Context, day time.Time, only string) (CollectSummary, error) {
	day = dateOf(day)
	items, src, err := Run(ctx, c.p, DomainDailyBasic, RunOptions{Only: only},
		func(ctx context.Context, s Source) ([]DailyBasic, error) {
			return s.(DailyBasicSource).DailyBasics(ctx, day)
		}, checkDailyBasicUnits)
	if err != nil {
		return CollectSummary{Domain: DomainDailyBasic}, err
	}
	n, err := c.repo.AppendDailyBasics(ctx, day, items, src, c.now(), ready(DomainDailyBasic, day, len(items), src, false))
	if err != nil {
		return CollectSummary{Domain: DomainDailyBasic, Source: src}, err
	}
	if bars, berr := c.repo.BarSymbols(ctx, day, "1d"); berr == nil && len(bars) > 0 {
		got := make([]string, len(items))
		for i := range items {
			got[i] = items[i].Symbol
		}
		cov, _ := Completeness(got, bars)
		if v, ok := cov.Value(); ok && v < c.opt.CompletenessPartial {
			c.saveIssues(ctx, DomainDailyBasic, src, day, []Issue{{Check: CheckCompleteness, Severity: "warn",
				Message: fmt.Sprintf("股本与市值只覆盖当日有日线股票的 %.1f%%", v*100)}})
		}
	}
	return CollectSummary{Domain: DomainDailyBasic, Source: src, Rows: n}, nil
}

// checkDailyBasicUnits 用 总市值 ≈ 总股本×收盘价、换手不超过 100% 核对单位。
// 源头的万股、万元一旦漏换算，市值会差一万倍而排序仍然正常，不核对就发现不了。
func checkDailyBasicUnits(v []DailyBasic) error {
	if len(v) == 0 {
		return fmt.Errorf("股本与市值为空")
	}
	var ratios, turns []float64
	for _, b := range v {
		if b.TotalMv != nil && b.TotalShare != nil && b.Close != nil && *b.TotalShare > 0 && *b.Close > 0 {
			ratios = append(ratios, *b.TotalMv/(float64(*b.TotalShare)**b.Close))
		}
		if b.Turnover != nil {
			turns = append(turns, *b.Turnover)
		}
	}
	if len(ratios) == 0 {
		return fmt.Errorf("没有一行同时给出市值、股本和收盘价，无法核对单位")
	}
	sort.Float64s(ratios)
	if m := ratios[len(ratios)/2]; m < 0.95 || m > 1.05 {
		return fmt.Errorf("单位对不上：市值与 股本×收盘价 之比的中位数为 %.4g，应约为 1", m)
	}
	if len(turns) > 0 {
		sort.Float64s(turns)
		if m := turns[len(turns)/2]; m < 0 || m > 0.5 {
			return fmt.Errorf("单位对不上：换手率中位数 %.4g，应为小数", m)
		}
	}
	return nil
}
