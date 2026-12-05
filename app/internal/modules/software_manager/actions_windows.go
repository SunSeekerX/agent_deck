//go:build windows

package softwaremgr

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	winreg "golang.org/x/sys/windows/registry"
)

var regBackupSeq atomic.Uint64

// regCommandRunner 允许单元测试注入隔离的假 reg.exe 替身以验证备份失败阻断与文件名防覆盖（生产环境直接调用 reg.exe）。
var regCommandRunner = func(ctx context.Context, args ...string) (string, error) {
	return runScanCommand(ctx, "reg.exe", args...)
}

var (
	shell32SoftDLL               = windows.NewLazySystemDLL("shell32.dll")
	ole32SoftDLL                 = windows.NewLazySystemDLL("ole32.dll")
	procShellExecuteExSoftW      = shell32SoftDLL.NewProc("ShellExecuteExW")
	procSHFileOperationSoftW     = shell32SoftDLL.NewProc("SHFileOperationW")
	procSHCreateItemParsingSoftW = shell32SoftDLL.NewProc("SHCreateItemFromParsingName")
	procCoInitializeExSoft       = ole32SoftDLL.NewProc("CoInitializeEx")
	procCoUninitializeSoft       = ole32SoftDLL.NewProc("CoUninitialize")
	procCoCreateInstanceSoft     = ole32SoftDLL.NewProc("CoCreateInstance")
)

var (
	clsidFileOpSoft = windows.GUID{Data1: 0x3AD05575, Data2: 0x8857, Data3: 0x4850, Data4: [8]byte{0x92, 0x77, 0x11, 0xB8, 0x5B, 0xDB, 0x8E, 0x09}}
	iidIFileOpSoft  = windows.GUID{Data1: 0x947AAB5F, Data2: 0x0A5C, Data3: 0x4C13, Data4: [8]byte{0xB4, 0xD6, 0x4B, 0xF7, 0x83, 0x6F, 0xC9, 0xF8}}
	iidIShellItSoft = windows.GUID{Data1: 0x43826D1E, Data2: 0xE718, Data3: 0x42EE, Data4: [8]byte{0xBC, 0x55, 0xA1, 0xE2, 0x61, 0xC3, 0x7B, 0xFE}}
)

const (
	seeMaskNoCloseProcSoft = 0x00000040
	swHideSoft             = 0
	swShowNormalSoft       = 1
	errCancelledWinSoft    = 1223
	coinitApartmentSoft    = 0x2
	clsctxAllSoft          = 0x17
	foDeleteSoft           = 0x0003
	fofSilentSoft          = 0x0004
	fofNoConfirmSoft       = 0x0010
	fofAllowUndoSoft       = 0x0040
	fofNoErrorUISoft       = 0x0400
	fofWantNukeWarnSoft    = 0x4000
	fofxRecycleOnDelSoft   = 0x00080000
)

