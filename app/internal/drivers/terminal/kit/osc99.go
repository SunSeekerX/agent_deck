package termkit

import (
	"io"
	"strings"
	"sync"
)

type notifySniffConn struct {
	base     io.ReadWriteCloser
	mu       sync.Mutex
	sniffer  OSC99Sniffer
	onNotify func(title, body string)
}

// WrapNotifySniffConn 透明包裹终端底层连接，嗅探 Kitty OSC 99 桌面通知序列，补充 Ghostty 原生 BEL/OSC9/OSC777 覆盖。
func WrapNotifySniffConn(base io.ReadWriteCloser, onNotify func(title, body string)) io.ReadWriteCloser {
	if base == nil || onNotify == nil {
		return base
	}
	return &notifySniffConn{
		base:     base,
		onNotify: onNotify,
	}
}

func (c *notifySniffConn) Read(p []byte) (int, error) {
	n, err := c.base.Read(p)
	if n > 0 && c.onNotify != nil {
		c.mu.Lock()
		notifs := c.sniffer.Feed(p[:n])
		c.mu.Unlock()
		for _, nf := range notifs {
			c.onNotify(nf[0], nf[1])
		}
	}
	return n, err
}

func (c *notifySniffConn) Write(p []byte) (int, error) {
	return c.base.Write(p)
}

func (c *notifySniffConn) Close() error {
	return c.base.Close()
}

func (c *notifySniffConn) Resize(cols, rows int) error {
	if r, ok := c.base.(interface{ Resize(int, int) error }); ok {
		return r.Resize(cols, rows)
	}
	return nil
}

// OSC99Sniffer 极轻量流式状态机，仅解析 Kitty OSC 99 桌面通知（\x1b]99;...;<body>(\x07|\x1b\\)），
// 严格忽略普通输出与 OSC 9;4 进度条序列，最大缓冲 2KB 防止异常长转义序列占内存。
type OSC99Sniffer struct {
	state        uint8 // 0=normal, 1=sawESC, 2=inOSC, 3=inOSC_sawESC
	buf          []byte
	overflow     bool
	pendingTitle map[string]string
}

// Feed 输入原始字节流并返回本次完成的全部 [title, body] 通知二元组。
func (s *OSC99Sniffer) Feed(data []byte) [][2]string {
	var out [][2]string
	for _, b := range data {
		switch s.state {
		case 0:
			if b == 0x1b {
				s.state = 1
			}
		case 1:
			if b == ']' {
				s.state = 2
				s.buf = s.buf[:0]
				s.overflow = false
			} else if b == 0x1b {
				s.state = 1
			} else {
				s.state = 0
			}
		case 2:
			if b == 0x07 {
				if !s.overflow {
					if nf, ok := s.parseOSC(s.buf); ok {
						out = append(out, nf)
					}
				}
				s.state = 0
			} else if b == 0x1b {
				s.state = 3
			} else {
				if len(s.buf) < 2048 {
					s.buf = append(s.buf, b)
				} else {
					s.overflow = true
				}
			}
		case 3:
			if b == '\\' {
				if !s.overflow {
					if nf, ok := s.parseOSC(s.buf); ok {
						out = append(out, nf)
					}
				}
				s.state = 0
			} else if b == 0x1b {
				s.state = 3
			} else {
				s.state = 0
			}
		}
	}
	return out
}

func (s *OSC99Sniffer) parseOSC(raw []byte) ([2]string, bool) {
	if len(raw) < 4 || raw[0] != '9' || raw[1] != '9' || raw[2] != ';' {
		return [2]string{}, false
	}
	rest := string(raw[3:])
	meta, payload, hasSep := strings.Cut(rest, ";")
	if !hasSep {
		return [2]string{}, false
	}
	id := "default"
	part := "title"
	done := true
	for _, kv := range strings.Split(meta, ":") {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		switch k {
		case "i":
			if v != "" {
				id = v
			}
		case "p":
			if v != "" {
				part = v
			}
		case "d":
			done = v != "0"
		case "a":
			if strings.Contains(v, "?") {
				return [2]string{}, false
			}
		}
	}
	payload = strings.TrimSpace(payload)
	if !done {
		if part == "title" && payload != "" {
			if s.pendingTitle == nil {
				s.pendingTitle = map[string]string{}
			}
			if len(s.pendingTitle) > 16 {
				clear(s.pendingTitle)
			}
			s.pendingTitle[id] = payload
		}
		return [2]string{}, false
	}
	var title, body string
	if s.pendingTitle != nil {
		title = s.pendingTitle[id]
		delete(s.pendingTitle, id)
	}
	if part == "body" {
		body = payload
	} else {
		if title == "" {
			title = payload
		} else {
			body = payload
		}
	}
	if title == "" && body == "" {
		return [2]string{}, false
	}
	return [2]string{title, body}, true
}
