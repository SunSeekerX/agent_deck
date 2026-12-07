package termkit

import (
	"io"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"
)

const (
	// DefaultDebugTapCapacity 是 DebugTapPipe 环形队列默认保留的分片上限。
	DefaultDebugTapCapacity = 256
	// defaultDebugTapMaxBytes 是 DebugTapPipe 环形队列默认字节上限（512 KiB），防止大块输出撑爆内存。
	defaultDebugTapMaxBytes = 512 * 1024
)

// VisualizeControlCodes 复刻 Windows Terminal DebugTapConnection 的控制码可视化逻辑：
//   - 将 0x00..0x1F 映射为 Unicode Control Pictures U+2400..U+241F（ESC->␛, LF->␊, CR->␍, BEL->␇）；
//   - 将 0x7F (DEL) 映射为 U+2421 (␡)；
//   - 当 breakOnLF == true 时，在每个 ␊ (0x0A) 之后插入 \r\n 以便调试分屏逐行对齐阅读；
//   - 保留合法多字节 UTF-8 字符不乱码。
func VisualizeControlCodes(raw []byte, breakOnLF bool) string {
	if len(raw) == 0 {
		return ""
	}
	var b strings.Builder
	b.Grow(len(raw) * 2)
	for i := 0; i < len(raw); {
		c := raw[i]
		if c <= 0x1f {
			b.WriteRune(rune(0x2400) + rune(c))
			if breakOnLF && c == '\n' {
				b.WriteString("\r\n")
			}
			i++
			continue
		}
		if c == 0x7f {
			b.WriteRune('\u2421') // ␡ (SYMBOL FOR DELETE)
			i++
			continue
		}
		if c < utf8.RuneSelf {
			b.WriteByte(c)
			i++
			continue
		}
		r, sz := utf8.DecodeRune(raw[i:])
		if r == utf8.RuneError && sz == 1 {
			b.WriteRune(utf8.RuneError)
			i++
			continue
		}
		b.WriteRune(r)
		i += sz
	}
	return b.String()
}

// DebugTapPipe 实现 io.ReadWriteCloser 与 Resize(int, int) error，
// 可直接作为只读 VT 原始字节流调试分屏的 terminal Options.Conn：
//   - RecordOutput 写入业务终端输出流（默认前景色 + 按 LF 换行）；
//   - RecordInput 写入业务终端输入流（亮红色 \x1b[91m...\x1b[m）；
//   - 内部采用有界环形队列，消费过慢时原子丢弃最旧分片并打标，绝不阻塞业务终端！
type DebugTapPipe struct {
	mu           sync.Mutex
	closeOnce    sync.Once
	ring         [][]byte
	head         int
	count        int
	maxEntries   int
	maxBytes     int
	queuedBytes  int
	droppedTotal uint64
	droppedSince uint64
	dropPending  bool
	readPending  []byte
	closed       bool
	notify       chan struct{}
	done         chan struct{}
}

// NewDebugTapPipe 创建有界环形调试管道（capacity <= 0 时使用默认上限 256 分片）。
func NewDebugTapPipe(capacity int) *DebugTapPipe {
	if capacity <= 0 {
		capacity = DefaultDebugTapCapacity
	}
	maxBytes := defaultDebugTapMaxBytes
	if scaled := capacity * 4096; scaled > maxBytes {
		maxBytes = scaled
	}
	return &DebugTapPipe{
		ring:       make([][]byte, capacity),
		maxEntries: capacity,
		maxBytes:   maxBytes,
		notify:     make(chan struct{}, 1),
		done:       make(chan struct{}),
	}
}

// RecordOutput 记录业务终端输出原始字节（正常前景色，按 LF 换行），绝不阻塞调用方。
func (d *DebugTapPipe) RecordOutput(p []byte) {
	if d == nil || len(p) == 0 {
		return
	}
	formatted := VisualizeControlCodes(p, true)
	if formatted == "" {
		return
	}
	d.enqueue([]byte(formatted))
}

// RecordInput 记录业务终端输入原始字节（亮红色 \x1b[91m...\x1b[m），绝不阻塞调用方。
func (d *DebugTapPipe) RecordInput(p []byte) {
	if d == nil || len(p) == 0 {
		return
	}
	vis := VisualizeControlCodes(p, false)
	if vis == "" {
		return
	}
	buf := make([]byte, 0, len(vis)+8)
	buf = append(buf, "\x1b[91m"...)
	buf = append(buf, vis...)
	buf = append(buf, "\x1b[m"...)
	d.enqueue(buf)
}

