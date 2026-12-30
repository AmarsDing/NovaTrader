package biz

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"server/pkg/ashare"
	"server/pkg/brokerif"
	"server/pkg/brokerif/sim"
	"server/pkg/events"
	"server/pkg/productmode"
	"server/pkg/symbol"
	"server/pkg/tradecal"

	"github.com/go-kratos/kratos/v2/log"
)

// Settings 是模拟撮合和实盘门槛。
type Settings struct {
	InitialCash       float64
	PaperDaysRequired int
	Fee               ashare.Fee
	Match             sim.MatchRule
	// LiveEnabled/BrokerConnected 是 LIVE 出口双闸，读取统一收口在 data.NewSettings
	// （M13-T03）：默认 false → fail-closed，conf 不提供开关，SIM 链不受影响。
	// LiveEnabled 的持久值（strategy_config 键 app.trade.live.enabled）与 setter
	// 由 T05 落地；BrokerConnected 只允许经核验的 broker 适配链置位（无配置/界面旁路）。
	LiveEnabled     bool
	BrokerConnected bool // Only a verified broker adapter may set this; no config/UI bypass.
	// WorkTimeout 是盯盘限价单未成交多久后撤掉剩余。默认 60 秒。
	WorkTimeout time.Duration
	// ChaseMax 是超时后最多重报几次。默认 2。
	ChaseMax int
	// ChaseCap 是相对第一张单价格的追价幅度，0.005 表示 0.5%。
	ChaseCap float64
}

func (s Settings) norm() Settings {
	if s.InitialCash <= 0 {
		s.InitialCash = 1_000_000
	}
	if s.PaperDaysRequired < 20 {
		s.PaperDaysRequired = 20
	}
	if s.Fee == (ashare.Fee{}) {
		s.Fee = ashare.DefaultFee()
	}
	if s.Match.VolumeCap == 0 && s.Match.SlippageTicks == 0 && s.Match.LimitFill == "" {
		s.Match = sim.DefaultMatchRule()
	}
	if s.WorkTimeout <= 0 {
		s.WorkTimeout = 60 * time.Second
	}
	if s.ChaseMax <= 0 {
		s.ChaseMax = 2
	}
	if s.ChaseCap <= 0 {
		s.ChaseCap = 0.005
	}
	return s
}

// Engine 串行处理一个进程内的委托。每次变化一次 Commit。
type Engine struct {
	store                 Store
	risk                  Checker
	set                   Settings
	liveBroker            LiveBroker // 统一实盘出口（MiniQMT 主 / 东财文件单 emfile 备）；nil 时 LIVE 出口 fail-closed
	liveBlocked           string     // 通道被准入声明停用的原因；非空时 LIVE 新单直接按此拒绝
	liveStartupReconciled bool       // 实盘连接后是否已通过启动三方对账
	liveLastReconciledAt  time.Time
	liveProofChannel      string
	evidenceOKUntil       time.Time // 运行证据「合格」结论的短缓存，见 runEvidenceReady
	guard                 liveGuard // 实盘在途委托的进程内证据（发单/撤单时刻、退避），见 live_guard.go
	hitl                  *HITLManager
	cashRepo              *CashRepoManager
	algo                  *AlgoExecutor
	mu                    sync.Mutex
	liveGrantMu           sync.Mutex
	now                   func() time.Time
	log                   *log.Helper
	corpActionAt          map[string]time.Time // 各账本上次检查除权登记的时间
}

func NewEngine(store Store, risk Checker, set Settings, logger log.Logger) *Engine {
	e := &Engine{store: store, risk: risk, set: set.norm(), log: log.NewHelper(logger)}
	var overrideStore OverrideLogStore
	if os, ok := store.(OverrideLogStore); ok {
		overrideStore = os
	}
	e.hitl = NewHITLManager(overrideStore, func() time.Time { return e.clock() })
	// 自主等级与宏观旋钮必须跨重启保持：L0/0% 重启后静默回到 L1/100% 等于替用户恢复下单。
	if err := e.hitl.RestoreAutonomy(context.Background()); err != nil {
		e.log.Errorf("autonomy restore failed; stay L0 until readable: %v", err)
	}
	e.cashRepo = NewCashRepoManager(DefaultCashRepoConfig())
	e.algo = NewAlgoExecutor(e)
	if as, ok := store.(AlgoStateStore); ok {
		e.algo.store = as
	}
	e.algo.SetClock(func() time.Time { return e.clock() })
	return e
}

// HITL 返回引擎绑定的人机协同 L0-L3 与 L2 5-Gate 管理器。
func (e *Engine) HITL() *HITLManager { return e.hitl }

// CashRepo 返回引擎绑定的 14:52–15:25 尾盘国债逆回购管理器。
func (e *Engine) CashRepo() *CashRepoManager { return e.cashRepo }

// Algo 返回引擎绑定的机构算法执行器（TWAP/UVWAP/POV/Iceberg/Limit-Sweep）。
func (e *Engine) Algo() *AlgoExecutor { return e.algo }

// HasStore 报告引擎是否已装配持久化账本仓储（供 Runner 判断是否启用启动三方对账门禁）。
func (e *Engine) HasStore() bool { return e != nil && e.store != nil }

// LiveStartupReconciled 返回实盘连接后是否已通过启动三方对账。
func (e *Engine) LiveStartupReconciled() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.liveProofLocked()
}

func (e *Engine) Place(ctx context.Context, req PlaceRequest) (Order, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.placeDurable(ctx, req)
}

// finalCheckPrefix 标出「风控放行后、提交前」最终核验失败的拒单。
const finalCheckPrefix = "提交前最终核验未通过："

