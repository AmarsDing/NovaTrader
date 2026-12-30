package data

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"github.com/go-redis/redis/v8"
	"math"
	"server/app/datahub/internal/biz"
	"server/pkg/market"
	"server/pkg/tradecal"
	"sort"
	"time"
)

// CloseCacheBackup 是修复前缓存的逻辑快照。保留旧字段原文，摘要绑定行情和完整批次元数据。
type CloseCacheBackup struct {
	Meta   string
	Latest map[string]string
}

func snapshotBefore(ctx context.Context, r redis.Cmdable) (CloseCacheBackup, error) {
	var b CloseCacheBackup
	var err error
	if b.Meta, err = r.Get(ctx, keyMeta).Result(); err != nil {
		return b, err
	}
	b.Latest, err = r.HGetAll(ctx, market.SnapshotKey).Result()
	return b, err
}

// VerifyCloseCache 只允许当日收盘后的完整、已过盘中有效期的快照。没有事件、采样、订单或交易开关副作用。
// confirm 为空时仅预览。提交时对新行情和旧缓存同时验签，WATCH 防止并发覆盖。
func (s *SnapshotStore) VerifyCloseCache(ctx context.Context, ref map[string]biz.Bar, items []biz.Snapshot, started time.Time, confirm string) ([]byte, string, error) {
	now := s.nowFn().In(tradecal.Shanghai())
	day := market.DateOf(now)
	if ok, err := tradecal.Default.Open(day); !ok || err != nil || now.Before(day.Add(16*time.Hour)) || started.Before(day.Add(16*time.Hour)) || now.Sub(started) > 2*time.Minute || started.After(now) {
		return nil, "", fmt.Errorf("仅允许今日盘后短时核验")
	}
	indexes := map[string]bool{}
	for _, k := range coreIndexes {
		indexes[k] = true
	}
	if len(ref) < 3000 || len(items) != len(ref)+len(indexes) {
		return nil, "", fmt.Errorf("行情数量不符")
	}
	old, err := snapshotBefore(ctx, s.rdb)
	if err != nil {
		return nil, "", err
	}
	var meta biz.SnapshotMeta
	if json.Unmarshal([]byte(old.Meta), &meta) != nil || meta.Stale || meta.StaleSince != nil || meta.AsOf.Before(day.Add(15*time.Hour)) || meta.AsOf.After(started) || len(old.Latest) < meta.Count || meta.Count < 3000 {
		return nil, "", fmt.Errorf("缓存基线无效，不可重置过期标志")
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Symbol < items[j].Symbol })
	for i, v := range items {
		if (i > 0 && v.Symbol == items[i-1].Symbol) || v.Source != biz.SourceSina || v.Stale || v.Time.Before(day.Add(15*time.Hour)) || v.Time.After(now.Add(-5*time.Minute)) || v.Last <= 0 || v.PreClose <= 0 || v.Open <= 0 || v.High < max(v.Open, v.Last) || v.Low <= 0 || v.Low > min(v.Open, v.Last) || v.Volume <= 0 || v.Amount <= 0 {
			return nil, "", fmt.Errorf("非有效收盘快照 %s", v.Symbol)
		}
		if !indexes[v.Symbol] {
			r, ok := ref[v.Symbol]
			if !ok || r.PreClose == nil || *r.PreClose != v.PreClose || r.Open != v.Open || r.High != v.High || r.Low != v.Low || r.Close != v.Last || r.Volume != v.Volume || math.Abs(r.Amount-v.Amount) > .0001 {
				return nil, "", fmt.Errorf("收盘数据冲突 %s", v.Symbol)
			}
		}
		if raw, ok := old.Latest[v.Symbol]; ok {
			prev, err := market.ParseSnapshot([]byte(raw))
			if err != nil || prev.Symbol != v.Symbol || prev.Time.After(v.Time) || prev.AsOf.After(started) {
				return nil, "", fmt.Errorf("已有更新报价或旧数据不明确 %s", v.Symbol)
			}
		}
	}
	backup, err := json.Marshal(old)
	if err != nil {
		return nil, "", err
	}
	h := sha256.New()
	h.Write(backup)
	if err := json.NewEncoder(h).Encode(items); err != nil {
		return nil, "", err
	}
	token := fmt.Sprintf("%x", h.Sum(nil))
	if confirm == "" {
		return backup, token, nil
	}
	if confirm != token {
		return nil, "", fmt.Errorf("缓存或报价已变更，请重新核对")
	}
	one := 1.0
	out := biz.SnapshotMeta{AsOf: now, Source: biz.SourceSina, Count: len(items), LatencyMs: now.Sub(started).Milliseconds(), Seq: meta.Seq + 1, GenerationEpoch: meta.GenerationEpoch + 1, Coverage: &one}
	fields := make(map[string]interface{}, len(items))
	for _, v := range items {
		v.AsOf = now
		raw, err := json.Marshal(v)
		if err != nil {
			return nil, "", err
		}
		fields[v.Symbol] = raw
	}
	mb, err := json.Marshal(out)
	if err != nil {
		return nil, "", err
	}
	err = s.rdb.Watch(ctx, func(tx *redis.Tx) error {
		current, err := snapshotBefore(ctx, tx)
		if err != nil {
			return err
		}
		raw, err := json.Marshal(current)
		if err != nil || sha256.Sum256(raw) != sha256.Sum256(backup) {
			return fmt.Errorf("有并发快照更新")
		}
		_, err = tx.TxPipelined(ctx, func(p redis.Pipeliner) error {
			p.HSet(ctx, market.SnapshotKey, fields)
			p.Set(ctx, keyMeta, mb, 0)
			return nil
		})
		return err
	}, keyMeta, market.SnapshotKey)
	if err != nil {
		return nil, "", err
	}
	return backup, token, nil
}
