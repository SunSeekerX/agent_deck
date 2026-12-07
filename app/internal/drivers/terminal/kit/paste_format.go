package termkit

import (
	"path/filepath"
	"strings"
)

// FormatPathsForTerminal 将本机粘贴或拖入的文件路径安全格式化为目标终端（默认 PowerShell / WSL）可直接使用的参数串。
func FormatPathsForTerminal(paths []string, isWSL bool, distro string) string {
	return FormatPathsForShell(paths, isWSL, distro, "")
}

// FormatPathsForLaunchSpec 按实际启动规格（WSL 发行版或 Windows Shell 类型）安全格式化文件路径参数串。
func FormatPathsForLaunchSpec(paths []string, spec LaunchSpec) string {
	shellProgram := ""
	if len(spec.Command) > 0 {
		shellProgram = spec.Command[0]
	}
	return FormatPathsForShell(paths, spec.IsWSL, spec.Distro, shellProgram)
}

// FormatPathsForShell 按目标 Shell 规则安全转义文件路径，防止 PowerShell $()/变量/反引号求值以及跨 WSL 发行版误指。
func FormatPathsForShell(paths []string, isWSL bool, distro, shellProgram string) string {
	if !isWSL && isCmdShellProgram(shellProgram) && pathsContainExclamation(paths) {
		return ""
	}
	out := make([]string, 0, len(paths))
	for _, raw := range paths {
		p := sanitizePastePath(raw)
		if p == "" {
			continue
		}
		if isWSL {
			p = convertToWSLPath(p, distro)
			out = append(out, quotePOSIXArg(p))
		} else if isCmdShellProgram(shellProgram) {
			out = append(out, quoteCmdArg(p))
		} else if isPOSIXShellProgram(shellProgram) {
			out = append(out, quotePOSIXArg(p))
		} else {
			out = append(out, quotePowerShellArg(p))
		}
	}
	return strings.Join(out, " ")
}

// NeedsCMDPathPasteWarning 不猜测 CMD 可在运行中切换的延迟展开状态。
func NeedsCMDPathPasteWarning(paths []string, spec LaunchSpec) bool {
	return !spec.IsWSL && len(spec.Command) > 0 && isCmdShellProgram(spec.Command[0]) && pathsContainExclamation(paths)
}

func pathsContainExclamation(paths []string) bool {
	for _, path := range paths {
		if strings.ContainsRune(path, '!') {
			return true
		}
	}
	return false
}

func sanitizePastePath(raw string) string {
	p := strings.TrimSpace(raw)
	if p == "" {
		return ""
	}
	if strings.ContainsAny(p, "\x00\r\n") {
		p = strings.NewReplacer("\x00", "", "\r", "", "\n", "").Replace(p)
		p = strings.TrimSpace(p)
	}
	return p
}

