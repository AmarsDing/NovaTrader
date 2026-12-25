package factor

import (
	"math"
	"strings"
	"testing"
)

func TestBuiltinWeightTables(t *testing.T) {
	if len(ListWeights()) < 2 {
		t.Fatalf("tables = %v", ListWeights())
	}
	for _, id := range ListWeights() {
		w, err := LoadWeights(id)
		if err != nil {
			t.Fatal(err)
		}
		if w.Name+"_"+w.Version != id || w.Verdict == "" {
			t.Errorf("%s: name %s version %s verdict %q", id, w.Name, w.Version, w.Verdict)
		}
	}
	d, _ := LoadWeights(DailyComposite)
	var keys []string
	for _, f := range d.Factors {
		keys = append(keys, f.Key)
	}
	want, err := GroupEqual(keys)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range d.Map() {
		if math.Abs(v-want[k]) > 1e-9 {
			t.Errorf("%s = %v, evaluated weight was %v", k, v, want[k])
		}
	}
}

func TestWeightsNeedEvidence(t *testing.T) {
	const head = `{"name":"x","version":"v1","sample":{"from":"2022-01-01","to":"2023-01-01"},"factors":[`
	for _, c := range []struct{ body, want string }{
		{`{"key":"a","weight":1}]}`, "no IC evidence"},
		{`{"key":"a","weight":0.5,"ic_mean":0.02,"nw_t":3,"days":300}]}`, "add up"},
		{`{"key":"a","weight":-1}]}`, "bad weight"},
		{`{"key":"a","weight":0},{"key":"a","weight":0}]}`, "duplicate"},
	} {
		if _, err := ParseWeights([]byte(head + c.body)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want %q", c.body, err, c.want)
		}
	}
	if _, err := ParseWeights([]byte(head + `{"key":"a","weight":0,"prior":0.3}]}`)); err != nil {
		t.Errorf("unproven factor with zero weight must load: %v", err)
	}
}