type shellExecuteInfoSoftW struct {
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

type shFileOpSoftW struct {
	Hwnd                  uintptr
	WFunc                 uint32
	PFrom                 *uint16
	PTo                   *uint16
	FFlags                uint16
	FAnyOperationsAborted int32
	HNameMappings         uintptr
	LpszProgressTitle     *uint16
}

type comObjSoft struct {
	vtbl *[32]uintptr
}

func (o *comObjSoft) ptr() uintptr { return uintptr(unsafe.Pointer(o)) }
func (o *comObjSoft) release() {
	if o != nil && o.vtbl != nil {
		_, _, _ = syscall.SyscallN(o.vtbl[2], o.ptr())
	}
}

// ExecuteUninstall 运行官方/静默/AppX/WinGet 卸载程序；需要管理员权限且当前未提权时走原生 UAC 提权执行并等待退出。
func (w *windowsBackend) ExecuteUninstall(ctx context.Context, entry SoftwareEntry, plan UninstallPlan) UninstallResult {
	start := time.Now()
	res := UninstallResult{
		AppID:   entry.ID,
		AppName: entry.DisplayName,
		Mode:    plan.Mode,
		Command: plan.DisplayCommand,
	}

	if !plan.Supported || strings.TrimSpace(plan.Executable) == "" {
		res.Error = firstNonEmpty(plan.UnsupportedReason, "unsupported uninstall plan")
		res.ElapsedMs = time.Since(start).Milliseconds()
		return res
	}

	needUAC := plan.RequiresElevation && !w.IsElevated()
	if needUAC {
		nShow := int32(swShowNormalSoft)
		if plan.Mode == UninstallQuiet || plan.Mode == UninstallAppXAllUser || plan.Mode == UninstallWinGet {
			nShow = swHideSoft
		}
		code, cancelled, err := runElevatedCommand(ctx, plan.Executable, plan.Arguments, nShow)
		res.ExitCode = code
		res.Cancelled = cancelled
		if err != nil && !cancelled {
			res.Error = err.Error()
		}
	} else {
		cmdLine := formatDisplayCommand(plan.Executable, plan.Arguments)
		hideWin := plan.Mode == UninstallQuiet || plan.Mode == UninstallAppX || plan.Mode == UninstallAppXAllUser || plan.Mode == UninstallWinGet
		code, outText, cancelled, err := runCommandInJob(ctx, plan.Executable, cmdLine, hideWin)
		res.ExitCode = code
		res.Output = outText
		res.Cancelled = cancelled
		if err != nil {
			if cancelled {
				// 显式取消不标为报错
			} else if errors.Is(err, context.DeadlineExceeded) {
				res.Error = "uninstaller timed out"
			} else {
				res.Error = err.Error()
			}
		} else if code != 0 && code != 3010 {
			// 1602 = ERROR_INSTALL_USEREXIT, 1223 = ERROR_CANCELLED
			if code == 1602 || code == errCancelledWinSoft {
				res.Cancelled = true
			} else {
				res.Error = fmt.Sprintf("exit code %d", code)
				if res.Output != "" {
					res.Error += ": " + truncateStr(res.Output, 240)
				}
			}
		}
	}

	res.StillRegistered = true
	if res.Error == "" && !res.Cancelled {
		for attempt := 0; attempt < 6; attempt++ {
			registered, probeErr := w.IsEntryStillRegistered(ctx, entry)
			if probeErr != nil {
				res.Error = "cannot verify uninstallation: " + probeErr.Error()
				break
			}
			res.StillRegistered = registered
			if !registered {
				break
			}
			select {
			case <-ctx.Done():
				res.Error = ctx.Err().Error()
				attempt = 6
			case <-time.After(350 * time.Millisecond):
			}
		}
	}
	res.ElapsedMs = time.Since(start).Milliseconds()
	return res
}

func runElevatedCommand(ctx context.Context, exe, args string, nShow int32) (int, bool, error) {
	result, err := runElevatedTask(ctx, elevatedTask{Operation: "command", Executable: exe, Arguments: args, Hidden: nShow == swHideSoft})
	if errors.Is(err, windows.ERROR_CANCELLED) {
		return errCancelledWinSoft, true, nil
	}
	if err != nil {
		return result.ExitCode, result.Cancelled, err
	}
	if result.ExitCode == 1602 || result.ExitCode == errCancelledWinSoft {
		return result.ExitCode, true, nil
	}
	if result.ExitCode != 0 && result.ExitCode != 3010 {
		return result.ExitCode, false, fmt.Errorf("uninstaller exited with code %d", result.ExitCode)
	}
	return result.ExitCode, false, nil
}

// RemoveOrphanKey 强制先完成 .reg 快照备份后再删除孤儿卸载项注册表键（备份失败严格阻断删除，HKCU 直删、HKLM 按需 UAC 提权）。
func (w *windowsBackend) RemoveOrphanKey(ctx context.Context, entry SoftwareEntry, snapshotDir string) (string, error) {
	if entry.IsProtected {
		return "", errors.New("protected system component cannot be removed")
	}
	if IsProtectedRegistryPath(entry.RegistryRoot, entry.RegistryKeyPath) {
		return "", errors.New("refusing to remove protected registry path")
	}
	current, err := w.currentOrphan(ctx, entry)
	if err != nil {
		return "", err
	}
	if current == nil {
		return "", errors.New("software is no longer a verified orphan; refresh the inventory")
	}
	backupPath, berr := exportRegistryKeyBackup(ctx, entry.RegistryRoot, entry.RegistryKeyPath, snapshotDir)
	if berr != nil {
		return "", fmt.Errorf("registry backup failed (deletion aborted for safety): %w", berr)
	}
	if err := w.deleteRegistryKeyTree(ctx, entry.RegistryRoot, entry.RegistryKeyPath); err != nil {
		return backupPath, err
	}
	return backupPath, nil
}

func (w *windowsBackend) deleteRegistryKeyTree(ctx context.Context, root, subPath string) error {
	if IsProtectedRegistryPath(root, subPath) {
		return errors.New("protected registry path")
	}
	fullKey := strings.ToUpper(root) + `\` + strings.Trim(subPath, `\`)
	// HKCU 或已管理员态下直接调用 reg.exe delete，否则走 UAC 提权删除
	if strings.EqualFold(root, "HKLM") && !w.IsElevated() {
		args := fmt.Sprintf(`delete "%s" /f`, fullKey)
		_, cancelled, err := runElevatedCommand(ctx, "reg.exe", args, swHideSoft)
		if cancelled {
			return errors.New("UAC elevation cancelled by user")
		}
		return err
	}
	runCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := regCommandRunner(runCtx, "delete", fullKey, "/f")
	if err != nil {
		if out != "" {
			return fmt.Errorf("reg delete failed: %s", out)
		}
		return err
	}
	return nil
}

func exportRegistryKeyBackup(ctx context.Context, root, subPath, snapshotDir string) (string, error) {
	if strings.TrimSpace(snapshotDir) == "" {
		return "", errors.New("snapshot directory is required before deleting registry keys")
	}
	regDir := filepath.Join(snapshotDir, "software_reg")
	if err := os.MkdirAll(regDir, 0o755); err != nil {
		return "", fmt.Errorf("create registry backup dir: %w", err)
	}
	fullKey := strings.ToUpper(strings.TrimSpace(root)) + `\` + strings.Trim(subPath, `\`)
	keyHash := sha256.Sum256([]byte(strings.ToLower(fullKey)))
	hashHex := hex.EncodeToString(keyHash[:4])

	safeName := compactAlnum(filepath.Base(subPath))
	if safeName == "" {
		safeName = "regkey"
	}
	if len(safeName) > 32 {
		safeName = safeName[:32]
	}

	// 生成全局唯一备份文件名（毫秒时间 + 原子序号 + 根名 + 完整路径短哈希 + 键名），严禁覆盖同秒其它键备份
	var outFile string
	ts := time.Now().Format("20060102_150405.000")
	ts = strings.ReplaceAll(ts, ".", "_")
	rootLower := strings.ToLower(strings.TrimSpace(root))
	for attempt := 0; attempt < 16; attempt++ {
		seq := regBackupSeq.Add(1)
		cand := filepath.Join(regDir, fmt.Sprintf("%s_%05d_%s_%s_%s.reg", ts, seq, rootLower, hashHex, safeName))
		if _, err := os.Stat(cand); os.IsNotExist(err) {
			outFile = cand
			break
		}
	}
	if outFile == "" {
		return "", errors.New("failed to allocate unique registry backup filename")
	}

	runCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := regCommandRunner(runCtx, "export", fullKey, outFile)
	if err != nil {
		if out != "" {
			return "", fmt.Errorf("reg export failed: %s (%w)", out, err)
		}
		return "", fmt.Errorf("reg export failed: %w", err)
	}
	fi, serr := os.Stat(outFile)
	if serr != nil || fi.IsDir() || fi.Size() == 0 {
		return "", errors.New("reg export produced no valid backup file")
	}
	return outFile, nil
}

// recyclePathsElevated transfers the approved immutable request directly to the privileged helper.
func recyclePathsElevated(ctx context.Context, paths []string) error {
	if len(paths) == 0 {
		return nil
	}
	approved := make([]string, 0, len(paths))
	for _, path := range paths {
		if !filepath.IsAbs(path) || IsProtectedFilePath(path) {
			return fmt.Errorf("unsafe recycle path: %s", path)
		}
		approved = append(approved, filepath.Clean(path))
	}
	_, err := runElevatedTask(ctx, elevatedTask{Operation: "recycle", Paths: approved})
	return err
}

// OpenInstallLocation 在 Windows 资源管理器中打开软件安装目录。
func (w *windowsBackend) OpenInstallLocation(path string) error {
	clean := cleanRawWinDir(path)
	if clean == "" {
		return errors.New("empty install location")
	}
	if _, err := os.Stat(clean); err != nil {
		return err
	}
	return exec.Command("explorer.exe", clean).Start()
}

// OpenRegistryKey 写入 Regedit LastKey 并以多开模式 (-m) 启动 regedit.exe 直达目标卸载键。
func (w *windowsBackend) OpenRegistryKey(root, subPath string) error {
	if strings.TrimSpace(root) == "" || strings.TrimSpace(subPath) == "" {
		return errors.New("empty registry path")
	}
	fullRoot := strings.ToUpper(strings.TrimSpace(root))
	switch fullRoot {
	case "HKLM":
		fullRoot = "HKEY_LOCAL_MACHINE"
	case "HKCU":
		fullRoot = "HKEY_CURRENT_USER"
	}
	target := `Computer\` + fullRoot + `\` + strings.Trim(subPath, `\`)
	k, _, err := winreg.CreateKey(winreg.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Applets\Regedit`, winreg.SET_VALUE)
	if err != nil {
		return err
	}
	_ = k.SetStringValue("LastKey", target)
	_ = k.Close()
	return exec.Command("regedit.exe", "-m").Start()
}

