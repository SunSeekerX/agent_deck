package termkit

import (
	"bytes"
	"path/filepath"
	"strings"
)

// ConPTYOutputFilter 在 Windows ConPTY（conhost.exe）输出流进入 libghostty-vt 之前，
// 过滤 ConPTY 输入状态机不支持的键盘增强协议协商序列：
//   - Kitty Keyboard Protocol: CSI ? u / CSI > ... u / CSI < ... u / CSI = ... u
//   - xterm modifyOtherKeys:   CSI > 4 ; ... m / CSI ? 4 m
//
// 背景：Windows conhost.exe（InputStateMachineEngine）无法解析 Kitty CSI u（如 Ctrl+C 的 \x1b[99;5u）
// 与 modifyOtherKeys（\x1b[27;5;99~）。若允许 libghostty-vt 响应并启用这些协议，WSL/本地 codex 等 TUI
// 会收不到 Ctrl+C。过滤这些协议协商后，终端保持与 Windows Terminal 一致的 ConPTY 兼容模式，
// Ctrl+C 稳定发送标准 0x03；同时完整保留 \x1b[u（恢复光标）、\x1b[?2004h（Bracketed Paste）与全部 SGR/OSC。
type ConPTYOutputFilter struct {
	pending []byte
	srcBuf  []byte
	outBuf  []byte
}

// Filter 流式过滤一个输入分片（安全跨任意 Read 边界），返回过滤后的字节切片。
// 注意：返回的切片可能复用内部暂存缓冲，调用方须在下一次调用 Filter 之前完成消费或拷贝。
func (f *ConPTYOutputFilter) Filter(in []byte) []byte {
	if len(in) == 0 {
		return nil
	}
	// 热路径：无挂起缓冲且当前分片不含 ESC，零拷贝直通
	if len(f.pending) == 0 && bytes.IndexByte(in, 0x1b) < 0 {
		return in
	}

	var src []byte
	if len(f.pending) > 0 {
		f.srcBuf = append(f.srcBuf[:0], f.pending...)
		f.srcBuf = append(f.srcBuf, in...)
		f.pending = f.pending[:0]
		src = f.srcBuf
	} else {
		src = in
	}

	out := f.outBuf[:0]
	if cap(out) < len(src) {
		out = make([]byte, 0, len(src))
	}
	i := 0
	for i < len(src) {
		esc := bytes.IndexByte(src[i:], 0x1b)
		if esc < 0 {
			out = append(out, src[i:]...)
			break
		}
		if esc > 0 {
			out = append(out, src[i:i+esc]...)
			i += esc
		}
		// src[i] == 0x1b
		rem := src[i:]
		if len(rem) == 1 {
			// 分片末尾单个 ESC，暂存到下一次 Read 判定
			f.pending = append(f.pending[:0], rem...)
			break
		}
		if rem[1] != '[' {
			out = append(out, 0x1b)
			i++
			continue
		}
		if len(rem) == 2 {
			// 分片末尾 "ESC ["，暂存
			f.pending = append(f.pending[:0], rem...)
			break
		}
		marker := rem[2]
		if marker != '?' && marker != '>' && marker != '<' && marker != '=' {
			// 普通 CSI（包括 \x1b[u 光标恢复、SGR 颜色等）原样放行
			out = append(out, 0x1b, '[')
			i += 2
			continue
		}
		// 扫描参数字节 [0-9;:]，限定最大长度 28 防止异常流无限挂起
		j := 3
		for j < len(rem) && j < 31 && isCSIParamByte(rem[j]) {
			j++
		}
		if j == len(rem) {
			if len(rem) < 31 {
				// 尚未到达终止字节，暂存等待下一分片
				f.pending = append(f.pending[:0], rem...)
				break
			}
			// 超长不合法序列，直接原样输出
			out = append(out, rem[:3]...)
			i += 3
			continue
		}
		finalByte := rem[j]
		params := rem[3:j]
		if shouldStripConPTYKeyModeCSI(marker, params, finalByte) {
			// 丢弃整个不兼容的键盘增强协议 CSI 序列
			i += j + 1
			continue
		}
		// 其他私有 CSI（如 \x1b[?2004h, \x1b[?2026h, \x1b[?1049h, \x1b[>0q）完整放行
		out = append(out, rem[:j+1]...)
		i += j + 1
	}
	f.outBuf = out
	return out
}

func isCSIParamByte(b byte) bool {
	return (b >= '0' && b <= '9') || b == ';' || b == ':'
}

func shouldStripConPTYKeyModeCSI(marker byte, params []byte, finalByte byte) bool {
	// 1. Kitty Keyboard Protocol: CSI ? u / CSI > [flags] u / CSI < [n] u / CSI = flags[;mode] u
	if finalByte == 'u' {
		switch marker {
		case '?', '>', '<', '=':
			return true
		}
	}
	// 2. xterm modifyOtherKeys: CSI > 4 ; <n> m / CSI > 4 m / CSI ? 4 m
	if finalByte == 'm' && (marker == '>' || marker == '?') {
		if len(params) == 1 && params[0] == '4' {
			return true
		}
		if marker == '>' && len(params) >= 2 && params[0] == '4' && params[1] == ';' {
			return true
		}
	}
	return false
}

// IsPowerShellCommand 判断终端启动命令是否为 Windows PowerShell（pwsh / powershell）。
func IsPowerShellCommand(cmd []string) bool {
	if len(cmd) == 0 {
		return false
	}
	p := strings.ReplaceAll(strings.TrimSpace(cmd[0]), `\`, "/")
	if p == "" {
		return false
	}
	base := strings.ToLower(filepath.Base(p))
	return base == "pwsh" || base == "pwsh.exe" || base == "powershell" || base == "powershell.exe"
}

// IsInteractivePowerShellCommand 判断启动规格是否为交互式 Windows PowerShell（排除 -Command/-File/-EncodedCommand/-NonInteractive 等脚本模式）。
func IsInteractivePowerShellCommand(cmd []string) bool {
	if !IsPowerShellCommand(cmd) {
		return false
	}
	return isInteractivePowerShellArgs(cmd[1:])
}

// ShouldClearPromptReadyOnWrite 判断写入 PTY 的字节是否可能提交命令或改变提示符输入态（Enter/\r/\n/Ctrl+C/Ctrl+D）。
func ShouldClearPromptReadyOnWrite(b []byte) bool {
	for _, ch := range b {
		if ch == '\r' || ch == '\n' || ch == 0x03 || ch == 0x04 {
			return true
		}
	}
	return false
}
