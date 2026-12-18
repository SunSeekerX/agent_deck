//go:build windows

package instance

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"
	"unsafe"

	"agent_deck/internal/kit/applog"
	"golang.org/x/sys/windows"
)

const launchLimit = 64 * 1024

// Acquire uses the physical directory identity and Windows user SID. Kernel
// objects disappear on process exit, including crashes; no lock file is created.
// waitForExit is used for an explicitly requested elevated relaunch.
func Acquire(ctx context.Context, dataDir string, launch Launch, waitForExit bool) (*Broker, bool, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, false, err
	}
	root, err := filepath.Abs(dataDir)
	if err != nil {
		return nil, false, err
	}
	dir, err := os.Open(root)
	if err != nil {
		return nil, false, err
	}
	var info windows.ByHandleFileInformation
	err = windows.GetFileInformationByHandle(windows.Handle(dir.Fd()), &info)
	_ = dir.Close()
	if err != nil {
		return nil, false, err
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
		return nil, false, errors.New("data root is not a directory")
	}
	identity := fmt.Sprintf("%s:%d:%d:%d", user.User.Sid.String(), info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow)
	digest := sha256.Sum256([]byte(identity))
	key := "agent_deck_" + hex.EncodeToString(digest[:20])
	mutexName, _ := windows.UTF16PtrFromString(`Local\` + key)
	pipeName, _ := windows.UTF16PtrFromString(`\\.\pipe\` + key)
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;GA;;;SY)(A;;GA;;;" + user.User.Sid.String() + ")")
	if err != nil {
		return nil, false, err
	}
	sa := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
	raw, err := json.Marshal(launch)
	if err != nil || len(raw) > launchLimit {
		return nil, false, errors.New("launch arguments exceed the local IPC limit")
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		gate, gateErr := windows.CreateMutex(&sa, false, mutexName)
		if gateErr == nil {
			pipe, err := windows.CreateNamedPipe(pipeName, windows.PIPE_ACCESS_DUPLEX|windows.FILE_FLAG_OVERLAPPED|windows.FILE_FLAG_FIRST_PIPE_INSTANCE,
				windows.PIPE_TYPE_BYTE|windows.PIPE_READMODE_BYTE|windows.PIPE_WAIT|windows.PIPE_REJECT_REMOTE_CLIENTS, 1, launchLimit+4, launchLimit+4, 0, &sa)
			if err != nil {
				_ = windows.CloseHandle(gate)
				return nil, false, err
			}
			b := &Broker{}
			serverCtx, cancel := context.WithCancel(context.Background())
			done := make(chan struct{})
			b.stopPipe = func() {
				cancel()
				_ = windows.CancelIoEx(pipe, nil)
				<-done
				_ = windows.CloseHandle(pipe)
			}
			b.stop = func() {
				_ = windows.CloseHandle(gate)
			}
			go func() {
				defer close(done)
				defer applog.Recover("instance", "launch_listener", nil)
				b.serve(serverCtx, pipe, user.User.Sid.String())
			}()
			return b, true, nil
		}
		if gate != 0 {
			_ = windows.CloseHandle(gate)
		}
		if gateErr != windows.ERROR_ALREADY_EXISTS {
			return nil, false, gateErr
		}
		if !waitForExit {
			pipe, err := windows.CreateFile(pipeName, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING,
				windows.FILE_FLAG_OVERLAPPED|windows.SECURITY_SQOS_PRESENT|windows.SECURITY_IDENTIFICATION, 0)
			if err == nil {
				requestCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
				var serverPID uint32
				if windows.GetNamedPipeServerProcessId(pipe, &serverPID) != nil || !processBelongsToUser(serverPID, user.User.Sid.String()) {
					cancel()
					_ = windows.CloseHandle(pipe)
					return nil, false, errors.New("existing instance belongs to an unverified Windows user")
				}
				_, _, _ = windows.NewLazySystemDLL("user32.dll").NewProc("AllowSetForegroundWindow").Call(uintptr(serverPID))
				err = writeFrame(requestCtx, pipe, raw)
				var ack [1]byte
				if err == nil {
					err = transfer(requestCtx, pipe, ack[:], false)
				}
				if err == nil {
					// Confirm receipt so DisconnectNamedPipe cannot discard an unread ack.
					_ = transfer(requestCtx, pipe, []byte{2}, true)
				}
				cancel()
				_ = windows.CloseHandle(pipe)
				if err != nil {
					// The receiver may already have accepted this launch; do not replay it.
					return nil, false, err
				}
				if ack[0] != 1 {
					return nil, false, errors.New("existing instance could not accept launch arguments")
				}
				return nil, false, nil
			}
			if err != windows.ERROR_FILE_NOT_FOUND && err != windows.ERROR_PIPE_BUSY {
				return nil, false, err
			}
		}
		timer := time.NewTimer(25 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, false, ctx.Err()
		case <-timer.C:
		}
	}
}

func (b *Broker) serve(ctx context.Context, pipe windows.Handle, userSID string) {
	for ctx.Err() == nil {
		event, err := windows.CreateEvent(nil, 1, 0, nil)
		if err != nil {
			return
		}
		ov := windows.Overlapped{HEvent: event}
		err = windows.ConnectNamedPipe(pipe, &ov)
		if err == windows.ERROR_PIPE_CONNECTED {
			err = nil
		}
		var n uint32
		err = awaitIO(ctx, pipe, &ov, err, &n)
		_ = windows.CloseHandle(event)
		if err != nil {
			return
		}
		var clientPID uint32
		if windows.GetNamedPipeClientProcessId(pipe, &clientPID) != nil || !processBelongsToUser(clientPID, userSID) {
			_ = windows.DisconnectNamedPipe(pipe)
			continue
		}
		requestCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		var size [4]byte
		err = transfer(requestCtx, pipe, size[:], false)
		length := binary.LittleEndian.Uint32(size[:])
		if err == nil && length > 0 && length <= launchLimit {
			raw := make([]byte, length)
			if transfer(requestCtx, pipe, raw, false) == nil {
				var launch Launch
				ack := byte(0)
				if json.Unmarshal(raw, &launch) == nil && b.accept(launch) {
					ack = 1
				}
				if transfer(requestCtx, pipe, []byte{ack}, true) == nil {
					var received [1]byte
					_ = transfer(requestCtx, pipe, received[:], false)
				}
			}
		}
		cancel()
		_ = windows.DisconnectNamedPipe(pipe)
	}
}

func awaitIO(ctx context.Context, h windows.Handle, ov *windows.Overlapped, initial error, n *uint32) error {
	if initial != windows.ERROR_IO_PENDING {
		return initial
	}
	if err := ctx.Err(); err != nil {
		_ = windows.CancelIoEx(h, ov)
		_ = windows.GetOverlappedResult(h, ov, n, true)
		return err
	}
	stopEvent, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		_ = windows.CancelIoEx(h, ov)
		_ = windows.GetOverlappedResult(h, ov, n, true)
		return err
	}

	var cancelMu sync.Mutex
	cancelClosed := false
	stop := context.AfterFunc(ctx, func() {
		cancelMu.Lock()
		if !cancelClosed {
			_ = windows.SetEvent(stopEvent)
			_ = windows.CancelIoEx(h, ov)
		}
		cancelMu.Unlock()
	})
	defer func() {
		if !stop() {
			cancelMu.Lock()
			cancelClosed = true
			cancelMu.Unlock()
		}
		_ = windows.CloseHandle(stopEvent)
	}()

	handles := []windows.Handle{ov.HEvent, stopEvent}
	state, werr := windows.WaitForMultipleObjects(handles, false, windows.INFINITE)
	if werr != nil {
		_ = windows.CancelIoEx(h, ov)
		_ = windows.GetOverlappedResult(h, ov, n, true)
		return werr
	}
	if state == windows.WAIT_OBJECT_0 {
		resErr := windows.GetOverlappedResult(h, ov, n, false)
		if resErr != nil {
			if cerr := ctx.Err(); cerr != nil {
				return cerr
			}
		}
		return resErr
	}
	_ = windows.CancelIoEx(h, ov)
	_ = windows.GetOverlappedResult(h, ov, n, true)
	if cerr := ctx.Err(); cerr != nil {
		return cerr
	}
	return context.Canceled
}

func transfer(ctx context.Context, pipe windows.Handle, data []byte, write bool) error {
	event, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(event)
	for len(data) > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		_ = windows.ResetEvent(event)
		ov := windows.Overlapped{HEvent: event}
		var n uint32
		if write {
			err = windows.WriteFile(pipe, data, &n, &ov)
		} else {
			err = windows.ReadFile(pipe, data, &n, &ov)
		}
		if err = awaitIO(ctx, pipe, &ov, err, &n); err != nil {
			return err
		}
		if n == 0 {
			return io.ErrUnexpectedEOF
		}
		data = data[n:]
	}
	return nil
}

func writeFrame(ctx context.Context, pipe windows.Handle, raw []byte) error {
	var size [4]byte
	binary.LittleEndian.PutUint32(size[:], uint32(len(raw)))
	if err := transfer(ctx, pipe, size[:], true); err != nil {
		return err
	}
	return transfer(ctx, pipe, raw, true)
}

func processBelongsToUser(pid uint32, sid string) bool {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	var token windows.Token
	if windows.OpenProcessToken(h, windows.TOKEN_QUERY, &token) != nil {
		return false
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	return err == nil && user.User.Sid.String() == sid
}
