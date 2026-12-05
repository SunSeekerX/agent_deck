//go:build windows

package softwaremgr

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const softwareTaskFlag = "--internal-software-task"
const softwareRecycleFlag = "--internal-software-recycle"
const taskFrameLimit = 2 << 20

type elevatedTask struct {
	Operation  string
	Executable string
	Arguments  string
	Hidden     bool
	Paths      []string
	TimeoutMS  int64
}

type elevatedTaskResult struct {
	ExitCode  int
	Cancelled bool
	Error     string
}

// HandleInternal dispatches isolated privileged work before desktop initialization.
func HandleInternal(args []string) (bool, int) {
	if len(args) == 0 {
		return false, 0
	}
	switch args[0] {
	case softwareTaskFlag:
		if len(args) != 4 || !windows.GetCurrentProcessToken().IsElevated() {
			return true, 1
		}
		pid, err := strconv.ParseUint(args[2], 10, 32)
		if err != nil || pid == 0 {
			return true, 1
		}
		if err := serveElevatedTask(args[1], uint32(pid), args[3]); err != nil {
			return true, 1
		}
		return true, 0
	case softwareRecycleFlag:
		if len(args) != 2 || !windows.GetCurrentProcessToken().IsElevated() {
			return true, 1
		}
		raw, err := base64.RawURLEncoding.DecodeString(args[1])
		if err != nil || !safeRecyclePath(string(raw)) {
			return true, 1
		}
		if err := movePathToRecycleBin(string(raw)); err != nil {
			return true, 1
		}
		return true, 0
	}
	return false, 0
}

func safeRecyclePath(path string) bool {
	if !filepath.IsAbs(path) || IsProtectedFilePath(path) {
		return false
	}
	resolved, err := filepath.EvalSymlinks(path)
	return err == nil && !IsProtectedFilePath(resolved)
}

func newTaskPipe() (windows.Handle, string, error) {
	var nonce [24]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return 0, "", err
	}
	name := `\\.\pipe\agent_deck_software_` + hex.EncodeToString(nonce[:])
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return 0, "", err
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;GA;;;SY)(A;;GA;;;BA)(A;;GA;;;" + user.User.Sid.String() + ")")
	if err != nil {
		return 0, "", err
	}
	sa := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
	ptr, _ := windows.UTF16PtrFromString(name)
	h, err := windows.CreateNamedPipe(ptr, windows.PIPE_ACCESS_DUPLEX|windows.FILE_FLAG_OVERLAPPED|windows.FILE_FLAG_FIRST_PIPE_INSTANCE,
		windows.PIPE_TYPE_BYTE|windows.PIPE_READMODE_BYTE|windows.PIPE_WAIT|windows.PIPE_REJECT_REMOTE_CLIENTS, 1, 65536, 65536, 0, &sa)
	return h, name, err
}

func awaitPipeIO(ctx context.Context, h windows.Handle, ov *windows.Overlapped, initial error, done *uint32) error {
	if initial == nil {
		return nil
	}
	if initial != windows.ERROR_IO_PENDING {
		return initial
	}
	for {
		if err := ctx.Err(); err != nil {
			_ = windows.CancelIoEx(h, ov)
			// The buffer and OVERLAPPED remain alive until local pipe cancellation completes.
			_ = windows.GetOverlappedResult(h, ov, done, true)
			return err
		}
		status, err := windows.WaitForSingleObject(ov.HEvent, 25)
		if err != nil {
			_ = windows.CancelIoEx(h, ov)
			_ = windows.GetOverlappedResult(h, ov, done, true)
			return err
		}
		if status == windows.WAIT_OBJECT_0 {
			return windows.GetOverlappedResult(h, ov, done, false)
		}
	}
}

func transferTaskPipe(ctx context.Context, h windows.Handle, data []byte, write bool) error {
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
		if err = awaitPipeIO(ctx, h, &ov, err, &done); err != nil {
			return err
		}
		if done == 0 {
			return io.ErrUnexpectedEOF
		}
		data = data[done:]
	}
	return nil
}

func writeTaskFrame(ctx context.Context, h windows.Handle, raw []byte) error {
	if len(raw) == 0 || len(raw) > taskFrameLimit {
		return errors.New("invalid software task frame size")
	}
	var size [4]byte
	binary.LittleEndian.PutUint32(size[:], uint32(len(raw)))
	if err := transferTaskPipe(ctx, h, size[:], true); err != nil {
		return err
	}
	return transferTaskPipe(ctx, h, raw, true)
}