func (e *Engine) place(ctx context.Context, req PlaceRequest) (Order, error) {
	req.ClientOrderID = strings.TrimSpace(req.ClientOrderID)
	req.Symbol = strings.TrimSpace(req.Symbol)
	req.Side = strings.ToLower(strings.TrimSpace(req.Side))
	req.Source = strings.ToLower(strings.TrimSpace(req.Source))
	if req.Source == "" {
		req.Source = "auto"
	}
	if req.ClientOrderID == "" || req.Price <= 0 || req.Volume <= 0 {
		return Order{}, fmt.Errorf("%w: 委托字段不完整", ErrInvalid)
	}
	if _, err := symbol.Parse(req.Symbol); err != nil {
		return Order{}, inputRejected{fmt.Errorf("%w: %v", ErrInvalid, err)}
	}
	if req.Side != string(brokerif.Buy) && req.Side != string(brokerif.Sell) {
		return Order{}, inputRejected{fmt.Errorf("%w: 方向只能是 buy 或 sell", ErrInvalid)}
	}
	book, err := bookOf(req.Account)
	if err != nil {
		return Order{}, fmt.Errorf("%w: 账户只能是 SIM 或 LIVE", ErrInvalid)
	}
	if existing, ok, err := e.store.LoadOrder(ctx, req.ClientOrderID); err != nil {
		return Order{}, err
	} else if ok {
		return existing, nil
	}
	if req.Source == "manual" && strings.TrimSpace(req.Operator) == "" {
		return Order{}, inputRejected{fmt.Errorf("%w: 手动下单必须填写操作人", ErrInvalid)}
	}
	if req.SignalID != "" {
		if validator, ok := e.store.(SignalOrderValidator); ok {
			if err := validator.ValidateSignalOrder(ctx, req, book, e.clock()); err != nil {
				return Order{}, err
			}
		}
	}

	cash, err := e.cash(ctx, book)
	if err != nil {
		return Order{}, err
	}
	decisionPx := req.DecisionPrice
	if decisionPx <= 0 {
		decisionPx = req.ReferencePrice
	}
	order := Order{
		ClientOrderID: req.ClientOrderID, Book: book, Symbol: req.Symbol, Side: req.Side,
		Status: StatusSubmitted, Price: req.Price, Volume: req.Volume, Source: req.Source,
		Operator: req.Operator, SignalID: req.SignalID, StrategyVersion: req.StrategyVersion,
		IntentID: req.IntentID, ReferencePrice: req.ReferencePrice,
		PriceType: req.PriceType, Algo: req.Algo, ParentOrderID: req.ParentOrderID,
		DecisionPrice: decisionPx, DecisionTime: req.DecisionTime,
		ArrivalPrice: req.ArrivalPrice, ArrivalBid1: req.ArrivalBid1, ArrivalAsk1: req.ArrivalAsk1,
		IntervalVWAP: req.IntervalVWAP, MarketIntervalVol: req.MarketIntervalVol, ClosePrice: req.ClosePrice,
		Channel: ChannelSim, CreatedAt: e.clock(),
	}
	var trails []Trail

	reject := func(reason string) (Order, error) {
		order.Status = StatusRejected
		order.Reason = reason
		trails = append(trails, Trail{ClientOrderID: order.ClientOrderID, Status: order.Status, Note: reason})
		evs := []Event{{Subject: events.SubjectTradeOrder, Payload: orderPayload(order)}}
		if req.ForceExit && req.Side == string(brokerif.Sell) {
			// 保护性退出发不出去不能只留在委托列表里：持仓仍在裸奔，必须叫人。
			evs = append(evs, e.protectiveBlocked(order, reason))
		}
		if err := e.store.Commit(ctx, Batch{Orders: []Order{order}, Trails: trails, Events: evs}); err != nil {
			return Order{}, err
		}
		return order, nil
	}

	// 公开研究模式不替任何人自动开仓。卖出与人工单不受影响：已有持仓的保护不能因此失效。
	if productmode.Current().Public() && req.Side == string(brokerif.Buy) && req.Source != "manual" {
		return reject("公开研究模式已关闭自动交易")
	}

	if book == BookLive {
		chName := e.liveChannelNameLocked()
		if chName == "" {
			chName = "unconfigured"
		}
		order.Channel = chName
		if e.liveBlocked != "" {
			return reject(e.liveBlocked)
		}
		if !e.set.BrokerConnected {
			return reject("实盘柜台通道尚未接入或未完成对账")
		}
		if !e.set.LiveEnabled {
			return reject("实盘通道未打开")
		}
		// 运行证据是「能不能开始冒险」的闸门。保护性卖出只减少风险，且放行时
		// （GrantLive）已核过证据——昨天漏采一个 30 秒样本不能让今天的止损发不出去。
		if !(req.ForceExit && req.Side == string(brokerif.Sell)) {
			if !e.runEvidenceReady(ctx) {
				return reject("连续真实交易日运行证据未通过；旧paper_days不作为准入依据")
			}
		}
		if e.liveBroker == nil {
			// 三道闸过了但出口没装配是装配缺陷，fail-closed：宁可拒单也不让委托进无法执行的待确认窗。
			return reject("实盘券商出口未装配")
		}
		if !e.liveProofLocked() || order.Channel != e.liveProofChannel {
			return reject("当前实盘通道尚未通过完整三方对账")
		}
	}
	if err := e.prepareDay(ctx, book, true, false); err != nil {
		if errors.Is(err, ErrInvalid) {
			return Order{}, inputRejected{err}
		}
		return Order{}, err
	}
	cash, err = e.cash(ctx, book)
	if err != nil {
		return Order{}, err
	}
	if req.Side == string(brokerif.Buy) && cash.OpenHalted {
		return reject("对账不平，已停止开仓")
	}
	frozenCash, frozenSells, err := e.reserved(ctx, book, order.ClientOrderID, nil)
	if err != nil {
		return Order{}, err
	}
	// HITL 顶层管控强执行：L0 观察镜像禁下单；买单受宏观总仓位旋钮与行业软禁买硬约束。
	if e.hitl != nil {
		aut := e.hitl.GetAutonomy()
		if aut.Level == AutonomyL0 {
			return reject("L0 观察镜像模式：禁止下单，仅记录影子信号")
		}
		if req.Side == string(brokerif.Buy) {
			if req.Sector != "" {
				for _, banned := range aut.BannedSectors {
					if banned != "" && strings.EqualFold(strings.TrimSpace(banned), strings.TrimSpace(req.Sector)) {
						return reject(fmt.Sprintf("行业 %s 已被人工软禁买", req.Sector))
					}
				}
			}
			if aut.MacroMaxPos < 1.0 {
				if aut.MacroMaxPos <= 0 {
					return reject("触及宏观总仓位旋钮上限（上限 0.0%）")
				}
				positions, perr := e.store.ListPositions(ctx, book)
				if perr != nil {
					return Order{}, perr
				}
				holdingsVal := 0.0
				for _, p := range positions {
					if p.Quantity <= 0 {
						continue
					}
					px := p.LastPrice
					if px <= 0 {
						px = p.AvgCost
					}
					holdingsVal += px * float64(p.Quantity)
				}
				totalEquity := cash.Cash + holdingsVal
				if totalEquity > 0 {
					postExposure := holdingsVal + frozenCash + order.Price*float64(order.Volume)
					postPosPct := postExposure / totalEquity
					if postPosPct > aut.MacroMaxPos+1e-9 {
						return reject(fmt.Sprintf("触及宏观总仓位旋钮上限（下单后 %.1f%% > 上限 %.1f%%）", postPosPct*100, aut.MacroMaxPos*100))
					}
				}
			}
		}
	}
	if req.Side == string(brokerif.Buy) {
		n, err := ashare.RoundBuy(req.Symbol, req.Volume)
		if err != nil || n != req.Volume {
			return reject("买入数量不是合法手数")
		}
	}

	out, err := e.risk.Check(ctx, CheckIn{
		ExpectedConfigRevision: req.ExpectedConfigRevision,
		ClientOrderID:          req.ClientOrderID, Account: accountOf(book), Symbol: req.Symbol,
		Side: req.Side, Price: req.Price, Volume: req.Volume, Source: req.Source, Operator: req.Operator,
	})
	if err != nil {
		return reject("风控不可用")
	}
	if !out.Approved {
		reason := out.Reason
		if reason == "" {
			reason = "风控拒绝"
		}
		return reject(reason)
	}
	if out.Volume > 0 && out.Volume < order.Volume {
		order.Volume = out.Volume
		if req.Side == string(brokerif.Buy) {
			n, err := ashare.RoundBuy(req.Symbol, order.Volume)
			if err != nil || n != order.Volume {
				return reject("风控缩量后不是合法手数")
			}
		}
	}
	if req.Side == "buy" && e.frozenBuy(order) > cash.Cash-frozenCash+0.001 {
		return reject("可用资金不足（含在途委托冻结和费用）")
	}

	pos, _, err := e.store.LoadPosition(ctx, book, req.Symbol)
	if err != nil {
		return Order{}, err
	}
	pos.Book = book
	pos.Symbol = req.Symbol
	if req.Side == string(brokerif.Sell) {
		freeSellable := pos.Available - frozenSells[req.Symbol]
		ok, err := ashare.CanSell(req.Symbol, freeSellable, order.Volume)
		if err != nil || !ok {
			return reject("可卖数量不足（含 T+1）")
		}
		// T+0 底仓锁定保护：非强制/风控/T+0 卖单不得击穿 BaseLockedQty。
		allowBaseBreach := req.ForceExit || req.Source == "t0" || req.Source == "risk_exit" || req.Source == "force_exit" || req.Operator == "risk"
		if pos.BaseLockedQty > 0 && !allowBaseBreach && freeSellable-order.Volume < pos.BaseLockedQty {
			return reject(fmt.Sprintf("卖出 %d 股将击穿 T+0 底仓锁定数量（锁定 %d 股，剩余可卖 %d 股）", order.Volume, pos.BaseLockedQty, freeSellable))
		}
	}

	if req.FinalCheck != nil {
		if err := req.FinalCheck(ctx); err != nil {
			// 风控此时已放行并占了预留。只返回错误会让委托不落库，预留要等 5 分钟才被判为从未入账，
			// 期间同账户买入全部被拦；落一条 rejected，下一份快照就能释放。
			return reject(finalCheckPrefix + err.Error())
		}
	}
	if book == BookLive && req.inheritedConfirm {
		// 追价子单沿用原单的人工确认（范围由 inheritsConfirm 限定），直接进入待发出态；
		// 真正发往柜台仍在账本事务之外由调用方完成。
		order.Reason = "沿用原单确认的保护性追价"
		if req.confirmNote != "" {
			order.Reason = req.confirmNote
		}
		if err := e.store.Commit(ctx, Batch{
			Orders: []Order{order},
			Trails: []Trail{{ClientOrderID: order.ClientOrderID, Status: order.Status, Note: order.Reason}},
			Events: []Event{{Subject: events.SubjectTradeOrder, Payload: orderPayload(order)}},
		}); err != nil {
			return Order{}, err
		}
		return order, nil
	}
	if book == BookLive {
		order.Status = StatusPending
		order.Reason = "等待确认"
		if err := e.store.Commit(ctx, Batch{
			Orders: []Order{order},
			Trails: []Trail{{ClientOrderID: order.ClientOrderID, Status: order.Status, Note: order.Reason}},
			Events: []Event{
				{Subject: events.SubjectTradeOrder, Payload: orderPayload(order)},
				{Subject: events.SubjectNotifyDesktop, Payload: confirmPayload(order)},
			},
		}); err != nil {
			return Order{}, err
		}
		return order, nil
	}

	trails = append(trails, Trail{ClientOrderID: order.ClientOrderID, Status: StatusSubmitted, Note: "已接收"})
	batch := Batch{Orders: []Order{order}, Trails: trails, Cash: &cash}
	if req.Quote != nil {
		if err := e.fill(ctx, &batch, &order, pos, *req.Quote); err != nil {
			return Order{}, err
		}
		batch.Orders = []Order{order}
	}
	batch.Events = append(batch.Events, Event{Subject: events.SubjectTradeOrder, Payload: orderPayload(order)})
	if err := e.store.Commit(ctx, batch); err != nil {
		return Order{}, err
	}
	return order, nil
}

