//go:build windows

package winelev

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	shell32ElevDLL                  = windows.NewLazySystemDLL("shell32.dll")
	kernel32ElevDLL                 = windows.NewLazySystemDLL("kernel32.dll")
	procShellExecuteExW             = shell32ElevDLL.NewProc("ShellExecuteExW")
	procGetNamedPipeServerProcessId = kernel32ElevDLL.NewProc("GetNamedPipeServerProcessId")
	procOpenEventW                  = kernel32ElevDLL.NewProc("OpenEventW")
)

const (
	seeMaskNoCloseProc  = 0x00000040
	swHide              = 0
	errCancelledWindows = 1223
)

type shellExecuteInfoW struct {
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

// IsElevated 判断当前进程令牌是否已具备 Windows 管理员权限。
func IsElevated() bool {
	return windows.GetCurrentProcessToken().IsElevated()
}

// HandleInternal 在 main() GUI 初始化前截获并执行提权子进程白名单任务。
func HandleInternal(args []string) (bool, int) {
	if len(args) == 0 || (args[0] != InternalFlag && !strings.HasPrefix(args[0], InternalFlag+"=")) {
		return false, 0
	}
	if args[0] != InternalFlag || len(args) != 4 || !IsElevated() {
		return true, 1
	}
	pid, err := strconv.ParseUint(args[2], 10, 32)
	if err != nil || pid == 0 {
		return true, 1
	}
	if err := serveElevatedPipe(args[1], uint32(pid), args[3]); err != nil {
		return true, 1
	}
	return true, 0
}

func cancelEventNameForPipe(pipeName string) string {
	const prefix = `\\.\pipe\agent_deck_elev_`
	if !strings.HasPrefix(pipeName, prefix) {
		return ""
	}
	nonce := strings.TrimPrefix(pipeName, prefix)
	if nonce == "" {
		return ""
	}
	return `Local\agent_deck_elev_cancel_` + nonce
}

func newRestrictedSecurityAttributes() (*windows.SecurityAttributes, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;GA;;;SY)(A;;GA;;;BA)(A;;GA;;;" + user.User.Sid.String() + ")")
	if err != nil {
		return nil, err
	}
	return &windows.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		SecurityDescriptor: sd,
	}, nil
}

func newRestrictedPipe() (windows.Handle, windows.Handle, string, error) {
	var nonce [24]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return 0, 0, "", err
	}
	name := `\\.\pipe\agent_deck_elev_` + hex.EncodeToString(nonce[:])
	sa, err := newRestrictedSecurityAttributes()
	if err != nil {
		return 0, 0, "", err
	}
	ptr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return 0, 0, "", err
	}
	h, err := windows.CreateNamedPipe(
		ptr,
		windows.PIPE_ACCESS_DUPLEX|windows.FILE_FLAG_OVERLAPPED|windows.FILE_FLAG_FIRST_PIPE_INSTANCE,
		windows.PIPE_TYPE_BYTE|windows.PIPE_READMODE_BYTE|windows.PIPE_WAIT|windows.PIPE_REJECT_REMOTE_CLIENTS,
		1,
		65536,
		65536,
		0,
		sa,
	)
	if err != nil {
		return 0, 0, "", err
	}
	evPtr, err := windows.UTF16PtrFromString(cancelEventNameForPipe(name))
	if err != nil {
		_ = windows.CloseHandle(h)
		return 0, 0, "", err
	}
	cancelEv, err := windows.CreateEvent(sa, 1, 0, evPtr)
	if err != nil {
		_ = windows.CloseHandle(h)
		return 0, 0, "", err
	}
	return h, cancelEv, name, nil
}

func openCancelEvent(name string) windows.Handle {
	if name == "" {
		return 0
	}
	u16, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return 0
	}
	h, _, _ := procOpenEventW.Call(uintptr(windows.SYNCHRONIZE), 0, uintptr(unsafe.Pointer(u16)))
	return windows.Handle(h)
}

