//go:build !windows

package ui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

func deleteWorkspaceTreeEntry(_ context.Context, cleanPath string, isWSLUNC bool, _, wslUnixPath string, _ bool) error {
	target := filepath.Clean(cleanPath)
	if isWSLUNC && strings.TrimSpace(wslUnixPath) != "" {
		target = wslUnixPath
	}
	if target == "" || target == "/" || target == "." {
		return errors.New("protected system path cannot be deleted")
	}
	return os.RemoveAll(target)
}
