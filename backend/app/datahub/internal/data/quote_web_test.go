package data

import (
	"math"
	"strings"
	"testing"
)

func TestParseSina(t *testing.T) {
	body := `var hq_str_sh600519="贵州茅台,1252.900,1258.620,1255.790,1258.000,1242.000,1255.410,1255.790,2516757,3145413157.000,1000,1255.410,300,1255.360,300,1255.100,100,1255.080,1500,1255.000,177,1255.790,500,1255.800,100,1255.930,800,1255.960,2000,1255.980,2026-10-08,15:34:59,00,D|500|627895.00"; var hq_str_sh600002="";`
	items := parseSina(body)
	if len(items) != 1 {
		t.Fatalf("got %d items", len(items))
	}
	s := items[0]
	if s.Symbol != "600519.SH" || s.Last != 1255.79 || s.PreClose != 1258.62 || s.Volume != 2516757 || s.Amount != 3145413157 {
		t.Fatalf("bad snapshot %+v", s)
	}
	if s.Bid[0] != [2]float64{1255.41, 1000} || s.Ask[0] != [2]float64{1255.79, 177} {
		t.Fatalf("bad book bid=%v ask=%v", s.Bid[0], s.Ask[0])
	}
	if s.Time.Format("2006-01-02 15:04:05") != "2026-10-08 15:34:59" {
		t.Fatalf("bad time %v", s.Time)
	}
}

func TestParseTencent(t *testing.T) {
	body := `v_sh600519="1~贵州茅台~600519~1255.79~1258.62~1252.90~25168~12953~12215~1255.41~10~1255.36~3~1255.10~3~1255.08~1~1255.00~15~1255.79~2~1255.80~5~1255.93~1~1255.96~8~1255.98~20~~20261008161457~-2.83~-0.22~1258.00~1242.00~1255.79/25168/3145413157~25168~314541~0.20";`
	items, err := parseTencent(body)
	if err != nil || len(items) != 1 {
		t.Fatalf("got %d items err=%v", len(items), err)
	}
	s := items[0]
	if s.Symbol != "600519.SH" || s.Open != 1252.9 || s.High != 1258 || s.Low != 1242 || s.Volume != 2516800 || s.Amount != 3145413157 {
		t.Fatalf("bad snapshot %+v", s)
	}
	if s.Bid[0] != [2]float64{1255.41, 1000} || s.Ask[0] != [2]float64{1255.79, 200} {
		t.Fatalf("bad book bid=%v ask=%v", s.Bid[0], s.Ask[0])
	}
}

func TestParseTencentShareVolumeAndLotBook(t *testing.T) {
	// 2026-12-29 收盘后两源同一只股票。累计成交量已是股，盘口仍为手。
	body := `v_sh688001="1~华兴源创~688001~30.99~30.47~30.81~6081833~3122203~2959630~30.96~6~30.93~59~30.90~54~30.87~5~30.85~9~30.99~24~31.00~105~31.04~62~31.05~20~31.06~86~~20261229161458~0.52~1.71~31.22~30.00~30.99/6081833/186471565~6081833~18647";`
	sina := parseSina(`var hq_str_sh688001="华兴源创,30.810,30.470,30.990,31.220,30.000,30.960,30.990,6081833,186471565.000,574,30.960,5928,30.930,5440,30.900,480,30.870,900,30.850,2421,30.990,10450,31.000,6200,31.040,1981,31.050,8554,31.060,2026-12-29,15:34:59,00";`)
	items, err := parseTencent(body)
	if err != nil || len(items) != 1 || len(sina) != 1 {
		t.Fatalf("tencent=%d sina=%d err=%v", len(items), len(sina), err)
	}
	s, ref := items[0], sina[0]
	if s.Symbol != ref.Symbol || s.Volume != 6081833 || s.Volume != ref.Volume || s.Amount != ref.Amount ||
		s.Open != ref.Open || s.High != ref.High || s.Low != ref.Low || s.Last != ref.Last || s.PreClose != ref.PreClose {
		t.Fatalf("tencent=%+v sina=%+v", s, ref)
	}
	if len(s.Bid) != 5 || len(s.Ask) != 5 {
		t.Fatalf("bad book bid=%v ask=%v", s.Bid, s.Ask)
	}
	for i := range s.Bid {
		bid := [2]float64{ref.Bid[i][0], math.Round(ref.Bid[i][1]/100) * 100}
		ask := [2]float64{ref.Ask[i][0], math.Round(ref.Ask[i][1]/100) * 100}
		if s.Bid[i] != bid || s.Ask[i] != ask {
			t.Errorf("level %d bid=%v ask=%v want %v %v", i, s.Bid[i], s.Ask[i], bid, ask)
		}
	}
}

func TestParseTencentVolumeUnits(t *testing.T) {
	for _, tc := range []struct {
		name, code, raw, amount, low, high string
		want                               int64
	}{
		{"lots on STAR", "sh688001", "12", "12120", "10", "11", 1200},
		{"shares on main board", "sh600000", "1200", "12120", "10", "11", 1200},
		{"rounded yuan at single price", "sh600000", "201", "2052", "10.21", "10.21", 201},
		{"fractional lots", "sh600000", "12.34", "12340", "10", "11", 1234},
		{"zero volume", "sh688001", "0", "0", "10", "11", 0},
		{"missing amount", "sh688001", "12", "", "10", "11", 1200},
		{"missing low", "sh688001", "12", "120", "", "11", 1200},
		{"inverted range", "sh688001", "12", "120", "11", "10", 1200},
		{"neither fits", "sh688001", "12", "180", "10", "11", 1200},
		{"both fit", "sh688001", "12", "1200", "1", "100", 1200},
		{"index points", "sh000001", "12", "42360", "3500", "3600", 1200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := make([]string, 38)
			f[3], f[30] = tc.low, "20261229101500"
			if f[3] == "" {
				f[3] = "10"
			}
			f[33], f[34], f[35] = tc.high, tc.low, f[3]+"/"+tc.raw+"/"+tc.amount
			items, err := parseTencent(`v_` + tc.code + `="` + strings.Join(f, "~") + `";`)
			if err != nil || len(items) != 1 || items[0].Volume != tc.want {
				t.Fatalf("got %+v err=%v want %d shares", items, err, tc.want)
			}
		})
	}
}
