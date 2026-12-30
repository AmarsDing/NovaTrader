package main

import (
	"compress/gzip"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"server/app/datahub/internal/biz"
	"testing"
	"time"
)

func TestArchivePreservesSourceTimeAndRejectClearsLatest(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	s := stats{At: now, Mode: "session", Accepted: true, BJ: 1}
	items := []biz.Snapshot{{Symbol: "920001.BJ", Time: now.Add(-time.Second), Last: 8, Volume: 1687, Amount: 13000}, {Symbol: "600519.SH", Time: now}}
	for range 2 {
		if e := archive(dir, s, items); e != nil {
			t.Fatal(e)
		}
	}
	f, e := os.Open(filepath.Join(dir, now.Format("bj-2006-01-02.jsonl.gz")))
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	z, e := gzip.NewReader(f)
	if e != nil {
		t.Fatal(e)
	}
	defer z.Close()
	d := json.NewDecoder(z)
	for range 2 {
		var a struct {
			Round stats
			BJ    []biz.Snapshot
		}
		if e := d.Decode(&a); e != nil || !a.Round.Accepted || len(a.BJ) != 1 || !items[0].Time.Equal(a.BJ[0].Time) || a.BJ[0].Volume != 1687 {
			t.Fatal(a, e)
		}
	}
	if d.Decode(new(any)) != io.EOF {
		t.Fatal("trailing")
	}
	name := filepath.Join(dir, "latest.json")
	if e := publish(name, []byte("old")); e != nil {
		t.Fatal(e)
	}
	o := observer{dir: dir}
	s.Accepted = false
	o.record(s)
	if b, e := os.ReadFile(name); e != nil || string(b) != "[]" {
		t.Fatal(string(b), e)
	}
}
func TestNoPartialUniverse(t *testing.T) {
	a := &list{symbols: []string{"920123.BJ", "600001.SH", "000001.SZ"}}
	b := &list{symbols: a.symbols[1:]}
	if !plausible(a, a) || plausible(a, b) {
		t.Fatal("missing market")
	}
}
