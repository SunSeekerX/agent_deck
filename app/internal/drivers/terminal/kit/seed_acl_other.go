//go:build !windows

package termkit

import "os"

// RestrictPathToCurrentUser 在类 Unix 平台上收紧路径权限为仅当前用户可读写。
func RestrictPathToCurrentUser(path string) error {
	if path == "" {
		return nil
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if info.IsDir() {
		return os.Chmod(path, 0o700)
	}
	return os.Chmod(path, 0o600)
}
