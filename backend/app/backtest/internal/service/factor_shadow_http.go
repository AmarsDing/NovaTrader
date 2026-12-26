package service

import (
	"errors"
	"net/http"

	"server/app/backtest/internal/biz"
)

func (s *BacktestService) handleFactorShadow(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeBacktestJSON(w, http.StatusMethodNotAllowed, map[string]string{"message": "only GET supported"})
		return
	}
	v, err := s.uc.FactorShadow(r.Context())
	if err != nil {
		writeBacktestJSON(w, http.StatusInternalServerError, map[string]string{"message": err.Error()})
		return
	}
	writeBacktestJSON(w, http.StatusOK, v)
}

func (s *BacktestService) handleStockFactorShadow(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeBacktestJSON(w, http.StatusMethodNotAllowed, map[string]string{"message": "only GET supported"})
		return
	}
	v, err := s.uc.StockFactorShadow(r.Context(), r.URL.Query().Get("symbol"))
	switch {
	case errors.Is(err, biz.ErrBadRequest):
		writeBacktestJSON(w, http.StatusBadRequest, map[string]string{"message": err.Error()})
	case err != nil:
		writeBacktestJSON(w, http.StatusInternalServerError, map[string]string{"message": err.Error()})
	default:
		writeBacktestJSON(w, http.StatusOK, v)
	}
}
