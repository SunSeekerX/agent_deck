//go:build windows

package drivermgr

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

// OpenExternalURL 使用系统默认浏览器打开厂商官方驱动下载页（严格仅允许 http/https）。
func OpenExternalURL(rawURL string) error {
	u := strings.TrimSpace(rawURL)
	low := strings.ToLower(u)
	if !strings.HasPrefix(low, "https://") && !strings.HasPrefix(low, "http://") {
		return errors.New("unsupported url scheme")
	}
	cmd := exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", u)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd.Start()
}

// OpenLocalPath 在 Windows 文件资源管理器中打开已存在的本地目录或文件。
func OpenLocalPath(rawPath string) error {
	clean := filepath.Clean(strings.TrimSpace(rawPath))
	if clean == "" || clean == "." {
		return errors.New("empty path")
	}
	if _, err := os.Stat(clean); err != nil {
		return err
	}
	return exec.Command("explorer.exe", clean).Start()
}
