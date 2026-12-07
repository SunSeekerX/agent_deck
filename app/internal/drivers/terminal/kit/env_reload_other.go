//go:build !windows

package termkit

import "os"

// RegenerateWindowsEnvironment 在非 Windows 平台直接返回当前进程环境变量快照。
func RegenerateWindowsEnvironment() []string {
	return os.Environ()
}
