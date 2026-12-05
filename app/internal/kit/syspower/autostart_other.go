//go:build !windows

package syspower

import "strings"

// BuildAutoStartCommand 按 Windows CommandLineToArgvW 转义规则构造开机自启命令行（跨平台纯函数）。
func BuildAutoStartCommand(exePath string, args []string) string {
	exe := strings.TrimSpace(exePath)
	if exe == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(exe) + len(args)*16 + 4)
	writeQuotedWinArg(&b, exe, true)
	for _, raw := range args {
		arg := strings.TrimSpace(raw)
		if arg == "" {
			continue
		}
		b.WriteByte(' ')
		writeQuotedWinArg(&b, arg, false)
	}
	return b.String()
}

func writeQuotedWinArg(b *strings.Builder, s string, forceQuote bool) {
	needQuote := forceQuote || s == "" || strings.ContainsAny(s, " \t\r\n\"&|<>^()")
	if !needQuote {
		b.WriteString(s)
		return
	}
	b.WriteByte('"')
	bs := 0
	for i := 0; i < len(s); i++ {
		ch := s[i]
		switch ch {
		case '\\':
			bs++
		case '"':
			for j := 0; j < bs*2; j++ {
				b.WriteByte('\\')
			}
			b.WriteString(`\"`)
			bs = 0
		default:
			for j := 0; j < bs; j++ {
				b.WriteByte('\\')
			}
			b.WriteByte(ch)
			bs = 0
		}
	}
	for j := 0; j < bs*2; j++ {
		b.WriteByte('\\')
	}
	b.WriteByte('"')
}

// IsAutoStartEnabled 在非 Windows 平台为安全无操作桩。
func IsAutoStartEnabled() (bool, error) {
	return false, nil
}

// SetAutoStartEnabled 在非 Windows 平台为安全无操作桩。
func SetAutoStartEnabled(enabled bool, exePath string, args []string) error {
	return nil
}
