// Package tradecal 是全系统唯一的交易日和时段判断。
// 其他服务不要自己用时钟猜「现在是不是盘中」。
package tradecal

import (
	"fmt"
	"strings"
	"time"
)

// 放假与调休来自国务院办公厅通知：
// 2025 年：国办发明电〔2024〕12号；2026 年：国办发明电〔2025〕7号。
// 2027 年：国办发明电〔2026〕10号（2026-11-05 印发）。
// 2010–2024 年只列工作日休市日，取自 exchange_calendars 的 XSHG 预计算表，供历史回补和回测使用。
// 未公布放假安排的年份直接报错，避免把节假日当成交易日。
// 调休上班的周六周日交易所照常休市，只在 Note 里留说明。

var shanghai *time.Location

func location() *time.Location {
	if shanghai == nil {
		loc, err := time.LoadLocation("Asia/Shanghai")
		if err != nil {
			panic(err)
		}
		shanghai = loc
	}
	return shanghai
}

// Shanghai 返回上海时区。
func Shanghai() *time.Location { return location() }

type dayMark struct {
	open bool
	note string
}

// Calendar 保存已公布年份的休市和调休上班日。
type Calendar struct {
	years  map[int]struct{}
	closed map[string]string
	makeup map[string]string
}

// Default 是内置的 2010–2027 年日历。
var Default = newCalendar()

func newCalendar() *Calendar {
	location()
	c := &Calendar{
		years:  map[int]struct{}{},
		closed: map[string]string{},
		makeup: map[string]string{},
	}
	c.closeRange(2025, "2025-01-01", "2025-01-01", "元旦")
	c.closeRange(2025, "2025-01-28", "2025-02-04", "春节")
	c.closeRange(2025, "2025-04-04", "2025-04-06", "清明")
	c.closeRange(2025, "2025-05-01", "2025-05-05", "劳动节")
	c.closeRange(2025, "2025-05-31", "2025-06-02", "端午")
	c.closeRange(2025, "2025-10-01", "2025-10-08", "国庆中秋")
	c.work("2025-01-26", "春节调休上班")
	c.work("2025-02-08", "春节调休上班")
	c.work("2025-04-27", "劳动节调休上班")
	c.work("2025-09-28", "国庆调休上班")
	c.work("2025-10-11", "国庆调休上班")

	c.closeRange(2026, "2026-01-01", "2026-01-03", "元旦")
	c.closeRange(2026, "2026-02-15", "2026-02-23", "春节")
	c.closeRange(2026, "2026-04-04", "2026-04-06", "清明")
	c.closeRange(2026, "2026-05-01", "2026-05-05", "劳动节")
	c.closeRange(2026, "2026-06-19", "2026-06-21", "端午")
	c.closeRange(2026, "2026-09-25", "2026-09-27", "中秋")
	c.closeRange(2026, "2026-10-01", "2026-10-07", "国庆")
	c.work("2026-01-04", "元旦调休上班")
	c.work("2026-02-14", "春节调休上班")
	c.work("2026-02-28", "春节调休上班")
	c.work("2026-05-09", "劳动节调休上班")
	c.work("2026-09-20", "国庆调休上班")
	c.work("2026-10-10", "国庆调休上班")

	c.closeRange(2027, "2027-01-01", "2027-01-03", "元旦")
	c.closeRange(2027, "2027-02-05", "2027-02-13", "春节")
	c.closeRange(2027, "2027-04-03", "2027-04-05", "清明")
	c.closeRange(2027, "2027-05-01", "2027-05-05", "劳动节")
	c.closeRange(2027, "2027-06-09", "2027-06-09", "端午")
	c.closeRange(2027, "2027-09-15", "2027-09-15", "中秋")
	c.closeRange(2027, "2027-10-01", "2027-10-07", "国庆")
	c.work("2027-01-31", "春节调休上班")
	c.work("2027-02-14", "春节调休上班")
	c.work("2027-05-08", "劳动节调休上班")
	c.work("2027-09-26", "国庆调休上班")
	c.work("2027-10-09", "国庆调休上班")
	for year, days := range pastClosures {
		c.years[year] = struct{}{}
		for _, d := range strings.Fields(days) {
			c.closed[fmt.Sprintf("%d-%s", year, d)] = "节假日休市"
		}
	}
	return c
}

