//go:build windows

package softwaremgr

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"golang.org/x/sys/windows"
)

func TestElevatedTaskRejectsChangedContentAndWrongPeer(t *testing.T) {
	if !windows.GetCurrentProcessToken().IsElevated() {
		t.Skip("requires an already elevated test process")
	}
	for _, badPeer := range []bool{false, true} {
		t.Run(fmt.Sprintf("wrong_peer_%v", badPeer), func(t *testing.T) {
			exe, _ := os.Executable()
			marker := filepath.Join(t.TempDir(), "not_approved.txt")
			task := elevatedTask{Operation: "command", Executable: exe, Arguments: fmt.Sprintf(`--software-test touch "%s"`, marker), Hidden: true, TimeoutMS: 2000}
			raw, _ := json.Marshal(task)
			h, name, err := newTaskPipe()
			if err != nil {
				t.Fatal(err)
			}
			defer windows.CloseHandle(h)
			ev, err := windows.CreateEvent(nil, 1, 0, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer windows.CloseHandle(ev)
			ov := windows.Overlapped{HEvent: ev}
			connectErr := windows.ConnectNamedPipe(h, &ov)
			if connectErr == windows.ERROR_PIPE_CONNECTED {
				connectErr = nil
			}
			pid := os.Getpid()
			if badPeer {
				pid++
			}
			proc, err := launchSoftwareHelper(exe, fmt.Sprintf("%s %s %d %s", softwareTaskFlag, name, pid, strings.Repeat("0", 64)))
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				windows.DisconnectNamedPipe(h)
				if s, _ := windows.WaitForSingleObject(proc, 3000); s != windows.WAIT_OBJECT_0 {
					windows.TerminateProcess(proc, 1)
					windows.WaitForSingleObject(proc, 3000)
				}
				windows.CloseHandle(proc)
			}()
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			var n uint32
			if err := awaitPipeIO(ctx, h, &ov, connectErr, &n); err != nil {
				t.Fatal(err)
			}
			writeErr := writeTaskFrame(ctx, h, raw)
			if writeErr == nil {
				if _, err := readTaskFrame(ctx, h); err == nil {
					t.Fatal("untrusted request received a success response")
				}
			}
			if _, err := os.Stat(marker); !os.IsNotExist(err) {
				t.Fatal("untrusted helper request was executed")
			}
		})
	}
}