// OpenExternalURL 使用系统默认浏览器打开官网或帮助链接（严格仅允许 http/https）。
func (w *windowsBackend) OpenExternalURL(rawURL string) error {
	u := strings.TrimSpace(rawURL)
	low := strings.ToLower(u)
	if !strings.HasPrefix(low, "https://") && !strings.HasPrefix(low, "http://") {
		return errors.New("unsupported url scheme")
	}
	cmd := exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", u)
	hideConsole(cmd)
	return cmd.Start()
}

// movePathToRecycleBin 使用 Win8+ COM IFileOperation + FOFX_RECYCLEONDELETE 安全移入回收站，严禁静默永久抹除。
func movePathToRecycleBin(cleanPath string) error {
	if IsProtectedFilePath(cleanPath) {
		return errors.New("refusing to delete protected system path")
	}
	if handled, err := moveViaIFileOperationSoft(cleanPath); handled {
		return err
	}
	u16, err := windows.UTF16FromString(cleanPath)
	if err != nil {
		return err
	}
	u16 = append(u16, 0)
	op := shFileOpSoftW{
		WFunc:  foDeleteSoft,
		PFrom:  &u16[0],
		FFlags: fofAllowUndoSoft | fofWantNukeWarnSoft | fofNoConfirmSoft | fofSilentSoft | fofNoErrorUISoft,
	}
	ret, _, _ := procSHFileOperationSoftW.Call(uintptr(unsafe.Pointer(&op)))
	if ret != 0 {
		return fmt.Errorf("SHFileOperationW error 0x%X", ret)
	}
	if op.FAnyOperationsAborted != 0 {
		return errors.New("recycle operation aborted")
	}
	return nil
}

