package termemu

import (
	"bufio"
	"bytes"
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
	c.writeBytesSpan(p, func(span []byte) {
		for _, b := range span {
			emit(rune(b))
		}
	}, emit)
}

// writeBytesSpan 通过 bytes.IndexByte(p, 0x1b) 批量跳过并整段拷贝无转义纯文本，
// 在保持跨分块 ANSI 与多字节 UTF-8 100% 精确重组的前提下大幅降低逐字节回调开销。
func (c *ansiStreamCleaner) writeBytesSpan(p []byte, emitASCII func([]byte), emitRune func(rune)) {
	n := len(p)
	i := 0
	for i < n {
		switch c.state {
		case ansiStateNormal:
			if c.utf8Len == 0 {
				escRel := bytes.IndexByte(p[i:], 0x1b)
				segEnd := n
				if escRel >= 0 {
					segEnd = i + escRel
				}
				j := i
				for j < segEnd {
					runStart := j
					for j < segEnd {
						b := p[j]
						if (b >= 0x20 && b < utf8.RuneSelf) || b == '\t' {
							j++
							continue
						}
						break
					}
					if j > runStart {
						emitASCII(p[runStart:j])
					}
					if j >= segEnd {
						break
					}
					b := p[j]
					j++
					if b == '\r' || b == 0x07 || b == 0x00 || b == 0x08 {
						continue
					}
					if b < utf8.RuneSelf {
						emitRune(rune(b))
						continue
					}
					c.feedUTF8Byte(b, emitRune)
					// 续收后续非 ASCII 字节直到回到 ASCII 边界
					for j < segEnd && c.utf8Len > 0 {
						nb := p[j]
						j++
						if nb == '\r' || nb == 0x07 || nb == 0x00 || nb == 0x08 {
							continue
						}
						c.feedUTF8Byte(nb, emitRune)
					}
				}
				i = segEnd
				if i < n && p[i] == 0x1b {
					c.flushIncompleteUTF8(emitRune)
					c.state = ansiStateESC
					i++
				}
				continue
			}

			b := p[i]
			i++
			if b == 0x1b {
				c.flushIncompleteUTF8(emitRune)
				c.state = ansiStateESC
				continue
			}
			if b == '\r' || b == 0x07 || b == 0x00 || b == 0x08 {
				continue
			}
			c.feedUTF8Byte(b, emitRune)

		case ansiStateESC:
			b := p[i]
			i++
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
			for i < n {
				b := p[i]
				i++
				if b >= 0x40 && b <= 0x7e {
					c.state = ansiStateNormal
					break
				}
			}

		case ansiStateOSC:
			for i < n {
				b := p[i]
				i++
				if b == 0x07 {
					c.state = ansiStateNormal
					break
				}
				if b == 0x1b {
					c.state = ansiStateOSCEsc
					break
				}
			}

		case ansiStateOSCEsc:
			b := p[i]
			i++
			if b == '\\' {
				c.state = ansiStateNormal
			} else if b != 0x1b {
				c.state = ansiStateOSC
			}

		case ansiStateDCS:
			escRel := bytes.IndexByte(p[i:], 0x1b)
			if escRel < 0 {
				i = n
			} else {
				i += escRel + 1
				c.state = ansiStateDCSEsc
			}

		case ansiStateDCSEsc:
			b := p[i]
			i++
			if b == '\\' {
				c.state = ansiStateNormal
			} else if b != 0x1b {
				c.state = ansiStateDCS
			}

		case ansiStateCharset:
			i++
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

// StreamANSIStripper 提供跨 Read() 分块的状态化 ANSI 序列清洗与 UTF-8 重组能力，供输出监控等流式分析复用。
type StreamANSIStripper struct {
	cleaner ansiStreamCleaner
}

// Feed 喂入一段原始终端字节并返回本次清洗后的纯 UTF-8 文本，未结束的转义序列与多字节字符留待后续分块重组。
func (s *StreamANSIStripper) Feed(chunk []byte) string {
	if len(chunk) == 0 {
		return ""
	}
	var out strings.Builder
	out.Grow(len(chunk))
	s.cleaner.writeBytesSpan(chunk, func(span []byte) {
		_, _ = out.Write(span)
	}, func(r rune) {
		out.WriteRune(r)
	})
	return out.String()
}

// Reset 重置内部转义状态机与残余 UTF-8 缓冲。
func (s *StreamANSIStripper) Reset() {
	s.cleaner = ansiStreamCleaner{}
}

// StripANSI 清除终端原始字节流中的 CSI / OSC / DCS / ESC 控制转义序列，保留纯 UTF-8 文本与换行
func StripANSI(raw string) string {
	var out strings.Builder
	out.Grow(len(raw))
	var cleaner ansiStreamCleaner
	cleaner.writeBytesSpan([]byte(raw), func(span []byte) {
		_, _ = out.Write(span)
	}, func(r rune) {
		out.WriteRune(r)
	})
	cleaner.flushIncompleteUTF8(func(r rune) {
		out.WriteRune(r)
	})
	return out.String()
}

// SessionLogOptions 配置增强型会话日志文件名模板、大小轮转与原始/纯文本模式
type SessionLogOptions struct {
	Template          string // 默认 "{session}_{date}_{time}.log"，支持 {host}/{user}/{session}/{date}/{time}/{year}/{month}/{day}/{pid}
	Host              string
	User              string
	SessionName       string
	Header            string
	MaxSizeMB         int  // >0 时按行边界自动轮转（不截断行、不覆盖旧文件）
	IncludeTimestamps bool // 纯文本模式下是否附带时间戳（默认 true）
	RawMode           bool // true 时原样记录字节流（无时间戳与起止头尾）
	OnWriteError      func(err error)
}

var windowsReservedLogNames = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true, "COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true, "LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
}

// FormatLogFilename 展开日志文件名模板并强力清洗路径穿越与 Windows 保留设备名，确保仅使用 .log 或 .txt 后缀
func FormatLogFilename(opts SessionLogOptions, now time.Time) string {
	tpl := strings.TrimSpace(opts.Template)
	if tpl == "" {
		tpl = "{session}_{date}_{time}.log"
	}
	if now.IsZero() {
		now = time.Now()
	}
	cleanTok := func(v, fallback string) string {
		v = strings.TrimSpace(v)
		if v == "" {
			v = fallback
		}
		var b strings.Builder
		for _, r := range v {
			switch {
			case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' || r == '.':
				b.WriteRune(r)
			default:
				b.WriteByte('_')
			}
		}
		out := strings.Trim(b.String(), "._")
		if out == "" {
			return fallback
		}
		if len(out) > 40 {
			out = out[:40]
		}
		return out
	}
	rep := strings.NewReplacer(
		"{host}", cleanTok(opts.Host, "local"),
		"{user}", cleanTok(opts.User, "user"),
		"{session}", cleanTok(opts.SessionName, "session"),
		"{date}", now.Format("20060102"),
		"{time}", now.Format("150405"),
		"{year}", now.Format("2006"),
		"{month}", now.Format("01"),
		"{day}", now.Format("02"),
		"{pid}", fmt.Sprintf("%d", os.Getpid()),
	)
	name := filepath.Base(strings.ReplaceAll(rep.Replace(tpl), `\`, "/"))
	name = strings.NewReplacer("..", "_", "/", "_", `\`, "_", ":", "_", "*", "_", "?", "_", "\"", "_", "<", "_", ">", "_", "|", "_").Replace(name)
	ext := strings.ToLower(filepath.Ext(name))
	if ext != ".log" && ext != ".txt" {
		name += ".log"
		ext = ".log"
	}
	stem := strings.TrimSuffix(name, filepath.Ext(name))
	if stem == "" || windowsReservedLogNames[strings.ToUpper(stem)] {
		stem = "session_" + now.Format("20060102_150405")
	}
	return stem + ext
}

const (
	sessionLogBufSize           = 16 * 1024
	sessionLogFlushThreshold    = 8 * 1024
	sessionLogPeriodicFlushWait = 250 * time.Millisecond
)

// SessionLogger 将单路终端输出去 ANSI 乱码后按行带时间戳实时落盘（支持跨分块 ESC/UTF-8 重组、按行边界大小轮转与写入失败告警）
type SessionLogger struct {
	mu           sync.Mutex
	basePath     string
	path         string
	file         *os.File
	writer       *bufio.Writer
	cleaner      ansiStreamCleaner
	lineBuf      strings.Builder
	closed       bool
	rawMode      bool
	timestamps   bool
	maxBytes     int64
	writtenBytes int64
	rotateSeq    int
	lastFlush    time.Time
	lastTSSec    int64
	lastTS       string
	lastErr      error
	onWriteError func(error)
}

// OpenSessionLogger 创建或追加打开终端会话日志文件
func OpenSessionLogger(filePath, header string) (*SessionLogger, error) {
	if err := os.MkdirAll(filepath.Dir(filePath), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filePath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	var existingSize int64
	if fi, serr := f.Stat(); serr == nil {
		existingSize = fi.Size()
	}
	w := bufio.NewWriterSize(f, sessionLogBufSize)
	now := time.Now()
	if header != "" {
		n, _ := fmt.Fprintf(w, "=== %s (%s) ===\n", header, now.Format("2006-01-02 15:04:05"))
		existingSize += int64(n)
		_ = w.Flush()
	}
	return &SessionLogger{
		basePath:     filePath,
		path:         filePath,
		file:         f,
		writer:       w,
		timestamps:   true,
		writtenBytes: existingSize,
		lastFlush:    now,
	}, nil
}

// OpenSessionLoggerWithOptions 使用模板文件名、无覆盖编号与可选按行大小轮转打开会话日志
func OpenSessionLoggerWithOptions(dir string, opts SessionLogOptions) (*SessionLogger, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	now := time.Now()
	baseName := FormatLogFilename(opts, now)
	targetPath := filepath.Join(dir, baseName)
	f, finalPath, err := openNonOverwritingLogFile(targetPath)
	if err != nil {
		return nil, err
	}
	w := bufio.NewWriterSize(f, sessionLogBufSize)
	var written int64
	if !opts.RawMode && opts.Header != "" {
		n, _ := fmt.Fprintf(w, "=== %s (%s) ===\n", opts.Header, now.Format("2006-01-02 15:04:05"))
		written += int64(n)
		_ = w.Flush()
	}
	var maxBytes int64
	if opts.MaxSizeMB > 0 {
		maxBytes = int64(opts.MaxSizeMB) * 1024 * 1024
	}
	return &SessionLogger{
		basePath:     finalPath,
		path:         finalPath,
		file:         f,
		writer:       w,
		rawMode:      opts.RawMode,
		timestamps:   opts.IncludeTimestamps,
		maxBytes:     maxBytes,
		writtenBytes: written,
		lastFlush:    now,
		onWriteError: opts.OnWriteError,
	}, nil
}

func openNonOverwritingLogFile(targetPath string) (*os.File, string, error) {
	f, err := os.OpenFile(targetPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err == nil {
		return f, targetPath, nil
	}
	ext := filepath.Ext(targetPath)
	stem := strings.TrimSuffix(targetPath, ext)
	for i := 1; i <= 999; i++ {
		cand := fmt.Sprintf("%s_%03d%s", stem, i, ext)
		f, err = os.OpenFile(cand, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			return f, cand, nil
		}
	}
	return nil, "", err
}

// Path 返回当前日志文件路径
func (l *SessionLogger) Path() string {
	if l == nil {
		return ""
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.path
}

// LastError 返回最近一次磁盘写入或轮转错误（非 nil 时 UI 应醒目告警）
func (l *SessionLogger) LastError() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.lastErr
}

func (l *SessionLogger) recordWriteErrLocked(err error) {
	if err == nil {
		return
	}
	first := l.lastErr == nil
	l.lastErr = err
	if first && l.onWriteError != nil {
		go l.onWriteError(err)
	}
}

func (l *SessionLogger) rotateIfNeededLocked() {
	if l.maxBytes <= 0 || l.writtenBytes < l.maxBytes {
		return
	}
	if l.writer != nil {
		if err := l.writer.Flush(); err != nil {
			l.recordWriteErrLocked(err)
			return
		}
	}
	nextSeq := l.rotateSeq + 1
	ext := filepath.Ext(l.basePath)
	stem := strings.TrimSuffix(l.basePath, ext)
	nextPath := fmt.Sprintf("%s.part%03d%s", stem, nextSeq, ext)
	f, finalPath, err := openNonOverwritingLogFile(nextPath)
	if err != nil {
		if l.file != nil {
			_ = l.file.Close()
			l.file = nil
		}
		l.writer = nil
		l.closed = true
		l.recordWriteErrLocked(err)
		return
	}
	if l.file != nil {
		_ = l.file.Close()
	}
	l.rotateSeq = nextSeq
	l.file = f
	l.path = finalPath
	l.writer = bufio.NewWriterSize(f, sessionLogBufSize)
	l.writtenBytes = 0
	l.lastFlush = time.Now()
}

func (l *SessionLogger) flushIfNeededLocked(now time.Time) {
	if l.writer == nil || l.writer.Buffered() == 0 {
		return
	}
	if l.writer.Buffered() >= sessionLogFlushThreshold || now.Sub(l.lastFlush) >= sessionLogPeriodicFlushWait {
		if err := l.writer.Flush(); err != nil {
			l.recordWriteErrLocked(err)
			return
		}
		l.lastFlush = now
	}
}

func (l *SessionLogger) formattedTSLocked(now time.Time) string {
	sec := now.Unix()
	if sec != l.lastTSSec || l.lastTS == "" {
		l.lastTS = now.Format("15:04:05")
		l.lastTSSec = sec
	}
	return l.lastTS
}

// WriteRaw 写入一段原始终端字节流，流式去除跨分块 ANSI 序列并重组 UTF-8 后按行附加时间戳（缓冲阈值/周期/关闭时刷盘）
func (l *SessionLogger) WriteRaw(p []byte) {
	if l == nil || len(p) == 0 {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed || l.writer == nil {
		return
	}
	now := time.Now()
	if l.rawMode {
		n, err := l.writer.Write(p)
		l.writtenBytes += int64(n)
		if err != nil {
			l.recordWriteErrLocked(err)
			return
		}
		l.rotateIfNeededLocked()
		l.flushIfNeededLocked(now)
		return
	}
	ts := ""
	if l.timestamps {
		ts = l.formattedTSLocked(now)
	}
	l.cleaner.writeBytesSpan(p, func(span []byte) {
		if l.closed || l.writer == nil {
			return
		}
		_, _ = l.lineBuf.Write(span)
	}, func(ch rune) {
		if l.closed || l.writer == nil {
			l.lineBuf.Reset()
			return
		}
		if ch == '\n' {
			line := l.lineBuf.String()
			var (
				n   int
				err error
			)
			if l.timestamps {
				var n1, n2, n3, n4 int
				if n1, err = l.writer.WriteString("["); err == nil {
					if n2, err = l.writer.WriteString(ts); err == nil {
						if n3, err = l.writer.WriteString("] "); err == nil {
							if n4, err = l.writer.WriteString(line); err == nil {
								err = l.writer.WriteByte('\n')
								if err == nil {
									n = n1 + n2 + n3 + n4 + 1
								}
							}
						}
					}
				}
			} else {
				var n1 int
				if n1, err = l.writer.WriteString(line); err == nil {
					err = l.writer.WriteByte('\n')
					if err == nil {
						n = n1 + 1
					}
				}
			}
			l.writtenBytes += int64(n)
			l.lineBuf.Reset()
			if err != nil {
				l.recordWriteErrLocked(err)
				return
			}
			l.rotateIfNeededLocked()
		} else {
			l.lineBuf.WriteRune(ch)
		}
	})
	l.flushIfNeededLocked(now)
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