// pastClosures 是历年落在周一至周五的休市日。
var pastClosures = map[int]string{
	2010: "01-01 02-15 02-16 02-17 02-18 02-19 04-05 05-03 06-14 06-15 06-16 09-22 09-23 09-24 10-01 10-04 10-05 10-06 10-07",
	2011: "01-03 02-02 02-03 02-04 02-07 02-08 04-04 04-05 05-02 06-06 09-12 10-03 10-04 10-05 10-06 10-07",
	2012: "01-02 01-03 01-23 01-24 01-25 01-26 01-27 04-02 04-03 04-04 04-30 05-01 06-22 10-01 10-02 10-03 10-04 10-05",
	2013: "01-01 01-02 01-03 02-11 02-12 02-13 02-14 02-15 04-04 04-05 04-29 04-30 05-01 06-10 06-11 06-12 09-19 09-20 10-01 10-02 10-03 10-04 10-07",
	2014: "01-01 01-31 02-03 02-04 02-05 02-06 04-07 05-01 05-02 06-02 09-08 10-01 10-02 10-03 10-06 10-07",
	2015: "01-01 01-02 02-18 02-19 02-20 02-23 02-24 04-06 05-01 06-22 09-03 09-04 10-01 10-02 10-05 10-06 10-07",
	2016: "01-01 02-08 02-09 02-10 02-11 02-12 04-04 05-02 06-09 06-10 09-15 09-16 10-03 10-04 10-05 10-06 10-07",
	2017: "01-02 01-27 01-30 01-31 02-01 02-02 04-03 04-04 05-01 05-29 05-30 10-02 10-03 10-04 10-05 10-06",
	2018: "01-01 02-15 02-16 02-19 02-20 02-21 04-05 04-06 04-30 05-01 06-18 09-24 10-01 10-02 10-03 10-04 10-05 12-31",
	2019: "01-01 02-04 02-05 02-06 02-07 02-08 04-05 05-01 05-02 05-03 06-07 09-13 10-01 10-02 10-03 10-04 10-07",
	2020: "01-01 01-24 01-27 01-28 01-29 01-30 01-31 04-06 05-01 05-04 05-05 06-25 06-26 10-01 10-02 10-05 10-06 10-07 10-08",
	2021: "01-01 02-11 02-12 02-15 02-16 02-17 04-05 05-03 05-04 05-05 06-14 09-20 09-21 10-01 10-04 10-05 10-06 10-07",
	2022: "01-03 01-31 02-01 02-02 02-03 02-04 04-04 04-05 05-02 05-03 05-04 06-03 09-12 10-03 10-04 10-05 10-06 10-07",
	2023: "01-02 01-23 01-24 01-25 01-26 01-27 04-05 05-01 05-02 05-03 06-22 06-23 09-29 10-02 10-03 10-04 10-05 10-06",
	2024: "01-01 02-09 02-12 02-13 02-14 02-15 02-16 04-04 04-05 05-01 05-02 05-03 06-10 09-16 09-17 10-01 10-02 10-03 10-04 10-07",
}

// NextYearMissing 在 11 月下旬以后检查次年放假表是否已内置（国办通知一般在 11 月上旬印发）。
// 缺表时元旦起所有依赖交易日的任务都会报错停摆，必须提前告警。
func (c *Calendar) NextYearMissing(now time.Time) (int, bool) {
	d := now.In(location())
	next := d.Year() + 1
	if d.Month() < time.November || (d.Month() == time.November && d.Day() < 20) {
		return next, false
	}
	_, ok := c.years[next]
	return next, !ok
}

func (c *Calendar) closeRange(year int, start, end, note string) {
	c.years[year] = struct{}{}
	from := mustDate(start)
	to := mustDate(end)
	for d := from; !d.After(to); d = d.AddDate(0, 0, 1) {
		c.closed[d.Format("2006-01-02")] = note
	}
}

func (c *Calendar) work(day, note string) {
	c.makeup[day] = note
	delete(c.closed, day)
}

func mustDate(s string) time.Time {
	t, err := time.ParseInLocation("2006-01-02", s, location())
	if err != nil {
		panic(err)
	}
	return t
}

// Open 判断这一天是否开市。年份没有放假表时返回错误。
func (c *Calendar) Open(t time.Time) (bool, error) {
	d := t.In(location())
	if _, ok := c.years[d.Year()]; !ok {
		return false, fmt.Errorf("tradecal: no holiday table for %d", d.Year())
	}
	key := d.Format("2006-01-02")
	if _, closed := c.closed[key]; closed {
		return false, nil
	}
	if d.Weekday() == time.Saturday || d.Weekday() == time.Sunday {
		return false, nil
	}
	return true, nil
}

// Note 返回休市或调休说明。普通交易日为空。
func (c *Calendar) Note(t time.Time) string {
	key := t.In(location()).Format("2006-01-02")
	if n, ok := c.closed[key]; ok {
		return n
	}
	if n, ok := c.makeup[key]; ok {
		return n
	}
	return ""
}

// NextOpen 返回严格晚于 t 所在日期的下一个交易日。
func (c *Calendar) NextOpen(t time.Time) (time.Time, error) {
	d := date(t)
	for i := 0; i < 40; i++ {
		d = d.AddDate(0, 0, 1)
		open, err := c.Open(d)
		if err != nil {
			return time.Time{}, err
		}
		if open {
			return d, nil
		}
	}
	return time.Time{}, fmt.Errorf("tradecal: no open day within 40 days of %s", t.In(location()).Format("2006-01-02"))
}

// PrevOpen 返回严格早于 t 所在日期的上一个交易日。
func (c *Calendar) PrevOpen(t time.Time) (time.Time, error) {
	d := date(t)
	for i := 0; i < 40; i++ {
		d = d.AddDate(0, 0, -1)
		open, err := c.Open(d)
		if err != nil {
			return time.Time{}, err
		}
		if open {
			return d, nil
		}
	}
	return time.Time{}, fmt.Errorf("tradecal: no open day within 40 days before %s", t.In(location()).Format("2006-01-02"))
}

// LastClosedDay 返回最近一个已收盘的交易日：交易日 15:30 之后为当天，否则为上一个交易日。
// 盘后数据是否最新以它为准。
func (c *Calendar) LastClosedDay(t time.Time) (time.Time, error) {
	open, err := c.Open(t)
	if err != nil {
		return time.Time{}, err
	}
	d := t.In(location())
	if open && d.Hour()*60+d.Minute() >= 15*60+30 {
		return date(t), nil
	}
	return c.PrevOpen(t)
}

func date(t time.Time) time.Time {
	d := t.In(location())
	return time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, location())
}
