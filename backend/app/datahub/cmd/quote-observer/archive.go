package main

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"server/app/datahub/internal/biz"
)

// 每轮一个独立 gzip 成员，单写者。归档北交所源时间和累计量额，含过期标记。
// 快照只能用于核查连续性，不能据此补造逐分钟开高低收。
func archive(dir string, st stats, items []biz.Snapshot) error {
	type tick struct {
		Symbol string
		Time   time.Time
		Last   float64
		Volume int64
		Amount float64
		Stale  bool
	}
	a := struct {
		Round stats
		BJ    []tick
	}{Round: st}
	for _, s := range items {
		if strings.HasSuffix(s.Symbol, ".BJ") {
			a.BJ = append(a.BJ, tick{s.Symbol, s.Time, s.Last, s.Volume, s.Amount, s.Stale})
		}
	}
	var buf bytes.Buffer
	w, err := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
	if err != nil {
		return err
	}
	if err := json.NewEncoder(w).Encode(a); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	// 每个文件写入一个自然日。仅在首次创建新日档案时清理 45 天前的同类档案。
	name := filepath.Join(dir, st.At.Format("bj-2006-01-02.jsonl.gz"))
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0600)
	if err != nil {
		return err
	}
	meta, err := f.Stat()
	if err == nil && meta.Size()+int64(buf.Len()) > 128<<20 {
		err = fmt.Errorf("archive limit")
	}
	if err == nil {
		_, err = f.Write(buf.Bytes())
	}
	if err == nil {
		err = f.Sync()
	}
	closed := f.Close()
	if err != nil {
		return err
	}
	if closed != nil {
		return closed
	}
	if meta.Size() == 0 {
		files, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		for _, entry := range files {
			if !entry.Type().IsRegular() {
				continue
			}
			date, e := time.ParseInLocation("bj-2006-01-02.jsonl.gz", entry.Name(), st.At.Location())
			if e == nil && date.Before(st.At.AddDate(0, 0, -45).Truncate(24*time.Hour)) {
				if err := os.Remove(filepath.Join(dir, entry.Name())); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
