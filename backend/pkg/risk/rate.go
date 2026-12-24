package risk

import (
	"sync"
	"time"

	"server/pkg/tradecal"
)

type symbolMinuteEntry struct {
	at     time.Time
	volume int
	amount float64
}

// Rate 统计申报加撤单笔数：近 1 秒、当日总计、当日申报笔数、当日撤单笔数与单标近 1 分钟自成交量额（按上海日期换日）。并发安全。
type Rate struct {
	mu           sync.Mutex
	recent       []time.Time
	day          string
	today        int
	ordersToday  int
	cancelsToday int
	symMinute    map[string][]symbolMinuteEntry
}

// Record 记一笔申报或撤单（兼容既有调用，计入近 1 秒与当日总计）。
func (r *Rate) Record(t time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.roll(t)
	r.recent = append(r.recent, t)
	r.today++
}

// RecordOrder 记一笔新申报，同时更新速度窗口与当日申报计数（用于 R14 撤单率分母）。
func (r *Rate) RecordOrder(t time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.roll(t)
	r.recent = append(r.recent, t)
	r.today++
	r.ordersToday++
}

// RecordResubmit 记同一委托的二次过审（实盘确认时）：占近 1 秒速度窗口，不重复计入当日笔数。
func (r *Rate) RecordResubmit(t time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.roll(t)
	r.recent = append(r.recent, t)
}

// Restore 用库里的当日申报、撤单笔数恢复计数，供重启后续算。
func (r *Rate) Restore(t time.Time, orders, cancels int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.roll(t)
	r.today, r.ordersToday, r.cancelsToday = orders+cancels, orders, cancels
}

// RecordCancel 记一笔撤单，同时更新速度窗口与当日撤单计数（用于 R14 撤单率分子）。
func (r *Rate) RecordCancel(t time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.roll(t)
	r.recent = append(r.recent, t)
	r.today++
	r.cancelsToday++
}

// RecordSymbolOrder 记一笔单标的近 1 分钟申报量/额（用于 R14 1 分钟量比累计上限）。
func (r *Rate) RecordSymbolOrder(sym string, volume int, amount float64, t time.Time) {
	if sym == "" || (volume <= 0 && amount <= 0) {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.roll(t)
	if r.symMinute == nil {
		r.symMinute = map[string][]symbolMinuteEntry{}
	}
	entries := r.pruneSymbolLocked(sym, t)
	r.symMinute[sym] = append(entries, symbolMinuteEntry{at: t, volume: volume, amount: amount})
}

// SymbolMinuteCounts 返回单标的近 1 分钟内已放行的累计股数与金额。
func (r *Rate) SymbolMinuteCounts(sym string, t time.Time) (volume int, amount float64) {
	if sym == "" {
		return 0, 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.roll(t)
	entries := r.pruneSymbolLocked(sym, t)
	if len(entries) == 0 {
		delete(r.symMinute, sym)
		return 0, 0
	}
	r.symMinute[sym] = entries
	for _, e := range entries {
		volume += e.volume
		amount += e.amount
	}
	return volume, amount
}

func (r *Rate) pruneSymbolLocked(sym string, t time.Time) []symbolMinuteEntry {
	entries := r.symMinute[sym]
	cut := 0
	for cut < len(entries) && t.Sub(entries[cut].at) >= time.Minute {
		cut++
	}
	return entries[cut:]
}

// Counts 返回此刻近 1 秒和当日的总笔数。
func (r *Rate) Counts(t time.Time) (lastSecond, today int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.roll(t)
	return len(r.recent), r.today
}

// ComplianceCounts 返回 R14 2025.07 合规所需的完整计数快照。
func (r *Rate) ComplianceCounts(t time.Time) (lastSecond, today, ordersToday, cancelsToday int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.roll(t)
	return len(r.recent), r.today, r.ordersToday, r.cancelsToday
}

// CancelRatio 返回当日撤单率与是否已达考核笔数门槛（当日申报 >= 20）。
func (r *Rate) CancelRatio(t time.Time) (ratio float64, applicable bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.roll(t)
	if r.ordersToday < CancelRatioMinOrders {
		return 0, false
	}
	return float64(r.cancelsToday) / float64(r.ordersToday), true
}

func (r *Rate) roll(t time.Time) {
	if d := t.In(tradecal.Shanghai()).Format("2006-01-02"); d != r.day {
		r.day, r.today, r.ordersToday, r.cancelsToday, r.recent = d, 0, 0, 0, r.recent[:0]
		r.symMinute = nil
	}
	cut := 0
	for cut < len(r.recent) && t.Sub(r.recent[cut]) >= time.Second {
		cut++
	}
	r.recent = r.recent[cut:]
}
