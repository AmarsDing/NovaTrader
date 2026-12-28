package backtest

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"sort"
	"time"

	"server/pkg/tradecal"
)

// 面板是一次回测全部输入的列式快照。逐条记录的 JSON 清单装不下全市场：5000 只股票 200 个交易日就是一百万根日线。
// 同一份数据编码结果逐字节相同，可以直接取哈希作为数据身份。

const (
	panelMagic = "NTP1"
	// 与 market_data 的 numeric 小数位一致，按整数存可以无损还原。
	scalePrice  = 1e4
	scaleAmount = 1e4
	scaleAdj    = 1e8
	// panelMaxRaw 是解压上限，防止损坏或恶意内容耗尽内存。
	panelMaxRaw = 4 << 30
)

type panelMeta struct {
	Days    []int64               `json:"days"`
	Names   map[string][]NameSpan `json:"names"`
	Lists   map[string]int64      `json:"lists"`
	Delists map[string]int64      `json:"delists"`
	Phase   []PhasePoint          `json:"phase"`
	Remarks []string              `json:"remarks"`
	Daily   []panelBlock          `json:"daily"`
	Minute  []panelBlock          `json:"minute"`
	Seals   []SealPoint           `json:"seals,omitempty"`
}

type panelBlock struct {
	Day    string `json:"day,omitempty"`
	Symbol string `json:"symbol"`
	N      int    `json:"n"`
}

