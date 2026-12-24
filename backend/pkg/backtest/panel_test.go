package backtest

import (
	"bytes"
	"reflect"
	"testing"
	"time"
)

func TestPanelRoundTrip(t *testing.T) {
	m := market(4, 50, 3, true)
	m.NameMap = map[string][]NameSpan{sym: {{Name: "*ST甲", Start: m.Days[0], End: m.Days[9]}, {Name: "甲", Start: m.Days[10]}}}
	m.Lists = map[string]time.Time{sym: m.Days[0]}
	m.Delists = map[string]time.Time{"000001.SZ": m.Days[49]}
	m.Phase = []PhasePoint{{AsOf: at(m.Days[3], 10, 0), Phase: "HOT"}}
	m.Remarks = []string{"口径"}
	m.Daily[sym][7].Amount = 1.0 / 3 // 不能按小数位取整的列走原始位
	p, err := EncodePanel(m)
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodePanel(p)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Daily, m.Daily) || !reflect.DeepEqual(got.Minute, m.Minute) {
		t.Fatal("行情没有无损还原")
	}
	if !reflect.DeepEqual(got.NameMap, m.NameMap) || !reflect.DeepEqual(got.Lists, m.Lists) || !reflect.DeepEqual(got.Delists, m.Delists) ||
		!reflect.DeepEqual(got.Phase, m.Phase) || !reflect.DeepEqual(got.Days, m.Days) || !reflect.DeepEqual(got.Remarks, m.Remarks) {
		t.Fatalf("元数据没有还原: %+v", got.NameMap)
	}
	if again, _ := EncodePanel(got); !bytes.Equal(p, again) {
		t.Fatal("编码不确定，数据哈希无法复现")
	}
	c := breakoutCfg(m, Freq1m, 30)
	if a, b := mustRun(t, c, m), mustRun(t, c, got); a.DataHash != b.DataHash || a.FillsHash != b.FillsHash {
		t.Fatal("还原后的回测结果不同")
	}
	for _, bad := range [][]byte{nil, []byte("NTP1"), p[:len(p)/2]} {
		if _, err := DecodePanel(bad); err == nil {
			t.Fatal("损坏的面板必须报错")
		}
	}
}
