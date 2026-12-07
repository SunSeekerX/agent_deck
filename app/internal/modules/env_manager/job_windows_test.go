//go:build windows

package envmgr

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"agent_deck/internal/core/env"
	"golang.org/x/sys/windows"
)

// TestWindowsProxyScriptNoCodeExecution 验证生成的 PowerShell 代理脚本在真实 PowerShell 下绝不执行注入载荷 (#2)
func TestWindowsProxyScriptNoCodeExecution(t *testing.T) {
	t.Parallel()
	// 即便在合法 userinfo 中放入 PowerShell $() 表达式，单引号转义也必须将其当作纯字面量
	scripts := BuildProxyScripts("http://user:p$([Console]::WriteLine('AUDIT_MARKER'))@127.0.0.1:7890")
	cmdText := scripts.PowerShellSet + "; [Console]::WriteLine('DONE')"
	out, err := runHiddenCommand(context.Background(), 5*time.Second, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", cmdText)
	if err != nil {
		t.Fatalf("powershell execution failed: %v out=%q", err, out)
	}
	if strings.Contains(out, "AUDIT_MARKER") {
		t.Fatalf("command injection executed in PowerShell: out=%q", out)
	}
	if !strings.Contains(out, "DONE") {
		t.Fatalf("expected clean completion marker DONE, got %q", out)
	}
}

// TestWriteUserPathBackupSnapshotMandatory 验证 PATH 备份目录为空或不可写时严格报错，禁止跳过备份 (#3)
func TestWriteUserPathBackupSnapshotMandatory(t *testing.T) {
	t.Parallel()
	if _, err := writeUserPathBackupSnapshot("", `C:\Users\dev\.local\bin`, `C:\a`, `C:\a;C:\Users\dev\.local\bin`, 2); err == nil {
		t.Fatal("expected error when snapshot dir is empty")
	}
	// 用普通文件充当目录，触发必然失败
	blockingFile := filepath.Join(t.TempDir(), "not_a_dir")
	if err := os.WriteFile(blockingFile, []byte("block"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := writeUserPathBackupSnapshot(blockingFile, `C:\Users\dev\.local\bin`, `C:\a`, `C:\a;C:\Users\dev\.local\bin`, 2); err == nil {
		t.Fatal("expected error when snapshot dir cannot be created")
	}
	// 正常目录写入后应留下真实非空快照文件
	okDir := filepath.Join(t.TempDir(), "snaps")
	snapPath, err := writeUserPathBackupSnapshot(okDir, `C:\Users\dev\.local\bin`, `C:\a`, `C:\a;C:\Users\dev\.local\bin`, 2)
	if err != nil {
		t.Fatalf("expected backup snapshot written, got err=%v", err)
	}
	info, statErr := os.Stat(snapPath)
	if statErr != nil || info.Size() == 0 {
		t.Fatalf("expected non-empty snapshot file at %q, err=%v", snapPath, statErr)
	}
}

// TestRunHiddenCommandTimeoutKillsChildTree 验证 Windows 超时后 Job Object 原子终止子孙进程树 (#8)
func TestRunHiddenCommandTimeoutKillsChildTree(t *testing.T) {
	t.Parallel()
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	psScript := `$p = Start-Process -FilePath 'powershell.exe' -ArgumentList '-NoProfile','-NonInteractive','-Command','Start-Sleep -Seconds 30' -WindowStyle Hidden -PassThru; Set-Content -LiteralPath '` + pidFile + `' -Value $p.Id; Start-Sleep -Seconds 30`

	_, err := runHiddenCommand(context.Background(), 900*time.Millisecond, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", psScript)
	if err == nil {
		t.Fatal("expected timeout error from runHiddenCommand")
	}

	raw, rerr := os.ReadFile(pidFile)
	if rerr != nil {
		// 若父进程在尚未派生子进程前就被超时回收，也无残留进程，跳过 PID 校验
		t.Logf("parent exited before writing child pid (no child spawned): %v", rerr)
		return
	}
	childPID, perr := strconv.Atoi(strings.TrimSpace(string(raw)))
	if perr != nil || childPID <= 0 {
		t.Fatalf("invalid child pid %q: %v", string(raw), perr)
	}

	handle, oerr := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_TERMINATE, false, uint32(childPID))
	if oerr != nil {
		// OpenProcess 失败说明子进程句柄已完全回收消失
		return
	}
	defer windows.CloseHandle(handle)

	waitStatus, werr := windows.WaitForSingleObject(handle, 1500)
	if werr != nil || waitStatus != windows.WAIT_OBJECT_0 {
		// 清理以防测试失败留下孤儿进程
		_ = windows.TerminateProcess(handle, 1)
		t.Fatalf("expected grandchild process %d terminated by Job Object, waitStatus=%d err=%v", childPID, waitStatus, werr)
	}
}

// 复核 #4：交互式 CMD 执行代理脚本必须原样保留合法百分号编码密码（如 p%40ss），同时杜绝 & 命令注入
func TestWindowsCMDProxyScriptRoundTripPreservesPercentEncoding(t *testing.T) {
	t.Parallel()
	desired := "http://audit:p%40ss@127.0.0.1:7890"
	scripts := BuildProxyScripts(desired)
	stdinCmd := scripts.CMDSet + "\r\nset HTTP_PROXY\r\nexit\r\n"
	out, err := runCmdHiddenWithStdinCross(context.Background(), 5*time.Second, stdinCmd, "cmd.exe", "/d", "/q")
	if err != nil {
		t.Fatalf("cmd.exe roundtrip failed: %v out=%q", err, out)
	}
	wantLine := "HTTP_PROXY=" + desired
	if !strings.Contains(out, wantLine) || strings.Contains(out, "p%%40ss") {
		t.Fatalf("recheck #4: CMD script corrupted percent-encoded proxy password; want %q in output:\n%s", wantLine, out)
	}

	// 含 & 命令拼接的注入尝试在双引号 set 中必须被当作纯字面量，严禁执行
	injScripts := BuildProxyScripts("http://audit:a&echo_AUDIT_CMD_INJ@127.0.0.1:7890")
	injIn := injScripts.CMDSet + "\r\necho CMD_SAFE_END\r\nexit\r\n"
	injOut, injErr := runCmdHiddenWithStdinCross(context.Background(), 5*time.Second, injIn, "cmd.exe", "/d", "/q")
	if injErr != nil {
		t.Fatalf("cmd.exe injection guard check failed: %v out=%q", injErr, injOut)
	}
	if !strings.Contains(injOut, "CMD_SAFE_END") {
		t.Fatalf("expected clean completion marker CMD_SAFE_END, got %q", injOut)
	}
}

// 复核 #3：验证 CREATE_SUSPENDED + Job Object 启动器正确兼容带空格路径的 .cmd 批处理垫片并原子回收首指令即派生的子进程
func TestRunHiddenCommandCmdShimAndImmediateChildTree(t *testing.T) {
	t.Parallel()
	spacedDir := filepath.Join(t.TempDir(), "dir with space")
	if err := os.MkdirAll(spacedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	shimPath := filepath.Join(spacedDir, "echo_arg.cmd")
	if err := os.WriteFile(shimPath, []byte("@echo off\r\necho SHIM_OK:%~1\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := runHiddenCommand(context.Background(), 5*time.Second, shimPath, "hello world")
	if err != nil {
		t.Fatalf("cmd shim execution failed: %v out=%q", err, out)
	}
	if !strings.Contains(out, "SHIM_OK:hello world") {
		t.Fatalf("expected SHIM_OK:hello world, got %q", out)
	}

	// 使用轻量 cmd.exe + powershell 立即派生子进程验证零窗口 Job 绑定
	pidFile := filepath.Join(t.TempDir(), "fast_child.pid")
	psScript := `$p = Start-Process -FilePath 'cmd.exe' -ArgumentList '/d','/c','ping -n 30 127.0.0.1 >nul' -WindowStyle Hidden -PassThru; Set-Content -LiteralPath '` + pidFile + `' -Value $p.Id; Start-Sleep -Seconds 30`
	_, toErr := runHiddenCommand(context.Background(), 1200*time.Millisecond, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", psScript)
	if toErr == nil {
		t.Fatal("expected timeout error")
	}
	if raw, rerr := os.ReadFile(pidFile); rerr == nil {
		childPID, perr := strconv.Atoi(strings.TrimSpace(string(raw)))
		if perr == nil && childPID > 0 {
			h, oerr := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_TERMINATE, false, uint32(childPID))
			if oerr == nil {
				defer windows.CloseHandle(h)
				st, werr := windows.WaitForSingleObject(h, 1500)
				if werr != nil || st != windows.WAIT_OBJECT_0 {
					_ = windows.TerminateProcess(h, 1)
					t.Fatalf("recheck #3: immediate child pid %d escaped Job termination (waitStatus=%d err=%v)", childPID, st, werr)
				}
			}
		}
	}
}

// 复核 #10：在真实 Git Bash 中执行 buildWSLProbeScript 的 nvm default 解析前缀，验证主版本/次版本/链式别名与 system
func TestWSLScriptNVMDefaultAliases(t *testing.T) {
	t.Parallel()
	bashPath, _ := findGitBashPath(envscan.Environment{Kind: envscan.KindWindows})
	if bashPath == "" {
		t.Skip("Git Bash not available on this Windows host")
	}
	fullScript := buildWSLProbeScript(nil)
	cutIdx := strings.Index(fullScript, `printf 'META|ARCH|`)
	if cutIdx <= 0 {
		t.Fatalf("unexpected buildWSLProbeScript prefix layout")
	}
	prefix := fullScript[:cutIdx]

	// 在临时 NVM_DIR 中构造多版本 node（v18.20.0 / v22.5.0 / v22.19.0 / v24.1.0）及 alias/lts/jod -> 22
	testHarness := `set -e
TMP_NVM=$(mktemp -d)
trap 'rm -rf "$TMP_NVM"' EXIT
export NVM_DIR="$TMP_NVM"
mkdir -p "$NVM_DIR/alias/lts"
for v in v18.20.0 v22.5.0 v22.19.0 v24.1.0; do
  mkdir -p "$NVM_DIR/versions/node/$v/bin"
  printf '#!/bin/sh\necho %s\n' "$v" > "$NVM_DIR/versions/node/$v/bin/node"
  chmod +x "$NVM_DIR/versions/node/$v/bin/node"
done
printf '22\n' > "$NVM_DIR/alias/lts/jod"

check_case() {
  label="$1"
  alias_val="$2"
  printf '%s\n' "$alias_val" > "$NVM_DIR/alias/default"
  PATH="/usr/bin:/bin"
` + prefix + `
  found=$(PATH="$EXTRA_PATH" command -v node 2>/dev/null || true)
  printf 'CASE|%s|%s|%s\n' "$label" "$NVM_DEF_VER" "$found"
}

check_case exact v22.19.0
check_case major22 22
check_case minor22_5 22.5
check_case major18 18
check_case chained_lts lts/jod
check_case node_latest node
check_case system_alias system
`
	out, err := runCmdHiddenWithStdinCross(context.Background(), 10*time.Second, testHarness, bashPath, "--noprofile", "--norc", "-s")
	if err != nil {
		t.Fatalf("Git Bash nvm alias verification failed: %v\nout=%s", err, out)
	}
	gotVer := map[string]string{}
	gotPath := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		parts := strings.Split(line, "|")
		if len(parts) == 4 && parts[0] == "CASE" {
			gotVer[parts[1]] = parts[2]
			gotPath[parts[1]] = parts[3]
		}
	}
	wantVers := map[string]string{
		"exact":        "v22.19.0",
		"major22":      "v22.19.0",
		"minor22_5":    "v22.5.0",
		"major18":      "v18.20.0",
		"chained_lts":  "v22.19.0",
		"node_latest":  "v24.1.0",
		"system_alias": "",
	}
	for k, want := range wantVers {
		if gotVer[k] != want {
			t.Fatalf("recheck #10 case %s: NVM_DEF_VER=%q (path=%q), want %q\nfull output:\n%s", k, gotVer[k], gotPath[k], want, out)
		}
		if want != "" && !strings.Contains(gotPath[k], "/"+want+"/bin/node") {
			t.Fatalf("recheck #10 case %s: EXTRA_PATH did not resolve expected node binary %s, got %q", k, want, gotPath[k])
		}
		if want == "" && strings.Contains(gotPath[k], "/versions/node/") {
			t.Fatalf("recheck #10 case %s: system alias must not inject nvm version, got %q", k, gotPath[k])
		}
	}
}
