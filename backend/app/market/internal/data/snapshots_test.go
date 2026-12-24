package data

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"server/pkg/market"

	"github.com/go-kratos/kratos/v2/log"
	"github.com/go-redis/redis/v8"
)

type miniSnapRedis struct {
	ln   net.Listener
	mu   sync.Mutex
	kv   map[string]string
	hash map[string]map[string]string
	cmds []string
}

func startMiniSnapRedis(t *testing.T) (*miniSnapRedis, *redis.Client) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	m := &miniSnapRedis{
		ln:   ln,
		kv:   map[string]string{},
		hash: map[string]map[string]string{},
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go m.handle(c)
		}
	}()
	rdb := redis.NewClient(&redis.Options{Addr: ln.Addr().String(), PoolSize: 2})
	t.Cleanup(func() {
		_ = rdb.Close()
		_ = ln.Close()
	})
	return m, rdb
}

func (m *miniSnapRedis) resetCmds() {
	m.mu.Lock()
	m.cmds = nil
	m.mu.Unlock()
}

func (m *miniSnapRedis) cmdCount(name string) int {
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

func (m *miniSnapRedis) handle(conn net.Conn) {
	defer conn.Close()
	r := bufio.NewReader(conn)
	w := bufio.NewWriter(conn)
	for {
		args, err := readSnapRESP(r)
		if err != nil {
			return
		}
		if len(args) == 0 {
			continue
		}
		cmd := strings.ToUpper(args[0])
		m.mu.Lock()
		m.cmds = append(m.cmds, cmd)
		switch cmd {
		case "HELLO":
			_, _ = w.WriteString("-ERR unknown command\r\n")
		case "CLIENT":
			_, _ = w.WriteString("+OK\r\n")
		case "SET":
			if len(args) >= 3 {
				m.kv[args[1]] = args[2]
			}
			_, _ = w.WriteString("+OK\r\n")
		case "GET":
			if v, ok := m.kv[args[1]]; ok {
				writeSnapBulk(w, v)
			} else {
				_, _ = w.WriteString("$-1\r\n")
			}
		case "HSET":
			h := m.hash[args[1]]
			if h == nil {
				h = map[string]string{}
				m.hash[args[1]] = h
			}
			for i := 2; i+1 < len(args); i += 2 {
				h[args[i]] = args[i+1]
			}
			_, _ = w.WriteString(":1\r\n")
		case "HGET":
			if h := m.hash[args[1]]; h != nil {
				if v, ok := h[args[2]]; ok {
					writeSnapBulk(w, v)
					m.mu.Unlock()
					_ = w.Flush()
					continue
				}
			}
			_, _ = w.WriteString("$-1\r\n")
		case "HMGET":
			h := m.hash[args[1]]
			fields := args[2:]
			_, _ = fmt.Fprintf(w, "*%d\r\n", len(fields))
			for _, f := range fields {
				if h != nil {
					if v, ok := h[f]; ok {
						writeSnapBulk(w, v)
						continue
					}
				}
				_, _ = w.WriteString("$-1\r\n")
			}
		case "HGETALL":
			h := m.hash[args[1]]
			_, _ = fmt.Fprintf(w, "*%d\r\n", len(h)*2)
			for k, v := range h {
				writeSnapBulk(w, k)
				writeSnapBulk(w, v)
			}
		default:
			_, _ = w.WriteString("+OK\r\n")
		}
		m.mu.Unlock()
		_ = w.Flush()
	}
}

func writeSnapBulk(w *bufio.Writer, s string) {
	_, _ = fmt.Fprintf(w, "$%d\r\n%s\r\n", len(s), s)
}

func readSnapRESP(r *bufio.Reader) ([]string, error) {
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

func TestSnapshotsGetOneGetManyAndMetaStale(t *testing.T) {
	mr, rdb := startMiniSnapRedis(t)
	snaps := NewSnapshots(rdb, log.DefaultLogger)
	ctx := context.Background()

	t0 := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	seed := func(sym string, last float64) {
		b, _ := json.Marshal(market.Snapshot{Symbol: sym, Time: t0, AsOf: t0, Last: last})
		if err := rdb.HSet(ctx, market.SnapshotKey, sym, b).Err(); err != nil {
			t.Fatal(err)
		}
	}
	seed("600519.SH", 1800)
	seed("000001.SZ", 12.5)
	seed("300750.SZ", 260)

	// GetOne 必须走 HGET，严禁 HGETALL
	mr.resetCmds()
	got, err := snaps.GetOne(ctx, "600519.SH")
	if err != nil || got == nil || got.Last != 1800 || got.Stale {
		t.Fatalf("GetOne=%+v err=%v", got, err)
	}
	if mr.cmdCount("HGET") != 1 || mr.cmdCount("HGETALL") != 0 {
		t.Fatalf("GetOne commands: HGET=%d HGETALL=%d", mr.cmdCount("HGET"), mr.cmdCount("HGETALL"))
	}

	// 不存在的键返回 (nil, nil)
	miss, err := snaps.GetOne(ctx, "999999.SH")
	if err != nil || miss != nil {
		t.Fatalf("missing GetOne=(%+v, %v)", miss, err)
	}

	// GetMany 必须走 HMGET，跳过缺键
	mr.resetCmds()
	many, err := snaps.GetMany(ctx, []string{"600519.SH", "999999.SH", "300750.SZ"})
	if err != nil || len(many) != 2 {
		t.Fatalf("GetMany=%+v err=%v", many, err)
	}
	if mr.cmdCount("HMGET") != 1 || mr.cmdCount("HGETALL") != 0 {
		t.Fatalf("GetMany commands: HMGET=%d HGETALL=%d", mr.cmdCount("HMGET"), mr.cmdCount("HGETALL"))
	}

	// 写 O(1) snap:meta stale_since 后，GetOne / GetMany / All 读出自动标记 Stale=true
	staleSince := t0.Add(5 * time.Second)
	metaBytes, _ := json.Marshal(snapMeta{Stale: true, StaleSince: &staleSince, GenerationEpoch: 2})
	if err := rdb.Set(ctx, snapMetaKey, metaBytes, 0).Err(); err != nil {
		t.Fatal(err)
	}
	s1, err := snaps.GetOne(ctx, "600519.SH")
	if err != nil || s1 == nil || !s1.Stale {
		t.Fatalf("expected stale via snap:meta on GetOne, got %+v err=%v", s1, err)
	}
	sMany, err := snaps.GetMany(ctx, []string{"600519.SH", "000001.SZ"})
	if err != nil || len(sMany) != 2 || !sMany[0].Stale || !sMany[1].Stale {
		t.Fatalf("expected stale via snap:meta on GetMany, got %+v err=%v", sMany, err)
	}
	sAll, err := snaps.All(ctx)
	if err != nil || len(sAll) != 3 {
		t.Fatalf("All=%+v err=%v", sAll, err)
	}
	for _, s := range sAll {
		if !s.Stale {
			t.Fatalf("expected stale via snap:meta on All, got %+v", s)
		}
	}
}
