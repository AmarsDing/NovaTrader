// Package service 把 api/backtest/v1 的请求转给 biz，只做类型转换。
package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	v1 "server/api/backtest/v1"
	"server/app/backtest/internal/biz"
	"server/pkg/backtest"
	"server/pkg/dataset"

	kerrors "github.com/go-kratos/kratos/v2/errors"
	"github.com/go-kratos/kratos/v2/transport"
	"github.com/google/wire"
	"google.golang.org/protobuf/types/known/structpb"
)

var ProviderSet = wire.NewSet(NewBacktestService)

type BacktestService struct {
	v1.UnimplementedBacktestServer
	uc *biz.Usecase
}

func NewBacktestService(uc *biz.Usecase) *BacktestService { return &BacktestService{uc: uc} }

func (s *BacktestService) FreezeDataset(ctx context.Context, req *v1.FreezeDatasetRequest) (*v1.DatasetReply, error) {
	m, err := s.uc.FreezeDataset(ctx, rawOf(req.GetConfig()))
	if err != nil {
		return nil, mapErr(err)
	}
	return datasetReply(m)
}

func (s *BacktestService) GetDataset(ctx context.Context, req *v1.GetDatasetRequest) (*v1.DatasetReply, error) {
	m, err := s.uc.Dataset(ctx, req.GetManifestId())
	if err != nil {
		return nil, mapErr(err)
	}
	return datasetReply(m)
}

func datasetReply(m *dataset.Manifest) (*v1.DatasetReply, error) {
	// 面板可能有几十 MB，只返回摘要和哈希。
	p, err := json.Marshal(m.WithoutPanel())
	if err != nil {
		return nil, err
	}
	records, excluded := len(m.Records), len(m.Excluded)+len(m.ReplayExcluded)
	if i := m.PanelInfo; i != nil {
		records += i.DayBars + i.MinuteBars
		for _, n := range i.Dropped {
			excluded += n
		}
	}
	return &v1.DatasetReply{ManifestId: m.ManifestID, Hash: m.Hash, ManifestJson: string(p), RecordCount: int32(records), ExcludedCount: int32(excluded)}, nil
}

func mapErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, errOwnerOnly):
		return kerrors.Forbidden("FORBIDDEN", err.Error())
	case errors.Is(err, biz.ErrNotFound):
		return kerrors.NotFound("NOT_FOUND", err.Error())
	case errors.Is(err, biz.ErrBadRequest):
		return kerrors.BadRequest("BAD_REQUEST", err.Error())
	case errors.Is(err, biz.ErrConflict):
		return kerrors.Conflict("CONFLICT", err.Error())
	default:
		return err
	}
}

func operator(ctx context.Context) string {
	tr, ok := transport.FromServerContext(ctx)
	if !ok {
		return ""
	}
	return tr.RequestHeader().Get("X-User")
}

// role 取网关注入的调用方角色，随审批审计落库（M07 审批 audit_log）。
func role(ctx context.Context) string {
	tr, ok := transport.FromServerContext(ctx)
	if !ok {
		return ""
	}
	return tr.RequestHeader().Get("X-User-Role")
}

// errOwnerOnly 表示调用方不是 owner（T7-02：M11 到位后审批三件套收口）。
// admin 网关转发时重写 X-User-Role；未经过网关注入角色或角色非 owner 的
// 调用一律 PermissionDenied，堵住「能连本服务端口即可批准参数变更」的默认开放面。
// 直连端口仍可自填头部，本层是纵深防御与默认闭合，真实拓扑仍要求 backtest 端口不对桌面网开放。
var errOwnerOnly = errors.New("参数审批仅 owner 可操作，请经 admin 网关以 owner 身份调用")

func requireOwner(ctx context.Context) error {
	tr, ok := transport.FromServerContext(ctx)
	if !ok {
		return errOwnerOnly
	}
	if !strings.EqualFold(tr.RequestHeader().Get("X-User-Role"), "owner") {
		return errOwnerOnly
	}
	return nil
}

func day(s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	return backtest.ParseDay(s)
}

func fmtDay(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return backtest.Day(t).Format("2006-01-02")
}

func fmtTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format(time.RFC3339)
}

func fmtTimePtr(t *time.Time) string {
	if t == nil {
		return ""
	}
	return fmtTime(*t)
}

func toStruct(v any) (*structpb.Struct, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	if m == nil {
		m = map[string]any{}
	}
	return structpb.NewStruct(m)
}

func rawOf(s *structpb.Struct) json.RawMessage {
	if s == nil {
		return nil
	}
	b, err := s.MarshalJSON()
	if err != nil || string(b) == "null" {
		return nil
	}
	return b
}

