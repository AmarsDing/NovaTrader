// Package params owns the shared configuration transaction and immutable versions.
package params

import (
	"context"
	"errors"
	"fmt"
	"server/ent"
	"server/ent/confighead"
	"server/ent/strategyconfig"
	"server/ent/strategyversion"
	"server/pkg/secret"
	"strconv"
	"strings"
	"time"
)

var ErrConflict = errors.New("configuration revision conflict")

type Snapshot struct {
	Revision  int               `json:"revision"`
	Values    map[string]string `json:"values"`
	CreatedAt time.Time         `json:"created_at"`
}
type baseKey struct{}

// WithBase makes legacy internal helpers obey an external caller's revision.
func WithBase(ctx context.Context, revision int) context.Context {
	return context.WithValue(ctx, baseKey{}, revision)
}

// ensureHead migrates existing installations without rewriting their versions.
// An idempotent singleton insert establishes the row used by every writer's CAS.
func ensureHead(ctx context.Context, c *ent.Client) error {
	if _, err := c.ConfigHead.Get(ctx, 1); err == nil {
		return nil
	} else if !ent.IsNotFound(err) {
		return err
	}
	old, err := c.StrategyVersion.Query().Where(strategyversion.IsActive(true)).Order(ent.Desc(strategyversion.FieldID)).First(ctx)
	revision := 0
	if err == nil {
		revision = old.ID
	} else if !ent.IsNotFound(err) {
		return err
	}
	return c.ConfigHead.Create().SetID(1).SetRevision(revision).OnConflictColumns(confighead.FieldID).Ignore().Exec(ctx)
}

