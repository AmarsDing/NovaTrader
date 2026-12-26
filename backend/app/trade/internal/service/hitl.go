package service

import (
	"context"
	"time"

	"server/app/trade/internal/biz"
)

// HITLPending 返回当前等待人工裁决的 L2 异常队列工单（自动先清扫超 180 秒的工单）。
func (s *TradeService) HITLPending(ctx context.Context) ([]biz.HITLTicket, error) {
	if s.e == nil || s.e.HITL() == nil {
		return nil, biz.ErrInvalid
	}
	return s.e.PendingApprovals(ctx)
}

// HITLDecide 对挂起工单执行人工裁决（approve / halve / veto）并记录 human_override_log。
func (s *TradeService) HITLDecide(ctx context.Context, ticketID string, req biz.HITLDecideRequest) (biz.HITLTicket, error) {
	if s.e == nil || s.e.HITL() == nil {
		return biz.HITLTicket{}, biz.ErrInvalid
	}
	return s.e.DecideApproval(ctx, ticketID, req)
}

// HITLOverrideAlpha 返回人机干预超额收益（Override Alpha）与四象限归因报表。
func (s *TradeService) HITLOverrideAlpha(ctx context.Context, filter biz.OverrideAlphaFilter) (biz.OverrideAlphaReport, error) {
	if s.e == nil || s.e.HITL() == nil {
		return biz.OverrideAlphaReport{}, biz.ErrInvalid
	}
	return s.e.HITL().OverrideAlpha(ctx, filter)
}

// InterventionLedger 返回人工干预的三条线账本。
func (s *TradeService) InterventionLedger(ctx context.Context, account string, limit int) (biz.InterventionLedger, error) {
	if s.e == nil || s.e.HITL() == nil {
		return biz.InterventionLedger{}, biz.ErrInvalid
	}
	return s.e.InterventionLedger(ctx, account, limit)
}

// SignalCase 返回一条信号的正反证据。
func (s *TradeService) SignalCase(ctx context.Context, signalID int) (biz.SignalCase, error) {
	if s.e == nil {
		return biz.SignalCase{}, biz.ErrInvalid
	}
	return s.e.SignalCase(ctx, signalID)
}

// HITLAutonomy 返回当前 L0-L3 自主协同等级与宏观仓位旋钮配置。
func (s *TradeService) HITLAutonomy() (biz.AutonomyConfig, error) {
	if s.e == nil || s.e.HITL() == nil {
		return biz.AutonomyConfig{}, biz.ErrInvalid
	}
	return s.e.HITL().GetAutonomy(), nil
}

// SetHITLAutonomy 更新 L0-L3 自主等级与宏观仓位旋钮，并落盘 human_override_log 审计记录。
func (s *TradeService) SetHITLAutonomy(ctx context.Context, cfg biz.AutonomyConfig, actor, reasonCode string) (biz.AutonomyConfig, error) {
	if s.e == nil || s.e.HITL() == nil {
		return biz.AutonomyConfig{}, biz.ErrInvalid
	}
	return s.e.HITL().SetAutonomy(ctx, cfg, actor, reasonCode)
}

// Algo 返回引擎内由 Runner 驱动的算法执行器；引擎未装配时返回空执行器（只读为空，不会下单）。
func (s *TradeService) Algo() *biz.AlgoExecutor {
	if s.e == nil || s.e.Algo() == nil {
		return biz.NewAlgoExecutor(nil)
	}
	return s.e.Algo()
}

// ResolveReconcileHalt 由操作员核对后解除对账停机（必须填写操作人与处置说明，引擎侧留痕）。
func (s *TradeService) ResolveReconcileHalt(ctx context.Context, account, operator, note string) (biz.AccountView, error) {
	if s.e == nil {
		return biz.AccountView{}, biz.ErrInvalid
	}
	return s.e.ResolveReconcileHalt(ctx, account, operator, note)
}

// CashRepoPlan 预览 14:52–15:25 尾盘国债逆回购出借计划（只读干跑，不触碰实盘柜台）。
func (s *TradeService) CashRepoPlan(ctx context.Context, account string, quotes biz.RepoQuotes) (biz.RepoPlanResult, error) {
	if s.e == nil || s.e.CashRepo() == nil {
		return biz.RepoPlanResult{}, biz.ErrInvalid
	}
	if account == "" {
		account = s.e.CashRepo().Config().Account
	}
	acct, err := s.e.Account(ctx, account)
	if err != nil {
		return biz.RepoPlanResult{}, err
	}
	return s.e.CashRepo().Plan(time.Now(), acct.Cash, quotes), nil
}
