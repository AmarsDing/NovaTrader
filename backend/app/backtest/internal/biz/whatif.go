package biz

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"
)

// WhatIfShocks 定义外围/宏观/行业压力情景输入（综合升级总方案 §3.4.3 What-If 沙盘）。
type WhatIfShocks struct {
	IndexPct         float64            `json:"index_pct"`         // 如 -0.05 表示大盘跌 5%
	CrudeOilPct      float64            `json:"crude_oil_pct"`     // 如 +0.08 表示原油暴涨 8%
	USDCNHPct        float64            `json:"usdcnh_pct"`        // 如 +0.015 表示离岸人民币贬值 1.5%
	VIXDelta         float64            `json:"vix_delta"`         // 如 +8.0 表示 VIX 跳升 8 点
	RateBps          float64            `json:"rate_bps"`          // 如 +25 表示美债/无风险利率上行 25bps
	SectorShocks     map[string]float64 `json:"sector_shocks,omitempty"`
	LiquidityHaircut float64            `json:"liquidity_haircut"` // 极端流动性折价滑点 (0..0.10)
}

type WhatIfPosition struct {
	Symbol   string   `json:"symbol"`
	Name     string   `json:"name,omitempty"`
	Sector   string   `json:"sector,omitempty"`
	Quantity int      `json:"quantity"`
	Price    float64  `json:"price"`
	Beta     *float64 `json:"beta,omitempty"` // nil 时按行业/板块默认 Beta 推算
}

type WhatIfRequest struct {
	ScenarioName string           `json:"scenario_name"`
	Book         string           `json:"book"` // paper | live
	Positions    []WhatIfPosition `json:"positions,omitempty"`
	TotalEquity  *float64         `json:"total_equity,omitempty"`
	Shocks       WhatIfShocks     `json:"shocks"`
}

type WhatIfPositionImpact struct {
	Symbol             string             `json:"symbol"`
	Name               string             `json:"name,omitempty"`
	Sector             string             `json:"sector,omitempty"`
	MarketValue        float64            `json:"market_value"`
	StressedPrice      float64            `json:"stressed_price"`
	EstimatedReturnPct float64            `json:"estimated_return_pct"`
	EstimatedPnL       float64            `json:"estimated_pnl"`
	LimitDownLocked    bool               `json:"limit_down_locked"`
	LimitPct           float64            `json:"limit_pct"`
	FactorBreakdown    map[string]float64 `json:"factor_breakdown"`
}

type WhatIfResult struct {
	ScenarioName          string                 `json:"scenario_name"`
	AsOf                  string                 `json:"as_of"`
	Book                  string                 `json:"book"`
	PositionsCount        int                    `json:"positions_count"`
	Degraded              bool                   `json:"degraded"`
	Note                  string                 `json:"note,omitempty"`
	BaseEquity            *float64               `json:"base_equity"`
	StressedEquity        *float64               `json:"stressed_equity"`
	TotalMarketValue      float64                `json:"total_market_value"`
	EstimatedPnL          float64                `json:"estimated_pnl"`
	PortfolioDrawdownPct  *float64               `json:"portfolio_drawdown_pct"`
	LimitDownLockedCount  int                    `json:"limit_down_locked_count"`
	SuggestedR17Tier      string                 `json:"suggested_r17_tier"` // normal | lv1_60pct | lv2_40pct | lv3_20pct_defensive
	Recommendations       []string               `json:"recommendations"`
	Positions             []WhatIfPositionImpact `json:"positions"`
}

type sectorSensitivity struct {
	beta float64
	oil  float64
	fx   float64
	vix  float64
	rate float64
}

