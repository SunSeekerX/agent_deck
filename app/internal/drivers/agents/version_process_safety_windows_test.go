//go:build windows

package registry

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestVersionProcessFixture(t *testing.T) {
	if len(os.Args) < 3 {
		return
	}
	mode, dir := os.Args[len(os.Args)-2], os.Args[len(os.Args)-1]
	if !strings.HasPrefix(mode, "version_fixture_") {
		return
	}
	if mode == "version_fixture_output" {
		os.Stdout.Write([]byte(strings.Repeat("x", 512<<10)))
		os.Exit(0)
	}
	os.WriteFile(filepath.Join(dir, mode+".pid"), []byte(strconv.Itoa(os.Getpid())), 0600)
	next := ""
	if mode == "version_fixture_parent" {
		next = "version_fixture_child"
	}
	if mode == "version_fixture_child" {
		next = "version_fixture_grandchild"
	}
	if next != "" {
		exe, _ := os.Executable()
		cmd := exec.Command(exe, "-test.run=^TestVersionProcessFixture$", "--", next, dir)
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Start(); err != nil {
			os.Exit(2)
		}
	}
	time.Sleep(30 * time.Second)
	os.Exit(0)
}

func TestVersionJobConfirmsEveryDescendantExited(t *testing.T) {
	dir := t.TempDir()
	exe, _ := os.Executable()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := runHiddenCmdInJob(ctx, 8*time.Second, "", exe, "-test.run=^TestVersionProcessFixture$", "--", "version_fixture_parent", dir)
		done <- err
	}()
	until := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join(dir, "version_fixture_grandchild.pid")); err == nil {
			break
		}
		if time.Now().After(until) {
			cancel()
			<-done
			t.Fatal("grandchild did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation: %v", err)
	}
	for _, mode := range []string{"parent", "child", "grandchild"} {
		raw, err := os.ReadFile(filepath.Join(dir, "version_fixture_"+mode+".pid"))
		if err != nil {
			t.Fatal(err)
		}
		pid, _ := strconv.Atoi(string(raw))
		handle, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_TERMINATE, false, uint32(pid))
		if err != nil {
			continue
		}
		state, waitErr := windows.WaitForSingleObject(handle, 1000)
		if waitErr != nil || state != windows.WAIT_OBJECT_0 {
			windows.TerminateProcess(handle, 1)
			windows.CloseHandle(handle)
			t.Fatalf("owned %s PID %d survived: %v %d", mode, pid, waitErr, state)
		}
		windows.CloseHandle(handle)
	}
}

func TestVersionCommandBoundedOutputAndStdin(t *testing.T) {
	exe, _ := os.Executable()
	out, err := runHiddenCmdInJob(context.Background(), 5*time.Second, "", exe, "-test.run=^TestVersionProcessFixture$", "--", "version_fixture_output", t.TempDir())
	if err != nil || len(out) != 256<<10 {
		t.Fatalf("output cap: err=%v bytes=%d", err, len(out))
	}
	input := strings.Repeat("payload\n", 10000)
	out, err = runHiddenCmdInJob(context.Background(), 5*time.Second, input, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", `[Console]::Write([Console]::In.ReadToEnd().Length)`)
	if err != nil || out != fmt.Sprint(len(input)) {
		t.Fatalf("stdin not preserved: %v %q", err, out)
	}
}
