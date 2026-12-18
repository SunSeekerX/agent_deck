//go:build windows

package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/kit/winfs"
)

func boundDeleteTarget(t *testing.T, dir string) deleteTargetEntry {
	t.Helper()
	id, err := winfs.CapturePathIdentity(dir)
	if err != nil {
		t.Fatal(err)
	}
	return deleteTargetEntry{CleanPath: dir, DisplayName: filepath.Base(dir), Identity: id, IsDir: id.IsDir}
}

func TestProjectDeleteBatchChecksAllBeforeMoving(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	var targets []deleteTargetEntry
	for _, name := range []string{"one", "two"} {
		dir := filepath.Join(root, name)
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "data"), []byte("keep"), 0600); err != nil {
			t.Fatal(err)
		}
		targets = append(targets, boundDeleteTarget(t, dir))
	}
	lock, err := os.Open(filepath.Join(root, "two", "data"))
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	out := deletePreparedTargets(t.Context(), nil, targets, nil)
	if out.err == nil || len(out.deletedTargets) > 0 {
		t.Fatalf("lock ignored: %+v", out)
	}
	for _, s := range targets {
		if b, e := os.ReadFile(filepath.Join(s.CleanPath, "data")); e != nil || string(b) != "keep" {
			t.Fatalf("lost %s %v", s.CleanPath, e)
		}
	}
	if err = lock.Close(); err != nil {
		t.Fatal(err)
	}
	out = deletePreparedTargets(t.Context(), nil, targets, func() error { return context.Canceled })
	if !errors.Is(out.err, context.Canceled) || len(out.deletedTargets) != 0 {
		t.Fatalf("unexpected cancellation %+v", out)
	}
	for _, s := range targets {
		if err = winfs.VerifyPathIdentity(s.CleanPath, s.Identity); err != nil {
			t.Fatal(err)
		}
	}
	out = deletePreparedTargets(t.Context(), nil, targets, nil)
	if out.err != nil || len(out.deletedTargets) != 2 {
		t.Fatalf("batch failed %+v", out)
	}
	if remain, err := os.ReadDir(root); err != nil || len(remain) != 0 {
		t.Fatalf("leftovers %v, %v", remain, err)
	}
}

func TestProjectDeleteWSLProtocol(t *testing.T) {
	distro := os.Getenv("AGENTDECK_TEST_DELETE_DISTRO")
	if distro == "" {
		t.Skip("opt-in Windows to WSL integration")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	root := t.TempDir()
	dir := filepath.Join(root, "test space $ Γ")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "file.test"), []byte("data"), 0600); err != nil {
		t.Fatal(err)
	}
	unix, ok := termkit.WindowsToWSLPath(dir)
	if !ok || !strings.HasPrefix(unix, "/mnt/") {
		t.Fatal("test directory must be on a local drive")
	}
	id, err := captureWSLPathIdentityOS(ctx, distro, unix)
	if err != nil || !id.Valid || !id.IsDir {
		t.Fatalf("WSL identity %+v %v", id, err)
	}
	t.Logf("testing %s on %s", distro, unix)
	raw, err := runDeleteHelper(ctx, distro, "scan", unix)
	if err != nil || !strings.Contains(string(raw), "I\x00") || !strings.HasSuffix(string(raw), "\x00\x00\x00") {
		t.Fatalf("WSL scan frame %q %v", raw, err)
	}
	locks, partial := parseWSLProcLockStream(distro, raw)
	if len(locks) != 0 {
		t.Fatalf("unexpected occupation of test directory: %d", len(locks))
	}
	if partial != strings.Contains(string(raw), "I\x001\x00\x00\x00") {
		t.Fatal("incorrect partial scan signal")
	}
	target := deleteTargetEntry{CleanPath: dir, IsDir: true, IsWSLUNC: true, WSLDistro: distro, WSLUnixPath: unix, Identity: id}
	p, err := prepareStagedDelete(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	defer p.close()
	if err = p.stage(ctx); err != nil {
		t.Fatal(err)
	}
	if err = p.check(ctx); err != nil {
		t.Fatal(err)
	}
	if err = p.rollback(); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "file.test")); err != nil || string(data) != "data" {
		t.Fatalf("rollback failed %v", err)
	}
	p.close()
	wrong := target
	wrong.Identity.UnixDevIno = "0:1"
	if _, err = prepareStagedDelete(ctx, wrong); !errors.Is(err, winfs.ErrTargetIdentityChanged) {
		t.Fatalf("identity mismatch accepted %v", err)
	}
	out := deletePreparedTargets(ctx, nil, []deleteTargetEntry{target}, nil)
	if out.err != nil || len(out.deletedTargets) != 1 {
		t.Fatalf("delete failed %v", out.err)
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
		t.Fatalf("leftovers %v, %v", entries, err)
	}
}

