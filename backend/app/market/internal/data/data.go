// Package data 是 market 的数据访问层：PostgreSQL 只走 ent，快照读 Redis，事件发普通 NATS。
package data

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"server/app/market/internal/biz"
	"server/conf"
	"server/ent"
	"server/pkg/dbinit"
	"server/pkg/entclient"
	"server/pkg/events"
	"server/pkg/market"
	"server/pkg/scheduler"

	"github.com/go-kratos/kratos/v2/log"
	"github.com/go-redis/redis/v8"
	"github.com/google/wire"
)

var ProviderSet = wire.NewSet(
	NewEntClient, scheduler.NewEntStore, NewRedis, NewBus, NewRepo, NewSnapshots, NewPublisher, NewAHQuote,
	wire.Bind(new(biz.Repo), new(*Repo)),
	wire.Bind(new(biz.SnapshotSource), new(*Snapshots)),
	wire.Bind(new(biz.Publisher), new(*Publisher)),
	wire.Bind(new(biz.AHSource), new(*AHQuote)),
)

func dbConfig(c *conf.Postgres) dbinit.Config {
	cfg := dbinit.Config{
		DSN:      c.GetDsn(),
		Host:     c.GetHost(),
		Port:     c.GetPort(),
		User:     c.GetUser(),
		Password: c.GetPassword(),
		Database: c.GetDatabase(),
		SSLMode:  c.GetSslMode(),
	}
	if d := c.GetDialTimeout(); d != nil {
		cfg.Timeout = d.AsDuration()
	}
	return cfg
}

// NewEntClient 按 M00 的启动顺序自动建库、启用 pgvector、迁移，再打开业务连接。
func NewEntClient(c *conf.Postgres, logger log.Logger) (*ent.Client, func(), error) {
	if c == nil {
		return nil, nil, fmt.Errorf("data: postgres config is missing")
	}
	conn, err := entclient.Open(context.Background(), entclient.Config{
		DB:           dbConfig(c),
		MaxOpenConns: int(c.GetMaxOpenConns()),
		MaxIdleConns: int(c.GetMaxIdleConns()),
	})
	if err != nil {
		return nil, nil, err
	}
	cleanup := func() {
		if err := conn.Close(); err != nil {
			log.NewHelper(logger).Errorf("close ent: %v", err)
		}
	}
	return conn.Client, cleanup, nil
}

// NewRedis 连接快照所在的 Redis。
func NewRedis(c *conf.Redis) (*redis.Client, func(), error) {
	if c == nil || c.GetAddr() == "" {
		return nil, nil, fmt.Errorf("data: redis config is missing")
	}
	opt := &redis.Options{Addr: c.GetAddr()}
	if d := c.GetReadTimeout(); d != nil {
		// 全市场 HGETALL 约 2MB，0.2s 的通用读超时不够。
		opt.ReadTimeout = maxDuration(d.AsDuration(), 2*time.Second)
	}
	if d := c.GetWriteTimeout(); d != nil {
		opt.WriteTimeout = d.AsDuration()
	}
	rdb := redis.NewClient(opt)
	return rdb, func() { _ = rdb.Close() }, nil
}

func maxDuration(a, b time.Duration) time.Duration {
	if a > b {
		return a
	}
	return b
}

// NewBus 连接 NATS。market.* 只走普通 NATS。
func NewBus(c *conf.Nats) (*events.Bus, func(), error) {
	bus, err := events.Dial(c.GetUrl())
	if err != nil {
		return nil, nil, err
	}
	return bus, bus.Close, nil
}

const snapMetaKey = "snap:meta"

// snapMeta 对应 datahub 写入 Redis snap:meta 的 O(1) 批次陈旧标记。
type snapMeta struct {
	AsOf            time.Time  `json:"as_of"`
	Stale           bool       `json:"stale"`
	StaleSince      *time.Time `json:"stale_since,omitempty"`
	GenerationEpoch int64      `json:"generation_epoch,omitempty"`
}

func applyMetaStale(snap *market.Snapshot, meta snapMeta) {
	if snap == nil || snap.Stale {
		return
	}
	// 与 datahub IsSnapshotStale 同口径：批次已往前走而这只没再更新（停牌、退市、换源后不覆盖），旧价即过期。
	if !snap.AsOf.IsZero() && meta.AsOf.Sub(snap.AsOf) > time.Minute {
		snap.Stale = true
		return
	}
	if !meta.Stale {
		return
	}
	if meta.StaleSince == nil || meta.StaleSince.IsZero() || snap.AsOf.IsZero() || !snap.AsOf.After(*meta.StaleSince) {
		snap.Stale = true
	}
}

