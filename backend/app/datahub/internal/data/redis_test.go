package data

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"server/app/datahub/internal/biz"
	"server/pkg/market"

	"github.com/go-redis/redis/v8"
)

// miniRedis 是用于单测的轻量 RESP2 内存服务器，同时记录收到的每条命令名以便断言 O(1) 复杂度。
type miniRedis struct {
	ln   net.Listener
	mu   sync.Mutex
	kv   map[string]string
	hash map[string]map[string]string
	cmds []string
}

func startMiniRedis(t *testing.T) (*miniRedis, *redis.Client) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	m := &miniRedis{
		ln:   ln,
		kv:   map[string]string{},
		hash: map[string]map[string]string{},
	}
	go m.serve()
	rdb := redis.NewClient(&redis.Options{Addr: ln.Addr().String(), PoolSize: 2})
	t.Cleanup(func() {
		_ = rdb.Close()
		_ = ln.Close()
	})
	return m, rdb
}

func (m *miniRedis) resetCmds() {
	m.mu.Lock()
	m.cmds = nil
	m.mu.Unlock()
}

func (m *miniRedis) cmdCount(name string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	want := strings.ToUpper(name)
	n := 0
	for _, c := range m.cmds {
		if c == want {
			n++
		}
	}
	return n
}

func (m *miniRedis) serve() {
	for {
		conn, err := m.ln.Accept()
		if err != nil {
			return
		}
		go m.handle(conn)
	}
}

func (m *miniRedis) handle(conn net.Conn) {
	defer conn.Close()
	r := bufio.NewReader(conn)
	w := bufio.NewWriter(conn)
	inMulti := false
	var queued [][]string
	for {
		args, err := readRESP(r)
		if err != nil {
			return
		}
		if len(args) == 0 {
			continue
		}
		cmd := strings.ToUpper(args[0])
		if cmd == "MULTI" {
			inMulti = true
			queued = nil
			_, _ = w.WriteString("+OK\r\n")
			_ = w.Flush()
			continue
		}
		if cmd == "EXEC" {
			inMulti = false
			_, _ = fmt.Fprintf(w, "*%d\r\n", len(queued))
			for _, q := range queued {
				m.execOne(w, q)
			}
			queued = nil
			_ = w.Flush()
			continue
		}
		if inMulti {
			queued = append(queued, args)
			_, _ = w.WriteString("+QUEUED\r\n")
			_ = w.Flush()
			continue
		}
		m.execOne(w, args)
		_ = w.Flush()
	}
}

func (m *miniRedis) execOne(w *bufio.Writer, args []string) {
	cmd := strings.ToUpper(args[0])
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cmds = append(m.cmds, cmd)
	switch cmd {
	case "HELLO":
		_, _ = w.WriteString("-ERR unknown command\r\n")
	case "PING":
		_, _ = w.WriteString("+PONG\r\n")
	case "CLIENT":
		_, _ = w.WriteString("+OK\r\n")
	case "SET":
		if len(args) >= 3 {
			m.kv[args[1]] = args[2]
		}
		_, _ = w.WriteString("+OK\r\n")
	case "GET":
		if v, ok := m.kv[args[1]]; ok {
			writeBulk(w, v)
		} else {
			_, _ = w.WriteString("$-1\r\n")
		}
	case "HSET":
		h := m.hash[args[1]]
		if h == nil {
			h = map[string]string{}
			m.hash[args[1]] = h
		}
		added := 0
		for i := 2; i+1 < len(args); i += 2 {
			if _, ok := h[args[i]]; !ok {
				added++
			}
			h[args[i]] = args[i+1]
		}
		_, _ = fmt.Fprintf(w, ":%d\r\n", added)
	case "HGET":
		if h := m.hash[args[1]]; h != nil {
			if v, ok := h[args[2]]; ok {
				writeBulk(w, v)
				return
			}
		}
		_, _ = w.WriteString("$-1\r\n")
	case "HGETALL":
		h := m.hash[args[1]]
		_, _ = fmt.Fprintf(w, "*%d\r\n", len(h)*2)
		for k, v := range h {
			writeBulk(w, k)
			writeBulk(w, v)
		}
	default:
		_, _ = w.WriteString("+OK\r\n")
	}
}

func writeBulk(w *bufio.Writer, s string) {
	_, _ = fmt.Fprintf(w, "$%d\r\n%s\r\n", len(s), s)
}

func readRESP(r *bufio.Reader) ([]string, error) {
	line, err := r.ReadString('\n')
	if err != nil {
		return nil, err
	}
	line = strings.TrimRight(line, "\r\n")
	if !strings.HasPrefix(line, "*") {
		return strings.Fields(line), nil
	}
	n, err := strconv.Atoi(line[1:])
	if err != nil {
		return nil, err
	}
	args := make([]string, 0, n)
	for i := 0; i < n; i++ {
		hdr, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		hdr = strings.TrimRight(hdr, "\r\n")
		sz, err := strconv.Atoi(strings.TrimPrefix(hdr, "$"))
		if err != nil {
			return nil, err
		}
		buf := make([]byte, sz+2)
		if _, err := io.ReadFull(r, buf); err != nil {
			return nil, err
		}
		args = append(args, string(buf[:sz]))
	}
	return args, nil
}