func isCmdShellProgram(program string) bool {
	p := strings.TrimSpace(program)
	if p == "" {
		return false
	}
	// 同时兼容 Windows 反斜杠与 POSIX 斜杠路径
	p = strings.ReplaceAll(p, `\`, "/")
	base := strings.ToLower(filepath.Base(p))
	return base == "cmd" || base == "cmd.exe"
}

func isPOSIXShellProgram(program string) bool {
	p := strings.TrimSpace(program)
	if p == "" {
		return false
	}
	p = strings.ReplaceAll(p, `\`, "/")
	base := strings.ToLower(filepath.Base(p))
	switch base {
	case "bash", "bash.exe",
		"git-bash", "git-bash.exe",
		"sh", "sh.exe",
		"zsh", "zsh.exe",
		"dash", "dash.exe",
		"ash", "ash.exe",
		"ksh", "ksh.exe",
		"mksh", "mksh.exe",
		"fish", "fish.exe",
		"mintty", "mintty.exe":
		return true
	}
	return false
}

func convertToWSLPath(raw, distro string) string {
	trimmed := strings.TrimSpace(raw)
	norm := strings.ReplaceAll(trimmed, `\`, "/")
	if norm == "" {
		return ""
	}
	// 处理 //wsl.localhost/<distro>/... 或 //wsl$/<distro>/...
	// 仅当目标发行版明确且与源 UNC 发行版一致时才剥离前缀转换为目标发行版根路径，
	// 避免把 Debian 的文件误转为 Ubuntu 下的同名路径。
	low := strings.ToLower(norm)
	for _, prefix := range []string{"//wsl.localhost/", "//wsl$/"} {
		if strings.HasPrefix(low, prefix) {
			rest := norm[len(prefix):]
			srcDistro := rest
			pathPart := "/"
			if slash := strings.IndexByte(rest, '/'); slash >= 0 {
				srcDistro = rest[:slash]
				if tail := rest[slash:]; tail != "" {
					pathPart = tail
				}
			}
			targetDistro := strings.TrimSpace(distro)
			if targetDistro != "" && strings.EqualFold(srcDistro, targetDistro) {
				return pathPart
			}
			return trimmed
		}
	}
	// 处理盘符路径 C:/... -> /mnt/c/...
	if len(norm) >= 2 && norm[1] == ':' && ((norm[0] >= 'A' && norm[0] <= 'Z') || (norm[0] >= 'a' && norm[0] <= 'z')) {
		drive := strings.ToLower(norm[:1])
		rest := strings.TrimPrefix(norm[2:], "/")
		if rest == "" {
			return "/mnt/" + drive
		}
		return "/mnt/" + drive + "/" + rest
	}
	return norm
}

func quotePOSIXArg(s string) string {
	if s == "" {
		return "''"
	}
	if !strings.ContainsAny(s, " \t\r\n'\"\\$`!&|;<>()*?[]{}=#~") {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func isSafeUnquotedWindowsPath(s string) bool {
	if s == "" || s[0] == '-' {
		return false
	}
	for i := 0; i < len(s); i++ {
		b := s[i]
		ok := (b >= 'a' && b <= 'z') ||
			(b >= 'A' && b <= 'Z') ||
			(b >= '0' && b <= '9') ||
			b == '_' || b == '.' || b == ':' || b == '/' || b == '\\' || b == '-'
		if !ok {
			return false
		}
	}
	return true
}

// quotePowerShellArg 使用 PowerShell 单引号逐字转义，彻底禁用 $()、$var 与反引号求值，
// 同时对 ASCII 及 PowerShell 解析器识别的弯单引号执行双写转义。
func quotePowerShellArg(s string) string {
	if s == "" {
		return "''"
	}
	if isSafeUnquotedWindowsPath(s) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + 4)
	b.WriteByte('\'')
	for _, r := range s {
		switch r {
		case '\'', '\u2018', '\u2019', '\u201a', '\u201b':
			b.WriteRune(r)
			b.WriteRune(r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('\'')
	return b.String()
}

func isSafeUnquotedCmdSegment(s string, isStart bool) bool {
	if s == "" {
		return true
	}
	if isStart && s[0] == '-' {
		return false
	}
	for i := 0; i < len(s); i++ {
		b := s[i]
		ok := (b >= 'a' && b <= 'z') ||
			(b >= 'A' && b <= 'Z') ||
			(b >= '0' && b <= '9') ||
			b == '_' || b == '.' || b == ':' || b == '/' || b == '\\' || b == '-'
		if !ok {
			return false
		}
	}
	return true
}

func quoteCmdSegmentWithoutPercent(seg string, isStart bool) string {
	trimEnd := len(seg)
	for trimEnd > 0 && seg[trimEnd-1] == '\\' {
		trimEnd--
	}
	body := seg[:trimEnd]
	trail := seg[trimEnd:]
	if body == "" {
		return trail
	}
	if isSafeUnquotedCmdSegment(body, isStart) {
		return body + trail
	}
	return `"` + strings.ReplaceAll(body, `"`, `\"`) + `"` + trail
}

// quoteCmdArg 按 Windows cmd.exe 交互命令行规则转义路径：
//   - 不含 % 时，按需使用双引号包裹并避免尾部反斜杠误转义闭合双引号；
//   - 含 % 时，由于 cmd.exe 环境变量展开早于双引号解析，必须把每个 % 置于引号外并写成 ^%，
//     从而阻止 %VAR% 被展开，同时对含空格或元字符的片段分段加引号。
func quoteCmdArg(s string) string {
	if s == "" {
		return `""`
	}
	if isSafeUnquotedWindowsPath(s) {
		return s
	}
	if !strings.ContainsRune(s, '%') {
		return quoteCmdSegmentWithoutPercent(s, true)
	}
	parts := strings.Split(s, "%")
	var b strings.Builder
	b.Grow(len(s) + len(parts)*4)
	for i, part := range parts {
		if i > 0 {
			b.WriteString("^%")
		}
		if part == "" {
			continue
		}
		if isSafeUnquotedCmdSegment(part, i == 0) {
			b.WriteString(part)
			continue
		}
		b.WriteString(quoteCmdSegmentWithoutPercent(part, i == 0))
	}
	return b.String()
}
