//go:build windows

package disklens

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// ErrUACCancelled 表示用户在 UAC 提权弹窗中选择了取消
var ErrUACCancelled = errors.New("user cancelled UAC elevation")

var (
	shell32DiskDLL       = windows.NewLazySystemDLL("shell32.dll")
	procShellExecuteExW  = shell32DiskDLL.NewProc("ShellExecuteExW")
	procCreateNamedPipeW = kernel32DiskDLL.NewProc("CreateNamedPipeW")
	procConnectNamedPipe = kernel32DiskDLL.NewProc("ConnectNamedPipe")
)

const (
	pipeAccessInbound        = 0x00000001
	fileFlagOverlapped       = 0x40000000
	pipeTypeByte             = 0x00000000
	pipeReadmodeByte         = 0x00000000
	pipeWait                 = 0x00000000
	pipeRejectRemoteClients  = 0x00000008
	errPipeConnected         = windows.Errno(535)
	errIOPending             = windows.Errno(997)
	errUACCancelledWin       = windows.Errno(1223)
	seeMaskNoCloseProcess    = 0x00000040
	swHideWindow             = 0
)

type shellExecuteInfoDisk struct {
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

// ScanNTFSMFTElevated 通过按需拉起独立提权 Helper 子进程（复用当前 exe --internal-mft-scan）直读 $MFT 并经 Named Pipe 高速流回结果；
// 若当前主进程已提权则直接在进程内零 IPC 执行。
func ScanNTFSMFTElevated(ctx context.Context, target ScanTarget, opts ScanOptions) (*ScanTree, error) {
	if IsProcessElevated() {
		return ScanNTFSMFT(ctx, target, opts)
	}
	exePath, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("resolve executable for elevated MFT scan: %w", err)
	}

	var rnd [16]byte
	_, _ = rand.Read(rnd[:])
	pipeName := `\\.\pipe\agent_deck_mft_` + hex.EncodeToString(rnd[:])

	// 明确授予 Administrators + SYSTEM + 当前用户访问权限，避免异账号 UAC 提权后连不上管道
	sd, err := windows.SecurityDescriptorFromString("D:(A;;GA;;;BA)(A;;GA;;;SY)(A;;GA;;;OW)")
	if err != nil {
		return nil, fmt.Errorf("build pipe security descriptor: %w", err)
	}
	sa := windows.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		SecurityDescriptor: sd,
	}

	pipePtr, err := windows.UTF16PtrFromString(pipeName)
	if err != nil {
		return nil, err
	}
	pipeH, _, callErr := procCreateNamedPipeW.Call(
		uintptr(unsafe.Pointer(pipePtr)),
		uintptr(pipeAccessInbound|fileFlagOverlapped),
		uintptr(pipeTypeByte|pipeReadmodeByte|pipeWait|pipeRejectRemoteClients),
		1,
		2*1024*1024,
		2*1024*1024,
		0,
		uintptr(unsafe.Pointer(&sa)),
	)
	pipeHandle := windows.Handle(pipeH)
	if pipeHandle == windows.InvalidHandle || pipeHandle == 0 {
		return nil, fmt.Errorf("CreateNamedPipeW: %w", callErr)
	}
	defer windows.CloseHandle(pipeHandle)

	connectEv, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(connectEv)

	var ov windows.Overlapped
	ov.HEvent = connectEv
	r, _, cerr := procConnectNamedPipe.Call(uintptr(pipeHandle), uintptr(unsafe.Pointer(&ov)))
	connected := false
	if r != 0 {
		connected = true
	} else if cerr == errPipeConnected {
		connected = true
	} else if cerr != errIOPending {
		return nil, fmt.Errorf("ConnectNamedPipe: %w", cerr)
	}

	// 通过 ShellExecuteExW("runas") 仅对一次性扫描 Helper 弹窗提权，主进程维持普通权限
	params := fmt.Sprintf(`--internal-mft-scan --mft-target "%s" --mft-pipe "%s"`, escapeWinArg(target.Path), pipeName)
	verbPtr, _ := windows.UTF16PtrFromString("runas")
	filePtr, _ := windows.UTF16PtrFromString(exePath)
	paramPtr, _ := windows.UTF16PtrFromString(params)

	sei := shellExecuteInfoDisk{
		cbSize:       uint32(unsafe.Sizeof(shellExecuteInfoDisk{})),
		fMask:        seeMaskNoCloseProcess,
		lpVerb:       verbPtr,
		lpFile:       filePtr,
		lpParameters: paramPtr,
		nShow:        swHideWindow,
	}
	okRun, _, runErr := procShellExecuteExW.Call(uintptr(unsafe.Pointer(&sei)))
	if okRun == 0 {
		if runErr == errUACCancelledWin {
			return nil, ErrUACCancelled
		}
		return nil, fmt.Errorf("launch elevated MFT helper: %w", runErr)
	}
	helperProc := sei.hProcess
	defer func() {
		if helperProc != 0 {
			// 确保子进程已退出（超时则干净结束），零残留进程
			ev, _ := windows.WaitForSingleObject(helperProc, 3000)
			if ev == uint32(windows.WAIT_TIMEOUT) {
				_ = windows.TerminateProcess(helperProc, 1)
			}
			_ = windows.CloseHandle(helperProc)
		}
	}()

	// 等待 Helper 连接管道，同时监听 Helper 意外提前退出或 ctx 取消，绝不死等
	if !connected {
		handles := []windows.Handle{connectEv}
		if helperProc != 0 {
			handles = append(handles, helperProc)
		}
		deadline := time.Now().Add(30 * time.Second)
		for !connected {
			if ctx.Err() != nil {
				_ = windows.CancelIoEx(pipeHandle, &ov)
				return nil, ctx.Err()
			}
			if time.Now().After(deadline) {
				_ = windows.CancelIoEx(pipeHandle, &ov)
				return nil, errors.New("timed out waiting for elevated MFT helper")
			}
			w, werr := windows.WaitForMultipleObjects(handles, false, 150)
			if werr != nil {
				continue
			}
			switch w {
			case windows.WAIT_OBJECT_0:
				connected = true
			case windows.WAIT_OBJECT_0 + 1:
				var exitCode uint32
				_ = windows.GetExitCodeProcess(helperProc, &exitCode)
				_ = windows.CancelIoEx(pipeHandle, &ov)
				return nil, fmt.Errorf("elevated MFT helper exited early (code %d)", exitCode)
			}
		}
	}

	// 用重叠 I/O 包装为 io.Reader 以便支持 ctx 实时取消（复用单个 Event 句柄）
	readEv, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(readEv)
	pipeReader := &overlappedPipeReader{
		ctx: ctx,
		h:   pipeHandle,
		ev:  readEv,
	}
	tree, _, _, bulkFinalized, err := readWireStreamEx(pipeReader, target, EngineMFT, opts.OnProgress)
	if err != nil {
		return nil, err
	}
	if !bulkFinalized {
		tree.Finalize()
	}
	return tree, nil
}

