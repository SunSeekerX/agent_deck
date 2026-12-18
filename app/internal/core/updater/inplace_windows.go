//go:build windows

package updater

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// UpdateLock 表示针对当前物理程序目录的 Windows 命名互斥锁，用于协调更新事务与并发双击启动。
// Windows Mutex 具有严格的 OS 线程亲和性（ReleaseMutex 必须由获取锁的同一 OS 线程调用），
// 因此通过独立 runtime.LockOSThread 协程托管获取与释放，避免 Go 调度器跨线程迁移导致 ERROR_NOT_OWNER 死锁。
type UpdateLock struct {
	once      sync.Once
	releaseCh chan struct{}
	doneCh    chan struct{}
}

// Release 释放更新互斥锁并等待底层 Windows Mutex 句柄在原属 OS 线程安全关闭。
func (l *UpdateLock) Release() {
	if l == nil {
		return
	}
	l.once.Do(func() {
		if l.releaseCh != nil {
			close(l.releaseCh)
		}
		if l.doneCh != nil {
			<-l.doneCh
		}
	})
}

// updateMutexNameForDir 仅基于物理目录（VolumeSerialNumber + FileIndex）生成互斥锁名，
// 刻意不包含当前进程 User SID，使普通用户与跨账户（Over-The-Shoulder）UAC 管理员
// 对同一物理安装目录共享同一把目录互斥锁。
func updateMutexNameForDir(appDir string) (string, *windows.SecurityAttributes, error) {
	root, err := filepath.Abs(appDir)
	if err != nil {
		return "", nil, err
	}
	dir, err := os.Open(root)
	if err != nil {
		return "", nil, err
	}
	var info windows.ByHandleFileInformation
	err = windows.GetFileInformationByHandle(windows.Handle(dir.Fd()), &info)
	_ = dir.Close()
	if err != nil {
		return "", nil, err
	}
	identity := fmt.Sprintf("upd:%d:%d:%d", info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow)
	digest := sha256.Sum256([]byte(identity))
	name := `Local\agent_deck_upd_` + hex.EncodeToString(digest[:20])
	// SY/BA 完全控制；所有已认证用户 (AU) 拥有 SYNCHRONIZE|MUTEX_MODIFY_STATE (0x00100001)
	// 以便普通用户与跨账户管理员进程均可等待并协调同一把物理目录互斥锁。
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;GA;;;SY)(A;;GA;;;BA)(A;;0x00100001;;;AU)")
	if err != nil {
		return "", nil, err
	}
	sa := &windows.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		SecurityDescriptor: sd,
	}
	return name, sa, nil
}

// AcquireUpdateLock 获取并独占物理目录级更新互斥锁（阻塞等待正在进行的替换完成，直到超时取消）。
func AcquireUpdateLock(ctx context.Context, appDir string) (*UpdateLock, error) {
	name, sa, err := updateMutexNameForDir(appDir)
	if err != nil {
		return nil, err
	}
	ptr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}

	type acquireRes struct {
		lock *UpdateLock
		err  error
	}
	resCh := make(chan acquireRes, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		h, cerr := windows.CreateMutex(sa, false, ptr)
		if cerr != nil && cerr != windows.ERROR_ALREADY_EXISTS {
			// 若已被高权限/跨账户管理员创建导致 CreateMutex 返回 ACCESS_DENIED，改用 OpenMutex 等待同一把锁
			if errors.Is(cerr, windows.ERROR_ACCESS_DENIED) {
				const mutexSyncAndModify = windows.SYNCHRONIZE | 0x0001
				h, cerr = windows.OpenMutex(mutexSyncAndModify, false, ptr)
			}
			if cerr != nil {
				resCh <- acquireRes{err: cerr}
				return
			}
		}
		if werr := waitMutexWithContext(ctx, h); werr != nil {
			_ = windows.CloseHandle(h)
			resCh <- acquireRes{err: werr}
			return
		}
		lock := &UpdateLock{
			releaseCh: make(chan struct{}),
			doneCh:    make(chan struct{}),
		}
		resCh <- acquireRes{lock: lock}
		<-lock.releaseCh
		_ = windows.ReleaseMutex(h)
		_ = windows.CloseHandle(h)
		close(lock.doneCh)
	}()

	res := <-resCh
	return res.lock, res.err
}

func waitMutexWithContext(ctx context.Context, h windows.Handle) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		state, err := windows.WaitForSingleObject(h, 150)
		if err != nil {
			return err
		}
		if state == windows.WAIT_OBJECT_0 || state == uint32(windows.WAIT_ABANDONED) {
			return nil
		}
	}
}