func sectorSens(sector string) sectorSensitivity {
	s := strings.ToLower(strings.TrimSpace(sector))
	switch {
	case strings.Contains(s, "油") || strings.Contains(s, "能源") || strings.Contains(s, "coal") || strings.Contains(s, "energy") || strings.Contains(s, "oil"):
		return sectorSensitivity{beta: 0.90, oil: 0.45, fx: -0.10, vix: -0.001, rate: -0.0001}
	case strings.Contains(s, "黄金") || strings.Contains(s, "贵金属") || strings.Contains(s, "gold"):
		return sectorSensitivity{beta: 0.45, oil: 0.15, fx: 0.35, vix: 0.0025, rate: -0.0004}
	case strings.Contains(s, "航空") || strings.Contains(s, "化工") || strings.Contains(s, "aviation") || strings.Contains(s, "chem"):
		return sectorSensitivity{beta: 1.05, oil: -0.35, fx: -0.40, vix: -0.002, rate: -0.0002}
	case strings.Contains(s, "半导体") || strings.Contains(s, "科技") || strings.Contains(s, "ai") || strings.Contains(s, "算力") || strings.Contains(s, "tech") || strings.Contains(s, "semi"):
		return sectorSensitivity{beta: 1.35, oil: -0.08, fx: -0.45, vix: -0.0035, rate: -0.0006}
	case strings.Contains(s, "银行") || strings.Contains(s, "公用") || strings.Contains(s, "红利") || strings.Contains(s, "bank") || strings.Contains(s, "util"):
		return sectorSensitivity{beta: 0.65, oil: -0.02, fx: -0.10, vix: -0.0008, rate: 0.0002}
	case strings.Contains(s, "国债") || strings.Contains(s, "bond") || strings.Contains(s, "treasury"):
		return sectorSensitivity{beta: -0.10, oil: -0.02, fx: 0.05, vix: 0.0015, rate: -0.0008}
	default:
		return sectorSensitivity{beta: 1.05, oil: -0.06, fx: -0.25, vix: -0.002, rate: -0.00025}
	}
}

func aShareLimitPct(symbol string) float64 {
	s := strings.ToUpper(strings.TrimSpace(symbol))
	code := s
	if idx := strings.IndexByte(s, '.'); idx > 0 {
		code = s[:idx]
	}
	if strings.HasPrefix(code, "300") || strings.HasPrefix(code, "301") || strings.HasPrefix(code, "688") || strings.HasPrefix(code, "689") {
		return 0.20
	}
	if strings.HasPrefix(code, "4") || strings.HasPrefix(code, "8") || strings.HasPrefix(code, "920") {
		return 0.30
	}
	return 0.10
}

type latestEquityReader interface {
	LatestEquity(context.Context, string, time.Time) (*float64, error)
}

