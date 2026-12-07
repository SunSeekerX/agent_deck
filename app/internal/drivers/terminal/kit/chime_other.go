//go:build !windows

package termkit

// BuildGentleChimeWAV 在非 Windows 平台返回空切片
func BuildGentleChimeWAV() []byte { return nil }

// PlayGentleChime 在非 Windows 平台静默空实现
func PlayGentleChime() {}

// PlayBellSound 在非 Windows 平台静默空实现
func PlayBellSound(customWAVs []string) {}
