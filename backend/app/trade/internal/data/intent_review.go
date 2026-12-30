package data

import (
	"context"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"time"

	"server/app/trade/internal/biz"
	"server/ent/decisionplan"
	"server/ent/executionintent"
	"server/ent/ordertrail"
	"server/ent/riskcheck"
	"server/ent/tradefill"
	"server/ent/tradeorder"
)

// ReviewSIMIntent 不触发执行，也不删除幂等键。操作者逐笔核对外部原始证据，
// 数据库反查只能否决，不能单凭“没有记录”自动下结论。
func (r *Repo) ReviewSIMIntent(ctx context.Context, id int, expectedID, expectedHash, actor, evidence string, apply bool) error {
	digest, digestErr := hex.DecodeString(expectedHash)
	if apply && (digestErr != nil || len(digest) != 32 || strings.TrimSpace(evidence) == "" || len(evidence) > 1024) {
		return biz.ErrInvalid
	}
	if id <= 0 || strings.TrimSpace(expectedID) == "" || (apply && (strings.TrimSpace(actor) == "" || len(strings.TrimSpace(evidence)) < 12)) {
		return biz.ErrInvalid
	}
	check := func(c context.Context) error {
		db := r.clientFor(c)
		q := db.ExecutionIntent.Query().Where(executionintent.IDEQ(id), executionintent.BookEQ(biz.BookPaper), executionintent.ClientOrderIDEQ(expectedID), executionintent.StateEQ("unknown"))
		if apply {
			q.ForUpdate()
		}
		item, err := q.Only(c)
		if err != nil {
			return err
		}
		if item.RequestHash == "" || (expectedHash != "" && item.RequestHash != expectedHash) || item.PlanID != "" || item.PlanRevision != 0 {
			return biz.ErrConflict
		}
		if strings.HasPrefix(expectedID, "autosignal-") {
			sig, err := strconv.Atoi(strings.TrimPrefix(expectedID, "autosignal-"))
			if err != nil || sig <= 0 || item.BusinessKey != "autosignal:SIM:default:"+strconv.Itoa(sig) {
				return biz.ErrConflict
			}
			found, err := db.DecisionPlan.Query().Where(decisionplan.SignalIDEQ(sig)).Exist(c)
			if err != nil {
				return err
			}
			if found {
				return fmt.Errorf("%w: 信号已有计划", biz.ErrConflict)
			}
		} else if item.BusinessKey != "order:"+expectedID {
			return biz.ErrConflict
		}
		for _, exists := range []func(context.Context) (bool, error){
			db.TradeOrder.Query().Where(tradeorder.ClientOrderIDEQ(expectedID)).Exist,
			db.TradeFill.Query().Where(tradefill.ClientOrderIDEQ(expectedID)).Exist,
			db.OrderTrail.Query().Where(ordertrail.ClientOrderIDEQ(expectedID)).Exist,
			db.RiskCheck.Query().Where(riskcheck.ClientOrderIDEQ(expectedID)).Exist,
		} {
			found, err := exists(c)
			if err != nil {
				return err
			}
			if found {
				return fmt.Errorf("%w: 存在关联记录，禁止按未执行处理", biz.ErrConflict)
			}
		}
		if !apply {
			return nil
		}
		n, err := db.ExecutionIntent.Update().Where(executionintent.IDEQ(id), executionintent.BookEQ(biz.BookPaper), executionintent.StateEQ("unknown"), executionintent.RequestHashEQ(item.RequestHash)).SetState("reviewed_no_execution").SetUpdatedAt(time.Now()).SetReason(clipBytes("凭据核对未执行 "+evidence, 256)).Save(c)
		if err != nil {
			return err
		}
		if n != 1 {
			return biz.ErrConflict
		}
		return db.AuditLog.Create().SetActor(actor).SetAction("trade.sim_intent_review").SetTarget(expectedID).SetDetail(fmt.Sprintf("paper #%d unknown -> reviewed_no_execution; request=%s; %s", id, item.RequestHash, evidence)).SetOk(true).SetOutcome("success").Exec(c)
	}
	if !apply {
		return check(ctx)
	}
	return r.WithLedger(ctx, "global", check)
}