// OrderPreviewResult 是干跑回执（W5a）：校验结论 + 估算读数，Accepted=false 时 Reasons 逐条说明。
type OrderPreviewResult struct {
	Accepted    bool
	Reasons     []string
	Symbol      string
	Side        string
	Price       float64
	Volume      int
	Amount      float64
	DistancePct *float64 // 相对 ReferencePrice 的偏离%；缺参考价时为 nil（没取到≠0，不回填 0）。
}

// Preview 干跑校验 + 估算：只读，不持锁、不落单、不动账（W5a PreviewOrder 的 biz 承载）。
// 校验口径与 place 对齐（字段/符号/方向/账户/手动操作人/LIVE 四闸），缺哪条记哪条不短路。
func (e *Engine) Preview(ctx context.Context, req PlaceRequest) (OrderPreviewResult, error) {
	out := OrderPreviewResult{
		Symbol: strings.TrimSpace(req.Symbol),
		Side:   strings.ToLower(strings.TrimSpace(req.Side)),
		Price:  req.Price, Volume: req.Volume,
		Amount: req.Price * float64(req.Volume),
	}
	var reasons []string
	if req.Price <= 0 {
		reasons = append(reasons, "委托价必须为正")
	}
	if req.Volume <= 0 {
		reasons = append(reasons, "委托数量必须为正")
	}
	if out.Symbol != "" {
		if _, err := symbol.Parse(out.Symbol); err != nil {
			reasons = append(reasons, "证券代码不合法: "+err.Error())
		}
	} else {
		reasons = append(reasons, "缺证券代码")
	}
	if out.Side != string(brokerif.Buy) && out.Side != string(brokerif.Sell) {
		reasons = append(reasons, "方向只能是 buy 或 sell")
	}
	book, err := bookOf(req.Account)
	if err != nil {
		reasons = append(reasons, "账户只能是 SIM 或 LIVE")
	}
	if strings.ToLower(strings.TrimSpace(req.Source)) == "manual" && strings.TrimSpace(req.Operator) == "" {
		reasons = append(reasons, "手动下单必须填写操作人")
	}
	if err == nil && book == BookLive {
		if !e.set.BrokerConnected || !e.liveProofLocked() {
			reasons = append(reasons, "实盘柜台通道尚未接入或未完成对账")
		}
		if !e.set.LiveEnabled {
			reasons = append(reasons, "实盘通道未打开")
		}
		evidence, err := e.PaperAdmission(ctx, "SIM", 40)
		if err != nil || !evidence.RunEvidenceReady || evidence.RequiredDays < 20 {
			reasons = append(reasons, "连续真实交易日运行证据未通过")
		}
		if e.liveBroker == nil {
			reasons = append(reasons, "实盘券商出口未装配")
		}
	}
	if req.ReferencePrice > 0 {
		pct := (req.Price - req.ReferencePrice) / req.ReferencePrice * 100
		out.DistancePct = &pct
	}
	out.Accepted = len(reasons) == 0
	out.Reasons = reasons
	return out, nil
}

