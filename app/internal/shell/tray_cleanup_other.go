//go:build !windows

package shell

func reapStaleTrayIcons(string)              {}
func recordCurrentTrayHandle(string, string) {}
func clearCurrentTrayHandle(string)          {}