// RunInternalMFTScan 是 `--internal-mft-scan` 提权子进程的顶层入口（由 app/main.go 在初始化 UI 前直接分派）
func RunInternalMFTScan(targetPath, pipeName string) error {
	pipePtr, err := windows.UTF16PtrFromString(pipeName)
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(
		pipePtr,
		windows.GENERIC_WRITE,
		0,
		nil,
		windows.OPEN_EXISTING,
		0,
		0,
	)
	if err != nil {
		return fmt.Errorf("connect MFT IPC pipe: %w", err)
	}
	f := os.NewFile(uintptr(h), pipeName)
	defer f.Close()

	ww, err := NewWireWriter(f)
	if err != nil {
		return err
	}

	target := TargetForFolder(targetPath)
	if len(strings.TrimSpace(targetPath)) <= 3 {
		target.Kind = TargetDrive
	}

	start := time.Now()
	tree, serr := ScanNTFSMFT(context.Background(), target, ScanOptions{
		OnProgress: func(p ScanProgress) {
			_ = ww.WriteProgress(p.FilesScanned, p.DirsScanned, p.BytesScanned, p.Percent)
		},
	})
	if serr != nil {
		_ = ww.WriteError(serr.Error())
		return serr
	}

	if err := ww.WriteTreeBulk(tree); err != nil {
		return err
	}
	return ww.WriteDone(time.Since(start).Milliseconds())
}

type overlappedPipeReader struct {
	ctx context.Context
	h   windows.Handle
	ev  windows.Handle
}

func (r *overlappedPipeReader) Read(p []byte) (int, error) {
	if r.ctx.Err() != nil {
		return 0, r.ctx.Err()
	}
	_ = windows.ResetEvent(r.ev)
	var ov windows.Overlapped
	ov.HEvent = r.ev
	var done uint32
	err := windows.ReadFile(r.h, p, &done, &ov)
	if err == nil {
		return int(done), nil
	}
	if err == windows.ERROR_BROKEN_PIPE {
		return int(done), io.EOF
	}
	if err != windows.ERROR_IO_PENDING {
		return 0, err
	}
	for {
		if r.ctx.Err() != nil {
			_ = windows.CancelIoEx(r.h, &ov)
			return 0, r.ctx.Err()
		}
		w, _ := windows.WaitForSingleObject(r.ev, 100)
		if w == windows.WAIT_OBJECT_0 {
			if gerr := windows.GetOverlappedResult(r.h, &ov, &done, false); gerr != nil {
				if gerr == windows.ERROR_BROKEN_PIPE {
					return int(done), io.EOF
				}
				return int(done), gerr
			}
			return int(done), nil
		}
	}
}

func escapeWinArg(s string) string {
	s = strings.TrimSpace(s)
	// Windows CommandLineToArgvW 中末尾反斜杠紧贴双引号会被转义，因此 C:\ 需写成 C:\\
	if strings.HasSuffix(s, `\`) {
		s += `\`
	}
	return strings.ReplaceAll(s, `"`, `\"`)
}
