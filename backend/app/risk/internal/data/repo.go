package data

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"server/app/risk/internal/biz"
	"server/ent"
	"server/ent/marketdata"
	"server/ent/riskcheck"
	"server/ent/riskevent"
	"server/ent/strategyconfig"
	"server/ent/tradeorder"
	"server/pkg/events"
	"server/pkg/outbox"
	"server/pkg/params"
	"server/pkg/risk"
	"server/pkg/tradecal"

	entsql "entgo.io/ent/dialect/sql"
	"github.com/go-kratos/kratos/v2/log"
)

const (
	kindKill       = "killswitch"
	kindMode       = "mode"
	kindBreaker    = "breaker"
	kindParam      = "param"
	kindReject     = "reject_rate"
	kindProtection = "protection"
)

// Repo 实现 biz.Repo。
type Repo struct {
	client *ent.Client
	log    *log.Helper
}

func NewRepo(client *ent.Client, logger log.Logger) *Repo {
	return &Repo{client: client, log: log.NewHelper(log.With(logger, "module", "risk/data"))}
}

func (r *Repo) LoadParams(ctx context.Context) (map[string]string, error) {
	rows, err := r.client.StrategyConfig.Query().
		Where(strategyconfig.ConfigKeyHasPrefix(risk.KeyPrefix)).
		All(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(rows))
	for _, row := range rows {
		out[row.ConfigKey] = row.ConfigValue
	}
	return out, nil
}

func (r *Repo) SaveParam(ctx context.Context, key, value, old, operator string) error {
	if err := params.Put(ctx, r.client, key, value, valueType(value), "M08 风控参数"); err != nil {
		return err
	}
	return r.client.RiskEvent.Create().
		SetKind(kindParam).
		SetOperator(operator).
		SetReason(key).
		SetDetail(map[string]any{"key": key, "old": old, "new": value}).
		Exec(ctx)
}

func valueType(v string) string {
	if v == "true" || v == "false" {
		return "bool"
	}
	if _, err := strconv.ParseInt(v, 10, 64); err == nil {
		return "int"
	}
	if _, err := strconv.ParseFloat(v, 64); err == nil {
		return "float"
	}
	if _, err := time.ParseDuration(v); err == nil {
		return "duration"
	}
	return "string"
}

func latest(q *ent.RiskEventQuery) *ent.RiskEventQuery {
	return q.Order(riskevent.ByCreatedAt(entsql.OrderDesc()), riskevent.ByID(entsql.OrderDesc()))
}

func (r *Repo) LastKill(ctx context.Context) (risk.KillState, error) {
	row, err := latest(r.client.RiskEvent.Query().Where(riskevent.KindEQ(kindKill))).First(ctx)
	if ent.IsNotFound(err) {
		return risk.KillState{}, nil
	}
	if err != nil {
		return risk.KillState{}, err
	}
	if !row.Active {
		return risk.KillState{}, nil
	}
	return risk.KillState{Active: true, Source: row.Source, Reason: row.Reason, Operator: row.Operator, At: row.CreatedAt}, nil
}

func (r *Repo) LastMode(ctx context.Context) (risk.Mode, bool, error) {
	row, err := latest(r.client.RiskEvent.Query().Where(
		riskevent.KindIn(kindKill, kindMode),
		riskevent.ModeNEQ(""),
	)).First(ctx)
	if ent.IsNotFound(err) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	m, err := risk.ParseMode(row.Mode)
	if err != nil {
		return 0, false, fmt.Errorf("risk_event %d: %w", row.ID, err)
	}
	return m, true, nil
}

// SaveKill 在一个事务里写 risk_event 和 outbox（sys.killswitch、risk.alert）。
func (r *Repo) SaveKill(ctx context.Context, k risk.KillState, mode risk.Mode) error {
	at := k.At
	if at.IsZero() {
		at = time.Now()
	}
	msg := "Kill Switch 已触发：" + k.Reason
	level := "critical"
	if !k.Active {
		msg = "Kill Switch 已由 " + k.Operator + " 恢复：" + k.Reason
		level = "warning"
	}
	return r.inTx(ctx, func(tx *ent.Tx) error {
		if err := tx.RiskEvent.Create().
			SetKind(kindKill).SetActive(k.Active).SetMode(mode.String()).
			SetSource(k.Source).SetReason(k.Reason).SetOperator(k.Operator).
			SetCreatedAt(at).
			Exec(ctx); err != nil {
			return err
		}
		if err := insert(ctx, tx, events.SubjectKillSwitch, biz.KillSwitchPayload{
			Active: k.Active, Source: k.Source, Reason: k.Reason, Operator: k.Operator, Mode: mode.String(), At: at,
		}); err != nil {
			return err
		}
		return insert(ctx, tx, events.SubjectRiskAlert, biz.AlertPayload{Level: level, Kind: kindKill, Message: msg, At: at})
	})
}

