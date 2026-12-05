//go:build !windows

package disklens

import (
	"os"
	"path/filepath"
	"strings"
)

// DiscoverTargets 非 Windows 环境下返回根与用户主目录目标（用于跨平台单测）
func DiscoverTargets(includeWSL bool) []ScanTarget {
	home, _ := os.UserHomeDir()
	var out []ScanTarget
	out = append(out, ScanTarget{
		ID:         "folder:/",
		Kind:       TargetFolder,
		Label:      "/",
		Path:       "/",
		OSFamily:   "linux",
		FileSystem: "ext4",
	})
	if home != "" && home != "/" {
		out = append(out, ScanTarget{
			ID:         "folder:" + home,
			Kind:       TargetFolder,
			Label:      filepath.Base(home),
			Path:       home,
			OSFamily:   "linux",
			FileSystem: "ext4",
		})
	}
	return out
}

// TargetForFolder 构建目录扫描目标
func TargetForFolder(dirPath string) ScanTarget {
	clean := filepath.Clean(strings.TrimSpace(dirPath))
	base := filepath.Base(clean)
	if base == "" || base == "." {
		base = clean
	}
	return ScanTarget{
		ID:       "folder:" + clean,
		Kind:     TargetFolder,
		Label:    base,
		Path:     clean,
		OSFamily: "linux",
	}
}

// IsProcessElevated 非 Windows 下检查是否 root
func IsProcessElevated() bool {
	return os.Geteuid() == 0
}

// GetFileAllocatedSize 非 Windows 下返回文件大小
func GetFileAllocatedSize(fullPath string) int64 {
	if fi, err := os.Stat(fullPath); err == nil && !fi.IsDir() {
		return fi.Size()
	}
	return 0
}

// RefreshTargetCapacity 非 Windows 下原样返回目标
func RefreshTargetCapacity(t ScanTarget) ScanTarget {
	return t
}
