//go:build !windows

package disklens

import "agent_deck/internal/kit/winicon"

// IconPNGCache 委托 L0 kit/winicon 占位图标缓存。
type IconPNGCache = winicon.IconPNGCache

// NewIconPNGCache 创建占位图标缓存。
func NewIconPNGCache(maxItems int) *IconPNGCache {
	return winicon.NewIconPNGCache(maxItems)
}

// ExtractIconPNG 在非 Windows 平台返回不支持错误。
func ExtractIconPNG(pathSpec string) ([]byte, error) {
	return winicon.ExtractIconPNG(pathSpec)
}
