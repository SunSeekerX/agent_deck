package winfs

import (
	"os"
	"path"
	"strings"
)

// IsProtectedSystemPath 校验 Windows 本地路径、UNC 网络共享路径、WSL Unix 路径及跨系统挂载路径（如 /mnt/c/Users/ssx）
// 是否属于系统关键目录、磁盘/挂载根目录或用户主目录。命中任何保护规则一律拒绝删除。
func IsProtectedSystemPath(fullPath string, isWSL bool) bool {
	raw := strings.TrimSpace(fullPath)
	if raw == "" || raw == "." || raw == "/" || raw == `\` {
		return true
	}
	if isWSL {
		return isProtectedWSLUnixPath(raw)
	}
	// 若传入的是 \\wsl.localhost\<distro>\... 或 \\wsl$\<distro>\...，同时按 UNC 根与 WSL Unix 路径双重校验
	if unixPath, isWSLUNC := parseWSLUNCUnixPath(raw); isWSLUNC {
		return isProtectedWSLUnixPath(unixPath)
	}
	return isProtectedWindowsOrUNCPath(raw, collectRuntimeProtectedWinDirs())
}

func isProtectedWSLUnixPath(raw string) bool {
	s := strings.ReplaceAll(strings.TrimSpace(raw), `\`, "/")
	for strings.Contains(s, "//") {
		s = strings.ReplaceAll(s, "//", "/")
	}
	clean := path.Clean(s)
	if clean == "" || clean == "." || clean == "/" || !strings.HasPrefix(clean, "/") {
		return true
	}

	switch clean {
	case "/bin", "/boot", "/dev", "/etc", "/home", "/init",
		"/lib", "/lib32", "/lib64", "/libx32", "/lost+found",
		"/media", "/mnt", "/opt", "/proc", "/root", "/run",
		"/sbin", "/snap", "/srv", "/sys", "/tmp", "/usr", "/var",
		"/usr/bin", "/usr/sbin", "/usr/lib", "/usr/local",
		"/var/lib", "/var/log", "/var/run", "/mnt/wsl", "/mnt/wslg",
		"/Users", "/System", "/Applications", "/Library", "/Volumes":
		return true
	}

	segs := strings.Split(strings.TrimPrefix(clean, "/"), "/")
	// 保护 Linux / macOS 用户主目录本体：/home/<user>、/Users/<user> 及主目录下顶层核心配置目录
	if len(segs) >= 2 && (segs[0] == "home" || segs[0] == "Users") && segs[1] != "" {
		if len(segs) == 2 {
			return true
		}
		if len(segs) == 3 {
			switch segs[2] {
			case ".ssh", ".gnupg", ".config", ".local", "Desktop", "Documents", "Downloads", "Library":
				return true
			}
		}
	}

	// 保护 WSL 下的 Windows 磁盘挂载根目录（/mnt/c、/mnt/d 等）以及通过 /mnt/<drive>/... 访问的 Windows 系统与用户主目录
	if len(segs) >= 2 && segs[0] == "mnt" && len(segs[1]) == 1 {
		ch := segs[1][0]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') {
			if len(segs) == 2 {
				return true
			}
			drive := strings.ToUpper(segs[1])
			winMapped := drive + `:\` + strings.Join(segs[2:], `\`)
			if isProtectedWindowsOrUNCPath(winMapped, collectRuntimeProtectedWinDirs()) {
				return true
			}
		}
	}

	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" && strings.HasPrefix(home, "/") {
		normHome := strings.TrimRight(strings.ReplaceAll(home, `\`, "/"), "/")
		if normHome != "" && clean == normHome {
			return true
		}
	}
	return false
}

func parseWSLUNCUnixPath(raw string) (string, bool) {
	s := strings.ReplaceAll(strings.TrimSpace(raw), "/", `\`)
	s = strings.TrimPrefix(s, `\\?\UNC\`)
	s = strings.TrimPrefix(s, `\\?\unc\`)
	if !strings.HasPrefix(s, `\\`) {
		s = `\\` + s
	}
	low := strings.ToLower(s)
	var rest string
	switch {
	case strings.HasPrefix(low, `\\wsl.localhost\`):
		rest = s[len(`\\wsl.localhost\`):]
	case strings.HasPrefix(low, `\\wsl$\`):
		rest = s[len(`\\wsl$\`):]
	default:
		return "", false
	}
	rest = strings.Trim(rest, `\`)
	if rest == "" {
		return "/", true
	}
	idx := strings.IndexByte(rest, '\\')
	if idx < 0 {
		// 仅包含发行版根，例如 \\wsl.localhost\Ubuntu -> "/"
		return "/", true
	}
	sub := strings.Trim(rest[idx+1:], `\`)
	if sub == "" {
		return "/", true
	}
	return "/" + strings.ReplaceAll(sub, `\`, "/"), true
}

func isProtectedWindowsOrUNCPath(raw string, extraProtected []string) bool {
	s := strings.TrimSpace(raw)
	if s == "" || s == "." {
		return true
	}
	// 卷 GUID 根路径保护（例如 \\?\Volume{...}\）
	lowRaw := strings.ToLower(strings.TrimRight(strings.ReplaceAll(s, "/", `\`), `\`))
	if strings.HasPrefix(lowRaw, `\\?\volume{`) && strings.HasSuffix(lowRaw, "}") {
		return true
	}

	norm := strings.ReplaceAll(s, "/", `\`)
	if strings.HasPrefix(norm, `\\?\UNC\`) || strings.HasPrefix(norm, `\\?\unc\`) {
		norm = `\\` + norm[8:]
	} else if strings.HasPrefix(norm, `\\?\`) {
		norm = norm[4:]
	}

	// UNC 网络共享根目录保护：\\server 或 \\server\share 绝不允许整共享清空
	if strings.HasPrefix(norm, `\\`) {
		trimmed := strings.Trim(norm[2:], `\`)
		if trimmed == "" {
			return true
		}
		parts := splitNonEmptyBackslash(trimmed)
		if len(parts) <= 2 {
			return true
		}
		// UNC 共享盘管理共享（如 \\server\c$\Windows、\\server\c$\Users\ssx）同样映射盘符规则校验
		if len(parts[1]) == 2 && parts[1][1] == '$' {
			ch := parts[1][0]
			if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') {
				pseudoLocal := strings.ToUpper(string(ch)) + `:\` + strings.Join(parts[2:], `\`)
				if isProtectedWindowsOrUNCPath(pseudoLocal, extraProtected) {
					return true
				}
			}
		}
		return false
	}

	clean := strings.TrimRight(norm, `\`)
	if isProtectedWindowsDrivePath(clean) {
		return true
	}

	lowClean := strings.ToLower(clean)
	for _, p := range extraProtected {
		pLow := strings.ToLower(strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(p), "/", `\`), `\`))
		if pLow == "" {
			continue
		}
		// 既保护精确目录，也保护其所有父级祖先目录（如包含 %SystemRoot% 或 %USERPROFILE% 的上层）
		if lowClean == pLow || strings.HasPrefix(pLow, lowClean+`\`) {
			return true
		}
	}
	return false
}

func isProtectedWindowsDrivePath(clean string) bool {
	if len(clean) < 2 || clean[1] != ':' {
		return clean == "" || clean == "." || clean == `\`
	}
	ch := clean[0]
	if !((ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z')) {
		return false
	}
	// 盘符根目录：C: 或 C:\
	rest := strings.Trim(clean[2:], `\`)
	if rest == "" {
		return true
	}
	segs := splitNonEmptyBackslash(rest)
	if len(segs) == 0 {
		return true
	}
	for i := range segs {
		segs[i] = strings.ToLower(segs[i])
	}

	switch segs[0] {
	case "windows":
		if len(segs) == 1 {
			return true
		}
		switch segs[1] {
		case "system32", "syswow64", "winsxs", "drivers", "fonts", "boot":
			if len(segs) == 2 {
				return true
			}
		}
	case "program files", "program files (x86)", "programdata",
		"documents and settings", "recovery", "$recycle.bin",
		"system volume information", "boot", "efi", "perflogs":
		if len(segs) == 1 {
			return true
		}
	case "users":
		// C:\Users 与所有用户主目录 C:\Users\<username> 本体一律受保护
		if len(segs) <= 2 {
			return true
		}
		// C:\Users\<username> 下的顶层系统文件夹本体（不含其内部具体项目子目录）
		if len(segs) == 3 {
			switch segs[2] {
			case "appdata", "desktop", "documents", "downloads", "onedrive", ".ssh":
				return true
			}
		}
		if len(segs) == 4 && segs[2] == "appdata" {
			switch segs[3] {
			case "local", "roaming", "locallow":
				return true
			}
		}
	}
	return false
}

func splitNonEmptyBackslash(s string) []string {
	raw := strings.Split(s, `\`)
	out := make([]string, 0, len(raw))
	for _, seg := range raw {
		seg = strings.TrimSpace(seg)
		if seg == "" || seg == "." {
			continue
		}
		out = append(out, seg)
	}
	return out
}

func collectRuntimeProtectedWinDirs() []string {
	keys := []string{
		"USERPROFILE", "SystemRoot", "windir",
		"ProgramFiles", "ProgramFiles(x86)", "ProgramW6432",
		"ProgramData", "ALLUSERSPROFILE", "PUBLIC",
		"APPDATA", "LOCALAPPDATA",
	}
	out := make([]string, 0, len(keys)+2)
	for _, k := range keys {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" && len(v) >= 2 && v[1] == ':' {
			out = append(out, v)
		}
	}
	if home, err := os.UserHomeDir(); err == nil && len(home) >= 2 && home[1] == ':' {
		out = append(out, home)
	}
	return out
}
