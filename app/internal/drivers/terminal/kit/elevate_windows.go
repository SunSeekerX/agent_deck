//go:build windows

package termkit

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// ErrElevationCancelled 表示用户在 Windows UAC 提权对话框中点击了取消。
var ErrElevationCancelled = errors.New("elevation cancelled by user")

// ElevatedLaunchSpec 描述经 UAC 提权拉起的独立受管管理员终端窗口参数。
type ElevatedLaunchSpec struct {
	ProfileID string   `json:"profileId,omitempty"`
	Program   string   `json:"program,omitempty"`
	Args      []string `json:"args,omitempty"`
	WorkDir   string   `json:"workDir,omitempty"`
	Title     string   `json:"title,omitempty"`
}

const (
	elevateFlagMode    = "--elevated-terminal"
	elevateFlagProfile = "--profile"
	elevateFlagDir     = "--dir"
	elevateFlagTitle   = "--title"
	elevateFlagProgram = "--program"
	elevateFlagArg     = "--arg"

	elevateSeeMaskNoCloseProcess = 0x00000040
)

var (
	shell32ElevateDLL      = windows.NewLazySystemDLL("shell32.dll")
	procShellExecuteExWTrm = shell32ElevateDLL.NewProc("ShellExecuteExW")
)

type elevateShellExecuteInfoW struct {
	cbSize       uint32
	fMask        uint32
	hwnd         uintptr
	lpVerb       *uint16
	lpFile       *uint16
	lpParameters *uint16
	lpDirectory  *uint16
	nShow        int32
	hInstApp     uintptr
	lpIDList     uintptr
	lpClass      *uint16
	hkeyClass    uintptr
	dwHotKey     uint32
	hIcon        uintptr
	hProcess     windows.Handle
}

// IsCurrentProcessElevated 通过当前进程令牌精确判断是否已具备管理员权限（零子进程开销）。
func IsCurrentProcessElevated() bool {
	return windows.GetCurrentProcessToken().IsElevated()
}

// BuildElevatedTerminalArgs 生成安全传参切片，供 agent_deck.exe --elevated-terminal 模式无损解析。
func BuildElevatedTerminalArgs(spec ElevatedLaunchSpec) []string {
	args := make([]string, 0, 9+len(spec.Args)*2)
	args = append(args, elevateFlagMode)
	if v := sanitizeElevatedFlagValue(spec.ProfileID); v != "" {
		args = append(args, elevateFlagProfile, v)
	}
	if v := sanitizeElevatedFlagValue(spec.WorkDir); v != "" {
		args = append(args, elevateFlagDir, v)
	}
	if v := sanitizeElevatedFlagValue(spec.Title); v != "" {
		args = append(args, elevateFlagTitle, v)
	}
	if v := sanitizeElevatedFlagValue(spec.Program); v != "" {
		args = append(args, elevateFlagProgram, v)
	}
	for _, a := range spec.Args {
		args = append(args, elevateFlagArg, strings.ReplaceAll(a, "\x00", ""))
	}
	return args
}

// ParseElevatedTerminalArgs 解析 --elevated-terminal 命令行参数（兼容完整 os.Args 或 os.Args[1:]）。
func ParseElevatedTerminalArgs(args []string) (ElevatedLaunchSpec, bool) {
	var spec ElevatedLaunchSpec
	isElevatedMode := false

	for i := 0; i < len(args); i++ {
		tok := args[i]
		switch {
		case tok == elevateFlagMode:
			isElevatedMode = true
		case tok == elevateFlagProfile && i+1 < len(args):
			spec.ProfileID = strings.TrimSpace(args[i+1])
			i++
		case strings.HasPrefix(tok, elevateFlagProfile+"="):
			spec.ProfileID = strings.TrimSpace(strings.TrimPrefix(tok, elevateFlagProfile+"="))
		case tok == elevateFlagDir && i+1 < len(args):
			spec.WorkDir = strings.TrimSpace(args[i+1])
			i++
		case strings.HasPrefix(tok, elevateFlagDir+"="):
			spec.WorkDir = strings.TrimSpace(strings.TrimPrefix(tok, elevateFlagDir+"="))
		case tok == elevateFlagTitle && i+1 < len(args):
			spec.Title = strings.TrimSpace(args[i+1])
			i++
		case strings.HasPrefix(tok, elevateFlagTitle+"="):
			spec.Title = strings.TrimSpace(strings.TrimPrefix(tok, elevateFlagTitle+"="))
		case tok == elevateFlagProgram && i+1 < len(args):
			spec.Program = strings.TrimSpace(args[i+1])
			i++
		case strings.HasPrefix(tok, elevateFlagProgram+"="):
			spec.Program = strings.TrimSpace(strings.TrimPrefix(tok, elevateFlagProgram+"="))
		case tok == elevateFlagArg && i+1 < len(args):
			spec.Args = append(spec.Args, args[i+1])
			i++
		case strings.HasPrefix(tok, elevateFlagArg+"="):
			spec.Args = append(spec.Args, strings.TrimPrefix(tok, elevateFlagArg+"="))
		case tok == "--":
			if i+1 < len(args) {
				spec.Args = append(spec.Args, args[i+1:]...)
			}
			i = len(args)
		}
	}
	if !isElevatedMode {
		return ElevatedLaunchSpec{}, false
	}
	return spec, true
}

