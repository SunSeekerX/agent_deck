//go:build windows

package syspower

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"golang.org/x/sys/windows/registry"
)

const (
	autoStartRunKeyPath = `Software\Microsoft\Windows\CurrentVersion\Run`
	autoStartValueName  = "AgentDeck"
)

// BuildAutoStartCommand 按 Windows CommandLineToArgvW 转义规则构造注册表 Run 启动命令行。
// 可执行路径始终使用双引号包裹，含空格、引号或特殊字符的启动参数自动安全转义（含末尾反斜杠翻倍防吞并闭合引号）。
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

// IsAutoStartEnabled 查询当前 Windows 用户（HKCU\...\Run）是否已注册 AgentDeck 开机自启项（免 UAC）。
func IsAutoStartEnabled() (bool, error) {
	k, err := registry.OpenKey(registry.CURRENT_USER, autoStartRunKeyPath, registry.QUERY_VALUE)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	defer k.Close()

	val, _, err := k.GetStringValue(autoStartValueName)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	return strings.TrimSpace(val) != "", nil
}

// SetAutoStartEnabled 写入或删除 HKCU\Software\Microsoft\Windows\CurrentVersion\Run\AgentDeck 启动项（用户级免管理员权限）。
func SetAutoStartEnabled(enabled bool, exePath string, args []string) error {
	if !enabled {
		k, err := registry.OpenKey(registry.CURRENT_USER, autoStartRunKeyPath, registry.SET_VALUE)
		if err != nil {
			if errors.Is(err, registry.ErrNotExist) {
				return nil
			}
			return err
		}
		defer k.Close()

		if err := k.DeleteValue(autoStartValueName); err != nil && !errors.Is(err, registry.ErrNotExist) {
			return err
		}
		return nil
	}

	exe := strings.TrimSpace(exePath)
	if exe == "" {
		resolved, err := os.Executable()
		if err != nil || strings.TrimSpace(resolved) == "" {
			return fmt.Errorf("resolve executable path: %w", err)
		}
		exe = resolved
	}
	cmd := BuildAutoStartCommand(exe, args)
	if cmd == "" {
		return errors.New("empty autostart command")
	}

	k, _, err := registry.CreateKey(registry.CURRENT_USER, autoStartRunKeyPath, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	return k.SetStringValue(autoStartValueName, cmd)
}