func (e *Engine) fill(ctx context.Context, batch *Batch, order *Order, pos Position, q Quote) error {
	return e.fillWithPool(ctx, batch, order, pos, q, nil)
}

func (e *Engine) fillWithPool(ctx context.Context, batch *Batch, order *Order, pos Position, q Quote, pool *int) error {
	if order.Book == BookLive {
		return fmt.Errorf("%w: 实盘只能消费柜台回报，不能使用模拟撮合", ErrInvalid)
	}
	if !q.Time.IsZero() && q.Time.Before(order.CreatedAt) {
		return nil
	}
	if order.Status != StatusSubmitted && order.Status != StatusPartial {
		return nil
	}
	remain := order.Volume - order.Filled
	matchRule := e.set.Match
	if pool != nil {
		if *pool <= 0 {
			order.Reason = "本分钟可撮合量已用尽"
			return nil
		}
		if remain > *pool {
			remain = *pool
		}
		// The shared pool already applied the participation ratio once.
		matchRule.VolumeCap = 0
	}
	side := brokerif.Side(order.Side)
	got := sim.Match(order.Symbol, side, remain, pos.Available, order.Price, sim.Quote{
		Open: q.Open, High: q.High, Low: q.Low, Volume: q.Volume,
		LimitUp: q.LimitUp, LimitDown: q.LimitDown,
	}, matchRule)
	if got.Qty <= 0 {
		order.Reason = got.Reason
		return nil
	}
	cash := *batch.Cash
	qty := got.Qty
	if side == brokerif.Buy {
		frozen, _, err := e.reserved(ctx, order.Book, order.ClientOrderID, batch.Orders)
		if err != nil {
			return err
		}
		qty = afford(e.set.Fee, cash.Cash-frozen, order.Symbol, qty, got.Price)
		if qty <= 0 {
			order.Reason = "资金不足"
			return nil
		}
	}
	amount := got.Price * float64(qty)
	prior, err := e.orderFills(ctx, *order)
	if err != nil {
		return err
	}
	fee := e.incrementalFee(prior, amount, side == brokerif.Sell)
	bookFill(&cash, &pos, order.Side, qty, got.Price, fee)
	if q.Close > 0 {
		pos.LastPrice = q.Close
	} else {
		pos.LastPrice = got.Price
	}
	order.Filled += qty
	if pool != nil {
		*pool -= qty
	}
	if order.Filled >= order.Volume {
		order.Status = StatusFilled
		order.Reason = ""
	} else {
		order.Status = StatusPartial
		order.Reason = "部分成交"
	}
	*batch.Cash = cash
	batch.Positions = upsertPos(batch.Positions, pos)
	fill := Fill{
		ClientOrderID: order.ClientOrderID, Book: order.Book, Symbol: order.Symbol, Side: order.Side,
		Qty: qty, Price: got.Price, Amount: amount, Fee: fee,
		SignalID: order.SignalID, StrategyVersion: order.StrategyVersion, CreatedAt: e.clock(),
	}
	batch.Fills = append(batch.Fills, fill)
	batch.Trails = append(batch.Trails, Trail{ClientOrderID: order.ClientOrderID, Status: order.Status, Note: order.Reason})
	batch.Events = append(batch.Events, Event{Subject: events.SubjectTradeFill, Payload: fill})
	// 整单成交后归因一次；部分成交后撤单的归因见 cancelOrder/chase。
	if order.Status == StatusFilled {
		if tcaEv, ok := buildTCAEvent(*order, append(prior, fill), pos.LastPrice, e.clock()); ok {
			batch.Events = append(batch.Events, tcaEv)
		}
	}
	return nil
}

