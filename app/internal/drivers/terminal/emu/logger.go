package termemu

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

type ansiParseState uint8

const (
	ansiStateNormal ansiParseState = iota
	ansiStateESC
	ansiStateCSI
	ansiStateOSC
	ansiStateOSCEsc
	ansiStateDCS
	ansiStateDCSEsc
	ansiStateCharset
)

// ansiStreamCleaner 是有状态的流式 ANSI 转义序列清理器与 UTF-8 跨分块重组解码器。
// 无论 ESC 序列或多字节中文在 Read() 缓冲区边界如何拆包，都不会产生 1m 残留或 \uFFFD 乱码。
type ansiStreamCleaner struct {
	state   ansiParseState
	utf8Buf [4]byte
	utf8Len int
}

func (c *ansiStreamCleaner) writeBytes(p []byte, emit func(rune)) {
	for _, b := range p {
		switch c.state {
		case ansiStateNormal:
			if b == 0x1b {
				c.flushIncompleteUTF8(emit)
				c.state = ansiStateESC
				continue
			}
			if b == '\r' || b == 0x07 || b == 0x00 || b == 0x08 {
				continue
			}
			c.feedUTF8Byte(b, emit)

		case ansiStateESC:
			switch b {
			case '[':
				c.state = ansiStateCSI
			case ']':
				c.state = ansiStateOSC
			case 'P', '^', '_':
				c.state = ansiStateDCS
			case '(', ')', '*', '+':
				c.state = ansiStateCharset
			default:
				// 普通 2 字节 ESC 序列已结束
				c.state = ansiStateNormal
			}

		case ansiStateCSI:
			// CSI 终结字节范围 0x40..0x7E
			if b >= 0x40 && b <= 0x7e {
				c.state = ansiStateNormal
			}

		case ansiStateOSC:
			if b == 0x07 {
				c.state = ansiStateNormal
			} else if b == 0x1b {
				c.state = ansiStateOSCEsc
			}

		case ansiStateOSCEsc:
			if b == '\\' {
				c.state = ansiStateNormal
			} else if b != 0x1b {
				c.state = ansiStateOSC
			}

		case ansiStateDCS:
			if b == 0x1b {
				c.state = ansiStateDCSEsc
			}

		case ansiStateDCSEsc:
			if b == '\\' {
				c.state = ansiStateNormal
			} else if b != 0x1b {
				c.state = ansiStateDCS
			}

		case ansiStateCharset:
			c.state = ansiStateNormal
		}
	}
}

func (c *ansiStreamCleaner) feedUTF8Byte(b byte, emit func(rune)) {
	// 快速路径：无挂起多字节缓冲且为标准 ASCII
	if c.utf8Len == 0 && b < utf8.RuneSelf {
		emit(rune(b))
		return
	}
	// 如果已有未完成前缀但新字节是新字符起点（损坏流），先冲刷旧字节
	if c.utf8Len > 0 && utf8.RuneStart(b) {
		c.flushIncompleteUTF8(emit)
		if b < utf8.RuneSelf {
			emit(rune(b))
			return
		}
	}
	c.utf8Buf[c.utf8Len] = b
	c.utf8Len++
	if utf8.FullRune(c.utf8Buf[:c.utf8Len]) {
		r, sz := utf8.DecodeRune(c.utf8Buf[:c.utf8Len])
		emit(r)
		rem := c.utf8Len - sz
		if rem > 0 {
			copy(c.utf8Buf[:], c.utf8Buf[sz:c.utf8Len])
		}
		c.utf8Len = rem
	} else if c.utf8Len == len(c.utf8Buf) {
		c.flushIncompleteUTF8(emit)
	}
}

func (c *ansiStreamCleaner) flushIncompleteUTF8(emit func(rune)) {
	for c.utf8Len > 0 {
		r, sz := utf8.DecodeRune(c.utf8Buf[:c.utf8Len])
		emit(r)
		rem := c.utf8Len - sz
		if rem > 0 {
			copy(c.utf8Buf[:], c.utf8Buf[sz:c.utf8Len])
		}
		c.utf8Len = rem
	}
}

// StripANSI 清除终端原始字节流中的 CSI / OSC / DCS / ESC 控制转义序列，保留纯 UTF-8 文本与换行
func StripANSI(raw string) string {
	var out strings.Builder
	out.Grow(len(raw))
	var cleaner ansiStreamCleaner
	cleaner.writeBytes([]byte(raw), func(r rune) {
		out.WriteRune(r)
	})
	cleaner.flushIncompleteUTF8(func(r rune) {
		out.WriteRune(r)
	})
	return out.String()
}

// SessionLogger 将单路终端输出去 ANSI 乱码后按行带时间戳实时落盘（支持跨分块 ESC 与 UTF-8 重组）
type SessionLogger struct {
	mu      sync.Mutex
	path    string
	file    *os.File
	writer  *bufio.Writer
	cleaner ansiStreamCleaner
	lineBuf strings.Builder
	closed  bool
}

// OpenSessionLogger 创建或追加打开终端会话日志文件
func OpenSessionLogger(filePath, header string) (*SessionLogger, error) {
	if err := os.MkdirAll(filepath.Dir(filePath), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filePath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	w := bufio.NewWriterSize(f, 8192)
	if header != "" {
		_, _ = fmt.Fprintf(w, "=== %s (%s) ===\n", header, time.Now().Format("2006-01-02 15:04:05"))
		_ = w.Flush()
	}
	return &SessionLogger{
		path:   filePath,
		file:   f,
		writer: w,
	}, nil
}

// Path 返回当前日志文件路径
func (l *SessionLogger) Path() string {
	if l == nil {
		return ""
	}
	return l.path
}

// WriteRaw 写入一段原始终端字节流，流式去除跨分块 ANSI 序列并重组 UTF-8 后按行附加时间戳
func (l *SessionLogger) WriteRaw(p []byte) {
	if l == nil || len(p) == 0 {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed || l.writer == nil {
		return
	}
	ts := time.Now().Format("15:04:05")
	flushed := false
	l.cleaner.writeBytes(p, func(ch rune) {
		if ch == '\n' {
			_, _ = fmt.Fprintf(l.writer, "[%s] %s\n", ts, l.lineBuf.String())
			l.lineBuf.Reset()
			flushed = true
		} else {
			l.lineBuf.WriteRune(ch)
		}
	})
	if flushed {
		_ = l.writer.Flush()
	}
}

// Close 冲刷尾部残留缓冲并关闭日志文件
func (l *SessionLogger) Close() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return nil
	}
	l.closed = true
	l.cleaner.flushIncompleteUTF8(func(ch rune) {
		if ch != '\n' {
			l.lineBuf.WriteRune(ch)
		}
	})
	if l.lineBuf.Len() > 0 && l.writer != nil {
		_, _ = fmt.Fprintf(l.writer, "[%s] %s\n", time.Now().Format("15:04:05"), l.lineBuf.String())
		l.lineBuf.Reset()
	}
	if l.writer != nil {
		_ = l.writer.Flush()
	}
	if l.file != nil {
		return l.file.Close()
	}
	return nil
}
