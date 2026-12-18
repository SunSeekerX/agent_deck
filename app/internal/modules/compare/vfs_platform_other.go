//go:build !windows

package compare

import (
	"os"

	"errors"
	"strings"
)

func detectLocalHiddenSystem(_ string, baseName string) (hidden, system bool) {
	return strings.HasPrefix(baseName, ".") && baseName != "." && baseName != "..", false
}

func moveLocalToRecycleBin(_ string) error {
	return errors.New("recycle bin unavailable on this platform")
}

func renameNew(rt *os.Root, src, dst string) error {
	if _, err := rt.Lstat(dst); !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return err
		}
		return os.ErrExist
	}
	return rt.Rename(src, dst)
}