func (s *BacktestService) ListStrategies(ctx context.Context, _ *v1.ListStrategiesRequest) (*v1.ListStrategiesReply, error) {
	list, err := s.uc.Strategies(ctx)
	if err != nil {
		return nil, mapErr(err)
	}
	out := &v1.ListStrategiesReply{}
	for _, it := range list {
		info := &v1.StrategyInfo{Name: it.Spec.Name, Title: it.Spec.Title, Evolve: it.Evolve}
		for _, p := range it.Spec.Params {
			info.Params = append(info.Params, &v1.ParamInfo{
				Name: p.Name, Title: p.Title, Default: p.Default, Min: p.Min, Max: p.Max, Step: p.Step,
				Current: it.Current[p.Name], Key: it.Spec.ParamKey(p.Name),
			})
		}
		out.Strategies = append(out.Strategies, info)
	}
	out.Defaults, err = toStruct(backtest.DefaultConfig())
	return out, err
}

func (s *BacktestService) CreateTask(ctx context.Context, req *v1.CreateTaskRequest) (*v1.Task, error) {
	t, err := s.uc.CreateTask(ctx, biz.CreateRequest{
		Kind: req.GetKind(), Name: req.GetName(), ManifestID: req.GetManifestId(),
		Config: rawOf(req.GetConfig()), Search: rawOf(req.GetSearch()), CreatedBy: operator(ctx),
	})
	if err != nil {
		return nil, mapErr(err)
	}
	return toTask(t)
}

func (s *BacktestService) ListTasks(ctx context.Context, req *v1.ListTasksRequest) (*v1.ListTasksReply, error) {
	rows, total, err := s.uc.ListTasks(ctx, biz.TaskFilter{
		Status: req.GetStatus(), Strategy: req.GetStrategy(), Kind: req.GetKind(),
		Limit: int(req.GetLimit()), Offset: int(req.GetOffset()),
	})
	if err != nil {
		return nil, mapErr(err)
	}
	out := &v1.ListTasksReply{Total: int32(total)}
	for _, row := range rows {
		t, err := toTask(row)
		if err != nil {
			return nil, err
		}
		out.Tasks = append(out.Tasks, t)
	}
	return out, nil
}

func (s *BacktestService) GetTask(ctx context.Context, req *v1.GetTaskRequest) (*v1.Task, error) {
	t, err := s.uc.GetTask(ctx, int(req.GetId()))
	if err != nil {
		return nil, mapErr(err)
	}
	return toTask(t)
}

func (s *BacktestService) CancelTask(ctx context.Context, req *v1.GetTaskRequest) (*v1.Task, error) {
	t, err := s.uc.CancelTask(ctx, int(req.GetId()))
	if err != nil {
		return nil, mapErr(err)
	}
	return toTask(t)
}

func (s *BacktestService) RerunTask(ctx context.Context, req *v1.GetTaskRequest) (*v1.Task, error) {
	t, err := s.uc.RerunTask(ctx, int(req.GetId()), operator(ctx))
	if err != nil {
		return nil, mapErr(err)
	}
	return toTask(t)
}

func toTask(t *biz.Task) (*v1.Task, error) {
	cfg, err := toStruct(t.Spec)
	if err != nil {
		return nil, err
	}
	out := &v1.Task{
		Id: int64(t.ID), Kind: t.Kind, Name: t.Name, Strategy: t.Strategy, Freq: t.Freq,
		StartDate: fmtDay(t.Start), EndDate: fmtDay(t.End), Status: t.Status, Progress: t.Progress,
		Message: t.Message, Error: t.Error, ParamsHash: t.ParamsHash, EngineVersion: t.EngineVersion,
		BuildVersion: t.BuildVersion, Seed: t.Seed, DataHash: t.DataHash, DataCutoff: fmtTimePtr(t.DataCutoff),
		CreatedBy: t.CreatedBy, CreatedAt: fmtTime(t.CreatedAt), StartedAt: fmtTimePtr(t.StartedAt),
		FinishedAt: fmtTimePtr(t.FinishedAt), Config: cfg,
	}
	if t.RerunOf != nil {
		out.RerunOf = int64(*t.RerunOf)
	}
	if s := t.Summary; s != nil {
		out.Summary = &v1.TaskSummary{
			TotalReturn: s.TotalReturn, AnnualReturn: s.AnnualReturn, MaxDrawdown: s.MaxDrawdown,
			Sharpe: s.Sharpe, WinRate: s.WinRate, TradeCount: int32(s.Rounds), HasReport: true,
		}
	}
	// W8a：信任条零值透传=全部「未验证」，判据计算（W8c）落位前前端不得渲染已验证。
	out.TrustBar = &v1.TrustBar{
		BarsTotal: t.TrustBar.BarsTotal, TradingDays: t.TrustBar.TradingDays, TradeCount: t.TrustBar.TradeCount,
		WindowStart: t.TrustBar.WindowStart, WindowEnd: t.TrustBar.WindowEnd,
		CostModel: t.TrustBar.CostModel, FeeBps: t.TrustBar.FeeBps, SlippageBps: t.TrustBar.SlippageBps,
		BlindVerified: t.TrustBar.BlindVerified, PboVerified: t.TrustBar.PboVerified,
		DatasetManifestId: t.TrustBar.DatasetManifestID, DatasetHash: t.TrustBar.DatasetHash,
	}
	return out, nil
}

