package data

import (
	"fmt"
	"server/app/datahub/internal/biz"
	"strings"
	"testing"
	"time"
)

func TestSecurityObservationsAreNotGuessed(t *testing.T) {
	now := time.Date(2026, 12, 30, 16, 0, 0, 0, shanghaiLoc())
	parse := func(status, date, vol, amount string, dup bool) ([]biz.Security, error) {
		f := make([]string, 33)
		f[0] = "*ST样本"
		f[3] = "12"
		f[8] = vol
		f[9] = amount
		f[30] = date
		f[31] = "15:01:00"
		f[32] = status
		s := "var hq_str_sh600519=\"" + strings.Join(f, ",") + "\";"
		if dup {
			s += s
		}
		return sinaSecurityBlock(s, []string{"sh600519"}, map[string]string{"600519.SH": "样本"}, now, now)
	}
	d := now.Format(time.DateOnly)
	v, err := parse("03", d, "0", "0", false)
	if err != nil || len(v) != 1 || !v[0].Suspended || !v[0].ST {
		t.Fatal(v, err)
	}
	for _, x := range [][4]string{{"03", d, "1", "0"}, {"00", d, "0", "0"}, {"00", "2026-12-29", "100", "1200"}, {"00", d, "100", "NaN"}, {"08", d, "1", "12"}} {
		if _, err := parse(x[0], x[1], x[2], x[3], false); err == nil {
			t.Fatal(x)
		}
	}
	if _, err := parse("00", d, "100", "1200", true); err == nil {
		t.Fatal("duplicate accepted")
	}
}
func TestSinaEndpointsAndSessionConservation(t *testing.T) {
	d := time.Date(2026, 12, 30, 0, 0, 0, 0, shanghaiLoc())
	sample := func(at string) string {
		return fmt.Sprintf(`{"day":"2026-12-30 %s:00","open":"10","high":"10","low":"10","close":"10","volume":"100","amount":"1000"}`, at)
	}
	raw := func(ts ...string) []byte {
		var a []string
		for _, s := range ts {
			a = append(a, sample(s))
		}
		return []byte(`{"result":{"status":{"code":0},"data":[` + strings.Join(a, ",") + "]}}")
	}
	ref := biz.Bar{Time: d, Open: 10, High: 10, Low: 10, Close: 10, Volume: 500, Amount: 5000}
	x, err := ParseSinaSession(raw("09:31", "09:32", "11:30", "13:01", "15:00"), ref)
	if err != nil || len(x) != 5 || x[0].Time.Format("15:04") != "09:30" || x[2].Time.Format("15:04") != "11:29" || x[3].Time.Format("15:04") != "13:00" || x[4].Time.Format("15:04") != "14:59" {
		t.Fatal(x, err)
	}
	if f := fiveMinuteBars(x); len(f) != 4 || f[0].Volume != 200 || f[0].Amount != 2000 || f[3].Time.Format("15:04") != "14:55" {
		t.Fatal(f)
	}
	for _, bad := range [][]string{{"09:31", "09:31", "11:30", "13:01", "15:00"}, {"09:31", "09:32", "11:31", "13:01", "15:00"}, {"09:31", "09:32", "11:30", "13:01"}} {
		if _, err := ParseSinaSession(raw(bad...), ref); err == nil {
			t.Fatal(bad)
		}
	}
}
