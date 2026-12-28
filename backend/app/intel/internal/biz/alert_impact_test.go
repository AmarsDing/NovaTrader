package biz

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func alertOf(t *testing.T, u *Usecase, title string, stocks ...string) map[string]any {
	t.Helper()
	it := &Item{ID: 1, ClusterID: 900, Head: true, Kind: KindAnnouncement, Source: "cninfo", Title: title, PublishTime: flowNow.Add(-time.Hour)}
	s := RuleScore(it)
	s.Importance, s.Sentiment = 4, -0.6
	var links []Link
	for _, c := range stocks {
		links = append(links, Link{TargetType: TargetStock, Target: c, Confidence: 1})
	}
	out := &Scored{}
	if err := u.headEvents(context.Background(), it, s, links, out); err != nil {
		t.Fatal(err)
	}
	if out.Alert == nil {
		t.Fatal("没有告警")
	}
	var m map[string]any
	if err := json.Unmarshal(out.Alert.Payload, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// 有历史样本的公司事件：告警带区间、样本数和动作。
func TestAlertCarriesMeasuredImpact(t *testing.T) {
	u, _ := newHistoryUsecase(t, 160)
	m := alertOf(t, u, "控股股东拟减持不超过3%股份", "600000.SH")
	lo, ok1 := m["impact_low_bp"].(float64)
	hi, ok2 := m["impact_high_bp"].(float64)
	if !ok1 || !ok2 || lo >= hi || lo >= 0 {
		t.Fatalf("impact = %v .. %v", m["impact_low_bp"], m["impact_high_bp"])
	}
	if mid := (lo + hi) / 2; mid > -100 || mid < -600 {
		t.Fatalf("区间中点 %.0f bp，应接近历史平均 -400", mid)
	}
	if m["samples"] != 160.0 || !strings.Contains(m["action"].(string), "不要新开仓") {
		t.Fatalf("samples=%v action=%v", m["samples"], m["action"])
	}
}

// 没有样本、指代不清、行业级事件都不带估计，不能补 0。
func TestAlertOmitsImpactWithoutEvidence(t *testing.T) {
	none, _ := newHistoryUsecase(t, 0)
	many, _ := newHistoryUsecase(t, 160)
	for name, m := range map[string]map[string]any{
		"无样本":  alertOf(t, none, "控股股东拟减持不超过3%股份", "600000.SH"),
		"多只股票": alertOf(t, many, "控股股东拟减持不超过3%股份", "600000.SH", "600001.SH"),
		"宏观事件": alertOf(t, many, "央行宣布下调存款准备金率0.5个百分点", "600000.SH"),
	} {
		for _, k := range []string{"impact_low_bp", "impact_high_bp", "samples"} {
			if v, ok := m[k]; ok {
				t.Errorf("%s: %s = %v", name, k, v)
			}
		}
	}
}
