//go:build windows

package termkit

import (
	"context"
	"os/exec"
	"testing"
	"time"
)

func TestProcessHasActiveChild(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// 1. 单个无子进程的 powershell.exe：ProcessHasActiveChild 应返回 false
	idleCmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", "Start-Sleep -Seconds 5")
	if err := idleCmd.Start(); err != nil {
		t.Fatalf("start idle powershell failed: %v", err)
	}
	defer func() {
		_ = idleCmd.Process.Kill()
		_ = idleCmd.Wait()
	}()
	time.Sleep(300 * time.Millisecond)
	if ProcessHasActiveChild(idleCmd.Process.Pid) {
		t.Fatalf("expected idle powershell (pid=%d) to report no active child", idleCmd.Process.Pid)
	}
	psSpec := LaunchSpec{Command: []string{"powershell.exe"}}
	if got := string(ResolveInsertNewlineBytes(psSpec, idleCmd.Process.Pid)); got != "\x1b[13;28;13;1;16;1_" {
		t.Fatalf("expected idle powershell insert_newline to use Win32 Shift+Enter, got %q", got)
	}

	// 2. 启动子进程（ping.exe）的 cmd.exe：ProcessHasActiveChild 应返回 true
	parentCmd := exec.CommandContext(ctx, "cmd.exe", "/C", "ping -n 10 127.0.0.1 >nul")
	if err := parentCmd.Start(); err != nil {
		t.Fatalf("start parent cmd failed: %v", err)
	}
	defer func() {
		_ = parentCmd.Process.Kill()
		_ = parentCmd.Wait()
	}()
	deadline := time.Now().Add(3 * time.Second)
	hasChild := false
	for time.Now().Before(deadline) {
		if ProcessHasActiveChild(parentCmd.Process.Pid) {
			hasChild = true
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !hasChild {
		t.Fatalf("expected parent cmd (pid=%d) running ping.exe to report active child", parentCmd.Process.Pid)
	}
}
