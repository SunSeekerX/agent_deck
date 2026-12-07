//go:build !windows

package termkit

// ProcessHasActiveChild 在非 Windows 平台保守返回 true（不触发 Windows PowerShell 专有粘贴路径）。
func ProcessHasActiveChild(int) bool {
	return true
}
