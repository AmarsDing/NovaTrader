package dbinit

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"time"
)

// TableRelKind 对应 PostgreSQL pg_catalog.pg_class.relkind。
type TableRelKind string

const (
	// RelKindMissing 表示目标表尚未创建。
	RelKindMissing TableRelKind = ""
	// RelKindOrdinary 表示普通未分区堆表（如历史 ent Schema.Create 直接建出的表）。
	RelKindOrdinary TableRelKind = "r"
	// RelKindPartitioned 表示 PostgreSQL 原生声明式分区父表（PARTITION BY）。
	RelKindPartitioned TableRelKind = "p"
)

// PartitionState 描述 EnsureMarketDataPartitions 执行后的收敛结果。
type PartitionState string

const (
	// PartitionStateReady 父表已是分区表，本次幂等补齐了窗口内所有子分区。
	PartitionStateReady PartitionState = "ready"
	// PartitionStateCreated 父表原不存在，本次按 CreateParentIfMissing 新建了分区父表及子分区。
	PartitionStateCreated PartitionState = "created"
	// PartitionStateNonPartitioned 存量表为普通未分区表，已安全跳过以保证服务启动不中断。
	PartitionStateNonPartitioned PartitionState = "non_partitioned"
	// PartitionStateMissing 目标表尚不存在且未开启自动建父表，已安全跳过。
	PartitionStateMissing PartitionState = "missing"
)

const (
	defaultPartitionSchema    = "public"
	defaultMarketDataTable    = "market_data"
	defaultMinuteMonthsBack   = 3
	defaultMinuteMonthsAhead  = 3
	defaultDailyYearsBack     = 5
	defaultDailyYearsAhead    = 2
	maxMinuteMonthsSpan       = 240
	maxDailyYearsSpan         = 50
	pgTimestampLiteralLayout  = "2006-01-02 15:04:05+00"
)

// pgIdentPattern 限制 PostgreSQL schema/table 标识符只允许小写字母、数字与下划线，杜绝 DDL 拼接注入。
var pgIdentPattern = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)

// PartitionOptions 控制 market_data 原生分区（LIST(freq) + RANGE(bar_time)）的构建窗口与安全行为。
type PartitionOptions struct {
	// Schema PostgreSQL 模式名，留空默认 "public"。
	Schema string
	// Table 父表表名，留空默认 "market_data"。
	Table string
	// Now 计算分区滚动窗口的基准时间（自动转为 UTC）；零值默认 time.Now().UTC()。
	Now time.Time
	// MinuteMonthsBack 1m 分钟线向前覆盖月数（相对 Now 所在月）。
	MinuteMonthsBack int
	// MinuteMonthsAhead 1m 分钟线向后预建月数（相对 Now 所在月）。
	MinuteMonthsAhead int
	// DailyYearsBack 1d 日线向前覆盖年数（相对 Now 所在年）。
	DailyYearsBack int
	// DailyYearsAhead 1d 日线向后预建年数（相对 Now 所在年）。
	DailyYearsAhead int
	// SkipDefaultPartitions 为 false（默认）时附带创建 DEFAULT 兜底分区，防止窗口外或扩展周期写入报错。
	SkipDefaultPartitions bool
	// CreateParentIfMissing 为 true 且父表不存在时自动创建分区父表及索引；默认 false 避免干扰已有启动迁移顺序。
	CreateParentIfMissing bool
}

// DefaultPartitionOptions 返回推荐的 market_data 分区默认配置。
func DefaultPartitionOptions(now time.Time) PartitionOptions {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	return PartitionOptions{
		Schema:            defaultPartitionSchema,
		Table:             defaultMarketDataTable,
		Now:               now.UTC(),
		MinuteMonthsBack:  defaultMinuteMonthsBack,
		MinuteMonthsAhead: defaultMinuteMonthsAhead,
		DailyYearsBack:    defaultDailyYearsBack,
		DailyYearsAhead:   defaultDailyYearsAhead,
	}
}