// TryAcquireUpdateLock 以 0ms 非阻塞方式探测并获取物理目录更新互斥锁。
// 若当前已有更新助手持有锁，立即返回 (nil, false, nil) 而不阻塞调用方。
func TryAcquireUpdateLock(appDir string) (*UpdateLock, bool, error) {
	name, sa, err := updateMutexNameForDir(appDir)
	if err != nil {
		return nil, false, err
	}
	ptr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, false, err
	}
	type tryRes struct {
		lock     *UpdateLock
		acquired bool
		err      error
	}
	resCh := make(chan tryRes, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		h, cerr := windows.CreateMutex(sa, false, ptr)
		if cerr != nil && cerr != windows.ERROR_ALREADY_EXISTS {
			if errors.Is(cerr, windows.ERROR_ACCESS_DENIED) {
				const mutexSyncAndModify = windows.SYNCHRONIZE | 0x0001
				h, cerr = windows.OpenMutex(mutexSyncAndModify, false, ptr)
			}
			if cerr != nil {
				resCh <- tryRes{err: cerr}
				return
			}
		}
		state, werr := windows.WaitForSingleObject(h, 0)
		if werr != nil {
			_ = windows.CloseHandle(h)
			resCh <- tryRes{err: werr}
			return
		}
		if state != windows.WAIT_OBJECT_0 && state != uint32(windows.WAIT_ABANDONED) {
			_ = windows.CloseHandle(h)
			resCh <- tryRes{acquired: false}
			return
		}
		lock := &UpdateLock{
			releaseCh: make(chan struct{}),
			doneCh:    make(chan struct{}),
		}
		resCh <- tryRes{lock: lock, acquired: true}
		<-lock.releaseCh
		_ = windows.ReleaseMutex(h)
		_ = windows.CloseHandle(h)
		close(lock.doneCh)
	}()
	res := <-resCh
	return res.lock, res.acquired, res.err
}

// SnapshotExeIdentity 采集当前磁盘上 exePath 的物理文件标识（卷号 + 文件索引 + 大小 + 修改时间），
// 用于在等待更新锁后检测原位主程序是否已被更新助手替换为新版二进制。
func SnapshotExeIdentity(exePath string) string {
	clean := filepath.Clean(strings.TrimSpace(exePath))
	if clean == "" {
		return ""
	}
	f, err := os.Open(clean)
	if err != nil {
		return ""
	}
	var info windows.ByHandleFileInformation
	err = windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &info)
	_ = f.Close()
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%d:%d:%d:%d:%d:%d:%d",
		info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow,
		info.FileSizeHigh, info.FileSizeLow,
		info.LastWriteTime.HighDateTime, info.LastWriteTime.LowDateTime)
}

func resolveAppDirFromExe(exePath string) (string, bool) {
	slash := filepath.ToSlash(filepath.Clean(exePath))
	lower := strings.ToLower(slash)
	for _, marker := range []string{"/" + updatePreviousDirName + "/", "/.update_failed-", "/.update_staging_"} {
		if idx := strings.Index(lower, marker); idx > 0 {
			return filepath.FromSlash(slash[:idx]), true
		}
	}
	return filepath.Dir(exePath), false
}

// WaitIfUpdatingAndForward 在 main() 极早期运行，解决「正在原地热替换时用户再次双击启动」的竞态边界：
//  1. 若更新锁正被占用（包括跨账户提权替换中），平滑等待替换事务提交完毕（最多等待 ctx 超时）；
//  2. 若等待更新锁超时或被取消，返回明确错误（ErrUpdateLockTimeout），调用方严禁继续启动撞击正在进行的更新；
//  3. 若检测到当前进程自身的 EXE 映像在启动瞬间已被移入 .update_previous / .update_staging_，
//     立即用完整原参数启动原位的新版 agent_deck.exe 并返回 forwarded=true，当前旧进程安静退出。
func WaitIfUpdatingAndForward(ctx context.Context, initialExePath string, launchArgs []string) (forwarded bool, err error) {
	initialExePath = filepath.Clean(strings.TrimSpace(initialExePath))
	if initialExePath == "" {
		return false, nil
	}
	appDir, _ := resolveAppDirFromExe(initialExePath)
	lock, lerr := AcquireUpdateLock(ctx, appDir)
	if lerr != nil {
		if errors.Is(lerr, context.DeadlineExceeded) || errors.Is(lerr, context.Canceled) {
			return false, fmt.Errorf("%w: %v", ErrUpdateLockTimeout, lerr)
		}
		return false, lerr
	}
	lock.Release()

	liveExe, qerr := queryCurrentProcessImagePath()
	if qerr != nil || liveExe == "" {
		return false, nil
	}
	if realAppDir, relocated := resolveAppDirFromExe(liveExe); relocated {
		realExe := filepath.Join(realAppDir, filepath.Base(liveExe))
		if _, serr := os.Stat(realExe); serr != nil {
			realExe = filepath.Join(realAppDir, "agent_deck.exe")
		}
		if _, serr := os.Stat(realExe); serr == nil {
			if rerr := relaunchWithExactArgs(realExe, realAppDir, launchArgs); rerr == nil {
				return true, nil
			}
		}
	}
	return false, nil
}

