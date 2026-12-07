package winclean

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"agent_deck/internal/kit/winfs"
)

// IsProtectedRoot 判断路径是否为绝不允许被删除本体的系统或用户根目录（仅允许清理其白名单子项）。
func IsProtectedRoot(path string) bool {
	norm := normalizeLower(path)
	if norm == "" {
		return true
	}
	// 盘符根如 c:\ 或 /
	if len(norm) <= 3 && strings.HasSuffix(norm, `\`) {
		return true
	}
	if norm == "/" {
		return true
	}

	home, _ := os.UserHomeDir()
	winDir := os.Getenv("SystemRoot")
	if winDir == "" {
		winDir = `C:\Windows`
	}
	exactRoots := []string{
		winDir,
		filepath.Join(winDir, "Temp"),
		os.TempDir(),
		os.Getenv("LOCALAPPDATA"),
		os.Getenv("APPDATA"),
		os.Getenv("ProgramData"),
		os.Getenv("ProgramFiles"),
		os.Getenv("ProgramFiles(x86)"),
		`C:\Users`,
		home,
		filepath.Join(home, "AppData"),
		filepath.Join(home, "AppData", "Local"),
		filepath.Join(home, "AppData", "Roaming"),
		filepath.Join(home, "AppData", "LocalLow"),
		filepath.Join(home, "Desktop"),
		filepath.Join(home, "Documents"),
		filepath.Join(home, "Downloads"),
		filepath.Join(home, "Pictures"),
		filepath.Join(home, "Music"),
		filepath.Join(home, "Videos"),
		filepath.Join(home, "OneDrive"),
	}
	for _, r := range exactRoots {
		if nr := normalizeLower(r); nr != "" && norm == nr {
			return true
		}
	}
	return false
}

// IsProtectedCleanPath 双层路径保护网：拦截全部系统核心目录、敏感凭据目录、浏览器登录态与扩展数据库、
// DriverStore、Installer\$PatchCache$ 及相对/UNC 危险路径。
func IsProtectedCleanPath(path string) bool {
	raw := strings.TrimSpace(path)
	if raw == "" || strings.HasPrefix(raw, `\\`) {
		return true
	}
	if !filepath.IsAbs(raw) {
		return true
	}
	for _, seg := range strings.Split(strings.ReplaceAll(raw, `\`, "/"), "/") {
		if seg == ".." {
			return true
		}
	}
	norm := normalizeLower(raw)
	if IsProtectedRoot(norm) {
		return true
	}

	// 浏览器敏感登录态与扩展存储绝对保护（防止清空密码/Cookie/1Password/uBlock 数据）
	browserProtectedFrags := []string{
		`\indexeddb\chrome-extension_`,
		`\network\cookies`,
		`\login data`,
		`\web data`,
		`\local state`,
		`\cert9.db`,
		`\key4.db`,
		`\logins.json`,
		`\places.sqlite`,
		`\cookies.sqlite`,
		`\sync data\leveldb`,
	}
	for _, frag := range browserProtectedFrags {
		if strings.Contains(norm, frag) {
			return true
		}
	}

	// 用户敏感密钥与版本控制核心绝对保护
	home, _ := os.UserHomeDir()
	protectedSubtrees := []string{
		`c:\recovery`,
		`c:\boot`,
		`c:\system volume information`,
		`c:\windows\system32`,
		`c:\windows\syswow64`,
		`c:\windows\winsxs`,
		`c:\windows\installer\$patchcache$`,
		`c:\windows\softwaredistribution\datastore`,
		`c:\windows\system32\catroot2`,
		`c:\windows\system32\driverstore`,
		`c:\program files`,
		`c:\program files (x86)`,
	}
	if home != "" {
		protectedSubtrees = append(protectedSubtrees,
			filepath.Join(home, ".ssh"),
			filepath.Join(home, ".gnupg"),
			filepath.Join(home, ".aws"),
			filepath.Join(home, ".azure"),
			filepath.Join(home, ".kube"),
			filepath.Join(home, ".git-credentials"),
			filepath.Join(home, ".claude", "projects"),
			filepath.Join(home, ".claude", "file-history"),
		)
	}
	for _, sub := range protectedSubtrees {
		if winfs.IsPathWithinRoot(sub, norm) {
			return true
		}
	}

	// 保护任何项目内的 .git 目录
	if strings.Contains(norm, `\.git\`) || strings.HasSuffix(norm, `\.git`) ||
		strings.Contains(norm, `/.git/`) || strings.HasSuffix(norm, `/.git`) {
		return true
	}

	return false
}

func normalizeLower(p string) string {
	s := winfs.NormalizeDOSPath(p)
	if s == "" {
		return ""
	}
	if runtime.GOOS == "windows" {
		return strings.ToLower(s)
	}
	return s
}
