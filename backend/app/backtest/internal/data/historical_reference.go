package data

import (
	"context"
	"encoding/json"
	"fmt"
	"server/ent"
	"server/ent/datasetrecord"
	"server/pkg/ashare"
	"server/pkg/backtest"
	"server/pkg/dataset"
	"strings"
	"time"
)

// 正式名称史优先。观测名录没有公告日，最早只能使用实际观测与事件时刻中的较晚者。
// 竞价开始后才看到的快照从下一自然日起可用，决不把当前名称倒推给历史。
func observedSpan(r *ent.DatasetRecord) (backtest.NameSpan, bool) {
	var p struct {
		Symbol, Name string
		ST           *bool
	}
	if json.Unmarshal(r.Payload, &p) != nil || p.Symbol != r.BusinessKey || !ashare.IsAStock(p.Symbol) || strings.TrimSpace(p.Name) == "" || p.ST == nil || *p.ST != strings.Contains(strings.ToUpper(p.Name), "ST") || r.ObservedAt.IsZero() || r.EventTime.IsZero() {
		return backtest.NameSpan{}, false
	}
	at := r.ObservedAt
	if r.EventTime.After(at) {
		at = r.EventTime
	}
	if r.AvailableAt != nil && r.AvailableAt.After(at) {
		at = *r.AvailableAt
	}
	start := backtest.Day(at)
	if !at.Before(start.Add(9*time.Hour + 15*time.Minute)) {
		start = start.AddDate(0, 0, 1)
	}
	return backtest.NameSpan{Name: p.Name, Start: start, Observed: true}, true
}
func (s *Source) addObservedNames(ctx context.Context, out map[string][]backtest.NameSpan) error {
	rows, err := s.client.DatasetRecord.Query().Where(datasetrecord.DomainEQ("security"), datasetrecord.SourceIn("sina", "eastmoney", "tushare")).
		Order(datasetrecord.ByObservedAt(), datasetrecord.ByID()).Select(datasetrecord.FieldBusinessKey, datasetrecord.FieldPayload, datasetrecord.FieldEventTime, datasetrecord.FieldObservedAt, datasetrecord.FieldAvailableAt).All(ctx)
	if err != nil {
		return err
	}
	for _, r := range rows {
		k := r.BusinessKey
		v := out[k]
		if len(v) > 0 && !v[0].Observed {
			continue
		}
		span, ok := observedSpan(r)
		if !ok {
			continue
		}
		if len(v) > 0 {
			last := &v[len(v)-1]
			if span.Start.Before(last.Start) {
				continue
			}
			if span.Start.Equal(last.Start) {
				*last = span
				continue
			}
			if last.Name == span.Name {
				continue
			}
			last.End = span.Start.AddDate(0, 0, -1)
		}
		out[k] = append(v, span)
	}
	return nil
}

// 基准只用于绩效归一。与证券交易日线分开存放，不能参与信号、风控覆盖或分钟完整率。
func (s *Source) addBenchmark(ctx context.Context, from, end time.Time, out map[string][]backtest.DayBar) error {
	const symbol = "000300.SH"
	rows, err := s.client.DatasetRecord.Query().Where(datasetrecord.DomainEQ("benchmark"), datasetrecord.BusinessKeyEQ(symbol), datasetrecord.SourceEQ("sina_tx_tdx"), datasetrecord.EventTimeGTE(from), datasetrecord.EventTimeLT(end)).All(ctx)
	if err != nil {
		return err
	}
	seen := map[time.Time]backtest.DayBar{}
	for _, v := range out[symbol] {
		seen[v.Day] = v
	}
	for _, r := range rows {
		var d backtest.DayBar
		rec := dataset.Record{Domain: r.Domain, BusinessKey: r.BusinessKey, Source: r.Source, EventTime: r.EventTime, ObservedAt: r.ObservedAt, AvailableAt: r.AvailableAt, Availability: r.Availability, Evidence: r.AvailabilityEvidence, RawHash: r.RawHash, RevisionHash: r.RevisionHash, Payload: r.Payload}
		if rec.Verify() != nil || json.Unmarshal(r.Payload, &d) != nil || !backtest.Day(r.EventTime).Equal(d.Day) || d.PreClose <= 0 || !validBar(d.Open, d.High, d.Low, d.Close) {
			return fmt.Errorf("沪深300 历史凭证不一致 %s", r.EventTime)
		}
		d.Day = backtest.Day(d.Day)
		if v, ok := seen[d.Day]; ok {
			if v.Close != d.Close || v.PreClose != d.PreClose {
				return fmt.Errorf("沪深300 基准冲突 %s", d.Day)
			}
			continue
		}
		out[symbol] = append(out[symbol], d)
		seen[d.Day] = d
	}
	return nil
}
