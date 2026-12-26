package biz

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"server/pkg/ashare"
	"server/pkg/brokerif"
	"server/pkg/ems"
	"server/pkg/symbol"
	"server/pkg/tradecal"
)

// AlgoType 标识交易引擎支持的机构执行算法类型。
type AlgoType string

const (
	AlgoTWAP       AlgoType = "TWAP"
	AlgoUVWAP      AlgoType = "UVWAP"
	AlgoPOV        AlgoType = "POV"
	AlgoIceberg    AlgoType = "ICEBERG"
	AlgoLimitSweep AlgoType = "LIMIT_SWEEP"
)

// AlgoStatus 标识母单状态机当前状态。
type AlgoStatus string

const (
	AlgoActive    AlgoStatus = "active"
	AlgoCompleted AlgoStatus = "completed"
	AlgoCancelled AlgoStatus = "cancelled"
	AlgoFailed    AlgoStatus = "failed"
)

// AlgoOrderPlacer 解耦 AlgoExecutor 与底层下单引擎（*biz.Engine 与 desk 适配器均实现）。
type AlgoOrderPlacer interface {
	Place(ctx context.Context, req PlaceRequest) (Order, error)
	Cancel(ctx context.Context, clientID string) (Order, error)
	Get(ctx context.Context, clientID string) (Order, error)
}

// AlgoPlanRequest 是创建或预览算法母单的统一入参。
type AlgoPlanRequest struct {
	ParentID           string    `json:"parent_id,omitempty"`
	Account            string    `json:"account"`
	Symbol             string    `json:"symbol"`
	Side               string    `json:"side"` // buy / sell
	Algo               AlgoType  `json:"algo"` // TWAP / UVWAP / POV / ICEBERG / LIMIT_SWEEP
	TotalVolume        int       `json:"total_volume"`
	AvailableVolume    int       `json:"available_volume,omitempty"`
	LimitPrice         float64   `json:"limit_price,omitempty"`
	Urgency            float64   `json:"urgency,omitempty"`
	SliceIntervalSec   int       `json:"slice_interval_sec,omitempty"`
	ParticipationCap   float64   `json:"participation_cap,omitempty"`    // POV 最大参与率 (<=0.05)
	DisplayQty         int       `json:"display_qty,omitempty"`          // ICEBERG 可见冰山尖端股数
	AggressionTicks    int       `json:"aggression_ticks,omitempty"`     // 价格激进跳数
	MaxReprices        int       `json:"max_reprices,omitempty"`         // LIMIT_SWEEP 残单最大重报价次数
	RepriceIntervalSec int       `json:"reprice_interval_sec,omitempty"` // LIMIT_SWEEP 重报价间隔（秒）
	SweepPriceType     string    `json:"sweep_price_type,omitempty"`     // best5_cancel / opponent / limit
	StartTime          time.Time `json:"start_time,omitempty"`
	EndTime            time.Time `json:"end_time,omitempty"`
	DecisionPrice      float64   `json:"decision_price,omitempty"`
	Source             string    `json:"source,omitempty"`
	Operator           string    `json:"operator,omitempty"`
	SignalID           string    `json:"signal_id,omitempty"`
	StrategyVersion    string    `json:"strategy_version,omitempty"`
	ForceExit          bool      `json:"force_exit,omitempty"`
	Quote              ems.Quote `json:"quote,omitempty"`
}

// AlgoPlanPreview 是算法拆单干跑预览（不下单、不动账）。
type AlgoPlanPreview struct {
	Algo        AlgoType         `json:"algo"`
	Symbol      string           `json:"symbol"`
	Side        string           `json:"side"`
	TotalVolume int              `json:"total_volume"`
	SliceCount  int              `json:"slice_count"`
	Slices      []ems.ChildOrder `json:"slices"`
}

// AlgoParentOrder 是运行中的算法母单状态快照。
type AlgoParentOrder struct {
	ParentID           string     `json:"parent_id"`
	Account            string     `json:"account"`
	Symbol             string     `json:"symbol"`
	Side               string     `json:"side"`
	Algo               AlgoType   `json:"algo"`
	Status             AlgoStatus `json:"status"`
	TotalVolume        int        `json:"total_volume"`
	AvailableVolume    int        `json:"available_volume,omitempty"`
	FilledVolume       int        `json:"filled_volume"`
	DispatchedVolume   int        `json:"dispatched_volume"`
	RemainingVolume    int        `json:"remaining_volume"`
	LimitPrice         float64    `json:"limit_price,omitempty"`
	Urgency            float64    `json:"urgency,omitempty"`
	SliceIntervalSec   int        `json:"slice_interval_sec,omitempty"`
	ParticipationCap   float64    `json:"participation_cap,omitempty"`
	DisplayQty         int        `json:"display_qty,omitempty"`
	AggressionTicks    int        `json:"aggression_ticks,omitempty"`
	MaxReprices        int        `json:"max_reprices,omitempty"`
	RepriceIntervalSec int        `json:"reprice_interval_sec,omitempty"`
	SweepPriceType     string     `json:"sweep_price_type,omitempty"`
	DecisionPrice      float64    `json:"decision_price,omitempty"`
	ArrivalPrice       float64    `json:"arrival_price,omitempty"`
	StartTime          time.Time  `json:"start_time"`
	EndTime            time.Time  `json:"end_time,omitempty"`
	Source             string     `json:"source,omitempty"`
	Operator           string     `json:"operator,omitempty"`
	SignalID           string     `json:"signal_id,omitempty"`
	StrategyVersion    string     `json:"strategy_version,omitempty"`
	ForceExit          bool       `json:"force_exit,omitempty"`
	ChildOrderIDs      []string   `json:"child_order_ids,omitempty"`
	NextSliceIndex     int        `json:"next_slice_index"`
	Reason             string     `json:"reason,omitempty"`
	CreatedAt          time.Time  `json:"created_at"`
	UpdatedAt          time.Time  `json:"updated_at"`
}

