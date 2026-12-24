package biz

import (
	"context"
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
	ParticipationCap   float64   `json:"participation_cap,omitempty"`   // POV 最大参与率 (<=0.05)
	DisplayQty         int       `json:"display_qty,omitempty"`         // ICEBERG 可见冰山尖端股数
	AggressionTicks    int       `json:"aggression_ticks,omitempty"`    // 价格激进跳数
	MaxReprices        int       `json:"max_reprices,omitempty"`        // LIMIT_SWEEP 残单最大重报价次数
	RepriceIntervalSec int       `json:"reprice_interval_sec,omitempty"`// LIMIT_SWEEP 重报价间隔（秒）
	SweepPriceType     string    `json:"sweep_price_type,omitempty"`    // best5_cancel / opponent / limit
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
	lastDispatchAt time.Time
}

// AlgoExecutor 编排并驱动 TWAP / UVWAP / POV / Iceberg / Limit-Sweep 母单的实时子单拆解、
// 价格笼子钳位（ems.ClampPrice）与 A 股手数校验。
type AlgoExecutor struct {
	mu     sync.Mutex
	placer AlgoOrderPlacer
	now    func() time.Time
	seq    int64
	orders map[string]*algoRuntime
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
func (x *AlgoExecutor) SubmitParent(_ context.Context, req AlgoPlanRequest, q ems.Quote) (AlgoParentOrder, error) {
	if err := validateAlgoRequest(&req, &q); err != nil {
		return AlgoParentOrder{}, err
	}
	x.mu.Lock()
	defer x.mu.Unlock()

	now := x.now()
	pid := strings.TrimSpace(req.ParentID)
	if pid == "" {
		x.seq++
		pid = fmt.Sprintf("algo-%s-%d", strings.ToLower(string(req.Algo)), x.seq)
	}
	if _, exists := x.orders[pid]; exists {
		return AlgoParentOrder{}, fmt.Errorf("%w: algo parent %s already exists", ErrConflict, pid)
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

	x.orders[pid] = rt
	return cloneAlgoParent(rt.parent), nil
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
		if rt.parent.Status == AlgoActive {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)

	var dispatched []Order
	for _, id := range ids {
		rt := x.orders[id]
		if err := x.syncChildrenLocked(ctx, rt); err != nil {
			continue
		}
		if rt.parent.RemainingVolume <= 0 {
			rt.parent.Status = AlgoCompleted
			rt.parent.Reason = "全部成交完成"
			rt.parent.UpdatedAt = now
			continue
		}
		if quoteFn == nil {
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
				rt.parent.Status = AlgoCompleted
				rt.parent.UpdatedAt = now
			}
			continue
		}

		order, perr := x.dispatchChildLocked(ctx, rt, *child, q, now)
		if perr != nil {
			rt.parent.Reason = "子单下单失败: " + perr.Error()
			rt.parent.UpdatedAt = now
			continue
		}
		dispatched = append(dispatched, order)
	}
	return dispatched, nil
}

func (x *AlgoExecutor) syncChildrenLocked(ctx context.Context, rt *algoRuntime) error {
	for _, cid := range rt.parent.ChildOrderIDs {
		if rt.childTerminals[cid] {
			continue
		}
		o, err := x.placer.Get(ctx, cid)
		if err != nil {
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
		}
	}
	return nil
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
			if rt.activeChildID == "" {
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
		c, skip, serr := rt.pov.NextSlice(parentSpec, rt.parent.RemainingVolume, q.MinuteVol, q, rt.parent.NextSliceIndex)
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
	cid := rt.parent.ParentID + "-s" + strconv.Itoa(sliceIdx)
	arrival := rt.parent.ArrivalPrice
	if arrival <= 0 {
		arrival = ems.SelectCageBenchmark(child.Side, q)
	}
	decision := rt.parent.DecisionPrice
	if decision <= 0 {
		decision = arrival
	}
	order, err := x.placer.Place(ctx, PlaceRequest{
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
	rt.parent.DispatchedVolume += child.Volume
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
	if rt.activeChildID != "" && x.placer != nil {
		_, _ = x.placer.Cancel(ctx, rt.activeChildID)
		rt.activeChildID = ""
	}
	rt.parent.Status = AlgoCancelled
	rt.parent.Reason = "母单已撤"
	rt.parent.UpdatedAt = x.now()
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
