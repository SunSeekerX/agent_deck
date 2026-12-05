//go:build !windows

package sysnet

import (
	"context"
	"os"
	"path/filepath"

	"agent_deck/internal/kit/i18n"
)

// SystemHostsPath 返回类 Unix 平台系统 Hosts 路径
func SystemHostsPath() string {
	return "/etc/hosts"
}

// IsWindowsAdmin 在非 Windows 平台返回当前是否为 root 用户
func IsWindowsAdmin() bool {
	return os.Geteuid() == 0
}

// FlushDNS 在非 Windows 平台为轻量占位实现
func FlushDNS(_ context.Context) error {
	return nil
}

func writeHostsFileOS(_ context.Context, hostsPath string, content []byte, _ bool) (usedElevated bool, dnsFlushed bool, err error) {
	if err := os.MkdirAll(filepath.Dir(hostsPath), 0o755); err != nil {
		return false, false, err
	}
	if err := os.WriteFile(hostsPath, content, 0o644); err != nil {
		return false, false, i18n.NewError("t_sysnet_err_hosts_write_failed", "Failed to write hosts file", nil, err)
	}
	return false, false, nil
}
