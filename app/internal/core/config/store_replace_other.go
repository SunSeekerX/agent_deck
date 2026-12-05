//go:build !windows

package appcfg

import "os"

func replaceFile(src, dst string) error {
	return os.Rename(src, dst)
}