func (r *Repo) SaveMode(ctx context.Context, mode risk.Mode, operator, reason string) error {
	return r.client.RiskEvent.Create().
		SetKind(kindMode).SetMode(mode.String()).SetOperator(operator).SetReason(reason).
		Exec(ctx)
}

func (r *Repo) SaveBreaker(ctx context.Context, account risk.AccountType, active bool, reason string) error {
	now := time.Now()
	msg := reason
	if account != "" {
		msg = string(account) + " " + reason
	}
	if !active {
		msg = "市场熔断解除"
	}
	return r.inTx(ctx, func(tx *ent.Tx) error {
		if err := tx.RiskEvent.Create().
			SetKind(kindBreaker).SetActive(active).SetSource(string(account)).SetReason(reason).
			SetCreatedAt(now).
			Exec(ctx); err != nil {
			return err
		}
		return insert(ctx, tx, events.SubjectRiskAlert, biz.AlertPayload{
			Level: "warning", Kind: kindBreaker, AccountType: account, Message: msg, At: now,
		})
	})
}

func (r *Repo) SaveAlert(ctx context.Context, message string) error {
	now := time.Now()
	return r.inTx(ctx, func(tx *ent.Tx) error {
		if err := tx.RiskEvent.Create().
			SetKind(kindReject).SetActive(true).SetReason(message).SetCreatedAt(now).
			Exec(ctx); err != nil {
			return err
		}
		return insert(ctx, tx, events.SubjectRiskAlert, biz.AlertPayload{
			Level: "warning", Kind: kindReject, Message: message, At: now,
		})
	})
}

// SaveProtection 在事务里写一条 kind=protection 的 risk_event（R16 保护锁定触发留痕，
// 日报经 Report 收录）并发 risk.alert。source 存账户类型，reason 存「代码 原因」，
// 便于日报按条查看。锁至时刻只进告警文案不落 risk_event 列（锁是分钟级易失态，重启即失效，
// 落库反而误导）。
func (r *Repo) SaveProtection(ctx context.Context, account risk.AccountType, symbol, reason string, until time.Time) error {
	now := time.Now()
	msg := string(account) + " " + symbol + " " + reason
	if !until.IsZero() {
		msg += "（锁至 " + until.In(tradecal.Shanghai()).Format("15:04") + "）"
	}
	return r.inTx(ctx, func(tx *ent.Tx) error {
		if err := tx.RiskEvent.Create().
			SetKind(kindProtection).SetActive(true).SetSource(string(account)).
			SetReason(symbol + " " + reason).SetCreatedAt(now).
			Exec(ctx); err != nil {
			return err
		}
		return insert(ctx, tx, events.SubjectRiskAlert, biz.AlertPayload{
			Level: "warning", Kind: kindProtection, AccountType: account, Message: msg, At: now,
		})
	})
}

func (r *Repo) Report(ctx context.Context, from, to time.Time) (*biz.Report, error) {
	rows, err := r.client.RiskCheck.Query().
		Where(riskcheck.CreatedAtGTE(from), riskcheck.CreatedAtLT(to)).
		Select(riskcheck.FieldApproved, riskcheck.FieldVolumeReq, riskcheck.FieldVolumeFinal,
			riskcheck.FieldRuleID, riskcheck.FieldLatencyUs).
		All(ctx)
	if err != nil {
		return nil, err
	}
	rep := &biz.Report{Rejects: map[string]int{}}
	lat := make([]int64, 0, len(rows))
	for _, row := range rows {
		rep.Checks++
		lat = append(lat, row.LatencyUs)
		switch {
		case !row.Approved:
			rep.Rejected++
			rep.Rejects[row.RuleID]++
		case row.VolumeFinal < row.VolumeReq:
			rep.Approved++
			rep.Adjusted++
		default:
			rep.Approved++
		}
	}
	if len(lat) > 0 {
		sort.Slice(lat, func(i, j int) bool { return lat[i] < lat[j] })
		idx := (len(lat)*99+99)/100 - 1
		rep.P99Latency = time.Duration(lat[idx]) * time.Microsecond
	}
	evs, err := r.client.RiskEvent.Query().
		Where(riskevent.CreatedAtGTE(from), riskevent.CreatedAtLT(to), riskevent.KindNEQ(kindParam)).
		Order(riskevent.ByCreatedAt()).
		All(ctx)
	if err != nil {
		return nil, err
	}
	for _, e := range evs {
		rep.Events = append(rep.Events, biz.Event{
			Kind: e.Kind, Mode: e.Mode, Source: e.Source, Reason: e.Reason,
			Operator: e.Operator, Active: e.Active, At: e.CreatedAt,
		})
	}
	return rep, nil
}

