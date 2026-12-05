//go:build windows

package termkit

import (
	"context"
	"errors"
	"os/exec"
	"testing"
	"time"

	"agent_deck/internal/core/env"
)

// TestServiceExitOnCompleteRealShellExitCode 验证常驻服务策略在真实 Windows Shell 中失败后立即退出并保留非零退出码
func TestServiceExitOnCompleteRealShellExitCode(t *testing.T) {
	dir := t.TempDir()

	// 1. CMD /C 失败退出必须立刻终止并透传退出码 7
	cmdProf := Profile{ID: "win:cmd", Name: "CMD", Kind: "windows", Program: "cmd.exe"}
	cmdSpec := BuildLaunchSpecWithOptions(cmdProf, dir, "exit /b 7", envscan.Environment{Kind: envscan.KindWindows}, LaunchOptions{
		ExitOnComplete: true,
		StrictWorkDir:  true,
	})
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	c1 := exec.CommandContext(ctx, cmdSpec.Command[0], cmdSpec.Command[1:]...)
	c1.Dir = cmdSpec.Dir
	err := c1.Run()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 7 {
		t.Fatalf("expected cmd service to exit with code 7, got err=%v", err)
	}

	// 2. PowerShell (pwsh.exe 或 powershell.exe) 服务命令失败必须立刻退出并透传非零退出码（不因 -NoExit 常驻）
	pwshBin, err := exec.LookPath("pwsh.exe")
	if err != nil {
		pwshBin, err = exec.LookPath("powershell.exe")
	}
	if err != nil {
		t.Skip("no PowerShell binary in PATH")
	}
	pwshProf := Profile{ID: "win:pwsh", Name: "PowerShell", Kind: "windows", Program: pwshBin}
	pwshSpec := BuildLaunchSpecWithOptions(pwshProf, dir, "cmd /c exit 42", envscan.Environment{Kind: envscan.KindWindows}, LaunchOptions{
		ExitOnComplete: true,
		StrictWorkDir:  true,
	})
	ctx2, cancel2 := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel2()
	c2 := exec.CommandContext(ctx2, pwshSpec.Command[0], pwshSpec.Command[1:]...)
	c2.Dir = pwshSpec.Dir
	err2 := c2.Run()
	var exitErr2 *exec.ExitError
	if !errors.As(err2, &exitErr2) || exitErr2.ExitCode() != 42 {
		t.Fatalf("expected pwsh service to exit with code 42, got err=%v", err2)
	}

	// 3. PowerShell 脚本异常（非原生命令）也必须以非零码退出
	pwshSpecFail := BuildLaunchSpecWithOptions(pwshProf, dir, "Write-Error 'boom' -ErrorAction Stop", envscan.Environment{Kind: envscan.KindWindows}, LaunchOptions{
		ExitOnComplete: true,
		StrictWorkDir:  true,
	})
	ctx3, cancel3 := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel3()
	c3 := exec.CommandContext(ctx3, pwshSpecFail.Command[0], pwshSpecFail.Command[1:]...)
	c3.Dir = pwshSpecFail.Dir
	err3 := c3.Run()
	var exitErr3 *exec.ExitError
	if !errors.As(err3, &exitErr3) || exitErr3.ExitCode() == 0 {
		t.Fatalf("expected failing PowerShell cmdlet to exit non-zero, got err=%v", err3)
	}
}
