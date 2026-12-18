//go:build windows

package registry

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/drivers/agents/contract"
	"agent_deck/internal/kit/winelev"
)

func TestNormalizeWindowsDesktopUninstallCommandRewritesMSIInstallToUninstall(t *testing.T) {
	t.Parallel()
	guid := "{12345678-ABCD-EF01-2345-6789ABCDEF01}"

	// Finding #13: MsiExec.exe /I{GUID} 必须转为 /x {GUID} /qn /norestart
	for _, tc := range []struct {
		name   string
		uninst string
		quiet  string
		subKey string
		isMSI  bool
	}{
		{name: "msi_slash_I_compact", uninst: `MsiExec.exe /I` + guid, isMSI: true},
		{name: "msi_slash_i_spaced", uninst: `msiexec /i ` + guid, isMSI: true},
		{name: "msi_dash_I_quiet", quiet: `MsiExec.exe -I` + guid + ` /quiet`, isMSI: true},
		{name: "msi_guid_from_subkey", uninst: `MsiExec.exe`, subKey: guid, isMSI: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			exe, args, disp := normalizeWindowsDesktopUninstallCommand(tc.uninst, tc.quiet, tc.subKey, tc.isMSI)
			if !strings.EqualFold(exe, "msiexec.exe") {
				t.Fatalf("expected msiexec.exe, got %q", exe)
			}
			wantArgs := []string{"/x", guid, "/qn", "/norestart"}
			if !slices.Equal(args, wantArgs) {
				t.Fatalf("expected args %v, got %v", wantArgs, args)
			}
			if !strings.Contains(strings.ToLower(disp), "/x "+strings.ToLower(guid)) {
				t.Fatalf("expected display command to contain /x GUID, got %q", disp)
			}
		})
	}

	// 非 MSI 安装器保持原始可执行与参数
	exe, args, _ := normalizeWindowsDesktopUninstallCommand(`"C:\Program Files\Cursor\unins000.exe" /VERYSILENT`, "", "Cursor_is1", false)
	if exe != `C:\Program Files\Cursor\unins000.exe` || !slices.Equal(args, []string{"/VERYSILENT"}) {
		t.Fatalf("unexpected non-MSI command parse: exe=%q args=%v", exe, args)
	}
}

func TestDesktopRegistryAttributionAndPortableDisambiguation(t *testing.T) {
	t.Parallel()
	// Finding #3: 便携版与安装版并存时，绝不把注册表项归属到便携版路径，也不单凭通用 exeBase 误匹配
	installedMatch := desktopUninstallRegMatch{
		rootName:      "HKCU",
		subKeyName:    "Cursor_is1",
		subKeyPath:    `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\Cursor_is1`,
		displayName:   "Cursor",
		iconExePath:   `C:\Users\alice\AppData\Local\Programs\cursor\Cursor.exe`,
		installLoc:    `C:\Users\alice\AppData\Local\Programs\cursor`,
		uninstExePath: `C:\Users\alice\AppData\Local\Programs\cursor\unins000.exe`,
	}
	portableExe := `D:\PortableApps\Cursor\Cursor.exe`

	if desktopRegEntryOwnsExe(installedMatch, portableExe) {
		t.Fatalf("installed registry entry must NOT claim ownership of portable exe %q", portableExe)
	}
	if !desktopRegEntryOwnsExe(installedMatch, `C:\Users\alice\AppData\Local\Programs\cursor\Cursor.exe`) {
		t.Fatalf("installed registry entry should claim ownership of its own exe")
	}
	ownPath := desktopRegEntryOwnPath(installedMatch)
	if !strings.EqualFold(ownPath, installedMatch.iconExePath) {
		t.Fatalf("expected own path %q, got %q", installedMatch.iconExePath, ownPath)
	}
	// 不相关软件即便恰好拥有同名 exeBase，DisplayName 不匹配时分数必须为 0
	if score := scoreDesktopRegistryEntry("cursor", portableExe, "Unrelated Tool", `D:\Other\Cursor.exe`, `D:\Other`, `D:\Other\uninst.exe`); score != 0 {
		t.Fatalf("unrelated app with matching exeBase must score 0, got %d", score)
	}
}