// awaitOverlappedEvent 以纯事件驱动 WaitForMultipleObjects(INFINITE) 等待异步 I/O，严禁短间隔轮询。
func awaitOverlappedEvent(ctx context.Context, h windows.Handle, ov *windows.Overlapped, initial error, done *uint32) error {
	if initial == nil {
		return nil
	}
	if initial != windows.ERROR_IO_PENDING {
		return initial
	}
	cancelEv, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		_ = windows.CancelIoEx(h, ov)
		_ = windows.GetOverlappedResult(h, ov, done, true)
		return err
	}
	defer windows.CloseHandle(cancelEv)

	stopWatch := make(chan struct{})
	watchDone := make(chan struct{})
	defer func() { close(stopWatch); <-watchDone }()
	go func() {
		defer close(watchDone)
		select {
		case <-ctx.Done():
			_ = windows.SetEvent(cancelEv)
		case <-stopWatch:
		}
	}()

	handles := []windows.Handle{ov.HEvent, cancelEv}
	status, werr := windows.WaitForMultipleObjects(handles, false, windows.INFINITE)
	if werr != nil {
		_ = windows.CancelIoEx(h, ov)
		_ = windows.GetOverlappedResult(h, ov, done, true)
		return werr
	}
	if status == windows.WAIT_OBJECT_0 {
		return windows.GetOverlappedResult(h, ov, done, false)
	}
	_ = windows.CancelIoEx(h, ov)
	_ = windows.GetOverlappedResult(h, ov, done, true)
	if cerr := ctx.Err(); cerr != nil {
		return cerr
	}
	return context.Canceled
}

func transferPipe(ctx context.Context, h windows.Handle, data []byte, write bool) error {
	ev, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(ev)

	for len(data) > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		_ = windows.ResetEvent(ev)
		ov := windows.Overlapped{HEvent: ev}
		var done uint32
		part := data[:min(len(data), 32768)]
		if write {
			err = windows.WriteFile(h, part, &done, &ov)
		} else {
			err = windows.ReadFile(h, part, &done, &ov)
		}
		if err = awaitOverlappedEvent(ctx, h, &ov, err, &done); err != nil {
			return err
		}
		if done == 0 {
			return io.ErrUnexpectedEOF
		}
		data = data[done:]
	}
	return nil
}

func writeFrame(ctx context.Context, h windows.Handle, body []byte) error {
	if len(body) > maxFrameBytes {
		return fmt.Errorf("elevated payload exceeds frame limit (%d bytes)", len(body))
	}
	var hdr [4]byte
	binary.LittleEndian.PutUint32(hdr[:], uint32(len(body)))
	if err := transferPipe(ctx, h, hdr[:], true); err != nil {
		return err
	}
	return transferPipe(ctx, h, body, true)
}

func readFrame(ctx context.Context, h windows.Handle) ([]byte, error) {
	var hdr [4]byte
	if err := transferPipe(ctx, h, hdr[:], false); err != nil {
		return nil, err
	}
	n := binary.LittleEndian.Uint32(hdr[:])
	if n == 0 || n > maxFrameBytes {
		return nil, fmt.Errorf("invalid elevated frame length: %d", n)
	}
	buf := make([]byte, n)
	if err := transferPipe(ctx, h, buf, false); err != nil {
		return nil, err
	}
	return buf, nil
}

func connectPipe(ctx context.Context, h windows.Handle) error {
	ev, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(ev)

	ov := windows.Overlapped{HEvent: ev}
	err = windows.ConnectNamedPipe(h, &ov)
	if err == windows.ERROR_PIPE_CONNECTED {
		return nil
	}
	var done uint32
	return awaitOverlappedEvent(ctx, h, &ov, err, &done)
}

func executeElevated(ctx context.Context, req Request) (Response, error) {
	return executeElevatedWithLauncher(ctx, req, launchRunAs)
}

