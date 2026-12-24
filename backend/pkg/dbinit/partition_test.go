package dbinit

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestBuildMarketDataParentDDL(t *testing.T) {
	ddls, err := BuildMarketDataParentDDL("", "")
	if err != nil {
		t.Fatalf("BuildMarketDataParentDDL failed: %v", err)
	}
	if len(ddls) != 3 {
		t.Fatalf("expected 3 statements, got %d", len(ddls))
	}
	if !strings.Contains(ddls[0], "CREATE TABLE IF NOT EXISTS public.market_data") {
		t.Fatalf("unexpected parent table DDL: %s", ddls[0])
	}
	if !strings.Contains(ddls[0], "PRIMARY KEY (id, freq, bar_time)") {
		t.Fatalf("expected composite PK including partition keys: %s", ddls[0])
	}
	if !strings.Contains(ddls[0], "PARTITION BY LIST (freq)") {
		t.Fatalf("expected LIST(freq) partitioning clause: %s", ddls[0])
	}
	if !strings.Contains(ddls[1], "CREATE UNIQUE INDEX IF NOT EXISTS marketdata_symbol_bar_time_freq ON public.market_data (symbol, bar_time, freq)") {
		t.Fatalf("unexpected unique index DDL: %s", ddls[1])
	}
	if !strings.Contains(ddls[2], "CREATE INDEX IF NOT EXISTS marketdata_bar_time ON public.market_data (bar_time)") {
		t.Fatalf("unexpected bar_time index DDL: %s", ddls[2])
	}
}

func TestBuildMarketDataParentDDLRejectsUnsafeIdentifiers(t *testing.T) {
	if _, err := BuildMarketDataParentDDL("public;drop", "market_data"); err == nil {
		t.Fatal("expected error for unsafe schema")
	}
	if _, err := BuildMarketDataParentDDL("public", "market_data;drop"); err == nil {
		t.Fatal("expected error for unsafe table")
	}
}

func TestBuildMarketDataPartitionDDLsWindowAndOrder(t *testing.T) {
	now := time.Date(2026, time.December, 24, 10, 30, 0, 0, time.UTC)
	opts := PartitionOptions{
		Now:               now,
		MinuteMonthsBack:  1,
		MinuteMonthsAhead: 1,
		DailyYearsBack:    1,
		DailyYearsAhead:   1,
	}
	specs, err := BuildMarketDataPartitionDDLs(opts)
	if err != nil {
		t.Fatalf("BuildMarketDataPartitionDDLs failed: %v", err)
	}

	// Level 1: 1m, 1d, default (3)
	// Level 2 1m: 202611, 202612, 202701 + 1m_default (4)
	// Level 2 1d: 2025, 2026, 2027 + 1d_default (4)
	// Total: 11
	if len(specs) != 11 {
		t.Fatalf("expected 11 partition specs, got %d", len(specs))
	}

	expectedNames := []string{
		"market_data_1m",
		"market_data_1d",
		"market_data_default",
		"market_data_1m_202611",
		"market_data_1m_202612",
		"market_data_1m_202701",
		"market_data_1m_default",
		"market_data_1d_2025",
		"market_data_1d_2026",
		"market_data_1d_2027",
		"market_data_1d_default",
	}
	for i, want := range expectedNames {
		if specs[i].Name != want {
			t.Fatalf("spec[%d].Name = %q, want %q", i, specs[i].Name, want)
		}
		if !strings.HasPrefix(specs[i].DDL, "CREATE TABLE IF NOT EXISTS ") {
			t.Fatalf("spec[%d].DDL not idempotent: %s", i, specs[i].DDL)
		}
	}

	// Verify year boundary roll-over for Dec 2026 -> Jan 2027.
	decSpec := specs[4]
	if decSpec.From != "2026-12-01 00:00:00+00" || decSpec.To != "2027-01-01 00:00:00+00" {
		t.Fatalf("unexpected Dec 2026 range: [%s, %s)", decSpec.From, decSpec.To)
	}
	if !strings.Contains(decSpec.DDL, "PARTITION OF public.market_data_1m FOR VALUES FROM ('2026-12-01 00:00:00+00') TO ('2027-01-01 00:00:00+00')") {
		t.Fatalf("unexpected Dec 2026 DDL: %s", decSpec.DDL)
	}

	// Verify yearly partition bounds.
	y2026 := specs[8]
	if y2026.From != "2026-01-01 00:00:00+00" || y2026.To != "2027-01-01 00:00:00+00" {
		t.Fatalf("unexpected 2026 yearly range: [%s, %s)", y2026.From, y2026.To)
	}
}

