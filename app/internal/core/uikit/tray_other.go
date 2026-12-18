//go:build !windows

package uikit

func ReapStaleTrayIcons(string)              {}
func RecordCurrentTrayHandle(string, string) {}
func ClearCurrentTrayHandle(string)          {}
func VerifyCurrentProcessTrayIcon(string) bool { return true }