// Read returns one immutable version, so values cannot be labelled with a later
// writer's revision. Revision zero denotes an installation with no version yet.
func Read(ctx context.Context, c *ent.Client) (Snapshot, error) {
	if err := ensureHead(ctx, c); err != nil {
		return Snapshot{}, err
	}
	head, err := c.ConfigHead.Get(ctx, 1)
	if err != nil {
		return Snapshot{}, err
	}
	if head.Revision > 0 {
		v, err := c.StrategyVersion.Get(ctx, head.Revision)
		if err != nil {
			return Snapshot{}, err
		}
		return fromVersion(v), nil
	}
	rows, err := c.StrategyConfig.Query().All(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	values := map[string]string{}
	for _, r := range rows {
		values[r.ConfigKey] = r.ConfigValue
	}
	// A writer may have installed the first version during this legacy read.
	after, err := c.ConfigHead.Get(ctx, 1)
	if err != nil {
		return Snapshot{}, err
	}
	if after.Revision != 0 {
		return Version(ctx, c, after.Revision)
	}
	return Snapshot{Values: values}, nil
}
func fromVersion(v *ent.StrategyVersion) Snapshot {
	values := map[string]string{}
	for k, raw := range v.ConfigSnapshot {
		if s, ok := raw.(string); ok {
			values[k] = s
		}
	}
	return Snapshot{Revision: v.ID, Values: values, CreatedAt: v.CreatedAt}
}
func CurrentRevision(ctx context.Context, c *ent.Client) (int, error) {
	if err := ensureHead(ctx, c); err != nil {
		return 0, err
	}
	h, err := c.ConfigHead.Get(ctx, 1)
	if err != nil {
		return 0, err
	}
	return h.Revision, nil
}
func Version(ctx context.Context, c *ent.Client, id int) (Snapshot, error) {
	v, err := c.StrategyVersion.Get(ctx, id)
	if err != nil {
		return Snapshot{}, err
	}
	return fromVersion(v), nil
}

// SaveCAS atomically claims the caller's revision before reading or writing any
// values. Competing processes cannot both commit with the same base revision.
func SaveCAS(ctx context.Context, c *ent.Client, base int, values map[string]string, description string) (Snapshot, error) {
	return save(ctx, c, base, values, false, description)
}
func save(ctx context.Context, c *ent.Client, base int, values map[string]string, replace bool, description string) (Snapshot, error) {
	if base < 0 {
		return Snapshot{}, ErrConflict
	}
	// 写穿加密（配置中心 P1）：密钥类值落库前统一转 encv1: 密文。主密钥不可用时
	// 直接拒绝保存——宁可保存失败，也不能把明文写进库。已经是密文（回滚/幂等）跳过。
	sealed, err := sealSecrets(values)
	if err != nil {
		return Snapshot{}, err
	}
	values = sealed
	if err := ensureHead(ctx, c); err != nil {
		return Snapshot{}, err
	}
	tx, err := c.Tx(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	defer tx.Rollback()
	n, err := tx.ConfigHead.Update().Where(confighead.IDEQ(1), confighead.RevisionEQ(base)).SetUpdatedAt(time.Now()).Save(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	if n != 1 {
		return Snapshot{}, ErrConflict
	}
	rows, err := tx.StrategyConfig.Query().All(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	if replace {
		// 在同一事务里按当前行重算，保护键不受调用方快照新旧影响。
		held := make(map[string]string, len(rows))
		for _, r := range rows {
			held[r.ConfigKey] = r.ConfigValue
		}
		if values, err = sealSecrets(RollbackValues(held, values)); err != nil {
			return Snapshot{}, err
		}
	}
	snapshot := map[string]any{}
	if !replace {
		for _, r := range rows {
			snapshot[r.ConfigKey] = r.ConfigValue
		}
	}
	for k, v := range values {
		if v == "" {
			delete(snapshot, k)
		} else {
			snapshot[k] = v
		}
	}
	for k, v := range values {
		if v == "" {
			if _, err = tx.StrategyConfig.Delete().Where(strategyconfig.ConfigKeyEQ(k)).Exec(ctx); err != nil {
				return Snapshot{}, err
			}
			continue
		}
		err = tx.StrategyConfig.Create().SetConfigKey(k).SetConfigValue(v).SetDescription(description).OnConflictColumns(strategyconfig.FieldConfigKey).UpdateNewValues().Exec(ctx)
		if err != nil {
			return Snapshot{}, err
		}
	}
	if replace {
		for _, r := range rows {
			if _, ok := values[r.ConfigKey]; !ok {
				if err = tx.StrategyConfig.DeleteOneID(r.ID).Exec(ctx); err != nil {
					return Snapshot{}, err
				}
			}
		}
	}
	if err = tx.StrategyVersion.Update().SetIsActive(false).Exec(ctx); err != nil {
		return Snapshot{}, err
	}
	ver, err := tx.StrategyVersion.Create().SetVersionName("v" + strconv.FormatInt(time.Now().UnixNano(), 10)).SetConfigSnapshot(snapshot).SetIsActive(true).Save(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	if err = tx.ConfigHead.UpdateOneID(1).SetRevision(ver.ID).Exec(ctx); err != nil {
		return Snapshot{}, err
	}
	if err = tx.Commit(); err != nil {
		return Snapshot{}, err
	}
	return fromVersion(ver), nil
}

// liveGrantKey 是 trade 准入流写下的实盘放行留痕（biz.LiveGrantParamKey）。
const liveGrantKey = "app.trade.live.enabled"

// rollbackProtected 列出不随版本回滚的键：口令与令牌版本号（退回旧值会让已吊销的
// 令牌、已作废的口令重新有效）、实盘放行留痕（只能经准入流程开关）、演练回执（证据）。
func rollbackProtected(key string) bool {
	if _, kind, _, ok := AuthKey(key); ok {
		return kind == "password_hash" || kind == "pwd_epoch"
	}
	if _, ok := DrillReceiptKey(key); ok {
		return true
	}
	return key == liveGrantKey
}

// RollbackValues 算出回滚到 target 后应有的全部取值：保护键一律保持现值，
// 实盘准入只会随回滚收紧，不会被旧版本重新打开。
func RollbackValues(current, target map[string]string) map[string]string {
	out := make(map[string]string, len(target))
	for k, v := range target {
		if rollbackProtected(k) || (k == "risk.live_admitted" && v == "true" && current[k] != "true") {
			continue
		}
		out[k] = v
	}
	for k, v := range current {
		if rollbackProtected(k) {
			out[k] = v
		}
	}
	return out
}

// RollbackCAS restores a historical snapshot as a NEW immutable revision.
func RollbackCAS(ctx context.Context, c *ent.Client, base, target int) (Snapshot, error) {
	v, err := Version(ctx, c, target)
	if err != nil {
		return Snapshot{}, err
	}
	return save(ctx, c, base, v.Values, true, fmt.Sprintf("rollback from revision %d", target))
}

// Legacy helpers retain their signatures for internal research workflows. HTTP
// handlers must require a base revision and attach WithBase; no blind retry.
func Put(ctx context.Context, c *ent.Client, key, value, valueType, description string) error {
	_, _, err := PutMany(ctx, c, map[string]string{key: value}, valueType, description)
	return err
}
func PutMany(ctx context.Context, c *ent.Client, values map[string]string, valueType, description string) (newID, prevID int, err error) {
	base, explicit := ctx.Value(baseKey{}).(int)
	if !explicit {
		base, err = CurrentRevision(ctx, c)
		if err != nil {
			return 0, 0, err
		}
	}
	if base == 0 && !explicit { // Preserve a rollback baseline before an internal proposal's first save.
		old, e := Read(ctx, c)
		if e != nil {
			return 0, 0, e
		}
		initial, e := SaveCAS(ctx, c, 0, old.Values, "initial baseline")
		if e != nil {
			return 0, 0, e
		}
		base = initial.Revision
	}
	next, err := SaveCAS(ctx, c, base, values, description)
	return next.Revision, base, err
}
func Rollback(ctx context.Context, c *ent.Client, versionID int) error {
	base, err := CurrentRevision(ctx, c)
	if err != nil {
		return err
	}
	_, err = RollbackCAS(ctx, c, base, versionID)
	return err
}
func Get(ctx context.Context, c *ent.Client, key string) (string, error) {
	s, err := Read(ctx, c)
	if err != nil {
		return "", err
	}
	v, ok := s.Values[key]
	if !ok {
		return "", fmt.Errorf("parameter not found")
	}
	return v, nil
}
func ActiveID(ctx context.Context, c *ent.Client) (int, error) { return CurrentRevision(ctx, c) }

// sealSecrets 对密钥类键做写穿加密。空值（清除）保持空串，已是密文的跳过，
// 无前缀的旧明文在这一步转成密文。返回新 map，不改调用方入参。
func sealSecrets(values map[string]string) (map[string]string, error) {
	out := make(map[string]string, len(values))
	for k, v := range values {
		if v == "" || !Secret(k) || secret.IsEncrypted(v) {
			out[k] = v
			continue
		}
		enc, err := secret.EncryptValue(strings.TrimSpace(v))
		if err != nil {
			return nil, fmt.Errorf("%s: 加密失败（配置密钥不可用，已拒绝明文入库）", k)
		}
		out[k] = enc
	}
	return out, nil
}
