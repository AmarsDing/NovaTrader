package service

import (
	"context"
	"fmt"
	"strings"
	"time"

	v1 "server/api/trade/v1"
	"server/pkg/journal"

	kerrors "github.com/go-kratos/kratos/v2/errors"
)

var shanghaiLoc = func() *time.Location {
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		return time.FixedZone("CST", 8*3600)
	}
	return loc
}()

// GetJournal 交易日志（业务深度方案第二期 N-01/N-02/N-03）。日期按上海时区解析；空 start 为 60 天前，空 end 为今天。
func (s *TradeService) GetJournal(ctx context.Context, req *v1.GetJournalRequest) (*v1.GetJournalReply, error) {
	now := time.Now().In(shanghaiLoc)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, shanghaiLoc)
	end, err := parseJournalDay(req.GetEnd(), today)
	if err != nil {
		return nil, err
	}
	start, err := parseJournalDay(req.GetStart(), end.AddDate(0, 0, -60))
	if err != nil {
		return nil, err
	}
	if end.Sub(start) > 400*24*time.Hour {
		return nil, kerrors.BadRequest("TRADE_INVALID", "交易日志一次最多查 400 天")
	}
	res, err := s.e.Journal(ctx, req.GetAccount(), start, end, now)
	if err != nil {
		return nil, mapErr(err)
	}
	out := &v1.GetJournalReply{Start: res.Start.Format("2006-01-02"), End: res.End.Format("2006-01-02")}
	for _, t := range res.Trips {
		out.Trips = append(out.Trips, tripOf(t))
	}
	for _, g := range res.Groups {
		out.Groups = append(out.Groups, &v1.JournalGroup{
			Dim: g.Dim, Key: g.Key, Trades: int32(g.Trades), Wins: int32(g.Wins),
			WinRate: g.WinRate, AvgPnlPct: g.AvgPnLPct, Expectancy: g.Expectancy, TotalPnl: g.TotalPnL, AvgR: g.AvgR,
		})
	}
	ex := res.Execution
	out.Execution = &v1.JournalExecution{
		Trades: int32(ex.Trades), AvgSlippage: ex.AvgSlippage, MaxSlippage: ex.MaxSlippage,
		AvgDelaySec: ex.AvgDelaySec, WorseThanSignal: int32(ex.WorseThanSig),
	}
	return out, nil
}

func parseJournalDay(raw string, def time.Time) (time.Time, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return def, nil
	}
	d, err := time.ParseInLocation("2006-01-02", raw, shanghaiLoc)
	if err != nil {
		return time.Time{}, kerrors.BadRequest("TRADE_INVALID", fmt.Sprintf("日期格式应为 YYYY-MM-DD：%s", raw))
	}
	return d, nil
}

func tripOf(t journal.Trip) *v1.JournalTrip {
	out := &v1.JournalTrip{
		Symbol: t.Symbol, Strategy: t.Strategy, SignalId: t.SignalID, Status: t.Status,
		OpenAt: t.OpenAt.Format(time.RFC3339), Qty: int32(t.Qty), AvgEntry: t.AvgEntry, AvgExit: t.AvgExit,
		Fees: t.Fees, Pnl: t.PnL, PnlPct: t.PnLPct, Mfe: t.MFE, Mae: t.MAE, Approx: t.Approx,
		R: t.R, ExitEff: t.ExitEff, Slippage: t.Slippage, DelaySec: t.DelaySec,
		Session: t.Session, HoldBand: t.HoldBand, Board: t.Board, Tags: t.Tags,
		Key: t.Key(), Labels: t.Manual,
	}
	if !t.CloseAt.IsZero() {
		out.CloseAt = t.CloseAt.Format(time.RFC3339)
	}
	if t.HoldDays != nil {
		d := int32(*t.HoldDays)
		out.HoldDays = &d
	}
	return out
}