func TestVerifyScoopInstallDistinguishesUserAndGlobalScope(t *testing.T) {
	// Finding #6: 精准区分 Scoop 用户级与全局级（--global）安装
	tmp := t.TempDir()
	userScoop := filepath.Join(tmp, "user_scoop")
	globalScoop := filepath.Join(tmp, "global_scoop")
	t.Setenv("SCOOP", userScoop)
	t.Setenv("SCOOP_GLOBAL", globalScoop)

	for _, root := range []string{userScoop, globalScoop} {
		if err := os.MkdirAll(filepath.Join(root, "shims"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(root, "apps", "opencode", "current"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	userShim := filepath.Join(userScoop, "shims", "opencode.cmd")
	globalShim := filepath.Join(globalScoop, "shims", "opencode.cmd")
	for _, f := range []string{userShim, globalShim} {
		if err := os.WriteFile(f, []byte("@echo off\r\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	ocSpec, _ := FindSpec("opencode")
	ocUS, _ := UninstallSpecForAgent("opencode")
	ag := DiscoveredAgent{
		Key:  "windows::opencode",
		Spec: ocSpec,
		Env:  envscan.Environment{ID: "windows", Kind: envscan.KindWindows, HomeDir: tmp},
	}

	uPkg, uGlobal, uOK := verifyScoopInstall(ocUS, userShim, userShim)
	if !uOK || uPkg != "opencode" || uGlobal {
		t.Fatalf("expected user scoop match (isGlobal=false), got ok=%v pkg=%q global=%v", uOK, uPkg, uGlobal)
	}
	uPlan, _, _, _ := buildWindowsCLIUninstallPlan(ag, ocUS, userShim, userShim, nil, nil)
	if uPlan == nil || strings.Contains(uPlan.Command, "--global") || uPlan.RequiresElevation || uPlan.ScoopGlobalPackage != "" {
		t.Fatalf("expected non-global user scoop plan, got %+v", uPlan)
	}

	gPkg, gGlobal, gOK := verifyScoopInstall(ocUS, globalShim, globalShim)
	if !gOK || gPkg != "opencode" || !gGlobal {
		t.Fatalf("expected global scoop match (isGlobal=true), got ok=%v pkg=%q global=%v", gOK, gPkg, gGlobal)
	}
	gPlan, _, srcLbl, _ := buildWindowsCLIUninstallPlan(ag, ocUS, globalShim, globalShim, nil, nil)
	if gPlan == nil || !strings.Contains(gPlan.Command, "--global") || !gPlan.RequiresElevation || gPlan.ScoopGlobalPackage != "opencode" || !strings.Contains(srcLbl, "Global") {
		t.Fatalf("expected global scoop plan with --global & elevation, got src=%q plan=%+v", srcLbl, gPlan)
	}
}

func TestRunStreamingCmdInJobWaitsForDescendantProcessTree(t *testing.T) {
	t.Parallel()
	// Finding #4: 主进程退出后，Job Object 必须等待 NSIS 式自拷贝后代进程正常完成，绝不在 300ms 强杀
	tmp := t.TempDir()
	marker := filepath.Join(tmp, "child_finished.txt")
	childBat := filepath.Join(tmp, "child.cmd")
	parentBat := filepath.Join(tmp, "parent.cmd")

	childScript := "@echo off\r\nping -n 3 127.0.0.1 >nul\r\necho CHILD_DONE>\"" + marker + "\"\r\n"
	if err := os.WriteFile(childBat, []byte(childScript), 0o644); err != nil {
		t.Fatal(err)
	}
	parentScript := "@echo off\r\nstart \"\" /b cmd.exe /d /c \"" + childBat + "\"\r\nexit /b 0\r\n"
	if err := os.WriteFile(parentBat, []byte(parentScript), 0o644); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := runStreamingCmdInJobWin(ctx, "", nil, nil, "cmd.exe", "/d", "/c", parentBat); err != nil {
		t.Fatalf("expected full process tree to complete cleanly, got %v", err)
	}
	raw, err := os.ReadFile(marker)
	if err != nil || !strings.Contains(string(raw), "CHILD_DONE") {
		t.Fatalf("expected detached child process to finish before Job closed; marker err=%v content=%q", err, string(raw))
	}

	// 同时验证超时时 Job Object 会立刻回收超时进程树并返回 DeadlineExceeded
	shortCtx, shortCancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer shortCancel()
	err = runStreamingCmdInJobWin(shortCtx, "", nil, nil, "cmd.exe", "/d", "/c", "ping -n 15 127.0.0.1 >nul")
	if err == nil {
		t.Fatalf("expected timeout error from Job Object runner")
	}
}

func TestRunWindowsCmdShimPreservesLiteralPercentEnvVars(t *testing.T) {
	t.Parallel()
	// Finding #8: 路径与参数中包含 %TEMP% / %USERPROFILE% 时，通过私有环境变量单趟传参，100% 字面透传零展开
	tmp := t.TempDir()
	weirdDir := filepath.Join(tmp, "dir_%TEMP%_literal & space")
	if err := os.MkdirAll(weirdDir, 0o755); err != nil {
		t.Fatal(err)
	}
	outFile := filepath.Join(tmp, "captured.txt")
	shimPath := filepath.Join(weirdDir, "fake_npm.cmd")
	shimBody := "@echo off\r\n@setlocal DisableDelayedExpansion\r\n> \"" + outFile + "\" (\r\n  echo EXE=\"%~f0\"\r\n  echo A1=\"%~1\"\r\n  echo A2=\"%~2\"\r\n)\r\n"
	if err := os.WriteFile(shimPath, []byte(shimBody), 0o644); err != nil {
		t.Fatal(err)
	}
	literalPrefix := filepath.Join(tmp, "prefix_%USERPROFILE%_kept")

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := runWindowsCmdShimInJobWin(ctx, nil, shimPath, "--prefix", literalPrefix); err != nil {
		t.Fatalf("runWindowsCmdShimInJobWin failed: %v", err)
	}
	raw, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatalf("read captured output failed: %v", err)
	}
	txt := string(raw)
	if !strings.Contains(txt, "dir_%TEMP%_literal & space") {
		t.Fatalf("expected literal %%TEMP%% in shim path without expansion, got:\n%s", txt)
	}
	if !strings.Contains(txt, "prefix_%USERPROFILE%_kept") {
		t.Fatalf("expected literal %%USERPROFILE%% in argument without expansion, got:\n%s", txt)
	}
}

func TestFormatUninstallPlanForPowerShellParsesCleanlyInWindowsPowerShell(t *testing.T) {
	t.Parallel()
	// Finding #10: 使用真实 Windows PowerShell AST 解析器校验生成的单步与多步终端卸载命令 0 语法错误
	psPath, err := exec.LookPath("powershell.exe")
	if err != nil {
		t.Skip("powershell.exe not available")
	}

	plan := AgentUninstallPlan{
		Kind:    "cli",
		EnvKind: envscan.KindWindows,
		Steps: []UninstallCommandStep{
			{
				Executable: `C:\Program Files\OpenClaw's App\openclaw.cmd`,
				Args:       []string{"uninstall", "--service", "--yes", "--non-interactive"},
			},
			{
				Executable: `C:\Program Files\nodejs\npm.cmd`,
				Args:       []string{"uninstall", "-g", "--prefix", `C:\Users\alice bob\%TEMP%\npm`, "@openai/codex"},
			},
		},
	}

	psCmd := FormatUninstallPlanForShell(plan, "powershell")
	if !strings.HasPrefix(psCmd, "& '") || !strings.Contains(psCmd, "; if ($LASTEXITCODE -eq 0) { & '") {
		t.Fatalf("expected PowerShell 5.1/7 compatible & '...' format, got %q", psCmd)
	}

	// 使用 Windows PowerShell 原生 Parser::ParseInput 验证零语法错误
	parseCheck := "$errs = $null; $toks = $null; [void][System.Management.Automation.Language.Parser]::ParseInput($env:AD_TEST_PS_CMD, [ref]$toks, [ref]$errs); if ($errs.Count -gt 0) { $errs | ForEach-Object { Write-Error $_.Message }; exit 1 }"
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := runStreamingCmdInJobWin(ctx, "", map[string]string{"AD_TEST_PS_CMD": psCmd}, nil, psPath, "-NoProfile", "-NonInteractive", "-Command", parseCheck); err != nil {
		t.Fatalf("PowerShell native parser rejected generated command %q: %v", psCmd, err)
	}
}

func TestExecuteAgentUninstallRejectsFailedVerificationAndSkipsCleanup(t *testing.T) {
	t.Parallel()
	// Finding #1: 扩展或桌面卸载后目标仍在磁盘/注册表时，必须判定失败且绝不清理用户勾选的配置
	tmp := t.TempDir()
	homeDir := filepath.Join(tmp, "home")
	extDir := filepath.Join(homeDir, ".vscode", "extensions", "saoudrizwan.claude-dev-3.0.0")
	cfgDir := filepath.Join(homeDir, ".cline")
	snapDir := filepath.Join(tmp, "snaps")
	if err := os.MkdirAll(extDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfgFile := filepath.Join(cfgDir, "settings.json")
	if err := os.WriteFile(cfgFile, []byte(`{"keep":"yes"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	// 无害退出码 0 的假卸载脚本：故意不删 extDir，验证后置核验拦下清理并报错
	noopCmd := filepath.Join(tmp, "noop.cmd")
	if err := os.WriteFile(noopCmd, []byte("@echo off\r\nexit /b 0\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	clineSpec, _ := FindSpec("cline")
	ag := DiscoveredAgent{
		Key:       "windows::cline",
		Spec:      clineSpec,
		Env:       envscan.Environment{ID: "windows", Kind: envscan.KindWindows, HomeDir: homeDir},
		Installed: true,
	}
	plan := AgentUninstallPlan{
		AgentID:      "cline",
		EnvID:        "windows",
		EnvKind:      envscan.KindWindows,
		Kind:         "extension",
		Channel:      "vscode_ext",
		Path:         extDir,
		ExtensionDir: extDir,
		Steps:        []UninstallCommandStep{{Executable: noopCmd}},
		CanRunSilent: true,
	}

	res := ExecuteAgentUninstall(context.Background(), ag, plan, UninstallExecOptions{
		SkipReverifyPlan:  true,
		DisableRecycleBin: true,
		SnapDir:           snapDir,
		CleanupPaths:      []string{cfgDir},
		AllAgents:         []DiscoveredAgent{ag},
	})
	if res.Success || res.VerifiedRemoved || res.Error == "" {
		t.Fatalf("expected uninstall failure when extension dir still exists, got %+v", res)
	}
	if len(res.CleanedPaths) != 0 {
		t.Fatalf("must NOT clean config when verification failed, got %+v", res.CleanedPaths)
	}
	if _, err := os.Stat(cfgFile); err != nil {
		t.Fatalf("config file must remain intact after failed verification: %v", err)
	}

	// 桌面分支同样验证：当目标路径仍存在时，verifyUninstallPlanRemoved 必须返回 false, err
	deskExe := filepath.Join(tmp, "FakeDesktop.exe")
	if err := os.WriteFile(deskExe, []byte("MZ"), 0o644); err != nil {
		t.Fatal(err)
	}
	shortCtx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	if ok, err := verifyUninstallPlanRemoved(shortCtx, AgentUninstallPlan{Kind: "desktop", Path: deskExe}); ok || err == nil {
		t.Fatalf("expected desktop path still-present to fail verification, got ok=%v err=%v", ok, err)
	}
}

func TestElevatedUninstallUsesSupervisedWinelevAndRejectsUnverifiedPayload(t *testing.T) {
	t.Parallel()
	// Finding #7: 校验白名单提权处理已注册到 L0 kit/winelev，并拒绝任意命令/非法注册表路径/未注册包
	if !slices.Contains(winelev.RegisteredOps(), OpUninstallVerifiedAgent) {
		t.Fatalf("expected %q registered in winelev.RegisteredOps()", OpUninstallVerifiedAgent)
	}

	badPayloads := []elevatedAgentUninstallReq{
		{AgentID: "nonexistent_agent", RegistryKey: `HKLM\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\Foo`},
		{AgentID: "cursor", RegistryKey: `HKLM\SOFTWARE\Evil\Run`},
		{AgentID: "opencode", ScoopGlobalPkg: "arbitrary-evil-pkg"},
		{AgentID: "cursor"},
	}
	for _, req := range badPayloads {
		raw, _ := json.Marshal(req)
		if _, _, err := handleElevatedAgentUninstall(context.Background(), raw); err == nil {
			t.Fatalf("expected elevated handler to reject payload %+v", req)
		}
	}

	// 缺少已核验注册表键或 Scoop 全局包名时拒绝发起提权
	if err := runSupervisedElevatedUninstallWin(context.Background(), AgentUninstallPlan{
		AgentID:           "cursor",
		RequiresElevation: true,
		Executable:        "cmd.exe",
	}, nil); err == nil {
		t.Fatalf("expected runSupervisedElevatedUninstallWin to reject plan without verified registry key or scoop global pkg")
	}
}

func TestDeletedDesktopAppNotReaddedAsRemainingCopyDuringCleanup(t *testing.T) {
	t.Parallel()
	// Finding #3: 桌面程序卸载后，旧 ag.AppExePath 若已不存在于磁盘，重扫不得再将其伪造为“便携/未注册剩余副本”从而阻塞配置清理
	tmp := t.TempDir()
	deletedExe := filepath.Join(tmp, "PortableMissing", "DeletedDesktopApp.exe")
	existingExe := filepath.Join(tmp, "PortableReal", "RealPortableApp.exe")
	if err := os.MkdirAll(filepath.Dir(existingExe), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(existingExe, []byte("MZ"), 0o755); err != nil {
		t.Fatal(err)
	}

	syntheticSpec := AgentSpec{ID: "synthetic_desktop_test", Name: "Synthetic Desktop", Category: "Desktop"}
	winEnv := envscan.Environment{ID: "windows", Kind: envscan.KindWindows, HomeDir: tmp}

	// 1. 已删除的旧 AppExePath：不应产出任何剩余副本
	locsDeleted := inspectWindowsDesktopLocations(DiscoveredAgent{
		Key:        "windows::synthetic_desktop_test",
		Spec:       syntheticSpec,
		Env:        winEnv,
		AppExePath: deletedExe,
	}, contract.UninstallSpec{})
	if len(locsDeleted) != 0 {
		t.Fatalf("deleted desktop exe must NOT be re-detected as remaining copy, got %+v", locsDeleted)
	}

	// 2. 真实存在于磁盘的便携版：应正常作为便携/未注册副本列出
	locsReal := inspectWindowsDesktopLocations(DiscoveredAgent{
		Key:        "windows::synthetic_desktop_test",
		Spec:       syntheticSpec,
		Env:        winEnv,
		AppExePath: existingExe,
	}, contract.UninstallSpec{})
	if len(locsReal) != 1 || !strings.EqualFold(locsReal[0].Path, existingExe) {
		t.Fatalf("existing portable desktop exe should be listed once, got %+v", locsReal)
	}
}

func TestWSLPackageJSONNodeCheckRejectsDependencyDecoy(t *testing.T) {
	t.Parallel()
	// Finding #2 实测：用真实 Node/Python 验证 package.json 顶层 name 校验会拒绝“仅依赖字段含目标包名”的冒牌包
	nodePath, err := exec.LookPath("node.exe")
	if err != nil {
		t.Skip("node.exe not available")
	}
	tmp := t.TempDir()
	decoyJSON := filepath.Join(tmp, "decoy_package.json")
	validJSON := filepath.Join(tmp, "valid_package.json")
	if err := os.WriteFile(decoyJSON, []byte(`{"name":"unrelated-wrapper","dependencies":{"@openai/codex":"^1.0.0"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(validJSON, []byte(`{"name":"@openai/codex","version":"0.175.0"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	jsCheck := `const fs=require("fs");const j=JSON.parse(fs.readFileSync(process.argv[1],"utf8"));process.exit(j&&typeof j==="object"&&!Array.isArray(j)&&j.name===process.argv[2]?0:1)`
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := runStreamingCmdInJobWin(ctx, "", nil, nil, nodePath, "-e", jsCheck, decoyJSON, "@openai/codex"); err == nil {
		t.Fatalf("expected top-level name JSON check to REJECT decoy package whose dependencies mention @openai/codex")
	}
	if err := runStreamingCmdInJobWin(ctx, "", nil, nil, nodePath, "-e", jsCheck, validJSON, "@openai/codex"); err != nil {
		t.Fatalf("expected top-level name JSON check to ACCEPT valid @openai/codex package.json, got %v", err)
	}
}
