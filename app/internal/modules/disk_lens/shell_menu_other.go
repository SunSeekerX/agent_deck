//go:build !windows

package disklens

import "errors"

var ErrCrossDirectoryShellMenu = errors.New("selected paths span multiple directories")

type ShellMenuCustomItem struct {
	ID             uint32
	Label          string
	Disabled       bool
	Checked        bool
	SeparatorAfter bool
}

type ShellMenuResult struct {
	CustomID      uint32
	InvokedNative bool
	NativeVerb    string
	Cancelled     bool
}

func PrewarmWindowsShellMenu() {}

func PathsShareParentDir(paths []string) bool {
	return len(paths) <= 1
}

func ShowWindowsShellContextMenu(paths []string, extended bool, customItems []ShellMenuCustomItem) (ShellMenuResult, error) {
	return ShellMenuResult{Cancelled: true}, errors.New("Windows Shell context menu is only available on Windows")
}

func ShowWindowsShellContextMenuWithGuard(paths []string, extended, forceProtected bool, customItems []ShellMenuCustomItem) (ShellMenuResult, error) {
	return ShellMenuResult{Cancelled: true}, errors.New("Windows Shell context menu is only available on Windows")
}