// CheckPostPrimaryUpdateRace 在赢得单实例主身份（instance.Acquire）之后、进入 CheckUpdatedStart 和开库之前执行二次更新锁核验：
// 彻底封堵“新进程先绕过首次更新锁检查 -> 等待旧实例释放单实例锁 -> 在助手已拿更新锁但尚未写 WAL 时抢先成为主实例并开库”的竞态窗口！
//   - 若目录更新锁空闲（<0.1ms 无阻塞命中）：直接返回 PostPrimaryProceed；
//   - 若目录更新锁已被后台更新助手占用：立刻释放单实例锁，阻塞等待更新锁释放；
//     若原位 EXE 已被移位或磁盘文件身份发生变化（已升级为新版），直接转发拉起新版并返回 PostPrimaryForwarded；
//     否则返回 PostPrimaryRetryPrimary 让调用方重新竞争单实例锁。
func CheckPostPrimaryUpdateRace(ctx context.Context, initialExePath, startupExeID string, launchArgs []string, releasePrimary func()) (PostPrimaryAction, error) {
	initialExePath = filepath.Clean(strings.TrimSpace(initialExePath))
	if initialExePath == "" {
		return PostPrimaryProceed, nil
	}
	appDir, _ := resolveAppDirFromExe(initialExePath)
	if lock, acquired, err := TryAcquireUpdateLock(appDir); err == nil && acquired {
		lock.Release()
		// 即使锁已释放，也核对原位主 EXE 是否在我们等待单实例锁期间刚被替换为新版（或本映像被移位）
		if forwarded, ferr := forwardIfExeReplacedOrRelocated(initialExePath, startupExeID, launchArgs, releasePrimary); ferr == nil && forwarded {
			return PostPrimaryForwarded, nil
		}
		return PostPrimaryProceed, nil
	}

	// 更新助手当前正持有目录更新锁：先立即释放单实例锁，严禁占着单实例锁阻塞新版或与助手并发开库！
	if releasePrimary != nil {
		releasePrimary()
	}
	lock, lerr := AcquireUpdateLock(ctx, appDir)
	if lerr != nil {
		if errors.Is(lerr, context.DeadlineExceeded) || errors.Is(lerr, context.Canceled) {
			return PostPrimaryProceed, fmt.Errorf("%w: %v", ErrUpdateLockTimeout, lerr)
		}
		return PostPrimaryProceed, lerr
	}
	lock.Release()

	if forwarded, ferr := forwardIfExeReplacedOrRelocated(initialExePath, startupExeID, launchArgs, nil); ferr == nil && forwarded {
		return PostPrimaryForwarded, nil
	}
	return PostPrimaryRetryPrimary, nil
}

func forwardIfExeReplacedOrRelocated(initialExePath, startupExeID string, launchArgs []string, releasePrimary func()) (bool, error) {
	appDir, _ := resolveAppDirFromExe(initialExePath)
	realExe := filepath.Join(appDir, filepath.Base(initialExePath))
	needForward := false

	if liveExe, qerr := queryCurrentProcessImagePath(); qerr == nil && liveExe != "" {
		if realAppDir, relocated := resolveAppDirFromExe(liveExe); relocated {
			appDir = realAppDir
			realExe = filepath.Join(realAppDir, filepath.Base(liveExe))
			needForward = true
		}
	}
	if !needForward && strings.TrimSpace(startupExeID) != "" {
		if curID := SnapshotExeIdentity(realExe); curID != "" && curID != startupExeID {
			needForward = true
		}
	}
	if !needForward {
		return false, nil
	}
	if _, serr := os.Stat(realExe); serr != nil {
		realExe = filepath.Join(appDir, "agent_deck.exe")
	}
	if _, serr := os.Stat(realExe); serr != nil {
		return false, nil
	}
	if releasePrimary != nil {
		releasePrimary()
	}
	if rerr := relaunchWithExactArgs(realExe, appDir, launchArgs); rerr != nil {
		return false, rerr
	}
	return true, nil
}

func queryCurrentProcessImagePath() (string, error) {
	var buf [32768]uint16
	size := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(windows.CurrentProcess(), 0, &buf[0], &size); err != nil {
		return "", err
	}
	return filepath.Clean(windows.UTF16ToString(buf[:size])), nil
}

func tryAcquireExclusiveFileLock(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	var ol windows.Overlapped
	err = windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &ol)
	if err != nil {
		_ = f.Close()
		if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
			return nil, nil
		}
		return nil, err
	}
	return f, nil
}

func configureDetachedRelaunch(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_NEW_PROCESS_GROUP,
	}
}

func configureHiddenHelperProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_NO_WINDOW | windows.CREATE_NEW_PROCESS_GROUP,
	}
}

func isCrossDeviceErr(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, windows.ERROR_NOT_SAME_DEVICE) || errors.Is(err, syscall.EXDEV)
}

func isWindowsReparsePoint(path string) bool {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false
	}
	attrs, err := windows.GetFileAttributes(p)
	if err != nil {
		return false
	}
	return attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0
}

var atomicMoveReplaceFn = tryAtomicMoveReplace

