package assistant

import (
	"fmt"
	"os"
	"runtime"

	"golang.org/x/sys/unix"
)

func fileIdentity(f *os.File) (string, error) {
	defer runtime.KeepAlive(f)
	var st unix.Stat_t
	if unix.Fstat(int(f.Fd()), &st) != nil || st.Nlink != 1 {
		return "", ErrScope
	}
	return fmt.Sprintf("%016x%016x", st.Dev, st.Ino), nil
}

func moveNoReplace(f, from, to *os.File, name string) error {
	defer runtime.KeepAlive(f)
	defer runtime.KeepAlive(from)
	defer runtime.KeepAlive(to)
	var pinned, current unix.Stat_t
	if unix.Fstat(int(f.Fd()), &pinned) != nil ||
		unix.Fstatat(int(from.Fd()), name, &current, unix.AT_SYMLINK_NOFOLLOW) != nil ||
		pinned.Dev != current.Dev || pinned.Ino != current.Ino || current.Nlink != 1 {
		return ErrScope
	}
	if unix.Renameat2(int(from.Fd()), name, int(to.Fd()), name, unix.RENAME_NOREPLACE) != nil {
		return ErrFile
	}
	return nil
}