// PartitionSpec 描述单条幂等子分区 DDL 规格。
type PartitionSpec struct {
	Name     string
	Parent   string
	Freq     string
	Strategy string // "list", "range", or "default"
	From     string
	To       string
	DDL      string
}

// PartitionReport 记录 EnsureMarketDataPartitions 的执行状态与幂等下发清单。
type PartitionReport struct {
	State         PartitionState
	RelKind       TableRelKind
	Skipped       bool
	Reason        string
	ParentCreated bool
	AppliedCount  int
	Partitions    []string
}

func normalizePartitionOptions(opts PartitionOptions) (PartitionOptions, error) {
	if opts.Schema == "" {
		opts.Schema = defaultPartitionSchema
	}
	if opts.Table == "" {
		opts.Table = defaultMarketDataTable
	}
	if !pgIdentPattern.MatchString(opts.Schema) {
		return opts, fmt.Errorf("dbinit: invalid schema name %q", opts.Schema)
	}
	if !pgIdentPattern.MatchString(opts.Table) {
		return opts, fmt.Errorf("dbinit: invalid table name %q", opts.Table)
	}
	if opts.MinuteMonthsBack < 0 || opts.MinuteMonthsAhead < 0 || opts.DailyYearsBack < 0 || opts.DailyYearsAhead < 0 {
		return opts, fmt.Errorf("dbinit: partition window offsets must be non-negative")
	}
	if opts.MinuteMonthsBack == 0 && opts.MinuteMonthsAhead == 0 && opts.DailyYearsBack == 0 && opts.DailyYearsAhead == 0 {
		opts.MinuteMonthsBack = defaultMinuteMonthsBack
		opts.MinuteMonthsAhead = defaultMinuteMonthsAhead
		opts.DailyYearsBack = defaultDailyYearsBack
		opts.DailyYearsAhead = defaultDailyYearsAhead
	}
	if opts.MinuteMonthsBack+opts.MinuteMonthsAhead > maxMinuteMonthsSpan {
		return opts, fmt.Errorf("dbinit: minute partition span exceeds max %d months", maxMinuteMonthsSpan)
	}
	if opts.DailyYearsBack+opts.DailyYearsAhead > maxDailyYearsSpan {
		return opts, fmt.Errorf("dbinit: daily partition span exceeds max %d years", maxDailyYearsSpan)
	}
	if opts.Now.IsZero() {
		opts.Now = time.Now().UTC()
	} else {
		opts.Now = opts.Now.UTC()
	}
	return opts, nil
}

