package registry

import (
	"fmt"
	"path/filepath"
	"strings"

	"agent_deck/internal/core/env"
)

// VSCodeOpenOptions 描述向 VS Code 发起打开项目目录或精确跳转文件行号的联动参数
type VSCodeOpenOptions struct {
	Path   string
	Line   int
	Col    int
	IsWSL  bool
	Distro string
}

// FormatVSCodeGotoArg 组装 VS Code `-g` 跳转参数（path / path:line / path:line:col）
func FormatVSCodeGotoArg(path string, line, col int) string {
	p := strings.TrimSpace(path)
	if p == "" || line <= 0 {
		return p
	}
	if col > 0 {
		return p + ":" + itoaPositive(line) + ":" + itoaPositive(col)
	}
	return p + ":" + itoaPositive(line)
}

// BuildVSCodeArgs 校验目标路径与 WSL 发行版并生成安全的 VS Code CLI 参数列表。
// 当调用方显式提供 WSL 上下文（IsWSL=true 且 Distro 非空）时，即使路径位于 /mnt/<drive>/...
// 也严格保留 --remote wsl+<distro> 语义，避免丢失 Remote WSL 编辑器上下文。
func BuildVSCodeArgs(opts VSCodeOpenOptions) ([]string, error) {
	target := strings.TrimSpace(opts.Path)
	if target == "" {
		return nil, fmt.Errorf("目标路径不能为空")
	}
	if strings.ContainsAny(target, "\x00\r\n") {
		return nil, fmt.Errorf("目标路径包含非法控制字符")
	}
	if strings.HasPrefix(target, "-") {
		return nil, fmt.Errorf("目标路径不能以 '-' 开头")
	}

	isWSL := opts.IsWSL
	distro := strings.TrimSpace(opts.Distro)

	// 若传入 \\wsl.localhost\<distro>\...，转为 Linux 路径并通过 WSL Remote 打开
	if d, u, ok := envscan.ToWSLUnixPath(target); ok {
		isWSL = true
		if distro == "" {
			distro = d
		}
		target = u
	}

	// 仅在未明确指定 WSL Remote 上下文时，将 /mnt/<drive>/... 还原为本地 Windows 盘符路径；
	// 若调用方显式要求 WSL 环境且提供了发行版，则完整保留 --remote wsl+<distro> 上下文。
	if (!isWSL || distro == "") && strings.HasPrefix(target, "/mnt/") && len(target) >= 6 {
		drive := target[5]
		if (drive >= 'a' && drive <= 'z') || (drive >= 'A' && drive <= 'Z') {
			if len(target) == 6 || target[6] == '/' {
				rest := ""
				if len(target) > 7 {
					rest = strings.ReplaceAll(target[7:], "/", `\`)
				}
				target = strings.ToUpper(string(drive)) + `:\` + rest
				isWSL = false
			}
		}
	}

	args := make([]string, 0, 6)
	if isWSL && distro != "" && strings.HasPrefix(target, "/") {
		if !isSafeWSLDistroName(distro) {
			return nil, fmt.Errorf("WSL 发行版名称包含非法字符: %q", distro)
		}
		args = append(args, "--remote", "wsl+"+distro)
		if opts.Line > 0 {
			args = append(args, "-g", FormatVSCodeGotoArg(target, opts.Line, opts.Col))
		} else {
			args = append(args, target)
		}
		return args, nil
	}

	clean := filepath.Clean(target)
	if opts.Line > 0 {
		args = append(args, "-g", FormatVSCodeGotoArg(clean, opts.Line, opts.Col))
	} else {
		args = append(args, clean)
	}
	return args, nil
}

// ParseVSCodeCmdWrapper 解析官方 VS Code bin\code.cmd 包装脚本，直接提取 Code.exe 与 out\cli.js 路径，
// 避免经由 cmd.exe /C 执行不可信参数带来的命令注入风险。
func ParseVSCodeCmdWrapper(cmdPath string, raw []byte) (exePath, cliJS string, ok bool) {
	baseDir := filepath.Dir(strings.TrimSpace(cmdPath))
	if baseDir == "" || len(raw) == 0 {
		return "", "", false
	}
	dp0 := baseDir
	if !strings.HasSuffix(dp0, `\`) && !strings.HasSuffix(dp0, "/") {
		dp0 += string(filepath.Separator)
	}
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	for _, line := range lines {
		s := strings.TrimSpace(line)
		s = strings.TrimLeft(s, "@")
		s = strings.TrimSpace(s)
		lower := strings.ToLower(s)
		if s == "" || strings.HasPrefix(lower, "rem ") || strings.HasPrefix(s, "::") || strings.HasPrefix(lower, "echo ") || strings.HasPrefix(lower, "set ") || lower == "setlocal" || lower == "endlocal" || strings.HasPrefix(lower, "if ") {
			continue
		}
		quoted := extractDoubleQuotedTokens(s)
		if len(quoted) < 2 {
			continue
		}
		candExe := strings.ReplaceAll(quoted[0], "%~dp0", dp0)
		candJS := strings.ReplaceAll(quoted[1], "%~dp0", dp0)
		if strings.HasSuffix(strings.ToLower(candExe), ".exe") && strings.HasSuffix(strings.ToLower(candJS), "cli.js") {
			return filepath.Clean(candExe), filepath.Clean(candJS), true
		}
	}
	return "", "", false
}

func extractDoubleQuotedTokens(s string) []string {
	var out []string
	for {
		start := strings.IndexByte(s, '"')
		if start < 0 {
			break
		}
		s = s[start+1:]
		end := strings.IndexByte(s, '"')
		if end < 0 {
			break
		}
		out = append(out, s[:end])
		s = s[end+1:]
	}
	return out
}

func isSafeWSLDistroName(distro string) bool {
	if distro == "" || len(distro) > 128 {
		return false
	}
	if strings.HasPrefix(distro, "-") {
		return false
	}
	for _, r := range distro {
		if r <= 0x20 || r == 0x7f {
			return false
		}
		switch r {
		case '&', '|', '<', '>', '^', ';', '"', '\'', '`', '$', '%', '!', '(', ')', '/', '\\':
			return false
		}
	}
	return true
}

func itoaPositive(n int) string {
	if n <= 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