func executeElevatedWithLauncher(ctx context.Context, req Request, launch func(string, string) (windows.Handle, error)) (Response, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	timeout := 3 * time.Minute
	if req.TimeoutMS > 0 {
		timeout = time.Duration(req.TimeoutMS) * time.Millisecond
	} else {
		req.TimeoutMS = timeout.Milliseconds()
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := runCtx.Err(); err != nil {
		return Response{}, err
	}

	reqBytes, err := json.Marshal(req)
	if err != nil {
		return Response{}, err
	}
	sum := sha256.Sum256(reqBytes)
	digest := hex.EncodeToString(sum[:])

	pipeHandle, cancelEv, pipeName, err := newRestrictedPipe()
	if err != nil {
		return Response{}, fmt.Errorf("create restricted elevation pipe: %w", err)
	}
	defer windows.CloseHandle(pipeHandle)
	defer windows.CloseHandle(cancelEv)
	monitorStop, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return Response{}, err
	}
	defer windows.CloseHandle(monitorStop)

	exePath, err := os.Executable()
	if err != nil {
		return Response{}, err
	}
	params := fmt.Sprintf(`%s "%s" %d %s`, InternalFlag, pipeName, os.Getpid(), digest)
	procHandle, err := launch(exePath, params)
	if err != nil {
		return Response{}, err
	}
	if procHandle == 0 {
		return Response{}, errors.New("elevated helper did not return a process handle")
	}
	defer windows.CloseHandle(procHandle)

	connCtx, connCancel := context.WithTimeout(runCtx, 25*time.Second)
	defer connCancel()
	monitorDone := make(chan struct{})
	go func() {
		defer close(monitorDone)
		status, err := windows.WaitForMultipleObjects([]windows.Handle{procHandle, monitorStop}, false, windows.INFINITE)
		if err != nil || status == windows.WAIT_OBJECT_0 {
			connCancel()
		}
	}()
	defer func() { _ = windows.SetEvent(monitorStop); <-monitorDone }()

	// 父进程取消或超时时立即触发受限命名取消事件，通知提权子进程中止任务并回收其 Job Object 子进程树
	watchStop := make(chan struct{})
	watchDone := make(chan struct{})
	defer func() { close(watchStop); <-watchDone }()
	go func() {
		defer close(watchDone)
		select {
		case <-runCtx.Done():
			_ = windows.SetEvent(cancelEv)
			_ = windows.DisconnectNamedPipe(pipeHandle)
		case <-watchStop:
		}
	}()

	if err := connectPipe(connCtx, pipeHandle); err != nil {
		cause := fmt.Errorf("elevated helper did not connect: %w", err)
		if runCtx.Err() != nil {
			cause = runCtx.Err()
		}
		return Response{}, errors.Join(cause, finishElevatedProcess(procHandle, cancelEv, true))
	}
	if err := writeFrame(runCtx, pipeHandle, reqBytes); err != nil {
		if runCtx.Err() != nil {
			err = runCtx.Err()
		}
		return Response{}, errors.Join(fmt.Errorf("send elevated request: %w", err), finishElevatedProcess(procHandle, cancelEv, true))
	}
	respBytes, err := readFrame(runCtx, pipeHandle)
	if err != nil {
		if runCtx.Err() != nil {
			err = runCtx.Err()
		}
		return Response{}, errors.Join(fmt.Errorf("read elevated response: %w", err), finishElevatedProcess(procHandle, cancelEv, true))
	}
	if err := finishElevatedProcess(procHandle, cancelEv, false); err != nil {
		return Response{}, err
	}
	var resp Response
	if err := json.Unmarshal(respBytes, &resp); err != nil {
		return Response{}, fmt.Errorf("decode elevated response: %w", err)
	}
	if !resp.OK {
		return resp, errors.New(resp.Error)
	}
	return resp, nil
}

func finishElevatedProcess(process, cancelEvent windows.Handle, abort bool) error {
	if abort {
		_ = windows.SetEvent(cancelEvent)
	}
	status, err := windows.WaitForSingleObject(process, 3000)
	if err != nil {
		return fmt.Errorf("wait for elevated helper: %w", err)
	}
	if status == windows.WAIT_OBJECT_0 {
		return nil
	}
	// 子进程可能尚未建立取消监听；只终止本次启动的句柄，关闭其 Job 时同步触发子树回收。
	_ = windows.SetEvent(cancelEvent)
	terminateErr := windows.TerminateProcess(process, 1)
	status, waitErr := windows.WaitForSingleObject(process, 5000)
	if waitErr == nil && status == windows.WAIT_OBJECT_0 {
		return nil
	}
	return errors.Join(errors.New("elevated helper exit could not be confirmed"), terminateErr, waitErr)
}

func launchRunAs(exePath, params string) (windows.Handle, error) {
	verbPtr, _ := windows.UTF16PtrFromString("runas")
	filePtr, err := windows.UTF16PtrFromString(exePath)
	if err != nil {
		return 0, err
	}
	paramPtr, err := windows.UTF16PtrFromString(params)
	if err != nil {
		return 0, err
	}
	sei := shellExecuteInfoW{
		cbSize:       uint32(unsafe.Sizeof(shellExecuteInfoW{})),
		fMask:        seeMaskNoCloseProc,
		lpVerb:       verbPtr,
		lpFile:       filePtr,
		lpParameters: paramPtr,
		nShow:        swHide,
	}
	ok, _, callErr := procShellExecuteExW.Call(uintptr(unsafe.Pointer(&sei)))
	if ok == 0 {
		if errors.Is(callErr, windows.Errno(errCancelledWindows)) {
			return 0, ErrUserCancelled
		}
		return 0, callErr
	}
	return sei.hProcess, nil
}