func afford(fee ashare.Fee, cash float64, sym string, want int, price float64) int {
	acc := sim.NewAccount(cash, fee)
	return acc.Affordable(sym, want, price)
}

func upsertPos(list []Position, pos Position) []Position {
	for i := range list {
		if list[i].Symbol == pos.Symbol && list[i].Book == pos.Book {
			list[i] = pos
			return list
		}
	}
	return append(list, pos)
}

func (e *Engine) applyBar(ctx context.Context, account, rawSymbol string, q Quote) ([]Order, error) {
	book, err := bookOf(account)
	if err != nil {
		return nil, fmt.Errorf("%w: 账户只能是 SIM 或 LIVE", ErrInvalid)
	}
	if book == BookLive {
		return nil, fmt.Errorf("%w: 实盘不能用K线撮合", ErrInvalid)
	}
	sym := strings.TrimSpace(rawSymbol)
	if err := e.prepareDay(ctx, book, true, false); err != nil {
		return nil, err
	}
	orders, err := e.store.ListOpen(ctx, book, sym)
	if err != nil {
		return nil, err
	}
	if len(orders) == 0 {
		// Holdings still need mark-to-market updates after their opening order
		// has filled. A fresh account timestamp cannot justify a frozen old mark.
		if q.Close > 0 {
			pos, ok, err := e.store.LoadPosition(ctx, book, sym)
			if err != nil {
				return nil, err
			}
			if ok && pos.Quantity > 0 {
				pos.LastPrice = q.Close
				if err := e.store.Commit(ctx, Batch{Positions: []Position{pos}}); err != nil {
					return nil, err
				}
			}
		}
		return nil, nil
	}
	cash, err := e.cash(ctx, book)
	if err != nil {
		return nil, err
	}
	batch := Batch{Cash: &cash}
	var out []Order
	sort.Slice(orders, func(i, j int) bool {
		if orders[i].CreatedAt.Equal(orders[j].CreatedAt) {
			return orders[i].ClientOrderID < orders[j].ClientOrderID
		}
		return orders[i].CreatedAt.Before(orders[j].CreatedAt)
	})
	participation := e.set.Match.VolumeCap
	if participation <= 0 || participation > 1 || math.IsNaN(participation) || math.IsInf(participation, 0) {
		participation = 1
	}
	pool := int(math.Floor(float64(q.Volume) * participation))
	for i := range orders {
		pos, _, err := e.store.LoadPosition(ctx, book, orders[i].Symbol)
		if err != nil {
			return nil, err
		}
		pos = overlay(batch.Positions, pos)
		pos.Book = book
		pos.Symbol = orders[i].Symbol
		if q.Close > 0 {
			pos.LastPrice = q.Close
		}
		if err := e.fillWithPool(ctx, &batch, &orders[i], pos, q, &pool); err != nil {
			return nil, err
		}
		batch.Orders = append(batch.Orders, orders[i])
		out = append(out, orders[i])
	}
	if q.Close > 0 {
		if pos, ok, err := e.store.LoadPosition(ctx, book, sym); err != nil {
			return nil, err
		} else if ok {
			pos = overlay(batch.Positions, pos)
			pos.LastPrice = q.Close
			batch.Positions = upsertPos(batch.Positions, pos)
		}
	}
	for _, order := range out {
		batch.Events = append(batch.Events, Event{Subject: events.SubjectTradeOrder, Payload: orderPayload(order)})
	}
	if err := e.store.Commit(ctx, batch); err != nil {
		return nil, err
	}
	return out, nil
}

func overlay(list []Position, pos Position) Position {
	for _, p := range list {
		if p.Symbol == pos.Symbol && p.Book == pos.Book {
			return p
		}
	}
	return pos
}