// BuildMarketDataParentDDL 生成与 backend/ent/schema/market_data.go 列和索引口径一致的
// PostgreSQL 原生分区父表（PARTITION BY LIST (freq)）及索引 DDL。
// 注意：PostgreSQL 要求分区表主键/唯一索引必须包含全部分区键列，因此主键为 (id, freq, bar_time)，
// 唯一索引沿用 ent 命名 marketdata_symbol_bar_time_freq (symbol, bar_time, freq)。
func BuildMarketDataParentDDL(schemaName, tableName string) ([]string, error) {
	if schemaName == "" {
		schemaName = defaultPartitionSchema
	}
	if tableName == "" {
		tableName = defaultMarketDataTable
	}
	if !pgIdentPattern.MatchString(schemaName) {
		return nil, fmt.Errorf("dbinit: invalid schema name %q", schemaName)
	}
	if !pgIdentPattern.MatchString(tableName) {
		return nil, fmt.Errorf("dbinit: invalid table name %q", tableName)
	}

	fqTable := schemaName + "." + tableName
	idxPrefix := tableName
	if tableName == defaultMarketDataTable {
		idxPrefix = "marketdata"
	}

	createParent := fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
	id bigint GENERATED BY DEFAULT AS IDENTITY,
	symbol varchar(16) NOT NULL,
	bar_time timestamptz NOT NULL,
	freq varchar(8) NOT NULL,
	open numeric(12,4),
	high numeric(12,4),
	low numeric(12,4),
	close numeric(12,4),
	volume bigint,
	amount numeric(20,4),
	adj_factor numeric(18,8) NOT NULL DEFAULT 1,
	pre_close numeric(12,4),
	source varchar(16) NOT NULL DEFAULT '',
	PRIMARY KEY (id, freq, bar_time)
) PARTITION BY LIST (freq)`, fqTable)

	uniqueIdx := fmt.Sprintf(
		`CREATE UNIQUE INDEX IF NOT EXISTS %s_symbol_bar_time_freq ON %s (symbol, bar_time, freq)`,
		idxPrefix, fqTable,
	)
	barTimeIdx := fmt.Sprintf(
		`CREATE INDEX IF NOT EXISTS %s_bar_time ON %s (bar_time)`,
		idxPrefix, fqTable,
	)
	return []string{createParent, uniqueIdx, barTimeIdx}, nil
}

// BuildMarketDataPartitionDDLs 按依赖顺序构造 market_data 的两级原生分区幂等 DDL：
// 第一级按 LIST(freq) 分为 1m、1d（及可选 default）；
// 第二级按 RANGE(bar_time) 为 1m 建按月分区、为 1d 建按年分区（及各自可选 default）。
func BuildMarketDataPartitionDDLs(opts PartitionOptions) ([]PartitionSpec, error) {
	norm, err := normalizePartitionOptions(opts)
	if err != nil {
		return nil, err
	}

	fqParent := norm.Schema + "." + norm.Table
	name1m := norm.Table + "_1m"
	name1d := norm.Table + "_1d"
	fq1m := norm.Schema + "." + name1m
	fq1d := norm.Schema + "." + name1d

	specs := make([]PartitionSpec, 0, 8+norm.MinuteMonthsBack+norm.MinuteMonthsAhead+norm.DailyYearsBack+norm.DailyYearsAhead)

	// Level 1: LIST (freq)
	specs = append(specs,
		PartitionSpec{
			Name:     name1m,
			Parent:   norm.Table,
			Freq:     "1m",
			Strategy: "list",
			DDL: fmt.Sprintf(
				`CREATE TABLE IF NOT EXISTS %s PARTITION OF %s FOR VALUES IN ('1m') PARTITION BY RANGE (bar_time)`,
				fq1m, fqParent,
			),
		},
		PartitionSpec{
			Name:     name1d,
			Parent:   norm.Table,
			Freq:     "1d",
			Strategy: "list",
			DDL: fmt.Sprintf(
				`CREATE TABLE IF NOT EXISTS %s PARTITION OF %s FOR VALUES IN ('1d') PARTITION BY RANGE (bar_time)`,
				fq1d, fqParent,
			),
		},
	)
	if !norm.SkipDefaultPartitions {
		nameDef := norm.Table + "_default"
		specs = append(specs, PartitionSpec{
			Name:     nameDef,
			Parent:   norm.Table,
			Strategy: "default",
			DDL: fmt.Sprintf(
				`CREATE TABLE IF NOT EXISTS %s.%s PARTITION OF %s DEFAULT`,
				norm.Schema, nameDef, fqParent,
			),
		})
	}

	// Level 2a: 1m monthly RANGE (bar_time)
	monthAnchor := time.Date(norm.Now.Year(), norm.Now.Month(), 1, 0, 0, 0, 0, time.UTC)
	for offset := -norm.MinuteMonthsBack; offset <= norm.MinuteMonthsAhead; offset++ {
		start := monthAnchor.AddDate(0, offset, 0)
		end := monthAnchor.AddDate(0, offset+1, 0)
		partName := fmt.Sprintf("%s_%04d%02d", name1m, start.Year(), start.Month())
		fromLit := start.Format(pgTimestampLiteralLayout)
		toLit := end.Format(pgTimestampLiteralLayout)
		specs = append(specs, PartitionSpec{
			Name:     partName,
			Parent:   name1m,
			Freq:     "1m",
			Strategy: "range",
			From:     fromLit,
			To:       toLit,
			DDL: fmt.Sprintf(
				`CREATE TABLE IF NOT EXISTS %s.%s PARTITION OF %s FOR VALUES FROM ('%s') TO ('%s')`,
				norm.Schema, partName, fq1m, fromLit, toLit,
			),
		})
	}
	if !norm.SkipDefaultPartitions {
		nameDef1m := name1m + "_default"
		specs = append(specs, PartitionSpec{
			Name:     nameDef1m,
			Parent:   name1m,
			Freq:     "1m",
			Strategy: "default",
			DDL: fmt.Sprintf(
				`CREATE TABLE IF NOT EXISTS %s.%s PARTITION OF %s DEFAULT`,
				norm.Schema, nameDef1m, fq1m,
			),
		})
	}

	// Level 2b: 1d yearly RANGE (bar_time)
	yearAnchor := norm.Now.Year()
	for y := yearAnchor - norm.DailyYearsBack; y <= yearAnchor+norm.DailyYearsAhead; y++ {
		start := time.Date(y, time.January, 1, 0, 0, 0, 0, time.UTC)
		end := time.Date(y+1, time.January, 1, 0, 0, 0, 0, time.UTC)
		partName := fmt.Sprintf("%s_%04d", name1d, y)
		fromLit := start.Format(pgTimestampLiteralLayout)
		toLit := end.Format(pgTimestampLiteralLayout)
		specs = append(specs, PartitionSpec{
			Name:     partName,
			Parent:   name1d,
			Freq:     "1d",
			Strategy: "range",
			From:     fromLit,
			To:       toLit,
			DDL: fmt.Sprintf(
				`CREATE TABLE IF NOT EXISTS %s.%s PARTITION OF %s FOR VALUES FROM ('%s') TO ('%s')`,
				norm.Schema, partName, fq1d, fromLit, toLit,
			),
		})
	}
	if !norm.SkipDefaultPartitions {
		nameDef1d := name1d + "_default"
		specs = append(specs, PartitionSpec{
			Name:     nameDef1d,
			Parent:   name1d,
			Freq:     "1d",
			Strategy: "default",
			DDL: fmt.Sprintf(
				`CREATE TABLE IF NOT EXISTS %s.%s PARTITION OF %s DEFAULT`,
				norm.Schema, nameDef1d, fq1d,
			),
		})
	}

	return specs, nil
}

// InspectTableRelKind 查询 PostgreSQL 目录判断目标表是不存在、普通堆表（'r'）还是原生分区表（'p'）。
func InspectTableRelKind(ctx context.Context, db *sql.DB, schemaName, tableName string) (TableRelKind, error) {
	if db == nil {
		return RelKindMissing, fmt.Errorf("dbinit: nil db")
	}
	if schemaName == "" {
		schemaName = defaultPartitionSchema
	}
	if tableName == "" {
		tableName = defaultMarketDataTable
	}
	if !pgIdentPattern.MatchString(schemaName) {
		return RelKindMissing, fmt.Errorf("dbinit: invalid schema name %q", schemaName)
	}
	if !pgIdentPattern.MatchString(tableName) {
		return RelKindMissing, fmt.Errorf("dbinit: invalid table name %q", tableName)
	}

	const query = `SELECT c.relkind::text