func TestBuildMarketDataPartitionDDLsValidation(t *testing.T) {
	if _, err := BuildMarketDataPartitionDDLs(PartitionOptions{MinuteMonthsBack: -1}); err == nil {
		t.Fatal("expected error for negative MinuteMonthsBack")
	}
	if _, err := BuildMarketDataPartitionDDLs(PartitionOptions{MinuteMonthsAhead: 241}); err == nil {
		t.Fatal("expected error for excessive minute span")
	}
	if _, err := BuildMarketDataPartitionDDLs(PartitionOptions{DailyYearsBack: 51}); err == nil {
		t.Fatal("expected error for excessive daily span")
	}
	if _, err := BuildMarketDataPartitionDDLs(PartitionOptions{Schema: "BadSchema"}); err == nil {
		t.Fatal("expected error for uppercase/invalid schema")
	}

	// Zero-value PartitionOptions should apply defaults cleanly.
	specs, err := BuildMarketDataPartitionDDLs(PartitionOptions{SkipDefaultPartitions: true})
	if err != nil {
		t.Fatalf("default options failed: %v", err)
	}
	// 2 level-1 + (3+1+3)=7 monthly + (5+1+2)=8 yearly = 17
	if len(specs) != 17 {
		t.Fatalf("expected 17 specs without defaults, got %d", len(specs))
	}
}

func TestEnsureMarketDataPartitionsSkipsLegacyHeapTable(t *testing.T) {
	stub := newStubPG(stubRelKind("r"))
	db := sql.OpenDB(stub)
	defer db.Close()

	report, err := EnsureMarketDataPartitions(t.Context(), db, DefaultPartitionOptions(time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)))
	if err != nil {
		t.Fatalf("expected nil error for legacy non-partitioned table, got: %v", err)
	}
	if report.State != PartitionStateNonPartitioned || !report.Skipped || report.RelKind != RelKindOrdinary {
		t.Fatalf("unexpected report: %+v", report)
	}
	if report.AppliedCount != 0 || len(stub.execs()) != 0 {
		t.Fatalf("expected zero DDL execs on legacy heap table, got %d", len(stub.execs()))
	}
}

