//go:build !windows

package assistant

import (
	"errors"
	"os"
	"path/filepath"
)

func localSelection(path string) bool {
	return filepath.IsAbs(path)
}

func openSelectedFolder(path string) (*os.File, error) {
	if !filepath.IsAbs(path) {
		return nil, ErrScope
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil || real != filepath.Clean(path) {
		return nil, ErrScope
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, ErrScope
	}
	return openLocal(path, true)
}

func openLocal(path string, dir bool) (*os.File, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if dir && !info.IsDir() || !dir && !info.Mode().IsRegular() {
		return nil, ErrScope
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, ErrFile
	}
	actual, err := f.Stat()
	if err != nil || !os.SameFile(info, actual) {
		f.Close()
		return nil, ErrScope
	}
	return f, nil
}

func openSource(parent *os.File, name string, _ bool) (*os.File, error) {
	return openLocal(filepath.Join(parent.Name(), name), false)
}

func openGroup(root *os.File, name string, create bool) (*os.File, error) {
	path := filepath.Join(root.Name(), name)
	if create {
		if err := os.Mkdir(path, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, ErrFile
		}
	}
	return openLocal(path, true)
}

func vacant(dir *os.File, name string) error {
	if _, err := os.Lstat(filepath.Join(dir.Name(), name)); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return ErrFile
}