// RunWhatIf 跑一次确定性组合压力沙盘推演，输出逐票冲击、跌停流动性锁死预警与 R17 降仓建议。
func (uc *Usecase) RunWhatIf(ctx context.Context, req WhatIfRequest) (*WhatIfResult, error) {
	book := strings.ToLower(strings.TrimSpace(req.Book))
	if book == "" {
		book = uc.cfg.Book
	}
	if book == "" {
		book = "paper"
	}
	if req.Shocks.LiquidityHaircut < 0 || req.Shocks.LiquidityHaircut > 0.20 {
		return nil, fmt.Errorf("%w: liquidity_haircut must be in [0, 0.20]", ErrBadRequest)
	}
	scenario := strings.TrimSpace(req.ScenarioName)
	if scenario == "" {
		scenario = "custom_stress_scenario"
	}

	positions := req.Positions
	if len(positions) == 0 {
		if arenaRepo, ok := uc.repo.(ArenaRepo); ok {
			loaded, err := arenaRepo.Positions(ctx, book)
			if err != nil {
				return nil, err
			}
			positions = loaded
		}
	}

	baseEquity := req.TotalEquity
	if baseEquity == nil && uc.repo != nil {
		if latest, ok := uc.repo.(latestEquityReader); ok {
			if value, err := latest.LatestEquity(ctx, book, uc.now()); err == nil {
				baseEquity = value
			}
		} else if eq, err := uc.repo.Equity(ctx, book, time.Time{}, uc.now()); err == nil && len(eq) > 0 {
			v := eq[len(eq)-1].Equity
			baseEquity = &v
		}
	}

	res := &WhatIfResult{
		ScenarioName:     scenario,
		AsOf:             uc.now().UTC().Format(time.RFC3339),
		Book:             book,
		PositionsCount:   len(positions),
		BaseEquity:       baseEquity,
		SuggestedR17Tier: "normal",
		Recommendations:  []string{},
		Positions:        make([]WhatIfPositionImpact, 0, len(positions)),
	}

	if len(positions) == 0 {
		res.Degraded = true
		res.Note = "无持仓样本，无法计算组合压力回撤"
		res.Recommendations = append(res.Recommendations, "当前账本无持仓，建议在输入中提供 positions 或先同步持仓快照")
		return res, nil
	}

	var totalMV, totalPnL float64
	for _, pos := range positions {
		if pos.Quantity <= 0 || pos.Price <= 0 {
			continue
		}
		mv := float64(pos.Quantity) * pos.Price
		totalMV += mv
		sens := sectorSens(pos.Sector)
		beta := sens.beta
		if pos.Beta != nil && !math.IsNaN(*pos.Beta) && !math.IsInf(*pos.Beta, 0) {
			beta = *pos.Beta
		}

		indexEffect := beta * req.Shocks.IndexPct
		oilEffect := sens.oil * req.Shocks.CrudeOilPct
		fxEffect := sens.fx * req.Shocks.USDCNHPct
		vixEffect := sens.vix * req.Shocks.VIXDelta
		rateEffect := sens.rate * req.Shocks.RateBps
		sectorEffect := 0.0
		if req.Shocks.SectorShocks != nil {
			if direct, ok := req.Shocks.SectorShocks[pos.Sector]; ok {
				sectorEffect = direct
			}
		}
		liqEffect := -req.Shocks.LiquidityHaircut

		rawRet := indexEffect + oilEffect + fxEffect + vixEffect + rateEffect + sectorEffect + liqEffect
		limitPct := aShareLimitPct(pos.Symbol)
		lockedDown := false
		clampedRet := rawRet
		if clampedRet <= -limitPct {
			clampedRet = -limitPct
			lockedDown = true
			res.LimitDownLockedCount++
		} else if clampedRet >= limitPct {
			clampedRet = limitPct
		}

		pnl := mv * clampedRet
		totalPnL += pnl
		res.Positions = append(res.Positions, WhatIfPositionImpact{
			Symbol:             strings.ToUpper(strings.TrimSpace(pos.Symbol)),
			Name:               pos.Name,
			Sector:             pos.Sector,
			MarketValue:        round2(mv),
			StressedPrice:      round2(pos.Price * (1.0 + clampedRet)),
			EstimatedReturnPct: math.Round(clampedRet*1e5) / 1e5,
			EstimatedPnL:       round2(pnl),
			LimitDownLocked:    lockedDown,
			LimitPct:           limitPct,
			FactorBreakdown: map[string]float64{
				"index":     math.Round(indexEffect*1e5) / 1e5,
				"oil":       math.Round(oilEffect*1e5) / 1e5,
				"fx":        math.Round(fxEffect*1e5) / 1e5,
				"vix":       math.Round(vixEffect*1e5) / 1e5,
				"rate":      math.Round(rateEffect*1e5) / 1e5,
				"sector":    math.Round(sectorEffect*1e5) / 1e5,
				"liquidity": math.Round(liqEffect*1e5) / 1e5,
			},
		})
	}

	res.PositionsCount = len(res.Positions)
	res.TotalMarketValue = round2(totalMV)
	res.EstimatedPnL = round2(totalPnL)

	denom := totalMV
	if baseEquity != nil && *baseEquity > 0 {
		denom = *baseEquity
		stressed := round2(*baseEquity + totalPnL)
		res.StressedEquity = &stressed
	}
	if denom > 0 {
		dd := math.Round((-totalPnL/denom)*1e5) / 1e5
		if dd < 0 {
			dd = 0
		}
		res.PortfolioDrawdownPct = &dd

		switch {
		case dd >= 0.08 || res.LimitDownLockedCount >= 2:
			res.SuggestedR17Tier = "lv3_20pct_defensive"
			res.Recommendations = append(res.Recommendations, "触发 R17 三级危机预警：建议总仓位降至 ≤20%，切入国债/黄金/尾盘逆回购防御")
		case dd >= 0.05 || res.LimitDownLockedCount >= 1:
			res.SuggestedR17Tier = "lv2_40pct"
			res.Recommendations = append(res.Recommendations, "触发 R17 二级降仓预警：建议压缩高 Beta 仓位至 ≤40%，并对跌停风险标的提前设条件单")
		case dd >= 0.03:
			res.SuggestedR17Tier = "lv1_60pct"
			res.Recommendations = append(res.Recommendations, "触发 R17 一级观察预警：建议总仓位控制在 ≤60%，暂停新开追高卫星单")
		default:
			res.SuggestedR17Tier = "normal"
			res.Recommendations = append(res.Recommendations, "当前压力情景下组合回撤可控，维持常规风控护栏")
		}
	}
	if res.LimitDownLockedCount > 0 {
		res.Recommendations = append(res.Recommendations, fmt.Sprintf("检测到 %d 只持仓可能触及跌停流动性锁死，禁止盘中反复撤重，保留次日竞价逃生预案", res.LimitDownLockedCount))
	}
	return res, nil
}

func round2(v float64) float64 { return math.Round(v*100.0) / 100.0 }
