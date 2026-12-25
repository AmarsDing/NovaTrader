package service

import (
	"context"
	"time"

	"server/app/intel/internal/biz"
)

// ImpactToday 返回「今天什么在影响市场」五格与受影响的行业、持仓。
func (s *IntelService) ImpactToday(ctx context.Context, book string, asOf time.Time) (*biz.ImpactToday, error) {
	v, err := s.uc.ImpactToday(ctx, book, asOf)
	return v, mapErr(err)
}

// ImpactCoefs 返回最新一版影响系数。
func (s *IntelService) ImpactCoefs(ctx context.Context, q biz.CoefQuery) (*biz.CoefReport, error) {
	v, err := s.uc.ImpactCoefs(ctx, q)
	return v, mapErr(err)
}

// ImpactCalibration 返回预测成绩单。
func (s *IntelService) ImpactCalibration(ctx context.Context) (*biz.CalibrationReport, error) {
	v, err := s.uc.ImpactCalibration(ctx)
	return v, mapErr(err)
}

// ImpactChain 返回一条事件的传导链与反应曲线。
func (s *IntelService) ImpactChain(ctx context.Context, ref biz.EventRef, asOf time.Time) (*biz.ImpactChain, error) {
	v, err := s.uc.ImpactChain(ctx, ref, asOf)
	return v, mapErr(err)
}

// SaveCompanyExposure 登记公司对宏观变量的暴露。
func (s *IntelService) SaveCompanyExposure(ctx context.Context, e biz.CompanyExposure) error {
	return mapErr(s.uc.SaveCompanyExposure(ctx, e))
}