func TestElevatedRecycleUsesApprovedPaths(t *testing.T) {
	if !windows.GetCurrentProcessToken().IsElevated() {
		t.Skip("requires an already elevated test process")
	}
	path := filepath.Join(t.TempDir(), "owned_recycle_fixture.txt")
	if err := os.WriteFile(path, []byte("owned fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { removeOwnedRecycleRecord(t, path) })
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if err := recyclePathsElevated(ctx, []string{path}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("approved file was not recycled", err)
	}
	if err := recyclePathsElevated(ctx, []string{os.Getenv("WINDIR")}); err == nil {
		t.Fatal("protected path accepted")
	}
}

func removeOwnedRecycleRecord(t *testing.T, path string) {
	t.Helper()
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Error(err)
		return
	}
	root := filepath.Join(filepath.VolumeName(path)+`\`, "$Recycle.Bin", user.User.Sid.String())
	entries, err := os.ReadDir(root)
	if os.IsNotExist(err) {
		return
	}
	if err != nil {
		t.Error(err)
		return
	}
	u16 := append(utf16.Encode([]rune(path)), 0)
	needle := make([]byte, len(u16)*2)
	for i, c := range u16 {
		binary.LittleEndian.PutUint16(needle[i*2:], c)
	}
	matched := false
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasPrefix(entry.Name(), "$I") {
			continue
		}
		metadata := filepath.Join(root, entry.Name())
		info, err := entry.Info()
		if err != nil || info.Size() > 65536 {
			continue
		}
		raw, err := os.ReadFile(metadata)
		if err != nil || !bytes.HasSuffix(raw, needle) {
			continue
		}
		matched = true
		content := filepath.Join(root, "$R"+entry.Name()[2:])
		if err := os.Remove(content); err != nil && !os.IsNotExist(err) {
			t.Error(err)
			continue
		}
		if err := os.Remove(metadata); err != nil {
			t.Error(err)
		}
	}
	if !matched {
		if _, err := os.Stat(path); os.IsNotExist(err) {
			t.Error("owned fixture has no recoverable recycle record")
		}
	}
}

func TestMain(m *testing.M) {
	if handled, code := HandleInternal(os.Args[1:]); handled {
		os.Exit(code)
	}
	if len(os.Args) > 1 && os.Args[1] == "--software-test" {
		switch os.Args[2] {
		case "output":
			_, _ = os.Stdout.Write([]byte(strings.Repeat("x", 512<<10)))
		case "wait":
			time.Sleep(30 * time.Second)
		case "complete":
			time.Sleep(150 * time.Millisecond)
			_ = os.WriteFile(os.Args[3], []byte("completed"), 0600)
		case "tree":
			exe, _ := os.Executable()
			args := []string{"--software-test", "wait"}
			if len(os.Args) > 4 {
				args = []string{"--software-test", "complete", os.Args[4]}
			}
			cmd := exec.Command(exe, args...)
			hideConsole(cmd)
			if err := cmd.Start(); err != nil {
				os.Exit(2)
			}
			_ = os.WriteFile(os.Args[3], []byte(strconv.Itoa(cmd.Process.Pid)), 0600)
		case "handle":
			n, _ := strconv.ParseUint(os.Args[3], 10, 64)
			if _, err := windows.GetFileType(windows.Handle(n)); err == nil {
				fmt.Print("inherited")
			} else {
				fmt.Print("closed")
			}
		case "touch":
			_ = os.WriteFile(os.Args[3], []byte("ran"), 0600)
		}
		os.Exit(0)
	}
	if strings.EqualFold(filepath.Base(os.Args[0]), "winget.exe") {
		fmt.Print("source update failed")
		os.Exit(7)
	}
	if strings.EqualFold(filepath.Base(os.Args[0]), "powershell.exe") {
		fmt.Fprint(os.Stderr, "query failed")
		os.Exit(3)
	}
	os.Exit(m.Run())
}

func waitOwnedProcess(t *testing.T, pidFile string) windows.Handle {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if raw, err := os.ReadFile(pidFile); err == nil {
			pid, err := strconv.ParseUint(strings.TrimSpace(string(raw)), 10, 32)
			if err == nil {
				h, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_TERMINATE, false, uint32(pid))
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { windows.TerminateProcess(h, 0); windows.WaitForSingleObject(h, 3000); windows.CloseHandle(h) })
				return h
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("owned child did not start")
	return 0
}

func TestCommandOutputDrainAndHandleIsolation(t *testing.T) {
	exe, _ := os.Executable()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	code, out, _, err := runCommandInJob(ctx, exe, formatDisplayCommand(exe, "--software-test output"), true)
	if err != nil || code != 0 || len(out) != 64<<10 {
		t.Fatalf("capture/drain: code=%d bytes=%d err=%v", code, len(out), err)
	}
	f, err := os.Create(filepath.Join(t.TempDir(), "owned_handle.txt"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var h windows.Handle
	cur := windows.CurrentProcess()
	if err := windows.DuplicateHandle(cur, windows.Handle(f.Fd()), cur, &h, 0, true, windows.DUPLICATE_SAME_ACCESS); err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	_, out, _, err = runCommandInJob(ctx, exe, formatDisplayCommand(exe, fmt.Sprintf("--software-test handle %d", h)), true)
	if err != nil || out != "closed" {
		t.Fatalf("unrelated handle inherited: output=%q err=%v", out, err)
	}
}

func TestCommandTreeWaitsForDescendants(t *testing.T) {
	exe, _ := os.Executable()
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "child.pid")
	marker := filepath.Join(dir, "completed.txt")
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	args := fmt.Sprintf(`--software-test tree "%s" "%s"`, pidFile, marker)
	if code, _, _, err := runCommandInJob(ctx, exe, formatDisplayCommand(exe, args), true); err != nil || code != 0 {
		t.Fatal(code, err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatal("returned before descendant completed", err)
	}
}

func TestCommandTreeCancellationAfterParentExit(t *testing.T) {
	exe, _ := os.Executable()
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, _, _, err := runCommandInJob(ctx, exe, formatDisplayCommand(exe, fmt.Sprintf(`--software-test tree "%s"`, pidFile)), true)
		done <- err
	}()
	h := waitOwnedProcess(t, pidFile)
	select {
	case err := <-done:
		t.Fatalf("returned while child alive: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancel did not finish")
	}
	if s, _ := windows.WaitForSingleObject(h, 100); s != windows.WAIT_OBJECT_0 {
		t.Fatal("child survived cancellation")
	}
}

func TestElevatedHelperOwnsAndCancelsTree(t *testing.T) {
	if !windows.GetCurrentProcessToken().IsElevated() {
		t.Skip("requires an already elevated test process; never prompts for UAC")
	}
	exe, _ := os.Executable()
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := runElevatedTask(ctx, elevatedTask{Operation: "command", Executable: exe, Arguments: fmt.Sprintf(`--software-test tree "%s"`, pidFile), Hidden: true})
		done <- err
	}()
	h := waitOwnedProcess(t, pidFile)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(7 * time.Second):
		t.Fatal("elevated cancellation did not finish")
	}
	if s, _ := windows.WaitForSingleObject(h, 100); s != windows.WAIT_OBJECT_0 {
		t.Fatal("elevated child survived cancellation")
	}
}

func installFakeScanner(t *testing.T, name string) {
	t.Helper()
	dir := t.TempDir()
	exe, _ := os.Executable()
	raw, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), raw, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+";"+os.Getenv("PATH"))
}

func TestScannerErrorsPreserveUnknownState(t *testing.T) {
	installFakeScanner(t, "winget.exe")
	if _, err := NewPlatformBackend().ScanWinGetMatches(context.Background()); err == nil {
		t.Fatal("failed WinGet command reported success")
	}
	installFakeScanner(t, "powershell.exe")
	origRegProbe := appXRegistryProbeFn
	appXRegistryProbeFn = func(string) (bool, bool) { return false, false }
	t.Cleanup(func() { appXRegistryProbeFn = origRegProbe })
	entry := SoftwareEntry{ID: "appx-fixture", Source: SourceAppX, PackageFullName: "Example.App_1_x64__fixture", InstallLocation: t.TempDir()}
	if _, err := NewPlatformBackend().IsEntryStillRegistered(context.Background(), entry); err == nil {
		t.Fatal("failed registration query reported absence")
	}
	if scan := NewPlatformBackend().ScanLeftovers(context.Background(), entry, nil); scan.Error == "" || len(scan.Items) != 0 {
		t.Fatalf("unknown state permits cleanup: %+v", scan)
	}
}

func TestOrphanRevalidationAndIncompleteSize(t *testing.T) {
	dir := t.TempDir()
	target := SoftwareEntry{ID: "same", DisplayName: "Example", IsOrphaned: true, InstallLocation: dir}
	active := target
	active.IsOrphaned = false
	if scan := NewPlatformBackend().ScanLeftovers(context.Background(), target, []SoftwareEntry{active}); !scan.TargetStillInstalled || len(scan.Items) != 0 {
		t.Fatalf("stale orphan bypassed protection: %+v", scan)
	}
	sub := filepath.Join(dir, "sub")
	os.MkdirAll(sub, 0755)
	os.WriteFile(filepath.Join(dir, "visible"), []byte("abc"), 0600)
	os.WriteFile(filepath.Join(sub, "hidden"), make([]byte, 2048), 0600)
	ptr, _ := windows.UTF16PtrFromString(sub)
	h, err := windows.CreateFile(ptr, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	n, exact, err := NewPlatformBackend().MeasureDirSize(context.Background(), dir)
	if err != nil || exact || n != 3 {
		t.Fatalf("partial size: bytes=%d exact=%v err=%v", n, exact, err)
	}
}