func readTaskFrame(ctx context.Context, h windows.Handle) ([]byte, error) {
	var size [4]byte
	if err := transferTaskPipe(ctx, h, size[:], false); err != nil {
		return nil, err
	}
	n := binary.LittleEndian.Uint32(size[:])
	if n == 0 || n > taskFrameLimit {
		return nil, errors.New("invalid software task frame size")
	}
	raw := make([]byte, n)
	return raw, transferTaskPipe(ctx, h, raw, false)
}

func launchSoftwareHelper(exe, args string) (windows.Handle, error) {
	verb, _ := windows.UTF16PtrFromString("runas")
	file, err := windows.UTF16PtrFromString(exe)
	if err != nil {
		return 0, err
	}
	params, err := windows.UTF16PtrFromString(args)
	if err != nil {
		return 0, err
	}
	sei := shellExecuteInfoSoftW{cbSize: uint32(unsafe.Sizeof(shellExecuteInfoSoftW{})), fMask: seeMaskNoCloseProcSoft | 0x100,
		lpVerb: verb, lpFile: file, lpParameters: params, nShow: swHideSoft}
	ok, _, callErr := procShellExecuteExSoftW.Call(uintptr(unsafe.Pointer(&sei)))
	if ok == 0 {
		return 0, callErr
	}
	if sei.hProcess == 0 {
		return 0, errors.New("elevated software helper returned no process handle")
	}
	return sei.hProcess, nil
}

func runElevatedTask(ctx context.Context, task elevatedTask) (result elevatedTaskResult, err error) {
	if err := ctx.Err(); err != nil {
		return result, err
	}
	exe, err := os.Executable()
	if err != nil {
		return result, err
	}
	limit := 15 * time.Minute
	if deadline, ok := ctx.Deadline(); ok {
		limit = min(limit, time.Until(deadline))
	}
	if limit <= 0 {
		return result, context.DeadlineExceeded
	}
	task.TimeoutMS = max(int64(1), limit.Milliseconds())
	raw, err := json.Marshal(task)
	if err != nil || len(raw) > taskFrameLimit {
		return result, errors.New("software task exceeds IPC limit")
	}
	digest := sha256.Sum256(raw)
	h, name, err := newTaskPipe()
	if err != nil {
		return result, err
	}
	defer windows.CloseHandle(h)
	ev, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return result, err
	}
	defer windows.CloseHandle(ev)
	ov := windows.Overlapped{HEvent: ev}
	connectErr := windows.ConnectNamedPipe(h, &ov)
	if connectErr == windows.ERROR_PIPE_CONNECTED {
		connectErr = nil
	}
	if connectErr != nil && connectErr != windows.ERROR_IO_PENDING {
		return result, connectErr
	}
	connected := false
	defer func() {
		if !connected && connectErr == windows.ERROR_IO_PENDING {
			_ = windows.CancelIoEx(h, &ov)
			var n uint32
			_ = windows.GetOverlappedResult(h, &ov, &n, true)
		}
	}()
	args := fmt.Sprintf("%s %s %d %x", softwareTaskFlag, name, os.Getpid(), digest)
	helper, err := launchSoftwareHelper(exe, args)
	if err != nil {
		return result, err
	}
	defer windows.CloseHandle(helper)
	// Closing the authenticated pipe cancels work inside the elevated process.
	defer func() {
		_ = windows.DisconnectNamedPipe(h)
		status, waitErr := windows.WaitForSingleObject(helper, 6000)
		if waitErr != nil {
			err = errors.Join(err, waitErr)
		}
		if status == uint32(windows.WAIT_TIMEOUT) {
			err = errors.Join(err, errors.New("elevated helper has not confirmed shutdown"))
		}
	}()
	connectCtx, cancelConnect := context.WithTimeout(ctx, 20*time.Second)
	var n uint32
	err = awaitPipeIO(connectCtx, h, &ov, connectErr, &n)
	cancelConnect()
	connected = true
	if err != nil {
		return result, err
	}
	var clientPID uint32
	if err := windows.GetNamedPipeClientProcessId(h, &clientPID); err != nil {
		return result, err
	}
	helperPID, err := windows.GetProcessId(helper)
	if err != nil || helperPID != clientPID {
		return result, errors.New("software helper pipe identity mismatch")
	}
	if err := writeTaskFrame(ctx, h, raw); err != nil {
		return result, err
	}
	// Keep a single reader alive across cancellation so partially received frames
	// cannot be mistaken for a new response header.
	responseCtx, cancelResponse := context.WithTimeout(context.Background(), limit+10*time.Second)
	defer cancelResponse()
	type response struct {
		raw []byte
		err error
	}
	replies := make(chan response, 1)
	go func() { b, e := readTaskFrame(responseCtx, h); replies <- response{b, e} }()
	var reply response
	select {
	case reply = <-replies:
	case <-ctx.Done():
		cancelCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		_ = transferTaskPipe(cancelCtx, h, []byte{1}, true)
		cancel()
		select {
		case reply = <-replies:
		case <-time.After(5 * time.Second):
			cancelResponse()
			reply = <-replies
		}
		if reply.err == nil {
			_ = json.Unmarshal(reply.raw, &result)
		}
		result.Cancelled = errors.Is(ctx.Err(), context.Canceled)
		return result, ctx.Err()
	}
	if reply.err != nil {
		return result, reply.err
	}
	if err := json.Unmarshal(reply.raw, &result); err != nil {
		return result, err
	}
	if result.Error != "" {
		return result, errors.New(result.Error)
	}
	return result, nil
}

