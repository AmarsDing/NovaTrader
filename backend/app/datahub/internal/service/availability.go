package service

import (
	"context"
	"time"

	v1 "server/api/datahub/v1"
)

// ListSourceAvailability 是业务深度方案 N-08：数据源历史可用率与主源中断。
func (s *DatahubService) ListSourceAvailability(ctx context.Context, req *v1.ListSourceAvailabilityRequest) (*v1.ListSourceAvailabilityReply, error) {
	items, outs, from, err := s.c.SourceAvailability(ctx, int(req.GetDays()), time.Now())
	if err != nil {
		return nil, mapErr(err)
	}
	out := &v1.ListSourceAvailabilityReply{From: from.Format(time.RFC3339), Items: make([]*v1.SourceAvailability, 0, len(items))}
	for _, a := range items {
		it := &v1.SourceAvailability{
			Domain: a.Domain, Source: a.Source, Priority: int32(a.Priority), State: a.State,
			Availability: a.Availability, ObservedSec: a.ObservedSec, Outages: int32(a.Outages), Since: a.Since.Format(time.RFC3339),
		}
		if a.LastOutageAt != nil {
			it.LastOutageAt = a.LastOutageAt.Format(time.RFC3339)
		}
		out.Items = append(out.Items, it)
	}
	for i, o := range outs {
		if i >= 50 {
			break
		}
		it := &v1.SourceInterruption{Domain: o.Domain, Source: o.Source, State: o.State, Error: o.Error, At: o.At.Format(time.RFC3339)}
		if o.BackAt != nil {
			it.BackAt = o.BackAt.Format(time.RFC3339)
		}
		out.Interruptions = append(out.Interruptions, it)
	}
	return out, nil
}