// LaunchElevatedTerminal 经由 Windows shell32.dll ShellExecuteExW("runas") 触发 UAC，
// 拉起独立受管提权终端窗口（保持主进程普通权限不破坏文件拖拽）。
func LaunchElevatedTerminal(exePath string, spec ElevatedLaunchSpec) error {
	targetExe := strings.TrimSpace(exePath)
	if targetExe == "" {
		selfExe, err := os.Executable()
		if err != nil {
			return fmt.Errorf("resolve executable path: %w", err)
		}
		targetExe = selfExe
	}
	if isUNCPath(targetExe) {
		return fmt.Errorf("refusing to elevate UNC executable path: %s", targetExe)
	}
	targetExe = filepath.Clean(targetExe)
	info, err := os.Stat(targetExe)
	if err != nil || info.IsDir() {
		return fmt.Errorf("invalid executable path for elevation: %s", targetExe)
	}

	if err := procShellExecuteExWTrm.Find(); err != nil {
		return fmt.Errorf("shell32.dll ShellExecuteExW unavailable: %w", err)
	}

	verbPtr, err := windows.UTF16PtrFromString("runas")
	if err != nil {
		return err
	}
	filePtr, err := windows.UTF16PtrFromString(targetExe)
	if err != nil {
		return err
	}
	paramsStr := windows.ComposeCommandLine(BuildElevatedTerminalArgs(spec))
	paramsPtr, err := windows.UTF16PtrFromString(paramsStr)
	if err != nil {
		return err
	}

	var dirPtr *uint16
	if workDir := sanitizeElevatedFlagValue(spec.WorkDir); workDir != "" && !isUNCPath(workDir) {
		cleanDir := filepath.Clean(workDir)
		if dInfo, dErr := os.Stat(cleanDir); dErr == nil && dInfo.IsDir() {
			if p, pErr := windows.UTF16PtrFromString(cleanDir); pErr == nil {
				dirPtr = p
			}
		}
	}

	sei := elevateShellExecuteInfoW{
		fMask:        elevateSeeMaskNoCloseProcess,
		lpVerb:       verbPtr,
		lpFile:       filePtr,
		lpParameters: paramsPtr,
		lpDirectory:  dirPtr,
		nShow:        windows.SW_SHOWNORMAL,
	}
	sei.cbSize = uint32(unsafe.Sizeof(sei))

	r, _, callErr := procShellExecuteExWTrm.Call(uintptr(unsafe.Pointer(&sei)))
	runtime.KeepAlive(verbPtr)
	runtime.KeepAlive(filePtr)
	runtime.KeepAlive(paramsPtr)
	runtime.KeepAlive(dirPtr)

	if r == 0 {
		if errno, ok := callErr.(syscall.Errno); ok && errno == windows.ERROR_CANCELLED {
			return fmt.Errorf("%w: %v", ErrElevationCancelled, callErr)
		}
		return fmt.Errorf("ShellExecuteExW(runas) failed: %w", callErr)
	}
	if sei.hProcess != 0 {
		_ = windows.CloseHandle(sei.hProcess)
	}
	return nil
}

func sanitizeElevatedFlagValue(s string) string {
	return strings.TrimSpace(strings.ReplaceAll(s, "\x00", ""))
}