// tryAtomicMoveReplace 调用 Win32 MoveFileExW(MOVEFILE_REPLACE_EXISTING) 对同卷目标执行单步内核级原子替换：
// 先由调用方将旧文件 fsync 复制备份到 .update_previous 并持久化 WAL，再执行单步目录项覆盖，
// 彻底消除“先移走旧文件再放入新文件”的缺位空窗，也彻底规避 ReplaceFileW 的 ERROR_UNABLE_TO_MOVE_REPLACEMENT_2 半移态问题。
// 当目标并非当前运行进程自身映像却遇到短暂 SEC_IMAGE 卸载/杀软扫描占锁时，做极短退避重试以确保单步原子成功。
func tryAtomicMoveReplace(srcPath, dstPath string) error {
	srcPtr, err := windows.UTF16PtrFromString(srcPath)
	if err != nil {
		return err
	}
	dstPtr, err := windows.UTF16PtrFromString(dstPath)
	if err != nil {
		return err
	}
	isSelf := false
	if selfExe, serr := os.Executable(); serr == nil && strings.EqualFold(filepath.Clean(selfExe), filepath.Clean(dstPath)) {
		isSelf = true
	}
	tryOnce := func() error {
		e := windows.MoveFileEx(srcPtr, dstPtr, windows.MOVEFILE_REPLACE_EXISTING)
		if e == nil {
			return nil
		}
		if errors.Is(e, windows.ERROR_ACCESS_DENIED) {
			if attrs, aerr := windows.GetFileAttributes(dstPtr); aerr == nil && attrs&windows.FILE_ATTRIBUTE_READONLY != 0 {
				if windows.SetFileAttributes(dstPtr, attrs&^windows.FILE_ATTRIBUTE_READONLY) == nil {
					return windows.MoveFileEx(srcPtr, dstPtr, windows.MOVEFILE_REPLACE_EXISTING)
				}
			}
		}
		return e
	}
	err = tryOnce()
	if err == nil || isSelf || !isFileInUseErr(err) {
		return err
	}
	for _, d := range []time.Duration{25 * time.Millisecond, 50 * time.Millisecond, 100 * time.Millisecond, 200 * time.Millisecond, 350 * time.Millisecond} {
		time.Sleep(d)
		if err = tryOnce(); err == nil || !isFileInUseErr(err) {
			return err
		}
	}
	return err
}

func isFileInUseErr(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION) ||
		errors.Is(err, windows.ERROR_ACCESS_DENIED) ||
		errors.Is(err, windows.ERROR_LOCK_VIOLATION)
}

// createAdminOnlyTempDir 创建隔离临时目录：
//   - 在真实管理员提权进程下：优先建于 %SystemRoot%\Temp 并强制施加 D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA) 受保护 DACL（失败即硬拒绝），
//     防止普通用户在下载后至提权执行之间篡改归档、解压产物或辅助可执行副本（彻底消除 TOCTOU）；
//   - 在非提权进程（如普通权限单测直接调用提权入口）下：直接创建常规临时目录，避免将受限 BA-only DACL 锁死当前非提权属主并残留不可删除目录。
func createAdminOnlyTempDir(prefix string) (string, error) {
	elevated := isCurrentProcessElevated()
	base := ""
	if elevated {
		if sysRoot := strings.TrimSpace(os.Getenv("SystemRoot")); sysRoot != "" {
			cand := filepath.Join(sysRoot, "Temp")
			if fi, err := os.Stat(cand); err == nil && fi.IsDir() {
				base = cand
			}
		}
	}
	dir, err := os.MkdirTemp(base, prefix+"*")
	if err != nil {
		return "", err
	}
	if !elevated {
		return dir, nil
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)")
	if err != nil {
		_ = os.RemoveAll(dir)
		return "", err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		_ = os.RemoveAll(dir)
		return "", err
	}
	if err := windows.SetNamedSecurityInfo(
		dir,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil,
		nil,
		dacl,
		nil,
	); err != nil {
		_ = os.RemoveAll(dir)
		return "", fmt.Errorf("lock admin-only temp dir ACL: %w", err)
	}
	return dir, nil
}

func scheduleDeleteOnReboot(path string) {
	p, err := windows.UTF16PtrFromString(filepath.Clean(path))
	if err != nil {
		return
	}
	_ = windows.MoveFileEx(p, nil, windows.MOVEFILE_DELAY_UNTIL_REBOOT)
}

func cleanupStaleAdminExecDirs() {
	bases := []string{os.TempDir()}
	if isCurrentProcessElevated() {
		if sysRoot := strings.TrimSpace(os.Getenv("SystemRoot")); sysRoot != "" {
			bases = append([]string{filepath.Join(sysRoot, "Temp")}, bases...)
		}
	}
	cutoff := time.Now().Add(-1 * time.Hour)
	for _, base := range bases {
		entries, err := os.ReadDir(base)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !e.IsDir() || !strings.HasPrefix(e.Name(), "agent_deck_elev_exec_") {
				continue
			}
			cleanupOwnedHelperDir(filepath.Join(base, e.Name()), cutoff)
		}
	}
}