func TestMarkStaleIsO1AndCheckedOnRead(t *testing.T) {
	mr, rdb := startMiniRedis(t)
	store := NewSnapshotStore(rdb)
	t0 := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	store.now = func() time.Time { return t0 }

	ctx := context.Background()
	items := make([]biz.Snapshot, 0, 50)
	for i := 0; i < 50; i++ {
		items = append(items, market.Snapshot{
			Symbol: fmt.Sprintf("60%04d.SH", i),
			Time:   t0,
			AsOf:   t0,
			Source: "tdx",
			Last:   10.5,
		})
	}
	if err := store.WriteSnapshots(ctx, items, biz.SnapshotMeta{AsOf: t0, Source: "tdx", Count: len(items), Seq: 1}); err != nil {
		t.Fatal(err)
	}
	meta1, err := store.Meta(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if meta1.Stale || meta1.StaleSince != nil || meta1.GenerationEpoch != 1 {
		t.Fatalf("fresh meta=%+v", meta1)
	}

	// 验证 O(1) MarkStale：绝对不调用 HGETALL 或 HSET，只写 1 次 SET snap:meta
	mr.resetCmds()
	t1 := t0.Add(15 * time.Second)
	store.now = func() time.Time { return t1 }
	if err := store.MarkStale(ctx, meta1); err != nil {
		t.Fatal(err)
	}
	if got := mr.cmdCount("HGETALL"); got != 0 {
		t.Fatalf("MarkStale must be O(1), got %d HGETALL calls", got)
	}
	if got := mr.cmdCount("HSET"); got != 0 {
		t.Fatalf("MarkStale must not rewrite hash entries, got %d HSET calls", got)
	}
	if got := mr.cmdCount("SET"); got != 1 {
		t.Fatalf("MarkStale must issue exactly 1 SET on snap:meta, got %d", got)
	}

	meta2, err := store.Meta(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !meta2.Stale || meta2.StaleSince == nil || !meta2.StaleSince.Equal(t1) || meta2.GenerationEpoch <= meta1.GenerationEpoch {
		t.Fatalf("stale meta=%+v", meta2)
	}

	// 读端通过 O(1) HGET + GET snap:meta 自动识别陈旧
	mr.resetCmds()
	snap, err := store.GetSnapshot(ctx, "600000.SH")
	if err != nil || snap == nil {
		t.Fatalf("snap=%+v err=%v", snap, err)
	}
	if !snap.Stale {
		t.Fatalf("expected snapshot stale via snap:meta, got %+v", snap)
	}
	if mr.cmdCount("HGET") != 1 || mr.cmdCount("HGETALL") != 0 {
		t.Fatalf("GetSnapshot must use HGET only")
	}

	// 缺失代码返回 nil, nil（没取到 != 0）
	miss, err := store.GetSnapshot(ctx, "999999.SH")
	if err != nil || miss != nil {
		t.Fatalf("missing symbol want (nil, nil), got (%+v, %v)", miss, err)
	}

	// 恢复新批次后自动清除 stale 且 generation_epoch 再次递增
	t2 := t1.Add(3 * time.Second)
	store.now = func() time.Time { return t2 }
	items[0].Time = t2
	items[0].AsOf = t2
	if err := store.WriteSnapshots(ctx, items[:1], biz.SnapshotMeta{AsOf: t2, Source: "tdx", Count: 1, Seq: 2}); err != nil {
		t.Fatal(err)
	}
	meta3, _ := store.Meta(ctx)
	if meta3.Stale || meta3.StaleSince != nil || meta3.GenerationEpoch <= meta2.GenerationEpoch {
		t.Fatalf("recovered meta=%+v", meta3)
	}
	fresh, err := store.GetSnapshot(ctx, "600000.SH")
	if err != nil || fresh == nil || fresh.Stale {
		t.Fatalf("expected fresh snapshot, got %+v err=%v", fresh, err)
	}
}

func TestIsSnapshotStaleBoundary(t *testing.T) {
	t0 := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	t1 := t0.Add(10 * time.Second)
	meta := biz.SnapshotMeta{Stale: true, StaleSince: &t1}

	if !IsSnapshotStale(market.Snapshot{AsOf: t0}, meta) {
		t.Fatal("snapshot written before stale_since must be stale")
	}
	if !IsSnapshotStale(market.Snapshot{AsOf: t1}, meta) {
		t.Fatal("snapshot written at stale_since must be stale")
	}
	if IsSnapshotStale(market.Snapshot{AsOf: t1.Add(time.Second)}, meta) {
		t.Fatal("snapshot written strictly after stale_since must not be marked stale by old meta")
	}
	if !IsSnapshotStale(market.Snapshot{AsOf: t1.Add(time.Second), Stale: true}, biz.SnapshotMeta{Stale: false}) {
		t.Fatal("snapshot with own Stale=true must remain stale")
	}
}
