package service

import (
	"context"

	v1 "server/api/trade/v1"
	"server/app/trade/internal/biz"
)

// SaveTradeTags 是业务深度方案 N-02：交易人工标签。
func (s *TradeService) SaveTradeTags(ctx context.Context, req *v1.SaveTradeTagsRequest) (*v1.SaveTradeTagsReply, error) {
	if err := s.e.SaveTradeTags(ctx, req.GetAccount(), req.GetKey(), req.GetLabels(), req.GetNote(), req.GetOperator()); err != nil {
		return nil, mapErr(err)
	}
	return &v1.SaveTradeTagsReply{Allowed: biz.TradeLabels}, nil
}
