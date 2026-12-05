//go:build !windows

package winicon

import "errors"

// ExtractIconPNG 在非 Windows 平台返回不支持错误。
func ExtractIconPNG(_ string) ([]byte, error) {
	return nil, errors.New("windows icon extraction is only supported on windows")
}

// IconPNGCache 在非 Windows 平台提供零开销空实现。
type IconPNGCache struct{}

// NewIconPNGCache 创建占位缓存。
func NewIconPNGCache(_ int) *IconPNGCache {
	return &IconPNGCache{}
}

// GetOrSchedule 在非 Windows 平台直接未命中。
func (*IconPNGCache) GetOrSchedule(_ string, _ func(pathSpec string, pngBytes []byte)) ([]byte, bool) {
	return nil, false
}