// attachKillOnCloseJob 将当前提权工作进程挂载到 KILL_ON_JOB_CLOSE Job Object，
// 确保异常退出或超时时自动回收其派生的 pnputil/dism/expand 子进程树。
func attachKillOnCloseJob() windows.Handle {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{
		BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{
			LimitFlags: windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE,
		},
	}
	_, err = windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	)
	if err != nil {
		_ = windows.CloseHandle(job)
		return 0
	}
	if err := windows.AssignProcessToJobObject(job, windows.CurrentProcess()); err != nil {
		_ = windows.CloseHandle(job)
		return 0
	}
	return job
}

func serveElevatedPipe(pipeName string, expectedParentPID uint32, expectedDigest string) error {
	if !strings.HasPrefix(pipeName, `\\.\pipe\agent_deck_elev_`) {
		return errors.New("invalid pipe prefix")
	}
	job := attachKillOnCloseJob()
	if job == 0 {
		return errors.New("cannot supervise elevated worker process tree")
	}
	defer windows.CloseHandle(job)

	// 打开父进程 SYNCHRONIZE 句柄与受限命名取消事件：
	// 一旦父进程退出或用户取消，事件驱动唤醒并立即取消 execCtx，超时未退出则终止整个 Job Object 子进程树。
	parentProc, perr := windows.OpenProcess(windows.SYNCHRONIZE, false, expectedParentPID)
	if perr != nil {
		return fmt.Errorf("parent process %d unavailable: %w", expectedParentPID, perr)
	}
	defer windows.CloseHandle(parentProc)

	cancelEv := openCancelEvent(cancelEventNameForPipe(pipeName))
	if cancelEv == 0 {
		return errors.New("elevated cancellation event unavailable")
	}
	defer windows.CloseHandle(cancelEv)
	doneEv, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(doneEv)

	execCtx, execCancel := context.WithCancel(context.Background())
	defer execCancel()

	aborted := make(chan struct{})
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		handles := []windows.Handle{doneEv, parentProc}
		if cancelEv != 0 {
			handles = append(handles, cancelEv)
		}
		status, werr := windows.WaitForMultipleObjects(handles, false, windows.INFINITE)
		if werr == nil && status == windows.WAIT_OBJECT_0 {
			return
		}
		// 父进程退出或父端主动取消：立即取消工作上下文并给 2s 优雅清理窗口，否则硬回收整个 Job Object 子进程树
		execCancel()
		close(aborted)
		waitRes, _ := windows.WaitForSingleObject(doneEv, 2000)
		if waitRes != windows.WAIT_OBJECT_0 {
			if job != 0 {
				_ = windows.TerminateJobObject(job, 1)
			}
			os.Exit(1)
		}
	}()

	defer func() { _ = windows.SetEvent(doneEv); <-watchDone }()

	ptr, err := windows.UTF16PtrFromString(pipeName)
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(
		ptr,
		windows.GENERIC_READ|windows.GENERIC_WRITE,
		0,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_OVERLAPPED,
		0,
	)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)

	var serverPID uint32
	if r, _, _ := procGetNamedPipeServerProcessId.Call(uintptr(h), uintptr(unsafe.Pointer(&serverPID))); r == 0 || serverPID != expectedParentPID {
		return ErrInvalidParentPID
	}

	ioCtx, ioCancel := context.WithTimeout(execCtx, 20*time.Second)
	reqBytes, err := readFrame(ioCtx, h)
	ioCancel()
	if err != nil {
		return err
	}

	sum := sha256.Sum256(reqBytes)
	if !strings.EqualFold(hex.EncodeToString(sum[:]), strings.TrimSpace(expectedDigest)) {
		return ErrInvalidDigest
	}

	var req Request
	if err := json.Unmarshal(reqBytes, &req); err != nil {
		return err
	}
	timeout := 3 * time.Minute
	if req.TimeoutMS > 0 {
		timeout = time.Duration(req.TimeoutMS) * time.Millisecond
	}

	requestCtx, requestCancel := context.WithTimeout(execCtx, timeout)
	defer requestCancel()
	resp := DispatchLocal(requestCtx, req)

	select {
	case <-aborted:
		return context.Canceled
	default:
	}

	respBytes, err := json.Marshal(resp)
	if err != nil {
		return err
	}
	sendCtx, sendCancel := context.WithTimeout(execCtx, 15*time.Second)
	defer sendCancel()
	return writeFrame(sendCtx, h, respBytes)
}
