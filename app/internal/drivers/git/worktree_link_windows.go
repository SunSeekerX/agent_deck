//go:build windows

package gitops

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
)

// createWorktreeDepLink creates a Windows NTFS Directory Junction from dstLink to srcDir
// via hidden cmd.exe mklink /J and verifies the reparse point via os.Lstat + FILE_ATTRIBUTE_REPARSE_POINT.
func createWorktreeDepLink(ctx context.Context, srcDir, dstLink string) (string, error) {
	absSrc, err := filepath.Abs(strings.TrimSpace(srcDir))
	if err != nil {
		return "", fmt.Errorf("resolve dependency source path: %w", err)
	}
	absDst, err := filepath.Abs(strings.TrimSpace(dstLink))
	if err != nil {
		return "", fmt.Errorf("resolve dependency link path: %w", err)
	}
	if strings.ContainsAny(absSrc, "\"\x00\r\n") || strings.ContainsAny(absDst, "\"\x00\r\n") {
		return "", fmt.Errorf("invalid junction path characters")
	}

	ctx, cancel := withMinimumTimeout(ctx, DefaultCommandTimeout)
	defer cancel()

	cmdExe := strings.TrimSpace(os.Getenv("COMSPEC"))
	if cmdExe == "" {
		cmdExe = "cmd.exe"
	}

	cmd := exec.CommandContext(ctx, cmdExe)
	cmd.Stdin = nil
	var cmdLine string
	if strings.Contains(absSrc, "%") || strings.Contains(absDst, "%") {
		cmd.Env = mergeEnv(os.Environ(), []string{
			"_AD_MKLINK_DST=" + absDst,
			"_AD_MKLINK_SRC=" + absSrc,
		}, true)
		cmdLine = fmt.Sprintf(`%s /d /q /s /v:off /c "mklink /J "%%_AD_MKLINK_DST%%" "%%_AD_MKLINK_SRC%%""`, syscall.EscapeArg(cmdExe))
	} else {
		cmdLine = fmt.Sprintf(`%s /d /q /s /v:off /c "mklink /J "%s" "%s""`, syscall.EscapeArg(cmdExe), absDst, absSrc)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: windows.CREATE_NO_WINDOW,
		CmdLine:       cmdLine,
	}

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		detail := firstNonEmptyLine(strings.TrimSpace(stderr.String()))
		if detail == "" {
			detail = firstNonEmptyLine(strings.TrimSpace(stdout.String()))
		}
		if detail != "" {
			return "", fmt.Errorf("mklink /J failed: %s", detail)
		}
		return "", fmt.Errorf("mklink /J failed: %w", err)
	}

	if !isSafeLinkToUnlink(absDst) {
		return "", fmt.Errorf("created junction %s failed reparse-point verification", absDst)
	}
	return "junction", nil
}

// isSafeLinkToUnlink strictly verifies via os.Lstat and Windows FILE_ATTRIBUTE_REPARSE_POINT
// that linkPath is a symlink or NTFS reparse point (junction) and NEVER a regular directory.
func isSafeLinkToUnlink(linkPath string) bool {
	clean := filepath.Clean(strings.TrimSpace(linkPath))
	if clean == "" || clean == "." {
		return false
	}
	info, err := os.Lstat(clean)
	if err != nil {
		return false
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return true
	}
	if data, ok := info.Sys().(*syscall.Win32FileAttributeData); ok && data != nil {
		if data.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			return true
		}
	}
	p16, err := windows.UTF16PtrFromString(clean)
	if err != nil {
		return false
	}
	attrs, err := windows.GetFileAttributes(p16)
	if err != nil || attrs == windows.INVALID_FILE_ATTRIBUTES {
		return false
	}
	return attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0
}

// writeFilePreservingHidden overwrites a file that Git for Windows may mark as HIDDEN
// (e.g. a linked worktree's `.git` pointer file), clearing HIDDEN/READONLY before opening
// for truncation and restoring HIDDEN afterward.
func writeFilePreservingHidden(path string, data []byte) error {
	p16, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return os.WriteFile(path, data, 0o644)
	}
	attrs, attrErr := windows.GetFileAttributes(p16)
	wasHidden := attrErr == nil && attrs != windows.INVALID_FILE_ATTRIBUTES && (attrs&windows.FILE_ATTRIBUTE_HIDDEN) != 0
	if attrErr == nil && attrs != windows.INVALID_FILE_ATTRIBUTES && (attrs&(windows.FILE_ATTRIBUTE_HIDDEN|windows.FILE_ATTRIBUTE_READONLY)) != 0 {
		cleared := attrs &^ (windows.FILE_ATTRIBUTE_HIDDEN | windows.FILE_ATTRIBUTE_READONLY)
		if cleared == 0 {
			cleared = windows.FILE_ATTRIBUTE_NORMAL
		}
		if setErr := windows.SetFileAttributes(p16, cleared); setErr != nil {
			return setErr
		}
	}
	writeErr := os.WriteFile(path, data, 0o644)
	if wasHidden {
		if cur, curErr := windows.GetFileAttributes(p16); curErr == nil && cur != windows.INVALID_FILE_ATTRIBUTES {
			_ = windows.SetFileAttributes(p16, cur|windows.FILE_ATTRIBUTE_HIDDEN)
		}
	}
	return writeErr
}