// EncodePanel 把数据源快照编码成确定性的压缩字节。
func EncodePanel(m *Memory) ([]byte, error) {
	meta := panelMeta{Names: map[string][]NameSpan{}, Lists: unixMap(m.Lists), Delists: unixMap(m.Delists), Remarks: m.Remarks}
	for _, d := range m.Days {
		meta.Days = append(meta.Days, d.Unix())
	}
	for sym, spans := range m.NameMap {
		for _, s := range spans {
			s.Start, s.End = utcOrZero(s.Start), utcOrZero(s.End)
			meta.Names[sym] = append(meta.Names[sym], s)
		}
	}
	for _, p := range m.Phase {
		p.AsOf = p.AsOf.UTC()
		meta.Phase = append(meta.Phase, p)
	}
	for _, p := range m.Seals {
		p.Day = p.Day.UTC()
		meta.Seals = append(meta.Seals, p)
	}
	syms := sortedKeys(m.Daily)
	for _, s := range syms {
		meta.Daily = append(meta.Daily, panelBlock{Symbol: s, N: len(m.Daily[s])})
	}
	days := sortedKeys(m.Minute)
	for _, d := range days {
		for _, s := range sortedKeys(m.Minute[d]) {
			meta.Minute = append(meta.Minute, panelBlock{Day: d, Symbol: s, N: len(m.Minute[d][s])})
		}
	}
	head, err := json.Marshal(meta)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	out.WriteString(panelMagic)
	z := gzip.NewWriter(&out) // 不写文件名和时间，输出只取决于内容
	w := &panelWriter{w: bufio.NewWriterSize(z, 1<<16)}
	w.uint(uint64(len(head)))
	w.w.Write(head)
	for _, s := range syms {
		bars := m.Daily[s]
		w.ints(len(bars), func(i int) int64 { return bars[i].Day.Unix() })
		w.floats(len(bars), scalePrice, func(i int) float64 { return bars[i].Open })
		w.floats(len(bars), scalePrice, func(i int) float64 { return bars[i].High })
		w.floats(len(bars), scalePrice, func(i int) float64 { return bars[i].Low })
		w.floats(len(bars), scalePrice, func(i int) float64 { return bars[i].Close })
		w.floats(len(bars), scalePrice, func(i int) float64 { return bars[i].PreClose })
		w.floats(len(bars), scaleAmount, func(i int) float64 { return bars[i].Amount })
		w.floats(len(bars), scaleAdj, func(i int) float64 { return bars[i].Adj })
		w.ints(len(bars), func(i int) int64 { return bars[i].Volume })
	}
	for _, b := range meta.Minute {
		bars := m.Minute[b.Day][b.Symbol]
		w.ints(len(bars), func(i int) int64 { return bars[i].Time.Unix() })
		w.floats(len(bars), scalePrice, func(i int) float64 { return bars[i].Open })
		w.floats(len(bars), scalePrice, func(i int) float64 { return bars[i].High })
		w.floats(len(bars), scalePrice, func(i int) float64 { return bars[i].Low })
		w.floats(len(bars), scalePrice, func(i int) float64 { return bars[i].Close })
		w.floats(len(bars), scaleAmount, func(i int) float64 { return bars[i].Amount })
		w.ints(len(bars), func(i int) int64 { return bars[i].Volume })
	}
	if err := w.w.Flush(); err != nil {
		return nil, err
	}
	if err := z.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// DecodePanel 还原 EncodePanel 的内容。
func DecodePanel(p []byte) (*Memory, error) {
	if !bytes.HasPrefix(p, []byte(panelMagic)) {
		return nil, fmt.Errorf("backtest: not a data panel")
	}
	z, err := gzip.NewReader(bytes.NewReader(p[len(panelMagic):]))
	if err != nil {
		return nil, fmt.Errorf("backtest: panel: %w", err)
	}
	r := &panelReader{r: bufio.NewReaderSize(io.LimitReader(z, panelMaxRaw), 1<<16)}
	size := r.uint()
	if r.err == nil && size > 256<<20 {
		return nil, fmt.Errorf("backtest: panel header too large")
	}
	if r.err != nil {
		return nil, fmt.Errorf("backtest: panel: %w", r.err)
	}
	head := make([]byte, size)
	if _, err = io.ReadFull(r.r, head); err != nil {
		return nil, fmt.Errorf("backtest: panel: %w", err)
	}
	var meta panelMeta
	if err = json.Unmarshal(head, &meta); err != nil {
		return nil, fmt.Errorf("backtest: panel: %w", err)
	}
	sh := tradecal.Shanghai()
	m := &Memory{Daily: map[string][]DayBar{}, Minute: map[string]map[string][]MinBar{}, NameMap: map[string][]NameSpan{},
		Lists: timeMap(meta.Lists), Delists: timeMap(meta.Delists), Remarks: meta.Remarks}
	for _, d := range meta.Days {
		m.Days = append(m.Days, time.Unix(d, 0).In(sh))
	}
	for sym, spans := range meta.Names {
		for _, s := range spans {
			if !s.Start.IsZero() {
				s.Start = s.Start.In(sh)
			}
			if !s.End.IsZero() {
				s.End = s.End.In(sh)
			}
			m.NameMap[sym] = append(m.NameMap[sym], s)
		}
	}
	for _, x := range meta.Phase {
		x.AsOf = x.AsOf.In(sh)
		m.Phase = append(m.Phase, x)
	}
	for _, x := range meta.Seals {
		x.Day = x.Day.In(sh)
		m.Seals = append(m.Seals, x)
	}
	for _, b := range meta.Daily {
		if b.N < 0 || b.N > 1<<20 {
			return nil, fmt.Errorf("backtest: panel block size %d", b.N)
		}
		bars := make([]DayBar, b.N)
		r.ints(b.N, func(i int, v int64) { bars[i].Day = time.Unix(v, 0).In(sh) })
		r.floats(b.N, scalePrice, func(i int, v float64) { bars[i].Open = v })
		r.floats(b.N, scalePrice, func(i int, v float64) { bars[i].High = v })
		r.floats(b.N, scalePrice, func(i int, v float64) { bars[i].Low = v })
		r.floats(b.N, scalePrice, func(i int, v float64) { bars[i].Close = v })
		r.floats(b.N, scalePrice, func(i int, v float64) { bars[i].PreClose = v })
		r.floats(b.N, scaleAmount, func(i int, v float64) { bars[i].Amount = v })
		r.floats(b.N, scaleAdj, func(i int, v float64) { bars[i].Adj = v })
		r.ints(b.N, func(i int, v int64) { bars[i].Volume = v })
		if r.err != nil {
			return nil, fmt.Errorf("backtest: panel %s: %w", b.Symbol, r.err)
		}
		m.Daily[b.Symbol] = bars
	}
	for _, b := range meta.Minute {
		if b.N < 0 || b.N > 1<<20 {
			return nil, fmt.Errorf("backtest: panel block size %d", b.N)
		}
		bars := make([]MinBar, b.N)
		r.ints(b.N, func(i int, v int64) { bars[i].Time = time.Unix(v, 0).In(sh) })
		r.floats(b.N, scalePrice, func(i int, v float64) { bars[i].Open = v })
		r.floats(b.N, scalePrice, func(i int, v float64) { bars[i].High = v })
		r.floats(b.N, scalePrice, func(i int, v float64) { bars[i].Low = v })
		r.floats(b.N, scalePrice, func(i int, v float64) { bars[i].Close = v })
		r.floats(b.N, scaleAmount, func(i int, v float64) { bars[i].Amount = v })
		r.ints(b.N, func(i int, v int64) { bars[i].Volume = v })
		if r.err != nil {
			return nil, fmt.Errorf("backtest: panel %s %s: %w", b.Day, b.Symbol, r.err)
		}
		if m.Minute[b.Day] == nil {
			m.Minute[b.Day] = map[string][]MinBar{}
		}
		m.Minute[b.Day][b.Symbol] = bars
	}
	return m, nil
}

type panelWriter struct {
	w   *bufio.Writer
	buf [binary.MaxVarintLen64]byte
}

func (w *panelWriter) uint(v uint64) { w.w.Write(w.buf[:binary.PutUvarint(w.buf[:], v)]) }
func (w *panelWriter) int(v int64)   { w.w.Write(w.buf[:binary.PutVarint(w.buf[:], v)]) }

func (w *panelWriter) ints(n int, at func(int) int64) {
	prev := int64(0)
	for i := 0; i < n; i++ {
		v := at(i)
		w.int(v - prev)
		prev = v
	}
}

// floats 整列都能按 scale 无损取整时存差分整数，否则整列存原始位。
func (w *panelWriter) floats(n int, scale float64, at func(int) float64) {
	exact := true
	for i := 0; i < n && exact; i++ {
		v := at(i)
		k := math.Round(v * scale)
		exact = math.Abs(k) < 1<<53 && math.Float64bits(k/scale) == math.Float64bits(v)
	}
	if !exact {
		w.uint(1)
		for i := 0; i < n; i++ {
			binary.LittleEndian.PutUint64(w.buf[:8], math.Float64bits(at(i)))
			w.w.Write(w.buf[:8])
		}
		return
	}
	w.uint(0)
	w.ints(n, func(i int) int64 { return int64(math.Round(at(i) * scale)) })
}

type panelReader struct {
	r   *bufio.Reader
	err error
}

func (r *panelReader) uint() uint64 {
	if r.err != nil {
		return 0
	}
	var v uint64
	v, r.err = binary.ReadUvarint(r.r)
	return v
}

func (r *panelReader) ints(n int, set func(int, int64)) {
	prev := int64(0)
	for i := 0; i < n && r.err == nil; i++ {
		var d int64
		if d, r.err = binary.ReadVarint(r.r); r.err == nil {
			prev += d
			set(i, prev)
		}
	}
}

func (r *panelReader) floats(n int, scale float64, set func(int, float64)) {
	switch r.uint() {
	case 0:
		r.ints(n, func(i int, v int64) { set(i, float64(v)/scale) })
	case 1:
		var b [8]byte
		for i := 0; i < n && r.err == nil; i++ {
			if _, r.err = io.ReadFull(r.r, b[:]); r.err == nil {
				set(i, math.Float64frombits(binary.LittleEndian.Uint64(b[:])))
			}
		}
	default:
		if r.err == nil {
			r.err = fmt.Errorf("unknown column encoding")
		}
	}
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func unixMap(in map[string]time.Time) map[string]int64 {
	out := make(map[string]int64, len(in))
	for k, t := range in {
		out[k] = t.Unix()
	}
	return out
}

func timeMap(in map[string]int64) map[string]time.Time {
	out := make(map[string]time.Time, len(in))
	for k, v := range in {
		out[k] = time.Unix(v, 0).In(tradecal.Shanghai())
	}
	return out
}

func utcOrZero(t time.Time) time.Time {
	if t.IsZero() {
		return time.Time{}
	}
	return t.UTC()
}