// resetFileACLToInheritParent 清除目标文件上的显式 ACE 并恢复纯净继承父目录（如 Program Files）的受保护 ACL，
// 避免提权移动/替换将普通用户可写权限带入受保护安装目录。
func resetFileACLToInheritParent(dstPath string) error {
	var aclBuf [8]byte
	const aclRevision = 2
	initACL := syscall.NewLazyDLL("advapi32.dll").NewProc("InitializeAcl")
	r, _, callErr := initACL.Call(uintptr(unsafe.Pointer(&aclBuf[0])), uintptr(len(aclBuf)), uintptr(aclRevision))
	if r == 0 {
		if callErr != nil && callErr != syscall.Errno(0) {
			return callErr
		}
		return errors.New("InitializeAcl failed")
	}
	emptyACL := (*windows.ACL)(unsafe.Pointer(&aclBuf[0]))
	return windows.SetNamedSecurityInfo(
		dstPath,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.UNPROTECTED_DACL_SECURITY_INFORMATION,
		nil,
		nil,
		emptyACL,
		nil,
	)
}

func isCurrentProcessElevated() bool {
	return windows.GetCurrentProcessToken().IsElevated()
}

func pollProcessExit(pid int, wait time.Duration) (exited bool, exitCode uint32) {
	if pid <= 0 {
		return true, 0
	}
	h, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
			return true, 0
		}
		return false, 0
	}
	defer windows.CloseHandle(h)
	ms := uint32(max(int64(1), wait.Milliseconds()))
	state, err := windows.WaitForSingleObject(h, ms)
	if err != nil || state == windows.WAIT_OBJECT_0 {
		var code uint32
		_ = windows.GetExitCodeProcess(h, &code)
		return true, code
	}
	return false, 0
}

// waitProcessExit 严格等待目标进程退出；仅在明确确认进程已终止时返回 true，超时或失败一律返回 false。
func waitProcessExit(pid int, maxWait time.Duration) bool {
	if pid <= 0 {
		return true
	}
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return errors.Is(err, windows.ERROR_INVALID_PARAMETER)
	}
	defer windows.CloseHandle(h)
	ms := uint32(max(int64(100), maxWait.Milliseconds()))
	state, err := windows.WaitForSingleObject(h, ms)
	return err == nil && state == windows.WAIT_OBJECT_0
}

const agentDeckUninstallRegKey = `Software\Microsoft\Windows\CurrentVersion\Uninstall\AgentDeck`

// RefreshUninstallVersion 当当前程序目录与 HKCU 卸载项中的 InstallLocation 一致时，同步更新 DisplayVersion（如 v5 -> v6），
// 使标准安装版走纯 Go 热替换后在 Windows「设置 -> 应用」中也能正确显示最新版本号；便携版不受影响。
func RefreshUninstallVersion(appDir, newVersion string) error {
	ver := strings.TrimPrefix(strings.TrimSpace(newVersion), "v")
	if ver == "" || strings.TrimSpace(appDir) == "" {
		return nil
	}
	keyPath, err := syscall.UTF16PtrFromString(agentDeckUninstallRegKey)
	if err != nil {
		return nil
	}
	var key syscall.Handle
	if err := syscall.RegOpenKeyEx(syscall.HKEY_CURRENT_USER, keyPath, 0, syscall.KEY_QUERY_VALUE|syscall.KEY_SET_VALUE, &key); err != nil {
		if err == syscall.ERROR_FILE_NOT_FOUND {
			return nil
		}
		return err
	}
	defer syscall.RegCloseKey(key)

	installLoc, ok := readRegString(key, "InstallLocation")
	if !ok || !sameDirectoryPath(installLoc, appDir) {
		return nil
	}
	display := "v" + ver
	if old, ok := readRegString(key, "DisplayVersion"); ok && old == display {
		return nil
	}
	if err := writeRegString(key, "DisplayVersion", display); err != nil {
		return err
	}
	_ = writeRegString(key, "DisplayName", "AgentDeck "+display)
	return nil
}

func sameDirectoryPath(a, b string) bool {
	ca := filepath.Clean(strings.Trim(strings.TrimSpace(a), `"`))
	cb := filepath.Clean(strings.Trim(strings.TrimSpace(b), `"`))
	if ca == "" || cb == "" {
		return false
	}
	if strings.EqualFold(ca, cb) {
		return true
	}
	fiA, errA := os.Stat(ca)
	fiB, errB := os.Stat(cb)
	return errA == nil && errB == nil && os.SameFile(fiA, fiB)
}

func readRegString(key syscall.Handle, name string) (string, bool) {
	n, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return "", false
	}
	var typ, size uint32
	if syscall.RegQueryValueEx(key, n, nil, &typ, nil, &size) != nil || typ != syscall.REG_SZ || size < 2 {
		return "", false
	}
	buf := make([]uint16, (size+1)/2)
	if syscall.RegQueryValueEx(key, n, nil, &typ, (*byte)(unsafe.Pointer(&buf[0])), &size) != nil || typ != syscall.REG_SZ {
		return "", false
	}
	return syscall.UTF16ToString(buf), true
}

