package ui

import "sync"

const terminalPreviewBytes = 4096

// terminalOutputPreview 只保留输出流尾部，读取成本不依赖 Ghostty 的滚屏历史长度。
type terminalOutputPreview struct {
	mu   sync.Mutex
	tail []byte
}

func (p *terminalOutputPreview) Write(data []byte) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(data) >= terminalPreviewBytes {
		p.tail = append(p.tail[:0], data[len(data)-terminalPreviewBytes:]...)
		return
	}
	if excess := len(p.tail) + len(data) - terminalPreviewBytes; excess > 0 {
		copy(p.tail, p.tail[excess:])
		p.tail = p.tail[:len(p.tail)-excess]
	}
	p.tail = append(p.tail, data...)
}

func (p *terminalOutputPreview) Text() string {
	if p == nil {
		return ""
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	start := 0
	for start < len(p.tail) && p.tail[start]&0xc0 == 0x80 {
		start++
	}
	return string(p.tail[start:])
}

func (p *terminalPane) clearTerminalScreen() bool {
	if p == nil || p.Term == nil || !p.Term.ClearScreen() {
		return false
	}
	if p.ClearConsole != nil {
		p.ClearConsole()
	}
	return true
}