func moveViaIFileOperationSoft(cleanPath string) (bool, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	hrInit, _, _ := procCoInitializeExSoft.Call(0, coinitApartmentSoft)
	if int32(hrInit) >= 0 {
		defer procCoUninitializeSoft.Call()
	}

	var fileOp *comObjSoft
	hrCreate, _, _ := procCoCreateInstanceSoft.Call(
		uintptr(unsafe.Pointer(&clsidFileOpSoft)),
		0,
		clsctxAllSoft,
		uintptr(unsafe.Pointer(&iidIFileOpSoft)),
		uintptr(unsafe.Pointer(&fileOp)),
	)
	if int32(hrCreate) < 0 || fileOp == nil {
		return false, nil
	}
	defer fileOp.release()

	flags := uintptr(fofAllowUndoSoft | fofSilentSoft | fofNoConfirmSoft | fofNoErrorUISoft | fofWantNukeWarnSoft | fofxRecycleOnDelSoft)
	if hrFlags, _, _ := syscall.SyscallN(fileOp.vtbl[5], fileOp.ptr(), flags); int32(hrFlags) < 0 {
		return true, fmt.Errorf("IFileOperation.SetOperationFlags failed: 0x%08X", uint32(hrFlags))
	}

	u16, err := windows.UTF16PtrFromString(cleanPath)
	if err != nil {
		return true, err
	}
	var shellItem *comObjSoft
	hrItem, _, _ := procSHCreateItemParsingSoftW.Call(
		uintptr(unsafe.Pointer(u16)),
		0,
		uintptr(unsafe.Pointer(&iidIShellItSoft)),
		uintptr(unsafe.Pointer(&shellItem)),
	)
	if int32(hrItem) < 0 || shellItem == nil {
		return true, fmt.Errorf("SHCreateItemFromParsingName failed: 0x%08X", uint32(hrItem))
	}
	defer shellItem.release()

	if hrDel, _, _ := syscall.SyscallN(fileOp.vtbl[18], fileOp.ptr(), shellItem.ptr(), 0); int32(hrDel) < 0 {
		return true, fmt.Errorf("IFileOperation.DeleteItem failed: 0x%08X", uint32(hrDel))
	}
	if hrPerf, _, _ := syscall.SyscallN(fileOp.vtbl[21], fileOp.ptr()); int32(hrPerf) < 0 {
		return true, fmt.Errorf("recycle failed: 0x%08X", uint32(hrPerf))
	}
	var aborted int32
	_, _, _ = syscall.SyscallN(fileOp.vtbl[22], fileOp.ptr(), uintptr(unsafe.Pointer(&aborted)))
	if aborted != 0 {
		return true, errors.New("recycle operation aborted")
	}
	return true, nil
}

func truncateStr(s string, maxLen int) string {
	r := []rune(s)
	if len(r) <= maxLen {
		return s
	}
	return string(r[:maxLen]) + "..."
}
