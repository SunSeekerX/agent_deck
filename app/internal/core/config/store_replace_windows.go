//go:build windows

package appcfg

import (
	"golang.org/x/sys/windows"
)

// replaceFile 在 Windows 上使用 MoveFileExW(MOVEFILE_REPLACE_EXISTING|MOVEFILE_WRITE_THROUGH) 原地原子替换，
// 避免“先删目标再重命名”在目标被占用或跨错时把原有配置删丢。
func replaceFile(src, dst string) error {
	srcPtr, err := windows.UTF16PtrFromString(src)
	if err != nil {
		return err
	}
	dstPtr, err := windows.UTF16PtrFromString(dst)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(srcPtr, dstPtr, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH)
}
