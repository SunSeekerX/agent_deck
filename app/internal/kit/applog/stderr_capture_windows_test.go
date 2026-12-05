//go:build windows

package applog

import (
	"golang.org/x/sys/windows"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unsafe"
)

func TestNativeStderrInterleavedWrites(t *testing.T) {
	if dir := os.Getenv("AGENT_DECK_TEST_CRT_INTERLEAVE"); dir != "" {
		windows.SetStdHandle(windows.STD_ERROR_HANDLE, 0)
		dll := windows.NewLazySystemDLL("ucrtbase.dll")
		st, _, _ := dll.NewProc("__acrt_iob_func").Call(2)
		fd, _, _ := dll.NewProc("_fileno").Call(st)
		if int32(fd) >= 0 {
			os.Exit(15)
		}
		_, err := Init(Options{LogsDir: dir, EnableCrashCapture: true})
		if err != nil {
			os.Exit(10)
		}
		h, _ := windows.GetStdHandle(windows.STD_ERROR_HANDLE)
		var written uint32
		windows.WriteFile(h, []byte("WIN32_FIRST\n"), &written, nil)
		p, _ := windows.BytePtrFromString("CRT_MESSAGE_MUST_REMAIN_INTACT_123456789\n")
		dll.NewProc("fputs").Call(uintptr(unsafe.Pointer(p)), st)
		dll.NewProc("fflush").Call(st)
		windows.WriteFile(h, []byte("WIN32_LAST_WRITES_AFTER_CRT\n"), &written, nil)
		Close()
		os.Exit(0)
	}
	dir := t.TempDir()
	t.Setenv("AGENT_DECK_TEST_CRT_INTERLEAVE", dir)
	arg, _ := windows.UTF16PtrFromString("\"" + os.Args[0] + "\" -test.run=^TestNativeStderrInterleavedWrites$")
	si := windows.StartupInfo{}
	si.Cb = uint32(unsafe.Sizeof(si))
	pi := windows.ProcessInformation{}
	if err := windows.CreateProcess(nil, arg, nil, nil, false, windows.DETACHED_PROCESS, nil, nil, &si, &pi); err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(pi.Process)
	defer windows.CloseHandle(pi.Thread)
	state, err := windows.WaitForSingleObject(pi.Process, 10000)
	if err != nil || state != windows.WAIT_OBJECT_0 {
		windows.TerminateProcess(pi.Process, 124)
		t.Fatalf("wait=%d err=%v", state, err)
	}
	var code uint32
	windows.GetExitCodeProcess(pi.Process, &code)
	if code != 0 {
		t.Fatalf("child exit=%d", code)
	}
	files, _ := filepath.Glob(filepath.Join(dir, "crashes", "native_stderr_*.log"))
	if len(files) != 1 {
		t.Fatalf("files=%v", files)
	}
	raw, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "CRT_MESSAGE_MUST_REMAIN_INTACT_123456789") {
		t.Errorf("Win32 write overwrote CRT bytes: %q", raw)
	}
}