type algoRuntime struct {
	parent         AlgoParentOrder
	schedule       []ems.ChildOrder // TWAP / UVWAP 预规划切片队列
	schedCursor    int
	carryOverQty   int // TWAP / UVWAP 未成交顺延量（动态追赶）
	pov            *ems.POVScheduler
	iceberg        *ems.IcebergScheduler
	icebergState   *ems.IcebergState
	sweep          *ems.LimitSweepScheduler
	sweepState     *ems.LimitSweepState
	activeChildID  string
	childSynced    map[string]int  // childID -> 上次已同步成交量
	childTerminals map[string]bool // childID -> 是否已按终态结清
	openQty        int             // 在途子单未成交合计：新切片只能用 Remaining-openQty，防止超买超卖
	staleAt        map[string]time.Time
	lastDispatchAt time.Time
	rejects        int       // 连续被拒/失败次数，成功派单后清零
	retryAt        time.Time // 早于此刻不再派单
	needPlan       bool      // 重启恢复后待用实时行情重排剩余切片
	closing        bool      // 母单已结束但仍有在途子单要撤
}

const (
	algoMaxRejects   = 3
	algoRejectWait   = 30 * time.Second
	algoCancelRetry  = 5 * time.Second
	algoSimTail      = 70 * time.Second
	algoMaxParentLen = 52 // 子单号 = 母单号 + "-sNNN"，需落进委托表 64 字符
)

// AlgoStateStore 持久化母单（不含可由子单推导的进度）。未实现时退化为仅内存。
type AlgoStateStore interface {
	SaveAlgoParent(ctx context.Context, parentID string, state []byte) error
	ListAlgoParents(ctx context.Context) (map[string][]byte, error)
}

// AlgoExecutor 编排并驱动 TWAP / UVWAP / POV / Iceberg / Limit-Sweep 母单的实时子单拆解、
// 价格笼子钳位（ems.ClampPrice）与 A 股手数校验。
type AlgoExecutor struct {
	mu     sync.Mutex
	placer AlgoOrderPlacer
	now    func() time.Time
	seq    int64
	orders map[string]*algoRuntime
	store  AlgoStateStore
}

// NewAlgoExecutor 创建算法执行状态机。
func NewAlgoExecutor(placer AlgoOrderPlacer) *AlgoExecutor {
	return &AlgoExecutor{
		placer: placer,
		now:    time.Now,
		orders: map[string]*algoRuntime{},
	}
}

// SetClock 覆盖内部时钟（单测确定性用）。
func (x *AlgoExecutor) SetClock(fn func() time.Time) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if fn != nil {
		x.now = fn
	}
}

func normalizeAlgoType(raw AlgoType) (AlgoType, error) {
	switch AlgoType(strings.ToUpper(strings.TrimSpace(string(raw)))) {
	case AlgoTWAP:
		return AlgoTWAP, nil
	case AlgoUVWAP:
		return AlgoUVWAP, nil
	case AlgoPOV:
		return AlgoPOV, nil
	case AlgoIceberg:
		return AlgoIceberg, nil
	case AlgoLimitSweep:
		return AlgoLimitSweep, nil
	default:
		return "", fmt.Errorf("%w: unsupported algo type %q", ErrInvalid, raw)
	}
}

func validateAlgoRequest(req *AlgoPlanRequest, q *ems.Quote) error {
	req.Symbol = strings.TrimSpace(req.Symbol)
	req.Side = strings.ToLower(strings.TrimSpace(req.Side))
	if req.Side != "buy" && req.Side != "sell" {
		return fmt.Errorf("%w: side must be buy or sell", ErrInvalid)
	}
	parsed, err := symbol.Parse(req.Symbol)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	req.Symbol = parsed.Tongdaxin()
	if req.TotalVolume <= 0 {
		return fmt.Errorf("%w: total_volume must be > 0", ErrInvalid)
	}
	algo, err := normalizeAlgoType(req.Algo)
	if err != nil {
		return err
	}
	req.Algo = algo
	if req.Account == "" {
		req.Account = "SIM"
	} else {
		if _, err := bookOf(req.Account); err != nil {
			return fmt.Errorf("%w: account must be SIM or LIVE", ErrInvalid)
		}
	}
	if req.Source == "" {
		req.Source = "algo"
	}
	req.ParentID = strings.TrimSpace(req.ParentID)
	if len(req.ParentID) > algoMaxParentLen {
		return fmt.Errorf("%w: parent_id too long (max %d)", ErrInvalid, algoMaxParentLen)
	}
	if req.SliceIntervalSec <= 0 {
		req.SliceIntervalSec = 60
	}
	if req.RepriceIntervalSec <= 0 {
		req.RepriceIntervalSec = 15
	}
	if req.MaxReprices <= 0 && req.Algo == AlgoLimitSweep {
		req.MaxReprices = 3
	}
	if q.Symbol == "" {
		q.Symbol = req.Symbol
	}
	return nil
}