func serveElevatedTask(pipeName string, parentPID uint32, digest string) error {
	if !strings.HasPrefix(pipeName, `\\.\pipe\agent_deck_software_`) || len(digest) != 64 {
		return errors.New("invalid helper arguments")
	}
	ptr, err := windows.UTF16PtrFromString(pipeName)
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(ptr, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OVERLAPPED|windows.SECURITY_SQOS_PRESENT|windows.SECURITY_IDENTIFICATION, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	var serverPID uint32
	if err := windows.GetNamedPipeServerProcessId(h, &serverPID); err != nil {
		return err
	}
	if serverPID != parentPID {
		return errors.New("software task parent mismatch")
	}
	parent, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, parentPID)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(parent)
	var path [32768]uint16
	n := uint32(len(path))
	if err := windows.QueryFullProcessImageName(parent, 0, &path[0], &n); err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil || !strings.EqualFold(filepath.Clean(self), filepath.Clean(windows.UTF16ToString(path[:n]))) {
		return errors.New("software task sender is not AgentDeck")
	}
	setupCtx, setupCancel := context.WithTimeout(context.Background(), 20*time.Second)
	raw, err := readTaskFrame(setupCtx, h)
	setupCancel()
	if err != nil {
		return err
	}
	sum := sha256.Sum256(raw)
	if hex.EncodeToString(sum[:]) != digest {
		return errors.New("software task content changed")
	}
	var task elevatedTask
	if err := json.Unmarshal(raw, &task); err != nil {
		return err
	}
	if task.TimeoutMS <= 0 || task.TimeoutMS > (15*time.Minute).Milliseconds() {
		return errors.New("invalid task deadline")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(task.TimeoutMS)*time.Millisecond)
	defer cancel()
	controlDone := make(chan struct{})
	go func() {
		defer close(controlDone)
		var stop [1]byte
		_ = transferTaskPipe(ctx, h, stop[:], false)
		cancel()
	}()
	result := executeElevatedTask(ctx, task)
	cancel()
	<-controlDone
	reply, _ := json.Marshal(result)
	writeCtx, writeCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer writeCancel()
	return writeTaskFrame(writeCtx, h, reply)
}

func executeElevatedTask(ctx context.Context, task elevatedTask) elevatedTaskResult {
	result := elevatedTaskResult{}
	var err error
	switch task.Operation {
	case "command":
		result.ExitCode, _, result.Cancelled, err = runCommandInJob(ctx, task.Executable, formatDisplayCommand(task.Executable, task.Arguments), task.Hidden)
	case "recycle":
		exe, e := os.Executable()
		if e != nil {
			err = e
			break
		}
		var failures []error
		for _, path := range task.Paths {
			if ctx.Err() != nil {
				failures = append(failures, ctx.Err())
				break
			}
			if !safeRecyclePath(path) {
				failures = append(failures, fmt.Errorf("unsafe recycle path: %s", path))
				continue
			}
			args := softwareRecycleFlag + " " + base64.RawURLEncoding.EncodeToString([]byte(path))
			code, _, _, runErr := runCommandInJob(ctx, exe, formatDisplayCommand(exe, args), true)
			if runErr != nil {
				failures = append(failures, runErr)
			} else if code != 0 {
				failures = append(failures, fmt.Errorf("recycle failed: %s", path))
			}
		}
		err = errors.Join(failures...)
	default:
		err = errors.New("unsupported software task")
	}
	if err != nil {
		result.Error = err.Error()
	}
	return result
}
