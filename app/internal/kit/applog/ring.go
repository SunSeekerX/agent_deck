package applog

import (
	"fmt"
	"strings"
	"sync"
	"time"
)

// DefaultRingCapacity 为进程内实时日志环形缓冲区的默认保留条数上限
const DefaultRingCapacity = 2000

// Entry 描述一条已脱敏的结构化运行日志（供内存实时查看器与诊断导出共用）
type Entry struct {
	Seq       uint64            `json:"seq"`
	Time      time.Time         `json:"ts"`
	Level     Level             `json:"level"`
	Component string            `json:"comp,omitempty"`
	Message   string            `json:"msg"`
	Source    string            `json:"src,omitempty"`
	Attrs     map[string]string `json:"attrs,omitempty"`
}

// FormatLine 将单条日志格式化为人类易读的单行文本（用于剪贴板复制与纯文本导出）
func (e Entry) FormatLine(loc *time.Location) string {
	t := e.Time
	if loc != nil {
		t = t.In(loc)
	}
	var b strings.Builder
	b.WriteString(t.Format("2006-01-02 15:04:05.000"))
	b.WriteString(" [")
	b.WriteString(strings.ToUpper(e.Level.String()))
	b.WriteString("]")
	if e.Component != "" {
		b.WriteString(" [")
		b.WriteString(e.Component)
		b.WriteString("]")
	}
	b.WriteByte(' ')
	b.WriteString(e.Message)
	if len(e.Attrs) > 0 {
		// 按键名稳定排序以保持可读性
		keys := make([]string, 0, len(e.Attrs))
		for k := range e.Attrs {
			keys = append(keys, k)
		}
		sortStrings(keys)
		for _, k := range keys {
			b.WriteByte(' ')
			b.WriteString(k)
			b.WriteByte('=')
			b.WriteString(e.Attrs[k])
		}
	}
	if e.Source != "" {
		b.WriteString(" (")
		b.WriteString(e.Source)
		b.WriteByte(')')
	}
	return b.String()
}

// EntryFilter 控制从内存环形缓冲检索实时日志的过滤条件
type EntryFilter struct {
	MinLevel  Level
	ExactOnly bool // 为 true 时仅匹配等于 MinLevel 的级别
	Component string
	Query     string
	Limit     int
	Newest    bool // 为 true 时按最新在前排序
}

// RingBuffer 为固定容量的并发安全内存日志环形缓冲，支持实时订阅通知
type RingBuffer struct {
	mu      sync.RWMutex
	items   []Entry
	cap     int
	head    int
	count   int
	nextSeq uint64

	warnCount  uint64
	errorCount uint64

	subMu   sync.Mutex
	nextSub uint64
	subs    map[uint64]func()
}

// NewRingBuffer 创建指定容量的内存环形缓冲
func NewRingBuffer(capacity int) *RingBuffer {
	if capacity <= 0 {
		capacity = DefaultRingCapacity
	}
	return &RingBuffer{
		items: make([]Entry, capacity),
		cap:   capacity,
		subs:  make(map[uint64]func()),
	}
}

// Push 追加一条已脱敏日志并通知订阅者
func (r *RingBuffer) Push(e Entry) uint64 {
	if r == nil {
		return 0
	}
	r.mu.Lock()
	r.nextSeq++
	e.Seq = r.nextSeq
	if e.Level >= LevelError {
		r.errorCount++
	} else if e.Level >= LevelWarn {
		r.warnCount++
	}
	idx := (r.head + r.count) % r.cap
	if r.count < r.cap {
		r.items[idx] = e
		r.count++
	} else {
		r.items[r.head] = e
		r.head = (r.head + 1) % r.cap
	}
	r.mu.Unlock()

	r.notifySubscribers()
	return e.Seq
}

