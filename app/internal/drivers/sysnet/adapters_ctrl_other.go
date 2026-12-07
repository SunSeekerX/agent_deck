//go:build !windows

package sysnet

import (
	"context"

	"agent_deck/internal/kit/i18n"
)

func enrichAdaptersPlatform(list []LocalAdapterInfo) []LocalAdapterInfo {
	return list
}

// SetLocalAdaptersEnabled 在非 Windows 平台返回明确的不支持错误。
func SetLocalAdaptersEnabled(_ context.Context, _ []string, _ bool) (AdapterToggleResult, error) {
	return AdapterToggleResult{}, i18n.NewError("t_sysnet_err_adapter_unsupported_os", "Enabling or disabling network adapters is only supported on Windows", nil, nil)
}
