//go:build windows

package ui

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/kit/filelock"
	"agent_deck/internal/kit/winfs"
)

func isProtectedFolderDeleteTargetOS(cleanPath string, isWSL bool, wslUnixPath string) bool {
	if isWSL {
		if winfs.IsProtectedSystemPath(wslUnixPath, true) {
			return true
		}
		return winfs.IsProtectedSystemPath(cleanPath, false)
	}
	return winfs.IsProtectedSystemPath(cleanPath, false)
}

func probeFolderRecycleSupportOS(cleanPath string) (recycleSupportStatus, string) {
	clean := filepath.Clean(strings.TrimSpace(cleanPath))
	if clean == "" || strings.HasPrefix(clean, `\\`) {
		return recycleStatusUnsupportedPath, "t_codews_delproj_perm_only_wsl"
	}
	chk, err := winfs.CheckProjectRecyclePolicy(clean)
	if err == nil && chk.Allowed {
		return recycleStatusSupported, ""
	}
	if errors.Is(err, winfs.ErrRecycleNukeEnabled) || chk.NukeOnDelete || errors.Is(err, winfs.ErrRecycleCapacityExceeded) {
		return recycleStatusDisabledByPolicy, "t_codews_delproj_perm_only_policy"
	}
	if errors.Is(err, winfs.ErrUnsupportedRecyclePath) {
		return recycleStatusUnsupportedPath, "t_codews_delproj_perm_only_wsl"
	}
	return recycleStatusProbeError, "t_codews_delproj_recycle_probe_err"
}

//go:embed project_delete_wsl.py
var wslDeleteHelper string

func runDeleteHelper(ctx context.Context, distro, op string, args ...string) ([]byte, error) {
	if distro == "" || strings.ContainsAny(distro, "/\\\x00") || strings.HasPrefix(distro, "-") {
		return nil, winfs.ErrProtectedPath
	}
	av := []string{"-d", distro, "--cd", "/", "-e", "/usr/bin/python3", "-I", "-B", "-S", "-X", "utf8", "-", op}
	cmd := exec.CommandContext(ctx, "wsl.exe", append(av, args...)...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	cmd.WaitDelay = 2 * time.Second
	cmd.Stdin = strings.NewReader(wslDeleteHelper)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	raw, err := cmd.Output()
	if err == nil {
		return raw, nil
	}
	if ctx.Err() != nil {
		return raw, ctx.Err()
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		switch exit.ExitCode() {
		case 71:
			return nil, winfs.ErrProtectedPath
		case 72:
			return nil, winfs.ErrTargetIdentityChanged
		case 73:
			return nil, winfs.ErrReparsePointRejected
		case 75:
			return nil, syscall.Errno(32)
		}
	}
	return raw, fmt.Errorf("WSL %s: %w %s", op, err, strings.TrimSpace(stderr.String()))
}

func inspectWSLUnixDirLockersOS(ctx context.Context, distro, unixPath string) ([]filelock.LockerProcess, bool, error) {
	if !strings.HasPrefix(unixPath, "/") || unixPath == "/" {
		return nil, true, winfs.ErrProtectedPath
	}
	out, err := runDeleteHelper(ctx, distro, "scan", unixPath)
	locks, partial := parseWSLProcLockStream(distro, out)
	return locks, partial || err != nil, err
}

func terminateWSLUnixLockerOS(ctx context.Context, distro string, pid uint32, expected uint64, targets []string) error {
	if pid <= 1 || expected == 0 || len(targets) == 0 {
		return winfs.ErrTargetIdentityChanged
	}
	for _, t := range targets {
		if winfs.IsProtectedSystemPath(t, true) {
			return winfs.ErrProtectedPath
		}
	}
	args := []string{strconv.FormatUint(uint64(pid), 10), strconv.FormatUint(expected, 10)}
	_, err := runDeleteHelper(ctx, distro, "release", append(args, targets...)...)
	return err
}

func captureWSLPathIdentityOS(ctx context.Context, distro, unixPath string) (winfs.PathIdentity, error) {
	if winfs.IsProtectedSystemPath(unixPath, true) {
		return winfs.PathIdentity{}, winfs.ErrProtectedPath
	}
	raw, err := runDeleteHelper(ctx, distro, "identity", unixPath)
	if err != nil {
		return winfs.PathIdentity{}, err
	}
	fields := strings.Fields(string(raw))
	if len(fields) != 3 || fields[0] != "dir" && fields[0] != "file" {
		return winfs.PathIdentity{}, winfs.ErrTargetIdentityChanged
	}
	dev, ino, ok := strings.Cut(fields[1], ":")
	_, devErr := strconv.ParseUint(dev, 10, 64)
	index, inoErr := strconv.ParseUint(ino, 10, 64)
	if !ok || devErr != nil || inoErr != nil || index == 0 {
		return winfs.PathIdentity{}, winfs.ErrTargetIdentityChanged
	}
	id := winfs.PathIdentity{Valid: true, IsDir: fields[0] == "dir", IsWSL: true, WSLDistro: distro, WSLUnixPath: unixPath, FinalPath: unixPath, UnixDevIno: fields[1]}
	if fields[2] != "-" {
		mapped, ok := termkit.WSLToWindowsPath(unixPath)
		if !ok || !strings.EqualFold(fields[2], mapped[:1]) {
			return winfs.PathIdentity{}, winfs.ErrProtectedPath
		}
		local, err := winfs.CapturePathIdentity(mapped)
		if err != nil {
			return winfs.PathIdentity{}, err
		}
		if local.IsDir != id.IsDir || !strings.EqualFold(local.FinalPath, mapped) {
			return winfs.PathIdentity{}, winfs.ErrTargetIdentityChanged
		}
		id.FinalPath = local.FinalPath
		id.VolumeSerial, id.FileIndexHi, id.FileIndexLo = local.VolumeSerial, local.FileIndexHi, local.FileIndexLo
	}
	return id, nil
}
