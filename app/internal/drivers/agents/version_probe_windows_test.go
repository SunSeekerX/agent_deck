//go:build windows

package registry

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agent_deck/internal/core/env"
)

// TestRunHiddenCmdInJobKillsGrandchildHoldingPipeWithinTimeout 验证超时能立刻终止整棵子进程树并关闭管道，绝不拖延卡死
func TestRunHiddenCmdInJobKillsGrandchildHoldingPipeWithinTimeout(t *testing.T) {
	t.Parallel()
	// 1. .cmd 包装脚本同步派生休眠 15 秒并继承 stdout 管道的孙进程 powershell.exe（模拟 npm .cmd -> node.exe 卡死）
	wrapper := filepath.Join(t.TempDir(), "slow_cli.cmd")
	script := "@echo off\r\npowershell.exe -NoProfile -NonInteractive -Command \"Start-Sleep -Seconds 15\"\r\n"
	if err := os.WriteFile(wrapper, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_, err := runHiddenCmdInJob(context.Background(), 900*time.Millisecond, "", wrapper)
	elapsed := time.Since(start)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded, got err=%v (elapsed=%v)", err, elapsed)
	}
	if elapsed > 2500*time.Millisecond {
		t.Fatalf("runHiddenCmdInJob waited too long for grandchild holding pipe: elapsed=%v", elapsed)
	}

	// 2. 子进程自身提前退出但遗留持有 stdout 管道的后台孙进程：同样必须在有界时间内返回并由 Job Object 回收孙进程
	bgWrapper := filepath.Join(t.TempDir(), "orphan_grandchild.cmd")
	bgScript := "@echo off\r\nstart /b \"\" powershell.exe -NoProfile -NonInteractive -Command \"Start-Sleep -Seconds 15\"\r\necho v1.2.3\r\n"
	if err := os.WriteFile(bgWrapper, []byte(bgScript), 0o700); err != nil {
		t.Fatal(err)
	}
	start2 := time.Now()
	out2, _ := runHiddenCmdInJob(context.Background(), 2*time.Second, "", bgWrapper)
	elapsed2 := time.Since(start2)
	if elapsed2 > 2500*time.Millisecond {
		t.Fatalf("orphan grandchild holding stdout delayed return: elapsed=%v out=%q", elapsed2, out2)
	}
	if !strings.Contains(out2, "v1.2.3") {
		t.Fatalf("expected captured stdout v1.2.3 before closing job, got %q", out2)
	}
}

// TestBuildWSLVersionBatchScriptUsesExplicitCLIPathAndParallelExecution 验证 WSL 批量脚本：
// 1. 优先使用扫描阶段记录的真实 CLIPath
// 2. 不将全量 nvm/fnm 目录盲目插在用户默认 PATH 最前面
// 3. 并行执行各 Agent 探测并上报明确状态码（ok/timeout/missing/error）
func TestBuildWSLVersionBatchScriptUsesExplicitCLIPathAndParallelExecution(t *testing.T) {
	t.Parallel()
	env := envscan.Environment{
		ID:      "wsl:ubuntu:ssx",
		Kind:    envscan.KindWSL,
		Distro:  "Ubuntu",
		HomeDir: `\\wsl.localhost\Ubuntu\home\ssx`,
	}
	claudeSpec, _ := FindSpec("claude")
	codexSpec, _ := FindSpec("codex")
	script := buildWSLVersionBatchScriptWithPath([]DiscoveredAgent{
		{
			Key:     "wsl:ubuntu:ssx:claude",
			Spec:    claudeSpec,
			Env:     env,
			HasCLI:  true,
			CLIPath: `\\wsl.localhost\Ubuntu\home\ssx\.local\bin\claude`,
		},
		{
			Key:     "wsl:ubuntu:ssx:codex",
			Spec:    codexSpec,
			Env:     env,
			HasCLI:  true,
			CLIPath: `/home/ssx/.nvm/versions/node/v22.14.0/bin/codex`,
		},
	}, "/home/ssx/active/bin:/usr/bin:/bin")

	if !strings.Contains(script, "ep='/home/ssx/.local/bin/claude'") {
		t.Fatalf("expected explicit WSL CLIPath for claude in batch script:\n%s", script)
	}
	if !strings.Contains(script, "ep='/home/ssx/.nvm/versions/node/v22.14.0/bin/codex'") {
		t.Fatalf("expected explicit WSL CLIPath for codex in batch script:\n%s", script)
	}
	if strings.Contains(script, `PATH="$d:$PATH"`) {
		t.Fatalf("batch script must NOT blindly prepend every nvm/fnm dir ahead of PATH:\n%s", script)
	}
	if !strings.Contains(script, `export PATH='/home/ssx/active/bin:/usr/bin:/bin'`) {
		t.Fatalf("expected the sampled user PATH to remain authoritative:\n%s", script)
	}
	if !strings.Contains(script, ") &\n") || !strings.Contains(script, "\nwait\n") {
		t.Fatalf("expected parallel subshell execution with wait:\n%s", script)
	}
	for _, status := range []string{"|timeout|", "|missing|", "|error|", "|ok|"} {
		if !strings.Contains(script, status) {
			t.Fatalf("expected explicit status %q in batch script:\n%s", status, script)
		}
	}
}