func TestEnsureMarketDataPartitionsMissingTableBehavior(t *testing.T) {
	now := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)

	t.Run("skip_when_create_parent_disabled", func(t *testing.T) {
		stub := newStubPG(stubRelKind(""))
		db := sql.OpenDB(stub)
		defer db.Close()

		report, err := EnsureMarketDataPartitions(t.Context(), db, PartitionOptions{
			Now:               now,
			MinuteMonthsBack:  0,
			MinuteMonthsAhead: 1,
			DailyYearsBack:    0,
			DailyYearsAhead:   1,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if report.State != PartitionStateMissing || !report.Skipped {
			t.Fatalf("unexpected report: %+v", report)
		}
		if len(stub.execs()) != 0 {
			t.Fatalf("expected no execs, got %d", len(stub.execs()))
		}
	})

	t.Run("create_parent_and_partitions_when_enabled", func(t *testing.T) {
		stub := newStubPG(stubRelKind(""))
		db := sql.OpenDB(stub)
		defer db.Close()

		report, err := EnsureMarketDataPartitions(t.Context(), db, PartitionOptions{
			Now:                   now,
			MinuteMonthsBack:      0,
			MinuteMonthsAhead:     1,
			DailyYearsBack:        0,
			DailyYearsAhead:       1,
			CreateParentIfMissing: true,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if report.State != PartitionStateCreated || report.Skipped || !report.ParentCreated {
			t.Fatalf("unexpected report: %+v", report)
		}
		// 3 parent DDLs + (3 level-1 + 3 1m + 3 1d) = 12 exec statements.
		if report.AppliedCount != 9 {
			t.Fatalf("expected 9 partitions applied, got %d", report.AppliedCount)
		}
		if got := len(stub.execs()); got != 12 {
			t.Fatalf("expected 12 total DDL execs, got %d", got)
		}
	})
}

func TestEnsureMarketDataPartitionsIdempotentOnPartitionedTable(t *testing.T) {
	stub := newStubPG(stubRelKind("p"))
	db := sql.OpenDB(stub)
	defer db.Close()

	opts := PartitionOptions{
		Now:               time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC),
		MinuteMonthsBack:  1,
		MinuteMonthsAhead: 1,
		DailyYearsBack:    1,
		DailyYearsAhead:   0,
	}

	first, err := EnsureMarketDataPartitions(t.Context(), db, opts)
	if err != nil {
		t.Fatalf("first run failed: %v", err)
	}
	second, err := EnsureMarketDataPartitions(t.Context(), db, opts)
	if err != nil {
		t.Fatalf("second run failed: %v", err)
	}

	if first.State != PartitionStateReady || second.State != PartitionStateReady {
		t.Fatalf("unexpected states: first=%+v second=%+v", first, second)
	}
	if first.AppliedCount != 10 || second.AppliedCount != 10 {
		t.Fatalf("expected 10 partitions per run, got %d / %d", first.AppliedCount, second.AppliedCount)
	}
	if got := len(stub.execs()); got != 20 {
		t.Fatalf("expected 20 total idempotent execs across 2 runs, got %d", got)
	}
}

func TestEnsureMarketDataPartitionsErrors(t *testing.T) {
	if _, err := EnsureMarketDataPartitions(t.Context(), nil, PartitionOptions{}); err == nil {
		t.Fatal("expected error for nil db")
	}

	t.Run("unsupported_relkind", func(t *testing.T) {
		stub := newStubPG(stubRelKind("v"))
		db := sql.OpenDB(stub)
		defer db.Close()

		if _, err := EnsureMarketDataPartitions(t.Context(), db, PartitionOptions{}); err == nil {
			t.Fatal("expected error for view relkind")
		}
	})

	t.Run("exec_failure_propagated", func(t *testing.T) {
		stub := newStubPG(stubRelKind("p"))
		stub.execErr = errors.New("boom")
		db := sql.OpenDB(stub)
		defer db.Close()

		if _, err := EnsureMarketDataPartitions(t.Context(), db, PartitionOptions{}); err == nil || !strings.Contains(err.Error(), "boom") {
			t.Fatalf("expected propagated exec error, got: %v", err)
		}
	})
}

// --- In-memory database/sql/driver stub for deterministic unit testing ---

type stubRelKind string

type stubPGConnector struct {
	mu      sync.Mutex
	relKind stubRelKind
	execErr error
	log     []string
}

func newStubPG(relKind stubRelKind) *stubPGConnector {
	return &stubPGConnector{relKind: relKind}
}

func (c *stubPGConnector) execs() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]string, len(c.log))
	copy(out, c.log)
	return out
}

func (c *stubPGConnector) Connect(context.Context) (driver.Conn, error) {
	return &stubPGConn{parent: c}, nil
}

func (c *stubPGConnector) Driver() driver.Driver { return stubPGDriver{} }

type stubPGDriver struct{}

func (stubPGDriver) Open(string) (driver.Conn, error) {
	return nil, errors.New("use sql.OpenDB")
}

type stubPGConn struct {
	parent *stubPGConnector
}

func (c *stubPGConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("not supported") }
func (c *stubPGConn) Close() error                        { return nil }
func (c *stubPGConn) Begin() (driver.Tx, error)           { return nil, errors.New("not supported") }

func (c *stubPGConn) ExecContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Result, error) {
	c.parent.mu.Lock()
	defer c.parent.mu.Unlock()
	if c.parent.execErr != nil {
		return nil, c.parent.execErr
	}
	c.parent.log = append(c.parent.log, query)
	return driver.RowsAffected(0), nil
}

func (c *stubPGConn) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	if strings.Contains(query, "pg_catalog.pg_class") {
		if c.parent.relKind == "" {
			return &stubSingleRow{empty: true}, nil
		}
		return &stubSingleRow{val: string(c.parent.relKind)}, nil
	}
	return nil, errors.New("unexpected query: " + query)
}

type stubSingleRow struct {
	val   string
	empty bool
	done  bool
}

func (r *stubSingleRow) Columns() []string { return []string{"relkind"} }
func (r *stubSingleRow) Close() error      { return nil }
func (r *stubSingleRow) Next(dest []driver.Value) error {
	if r.empty || r.done {
		return io.EOF
	}
	r.done = true
	dest[0] = r.val
	return nil
}