func (s *BacktestService) GetReport(ctx context.Context, req *v1.GetTaskRequest) (*v1.ReportReply, error) {
	raw, err := s.uc.Report(ctx, int(req.GetId()))
	if err != nil {
		return nil, mapErr(err)
	}
	st, err := toStruct(json.RawMessage(raw))
	if err != nil {
		return nil, err
	}
	return &v1.ReportReply{TaskId: req.GetId(), Report: st}, nil
}

func (s *BacktestService) ListTrades(ctx context.Context, req *v1.ListTradesRequest) (*v1.ListTradesReply, error) {
	rows, total, err := s.uc.Trades(ctx, biz.TradeFilter{
		TaskID: int(req.GetId()), Symbol: req.GetSymbol(), Limit: int(req.GetLimit()), Offset: int(req.GetOffset()),
	})
	if err != nil {
		return nil, mapErr(err)
	}
	out := &v1.ListTradesReply{Total: int32(total)}
	for _, t := range rows {
		out.Trades = append(out.Trades, &v1.Trade{
			Seq: int32(t.Seq), Symbol: t.Symbol, Side: t.Side, Time: fmtTime(t.Time),
			Price: t.Price, Quantity: int32(t.Qty), Amount: t.Amount, Fee: t.Fee,
			Reason: t.Reason, Pnl: t.PnL, RoundId: int32(t.RoundID),
		})
	}
	return out, nil
}

func (s *BacktestService) ShadowStats(ctx context.Context, req *v1.ShadowStatsRequest) (*v1.ShadowStatsReply, error) {
	from, err := day(req.GetStart())
	if err != nil {
		return nil, kerrors.BadRequest("BAD_REQUEST", err.Error())
	}
	to, err := day(req.GetEnd())
	if err != nil {
		return nil, kerrors.BadRequest("BAD_REQUEST", err.Error())
	}
	if !to.IsZero() {
		to = to.AddDate(0, 0, 1)
	}
	st, err := s.uc.ShadowStats(ctx, biz.ShadowFilter{Model: req.GetModel(), PromptVersion: req.GetPromptVersion(), From: from, To: to})
	if err != nil {
		return nil, mapErr(err)
	}
	out := &v1.ShadowStatsReply{Total: int32(st.Total), Pending: int32(st.Pending), Monotonic: st.Monotonic}
	for _, h := range st.Horizons {
		out.Horizons = append(out.Horizons, &v1.HorizonStat{
			Horizon: int32(h.Horizon), Count: int32(h.Count), AvgReturn: h.AvgReturn, WinRate: h.WinRate,
		})
	}
	for _, b := range st.Buckets {
		out.Buckets = append(out.Buckets, &v1.BucketStat{
			Bucket: b.Bucket, Count: int32(b.Count), AvgT1: b.Avg[1], AvgT3: b.Avg[3], AvgT5: b.Avg[5],
		})
	}
	return out, nil
}

func (s *BacktestService) ListIntrospections(ctx context.Context, req *v1.ListIntrospectionsRequest) (*v1.ListIntrospectionsReply, error) {
	rows, err := s.uc.Introspections(ctx, req.GetBook(), int(req.GetLimit()))
	if err != nil {
		return nil, mapErr(err)
	}
	out := &v1.ListIntrospectionsReply{}
	for _, row := range rows {
		out.Items = append(out.Items, toIntro(row))
	}
	return out, nil
}

func (s *BacktestService) RunIntrospection(ctx context.Context, req *v1.RunIntrospectionRequest) (*v1.Introspection, error) {
	d, err := day(req.GetDate())
	if err != nil {
		return nil, kerrors.BadRequest("BAD_REQUEST", err.Error())
	}
	if d.IsZero() {
		if d, err = s.uc.LastClosed(); err != nil {
			return nil, mapErr(err)
		}
	}
	row, err := s.uc.Introspect(ctx, d, req.GetBook())
	if err != nil {
		return nil, mapErr(err)
	}
	return toIntro(row), nil
}