func writeRegString(key syscall.Handle, name, val string) error {
	n, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return err
	}
	v, err := syscall.UTF16FromString(val)
	if err != nil {
		return err
	}
	proc := syscall.NewLazyDLL("advapi32.dll").NewProc("RegSetValueExW")
	r, _, _ := proc.Call(uintptr(key), uintptr(unsafe.Pointer(n)), 0, syscall.REG_SZ, uintptr(unsafe.Pointer(&v[0])), uintptr(len(v)*2))
	if r != 0 {
		return syscall.Errno(r)
	}
	return nil
}

// LaunchElevatedInPlaceApply 通过原生 Windows UAC (ShellExecute "runas") 提权拉起自身轻量助手进程：
// 仅传递原始归档路径 + 预期 SHA256 + Ed25519 签名 + 两阶段 Handoff 文件，由提权助手等待父进程 Commit 并完全退出后，
// 复制到管理员专属目录重新验签、自行解压/还原、按继承 ACL 原位替换并严格降权拉起新版 GUI。
func LaunchElevatedInPlaceApply(currentExe string, opts ElevatedApplyOptions) error {
	rawArgs, _ := json.Marshal(updateRestartArgs(opts.LaunchArgs, opts.DataDir))
	argsB64 := base64.RawURLEncoding.EncodeToString(rawArgs)
	cmdArgs := []string{
		"--updater-elevated-apply",
		"--archive", filepath.Clean(opts.ArchivePath),
		"--archive-kind", NormalizeAssetKind(opts.ArchiveKind),
		"--expected-sha256", normalizeSHA256(opts.ExpectedSHA256),
		"--signature", strings.TrimSpace(opts.SignatureB64),
		"--target", filepath.Clean(opts.TargetAppDir),
		"--from", strings.TrimPrefix(strings.TrimSpace(opts.FromVersion), "v"),
		"--to", strings.TrimPrefix(strings.TrimSpace(opts.ToVersion), "v"),
		"--data-dir", filepath.Clean(opts.DataDir),
		"--log", strings.TrimSpace(opts.LogPath),
		"--relaunch-exe", filepath.Clean(opts.RelaunchExe),
		"--relaunch-workdir", filepath.Clean(opts.RelaunchWorkDir),
		"--parent-pid", strconv.Itoa(opts.ParentPID),
		"--handoff-file", filepath.Clean(opts.HandoffFile),
		"--args-b64", argsB64,
	}
	return shellExecuteRunAs(currentExe, windows.ComposeCommandLine(cmdArgs), filepath.Dir(currentExe))
}

// LaunchElevatedInstallerWithRelaunch 当只读目录仅安装包可用时，通过 UAC 提权拉起轻量助手：
// 等待父进程 Commit 并退出 -> 复制到管理员私有目录重新校验 SHA256+签名 -> 执行 NSIS "/S /D=<targetAppDir>" -> 严格降权重启。
func LaunchElevatedInstallerWithRelaunch(currentExe string, opts ElevatedInstallerOptions) error {
	rawArgs, _ := json.Marshal(updateRestartArgs(opts.LaunchArgs, opts.DataDir))
	argsB64 := base64.RawURLEncoding.EncodeToString(rawArgs)
	cmdArgs := []string{
		"--updater-elevated-installer",
		"--installer", filepath.Clean(opts.InstallerPath),
		"--expected-sha256", normalizeSHA256(opts.ExpectedSHA256),
		"--signature", strings.TrimSpace(opts.SignatureB64),
		"--to", strings.TrimPrefix(strings.TrimSpace(opts.ToVersion), "v"),
		"--target", filepath.Clean(opts.TargetAppDir),
		"--log", strings.TrimSpace(opts.LogPath),
		"--relaunch-exe", filepath.Clean(opts.RelaunchExe),
		"--relaunch-workdir", filepath.Clean(opts.RelaunchWorkDir),
		"--parent-pid", strconv.Itoa(opts.ParentPID),
		"--handoff-file", filepath.Clean(opts.HandoffFile),
		"--args-b64", argsB64,
	}
	return shellExecuteRunAs(currentExe, windows.ComposeCommandLine(cmdArgs), filepath.Dir(currentExe))
}

func launchElevatedRollback(exe string, args []string) error {
	return shellExecuteRunAs(exe, windows.ComposeCommandLine(args), filepath.Dir(exe))
}

func shellExecuteRunAs(filePath, paramsLine, workDir string) error {
	verb, err := windows.UTF16PtrFromString("runas")
	if err != nil {
		return err
	}
	file, err := windows.UTF16PtrFromString(filePath)
	if err != nil {
		return err
	}
	params, err := windows.UTF16PtrFromString(paramsLine)
	if err != nil {
		return err
	}
	dir, err := windows.UTF16PtrFromString(workDir)
	if err != nil {
		return err
	}
	return windows.ShellExecute(0, verb, file, params, dir, windows.SW_HIDE)
}