func (e *Engine) cancelOrder(ctx context.Context, clientID string) (Order, error) {
	order, ok, err := e.store.LoadOrder(ctx, strings.TrimSpace(clientID))
	if err != nil {
		return Order{}, err
	}
	if !ok {
		return Order{}, ErrNotFound
	}
	if order.Status == StatusPending {
		out, err := e.void(ctx, order, "确认已放弃")
		if err != nil {
			return out, err
		}
		return out, e.noteOrderDecision(ctx, order, nil, "veto")
	}
	// 实盘 cancelling 允许人工再撤：撤单请求可能丢失或被柜台拒绝，不能把人锁在外面。
	recancel := order.Book == BookLive && order.Status == StatusCancelling
	if order.Status != StatusSubmitted && order.Status != StatusPartial && !recancel {
		return Order{}, fmt.Errorf("%w: 当前状态 %s 不能撤单", ErrInvalid, order.Status)
	}
	if order.Book == BookLive {
		// 实盘撤单发往统一实盘通道（出口编排见 Cancel/SweepWorking 公开入口），
		// 本地不预支终态——柜台撤单回报经归并器落定 cancelled。
		if !e.set.BrokerConnected {
			return Order{}, fmt.Errorf("%w: 柜台通道未连接，实盘撤单失败关闭", ErrInvalid)
		}
		if e.liveBroker == nil {
			return Order{}, fmt.Errorf("%w: 实盘券商出口未装配", ErrInvalid)
		}
		return order, nil
	}
	return e.closeOrder(ctx, order, "已撤")
}

// closeOrder 把委托的剩余数量撤掉（模拟撤单，或任一账本的当日有效期届满）并做一次整单 TCA 归因。
func (e *Engine) closeOrder(ctx context.Context, order Order, reason string) (Order, error) {
	order.Status = StatusCancelled
	order.Reason = reason
	evs := []Event{{Subject: events.SubjectTradeOrder, Payload: orderPayload(order)}}
	fills, err := e.orderFills(ctx, order)
	if err != nil {
		return Order{}, err
	}
	pos, _, err := e.store.LoadPosition(ctx, order.Book, order.Symbol)
	if err != nil {
		return Order{}, err
	}
	if tcaEv, ok := buildTCAEvent(order, fills, pos.LastPrice, e.clock()); ok {
		evs = append(evs, tcaEv)
	}
	if err := e.store.Commit(ctx, Batch{
		Orders: []Order{order},
		Trails: []Trail{{ClientOrderID: order.ClientOrderID, Status: order.Status, Note: order.Reason}},
		Events: evs,
	}); err != nil {
		return Order{}, err
	}
	return order, nil
}

func (e *Engine) Get(ctx context.Context, clientID string) (Order, error) {
	order, ok, err := e.store.LoadOrder(ctx, strings.TrimSpace(clientID))
	if err != nil {
		return Order{}, err
	}
	if !ok {
		return Order{}, ErrNotFound
	}
	return order, nil
}

func (e *Engine) Positions(ctx context.Context, account string) ([]Position, error) {
	book, err := bookOf(account)
	if err != nil {
		return nil, fmt.Errorf("%w: 账户只能是 SIM 或 LIVE", ErrInvalid)
	}
	return e.store.ListPositions(ctx, book)
}