func toIntro(in *biz.Introspection) *v1.Introspection {
	out := &v1.Introspection{
		Id: int64(in.ID), TradeDate: fmtDay(in.TradeDate), Book: in.Book, WindowDays: int32(in.WindowDays),
		SampleCount: int32(in.SampleCount), WinRate: in.WinRate, AvgReturn: in.AvgReturn, MaxDrawdown: in.MaxDrawdown,
		MissedCount: int32(in.MissedCount), Attribution: map[string]int32{}, Triggered: in.Triggered,
		TriggerReason: in.TriggerReason, Note: in.Note, CreatedAt: fmtTime(in.CreatedAt),
	}
	for k, v := range in.Attribution {
		out.Attribution[k] = int32(v)
	}
	if in.TaskID != nil {
		out.TaskId = int64(*in.TaskID)
	}
	out.Narrative = in.Narrative
	out.NarrativeTags = in.NarrativeTags
	return out
}

func (s *BacktestService) ListProposals(ctx context.Context, req *v1.ListProposalsRequest) (*v1.ListProposalsReply, error) {
	rows, err := s.uc.Proposals(ctx, biz.ProposalFilter{Status: req.GetStatus(), Strategy: req.GetStrategy(), Limit: int(req.GetLimit())})
	if err != nil {
		return nil, mapErr(err)
	}
	out := &v1.ListProposalsReply{}
	for _, row := range rows {
		p, err := toProposal(row)
		if err != nil {
			return nil, err
		}
		out.Proposals = append(out.Proposals, p)
	}
	return out, nil
}

func (s *BacktestService) ApproveProposal(ctx context.Context, req *v1.DecideProposalRequest) (*v1.Proposal, error) {
	if err := requireOwner(ctx); err != nil {
		return nil, mapErr(err)
	}
	p, err := s.uc.Approve(ctx, int(req.GetId()), operator(ctx), role(ctx))
	if err != nil {
		return nil, mapErr(err)
	}
	return toProposal(p)
}

func (s *BacktestService) RejectProposal(ctx context.Context, req *v1.DecideProposalRequest) (*v1.Proposal, error) {
	if err := requireOwner(ctx); err != nil {
		return nil, mapErr(err)
	}
	p, err := s.uc.Reject(ctx, int(req.GetId()), operator(ctx), role(ctx), req.GetNote())
	if err != nil {
		return nil, mapErr(err)
	}
	return toProposal(p)
}

func (s *BacktestService) RollbackStrategy(ctx context.Context, req *v1.RollbackStrategyRequest) (*v1.Proposal, error) {
	if err := requireOwner(ctx); err != nil {
		return nil, mapErr(err)
	}
	p, err := s.uc.Rollback(ctx, req.GetName(), operator(ctx), role(ctx))
	if err != nil {
		return nil, mapErr(err)
	}
	return toProposal(p)
}

func toProposal(p *biz.Proposal) (*v1.Proposal, error) {
	base, err := toStruct(json.RawMessage(p.BaseMetrics))
	if err != nil {
		return nil, err
	}
	next, err := toStruct(json.RawMessage(p.NewMetrics))
	if err != nil {
		return nil, err
	}
	out := &v1.Proposal{
		Id: int64(p.ID), Strategy: p.Strategy, BaseParams: p.BaseParams, Params: p.Params, Reason: p.Reason,
		BaseMetrics: base, NewMetrics: next, Status: p.Status, DecidedBy: p.DecidedBy,
		CreatedAt: fmtTime(p.CreatedAt), DecidedAt: fmtTimePtr(p.DecidedAt),
	}
	if p.TaskID != nil {
		out.TaskId = int64(*p.TaskID)
	}
	if p.VersionID != nil {
		out.VersionId = int64(*p.VersionID)
	}
	if p.PrevVersionID != nil {
		out.PrevVersionId = int64(*p.PrevVersionID)
	}
	return out, nil
}

func (s *BacktestService) PeriodReport(ctx context.Context, req *v1.PeriodReportRequest) (*v1.PeriodReportReply, error) {
	d, err := day(req.GetDate())
	if err != nil {
		return nil, kerrors.BadRequest("BAD_REQUEST", err.Error())
	}
	if d.IsZero() {
		d = backtest.Day(time.Now())
	}
	start, end, rep, err := s.uc.PeriodReport(ctx, req.GetPeriod(), d)
	if err != nil {
		return nil, mapErr(err)
	}
	st, err := toStruct(rep)
	if err != nil {
		return nil, err
	}
	return &v1.PeriodReportReply{Period: req.GetPeriod(), Start: fmtDay(start), End: fmtDay(end), Report: st}, nil
}

func (s *BacktestService) Admission(ctx context.Context, req *v1.AdmissionRequest) (*v1.AdmissionReply, error) {
	items, ready, err := s.uc.Admission(ctx, req.GetStrategy())
	if err != nil {
		return nil, mapErr(err)
	}
	out := &v1.AdmissionReply{Strategy: req.GetStrategy(), Ready: ready}
	for _, it := range items {
		out.Items = append(out.Items, &v1.AdmissionItem{Key: it.Key, Title: it.Title, Status: it.Status, Detail: it.Detail})
	}
	return out, nil
}