func (d *DebugTapPipe) enqueue(chunk []byte) {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return
	}
	if d.maxEntries <= 0 {
		d.maxEntries = DefaultDebugTapCapacity
		d.maxBytes = defaultDebugTapMaxBytes
		d.ring = make([][]byte, d.maxEntries)
	}
	if d.notify == nil {
		d.notify = make(chan struct{}, 1)
	}
	if d.done == nil {
		d.done = make(chan struct{})
	}

	// 满队列或超出字节上限时丢弃最旧分片并打丢弃标记，确保业务终端零阻塞。
	for d.count > 0 && (d.count >= d.maxEntries || d.queuedBytes+len(chunk) > d.maxBytes) {
		oldest := d.ring[d.head]
		d.ring[d.head] = nil
		d.head = (d.head + 1) % d.maxEntries
		d.count--
		d.queuedBytes -= len(oldest)
		d.droppedTotal++
		d.droppedSince++
		d.dropPending = true
	}

	tail := (d.head + d.count) % d.maxEntries
	d.ring[tail] = chunk
	d.count++
	d.queuedBytes += len(chunk)
	notify := d.notify
	d.mu.Unlock()

	select {
	case notify <- struct{}{}:
	default:
	}
}

// Read 向只读调试终端供应可视化 VT 流；当队列排空且管道关闭时返回 io.EOF。
func (d *DebugTapPipe) Read(p []byte) (int, error) {
	if d == nil {
		return 0, io.EOF
	}
	if len(p) == 0 {
		return 0, nil
	}
	for {
		d.mu.Lock()
		if len(d.readPending) > 0 {
			n := copy(p, d.readPending)
			d.readPending = d.readPending[n:]
			if len(d.readPending) == 0 {
				d.readPending = nil
			}
			d.mu.Unlock()
			return n, nil
		}
		if d.dropPending {
			dropped := d.droppedSince
			d.dropPending = false
			d.droppedSince = 0
			marker := "\x1b[33m[dropped " + strconv.FormatUint(dropped, 10) + "]\x1b[m\r\n"
			d.readPending = []byte(marker)
			d.mu.Unlock()
			continue
		}
		if d.count > 0 {
			item := d.ring[d.head]
			d.ring[d.head] = nil
			d.head = (d.head + 1) % d.maxEntries
			d.count--
			d.queuedBytes -= len(item)
			d.readPending = item
			d.mu.Unlock()
			continue
		}
		if d.closed {
			d.mu.Unlock()
			return 0, io.EOF
		}
		if d.notify == nil {
			d.notify = make(chan struct{}, 1)
		}
		if d.done == nil {
			d.done = make(chan struct{})
		}
		notify := d.notify
		done := d.done
		d.mu.Unlock()

		select {
		case <-notify:
		case <-done:
		}
	}
}

// Write 静默丢弃只读调试分屏侧的键盘输入或仿真器应答，避免终端组件将其视为连接异常。
func (d *DebugTapPipe) Write(p []byte) (int, error) {
	if d == nil {
		return 0, io.ErrClosedPipe
	}
	d.mu.Lock()
	closed := d.closed
	d.mu.Unlock()
	if closed {
		return 0, io.ErrClosedPipe
	}
	return len(p), nil
}

// Resize 满足终端连接接口要求（调试管道无底层 PTY 尺寸概念）。
func (d *DebugTapPipe) Resize(cols, rows int) error {
	return nil
}

// DroppedCount 返回因消费过慢累计丢弃的分片数。
func (d *DebugTapPipe) DroppedCount() uint64 {
	if d == nil {
		return 0
	}
	d.mu.Lock()
	n := d.droppedTotal
	d.mu.Unlock()
	return n
}

// Close 幂等关闭调试管道并立即唤醒阻塞中的 Read。
func (d *DebugTapPipe) Close() error {
	if d == nil {
		return nil
	}
	d.closeOnce.Do(func() {
		d.mu.Lock()
		d.closed = true
		if d.done == nil {
			d.done = make(chan struct{})
		}
		close(d.done)
		d.mu.Unlock()
	})
	return nil
}
