package winfs

import (
	"errors"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

var (
	ErrPathOutsideRoot         = errors.New("target path escapes allowed root directory")
	ErrReparsePointRejected    = errors.New("reparse point or symlink is rejected for safe deletion")
	ErrRecycleNukeEnabled      = errors.New("windows recycle bin is configured to permanently delete on this volume")
	ErrRecycleCapacityExceeded = errors.New("selected items exceed recycle bin capacity on target volume")
	ErrProtectedPath           = errors.New("target path is protected and cannot be deleted")
	ErrUnsupportedRecyclePath  = errors.New("path does not support Windows Recycle Bin")
)

// RecycleBinInfo 描述回收站当前汇总状态（文件数与占用字节数）。
type RecycleBinInfo struct {
	Items int64 `json:"items"`
	Bytes int64 `json:"bytes"`
}

// RecyclePolicyCheck 描述移入回收站前对目标卷策略与容量上限的预检结果。
type RecyclePolicyCheck struct {
	Allowed          bool   `json:"allowed"`
	VolumeRoot       string `json:"volumeRoot"`
	VolumeGUID       string `json:"volumeGuid,omitempty"`
	NukeOnDelete     bool   `json:"nukeOnDelete,omitempty"`
	MaxCapacityBytes int64  `json:"maxCapacityBytes,omitempty"`
	BatchBytes       int64  `json:"batchBytes,omitempty"`
	Reason           string `json:"reason,omitempty"`
}

// DeleteStats 汇总一次安全目录或文件树删除的详细结果。
type DeleteStats struct {
	DeletedFiles     int      `json:"deletedFiles"`
	DeletedDirs      int      `json:"deletedDirs"`
	FreedBytes       int64    `json:"freedBytes"`
	RecycledBytes    int64    `json:"recycledBytes,omitempty"`
	SkippedLocked    int      `json:"skippedLocked"`
	SkippedRecent    int      `json:"skippedRecent"`
	SkippedProtected int      `json:"skippedProtected"`
	SkippedReparse   int      `json:"skippedReparse"`
	LockedPaths      []string `json:"lockedPaths,omitempty"`
	Errors           []string `json:"errors,omitempty"`
}

// DeleteTreeOptions 配置过滤式目录树安全清理的边界、匹配模式、排除路径与删除方式。
type DeleteTreeOptions struct {
	AllowedRoot  string
	TargetPath   string
	Patterns     []string
	Recurse      bool
	OlderThan    time.Duration
	KeepRoot     bool
	DeleteMode   string // "recycle" | "permanent"
	ExcludePaths []string
	IsProtected  ProtectedPathChecker
}

// MatchFilePatterns 保持清理扫描与执行一致的 Windows 文件名匹配语义。
func MatchFilePatterns(name string, patterns []string) bool {
	if len(patterns) == 0 {
		return true
	}
	name = strings.ToLower(name)
	for _, pattern := range patterns {
		pattern = strings.ToLower(strings.TrimSpace(pattern))
		if pattern == "" || pattern == "*" || pattern == "*.*" {
			return true
		}
		if matched, err := filepath.Match(pattern, name); err == nil && matched {
			return true
		}
	}
	return false
}

// NormalizeDOSPath 规范化 Windows GetFinalPathNameByHandleW 返回的前缀（\\?\ / \\?\UNC\）。
func NormalizeDOSPath(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.HasPrefix(s, `\\?\UNC\`) || strings.HasPrefix(s, `\\?\unc\`) {
		return `\\` + s[8:]
	}
	if strings.HasPrefix(s, `\\?\`) {
		s = s[4:]
	}
	return filepath.Clean(s)
}

// IsPathWithinRoot 严格校验 candidate 是否等于或位于 root 目录内部（按路径段边界比对，防前缀拼接绕过）。
func IsPathWithinRoot(root, candidate string) bool {
	r := NormalizeDOSPath(root)
	c := NormalizeDOSPath(candidate)
	if r == "" || c == "" {
		return false
	}
	if runtime.GOOS == "windows" {
		r = strings.ToLower(r)
		c = strings.ToLower(c)
	}
	if r == c {
		return true
	}
	sep := string(filepath.Separator)
	if !strings.HasSuffix(r, sep) {
		r += sep
	}
	return strings.HasPrefix(c, r)
}