// BuildNSISSilentDirCommandLine 构造严格符合 NSIS 规范的静默指定目录安装命令行：
// /D= 必须作为最后一个参数且路径不加双引号（即便含空格）。
func BuildNSISSilentDirCommandLine(installerPath, targetAppDir string) string {
	cleanInst := filepath.Clean(strings.TrimSpace(installerPath))
	cleanDir := filepath.Clean(strings.TrimSpace(targetAppDir))
	return fmt.Sprintf(`"%s" /S /D=%s`, cleanInst, cleanDir)
}

func runSilentNSISInstallerToDir(installerPath, targetAppDir string) error {
	cmd := exec.Command(installerPath)
	cmd.Dir = filepath.Dir(installerPath)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CmdLine:       BuildNSISSilentDirCommandLine(installerPath, targetAppDir),
		CreationFlags: windows.CREATE_NO_WINDOW,
	}
	return cmd.Run()
}

var (
	// ErrDeElevationFailed 表示当前处于管理员提权上下文且无法获取非提权桌面令牌，因此拒绝以管理员权限拉起 GUI。
	ErrDeElevationFailed          = errors.New("refusing to launch GUI under elevated administrator privileges because de-elevation failed")
	isProcessElevatedFn           = isCurrentProcessElevated
	launchWithDesktopShellTokenFn = tryLaunchWithDesktopShellToken
)

// relaunchGUIPID 启动原位新版/旧版 GUI：
//   - 当 mustDeElevate == false（未发生 UAC 提权的同权重启）：沿用调用方当前令牌与环境启动；
//   - 当 mustDeElevate == true（UAC 提权助手或其派生的提权看门狗）：若当前处于管理员提权态，
//     仅允许通过非提权桌面 Shell (explorer.exe) 令牌降权拉起；
//     严格区分「无法降权（ErrDeElevationFailed）」与「新版可执行文件本身无法启动（普通 launch error）」，
//     确保前者拒绝启动管理员 GUI，后者立即触发自动回滚恢复旧版！
func relaunchGUIPID(exePath, workDir string, launchArgs []string, mustDeElevate bool) (int, error) {
	if !mustDeElevate || !isProcessElevatedFn() {
		return relaunchWithExactArgsPID(exePath, workDir, launchArgs)
	}
	return launchWithDesktopShellTokenFn(exePath, workDir, launchArgs)
}

// createUserEnvironmentBlock 为目标非提权用户令牌构造纯净的用户环境变量块（bInherit=FALSE），
// 防止跨账户 UAC 提权助手通过 CreateProcessWithTokenW 或 CreateProcessAsUser 将管理员的
// APPDATA / LOCALAPPDATA / USERPROFILE 泄露给普通用户桌面 GUI。
func testCreateCurrentUserEnvBlock() (*uint16, func(), error) {
	return createUserEnvironmentBlock(windows.GetCurrentProcessToken())
}

func createUserEnvironmentBlock(tok windows.Token) (*uint16, func(), error) {
	userenv := syscall.NewLazyDLL("userenv.dll")
	createEnv := userenv.NewProc("CreateEnvironmentBlock")
	destroyEnv := userenv.NewProc("DestroyEnvironmentBlock")
	var block *uint16
	r, _, callErr := createEnv.Call(uintptr(unsafe.Pointer(&block)), uintptr(tok), 0)
	if r == 0 || block == nil {
		if callErr != nil && callErr != syscall.Errno(0) {
			return nil, nil, callErr
		}
		return nil, nil, errors.New("CreateEnvironmentBlock failed")
	}
	return block, func() {
		_, _, _ = destroyEnv.Call(uintptr(unsafe.Pointer(block)))
	}, nil
}

