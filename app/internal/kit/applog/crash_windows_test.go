//go:build windows

package applog

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestWindowsProcessAliveAndDetachedStderrCapture(t *testing.T) {
	if mode := os.Getenv("AGENT_DECK_TEST_DETACHED_STDERR"); mode != "" {
		logsDir := os.Getenv("AGENT_DECK_TEST_DETACHED_DIR")
		_, err := Init(Options{
			LogsDir:            logsDir,
			Level:              LevelInfo,
			EnableCrashCapture: true,
			EnableSentinel:     true,
			AppVersion:         "v1",
		})
		if err != nil {
			os.Exit(11)
		}
		if mode == "write" {
			h, herr := windows.GetStdHandle(windows.STD_ERROR_HANDLE)
			if herr != nil || h == 0 || h == windows.InvalidHandle {
				_ = Close()
				os.Exit(12)
			}
			var written uint32
			msg := []byte("native rust/c++ fatal stderr diagnostic line\n")
			if werr := windows.WriteFile(h, msg, &written, nil); werr != nil || written == 0 {
				_ = Close()
				os.Exit(13)
			}
			// 同时验证 UCRT fputs(..., stderr) 与 MSVCRT _write(2, ...) 均能完整捕获
			ucrt := windows.NewLazySystemDLL("ucrtbase.dll")
			pIob := ucrt.NewProc("__acrt_iob_func")
			pFputs := ucrt.NewProc("fputs")
			pFFlush := ucrt.NewProc("fflush")
			if pIob.Find() == nil && pFputs.Find() == nil {
				if stream, _, _ := pIob.Call(2); stream != 0 {
					cStr := append([]byte("ucrt fputs stderr diagnostic line\n"), 0)
					_, _, _ = pFputs.Call(uintptr(unsafe.Pointer(&cStr[0])), stream)
					if pFFlush.Find() == nil {
						_, _, _ = pFFlush.Call(stream)
					}
				}
			}
			msvcrt := windows.NewLazySystemDLL("msvcrt.dll")
			pWrite := msvcrt.NewProc("_write")
			if pWrite.Find() == nil {
				mMsg := []byte("msvcrt fd2 stderr diagnostic line\n")
				_, _, _ = pWrite.Call(2, uintptr(unsafe.Pointer(&mMsg[0])), uintptr(len(mMsg)))
			}
		}
		_ = Close()
		os.Exit(0)
	}

	if !processAlive(os.Getpid()) {
		t.Fatalf("expected current PID %d to be reported alive", os.Getpid())
	}
	if processAlive(9999999) {
		t.Fatalf("expected bogus PID 9999999 to be reported dead")
	}

	runDetached := func(t *testing.T, mode string) string {
		t.Helper()
		logsDir := t.TempDir()
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestWindowsProcessAliveAndDetachedStderrCapture$")
		cmd.Env = append(os.Environ(),
			"AGENT_DECK_TEST_DETACHED_STDERR="+mode,
			"AGENT_DECK_TEST_DETACHED_DIR="+logsDir,
		)
		// 模拟 -H=windowsgui 无控制台启动：不继承 stdout/stderr，配合 DETACHED_PROCESS
		cmd.Stdin = nil
		cmd.Stdout = nil
		cmd.Stderr = nil
		cmd.SysProcAttr = &syscall.SysProcAttr{
			CreationFlags: windows.DETACHED_PROCESS,
		}
		if err := cmd.Run(); err != nil {
			t.Fatalf("detached subprocess mode=%s failed: %v", mode, err)
		}
		return logsDir
	}

	// Case 1: 无控制台进程向 STD_ERROR_HANDLE 写入原生报错 -> 必须自动落盘到 crashes/native_stderr_*.log
	dirWrite := runDetached(t, "write")
	crashesWrite := filepath.Join(dirWrite, "crashes")
	matches, err := filepath.Glob(filepath.Join(crashesWrite, "native_stderr_*.log"))
	if err != nil || len(matches) != 1 {
		t.Fatalf("expected 1 native_stderr_*.log after detached write, got %v (err=%v)", matches, err)
	}
	raw, err := os.ReadFile(matches[0])
	if err != nil ||
		!strings.Contains(string(raw), "native rust/c++ fatal stderr diagnostic line") ||
		!strings.Contains(string(raw), "ucrt fputs stderr diagnostic line") ||
		!strings.Contains(string(raw), "msvcrt fd2 stderr diagnostic line") {
		t.Fatalf("expected Win32 + UCRT + MSVCRT stderr markers in native_stderr log, got:\n%s (err=%v)", string(raw), err)
	}
	reports, err := ListCrashReports(crashesWrite)
	if err != nil || len(reports) != 1 || reports[0].Kind != CrashKindNativeStderr {
		t.Fatalf("expected CrashKindNativeStderr in ListCrashReports, got %+v (err=%v)", reports, err)
	}

	// Case 2: 无控制台进程正常退出且未写 stderr -> 0 字节 native_stderr_*.log 与 runtime_crash_*.log 均必须自动删除
	dirClean := runDetached(t, "clean")
	crashesClean := filepath.Join(dirClean, "crashes")
	leftover, _ := filepath.Glob(filepath.Join(crashesClean, "*.log"))
	if len(leftover) != 0 {
		rawLeft, _ := os.ReadFile(leftover[0])
		t.Fatalf("expected 0 leftover empty crash files on clean detached exit, got %v (bytes=%d content=%q)", leftover, len(rawLeft), string(rawLeft))
	}
	if _, err := os.Stat(filepath.Join(dirClean, SessionSentinelFileName)); !os.IsNotExist(err) {
		t.Fatalf("expected session_active.json deleted on clean detached exit, err=%v", err)
	}

	// Case 3: 已连接管道 stderr（如终端 / mygo dev / CI）时绝不劫持 STD_ERROR_HANDLE
	dirPiped := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var pipedErr bytes.Buffer
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestWindowsProcessAliveAndDetachedStderrCapture$")
	cmd.Env = append(os.Environ(),
		"AGENT_DECK_TEST_DETACHED_STDERR=write",
		"AGENT_DECK_TEST_DETACHED_DIR="+dirPiped,
	)
	cmd.Stderr = &pipedErr
	if err := cmd.Run(); err != nil {
		t.Fatalf("piped subprocess failed: %v", err)
	}
	if !strings.Contains(pipedErr.String(), "native rust/c++ fatal stderr diagnostic line") {
		t.Fatalf("expected piped stderr preserved untouched, got %q", pipedErr.String())
	}
	if matches, _ := filepath.Glob(filepath.Join(dirPiped, "crashes", "native_stderr_*.log")); len(matches) != 0 {
		t.Fatalf("piped process must not create native_stderr_*.log, got %v", matches)
	}
}
