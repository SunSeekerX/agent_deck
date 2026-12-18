package ui

import (
	termkit "agent_deck/internal/drivers/terminal/kit"
	"sync"
	"sync/atomic"
)

const terminalPreviewBytes = 4096

// terminalOutputPreview 只保留输出流尾部，读取成本不依赖 Ghostty 的滚屏历史长度。
type terminalOutputPreview struct {
	historyFilter termkit.HistoryPreviewFilter
	mu            sync.Mutex
	tail          []byte
	seq           atomic.Uint64
	bytesWritten  atomic.Uint64
	onWrite       *atomic.Uint64
}

func (p *terminalOutputPreview) Write(data []byte) {
	if p == nil || len(data) == 0 {
		return
	}
	p.mu.Lock()
	rawLen := len(data)
	data = p.historyFilter.Feed(data)
	if len(data) >= terminalPreviewBytes {
		p.tail = append(p.tail[:0], data[len(data)-terminalPreviewBytes:]...)
	} else {
		if excess := len(p.tail) + len(data) - terminalPreviewBytes; excess > 0 {
			copy(p.tail, p.tail[excess:])
			p.tail = p.tail[:len(p.tail)-excess]
		}
		p.tail = append(p.tail, data...)
	}
	p.seq.Add(1)
	p.bytesWritten.Add(uint64(rawLen))
	p.mu.Unlock()
	if p.onWrite != nil {
		p.onWrite.Add(1)
	}
}

// Seq returns a monotonic write sequence incremented on every non-empty Write.
func (p *terminalOutputPreview) Seq() uint64 {
	if p == nil {
		return 0
	}
	return p.seq.Load()
}

// BytesWritten returns the total cumulative raw output bytes passed through Write.
func (p *terminalOutputPreview) BytesWritten() uint64 {
	if p == nil {
		return 0
	}
	return p.bytesWritten.Load()
}

func (p *terminalOutputPreview) Text() string {
	txt, _ := p.Snapshot()
	return txt
}

// Snapshot atomically captures both the bounded tail text and its matching write sequence.
func (p *terminalOutputPreview) Snapshot() (string, uint64) {
	if p == nil {
		return "", 0
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	start := 0
	for start < len(p.tail) && p.tail[start]&0xc0 == 0x80 {
		start++
	}
	return string(p.tail[start:]), p.seq.Load()
}

// Bytes returns a fresh copy of the bounded tail bytes aligned to a UTF-8 rune boundary.
func (p *terminalOutputPreview) Bytes() []byte {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.tail) == 0 {
		return nil
	}
	start := 0
	for start < len(p.tail) && p.tail[start]&0xc0 == 0x80 {
		start++
	}
	out := make([]byte, len(p.tail)-start)
	copy(out, p.tail[start:])
	return out
}

func (p *terminalPane) clearTerminalScreen() bool {
	if p == nil || p.Term == nil || !p.Term.ClearScreen() {
		return false
	}
	if p.ScrollbarTracker != nil {
		p.ScrollbarTracker.ObserveClearScreen()
	}
	if p.ClearConsole != nil {
		p.ClearConsole()
	}
	return true
}