// SetPositionBaseLock 在账本事务内设置单只持仓的 T+0 底仓锁定股数与 T+0 预留股数。
func (e *Engine) SetPositionBaseLock(ctx context.Context, account, rawSymbol string, baseLockedQty, t0ReservedQty int) (Position, error) {
	book, err := bookOf(account)
	if err != nil {
		return Position{}, fmt.Errorf("%w: 账户只能是 SIM 或 LIVE", ErrInvalid)
	}
	sym := strings.TrimSpace(rawSymbol)
	if sym == "" || baseLockedQty < 0 || t0ReservedQty < 0 {
		return Position{}, fmt.Errorf("%w: 非法的底仓锁定参数", ErrInvalid)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	var updated Position
	err = e.withLedger(ctx, "global", func(c context.Context) error {
		pos, ok, err := e.store.LoadPosition(c, book, sym)
		if err != nil {
			return err
		}
		if !ok || pos.Quantity <= 0 {
			return fmt.Errorf("%w: 账户 %s 无 %s 持仓", ErrNotFound, accountOf(book), sym)
		}
		if baseLockedQty > pos.Quantity {
			return fmt.Errorf("%w: 底仓锁定 %d 超过持仓 %d", ErrInvalid, baseLockedQty, pos.Quantity)
		}
		if t0ReservedQty > pos.Available {
			return fmt.Errorf("%w: T+0 预留 %d 超过可卖 %d", ErrInvalid, t0ReservedQty, pos.Available)
		}
		pos.BaseLockedQty = baseLockedQty
		pos.T0ReservedQty = t0ReservedQty
		updated = pos
		return e.store.Commit(c, Batch{Positions: []Position{pos}})
	})
	return updated, err
}

func (e *Engine) Account(ctx context.Context, account string) (AccountView, error) {
	book, err := bookOf(account)
	if err != nil {
		return AccountView{}, fmt.Errorf("%w: 账户只能是 SIM 或 LIVE", ErrInvalid)
	}
	return e.view(ctx, book)
}

func (e *Engine) snapshotAccount(ctx context.Context, account string) (AccountView, error) {
	book, err := bookOf(account)
	if err != nil {
		return AccountView{}, fmt.Errorf("%w: 账户只能是 SIM 或 LIVE", ErrInvalid)
	}
	return e.snapshot(ctx, book)
}

func (e *Engine) view(ctx context.Context, book string) (AccountView, error) {
	cash, err := e.cash(ctx, book)
	if err != nil {
		return AccountView{}, err
	}
	pos, err := e.store.ListPositions(ctx, book)
	if err != nil {
		return AccountView{}, err
	}
	view := AccountView{
		Book: book, Cash: cash.Cash, RealizedPnL: cash.RealizedPnL,
		PaperDays: cash.PaperDays, OpenHalted: cash.OpenHalted, HaltReason: cash.HaltReason,
	}
	for _, p := range pos {
		if p.Quantity <= 0 {
			continue
		}
		px := p.LastPrice
		if px <= 0 {
			px = p.AvgCost
		}
		view.Equity += px * float64(p.Quantity)
		view.UnrealizedPnL += (px - p.AvgCost) * float64(p.Quantity)
		view.PositionCount++
	}
	view.Equity += cash.Cash
	return view, nil
}

// RollDay 把当日买入转为可卖，并把模拟盘交易日加一。
func (e *Engine) rollDay(ctx context.Context, account string) (AccountView, error) {
	book, err := bookOf(account)
	if err != nil {
		return AccountView{}, fmt.Errorf("%w: 账户只能是 SIM 或 LIVE", ErrInvalid)
	}
	if err := e.prepareDay(ctx, book, true, true); err != nil {
		return AccountView{}, err
	}
	return e.view(ctx, book)
}

// Reconcile 用外部持仓校正。数量不一致则停止该账本开仓。
func (e *Engine) reconcile(ctx context.Context, account string, remote []RemotePosition) (bool, []string, error) {
	book, err := bookOf(account)
	if err != nil {
		return false, nil, fmt.Errorf("%w: 账户只能是 SIM 或 LIVE", ErrInvalid)
	}
	if err := e.prepareDay(ctx, book, false, false); err != nil {
		e.log.Warnf("day roll before reconcile: %v", err)
	}
	local, err := e.store.ListPositions(ctx, book)
	if err != nil {
		return false, nil, err
	}
	open, err := e.store.ListOpen(ctx, book, "")
	if err != nil {
		return false, nil, err
	}
	frozenSell := map[string]int{}
	for _, o := range open {
		if o.Side == string(brokerif.Sell) && o.Volume > o.Filled {
			frozenSell[o.Symbol] += o.Volume - o.Filled
		}
	}
	want := map[string]RemotePosition{}
	for _, r := range remote {
		want[r.Symbol] = r
	}
	var diffs []string
	moving := e.guard.movingSymbols(open, e.clock())
	hard, settling := false, map[string]bool{}
	note := func(sym string) {
		if book == BookLive && moving[sym] {
			settling[sym] = true
		} else {
			hard = true
		}
	}
	seen := map[string]bool{}
	for _, p := range local {
		if p.Quantity == 0 {
			continue
		}
		seen[p.Symbol] = true
		r, ok := want[p.Symbol]
		if !ok || r.Quantity != p.Quantity || !availableMatches(p, frozenSell[p.Symbol], r.Available) {
			diffs = append(diffs, fmt.Sprintf("%s 本地 %d 外部 %d", p.Symbol, p.Quantity, r.Quantity))
			note(p.Symbol)
		}
	}
	for _, r := range remote {
		if seen[r.Symbol] || r.Quantity == 0 {
			continue
		}
		diffs = append(diffs, fmt.Sprintf("%s 本地 0 外部 %d", r.Symbol, r.Quantity))
		note(r.Symbol)
	}
	cash, err := e.cash(ctx, book)
	if err != nil {
		return false, nil, err
	}
	// 持仓文件与成交回报不是原子快照：刚成交或仍在途的标的先观察 reconcileSettle。
	if e.settleDiffs("2way/", settling, e.clock()) || hard {
		cash.OpenHalted = true
		cash.HaltReason = "持仓对账不平"
	}
	if err := e.store.Commit(ctx, Batch{
		Cash:   &cash,
		Events: []Event{{Subject: events.SubjectTradeReconciliation, Payload: map[string]any{"version": 1, "account_type": accountOf(book), "account_id": "default", "book": book, "halted": cash.OpenHalted, "diffs": diffs, "as_of": e.clock()}}},
	}); err != nil {
		return false, nil, err
	}
	return len(diffs) == 0, diffs, nil
}

func (e *Engine) cash(ctx context.Context, book string) (Cash, error) {
	cash, ok, err := e.store.LoadCash(ctx, book)
	if err != nil {
		return Cash{}, err
	}
	if !ok {
		if book == BookLive {
			return Cash{Book: book}, nil
		}
		return Cash{Book: book, Cash: e.set.InitialCash, DayStartDate: e.clock().In(tradecal.Shanghai()).Format("2006-01-02"), DayStartEquity: e.set.InitialCash}, nil
	}
	cash.Book = book
	return cash, nil
}

// SetClock 覆盖引擎时钟（单测确定性用，与 AlgoExecutor.SetClock 同例）。
func (e *Engine) SetClock(fn func() time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.now = fn
}

func (e *Engine) clock() time.Time {
	if e != nil && e.now != nil {
		return e.now()
	}
	return time.Now()
}

func confirmExpired(order Order, now time.Time) bool {
	if order.CreatedAt.IsZero() {
		return false
	}
	return !now.Before(order.CreatedAt.Add(ConfirmWindow))
}

func confirmPayload(o Order) map[string]any {
	return map[string]any{
		"kind":            "confirm",
		"account":         "LIVE",
		"client_order_id": o.ClientOrderID,
		"symbol":          o.Symbol,
		"side":            o.Side,
		"price":           o.Price,
		"volume":          o.Volume,
		"title":           "实盘委托待确认",
		"body":            fmt.Sprintf("%s %s %d股 @ %.2f", o.Symbol, o.Side, o.Volume, o.Price),
		"need_confirm":    true,
	}
}

// Confirm 把待确认的实盘委托核准为已提交。超时则作废。文件单出口在公开
// 入口 Confirm 的第二段完成（M13-T03：先落 submitted，后写文件，再入账回执）。
//
// refuse 非空表示委托已在本事务内作废：由调用方在提交后返回给用户。若直接当 err
// 返回，账本事务会回滚，作废就不会落库。
func (e *Engine) confirm(ctx context.Context, clientID string) (out Order, refuse, err error) {
	order, ok, err := e.store.LoadOrder(ctx, strings.TrimSpace(clientID))
	if err != nil {
		return Order{}, nil, err
	}
	if !ok {
		return Order{}, nil, ErrNotFound
	}
	if order.Status != StatusPending {
		return Order{}, nil, fmt.Errorf("%w: 当前状态 %s 不能确认", ErrInvalid, order.Status)
	}
	voidWith := func(reason string) (Order, error, error) {
		voided, err := e.void(ctx, order, reason)
		if err != nil {
			return Order{}, nil, err
		}
		return voided, fmt.Errorf("%w: %s", ErrInvalid, reason), nil
	}
	original := order
	if confirmExpired(order, e.clock()) {
		voided, err := e.expireOrder(ctx, order)
		if err != nil {
			return Order{}, nil, err
		}
		return voided, fmt.Errorf("%w: 确认超时作废", ErrInvalid), nil
	}
	if order.Book == BookLive {
		// 下单时过了闸不等于现在还放行：30 秒确认窗内用户可能已收权、停开仓或降到 L0。
		reason, err := e.liveGateRevoked(ctx, order)
		if err != nil {
			return Order{}, nil, err
		}
		if reason != "" {
			return voidWith(reason)
		}
		if !e.set.BrokerConnected {
			return Order{}, nil, fmt.Errorf("%w: 柜台通道未连接", ErrInvalid)
		}
		if !e.liveProofLocked() || order.Channel != e.liveProofChannel {
			return Order{}, nil, fmt.Errorf("%w: 当前实盘通道须重新核对", ErrInvalid)
		}
		if err := e.liveChannelReady(order); err != nil {
			return Order{}, nil, err
		}
	}
	check, err := e.risk.Check(ctx, CheckIn{ClientOrderID: order.ClientOrderID, Account: accountOf(order.Book), Symbol: order.Symbol, Side: order.Side, Price: order.Price, Volume: order.Volume, Source: order.Source, Operator: order.Operator})
	if err != nil || !check.Approved {
		return Order{}, nil, fmt.Errorf("%w: 确认时最新风控未通过", ErrInvalid)
	}
	if check.Volume > 0 && check.Volume < order.Volume {
		if order.Side == string(brokerif.Buy) {
			if n, err := ashare.RoundBuy(order.Symbol, check.Volume); err != nil || n != check.Volume {
				return voidWith("风控缩量后不是合法手数")
			}
		}
		order.Volume = check.Volume
	}
	order.Status = StatusSubmitted
	order.Reason = "已确认"
	if err := e.store.Commit(ctx, Batch{
		Orders: []Order{order},
		Trails: []Trail{{ClientOrderID: order.ClientOrderID, Status: order.Status, Note: order.Reason}},
		Events: []Event{{Subject: events.SubjectTradeOrder, Payload: orderPayload(order)}},
	}); err != nil {
		return Order{}, nil, err
	}
	return order, nil, e.noteOrderDecision(ctx, original, &order, "approve")
}

// ExpireConfirms 作废超过确认窗、或放行条件已被收回的实盘委托。
func (e *Engine) expireConfirms(ctx context.Context) error {
	if e.hitl != nil {
		if err := e.hitl.RestoreAutonomy(ctx); err != nil {
			e.log.Warnf("autonomy still unreadable, staying at L0: %v", err)
		}
	}
	rows, err := e.store.ListByStatus(ctx, StatusPending)
	if err != nil {
		return err
	}
	now := e.clock()
	for _, order := range rows {
		reason := ""
		if confirmExpired(order, now) {
			if _, err := e.expireOrder(ctx, order); err != nil {
				return err
			}
			continue
		} else if order.Book == BookLive {
			if reason, err = e.liveGateRevoked(ctx, order); err != nil {
				return err
			}
		}
		if reason == "" {
			continue
		}
		if _, err := e.void(ctx, order, reason); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) void(ctx context.Context, order Order, reason string) (Order, error) {
	order.Status = StatusCancelled
	order.Reason = reason
	evs := []Event{{Subject: events.SubjectTradeOrder, Payload: orderPayload(order)}}
	if protectiveOrder(order) {
		evs = append(evs, e.protectiveBlocked(order, reason))
	}
	if err := e.store.Commit(ctx, Batch{
		Orders: []Order{order},
		Trails: []Trail{{ClientOrderID: order.ClientOrderID, Status: order.Status, Note: reason}},
		Events: evs,
	}); err != nil {
		return Order{}, err
	}
	return order, nil
}

// recentListLimit 是界面列表返回的最近笔数。算法拆单一天可过百笔，100 笔会把仍可撤的旧单挤出列表。
const recentListLimit = 500

func (e *Engine) Orders(ctx context.Context, account string) ([]Order, error) {
	book, err := bookOf(account)
	if err != nil {
		return nil, fmt.Errorf("%w: 账户只能是 SIM 或 LIVE", ErrInvalid)
	}
	return e.store.ListOrders(ctx, book, recentListLimit)
}

func (e *Engine) Fills(ctx context.Context, account string) ([]Fill, error) {
	book, err := bookOf(account)
	if err != nil {
		return nil, fmt.Errorf("%w: 账户只能是 SIM 或 LIVE", ErrInvalid)
	}
	return e.store.ListFills(ctx, book, recentListLimit)
}

func orderPayload(o Order) map[string]any {
	return map[string]any{
		"client_order_id":  o.ClientOrderID,
		"book":             o.Book,
		"symbol":           o.Symbol,
		"side":             o.Side,
		"status":           o.Status,
		"price":            o.Price,
		"volume":           o.Volume,
		"filled":           o.Filled,
		"reason":           o.Reason,
		"signal_id":        o.SignalID,
		"strategy_version": o.StrategyVersion,
	}
}
