package data

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"time"

	"server/app/datahub/internal/biz"
	"server/pkg/market"

	"github.com/go-redis/redis/v8"
)

const (
	keyMeta   = "snap:meta"
	keySector = "snap:sector"
	keyFlow   = "snap:flow"
)

// SnapshotStore 把实时数据写进 Redis。
type SnapshotStore struct {
	rdb   *redis.Client
	epoch atomic.Int64
	now   func() time.Time
}

func NewSnapshotStore(rdb *redis.Client) *SnapshotStore {
	return &SnapshotStore{rdb: rdb, now: time.Now}
}

var _ biz.SnapshotStore = (*SnapshotStore)(nil)

func (s *SnapshotStore) nowFn() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

// bumpEpoch 单调推进批次代际号；调用方传入已知最大 epoch（如从 snap:meta 读回）时保证严格递增。
func (s *SnapshotStore) bumpEpoch(hint int64) int64 {
	for {
		cur := s.epoch.Load()
		next := cur + 1
		if hint >= next {
			next = hint + 1
		}
		if s.epoch.CompareAndSwap(cur, next) {
			return next
		}
	}
}

func (s *SnapshotStore) WriteSnapshots(ctx context.Context, items []biz.Snapshot, meta biz.SnapshotMeta) error {
	fields := make([]interface{}, 0, len(items)*2)
	for _, it := range items {
		b, err := json.Marshal(it)
		if err != nil {
			return err
		}
		fields = append(fields, it.Symbol, b)
	}
	meta.Stale = false
	meta.StaleSince = nil
	meta.GenerationEpoch = s.bumpEpoch(meta.GenerationEpoch)
	mb, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	pipe := s.rdb.TxPipeline()
	if len(fields) > 0 {
		pipe.HSet(ctx, market.SnapshotKey, fields...)
	}
	pipe.Set(ctx, keyMeta, mb, 0)
	_, err = pipe.Exec(ctx)
	return err
}

// MarkStale O(1) 仅更新 snap:meta（写 stale=true、stale_since 与递增 generation_epoch），
// 不再 HGetAll/HSet 重写全市场 5000 条快照。读端通过 IsSnapshotStale 结合 snap:meta 判定陈旧。
func (s *SnapshotStore) MarkStale(ctx context.Context, meta biz.SnapshotMeta) error {
	meta.Stale = true
	if meta.StaleSince == nil || meta.StaleSince.IsZero() {
		now := s.nowFn()
		meta.StaleSince = &now
	}
	meta.GenerationEpoch = s.bumpEpoch(meta.GenerationEpoch)
	mb, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	return s.rdb.Set(ctx, keyMeta, mb, 0).Err()
}

// snapMissedAfter 容许几轮个别缺失（每轮 3 秒），再久就不是抖动。
const snapMissedAfter = time.Minute

// IsSnapshotStale 结合单条快照自身标记与 snap:meta（O(1) stale_since）判定是否陈旧。
// 若单条快照自身已 stale，返回 true；若 meta.Stale 为真且快照写入时间不晚于 stale_since，返回 true。
func IsSnapshotStale(snap biz.Snapshot, meta biz.SnapshotMeta) bool {
	if snap.Stale {
		return true
	}
	// 本轮没有再出现的代码（停牌、退市、换源后不覆盖）还留着旧价，写入时刻明显早于批次即为过期。
	if !snap.AsOf.IsZero() && meta.AsOf.Sub(snap.AsOf) > snapMissedAfter {
		return true
	}
	if !meta.Stale {
		return false
	}
	if meta.StaleSince == nil || meta.StaleSince.IsZero() {
		return true
	}
	if snap.AsOf.IsZero() {
		return true
	}
	return !snap.AsOf.After(*meta.StaleSince)
}

// GetSnapshot O(1) 按代码读取单条快照，并结合 snap:meta 自动叠加陈旧态。
// 键不存在返回 (nil, nil)（没取到 != 0）。
func (s *SnapshotStore) GetSnapshot(ctx context.Context, symbol string) (*biz.Snapshot, error) {
	pipe := s.rdb.Pipeline()
	snapCmd := pipe.HGet(ctx, market.SnapshotKey, symbol)
	metaCmd := pipe.Get(ctx, keyMeta)
	_, err := pipe.Exec(ctx)
	if err != nil && !errors.Is(err, redis.Nil) {
		return nil, err
	}
	raw, err := snapCmd.Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	snap, err := market.ParseSnapshot(raw)
	if err != nil {
		return nil, err
	}
	var meta biz.SnapshotMeta
	if mb, merr := metaCmd.Bytes(); merr == nil {
		_ = json.Unmarshal(mb, &meta)
	}
	if IsSnapshotStale(snap, meta) {
		snap.Stale = true
	}
	return &snap, nil
}

func (s *SnapshotStore) Meta(ctx context.Context) (biz.SnapshotMeta, error) {
	var m biz.SnapshotMeta
	b, err := s.rdb.Get(ctx, keyMeta).Bytes()
	if errors.Is(err, redis.Nil) {
		return m, nil
	}
	if err != nil {
		return m, err
	}
	err = json.Unmarshal(b, &m)
	return m, err
}

func (s *SnapshotStore) WriteSectorQuotes(ctx context.Context, items []biz.SectorQuote) error {
	return s.hset(ctx, keySector, len(items), func(i int) (string, any) { return items[i].Code, items[i] })
}

func (s *SnapshotStore) WriteIntradayFlows(ctx context.Context, items []biz.IntradayFlow) error {
	return s.hset(ctx, keyFlow, len(items), func(i int) (string, any) { return items[i].Symbol, items[i] })
}

func (s *SnapshotStore) hset(ctx context.Context, key string, n int, at func(i int) (string, any)) error {
	if n == 0 {
		return nil
	}
	fields := make([]interface{}, 0, n*2)
	for i := 0; i < n; i++ {
		k, v := at(i)
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		fields = append(fields, k, b)
	}
	return s.rdb.HSet(ctx, key, fields...).Err()
}