// Snapshot 按过滤条件返回环形缓冲中的日志副本
func (r *RingBuffer) Snapshot(filter EntryFilter) []Entry {
	if r == nil {
		return nil
	}
	q := strings.ToLower(strings.TrimSpace(filter.Query))
	comp := strings.ToLower(strings.TrimSpace(filter.Component))
	limit := filter.Limit
	if limit <= 0 || limit > r.cap {
		limit = r.cap
	}

	r.mu.RLock()
	total := r.count
	if total == 0 {
		r.mu.RUnlock()
		return nil
	}
	out := make([]Entry, 0, min(total, limit))
	match := func(e Entry) bool {
		if filter.ExactOnly {
			if e.Level != filter.MinLevel {
				return false
			}
		} else if e.Level < filter.MinLevel {
			return false
		}
		if comp != "" && !strings.Contains(strings.ToLower(e.Component), comp) {
			return false
		}
		if q != "" {
			if !entryMatchesQuery(e, q) {
				return false
			}
		}
		return true
	}

	if filter.Newest {
		for i := total - 1; i >= 0 && len(out) < limit; i-- {
			e := r.items[(r.head+i)%r.cap]
			if match(e) {
				out = append(out, cloneEntry(e))
			}
		}
	} else {
		// 先扫描满足条件的条目，保留最新 limit 条按时间正序输出
		for i := 0; i < total; i++ {
			e := r.items[(r.head+i)%r.cap]
			if match(e) {
				out = append(out, cloneEntry(e))
			}
		}
		if len(out) > limit {
			out = out[len(out)-limit:]
		}
	}
	r.mu.RUnlock()
	return out
}

// Tail 返回最近 n 条日志（按时间正序，适合附加到崩溃报告末尾）
func (r *RingBuffer) Tail(n int) []Entry {
	if r == nil || n <= 0 {
		return nil
	}
	return r.Snapshot(EntryFilter{
		MinLevel: LevelDebug,
		Limit:    n,
		Newest:   false,
	})
}

// Counts 返回当前缓冲条目数、历史累计序列号、警告与错误计数
func (r *RingBuffer) Counts() (buffered int, totalSeq, warns, errors uint64) {
	if r == nil {
		return 0, 0, 0, 0
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.count, r.nextSeq, r.warnCount, r.errorCount
}

// Clear 清空当前内存视图缓冲（不影响已落盘日志文件）
func (r *RingBuffer) Clear() {
	if r == nil {
		return
	}
	r.mu.Lock()
	for i := range r.items {
		r.items[i] = Entry{}
	}
	r.head = 0
	r.count = 0
	r.mu.Unlock()
	r.notifySubscribers()
}

// Subscribe 注册新日志到达通知（适合轻量驱动 UI 刷新），返回取消订阅函数
func (r *RingBuffer) Subscribe(fn func()) func() {
	if r == nil || fn == nil {
		return func() {}
	}
	r.subMu.Lock()
	r.nextSub++
	id := r.nextSub
	if r.subs == nil {
		r.subs = make(map[uint64]func())
	}
	r.subs[id] = fn
	r.subMu.Unlock()
	return func() {
		r.subMu.Lock()
		delete(r.subs, id)
		r.subMu.Unlock()
	}
}

func (r *RingBuffer) notifySubscribers() {
	r.subMu.Lock()
	if len(r.subs) == 0 {
		r.subMu.Unlock()
		return
	}
	fns := make([]func(), 0, len(r.subs))
	for _, fn := range r.subs {
		fns = append(fns, fn)
	}
	r.subMu.Unlock()
	for _, fn := range fns {
		if fn != nil {
			fn()
		}
	}
}

func cloneEntry(e Entry) Entry {
	if len(e.Attrs) == 0 {
		return e
	}
	cp := make(map[string]string, len(e.Attrs))
	for k, v := range e.Attrs {
		cp[k] = v
	}
	e.Attrs = cp
	return e
}

func entryMatchesQuery(e Entry, lowerQ string) bool {
	if strings.Contains(strings.ToLower(e.Message), lowerQ) ||
		strings.Contains(strings.ToLower(e.Component), lowerQ) ||
		strings.Contains(strings.ToLower(e.Level.String()), lowerQ) ||
		strings.Contains(strings.ToLower(e.Source), lowerQ) {
		return true
	}
	for k, v := range e.Attrs {
		if strings.Contains(strings.ToLower(k), lowerQ) || strings.Contains(strings.ToLower(v), lowerQ) {
			return true
		}
	}
	return false
}

func sortStrings(ss []string) {
	for i := 1; i < len(ss); i++ {
		cur := ss[i]
		j := i - 1
		for j >= 0 && ss[j] > cur {
			ss[j+1] = ss[j]
			j--
		}
		ss[j+1] = cur
	}
}

// FormatEntriesText 将多条日志格式化为纯文本块（每行一条）
func FormatEntriesText(entries []Entry, loc *time.Location) string {
	if len(entries) == 0 {
		return ""
	}
	var b strings.Builder
	for i, e := range entries {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(e.FormatLine(loc))
	}
	return b.String()
}

// FormatSummary 返回内存日志的简洁状态描述
func (r *RingBuffer) FormatSummary() string {
	n, total, w, e := r.Counts()
	return fmt.Sprintf("buffered=%d total=%d warn=%d error=%d", n, total, w, e)
}
