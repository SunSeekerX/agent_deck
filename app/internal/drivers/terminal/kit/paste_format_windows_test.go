//go:build windows

package termkit

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestFormatPathsForTerminalPowerShellLiteralExecution(t *testing.T) {
	psExe, err := exec.LookPath("powershell.exe")
	if err != nil {
		t.Skip("powershell.exe not found")
	}
	rawPath := `C:\tmp\$(Write-Output INJECTED).txt`
	formatted := FormatPathsForTerminal([]string{rawPath}, false, "")

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, psExe, "-NoProfile", "-NonInteractive", "-Command", "Write-Output -- "+formatted)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("powershell execution failed: %v, output=%q", err, string(out))
	}
	actual := strings.TrimSpace(string(out))
	if actual != rawPath {
		t.Fatalf("path evaluated as PowerShell code: formatted=%q actual=%q want=%q", formatted, actual, rawPath)
	}
}

func TestFormatPathsForCMDLiteralPercentExecution(t *testing.T) {
	cmdExe, err := exec.LookPath("cmd.exe")
	if err != nil {
		t.Skip("cmd.exe not found")
	}
	t.Setenv("AD_REVIEW_LITERAL", "EXPANDED")

	// 1. 无空格含 %VAR% 路径：通过真实 cmd.exe /D /C echo 原样命令行验证绝不展开环境变量
	rawSimple := `C:\tmp\%AD_REVIEW_LITERAL%.txt`
	fmtSimple := FormatPathsForShell([]string{rawSimple}, false, "", cmdExe)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	echoCmd := exec.CommandContext(ctx, cmdExe)
	echoCmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd.exe /D /C echo ` + fmtSimple}
	out, err := echoCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("cmd echo failed: %v output=%q", err, string(out))
	}
	if got := strings.TrimSpace(string(out)); got != rawSimple {
		t.Fatalf("CMD expanded env var in simple path: formatted=%q actual=%q want=%q", fmtSimple, got, rawSimple)
	}

	// 2. 真实磁盘文件（含空格目录 + %AD_REVIEW_LITERAL% 文件名）：cmd.exe type 原样命令行必须精确读到原文件内容
	spaceDir := filepath.Join(t.TempDir(), "dir with space")
	if err := os.MkdirAll(spaceDir, 0o755); err != nil {
		t.Fatal(err)
	}
	literalFile := filepath.Join(spaceDir, "%AD_REVIEW_LITERAL%.txt")
	if err := os.WriteFile(literalFile, []byte("CMD_LITERAL_OK"), 0o600); err != nil {
		t.Fatal(err)
	}
	fmtSpace := FormatPathsForShell([]string{literalFile}, false, "", cmdExe)
	typeCmd := exec.CommandContext(ctx, cmdExe)
	typeCmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd.exe /D /C type ` + fmtSpace}
	typeOut, err := typeCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("cmd type on space+percent file failed: formatted=%q err=%v out=%q", fmtSpace, err, string(typeOut))
	}
	if got := strings.TrimSpace(string(typeOut)); got != "CMD_LITERAL_OK" {
		t.Fatalf("cmd type mismatch: formatted=%q got=%q want=CMD_LITERAL_OK", fmtSpace, got)
	}
}

func TestFormatPathsForGitBashLiteralSingleQuoteExecution(t *testing.T) {
	var bashExe string
	for _, cand := range []string{
		`C:\Program Files\Git\bin\bash.exe`,
		`C:\Program Files\Git\usr\bin\bash.exe`,
	} {
		if _, err := os.Stat(cand); err == nil {
			bashExe = cand
			break
		}
	}
	if bashExe == "" {
		t.Skip("Git Bash not installed")
	}

	rawPath := `C:\tmp\O'Reilly.txt`
	formatted := FormatPathsForShell([]string{rawPath}, false, "", bashExe)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bashExe, "-c", "printf '%s' "+formatted).CombinedOutput()
	if err != nil {
		t.Fatalf("git bash execution failed: %v out=%q", err, string(out))
	}
	if got := string(out); got != rawPath {
		t.Fatalf("Git Bash corrupted single-quoted path: formatted=%q actual=%q want=%q", formatted, got, rawPath)
	}
}

func TestPowerShellIntegrationPreservesEnterBinding(t *testing.T) {
	plan := PrepareShellIntegration("pwsh", false, "pwsh.exe", nil, t.TempDir(), true)
	if len(plan.TempFiles) != 1 {
		t.Fatal("missing integration script")
	}
	script := `Import-Module PSReadLine; Set-PSReadLineKeyHandler -Key Enter -Function AcceptAndGetNext; $before=(Get-PSReadLineKeyHandler -Chord Enter).Function; . ` + quotePowerShellArg(plan.TempFiles[0]) + `; $after=(Get-PSReadLineKeyHandler -Chord Enter).Function; [Console]::WriteLine('BEFORE='+$before+';AFTER='+$after)`
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "BEFORE=AcceptAndGetNext;AFTER=AcceptAndGetNext") {
		t.Fatalf("shell integration changed Enter binding: %v %s", err, out)
	}
}