// RejectTrend 聚合 [from,to) 内 risk_check：按上海日分桶的校验/拒绝计数，与窗口内按规则的拒绝计数。
// Days 稀疏（只有出现记录的日），连续补零由 biz 层做。
func (r *Repo) RejectTrend(ctx context.Context, from, to time.Time) (*biz.RejectTrend, error) {
	rows, err := r.client.RiskCheck.Query().
		Where(riskcheck.CreatedAtGTE(from), riskcheck.CreatedAtLT(to)).
		Select(riskcheck.FieldCreatedAt, riskcheck.FieldApproved, riskcheck.FieldRuleID).
		All(ctx)
	if err != nil {
		return nil, err
	}
	out := &biz.RejectTrend{Rules: map[string]int{}}
	idx := map[string]int{}
	for _, row := range rows {
		d := row.CreatedAt.In(tradecal.Shanghai()).Format("2006-01-02")
		i, ok := idx[d]
		if !ok {
			i = len(out.Days)
			idx[d] = i
			out.Days = append(out.Days, biz.RejectDay{Date: d})
		}
		out.Days[i].Checks++
		if !row.Approved {
			out.Days[i].Rejected++
			out.Rules[row.RuleID]++
		}
	}
	return out, nil
}

// RejectRecords 查窗口内 approved=false 的 risk_check 行：Total 是过滤条件下总数，
// Items 按 created_at 降序分页（窗口/过滤/分页参数均已由 biz 层规范化）。
func (r *Repo) RejectRecords(ctx context.Context, f biz.RejectRecordFilter) (*biz.RejectRecords, error) {
	q := r.client.RiskCheck.Query().
		Where(riskcheck.ApprovedEQ(false), riskcheck.CreatedAtGTE(f.From), riskcheck.CreatedAtLT(f.To))
	if f.Rule != "" {
		q = q.Where(riskcheck.RuleIDEQ(f.Rule))
	}
	if f.Symbol != "" {
		q = q.Where(riskcheck.SymbolEQ(f.Symbol))
	}
	if f.Operator != "" {
		q = q.Where(riskcheck.OperatorEQ(f.Operator))
	}
	if f.AccountType != "" {
		q = q.Where(riskcheck.AccountTypeEQ(f.AccountType))
	}
	if f.Reason != "" {
		q = q.Where(riskcheck.ReasonContainsFold(f.Reason))
	}
	total, err := q.Clone().Count(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := q.Order(riskcheck.ByCreatedAt(entsql.OrderDesc())).
		Offset(f.Offset).Limit(f.Limit).
		All(ctx)
	if err != nil {
		return nil, err
	}
	out := &biz.RejectRecords{Total: int64(total), Items: make([]biz.RejectRecord, 0, len(rows))}
	for _, row := range rows {
		out.Items = append(out.Items, biz.RejectRecord{
			ClientOrderID: row.ClientOrderID,
			AccountType:   row.AccountType,
			Symbol:        row.Symbol,
			Side:          row.Side,
			Source:        row.Source,
			Operator:      row.Operator,
			Price:         row.Price,
			VolumeReq:     row.VolumeReq,
			VolumeFinal:   row.VolumeFinal,
			Rule:          row.RuleID,
			Reason:        row.Reason,
			LatencyUs:     row.LatencyUs,
			CreatedAt:     row.CreatedAt,
		})
	}
	return out, nil
}

func (r *Repo) RestoreDay(ctx context.Context, from time.Time) (biz.DayState, error) {
	st := biz.DayState{Breakers: map[risk.AccountType]string{}, Buys: map[risk.AccountType]int{}, Cancels: map[risk.AccountType]int{}}
	evs, err := r.client.RiskEvent.Query().
		Where(riskevent.KindEQ(kindBreaker), riskevent.ActiveEQ(true), riskevent.SourceNEQ(""), riskevent.CreatedAtGTE(from)).
		Order(riskevent.ByCreatedAt()).
		All(ctx)
	if err != nil {
		return st, err
	}
	for _, e := range evs {
		st.Breakers[risk.AccountType(e.Source)] = e.Reason
	}
	rows, err := r.client.RiskCheck.Query().
		Where(riskcheck.CreatedAtGTE(from), riskcheck.ApprovedEQ(true)).
		Order(riskcheck.ByCreatedAt(), riskcheck.ByID()).
		Select(riskcheck.FieldClientOrderID, riskcheck.FieldAccountType, riskcheck.FieldSymbol, riskcheck.FieldSide,
			riskcheck.FieldPrice, riskcheck.FieldVolumeReq, riskcheck.FieldVolumeFinal, riskcheck.FieldCreatedAt).
		All(ctx)
	if err != nil {
		return st, err
	}
	seen := map[string]bool{}
	for _, row := range rows {
		if row.VolumeFinal <= 0 { // 撤单校验没有数量
			continue
		}
		o := risk.Order{
			ClientID: row.ClientOrderID, Account: risk.AccountType(row.AccountType), Symbol: row.Symbol,
			Side: risk.Side(row.Side), Price: row.Price, Volume: row.VolumeReq,
		}
		st.Orders = append(st.Orders, biz.ApprovedOrder{Order: o, Volume: row.VolumeFinal, At: row.CreatedAt})
		if o.Side == risk.Buy && !seen[o.ClientID] { // 实盘确认会让同一编号留下两行，只算一笔
			st.Buys[o.Account]++
		}
		seen[o.ClientID] = true
	}
	for book, account := range map[string]risk.AccountType{"paper": risk.SIM, "live": risk.LIVE} {
		n, err := r.client.TradeOrder.Query().
			Where(tradeorder.BookEQ(book), tradeorder.StatusEQ("cancelled"), tradeorder.UpdatedAtGTE(from),
				tradeorder.ReasonNotIn(biz.NotCancelReasons()...)).
			Count(ctx)
		if err != nil {
			return st, err
		}
		st.Cancels[account] = n
	}
	return st, nil
}

// RefData 读 stock_basic 全表和 day 那天的日线成交额。
func (r *Repo) RefData(ctx context.Context, day time.Time) (map[string]biz.RefInfo, error) {
	rows, err := r.client.StockBasic.Query().All(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]biz.RefInfo, len(rows))
	for _, row := range rows {
		info := biz.RefInfo{ST: row.StFlag, Suspended: row.SuspendFlag, StatusAsOf: row.UpdateTime}
		if row.ListDate != nil {
			info.ListDate = *row.ListDate
		}
		if row.Industry != nil {
			info.Industry = strings.TrimSpace(*row.Industry)
		}
		out[row.StockCode] = info
	}
	d := day.In(tradecal.Shanghai())
	start := time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, tradecal.Shanghai())
	bars, err := r.client.MarketData.Query().
		Where(
			marketdata.FreqEQ("1d"),
			marketdata.BarTimeGTE(start),
			marketdata.BarTimeLT(start.AddDate(0, 0, 1)),
		).
		Select(marketdata.FieldSymbol, marketdata.FieldAmount, marketdata.FieldClose).
		All(ctx)
	if err != nil {
		return nil, err
	}
	for _, b := range bars {
		info, ok := out[b.Symbol]
		if !ok { // 没有主数据的票不能因为有日线就冒充有
			continue
		}
		if b.Amount != nil {
			info.PrevAmount = *b.Amount
		}
		if b.Close != nil {
			info.PrevClose, info.PrevDay = *b.Close, start
		}
		out[b.Symbol] = info
	}
	return out, nil
}

func (r *Repo) inTx(ctx context.Context, fn func(tx *ent.Tx) error) error {
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

func insert(ctx context.Context, tx *ent.Tx, subject string, payload any) error {
	env, err := events.NewWithContext(ctx, Source, subject, payload)
	if err != nil {
		return err
	}
	return outbox.Insert(ctx, tx, env)
}
