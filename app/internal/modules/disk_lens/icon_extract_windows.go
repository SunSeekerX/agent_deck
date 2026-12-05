//go:build windows

package disklens

import "agent_deck/internal/kit/winicon"

// IconPNGCache 委托 L0 kit/winicon 共享有界并发图标缓存。
type IconPNGCache = winicon.IconPNGCache

// NewIconPNGCache 创建有界本机图标缓存。
func NewIconPNGCache(maxItems int) *IconPNGCache {
	return winicon.NewIconPNGCache(maxItems)
}

// ExtractIconPNG 从 Windows .exe / .ico / .dll,index / .png 提取 RGBA 图标 PNG。
func ExtractIconPNG(pathSpec string) ([]byte, error) {
	return winicon.ExtractIconPNG(pathSpec)
}