func tryLaunchWithDesktopShellToken(exePath, workDir string, launchArgs []string) (int, error) {
	// 先核验目标可执行文件存在且可读，避免文件被杀软隔离/缺失时误报成降权失败而跳过回滚
	if _, err := os.Stat(exePath); err != nil {
		return 0, fmt.Errorf("target executable unavailable: %w", err)
	}

	user32 := syscall.NewLazyDLL("user32.dll")
	advapi32 := syscall.NewLazyDLL("advapi32.dll")
	getShellWindow := user32.NewProc("GetShellWindow")
	getWindowThreadProcID := user32.NewProc("GetWindowThreadProcessId")
	createProcWithToken := advapi32.NewProc("CreateProcessWithTokenW")

	shellHwnd, _, _ := getShellWindow.Call()
	if shellHwnd == 0 {
		return 0, fmt.Errorf("%w: desktop shell window unavailable", ErrDeElevationFailed)
	}
	var shellPID uint32
	_, _, _ = getWindowThreadProcID.Call(shellHwnd, uintptr(unsafe.Pointer(&shellPID)))
	if shellPID == 0 {
		return 0, fmt.Errorf("%w: desktop shell PID unavailable", ErrDeElevationFailed)
	}
	shellProc, err := windows.OpenProcess(windows.PROCESS_QUERY_INFORMATION, false, shellPID)
	if err != nil {
		return 0, fmt.Errorf("%w: open shell process: %v", ErrDeElevationFailed, err)
	}
	defer windows.CloseHandle(shellProc)

	var shellToken windows.Token
	if err := windows.OpenProcessToken(shellProc, windows.TOKEN_DUPLICATE|windows.TOKEN_QUERY, &shellToken); err != nil {
		return 0, fmt.Errorf("%w: open shell token: %v", ErrDeElevationFailed, err)
	}
	defer shellToken.Close()

	var primaryToken windows.Token
	const tokenRights = windows.TOKEN_QUERY | windows.TOKEN_ASSIGN_PRIMARY | windows.TOKEN_DUPLICATE | windows.TOKEN_ADJUST_DEFAULT | windows.TOKEN_ADJUST_SESSIONID
	if err := windows.DuplicateTokenEx(shellToken, tokenRights, nil, windows.SecurityImpersonation, windows.TokenPrimary, &primaryToken); err != nil {
		return 0, fmt.Errorf("%w: duplicate shell token: %v", ErrDeElevationFailed, err)
	}
	defer primaryToken.Close()

	// 防御性核查：确保复制出来的桌面 Shell 令牌确实是非提权普通令牌
	if primaryToken.IsElevated() {
		return 0, fmt.Errorf("%w: desktop shell token is elevated", ErrDeElevationFailed)
	}

	// 严格为目标普通用户令牌构建独立环境块（不继承提权管理员的 APPDATA / LOCALAPPDATA / USERPROFILE）
	envBlock, freeEnv, envErr := createUserEnvironmentBlock(primaryToken)
	if envErr != nil {
		return 0, fmt.Errorf("%w: create target user environment block: %v", ErrDeElevationFailed, envErr)
	}
	defer freeEnv()

	args := append([]string{exePath}, launchArgs...)
	hasWait := false
	for _, a := range args[1:] {
		if a == "--relaunch-wait" || a == "-relaunch-wait" {
			hasWait = true
			break
		}
	}
	if !hasWait {
		args = append(args, "--relaunch-wait")
	}
	cmdLine, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(args))
	if err != nil {
		return 0, err
	}
	exePtr, err := windows.UTF16PtrFromString(exePath)
	if err != nil {
		return 0, err
	}
	if strings.TrimSpace(workDir) == "" {
		workDir = filepath.Dir(exePath)
	}
	dirPtr, err := windows.UTF16PtrFromString(workDir)
	if err != nil {
		return 0, err
	}

	const createFlags = windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_UNICODE_ENVIRONMENT

	// 方案 A：CreateProcessWithTokenW（携带目标用户独立 Unicode 环境块）
	var si windows.StartupInfo
	si.Cb = uint32(unsafe.Sizeof(si))
	var pi windows.ProcessInformation
	const logonWithProfile = 0x00000001
	ok, _, tokenCallErr := createProcWithToken.Call(
		uintptr(primaryToken),
		logonWithProfile,
		uintptr(unsafe.Pointer(exePtr)),
		uintptr(unsafe.Pointer(cmdLine)),
		uintptr(createFlags),
		uintptr(unsafe.Pointer(envBlock)),
		uintptr(unsafe.Pointer(dirPtr)),
		uintptr(unsafe.Pointer(&si)),
		uintptr(unsafe.Pointer(&pi)),
	)
	if ok != 0 {
		_ = windows.CloseHandle(pi.Thread)
		_ = windows.CloseHandle(pi.Process)
		return int(pi.ProcessId), nil
	}

	// 方案 B：CreateProcessAsUserW（同样严格携带目标用户独立 Unicode 环境块，绝不传 nil 继承管理员环境）
	var si2 windows.StartupInfo
	si2.Cb = uint32(unsafe.Sizeof(si2))
	var pi2 windows.ProcessInformation
	asUserErr := windows.CreateProcessAsUser(
		primaryToken,
		exePtr,
		cmdLine,
		nil,
		nil,
		false,
		createFlags,
		envBlock,
		dirPtr,
		&si2,
		&pi2,
	)
	if asUserErr == nil {
		_ = windows.CloseHandle(pi2.Thread)
		_ = windows.CloseHandle(pi2.Process)
		return int(pi2.ProcessId), nil
	}

	// 仅当明确为缺少提权令牌特权（ERROR_PRIVILEGE_NOT_HELD）时归类为降权失败；
	// 其他可执行文件错误（损坏 PE、被杀软隔离、缺失文件等）按真实启动失败返回，让调用方立即回滚旧版！
	if errors.Is(tokenCallErr, windows.ERROR_PRIVILEGE_NOT_HELD) && errors.Is(asUserErr, windows.ERROR_PRIVILEGE_NOT_HELD) {
		return 0, fmt.Errorf("%w: token launch privilege unavailable (%v)", ErrDeElevationFailed, tokenCallErr)
	}
	if tokenCallErr != nil && tokenCallErr != syscall.Errno(0) {
		return 0, fmt.Errorf("launch target with user token failed: %w (fallback: %v)", tokenCallErr, asUserErr)
	}
	return 0, fmt.Errorf("launch target with user token failed: %w", asUserErr)
}
