//go:build !windows

package ui

import (
	"context"
	"path/filepath"
	"strings"

	"agent_deck/internal/kit/filelock"
	"agent_deck/internal/kit/winfs"
)

func isProtectedFolderDeleteTargetOS(cleanPath string, _ bool, wslUnixPath string) bool {
	target := strings.TrimSpace(cleanPath)
	if strings.TrimSpace(wslUnixPath) != "" {
		target = strings.TrimSpace(wslUnixPath)
	}
	return winfs.IsProtectedSystemPath(filepath.Clean(target), true)
}

func probeFolderRecycleSupportOS(_ string) (recycleSupportStatus, string) {
	return recycleStatusUnsupportedPath, "t_codews_delproj_perm_only_wsl"
}

func inspectWSLUnixDirLockersOS(_ context.Context, _, _ string) ([]filelock.LockerProcess, bool, error) {
	return nil, false, nil
}

func terminateWSLUnixLockerOS(_ context.Context, _ string, _ uint32, _ uint64, _ []string) error {
	return nil
}
