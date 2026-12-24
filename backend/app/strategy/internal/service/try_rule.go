package service

import (
	"context"
	"time"

	v1 "server/api/strategy/v1"
)

// TryRule 声明式规则试扫（业务深度方案第三期「一句话选股」）。只读，不出信号。
func (s *StrategyService) TryRule(ctx context.Context, req *v1.TryRuleRequest) (*v1.TryRuleReply, error) {
	res, err := s.uc.TryDecl(ctx, []byte(req.GetCode()), req.GetSymbols(), req.GetFull(), time.Now())
	if err != nil {
		return nil, toErr(err)
	}
	out := &v1.TryRuleReply{Name: res.Name, Title: res.Title, Universe: int32(res.Universe), Matched: int32(res.Matched)}
	for _, h := range res.Hits {
		out.Hits = append(out.Hits, &v1.TryRuleHit{Symbol: h.Symbol, Name: h.Name, Score: h.Score, Entry: h.Entry})
	}
	return out, nil
}