func parseMeta(cmd *redis.StringCmd) snapMeta {
	var m snapMeta
	if b, err := cmd.Bytes(); err == nil && len(b) > 0 {
		_ = json.Unmarshal(b, &m)
	}
	return m
}

// Snapshots 读 Redis snap:latest。
type Snapshots struct {
	rdb *redis.Client
	log *log.Helper
}

func NewSnapshots(rdb *redis.Client, logger log.Logger) *Snapshots {
	return &Snapshots{rdb: rdb, log: log.NewHelper(logger)}
}

// GetOne O(1) 单键读取 snap:latest（HGET）并叠加 snap:meta 陈旧态。
// 键不存在返回 (nil, nil)（没取到 != 0）。
func (s *Snapshots) GetOne(ctx context.Context, symbol string) (*market.Snapshot, error) {
	pipe := s.rdb.Pipeline()
	valCmd := pipe.HGet(ctx, market.SnapshotKey, symbol)
	metaCmd := pipe.Get(ctx, snapMetaKey)
	_, err := pipe.Exec(ctx)
	if err != nil && !errors.Is(err, redis.Nil) {
		return nil, err
	}
	raw, err := valCmd.Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	snap, err := market.ParseSnapshot(raw)
	if err != nil {
		s.log.Warnf("snap:latest[%s]: malformed entry: %v", symbol, err)
		return nil, nil
	}
	applyMetaStale(&snap, parseMeta(metaCmd))
	return &snap, nil
}

// GetMany 批量读取 snap:latest（HMGET）并叠加 snap:meta 陈旧态。
// 缺失或损坏的键自动跳过（缺席即缺数）。
func (s *Snapshots) GetMany(ctx context.Context, symbols []string) ([]market.Snapshot, error) {
	if len(symbols) == 0 {
		return nil, nil
	}
	pipe := s.rdb.Pipeline()
	valsCmd := pipe.HMGet(ctx, market.SnapshotKey, symbols...)
	metaCmd := pipe.Get(ctx, snapMetaKey)
	_, err := pipe.Exec(ctx)
	if err != nil && !errors.Is(err, redis.Nil) {
		return nil, err
	}
	vals, err := valsCmd.Result()
	if err != nil {
		return nil, err
	}
	meta := parseMeta(metaCmd)
	out := make([]market.Snapshot, 0, len(vals))
	bad := 0
	for _, v := range vals {
		if v == nil {
			continue
		}
		var raw []byte
		switch x := v.(type) {
		case string:
			raw = []byte(x)
		case []byte:
			raw = x
		default:
			bad++
			continue
		}
		snap, perr := market.ParseSnapshot(raw)
		if perr != nil {
			bad++
			continue
		}
		applyMetaStale(&snap, meta)
		out = append(out, snap)
	}
	if bad > 0 {
		s.log.Warnf("snap:latest HMGET: %d malformed entries skipped", bad)
	}
	return out, nil
}

// All 读全部快照并叠加 snap:meta 陈旧态。解析失败的单条跳过并记日志，不让一条坏数据拖垮整轮。
func (s *Snapshots) All(ctx context.Context) ([]market.Snapshot, error) {
	pipe := s.rdb.Pipeline()
	allCmd := pipe.HGetAll(ctx, market.SnapshotKey)
	metaCmd := pipe.Get(ctx, snapMetaKey)
	_, err := pipe.Exec(ctx)
	if err != nil && !errors.Is(err, redis.Nil) {
		return nil, err
	}
	m, err := allCmd.Result()
	if err != nil {
		return nil, err
	}
	meta := parseMeta(metaCmd)
	out := make([]market.Snapshot, 0, len(m))
	bad := 0
	for _, raw := range m {
		snap, err := market.ParseSnapshot([]byte(raw))
		if err != nil {
			bad++
			continue
		}
		applyMetaStale(&snap, meta)
		out = append(out, snap)
	}
	if bad > 0 {
		s.log.Warnf("snap:latest: %d malformed entries skipped", bad)
	}
	return out, nil
}

// Publisher 把载荷装进信封发到 NATS。
type Publisher struct {
	bus *events.Bus
}

func NewPublisher(bus *events.Bus) *Publisher { return &Publisher{bus: bus} }

func (p *Publisher) Publish(ctx context.Context, subject string, payload any) error {
	env, err := events.NewWithContext(ctx, "market", subject, payload)
	if err != nil {
		return err
	}
	return p.bus.Publish(ctx, env)
}
