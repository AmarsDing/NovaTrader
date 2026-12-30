package biz

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"server/pkg/backtest"
)

func shadowArchive(t *testing.T, body string, m shadowManifest) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("NT_FACTOR_SHADOW_HISTORY_DIR", dir)
	var z bytes.Buffer
	w := gzip.NewWriter(&z)
	if _, err := w.Write([]byte("symbol,day,open_fen,high_fen,low_fen,close_fen,shares,amount_yuan\n" + body)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if m.SHA == "" {
		m.SHA = fmt.Sprintf("%x", sha256.Sum256(z.Bytes()))
	}
	m.SourceSHA = fmt.Sprintf("%x", sha256.Sum256([]byte(body)))
	m.Format = "tdx-daily-v1"
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	for name, b := range map[string][]byte{"manifest.json": raw, "history.csv.gz": z.Bytes()} {
		if err := os.WriteFile(filepath.Join(dir, name), b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestShadowWarmupOnlyBeforeGlobalStart(t *testing.T) {
	days := []time.Time{shadowDate("2026-12-21"), shadowDate("2026-12-22"), shadowDate("2026-12-23"), shadowDate("2026-12-24")}
	now := days[3].Add(18 * time.Hour)
	live := map[string][]backtest.DayBar{
		"600001.SH": {{Day: days[1], Open: 21}, {Day: days[3], Open: 32}},
		"600002.SH": {{Day: days[3], Open: 17}},
	}
	shadowArchive(t, "600001.SH,2026-12-18,100,100,100,100,120,120\n"+
		"600001.SH,2026-12-21,101,101,101,101,100,101\n"+
		"600001.SH,2026-12-22,100,100,100,100,120,120\n"+
		"600002.SH,2026-12-23,100,100,100,100,150,150\n",
		shadowManifest{First: "2026-12-18", Last: "2026-12-23", Days: 4, Rows: 4, Generated: now})
	got, note, err := shadowWarmup(context.Background(), days, live, now)
	if err != nil || !strings.Contains(note, "1 根") || !strings.Contains(note, "SHA256") {
		t.Fatalf("%s %v", note, err)
	}
	a, b := got["600001.SH"], got["600002.SH"]
	if len(a) != 3 || a[0].Day != days[0] || a[0].Open != 1.01 || a[0].PreClose != 0 || a[0].Adj != 0 || a[1].Open != 21 || a[2].Open != 32 || len(b) != 1 || b[0].Open != 17 {
		t.Fatalf("%+v", got)
	}
	a[1].Open = 1
	if len(live["600001.SH"]) != 2 || live["600001.SH"][0].Open != 21 {
		t.Fatal("modified source")
	}
	if _, _, err := shadowWarmup(context.Background(), days, live, now.Add(-time.Minute)); err == nil {
		t.Fatal("future archive accepted")
	}
	if _, _, err := shadowWarmup(context.Background(), days[:3], live, now); err == nil {
		t.Fatal("score-date archive accepted")
	}
}

func TestShadowWarmupRejectsMalformedInput(t *testing.T) {
	days := []time.Time{shadowDate("2026-12-21"), shadowDate("2026-12-22")}
	now := days[1].Add(18 * time.Hour)
	live := map[string][]backtest.DayBar{"600001.SH": {{Day: days[1], Open: 21}}}
	valid := "600001.SH,2026-12-21,100,103,99,102,100,101\n"
	for name, row := range map[string]string{
		"checksum": valid, "row-count": valid, "duplicate": valid + valid,
		"unsupported":  strings.Replace(valid, "600001.SH", "920001.BJ", 1),
		"out-of-range": strings.Replace(valid, ",101\n", ",109\n", 1),
		"invalid-ohlc": strings.Replace(valid, ",103,", ",101,", 1),
		"non-finite":   strings.Replace(valid, ",101\n", ",NaN\n", 1),
	} {
		t.Run(name, func(t *testing.T) {
			m := shadowManifest{First: "2026-12-21", Last: "2026-12-21", Days: 1, Rows: strings.Count(row, "\n"), Generated: now}
			if name == "checksum" {
				m.SHA = strings.Repeat("0", 64)
			}
			if name == "row-count" {
				m.Rows++
			}
			shadowArchive(t, row, m)
			if got, _, err := shadowWarmup(context.Background(), days, live, now); err == nil || got != nil {
				t.Fatalf("accepted %q", name)
			}
		})
	}
}

func TestShadowWarmupScoresOnceAndDoesNotAffectSettlement(t *testing.T) {
	ctx := context.Background()
	m := shadowMarket(t, "2026-12-24", 92)
	var body strings.Builder
	const warm = 45
	for i := 0; i < 80; i++ {
		s := fmt.Sprintf("6000%02d.SH", i)
		for j, d := range m.Days[:warm] {
			p := 900 + i + j
			fmt.Fprintf(&body, "%s,%s,%d,%d,%d,%d,10000000,%d\n", s, d.Format(time.DateOnly), p, p, p, p, p*100000)
		}
		m.Daily[s] = m.Daily[s][warm:]
	}
	date := m.Days[len(m.Days)-16]
	now := date.Add(19 * time.Hour)
	repo := &shadowMemRepo{}
	uc := shadowUC(m, repo, now)
	dir := shadowArchive(t, body.String(), shadowManifest{First: m.Days[0].Format(time.DateOnly), Last: m.Days[warm-1].Format(time.DateOnly), Days: warm, Rows: warm * 80, Generated: now})
	if n, s, err := uc.RunFactorShadow(ctx); err != nil || n != 1 || s != 0 || len(repo.runs) != 1 || repo.runs[0].Scored < 50 || !strings.Contains(repo.runs[0].Notes[0], "3600 根") {
		t.Fatalf("%d %d %+v %v", n, s, repo.runs, err)
	}
	if n, s, err := uc.RunFactorShadow(ctx); err != nil || n != 0 || s != 0 {
		t.Fatalf("recomputed frozen scores: %d %d %v", n, s, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "history.csv.gz"), []byte("bad hash"), 0600); err != nil {
		t.Fatal(err)
	}
	uc.now = func() time.Time { return m.Days[len(m.Days)-1].Add(18 * time.Hour) }
	if _, err := uc.scoreFactorShadow(ctx, repo); err == nil {
		t.Fatal("archive tampering was ignored")
	}
	if n, err := uc.settleFactorShadow(ctx, repo); err != nil || n != 1 || repo.runs[0].IC == nil {
		t.Fatalf("settlement read the archive: %d %v", n, err)
	}
}
