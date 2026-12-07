//go:build !windows

package sysnet

import "context"

// ListActiveConnections 在非 Windows 平台返回空切片（保障跨平台编译与单元测试）
func ListActiveConnections(_ context.Context, _ bool) ([]ActiveConnection, error) {
	return nil, nil
}