FROM pg_catalog.pg_class c
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
WHERE n.nspname = $1 AND c.relname = $2`

	var kind string
	err := db.QueryRowContext(ctx, query, schemaName, tableName).Scan(&kind)
	if errors.Is(err, sql.ErrNoRows) {
		return RelKindMissing, nil
	}
	if err != nil {
		return RelKindMissing, fmt.Errorf("dbinit: inspect relkind %s.%s: %w", schemaName, tableName, err)
	}
	return TableRelKind(kind), nil
}

// EnsureMarketDataPartitions 幂等确保 market_data 的原生分区表结构就绪。
// 安全策略：
//   - 若存量表已是普通未分区堆表（relkind='r'），安全跳过并返回 Skipped=true、err=nil，不破坏启动；
//   - 若表尚未存在且 CreateParentIfMissing=false，安全跳过并返回 Skipped=true、err=nil；
//   - 若表尚未存在且 CreateParentIfMissing=true，先建分区父表及索引，再建全部子分区；
//   - 若表已是原生分区表（relkind='p'），幂等补齐当前滚动窗口内的全部 1m/1d 分区。
func EnsureMarketDataPartitions(ctx context.Context, db *sql.DB, opts PartitionOptions) (PartitionReport, error) {
	if db == nil {
		return PartitionReport{}, fmt.Errorf("dbinit: nil db")
	}
	norm, err := normalizePartitionOptions(opts)
	if err != nil {
		return PartitionReport{}, err
	}
	specs, err := BuildMarketDataPartitionDDLs(norm)
	if err != nil {
		return PartitionReport{}, err
	}

	relKind, err := InspectTableRelKind(ctx, db, norm.Schema, norm.Table)
	if err != nil {
		return PartitionReport{}, err
	}

	report := PartitionReport{RelKind: relKind}
	switch relKind {
	case RelKindOrdinary:
		report.State = PartitionStateNonPartitioned
		report.Skipped = true
		report.Reason = fmt.Sprintf("table %s.%s exists as non-partitioned heap table; skipped to avoid breaking startup", norm.Schema, norm.Table)
		return report, nil
	case RelKindMissing:
		if !norm.CreateParentIfMissing {
			report.State = PartitionStateMissing
			report.Skipped = true
			report.Reason = fmt.Sprintf("table %s.%s does not exist and CreateParentIfMissing is false", norm.Schema, norm.Table)
			return report, nil
		}
		parentDDLs, err := BuildMarketDataParentDDL(norm.Schema, norm.Table)
		if err != nil {
			return report, err
		}
		for _, stmt := range parentDDLs {
			if _, err := db.ExecContext(ctx, stmt); err != nil {
				return report, fmt.Errorf("dbinit: create partitioned parent %s.%s: %w", norm.Schema, norm.Table, err)
			}
		}
		report.ParentCreated = true
		report.State = PartitionStateCreated
	case RelKindPartitioned:
		report.State = PartitionStateReady
	default:
		return report, fmt.Errorf("dbinit: table %s.%s has unsupported relkind %q", norm.Schema, norm.Table, relKind)
	}

	report.Partitions = make([]string, 0, len(specs))
	for _, spec := range specs {
		if _, err := db.ExecContext(ctx, spec.DDL); err != nil {
			return report, fmt.Errorf("dbinit: ensure partition %s: %w", spec.Name, err)
		}
		report.AppliedCount++
		report.Partitions = append(report.Partitions, spec.Name)
	}
	return report, nil
}

// EnsureMarketDataPartitionsWithConfig 在迁移建议锁下执行 EnsureMarketDataPartitions，
// 供服务启动或定期维护任务调用，避免多服务并发建分区产生 DDL 锁冲突。
func EnsureMarketDataPartitionsWithConfig(ctx context.Context, cfg Config, opts PartitionOptions) (PartitionReport, error) {
	var report PartitionReport
	err := WithAdvisoryLock(ctx, cfg, func(ctx context.Context, db *sql.DB) error {
		pingCtx, cancel := context.WithTimeout(ctx, timeoutOr(cfg.Timeout))
		defer cancel()
		if err := db.PingContext(pingCtx); err != nil {
			return fmt.Errorf("dbinit: ping business: %w", err)
		}
		var err error
		report, err = EnsureMarketDataPartitions(ctx, db, opts)
		return err
	})
	return report, err
}