// PlanAlgo 纯函数干跑预览：调用 pkg/ems 对应调度器生成合规子单计划（含 ±2% 笼子钳位与手数拆分）。
func PlanAlgo(req AlgoPlanRequest, q ems.Quote) (AlgoPlanPreview, error) {
	if err := validateAlgoRequest(&req, &q); err != nil {
		return AlgoPlanPreview{}, err
	}
	parent := ems.ParentOrder{
		ID:              req.ParentID,
		Symbol:          req.Symbol,
		Side:            brokerif.Side(req.Side),
		TotalVolume:     req.TotalVolume,
		AvailableVolume: req.AvailableVolume,
		LimitPrice:      req.LimitPrice,
		StartTime:       req.StartTime,
		EndTime:         req.EndTime,
		Urgency:         req.Urgency,
	}

	var slices []ems.ChildOrder
	var err error
	interval := time.Duration(req.SliceIntervalSec) * time.Second

	switch req.Algo {
	case AlgoTWAP:
		slices, err = ems.NewTWAPScheduler(interval, req.AggressionTicks).Plan(parent, q)
	case AlgoUVWAP:
		slices, err = ems.NewUVWAPScheduler(interval, nil, req.AggressionTicks).Plan(parent, q)
	case AlgoPOV:
		maxCap := req.ParticipationCap
		if maxCap <= 0 {
			maxCap = ems.DefaultPOVMax
		}
		pov, perr := ems.NewPOVScheduler(0, 0, maxCap, req.AggressionTicks)
		if perr != nil {
			return AlgoPlanPreview{}, fmt.Errorf("%w: %v", ErrInvalid, perr)
		}
		mvol := q.MinuteVol
		if mvol <= 0 {
			mvol = 100_000
		}
		child, skip, serr := pov.NextSlice(parent, parent.TotalVolume, mvol, q, 0)
		if serr != nil {
			err = serr
		} else if child != nil {
			slices = []ems.ChildOrder{*child}
		} else if skip != "" {
			err = fmt.Errorf("pov skipped: %s", skip)
		}
	case AlgoIceberg:
		disp := req.DisplayQty
		if disp <= 0 {
			disp = max(100, req.TotalVolume/5)
		}
		ice, ierr := ems.NewIcebergScheduler(disp, req.AggressionTicks)
		if ierr != nil {
			return AlgoPlanPreview{}, fmt.Errorf("%w: %v", ErrInvalid, ierr)
		}
		slices, err = ice.Plan(parent, q)
	case AlgoLimitSweep:
		sw, serr := ems.NewLimitSweepScheduler(brokerif.PriceType(req.SweepPriceType), req.AggressionTicks, req.MaxReprices, time.Duration(req.RepriceIntervalSec)*time.Second)
		if serr != nil {
			return AlgoPlanPreview{}, fmt.Errorf("%w: %v", ErrInvalid, serr)
		}
		slices, err = sw.Plan(parent, q)
	}
	if err != nil {
		return AlgoPlanPreview{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}

	return AlgoPlanPreview{
		Algo:        req.Algo,
		Symbol:      req.Symbol,
		Side:        req.Side,
		TotalVolume: req.TotalVolume,
		SliceCount:  len(slices),
		Slices:      slices,
	}, nil
}

// SubmitParent 注册一笔算法母单并初始化其 pkg/ems 调度状态机。
func (x *AlgoExecutor) SubmitParent(ctx context.Context, req AlgoPlanRequest, q ems.Quote) (AlgoParentOrder, error) {
	if err := validateAlgoRequest(&req, &q); err != nil {
		return AlgoParentOrder{}, err
	}
	x.mu.Lock()
	defer x.mu.Unlock()

	now := x.now()
	pid := req.ParentID
	if pid == "" {
		// 带时间戳：序号随进程归零，重启后重号会命中旧子单，被当成「已成交」直接结单。
		x.seq++
		pid = fmt.Sprintf("algo-%s-%s-%d", strings.ToLower(string(req.Algo)), now.In(tradecal.Shanghai()).Format("20060102150405"), x.seq)
	}
	if _, exists := x.orders[pid]; exists {
		return AlgoParentOrder{}, fmt.Errorf("%w: algo parent %s already exists", ErrConflict, pid)
	}
	if x.placer != nil {
		if _, err := x.placer.Get(ctx, algoChildID(pid, 0)); err == nil {
			return AlgoParentOrder{}, fmt.Errorf("%w: algo parent %s was already used", ErrConflict, pid)
		} else if !errors.Is(err, ErrNotFound) {
			return AlgoParentOrder{}, err
		}
	}

	start := req.StartTime
	if start.IsZero() {
		start = now
	}
	end := req.EndTime
	if end.IsZero() && (req.Algo == AlgoTWAP || req.Algo == AlgoUVWAP) {
		end = start.Add(30 * time.Minute)
	}

	parentSpec := ems.ParentOrder{
		ID:              pid,
		Symbol:          req.Symbol,
		Side:            brokerif.Side(req.Side),
		TotalVolume:     req.TotalVolume,
		AvailableVolume: req.AvailableVolume,
		LimitPrice:      req.LimitPrice,
		StartTime:       start,
		EndTime:         end,
		Urgency:         req.Urgency,
	}

	arrival := ems.SelectCageBenchmark(parentSpec.Side, q)
	decision := req.DecisionPrice
	if decision <= 0 {
		decision = arrival
	}

	rt := &algoRuntime{
		parent: AlgoParentOrder{
			ParentID:           pid,
			Account:            normalizeAccountName(req.Account),
			Symbol:             req.Symbol,
			Side:               req.Side,
			Algo:               req.Algo,
			Status:             AlgoActive,
			TotalVolume:        req.TotalVolume,
			AvailableVolume:    req.AvailableVolume,
			RemainingVolume:    req.TotalVolume,
			LimitPrice:         req.LimitPrice,
			Urgency:            req.Urgency,
			SliceIntervalSec:   req.SliceIntervalSec,
			ParticipationCap:   req.ParticipationCap,
			DisplayQty:         req.DisplayQty,
			AggressionTicks:    req.AggressionTicks,
			MaxReprices:        req.MaxReprices,
			RepriceIntervalSec: req.RepriceIntervalSec,
			SweepPriceType:     req.SweepPriceType,
			DecisionPrice:      decision,
			ArrivalPrice:       arrival,
			StartTime:          start,
			EndTime:            end,
			Source:             req.Source,
			Operator:           req.Operator,
			SignalID:           req.SignalID,
			StrategyVersion:    req.StrategyVersion,
			ForceExit:          req.ForceExit,
			CreatedAt:          now,
			UpdatedAt:          now,
		},
		childSynced:    map[string]int{},
		childTerminals: map[string]bool{},
	}

	interval := time.Duration(req.SliceIntervalSec) * time.Second
	switch req.Algo {
	case AlgoTWAP:
		slices, err := ems.NewTWAPScheduler(interval, req.AggressionTicks).Plan(parentSpec, q)
		if err != nil {
			return AlgoParentOrder{}, fmt.Errorf("%w: %v", ErrInvalid, err)
		}
		rt.schedule = slices
	case AlgoUVWAP:
		slices, err := ems.NewUVWAPScheduler(interval, nil, req.AggressionTicks).Plan(parentSpec, q)
		if err != nil {
			return AlgoParentOrder{}, fmt.Errorf("%w: %v", ErrInvalid, err)
		}
		rt.schedule = slices
	case AlgoPOV:
		maxCap := req.ParticipationCap
		if maxCap <= 0 {
			maxCap = ems.DefaultPOVMax
		}
		pov, err := ems.NewPOVScheduler(0, 0, maxCap, req.AggressionTicks)
		if err != nil {
			return AlgoParentOrder{}, fmt.Errorf("%w: %v", ErrInvalid, err)
		}
		rt.pov = pov
	case AlgoIceberg:
		disp := req.DisplayQty
		if disp <= 0 {
			disp = max(100, req.TotalVolume/5)
		}
		ice, err := ems.NewIcebergScheduler(disp, req.AggressionTicks)
		if err != nil {
			return AlgoParentOrder{}, fmt.Errorf("%w: %v", ErrInvalid, err)
		}
		st, err := ice.Init(parentSpec)
		if err != nil {
			return AlgoParentOrder{}, fmt.Errorf("%w: %v", ErrInvalid, err)
		}
		rt.iceberg = ice
		rt.icebergState = st
		rt.parent.DisplayQty = st.DisplayQty
		rt.parent.TotalVolume = st.TotalVolume
		rt.parent.RemainingVolume = st.RemainingQty
	case AlgoLimitSweep:
		sw, err := ems.NewLimitSweepScheduler(brokerif.PriceType(req.SweepPriceType), req.AggressionTicks, req.MaxReprices, time.Duration(req.RepriceIntervalSec)*time.Second)
		if err != nil {
			return AlgoParentOrder{}, fmt.Errorf("%w: %v", ErrInvalid, err)
		}
		st, err := sw.Init(parentSpec)
		if err != nil {
			return AlgoParentOrder{}, fmt.Errorf("%w: %v", ErrInvalid, err)
		}
		rt.sweep = sw
		rt.sweepState = st
		rt.parent.TotalVolume = st.TotalVolume
		rt.parent.RemainingVolume = st.RemainingQty
	}

	// 先落库再生效：落不下去的母单重启后会无声消失，留下没人管的子单。
	if err := x.persist(ctx, rt); err != nil {
		return AlgoParentOrder{}, err
	}
	x.orders[pid] = rt
	return cloneAlgoParent(rt.parent), nil
}

func algoChildID(parentID string, slice int) string {
	return parentID + "-s" + strconv.Itoa(slice)
}

func (x *AlgoExecutor) persist(ctx context.Context, rt *algoRuntime) error {
	if x.store == nil {
		return nil
	}
	p := rt.parent
	p.ChildOrderIDs = nil // 由确定性子单号推导
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return x.store.SaveAlgoParent(ctx, p.ParentID, raw)
}

// finish 结束母单：撤掉全部在途子单，撤不掉的由后续 Tick 重试。
func (x *AlgoExecutor) finish(ctx context.Context, rt *algoRuntime, status AlgoStatus, reason string, now time.Time) error {
	rt.parent.Status, rt.parent.Reason, rt.parent.UpdatedAt = status, reason, now
	rt.closing = true
	x.closeChildren(ctx, rt, now)
	return x.persist(ctx, rt)
}

func (x *AlgoExecutor) closeChildren(ctx context.Context, rt *algoRuntime, now time.Time) {
	if x.placer == nil {
		return
	}
	x.syncChildrenLocked(ctx, rt)
	open := 0
	for _, cid := range rt.parent.ChildOrderIDs {
		if rt.childTerminals[cid] {
			continue
		}
		open++
		x.cancelChild(ctx, rt, cid, now)
	}
	if open > 0 {
		x.syncChildrenLocked(ctx, rt)
	}
	rt.closing = rt.openQty > 0
}

func (x *AlgoExecutor) cancelChild(ctx context.Context, rt *algoRuntime, cid string, now time.Time) {
	if rt.staleAt == nil {
		rt.staleAt = map[string]time.Time{}
	}
	if at, ok := rt.staleAt[cid]; ok && now.Before(at.Add(algoCancelRetry)) {
		return
	}
	rt.staleAt[cid] = now
	if _, err := x.placer.Cancel(ctx, cid); err != nil {
		rt.parent.Reason = clipRunes(rt.parent.Reason+"；子单 "+cid+" 撤单失败: "+err.Error(), 180)
	}
}

// reject 记一次派单失败：退避后再试，连续 algoMaxRejects 次即停止母单。
// 不设上限时一张被风控拒绝的母单会每秒生成一张新子单。
func (x *AlgoExecutor) reject(ctx context.Context, rt *algoRuntime, reason string, now time.Time) {
	rt.rejects++
	rt.retryAt = now.Add(algoRejectWait * time.Duration(rt.rejects))
	rt.parent.Reason, rt.parent.UpdatedAt = reason, now
	if rt.rejects >= algoMaxRejects {
		_ = x.finish(ctx, rt, AlgoFailed, clipRunes(fmt.Sprintf("连续 %d 次未能派单，已停止：%s", rt.rejects, reason), 180), now)
	}
}

// Restore 在启动时恢复未完成母单。时间切片类（TWAP/UVWAP/POV）在窗口内用剩余数量
// 继续；冰山与扫单依赖盘口过程状态，不猜，停止并撤掉在途子单，由用户决定是否重下。
func (x *AlgoExecutor) Restore(ctx context.Context) error {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.store == nil || x.placer == nil {
		return nil
	}
	rows, err := x.store.ListAlgoParents(ctx)
	if err != nil {
		return err
	}
	now := x.now()
	for pid, raw := range rows {
		if _, exists := x.orders[pid]; exists {
			continue
		}
		var p AlgoParentOrder
		if err := json.Unmarshal(raw, &p); err != nil || p.ParentID != pid {
			return fmt.Errorf("algo parent %s state unreadable: %v", pid, err)
		}
		// 进度一律由子单重算，持久化的只是申报参数与终态。
		p.FilledVolume, p.DispatchedVolume, p.NextSliceIndex, p.ChildOrderIDs = 0, 0, 0, nil
		p.RemainingVolume = p.TotalVolume
		rt := &algoRuntime{parent: p, childSynced: map[string]int{}, childTerminals: map[string]bool{}}
		for i := 0; ; i++ {
			o, err := x.placer.Get(ctx, algoChildID(pid, i))
			if errors.Is(err, ErrNotFound) {
				break
			}
			if err != nil {
				return err
			}
			rt.parent.ChildOrderIDs = append(rt.parent.ChildOrderIDs, o.ClientOrderID)
			rt.parent.NextSliceIndex = i + 1
			rt.parent.DispatchedVolume += o.Volume
			rt.lastDispatchAt = o.CreatedAt
		}
		x.syncChildrenLocked(ctx, rt)
		x.orders[pid] = rt
		if p.Status != AlgoActive {
			rt.closing = rt.openQty > 0
			continue
		}
		switch p.Algo {
		case AlgoTWAP, AlgoUVWAP:
			rt.needPlan, rt.carryOverQty = true, 0
		case AlgoPOV:
			maxCap := p.ParticipationCap
			if maxCap <= 0 {
				maxCap = ems.DefaultPOVMax
			}
			if rt.pov, err = ems.NewPOVScheduler(0, 0, maxCap, p.AggressionTicks); err != nil {
				return err
			}
		default:
			if rt.parent.RemainingVolume > 0 {
				if err := x.finish(ctx, rt, AlgoFailed, "服务重启中断，剩余数量未继续执行，请核对后重新提交", now); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// replan 用恢复后的剩余数量在 [now, EndTime) 内重排切片。
func (x *AlgoExecutor) replan(rt *algoRuntime, q ems.Quote, now time.Time) error {
	left := rt.parent.RemainingVolume - rt.openQty
	rt.schedule, rt.schedCursor = nil, 0
	if left > 0 {
		spec := ems.ParentOrder{
			ID: rt.parent.ParentID, Symbol: rt.parent.Symbol, Side: brokerif.Side(rt.parent.Side),
			TotalVolume: left, LimitPrice: rt.parent.LimitPrice, Urgency: rt.parent.Urgency,
			StartTime: now, EndTime: rt.parent.EndTime,
		}
		if rt.parent.StartTime.After(now) {
			spec.StartTime = rt.parent.StartTime
		}
		interval := time.Duration(rt.parent.SliceIntervalSec) * time.Second
		var err error
		if rt.parent.Algo == AlgoUVWAP {
			rt.schedule, err = ems.NewUVWAPScheduler(interval, nil, rt.parent.AggressionTicks).Plan(spec, q)
		} else {
			rt.schedule, err = ems.NewTWAPScheduler(interval, rt.parent.AggressionTicks).Plan(spec, q)
		}
		if err != nil {
			return err
		}
	}
	rt.needPlan = false
	return nil
}

// Tick 推进全部活跃算法母单：同步子单成交/终态 → 补充冰山/重报价/顺延未成交 → 获取 L1 行情并派发合规子单。
func (x *AlgoExecutor) Tick(ctx context.Context, now time.Time, quoteFn func(context.Context, string) (ems.Quote, error)) ([]Order, error) {
	if now.IsZero() {
		now = x.now()
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.placer == nil {
		return nil, nil
	}

	ids := make([]string, 0, len(x.orders))
	for id, rt := range x.orders {
		if rt.parent.Status == AlgoActive || rt.closing {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)

	var dispatched []Order
	for _, id := range ids {
		rt := x.orders[id]
		if rt.closing {
			x.closeChildren(ctx, rt, now)
			continue
		}
		rejected := x.syncChildrenLocked(ctx, rt)
		if rt.parent.RemainingVolume <= 0 {
			_ = x.finish(ctx, rt, AlgoCompleted, "全部成交完成", now)
			continue
		}
		if !rt.parent.EndTime.IsZero() && !now.Before(rt.parent.EndTime) {
			// 执行窗口是用户给的硬边界：到点撤掉在途子单，未完成的量如实报告，不再追。
			// 模拟盘按收完的分钟线撮合，末片要等窗口后约一分钟才看得到结果，先等它。
			if rt.openQty > 0 && !strings.EqualFold(rt.parent.Account, "LIVE") && now.Before(rt.parent.EndTime.Add(algoSimTail)) {
				continue
			}
			_ = x.finish(ctx, rt, AlgoCompleted, fmt.Sprintf("执行窗口结束，已成交 %d 股，剩余 %d 股未执行", rt.parent.FilledVolume, rt.parent.RemainingVolume), now)
			continue
		}
		if rejected != "" {
			x.reject(ctx, rt, "子单被拒: "+rejected, now)
			continue
		}
		x.cancelStaleSlices(ctx, rt, now)
		if quoteFn == nil || now.Before(rt.retryAt) {
			continue
		}
		q, err := quoteFn(ctx, rt.parent.Symbol)
		if err != nil {
			continue
		}
		if q.Symbol == "" {
			q.Symbol = rt.parent.Symbol
		}
		if q.At.IsZero() {
			q.At = now
		}
		if rt.needPlan {
			if err := x.replan(rt, q, now); err != nil {
				rt.parent.Reason, rt.parent.UpdatedAt = "重启后重排切片失败: "+err.Error(), now
				continue
			}
		}

		child, cancelActive, reason, err := x.nextSliceLocked(rt, q, now)
		if err != nil {
			rt.parent.Reason = err.Error()
			rt.parent.UpdatedAt = now
			continue
		}
		if cancelActive && rt.activeChildID != "" {
			if _, cerr := x.placer.Cancel(ctx, rt.activeChildID); cerr != nil {
				rt.parent.Reason = "重报价撤单失败: " + cerr.Error()
			} else {
				rt.parent.Reason = reason
			}
			rt.parent.UpdatedAt = now
			continue
		}
		if child == nil {
			if reason == "completed" {
				_ = x.finish(ctx, rt, AlgoCompleted, "切片执行完毕", now)
			}
			continue
		}
		if room := rt.parent.RemainingVolume - rt.openQty; child.Volume > room {
			child.Volume = room
			if rt.parent.Side == "buy" {
				child.Volume, _ = ashare.RoundBuy(rt.parent.Symbol, room)
			}
			if child.Volume <= 0 {
				continue
			}
		}

		order, perr := x.dispatchChildLocked(ctx, rt, *child, q, now)
		if perr != nil {
			if errors.Is(perr, ErrUncertain) || errors.Is(perr, ErrExecutionInterrupted) {
				// 结局未知的子单不能换号重发，也不能装作没发生：停下等人核对。
				_ = x.finish(ctx, rt, AlgoFailed, clipRunes("子单结局未知，已停止并等待核对: "+perr.Error(), 180), now)
				continue
			}
			if rt.parent.Algo == AlgoTWAP || rt.parent.Algo == AlgoUVWAP {
				rt.carryOverQty += child.Volume
			}
			x.reject(ctx, rt, "子单下单失败: "+perr.Error(), now)
			continue
		}
		dispatched = append(dispatched, order)
	}
	return dispatched, nil
}

// cancelStaleSlices 撤掉超过一个切片周期仍未成交的旧切片，其剩余量终态后并入后续切片。
// 不撤会让多张旧价位子单同时挂着，顺延逻辑也永远等不到触发。
func (x *AlgoExecutor) cancelStaleSlices(ctx context.Context, rt *algoRuntime, now time.Time) {
	if rt.parent.Algo != AlgoTWAP && rt.parent.Algo != AlgoUVWAP && rt.parent.Algo != AlgoPOV {
		return
	}
	interval := time.Duration(rt.parent.SliceIntervalSec) * time.Second
	stale := false
	for _, cid := range rt.parent.ChildOrderIDs {
		if rt.childTerminals[cid] {
			continue
		}
		o, err := x.placer.Get(ctx, cid)
		if err != nil || o.Status == StatusCancelling || o.CreatedAt.IsZero() || now.Before(workingDeadline(o, interval)) {
			continue
		}
		x.cancelChild(ctx, rt, cid, now)
		stale = true
	}
	if stale {
		x.syncChildrenLocked(ctx, rt)
	}
}

// syncChildrenLocked 把子单成交与终态并入母单，返回本次新发现的拒单原因（无则为空）。
func (x *AlgoExecutor) syncChildrenLocked(ctx context.Context, rt *algoRuntime) (rejected string) {
	rt.openQty = 0
	for _, cid := range rt.parent.ChildOrderIDs {
		if rt.childTerminals[cid] {
			continue
		}
		o, err := x.placer.Get(ctx, cid)
		if err != nil {
			// 读不到的子单按全额在途占用，宁可少派不可超派。
			rt.openQty = rt.parent.RemainingVolume
			continue
		}
		prevFilled := rt.childSynced[cid]
		delta := o.Filled - prevFilled
		if delta > 0 {
			rt.childSynced[cid] = o.Filled
			rt.parent.FilledVolume += delta
			rt.parent.RemainingVolume = max(0, rt.parent.TotalVolume-rt.parent.FilledVolume)
			if rt.iceberg != nil && rt.icebergState != nil {
				rt.iceberg.OnChildFill(rt.icebergState, delta)
			}
		}
		if o.Status == StatusFilled || o.Status == StatusCancelled || o.Status == StatusRejected {
			rt.childTerminals[cid] = true
			unfilled := o.Volume - o.Filled
			if o.Status == StatusRejected {
				rejected = o.Reason
				if rejected == "" {
					rejected = "未知原因"
				}
			}
			if rt.activeChildID == cid {
				rt.activeChildID = ""
			}
			switch rt.parent.Algo {
			case AlgoTWAP, AlgoUVWAP:
				if unfilled > 0 {
					rt.carryOverQty += unfilled
				}
			case AlgoIceberg:
				if rt.iceberg != nil && rt.icebergState != nil && unfilled > 0 {
					rt.iceberg.OnChildCancel(rt.icebergState)
				}
			case AlgoLimitSweep:
				if rt.sweep != nil && rt.sweepState != nil {
					rt.sweep.OnChildTerminal(rt.sweepState, o.Filled)
				}
			}
			continue
		}
		rt.openQty += o.Volume - o.Filled
	}
	return rejected
}

func (x *AlgoExecutor) nextSliceLocked(rt *algoRuntime, q ems.Quote, now time.Time) (child *ems.ChildOrder, cancelActive bool, reason string, err error) {
	parentSpec := ems.ParentOrder{
		ID:              rt.parent.ParentID,
		Symbol:          rt.parent.Symbol,
		Side:            brokerif.Side(rt.parent.Side),
		TotalVolume:     rt.parent.TotalVolume,
		AvailableVolume: rt.parent.AvailableVolume,
		LimitPrice:      rt.parent.LimitPrice,
		StartTime:       rt.parent.StartTime,
		EndTime:         rt.parent.EndTime,
		Urgency:         rt.parent.Urgency,
	}

	switch rt.parent.Algo {
	case AlgoTWAP, AlgoUVWAP:
		if rt.schedCursor >= len(rt.schedule) {
			if rt.carryOverQty > 0 && rt.parent.RemainingVolume > 0 {
				vol := min(rt.carryOverQty, rt.parent.RemainingVolume)
				if rt.parent.Side == "buy" {
					vol, _ = ashare.RoundBuy(rt.parent.Symbol, vol)
				}
				if vol <= 0 {
					return nil, false, "completed", nil
				}
				rt.carryOverQty = 0
				return clampPlannedSlice(parentSpec, ems.ChildOrder{
					SliceIndex: rt.parent.NextSliceIndex, ScheduledAt: now,
					Symbol: rt.parent.Symbol, Side: parentSpec.Side,
					Volume: vol, PriceType: brokerif.PriceLimit, Algo: string(rt.parent.Algo),
				}, q, rt.parent.AggressionTicks)
			}
			if rt.openQty == 0 {
				return nil, false, "completed", nil
			}
			return nil, false, "waiting_children", nil
		}
		slot := rt.schedule[rt.schedCursor]
		if now.Before(slot.ScheduledAt) {
			return nil, false, "waiting_schedule", nil
		}
		rt.schedCursor++
		vol := slot.Volume + rt.carryOverQty
		rt.carryOverQty = 0
		if vol > rt.parent.RemainingVolume {
			vol = rt.parent.RemainingVolume
		}
		if rt.parent.Side == "buy" {
			vol, _ = ashare.RoundBuy(rt.parent.Symbol, vol)
		}
		if vol <= 0 {
			rt.carryOverQty = slot.Volume // 不足一手，留给下一片合并
			return nil, false, "below_min_lot", nil
		}
		slot.Volume = vol
		slot.SliceIndex = rt.parent.NextSliceIndex
		slot.ScheduledAt = now
		return clampPlannedSlice(parentSpec, slot, q, rt.parent.AggressionTicks)

	case AlgoPOV:
		if !rt.lastDispatchAt.IsZero() && now.Sub(rt.lastDispatchAt) < time.Duration(rt.parent.SliceIntervalSec)*time.Second {
			return nil, false, "interval_cooldown", nil
		}
		c, skip, serr := rt.pov.NextSlice(parentSpec, max(0, rt.parent.RemainingVolume-rt.openQty), q.MinuteVol, q, rt.parent.NextSliceIndex)
		return c, false, skip, serr

	case AlgoIceberg:
		c, skip, serr := rt.iceberg.NextSlice(rt.icebergState, q, now)
		return c, false, skip, serr

	case AlgoLimitSweep:
		act, serr := rt.sweep.NextAction(rt.sweepState, q, now)
		if serr != nil {
			return nil, false, "", serr
		}
		switch act.Kind {
		case "submit":
			return act.Child, false, act.Reason, nil
		case "cancel_and_reprice":
			return nil, true, act.Reason, nil
		case "done":
			return nil, false, "completed", nil
		default:
			return nil, false, act.Reason, nil
		}
	default:
		return nil, false, "", fmt.Errorf("%w: unknown algo %s", ErrInvalid, rt.parent.Algo)
	}
}

func clampPlannedSlice(parent ems.ParentOrder, child ems.ChildOrder, q ems.Quote, aggressionTicks int) (*ems.ChildOrder, bool, string, error) {
	rule, err := ems.RuleForSymbol(parent.Symbol, q.TickSize)
	if err != nil {
		return nil, false, "", err
	}
	bench := ems.SelectCageBenchmark(parent.Side, q)
	if bench <= 0 {
		return nil, false, "", ems.ErrMissingBenchmark
	}
	desired := bench
	if aggressionTicks != 0 {
		if parent.Side == brokerif.Buy {
			desired += float64(aggressionTicks) * rule.TickSize
		} else {
			desired -= float64(aggressionTicks) * rule.TickSize
		}
	}
	if parent.LimitPrice > 0 {
		if parent.Side == brokerif.Buy && desired > parent.LimitPrice {
			desired = parent.LimitPrice
		} else if parent.Side == brokerif.Sell && desired < parent.LimitPrice {
			desired = parent.LimitPrice
		}
	}
	res, err := ems.ClampPrice(parent.Symbol, parent.Side, desired, q)
	if err != nil {
		return nil, false, "", err
	}
	child.Price = res.ClampedPrice
	child.CageClamped = res.Clamped
	child.Reason = res.Reason
	return &child, false, res.Reason, nil
}

func (x *AlgoExecutor) dispatchChildLocked(ctx context.Context, rt *algoRuntime, child ems.ChildOrder, q ems.Quote, now time.Time) (Order, error) {
	sliceIdx := rt.parent.NextSliceIndex
	cid := algoChildID(rt.parent.ParentID, sliceIdx)
	arrival := rt.parent.ArrivalPrice
	if arrival <= 0 {
		arrival = ems.SelectCageBenchmark(child.Side, q)
	}
	decision := rt.parent.DecisionPrice
	if decision <= 0 {
		decision = arrival
	}
	order, err := x.placer.Place(ctx, PlaceRequest{
		// 每张子单一个业务键：默认键取自 SignalID，同一信号的第二张子单会被判成冲突。
		BusinessKey:       "algo:" + cid,
		ClientOrderID:     cid,
		Account:           rt.parent.Account,
		Symbol:            child.Symbol,
		Side:              string(child.Side),
		Price:             child.Price,
		PriceType:         string(child.PriceType),
		Algo:              string(rt.parent.Algo),
		ParentOrderID:     rt.parent.ParentID,
		DecisionPrice:     decision,
		DecisionTime:      rt.parent.CreatedAt,
		ArrivalPrice:      arrival,
		ArrivalBid1:       q.Bid1,
		ArrivalAsk1:       q.Ask1,
		MarketIntervalVol: q.MinuteVol,
		ReferencePrice:    decision,
		ForceExit:         rt.parent.ForceExit,
		Volume:            child.Volume,
		Source:            rt.parent.Source,
		Operator:          rt.parent.Operator,
		SignalID:          rt.parent.SignalID,
		StrategyVersion:   rt.parent.StrategyVersion,
	})
	if err != nil {
		return Order{}, err
	}
	rt.parent.NextSliceIndex++
	rt.parent.ChildOrderIDs = append(rt.parent.ChildOrderIDs, order.ClientOrderID)
	rt.parent.DispatchedVolume += order.Volume
	if order.Status == StatusRejected {
		rt.parent.UpdatedAt = now
		return order, nil // 计数与退避由下一拍 sync 统一处理
	}
	rt.rejects = 0
	if rt.parent.Algo == AlgoTWAP || rt.parent.Algo == AlgoUVWAP {
		rt.carryOverQty += max(0, child.Volume-order.Volume) // 风控缩量部分顺延
	}
	rt.activeChildID = order.ClientOrderID
	rt.lastDispatchAt = now
	rt.parent.UpdatedAt = now
	return order, nil
}

// CancelParent 撤销算法母单并撤掉其仍活动的子单。
func (x *AlgoExecutor) CancelParent(ctx context.Context, parentID string) (AlgoParentOrder, error) {
	x.mu.Lock()
	defer x.mu.Unlock()
	rt, ok := x.orders[strings.TrimSpace(parentID)]
	if !ok {
		return AlgoParentOrder{}, ErrNotFound
	}
	if rt.parent.Status == AlgoActive || rt.closing {
		status := AlgoCancelled
		if rt.parent.Status != AlgoActive {
			status = rt.parent.Status
		}
		if err := x.finish(ctx, rt, status, "母单已撤", x.now()); err != nil {
			return cloneAlgoParent(rt.parent), err
		}
	}
	return cloneAlgoParent(rt.parent), nil
}

// GetParent 按母单 ID 查询状态副本。
func (x *AlgoExecutor) GetParent(parentID string) (AlgoParentOrder, bool) {
	x.mu.Lock()
	defer x.mu.Unlock()
	rt, ok := x.orders[strings.TrimSpace(parentID)]
	if !ok {
		return AlgoParentOrder{}, false
	}
	return cloneAlgoParent(rt.parent), true
}

// ListParents 列出指定账户（空则返回全部）的算法母单快照，按创建时间倒序。
func (x *AlgoExecutor) ListParents(account string) []AlgoParentOrder {
	x.mu.Lock()
	defer x.mu.Unlock()
	wantAcct := strings.ToUpper(strings.TrimSpace(account))
	out := make([]AlgoParentOrder, 0, len(x.orders))
	for _, rt := range x.orders {
		if wantAcct != "" && !strings.EqualFold(rt.parent.Account, wantAcct) {
			continue
		}
		out = append(out, cloneAlgoParent(rt.parent))
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].ParentID > out[j].ParentID
		}
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	return out
}

func cloneAlgoParent(p AlgoParentOrder) AlgoParentOrder {
	if len(p.ChildOrderIDs) > 0 {
		p.ChildOrderIDs = append([]string(nil), p.ChildOrderIDs...)
	}
	return p
}