func TestProjectDeleteWSLNative(t *testing.T) {
	distro := os.Getenv("AGENTDECK_TEST_DELETE_DISTRO")
	if distro == "" {
		t.Skip("opt-in Windows to WSL integration")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Second)
	defer cancel()
	tmp := filepath.Join("\\\\wsl.localhost", distro, "tmp", ".agent_tmp", "20261216_project_delete_review")
	if err := os.MkdirAll(tmp, 0700); err != nil {
		t.Fatal(err)
	}
	root, err := os.MkdirTemp(tmp, "native_")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if e := os.RemoveAll(root); e != nil {
			t.Error(e)
		}
		_ = os.Remove(tmp)
	})
	testPath := filepath.Join(root, "project $ with spaces")
	if err = os.MkdirAll(filepath.Join(testPath, "deep"), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(testPath, "deep", "data"), []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	unix, ok := termkit.WindowsToWSLPath(testPath)
	if !ok || !strings.HasPrefix(unix, "/tmp/.agent_tmp/") {
		t.Fatalf("invalid fixture path %q", unix)
	}
	item := deleteTargetEntry{IsDir: true, CleanPath: testPath, IsWSLUNC: true, WSLDistro: distro, WSLUnixPath: unix}
	item.Identity, err = captureDeleteIdentity(ctx, item)
	if err != nil {
		t.Fatal(err)
	}
	p, err := prepareStagedDelete(ctx, item)
	if err != nil {
		t.Fatal(err)
	}
	defer p.close()
	if err = p.stage(ctx); err != nil {
		t.Fatal(err)
	}
	if err = p.check(ctx); err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(testPath, 0700); err != nil {
		t.Fatal(err)
	}
	if err = p.rollback(); err == nil {
		t.Fatal("overwrote a different directory")
	}
	if err = os.Remove(testPath); err != nil {
		t.Fatal(err)
	}
	if err = p.rollback(); err != nil {
		t.Fatal(err)
	}
	out := deletePreparedTargets(ctx, nil, []deleteTargetEntry{item}, nil)
	if out.err != nil || len(out.deletedTargets) != 1 {
		t.Fatalf("WSL cleanup %v", out.err)
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
		t.Fatalf("leftovers %v, %v", entries, err)
	}
}

func TestProjectDeleteWSLLiveProcess(t *testing.T) {
	distro := os.Getenv("AGENTDECK_TEST_DELETE_DISTRO")
	if distro == "" {
		t.Skip("opt-in Windows to WSL integration")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	target := t.TempDir()
	unix, ok := termkit.WindowsToWSLPath(target)
	if !ok || !strings.HasPrefix(unix, "/mnt/") {
		t.Fatal("missing test drive")
	}
	script := "import sys,os,time\nf=open(os.path.join(sys.argv[1],'locked'),'wb')\nprint(os.getpid(),flush=True)\ntime.sleep(20)\n"
	cmd := exec.CommandContext(ctx, "wsl.exe", "-d", distro, "--cd", "/", "-e", "/usr/bin/python3", "-I", "-B", "-S", "-", unix)
	cmd.Stdin = strings.NewReader(script)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			_ = cmd.Wait()
		}
	}()
	var pid uint32
	if _, err = fmt.Fscanln(stdout, &pid); err != nil || pid < 2 {
		t.Fatalf("fixture PID %d: %v", pid, err)
	}
	probes, _, err := inspectWSLUnixDirLockersOS(ctx, distro, unix)
	if err != nil {
		t.Fatal(err)
	}
	var start uint64
	for _, p := range probes {
		if p.PID == pid {
			start = p.StartTime
		}
	}
	if start == 0 {
		t.Fatal("missed test file held by a worker outside project")
	}
	if err = terminateWSLUnixLockerOS(ctx, distro, pid, start+1, []string{unix}); !errors.Is(err, winfs.ErrTargetIdentityChanged) {
		t.Fatalf("stale identity %v", err)
	}
	if err = terminateWSLUnixLockerOS(ctx, distro, pid, start, []string{unix + "_sibling"}); err != nil {
		t.Fatal(err)
	}
	probes, _, err = inspectWSLUnixDirLockersOS(ctx, distro, unix)
	present := false
	for _, p := range probes {
		present = present || p.PID == pid && p.StartTime == start
	}
	if err != nil || !present {
		t.Fatalf("unrelated directory terminated child: %v", err)
	}
	if err = terminateWSLUnixLockerOS(ctx, distro, pid, start, []string{unix}); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	if ctx.Err() != nil {
		t.Fatal(ctx.Err())
	}
}
