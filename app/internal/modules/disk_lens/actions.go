package disklens

import (
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"strings"
)

// ErrProtectedSystemPath 表示试图删除受系统硬锁保护的操作系统核心目录或卷根
var ErrProtectedSystemPath = errors.New("protected system path cannot be deleted")

var ErrWSLWindowsPath = errors.New("this Linux filename cannot be represented safely by Windows Shell; use the built-in file operations")

// CheckDeleteSafety 在执行任何删除前进行硬防呆校验，杜绝系统盘根、Windows/System32 或 WSL /usr /etc 误删
func CheckDeleteSafety(tree *ScanTree, idx uint32) (fullPath string, safety SafetyLevel, err error) {
	if tree == nil || idx == 0 || int(idx) >= len(tree.Nodes) {
		return "", SafetySystem, ErrProtectedSystemPath
	}
	fullPath = tree.FullPath(idx)
	attr := tree.NodeAttr(idx)
	if err := CheckDeletePathSafety(tree.Target, fullPath, attr); err != nil {
		return fullPath, SafetySystem, err
	}
	if attr != nil {
		safety = attr.Safety
	}
	return fullPath, safety, nil
}

// CheckDeletePathSafety 对任意给定路径（供文件浏览模式与已分析树共用）执行系统硬保护校验
func CheckDeletePathSafety(target ScanTarget, fullPath string, attr *Attribution) error {
	if IsProtectedPath(fullPath, target.Kind == TargetWSL) {
		return ErrProtectedSystemPath
	}
	if attr != nil && attr.Safety == SafetySystem {
		return ErrProtectedSystemPath
	}
	return nil
}

// IsProtectedPath 判断给定路径是否属于绝对禁止直接删除的系统关键根路径
func IsProtectedPath(rawPath string, isWSL bool) bool {
	if isWSL {
		if rawPath == "" {
			return true
		}
		// Linux/WSL 合法文件名可包含反斜杠与尾随空格，不可做 TrimSpace 或将 \ 替换为 /
		clean := path.Clean(rawPath)
		if clean == "/" || clean == "." {
			return true
		}
		protectedWSL := []string{
			"/bin", "/sbin", "/usr", "/lib", "/lib64", "/lib32",
			"/etc", "/boot", "/dev", "/proc", "/sys", "/run",
			"/var", "/home", "/root", "/mnt", "/opt",
		}
		for _, prot := range protectedWSL {
			if clean == prot {
				return true
			}
		}
		// 禁止直接删除 /home/<user> 整个用户主目录
		if strings.HasPrefix(clean, "/home/") && strings.Count(strings.Trim(clean, "/"), "/") == 1 {
			return true
		}
		return false
	}

	p := strings.TrimSpace(rawPath)
	if p == "" {
		return true
	}

	clean := strings.ToLower(strings.TrimRight(filepath.Clean(p), `\`))
	if len(clean) <= 2 && strings.HasSuffix(clean, ":") {
		return true // 卷根目录如 C: / D:
	}
	// 去掉盘符前缀进行核心系统路径校验
	rel := clean
	if len(rel) >= 2 && rel[1] == ':' {
		rel = rel[2:]
	}
	protectedWin := []string{
		"",
		`\windows`,
		`\windows\system32`,
		`\windows\syswow64`,
		`\windows\winsxs`,
		`\windows\installer`,
		`\windows\boot`,
		`\program files`,
		`\program files (x86)`,
		`\programdata`,
		`\users`,
		`\system volume information`,
		`\recovery`,
		`\boot`,
		`\efi`,
	}
	for _, prot := range protectedWin {
		if rel == prot {
			return true
		}
	}
	// 禁止直接删除 C:\Users\<name> 或 C:\Users\<name>\AppData 整棵根目录
	segs := splitCleanSegments(rel, '\\')
	if len(segs) == 2 && segs[0] == "users" {
		return true
	}
	if len(segs) == 3 && segs[0] == "users" && segs[2] == "appdata" {
		return true
	}
	if len(segs) == 4 && segs[0] == "users" && segs[2] == "appdata" &&
		(segs[3] == "local" || segs[3] == "roaming" || segs[3] == "locallow") {
		return true
	}
	return false
}

// WSLPathToUNC 将 WSL Linux 路径转换为 Windows 资源管理器可直接定位的 \\wsl.localhost\<distro>\... 路径
func WSLPathToUNC(distro, linuxPath string) string {
	d := strings.TrimSpace(distro)
	if d == "" {
		return ""
	}
	clean := path.Clean(linuxPath)
	for _, segment := range strings.Split(clean, "/") {
		if strings.ContainsAny(segment, `\:*?"<>|`) || strings.HasSuffix(segment, " ") || strings.HasSuffix(segment, ".") {
			return ""
		}
		for _, r := range segment {
			if r < 32 {
				return ""
			}
		}
	}
	rel := strings.TrimPrefix(clean, "/")
	if rel == "" {
		return `\\wsl.localhost\` + d
	}
	return `\\wsl.localhost\` + d + `\` + strings.ReplaceAll(rel, "/", `\`)
}

// FormatBytes 将字节数格式化为紧凑等宽人类可读字符串（B / KB / MB / GB / TB）
func FormatBytes(b int64) string {
	if b <= 0 {
		return "0 B"
	}
	const (
		kb = 1024
		mb = 1024 * kb
		gb = 1024 * mb
		tb = 1024 * gb
	)
	switch {
	case b >= tb:
		return fmt.Sprintf("%.2f TB", float64(b)/float64(tb))
	case b >= gb:
		return fmt.Sprintf("%.2f GB", float64(b)/float64(gb))
	case b >= mb:
		return fmt.Sprintf("%.1f MB", float64(b)/float64(mb))
	case b >= kb:
		return fmt.Sprintf("%.1f KB", float64(b)/float64(kb))
	default:
		return fmt.Sprintf("%d B", b)
	}
}

// FormatCount 格式化百万级文件计数为易读形式（如 12.4K / 1.2M）
func FormatCount(n uint64) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.2fM", float64(n)/1_000_000)
	case n >= 10_000:
		return fmt.Sprintf("%.1fK", float64(n)/1_000)
	default:
		return fmt.Sprintf("%d", n)
	}
}
